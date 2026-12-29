"""The four VMs of the CSI rehearsal and what a case may do with them.

Used by csi_vms.py and csi_cases.py; the plan is docs/design/Canary-plan/10-csi-cases.md. The hosts
csi-h0 and csi-h1 are FreeBSD, the workers csi-w0 and csi-w1 are Rocky with k3s. No name or
address of the lab stands here, and every VM name is checked before anything is sent to it.
"""
import base64
import dataclasses
import json
import pathlib
import re
import subprocess
import time
import uuid

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parent.parent
VM_SH = HERE / 'vm.sh'
HOSTS = ('csi-h0', 'csi-h1')
WORKERS = ('csi-w0', 'csi-w1')
SSH_PORTS = {'csi-h0': 2410, 'csi-h1': 2411, 'csi-w0': 2420, 'csi-w1': 2421}
MEMORY = {'csi-h0': 1536, 'csi-h1': 1536, 'csi-w0': 3072, 'csi-w1': 2048}
OUTSIDE = '10.0.2.2'  # this machine, as QEMU's user network shows it to a VM
CREDENTIALS = '/etc/homelabfs-csi'
DRIVER = 'csi.homelabfs.buetow.org'
DRIVER_NS = 'homelabfs-csi'
SUPERVISE = 'nohup /usr/local/bin/homelabfs nfs-supervise --config {0}/config.json --disposable-validation >>{0}/out.jsonl 2>>{0}/log </dev/null &'


class LabError(Exception):
    """Something of the rehearsal itself failed: no answer about HomelabFS."""


class TwoDrivers(Exception):
    """Two node services at one worker."""


@dataclasses.dataclass(frozen=True)
class Volume:
    """One disposable volume, served at both hosts under the same UUID."""
    name: str
    uuid: str
    view: str
    port: int
    api: int
    read_only: bool = False

    @property
    def dir(self):
        return f'/hfs/{self.name}'

    @property
    def handle(self):
        return f'{self.uuid}/{self.view}'


def new_volumes():
    return [Volume('rwo-a', str(uuid.uuid4()), 'writer-a', 20490, 7443),
            Volume('rwo-b', str(uuid.uuid4()), 'writer-b', 20491, 7444),
            Volume('shared', str(uuid.uuid4()), 'readers', 20492, 7445, True)]


def wire(name, net=77):
    """The address of a VM on the storage wire (77) or on the workers' own (78)."""
    return f'10.{net}.0.{SSH_PORTS[name] % 200 + 10}'


def host_of(worker):
    return HOSTS[WORKERS.index(worker)]


def run(argv, text=None, timeout=120, check=True):
    """One local command. Returns its output; a failure is a LabError with the end of the error output only:
    what a command printed before it broke off can be a key."""
    try:
        done = subprocess.run([str(a) for a in argv], input=text, capture_output=True, text=True, timeout=timeout)
    except subprocess.TimeoutExpired as err:
        raise LabError(f'{argv[0]}: no end after {timeout} s: {str(argv[-1])[:200]}') from err
    if check and done.returncode != 0:
        raise LabError(f'{argv[0]}: exit {done.returncode}: {str(argv[-1])[:200]}: {done.stderr[-600:]}')
    return done.stdout if check else done


def filter_rules(spec, guest, host, interface='eth1'):
    """The guest's filter of CSI-deployment.md, filled in. The driver compares it exactly."""
    found = re.search(r'```text guest-filter\n(.*?)```', spec, re.S)
    if not found:
        raise LabError('CSI-deployment.md has no block with the filter rules')
    network = host.rsplit('.', 1)[0] + '.0/24'
    rules = found.group(1)
    for name, value in (('INTERFACE', interface), ('NETWORK', network), ('GUEST', guest), ('HOST', host)):
        rules = rules.replace(name, value)
    return rules


def parse_mounts(text):
    """mountinfo as a list of dicts, only what a case compares."""
    out = []
    for line in text.splitlines():
        left, _, right = line.partition(' - ')
        a, b = left.split(), right.split()
        port = re.search(r'(?:^|,)port=(\d+)', b[2] if len(b) > 2 else '')
        out.append({'id': a[0], 'device': a[2], 'target': a[4], 'fstype': b[0], 'source': b[1], 'port': int(port.group(1)) if port else 0})
    return out


