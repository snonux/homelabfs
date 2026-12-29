#!/usr/bin/env python3
"""CSI with two workers in four throwaway VMs: the cases K01 to K05, shared readers and
certificates. Plan and expected answers: docs/design/Canary-plan/10-csi-cases.md.

  csi_vms.py up               make and start two FreeBSD hosts and two Rocky workers (vm.sh)
  csi_vms.py deploy           keys, volumes, supervisors, k3s and the driver, all new
  csi_vms.py run [CASE...]    the cases in the plan's order, or only these; the first that does not pass is
                              the last. Results and logs: csi-run/runs/TIME, never written twice
  csi_vms.py tidy             end all pods normally after a failure was looked at
  csi_vms.py services         start the claim store, registry and tunnel again (after a restart here)
  csi_vms.py down --delete    delete the four VMs and the run, with every key

Everything is disposable and made here: no lab host is known to it. A case that failed keeps
all; look at it before "down". The result has PASS, FAIL, SKIP or UNTESTED for each case, and
an answer that could not be read is never a PASS. It needs the tools of setup.sh, crane
(go install github.com/google/go-containerregistry/cmd/crane@v0.21.7), 9 GB of memory and
the internet. Without /dev/kvm it works, slowly.
"""
import json
import os
import pathlib
import re
import secrets
import shutil
import signal
import subprocess
import sys
import tarfile
import tempfile
import time
import uuid
from concurrent.futures import ThreadPoolExecutor

import csi_lab
import csi_pki
from csi_lab import CREDENTIALS, DRIVER, DRIVER_NS, HOSTS, OUTSIDE, REPO, WORKERS, Lab, LabError, host_of, run, until, wire

VMS = pathlib.Path(os.environ.get('HFS_VMS', pathlib.Path.home() / 'hfs-vms'))
K3S = 'https://github.com/k3s-io/k3s/releases/download/v1.36.8%2Bk3s1/k3s'
K3S_SHA256 = '6f549a6b19f92a3626de9490ac63ae5286504e42de05aca58de85a7d95ac0ae8'
ETCD = 'https://github.com/etcd-io/etcd/releases/download/v3.6.16/etcd-v3.6.16-linux-amd64.tar.gz'
ETCD_SHA256 = 'c8c0d96d8292ef085deabbf735e9561d3d396768e4d606df005aa25964f21911'
ROCKY_RPMS = 'https://dl.rockylinux.org/pub/rocky/9/BaseOS/x86_64/os/Packages'
RPMS = ('l/libnftnl-1.2.6-4.el9_4.x86_64.rpm', 'n/nftables-1.0.9-9.el9_8.x86_64.rpm')  # the cloud image has no nft
IMAGES = {'pause': 'docker.io/rancher/mirrored-pause:3.10.2', 'busybox': 'docker.io/library/busybox:1.37',
          'registrar': 'registry.k8s.io/sig-storage/csi-node-driver-registrar:v2.18.1'}
REGISTRY = f'{OUTSIDE}:5000'
USER = 65532  # of the pods


# --- fetch and build ---

def fetch(url, name, digest=None):
    """A file of the internet in VMS/dl, once, checked against a digest that is written here."""
    path = VMS / 'dl' / name
    path.parent.mkdir(parents=True, exist_ok=True)
    if not path.exists():
        run(['curl', '-fsSL', '--retry', '3', '-o', f'{path}.part', url], timeout=900)
        os.rename(f'{path}.part', path)
    if digest and not run(['sha256sum', path]).startswith(digest):
        raise LabError(f'{path} does not have the digest that csi_vms.py names')
    return path


def build(lab):
    """The binaries of this checkout, and the tools of the claim store and the cluster."""
    bin_ = lab.dir / 'bin'
    bin_.mkdir(exist_ok=True)
    lab.state['commit'] = run(['git', '-C', REPO, 'describe', '--always', '--dirty', '--abbrev=40']).strip()
    for goos, name in (('freebsd', 'homelabfs'), ('linux', 'homelabfs-csi')):
        run(['env', f'GOOS={goos}', 'GOARCH=amd64', 'CGO_ENABLED=0', 'go', '-C', REPO, 'build', '-o', bin_ / name, f'./cmd/{name}'], timeout=900)
    with tarfile.open(fetch(ETCD, 'etcd.tgz', ETCD_SHA256)) as t:
        for name in ('etcd', 'etcdctl'):
            member = next(m for m in t.getmembers() if m.name.endswith('/' + name))
            (bin_ / name).write_bytes(t.extractfile(member).read())
            (bin_ / name).chmod(0o755)
    shutil.copy(fetch(K3S, 'k3s', K3S_SHA256), bin_ / 'k3s')
    (bin_ / 'k3s').chmod(0o755)
    (bin_ / 'kubectl').unlink(missing_ok=True)
    (bin_ / 'kubectl').symlink_to('k3s')  # k3s is kubectl under that name


