"""助手权限与确认卡：真实浏览器/server/SQLite；仅外部 LLM 使用严格协议 fixture。

Run: python3 test/e2e/assistant_changes_browser.py --locale en
Requires built binaries, Victoria binaries, Python Playwright and Chrome.
Use --server-bin, --victoria-bin-dir, --browser-executable to select prepared tools.
Each run owns its processes and SQLite; private diagnosis state remains for seven days.
Full component, concurrent-reference and hardware/inference coverage is not claimed.
"""
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import argparse
from pathlib import Path
import copy
import json
import os
import socket
import subprocess
import sys
import threading
import uuid
from urllib.parse import urlsplit

from local_browser_fixture import Artifacts, LocalServer, ROOT, digest, http
from platform_token_read_revoke import check
from platform_token_options import priority_classes
from playwright.sync_api import expect, sync_playwright
from tenant_switch_boundary import COOKIE, SWITCH, TENANTS, create_second_tenant, get_json, session_cookie, source_revision

CLASSES = '/api/v1/priority-classes'


class ChangeEndpoint:
    def __init__(self):
        self.key = 'fixture-' + uuid.uuid4().hex
        self.model = 'fixture-controlled-change'
        self.plans = {}
        self.requests = []
        self.errors = []
        self.lock = threading.Lock()
        self.server = self.thread = None

    @property
    def base(self):
        return 'http://127.0.0.1:' + str(self.server.server_port)

    def validate(self, body, authorization):
        if authorization != 'Bearer ' + self.key:
            return 401, 'invalid API key', None
        if not isinstance(body, dict) or body.get('model') != self.model or body.get('stream') is not True:
            return 400, 'model and stream must match the configured completion', None
        messages, tools = body.get('messages'), body.get('tools')
        if not isinstance(messages, list) or not messages or any(not isinstance(m, dict) for m in messages):
            return 400, 'messages must be a nonempty object list', None
        if not isinstance(tools, list) or not any(isinstance(t, dict) and t.get('type') == 'function'
                and isinstance(t.get('function'), dict) and t['function'].get('name') == 'change_api' for t in tools):
            return 400, 'change_api must be declared', None
        questions = [m.get('content') for m in messages if m.get('role') == 'user']
        if len(questions) != 1 or not isinstance(questions[0], str) or questions[0] not in self.plans:
            return 400, 'unknown question or leaked conversation history', None
        question = questions[0]
        args = {'actions': self.plans[question]}
        call = {'id': 'call_e2e_change', 'type': 'function',
                'function': {'name': 'change_api', 'arguments': json.dumps(args, separators=(',', ':'))}}
        results = [m for m in messages if m.get('role') == 'tool']
        calls = [m for m in messages if m.get('tool_calls')]
        if not results and not calls:
            return 200, '', {'kind': 'call', 'question': question, 'call': call}
        if (len(results) != 1 or len(calls) != 1 or len(messages) < 3
                or messages[-2].get('role') != 'assistant' or messages[-2].get('tool_calls') != [call]
                or messages[-1].get('role') != 'tool' or messages[-1].get('tool_call_id') != call['id']
                or messages[-1].get('name') != 'change_api' or not isinstance(messages[-1].get('content'), str)):
            return 400, 'tool call/result order, ID, name or exact arguments differ', None
        content = messages[-1]['content']
        try: result = json.loads(content)
        except ValueError: return 400, 'tool result is not JSON', None
        if isinstance(result, dict) and result.get('code') == 'AI_CHANGE_DENIED' and isinstance(result.get('error'), str) and result['error']:
            result = {'status': 'denied', 'code': result['code']}
        elif not isinstance(result, dict) or result.get('status') not in {'pending', 'done', 'failed', 'unknown'}:
            return 400, 'invalid card result', None
        return 200, '', {'kind': 'final', 'question': question, 'result': result,
                         'answer': 'Observed change result: ' + result['status']}

    def start(self):
        fixture = self
        class Handler(BaseHTTPRequestHandler):
            protocol_version = 'HTTP/1.1'
            def log_message(self, *args): pass
            def do_POST(self):
                if self.path not in {'/chat/completions', '/v1/chat/completions'}:
                    self.send_error(404); return
                try:
                    length = int(self.headers.get('Content-Length', '0'))
                    if not 0 < length <= 2 * 1024 * 1024: raise ValueError('body length')
                    body = json.loads(self.rfile.read(length))
                    code, error, event = fixture.validate(body, self.headers.get('Authorization'))
                except (ValueError, TypeError): code, error, event = 400, 'invalid JSON body', None
                if code != 200:
                    raw = json.dumps({'error': {'message': error}}).encode()
                    self.send_response(code); self.send_header('Content-Type', 'application/json')
                    self.send_header('Content-Length', str(len(raw))); self.send_header('Connection', 'close'); self.end_headers(); self.wfile.write(raw)
                    with fixture.lock: fixture.errors.append({'status': code, 'reason': error})
                    return
                with fixture.lock: fixture.requests.append({'body': body, **event})
                self.send_response(200); self.send_header('Content-Type', 'text/event-stream')
                self.send_header('Connection', 'close'); self.end_headers()
                if event['kind'] == 'call':
                    chunks = [{'choices': [{'delta': {'tool_calls': [{'index': 0, **event['call']}]}}]},
                              {'choices': [{'delta': {}, 'finish_reason': 'tool_calls'}]}]
                else:
                    chunks = [{'choices': [{'delta': {'content': event['answer']}}]},
                              {'choices': [{'delta': {}, 'finish_reason': 'stop'}]}]
                try:
                    for chunk in chunks: self.wfile.write(('data: ' + json.dumps(chunk) + '\n\n').encode()); self.wfile.flush()
                    self.wfile.write(b'data: [DONE]\n\n'); self.wfile.flush()
                except (BrokenPipeError, ConnectionResetError):
                    with fixture.lock: fixture.errors.append({'reason': 'unexpected completion disconnect'})
        self.server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        self.server.daemon_threads = False
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True); self.thread.start()
        return self

    def stop(self):
        address = self.server.server_address
        self.server.shutdown(); self.server.server_close(); self.thread.join(timeout=5)
        check(not self.thread.is_alive(), 'LLM fixture listener thread remains')
        with socket.socket() as probe:
            probe.settimeout(1)
            check(probe.connect_ex(address) != 0, 'LLM fixture listener remains open')


