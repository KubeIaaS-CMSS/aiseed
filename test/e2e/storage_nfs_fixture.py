"""Owned NFSv4 fixture on an explicitly selected, isolated Docker daemon.

The browser/server stay on the runner. A bounded TCP relay exposes only that
run's loopback server to the daemon's network namespace; no management API is
substituted. Both NFS and agent have private mount namespaces.
"""
import json
import ipaddress
import select
import socket
import socketserver
import subprocess
import threading

def check(condition, message):
    if not condition:
        raise AssertionError(message)


def absent_container(result):
    """A failed daemon query is not evidence that a resource was removed."""
    return result.returncode != 0 and 'no such container' in result.stderr.lower()


class Relay:
    def __init__(self, address, port):
        check(ipaddress.ip_address(address).is_private and address != '0.0.0.0',
              'relay must bind one explicitly selected private interface')
        self.connections = set()
        self.lock = threading.Lock()
        owner = self

        class Handler(socketserver.BaseRequestHandler):
            def handle(self):
                with socket.create_connection(('127.0.0.1', port), timeout=10) as upstream:
                    upstream.settimeout(None)
                    peers = (self.request, upstream)
                    with owner.lock:
                        owner.connections.update(peers)
                    try:
                        while True:
                            ready, _, _ = select.select(peers, [], [], 1)
                            for source in ready:
                                data = source.recv(65536)
                                if not data:
                                    return
                                (upstream if source is self.request else self.request).sendall(data)
                    except OSError:
                        return
                    finally:
                        with owner.lock:
                            owner.connections.difference_update(peers)

        class Server(socketserver.ThreadingTCPServer):
            daemon_threads = True
            block_on_close = False
            allow_reuse_address = True

        self.server = Server((address, port), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self):
        self.server.shutdown()
        with self.lock:
            for connection in self.connections:
                try:
                    connection.shutdown(socket.SHUT_RDWR)
                except OSError:
                    # A peer can finish between the snapshot and shutdown.
                    connection.close()
        self.server.server_close()
        self.thread.join(timeout=5)
        check(not self.thread.is_alive(), 'owned relay did not stop')


