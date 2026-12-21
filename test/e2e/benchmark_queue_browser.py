"""Real browser, SQLite and benchmark executor conflict-queue mainline.

E2E standard: test/e2e/browser-e2e-testing-standard.md
python3 test/e2e/benchmark_queue_browser.py --locale en
The external OpenAI endpoint alone is a fixture. No agent/GPU is claimed.
"""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import traceback
from urllib.parse import urlsplit
import uuid

from playwright.sync_api import expect, sync_playwright
from benchmark_fixture import BenchmarkEndpoint
from benchmark_support import strings, format_text, action, confirm_popconfirm
from benchmark_evidence import validate_usage, validate_csv
from evaluation_external import upload_tokenizer
from local_browser_fixture import ADMIN_PASSWORD, Artifacts, LocalServer, ROOT, digest, http
from platform_token_read_revoke import button, check
from deployment_replica_fixture import strict

BENCHMARKS = '/api/v1/benchmarks'
CONTRACT = 'aiseed/benchmark/conflict-queue'


def cleanup_runs(server, token, report, stage):
    """Recover lost create responses by exact owned name; reclaim IDs independently."""
    ids = set(report['owned_ids'])
    def inventory():
        code, listed = http(server.base, 'GET', BENCHMARKS, token)
        check(code == 200, f'queue cleanup inventory HTTP {code}')
        ids.update(item['id'] for item in listed['items'] if item['name'] in report['owned_names'])
        report['owned_ids'] = sorted(ids)
    stage('benchmark inventory', inventory)
    for ident in sorted(ids):
        def remove(ident=ident):
            path = BENCHMARKS + '/' + str(ident)
            code, document = http(server.base, 'GET', path, token)
            check(code in (200, 404), f'queue cleanup read {ident} HTTP {code}')
            if code == 200:
                if not document['ended']:
                    status = http(server.base, 'POST', path + '/cancel', token, {})[0]
                    check(status == 200, f'queue cleanup cancel {ident} HTTP {status}')
                status = http(server.base, 'DELETE', path, token)[0]
                check(status == 204, f'queue cleanup delete {ident} HTTP {status}')
            check(http(server.base, 'GET', path, token)[0] == 404, f'queue run {ident} remains after cleanup')
        stage('benchmark ' + str(ident), remove)


def finish_status(report, failed, required):
    layers = {item['layer'] for item in report['evidence']}
    return ('PASS' if report.get('business_complete') and not failed
            and report.get('environment_cleanup_ok') and set(required) <= layers else 'FAIL_TEST')


def timestamp(value):
    return datetime.fromisoformat(value.replace('Z', '+00:00')).timestamp()


