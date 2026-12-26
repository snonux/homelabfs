#!/usr/bin/env python3
"""canary_kind_record.py [--lab DIR]: what the lab tools print, call and write
for a run with one of the OLD names (task rk5, CN3 of docs/design/Canary-plan.md).

The run kind `canary` must change nothing for the existing kinds. So the jail,
serve, Rocky, client and net tools and the lock (fence-owed.sh, and the window's
and the gate's use of it) run here on fake hosts, with fixed inputs, for a run
named nfs7-YYYYMMDD-rN, and everything that comes out is recorded: exit status,
stdout, stderr, every command the tool called, and every file it wrote with its
mode. What changes from run to run (the temporary directory, times, PIDs, a
new UUID) is replaced by a fixed word.

    python3 -B tools/lab/canary_kind_record.py --lab DIR [--text] >FILE

DIR holds the tools to record (default: this directory); the fakes are always
this checkout's. The output is one SHA-256 per recorded piece, named by its
part, step and arguments; --text gives the pieces themselves, to compare two
checkouts by hand (they name the lab's addresses: keep that output out of the
repository). tools/lab/testdata/canary-kind-old-names.json was written this
way from the tools of origin/main at b968371b, before the kind was added;
test_canary_kind.py records this checkout's tools again and compares.
"""
from pathlib import Path
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time

import nfs7_jailmodel as model
import test_nfs7_tools as T

HERE = Path(__file__).resolve().parent
RUN = T.RUN
UNDO_RUN = 'nfs7-20261224-r3'
FIXED = [(re.compile(p), w) for p, w in (
    (r'\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ', '<TIME>'),
    (r'[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}', '<UUID>'),
    (r'\b(pid|PID|age) \d+', r'\1 <N>'),
    (r'pid=\d+', 'pid=<N>'),
    (r'kill -([A-Z0-9]+) \d+', r'kill -\1 <N>'),
    (r'\bps -p \d+', 'ps -p <N>'),
    (r'\bps -o rss= -p \d+', 'ps -o rss= -p <N>'),
    # The forms of the proof before a signal (review vk5, X1, X10): none of them is in a record of before it.
    (r'\bps -ww -p \d+', 'ps -ww -p <N>'),
    (r'\bps -o etimes= -p \d+', 'ps -o etimes= -p <N>'),
    (r'(-o uid= -o command= -p) \d+(,\d+)*', r'\1 <N>'),
    (r'\bps -ww -o pid= -o command= -p \d+(,\d+)+', 'ps -ww -o pid= -o command= -p <N>'),  # alive's second question (Z1)
    (r'(?m)^RSS \d+$', 'RSS <N>'),
    # The dead-man's tick may hold the volume lock for a moment: not the tool's answer.
    (r'(?m)^waiting for the lock .*\n', ''),
)]
# Files that hold a time in seconds; the *.since ones are the proof's (review vk5, X1, Y3): seconds since boot.
NUMBERS = {'heartbeat', 'launched.since', 'server.since', 'supervisor.since', 'since'}


class Cleanups:
    """What a Rig wants of a test: somewhere to leave its cleanups."""

    def __init__(self):
        self.todo = []

    def addCleanup(self, f, *args):
        self.todo.append((f, args))

    def close(self):
        for f, args in reversed(self.todo):
            f(*args)


def fixed(text, *roots):
    for i, root in enumerate(roots):
        text = text.replace(str(root), '<TMP%d>' % i)
    for pattern, word in FIXED:
        text = pattern.sub(word, text)
    return text


def files(root, *roots):
    out = {}
    for p in sorted(root.rglob('*')):
        name = fixed(str(p.relative_to(root)), *roots)
        if p.is_symlink():
            out[name] = 'link ' + fixed(os.readlink(p), *roots)
        elif p.is_dir():
            out[name] = 'dir %o' % (p.lstat().st_mode & 0o7777)
        elif p.name in NUMBERS or p.suffix == '.pid':
            out[name] = 'file %o <N>' % (p.lstat().st_mode & 0o7777)
        elif p.parent.name == 'bin':  # staged by the test: the tool itself, or a stub
            out[name] = 'file %o <STAGED>' % (p.lstat().st_mode & 0o7777)
        else:
            out[name] = 'file %o %s' % (p.lstat().st_mode & 0o7777, fixed(p.read_bytes().decode('utf-8', 'replace'), *roots))
    return out


