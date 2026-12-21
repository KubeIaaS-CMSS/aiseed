"""Real filesystem failure and process restart for the directory browser lane.

No control-plane request or agent RPC is mocked. A readable but unwritable
owned subdirectory makes physical cleanup fail after its durable receipt.
"""
import json
import os
import shutil
import subprocess
import threading
import time
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect
from local_browser_fixture import ADMIN_PASSWORD, ROOT, http
from platform_token_read_revoke import button, check


def restart_server(server):
    """Keep the fixture's port lease and data; replace only its real process."""
    args = server.process.args
    old_pid = server.process.pid
    server.process.terminate()
    server.process.wait(timeout=30)
    server.reader.join(timeout=10)
    check(not server.reader.is_alive(), 'old server log reader did not stop')
    server.process = subprocess.Popen(args, cwd=ROOT,
        env=dict(os.environ, AISEED_ADMIN_PASSWORD=ADMIN_PASSWORD),
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    process = server.process
    ready = threading.Event()
    listening = []

    def collect():
        with (server.work / 'server-after-restart.log').open('w') as log:
            for line in process.stdout:
                log.write(line); log.flush()
                if 'msg="server listening"' in line:
                    listening.append(True); ready.set()
        ready.set()

    server.reader = threading.Thread(target=collect, daemon=True)
    server.reader.start()
    check(ready.wait(40) and listening and process.poll() is None,
          'server failed restart readiness; inspect private logs')
    check(http(server.base, 'GET', '/healthz')[0] == 200, 'restarted server is unhealthy')
    return {'before': old_pid, 'after': process.pid}


def exercise_recovery(page, server, artifacts, report, texts, token, node_uuid,
                      agent, log, directory, register, snapshot):
    check(os.geteuid() != 0, 'directory recovery requires an unprivileged agent for the real permission failure')
    protected = directory / 'protected'
    protected.mkdir()
    (protected / 'keep.txt').write_bytes(b'old operation bytes\n')
    model_id = register(directory, 'e2e-' + report['run_id'] + '-recovery')
    code, before = http(server.base, 'GET', '/api/v1/models/' + str(model_id), token)
    check(code == 200 and len(before.get('nodes', [])) == 1, 'recovery fixture has no unique node copy')
    storage_id = before['nodes'][0]['storage_id']
    protected.chmod(0o555)
    try:
        page.goto('/models?detail=' + str(model_id))
        button(page, texts['files']['deleteOnNode']).click()
        confirm = page.locator('.ant-popconfirm')
        expect(confirm).to_be_visible()
        path = '/api/v1/models/' + str(model_id) + '/nodes/' + node_uuid
        with page.expect_response(lambda r: urlsplit(r.url).path == path and r.request.method == 'DELETE') as pending:
            button(confirm, texts['action']['delete']).click()
        response = pending.value
        check(response.status == 409, f'real cleanup failure HTTP {response.status}: {response.text()}')
        check(response.request.post_data is None and parse_qs(urlsplit(response.url).query) == {'storage_id': [str(storage_id)]},
              'directory deletion request contract drift')
        code, stored = http(server.base, 'GET', '/api/v1/models/' + str(model_id), token)
        copies = stored.get('nodes', [])
        check(code == 200 and len(copies) == 1 and copies[0]['state'] == 'deleting'
              and copies[0]['node_uuid'] == node_uuid,
              'uncertain deletion was not independently observed as withdrawn')
        check(not directory.exists(), 'old directory was not atomically detached')
        journals = list(directory.parent.glob('.aiseed-evictions/*/data/protected'))
        check(len(journals) == 1 and (journals[0] / 'keep.txt').read_bytes() == b'old operation bytes\n',
              'failure did not retain exactly the detached old bytes')
        journal = journals[0]
        # Stop the node before changing the owned fault. Startup recovery must
        # wait for this same receipt owner rather than choosing another node.
        agent_args = agent.args
        old_agent_pid = agent.pid
        agent.terminate(); agent.wait(timeout=15)
        shutil.copytree(ROOT / 'test/e2e/testdata/fake-model', directory)
        (directory / 'replacement.txt').write_bytes(b'new path must survive replay\n')
        replacement_hashes = snapshot(directory)
        journal.chmod(0o755)
        process_restart = restart_server(server)
        # Return ownership to the caller immediately after spawn, including on
        # any later assertion failure; its finally always stops the new process.
        restarted = subprocess.Popen(agent_args, stdout=log, stderr=subprocess.STDOUT,
                                     env=dict(os.environ, AISEED_USAGE_REPORT='off'))
        report['_restarted_agent'] = restarted
        deadline = time.monotonic() + 75
        wake = threading.Event()
        while True:
            code, current = http(server.base, 'GET', '/api/v1/models/' + str(model_id), token)
            if code == 200 and current.get('nodes', []) == []:
                break
            check(restarted.poll() is None, 'receipt owner exited during recovery')
            check(time.monotonic() < deadline, 'controller did not recover persisted directory deletion')
            wake.wait(0.1)
        check(not journal.parent.exists(), 'detached old bytes remain after acknowledgment')
        check(snapshot(directory) == replacement_hashes, 'recovery deleted or changed the replacement directory')
        page.reload()
        expect(button(page, texts['files']['deleteOnNode'])).to_have_count(0)
        detail = {'case': 'permission-failure-and-process-restart',
            'request': {'method': 'DELETE', 'path': path,
                        'query': {'storage_id': [str(storage_id)]}, 'body': None, 'status': 409},
            'withdrawn_state': copies[0]['state'], 'server_processes': process_restart,
            'agent_processes': {'before': old_agent_pid, 'after': restarted.pid},
            'independent_final_copy_count': 0, 'detached_bytes_removed': True,
            'replacement_sha256': replacement_hashes, 'replacement_preserved': True}
        report['evidence'].extend([
            {'layer': 'request', 'case': detail['case'], **detail['request']},
            {'layer': 'persistence', 'case': detail['case'], 'model_id': model_id,
             'state_before_restart': copies[0]['state'], 'node_copies_after_restart': []},
            {'layer': 'ui', 'case': detail['case'], 'delete_action_after_reload': False},
            {'layer': 'execution', 'case': detail['case'], 'server_processes': process_restart,
             'agent_processes': detail['agent_processes']},
            {'layer': 'runtime', **detail},
        ])
        artifacts.write_json('directory-recovery.json', detail)
        return restarted
    finally:
        # Restore only this run's protected fixture so failure diagnosis and
        # eventual scoped cleanup do not inherit an inaccessible directory.
        if protected.exists():
            protected.chmod(0o755)
        for old in directory.parent.glob('.aiseed-evictions/*/data/protected'):
            old.chmod(0o755)
