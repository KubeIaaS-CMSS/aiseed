"""Queue acceptance must preserve ownership and teardown failures."""
import copy
from pathlib import Path
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import benchmark_queue_browser as queue


class QueueCleanup(unittest.TestCase):
    def cleanup(self, failure=None):
        rows = {1: {'id': 1, 'name': 'owned-known', 'ended': False},
                2: {'id': 2, 'name': 'owned-lost-response', 'ended': True},
                3: {'id': 3, 'name': 'other-run', 'ended': True}}
        report = {'owned_ids': [1], 'owned_names': ['owned-known', 'owned-lost-response']}
        deleted, failures = [], []
        def http(base, method, path, token, body=None):
            if path == queue.BENCHMARKS:
                return 200, {'items': list(rows.values())}
            ident = int(path.split('/')[4])
            if method == 'GET': return (200, rows[ident]) if ident in rows else (404, None)
            if method == 'POST':
                rows[ident]['ended'] = True
                return 200, rows[ident]
            deleted.append(ident)
            if ident == 1 and failure:
                if isinstance(failure, Exception): raise failure
                return failure, None
            rows.pop(ident)
            return 204, None
        def stage(kind, action):
            try: action()
            except Exception as error: failures.append((kind, str(error)))
        with patch.object(queue, 'http', side_effect=http):
            queue.cleanup_runs(SimpleNamespace(base='http://fixture'), 'token', report, stage)
        return rows, deleted, failures, report

    def test_lost_response_recovered_without_touching_other_runs(self):
        rows, deleted, failures, report = self.cleanup()
        self.assertEqual(set(rows), {3})
        self.assertEqual(deleted, [1, 2])
        self.assertEqual(report['owned_ids'], [1, 2])
        self.assertEqual(failures, [])

    def test_failed_delete_retains_id_and_continues_other_cleanup(self):
        for failure in (500, OSError('transport closed')):
            with self.subTest(failure=failure):
                rows, deleted, failures, report = self.cleanup(failure)
                self.assertEqual(set(rows), {1, 3})
                self.assertEqual(deleted, [1, 2])
                self.assertEqual(failures[0][0], 'benchmark 1')
                self.assertIn(1, report['owned_ids'])


class QueueRunner(unittest.TestCase):
    def invoke(self, broken=None, business_failure=False, evidence_missing=False):
        artifacts = Mock()
        artifacts.directory = Path('/tmp/queue-harness')
        artifacts.private = artifacts.directory / 'private'
        artifacts.redact.side_effect = lambda value: value
        captured = {}
        artifacts.write_json.side_effect = lambda name, value: captured.update(copy.deepcopy(value)) if name == 'report.json' else None
        server = Mock(base='http://fixture')
        server.stop.return_value = True
        endpoint = Mock(api_key='fixture-key', active_handler_count=0)
        endpoint.start.return_value = endpoint
        endpoint.stop.return_value = True
        play, browser, context = Mock(), Mock(), Mock()
        play.chromium.launch.return_value = browser
        browser.new_context.return_value = context
        context.request.post.return_value.status = 200
        context.cookies.return_value = []
        if broken:
            target, method = {'context': (context, 'close'), 'browser': (browser, 'close'),
                'playwright': (play, 'stop'), 'server': (server, 'stop'),
                'endpoint': (endpoint, 'stop')}[broken]
            getattr(target, method).side_effect = OSError('injected ' + broken + ' close failure')
        def exercise(page, server, artifacts, report, locale, endpoint, token):
            if business_failure: raise AssertionError('injected business failure')
            report['evidence'] = [{'layer': layer} for layer in ('ui', 'request', 'persistence', 'execution')
                                  if not (evidence_missing and layer == 'execution')]
        def http(base, method, path, *args, **kwargs):
            return (200, {'token': 'token'}) if path.endswith('/login') else (200, {'items': []})
        arguments = SimpleNamespace(server_bin=Path('/tmp/server'), victoria_bin_dir=Path('/tmp/victoria'),
            artifact_dir=None, locale='en', target_ref='HEAD', mutation=None)
        # Keep binding validation active while replacing the expensive browser mainline.
        exercise.__name__ = 'exercise_queue'
        with patch.object(queue, 'Artifacts', return_value=artifacts), \
             patch.object(queue, 'LocalServer', return_value=server), \
             patch.object(queue, 'BenchmarkEndpoint', return_value=endpoint), \
             patch.object(queue, 'sync_playwright', return_value=Mock(start=Mock(return_value=play))), \
             patch.object(queue, 'exercise_queue', exercise), \
             patch.object(queue, 'http', side_effect=http), \
             patch.object(queue, 'digest', return_value='fixture-digest'), \
             patch.object(queue.subprocess, 'check_output', side_effect=lambda *a, **k: 'fixture-sha' if k.get('text') else b''), \
             patch('builtins.print'):
            result = queue.run(arguments)
        for handle in (context.close, browser.close, play.stop, server.stop, endpoint.stop):
            handle.assert_called_once()
        return result, captured

    def test_success_requires_business_evidence_and_cleanup(self):
        result, report = self.invoke()
        self.assertTrue(result)
        self.assertEqual(report['status'], 'PASS')

    def test_each_close_failure_is_not_pass_and_remaining_handles_close(self):
        for resource in ('context', 'browser', 'playwright', 'server', 'endpoint'):
            with self.subTest(resource=resource):
                result, report = self.invoke(broken=resource)
                self.assertFalse(result)
                self.assertEqual(report['status'], 'FAIL_TEST')
                self.assertEqual(report['remaining_resources'][0]['kind'], resource)

    def test_business_failure_is_not_overwritten_by_successful_cleanup(self):
        result, report = self.invoke(business_failure=True)
        self.assertFalse(result)
        self.assertIn('injected business failure', report['failure'])
        self.assertTrue(report['environment_cleanup_ok'])

    def test_missing_execution_evidence_is_not_pass(self):
        result, report = self.invoke(evidence_missing=True)
        self.assertFalse(result)
        self.assertEqual(report['status'], 'FAIL_TEST')


if __name__ == '__main__':
    unittest.main()
