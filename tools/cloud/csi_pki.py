"""The certificates of the CSI rehearsal, issued as an administrator would: every key is made on
the machine that uses it and stays there, only the request leaves it, and the CAs are here.

One server CA for each volume (distinct_server_cas), one CA for the workers' client
certificates, and one of its own for the claim store. All are disposable and end with the run.
"""
import re
import tempfile
from concurrent.futures import ThreadPoolExecutor

from csi_lab import CREDENTIALS, WORKERS, LabError, host_of, run, wire

DAYS = 30
NEW_KEY = 'umask 077; openssl genpkey -algorithm ed25519 -out {0}.new && openssl req -new -key {0}.new -subj /CN={1}'


def new_ca(where, name, key=None):
    """A CA here; with key the same key again in a new certificate, as a reissue."""
    where.mkdir(mode=0o700, parents=True, exist_ok=True)
    if key is None:
        run(['openssl', 'genpkey', '-algorithm', 'ed25519', '-out', where / f'{name}.key'])
        key = where / f'{name}.key'
    run(['openssl', 'req', '-new', '-x509', '-key', key, '-days', str(DAYS), '-subj', f'/CN={name}', '-addext', 'basicConstraints=critical,CA:TRUE',
         '-addext', 'keyUsage=critical,keyCertSign', '-out', where / f'{name}.crt'])
    return where / f'{name}.crt'


def server_names(address):
    return f'subjectAltName=IP:{address}\nextendedKeyUsage=serverAuth\n'


def worker_name(cluster, worker):
    return f'subjectAltName=URI:homelabfs-csi://{cluster}/node/{worker}\nextendedKeyUsage=clientAuth\n'


def sign(ca, request, names, days=DAYS):
    """Signs a request with only the names given here: what the request itself asks for is ignored."""
    if not re.search(r'BEGIN CERTIFICATE REQUEST', request) or 'PRIVATE' in request:
        raise LabError('this is no certificate request')
    with tempfile.NamedTemporaryFile('w', suffix='.ext') as extensions:
        extensions.write(f'basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\n{names}')
        extensions.flush()
        return run(['openssl', 'x509', '-req', '-CA', ca, '-CAkey', ca.with_suffix('.key'), '-set_serial', '0x' + run(['openssl', 'rand', '-hex', '16']).strip(),
                    '-days', str(days), '-extfile', extensions.name], request)


def local_set(where, clients):
    """The claim store's own CA, its server certificate and its clients; etcd takes a client's CN as its user."""
    ca = new_ca(where, 'ca')
    for name, names in [('etcd', 'subjectAltName=IP:127.0.0.1,IP:10.0.2.2\nextendedKeyUsage=serverAuth\n')] + [(c, 'extendedKeyUsage=clientAuth\n') for c in clients]:
        request = run(['openssl', 'req', '-new', '-newkey', 'ed25519', '-noenc', '-keyout', where / f'{name}.key', '-subj', f'/CN={name}'])
        (where / f'{name}.crt').write_text(sign(ca, request, names))


def request_on(lab, vm, key, name):
    """Makes a new key beside the old one on the machine and brings the request back."""
    return lab.ssh(vm, NEW_KEY.format(key, name))


def issue_worker(lab, worker, volume, ca_dir, where=None, days=DAYS, signer=None):
    """A worker's set for one volume. The old set stays beside it until take_new."""
    where = where or f'{CREDENTIALS}/{volume.uuid}'
    lab.ssh(worker, f'mkdir -p -m 700 {where}')
    request = request_on(lab, worker, f'{where}/node.key', worker)
    lab.put(worker, f'{where}/node.crt.new.tmp', sign(signer or ca_dir / 'clients.crt', request, worker_name(lab.state['cluster'], worker), days))
    lab.put(worker, f'{where}/host-ca.crt.new.tmp', (ca_dir / f'{volume.name}.crt').read_text())
    lab.ssh(worker, f'cd {where} && mv node.crt.new.tmp node.crt.new && mv host-ca.crt.new.tmp host-ca.crt.new')


def issue_host(lab, worker, volume, ca_dir):
    host, where = host_of(worker), f'/hfs/keys/{volume.name}'
    lab.ssh(host, f'mkdir -p -m 700 {where}')
    request = request_on(lab, host, f'{where}/api.key', f'{host}-{volume.name}')
    lab.put(host, f'{where}/api.crt.new.tmp', sign(ca_dir / f'{volume.name}.crt', request, server_names(wire(host))))
    lab.put(host, f'{where}/client-ca.crt.new.tmp', (ca_dir / 'clients.crt').read_text())
    lab.ssh(host, f'cd {where} && mv api.crt.new.tmp api.crt.new && mv client-ca.crt.new.tmp client-ca.crt.new')


def take_new(lab, vm, where, keep):
    """Puts a complete new set in place; the old one goes to the directory "keep" beside the sets."""
    lab.ssh(vm, f'set -e; umask 077; mkdir -p {keep}; cd {where}; for n in *.new; do o=${{n%.new}}; if [ -e $o ]; then mv $o {keep}/; fi; mv $n $o; done')


def issue_all(lab, name):
    """A whole generation of CAs and sets for every volume at both workers, taken into use at once.
    The services must be stopped, or never have run."""
    ca_dir = lab.dir / 'ca' / name
    new_ca(ca_dir, 'clients')
    for v in lab.volumes.values():
        new_ca(ca_dir, v.name)

    def pair(w):
        for v in lab.volumes.values():
            issue_worker(lab, w, v, ca_dir)
            issue_host(lab, w, v, ca_dir)
            take_new(lab, w, f'{CREDENTIALS}/{v.uuid}', f'/root/old-credentials/before-{name}/{v.name}')
            take_new(lab, host_of(w), f'/hfs/keys/{v.name}', f'/hfs/old-keys/before-{name}/{v.name}')
    with ThreadPoolExecutor(2) as pool:
        list(pool.map(pair, WORKERS))
    lab.state['certificates'] = name
