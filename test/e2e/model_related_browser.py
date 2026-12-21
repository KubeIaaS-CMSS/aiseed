"""Explicit related model deletion after real container shutdown.

Driven by deployment_replicas.py --case related. Running deployments block
deletion; stopped zero-instance deployments require explicit selection.
"""
import json
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect
from local_browser_fixture import ADMIN_PASSWORD, ROOT, digest, http
from platform_token_read_revoke import button, check
from deployment_replica_browser import chat, gone, open_detail
import deployment_replica_fixture as fixture
import deployment_container_fixture as containers


def test_related(page, context, server, artifacts, report, locale, data, token, holder, case):
    directory = ROOT / 'ui/src/i18n/locales' / locale
    models = json.loads((directory / 'models.json').read_text())
    deployments = json.loads((directory / 'deployments.json').read_text())
    context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale)
                            + '); localStorage.setItem("aiseed-model-view", "list");')
    response = context.request.post(server.base + '/api/v1/auth/login',
                                   data={'username': 'admin', 'password': ADMIN_PASSWORD})
    check(response.status == 200, 'related deletion browser login failed')
    for cookie in context.cookies(): artifacts.remember(cookie['value'])
    artifacts.start_trace(context)
    dep_id = data['deployment']['id']; model_id = report['owned_model_id']
    model_name = report['owned_model_name']; dep_name = data['body']['name']
    model_path = containers.MODELS + '/' + str(model_id)
    dep_path = containers.DEPLOYMENTS + '/' + str(dep_id)
    mutations, errors = [], []
    page.on('pageerror', lambda error: errors.append(str(error)))
    page.on('request', lambda request: mutations.append({'method': request.method,
        'path': urlsplit(request.url).path, 'query': urlsplit(request.url).query,
        'body': request.post_data_json if request.post_data else None})
        if request.method in ('POST', 'PUT', 'PATCH', 'DELETE')
        and urlsplit(request.url).path.startswith((containers.MODELS, containers.DEPLOYMENTS)) else None)
    report['last_step'] = 'active deployment deletion protection'
    initial = fixture.ready(page, server, token, report, dep_id, 1)
    chat(server, data['key'], data['body']['served_name'])

    def preview():
        page.goto(server.base + '/models')
        row = page.get_by_role('row').filter(has=page.get_by_role('button', name=model_name, exact=True))
        button(row, models['action']['more']).click()
        menu = page.get_by_role('menu')
        expect(menu).to_be_visible()
        artifacts.write_json('related-menu-aria.json', {'tree': menu.aria_snapshot()})
        with page.expect_response(lambda r: urlsplit(r.url).path == model_path + '/deletion-preview'
                                  and r.request.method == 'GET') as pending:
            menu.get_by_text(models['action']['deleteModel'], exact=True).click()
        check(pending.value.status == 200, 'related deletion preview failed')
        dialog = page.get_by_role('dialog', name=models['delete']['confirm'].replace('{{name}}', model_name), exact=True)
        expect(dialog).to_be_visible()
        expect(dialog.get_by_text(dep_name, exact=True)).to_be_visible()
        return dialog, pending.value.json()

    dialog, active = preview()
    check(active['can_delete'] is False and active['can_delete_with_related'] is False
          and active['eligible_ids'] == [], 'running deployment incorrectly eligible for deletion')
    check(len(active['related_deployments']) == 1
          and active['related_deployments'][0]['id'] == dep_id
          and active['related_deployments'][0]['instance_count'] == 1,
          'preview does not describe the real active instance')
    expect(button(dialog, models['action']['delete'])).to_be_disabled()
    expect(dialog.get_by_role('checkbox')).to_be_disabled()
    button(dialog, models['action']['cancel']).click()
    expect(dialog).not_to_be_visible()
    check(not mutations, 'cancelled protected deletion sent a mutation')
    check(http(server.base, 'GET', model_path, token)[0] == 200
          and http(server.base, 'GET', dep_path, token)[0] == 200, 'protected resources changed')
    for item in fixture.current(initial):
        check(containers.docker_running(item['container_id']) == 'true', 'protected running container changed')

    report['last_step'] = 'real container stop before related deletion'
    drawer = open_detail(page, server, dep_name, deployments)
    button(drawer.locator('.deployment-detail-actions'), deployments['detail']['stop']).click()
    confirmation = page.get_by_role('dialog', name=deployments['detail']['stopConfirm'], exact=True)
    with page.expect_response(lambda r: urlsplit(r.url).path == dep_path + '/stop'
                              and r.request.method == 'POST') as pending:
        button(confirmation, deployments['detail']['stop']).click()
    check(pending.value.status == 200 and pending.value.request.post_data is None, 'stop wire contract differs')
    fixture.wait(page, server, token, report, dep_id,
        lambda d: d.get('desired_state') == 'stopped' and d.get('instances', []) == [],
        'stopped deployment has zero actual instance records')
    for item in fixture.current(initial): gone(page, item['container_id'])

    report['last_step'] = 'explicit related deployment selection'
    dialog, stopped = preview()
    check(stopped['can_delete'] is False and stopped['can_delete_with_related'] is True
          and stopped['eligible_ids'] == [dep_id], 'stopped deployment eligibility differs')
    check(stopped['related_deployments'][0]['instance_count'] == 0
          and stopped['related_deployments'][0]['state'] == 'stopped', 'preview does not prove stopped/zero-instance facts')
    choice = dialog.get_by_role('checkbox')
    expect(choice).not_to_be_checked()
    expect(button(dialog, models['action']['delete'])).to_be_disabled()
    choice.check()
    expect(button(dialog, models['action']['delete'])).to_be_enabled()
    choice.uncheck()
    expect(button(dialog, models['action']['delete'])).to_be_disabled()
    choice.check()
    with page.expect_response(lambda r: urlsplit(r.url).path == model_path
                              and r.request.method == 'DELETE') as pending:
        button(dialog, models['action']['delete']).click()
    deleted = pending.value
    check(deleted.status == 204 and deleted.request.post_data is None, 'related DELETE wire differs')
    check(parse_qs(urlsplit(deleted.url).query) == {'cascade_deployment_ids': [str(dep_id)]},
          'related DELETE did not confirm the exact preview ID')
    expect(dialog).not_to_be_visible()
    check(http(server.base, 'GET', model_path, token)[0] == 404
          and http(server.base, 'GET', dep_path, token)[0] == 404, 'related records remain')
    page.reload()
    expect(page.get_by_role('button', name=model_name, exact=True)).to_have_count(0)
    current_hashes = {str(p.relative_to(fixture.lifecycle.MODEL_DIR)): digest(p)
                      for p in fixture.lifecycle.MODEL_DIR.rglob('*') if p.is_file()}
    fixture.strict(current_hashes, report['fixture_model_file_sha256'], 'registration deletion preserves model bytes')
    fixture.strict(mutations, [
        {'method': 'POST', 'path': dep_path + '/stop', 'query': '', 'body': None},
        {'method': 'DELETE', 'path': model_path, 'query': 'cascade_deployment_ids=' + str(dep_id), 'body': None},
    ], 'complete related-deletion mutation ledger')
    check(not errors, 'related deletion browser errors: ' + repr(errors))
    report['related_deletion'] = {'active_preview': active, 'stopped_preview': stopped,
        'mutations': mutations, 'preserved_file_sha256': current_hashes}
    report['evidence'].extend([{'layer': layer} for layer in ('ui', 'request', 'persistence', 'execution', 'runtime')])
    artifacts.stop_trace(context)
