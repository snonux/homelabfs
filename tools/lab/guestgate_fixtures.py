"""Good evidence of a whole guest gate run, made up for the tests of
guestgate_eval.py and guestgate.sh (task tb5). Nothing here was measured.

Every test starts from evidence that passes and changes one thing in it.
test_guestgate_client.py holds the workload logs made here against the ones
that the real nfs7-client.py and guestgate-client.py write.
"""
import hashlib
import json
from pathlib import Path

import guestgate_eval as ev

RUN = 'nfs7-20270101-r90'
KERNEL = '5.14.0-741.35.1.el9_9.x86_64'
VALUES = {'R8_RUN': 'nfs7-20261223-r8', 'R8_W9': 'passed', 'KERNEL': KERNEL, 'PROFILE': 'p2', 'HOMELABFS_COMMIT': '9c' * 20, 'HOMELABFS_SHA256': 'ab' * 32,
          'MSYNC_LIMIT_MS': 3000, 'OP_SLOWEST_MS': 40, 'G7_IMAGE': 'cd' * 32}
FACTS = {'kernel': KERNEL, 'boot_id': '11111111-2222-3333-4444-555555555555', 'selinux': 'Enforcing', 'tainted': 0,
         'modules_loaded': 90, 'foreign_modules': [], 'kernel_vendor': 'Rocky Enterprise Software Foundation'}
READY = 'ready: {"profile":"x","listen":"172.31.254.1:32049","logical_bytes":67108864,"fail_for_good":true,"drill_hold":true,"refuse_all":false}\n'


def sha(text):
    return hashlib.sha256(text.encode()).hexdigest()


def log(wl, ops, extra=(), ok=True, **fields):
    """A workload's log: PROGRESS lines, other lines, RESULT."""
    lines = ['PROGRESS %s %d op ok 1.5' % (wl, i) for i in range(1, ops + 1)] + list(extra)
    result = dict(fields, workload=wl, ok=ok, operations=ops, mutations=ops)
    return '\n'.join(lines + ['RESULT ' + json.dumps(result, sort_keys=True)]) + '\n'


START = 1798797600  # of every attempt, by Rocky's clock


def at(i):
    """Operation i began in second i of the attempt and took half a second."""
    return 'AT %d %.3f %.3f' % (i, START + i, START + i + 0.5)


def acks(n, planned=None, **fields):
    lines = [x for i in range(n) for x in ('ACK %s %d %s' % (('sync', 'fsync')[i % 2], i, sha('rec%d' % i)), at(i))]
    return log('acks', n + 2, lines, acked=n, **dict({'planned': planned or n, 'errors': [], 'slowest_ms': 900.0}, **fields))


def have(n):
    lines = ['HAVE %s %d %s' % (('sync', 'fsync')[i % 2], i, sha('rec%d' % i)) for i in range(n)]
    return log('acks-check', 3, lines, records=n, probe_files=[])


def listing(step, n):
    return {'step': step, 'expected': n, 'listed': n, 'unique': n, 'missing': 0, 'extra': 0}


def record(stop, n=1, **wait):
    w = {'mount': 1, 'authority': 'g8/life-2', 'window': True, 'server_stop': stop, 'attempts': 1, 'first_boottime_ns': 5 * 10**12,
         'first_wall': '2027-01-01T10:00:00Z', 'last_boottime_ns': 5 * 10**12 + 10**8, 'last_worked': True, 'done_ns': 10**8, 'gone_ns': 2 * 10**8,
         'outcome': 'unmounted'}
    w.update(wait)
    return {'format': 1, 'id': {'volume': 'g8-' + stop, 'view': 'gate', 'stage': n}, 'target': '/var/tmp/hfs-nfs7-%s/nm/g8-%s/mnt' % (RUN, stop), 'source': '172.31.254.1:/',
            'port': 32049, 'read_only': False, 'file_id': 7, 'boot_id': FACTS['boot_id'], 'phase': 'unmounted', 'mounts': 1, 'waits': [w]}


OPS = ('NULL GETATTR SETATTR LOOKUP ACCESS READLINK READ WRITE CREATE MKDIR SYMLINK MKNOD REMOVE RMDIR RENAME LINK READDIR READDIRPLUS '
       'FSSTAT FSINFO PATHCONF COMMIT').split()


