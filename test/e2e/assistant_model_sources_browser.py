"""Exercise both directions of the assistant model source switch."""

from contextlib import closing
import json
import re
import secrets
import time

from playwright.sync_api import expect

import deployment_replica_fixture as fixture
from assistant_fixture import AssistantEndpoint
from deployment_replica_browser import gone
from local_browser_fixture import ROOT, http
from platform_token_read_revoke import check
from tenant_switch_boundary import (
    CONFIGS, SWITCH, TIMEOUT_MS, create_second_tenant, get_json, login, matches,
)


def verify_no_disclosure(page, server_log, log_offset, responses, credentials, engine_port):
    # Compare inside Chrome and return only a verdict, never storage contents.
    endpoint = rf'(?:127\.0\.0\.1|localhost|\[::1\]):{engine_port}(?!\d)'
    forbidden = [re.escape(value) for value in credentials] + [endpoint]
    storage = page.evaluate("""async (patterns) => {
        const contains = (value) => patterns.some((pattern) => new RegExp(pattern).test(JSON.stringify(value)));
        const result = {
            localStorage: !contains(Object.entries(localStorage)),
            sessionStorage: !contains(Object.entries(sessionStorage)),
            indexedDB: true,
        };
        const request = (operation) => new Promise((resolve, reject) => {
            operation.onsuccess = () => resolve(operation.result);
            operation.onerror = () => reject(operation.error);
        });
        for (const {name} of await indexedDB.databases()) {
            const db = await request(indexedDB.open(name));
            try {
                for (const store of db.objectStoreNames) {
                    const rows = await request(db.transaction(store).objectStore(store).getAll());
                    if (contains(rows)) result.indexedDB = false;
                }
            } finally {
                db.close();
            }
        }
        return result;
    }""", forbidden)
    check(all(storage.values()), "assistant credentials or internal endpoint were persisted in browser storage")
    check(not any(re.search(pattern, response) for response in responses for pattern in forbidden),
          "assistant response disclosed credentials or the internal endpoint")
    with server_log.open("rb") as log:
        log.seek(log_offset)
        emitted = log.read().decode(errors="replace")
    check(not any(value in emitted for value in credentials), "server log contained an assistant credential")
    # The complete server log can contain endpoint details for node/runtime
    # operations. In the window under test only assistant log entries apply.
    check(not any(re.search(endpoint, line) for line in emitted.splitlines()
                  if re.search(r'\b(?:assistant|aihelper)\b|/api/v1/ai/', line, re.IGNORECASE)),
          "assistant server log contained the internal endpoint")
    return {"layer": "authorization", "response_disclosure_absent": True,
            "credential_in_server_log_absent": True, "internal_endpoint_in_assistant_log_absent": True,
            "browser_storage_disclosure_absent": sorted(storage)}