# --- the services outside the VMs ---

def own_pid(lab, name):
    """The PID of a service that this run started and that still runs, or 0. A PID alone can be anybody's later."""
    try:
        pid, argv = json.loads((lab.dir / f'{name}.pid').read_text())
        return pid if pathlib.Path(f'/proc/{pid}/cmdline').read_bytes().decode().split('\0')[:-1] == argv else 0
    except (OSError, ValueError, TypeError):
        return 0


def local_service(lab, name, argv, env=None):
    """Starts a process here unless it runs; its PID and log are in the run's directory."""
    if own_pid(lab, name):
        return
    with open(lab.dir / f'{name}.log', 'a', encoding='utf-8') as log:
        p = subprocess.Popen([str(a) for a in argv], stdin=subprocess.DEVNULL, stdout=log, stderr=log, start_new_session=True, env={**os.environ, **(env or {})})
    (lab.dir / f'{name}.pid').write_text(json.dumps([p.pid, [str(a) for a in argv]]))
    time.sleep(1)
    if p.poll() is not None:  # for example another program has its port
        raise LabError(f'{name} ended at once; see {lab.dir}/{name}.log')


def services(lab):
    tls = lab.dir / 'etcd-tls'
    local_service(lab, 'etcd', [lab.dir / 'bin/etcd', '--data-dir', lab.dir / 'etcd', '--listen-client-urls=https://127.0.0.1:2379',
                                '--advertise-client-urls=https://127.0.0.1:2379', '--listen-peer-urls=http://127.0.0.1:2380', '--log-level=warn',
                                f'--cert-file={tls}/etcd.crt', f'--key-file={tls}/etcd.key', f'--trusted-ca-file={tls}/ca.crt', '--client-cert-auth'])
    crane = shutil.which('crane') or pathlib.Path(run(['go', 'env', 'GOPATH']).strip()) / 'bin/crane'
    (lab.dir / 'registry').mkdir(exist_ok=True)
    local_service(lab, 'registry', [crane, 'registry', 'serve', '--address', '127.0.0.1:5000', '--disk', lab.dir / 'registry'])
    until('the claim store', lambda: etcdctl(lab, 'root', 'endpoint', 'health') or True, 60, 1)


def tunnel(lab):
    """kubectl runs here; the API server is reached through ssh, never on an address of the VM."""
    base = lab.vms / 'csi-w0'
    local_service(lab, 'tunnel', ['ssh', '-N', '-i', base / 'key', '-p', csi_lab.SSH_PORTS['csi-w0'], '-o', 'BatchMode=yes', '-o', 'ExitOnForwardFailure=yes',
                                  '-o', f'UserKnownHostsFile={base}/known_hosts', '-L', '127.0.0.1:6443:127.0.0.1:6443', 'root@127.0.0.1'])


def etcdctl(lab, who, *args):
    tls = lab.dir / 'etcd-tls'
    return run([lab.dir / 'bin/etcdctl', '--endpoints=https://127.0.0.1:2379', f'--cacert={tls}/ca.crt', f'--cert={tls}/{who}.crt', f'--key={tls}/{who}.key', *args])


def claim_store(lab):
    """etcd with one identity for the hosts, which may use the claims only, and one that only reads them."""
    tls = lab.dir / 'etcd-tls'
    tls.mkdir(mode=0o700, exist_ok=True)
    csi_pki.local_set(tls, ['root', 'publisher', 'reader'])
    services(lab)
    prefix = f'/homelabfs/v1/clusters/{lab.state["cluster"]}/claims/'
    etcdctl(lab, 'root', 'user', 'add', 'root', '--no-password')
    etcdctl(lab, 'root', 'user', 'grant-role', 'root', 'root')
    for who, right in (('publisher', 'readwrite'), ('reader', 'read')):
        etcdctl(lab, 'root', 'role', 'add', who)
        etcdctl(lab, 'root', 'role', 'grant-permission', who, right, '--prefix=true', prefix)
        etcdctl(lab, 'root', 'user', 'add', who, '--no-password')
        etcdctl(lab, 'root', 'user', 'grant-role', who, who)
    etcdctl(lab, 'root', 'auth', 'enable')