# nfs7-serve.sh, alive: asked every 0.1 s by wait_exit while the daemon dies.
POLLS = ('ps -p <N> -o command=', 'ps -ww -p <N> -o command=', 'ps -ww -o pid= -o command= -p <N>')


def once(calls):
    """CALLS with every look of POLLS once in each row of such looks: alive asks one or two questions each time."""
    out, row = [], set()
    for c in calls:
        if c not in POLLS:
            row = set()
        elif c in row:
            continue
        else:
            row.add(c)
        out.append(c)
    return out


class Tool:
    """One tool on its fake host: every call and, at the end, every file."""

    def __init__(self, lab, tool, fakes, base='/tmp'):
        self.keep = Cleanups()
        self.r = T.Rig(self.keep, tool, fakes, base=base)
        self.r.text = (lab / tool).read_text().replace('\nROOT=\n', '\nROOT=%s\n' % self.r.root, 1)
        self.steps = []
        self.beside = ()  # calls of a dead-man that runs beside the tool: they come at any time

    def call(self, *args):
        p = self.r.run(*args)
        tmp = self.r.tmp
        calls = [fixed(c, tmp) for c in p.calls if c not in self.beside]
        # A look that a tool repeats until a process has ended comes once or more, by the machine's load: it counts once.
        calls = once(calls)
        # The dead-man beside asks whether the daemon lives at each tick, with the tool's own two questions: where it
        # runs, each of them counts once in a step, at its first place.
        calls = [c for i, c in enumerate(calls) if not (self.beside and c in POLLS and c in calls[:i])]
        self.steps.append({'args': list(args), 'rc': p.returncode, 'stdout': fixed(p.stdout, tmp), 'stderr': fixed(p.stderr, tmp), 'calls': calls})
        return p

    def seen(self):
        """The files as they are now, with the last step."""
        self.steps[-1]['files'] = files(self.r.root, self.r.tmp)

    def end(self):
        out = {'steps': self.steps, 'files': files(self.r.root, self.r.tmp)}
        self.keep.close()
        return out


def jail(lab, run=RUN):
    t = Tool(lab, 'nfs7-jail.sh', T.SERVE_FAKES)
    T.f3_host(t.r)
    T.serve_host(t.r)
    t.r.text = t.r.text.replace('\nGONE_S=10\n', '\nGONE_S=1\n')
    sha = hashlib.sha256(T.HOMELABFS.encode()).hexdigest()
    for args in (['dry-run'], ['apply'], ['self-test', '--bin-sha', sha], ['rollback', '--pin-clear'], ['status'],
                 ['apply', '--apply'], ['verify'], ['status'], ['rollback'], ['rollback', '--pin-clear', '--apply'],
                 ['verify'], ['apply', '--apply', '--bin-sha', 'x']):
        t.call(args[0], '--run', run, *args[1:])
    return t.end()


def ended(vol):
    """The dead-man drops its PID file at the tick after a stop, then its lock."""
    deadline = time.time() + 20
    while (vol / 'deadman.pid').exists() or (vol / 'lock').exists():
        if time.time() > deadline:
            raise RuntimeError('the dead-man of %s did not end' % vol)
        time.sleep(0.05)


