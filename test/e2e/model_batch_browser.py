"""Model batch deletion through a real browser, server and SQLite.

Run: python3 test/e2e/model_batch_browser.py --locale en
Metadata-only fixtures prove selection snapshots and partial results. No agent,
physical model deletion, deployment lifecycle or GPU execution is claimed.
"""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import sys
import uuid
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright
from local_browser_fixture import ADMIN_PASSWORD, Artifacts, LocalServer, ROOT, digest, http
from platform_token_read_revoke import button, check

MODELS = '/api/v1/models'
BATCH = MODELS + '/batch/delete'


def run(args):
    run_id = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ') + '-' + uuid.uuid4().hex[:8]
    artifacts = Artifacts(args.artifact_dir or ROOT / 'secrets/e2e' / ('parity-model-batch-' + run_id))
    server = LocalServer(args.server_bin, artifacts.private, auto_check_updates=False,
                         victoria_bin_dir=args.victoria_bin_dir)
    report = {
        'contract': 'aiseed/model-batch-snapshot', 'run_id': run_id, 'status': 'NOT_RUN',
        'locale': args.locale, 'timezone': 'Asia/Shanghai', 'retries': 0,
        'source_sha': subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, text=True).strip(),
        'working_tree': 'dirty' if subprocess.check_output(['git', 'status', '--porcelain'], cwd=ROOT) else 'clean',
        'server_sha256': digest(args.server_bin), 'test_sha256': digest(Path(__file__)),
        'coverage_manifest_sha256': digest(ROOT / 'test/e2e/coverage/model-batch-snapshot.json'),
        'lane': 'local-real-server-sqlite', 'identity': 'admin login session', 'fixture_version': 1,
        'scope': 'metadata registrations; real browser/management API/SQLite; no management mocks',
        'not_covered': ['deployment batch lifecycle and agent execution', 'physical model files',
                        'complete table and dialog control matrices', '100-item limit and request cancellation'],
        'evidence': [], 'remaining_resources': [], 'command': [sys.executable, *sys.argv],
    }
    token = playwright = browser = context = None
    owned = []
    failed = False
    try:
        server.start()
        code, login = http(server.base, 'POST', '/api/v1/auth/login',
                           body={'username': 'admin', 'password': ADMIN_PASSWORD})
        check(code == 200, 'fixture login failed')
        token = login['token']; artifacts.remember(token)
        prefix = 'e2e-' + run_id

        def create(suffix):
            name = prefix + '-' + suffix
            code, model = http(server.base, 'POST', MODELS, token, {
                'source': 'huggingface', 'source_id': 'e2e/' + name, 'name': name,
                'browser_metadata': True,
                'config_raw': '{"model_type":"llama","architectures":["LlamaForCausalLM"]}',
            })
            if code == 201: owned.append(model['id'])
            check(code == 201, f'fixture model HTTP {code}: {model}')
            return model

        models = [create(str(i)) for i in range(3)]
        text = json.loads((ROOT / 'ui/src/i18n/locales' / args.locale / 'resourceBatch.json').read_text())
        model_text = json.loads((ROOT / 'ui/src/i18n/locales' / args.locale / 'models.json').read_text())
        common = json.loads((ROOT / 'ui/src/i18n/locales' / args.locale / 'common.json').read_text())
        playwright = sync_playwright().start()
        browser = playwright.chromium.launch(headless=True, channel=None if args.browser_executable else 'chrome',
                    executable_path=str(args.browser_executable) if args.browser_executable else None)
        report['browser_version'] = browser.version
        context = browser.new_context(base_url=server.base, viewport={'width': 1440, 'height': 1000},
                    locale='zh-CN' if args.locale == 'zh' else 'en-US', timezone_id='Asia/Shanghai')
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(args.locale)
                                + '); localStorage.setItem("aiseed-model-view", "list");')
        response = context.request.post('/api/v1/auth/login', data={'username': 'admin', 'password': ADMIN_PASSWORD})
        check(response.status == 200, 'browser login failed')
        for cookie in context.cookies(): artifacts.remember(cookie['value'])
        artifacts.start_trace(context)
        page = context.new_page(); errors = []
        page.on('pageerror', lambda error: errors.append(str(error)))
        page.goto('/models')
        group = page.get_by_role('group', name=text['label'], exact=True)
        expect(group).to_be_visible()
        expect(button(group, text['action']['modelDelete'])).to_be_disabled()
        with page.expect_response(lambda r: urlsplit(r.url).path == MODELS
                                  and parse_qs(urlsplit(r.url).query).get('q') == [prefix]) as searched:
            page.get_by_role('textbox', name=model_text['filter']['searchAria'], exact=True).fill(prefix)
        check(searched.value.status == 200, 'filtered model list failed')
        check(sorted(item['id'] for item in searched.value.json()['items']) == sorted(owned),
              'filtered list includes other registrations')
        for model in models: expect(page.get_by_role('button', name=model['name'], exact=True)).to_be_visible()
        button(group, text['selectFilter']).click()
        with page.expect_response(lambda r: urlsplit(r.url).path == BATCH + '/preview'
                                  and r.request.method == 'POST') as pending:
            button(group, text['action']['modelDelete']).click()
        preview_response = pending.value
        check(preview_response.status == 200, 'batch preview failed')
        preview = preview_response.json(); selection = preview_response.request.post_data_json
        check(set(selection) == {'filter'} and selection['filter'].get('q') == prefix,
              'preview is not based on the actual current filter')
        ids = [item['id'] for item in preview['items']]
        check(sorted(ids) == sorted(owned) and len(ids) == 3, 'preview changed the selected ID set')
        check(all(item['status'] == 'eligible' for item in preview['items']), 'fixture registrations are not eligible')
        dialog = page.get_by_role('dialog')
        expect(dialog).to_be_visible()
        for model in models: expect(dialog.get_by_text(model['name'], exact=True)).to_be_visible()
        expect(dialog.get_by_text(text['registrationOnly'], exact=True)).to_be_visible()
        # Concurrent changes use real independent management requests. The new
        # matching registration must never enter an already confirmed snapshot.
        removed = models[1]['id']
        check(http(server.base, 'DELETE', MODELS + '/' + str(removed), token)[0] == 204,
              'concurrent fixture deletion failed')
        late = create('late')
        with page.expect_response(lambda r: urlsplit(r.url).path == BATCH
                                  and r.request.method == 'POST') as pending:
            button(dialog, text['confirm']).click()
        executed = pending.value
        check(executed.status == 200, 'partial-result batch did not return its result')
        check(executed.request.post_data_json == {'ids': ids}, 'execution did not freeze exact preview IDs')
        result = executed.json()
        check([item['id'] for item in result['items']] == ids, 'result ID order changed')
        check({item['id']: item['status'] for item in result['items']} == {
            model['id']: 'failed' if model['id'] == removed else 'succeeded' for model in models},
            'partial-result statuses differ from actual mutations')
        for item in result['items']:
            row = dialog.get_by_role('listitem').filter(has_text=next(m['name'] for m in models if m['id'] == item['id']))
            expect(row.get_by_text(text['status'][item['status']], exact=True)).to_be_visible()
        check(all(http(server.base, 'GET', MODELS + '/' + str(m['id']), token)[0] == 404 for m in models),
              'deleted registrations remain in independent reads')
        check(http(server.base, 'GET', MODELS + '/' + str(late['id']), token)[0] == 200,
              'late matching registration was deleted without confirmation')
        page.screenshot(path=artifacts.directory / 'partial-results.png')
        button(dialog.locator('[data-slot="dialog-footer"]'), common['actions']['close']).click()
        expect(dialog).not_to_be_visible()
        page.reload()
        expect(page.get_by_role('button', name=late['name'], exact=True)).to_be_visible()
        for model in models: expect(page.get_by_role('button', name=model['name'], exact=True)).to_have_count(0)
        expect(button(page.get_by_role('group', name=text['label'], exact=True), text['action']['modelDelete'])).to_be_disabled()
        check(errors == [], 'browser errors: ' + repr(errors))
        report['evidence'].append({'preview_request': selection, 'preview': preview,
            'execution_request': executed.request.post_data_json, 'execution_result': result,
            'deleted_ids': [m['id'] for m in models], 'late_id_preserved_after_reload': late['id'],
            'browser_errors': errors})
        artifacts.stop_trace(context)
        context.close(); context = None
        browser.close(); browser = None
        report['business_complete'] = True
    except Exception as error:
        failed = True; report['error'] = artifacts.redact(str(error))
        if context and context.pages:
            try:
                page = context.pages[-1]
                artifacts.write_json('failure-aria.json', {'tree': page.locator('body').aria_snapshot()})
                page.screenshot(path=artifacts.directory / 'failure.png')
            except Exception as diagnostic_error:
                report['diagnostic_error'] = artifacts.redact(str(diagnostic_error))
    finally:
        def stage(kind, action):
            nonlocal failed
            try: action()
            except Exception as error:
                failed = True
                report['remaining_resources'].append({'kind': kind, 'error': artifacts.redact(str(error))})
        if context:
            stage('trace', lambda: artifacts.stop_trace(context))
            stage('context', context.close)
        if browser: stage('browser', browser.close)
        if playwright: stage('playwright', playwright.stop)
        for model_id in owned:
            def remove(model_id=model_id):
                path = MODELS + '/' + str(model_id)
                code, _ = http(server.base, 'GET', path, token)
                check(code in (200, 404), f'cleanup read HTTP {code}')
                if code == 200: check(http(server.base, 'DELETE', path, token)[0] == 204, 'cleanup delete failed')
                check(http(server.base, 'GET', path, token)[0] == 404, 'owned registration remains')
            stage('model:' + str(model_id), remove)
        def stop_server():
            check(server.stop(), 'server did not stop'); report['server_stopped'] = True
        stage('server', stop_server)
        report['private_state'] = 'private SQLite and logs retained for seven days; remove only this run directory after diagnosis'
        report['status'] = 'PASS' if report.get('business_complete') and not failed and not report['remaining_resources'] else 'FAIL'
        artifacts.write_json('report.json', report)
        try: artifacts.scan()
        except Exception as error:
            report['status'] = 'FAIL'; report['artifact_error'] = artifacts.redact(str(error))
            artifacts.write_json('report.json', report)
        print(json.dumps({'run_id': run_id, 'locale': args.locale, 'status': report['status'],
                          'report': str(artifacts.directory / 'report.json'), 'error': report.get('error')}), flush=True)
    return report['status'] == 'PASS'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--locale', choices=['en', 'zh'], default='en')
    parser.add_argument('--server-bin', type=Path, default=ROOT / 'bin/aiseed')
    parser.add_argument('--victoria-bin-dir', type=Path, default=ROOT / 'data/victoria-bin')
    parser.add_argument('--artifact-dir', type=Path)
    parser.add_argument('--browser-executable', type=Path)
    args = parser.parse_args(); os.umask(0o077)
    return 0 if run(args) else 1


if __name__ == '__main__':
    sys.exit(main())