def images(lab):
    """Copies the images into the run's registry; the cluster names them by digest."""
    crane = shutil.which('crane') or pathlib.Path(run(['go', 'env', 'GOPATH']).strip()) / 'bin/crane'
    refs = {}
    for name, source in IMAGES.items():
        repository = source.split('/', 1)[1].rsplit(':', 1)[0]
        target = f'127.0.0.1:5000/{repository}'
        run([crane, 'copy', '--platform', 'linux/amd64', source, f'{target}:run'], timeout=600)
        refs[name] = f'{source.rsplit(":", 1)[0]}@{run([crane, "digest", f"{target}:run"]).strip()}'
    with tempfile.TemporaryDirectory() as tmp:
        layer = pathlib.Path(tmp) / 'layer.tar'
        with tarfile.open(layer, 'w') as t:
            t.add(lab.dir / 'bin/homelabfs-csi', 'homelabfs-csi', filter=lambda m: m.replace(uid=0, gid=0, uname='', gname='', mode=0o755, mtime=0, deep=False))
        run([crane, 'append', '-f', layer, '-t', '127.0.0.1:5000/homelabfs-csi:raw'])
        run([crane, 'mutate', '127.0.0.1:5000/homelabfs-csi:raw', '--set-platform', 'linux/amd64', '-t', '127.0.0.1:5000/homelabfs-csi:run'])
    refs['driver'] = f'registry.example.invalid/homelabfs-csi@{run([crane, "digest", "127.0.0.1:5000/homelabfs-csi:run"]).strip()}'
    lab.state['images'] = refs


# --- up ---

def up(lab):
    if (lab.dir / 'run.json').exists():
        raise LabError(f'{lab.dir} has a run; "down --delete" first')
    lab.dir.mkdir(parents=True, mode=0o700)
    lab.state = {'cluster': str(uuid.uuid4()), 'run': secrets.token_hex(4), 'made': time.strftime('%FT%TZ', time.gmtime())}
    lab.state['namespace'] = f'hfs-{lab.state["run"]}'
    lab.volumes = {v.name: v for v in csi_lab.new_volumes()}
    lab.save()
    env = {**os.environ, 'HFS_VMS': str(VMS)}
    for vm, port in csi_lab.SSH_PORTS.items():
        subprocess.run([csi_lab.VM_SH, 'make', 'freebsd' if vm in HOSTS else 'rocky', vm, str(port)], env=env, check=True)
    failed = [vm for vm, p in [(vm, lab.vm_start(vm)) for vm in csi_lab.SSH_PORTS] if p.wait() != 0]
    if failed:
        raise LabError(f'{failed} did not start; see {lab.dir}/*.start.log')


# --- deploy: the hosts ---

def upload(lab, vm, local, remote):
    base = lab.vms / vm
    run(['scp', '-q', '-i', base / 'key', '-P', csi_lab.SSH_PORTS[vm], '-o', 'BatchMode=yes', '-o', f'UserKnownHostsFile={base}/known_hosts',
         local, f'root@127.0.0.1:{remote}'], timeout=900)


def host_config(volume, node_id, worker, csi):
    """The daemon's configuration; without csi it is the plain NFS server that takes the fixture."""
    d = volume.dir
    config = {'format_version': 1, 'node_id': node_id, 'volume_id': volume.uuid, 'control_dir': d + '/control', 'volume_dir': d + '/volume',
              'mountpoint': d + '/mount', 'nfs_listen': f'{wire(host_of(worker))}:{volume.port}', 'nfs_client': wire(worker), 'nfs_logical_bytes': 64 << 20,
              'nfs_ready_timeout_ms': 600000}
    if csi:
        config['nfs_csi'] = d + '/csi.json'
    return json.dumps(config)