class NFSLab:
    def __init__(self, args, artifacts, run_id):
        check(args.docker_host.startswith('unix://'), 'explicit dedicated Unix Docker socket required')
        self.cli = ['docker', '--host', args.docker_host]
        self.image = args.fixture_image
        self.artifacts = artifacts
        self.run_id = run_id
        self.root = args.fixture_root.resolve()
        check(artifacts.private.resolve().is_relative_to(self.root), 'fixture must be inside the daemon-visible owned root')
        self.names = []
        self.agent = None
        self.relay = None
        self.export = artifacts.private / 'export'
        self.config = artifacts.private / 'ganesha.conf'
        self.nfs_name = 'aiseed-e2e-' + run_id.lower() + '-nfs'
        self.agent_name = 'aiseed-e2e-' + run_id.lower() + '-agent'

    def command(self, *args, timeout=60, required=True, input=None):
        result = subprocess.run([*self.cli, *map(str, args)], input=input,
                                capture_output=True, text=True, timeout=timeout)
        if required:
            check(result.returncode == 0, 'isolated Docker command failed: ' + result.stderr)
        return result

    def create(self, name, *args):
        # Register ownership immediately after create, before starting anything.
        self.command('create', '--name', name, '--label', 'aiseed.e2e.run=' + self.run_id, *args)
        self.names.append(name)
        self.command('start', name)

    def start_nfs(self):
        self.command('info')
        self.image_id = json.loads(self.command('image', 'inspect', self.image).stdout)[0]['Id']
        self.export.mkdir(mode=0o755)
        self.config.write_text('''NFS_CORE_PARAM { Protocols = 4; }
NFSv4 { Grace_Period = 10; Lease_Lifetime = 10; RecoveryBackend = fs; }
EXPORT { Export_Id = 1; Path = /export; Pseudo = /models;
 Access_Type = RW; Squash = No_Root_Squash; Protocols = 4; Transports = TCP;
 FSAL { Name = VFS; }
}
LOG { Default_Log_Level = WARN; }
''')
        self.create(self.nfs_name, '--privileged', '--cpus', '1', '--memory', '512m',
                    '--mount', f'type=bind,source={self.export},target=/export',
                    '--mount', f'type=bind,source={self.config},target=/etc/ganesha/ganesha.conf,readonly',
                    self.image_id, '/bin/sh', '-c',
                    'rpcbind && exec /usr/bin/ganesha.nfsd -F -L /dev/stdout -f /etc/ganesha/ganesha.conf')
        info = json.loads(self.command('container', 'inspect', self.nfs_name).stdout)[0]
        networks = info['NetworkSettings']['Networks']
        check(set(networks) == {'bridge'}, 'NFS fixture must use only the isolated daemon bridge')
        address = networks['bridge']['IPAddress']
        check(address, 'isolated NFS service has no bridge address')
        self.export_address = address + ':/models'
        return self.export_address

    def start_agent(self, server, token, binary, relay_address):
        port = int(server.base.rsplit(':', 1)[1])
        self.relay = Relay(relay_address, port)
        state = self.artifacts.private / 'agent-state'
        state.mkdir(mode=0o755)
        self.create(self.agent_name, '--privileged', '--network', 'host', '--cpus', '2', '--memory', '1g',
                    '--mount', f'type=bind,source={self.root},target={self.root}',
                    '--env', 'AISEED_USAGE_REPORT=off', self.image_id,
                    binary.resolve(), 'run', '--server', f'http://{relay_address}:{port}',
                    '--token', token, '--state', state, '--driver', 'none')
        self.agent = self.agent_name

    def inspect_mount(self, mount):
        script = '''import json,pathlib,re,sys
def decode(s): return re.sub(r'\\\\([0-7]{3})',lambda m:chr(int(m[1],8)),s)
result=[]
for line in pathlib.Path('/proc/self/mountinfo').read_text().splitlines():
 left,right=line.split(' - ',1); a,b=left.split(),right.split()
 if decode(a[4])==sys.argv[1]:
  result.append({'id':a[0],'path':decode(a[4]),'fstype':b[0],'source':decode(b[1]),'options':a[5]+','+b[2]})
print(json.dumps(result))
'''
        return json.loads(self.command('exec', self.agent_name, 'python3', '-c', script, mount).stdout)

    def snapshot(self, directory):
        script = '''import hashlib,json,pathlib,sys
root=pathlib.Path(sys.argv[1])
print(json.dumps({str(p.relative_to(root)):hashlib.sha256(p.read_bytes()).hexdigest()
                 for p in sorted(root.rglob('*')) if p.is_file()}))
'''
        return json.loads(self.command('exec', self.agent_name, 'python3', '-c', script, directory).stdout)

    def open_reads(self, path):
        """Observe the real agent's still-open source, rather than a client flag."""
        script = '''import json,os,pathlib,sys
result=[]
for entry in pathlib.Path('/proc/1/fd').iterdir():
 try:
  if os.readlink(entry)!=sys.argv[1]: continue
  fields=dict(line.split(':',1) for line in pathlib.Path('/proc/1/fdinfo',entry.name).read_text().splitlines())
  if int(fields['flags'].strip(),8)&os.O_ACCMODE: continue
  result.append({'fd':entry.name,'position':int(fields['pos']),'size':entry.stat().st_size})
 except FileNotFoundError:
  continue
print(json.dumps(result))
'''
        return json.loads(self.command('exec', self.agent_name, 'python3', '-c', script, path).stdout)

    def upload_staging(self, mount):
        # Upload directories intentionally have mode 0700 and belong to the
        # root agent. The unprivileged runner cannot enumerate them on export.
        script = '''import hashlib,json,pathlib,sys
root=pathlib.Path(sys.argv[1]); result=[]
for entry in (root/'.aiseed/incoming').glob('*/upload-*/body'):
 try:
  data=entry.read_bytes()
  result.append({'path':str(entry.relative_to(root)),'bytes':len(data),'sha256':hashlib.sha256(data).hexdigest()})
 except FileNotFoundError:
  continue
print(json.dumps(result))
'''
        return json.loads(self.command('exec', self.agent_name, 'python3', '-c', script, mount).stdout)

    def remove_config(self, directory):
        self.command('exec', self.agent_name, 'python3', '-c',
                     'import pathlib,sys; (pathlib.Path(sys.argv[1])/"config.json").unlink()', directory)

    def cleanup(self, *, preserve=False):
        """Freeze failure resources; on success prove each owned container gone."""
        failures = []
        for name in reversed(self.names):
            try:
                observed = self.command('container', 'inspect', name, required=False)
                if absent_container(observed):
                    continue
                check(observed.returncode == 0, 'cannot inspect owned container: ' + observed.stderr)
                self.command('stop', '--time', '15', name)
                after = json.loads(self.command('container', 'inspect', name).stdout)[0]
                check(after['State']['Running'] is False, 'owned container did not stop')
                logs = self.command('logs', name)
                (self.artifacts.private / (name + '.log')).write_text(logs.stdout + logs.stderr)
                if not preserve:
                    self.command('rm', name)
                    check(absent_container(self.command('container', 'inspect', name, required=False)), 'container removal unconfirmed')
            except Exception as error:
                failures.append({'kind': 'container', 'name': name, 'error': str(error),
                                 'cleanup': [*self.cli, 'rm', name]})
        if self.relay:
            try:
                self.relay.close()
            except Exception as error:
                failures.append({'kind': 'relay', 'error': str(error)})
        return failures