def serve(lab, run=RUN):
    t = Tool(lab, 'nfs7-serve.sh', dict(T.SERVE_FAKES, uuidgen='echo 0F0E0D0C-0B0A-4908-8706-050403020100'))
    T.serve_host(t.r)
    for a, b in (('POLL_S=5', 'POLL_S=0.2'), ('GRACE_S=10', 'GRACE_S=1'), ('READY_S=15', 'READY_S=5')):
        t.r.text = t.r.text.replace('\n%s\n' % a, '\n%s\n' % b)
    rundir = t.r.root / ('var/tmp/hfs-nfs7-%s' % run)
    (rundir / 'bin').mkdir(parents=True)
    binary = rundir / 'bin/homelabfs'
    binary.write_text(T.HOMELABFS)
    binary.chmod(0o700)
    (rundir / 'bin/nfs7-serve.sh').write_text(t.r.text)
    model.ready_jail(t.r.fake, rundir)
    sha = T.sha(binary)
    for args in (['volume-init'], ['volume-init', '--bin-sha', sha], ['volume-init', '--bin-sha', sha, '--apply']):
        t.call(args[0], '--run', run, '--name', 'w6', *args[1:])
    t.seen()
    for args in (['start'], ['start', '--refuse-all'], ['fail'], ['hold'], ['hung'], ['stop'], ['stop', '--pin', 'clear'],
                 ['stop', '--pin', 'held', '--restart'], ['release'], ['heartbeat'], ['heartbeat', '--apply'], ['status'],
                 ['mark', '--passed'], ['cleanup', '--pin', 'clear'], ['pin', '--set'], ['pin', '--set', '--apply'],
                 ['pin', '--clear', '--apply']):
        t.call(args[0], '--run', run, '--name', 'w6', *args[1:])
    t.beside = ('jls -j hfsnfs7 path',)  # the dead-man's look at the jail, each tick
    for args in (['start', '--apply'], ['status'], ['fail', '--apply'], ['stop', '--pin', 'clear', '--apply']):
        t.call(args[0], '--run', run, '--name', 'w6', *args[1:])
    ended(rundir / 'w6')
    t.beside = ()
    t.seen()
    for args in (['mark', '--passed', '--apply'], ['cleanup', '--pin', 'clear', '--apply'], ['deadman']):
        t.call(args[0], '--run', run, '--name', 'w6', *args[1:])
    t.call('status', '--run', run, '--name', 'Bad_Name')
    return t.end()


def rocky(lab, run=RUN):
    t = Tool(lab, 'nfs7-rocky.sh', T.ROCKY_FAKES)
    T.rocky_host(t.r)
    t.r.path('proc/1/mountinfo').write_text(T.MOUNTINFO_ROOT)
    (t.r.root / 'var/tmp').mkdir(parents=True, exist_ok=True)
    for args in (['dry-run'], ['prep-packages'], ['prep-net'], ['status'], ['pin-check'], ['lan-check'], ['lan-pin'],
                 ['nm-private'], ['lan-unpin'], ['boot-check'], ['prep-net', '--apply'], ['status'], ['pin-check', '--apply'],
                 ['rollback'], ['rollback', '--apply'], ['rollback', '--packages'], ['status']):
        t.call(args[0], '--run', run, *args[1:])
    return t.end()


def client(lab, run=RUN):
    t = Tool(lab, 'nfs7-client.sh', T.CLIENT_FAKES, base='/var/tmp')
    (t.r.fake / 'mountinfo-pin').write_text(T.fx.NOT_RECORDED['mountinfo pin'])
    (t.r.fake / 'nft-out').write_text(T.fx.NOT_RECORDED['nft out chain (C)'])
    (t.r.fake / 'table').touch()
    rundir = t.r.root / ('var/tmp/hfs-nfs7-%s' % run)
    (rundir / 'bin').mkdir(parents=True)
    rundir.chmod(0o700)
    (rundir / 'bin/nfs7-client.py').write_text((HERE / 'nfs7-client.py').read_text())
    sha = T.sha(rundir / 'bin/nfs7-client.py')
    for args in (['ns-up', '--py-sha', sha], ['mount', '--mnt', 'a'], ['mount', '--mnt', 'b', '--profile', 'p2'],
                 ['refusal-probe'], ['workload', '--mnt', 'a', '--', 'basic'], ['umount', '--mnt', 'a'], ['ns-down'],
                 ['status'], ['mount', '--mnt', 'c']):
        t.call(args[0], '--run', run, *args[1:])
    return t.end()


def net(lab, run=RUN):
    t = Tool(lab, 'nfs7-net.sh', {'vm': T.VM, 'ifconfig': T.IFCONFIG, 'sysrc': T.SYSRC})
    t.r.path('zroot/bhyve/rocky/rocky.conf').write_text(T.CONF)
    t.r.path('zroot/bhyve/rocky/vm-bhyve.log').write_text(T.VMLOG)
    T.f3_host(t.r)
    for args in (['dry-run', '--expect-slot', '5:1'], ['switch-apply'], ['status'], ['switch-apply', '--apply'], ['status'],
                 ['rollback', '--pin-clear', '--apply'], ['status']):
        t.call(args[0], '--run', run, *args[1:])
    return t.end()