def fixture_selftest():
    fixture = ChangeEndpoint()
    fixture.plans['question'] = [{'method': 'POST', 'path': CLASSES, 'body': {'name': 'test', 'value': 5}, 'reason': 'test'}]
    body = {'model': fixture.model, 'stream': True, 'messages': [{'role': 'user', 'content': 'question'}],
            'tools': [{'type': 'function', 'function': {'name': 'change_api'}}]}
    auth = 'Bearer ' + fixture.key
    code, _, initial = fixture.validate(body, auth); check(code == 200, 'fixture valid first round rejected')
    followup = copy.deepcopy(body)
    followup['messages'] += [{'role': 'assistant', 'content': '', 'tool_calls': [initial['call']]},
                             {'role': 'tool', 'name': 'change_api', 'tool_call_id': initial['call']['id'], 'content': '{"status":"pending"}'}]
    check(fixture.validate(followup, auth)[2]['answer'] == 'Observed change result: pending', 'fixture answer not derived')
    failures = []
    for mutation in ('key', 'stream', 'messages', 'tool_id', 'tool_name', 'tool_order', 'arguments', 'unknown', 'result', 'error_code', 'error_text', 'missing_call', 'duplicate_result'):
        changed = copy.deepcopy(followup); credential = auth
        if mutation == 'key': credential = 'Bearer wrong'
        elif mutation == 'stream': changed['stream'] = 'true'
        elif mutation == 'messages': changed['messages'].append({'role': 'user', 'content': 'previous thread'})
        elif mutation == 'tool_id': changed['messages'][-1]['tool_call_id'] = 'wrong'
        elif mutation == 'tool_name': changed['messages'][-1]['name'] = 'wrong'
        elif mutation == 'tool_order': changed['messages'][-2:] = reversed(changed['messages'][-2:])
        elif mutation == 'arguments': changed['messages'][-2]['tool_calls'][0]['function']['arguments'] = '{}'
        elif mutation == 'unknown': changed['messages'][0]['content'] = 'not registered'
        elif mutation == 'missing_call': del changed['messages'][-2]
        elif mutation == 'duplicate_result': changed['messages'].append(copy.deepcopy(changed['messages'][-1]))
        elif mutation == 'error_code': changed['messages'][-1]['content'] = '{"code":"UNRECOGNIZED","error":"denied"}'
        elif mutation == 'error_text': changed['messages'][-1]['content'] = '{"code":"AI_CHANGE_DENIED","error":""}'
        else: changed['messages'][-1]['content'] = 'not JSON'
        check(fixture.validate(changed, credential)[0] in {400, 401}, 'fixture accepted invalid ' + mutation); failures.append(mutation)
    denied = copy.deepcopy(followup)
    denied['messages'][-1]['content'] = json.dumps({'code': 'AI_CHANGE_DENIED', 'error': 'assistant action is not allowed'})
    check(fixture.validate(denied, auth)[2]['answer'] == 'Observed change result: denied', 'structured denial was not preserved')
    return failures


