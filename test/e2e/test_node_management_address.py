"""Offline lifetime and isolation checks for the management-address browser case."""
import copy
import contextlib
import io
import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import node_management_address as case


class AddressCleanup(unittest.TestCase):
    def clean(self, delete_status=200, lost_response=False):
        rows = {'owned': {'uuid': 'owned', 'name': 'e2e-owned'},
                'other': {'uuid': 'other', 'name': 'e2e-other'}}
        report = {'owned_node_name': 'e2e-owned', 'owned_node_uuid': None if lost_response else 'owned'}
        failures, calls = [], []
        def http(base, method, path, token):
            calls.append((method, path))
            if path.startswith(case.NODES + '?'):
                return 200, {'items': list(rows.values())}
            ident = path.split('/')[4].split('?')[0]
            if method == 'GET': return (200, rows[ident]) if ident in rows else (404, None)
            if delete_status == 200: rows.pop(ident)
            return delete_status, None
        def stage(kind, action):
            try: action()
            except Exception as error: failures.append((kind, str(error)))
        with patch.object(case, 'http', side_effect=http):
            case.cleanup_node(SimpleNamespace(base='http://fixture'), 'token', report, stage)
        return rows, report, failures, calls

    def test_lost_create_response_recovers_only_the_exact_owned_name(self):
        rows, report, failures, calls = self.clean(lost_response=True)
        self.assertEqual(set(rows), {'other'})
        self.assertIsNone(report['owned_node_uuid'])
        self.assertEqual(failures, [])
        self.assertIn(('GET', case.NODES + '/owned'), calls)

    def test_failed_delete_keeps_ownership_and_is_not_a_clean_run(self):
        rows, report, failures, calls = self.clean(delete_status=500)
        self.assertIn('owned', rows)
        self.assertEqual(report['owned_node_uuid'], 'owned')
        self.assertEqual(failures[0][0], 'node owned')
        self.assertEqual(calls[-1], ('GET', case.NODES + '/owned'))

    def test_success_response_without_disappearance_is_not_cleanup(self):
        report = {'owned_node_name': 'e2e-owned', 'owned_node_uuid': 'owned'}
        failures = []
        def stage(kind, action):
            try: action()
            except Exception as error: failures.append(str(error))
        with patch.object(case, 'http', side_effect=[(200, {}), (200, {'uuid': 'owned'})]):
            case.cleanup_node(SimpleNamespace(base='http://fixture'), 'token', report, stage)
        self.assertTrue(failures)
        self.assertEqual(report['owned_node_uuid'], 'owned')


class AddressAgent(unittest.TestCase):
    def test_agent_has_no_runtime_and_keeps_token_out_of_argv(self):
        log_path = Mock()
        with patch.object(case.subprocess, 'Popen') as popen, \
             patch.dict(case.os.environ, {'AISEED_FAKE_GPU': 'A100x2', 'AISEED_FAKE_GPU_NO_INJECT': '1'}):
            case.start_agent(Path('/agent'), 'http://fixture', 'private-node-token', Path('/state'), log_path)
        argv = popen.call_args.args[0]
        self.assertEqual(argv[argv.index('--driver') + 1], 'none')
        self.assertNotIn('private-node-token', argv)
        env = popen.call_args.kwargs['env']
        self.assertEqual(env['AISEED_TOKEN'], 'private-node-token')
        self.assertNotIn('AISEED_FAKE_GPU', env)
        self.assertNotIn('AISEED_FAKE_GPU_NO_INJECT', env)

    def test_spawn_failure_closes_its_log(self):
        log_path = Mock()
        with patch.object(case.subprocess, 'Popen', side_effect=OSError('spawn refused')):
            with self.assertRaises(OSError):
                case.start_agent(Path('/agent'), 'http://fixture', 'token', Path('/state'), log_path)
        log_path.open.return_value.close.assert_called_once()