def bad_names(lab):
    """Names that no tool takes: each says its usage and does nothing."""
    out = {}
    for tool, fakes, action in (('nfs7-jail.sh', T.SERVE_FAKES, ['status']), ('nfs7-serve.sh', T.SERVE_FAKES, ['status', '--name', 'w6']),
                                ('nfs7-rocky.sh', T.ROCKY_FAKES, ['status']), ('nfs7-client.sh', T.CLIENT_FAKES, ['status']),
                                ('nfs7-net.sh', {'vm': T.VM}, ['status'])):
        t = Tool(lab, tool, fakes)
        for name in ('', 'nfs7-20261218', 'nfs7-20261218-r1x', 'gate-20261218-r1', 'nfs8-20261218-r1', 'xnfs7-20261218-r1',
                     'nfs7-20261218-r1/..', 'fence-20261224-r1', 'NFS7-20261218-r1'):
            t.call(action[0], '--run', name, *action[1:])
        out[tool] = t.end()
    return out


# --- the lock ------------------------------------------------------------------------

OWED_SH = r'''
say() { printf '%s\n' "$*"; }
die() { printf 'REFUSED %s\n' "$*" >&2; exit 2; }
stamp() { echo 2026-12-24T12:00:00Z; }
REPO=$T/repo E=$T/own SELF='' FRUN=nfs7-20261224-r7 ACTION=W1 APPLY=1
. "$LAB0/fence-owed.sh"
echo '== lock_read'; lock_read
echo '== owing'; owing
for d in "$T"/n "$T"/g "$T"/gone "$T"/u "$T"/own; do echo "== journal_debt ${d##*/}"; journal_debt "$d"; echo "== debt_text ${d##*/}"; debt_text "$d"; done
echo '== fence_owed'; fence_owed; echo "rc=$?"
echo '== note_lock'; take_lock; note_lock; echo "rc=$?"; cat "$LOCK"
echo '== note_lock ended'; note_lock ended; echo "rc=$?"; cat "$LOCK"
'''
J = '2026-12-24T10:00:0%dZ %s\n'
LOCKS = {
    'no file': None,
    'no run yet': 'no run yet\n',
    'a killed window': 'pid 1, nfs7-20261224-r9 W6 since 2026-12-24T10:00:00Z, log %(t)s/n/W6.log\n',
    'a gate that prepared': 'pid 1, nfs7-20261224-r8 gate-prepare since 2026-12-24T10:00:00Z, log %(t)s/g/guestgate.log\n',
    'kept debts': 'pid 1, fence-20261224-r1 facts since 2026-12-24T10:00:00Z, owes nothing, log %(t)s/e/driver.log\n'
                  'owes a rollback: nfs7-20261224-r9, log %(t)s/n/journal\nowes a cleanup: nfs7-20261224-r8, log %(t)s/g/journal\n'
                  'owes a rollback: nfs7-20261224-r5, log %(t)s/gone/journal\nowes a rollback: ' + UNDO_RUN + ', log %(t)s/u/journal\n',
    'settled': 'pid 1, nfs7-20261224-r9 rollback since 2026-12-24T11:00:00Z, owes nothing, log %(t)s/settled/journal\n',
    'not a line': 'pid 1, canary since x\n',
}


def lock_world(t):
    """Folders that the lock lines name: a window that stopped Rocky, a gate that
    prepared, an undo-w3 run, one whose journal has a cut line, and this run's."""
    for d in ('repo/docs/lab/results', 'n', 'g/reviewed/tools/lab', 'u', 'own', 'e'):
        (t / d).mkdir(parents=True)
    (t / 'n/journal').write_text(''.join(J % (i, l) for i, l in enumerate(
        ('intent W1a', 'result W1a rc=0', 'intent rocky-stopped', 'result rocky-stopped rc=0', 'intent W3', 'result W3 rc=0', 'intent W4'))))
    (t / 'g/reviewed/tools/lab/guestgate.sh').write_text('# the gate\'s copy\n')
    (t / 'g/journal').write_text(''.join(J % (i, l) for i, l in enumerate(
        ('intent stage-f3', 'result stage-f3 rc=0', 'intent jail', 'result jail rc=0', 'intent vol g1-01', 'result vol g1-01 made',
         'intent attempt G1-01', 'result attempt G1-01 rc=0'))) + 'half a li')
    (t / 'u/journal').write_text(''.join(J % (i, l) for i, l in enumerate(('undo-w3-from nfs7-20261224-r2', 'intent undo-w3'))))
    (t / 'own/journal').write_text(''.join(J % (i, l) for i, l in enumerate(('intent W1', 'result W1 rc=0'))))
    (t / 'e/state').write_text('1 plan passed\n')
    (t / 'e/run').write_text('fence-20261224-r1\n')


