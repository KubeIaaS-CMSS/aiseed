"""目录登记与删除：真实浏览器/server/SQLite/WS agent/目录字节。

Run: python3 test/e2e/model_directory_browser.py --locale en
Requires built binaries, Victoria binaries, Python Playwright and Chrome.
Use --server-bin, --agent-bin, --victoria-bin-dir, --browser-executable to select prepared tools.
Each run owns its processes and SQLite; private diagnosis state remains for seven days.
Full component, concurrent-reference and hardware/inference coverage is not claimed.
"""
import argparse
from pathlib import Path
from datetime import datetime, timezone
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import threading
import time
import uuid
from urllib.parse import parse_qs, urlsplit

from local_browser_fixture import Artifacts, LocalServer, ROOT, digest, http
from platform_token_read_revoke import button, check
from playwright.sync_api import expect, sync_playwright
from model_directory_recovery import exercise_recovery

PREVIEW = '/api/v1/models/local/preview'
REGISTER = '/api/v1/models/local'


def field_label(label):
    # AntD's required marker participates in the real browser's accessible
    # name; the field's entire translated label must still match.
    return re.compile(r'^(?:\*\s*)?' + re.escape(label) + r'$')


def snapshot(directory):
    return {str(p.relative_to(directory)): hashlib.sha256(p.read_bytes()).hexdigest()
            for p in sorted(directory.rglob('*')) if p.is_file()}


def wait_online(base, token, node_uuid, process):
    deadline = time.monotonic() + 40
    wake = threading.Event()
    while time.monotonic() < deadline:
        code, node = http(base, 'GET', '/api/v1/nodes/' + node_uuid, token)
        if code == 200 and node.get('state') == 'online':
            return node
        check(process.poll() is None, 'agent exited before registration')
        wake.wait(0.1)
    raise AssertionError('node did not become online')