class AddressRunner(unittest.TestCase):
    def test_missing_binary_is_blocked_infrastructure_with_clean_shutdown(self):
        with tempfile.TemporaryDirectory() as directory:
            args = SimpleNamespace(server_bin=Path(directory) / 'missing-server',
                agent_bin=Path(directory) / 'missing-agent', victoria_bin_dir=Path(directory),
                locale='en', artifact_dir=Path(directory) / 'report', target_ref='HEAD', mutation=None)
            with contextlib.redirect_stdout(io.StringIO()):
                self.assertFalse(case.run(args))
            report = json.loads((args.artifact_dir / 'report.json').read_text())
            self.assertEqual(report['status'], 'BLOCKED_INFRA')
            self.assertTrue(report['environment_cleanup_ok'])

    def invoke(self, broken=None, business_failure=False, missing_execution=False):
        artifacts = Mock(directory=Path('/tmp/address-harness'), private=Path('/tmp/address-harness/private'))
        artifacts.redact.side_effect = lambda value: value
        captured = {}
        artifacts.write_json.side_effect = lambda name, value: captured.update(copy.deepcopy(value)) if name == 'report.json' else None
        server = Mock(base='http://127.0.0.1:8800')
        server.stop.return_value = True
        play, browser, context, agent, log = Mock(), Mock(), Mock(), Mock(), Mock()
        agent.poll.return_value = 0
        play.chromium.launch.return_value = browser
        browser.new_context.return_value = context
        context.request.post.return_value.status = 200
        context.cookies.return_value = []
        if broken:
            handle = {'context': context.close, 'browser': browser.close,
                      'playwright': play.stop, 'server': server.stop, 'log': log.close}[broken]
            handle.side_effect = OSError('injected ' + broken + ' failure')
        def exercise(page, server, artifacts, report, locale, node, token, holder, node_token, args):
            if business_failure: raise AssertionError('injected business failure')
            report['evidence'] = [{'layer': layer} for layer in ('ui', 'request', 'persistence', 'execution')
                                  if not (missing_execution and layer == 'execution')]
        exercise.__name__ = 'exercise_address'
        def http(base, method, path, *args, **kwargs):
            if path.endswith('/login'): return 200, {'token': 'admin-token'}
            if method == 'POST': return 201, {'node': {'uuid': 'owned', 'name': 'e2e-owned'}, 'token': 'node-token'}
            if method == 'DELETE': return 200, {}
            return 404, None
        args = SimpleNamespace(server_bin=Path('/server'), agent_bin=Path('/agent'),
            victoria_bin_dir=Path('/victoria'), locale='en', artifact_dir=None, target_ref='HEAD', mutation=None)
        with patch.object(case, 'Artifacts', return_value=artifacts), \
             patch.object(case, 'LocalServer', return_value=server), \
             patch.object(case, 'sync_playwright', return_value=Mock(start=Mock(return_value=play))), \
             patch.object(case, 'start_agent', return_value=(agent, log)), \
             patch.object(case, 'wait_state', return_value={'state': 'online', 'runtime_driver': ''}), \
             patch.object(case, 'exercise_address', exercise), \
             patch.object(case, 'http', side_effect=http), \
             patch.object(case, 'digest', return_value='fixture-digest'), \
             patch.object(case.Path, 'mkdir'), \
             patch.object(case.subprocess, 'check_output', side_effect=lambda *a, **k: 'fixture-sha' if k.get('text') else b''), \
             patch('builtins.print'):
            result = case.run(args)
        for handle in (context.close, browser.close, play.stop, server.stop, log.close):
            handle.assert_called_once()
        return result, captured

    def test_business_evidence_and_clean_shutdown_required_for_pass(self):
        result, report = self.invoke()
        self.assertTrue(result)
        self.assertEqual(report['status'], 'PASS')

    def test_failure_closing_any_handle_does_not_skip_others_or_pass(self):
        for handle in ('context', 'browser', 'playwright', 'server', 'log'):
            with self.subTest(handle=handle):
                result, report = self.invoke(broken=handle)
                self.assertFalse(result)
                self.assertEqual(report['status'], 'FAIL_TEST')
                self.assertTrue(report['remaining_resources'])

    def test_business_failure_is_not_erased_by_successful_cleanup(self):
        result, report = self.invoke(business_failure=True)
        self.assertFalse(result)
        self.assertIn('injected business failure', report['failure'])
        self.assertTrue(report['environment_cleanup_ok'])

    def test_missing_agent_execution_evidence_cannot_pass(self):
        self.assertFalse(self.invoke(missing_execution=True)[0])


if __name__ == '__main__':
    unittest.main()
