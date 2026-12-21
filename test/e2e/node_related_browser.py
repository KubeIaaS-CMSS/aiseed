"""Node deletion with an explicitly selected stopped deployment.

Driven by deployment_replicas.py --case node-related, with a real agent and
dedicated Docker daemon. Force removes management records; no SSH uninstall
or real GPU computation is claimed.
"""
import json
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect
from local_browser_fixture import ADMIN_PASSWORD, ROOT, digest, http
from platform_token_read_revoke import button, check
from deployment_replica_browser import chat, gone, open_detail
import deployment_replica_fixture as fixture
import deployment_container_fixture as containers


def test_node_related(page, context, server, artifacts, report, locale, data, token, holder, case):
    texts = ROOT / 'ui/src/i18n/locales' / locale
    nodes = json.loads((texts / 'nodes.json').read_text())
    models = json.loads((texts / 'models.json').read_text())
    deployments = json.loads((texts / 'deployments.json').read_text())
    context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(locale) + ');')
    login = context.request.post(server.base + '/api/v1/auth/login',
                                 data={'username': 'admin', 'password': ADMIN_PASSWORD})
    check(login.status == 200, 'node related deletion browser login failed')
    for cookie in context.cookies(): artifacts.remember(cookie['value'])
    artifacts.start_trace(context)
    dep_id = data['deployment']['id']; dep_name = data['body']['name']
    node_uuid = report['owned_node_uuid']; node_name = report['owned_node_name']
    node_path = containers.NODES + '/' + node_uuid
    dep_path = containers.DEPLOYMENTS + '/' + str(dep_id)
    model_path = containers.MODELS + '/' + str(report['owned_model_id'])
    mutations, errors = [], []
    page.on('pageerror', lambda error: errors.append(str(error)))
    page.on('console', lambda message: errors.append('console: ' + message.text)
            if message.type == 'error' else None)
    page.on('response', lambda response: errors.append('HTTP ' + str(response.status) + ' ' + response.url)
            if urlsplit(response.url).path.startswith('/api/v1/') and response.status >= 400 else None)
    page.on('request', lambda request: mutations.append({'method': request.method,
        'path': urlsplit(request.url).path, 'query': urlsplit(request.url).query,
        'body': request.post_data_json if request.post_data else None})
        if request.method in ('POST', 'PUT', 'PATCH', 'DELETE')
        and urlsplit(request.url).path.startswith((containers.NODES, containers.MODELS, containers.DEPLOYMENTS)) else None)
    report['last_step'] = 'node deletion blocked by a running deployment'
    initial = fixture.ready(page, server, token, report, dep_id, 1)
    report['initial_chat'] = chat(server, data['key'], data['body']['served_name'])

    def preview():
        page.goto(server.base + '/nodes')
        row = page.get_by_role('row').filter(has=page.get_by_role('button', name=node_name, exact=True))
        button(row, nodes['action']['more']).click()
        menu = page.get_by_role('menu')
        expect(menu).to_be_visible()
        artifacts.write_json('node-related-menu-aria.json', {'tree': menu.aria_snapshot()})
        with page.expect_response(lambda r: urlsplit(r.url).path == node_path + '/deletion-preview'
                                  and r.request.method == 'GET') as pending:
            menu.get_by_text(nodes['action']['delete'], exact=True).click()
        check(pending.value.status == 200, 'node deletion preview failed')
        dialog = page.get_by_role('dialog', name=nodes['delete']['confirm'], exact=True)
        expect(dialog).to_be_visible()
        related = dialog.get_by_role('region', name=models['relatedDeletion']['title'], exact=True)
        expect(related.get_by_text(dep_name, exact=True)).to_be_visible()
        return dialog, related, pending.value.json()

    dialog, related, active = preview()
    fixture.strict(active['can_delete'], False, 'active node deletion blocked')
    fixture.strict(active['can_delete_with_related'], False, 'active related deletion blocked')
    fixture.strict(active['eligible_ids'], [], 'active deployment is ineligible')
    check(len(active['related_deployments']) == 1
          and active['related_deployments'][0]['id'] == dep_id
          and active['related_deployments'][0]['instance_count'] == 1,
          'node preview does not describe the actual active deployment')
    expect(button(dialog, nodes['action']['delete'])).to_be_disabled()
    expect(related.get_by_role('checkbox')).to_be_disabled()
    force = dialog.get_by_role('checkbox', name=nodes['delete']['force'], exact=True)
    expect(force).not_to_be_checked()
    force.check()
    expect(button(dialog, nodes['action']['delete'])).to_be_disabled()
    button(dialog, nodes['action']['cancel']).click()
    expect(dialog).not_to_be_visible()
    check(not mutations, 'cancelled protected node deletion sent a mutation')
    check(http(server.base, 'GET', node_path, token)[0] == 200
          and http(server.base, 'GET', dep_path, token)[0] == 200, 'protected node or deployment changed')
    for item in fixture.current(initial):
        check(containers.docker_running(item['container_id']) == 'true', 'protected container changed')

    report['last_step'] = 'stop deployment and observe actual container removal'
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

    report['last_step'] = 'explicit stopped-deployment selection and force confirmation'
    dialog, related, stopped = preview()
    fixture.strict(stopped['can_delete'], True, 'idle node may retain stopped deployment')
    fixture.strict(stopped['can_delete_with_related'], True, 'stopped deployment may be explicitly removed')
    fixture.strict(stopped['eligible_ids'], [dep_id], 'exact eligible deployment')
    check(stopped['related_deployments'][0]['instance_count'] == 0
          and stopped['related_deployments'][0]['state'] == 'stopped', 'preview lost stopped/zero-instance facts')
    choice = related.get_by_role('checkbox')
    force = dialog.get_by_role('checkbox', name=nodes['delete']['force'], exact=True)
    expect(choice).not_to_be_checked()
    expect(force).not_to_be_checked()
    expect(button(dialog, nodes['action']['delete'])).to_be_enabled()
    choice.check()
    expect(force).not_to_be_checked()
    choice.uncheck()
    expect(button(dialog, nodes['action']['delete'])).to_be_enabled()
    force.check()
    expect(choice).not_to_be_checked()
    expect(dialog.get_by_text(nodes['delete']['forceWarning'], exact=True)).to_be_visible()
    choice.check()
    with page.expect_response(lambda r: urlsplit(r.url).path == node_path
                              and r.request.method == 'DELETE') as pending:
        button(dialog, nodes['action']['delete']).click()
    deleted = pending.value
    check(deleted.status == 200 and deleted.request.post_data is None, 'node DELETE wire differs')
    deleted_result = deleted.json()
    fixture.strict(deleted_result, {'status': 'deleted', 'agent_uninstalled': False}, 'force deletion response')
    fixture.strict(parse_qs(urlsplit(deleted.url).query),
                   {'force': ['true'], 'cascade_deployment_ids': [str(dep_id)]}, 'confirmed exact node deletion query')
    expect(dialog).not_to_be_visible()
    check(http(server.base, 'GET', node_path, token)[0] == 404
          and http(server.base, 'GET', dep_path, token)[0] == 404, 'selected management records remain')
    check(http(server.base, 'GET', model_path, token)[0] == 200, 'node deletion removed model registration')
    with page.expect_response(lambda r: urlsplit(r.url).path == containers.NODES
                              and r.request.method == 'GET') as pending:
        page.reload()
    check(pending.value.status == 200
          and all(item['uuid'] != node_uuid for item in pending.value.json()['items']),
          'reloaded node list retained the deleted node')
    expect(page.get_by_role('button', name=node_name, exact=True)).to_have_count(0)
    for navigate in (lambda: page.goto(server.base + '/deployments'), page.reload):
        with page.expect_response(lambda r: urlsplit(r.url).path == containers.DEPLOYMENTS
                                  and r.request.method == 'GET') as pending:
            navigate()
        check(pending.value.status == 200
              and all(item['id'] != dep_id for item in pending.value.json()['items']),
              'reloaded deployment list retained the deleted deployment')
        expect(page.get_by_role('button', name=dep_name, exact=True)).to_have_count(0)
    current_hashes = {str(p.relative_to(fixture.lifecycle.MODEL_DIR)): digest(p)
                      for p in fixture.lifecycle.MODEL_DIR.rglob('*') if p.is_file()}
    fixture.strict(current_hashes, report['fixture_model_file_sha256'], 'node deletion preserves model bytes')
    fixture.strict(mutations, [
        {'method': 'POST', 'path': dep_path + '/stop', 'query': '', 'body': None},
        {'method': 'DELETE', 'path': node_path, 'query': urlsplit(deleted.url).query, 'body': None},
    ], 'complete node related-deletion mutation ledger')
    check(not errors, 'node related deletion browser errors: ' + repr(errors))
    report['node_related_deletion'] = {'active_preview': active, 'stopped_preview': stopped,
        'mutations': mutations, 'response': deleted_result, 'preserved_file_sha256': current_hashes}
    report['evidence'].extend([{'layer': layer} for layer in ('ui', 'request', 'persistence', 'execution', 'runtime')])
    artifacts.stop_trace(context)
