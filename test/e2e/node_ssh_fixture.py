"""Real OpenSSH and a real agent confined to a run-owned container.

The explicit daemon is a dedicated DinD. Its host network belongs to that
daemon's container, and is never the runner's or a production node's network.
Only this container's process namespace is inspected by agent uninstall.
"""
import json
from pathlib import Path
import shlex
import socket
import time

from storage_nfs_fixture import NFSLab, Relay, check


class SSHLab(NFSLab):
    def start(self, server, token, binary, relay_address, ssh_address, docker_binary):
        self.command('info')
        self.image_id = json.loads(self.command('image', 'inspect', self.image).stdout)[0]['Id']
        self.target = 'aiseed-e2e-' + self.run_id.lower() + '-ssh'
        self.state = self.artifacts.private / 'agent-state'
        self.state.mkdir(mode=0o755)
        self.agent_binary = self.artifacts.private / 'aiseed-agent'
        self.agent_binary.write_bytes(binary.read_bytes())
        self.agent_binary.chmod(0o755)
        # Unique test key; only its public half enters authorized_keys.
        self.key = self.artifacts.private / 'ssh-key'
        import subprocess
        subprocess.run(['ssh-keygen', '-q', '-t', 'ed25519', '-N', '', '-f', str(self.key)], check=True)
        self.artifacts.remember(self.key.read_text())
        authorized = self.artifacts.private / 'authorized_keys'
        authorized.write_text(self.key.with_suffix('.pub').read_text())
        authorized.chmod(0o600)
        # The container selects and retains its own SSH port before exec.
        startup = '''import os,pathlib,socket,subprocess,sys
subprocess.run(['ssh-keygen','-A'],check=True)
s=socket.socket(); s.bind((sys.argv[1],0)); port=s.getsockname()[1]; s.close()
pathlib.Path(sys.argv[2]).write_text(str(port))
os.execv('/usr/sbin/sshd',['/usr/sbin/sshd','-D','-e','-p',str(port),'-o','ListenAddress='+sys.argv[1],
 '-o','PermitRootLogin=prohibit-password','-o','PasswordAuthentication=no','-o','StrictModes=no',
 '-o','AuthorizedKeysFile='+sys.argv[3]])
'''
        self.port_file = self.artifacts.private / 'ssh-port'
        self.create(self.target, '--network', 'host', '--cpus', '2', '--memory', '1g',
                    '--mount', f'type=bind,source={self.root},target={self.root}',
                    self.image_id, 'python3', '-c', startup, ssh_address, self.port_file, authorized)
        deadline = time.monotonic() + 20
        while True:
            try:
                port = int(self.port_file.read_text())
                with socket.create_connection((ssh_address, port), timeout=1) as connection:
                    check(connection.recv(255).startswith(b'SSH-2.0-'), 'owned service is not SSH')
                break
            except (OSError, ValueError):
                check(time.monotonic() < deadline, 'owned SSH did not start')
                time.sleep(.1)
        self.ssh_address, self.ssh_port = ssh_address, port
        server_port = int(server.base.rsplit(':', 1)[1])
        self.relay = Relay(relay_address, server_port)
        self.agent_url = f'http://{relay_address}:{server_port}'
        check(docker_binary.resolve().is_relative_to(self.root), 'Docker CLI must be in the owned visible root')
        self.command('exec', self.target, 'ln', '-s', docker_binary.resolve(), '/usr/local/bin/docker')
        self.command('exec', '--env', 'DOCKER_HOST=' + self.cli[2], self.target, 'docker', 'info')
        self.command('exec', '-i', self.target, self.agent_binary, 'configure', '--state', self.state,
                     '--server', self.agent_url, '--driver', 'docker', input=token + '\n')
        pid_path = self.artifacts.private / 'agent-pid'
        argv = [str(self.agent_binary), 'run', '--state', str(self.state)]
        script = ('AISEED_USAGE_REPORT=off AISEED_FAKE_GPU=A100x2,24576 AISEED_FAKE_GPU_NO_INJECT=1 '
                  + 'DOCKER_HOST=' + shlex.quote(self.cli[2]) + ' '
                  + shlex.join(argv) + ' > ' + shlex.quote(str(self.state / 'console.log'))
                  + ' 2>&1 & echo $! > ' + shlex.quote(str(pid_path)))
        self.command('exec', self.target, 'sh', '-c', script)
        self.agent_pid = int(pid_path.read_text())
        return {'host': ssh_address, 'port': port, 'user': 'root', 'auth_mode': 'private_key',
                'private_key_pem': self.key.read_text(), 'probe': False}

    def running(self):
        # /proc belongs to the owned SSH container, even with host networking.
        script = '''import pathlib,sys,json
p=pathlib.Path('/proc')/sys.argv[1]
try: data=(p/'cmdline').read_bytes()
except FileNotFoundError: data=b''
print(json.dumps({'running':bool(data),'configuration_present':pathlib.Path(sys.argv[2],'aiseed-agent.conf').exists()}))
'''
        return json.loads(self.command('exec', self.target, 'python3', '-c', script,
                                       self.agent_pid, self.state).stdout)
