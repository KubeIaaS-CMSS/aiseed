"""Run: deployment_replicas.py --case assistant-wake --locale en.

Requires the driver's dedicated Docker socket and a real fake-engine container.
Sleep orders prepare lifecycle state; the browser makes both assistant calls.
"""

import json

from playwright.sync_api import expect

import deployment_replica_fixture as fixture
from deployment_sleep_wake import wait_engine
from local_browser_fixture import ROOT, http
from platform_token_read_revoke import check
from tenant_switch_boundary import CONFIGS, TIMEOUT_MS, get_json, login, matches


def test_assistant_wake(page, context, server, artifacts, report, locale, data, token, holder, case):
    labels = json.loads((ROOT / 'ui/src/i18n/locales' / locale / 'ai.json').read_text())
    deployment_id = data['deployment']['id']
    deployment_path = f'/api/v1/deployments/{deployment_id}'
    ask_path, available_path = '/api/v1/ai/ask', '/api/v1/ai/available'
    candidates_path = '/api/v1/ai/deployments'
    name = f"e2e-{report['run_id']}-wake"
    context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ');')
    login(page, server.base, context, artifacts, landing='/settings#integrations', locale=locale)
    initial = fixture.ready(page, server, token, report, deployment_id, 1)
    instance = fixture.current(initial)[0]
    container_id = fixture.docker('inspect', '--format', '{{.Id}}', instance['container_id']).strip()
    report['step'] = 'save the running deployment as the assistant source'
    status, saved = http(server.base, 'POST', CONFIGS, token, {
        'name': name, 'source': 'inference_service', 'deployment_id': deployment_id, 'is_default': True,
    })
    check(status == 201 and type(saved.get('id')) is int, f'cannot prepare an assistant source: HTTP {status}')
    config_id = saved['id']
    report['owned_assistant_config_id'] = config_id

    def open_assistant():
        page.reload(wait_until='domcontentloaded', timeout=TIMEOUT_MS)
        page.get_by_role('button', name=labels['title'], exact=True).click()
        return page.get_by_role('dialog').last

    def ask(panel, question):
        panel.get_by_label(labels['panel']['input'], exact=True).fill(question)
        with page.expect_response(matches('POST', ask_path), timeout=TIMEOUT_MS) as asked:
            panel.get_by_role('button', name=labels['panel']['send'], exact=True).click()
        answer = asked.value
        body = answer.request.post_data_json
        check(body.get('question') == question and not body.get('history')
              and not {'api_key', 'base_url', 'model', 'deployment_id'}.intersection(body),
              'assistant did not send a fresh question through the saved configuration')
        return answer

    try:
        report['step'] = 'verify a held sleep refuses the browser request without waking the engine'
        status, order = http(server.base, 'POST', deployment_path + '/sleep?level=2&mode=wait&wake_on_request=false', token)
        check(status == 200 and order == {'status': 'sleeping', 'level': 2, 'mode': 'wait', 'wake_on_request': False},
              f'held sleep order differed: HTTP {status} {order}')
        asleep = fixture.wait(page, server, token, report, deployment_id,
                              lambda d: d.get('asleep_replicas') == 1 and len(fixture.current(d)) == 1
                              and fixture.current(d)[0].get('sleep_level') == 2, 'one replica in level 2 sleep')
        sleeping_container = fixture.docker('inspect', '--format', '{{.Id}}',
                                            fixture.current(asleep)[0]['container_id']).strip()
        check(sleeping_container == container_id, 'the deployment replaced its container during sleep')
        check(wait_engine(instance['api_port'], True), 'the engine did not report itself asleep')
        available = get_json(context.request, server.base, available_path)
        check(available['available'] is False and available['source'] == 'inference_service'
              and get_json(context.request, server.base, candidates_path)['items'] == [],
              'a held inference service remained available or selectable')
        panel = open_assistant()
        expect(panel.get_by_text(labels['panel']['backend']['unavailable'], exact=True)).to_be_visible()
        denied = ask(panel, name + ' held')
        check(denied.status == 503 and denied.json().get('code') == 'AI_ASSISTANT_DEPLOYMENT_UNAVAILABLE'
              and wait_engine(instance['api_port'], True), 'a held deployment was allowed or woken')
        report['evidence'].append({'layer': 'authorization', 'held_status': denied.status, 'sleep_level': 2})

        report['step'] = 'release the hold and use the browser to actually wake the same engine'
        status, release = http(server.base, 'POST', deployment_path + '/wake-on-request', token)
        check(status == 200 and release == {'released': [instance['uuid']]},
              f'hold release affected an unexpected replica: HTTP {status} {release}')
        configs = get_json(context.request, server.base, CONFIGS)['items']
        candidates = get_json(context.request, server.base, candidates_path)['items']
        check(len(configs) == 1 and configs[0]['id'] == config_id and configs[0]['deployment_id'] == deployment_id
              and len(candidates) == 1 and candidates[0]['deployment_id'] == deployment_id
              and candidates[0]['sleeping'] is True and candidates[0]['wakes_on_request'] is True,
              'the saved binding or wakeable candidate did not persist')
        report['evidence'].append({'layer': 'persistence', 'config_id': config_id, 'deployment_id': deployment_id})
        panel = open_assistant()
        expect(panel.get_by_text(labels['panel']['backend']['inference_service'], exact=True)).to_be_visible()
        check(wait_engine(instance['api_port'], True), 'releasing a hold woke the engine before any request')
        answered = ask(panel, name + ' wake')
        expect(panel.get_by_text('hello from fake-engine', exact=True)).to_be_visible(timeout=30_000)
        stream = answered.text()
        check(answered.status == 200 and 'event: done\n' in stream and 'event: error\n' not in stream,
              'the browser request did not complete through the awoken engine')
        ready = fixture.ready(page, server, token, report, deployment_id, 1)
        awake_container = fixture.docker('inspect', '--format', '{{.Id}}',
                                         fixture.current(ready)[0]['container_id']).strip()
        check(awake_container == container_id, 'the deployment replaced its container during wake')
        check(wait_engine(instance['api_port'], False) is False, 'the request did not wake the engine')
        report['evidence'].extend([{'layer': 'request', 'held_status': 503, 'wake_status': 200},
                                   {'layer': 'execution', 'container_reused': True, 'engine_awake': True},
                                   {'layer': 'ui', 'held_unavailable': True, 'answered_after_wake': True}])
    finally:
        status, _ = http(server.base, 'DELETE', f'{CONFIGS}/{config_id}', token)
        check(status == 200 and not any(row['id'] == config_id for row in get_json(context.request, server.base, CONFIGS)['items']),
              'owned assistant wake configuration remains')
        report.pop('owned_assistant_config_id')