def test_assistant_sources(page, context, server, artifacts, report, locale, data, token, holder, case):
    settings = json.loads((ROOT / 'ui/src/i18n/locales' / locale / 'settings.json').read_text())
    assistant = json.loads((ROOT / 'ui/src/i18n/locales' / locale / 'ai.json').read_text())
    labels, common = settings['ai'], settings['common']
    settings_path = '/settings#integrations'
    candidates_path = '/api/v1/ai/deployments'
    available_path = '/api/v1/ai/available'
    ask_path = '/api/v1/ai/ask'
    deployment = data['deployment']['id']
    name, served = data['body']['name'], data['body']['served_name']
    disclosure_fields = {'api_key', 'proxy_url', 'api_port', 'port', 'internal_url', 'endpoint'}
    config_name = f"e2e-{report['run_id']}-source"
    report['owned_assistant_config_name'] = config_name
    key = 'sk-e2e-' + secrets.token_hex(12)
    unsaved_key = 'sk-e2e-' + secrets.token_hex(12)
    for credential in (key, unsaved_key):
        artifacts.remember(credential)

    def provision_config():
        response = context.request.post(server.base + CONFIGS, timeout=TIMEOUT_MS, data={
            'name': config_name, 'source': 'external', 'preset': 'custom',
            'base_url': 'https://example.invalid/v1', 'model': 'external-fixture',
            'api_key': key, 'is_default': True,
        })
        check(response.status == 201, f'external fixture HTTP {response.status}')
        return response.json()['id']

    def remove_config(client):
        rows = get_json(client, server.base, CONFIGS)['items']
        for row in rows:
            if row['name'] == config_name:
                removed = client.delete(f"{server.base}{CONFIGS}/{row['id']}", timeout=TIMEOUT_MS)
                check(removed.status == 200, 'owned assistant configuration could not be deleted')
        check(not any(row['name'] == config_name for row in get_json(client, server.base, CONFIGS)['items']),
              'owned assistant configuration remains')

    def assert_unavailable(reason):
        availability = get_json(context.request, server.base, available_path)
        check(availability['available'] is False and availability['source'] == 'inference_service',
              f'{reason}: the assistant became available or selected another source')
        page.reload(wait_until='domcontentloaded', timeout=TIMEOUT_MS)
        page.get_by_role('button', name=assistant['title'], exact=True).click()
        panel = page.get_by_role('dialog').last
        expect(panel.get_by_text(assistant['panel']['backend']['unavailable'], exact=True)).to_be_visible()
        blocked_question = f'{config_name} {reason}'
        panel.get_by_label(assistant['panel']['input'], exact=True).fill(blocked_question)
        with page.expect_response(matches('POST', ask_path), timeout=TIMEOUT_MS) as asking:
            panel.get_by_role('button', name=assistant['panel']['send'], exact=True).click()
        failed = asking.value
        check(failed.request.post_data_json.get('question') == blocked_question and failed.status == 503
              and failed.json().get('code') == 'AI_ASSISTANT_DEPLOYMENT_UNAVAILABLE',
              f'{reason}: browser ask did not receive the stable unavailable error')
        report['evidence'].append({'layer': 'ui', 'unavailable_reason': reason, 'ask_status': failed.status,
                                   'selected_source': availability['source']})

    context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ');')
    login(page, server.base, context, artifacts, landing=settings_path, locale=locale)
    server_log = server.work / 'server.log'
    log_offset = server_log.stat().st_size
    try:
        config_id = provision_config()
        report['owned_assistant_config_id'] = config_id
        initial = fixture.ready(page, server, token, report, deployment, 1)
        engine_port = int(fixture.current(initial)[0]['api_port'])
        check(0 < engine_port < 65536, 'fixture did not report an engine port')
        report['step'] = 'edit external assistant configuration in integrations'
        page.reload(wait_until='domcontentloaded', timeout=TIMEOUT_MS)
        row = page.get_by_role('row').filter(has_text=config_name)
        expect(row.get_by_text(labels['sourceExternal'], exact=True)).to_be_visible()
        row.get_by_role('button', name=common['edit'], exact=True).click()
        dialog = page.get_by_role('dialog')
        dialog.get_by_label(labels['upstreamKey'], exact=True).fill(unsaved_key)
        with page.expect_response(matches('GET', candidates_path), timeout=TIMEOUT_MS) as loading:
            dialog.get_by_role('combobox', name=labels['source'], exact=True).select_option('inference_service')
        candidates = loading.value
        check(candidates.status == 200, 'inference candidates could not be read')
        rows = candidates.json()['items']
        candidate_document = json.dumps(rows)
        check(len(rows) == 1 and rows[0]['deployment_id'] == deployment and rows[0]['served_name'] == served
              and not (disclosure_fields | {'base_url'}).intersection(rows[0]), 'candidate list differs from the ready deployment')
        expect(dialog.get_by_label(labels['upstreamKey'], exact=True)).to_have_count(0)
        dialog.get_by_role('combobox', name=labels['deployment'], exact=True).select_option(label=f'{name} · {served}')
        with page.expect_response(matches('PATCH', f'{CONFIGS}/{config_id}'), timeout=TIMEOUT_MS) as saving:
            dialog.get_by_role('button', name=common['save'], exact=True).click()
        saved = saving.value
        expected = {'source': 'inference_service', 'deployment_id': deployment, 'name': config_name, 'is_default': True}
        check(saved.status == 200 and saved.request.post_data_json == expected, 'internal source write contract differs')
        report['evidence'].append({'layer': 'request', 'candidate': rows[0], 'saved': expected})

        page.reload(wait_until='domcontentloaded', timeout=TIMEOUT_MS)
        expect(row.get_by_text(labels['sourceInferenceService'], exact=True)).to_be_visible()
        configs = get_json(context.request, server.base, CONFIGS)['items']
        check(len(configs) == 1 and configs[0]['id'] == config_id and configs[0]['deployment_id'] == deployment
              and configs[0]['source'] == 'inference_service' and not disclosure_fields.intersection(configs[0])
              and configs[0]['base_url'] == '' and configs[0]['model'] == '' and configs[0]['proxy_mode'] == '',
              'stored internal source exposed or retained external configuration')
        report['evidence'].append({'layer': 'persistence', 'configuration': configs[0]})

        report['step'] = 'read the assistant and ask through the browser'
        page.get_by_role('button', name=assistant['title'], exact=True).click()
        panel = page.get_by_role('dialog').last
        expect(panel.get_by_text(assistant['panel']['backend']['inference_service'], exact=True)).to_be_visible()
        expect(panel.get_by_text(name, exact=True)).to_be_visible()
        question = config_name + ' answer'
        panel.get_by_label(assistant['panel']['input'], exact=True).fill(question)
        with page.expect_response(matches('POST', ask_path), timeout=TIMEOUT_MS) as asking:
            panel.get_by_role('button', name=assistant['panel']['send'], exact=True).click()
        reply = asking.value
        check(reply.status == 200 and reply.request.post_data_json.get('question') == question
              and not {'api_key', 'base_url', 'model', 'deployment_id'}.intersection(reply.request.post_data_json),
              'browser ask did not use the saved configuration')
        expect(panel.get_by_text('hello from fake-engine', exact=True)).to_be_visible()
        stream = reply.text()
        check('event: done\n' in stream and 'event: error\n' not in stream, 'engine completion did not finish')
        internal_responses = [candidate_document, json.dumps(configs), stream]
        verify_no_disclosure(page, server_log, log_offset, internal_responses, (key, unsaved_key), engine_port)
        report['evidence'].append({'layer': 'runtime', 'deployment_id': deployment, 'browser_stream_completed': True})

        report['step'] = 'verify a different tenant cannot pick or bind the deployment'
        peer_id = create_second_tenant(context.request, server.base, config_name.lower() + '-peer', artifacts)
        with closing(page.context.browser.new_context(locale=locale, timezone_id='UTC')) as peer:
            peer.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ');')
            peer_page = peer.new_page()
            login(peer_page, server.base, peer, artifacts, landing=settings_path, locale=locale)
            switched = peer.request.post(server.base + SWITCH, timeout=TIMEOUT_MS, data={'tenant_id': peer_id})
            check(switched.status == 200 and switched.json()['tenant_id'] == peer_id, 'could not enter peer tenant')
            artifacts.remember(switched.json()['token'])
            try:
                peer_page.reload(wait_until='domcontentloaded', timeout=TIMEOUT_MS)
                expect(peer_page.get_by_text(labels['empty'], exact=True)).to_be_visible()
                peer_page.get_by_role('button', name=common['add'], exact=True).click()
                other = peer_page.get_by_role('dialog')
                with peer_page.expect_response(matches('GET', candidates_path), timeout=TIMEOUT_MS) as loading:
                    other.get_by_role('combobox', name=labels['source'], exact=True).select_option('inference_service')
                check(loading.value.status == 200 and loading.value.json()['items'] == [], 'peer saw a foreign candidate')
                picker = other.get_by_role('combobox', name=labels['deployment'], exact=True)
                expect(picker).to_be_visible()
                expect(picker.locator('option:checked')).to_have_text(labels['deploymentsEmpty'])
                expect(other.get_by_role('button', name=common['add'], exact=True)).to_be_disabled()
                denied = peer.request.post(server.base + CONFIGS, timeout=TIMEOUT_MS, data=expected)
                check(denied.status == 404
                      and get_json(peer.request, server.base, CONFIGS)['items'] == [], 'peer could bind foreign deployment')
                report['evidence'].append({'layer': 'authorization', 'peer_candidates': 0, 'peer_write_status': 404})
            finally:
                remove_config(peer.request)

        report['step'] = 'withdraw chat capability while the original container is still running'
        model_path = f"/api/v1/models/{data['body']['model_id']}"
        model = get_json(context.request, server.base, model_path)
        original_operations = model['operations']
        check(any(op['type'] == 'openai.chat' for op in original_operations), 'fixture model has no chat capability')
        nonchat = [{'type': 'openai.embeddings'}]
        status, changed = http(server.base, 'PATCH', f'{model_path}/inference-config', token, {
            'operations': nonchat, 'input_modalities': model['input_modalities'],
        })
        check(status == 200 and [op['type'] for op in changed['operations']] == ['openai.embeddings'],
              'could not arrange a model that no longer supports chat')
        changed = get_json(context.request, server.base, model_path)
        check([op['type'] for op in changed['operations']] == ['openai.embeddings']
              and get_json(context.request, server.base, candidates_path)['items'] == [],
              'capability removal did not persist or the deployment remained selectable')
        still_running = fixture.ready(page, server, token, report, deployment, 1)
        check(fixture.current(still_running)[0]['container_id'] == fixture.current(initial)[0]['container_id'],
              'capability withdrawal was confounded by a replacement container')
        assert_unavailable('chat capability withdrawn')
        status, _ = http(server.base, 'PATCH', f'{model_path}/inference-config', token, {
            'operations': original_operations, 'input_modalities': model['input_modalities'],
        })
        check(status == 200 and get_json(context.request, server.base, available_path)['available'] is True,
              'restoring the chat capability did not recover the existing configuration')
        report['evidence'].append({'layer': 'authorization', 'candidate_removed_on_capability_withdrawal': True,
                                   'same_container': True, 'capability_restored': True})

        report['step'] = 'stop the deployment and verify existing assistant fails closed'
        deployment_path = f'/api/v1/deployments/{deployment}'
        status, _ = http(server.base, 'POST', f'{deployment_path}/stop', token)
        check(status == 200, 'could not arrange a stopped deployment')
        fixture.wait(page, server, token, report, deployment,
                     lambda d: d.get('desired_state') == 'stopped' and d.get('instances', []) == [],
                     'stopped assistant deployment reconciles to zero instances')
        for instance in fixture.current(initial):
            gone(page, instance['container_id'])
        report['evidence'].append({'layer': 'execution', 'stopped_container_removed': True})
        assert_unavailable('deployment stopped')

        report['step'] = 'delete the stopped deployment and verify the binding never falls back'
        status, deleted = http(server.base, 'DELETE', deployment_path, token)
        check(status == 202 and deleted == {'status': 'deleting'}, 'ordinary deletion was not accepted')
        deadline = time.monotonic() + 40
        while time.monotonic() < deadline:
            status, _ = http(server.base, 'GET', deployment_path, token)
            if status == 404:
                break
            check(status == 200, f'unexpected read during reconciliation: HTTP {status}')
            page.wait_for_timeout(100)
        check(status == 404, 'deleted deployment was still readable after reconciliation')
        configs = get_json(context.request, server.base, CONFIGS)['items']
        check(len(configs) == 1 and configs[0]['id'] == config_id and configs[0]['deployment_id'] == deployment
              and configs[0]['source'] == 'inference_service' and not configs[0].get('deployment_name'),
              'deletion removed, redirected, or exposed stale details for the existing assistant configuration')
        report['evidence'].append({'layer': 'persistence', 'deleted_deployment_status': status,
                                   'saved_binding': configs[0]['deployment_id']})
        assert_unavailable('deployment deleted')

        report['step'] = 'switch back to external and verify a new outbound conversation'
        external_question = config_name + ' external answer'
        external_key = 'sk-e2e-' + secrets.token_hex(12)
        artifacts.remember(external_key)
        with AssistantEndpoint(api_key=external_key, direct_question=external_question) as external:
            page.reload(wait_until='domcontentloaded', timeout=TIMEOUT_MS)
            row.get_by_role('button', name=common['edit'], exact=True).click()
            dialog = page.get_by_role('dialog')
            dialog.get_by_role('combobox', name=labels['source'], exact=True).select_option('external')
            dialog.locator('.ant-select-selector').first.click()
            page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter(
                has_text=re.compile(r'^' + re.escape(labels['presetName']['custom']) + r'$')).click()
            dialog.get_by_label(labels['baseUrl'], exact=True).fill(external.base + '/v1')
            dialog.get_by_label(labels['model'], exact=True).fill(external.model)
            dialog.get_by_label(labels['upstreamKey'], exact=True).fill(external_key)
            with page.expect_response(matches('PATCH', f'{CONFIGS}/{config_id}'), timeout=TIMEOUT_MS) as saving:
                dialog.get_by_role('button', name=common['save'], exact=True).click()
            saved = saving.value
            body = saved.request.post_data_json
            check(saved.status == 200 and body.get('source') == 'external' and body.get('preset') == 'custom'
                  and body.get('base_url') == external.base + '/v1' and body.get('model') == external.model
                  and body.get('api_key') == external_key and 'deployment_id' not in body,
                  'switch back to external did not send the external source fields')
            page.reload(wait_until='domcontentloaded', timeout=TIMEOUT_MS)
            expect(row.get_by_text(labels['sourceExternal'], exact=True)).to_be_visible()
            configs = get_json(context.request, server.base, CONFIGS)['items']
            check(len(configs) == 1 and configs[0]['id'] == config_id and configs[0]['source'] == 'external'
                  and not configs[0].get('deployment_id') and configs[0]['base_url'] == external.base + '/v1'
                  and configs[0]['model'] == external.model and 'api_key' not in configs[0],
                  'external source did not persist independently of the deployment')
            page.get_by_role('button', name=assistant['title'], exact=True).click()
            panel = page.get_by_role('dialog').last
            expect(panel.get_by_text(assistant['panel']['backend']['external'], exact=True)).to_be_visible()
            panel.get_by_label(assistant['panel']['input'], exact=True).fill(external_question)
            with page.expect_response(matches('POST', ask_path), timeout=TIMEOUT_MS) as asking:
                panel.get_by_role('button', name=assistant['panel']['send'], exact=True).click()
            reply = asking.value
            expect(panel.get_by_text('External model answered: ' + external_question, exact=True)).to_be_visible()
            stream = reply.text()
            check(reply.status == 200 and 'event: done\n' in stream and 'event: error\n' not in stream,
                  'restored external source did not complete the stream')
            requests = external.snapshot()['requests']
            check(len(requests) == 1 and requests[0]['kind'] == 'direct' and not requests[0]['errors']
                  and requests[0]['authorization'] == f'Bearer {external_key}',
                  'outbound model did not receive exactly one authorized request for the new question')
            report['evidence'].append(verify_no_disclosure(page, server_log, log_offset,
                internal_responses + [json.dumps(configs), stream], (key, unsaved_key, external_key), engine_port))
            report['evidence'].extend([{'layer': 'persistence', 'external_restored': True, 'config_id': config_id},
                                       {'layer': 'runtime', 'external_stream_completed': True, 'outbound_requests': 1}])
    finally:
        remove_config(context.request)
        report.pop('owned_assistant_config_id', None)
