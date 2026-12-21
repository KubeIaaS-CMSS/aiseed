#!/usr/bin/env python3
"""Saved management address versus a real agent's live connection address.

Standard: test/e2e/browser-e2e-testing-standard.md
Run: make test-e2e-node-management-address E2E_LOCALE=en
After build: python3 -B test/e2e/node_management_address.py --locale en
An owned server/SQLite, Chrome and a real agent with --driver none are used.
No Docker daemon, SSH recovery, server_dial, workload or GPU compute is claimed.
"""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import sys
import traceback
from urllib.parse import quote, urlsplit
import uuid

from playwright.sync_api import expect, sync_playwright
from local_browser_fixture import ADMIN_PASSWORD, Artifacts, LocalServer, ROOT, digest, http
from node_reconnect_doctor import wait_state
from platform_token_read_revoke import button, check

NODES = '/api/v1/nodes'
CONTRACT = 'aiseed/node/saved-management-address'


def start_agent(binary, base, token, state, log_path):
    log = log_path.open('w')
    env = {key: value for key, value in os.environ.items()
           if key not in ('AISEED_FAKE_GPU', 'AISEED_FAKE_GPU_NO_INJECT')}
    env['AISEED_TOKEN'] = token
    try:
        process = subprocess.Popen([str(binary.resolve()), 'run', '--server', base,
            '--state', str(state), '--driver', 'none'], env=env,
            stdout=log, stderr=subprocess.STDOUT, text=True)
    except Exception:
        log.close()
        raise
    return process, log


def stop_agent(agent):
    if agent is not None and agent.poll() is None:
        agent.terminate()
        try:
            agent.wait(timeout=10)
        except subprocess.TimeoutExpired:
            agent.kill()
            agent.wait(timeout=5)
    check(agent is None or agent.poll() is not None, 'owned agent is still running')


def cleanup_node(server, token, report, stage):
    """Recover an interrupted create by exact name, and prove independent absence."""
    if report.get('owned_node_name') and not report.get('owned_node_uuid'):
        def inventory():
            code, result = http(server.base, 'GET', NODES + '?q=' + quote(report['owned_node_name']), token)
            check(code == 200, f'node cleanup inventory HTTP {code}')
            matches = [item for item in result['items'] if item['name'] == report['owned_node_name']]
            check(len(matches) <= 1, 'multiple nodes match the owned name')
            if matches: report['owned_node_uuid'] = matches[0]['uuid']
        stage('node name recovery', inventory)
    ident = report.get('owned_node_uuid')
    if ident:
        def remove():
            path = NODES + '/' + ident
            code, _ = http(server.base, 'DELETE', path + '?force=true', token)
            observed, _ = http(server.base, 'GET', path, token)
            check(code in (200, 204, 404), f'node cleanup delete HTTP {code}; independent GET {observed}')
            check(observed == 404, f'node remains after cleanup: GET {observed}')
            report['owned_node_uuid'] = None
        stage('node ' + ident, remove)


def format_text(template, **values):
    for key, value in values.items(): template = template.replace('{{' + key + '}}', str(value))
    return template


