"""Resource editor → SQLite → real WS agent → Docker → kernel cgroup2.

Run through deployment_replicas.py --case resources. Explicit observer ownership
must be provided with AISEED_E2E_DIND_NAME and AISEED_E2E_DIND_RUN.
"""
import json
import os
import re
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect
from local_browser_fixture import ADMIN_PASSWORD, ROOT, digest, http
from platform_token_read_revoke import button, check
import deployment_container_fixture as containers
import deployment_replica_fixture as fixture
from deployment_replica_browser import chat, gone, open_detail, select_instance
from container_resource_observer import observe


def test_resources(page, context, server, artifacts, report, locale, data, token, holder, case):
    texts = ROOT / 'ui/src/i18n/locales' / locale
    deploy = json.loads((texts / 'deploy.json').read_text())
    labels = deploy['containerResources']
    deployments = json.loads((texts / 'deployments.json').read_text())
    context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ');')
    response = context.request.post(server.base + '/api/v1/auth/login',
                                   data={'username': 'admin', 'password': ADMIN_PASSWORD})
    check(response.status == 200, 'resource browser login failed')
    for cookie in context.cookies(): artifacts.remember(cookie['value'])
    artifacts.start_trace(context)
    errors, ledger, expected = [], [], []
    page.on('pageerror', lambda error: errors.append(str(error)))
    dep_id = data['deployment']['id']; path = containers.DEPLOYMENTS + '/' + str(dep_id)
    page.on('request', lambda r: ledger.append({'method': r.method, 'path': urlsplit(r.url).path,
        'query': urlsplit(r.url).query, 'body': r.post_data_json})
        if r.method in ('PUT', 'POST') and urlsplit(r.url).path in (path, path + '/restart') else None)
    dind = os.environ.get('AISEED_E2E_DIND_NAME')
    owner = os.environ.get('AISEED_E2E_DIND_RUN')

    def kernel(document, cpu, memory):
        item = fixture.current(document)[0]
        evidence = observe(item['container_id'], report, cpu, memory, dind, owner)
        report['evidence'].append({'layer': 'runtime', **evidence})
        return item

    def editor(mode):
        page.goto(server.base + '/deploy?edit=' + str(dep_id))
        for resource in ('cpu', 'memory'):
            picker = page.get_by_role('combobox', name=labels['mode'].replace('{{resource}}', labels[resource]), exact=True)
            expect(picker).to_contain_text(labels[mode])
        return page.get_by_role('button', name=deploy['edit']['review'], exact=True)

    def choose(resource, mode, value=None):
        picker = page.get_by_role('combobox', name=labels['mode'].replace('{{resource}}', labels[resource]), exact=True)
        picker.click()
        page.get_by_role('option', name=labels[mode], exact=True).click()
        field = page.get_by_role('spinbutton', name=labels[resource], exact=True)
        if value is None:
            expect(field).to_have_count(0)
        else:
            field.fill(str(value)); field.press('Tab')

    def review(cpu, memory):
        report['last_step'] = f'review resources {cpu}/{memory}'
        with page.expect_response(lambda r: r.request.method == 'PUT' and urlsplit(r.url).path == path
                                  and parse_qs(urlsplit(r.url).query) == {'dry_run': ['1']}) as pending:
            page.get_by_role('button', name=deploy['edit']['review'], exact=True).click()
        response = pending.value
        check(response.status == 200, f'resource review HTTP {response.status}: {response.text()}')
        body = response.request.post_data_json
        fixture.strict(body['deployment']['container_resources'], {'cpu_millis': cpu, 'memory_bytes': memory},
                       'exact numeric resource request')
        check(set(body) == {'deployment', 'base_revision'} and isinstance(body['base_revision'], str),
              'resource review envelope drift')
        expected.append({'method': 'PUT', 'path': path, 'query': 'dry_run=1', 'body': body})
        dialog = page.get_by_role('dialog', name=deploy['edit']['confirm']['title'], exact=True)
        expect(dialog).to_be_visible()
        return dialog, body, response.json()

    def save(dialog, body, plan, apply):
        report['last_step'] = 'save resources with ' + apply
        if plan['restart']:
            check(apply in plan['apply_options'], 'server did not allow the chosen resource apply strategy')
            dialog.get_by_role('radio', name=re.compile('^' + re.escape(deploy['edit']['apply'][apply]['label']))).check()
        sent = {**body, **({'apply': apply} if plan['restart'] else {})}
        with page.expect_response(lambda r: r.request.method == 'PUT' and urlsplit(r.url).path == path
                                  and not urlsplit(r.url).query) as pending:
            dialog.locator('.ant-modal-footer .ant-btn-primary').click()
        response = pending.value
        check(response.status == 200, f'resource save HTTP {response.status}: {response.text()}')
        fixture.strict(response.request.post_data_json, sent, 'exact confirmed edit request')
        expected.append({'method': 'PUT', 'path': path, 'query': '', 'body': sent})
        expect(dialog).not_to_be_visible()
        fixture.strict(ledger, expected, 'complete resource mutation ledger')
        status, draft = http(server.base, 'GET', path + '/draft', token)
        check(status == 200, 'resource draft independent reread failed')
        requested = body['deployment']['container_resources']
        if requested == {'cpu_millis': 0, 'memory_bytes': 0}:
            check('container_resources' not in draft['deployment'], 'inherited defaults must be omitted from the draft')
        else:
            fixture.strict(draft['deployment']['container_resources'], requested, 'persisted tri-state resource values')
        report['evidence'].append({'layer': 'persistence', 'draft_resources': draft['deployment'].get('container_resources'),
                                  'apply': apply, 'request': sent})

    def replacement(previous, cpu, memory):
        fixture.wait(page, server, token, report, dep_id,
            lambda d: any(i.get('state') == 'running' and i['uuid'] != previous['uuid']
                          for i in fixture.current(d)), 'new resource container running')
        document = fixture.ready(page, server, token, report, dep_id, 1)
        item = kernel(document, cpu, memory)
        gone(page, previous['container_id'])
        chat(server, data['key'], data['body']['served_name'])
        return document, item

    initial = fixture.ready(page, server, token, report, dep_id, 1)
    original = kernel(initial, 0, 0)
    review_button = editor('inherit'); expect(review_button).to_be_disabled()
    choose('cpu', 'specify', 1.5); choose('memory', 'specify', 0.25)
    dialog, body, plan = review(1500, 268435456)
    button(dialog, deploy['edit']['confirm']['cancel']).click()
    expect(dialog).not_to_be_visible()
    status, unchanged = http(server.base, 'GET', path + '/draft', token)
    check(status == 200 and not unchanged['deployment'].get('container_resources'), 'cancel wrote resources')
    fixture.strict(ledger, expected, 'cancel sent no write')
    dialog, body, plan = review(1500, 268435456)
    save(dialog, body, plan, 'none')
    current = fixture.ready(page, server, token, report, dep_id, 1)
    same = kernel(current, 0, 0)
    check(same['container_id'] == original['container_id'] and same['uuid'] == original['uuid'],
          'save-only replaced the running resource container')
    drawer = open_detail(page, server, data['body']['name'], deployments)
    select_instance(drawer, deployments, same)
    expect(drawer.get_by_text(labels['actual'], exact=True)).to_be_visible()
    expect(drawer.get_by_text(labels['next'], exact=True)).to_be_visible()
    def values(cpu, memory):
        return labels['values'].replace('{{cpu}}', cpu).replace('{{memory}}', memory)
    expect(drawer.get_by_role('row').filter(has=page.get_by_role('rowheader', name=labels['actual'], exact=True))
           .get_by_role('cell', name=labels['unlimited'], exact=True)).to_be_visible()
    expect(drawer.get_by_text(values(labels['cores'].replace('{{count}}', '1.5'), '0.25 GiB'), exact=True)).to_be_visible()
    # Instance API is the authoritative read model for actual versus pending resources.
    status, detail = http(server.base, 'GET', '/api/v1/instances/' + same['uuid'], token)
    check(status == 200, 'resource instance independent read failed')
    check(not detail.get('resources'), 'save-only changed actual startup snapshot')
    fixture.strict(detail['next_resources'], {'cpu_millis': 1500, 'memory_bytes': 268435456,
        'cpu_source': 'deployment', 'memory_source': 'deployment'}, 'next-start resource snapshot')
    button(drawer.locator('.deployment-detail-actions'), deployments['detail']['restart']['action']).click()
    restart = page.get_by_role('dialog', name=deployments['detail']['restart']['confirmTitle'], exact=True)
    restart.get_by_role('radio', name=deployments['detail']['restart']['strategyAll'], exact=True).check()
    with page.expect_response(lambda r: r.request.method == 'POST' and urlsplit(r.url).path == path + '/restart') as pending:
        button(restart, deployments['detail']['restart']['confirmOk']).click()
    check(pending.value.status == 202,
          f'resource restart HTTP {pending.value.status}: {pending.value.text()}')
    fixture.strict(pending.value.request.post_data_json, {'strategy': 'all'}, 'resource restart wire')
    expected.append({'method': 'POST', 'path': path + '/restart', 'query': '', 'body': {'strategy': 'all'}})
    document, previous = replacement(original, 1500, 268435456)
    for mode, value in (('unlimited', -1), ('inherit', 0)):
        editor('specify' if mode == 'unlimited' else 'unlimited')
        choose('cpu', mode); choose('memory', mode)
        dialog, body, plan = review(value, value)
        save(dialog, body, plan, 'all')
        if plan['restart']:
            document, previous = replacement(previous, 0, 0)
        else:
            document = fixture.ready(page, server, token, report, dep_id, 1)
            kernel(document, 0, 0)
        editor(mode)
        expect(page.get_by_role('button', name=deploy['edit']['review'], exact=True)).to_be_disabled()
    fixture.strict(ledger, expected, 'final resource mutation ledger')
    check(not errors, 'resource browser errors: ' + repr(errors))
    report['resource_requests'] = ledger
    report['resource_observer_sha256'] = digest(ROOT / 'test/e2e/container_resource_observer.py')
    report['resource_case_sha256'] = digest(Path(__file__))
    report['evidence'].extend([{'layer': layer} for layer in ('ui', 'request', 'execution')])
    artifacts.stop_trace(context)
