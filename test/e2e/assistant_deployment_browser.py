"""Assistant confirmation cards through real reconciliation and dedicated Docker.

Run through deployment_replicas.py --case assistant. Only the external LLM
and GPU discovery facts are fixtures; management, WS, containers and gateway
requests are real. This does not validate real GPU computation.
"""
import json
import time
from urllib.parse import quote, urlsplit

from playwright.sync_api import expect
from assistant_changes_browser import ChangeEndpoint, fixture_selftest
from local_browser_fixture import ADMIN_PASSWORD, ROOT, http
from platform_token_read_revoke import check
import deployment_container_fixture as containers
import deployment_replica_fixture as fixture
from deployment_replica_browser import chat, gone


def test_assistant(page, context, server, artifacts, report, locale, data, token, holder, case):
    endpoint = ChangeEndpoint()
    artifacts.remember(endpoint.key)
    report['assistant_fixture_negative_cases'] = fixture_selftest()
    primary = None
    cleanup_errors = []
    try:
        endpoint.start()
        name = 'e2e-' + report['run_id'] + '-assistant'
        report['owned_assistant_config_name'] = name
        status, config = http(server.base, 'POST', '/api/v1/ai/configs', token,
            {'name': name, 'preset': 'custom', 'base_url': endpoint.base,
             'model': endpoint.model, 'api_key': endpoint.key, 'is_default': True})
        if status == 201:
            report['owned_assistant_config_id'] = config['id']
        check(status == 201, 'assistant model configuration failed')
        labels = json.loads((ROOT / 'ui/src/i18n/locales' / locale / 'ai.json').read_text())
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ');')
        check(context.request.post(server.base + '/api/v1/auth/login', data={
            'username': 'admin', 'password': ADMIN_PASSWORD}).status == 200, 'assistant browser login failed')
        for cookie in context.cookies():
            artifacts.remember(cookie['value'])
        artifacts.start_trace(context)
        errors, ledger = [], []
        page.on('pageerror', lambda error: errors.append(str(error)))
        page.on('console', lambda message: errors.append(message.text) if message.type == 'error' else None)
        page.on('response', lambda response: errors.append(str(response.status) + ' ' + response.url)
            if '/api/' in urlsplit(response.url).path and response.status >= 400 else None)
        def recorded(request):
            path = urlsplit(request.url).path
            if request.method == 'POST' and (path == '/api/v1/ai/ask'
                    or path.startswith('/api/v1/ai/changes/')):
                ledger.append({'method': request.method, 'path': path, 'body': request.post_data_json})
        page.on('request', recorded)
        page.goto(server.base + '/deployments')
        page.get_by_role('button', name=labels['title'], exact=True).click()
        panel = page.get_by_role('dialog').last
        expected_ledger = []
        dep_id = data['deployment']['id']
        initial = fixture.ready(page, server, token, report, dep_id, 1)
        first = fixture.current(initial)[0]

        def ask(label, mode, action, expected):
            report['step'] = 'assistant ' + label
            if expected_ledger:
                panel.get_by_role('button', name=labels['panel']['newThread'], exact=True).click()
            panel.get_by_role('combobox', name=labels['changes']['permission'], exact=True).click()
            page.get_by_role('option', name=labels['changes']['modes'][mode], exact=True).click()
            question = 'e2e-' + report['run_id'] + '-' + label
            endpoint.plans[question] = [action]
            before = len(endpoint.requests)
            panel.get_by_label(labels['panel']['input'], exact=True).fill(question)
            with page.expect_response(lambda r: urlsplit(r.url).path == '/api/v1/ai/ask'
                                      and r.request.method == 'POST') as pending:
                panel.get_by_role('button', name=labels['panel']['send'], exact=True).click()
            response = pending.value
            check(response.status == 200, 'assistant ask failed')
            body = response.request.post_data_json
            check(body.get('question') == question and body.get('permission_mode') == mode
                  and body.get('task') == 'ask' and not body.get('history'), 'assistant ask request differs')
            expected_ledger.append({'method': 'POST', 'path': '/api/v1/ai/ask', 'body': body})
            stream = response.body().decode()
            artifacts.write_json(label + '-assistant-stream.json', {'stream': stream})
            expect(panel.get_by_text('Observed change result: ' + expected, exact=True)).to_be_visible()
            observed = endpoint.requests[before:]
            check(len(observed) == 2 and [r['kind'] for r in observed] == ['call', 'final']
                  and observed[-1]['result']['status'] == expected, 'LLM tool/result rounds differ')
            snapshots = [json.loads(block.split('data: ', 1)[1])['cards']
                for block in stream.split('\n\n') if block.startswith('event: changes\n')]
            check(not snapshots or all(s == snapshots[0] for s in snapshots), 'assistant card changed mid-stream')
            cards = snapshots[-1] if snapshots else []
            if expected == 'denied':
                check(cards == [], 'read-only mode produced an execution card')
                card = None
            else:
                check(len(cards) == 1 and cards[0]['status'] == expected, 'assistant card status differs')
                card = cards[0]
                check(len(card['actions']) == 1, 'assistant action count differs')
                actual = card['actions'][0]
                fixture.strict({key: actual[key] for key in ('method', 'path', 'reason')},
                              {key: action[key] for key in ('method', 'path', 'reason')}, 'exact saved action')
                fixture.strict(json.loads(actual.get('body_json', 'null')), action.get('body'), 'exact saved body')
                section = panel.get_by_role('region', name=labels['changes']['title'], exact=True)
                expect(section.get_by_role('status')).to_have_text(labels['changes']['status'][expected])
            fixture.strict(ledger, expected_ledger, 'complete assistant browser request ledger')
            report['evidence'].append({'layer': 'request', 'case': label, 'mode': mode,
                                       'ask': body, 'card': card})
            return card

        def decide(card, decision, expected):
            path = '/api/v1/ai/changes/' + card['id'] + '/decision'
            section = panel.get_by_role('region', name=labels['changes']['title'], exact=True)
            control = section.get_by_role('button', name=labels['changes'][decision], exact=True)
            control.focus()
            with page.expect_response(lambda r: urlsplit(r.url).path == path and r.request.method == 'POST') as pending:
                page.keyboard.press('Enter')
            response = pending.value
            check(response.status == 200 and response.request.post_data_json == {'decision': decision},
                  'assistant decision request differs')
            result = response.json()
            check(result['status'] == expected, 'assistant decision result differs')
            expect(section.get_by_role('status')).to_have_text(labels['changes']['status'][expected])
            expected_ledger.append({'method': 'POST', 'path': path, 'body': {'decision': decision}})
            fixture.strict(ledger, expected_ledger, 'exact assistant decision ledger')
            replay = context.request.post(server.base + path, data={'decision': decision})
            check(replay.status == 409 and replay.json()['code'] == 'AI_CHANGE_UNAVAILABLE',
                  'consumed deployment approval can be replayed')
            report['evidence'].append({'layer': 'request', 'decision': result, 'replay_status': replay.status})
            return result

        def action(method, path, body=None):
            value = {'method': method, 'path': path, 'reason': 'Change only this run-owned deployment'}
            if body is not None:
                value['body'] = body
            return value

        def success(card, status):
            results = card['results']
            check(len(results) == 1 and results[0]['status'] == 'done'
                  and results[0]['http_status'] == status
                  and set(results[0]) <= {'status', 'http_status', 'body_json'}, 'business result differs')
            if 'body_json' in results[0]:
                json.loads(results[0]['body_json'])

        def stopped(previous):
            document = fixture.wait(page, server, token, report, dep_id,
                lambda d: d.get('desired_state') == 'stopped' and d.get('instances', []) == [],
                'assistant stop reconciles to zero instance records')
            for instance in fixture.current(previous):
                gone(page, instance['container_id'])
            report['evidence'].append({'layer': 'execution', 'stopped': document,
                                       'removed_container_ids': [i['container_id'] for i in fixture.current(previous)]})

        stop = action('POST', f'/api/v1/deployments/{dep_id}/stop')
        ask('read-only-stop', 'read_only', stop, 'denied')
        stayed = fixture.ready(page, server, token, report, dep_id, 1)
        check(fixture.current(stayed)[0]['uuid'] == first['uuid'], 'read-only stop changed the running instance')
        card = ask('ignored-stop', 'confirm', stop, 'pending')
        decide(card, 'ignore', 'ignored')
        stayed = fixture.ready(page, server, token, report, dep_id, 1)
        check(fixture.current(stayed)[0]['uuid'] == first['uuid'], 'ignored stop changed the running instance')
        card = ask('confirmed-stop', 'confirm', stop, 'pending')
        check(fixture.current(fixture.ready(page, server, token, report, dep_id, 1))[0]['uuid'] == first['uuid'],
              'pending stop executed before confirmation')
        result = decide(card, 'confirm', 'done')
        success(result, 200)
        stopped(initial)
        ask('automatic-start', 'auto_reversible', action('POST', f'/api/v1/deployments/{dep_id}/start'), 'done')
        started = fixture.ready(page, server, token, report, dep_id, 1)
        check(fixture.current(started)[0]['uuid'] != first['uuid'], 'restart did not create a fresh instance')
        ask('scale-up', 'auto_reversible', action('PUT', f'/api/v1/deployments/{dep_id}/replicas', {'replicas': 2}), 'done')
        grown = fixture.ready(page, server, token, report, dep_id, 2)
        report['evidence'].append({'layer': 'runtime', 'scaled': grown,
                                   'chat': chat(server, data['key'], data['body']['served_name'])})
        ask('stop-before-recreate', 'auto_reversible', stop, 'done')
        stopped(grown)
        deleted = ask('delete-owned', 'auto_all', action('DELETE', f'/api/v1/deployments/{dep_id}'), 'done')
        success(deleted, 202)
        fixture.strict(json.loads(deleted['results'][0]['body_json']), {'status': 'deleting'}, 'delete acceptance')
        deadline = time.monotonic() + 30
        while True:
            status, document = http(server.base, 'GET', f'/api/v1/deployments/{dep_id}', token)
            if status == 404:
                break
            check(status == 200 and time.monotonic() < deadline, 'accepted deletion did not reconcile to absence')
            page.wait_for_timeout(100)
        # Clear ownership only after independent absence. The same exact name
        # lets the outer cleanup recover a create whose response is lost.
        report.pop('owned_deployment_id')
        create_body = json.loads(json.dumps(data['body']))
        # Environment dictionaries are deliberately forbidden in assistant
        # requests. This creation uses engine defaults and no secret-bearing fields.
        del create_body['container_overrides']['env']
        create = action('POST', containers.DEPLOYMENTS, create_body)
        card = ask('create-owned', 'confirm', create, 'pending')
        status, listed = http(server.base, 'GET', containers.DEPLOYMENTS + '?q=' + quote(data['body']['name']), token)
        check(status == 200 and listed['items'] == [], 'pending create already persisted')
        created = decide(card, 'confirm', 'done')
        success(created, 201)
        status, listed = http(server.base, 'GET', containers.DEPLOYMENTS + '?q=' + quote(data['body']['name']), token)
        check(status == 200 and len(listed['items']) == 1 and listed['items'][0]['name'] == data['body']['name'],
              'assistant creation not independently persisted')
        new_id = listed['items'][0]['id']
        report['owned_deployment_id'] = new_id
        check(new_id != dep_id, 'new deployment reused the deleted identity')
        recreated = fixture.ready(page, server, token, report, new_id, 1)
        report['evidence'].append({'layer': 'runtime', 'recreated': recreated,
                                   'chat': chat(server, data['key'], data['body']['served_name'])})
        page.reload()
        row = page.get_by_role('row').filter(has_text=data['body']['name'])
        expect(row).to_have_count(1)
        row.get_by_role('button', name=data['body']['name'], exact=True).click()
        expect(page.get_by_role('dialog').last.get_by_text(data['body']['name'], exact=True).first).to_be_visible()
        fixture.ready(page, server, token, report, new_id, 1)
        check(errors == [] and endpoint.errors == [], 'browser or LLM fixture errors occurred')
        report['assistant_request_ledger'] = ledger
        report['evidence'].extend([{'layer': 'ui', 'modes': ['read_only', 'confirm', 'auto_reversible', 'auto_all'],
                                   'keyboard_decisions': True},
                                  {'layer': 'persistence', 'created_deployment_id': new_id, 'reload': True}])
    except Exception as error:
        primary = error
    finally:
        def cleanup(kind, operation):
            try:
                operation()
                report.setdefault('assistant_cleanup', []).append({'kind': kind, 'ok': True})
            except Exception as error:
                cleanup_errors.append(error)
                report.setdefault('assistant_cleanup', []).append({'kind': kind, 'ok': False, 'error': str(error)})
                report.setdefault('remaining_resources', []).append({'kind': kind, 'state': str(error)})
        def remove_config():
            status, inventory = http(server.base, 'GET', '/api/v1/ai/configs', token)
            check(status == 200, 'assistant config inventory failed')
            owned = [row for row in inventory['items'] if row['name'] == report.get('owned_assistant_config_name')]
            check(len(owned) <= 1, 'ambiguous assistant configuration ownership')
            for row in owned:
                status, result = http(server.base, 'DELETE', '/api/v1/ai/configs/' + str(row['id']), token)
                check(status == 200 and result == {'status': 'deleted'}, 'assistant config cleanup failed')
            status, inventory = http(server.base, 'GET', '/api/v1/ai/configs', token)
            check(status == 200 and not any(row['name'] == report.get('owned_assistant_config_name')
                  for row in inventory['items']), 'assistant configuration remains')
            report.pop('owned_assistant_config_id', None)
        cleanup('assistant-configuration', remove_config)
        if endpoint.server is not None:
            cleanup('LLM-fixture', endpoint.stop)
    failures = ([primary] if primary else []) + cleanup_errors
    if failures:
        raise ExceptionGroup('assistant deployment verification failed', failures)