def csi_config(lab, volume, worker):
    d, keys = volume.dir, f'/hfs/keys/{volume.name}'
    out = {'format_version': 1, 'cluster_id': lab.state['cluster'], 'worker': worker, 'view': volume.view, 'dir': d + '/csi', 'api_port': volume.api,
           **{f'api_{what}': f'{keys}/{name}' for what, name in (('cert', 'api.crt'), ('key', 'api.key'), ('client_ca', 'client-ca.crt'))},
           'etcd_endpoints': [f'https://{OUTSIDE}:2379'], 'etcd_ca': '/hfs/keys/etcd/ca.crt', 'etcd_cert': '/hfs/keys/etcd/publisher.crt',
           'etcd_key': '/hfs/keys/etcd/publisher.key'}
    if volume.read_only:
        out |= {'read_only': True, 'shared_readers': True}
    return json.dumps(out)


def host_volumes(lab, worker):
    """New, empty volumes at the worker's host, each served by a plain nfs-serve for the fill."""
    host = host_of(worker)
    lab.ssh(host, 'mkdir -p /usr/local/bin')  # a FreeBSD without packages has none
    upload(lab, host, lab.dir / 'bin/homelabfs', '/usr/local/bin/homelabfs')
    lab.ssh(host, 'chmod 755 /usr/local/bin/homelabfs; zfs create -o mountpoint=/hfs hfsdata0/hfs; chmod 700 /hfs; mkdir -m 700 /hfs/keys /hfs/keys/etcd')
    tls = lab.dir / 'etcd-tls'
    for name in ('ca.crt', 'publisher.crt', 'publisher.key'):
        lab.put(host, f'/hfs/keys/etcd/{name}', (tls / name).read_text())
    for v in lab.volumes.values():
        lab.ssh(host, f'zfs create -o quota=2G hfsdata0/hfs/{v.name}; chmod 700 {v.dir}; mkdir -m 700 {v.dir}/mount')
        node = json.loads(lab.ssh(host, f'/usr/local/bin/homelabfs node-init --control {v.dir}/control'))['node_id']
        lab.state.setdefault('nodes', {})[f'{host}/{v.name}'] = node
        lab.put(host, f'{v.dir}/config.json', host_config(v, node, worker, False))
        lab.ssh(host, f'/usr/local/bin/homelabfs volume-init --config {v.dir}/config.json --disposable-validation')
        lab.ssh(host, f'nohup /usr/local/bin/homelabfs nfs-serve --config {v.dir}/config.json --disposable-validation >{v.dir}/fill.jsonl 2>{v.dir}/fill.log </dev/null & echo $! >{v.dir}/pid')
        until(f'{v.name} at {host} serves the fill', lambda v=v: '{' in lab.ssh(host, f'cat {v.dir}/fill.jsonl'), 300)


def fill(lab, worker, fixture):
    """Fills the volumes through NFS, before any of them has publication: each has a directory that
    the pods' user may write, and "shared" has the fixture."""
    options = 'vers=3,proto=tcp,mountproto=tcp,nolock,hard,timeo=600,retrans=2,nosuid,nodev'
    upload(lab, worker, fixture, '/root/fixture.tar')
    for v in lab.volumes.values():
        what = 'tar -C /mnt -xf /root/fixture.tar --no-same-owner' if v.read_only else f'mkdir /mnt/data && chown {USER}:{USER} /mnt/data'
        lab.ssh(worker, f'set -e; mount -t nfs -o {options},port={v.port},mountport={v.port} {wire(host_of(worker))}:/ /mnt; {what}; chmod 755 /mnt; sync -f /mnt; umount /mnt', timeout=600)
        lab.ssh(host_of(worker), f'kill -TERM $(cat {v.dir}/pid); while kill -0 $(cat {v.dir}/pid) 2>/dev/null; do sleep 1; done', timeout=300)


def make_fixture(path):
    """Some small, some large files and a deep directory, with their checksums. The same every time."""
    import hashlib
    import io
    import random
    rng = random.Random(20261227)
    files = {f'd{i % 4}/f{i:02}': rng.randbytes(rng.choice([0, 1, 4096, 4097, 70000])) for i in range(40)}
    files['big'] = rng.randbytes(5 << 20)
    files['deep/' * 12 + 'end'] = b'end\n'
    files['SHA256SUMS'] = ''.join(f'{hashlib.sha256(b).hexdigest()}  {n}\n' for n, b in sorted(files.items())).encode()
    with tarfile.open(path, 'w') as t:
        for name, content in sorted(files.items()):
            m = tarfile.TarInfo(name)
            m.size, m.mode = len(content), 0o644
            t.addfile(m, io.BytesIO(content))