# Contract: aiseed/benchmark/conflict-queue
# Mainline: Hold a measured request → refuse conflict → cancel without writing →
# explicit queue persists without load → cancel queued run → release holder →
# automatic admission measures only its own window → independent GET/CSV.
def exercise_queue(page, server, artifacts, report, locale, endpoint, token):
    ui, dictionary = strings(locale)
    wizard = ui['wizard']
    errors, ledger, bad_responses, console_errors = [], [], [], []
    page.on('pageerror', lambda error: errors.append(str(error)))
    page.on('response', lambda r: bad_responses.append({'method': r.request.method,
        'path': urlsplit(r.url).path, 'status': r.status}) if r.status >= 400 else None)
    page.on('console', lambda message: console_errors.append({'text': message.text,
        'location': message.location}) if message.type == 'error' else None)
    page.on('request', lambda r: ledger.append({'path': urlsplit(r.url).path,
        'method': r.method, 'body': r.post_data_json})
        if r.method == 'POST' and urlsplit(r.url).path == BENCHMARKS else None)
    names = {suffix: 'e2e-' + report['run_id'] + '-' + suffix for suffix in ('holder', 'canceled', 'admitted')}
    # Register names before the first POST, including the lost-response path.
    report['owned_names'] = list(names.values())
    owned = report['owned_ids']

    def read(ident):
        code, document = http(server.base, 'GET', BENCHMARKS + '/' + str(ident), token)
        check(code == 200, f'benchmark {ident} GET HTTP {code}: {document}')
        return document

    def wait(ident, predicate, description):
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline:
            document = read(ident)
            report['last_observation'] = document
            if predicate(document): return document
            page.wait_for_timeout(100)
        raise AssertionError(description + ': ' + repr(document))

    def prepare(suffix):
        report['last_step'] = 'configure ' + suffix
        page.goto(server.base + '/evaluations')
        action(page, ui['list']['new']).click()
        drawer = page.get_by_role('dialog')
        drawer.get_by_text(dictionary['modes']['grid']['label'], exact=True).click()
        button(drawer, wizard['next']).click()
        drawer.get_by_text(wizard['externalEndpoint'], exact=True).click()
        drawer.get_by_label(wizard['name'], exact=True).fill(names[suffix])
        drawer.get_by_label(wizard['baseUrl'], exact=True).fill(endpoint.base)
        drawer.get_by_label('API Key', exact=True).fill(endpoint.api_key)
        action(drawer, wizard['probe']).click()
        expect(drawer.get_by_text(format_text(wizard['probeSuccess'], count=1), exact=True)).to_be_visible()
        button(drawer, wizard['next']).click()
        for label, value in (('isl', '16'), ('osl', '8'), ('samplesPerChannel', '1'), ('concurrencyList', '1')):
            drawer.get_by_label(wizard[label], exact=True).fill(value)
        drawer.get_by_text(wizard['advanced'], exact=True).click()
        drawer.get_by_label(wizard['warmupRequests'], exact=True).fill('0')
        drawer.get_by_label(wizard['requestTimeout'], exact=True).fill('300')
        upload_tokenizer(page, drawer, wizard, artifacts)
        return drawer

    def submit(control):
        with page.expect_response(lambda r: r.request.method == 'POST' and urlsplit(r.url).path == BENCHMARKS) as pending:
            control.click()
        response = pending.value
        return response, response.request.post_data_json

    def accept(response):
        check(response.status == 202, f'benchmark create HTTP {response.status}: {response.text()}')
        run = response.json(); owned.append(run['id'])
        page.wait_for_url(server.base + '/evaluations/' + str(run['id']))
        return run

    endpoint.hold_next_request()
    drawer = prepare('holder')
    holder, holder_body = submit(button(drawer, wizard['start']))
    holder = accept(holder)
    check(endpoint.hold_reached.wait(30), 'holder never reached the measured endpoint')
    wait(holder['id'], lambda d: d['state'] == 'running', 'holder was not running')
    check(len(endpoint.snapshot()['requests']) == 1, 'holder sent unexpected measured requests')

    def queued(suffix, cancel_once=False):
        drawer = prepare(suffix)
        report['last_step'] = 'conflict refusal for ' + suffix
        refused, body = submit(button(drawer, wizard['start']))
        check(refused.status == 409, f'conflicting create HTTP {refused.status}: {refused.text()}')
        check('conflict_policy' not in body and 'allow_conflict' not in body, 'initial UI bypassed conflict refusal')
        refusal = refused.json()
        check(refusal['params']['run_id'] == holder['id'] and refusal['params']['run_name'] == names['holder']
              and refusal['params']['queue_position'] == 1, 'conflict did not identify exact holder and position')
        def dialog():
            modal = page.get_by_role('dialog').filter(has=page.get_by_text(wizard['conflictTitle'], exact=True))
            expect(modal).to_be_visible()
            expect(modal.get_by_text(format_text(wizard['conflictRun'], id=holder['id'], name=names['holder']), exact=True)).to_be_visible()
            return modal
        modal = dialog()
        if cancel_once:
            before = len(ledger)
            button(modal, wizard['conflictCancel']).click()
            expect(modal).not_to_be_visible()
            check(len(ledger) == before, 'cancel conflict submitted another create')
            code, listed = http(server.base, 'GET', BENCHMARKS, token)
            check(code == 200 and all(item['name'] != names[suffix] for item in listed['items']),
                  'cancel conflict created a run')
            refused_again, again = submit(button(drawer, wizard['start']))
            check(refused_again.status == 409, 'conflict unexpectedly disappeared')
            strict(again, body, 'canceled conflict retained exact draft')
            modal = dialog()
        report['last_step'] = 'explicit queue for ' + suffix
        response, sent = submit(button(modal, format_text(wizard['conflictQueue'], position=1)))
        strict(sent, {**body, 'conflict_policy': 'queue'}, 'queue exact original draft and explicit policy')
        run = accept(response)
        persisted = read(run['id'])
        check(persisted['state'] == 'queued' and persisted['queue']['position'] == 1,
              'conflicting run was not persisted as first queued')
        blockers = persisted['queue']['blockers']
        check(blockers and all(item['run_id'] == holder['id'] and item['run_name'] == names['holder']
              for item in blockers), 'queue blockers drifted')
        check(not persisted.get('admitted_at') and not persisted.get('started_at')
              and persisted['queue_wait_ms'] is None and not persisted.get('points'),
              'queued run claimed admission, execution or measured points')
        title = format_text(ui['utility']['verdict']['queuedTitle'], position=1)
        expect(page.get_by_text(title, exact=True)).to_be_visible()
        page.reload()
        expect(page.get_by_text(title, exact=True)).to_be_visible()
        check(read(run['id'])['state'] == 'queued' and len(endpoint.snapshot()['requests']) == 1,
              'queued run sent load while the holder was active')
        report['evidence'].append({'layer': 'persistence', 'queued': persisted})
        return run

    canceled = queued('canceled', cancel_once=True)
    report['last_step'] = 'cancel a queued run'
    with page.expect_response(lambda r: r.request.method == 'POST'
                              and urlsplit(r.url).path == BENCHMARKS + f'/{canceled["id"]}/cancel') as pending:
        action(page, ui['detail']['cancel']).click()
        confirm_popconfirm(page)
    check(pending.value.status == 200, f'queued cancel HTTP {pending.value.status}')
    canceled = read(canceled['id'])
    check(canceled['state'] == 'canceled' and not canceled.get('admitted_at')
          and not canceled.get('started_at') and canceled['queue_wait_ms'] is None,
          'queued cancellation admitted or measured the run')
    check(len(endpoint.snapshot()['requests']) == 1, 'canceled queued run reached the endpoint')
    admitted = queued('admitted')
    report['last_step'] = 'release holder and observe automatic admission'
    endpoint.release_held()
    wait(holder['id'], lambda d: d['state'] == 'done', 'holder did not finish')
    completed = wait(admitted['id'], lambda d: d['ended'], 'queued run did not terminate')
    check(completed['state'] == 'done' and not completed.get('error'), 'admitted run failed: ' + repr(completed))
    wait_ms = (timestamp(completed['admitted_at']) - timestamp(completed['created_at'])) * 1000
    check(wait_ms > 0 and abs(wait_ms - completed['queue_wait_ms']) < 1.1, 'observed queue wait differs from persisted clock')
    check(timestamp(completed['created_at']) <= timestamp(completed['admitted_at']) <= timestamp(completed['started_at'])
          <= timestamp(completed['ended_at']), 'admission lifecycle order is invalid')
    check(len(completed['points']) == 1, 'admitted run measured another point set')
    point = completed['points'][0]
    snapshot = endpoint.snapshot()
    check(len(snapshot['requests']) == 2 and snapshot['completed'] == 2,
          'queue and cancellation did not produce exactly holder + admitted requests')
    check(all(item['validation'] == [] for item in snapshot['requests']), 'endpoint rejected a benchmark request')
    validate_usage(point, snapshot['requests'][1]['response_usage'])
    check(point['success'] == 1 and point['errors'] == 0, 'admitted point has wrong request outcomes')
    timing = point['long_tail']['evidence']['timing']
    check(timestamp(timing['started_at']) >= timestamp(completed['admitted_at']), 'measurement began while still queued')
    measurement = timestamp(timing['finished_at']) - timestamp(timing['started_at'])
    check(measurement > 0 and abs(point['request_tput'] * measurement - 1) < 0.001,
          'throughput denominator includes queue wait or differs from its measurement window')
    report_response = page.request.get(server.base + BENCHMARKS + f'/{admitted["id"]}/report?format=csv')
    check(report_response.status == 200, 'admitted run CSV failed')
    validate_csv(report_response.text(), point, completed)
    page.reload()
    expect(page.get_by_text(format_text(ui['utility']['verdict']['gridDoneTitle'], count=1), exact=True)).to_be_visible()
    lifecycle = page.get_by_role('list', name=ui['lifecycle']['title'], exact=True)
    for step in ('created', 'admitted', 'started', 'ended'):
        expect(lifecycle.locator('[data-step="' + step + '"]')).to_have_attribute('data-recorded', 'true')
    expected_conflicts = {'method': 'POST', 'path': BENCHMARKS, 'status': 409}
    strict(bad_responses, [expected_conflicts] * 3, 'only the three explicit conflicts may fail in the browser')
    unexpected_console = [item for item in console_errors if not (
        item['text'] == 'Failed to load resource: the server responded with a status of 409 (Conflict)'
        and urlsplit(item['location'].get('url', '')).path == BENCHMARKS)]
    check(not errors and not unexpected_console, 'queue browser errors: ' + repr((errors, unexpected_console)))
    report['browser_errors'] = {'page': errors, 'console': console_errors, 'http': bad_responses}
    report['evidence'].extend([
        {'layer': 'ui', 'conflict_cancel_no_write': True, 'reload_queued_and_done': True, 'lifecycle_steps': 4},
        {'layer': 'request', 'create_ledger': ledger},
        {'layer': 'persistence', 'canceled': canceled, 'completed': completed, 'observed_queue_wait_ms': wait_ms},
        {'layer': 'execution', 'measured_request_count': 2, 'measurement_seconds': measurement,
         'request_tput': point['request_tput'], 'fixture_completed': snapshot['completed']}])