def run(args):
    locale = args.locale
    server_bin = args.server_bin.resolve()
    run_id = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ') + '-' + uuid.uuid4().hex[:6]
    artifacts = Artifacts(args.artifact_dir or ROOT / 'secrets/e2e' / ('parity-directory-' + run_id))
    server = LocalServer(server_bin, artifacts.private,
                         auto_check_updates=False,
                         victoria_bin_dir=args.victoria_bin_dir)
    manifest = ROOT / 'test/e2e/coverage' / ('model-directory-local-recovery.json' if args.case == 'recovery' else 'model-directory-local.json')
    report = {'run_id': run_id, 'locale': locale, 'status': 'NOT_RUN', 'evidence': [],
              'binary_sha256': {'server': digest(server_bin), 'agent': digest(args.agent_bin)},
              'scope': 'real browser, SQLite server, WS agent, private directory hashes; driver=none; no GPU inference/container claimed',
              'not_covered': ['concurrent active deployment references', 'shared storage', 'inference or container runtime', 'complete component inventory'],
              'remaining_resources': []}
    report.update({
        'contract': 'aiseed/model-directory-local-recovery' if args.case == 'recovery' else 'aiseed/model-directory-local',
        'case': args.case, 'lane': 'local-real-server-sqlite',
        'source_sha': subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, text=True).strip(),
        'working_tree': 'dirty' if subprocess.check_output(['git', 'status', '--porcelain'], cwd=ROOT) else 'clean',
        'test_sha256': digest(Path(__file__)), 'fixture_version': 1,
        'coverage_manifest_sha256': digest(manifest),
        'source_hashes': {path: digest(ROOT / path) for path in (
            'test/e2e/model_directory_recovery.py', 'test/e2e/local_browser_fixture.py',
            'test/e2e/platform_token_read_revoke.py')},
        'fixture_source_sha256': {str(path.relative_to(ROOT)): digest(path)
            for path in sorted((ROOT / 'test/e2e/testdata/fake-model').rglob('*')) if path.is_file()},
        'timezone': 'Asia/Shanghai', 'retries': 0, 'command': [sys.executable, *sys.argv],
        'private_state_retention': 'seven days; remove only this run directory after diagnosis',
        'cleanup_steps': [], 'browser_close_ok': False, 'cleanup_ok': False,
    })
    agent = log = browser = context = playwright = None
    token = node_uuid = None
    owned_models = []
    failed = False
    try:
        server.start()
        code, login = http(server.base, 'POST', '/api/v1/auth/login',
                           body={'username': 'admin', 'password': 'aiseed-test-password-2026'})
        check(code == 200, 'setup login failed')
        token = login['token']; artifacts.remember(token)
        code, created = http(server.base, 'POST', '/api/v1/nodes', token,
                            {'name': 'e2e-' + run_id + '-directory', 'server_url': server.base})
        check(code == 201, 'node creation failed')
        node_uuid = created['node']['uuid']; node_token = created['token']
        artifacts.remember(node_token)
        state = artifacts.private / 'agent-state'; state.mkdir()
        models_root = state / 'models'; models_root.mkdir()
        valid = models_root / 'valid'; shutil.copytree(ROOT / 'test/e2e/testdata/fake-model', valid)
        changed = models_root / 'changed'; shutil.copytree(valid, changed)
        unknown = models_root / 'unknown'; unknown.mkdir(); (unknown / 'keep.txt').write_bytes(b'owned payload, preserve exactly\n')
        empty = models_root / 'empty'; empty.mkdir()
        initial = {p.name: snapshot(p) for p in (valid, changed, unknown, empty)}
        log = (artifacts.private / 'agent.log').open('w')
        agent = subprocess.Popen([str(args.agent_bin.resolve()), 'run', '--server', server.base,
                                  '--token', node_token, '--state', str(state), '--driver', 'none'],
                                 stdout=log, stderr=subprocess.STDOUT,
                                 env=dict(os.environ, AISEED_USAGE_REPORT='off'))
        wait_online(server.base, token, node_uuid, agent)
        text = json.loads((ROOT / 'ui/src/i18n/locales' / locale / 'models.json').read_text())
        playwright = sync_playwright().start()
        browser = playwright.chromium.launch(headless=True, channel=None if args.browser_executable else 'chrome',
                    executable_path=str(args.browser_executable) if args.browser_executable else None)
        context = browser.new_context(base_url=server.base, viewport={'width': 1440, 'height': 1000}, locale='zh-CN' if locale == 'zh' else 'en-US', timezone_id='Asia/Shanghai')
        report['browser_version'] = browser.version
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + '); localStorage.setItem("aiseed-model-view", "list");')
        response = context.request.post(server.base + '/api/v1/auth/login',
                                        data={'username': 'admin', 'password': 'aiseed-test-password-2026'})
        check(response.status == 200, 'browser login failed')
        for cookie in context.cookies(): artifacts.remember(cookie['value'])
        artifacts.start_trace(context)
        page = context.new_page()
        errors = []; page.on('pageerror', lambda error: errors.append(str(error)))
        page.goto('/models')

        def open_local(path):
            button(page.locator('.page-header'), text['action']['register']).click()
            dialog = page.get_by_role('dialog', name=text['action']['register'], exact=True)
            expect(dialog).to_be_visible()
            artifacts.write_json('register-dialog.json', {'tree': dialog.aria_snapshot(), 'html': dialog.inner_html()})
            dialog.get_by_role('combobox', name=field_label(text['column']['source'])).click()
            page.get_by_text(text['register']['localPath'], exact=True).click()
            node = dialog.get_by_role('combobox', name=text['detail']['node'], exact=True)
            node.click()
            with page.expect_response(lambda r: urlsplit(r.url).path == '/api/v1/nodes' and 'q=' in urlsplit(r.url).query) as node_search:
                node.fill(created['node']['name'])
            check(node_search.value.status == 200 and [item['uuid'] for item in node_search.value.json()['items']] == [node_uuid], 'node search differs from selected agent')
            artifacts.write_json('node-picker.json', {'tree': page.locator('body').aria_snapshot()})
            page.get_by_role('option', name=created['node']['name'], exact=True).click()
            dialog.get_by_label(field_label(text['register']['modelDirectory'])).fill(str(path))
            return dialog

        def preview(dialog, path, *, force=False, status=200):
            with page.expect_response(lambda r: urlsplit(r.url).path == PREVIEW and r.request.method == 'POST') as pending:
                button(dialog, text['register']['force'] if force else text['register']['parsePreview']).click()
            response = pending.value
            check(response.status == status, f'preview HTTP {response.status}: {response.text()}')
            expected = {'node_uuid': node_uuid, 'path': str(path), **({'force': True} if force else {})}
            check(response.request.post_data_json == expected, 'preview request differs from selected path and force')
            return response.json()

        # A directory without payload must never offer the force action.
        dialog = open_local(empty)
        rejected = preview(dialog, empty, status=400)
        check(rejected['code'] == 'MODEL_DIRECTORY_EMPTY', 'empty directory refusal code drift')
        expect(button(dialog, text['register']['force'])).to_have_count(0)
        button(dialog, text['action']['cancel']).click()
        check(snapshot(empty) == initial['empty'], 'empty directory changed')
        report['evidence'].extend([
            {'layer': 'request', 'case': 'empty-refusal', 'method': 'POST', 'path': PREVIEW,
             'body': {'node_uuid': node_uuid, 'path': str(empty)}, 'status': 400, 'code': rejected['code']},
            {'layer': 'ui', 'case': 'empty-refusal', 'force_offer': False},
        ])

        def register(path, name, force=False):
            dialog = open_local(path)
            if force:
                refused = preview(dialog, path, status=400)
                check(refused['code'] == 'MODEL_DIRECTORY_RECOGNITION' and refused['params']['force_allowed'] is True,
                      'unrecognized layout did not provide the explicit force offer')
            parsed = preview(dialog, path, force=force)
            check(parsed['path'] == str(path) and parsed['node_uuid'] == node_uuid,
                  'agent preview path/node differs')
            if force: check(parsed['directory_warning']['code'] == 'MODEL_DIRECTORY_RECOGNITION', 'force warning absent')
            dialog.get_by_label(field_label(text['register']['modelID'])).fill(name)
            dialog.get_by_label(text['column']['name'], exact=True).fill(name)
            check(sorted(item['id'] for item in http(server.base, 'GET', '/api/v1/models', token)[1]['items']) == sorted(owned_models),
                  'preview unexpectedly changed model registrations')
            with page.expect_response(lambda r: urlsplit(r.url).path == REGISTER and r.request.method == 'POST') as pending:
                button(dialog, text['register']['confirm']).click()
            response = pending.value
            check(response.status == 201, f'register HTTP {response.status}: {response.text()}')
            result = response.json(); owned_models.append(result['id'])
            request_body = response.request.post_data_json
            check(request_body == {'node_uuid': node_uuid, 'path': str(path),
                  'source_id': name, 'name': name, **({'force': True} if force else {})}, 'registration body drift')
            check(not urlsplit(response.url).query, 'registration query drift')
            expect(dialog).not_to_be_visible()
            expect(page.get_by_role('button', name=name, exact=True)).to_be_visible()
            code, stored = http(server.base, 'GET', '/api/v1/models/' + str(result['id']), token)
            check(code == 200 and stored['name'] == name and stored['source_id'] == name, 'independent registration readback differs')
            copies = stored['nodes']
            check(len(copies) == 1 and copies[0]['node_uuid'] == node_uuid
                  and copies[0]['path'] == str(path) and copies[0]['acquisition'] == 'registered',
                  'registered file identity differs from actual selected node/path')
            page.reload()
            expect(page.get_by_role('button', name=name, exact=True)).to_be_visible()
            report['evidence'].extend([
                {'layer': 'request', 'case': 'register', 'method': 'POST', 'path': REGISTER,
                 'query': {}, 'body': request_body, 'status': 201},
                {'layer': 'persistence', 'case': 'register', 'model_id': result['id'],
                 'source_id': stored['source_id'], 'nodes': copies},
                {'layer': 'ui', 'case': 'register', 'model_name_after_reload': name},
            ])
            return result['id']

        def delete_files(model_id, path, retained):
            code, stored = http(server.base, 'GET', '/api/v1/models/' + str(model_id), token)
            check(code == 200 and len(stored.get('nodes', [])) == 1, 'delete fixture has no unique copy')
            storage_id = stored['nodes'][0]['storage_id']
            page.goto('/models?detail=' + str(model_id))
            trigger = page.get_by_role('button', name=text['files']['deleteOnNode'], exact=True)
            expect(trigger).to_be_enabled()
            trigger.click()
            popconfirm = page.locator('.ant-popconfirm')
            expect(popconfirm).to_contain_text(created['node']['name'])
            delete_path = '/api/v1/models/' + str(model_id) + '/nodes/' + node_uuid
            with page.expect_response(lambda r: urlsplit(r.url).path == delete_path and r.request.method == 'DELETE') as pending:
                button(popconfirm, text['action']['delete']).click()
            response = pending.value
            check(response.status == 200, f'delete HTTP {response.status}: {response.text()}')
            query = parse_qs(urlsplit(response.url).query)
            check(query == {'storage_id': [str(storage_id)]} and response.request.post_data is None,
                  'directory deletion query/body drift')
            payload = response.json()
            check(payload.get('files_retained', False) is retained, 'retention result differs')
            expect(page.get_by_text(text['files']['retained' if retained else 'nodeDeleted'], exact=True)).to_be_visible()
            check(http(server.base, 'GET', '/api/v1/models/' + str(model_id), token)[1].get('nodes', []) == [], 'registration remains after removal')
            if retained: check(snapshot(path) == initial[path.name], 'retained file bytes changed')
            else: check(not path.exists(), 'deleted model directory remains')
            page.reload()
            expect(page.get_by_role('button', name=text['files']['deleteOnNode'], exact=True)).to_have_count(0)
            detail = {'model_id': model_id, 'node_uuid': node_uuid, 'path': str(path),
                                       'files_retained': retained, 'before_hashes': initial[path.name],
                                       'after_hashes': snapshot(path) if retained else None,
                                       'request': {'method': 'DELETE', 'path': delete_path, 'query': query, 'body': None},
                                       'status': response.status}
            report['evidence'].extend([
                {'layer': 'request', 'case': path.name, **detail['request'], 'status': response.status},
                {'layer': 'persistence', 'case': path.name, 'model_id': model_id, 'node_copies': []},
                {'layer': 'ui', 'case': path.name, 'delete_action_after_reload': False},
                {'layer': 'execution', 'case': path.name, 'node_uuid': node_uuid, 'files_retained': retained},
                {'layer': 'runtime', 'case': path.name, **detail},
            ])

        if args.case == 'recovery':
            recovery = models_root / 'recovery'
            shutil.copytree(valid, recovery)
            agent = exercise_recovery(page, server, artifacts, report, text, token,
                node_uuid, agent, log, recovery, register, snapshot)
            report.pop('_restarted_agent', None)
        else:
            valid_id = register(valid, 'e2e-' + run_id + '-valid')
            delete_files(valid_id, valid, False)
            page.goto('/models')
            unknown_id = register(unknown, 'e2e-' + run_id + '-unknown', force=True)
            delete_files(unknown_id, unknown, True)
            page.goto('/models')
            changed_id = register(changed, 'e2e-' + run_id + '-changed')
            # Removing owned config makes this registration incomplete.
            (changed / 'config.json').unlink()
            initial['changed'] = snapshot(changed)
            delete_files(changed_id, changed, True)
        check(errors == [], 'browser errors: ' + repr(errors))
        report['browser_errors'] = errors
        artifacts.stop_trace(context)
        context.close(); context = None
        browser.close(); browser = None
        report['browser_close_ok'] = True
        report['business_complete'] = True
    except Exception as error:
        failed = True; report['error'] = artifacts.redact(str(error))
        if context and context.pages:
            try:
                failure_page = context.pages[-1]
                artifacts.write_json('failure-aria.json', {'tree': failure_page.locator('body').aria_snapshot()})
                failure_page.screenshot(path=artifacts.directory / 'failure.png')
            except Exception as diagnostic_error:
                report['diagnostic_error'] = artifacts.redact(str(diagnostic_error))
        report['status'] = 'FAIL'
    finally:
        agent = report.pop('_restarted_agent', agent)
        def stage(kind, action):
            nonlocal failed
            try:
                action()
                report['cleanup_steps'].append({'kind': kind, 'ok': True})
            except Exception as error:
                failed = True
                report['cleanup_steps'].append({'kind': kind, 'ok': False})
                report['remaining_resources'].append({'kind': kind, 'error': artifacts.redact(str(error))})
        if context:
            stage('trace', lambda: artifacts.stop_trace(context))
            stage('context', context.close)
        if browser: stage('browser', browser.close)
        if playwright: stage('playwright', playwright.stop)
        def stop_agent():
            if agent and agent.poll() is None:
                agent.terminate()
                try: agent.wait(timeout=15)
                except subprocess.TimeoutExpired: agent.kill(); agent.wait(timeout=5)
            check(agent is None or agent.poll() is not None, 'agent did not stop')
            report['agent_stopped'] = True
            if log: log.close()
        stage('agent', stop_agent)
        # File records were independently observed absent; delete only the
        # model registrations owned by this run and confirm each is gone.
        for model_id in owned_models:
            def remove_model(model_id=model_id):
                code, _ = http(server.base, 'DELETE', '/api/v1/models/' + str(model_id), token)
                check(code == 204, f'owned model cleanup HTTP {code}')
                check(http(server.base, 'GET', '/api/v1/models/' + str(model_id), token)[0] == 404, 'owned model remains')
            stage('model:' + str(model_id), remove_model)
        def stop_server():
            check(server.stop(), 'server did not stop'); report['server_stopped'] = True
        stage('server', stop_server)
        report['cleanup_ok'] = bool(report.get('agent_stopped') and report.get('server_stopped')
                                    and not report['remaining_resources'])
        if report['cleanup_ok']:
            report['evidence'].append({'layer': 'cleanup', 'agent_stopped': True, 'server_stopped': True,
                'model_registrations_absent': owned_models, 'private_state_retention': report['private_state_retention']})
        report['private_state'] = 'private DB, node record, agent state and retained fixture bytes preserved; all owned processes stopped' if report.get('agent_stopped') and report.get('server_stopped') else 'inspect remaining_resources'
        report['status'] = 'PASS' if report.get('business_complete') and not failed and not report['remaining_resources'] else 'FAIL'
        artifacts.write_json('report.json', report)
        try:
            artifacts.scan()
            report['artifact_scan'] = 'PASS'
            artifacts.write_json('report.json', report)
        except Exception as error:
            failed = True; report['status'] = 'FAIL'; report['artifact_error'] = artifacts.redact(str(error))
            artifacts.write_json('report.json', report)
        print(json.dumps({'run_id': run_id, 'locale': locale, 'status': report['status'],
                          'report': str(artifacts.directory / 'report.json'), 'error': report.get('error')}), flush=True)
    return report['status'] == 'PASS'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--locale', choices=['en', 'zh'], default='en')
    parser.add_argument('--case', choices=['lifecycle', 'recovery'], default='lifecycle')
    parser.add_argument('--server-bin', type=Path, default=ROOT / 'bin/aiseed')
    parser.add_argument('--agent-bin', type=Path, default=ROOT / 'bin/aiseed-agent')
    parser.add_argument('--victoria-bin-dir', type=Path, default=ROOT / 'data/victoria-bin')
    parser.add_argument('--artifact-dir', type=Path)
    parser.add_argument('--browser-executable', type=Path)
    args = parser.parse_args()
    os.umask(0o077)
    return 0 if run(args) else 1


if __name__ == '__main__':
    sys.exit(main())