def publish_hosts(lab):
    """Turns publication on: records, supervisors, and each volume's first claim, made at one host only."""
    for worker in WORKERS:
        host = host_of(worker)
        for v in lab.volumes.values():
            lab.put(host, f'{v.dir}/csi.json', csi_config(lab, v, worker))
            lab.put(host, f'{v.dir}/config.json', host_config(v, lab.state['nodes'][f'{host}/{v.name}'], worker, True))
            lab.ssh(host, f'/usr/local/bin/homelabfs nfs-csi-init --config {v.dir}/config.json --disposable-validation')
            lab.supervise(host, v)
    for worker in WORKERS:
        for v in lab.volumes.values():
            wait_serving(lab, host_of(worker), v)
    for v in lab.volumes.values():
        until(f'the first claim of {v.name}', lambda v=v: lab.ssh(HOSTS[0], f"/usr/local/bin/homelabfs nfs-csi-claim --config {v.dir}/config.json --confirm 'first claim of {v.uuid}'"), 120)


def wait_serving(lab, host, volume, seen=0):
    """Waits until the supervisor's newest line, after at least "seen" lines, says serving."""
    def look():
        lines = lab.supervisor(host, volume)
        return len(lines) > seen and lines[-1]['supervisor'] == 'serving' and lines[-1]
    return until(f'{volume.name} at {host} is served', look, 900)


# --- deploy: the workers ---

UNIT = """[Unit]
Description=k3s of the CSI rehearsal
After=network-online.target
[Service]
Type=notify
KillMode=process
Delegate=yes
LimitNOFILE=1048576
TasksMax=infinity
TimeoutStartSec=0
Restart=always
RestartSec=5s
ExecStart=/usr/local/bin/k3s {role} --token-file=/etc/rancher/k3s/token --node-name={name} --node-ip={ip} --flannel-iface=eth2 --pause-image={pause} {more}
[Install]
WantedBy=multi-user.target
"""


def worker_system(lab, worker):
    """Packages, the wire between the workers, the filter towards the host, and the driver's directories."""
    lab.ssh(worker, 'mkdir -p /root/rpm /etc/rancher/k3s; systemctl disable --now kdump rngd irqbalance dnf-makecache.timer', timeout=600)  # they cost an emulated CPU for minutes
    for path in RPMS:
        upload(lab, worker, fetch(f'{ROCKY_RPMS}/{path}', path.split('/')[1]), '/root/rpm/')
    lab.ssh(worker, 'rpm --import /etc/pki/rpm-gpg/RPM-GPG-KEY-Rocky-9 && rpm -K /root/rpm/*.rpm && rpm -U --replacepkgs /root/rpm/*.rpm', timeout=300)
    lab.ssh(worker, f'nmcli -t -f NAME con | grep -q ^workers$ || nmcli con add type ethernet ifname eth2 con-name workers ipv4.method manual ipv4.addresses {wire(worker, 78)}/24 ipv6.method disabled; nmcli con up workers')
    lab.ssh(worker, f'mkdir -p -m 700 {CREDENTIALS} /var/lib/homelabfs-csi && mkdir -p -m 755 /var/lib/node_exporter/textfile_collector')
    lab.put(worker, '/root/csi_ask.py', (csi_lab.HERE / 'csi_ask.py').read_text())
    load_filter(lab, worker)


def load_filter(lab, worker):
    """The rules that an administrator loads; they do not survive a boot, and nothing here pretends so."""
    spec = (REPO / 'docs/spec/CSI-deployment.md').read_text()
    lab.put(worker, '/etc/homelabfs-csi.nft', csi_lab.filter_rules(spec, wire(worker), wire(host_of(worker))))
    lab.ssh(worker, 'nft delete table inet homelabfs_csi 2>/dev/null; nft -f /etc/homelabfs-csi.nft')