# Contract: aiseed/node/saved-management-address
# Mainline: real agent online → cancel/blank/real invalid save → change saved
# address → independent GET/reload/live-agent reconnect retain the distinction
# → explicit adopt confirmation restores the original live address.
def exercise_address(page, server, artifacts, report, locale, node, token, holder, node_token, args):
    ui = json.loads((ROOT / f'ui/src/i18n/locales/{locale}/nodes.json').read_text())
    common = json.loads((ROOT / f'ui/src/i18n/locales/{locale}/common.json').read_text())
    copy = ui['serverURLEdit']
    path = NODES + '/' + node['uuid']
    update_path = path + '/server-url'
    saved = 'http://localhost:' + str(urlsplit(server.base).port)
    observed = server.base
    ledger, page_errors, console_errors, bad_responses = [], [], [], []
    page.on('pageerror', lambda error: page_errors.append(str(error)))
    page.on('console', lambda message: console_errors.append({'text': message.text,
        'path': urlsplit(message.location.get('url', '')).path}) if message.type == 'error' else None)
    page.on('response', lambda response: bad_responses.append({'method': response.request.method,
        'path': urlsplit(response.url).path, 'status': response.status}) if response.status >= 400 else None)
    page.on('request', lambda request: ledger.append({'method': request.method,
        'path': urlsplit(request.url).path, 'body': request.post_data_json})
        if request.method == 'PUT' and urlsplit(request.url).path == update_path else None)

    def read(expected_saved, expected_observed):
        code, document = http(server.base, 'GET', path, token)
        check(code == 200 and document['uuid'] == node['uuid'], 'independent node identity changed')
        check(document.get('server_url') == expected_saved, 'saved management address differs')
        check(document.get('agent_server_url') == expected_observed, 'live agent address differs')
        check(document['state'] == 'online' and not document.get('runtime_driver'),
              'real agent must stay online with no container runtime')
        report['last_node_observation'] = document
        return document

    def open_detail(reload=False):
        if reload: page.reload()
        else: page.goto(server.base + '/nodes')
        row = page.get_by_role('row').filter(has_text=node['name'])
        expect(row).to_have_count(1)
        row.get_by_role('button', name=node['name'], exact=True).click()
        drawer = page.get_by_role('dialog', name=node['name'], exact=True)
        expect(drawer).to_be_visible()
        return drawer

    def address_row(drawer):
        row = drawer.locator('tr').filter(has=page.get_by_text(ui['detail']['serverExternalAddress'], exact=True))
        expect(row).to_have_count(1)
        return row

    def edit(drawer):
        trigger = button(address_row(drawer), copy['edit'])
        trigger.click()
        dialog = page.get_by_role('dialog', name=copy['title'], exact=True)
        expect(dialog).to_be_visible()
        expect(dialog.get_by_text(copy['hint'], exact=True)).to_be_visible()
        return dialog

    def submit(dialog):
        with page.expect_response(lambda response: response.request.method == 'PUT'
                                  and urlsplit(response.url).path == update_path) as pending:
            button(dialog, copy['save']).click()
        return pending.value

    report['last_step'] = 'cancel editor without writing'
    read(observed, None)
    drawer = open_detail()
    dialog = edit(drawer)
    field = dialog.get_by_role('textbox', name=copy['label'], exact=True)
    expect(field).to_have_value(observed)
    field.fill(saved)
    button(dialog, copy['cancel']).click()
    expect(dialog).not_to_be_visible()
    check(not ledger, 'canceling the editor wrote an address')
    read(observed, None)
    dialog = edit(drawer)
    field = dialog.get_by_role('textbox', name=copy['label'], exact=True)
    expect(field).to_have_value(observed)
    field.fill('   ')
    button(dialog, copy['save']).click()
    expect(dialog.get_by_text(copy['required'], exact=True)).to_be_visible()
    check(not ledger, 'blank address reached the management route')

    report['last_step'] = 'real server rejects invalid address and permits correction'
    field.fill('https://management.example.invalid/?x=1')
    rejected = submit(dialog)
    check(rejected.status == 400 and rejected.json()['code'] == 'SERVER_URL_INVALID',
          'invalid management URL was not rejected with its stable code')
    expect(dialog).to_be_visible()
    read(observed, None)
    field.fill('  ' + saved + '/  ')
    updated = submit(dialog)
    check(updated.status == 200 and updated.request.post_data_json == {'server_url': saved + '/'},
          'save did not send the trimmed exact address')
    expect(dialog).not_to_be_visible()
    check(updated.json()['server_url'] == saved and updated.json()['agent_server_url'] == observed,
          'save response mixed the recorded and live addresses')
    document = read(saved, observed)
    expect(address_row(drawer).get_by_text(saved, exact=True)).to_be_visible()
    expect(address_row(drawer).get_by_text(format_text(copy['agentDials'], address=observed), exact=True)).to_be_visible()
    drawer = open_detail(reload=True)
    expect(address_row(drawer).get_by_text(saved, exact=True)).to_be_visible()
    expect(address_row(drawer).get_by_text(format_text(copy['agentDials'], address=observed), exact=True)).to_be_visible()
    page.screenshot(path=artifacts.directory / 'saved-address.png')

    report['last_step'] = 'real agent reconnect keeps the saved address separate'
    first = holder['agent'].pid
    stop_agent(holder['agent'])
    holder['log'].close()
    wait_state(server.base, token, node['uuid'], 'offline')
    holder['agent'], holder['log'] = start_agent(args.agent_bin, observed, node_token,
        artifacts.private / 'agent-state', artifacts.private / 'agent-reconnected.log')
    wait_state(server.base, token, node['uuid'], 'online', holder['agent'])
    document = read(saved, observed)
    drawer = open_detail(reload=True)
    expect(address_row(drawer).get_by_text(saved, exact=True)).to_be_visible()
    expect(address_row(drawer).get_by_text(format_text(copy['agentDials'], address=observed), exact=True)).to_be_visible()

    report['last_step'] = 'explicit adopt confirmation restores the live address'
    button(address_row(drawer), copy['adopt']).click()
    confirmation = page.get_by_role('dialog', name=format_text(copy['adoptConfirm'], address=observed), exact=True)
    expect(confirmation).to_be_visible()
    button(confirmation, common['actions']['cancel']).click()
    expect(confirmation).not_to_be_visible()
    check(len(ledger) == 2, 'canceling adopt changed the management record')
    read(saved, observed)
    button(address_row(drawer), copy['adopt']).click()
    expect(confirmation).to_be_visible()
    with page.expect_response(lambda response: response.request.method == 'PUT'
                              and urlsplit(response.url).path == update_path) as adopted:
        button(confirmation, copy['adopt']).click()
    check(adopted.value.status == 200 and adopted.value.request.post_data_json == {'server_url': observed},
          'adopt did not send the explicitly confirmed live address')
    expect(confirmation).not_to_be_visible()
    restored = read(observed, None)
    drawer = open_detail(reload=True)
    expect(address_row(drawer).get_by_text(observed, exact=True)).to_be_visible()
    expect(address_row(drawer).get_by_role('button', name=copy['adopt'], exact=True)).to_have_count(0)
    check([item['body'] for item in ledger] == [
        {'server_url': 'https://management.example.invalid/?x=1'}, {'server_url': saved + '/'}, {'server_url': observed}],
        'management-address mutation ledger differs')
    check(bad_responses == [{'method': 'PUT', 'path': update_path, 'status': 400}],
          'unexpected browser HTTP failure: ' + repr(bad_responses))
    check(not page_errors and len(console_errors) == 1 and console_errors[0]['path'] == update_path
          and '400' in console_errors[0]['text'], 'unexpected browser errors: ' + repr((page_errors, console_errors)))
    page.screenshot(path=artifacts.directory / 'restored-address.png')
    report['evidence'].extend([
        {'layer': 'ui', 'cancel_and_blank_zero_writes': True, 'reload_distinguishes_addresses': True,
         'adopt_requires_confirmation': True, 'errors': {'page': page_errors, 'console': console_errors, 'http': bad_responses}},
        {'layer': 'request', 'writes': ledger},
        {'layer': 'persistence', 'saved_and_observed': document, 'restored': restored},
        {'layer': 'execution', 'agent_pids': [first, holder['agent'].pid], 'configured_driver': 'none',
         'reconnect_kept_same_uuid': node['uuid'], 'live_address': observed, 'no_workload': True},
    ])


