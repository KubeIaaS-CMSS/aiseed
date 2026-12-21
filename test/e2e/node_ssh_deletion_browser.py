"""Real SSH uninstall, explicit related deletion and a late model reference.

All SSH processes and workloads belong to an explicitly selected isolated
Docker daemon. GPU discovery is synthetic; Docker, files, WS and SSH are real.
No host service or production node is installed or uninstalled.
"""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
from urllib.parse import parse_qs, urlsplit
import uuid

from playwright.sync_api import expect, sync_playwright
from local_browser_fixture import ADMIN_PASSWORD, Artifacts, LocalServer, ROOT, digest, http
from model_directory_browser import snapshot
from node_ssh_fixture import SSHLab
from platform_token_read_revoke import button, check
from storage_remount_browser import poll

CONTRACT = 'aiseed/node/ssh-related-deletion-and-late-reference'


def run(args):
    run_id = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ') + '-' + uuid.uuid4().hex[:6]
    artifacts = Artifacts(ROOT / 'secrets/e2e' / ('parity-ssh-' + run_id))
    server = LocalServer(args.server_bin, artifacts.private, auto_check_updates=False,
                         victoria_bin_dir=args.victoria_bin_dir)
    manifest = ROOT / 'test/e2e/coverage/node-ssh-related-deletion.json'
    sources = ('test/e2e/local_browser_fixture.py', 'test/e2e/node_ssh_fixture.py',
               'test/e2e/storage_nfs_fixture.py', 'test/e2e/storage_remount_browser.py',
               'test/e2e/model_directory_browser.py', 'test/e2e/platform_token_read_revoke.py',
               'test/fixtures/ssh-browser/Dockerfile')
    report = {'contract': CONTRACT, 'run_id': run_id, 'locale': args.locale, 'status': 'NOT_RUN',
        'lane': 'isolated-docker-real-openssh-ws-agent', 'fixture_version': 1,
        'source_sha': subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, text=True).strip(),
        'working_tree': 'dirty' if subprocess.check_output(['git', 'status', '--porcelain'], cwd=ROOT) else 'clean',
        'binary_sha256': {'server': digest(args.server_bin), 'agent': digest(args.agent_bin)},
        'test_sha256': digest(Path(__file__)), 'coverage_manifest_sha256': digest(manifest),
        'source_hashes': {p: digest(ROOT / p) for p in sources},
        'timezone': 'Asia/Shanghai', 'retries': 0, 'command': [sys.executable, *sys.argv],
        'evidence': [], 'cleanup_steps': [], 'remaining_resources': [],
        'browser_close_ok': False, 'cleanup_ok': False,
        'not_covered': ['systemd service uninstall', 'SSH failure', 'reference changes during SSH uninstall',
                        'real GPU inference', 'complete component inventory'],
        'private_state_retention': 'seven days; owned DB and files retained for scoped diagnosis'}
    lab = SSHLab(args, artifacts, run_id)
    token = node_uuid = model_id = image = None
    deployment_ids = []
    browser = context = playwright = None
    failed = False
    try:
        server.start()
        status, login = http(server.base, 'POST', '/api/v1/auth/login',
                            body={'username': 'admin', 'password': ADMIN_PASSWORD})
        check(status == 200, 'setup login failed')
        token = login['token']; artifacts.remember(token)
        agent_url = f'http://{args.relay_address}:{server.base.rsplit(":", 1)[1]}'
        node_name = 'e2e-' + run_id + '-ssh-node'
        status, created = http(server.base, 'POST', '/api/v1/nodes', token,
                              {'name': node_name, 'server_url': agent_url})
        check(status == 201, 'node setup failed')
        node_uuid = created['node']['uuid']; artifacts.remember(created['token'])
        report['owned_node_uuid'] = node_uuid
        credential = lab.start(server, created['token'], args.agent_bin.resolve(),
                               args.relay_address, args.ssh_address, args.docker_cli)
        report['fixture_image'] = lab.image_id
        report['docker_cli_sha256'] = digest(args.docker_cli)
        node_path = '/api/v1/nodes/' + node_uuid
        def get(path):
            code, value = http(server.base, 'GET', path, token)
            check(code == 200, 'independent GET failed: ' + path)
            return value
        poll(lambda: get(node_path), lambda n: n['state'] == 'online', 'agent did not come online')
        status, saved = http(server.base, 'PUT', node_path + '/ssh', token, credential)
        check(status == 200 and saved['has_private_key'] is False
              and saved['auth_mode'] == 'platform_key', 'platform SSH key was not authorized by real OpenSSH')
        check(get(node_path)['has_ssh_credential'] is True, 'SSH credential not persisted')
        model_dir = artifacts.private / 'model'
        shutil.copytree(ROOT / 'test/e2e/testdata/fake-model', model_dir)
        original_hashes = snapshot(model_dir)
        model_name = 'e2e-' + run_id + '-model'
        status, model = http(server.base, 'POST', '/api/v1/models/local', token,
            {'node_uuid': node_uuid, 'path': str(model_dir), 'source_id': 'e2e/' + run_id,
             'name': model_name})
        check(status in (200, 201), 'model setup failed: ' + repr(model))
        model_id = model['id']; model_path = '/api/v1/models/' + str(model_id)
        report['owned_model_id'] = model_id
        image = 'aiseed/e2e-ssh:' + run_id.lower()
        lab.command('image', 'tag', 'aiseed/fake-engine:test', image)
        report['owned_workload_image'] = image
        report['workload_image_id'] = json.loads(lab.command('image', 'inspect', image).stdout)[0]['Id']
        def stopped_deployment(suffix, *, observe_running=False):
            body = {'model_id': model_id, 'node_uuid': node_uuid, 'name': 'e2e-' + run_id + '-' + suffix,
                    'served_name': 'e2e-' + run_id + '-' + suffix, 'engine': 'vllm', 'image': image,
                    'placement_mode': 'manual', 'replicas': 1}
            code, dep = http(server.base, 'POST', '/api/v1/deployments', token, body)
            check(code == 201, 'deployment setup failed: ' + repr(dep))
            deployment_ids.append(dep['id']); report['owned_deployment_ids'] = list(deployment_ids)
            path = '/api/v1/deployments/' + str(dep['id'])
            if observe_running:
                current = poll(lambda: get(path), lambda d: d.get('ready_replicas') == 1
                    and len(d.get('instances', [])) == 1 and d['instances'][0]['state'] == 'running',
                    'real Docker workload not running', timeout=120)
                ident = current['instances'][0]['container_id']
                info = json.loads(lab.command('inspect', ident).stdout)[0]
                check(info['State']['Running'] and info['Config']['Image'] == image, 'real workload identity differs')
                report['initial_workload'] = {'container_id': ident, 'image': image, 'running': True}
            check(http(server.base, 'POST', path + '/stop', token)[0] == 200, 'setup stop failed')
            poll(lambda: get(path), lambda d: d['desired_state'] == 'stopped'
                 and d.get('instances', []) == [], 'stopped deployment still has instances')
            check(lab.command('ps', '-aq', '--filter', 'ancestor=' + image).stdout.strip() == '',
                  'stopped deployment still has a Docker container')
            return dep['id'], body['name']
        first_id, first_name = stopped_deployment('first', observe_running=True)
        playwright = sync_playwright().start()
        browser = playwright.chromium.launch(headless=True, executable_path=str(args.browser_executable))
        report['browser_version'] = browser.version
        context = browser.new_context(base_url=server.base, viewport={'width': 1440, 'height': 1000},
            locale='zh-CN' if args.locale == 'zh' else 'en-US', timezone_id='Asia/Shanghai')
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(args.locale)
                               + '); localStorage.setItem("aiseed-model-view", "list");')
        check(context.request.post(server.base + '/api/v1/auth/login',
            data={'username': 'admin', 'password': ADMIN_PASSWORD}).status == 200, 'browser login failed')
        for cookie in context.cookies(): artifacts.remember(cookie['value'])
        artifacts.start_trace(context)
        page = context.new_page(); errors = []
        page.on('pageerror', lambda error: errors.append(str(error)))
        text = ROOT / 'ui/src/i18n/locales' / args.locale
        tm = json.loads((text / 'models.json').read_text())
        tn = json.loads((text / 'nodes.json').read_text())

        def preview(kind, name, path, texts):
            page.goto('/' + kind)
            row = page.get_by_role('row').filter(has=page.get_by_role('button', name=name, exact=True))
            button(row, texts['action']['more']).click()
            with page.expect_response(lambda r: urlsplit(r.url).path == path + '/deletion-preview'
                                      and r.request.method == 'GET') as pending:
                page.get_by_role('menu').get_by_text(texts['action']['deleteModel' if kind == 'models' else 'delete'], exact=True).click()
            check(pending.value.status == 200, 'deletion preview failed')
            title = texts['delete']['confirm'].replace('{{name}}', name)
            dialog = page.get_by_role('dialog', name=title, exact=True)
            expect(dialog).to_be_visible()
            return dialog, pending.value.json()

        def deletion(dialog, texts, path, ids, expected_status):
            with page.expect_response(lambda r: urlsplit(r.url).path == path and r.request.method == 'DELETE', timeout=120000) as pending:
                button(dialog, texts['action']['delete']).click()
            response = pending.value
            check(response.status == expected_status, 'DELETE response differs: ' + response.text())
            check(parse_qs(urlsplit(response.url).query) == {'cascade_deployment_ids': [','.join(map(str, ids))]}
                  and response.request.post_data is None, 'exact explicit related deletion query differs')
            result = response.json()
            report['evidence'].append({'layer': 'request', 'method': 'DELETE', 'path': path,
                'query': parse_qs(urlsplit(response.url).query), 'body': None, 'status': response.status, 'response': result})
            return result

        report['last_step'] = 'model preview before a new stopped reference exists'
        dialog, preview_before = preview('models', model_name, model_path, tm)
        check(preview_before['eligible_ids'] == [first_id], 'initial preview differs')
        dialog.get_by_role('checkbox').check()
        # The concurrent actor uses real management API; the browser still
        # holds its original preview and must submit only its original ID.
        second_id, second_name = stopped_deployment('late-reference')
        denied = deletion(dialog, tm, model_path, [first_id], 409)
        check(denied['code'] == 'MODEL_IN_USE', 'new reference did not block model deletion')
        check(get(model_path)['id'] == model_id and get('/api/v1/deployments/' + str(first_id))['id'] == first_id
              and get('/api/v1/deployments/' + str(second_id))['id'] == second_id,
              'late-reference rejection did not roll back all records')
        expect(dialog.get_by_text(second_name, exact=True)).to_be_visible()
        expect(dialog.get_by_role('checkbox')).not_to_be_checked()
        button(dialog, tm['action']['cancel']).click()
        page.reload()
        expect(page.get_by_role('button', name=model_name, exact=True)).to_be_visible()
        check(lab.running() == {'running': True, 'configuration_present': True}, 'rejected deletion changed agent connection configuration')
        check(snapshot(model_dir) == original_hashes, 'rejected model deletion changed files')
        report['late_reference'] = {'preview_ids': [first_id], 'new_reference_id': second_id,
                                   'all_records_retained': True, 'files_sha256': original_hashes}

        report['last_step'] = 'normal node deletion confirms both stopped deployments and SSH uninstall'
        dialog, planned = preview('nodes', node_name, node_path, tn)
        check(planned['eligible_ids'] == [first_id, second_id]
              and planned['can_delete_with_related'] is True, 'node related plan differs')
        related = dialog.get_by_role('region', name=tm['relatedDeletion']['title'], exact=True)
        expect(related.get_by_text(first_name, exact=True)).to_be_visible()
        expect(related.get_by_text(second_name, exact=True)).to_be_visible()
        force = dialog.get_by_role('checkbox', name=tn['delete']['force'], exact=True)
        expect(force).not_to_be_checked()
        related.get_by_role('checkbox').check()
        result = deletion(dialog, tn, node_path, [first_id, second_id], 200)
        check(result == {'status': 'deleted', 'agent_uninstalled': True}, 'normal SSH uninstall was not confirmed')
        expect(dialog).not_to_be_visible()
        check(lab.running() == {'running': False, 'configuration_present': False}, 'agent process or connection configuration survived SSH uninstall')
        check(http(server.base, 'GET', node_path, token)[0] == 404
              and http(server.base, 'GET', node_path + '/ssh', token)[0] == 404, 'node or SSH credential remains')
        for dep_id in deployment_ids:
            check(http(server.base, 'GET', '/api/v1/deployments/' + str(dep_id), token)[0] == 404, 'confirmed deployment remains')
        check(get(model_path)['id'] == model_id and snapshot(model_dir) == original_hashes,
              'node uninstall changed model registration or bytes')
        page.reload()
        expect(page.get_by_role('button', name=node_name, exact=True)).to_have_count(0)
        page.goto('/deployments'); page.reload()
        for name in (first_name, second_name): expect(page.get_by_role('button', name=name, exact=True)).to_have_count(0)
        check(errors == [], 'browser errors: ' + repr(errors))
        report['evidence'].extend([
            {'layer': 'ui', 'late_reference_error_recovered': True, 'force_checked': False,
             'explicit_ids': [first_id, second_id], 'reloaded_records_absent': True},
            {'layer': 'persistence', 'late_reference_rollback': report['late_reference'],
             'node_absent': node_uuid, 'deployments_absent': list(deployment_ids), 'model_retained': model_id},
            {'layer': 'execution', 'transport': 'real OpenSSH', 'agent_uninstalled': True},
            {'layer': 'runtime', 'agent_process_and_identity_absent': True,
             'container_removed_before_uninstall': report['initial_workload'], 'model_files_sha256': original_hashes},
        ])
        artifacts.stop_trace(context); context.close(); context = None
        browser.close(); browser = None; report['browser_close_ok'] = True
        report['business_complete'] = True
    except Exception as error:
        failed = True; report['error'] = artifacts.redact(str(error))
        if context and context.pages:
            try:
                artifacts.write_json('failure-aria.json', {'tree': context.pages[-1].locator('body').aria_snapshot()})
                context.pages[-1].screenshot(path=artifacts.directory / 'failure.png')
            except Exception as diagnostic:
                report['diagnostic_error'] = artifacts.redact(str(diagnostic))
    finally:
        def stage(kind, action):
            nonlocal failed
            try:
                action(); report['cleanup_steps'].append({'kind': kind, 'ok': True})
            except Exception as error:
                failed = True; report['cleanup_steps'].append({'kind': kind, 'ok': False})
                report['remaining_resources'].append({'kind': kind, 'error': artifacts.redact(str(error))})
        if context:
            stage('trace', lambda: artifacts.stop_trace(context)); stage('context', context.close)
        if browser: stage('browser', browser.close)
        if playwright: stage('playwright', playwright.stop)
        if image:
            def workloads():
                for ident in lab.command('ps', '-aq', '--filter', 'ancestor=' + image).stdout.split():
                    observed = json.loads(lab.command('inspect', ident).stdout)[0]
                    check(observed['Config']['Image'] == image, 'workload ownership differs')
                    lab.names.append(ident)
                check(failed or not lab.command('ps', '-aq', '--filter', 'ancestor=' + image).stdout.strip(),
                      'workload container remains after business completion')
            stage('workload-inventory', workloads)
        if not failed and model_id:
            def remove_model():
                check(http(server.base, 'DELETE', '/api/v1/models/' + str(model_id), token)[0] == 204, 'model cleanup failed')
                check(http(server.base, 'GET', '/api/v1/models/' + str(model_id), token)[0] == 404, 'model remains')
            stage('model', remove_model)
        remaining = lab.cleanup(preserve=failed)
        report['remaining_resources'].extend(remaining)
        report['cleanup_steps'].append({'kind': 'containers-and-relay', 'ok': not remaining})
        if not failed and image:
            def remove_image():
                lab.command('image', 'rm', image)
                absent = lab.command('image', 'inspect', image, required=False)
                check(absent.returncode != 0 and 'no such image' in absent.stderr.lower(), 'owned image removal unconfirmed')
            stage('image-tag', remove_image)
        if failed:
            report['preserved_resources'] = [{'kind': 'container', 'name': name,
                'retention': report['private_state_retention'], 'cleanup': [*lab.cli, 'rm', name]} for name in lab.names]
        stage('server', lambda: check(server.stop(), 'owned server did not stop'))
        report['cleanup_ok'] = not failed and not report['remaining_resources']
        if report['cleanup_ok']:
            report['evidence'].append({'layer': 'cleanup', 'model_registration_absent': model_id,
                'node_absent': node_uuid, 'deployments_absent': list(deployment_ids), 'owned_image_tag_absent': image,
                'containers_absent': lab.names, 'server_and_relay_stopped': True})
        report['status'] = 'PASS' if report.get('business_complete') and report['cleanup_ok'] else 'FAIL'
        artifacts.write_json('report.json', report)
        try: artifacts.scan(); report['artifact_scan'] = 'PASS'
        except Exception as error: report['status'] = 'FAIL'; report['artifact_error'] = artifacts.redact(str(error))
        artifacts.write_json('report.json', report)
        print(json.dumps({'run_id': run_id, 'status': report['status'], 'report': str(artifacts.directory / 'report.json'), 'error': report.get('error')}))
    return report['status'] == 'PASS'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('docker-host', 'fixture-image', 'relay-address', 'ssh-address'): parser.add_argument('--' + name, required=True)
    for name in ('fixture-root', 'server-bin', 'agent-bin', 'victoria-bin-dir', 'browser-executable', 'docker-cli'):
        parser.add_argument('--' + name, type=Path, required=True)
    parser.add_argument('--locale', choices=['en', 'zh'], default='en')
    os.umask(0o077)
    return 0 if run(parser.parse_args()) else 1


if __name__ == '__main__':
    sys.exit(main())