def run(args):
    locale = args.locale
    server_bin = args.server_bin.resolve()
    run_id = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ') + '-' + uuid.uuid4().hex[:6]
    artifacts = Artifacts(args.artifact_dir or ROOT / 'secrets/e2e' / ('parity-assistant-changes-' + run_id))
    server = LocalServer(server_bin, artifacts.private, auto_check_updates=False,
                         victoria_bin_dir=args.victoria_bin_dir)
    fixture = ChangeEndpoint(); artifacts.remember(fixture.key)
    report = {'run_id': run_id, 'locale': locale, 'server_sha256': digest(server_bin), 'status': 'NOT_RUN', 'evidence': [],
              'scope': 'real browser/server/SQLite; strict external LLM fixture; priority-class management only',
              'not_covered': ['deployment creation/start/stop/scaling and agent execution', 'complete component inventory', 'approval expiry after five minutes'],
              'remaining_resources': [], 'fixture_negative_cases': fixture_selftest()}
    revision = source_revision(ROOT)
    report.update({
        'contract': 'aiseed/assistant-controlled-changes', 'lane': 'local-real-server-sqlite',
        'source_sha': revision,
        'working_tree': 'unversioned' if revision == 'working-tree' else (
            'dirty' if subprocess.check_output(['git', 'status', '--porcelain'], cwd=ROOT) else 'clean'),
        'test_sha256': digest(Path(__file__)), 'fixture_version': 1,
        'timezone': 'Asia/Shanghai', 'retries': 0, 'command': [sys.executable, *sys.argv],
        'private_state_retention': 'seven days; remove only this run directory after diagnosis',
    })
    browser = context = playwright = None
    token = config_id = None; owned_names = []; failed = False
    try:
        fixture.start(); server.start()
        code, login = http(server.base, 'POST', '/api/v1/auth/login', body={'username': 'admin', 'password': 'aiseed-test-password-2026'})
        check(code == 200, 'setup login failed'); token = login['token']; artifacts.remember(token)
        code, config = http(server.base, 'POST', '/api/v1/ai/configs', token,
                            {'name': 'e2e-' + run_id, 'preset': 'custom', 'base_url': fixture.base,
                             'model': fixture.model, 'api_key': fixture.key, 'is_default': True})
        check(code == 201, 'AI configuration failed'); config_id = config['id']
        text = json.loads((ROOT / 'ui/src/i18n/locales' / locale / 'ai.json').read_text())
        playwright = sync_playwright().start(); browser = playwright.chromium.launch(headless=True, channel=None if args.browser_executable else 'chrome',
                    executable_path=str(args.browser_executable) if args.browser_executable else None)
        context = browser.new_context(base_url=server.base, viewport={'width': 1440, 'height': 1000}, locale='zh-CN' if locale == 'zh' else 'en-US', timezone_id='Asia/Shanghai')
        report['browser_version'] = browser.version
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ');')
        check(context.request.post('/api/v1/auth/login', data={'username': 'admin', 'password': 'aiseed-test-password-2026'}).status == 200, 'browser login failed')
        for cookie in context.cookies(): artifacts.remember(cookie['value'])
        artifacts.start_trace(context)
        page = context.new_page(); errors = []; page.on('pageerror', lambda error: errors.append(str(error)))
        page.goto('/'); page.get_by_role('button', name=text['title'], exact=True).click()
        panel = page.get_by_role('dialog').last
        expect(panel.get_by_label(text['panel']['input'], exact=True)).to_be_visible()

        def rows(): return priority_classes(context.request.get(CLASSES))
        baseline = rows()

        def ask(label, mode, actions, expected_status):
            if report['evidence']: panel.get_by_role('button', name=text['panel']['newThread'], exact=True).click()
            select = panel.get_by_role('combobox', name=text['changes']['permission'], exact=True)
            select.click(); page.get_by_role('option', name=text['changes']['modes'][mode], exact=True).click()
            question = 'e2e-' + run_id + '-' + label
            fixture.plans[question] = actions
            before = len(fixture.requests)
            panel.get_by_label(text['panel']['input'], exact=True).fill(question)
            with page.expect_response(lambda r: urlsplit(r.url).path == '/api/v1/ai/ask' and r.request.method == 'POST') as pending:
                panel.get_by_role('button', name=text['panel']['send'], exact=True).click()
            response = pending.value
            check(response.status == 200, 'assistant ask failed: ' + response.text())
            body = response.request.post_data_json
            check(body.get('question') == question and body.get('permission_mode') == mode
                  and not body.get('history') and body.get('task') == 'ask', 'ask mode or conversation isolation differs')
            stream = response.body().decode()
            artifacts.write_json(label + '-stream.json', {'stream': stream})
            expect(panel.get_by_text('Observed change result: ' + expected_status, exact=True)).to_be_visible()
            recorded = fixture.requests[before:]
            check(len(recorded) == 2 and [r['kind'] for r in recorded] == ['call', 'final'], 'tool round count/order differs')
            check(recorded[-1]['result']['status'] == expected_status, 'tool result differs')
            snapshots = []
            for block in stream.split('\n\n'):
                if block.startswith('event: changes\n'):
                    snapshot = json.loads(block.split('data: ', 1)[1])['cards']
                    snapshots.append(snapshot)
            check(not snapshots or all(snapshot == snapshots[0] for snapshot in snapshots), 'card changed unexpectedly between step and completion')
            cards = snapshots[-1] if snapshots else []
            if expected_status == 'denied': check(cards == [], 'denied write created a card'); card = None
            else:
                check(len(cards) == 1 and cards[0]['status'] == expected_status, 'SSE action card differs')
                card = cards[0]
                check(len(card['actions']) == len(actions), 'action count differs')
                for actual, planned in zip(card['actions'], actions):
                    check(actual['method'] == planned['method'] and actual['path'] == planned['path']
                          and actual['reason'] == planned['reason'] and json.loads(actual.get('body_json', 'null')) == planned.get('body'), 'card exact request differs from fixture plan')
                section = panel.get_by_role('region', name=text['changes']['title'], exact=True)
                expect(section.get_by_role('status')).to_have_text(text['changes']['status'][expected_status])
            report['evidence'].append({'case': label, 'mode': mode, 'ask_body': body, 'card': card, 'tool_rounds': 2})
            return card

        def planned_create(label):
            name = 'e2e-' + uuid.uuid4().hex[:10] + '-' + label; owned_names.append(name)
            return {'method': 'POST', 'path': CLASSES, 'body': {'name': name, 'value': 5}, 'reason': 'Create owned validation priority class'}, name

        def present(name, expected):
            selected = [row for row in rows() if row['name'] == name]
            check(len(selected) == (1 if expected else 0), 'independent class readback differs for ' + name)
            if expected: check(selected[0]['value'] == 5, 'class value differs')

        def decide(card, decision, expected):
            section = panel.get_by_role('region', name=text['changes']['title'], exact=True)
            path = '/api/v1/ai/changes/' + card['id'] + '/decision'
            with page.expect_response(lambda r: urlsplit(r.url).path == path and r.request.method == 'POST') as pending:
                target = section.get_by_role('button', name=text['changes'][decision], exact=True)
                target.focus(); page.keyboard.press('Enter')
            response = pending.value
            check(response.status == 200 and response.request.post_data_json == {'decision': decision}, 'decision request differs')
            result = response.json(); artifacts.write_json(card['id'] + '-decision.json', result)
            check(result['status'] == expected, 'decision result differs: ' + json.dumps(result))
            expect(section.get_by_role('status')).to_have_text(text['changes']['status'][expected])
            expect(section.get_by_role('button', name=text['changes']['confirm'], exact=True)).to_have_count(0)
            replay = context.request.post(path, data={'decision': decision})
            check(replay.status == 409 and replay.json()['code'] == 'AI_CHANGE_UNAVAILABLE', 'consumed approval replay was not rejected')
            report['evidence'][-1]['decision'] = result

        action, name = planned_create('readonly'); ask('readonly', 'read_only', [action], 'denied'); present(name, False)
        action, name = planned_create('ignored'); card = ask('ignored', 'confirm', [action], 'pending'); present(name, False); decide(card, 'ignore', 'ignored'); present(name, False)
        action, name = planned_create('confirmed'); card = ask('confirmed', 'confirm', [action], 'pending'); present(name, False); decide(card, 'confirm', 'done'); present(name, True)
        action, name = planned_create('automatic'); ask('automatic', 'auto_reversible', [action], 'done'); present(name, True)
        deletion = {'method': 'DELETE', 'path': CLASSES + '/' + name, 'reason': 'Remove only the owned validation priority class'}
        card = ask('confirm-irreversible', 'auto_reversible', [deletion], 'pending'); present(name, True); decide(card, 'confirm', 'done'); present(name, False)
        action, name = planned_create('autoall'); deletion = {'method': 'DELETE', 'path': CLASSES + '/' + name, 'reason': 'Remove the owned validation priority class'}
        card = ask('autoall', 'auto_all', [action, deletion], 'done'); present(name, False)
        check([r['http_status'] for r in card['results']] == [201, 204], 'ordered create/delete results differ')
        action, name = planned_create('afterfailure')
        card = ask('failure-stops', 'auto_all', [{'method': 'DELETE', 'path': CLASSES + '/e2e-' + run_id + '-absent', 'reason': 'Exercise a missing owned resource'}, action], 'failed')
        check(card['results'] == [{'status': 'failed', 'http_status': 404}, {'status': 'skipped'}], 'failure did not stop later changes'); present(name, False)
        ask('forbidden', 'auto_all', [{'method': 'POST', 'path': '/api/v1/platform-tokens', 'body': {'name': 'forbidden', 'scope': 'all_write'}, 'reason': 'Probe forbidden credential creation'}], 'denied')
        check(context.request.get('/api/v1/platform-tokens').json()['items'] == [], 'forbidden credential action wrote a token')

        action, name = planned_create('tenant-switch')
        card = ask('tenant-switch', 'confirm', [action], 'pending')
        present(name, False)
        tenant_a = get_json(context.request, server.base, TENANTS)['active_tenant_id']
        tenant_b = create_second_tenant(context.request, server.base, 'confirm-' + run_id.lower(), artifacts)
        cookie_a = session_cookie(context, artifacts)
        switched = context.request.post(SWITCH, data={'tenant_id': tenant_b})
        check(switched.status == 200 and switched.json()['tenant_id'] == tenant_b, 'could not switch for card rejection')
        session_cookie(context, artifacts)
        path = '/api/v1/ai/changes/' + card['id'] + '/decision'
        refused = context.request.post(path, data={'decision': 'confirm'})
        check(refused.status == 409 and refused.json()['code'] == 'AI_CHANGE_UNAVAILABLE',
              'a different tenant could use the confirmation card')
        stale = playwright.request.new_context(base_url=server.base, extra_http_headers={'Cookie': f'{COOKIE}={cookie_a}'})
        try:
            stale_status = stale.post(path, data={'decision': 'confirm'}).status
            check(stale_status == 401, 'the invalidated session could still confirm a card')
        finally:
            stale.dispose()
        present(name, False)
        switched = context.request.post(SWITCH, data={'tenant_id': tenant_a})
        check(switched.status == 200, 'could not restore the original tenant')
        session_cookie(context, artifacts)
        report['evidence'][-1]['cross_tenant_decision'] = {'status': refused.status, 'old_cookie_status': stale_status, 'write_applied': False}
        check(fixture.errors == [] and errors == [], 'fixture/browser errors')
        report['browser_errors'] = errors; report['business_complete'] = True
        # Observe persistence after reload through the page and independent API.
        page.reload(); expect(page.get_by_role('button', name=text['title'], exact=True)).to_be_visible()
        report['baseline_priority_classes'] = baseline
    except Exception as error:
        failed = True; report['error'] = artifacts.redact(str(error))
        if context and context.pages:
            try:
                failure_page = context.pages[-1]
                artifacts.write_json('failure-aria.json', {'tree': failure_page.locator('body').aria_snapshot()})
                failure_page.screenshot(path=artifacts.directory / 'failure.png')
            except Exception as diagnostic_error:
                report['diagnostic_error'] = artifacts.redact(str(diagnostic_error))
    finally:
        def stage(kind, action):
            nonlocal failed
            try: action()
            except Exception as error:
                failed = True; report['remaining_resources'].append({'kind': kind, 'error': artifacts.redact(str(error))})
        if context:
            stage('trace', lambda: artifacts.stop_trace(context))
            stage('context', context.close)
        if browser: stage('browser', browser.close)
        if playwright: stage('playwright', playwright.stop)
        if token:
            for name in owned_names:
                def remove(name=name):
                    code, inventory = http(server.base, 'GET', CLASSES, token); check(code == 200, 'cleanup class list failed')
                    if any(row['name'] == name for row in inventory['items']): check(http(server.base, 'DELETE', CLASSES + '/' + name, token)[0] == 204, 'owned class deletion failed')
                    check(all(row['name'] != name for row in http(server.base, 'GET', CLASSES, token)[1]['items']), 'owned class remains')
                stage('priority-class:' + name, remove)
            if config_id:
                def remove_config():
                    code, deleted = http(server.base, 'DELETE', '/api/v1/ai/configs/' + str(config_id), token)
                    check(code == 200 and deleted == {'status': 'deleted'}, 'AI config delete failed')
                    check(http(server.base, 'GET', '/api/v1/ai/configs', token)[1]['items'] == [], 'AI config remains')
                stage('ai-config:' + str(config_id), remove_config)
        if fixture.server:
            def stop_fixture(): fixture.stop(); report['fixture_stopped'] = True
            stage('LLM-fixture', stop_fixture)
        def stop_server(): check(server.stop(), 'server remains'); report['server_stopped'] = True
        stage('server', stop_server)
        report['status'] = 'PASS' if report.get('business_complete') and not failed and not report['remaining_resources'] else 'FAIL'
        artifacts.write_json('report.json', report)
        try: artifacts.scan()
        except Exception as error:
            failed = True; report['status'] = 'FAIL'; report['artifact_error'] = artifacts.redact(str(error))
            artifacts.write_json('report.json', report)
        print(json.dumps({'run_id': run_id, 'locale': locale, 'status': report['status'], 'error': report.get('error'), 'report': str(artifacts.directory / 'report.json')}), flush=True)
    return report['status'] == 'PASS'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--locale', choices=['en', 'zh'], default='en')
    parser.add_argument('--server-bin', type=Path, default=ROOT / 'bin/aiseed')
    parser.add_argument('--victoria-bin-dir', type=Path, default=ROOT / 'data/victoria-bin')
    parser.add_argument('--artifact-dir', type=Path)
    parser.add_argument('--browser-executable', type=Path)
    args = parser.parse_args()
    os.umask(0o077)
    return 0 if run(args) else 1


if __name__ == '__main__':
    sys.exit(main())