def mountstats(read=0, server=0, sent=0, **ops):
    """/proc/PID/mountstats of one mount, in the layout of window r8 (W7)."""
    ops = dict({'NULL': 1, 'GETATTR': 2, 'READ': read}, **ops)
    return ('device 172.31.254.1:/ mounted on /var/tmp/hfs-nfs7-%s/mnt-a with fstype nfs statvers=1.1\n\topts:\trw,vers=3,hard\n\tage:\t6\n'
            '\tevents:\t0 0 0 1 1 \n\tbytes:\t0 0 %d 0 %d %d 0 0 \n\tRPC iostats version: 1.1  p/v: 100003/3 (nfs)\n\tper-op statistics\n' % (RUN, server, server, sent)
            + ''.join('%12s: %d %d 0 0 0 0 0 0 0\n' % (n, ops.get(n, 0), ops.get(n, 0)) for n in OPS))


MOUNTED = 'PASS mount /var/tmp/hfs-nfs7-%s/mnt-a (vers=3,hard)\n' % RUN
STAGED = ''.join('{"op":"%s","ok":true,"record":{"format":1}}\n' % op for op in ('stage', 'umount'))
KILLED = 'KILLED pid=4711 life=1 status=137\n' + READY
RESTARTED = 'exit status 0\n' + READY
STOPPED = 'exit status 0\n'  # what a clean stop prints
SMALL = RESTARTED.replace('67108864', '16777216')  # the volume of G4 journal


def pods():
    lines = ['PROGRESS pods-%s %d round ok 3.1' % (p, i) for i in range(1, 21) for p in 'ab']
    lines += ['POD %s DONE rounds=20 label=system_u:system_r:container_t:s0:c%d,c%d' % (p, n, n + 9) for p, n in (('a', 10), ('b', 30))]
    return '\n'.join(lines) + '\n'


def owners(**changed):
    """What G2 recorded of every owner; changed: {check: (uid, gid, mode)}."""
    table = dict(ev.OWNERS, **{k.replace('_', '-'): v for k, v in changed.items()})
    return {k: {'uid': u, 'gid': g, 'mode': m} for k, (u, g, m) in table.items()}


def filled(case, made):
    """The client's calls of a `fill` that was refused after `made`."""
    if case == 'objects':
        return mountstats(CREATE=made + 1, SETATTR=made, REMOVE=1)
    files = made + 1 if case == 'payload' else 2
    return mountstats(WRITE=(made + 1) * 16, CREATE=files, SETATTR=files, COMMIT=made + 1, REMOVE=1, sent=(made + 1) << 20)


def files_of(gate, case, n=1):
    """{name: text} of the evidence that only attempt n of this case has."""
    if gate == 'G1':
        return {'basic.out': log('basic', 7, sha256=sha('d'), read_sha256=sha('d'), statfs_total=67108864)}
    if gate == 'G2':
        return {'ids.out': log('ids', 36, checks={k: True for k in ev.IDS}, answers={}, owners=owners())}
    if gate == 'G3':
        return {'acks.out': acks(60), 'check.out': have(60), 'check.mountstats': mountstats(4, 60 * 4096), 'kill.txt': KILLED}
    if gate == 'G4' and case == 'names':
        steps = [listing('create', 1500), listing('rename', 1500), listing('link', 1600), listing('unlink', 1300)]
        return {'names.out': log('names', 3000, listings=steps, links_ok=True, data_ok=True), 'fresh.out': log('names-check', 1, listings=[listing('fresh', 1300)]),
                'fresh.mountstats': mountstats(READDIRPLUS=5)}
    if gate == 'G4':
        # The counts measured with 2c5's code, but for the objects (8m5: four operations a file); one file is then removed.
        made = {'objects': 3584, 'payload': 64, 'journal': 52}[case]
        kept = made if case == 'journal' else made - 1
        stats = {'objects': mountstats(READDIRPLUS=9), 'payload': mountstats(kept * 16, kept << 20), 'journal': mountstats(16, 1 << 20)}[case]
        return {'check.mountstats': stats, 'fill.mountstats': filled(case, made), 'fill.out': log('fill', made + 1, kind=case, made=made, error='ENOSPC', remove_ok=True),
                'server.txt': READY.replace('67108864', '16777216') if case == 'journal' else READY, 'restart.txt': SMALL if case == 'journal' else RESTARTED,
                'check.out': log('fill-check', 3, kind=case, found=kept, data_ok=True, gone_ok=True, remove_ok=True)}
    if gate == 'G5':
        return {'mmap.out': log('mmap', 82, msync_ms=[180.0] * 8)}
    if gate == 'G6':
        return {'locks.out': log('locks', 4, conflicts={'flock': True, 'fcntl': True})}
    if gate == 'G7':
        return {'pods.out': pods(), 'pods.mountstats': mountstats(WRITE=40, sent=640), 'avc.txt': 'AVC count=0 rc=0 control=2\n'}
    if gate == 'G8':
        out = {'acks.out': acks(20), 'check.out': have(20), 'check.mountstats': mountstats(2, 20 * 4096)}
        out.update({'kill.txt': KILLED} if case == 'killed' else {'restart.txt': RESTARTED})
        if case != 'open':
            out.update({'nm.txt': STAGED, 'record.json': json.dumps(record(case, n)), 'root-id.out': log('root-id', 1, inode=77)})
        return out
    if gate == 'G9':
        good = log('sqlite-check', 5, integrity='ok', rows=500, direct_integrity='ok', direct_rows=500)
        return {'sqlite.mountstats': mountstats(3, 9000), 'check.mountstats': mountstats(4, 50000), 'fresh.mountstats': mountstats(1, 41000),
                'sqlite.out': log('sqlite', 53, [at(i) for i in range(50)], transactions=50, rows=500), 'check.out': good, 'fresh.out': good,
                **({'kill.txt': KILLED} if case == 'killed' else {'restart.txt': RESTARTED})}
    below = 'names=BELOW-MARKER sha=' + sha('below')
    return {'acks.out': acks(12, 400, errors=['EIO'], error_at=START + 13.1, probes={p: ['EIO'] * 3 for p in ev.PROBES}), 'check.out': have(12), 'check.mountstats': mountstats(2, 12 * 4096),
            'dead.txt': STOPPED, 'below.txt': 'BELOW before %s\nBELOW after %s\n' % (below, below)}


