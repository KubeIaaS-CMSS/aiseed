"""Real NFS remount and shared-directory scan/import/delete through the UI.

Run with an explicit isolated --docker-host, --fixture-image, --fixture-root
and --relay-address; see storage_nfs_fixture.py. Requires Linux kernel NFS,
built server/agent, Victoria binaries, Playwright and Chrome. No GPU claim.
"""
import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import threading
import time
from urllib.parse import parse_qs, urlencode, urlsplit
import uuid

from playwright.sync_api import expect, sync_playwright
from local_browser_fixture import Artifacts, LocalServer, ROOT, digest, http
from model_directory_browser import snapshot
from platform_token_read_revoke import button, check
from storage_nfs_fixture import NFSLab
from storage_held_transfer import HeldDownload, HeldUpload

CONTRACT = 'aiseed/storage/remount-and-shared-directory-removal'


def poll(read, predicate, label, timeout=90):
    deadline = time.monotonic() + timeout
    wake = threading.Event()
    while True:
        value = read()
        if predicate(value):
            return value
        check(time.monotonic() < deadline, label + ': ' + repr(value))
        wake.wait(0.2)


def run(args):
    run_id = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ') + '-' + uuid.uuid4().hex[:6]
    artifacts = Artifacts(ROOT / 'secrets/e2e' / ('parity-nfs-' + run_id))
    server = LocalServer(args.server_bin, artifacts.private, auto_check_updates=False,
                         victoria_bin_dir=args.victoria_bin_dir)
    manifest = ROOT / 'test/e2e/coverage/storage-remount-shared-directory.json'
    report = {'contract': CONTRACT, 'run_id': run_id, 'locale': args.locale, 'status': 'NOT_RUN',
        'lane': 'isolated-docker-real-kernel-nfs-server-ws-agent', 'fixture_version': 2,
        'source_sha': subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, text=True).strip(),
        'working_tree': 'dirty' if subprocess.check_output(['git', 'status', '--porcelain'], cwd=ROOT) else 'clean',
        'binary_sha256': {'server': digest(args.server_bin), 'agent': digest(args.agent_bin)},
        'test_sha256': digest(Path(__file__)), 'coverage_manifest_sha256': digest(manifest),
        'source_hashes': {p: digest(ROOT / p) for p in ('test/e2e/storage_nfs_fixture.py', 'test/e2e/storage_held_transfer.py',
            'test/e2e/local_browser_fixture.py', 'test/e2e/model_directory_browser.py',
            'test/e2e/platform_token_read_revoke.py', 'test/fixtures/nfs-browser/Dockerfile')},
        'timezone': 'Asia/Shanghai', 'retries': 0, 'command': [sys.executable, *sys.argv],
        'evidence': [], 'cleanup_steps': [], 'remaining_resources': [],
        'browser_close_ok': False, 'cleanup_ok': False,
        'not_covered': ['active model-copy and peer-archive transfers during remount', 'NFS outage', 'node caches',
                        'other control planes', 'GPU inference', 'complete component inventory'],
        'private_state_retention': 'seven days; owned DB and files retained for scoped diagnosis'}
    lab = NFSLab(args, artifacts, run_id)
    token = storage_id = node_uuid = None
    models = []
    transfers = []
    browser = context = playwright = None
    failed = False
    try:
        server.start()
        status, login = http(server.base, 'POST', '/api/v1/auth/login',
            body={'username': 'admin', 'password': 'aiseed-test-password-2026'})
        check(status == 200, 'setup login failed')
        token = login['token']; artifacts.remember(token)
        status, created = http(server.base, 'POST', '/api/v1/nodes', token,
            {'name': 'e2e-' + run_id + '-nfs', 'server_url': server.base})
        check(status == 201, 'node setup failed')
        node_uuid = created['node']['uuid']; artifacts.remember(created['token'])
        report['owned_node_uuid'] = node_uuid
        export = lab.start_nfs()
        report['fixture_image'] = lab.image_id
        for name in ('valid', 'changed'):
            shutil.copytree(ROOT / 'test/e2e/testdata/fake-model', lab.export / name)
        original = {name: snapshot(lab.export / name) for name in ('valid', 'changed')}
        lab.start_agent(server, created['token'], args.agent_bin, args.relay_address)
        def get(path):
            code, value = http(server.base, 'GET', path, token)
            check(code == 200, 'independent GET failed: ' + path)
            return value
        poll(lambda: get('/api/v1/nodes/' + node_uuid), lambda n: n['state'] == 'online', 'agent not online')
        mount = server.storage_root / 'nfs'
        old_options = 'vers=4.1,proto=tcp,rsize=65536,wsize=65536,nosharecache'
        new_options = 'vers=4.1,proto=tcp,rsize=131072,wsize=65536,nosharecache'
        probe = {'type': 'nfs', 'path': str(mount), 'node_uuid': node_uuid,
                 'export': export, 'mount_options': old_options}
        # Readiness retry is bounded and only precedes the tested mutation.
        poll(lambda: http(server.base, 'POST', '/api/v1/storages/probe', token, probe),
             lambda r: r[0] == 200 and r[1].get('ok') is True, 'owned NFS service not ready')
        storage_name = 'e2e-' + run_id.lower() + '-library'
        status, result = http(server.base, 'POST', '/api/v1/storages', token,
            {'name': storage_name, 'type': 'nfs', 'path': str(mount), 'export': export,
             'mount_options': old_options, 'all_nodes': False,
             'targets': [{'node_uuid': node_uuid}], 'probe_node': node_uuid})
        check(status == 201, 'storage setup failed: ' + repr(result))
        storage_id = result['id']; path = '/api/v1/storages/' + str(storage_id)
        report['owned_storage_id'] = storage_id
        def storage(): return get(path + '?all_nodes=1')
        poll(storage, lambda s: s['nodes']['ready'] == 1, 'NFS did not mount')
        before = lab.inspect_mount(mount)
        check(len(before) == 1 and before[0]['fstype'] in ('nfs', 'nfs4')
              and before[0]['source'] == export and 'rsize=65536' in before[0]['options'], 'initial kernel NFS mount differs')
        playwright = sync_playwright().start()
        browser = playwright.chromium.launch(headless=True, executable_path=str(args.browser_executable))
        report['browser_version'] = browser.version
        context = browser.new_context(base_url=server.base, viewport={'width': 1440, 'height': 1000},
            locale='zh-CN' if args.locale == 'zh' else 'en-US', timezone_id='Asia/Shanghai')
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(args.locale) + ');')
        check(context.request.post(server.base + '/api/v1/auth/login',
            data={'username': 'admin', 'password': 'aiseed-test-password-2026'}).status == 200, 'browser login failed')
        for cookie in context.cookies(): artifacts.remember(cookie['value'])
        artifacts.start_trace(context)
        page = context.new_page(); errors = []
        page.on('pageerror', lambda error: errors.append(str(error)))
        request_ledger = []
        report['request_ledger'] = request_ledger
        def record_request(request):
            endpoint = urlsplit(request.url)
            if endpoint.path.startswith('/api/v1/') and request.method not in ('GET', 'HEAD', 'OPTIONS'):
                request_ledger.append({'method': request.method, 'path': endpoint.path,
                    'query': parse_qs(endpoint.query, keep_blank_values=True),
                    'body': request.post_data_json if request.post_data is not None else None})
        page.on('request', record_request)
        t = json.loads((ROOT / 'ui/src/i18n/locales' / args.locale / 'storage.json').read_text())
        tm = json.loads((ROOT / 'ui/src/i18n/locales' / args.locale / 'models.json').read_text())
        tc = json.loads((ROOT / 'ui/src/i18n/locales' / args.locale / 'common.json').read_text())

        def mutation(action, method, endpoint, body, status=200):
            with page.expect_response(lambda r: urlsplit(r.url).path == endpoint and r.request.method == method, timeout=120000) as pending:
                action()
            response = pending.value
            check(response.status == status, f'{method} {endpoint}: {response.status}: {response.text()}')
            check(not urlsplit(response.url).query, 'unexpected mutation query')
            check(response.request.post_data_json == body if body is not None else response.request.post_data is None,
                  'exact mutation body differs')
            payload = response.json() if status != 204 else None
            report['evidence'].append({'layer': 'request', 'method': method, 'path': endpoint,
                'query': {}, 'body': body, 'status': status})
            return payload

        page.goto('/storage')
        page.get_by_role('link', name=storage_name, exact=True).click()
        drawer = page.get_by_role('dialog', name=storage_name, exact=True)
        expect(drawer).to_be_visible()
        button(drawer, t['actions']['edit']).click()
        edit = page.get_by_role('dialog', name=t['form']['editTitle'].replace('{{name}}', storage_name), exact=True)
        edit.get_by_label(t['form']['mountOptions'], exact=True).fill(new_options)
        mutation(button(edit, t['form']['save']).click, 'PATCH', path, {'mount_options': new_options})
        expect(edit).not_to_be_visible()
        changed = poll(storage, lambda s: s['mount_options'] == new_options and s['nodes']['all'][0]['can_remount'],
                       'mount difference did not become remountable')
        check(lab.inspect_mount(mount) == before, 'saving options unexpectedly changed the live mount')
        page.reload()
        drawer = page.get_by_role('dialog', name=storage_name, exact=True)
        drawer.get_by_role('tab', name=re.compile('^' + re.escape(t['detail']['tab']['nodes']) + r'\s*1$')).click()
        row = drawer.get_by_role('row').filter(has=page.get_by_role('link', name=created['node']['name'], exact=True))
        button(row, t['detail']['expand']).click()

        def refuse_active_transfer(kind, observed):
            button(drawer, t['remount']['action']).click()
            confirm = page.get_by_role('dialog', name=t['remount']['confirmTitle'].replace('{{node}}', created['node']['name']), exact=True)
            result = mutation(button(confirm, t['remount']['action']).click, 'POST', path + '/remount', {'node_uuids': [node_uuid]})
            check(len(result['results']) == 1, 'active transfer returned an unexpected node set')
            item = result['results'][0]
            check(item['node_uuid'] == node_uuid and item['remounted'] is False
                  and item['error']['code'] == 'STORAGE_REMOUNT_IN_USE', 'active transfer did not block remount: ' + repr(item))
            expect(drawer.get_by_role('alert')).to_have_text(tc['apiError']['STORAGE_REMOUNT_IN_USE'])
            check(lab.inspect_mount(mount) == before, 'active transfer remount changed the kernel mount')
            independent = storage()
            check(independent['mount_options'] == new_options
                  and independent['nodes']['all'][0]['state'] == 'ready', 'rejected remount changed storage state')
            report['evidence'].extend([
                {'layer': 'ui', 'case': kind, 'error': tc['apiError']['STORAGE_REMOUNT_IN_USE']},
                {'layer': 'persistence', 'case': kind, 'desired_options': new_options, 'node_state': 'ready'},
                {'layer': 'execution', 'case': kind, 'result': item},
                {'layer': 'runtime', 'case': kind, 'unchanged_mount': before, 'active_transfer': observed},
            ])

        # Hold real HTTP body bytes; NFS staging bytes are the independent
        # barrier proving that the real agent is already writing the share.
        (lab.export / 'files').mkdir(exist_ok=True)
        prefix, tail = b'held NFS upload\n' * 1024, b'completed NFS upload\n' * 1024
        for canceled in (False, True):
            name = 'held-canceled' if canceled else 'held-completed'
            relative = 'files/' + name
            upload = HeldUpload(server.base); transfers.append(upload)
            upload.start(path + '/files/upload?' + urlencode({'path': relative, 'node_uuid': node_uuid}), token, prefix, tail)
            def stage_bytes():
                return lab.upload_staging(mount)
            expected_prefix = hashlib.sha256(prefix).hexdigest()
            staged = poll(stage_bytes, lambda entries: len(entries) == 1 and entries[0]['bytes'] == len(prefix)
                          and entries[0]['sha256'] == expected_prefix,
                          'agent did not stage the held upload prefix')
            check(not (lab.export / relative).exists(), 'held upload was committed before EOF')
            refuse_active_transfer(name, {'staging_path': staged[0]['path'], 'bytes': len(prefix),
                                         'sha256': expected_prefix})
            if canceled:
                upload.close()
                poll(stage_bytes, lambda entries: entries == [], 'canceled upload staging did not disappear')
                check(not (lab.export / relative).exists(), 'canceled upload committed partial bytes')
                report['evidence'].append({'layer': 'runtime', 'case': name, 'staging_absent': True, 'target_absent': True})
            else:
                check(upload.finish() == (200, {'path': relative, 'bytes': len(prefix + tail), 'files': 1}),
                      'completed upload result differs')
                check((lab.export / relative).read_bytes() == prefix + tail, 'uploaded source bytes differ')
                expected = {'held-completed': hashlib.sha256(prefix + tail).hexdigest()}
                check(lab.snapshot(mount / 'files') == expected, 'agent NFS read differs from uploaded bytes')
                report['evidence'].append({'layer': 'runtime', 'case': name, 'completed_bytes': len(prefix + tail),
                                           'sha256': expected['held-completed']})

        # A 64 MiB sparse fixture exceeds the data lane and HTTP socket windows.
        # The real agent FD, position and size prove the read is still active.
        download_size = 64 * 1024 * 1024
        download_path = lab.export / 'files/held-download'
        with download_path.open('wb') as target:
            target.truncate(download_size)
        download = HeldDownload(server.base); transfers.append(download)
        status, headers = download.start(path + '/files/download?' + urlencode({'path': 'files/held-download', 'node_uuid': node_uuid}), token)
        check(status == 200 and headers.get('Content-Length') == str(download_size), 'held download headers differ')
        observed = poll(lambda: lab.open_reads(mount / 'files/held-download'),
                        lambda rows: len(rows) == 1 and 0 < rows[0]['position'] < download_size and rows[0]['size'] == download_size,
                        'agent has no active NFS download reader')
        refuse_active_transfer('held-download', {'open_reads': observed})
        zero_hash = hashlib.sha256()
        for _ in range(64): zero_hash.update(bytes(1024 * 1024))
        check(download.finish() == {'bytes': download_size, 'sha256': zero_hash.hexdigest()}, 'download bytes differ or were truncated')
        poll(lambda: lab.open_reads(mount / 'files/held-download'), lambda rows: rows == [], 'agent retained the completed download reader')
        report['evidence'].append({'layer': 'runtime', 'case': 'held-download', 'completed_bytes': download_size,
                                   'sha256': zero_hash.hexdigest(), 'open_reads_after': []})

        # After completion and cancellation, the same UI action must succeed;
        # stale stream occupancy would prevent the kernel mount ID changing.
        button(drawer, t['remount']['action']).click()
        confirm = page.get_by_role('dialog', name=t['remount']['confirmTitle'].replace('{{node}}', created['node']['name']), exact=True)
        remounted = mutation(button(confirm, t['remount']['action']).click, 'POST', path + '/remount', {'node_uuids': [node_uuid]})
        check(len(remounted['results']) == 1 and remounted['results'][0]['node_uuid'] == node_uuid
              and remounted['results'][0]['remounted'] is True, 'agent did not acknowledge remount')
        current = poll(storage, lambda s: not s['nodes']['all'][0]['can_remount'] and s['nodes']['all'][0]['state'] == 'ready',
                       'remounted state did not converge')
        after = lab.inspect_mount(mount)
        check(len(after) == 1 and after[0]['id'] != before[0]['id'] and after[0]['source'] == export
              and 'rsize=131072' in after[0]['options'], 'kernel mount was not replaced with selected options')
        check({name: snapshot(lab.export / name) for name in original} == original, 'remount changed source bytes')
        check({name: lab.snapshot(mount / name) for name in original} == original, 'remounted NFS reads differ from export bytes')
        report['evidence'].extend([
            {'layer': 'persistence', 'case': 'remount', 'mount_options': current['mount_options'], 'node': current['nodes']['all'][0]},
            {'layer': 'execution', 'case': 'remount', 'node_uuid': node_uuid, 'results': remounted['results']},
            {'layer': 'runtime', 'case': 'remount', 'before': before, 'after': after, 'source_hashes': original},
        ])

        # Import from the actual NFS library; local-path registration cannot
        # represent shared ownership and is deliberately a different workflow.
        page.reload()
        drawer = page.get_by_role('dialog', name=storage_name, exact=True)
        scan = mutation(button(drawer, t['actions']['scan']).click, 'POST', path + '/scan', {'limit': 200})
        candidates = sorted(scan['candidates'], key=lambda c: c['rel_path'])
        check([c['rel_path'] for c in candidates] == ['changed', 'valid'], 'NFS scan differs from owned model directories')
        modal = page.get_by_role('dialog', name=t['scan']['title'].replace('{{name}}', storage_name), exact=True)
        items = []
        for candidate in candidates:
            expect(modal.get_by_role('checkbox', name=t['scan']['selectRow'].replace('{{path}}', candidate['rel_path']), exact=True)).to_be_checked()
            item = {key: candidate[key] for key in ('rel_path', 'source', 'source_id', 'size_bytes')}
            for key in ('revision', 'subfolder'):
                if candidate.get(key): item[key] = candidate[key]
            items.append(item)
        # Server scan ordering is the submitted ordering, independent of sort
        # above used for asserting the exact directory set.
        ordered = [next(i for i in items if i['rel_path'] == c['rel_path']) for c in scan['candidates']]
        imported = mutation(button(modal, t['scan']['import'].replace('{{count}}', '2')).click,
            'POST', path + '/import', {'items': ordered})
        models = [i['model_id'] for i in imported['imported']]
        check(len(models) == 2 and imported['failed'] == [], 'NFS directory import failed')
        button(modal.locator('.ant-modal-footer'), t['scan']['close']).click()
        check({name: snapshot(lab.export / name) for name in original} == original, 'import changed NFS model bytes')
        for item in imported['imported']:
            stored = get('/api/v1/models/' + str(item['model_id']))
            check(any(f['storage_id'] == storage_id and f['path'] == item['rel_path'] and f['acquisition'] == 'imported'
                      for f in stored['storages']), 'shared import identity not persisted')
            report['evidence'].append({'layer': 'persistence', 'case': 'import', 'model_id': item['model_id'], 'storages': stored['storages']})
        # Mutate through this real NFS client so attribute caching cannot make
        # an out-of-band source unlink look like a still-complete directory.
        lab.remove_config(mount / 'changed')
        check(not (lab.export / 'changed/config.json').exists(), 'NFS mutation did not reach source')
        retained_hashes = snapshot(lab.export / 'changed')
        for item in imported['imported']:
            rel, model_id = item['rel_path'], item['model_id']
            retained = rel == 'changed'
            page.goto('/models?detail=' + str(model_id))
            button(page, tm['action']['deleteModelFiles']).click()
            confirm = page.get_by_role('dialog', name=tm['storageDelete']['title'].replace('{{storage}}', storage_name), exact=True)
            result = mutation(button(confirm, tm['storageDelete']['confirm']).click, 'DELETE',
                '/api/v1/models/' + str(model_id) + '/storages/' + str(storage_id), None)
            check(result.get('files_retained', False) is retained, 'shared deletion retention result differs')
            check(get('/api/v1/models/' + str(model_id)).get('storages', []) == [], 'shared copy remains after deletion')
            if retained: check(snapshot(lab.export / rel) == retained_hashes, 'changed NFS model bytes were removed')
            else: check(not (lab.export / rel).exists(), 'complete NFS model was not physically deleted')
            page.reload()
            expect(button(page, tm['action']['deleteModelFiles'])).to_have_count(0)
            report['evidence'].extend([
                {'layer': 'persistence', 'case': 'delete-' + rel, 'model_id': model_id, 'shared_copies': []},
                {'layer': 'ui', 'case': 'delete-' + rel, 'delete_action_after_reload': False},
                {'layer': 'execution', 'case': 'delete-' + rel, 'node_uuid': node_uuid, 'files_retained': retained},
                {'layer': 'runtime', 'case': 'delete-' + rel, 'source_absent': not (lab.export / rel).exists(),
                 'retained_sha256': snapshot(lab.export / rel) if retained else None},
            ])
        expected_ledger = [{key: entry[key] for key in ('method', 'path', 'query', 'body')}
                           for entry in report['evidence'] if entry['layer'] == 'request']
        # The console renews idle sessions on user activity. Its timing is
        # independent of storage actions; keep every call and verify its exact
        # wire shape, then compare all resource mutations in order.
        activity_path = '/api/v1/auth/activity'
        activity = [entry for entry in request_ledger if entry['path'] == activity_path]
        check(all(entry == {'method': 'POST', 'path': activity_path, 'query': {}, 'body': None} for entry in activity),
              'unexpected session activity request shape')
        business_ledger = [entry for entry in request_ledger if entry['path'] != activity_path]
        check(business_ledger == expected_ledger, 'browser resource mutation count/order/body differs: ' + repr(business_ledger))
        check(errors == [], 'browser errors: ' + repr(errors))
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
        for transfer in transfers:
            stage('transfer', transfer.close)
        if context:
            stage('trace', lambda: artifacts.stop_trace(context))
            stage('context', context.close)
        if browser: stage('browser', browser.close)
        if playwright: stage('playwright', playwright.stop)
        if not failed:
            for model_id in models:
                def remove_model(model_id=model_id):
                    check(http(server.base, 'DELETE', '/api/v1/models/' + str(model_id), token)[0] == 204, 'model cleanup failed')
                    check(http(server.base, 'GET', '/api/v1/models/' + str(model_id), token)[0] == 404, 'model remains')
                stage('model:' + str(model_id), remove_model)
            if storage_id:
                def remove_storage():
                    check(http(server.base, 'DELETE', '/api/v1/storages/' + str(storage_id), token)[0] == 204, 'storage cleanup failed')
                    check(http(server.base, 'GET', '/api/v1/storages/' + str(storage_id), token)[0] == 404, 'storage remains')
                    poll(lambda: lab.inspect_mount(server.storage_root / 'nfs'), lambda mounts: mounts == [], 'agent did not unmount deleted storage')
                stage('storage', remove_storage)
        remaining = lab.cleanup(preserve=failed)
        if failed:
            report['preserved_resources'] = [{'kind': 'container', 'name': name,
                'retention': report['private_state_retention'],
                'cleanup': [*lab.cli, 'rm', name]} for name in lab.names]
        report['remaining_resources'].extend(remaining)
        report['cleanup_steps'].append({'kind': 'containers-and-relay', 'ok': not remaining})
        def stop_server(): check(server.stop(), 'owned server did not stop')
        stage('server', stop_server)
        report['cleanup_ok'] = not failed and not report['remaining_resources']
        if report['cleanup_ok']:
            report['evidence'].append({'layer': 'cleanup', 'model_registrations_absent': models,
                'storage_absent': storage_id, 'kernel_mount_absent': True, 'containers_absent': lab.names,
                'server_stopped': True, 'private_state_retention': report['private_state_retention']})
        report['status'] = 'PASS' if report.get('business_complete') and report['cleanup_ok'] else 'FAIL'
        artifacts.write_json('report.json', report)
        try:
            artifacts.scan(); report['artifact_scan'] = 'PASS'
        except Exception as error:
            report['status'] = 'FAIL'; report['artifact_error'] = artifacts.redact(str(error))
        artifacts.write_json('report.json', report)
        print(json.dumps({'run_id': run_id, 'status': report['status'], 'report': str(artifacts.directory / 'report.json'), 'error': report.get('error')}))
    return report['status'] == 'PASS'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--docker-host', required=True)
    parser.add_argument('--fixture-image', required=True)
    parser.add_argument('--fixture-root', type=Path, required=True)
    parser.add_argument('--relay-address', required=True)
    parser.add_argument('--server-bin', type=Path, required=True)
    parser.add_argument('--agent-bin', type=Path, required=True)
    parser.add_argument('--victoria-bin-dir', type=Path, required=True)
    parser.add_argument('--browser-executable', type=Path, required=True)
    parser.add_argument('--locale', choices=['en', 'zh'], default='en')
    os.umask(0o077)
    return 0 if run(parser.parse_args()) else 1


if __name__ == '__main__':
    sys.exit(main())
