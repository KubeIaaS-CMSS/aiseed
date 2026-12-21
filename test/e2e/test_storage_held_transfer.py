"""The held clients must really block, cancel and preserve HTTP failures."""
import hashlib
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import threading
import unittest

from storage_held_transfer import HeldDownload, HeldUpload


class HeldTransferTests(unittest.TestCase):
    def setUp(self):
        self.prefix = b'prefix'
        self.tail = b'tail'
        self.prefix_seen = threading.Event()
        self.upload_done = threading.Event()
        self.release_download = threading.Event()
        self.download_done = threading.Event()
        self.received = None
        self.requests = []
        self.clients = []
        owner = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = 'HTTP/1.1'

            def log_message(self, *_):
                pass

            def do_PUT(self):
                self.close_connection = True
                owner.requests.append((self.command, self.path, self.headers['Authorization'],
                                       self.headers['Content-Length'], self.headers['Content-Type']))
                size = int(self.headers['Content-Length'])
                prefix = self.rfile.read(len(owner.prefix))
                owner.prefix_seen.set()
                owner.received = prefix + self.rfile.read(size - len(prefix))
                owner.upload_done.set()
                if self.path == '/reject':
                    status, result = 409, {'error': {'code': 'ALREADY_EXISTS'}}
                else:
                    status, result = 200, {'path': 'files/test', 'bytes': len(owner.received), 'files': 1}
                payload = json.dumps(result).encode()
                try:
                    self.send_response(status)
                    self.send_header('Content-Length', str(len(payload)))
                    self.end_headers()
                    self.wfile.write(payload)
                except (BrokenPipeError, ConnectionResetError):
                    # This is the explicit canceled-client fixture path.
                    pass

            def do_GET(self):
                self.close_connection = True
                owner.requests.append((self.command, self.path, self.headers['Authorization']))
                if self.path == '/missing':
                    self.send_response(404)
                    self.send_header('Content-Length', '0')
                    self.end_headers()
                    owner.download_done.set()
                    return
                self.send_response(200)
                self.send_header('Content-Length', str(len(owner.prefix + owner.tail)))
                self.end_headers()
                self.wfile.write(owner.prefix)
                self.wfile.flush()
                if self.path == '/truncated':
                    self.close_connection = True
                    owner.download_done.set()
                    return
                if not owner.release_download.wait(5):
                    return
                try:
                    self.wfile.write(owner.tail)
                except (BrokenPipeError, ConnectionResetError):
                    pass
                finally:
                    owner.download_done.set()

        self.server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        self.server.daemon_threads = False
        self.thread = threading.Thread(target=self.server.serve_forever)
        self.thread.start()
        self.base = 'http://127.0.0.1:' + str(self.server.server_port)

    def tearDown(self):
        self.release_download.set()
        for client in self.clients:
            client.close()
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(5)
        self.assertFalse(self.thread.is_alive())

    def upload(self, path='/upload'):
        client = HeldUpload(self.base)
        self.clients.append(client)
        client.start(path, 'test-token', self.prefix, self.tail)
        self.assertTrue(self.prefix_seen.wait(5))
        self.assertFalse(self.upload_done.is_set())
        return client

    def test_upload_holds_tail_and_sends_exact_wire_body(self):
        client = self.upload('/upload?path=files/test')
        self.assertEqual(client.finish(), (200, {'path': 'files/test', 'bytes': 10, 'files': 1}))
        self.assertTrue(self.upload_done.wait(5))
        self.assertEqual(self.received, self.prefix + self.tail)
        self.assertEqual(self.requests, [('PUT', '/upload?path=files/test', 'Bearer test-token', '10',
                                        'application/octet-stream')])
        self.assertIsNone(client.connection)

    def test_upload_cancel_releases_the_waiting_server(self):
        client = self.upload()
        client.close()
        client.close()
        self.assertTrue(self.upload_done.wait(5))
        self.assertEqual(self.received, self.prefix)

    def test_failed_upload_is_not_reported_as_success(self):
        self.assertEqual(self.upload('/reject').finish(), (409, {'error': {'code': 'ALREADY_EXISTS'}}))

    def test_download_holds_body_and_hashes_all_bytes(self):
        client = HeldDownload(self.base)
        self.clients.append(client)
        status, headers = client.start('/download?path=files/test', 'test-token')
        self.assertEqual((status, headers['Content-Length']), (200, '10'))
        self.assertFalse(self.download_done.is_set())
        self.release_download.set()
        self.assertEqual(client.finish(), {'bytes': 10, 'sha256': hashlib.sha256(self.prefix + self.tail).hexdigest()})
        self.assertTrue(self.download_done.wait(5))
        self.assertEqual(self.requests, [('GET', '/download?path=files/test', 'Bearer test-token')])

    def test_download_keeps_error_status(self):
        client = HeldDownload(self.base)
        self.clients.append(client)
        status, _ = client.start('/missing', 'test-token')
        self.assertEqual(status, 404)
        self.assertEqual(client.finish(), {'bytes': 0, 'sha256': hashlib.sha256(b'').hexdigest()})

    def test_short_download_cannot_be_completed(self):
        client = HeldDownload(self.base)
        self.clients.append(client)
        self.assertEqual(client.start('/truncated', 'test-token')[0], 200)
        with self.assertRaises(http.client.IncompleteRead):
            client.finish()
        self.assertIsNone(client.connection)

    def test_upload_requires_a_real_held_tail(self):
        client = HeldUpload(self.base)
        self.clients.append(client)
        with self.assertRaisesRegex(ValueError, 'nonempty'):
            client.start('/upload', 'test-token', b'prefix', b'')
        self.assertEqual(self.requests, [])


if __name__ == '__main__':
    unittest.main()