def owed(lab):
    out = {}
    for name, text in LOCKS.items():
        t = Path(tempfile.mkdtemp(prefix='canary-kind-'))
        try:
            lock_world(t)
            if text is not None:
                (t / '.hfs-fence.lock').write_text(text % {'t': t})
            p = subprocess.run(['bash', '-c', OWED_SH], env=dict(os.environ, T=str(t), HOME=str(t), LAB0=str(lab)), text=True,
                               stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)
            out[name] = {'rc': p.returncode, 'out': fixed(p.stdout, t)}
        finally:
            shutil.rmtree(t, True)
    return out


# The window's and the gate's own way to the lock, as test_vc5_zc5_review.py takes it.
DRIVERS = {
    'window': 'source "$LAB0/nfs7-window.sh"; RUN=nfs7-20261224-r9 E=$T/n RESULT_NAME=W1 APPLY=1; window_lock; echo IN; window_end',
    'rollback': 'source "$LAB0/nfs7-window.sh"; RUN=nfs7-20261224-r9 E=$T/n RESULT_NAME=rollback APPLY=1; window_lock; echo IN; window_end',
    'gate': 'source "$LAB0/guestgate.sh"; RUN=nfs7-20261224-r8 E=$T/g ACTION=run APPLY=1; inside() { echo IN; }; locked inside',
    'gate cleanup': 'source "$LAB0/guestgate.sh"; RUN=nfs7-20261224-r8 E=$T/g ACTION=cleanup APPLY=1; inside() { echo IN; }; locked inside',
}


def drivers(lab):
    out = {}
    for before in ('no file', 'a killed window', 'a gate that prepared', 'settled'):
        for name, text in DRIVERS.items():
            t = Path(tempfile.mkdtemp(prefix='canary-kind-'))
            try:
                lock_world(t)
                if LOCKS[before] is not None:
                    (t / '.hfs-fence.lock').write_text(LOCKS[before] % {'t': t})
                env = dict(os.environ, T=str(t), HOME=str(t), LAB0=str(lab), GUESTGATE_LOCK=str(t / 'gate.lock'))
                p = subprocess.run(['bash', '-c', text, 'driver'], env=env, text=True, stdin=subprocess.DEVNULL,
                                   stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)
                lock = t / '.hfs-fence.lock'
                out['%s, then %s' % (before, name)] = {'rc': p.returncode, 'out': fixed(p.stdout, t, lab.parent.parent),
                                                       'lock': fixed(lock.read_text(), t) if lock.exists() else None}
            finally:
                shutil.rmtree(t, True)
    return out


PARTS = {'jail': jail, 'serve': serve, 'rocky': rocky, 'client': client, 'net': net, 'bad names': bad_names, 'owed': owed,
         'drivers': drivers}


def record(lab, parts=PARTS):
    return {name: parts[name](Path(lab)) for name in parts}


def pieces(rec, at=''):
    """{place: text} for every recorded piece: a step's exit status, its stdout,
    its stderr, its calls, each file. A place names the part, the step and its
    arguments, so a difference says where to look."""
    out = {}
    if isinstance(rec, dict) and 'args' in rec and 'rc' in rec:
        rec = {k: v for k, v in rec.items() if k != 'args'}
    if isinstance(rec, dict):
        for k, v in rec.items():
            out.update(pieces(v, '%s/%s' % (at, k) if at else k))
    elif isinstance(rec, list) and rec and isinstance(rec[0], dict):
        for i, v in enumerate(rec):
            out.update(pieces(v, '%s/%02d %s' % (at, i, ' '.join(v['args']))))
    else:
        out[at] = json.dumps(rec, sort_keys=True)
    return out


def digests(rec):
    """The recording as {place: SHA-256}. The file in testdata holds only these:
    what the tools print names the lab's addresses, which stay out of new files."""
    return {place: hashlib.sha256(text.encode()).hexdigest() for place, text in sorted(pieces(rec).items())}


def main():
    lab = sys.argv[sys.argv.index('--lab') + 1] if '--lab' in sys.argv else HERE
    rec = record(lab)
    json.dump(rec if '--text' in sys.argv else digests(rec), sys.stdout, indent=1, sort_keys=True)
    sys.stdout.write('\n')


if __name__ == '__main__':
    main()