def run(args):
    os.umask(0o077)
    run_id = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ') + '-' + uuid.uuid4().hex[:8]
    artifacts = Artifacts(args.artifact_dir or ROOT / 'secrets/e2e' / ('benchmark-queue-' + run_id))
    server = LocalServer(args.server_bin, artifacts.private, auto_check_updates=False, victoria_bin_dir=args.victoria_bin_dir)
    endpoint = None
    manifest_path = ROOT / 'test/e2e/coverage/benchmark-conflict-queue.json'
    manifest = json.loads(manifest_path.read_text())
    check(manifest['contract_id'] == CONTRACT and manifest['test_function'] == exercise_queue.__name__
          and (ROOT / manifest['test_file']).resolve() == Path(__file__).resolve(), 'queue manifest binding differs')
    report = {'contract': CONTRACT, 'run_id': run_id, 'status': 'NOT_RUN',
        'locale': args.locale, 'timezone': 'UTC', 'viewport': {'width': 1440, 'height': 900}, 'retries': 0,
        'source_sha': subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, text=True).strip(),
        'working_tree': 'dirty' if subprocess.check_output(['git', 'status', '--porcelain'], cwd=ROOT) else 'clean',
        'server_sha256': digest(args.server_bin), 'test_sha256': digest(Path(__file__)),
        'fixture_sha256': digest(ROOT / 'test/e2e/benchmark_fixture.py'),
        'helper_sha256': {name: digest(ROOT / 'test/e2e' / name) for name in
            ('local_browser_fixture.py', 'benchmark_support.py', 'benchmark_evidence.py', 'evaluation_external.py')},
        'coverage_manifest_sha256': digest(manifest_path), 'fixture_version': 1,
        'target_ref': args.target_ref,
        'target_sha': subprocess.check_output(['git', 'rev-parse', args.target_ref], cwd=ROOT, text=True).strip(),
        'not_covered': manifest['missing'], 'product_mutation': args.mutation,
        'lane': 'local-real-server-sqlite-openai-fixture', 'owned_names': [], 'owned_ids': [],
        'evidence': [], 'remaining_resources': [], 'cleanup_steps': [], 'command': [sys.executable, *sys.argv]}
    token = playwright = browser = context = None
    failed = False
    try:
        server.start()
        status, login = http(server.base, 'POST', '/api/v1/auth/login', body={'username': 'admin', 'password': ADMIN_PASSWORD})
        check(status == 200, 'queue fixture login failed')
        token = login['token']; artifacts.remember(token)
        endpoint = BenchmarkEndpoint(api_key=uuid.uuid4().hex).start(); artifacts.remember(endpoint.api_key)
        playwright = sync_playwright().start()
        browser = playwright.chromium.launch(channel='chrome', headless=True)
        report['browser_version'] = browser.version
        context = browser.new_context(viewport=report['viewport'], locale='zh-CN' if args.locale == 'zh' else 'en-US', timezone_id='UTC')
        context.add_init_script('localStorage.setItem("aiseed.locale", ' + json.dumps(args.locale) + ');')
        response = context.request.post(server.base + '/api/v1/auth/login', data={'username': 'admin', 'password': ADMIN_PASSWORD})
        check(response.status == 200, 'queue browser login failed')
        for cookie in context.cookies(): artifacts.remember(cookie['value'])
        artifacts.start_trace(context)
        page = context.new_page()
        page.set_default_timeout(15000)
        exercise_queue(page, server, artifacts, report, args.locale, endpoint, token)
        check(report['test_sha256'] == digest(Path(__file__)) and report['coverage_manifest_sha256'] == digest(manifest_path),
              'queue case or manifest changed during execution')
        report['business_complete'] = True
    except Exception:
        failed = True; report['failure'] = artifacts.redact(traceback.format_exc())
        if context and context.pages:
            try:
                artifacts.write_json('failure-aria.json', {'tree': context.pages[-1].locator('body').aria_snapshot()})
                context.pages[-1].screenshot(path=artifacts.directory / 'failure.png')
            except Exception as error: report['diagnostic_error'] = artifacts.redact(str(error))
    finally:
        def stage(kind, action):
            nonlocal failed
            try:
                action(); report['cleanup_steps'].append({'kind': kind, 'ok': True})
            except Exception as error:
                failed = True
                report['remaining_resources'].append({'kind': kind, 'error': artifacts.redact(str(error)),
                    'reclaim': 'reclaim only this run using owned IDs/names in report.json'})
        if context:
            stage('trace', lambda: artifacts.stop_trace(context))
            stage('context', context.close)
        if browser: stage('browser', browser.close)
        if playwright: stage('playwright', playwright.stop)
        if endpoint: stage('release held request', endpoint.release_held)
        if token:
            cleanup_runs(server, token, report, stage)
        def stop_server(): check(server.stop(), 'queue server did not stop')
        stage('server', stop_server)
        if endpoint:
            def stop_endpoint(): check(endpoint.stop() and endpoint.active_handler_count == 0, 'queue endpoint did not stop')
            stage('endpoint', stop_endpoint)
        report['environment_cleanup_ok'] = not report['remaining_resources']
        if report['environment_cleanup_ok']: report['evidence'].append({'layer': 'cleanup', 'steps': report['cleanup_steps']})
        report['status'] = finish_status(report, failed, manifest['required_evidence'])
        report['private_state'] = 'Private SQLite, trace and logs retained for scoped diagnosis for seven days; use remaining_resources for scoped reclaim.'
        artifacts.write_json('report.json', report)
        try: artifacts.scan()
        except Exception as error:
            report['status'] = 'FAIL_TEST'; report['artifact_error'] = artifacts.redact(str(error))
            artifacts.write_json('report.json', report)
        print(json.dumps({'run_id': run_id, 'status': report['status'], 'report': str(artifacts.directory / 'report.json')}), flush=True)
    return report['status'] == 'PASS'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--locale', choices=['en', 'zh'], default='en')
    parser.add_argument('--server-bin', type=Path, default=ROOT / 'bin/aiseed')
    parser.add_argument('--victoria-bin-dir', type=Path, default=ROOT / 'data/victoria-bin')
    parser.add_argument('--artifact-dir', type=Path)
    parser.add_argument('--target-ref', default='HEAD', help='Comparison target recorded in the report')
    parser.add_argument('--mutation', help='Product mutation label for sensitivity evidence')
    return 0 if run(parser.parse_args()) else 1


if __name__ == '__main__':
    sys.exit(main())