def k3s(lab, worker):
    mirror = f'{{"endpoint": ["http://{REGISTRY}"]}}'
    lab.put(worker, '/etc/rancher/k3s/registries.yaml', '{"mirrors": {%s}}' % ', '.join(f'"{r}": {mirror}' for r in ('docker.io', 'registry.k8s.io', 'registry.example.invalid')))
    lab.put(worker, '/etc/rancher/k3s/token', lab.state['token'])
    upload(lab, worker, lab.dir / 'bin/k3s', '/usr/local/bin/k3s')
    server = worker == WORKERS[0]
    more = ('--advertise-address={0} --tls-san=127.0.0.1 --disable=traefik,servicelb,metrics-server,local-storage,coredns --disable-helm-controller '
            '--disable-network-policy --disable-cloud-controller --kube-apiserver-arg=request-timeout=3m' if server else '--server=https://{0}:6443').format(wire(WORKERS[0], 78))
    lab.put(worker, '/etc/systemd/system/k3s.service', UNIT.format(role='server' if server else 'agent', name=worker, ip=wire(worker, 78), pause=lab.state['images']['pause'], more=more), '644')
    lab.ssh(worker, 'chmod 755 /usr/local/bin/k3s; restorecon /usr/local/bin/k3s; systemctl daemon-reload; systemctl enable --no-block --now k3s')


def cluster(lab):
    lab.state['token'] = secrets.token_hex(24)
    k3s(lab, WORKERS[0])
    until('the API server', lambda: lab.ssh(WORKERS[0], 'test -s /etc/rancher/k3s/k3s.yaml && k3s kubectl get --raw /readyz', check=False).stdout == 'ok', 900, 5)
    config = lab.dir / 'kubeconfig'
    config.touch(0o600)
    config.write_text(lab.ssh(WORKERS[0], 'cat /etc/rancher/k3s/k3s.yaml'))
    tunnel(lab)
    k3s(lab, WORKERS[1])

    def ready():
        nodes = json.loads(lab.kubectl('get', 'nodes', '-o', 'json'))['items']
        good = [n for n in nodes if any(c['type'] == 'Ready' and c['status'] == 'True' for c in n['status']['conditions'])]
        return len(good) == 2
    until('both nodes are Ready', ready, 900, 5)


# --- deploy: the driver and the volumes in Kubernetes ---

def driver_config(lab):
    """nodes.json and views.json with one host API for each volume, and a server CA of its own for each."""
    nodes = [{'node': w, 'worker': w, 'host_apis': [{'volume': v.uuid, 'host_api': f'{wire(host_of(w))}:{v.api}'} for v in lab.volumes.values()],
              'distinct_server_cas': True} for w in WORKERS]
    views = [{'volume': v.uuid, 'view': v.view, 'read_only': v.read_only, 'subtree': False} for v in lab.volumes.values()]
    return {'apiVersion': 'v1', 'kind': 'ConfigMap', 'metadata': {'name': 'homelabfs-csi', 'namespace': DRIVER_NS},
            'data': {'nodes.json': json.dumps({'cluster': lab.state['cluster'], 'nodes': nodes}), 'views.json': json.dumps({'views': views})}}


def manifests(lab):
    """The repository's own manifests, filled in; only config.yaml is replaced, because it has one API for each node."""
    values = {'DRIVER_IMAGE': lab.state['images']['driver'], 'REGISTRAR_IMAGE': lab.state['images']['registrar']}
    out = []
    for name in ('namespace', 'csidriver', 'rbac', 'controller', 'node'):
        text = (REPO / f'deploy/csi/driver/{name}.yaml').read_text()
        out.append(re.sub(r'\$\{(\w+)\}', lambda m: values[m.group(1)], text))
    return '\n---\n'.join(out)


def pv_and_claim(lab, name, volume, mode):
    ns = lab.state['namespace']
    meta = {'name': f'{ns}-{name}', 'labels': {'homelabfs-run': lab.state['run']}}
    size = {'storage': '64Mi'}
    return [{'apiVersion': 'v1', 'kind': 'PersistentVolume', 'metadata': meta,
             'spec': {'capacity': size, 'volumeMode': 'Filesystem', 'accessModes': [mode], 'persistentVolumeReclaimPolicy': 'Retain', 'storageClassName': '',
                      'claimRef': {'namespace': ns, 'name': name}, 'csi': {'driver': DRIVER, 'volumeHandle': volume.handle}}},
            {'apiVersion': 'v1', 'kind': 'PersistentVolumeClaim', 'metadata': {'name': name, 'namespace': ns},
             'spec': {'volumeMode': 'Filesystem', 'accessModes': [mode], 'storageClassName': '', 'volumeName': meta['name'], 'resources': {'requests': size}}}]