class Lab:
    """Access to the VMs, the cluster and the claim store of one run."""

    def __init__(self, vms):
        self.vms = pathlib.Path(vms)
        self.dir = self.vms / 'csi-run'
        self.state = {}
        self.volumes = {}

    # --- state of the run ---

    def load(self):
        try:
            self.state = json.loads((self.dir / 'run.json').read_text())
        except OSError as err:
            raise LabError('no run here; first: csi_vms.py up') from err
        self.volumes = {v['name']: Volume(**v) for v in self.state['volumes']}
        return self

    def save(self):
        self.dir.mkdir(mode=0o700, exist_ok=True)
        self.state['volumes'] = [dataclasses.asdict(v) for v in self.volumes.values()]
        (self.dir / 'run.json').write_text(json.dumps(self.state, indent=1))

    # --- the VMs ---

    def ssh(self, vm, command, text=None, timeout=120, check=True):
        """Runs a shell command as root on one of the four VMs, over one kept connection."""
        if vm not in SSH_PORTS:
            raise LabError(f'{vm} is not a VM of this rehearsal')
        base = self.vms / vm
        argv = ['ssh', '-i', base / 'key', '-p', SSH_PORTS[vm], '-o', 'IdentitiesOnly=yes', '-o', 'IdentityAgent=none', '-o', 'BatchMode=yes',
                '-o', 'ConnectTimeout=20', '-o', 'LogLevel=ERROR', '-o', 'StrictHostKeyChecking=accept-new',
                '-o', f'UserKnownHostsFile={base}/known_hosts', '-o', 'ControlMaster=auto', '-o', f'ControlPath={base}/ctl', '-o', 'ControlPersist=600',
                '-o', 'ServerAliveInterval=15', '-o', 'ServerAliveCountMax=8', 'root@127.0.0.1', command]
        return run(argv, text, timeout, check)

    def put(self, vm, path, content, mode='600'):
        """Writes a small file on a VM; the content goes over standard input, never on a command line."""
        raw = content if isinstance(content, bytes) else content.encode()
        self.ssh(vm, f'umask 077; openssl base64 -d -A >{path}.new && chmod {mode} {path}.new && mv {path}.new {path}',
                 base64.b64encode(raw).decode())

    def vm_start(self, vm):
        """Starts a VM; a worker gets a third card on the wire that only the workers have."""
        env = {'PATH': '/usr/sbin:/usr/bin:/sbin:/bin', 'HOME': str(pathlib.Path.home()), 'HFS_VMS': str(self.vms), 'MEM': str(MEMORY[vm])}
        if vm in WORKERS:
            mac = f'52:54:00:03:00:{SSH_PORTS[vm] % 200 + 10:02x}'
            env['HFS_VM_ARGS'] = f'-netdev socket,id=n2,mcast=230.77.0.2:7701,localaddr=127.0.0.1 -device virtio-net-pci,netdev=n2,mac={mac}'
        with open(self.dir / f'{vm}.start.log', 'a', encoding='utf-8') as log:
            return subprocess.Popen([VM_SH, 'start', vm], stdout=log, stderr=log, env=env)

    # --- hosts ---

    def supervise(self, host, volume):
        self.ssh(host, SUPERVISE.format(volume.dir) + f' echo $! >{volume.dir}/pid')

    def supervisor(self, host, volume):
        """All the supervisor's lines, parsed. The last one is its state."""
        lines = self.ssh(host, f'cat {volume.dir}/out.jsonl').splitlines()
        return [s for s in map(json.loads, lines) if 'supervisor' in s]

    def signal(self, host, volume, name):
        self.ssh(host, f'kill -{name} $(cat {volume.dir}/pid)')

    def daemon(self, host, volume):
        """The PID of the daemon that serves now."""
        last = self.supervisor(host, volume)[-1]
        if last.get('supervisor') != 'serving' or not last.get('pid'):
            raise LabError(f'{volume.name} at {host} is not served: {last}')
        return last['pid']

    def ask(self, worker, volume, operation, request=None, credentials=None):
        """One call to the worker's host API, with the worker's certificate and a reserved port."""
        body = {'Volume': volume.uuid, 'View': volume.view} if request is None else request
        call = {'operation': operation, 'request': body, 'host': wire(host_of(worker)), 'port': volume.api,
                'credentials': credentials or f'{CREDENTIALS}/{volume.uuid}'}
        return json.loads(self.ssh(worker, 'python3 /root/csi_ask.py', json.dumps(call)))

    def status(self, worker, volume):
        answer = self.ask(worker, volume, 'Status')
        if answer.get('Error'):
            raise LabError(f'Status of {volume.name} for {worker}: {answer["Error"]}')
        return answer['Result']

    def servers(self, host, volume):
        """The PIDs of the daemons of one volume; more than one would be two servers."""
        return self.ssh(host, f"pgrep -f '[n]fs-serve --config {volume.dir}/config.json'", check=False).stdout.split()

    def log_size(self, host, volume):
        return int(self.ssh(host, f'wc -c <{volume.dir}/log'))

    def log_since(self, host, volume, size):
        """What the supervisor and its daemon logged after the log had this size."""
        return self.ssh(host, f'tail -c +{size + 1} {volume.dir}/log')

    # --- the claim store ---

    def claim_at(self, volume, revision=0):
        """(claim, the revision that wrote it) in etcd, now or as it was at a revision. Read only."""
        key = f'/homelabfs/v1/clusters/{self.state["cluster"]}/claims/{volume.uuid}'
        tls = self.dir / 'etcd-tls'
        out = json.loads(run([self.dir / 'bin/etcdctl', '--endpoints=https://127.0.0.1:2379', f'--cacert={tls}/ca.crt', f'--cert={tls}/reader.crt',
                              f'--key={tls}/reader.key', 'get', key, '-w', 'json', f'--rev={revision}']))
        kvs = out.get('kvs', [])
        if len(kvs) != 1:
            raise LabError(f'{volume.name} has no claim')
        return json.loads(base64.b64decode(kvs[0]['value'])), kvs[0]['mod_revision']

    def claim(self, volume):
        return self.claim_at(volume)[0]

    def claim_history(self, volume, since):
        """Every claim that was written, from the one at revision since to the present one."""
        value, revision = self.claim_at(volume)
        out = [value]
        while revision > since:
            value, revision = self.claim_at(volume, revision - 1)
            out.append(value)
        return out[::-1]

    # --- the cluster ---

    def kubectl(self, *args, text=None, timeout=90, check=True):
        return run([self.dir / 'bin/kubectl', f'--kubeconfig={self.dir}/kubeconfig', '--request-timeout=60s', *args], text, timeout, check)

    def pod(self, name):
        done = self.kubectl('-n', self.state['namespace'], 'get', 'pod', name, '-o', 'json', check=False)
        if done.returncode != 0:
            if 'NotFound' in done.stderr:
                return None
            raise LabError(done.stderr[-300:])
        return json.loads(done.stdout)

    def refusals(self, pod_uid):
        """The mount errors that kubelet reported for one pod: a list of (count, message, time of the last)."""
        out = json.loads(self.kubectl('-n', self.state['namespace'], 'get', 'events', '-o', 'json',
                                      '--field-selector', f'involvedObject.uid={pod_uid},reason=FailedMount'))
        return [((e.get('series') or {}).get('count') or e.get('count') or 1, e['message'],
                 (e.get('series') or {}).get('lastObservedTime') or e.get('lastTimestamp') or e.get('eventTime') or '') for e in out['items']]

    def pv(self, claim):
        return f'{self.state["namespace"]}-{claim}'

    def mounts(self, worker, volume=None):
        """The worker's NFS mounts, of one volume if it is given: each has a port of its own."""
        found = [m for m in parse_mounts(self.ssh(worker, 'cat /proc/1/mountinfo')) if m['fstype'].startswith('nfs')]
        return [m for m in found if volume is None or m['port'] == volume.port]

    def below(self, worker, target):
        """What lies in the directory under a mount: a pod that wrote without its mount left it there."""
        return self.ssh(worker, f"unshare -m sh -c 'mount --bind / /mnt && find /mnt{target} -mindepth 1'").split('\n')[:-1]

    def container_starts(self, worker, uid):
        return int(self.ssh(worker, f'ls /var/log/pods/*_{uid}/c/ | wc -l'))

    def pod_log(self, worker, uid, number='*'):
        """What a pod's container printed, from the worker's disk: also while the cluster cannot be reached. A number
        is one container only, 0 the first; kubelet keeps the log of the newest and of the one before."""
        text = self.ssh(worker, f'cat /var/log/pods/*_{uid}/c/{number}.log', timeout=60)
        return [line.split(' ', 3)[3] for line in text.splitlines() if line.count(' ') >= 3]

    def driver_unit(self, worker):
        """(unit, main PID) of the node service, or (None, 0). Two at once are never waited away."""
        out = self.ssh(worker, "systemctl list-units --plain --no-legend --state=active 'homelabfs-csi-node-*' | awk '{print $1}'").split()
        # A unit that is "deactivating" can still have its process. A child that is about to run mount.nfs is no driver.
        alive = self.ssh(worker, "pgrep -P 1 -f '^/usr/local/libexec/homelabfs-csi/[^ ]* node '", check=False).stdout.split()
        if len(out) > 1 or len(alive) > 1:
            raise TwoDrivers(f'{worker} has {out}, processes {alive}')
        if not out:
            return None, 0
        return out[0], int(self.ssh(worker, f'systemctl show -p MainPID --value {out[0]}'))


def until(what, look, timeout=600, every=3):
    """Repeats look until it gives something true, and returns that. Emulated VMs are slow, so the limit is wide."""
    end, last = time.monotonic() + timeout, None
    while time.monotonic() < end:
        try:
            last = look()
            if last:
                return last
        except LabError as err:
            last = err
        time.sleep(every)
    raise LabError(f'{what}: not within {timeout} s; last: {last}')
