"""Batch lifecycle controls backed by a real agent and dedicated Docker daemon.

Driven by deployment_replicas.py --case batch. GPU discovery is synthetic;
containers, lifecycle reconciliation, gateway requests and cleanup are real.
"""
import json
import time
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect
from local_browser_fixture import ADMIN_PASSWORD, ROOT, digest, http
from platform_token_read_revoke import button, check
import deployment_container_fixture as containers
import deployment_replica_fixture as fixture
from deployment_replica_browser import chat, gone


def test_batch(page, context, server, artifacts, report, locale, data, token, holder, case):
    texts = ROOT / 'ui/src/i18n/locales' / locale
    labels = json.loads((texts / 'resourceBatch.json').read_text())
    deployments = json.loads((texts / 'deployments.json').read_text())
    common = json.loads((texts / 'common.json').read_text())
    context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ');')
    response = context.request.post(server.base + '/api/v1/auth/login',
                                   data={'username': 'admin', 'password': ADMIN_PASSWORD})
    check(response.status == 200, 'batch browser login failed')
    for cookie in context.cookies(): artifacts.remember(cookie['value'])
    artifacts.start_trace(context)
    errors, ledger = [], []
    page.on('pageerror', lambda error: errors.append(str(error)))
    page.on('request', lambda request: ledger.append({'path': urlsplit(request.url).path,
        'method': request.method, 'body': request.post_data_json})
        if request.method == 'POST' and '/deployments/batch/' in urlsplit(request.url).path else None)
    dep_id = data['deployment']['id']; name = data['body']['name']
    report['last_step'] = 'initial real container ready'
    initial = fixture.ready(page, server, token, report, dep_id, 1)
    report['initial_chat'] = chat(server, data['key'], data['body']['served_name'])
    page.goto(server.base + '/deployments')
    group = page.get_by_role('group', name=labels['label'], exact=True)
    expect(group).to_be_visible()
    expect(button(group, labels['action']['stop'])).to_be_disabled()
    def search():
        with page.expect_response(lambda r: urlsplit(r.url).path == containers.DEPLOYMENTS
                                  and parse_qs(urlsplit(r.url).query).get('q') == [name]) as searched:
            field = page.get_by_role('searchbox', name=deployments['page']['search'], exact=True)
            field.fill(name)
            field.press('Enter')
        check(searched.value.status == 200 and [item['id'] for item in searched.value.json()['items']] == [dep_id],
              'batch filter does not select exactly the owned deployment')
    search()
    expected_ledger = []

    def batch(action, strategy=None):
        report['last_step'] = 'batch ' + action + (' ' + strategy if strategy else '')
        button(group, labels['selectFilter']).click()
        path = containers.DEPLOYMENTS + '/batch/' + action
        with page.expect_response(lambda r: urlsplit(r.url).path == path + '/preview'
                                  and r.request.method == 'POST') as pending:
            button(group, labels['action'][action]).click()
        preview_response = pending.value
        check(preview_response.status == 200, 'batch preview failed: ' + action)
        preview = preview_response.json(); request = preview_response.request.post_data_json
        check(set(request) == {'filter'} and request['filter'].get('q') == name,
              'batch preview lost current filter')
        check([item['id'] for item in preview['items']] == [dep_id]
              and preview['items'][0]['status'] == 'eligible', 'batch preview is not eligible')
        expected_ledger.append({'method': 'POST', 'path': path + '/preview', 'body': request})
        dialog = page.get_by_role('dialog')
        expect(dialog.get_by_text(name, exact=True)).to_be_visible()
        body = {'ids': [dep_id]}
        if action == 'restart':
            check(preview['default_restart_strategy'] == 'rolling', 'server restart default drift')
            picker = dialog.get_by_role('combobox', name=labels['strategy'], exact=True)
            expect(picker).to_contain_text(labels['strategyLabel']['rolling'])
            if strategy == 'all':
                picker.click()
                page.get_by_role('option', name=labels['strategyLabel']['all'], exact=True).click()
            body['strategy'] = strategy or 'rolling'
        with page.expect_response(lambda r: urlsplit(r.url).path == path and r.request.method == 'POST') as pending:
            button(dialog, labels['confirm']).click()
        executed = pending.value
        check(executed.status == 200, f'batch {action} HTTP {executed.status}')
        fixture.strict(executed.request.post_data_json, body, 'batch exact confirmed IDs/strategy')
        result = executed.json()
        check(len(result['items']) == 1 and result['items'][0]['id'] == dep_id
              and result['items'][0]['status'] == 'succeeded', 'batch item did not succeed')
        expect(dialog.get_by_text(labels['status']['succeeded'], exact=True)).to_be_visible()
        expected_ledger.append({'method': 'POST', 'path': path, 'body': body})
        button(dialog.locator('[data-slot="dialog-footer"]'), common['actions']['close']).click()
        expect(dialog).not_to_be_visible()
        fixture.strict(ledger, expected_ledger, 'batch complete mutation ledger')
        report['evidence'].append({'layer': 'request', 'action': action, 'preview': preview,
                                  'request': body, 'result': result})

    def stopped(previous):
        document = fixture.wait(page, server, token, report, dep_id,
            lambda d: d.get('desired_state') == 'stopped'
            and not any(i.get('state') in ('running', 'starting', 'draining') for i in d.get('instances', [])),
            'batch stop reconciled')
        for item in fixture.current(previous): gone(page, item['container_id'])
        page.reload()
        expect(page.get_by_role('button', name=name, exact=True)).to_be_visible()
        search()
        return document

    batch('stop'); stopped(initial)
    batch('start')
    current = fixture.ready(page, server, token, report, dep_id, 1)
    check(fixture.current(current)[0]['uuid'] != fixture.current(initial)[0]['uuid'], 'start reused stopped instance')
    chat(server, data['key'], data['body']['served_name'])
    for strategy in ('rolling', 'all'):
        previous = fixture.current(current)[0]
        batch('restart', strategy)
        fixture.wait(page, server, token, report, dep_id,
            lambda d: any(i.get('state') == 'running' and i['uuid'] != previous['uuid']
                          for i in fixture.current(d)), 'replacement instance after ' + strategy)
        current = fixture.ready(page, server, token, report, dep_id, 1)
        gone(page, previous['container_id'])
        chat(server, data['key'], data['body']['served_name'])
        page.reload()
        expect(page.get_by_role('button', name=name, exact=True)).to_be_visible()
        search()
    batch('stop'); stopped(current)
    batch('delete')
    deadline = time.monotonic() + 60
    while http(server.base, 'GET', containers.DEPLOYMENTS + '/' + str(dep_id), token)[0] != 404:
        check(time.monotonic() < deadline, 'batch deleted deployment remains')
        page.wait_for_timeout(100)
    page.reload()
    expect(page.get_by_role('button', name=name, exact=True)).to_have_count(0)
    fixture.strict(ledger, expected_ledger, 'final batch ledger after reload')
    check(not errors, 'batch browser errors: ' + repr(errors))
    report['batch_requests'] = ledger
    report['batch_case_sha256'] = digest(Path(__file__))
    report['evidence'].extend([{'layer': layer} for layer in ('ui', 'persistence', 'execution', 'runtime')])
    artifacts.stop_trace(context)