def apply(lab, objects):
    text = objects if isinstance(objects, str) else json.dumps({'apiVersion': 'v1', 'kind': 'List', 'items': objects})
    lab.kubectl('apply', '-f', '-', text=text)


def install_driver(lab):
    ns = lab.state['namespace']
    apply(lab, manifests(lab))
    apply(lab, [driver_config(lab), {'apiVersion': 'v1', 'kind': 'Namespace', 'metadata': {'name': ns, 'labels': {
        'homelabfs-run': lab.state['run'], 'pod-security.kubernetes.io/enforce': 'restricted'}}}])
    for v in lab.volumes.values():
        apply(lab, pv_and_claim(lab, v.name, v, 'ReadOnlyMany' if v.read_only else 'ReadWriteOnce'))
    lab.kubectl('label', 'nodes', '--all', '--overwrite', 'homelabfs.buetow.org/canary=true')
    until('the driver is registered at both workers', lambda: driver_ready(lab), 900, 5)


def driver_ready(lab, workers=WORKERS):
    nodes = json.loads(lab.kubectl('get', 'csinodes', '-o', 'json'))['items']
    have = {n['metadata']['name'] for n in nodes if any(d['name'] == DRIVER for d in n['spec'].get('drivers') or [])}
    return set(workers) <= have and all(lab.driver_unit(w)[1] for w in workers)


def deploy(lab):
    steps = [('build', lambda: build(lab)), ('claim store', lambda: claim_store(lab)), ('images', lambda: images(lab)),
             ('volumes', lambda: both(lambda w: host_volumes(lab, w))), ('fixture', lambda: make_fixture(lab.dir / 'fixture.tar')),
             ('fill', lambda: both(lambda w: fill(lab, w, lab.dir / 'fixture.tar'))), ('worker systems', lambda: both(lambda w: worker_system(lab, w))),
             ('certificates', lambda: csi_pki.issue_all(lab, 'first')), ('supervisors and claims', lambda: publish_hosts(lab)),
             ('cluster', lambda: cluster(lab)), ('driver', lambda: install_driver(lab))]
    done = lab.state.setdefault('deployed', [])
    for name, step in steps:
        if name in done:
            continue
        print(f'{time.strftime("%T")} {name}', flush=True)
        step()
        done.append(name)
        lab.save()
    print(f'{time.strftime("%T")} deployed')


def both(f):
    """Runs f for both workers at once; the first failure is raised."""
    with ThreadPoolExecutor(2) as pool:
        list(pool.map(f, WORKERS))


def down(lab):
    """Deletes the run. A supervisor may refuse to stop (K01-guest-cut), so the VMs are switched off, not shut down."""
    for name in ('tunnel', 'registry', 'etcd'):
        pid = own_pid(lab, name)
        if pid:
            os.kill(pid, signal.SIGTERM)
    for vm in csi_lab.SSH_PORTS:
        subprocess.run([csi_lab.VM_SH, 'cut', vm], env={**os.environ, 'HFS_VMS': str(VMS)}, check=False)
        shutil.rmtree(lab.vms / vm, ignore_errors=True)
    shutil.rmtree(lab.dir, ignore_errors=True)


def main(argv):
    lab = Lab(VMS)
    if argv == ['up']:
        up(lab)
    elif argv == ['deploy']:
        deploy(lab.load())
    elif argv == ['services']:
        services(lab.load())
        tunnel(lab)
    elif argv and argv[0] == 'run':
        import csi_cases
        return csi_cases.run_cases(lab.load(), argv[1:])
    elif argv == ['tidy']:
        import csi_cases
        return csi_cases.tidy(lab.load())
    elif argv == ['down', '--delete']:
        down(lab)
    else:
        print(__doc__, file=sys.stderr)
        return 2
    return 0


if __name__ == '__main__':
    try:
        sys.exit(main(sys.argv[1:]))
    except LabError as err:
        print(f'csi_vms: {err}', file=sys.stderr)
        sys.exit(1)
