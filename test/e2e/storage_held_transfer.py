"""Real HTTP clients whose caller controls when a storage transfer finishes.

The NFS browser case independently observes the agent's open file/staging
bytes before trying remount. An HTTP response alone is not that barrier.
"""
import errno
import hashlib
import http.client
import json
import socket
from urllib.parse import urlsplit


class HeldTransfer:
    def __init__(self, base):
        address = urlsplit(base)
        if address.scheme != 'http' or not address.hostname or address.path not in ('', '/'):
            raise ValueError('an explicit local HTTP test server is required')
        self.connection = http.client.HTTPConnection(address.hostname, address.port, timeout=30)

    def close(self):
        connection, self.connection = self.connection, None
        if connection is not None:
            try:
                if connection.sock is not None:
                    try:
                        connection.sock.shutdown(socket.SHUT_RDWR)
                    except OSError as error:
                        if error.errno != errno.ENOTCONN:
                            raise
            finally:
                connection.close()


class HeldUpload(HeldTransfer):
    def start(self, endpoint, token, prefix, tail):
        if not prefix or not tail:
            raise ValueError('both the sent prefix and held tail must be nonempty')
        self.tail = tail
        self.connection.putrequest('PUT', endpoint)
        self.connection.putheader('Authorization', 'Bearer ' + token)
        self.connection.putheader('Content-Type', 'application/octet-stream')
        self.connection.putheader('Content-Length', str(len(prefix) + len(tail)))
        self.connection.endheaders(prefix)

    def finish(self):
        try:
            self.connection.send(self.tail)
            response = self.connection.getresponse()
            return response.status, json.loads(response.read())
        finally:
            self.close()


class HeldDownload(HeldTransfer):
    def start(self, endpoint, token):
        self.connection.request('GET', endpoint, headers={'Authorization': 'Bearer ' + token})
        self.response = self.connection.getresponse()
        return self.response.status, dict(self.response.getheaders())

    def finish(self):
        digest, size = hashlib.sha256(), 0
        expected = self.response.length
        try:
            while True:
                chunk = self.response.read(256 * 1024)
                if not chunk:
                    if expected is not None and size != expected:
                        raise http.client.IncompleteRead(b'', expected - size)
                    return {'bytes': size, 'sha256': digest.hexdigest()}
                size += len(chunk)
                digest.update(chunk)
        finally:
            self.response.close()
            self.close()