def seal(d):
    """SHA256SUMS, as guestgate.sh writes it when an attempt ends."""
    names = sorted(p.name for p in Path(d).iterdir() if p.name != 'SHA256SUMS')
    (Path(d) / 'SHA256SUMS').write_text(''.join('%s  %s\n' % (hashlib.sha256((Path(d) / n).read_bytes()).hexdigest(), n) for n in names))


def planned(gate, case):
    """The planned action, and Rocky's clock read before and after it: between two
    operations of the writer; in G10 after its last one."""
    action = ev.PLANNED.get((gate, case))
    first = START + (12.6 if gate == 'G10' else 8.6)
    return {'action': action, 'at': START, 'from': first, 'to': first + 0.4} if action else {}


def journal(root, gate, name, rc=0):
    """The two lines of an attempt in guestgate.sh's journal."""
    with open(Path(root) / 'journal', 'a') as f:
        f.write('2027-01-01T10:00:00Z intent attempt %s/%s\n2027-01-01T10:01:00Z result attempt %s/%s rc=%d\n' % (gate, name, gate, name, rc))


def attempt(root, gate, case, n, run=RUN):
    d = Path(root) / gate / ('%s-%02d' % (case, n))
    d.mkdir(parents=True)
    journal(root, gate, d.name)
    frame = {'format': 1, 'run': run, 'gate': gate, 'attempt': d.name, 'started': '2027-01-01T10:00:00Z', 'ended': '2027-01-01T10:01:00Z',
             'rc': 0, 'why': '', 'acted': {'all': 'none'}, 'planned': planned(gate, case)}
    files = {'attempt.json': json.dumps(frame), 'facts-before.json': json.dumps(FACTS), 'facts-after.json': json.dumps(FACTS),
             'kernel.log': 'KERNLOG BEGIN\nKERNLOG END rc=0\n', 'umount.txt': 'PASS umount /var/tmp/x/mnt-a (first try)\n',
             'server.txt': READY * (2 if gate == 'G10' else 1), 'mount.txt': MOUNTED,
             'nfsfs.txt': 'NFSFS GONE after 1 s\n', 'stop.txt': STOPPED, **files_of(gate, case, n)}
    for name, text in files.items():
        (d / name).write_text(text)
    seal(d)
    return d


def plan(root, run=RUN, **values):
    Path(root).mkdir(parents=True, exist_ok=True)
    entries = [{'name': k, 'value': v, 'from': 'test'} for k, v in dict(VALUES, **values).items()]
    artifacts = {'homelabfs': values.get('HOMELABFS_SHA256', VALUES['HOMELABFS_SHA256'])}
    text = json.dumps({'run': run, 'placeholders': entries, 'artifacts': artifacts})
    (Path(root) / 'plan.json').write_text(text)
    (Path(root) / 'plan.sha256').write_text(sha(text) + '\n')


def whole_run(root):
    plan(root)
    for gate, cases in ev.TABLE.items():
        for case, runs, _ in cases:
            for n in range(1, runs + 1):
                attempt(root, gate, case, n)