def run(args):
    os.umask(0o077)
    run_id = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ') + '-' + uuid.uuid4().hex[:8]
    artifacts = Artifacts(args.artifact_dir or ROOT / 'secrets/e2e' / ('node-management-address-' + run_id))
    manifest_path = ROOT / 'test/e2e/coverage/node-management-address.json'
    manifest = json.loads(manifest_path.read_text())
    check(manifest['contract_id'] == CONTRACT and manifest['test_function'] == exercise_address.__name__
          and (ROOT / manifest['test_file']).resolve() == Path(__file__).resolve(), 'address manifest binding differs')
    report = {'contract': CONTRACT, 'case': manifest['name'], 'selection': [CONTRACT],
        'run_id': run_id, 'status': 'NOT_RUN', 'retries': 0,
        'source_sha': subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, text=True).strip(),
        'working_tree': 'dirty' if subprocess.check_output(['git', 'status', '--porcelain'], cwd=ROOT) else 'clean',
        'test_sha256': digest(Path(__file__)), 'coverage_manifest_sha256': digest(manifest_path),
        'helper_sha256': {'test/e2e/' + name: digest(ROOT / 'test/e2e' / name) for name in
            ('local_browser_fixture.py', 'node_reconnect_doctor.py', 'platform_token_read_revoke.py')},
        'product_sha256': {name: digest(ROOT / name) for name in ('ui/src/components/NodeConnectionAddresses.tsx',
            'internal/server/api/nodes_core.go', 'internal/server/api/node_dto.go',
            f'ui/src/i18n/locales/{args.locale}/nodes.json')},
        'target_ref': args.target_ref, 'target_sha': subprocess.check_output(['git', 'rev-parse', args.target_ref], cwd=ROOT, text=True).strip(),
        'locale': args.locale, 'timezone': 'UTC', 'viewport': {'width': 1440, 'height': 900},
        'lane': 'local-real-server-agent-no-runtime', 'identity': 'admin browser / owned real agent',
        'execution': 'Real agent connection and reconnect; browser changes only the saved address and explicitly adopts the live address.',
        'runtime': 'N/A: --driver none; no container, GPU or inference is claimed.',
        'product_mutation': args.mutation, 'not_covered': manifest['missing'],
        'evidence': [], 'remaining_resources': [], 'cleanup_steps': [], 'command': [sys.executable, *sys.argv]}
    server = LocalServer(args.server_bin, artifacts.private, auto_check_updates=False, victoria_bin_dir=args.victoria_bin_dir)
    token = playwright = browser = context = None
    holder = {'agent': None, 'log': None}
    failed = False
    try:
        report['binary_sha256'] = digest(args.server_bin)
        report['agent_binary_sha256'] = digest(args.agent_bin)
        report['health'] = server.start()
        report['base_url'] = server.base
        code, login = http(server.base, 'POST', '/api/v1/auth/login', body={'username': 'admin', 'password': ADMIN_PASSWORD})
        check(code == 200, 'address fixture login failed')
        token = login['token']; artifacts.remember(token)
        report['owned_node_name'] = 'e2e-' + run_id + '-address-node'
        code, created = http(server.base, 'POST', NODES, token,
            {'name': report['owned_node_name'], 'server_url': server.base})
        if isinstance(created, dict) and created.get('token'): artifacts.remember(created['token'])
        check(code == 201, f'address fixture node HTTP {code}')
        node, node_token = created['node'], created['token']
        report['owned_node_uuid'] = node['uuid']
        state = artifacts.private / 'agent-state'; state.mkdir()
        holder['agent'], holder['log'] = start_agent(args.agent_bin, server.base, node_token, state, artifacts.private / 'agent.log')
        current = wait_state(server.base, token, node['uuid'], 'online', holder['agent'])
        check(not current.get('runtime_driver'), 'address fixture must have no container runtime')
        report['preflight'] = 'PASS'
        playwright = sync_playwright().start()
        browser = playwright.chromium.launch(channel='chrome', headless=True)
        report['browser_version'] = browser.version
        context = browser.new_context(viewport=report['viewport'], locale='zh-CN' if args.locale == 'zh' else 'en-US', timezone_id='UTC')
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(args.locale) + ');')
        response = context.request.post(server.base + '/api/v1/auth/login', data={'username': 'admin', 'password': ADMIN_PASSWORD})
        check(response.status == 200, 'address browser login failed')
        for cookie in context.cookies(): artifacts.remember(cookie['value'])
        artifacts.start_trace(context)
        page = context.new_page(); page.set_default_timeout(15000)
        exercise_address(page, server, artifacts, report, args.locale, node, token, holder, node_token, args)
        check(report['test_sha256'] == digest(Path(__file__)) and report['coverage_manifest_sha256'] == digest(manifest_path),
              'address case or manifest changed during execution')
        report['business_complete'] = True
    except Exception:
        failed = True; report['failure'] = artifacts.redact(traceback.format_exc())
        if context and context.pages:
            try:
                artifacts.write_json('failure-aria.json', {'tree': context.pages[-1].locator('body').aria_snapshot()})
                context.pages[-1].screenshot(path=artifacts.directory / 'failure.png')
            except Exception as error: report['diagnostic_error'] = artifacts.redact(str(error))
    finally:
        def stage(kind, action):
            nonlocal failed
            try:
                action(); report['cleanup_steps'].append({'kind': kind, 'ok': True})
            except Exception as error:
                failed = True
                report['remaining_resources'].append({'kind': kind, 'error': artifacts.redact(str(error)),
                    'owned_node_uuid': report.get('owned_node_uuid'), 'owned_node_name': report.get('owned_node_name'),
                    'agent_pid': getattr(holder.get('agent'), 'pid', None),
                    'reclaim': 'reclaim only this run using its node UUID, agent PID and private state'})
        if context:
            stage('trace', lambda: artifacts.stop_trace(context))
            stage('context', context.close)
        if browser: stage('browser', browser.close)
        if playwright: stage('playwright', playwright.stop)
        stage('agent', lambda: stop_agent(holder.get('agent')))
        if holder.get('log'): stage('log', holder['log'].close)
        if token: cleanup_node(server, token, report, stage)
        def stop_server(): check(server.stop(), 'address server did not stop')
        stage('server', stop_server)
        report['environment_cleanup_ok'] = not report['remaining_resources']
        report['browser_close_ok'] = not any(item['kind'] in ('browser', 'context', 'playwright') for item in report['remaining_resources'])
        if report['environment_cleanup_ok']: report['evidence'].append({'layer': 'cleanup', 'steps': report['cleanup_steps']})
        layers = {item['layer'] for item in report['evidence']}
        report['status'] = ('PASS' if report.get('business_complete') and not failed
            and report['environment_cleanup_ok'] and set(manifest['required_evidence']) <= layers else 'FAIL_TEST')
        if report.get('preflight') != 'PASS' and report['environment_cleanup_ok']:
            report['status'] = 'BLOCKED_INFRA'
        report['private_state'] = 'Private SQLite, trace and logs retained for seven days for scoped diagnosis; see remaining_resources for recovery.'
        artifacts.write_json('report.json', report)
        try: artifacts.scan()
        except Exception as error:
            report['status'] = 'FAIL_TEST'; report['artifact_error'] = artifacts.redact(str(error))
            artifacts.write_json('report.json', report)
        print(json.dumps({'run_id': run_id, 'status': report['status'], 'report': str(artifacts.directory / 'report.json')}), flush=True)
    return report['status'] == 'PASS'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--locale', choices=['en', 'zh'], default='en')
    parser.add_argument('--server-bin', type=Path, default=ROOT / 'bin/aiseed')
    parser.add_argument('--agent-bin', type=Path, default=ROOT / 'bin/aiseed-agent')
    parser.add_argument('--victoria-bin-dir', type=Path, default=ROOT / 'data/victoria-bin')
    parser.add_argument('--artifact-dir', type=Path)
    parser.add_argument('--target-ref', default='HEAD')
    parser.add_argument('--mutation', help='Product mutation label for sensitivity diagnostics')
    return 0 if run(parser.parse_args()) else 1


if __name__ == '__main__':
    sys.exit(main())
