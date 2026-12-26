"""Tests of canary-steps.sh (task tk5, CN5): prepare, cleanup and kept of canary-window.sh.

No host. The rig is test_canary_window's: the driver runs as a command from the
copy that plan made, with a played `ssh` on PATH. What is real: the driver, the
functions of guestgate.sh, nfs7-window.sh and fence-owed.sh that it uses,
canary-dataset.sh on the ASSUMED model canary_zfsmodel.py, and every text that
canary-steps.sh sends itself (it runs in a directory that stands for the host).
What is played (HOSTS below): nfs7-jail.sh, nfs7-rocky.sh and nfs7-serve.sh, as
changes of files with the tools' own last lines, and the hosts' commands that
the state texts read (vm, jls, nmcli, ...). So nothing here shows that the
tools do on a host what the play does.

The play can end the driver with SIGKILL at a named changing call, before or
after its effect, let a call hang until the driver's time limit ends it, or
lose it. Covered: a kill at each changing call of prepare, each followed by a
cleanup that is killed twice at its first changing call; a kill at each changing
call of cleanup, twice in a row at the same call (before, then after its
effect); the cut call; the lock before the reads (C3); the journal before and
after each step; what cleanup refuses to remove; the kept canary and its end.

Nothing here assumes an order of a directory's list (btrfs). About 6 minutes:

    python3 -B -m unittest discover -s tools/lab -p test_canary_steps.py -v
"""
from pathlib import Path
import fcntl
import json
import os
import pty
import re
import shutil
import subprocess
import sys
import time
import unittest

import test_canary_window as base
from test_canary_window import FOLDER, HERE, RUN, sha

# The played hosts. A call that test_canary_window's ssh knows (the reads of
# check, the dataset tool on the model) goes to it (ssh-check). The others are
# named (KEY), noted in $T/steps with the lock's state and the journal's last
# line, and played. $T/kill holds at most one line "KEY NTH MODE": at the NTH
# call of KEY, MODE before|after ends the driver with SIGKILL before or after
# the call's effect, hang-before|hang-after waits for the driver's time limit,
# lost ends with ssh's own 255 and no effect, fail with 1 and no effect, cut
# gives the call half of its input and then ends with 255.
HOSTS = r'''#!/usr/bin/env python3
import fcntl, os, re, shutil, signal, subprocess, sys, time
T = os.environ['T']
a = sys.argv[1:]
while a and a[0].startswith('-'):
    a = a[2:] if a[0] == '-o' else a[1:]
host = 'rocky' if 'rocky' in a[0] else a[0]
if 'rocky' in host and 'PQ_SAID' not in os.environ:  # what OpenSSH 10 says of Rocky's sshd, at every call (the first trial on the pair)
    os.environ['PQ_SAID'] = '1'
    print('** WARNING: connection is not using a post-quantum key exchange algorithm.\n'
          '** This session may be vulnerable to "store now, decrypt later" attacks.\n'
          '** The server may need to be upgraded. See https://openssh.com/pq.html', file=sys.stderr, flush=True)
cmd = ' '.join(a[1:])
data = sys.stdin.buffer.read()
text = data.decode('utf-8', 'replace')
words = cmd.split(' -- ', 1)[1].split() if ' -- ' in cmd else []
root = '%s/%sroot' % (T, host)
tmp = root + '/var/tmp'
run = words[words.index('--run') + 1] if '--run' in words else ''
rundir, keep = '%s/hfs-nfs7-%s' % (tmp, run), '%s/hfs-nfs7-keep/%s' % (tmp, run)
head = text[:300]
own = re.match(r'# canary-window\.sh: (\S+)\n', text)

def state(name, add=None, drop=None):
    f = '%s/hoststate/%s/%s' % (T, host, name)
    lines = open(f).read().splitlines()
    if add and add not in lines:
        lines.append(add)
    lines = [l for l in lines if l != drop]
    open(f, 'w').write(''.join(l + '\n' for l in lines))
    return lines

def note(d, name, line):
    os.makedirs(d, exist_ok=True)
    with open(d + '/' + name, 'a') as f:
        f.write('2026-12-25T10:00:00Z %s\n' % line)

def staged():
    """The staging command itself, as the host's shell would run it, below the played root."""
    line = re.search(r"/bin/sh -c '(.*)'$", cmd).group(1) if host == 'f3' else cmd
    sys.exit(subprocess.run(['sh', '-c', line.replace('/var/tmp/', tmp + '/')], input=data).returncode)

def jail():
    if words[0] == 'dry-run':
        return print('DRY RUN: nothing is changed (add --apply)\n+ jail -c name=hfsnfs7\nRESULT DRY RUN dry-run: nothing was done')
    if words[0] == 'apply':
        note(keep, 'jail.journal', 'intent jail-apply')
        os.makedirs(rundir + '/var/tmp', exist_ok=True)
        if not os.path.islink(rundir + '/var/tmp/hfs-nfs7-' + run):
            os.symlink('/', rundir + '/var/tmp/hfs-nfs7-' + run)
        state('jls', add='hfsnfs7')
        note(keep, 'jail.journal', 'result jail-apply rc=0')
        return print('PASS apply')
    if '--pin-clear' not in words:
        sys.exit(print('REFUSED rollback: pin not checked') or 3)
    os.makedirs(keep, exist_ok=True)
    if not os.path.exists(keep + '/jail.journal'):
        return print('no jail was made by this run')
    state('jls', drop='hfsnfs7')
    if os.path.islink(rundir + '/var/tmp/hfs-nfs7-' + run):
        os.unlink(rundir + '/var/tmp/hfs-nfs7-' + run)
    for d in ('/var/tmp', '/var'):
        if os.path.isdir(rundir + d):
            os.rmdir(rundir + d)
    note(keep, 'jail.journal', 'result jail-rollback rc=0')
    print('PASS rollback')

def net():
    if '--apply' not in words:
        return print('DRY RUN: nothing is changed (add --apply)\n+ nft -f\nRESULT DRY RUN %s: nothing was done' % words[0])
    os.makedirs(keep, exist_ok=True)
    if words[0] == 'prep-net':
        note(keep, 'rocky.journal', 'result prep-net-conn rc=0')
        open(keep + '/hfsnfs7.nft', 'w').write('table inet hfsnfs7 {}\n')  # as nfs7-rocky.sh prep_net_table
        state('nmcli', add='hfs-nfs7:1-2-3:802-3-ethernet:/etc/NetworkManager/system-connections/hfs-nfs7.nmconnection')
        state('nft', add='table inet hfs_nfs7')
        return print('PASS prep-net (played)')
    state('nmcli', drop='hfs-nfs7:1-2-3:802-3-ethernet:/etc/NetworkManager/system-connections/hfs-nfs7.nmconnection')
    state('nft', drop='table inet hfs_nfs7')
    print('PASS rollback')

def serve():
    name = words[words.index('--name') + 1]
    vol = rundir + '/' + name
    if words[0] == 'logs':
        return print('LOGS END')
    note(rundir, 'serve.journal', '%s intent %s' % (name, words[0]))
    if words[0] == 'volume-init':
        if not os.access(rundir + '/bin/homelabfs', os.X_OK) or 'hfsnfs7' not in state('jls') or os.path.exists(vol):
            sys.exit(print('FAIL volume-init: no binary, no jail, or the volume exists') or 1)
        os.mkdir(vol)
        open(rundir + '/bin.sha256', 'w').write(words[words.index('--bin-sha') + 1] + '\n')
        print('PASS volume-init ' + vol)
    elif words[0] == 'mark':
        open(vol + ('/PASSED' if '--passed' in words else '/FAILED'), 'w').close()
    elif words[0] == 'cleanup':
        if os.path.isdir(vol):
            if not os.path.exists(vol + '/PASSED') or os.path.exists(vol + '/FAILED'):
                sys.exit(print('REFUSED %s is not a passed volume; kept for inspection' % vol) or 2)
            shutil.rmtree(vol)
    elif words[0] == 'stop':
        print('no live lifetime')

def own_text():
    env = {'PATH': '%s/hostbin:/usr/bin:/bin' % T, 'T': T, 'PLAYED_HOST': host, 'LC_ALL': 'C'}
    p = subprocess.run(['sh', '-s'], input=text.replace('\nROOT=\n', '\nROOT=%s\n' % root, 1), text=True, env=env)
    sys.exit(p.returncode)

def check_s():
    p = subprocess.run([T + '/bin/ssh-check', *sys.argv[1:]], input=data)
    if p.returncode:
        sys.exit(p.returncode)

if own:
    key, play = ('remove-' + host if own.group(1) == 'remove' else 'text-' + own.group(1)), own_text
elif host == 'f3' and '# canary-dataset.sh' in head and '--apply' in words:
    key, play = 'ds-' + words[0], check_s
elif host == 'f3' and words and '# nfs7-jail.sh' in head:
    key, play = 'jail-' + words[0], jail
elif host == 'f3' and words and '# nfs7-serve.sh' in head:
    key, play = {'cleanup': 'vol-cleanup'}.get(words[0], words[0]), serve
elif host == 'rocky' and words and words[0] in ('prep-net', 'rollback'):
    key, play = {'rollback': 'net-rollback'}.get(words[0], words[0]) + ('' if '--apply' in words else '-dry'), net
elif 'umask 077;' in cmd and 'cat >' in cmd:
    key, play = 'stage-' + re.search(r'cat >\S*/([^/\' ]+)\.part ', cmd).group(1), staged
else:
    sys.exit(subprocess.run([T + '/bin/ssh-check', *sys.argv[1:]], input=data).returncode)

lock = os.environ['HOME'] + '/.hfs-fence.lock'
try:
    with open(lock) as f:
        fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
    held = 'free'
except OSError:
    held = 'held'
try:
    last = open(os.environ['PLAYED_JOURNAL']).read().splitlines()[-1].split(' ', 1)[1]
except (OSError, IndexError):
    last = '-'
with open(T + '/steps', 'a') as f:
    f.write('%s\t%s\t%s\n' % (key, held, last))
nth = [l.split('\t')[0] for l in open(T + '/steps').read().splitlines()].count(key)
try:
    k, n, mode = open(T + '/kill').read().split()
except (OSError, ValueError):
    k = None
if k != key or int(n) != nth:
    sys.exit(play())

def end_driver():
    os.unlink(T + '/kill')
    os.kill(int(re.match(r'pid (\d+),', open(lock).read()).group(1)), signal.SIGKILL)

if mode == 'cut':  # the line is lost while the call's input is sent: the host sees its end
    os.unlink(T + '/kill')
    data = data[:len(data) // 2]
    if os.fork() == 0:
        play()
        os._exit(0)
    os.wait()
    sys.exit(255)
if mode in ('lost', 'fail'):
    os.unlink(T + '/kill')
    sys.exit(255 if mode == 'lost' else print('FAIL played') or 1)
if mode == 'before':
    end_driver()
    sys.exit(1)
if mode == 'hang-before':
    os.unlink(T + '/kill')
    time.sleep(600)
sys.stdout.flush()
if os.fork() == 0:  # the effect, with its own exit status, in a child
    play()
    os._exit(0)
os.wait()
if mode == 'after':
    end_driver()
    sys.exit(1)
os.unlink(T + '/kill')
time.sleep(600)
'''

# The hosts' commands that the state texts of canary-steps.sh read: each prints
# the file of its name; zfs prints the model's datasets.
HOSTCMD = r'''#!/usr/bin/env python3
import json, os, re, sys
T, host, name = os.environ['T'], os.environ['PLAYED_HOST'], os.path.basename(sys.argv[0])
if name == 'zfs':
    for ds, d in sorted(json.load(open(T + '/fake/zfs.json'))['ds'].items()):
        print('%s\t%s' % (ds, d['guid']))
else:
    text = open('%s/hoststate/%s/%s' % (T, host, name)).read()
    if name == 'systemctl':  # each read is a login of its own: its session has a new number
        text = text.replace('session-102.scope', 'session-%d.scope' % (os.getpid() % 100000 + 103))
    if host == 'rocky' and name in ('nmcli', 'nft'):
        # What a boot makes anew (the real pair and the lab's Rocky): the UUIDs of lo and of wg0, which NetworkManager only
        # finds there, and the order in which it and nft list things.
        if text.startswith('FAILED'):
            sys.exit(10)
        boot = T + '/rockyroot/proc/sys/kernel/random/boot_id'
        n = int(open(boot).read().split('-')[1]) if os.path.exists(boot) else 0
        rows = [r.replace('UUID1', '%08d-1111-4111-8111-111111111111' % n).replace('UUID2', '%08d-2222-4222-8222-222222222222' % n) for r in text.splitlines()]
        if name == 'nmcli':
            fields = sys.argv[sys.argv.index('-f') + 1].split(',')
            rows = [':'.join(dict(zip(('NAME', 'UUID', 'TYPE', 'FILENAME'), re.split(r'(?<!\\):', r)))[k] for k in fields) for r in rows]
        text = ''.join(r + '\n' for r in (rows[::-1] if n % 2 else rows))
    sys.stdout.write(text)
'''
STATE = {'f3': {'vm': 'NAME STATE\nrocky Running (38514)\n', 'sockstat': 'USER COMMAND PID FD PROTO LOCAL FOREIGN\nroot sshd 1 3 tcp4 *:22 *:*\n',
                'ifconfig': 're0 lo0 vm-public\n', 'pfctl': 'block drop all\n', 'jls': '', 'ps': ''},
         'rocky': {'nmcli': 'lan:9-9-9:802-3-ethernet:/etc/NetworkManager/system-connections/lan.nmconnection\nlo:UUID1:loopback:/run/NetworkManager/system-connections/lo.nmconnection\nwg0:UUID2:wireguard:/run/NetworkManager/system-connections/wg0.nmconnection\ncni\\:0:UUID2:bridge:\n', 'nft': 'table inet firewalld\ntable ip nat\n', 'systemctl': 'sshd.service enabled enabled\nsession-102.scope transient -\n', 'ps': ''}}  # the session: as the real Rocky listed the reader
PREPARE = ('ds-create', 'stage-homelabfs', 'stage-nfs7-serve.sh', 'jail-apply', 'prep-net', 'stage-nfs7-client.py', 'volume-init')
# The changing calls of a cleanup after a whole prepare, in their order: (KEY, NTH).
CLEANUP = (('mark', 1), ('vol-cleanup', 1), ('net-rollback', 1), ('remove-rocky', 1), ('jail-rollback', 1), ('remove-f3', 1),
           ('ds-destroy', 1), ('ds-destroy', 2), ('remove-f3', 2))
CHANGING = set(PREPARE) | {k for k, _ in CLEANUP} | {'stop'}
SAVED = ('ev', 'f3root', 'rockyroot', 'fake', 'hoststate', 'home')


def setUpModule():
    base.setUpModule()


class Steps(base.Rig):
    def setUp(self):
        super().setUp()
        (self.t / 'bin/ssh').rename(self.t / 'bin/ssh-check')
        (self.t / 'bin/ssh').write_text(HOSTS)
        (self.t / 'bin/ssh').chmod(0o755)
        (self.t / 'hostbin').mkdir()
        for host, files in STATE.items():
            (self.t / 'hoststate' / host).mkdir(parents=True)
            (self.t / (host + 'root') / 'var/tmp/hfs-nfs7-keep').mkdir(parents=True, exist_ok=True)
            for name, text in files.items():
                (self.t / 'hoststate' / host / name).write_text(text)
                (self.t / 'hostbin' / name).write_text(HOSTCMD)
                (self.t / 'hostbin' / name).chmod(0o755)
        (self.t / 'hostbin/zfs').write_text(HOSTCMD)
        (self.t / 'hostbin/zfs').chmod(0o755)
        self.env.update(CANARY_SNAP_S='0', CANARY_USED_S='0', PLAYED_JOURNAL=str(self.e / 'journal'))
        self.plan()
        self.save('planned')

    # --- the rig -------------------------------------------------------------------

    def save(self, name):
        for d in SAVED:
            shutil.copytree(self.t / d, self.t / 'saved' / name / d, symlinks=True)

    def back(self, name):
        for d in SAVED:
            shutil.rmtree(self.t / d)
            shutil.copytree(self.t / 'saved' / name / d, self.t / d, symlinks=True)

    def act(self, action, *args, kill=None, **env):
        """One run of the driver. KILL is "KEY NTH MODE" for the played hosts."""
        (self.t / 'steps').write_text('')
        (self.t / 'kill').unlink(missing_ok=True)
        if kill:
            (self.t / 'kill').write_text(kill)
        p = self.do(action, *args, **env)
        self.assertFalse((self.t / 'kill').exists(), 'the call %s was not made\n%s%s' % (kill, p.stdout, p.stderr))
        self.lock_free()
        p.steps = [l.split('\t') for l in (self.t / 'steps').read_text().splitlines()]
        p.changing = [s[0] for s in p.steps if s[0] in CHANGING]
        p.last = (p.stdout.splitlines() or [''])[-1]
        return p

    def lock_free(self):
        """A killed driver's last call holds the lock until it ends."""
        for _ in range(200):
            with open(self.lock) as f:
                try:
                    fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    return
                except OSError:
                    time.sleep(0.05)
        self.fail('the lock stays held')

    def prepared(self):
        p = self.act('prepare', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS prepare'), p.stdout + p.stderr)
        return p

    def cleaned(self, **kw):
        p = self.act('cleanup', '--apply', **kw)
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)
        self.clean()
        return p

    def journal(self):
        f = self.e / 'journal'
        return [l.split(' ', 1)[1] for l in f.read_text().splitlines()] if f.exists() else []

    def hosts_now(self):
        ds = sorted(json.loads((self.t / 'fake/zfs.json').read_text())['ds'])
        files = {h: sorted(str(f.relative_to(self.t / (h + 'root'))) for f in (self.t / (h + 'root') / 'var/tmp').rglob('*')) for h in STATE}
        state = {h: {n: (self.t / 'hoststate' / h / n).read_text() for n in STATE[h]} for h in STATE}
        return ds, files, state

    def clean(self):
        """Both hosts are as before prepare, and the run owes nothing."""
        self.assertEqual(self.hosts_now(), (['zroot'], {'f3': ['var/tmp/hfs-nfs7-keep'], 'rocky': ['var/tmp/hfs-nfs7-keep']}, STATE))
        self.assertEqual(self.journal()[-1], 'undone')
        self.assertRegex(self.lock.read_text().splitlines()[0], r'^pid \d+, %s cleanup since \S+, owes nothing, log ' % RUN)
        self.assertEqual(self.lock.read_text().count('\n'), 1)

    def owes(self):
        self.assertNotIn('owes nothing', self.lock.read_text())
        self.assertRegex(self.lock.read_text(), r'(?m)^pid \d+, %s ' % RUN)


class Prepare(Steps):
    def test_prepare_then_cleanup(self):
        before = self.hosts_now()
        p = self.prepared()
        self.assertEqual(tuple(p.changing), PREPARE)
        self.assertIn('no daemon runs and nothing is mounted', p.last)
        self.assertIn('not a lab run', p.last)  # the wait for the snapshot job was shortened
        ds, files, state = self.hosts_now()
        self.assertEqual(ds, ['zroot', 'zroot/hfs-canary', 'zroot/hfs-canary/' + RUN])
        self.assertIn('var/tmp/hfs-nfs7-%s/canary' % RUN, files['f3'])
        self.assertIn('var/tmp/hfs-nfs7-%s/bin/nfs7-client.py' % RUN, files['rocky'])
        self.assertNotIn('start', [s[0] for s in p.steps])
        self.assertEqual([l.split(' ')[0] + ' ' + l.split(' ', 1)[1].split(' rc=')[0] for l in self.journal() if l.split()[0] in ('intent', 'result')],
                         [w + ' ' + s for s in ('dataset', 'stage-f3', 'jail', 'net', 'stage-rocky', 'vol canary') for w in ('intent', 'result')])
        self.assertTrue(all(l.endswith('rc=0') for l in self.journal() if l.startswith('result ')))
        self.owes()
        p = self.cleaned()
        self.assertEqual(tuple((k, p.changing[:i + 1].count(k)) for i, k in enumerate(p.changing)), CLEANUP)
        self.assertEqual(self.hosts_now(), before)
        home = self.e / 'home'
        self.assertIn(' made parent ', (home / 'f3/hfs-nfs7-keep' / RUN / 'dataset.journal').read_text())
        self.assertTrue((home / 'rocky/hfs-nfs7-keep' / RUN / 'rocky.journal').exists())
        self.assertEqual((home / 'rocky/hfs-nfs7-keep' / RUN / 'hfsnfs7.nft').read_text(), 'table inet hfsnfs7 {}\n')
        self.assertEqual((home / 'f3/daemon.log').read_text(), 'LOGS END\n')
        for args in (('--apply',), ()):  # again, after its end: a closed run stays closed, and no call is made (D1)
            p = self.act('cleanup', *args)
            self.assertEqual((p.returncode, p.steps), (2, []), p.stdout + p.stderr)
            self.assertIn("this run is closed: its journal ends with 'undone'", p.stderr)
            self.clean()

    def test_the_lock_first_then_every_point_again(self):
        """C3: an earlier check counts for nothing. prepare holds the lock from before its first read to its end."""
        self.passes()
        self.change('f3', base.SWAP_NONE, '/dev/ada0p3       2097152     4096  2093056     0%')  # since that check
        p = self.act('prepare', '--apply')
        self.assertEqual((p.returncode, p.last), (1, 'RESULT STOP prepare: a point is not true (above); nothing was changed'), p.stdout + p.stderr)
        self.assertIn('B10 NOT TRUE', p.stdout)
        self.assertEqual((p.changing, self.journal()), ([], []))
        self.assertIn('owes nothing', self.lock.read_text())
        self.good('f3')
        (self.t / 'calls').unlink()
        with open(self.lock) as f:  # another driver lives
            fcntl.flock(f, fcntl.LOCK_EX)
            p = self.do('prepare', '--apply')
            self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
            self.assertIn('another driver holds', p.stderr)
            self.assertEqual(self.calls(), [])
        self.lock.unlink()  # no record of a driver: a run elsewhere would not be seen
        p = self.do('prepare', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('is missing', p.stderr)
        self.assertFalse(self.lock.exists())
        self.lock.write_text('no run yet\n')
        (self.t / 'calls').unlink(missing_ok=True)
        p = self.prepared()
        self.assertEqual({s[1] for s in p.steps}, {'held'})  # every call the play saw
        self.assertEqual(len([c for c in self.calls() if c[0] == 'f3']), 1)  # read once, under the lock

    def test_the_journal_before_and_after_each_step(self):
        p = self.prepared()
        want = {'ds-create': 'dataset', 'stage-homelabfs': 'stage-f3', 'stage-nfs7-serve.sh': 'stage-f3', 'jail-apply': 'jail', 'prep-net': 'net',
                'stage-nfs7-client.py': 'stage-rocky', 'volume-init': 'vol canary'}
        for key, _, last in p.steps:
            if key in want:
                self.assertEqual(last, 'intent ' + want[key], key)  # on the disk when the call arrives
        p = self.cleaned()
        for key, _, last in p.steps:
            if key in CHANGING:
                self.assertRegex(last, r'^intent undo-', key)
        # A journal that takes no line: the step is not begun.
        self.back('planned')
        self.e.chmod(0o500)
        self.addCleanup(self.e.chmod, 0o700)
        if os.access(self.e / 'x', os.W_OK) or os.geteuid() == 0:
            self.skipTest('root writes everywhere')
        p = self.act('prepare', '--apply')
        self.assertNotEqual(p.returncode, 0)
        self.assertEqual(p.changing, [])

    def test_without_apply_only_reads(self):
        p = self.act('prepare')
        self.assertEqual((p.returncode, p.last), (3, 'RESULT DRY RUN prepare: nothing was changed'), p.stdout + p.stderr)
        self.assertEqual((p.changing, self.journal(), self.lock.read_text()), ([], [], 'no run yet\n'))
        self.prepared()
        now = self.hosts_now()
        p = self.act('cleanup')
        self.assertEqual((p.returncode, p.last), (3, 'RESULT DRY RUN cleanup: nothing was changed'), p.stdout + p.stderr)
        self.assertIn('would undo, of what the journal names: dataset,jail,net,stage-f3,stage-rocky,vol canary', p.stdout)
        self.assertEqual((p.changing, self.hosts_now()), ([], now))
        p = self.act('prepare', '--apply')  # once only
        self.assertEqual(p.returncode, 2)
        self.assertRegex(p.stderr, r'prepare runs once\. Go on with: bash \S+/reviewed/tools/lab/canary-window.sh cleanup --run %s' % RUN)
        self.assertEqual(p.steps, [])
        self.cleaned()

    def test_a_step_that_fails_stops_and_names_cleanup(self):
        p = self.act('prepare', '--apply', kill='volume-init 1 fail')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertRegex(p.last, r'^RESULT STOP prepare: nothing more was started\. The one command: bash \S+canary-window.sh cleanup --run %s --evidence \S+ --apply$' % RUN)
        self.assertEqual(self.journal()[-1], 'result vol canary rc=1')
        self.assertEqual(p.changing[-1], 'volume-init')
        self.cleaned()

    def test_a_dataset_with_a_snapshot_after_the_wait(self):
        """The running zrepl may not know the line that excludes the dataset: verify after one interval."""
        zfs = self.t / 'fake/zfs.json'

        def snap():  # as soon as the volume is made
            for _ in range(600):
                if (self.t / ('f3root/var/tmp/hfs-nfs7-%s/canary' % RUN)).is_dir():
                    s = json.loads(zfs.read_text())
                    s['snaps'].append('zroot/hfs-canary/%s@zrepl_1' % RUN)
                    zfs.write_text(json.dumps(s))
                    return
                time.sleep(0.05)
        import threading
        t = threading.Thread(target=snap)
        t.start()
        p = self.do('prepare', '--apply', CANARY_SNAP_S='3')
        t.join()
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('canary-dataset.sh verify:', p.stdout)
        self.assertNotIn('settled', ' '.join(self.journal()))


class Reads(Steps):
    """D5: one command for each read-only run before the first prepare; its answers stay in a folder of the run."""

    def reads(self, action, rc, last):
        now = self.hosts_now()
        p = self.act(action)
        self.assertEqual(p.returncode, rc, p.stdout + p.stderr)
        self.assertRegex(p.last, last)
        self.assertEqual((p.changing, self.hosts_now(), self.journal(), self.lock.read_text()), ([], now, [], 'no run yet\n'))
        return p, sorted(self.e.glob(action + '-*'))

    def test_the_read_only_runs_change_nothing(self):
        p, d = self.reads('state', 0, r'^RESULT FIRST state: both hosts read into \S+; run it again later to compare$')
        self.assertEqual(len(d), 1)
        self.assertIn('== jails\n', (d[0] / 'f3.txt').read_text())
        time.sleep(1.1)  # a folder's name has the second
        p, d = self.reads('state', 0, r'^RESULT SAME state: both hosts as in \S+')
        self.assertEqual(len(d), 2)
        (self.t / 'hoststate/f3/jls').write_text('other\n')
        time.sleep(1.1)
        p, d = self.reads('state', 1, r'^RESULT DIFFERS state: not as in \S+')
        self.assertIn('f3: > other', p.stdout)
        p, d = self.reads('texts', 0, r'^RESULT READ texts: seven answers, each with its last line, in \S+$')
        got = {f.name.split('-', 1)[1]: f.read_text() for f in d[0].glob('*.txt')}
        self.assertEqual(sorted(got), ['calls-f3.txt', 'calls-rocky.txt', 'fetch-f3.txt', 'fetch-rocky.txt', 'sums-f3.txt', 'sums-rocky.txt', 'volume.txt'])
        self.assertEqual(got['volume.txt'], 'VOLUME absent\n== end\n')
        self.assertEqual(got['calls-f3.txt'], '== calls\n== end\n')
        self.assertIn('hfs-nfs7-%s/bin/homelabfs absent\n' % RUN, got['sums-f3.txt'])
        self.assertIn('== absent hfs-nfs7-keep/%s/dataset.journal\n' % RUN, got['fetch-f3.txt'])
        p, d = self.reads('dry-dataset', 0, r'^RESULT PASS dry-dataset: canary-dataset.sh create would run; nothing was changed')
        p, d = self.reads('dry-net', 0, r'^RESULT PASS dry-net: nfs7-jail.sh apply and nfs7-rocky.sh prep-net would run; nothing was changed')
        self.assertEqual(sorted(s[0] for s in p.steps), ['jail-dry-run', 'prep-net-dry'])
        p, _ = self.reads('cleanup', 3, r'^RESULT DRY RUN cleanup: nothing was changed$')  # seen on the real hosts: sed said "can't read"
        self.assertIn('no journal yet: nothing to undo\n', p.stdout)
        self.assertNotIn('journal', p.stderr)
        self.assertNotIn('would undo', p.stdout)
        for action in ('state', 'texts', 'dry-dataset', 'dry-net'):
            p = self.act(action, '--apply')
            self.assertEqual((p.returncode, p.steps), (2, []))
            self.assertIn('only reads: it takes no --apply', p.stderr)

    def test_a_read_only_run_that_does_not_pass(self):
        (self.t / 'hoststate/f3/ps').write_text('FAILED ps\n')
        self.reads('texts', 1, r'^RESULT STOP texts: a text did not come to its last line')
        self.zfs(dict(json.loads((self.t / 'fake/zfs.json').read_text()), pools={'zroot': {'size': 100 * base.GIB, 'free': base.GIB, 'health': 'ONLINE'}}))
        self.reads('dry-dataset', 1, r'^RESULT STOP dry-dataset')
        (self.t / 'kill').write_text('')
        p = self.act('dry-net', kill='prep-net-dry 1 fail')
        self.assertEqual(p.returncode, 1)
        self.assertRegex(p.last, r'^RESULT STOP dry-net')


class Kills(Steps):
    def test_a_kill_at_each_step_of_prepare(self):
        """Then cleanup, killed twice at its first changing call (before its effect, then after), then to its end."""
        for key in PREPARE:
            for mode in ('before', 'after'):
                with self.subTest(key=key, mode=mode):
                    self.back('planned')
                    p = self.act('prepare', '--apply', kill='%s 1 %s' % (key, mode))
                    self.assertEqual(p.returncode, -9, p.stdout + p.stderr)
                    self.assertRegex(self.journal()[-1], '^intent ')
                    self.owes()
                    p = self.act('prepare', '--apply')  # never a second time
                    self.assertEqual((p.returncode, p.steps), (2, []), p.stdout + p.stderr)
                    first = self.act('cleanup').stdout  # a dry run names what it would undo
                    self.assertIn('would undo', first)
                    for again in ('before', 'after'):
                        p = self.act('cleanup', '--apply', kill='remove-rocky 1 %s' % again)
                        self.assertEqual(p.returncode, -9, p.stdout + p.stderr)
                        self.owes()
                    self.cleaned()

    def test_a_kill_at_each_step_of_cleanup_twice_in_a_row(self):
        self.prepared()
        self.save('prepared')
        for key, nth in CLEANUP:
            with self.subTest(key=key, nth=nth):
                self.back('prepared')
                p = self.act('cleanup', '--apply', kill='%s %d before' % (key, nth))
                self.assertEqual(p.returncode, -9, p.stdout + p.stderr)
                self.owes()
                # The second time the same thing is the first of its kind that is left.
                left = self.act('cleanup').stdout
                self.assertIn('RESULT DRY RUN cleanup', left)
                p = self.act('cleanup', '--apply', kill='%s %d after' % (key, self.nth_now(key, nth)))
                self.assertEqual(p.returncode, -9, p.stdout + p.stderr)
                self.owes()
                self.cleaned()

    def nth_now(self, key, nth):
        """In a cleanup that starts again every call is made again: the same number."""
        return nth

    def test_a_call_that_was_cut_off_is_not_known(self):
        for mode in ('hang-before', 'hang-after', 'lost'):
            with self.subTest(mode):
                self.back('planned')
                p = self.act('prepare', '--apply', kill='jail-apply 1 ' + mode, CANARY_CALL_S='15')
                self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
                self.assertRegex(p.last, r'^RESULT NOT KNOWN prepare at jail: nothing more was started\. The one command: bash \S+canary-window.sh cleanup --run %s --evidence \S+ --apply$' % RUN)
                self.assertRegex(self.journal()[-1], r'^not-known jail rc=(124|255) limit=15$')
                self.assertNotIn('result jail', ' '.join(self.journal()))
                self.assertEqual(p.changing.count('jail-apply'), 1)  # not tried again
                self.assertEqual(p.changing[-1], 'jail-apply')  # and nothing after it
                self.owes()
                # While the call may still run on the host, cleanup changes nothing.
                ps = self.t / 'hoststate/f3/ps'
                ps.write_text('  812 /bin/sh -s -- apply --run %s --apply\n' % RUN)
                p = self.act('cleanup', '--apply')
                self.assertEqual((p.returncode, p.changing), (1, []), p.stdout + p.stderr)
                self.assertIn('a call of this run still runs on f3:   812 /bin/sh -s -- apply', p.stdout)
                for line in ("  813 /bin/sh -c umask 077; mkdir -p /var/tmp/hfs-nfs7-%s/bin && cat >/var/tmp/hfs-nfs7-%s/bin/homelabfs.part" % (RUN, RUN),
                             '  814 /bin/sh -s -- text remove --run %s' % RUN):  # D3: a staging and a removal are seen too
                    ps.write_text(line + '\n')
                    p = self.act('cleanup', '--apply')
                    self.assertEqual((p.returncode, p.changing), (1, []), p.stdout + p.stderr)
                ps.write_text('  815 /bin/sh -s -- verify --run canary-20261225-r11\n  816 cat /var/tmp/hfs-nfs7-canary-20261225-r11/x\n')  # another run's
                self.assertEqual(self.act('cleanup').returncode, 3)
                ps.write_text('FAILED ps\n')  # not read: not known
                p = self.act('cleanup', '--apply')
                self.assertEqual((p.returncode, p.changing), (1, []), p.stdout + p.stderr)
                ps.write_text('')
                self.cleaned()

    def test_a_staging_that_was_cut_leaves_a_part_that_cleanup_takes(self):
        """D2: cat on the host sees the end of its input and ends with 0. The part never has the file's name."""
        r = 'var/tmp/hfs-nfs7-%s/bin/' % RUN
        for key, host, name in (('stage-homelabfs', 'f3', 'homelabfs'), ('stage-nfs7-serve.sh', 'f3', 'nfs7-serve.sh'), ('stage-nfs7-client.py', 'rocky', 'nfs7-client.py')):
            with self.subTest(key):
                self.back('planned')
                p = self.act('prepare', '--apply', kill=key + ' 1 cut')
                self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
                part = self.t / (host + 'root') / (r + name + '.part')
                self.assertTrue(part.exists())
                self.assertFalse((self.t / (host + 'root') / (r + name)).exists())
                h = sha(part)
                self.cleaned()
                self.assertIn('part %s hfs-nfs7-%s/bin/%s.part %s' % (host, RUN, name, h), self.journal())  # its hash is written before it goes

    def test_a_cut_call_of_cleanup(self):
        self.prepared()
        p = self.act('cleanup', '--apply', kill='ds-destroy 1 hang-after', CANARY_CALL_S='15')
        self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
        self.assertRegex(p.last, r'^RESULT NOT KNOWN cleanup at undo-dataset: nothing more was started\. The one command, once that call has ended: ')
        self.assertEqual(p.changing[-1], 'ds-destroy')
        self.owes()
        self.cleaned()


class Cleanup(Steps):
    def stops(self, why, rc=1):
        now = self.hosts_now()
        p = self.act('cleanup', '--apply')
        self.assertEqual(p.returncode, rc, p.stdout + p.stderr)
        self.assertRegex(p.stdout, why)
        self.assertNotIn('undone', self.journal())
        self.owes()
        return p, now

    def test_a_mount_on_rocky_decides_first(self):
        self.prepared()
        for text, rc in (('RESULT PINNED\n', 3), ('RESULT NOT PINNED\nmore\n', 0), ('', 0)):
            with self.subTest(text):
                self.answer('rocky-pins', text, rc)
                p, now = self.stops('RESULT PINNED cleanup: a mount from the server is left on Rocky, or could not be ruled out', rc=3)
                self.assertEqual((p.changing, self.hosts_now()), ([], now))
        self.good('rocky-pins')
        self.cleaned()

    def test_only_what_the_journal_names(self):
        self.prepared()
        j = self.e / 'journal'
        text = j.read_text()
        for line, why in (('intent smoke', r'the journal names steps that this cleanup cannot undo \(smoke\)'), ('intent rocky-stopped', 'this run stopped Rocky')):
            with self.subTest(line):
                j.write_text(text + '2026-12-25T11:00:00Z %s\n' % line)
                p, now = self.stops('RESULT STOP cleanup: ' + why)
                self.assertEqual((p.changing, self.hosts_now()), ([], now))
        self.assertNotRegex(p.stdout, r'vms\.sh|vm start')
        j.write_text(text)
        # Without the journal's line the jail is not this cleanup's to take: it stops at what is left, and forces nothing.
        j.write_text(''.join(l for l in text.splitlines(True) if ' jail' not in l))
        p, _ = self.stops('RESULT STOP cleanup')
        self.assertNotIn('jail-rollback', p.changing)
        self.assertIn('hfsnfs7\n', (self.t / 'hoststate/f3/jls').read_text())
        j.write_text(text)
        self.cleaned()

    def test_a_file_that_is_not_the_run_s_stays(self):
        self.prepared()
        self.save('prepared')
        r = 'var/tmp/hfs-nfs7-' + RUN
        for host, path, text, why in (('rocky', r + '/bin/note', 'x', 'holds note, which the list of this run does not name'),
                                      ('rocky', r + '/bin/nfs7-client.py', 'other', 'is not the file whose SHA-256 this run holds'),
                                      ('f3', r + '/core', 'x', 'holds core, which the list of this run does not name'),
                                      ('f3', r + '/bin/homelabfs', 'other', 'is not the file whose SHA-256 this run holds'),
                                      ('f3', 'var/tmp/hfs-nfs7-keep/%s/else' % RUN, 'x', 'holds else, which the list')):
            with self.subTest(path):
                self.back('prepared')
                f = self.t / (host + 'root') / path
                f.write_text(text)
                p, _ = self.stops('RESULT STOP cleanup: something is left')
                self.assertIn(why, ''.join(x.read_text() for x in (self.e / 'cleanup').glob('*remove*')) + ''.join(x.read_text() for x in (self.e / 'cleanup').glob('*files*')) + ''.join(x.read_text() for x in (self.e / 'cleanup').glob('*keep*')))
                self.assertEqual(f.read_text(), text)
                if 'keep' not in path:  # the keep directory is not in the dataset: it is looked at last
                    self.assertIn('zroot/hfs-canary/' + RUN, self.hosts_now()[0])  # the dataset is not destroyed over it
                if text == 'x':
                    f.unlink()
                    self.cleaned()

    def test_the_hosts_are_compared_with_before(self):
        self.prepared()
        jls = self.t / 'hoststate/f3/jls'
        jls.write_text(jls.read_text() + 'other\n')
        p, _ = self.stops(r'RESULT STOP cleanup: the hosts are not as before prepare')
        self.assertIn('f3: > other', p.stdout)
        self.assertEqual(self.journal()[-1], 'differs')
        jls.write_text('')
        self.cleaned()

    def test_what_comes_and_goes_is_no_difference_but_a_unit_of_ours_is(self):
        """D4. Seen on the real Rocky: the ssh session of each read is in list-unit-files. Every transient unit is left out, but one with a name of ours."""
        self.prepared()
        before, units, socks = (self.e / 'before/rocky.txt').read_text(), self.t / 'hoststate/rocky/systemctl', self.t / 'hoststate/f3/sockstat'
        self.assertNotIn('session-', before)
        self.assertIn('sshd.service enabled enabled\n', before)
        self.assertEqual(re.findall(r'(?m)^sshd .*', (self.e / 'before/f3.txt').read_text()), ['sshd tcp4 *:22'])
        for line in ('hfs-nfs7-holder.service transient -', 'run-canary-7.scope transient -', 'homelabfs-probe.timer transient -', 'other.service enabled enabled', 'run-r4f1c.scope generated -'):
            with self.subTest(line):
                units.write_text(STATE['rocky']['systemctl'] + line + '\n')
                p, _ = self.stops('RESULT STOP cleanup: the hosts are not as before prepare')
                self.assertIn('rocky: > ' + line, p.stdout)
        socks.write_text(STATE['f3']['sockstat'] + 'root homelabfs 9 3 tcp4 172.31.254.1:32049 *:*\n')  # a listener that stays is seen
        units.write_text(STATE['rocky']['systemctl'])
        p, _ = self.stops('RESULT STOP cleanup: the hosts are not as before prepare')
        self.assertIn('f3: > homelabfs tcp4 172.31.254.1:32049', p.stdout)
        # What comes and goes by itself: other transient units, and a UDP socket with a new port.
        units.write_text(STATE['rocky']['systemctl'] + 'run-r4f1c.scope transient -\ncri-containerd-0a1b.scope transient -\nsession-x.scope transient -\nrun-u12.timer transient -\n')
        socks.write_text(STATE['f3']['sockstat'] + 'root syslogd 5 7 udp4 *:51234 *:*\n')
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)
        self.assertNotIn('transient', (self.e / 'after/rocky.txt').read_text())

    def test_a_dataset_whose_used_falls_late(self):
        self.prepared()
        zfs = self.t / 'fake/zfs.json'
        s = json.loads(zfs.read_text())
        s['ds']['zroot/hfs-canary/' + RUN]['used'] = 64 << 20
        zfs.write_text(json.dumps(s))
        p, _ = self.stops('RESULT STOP cleanup')
        self.assertEqual(p.changing.count('ds-destroy'), 6)  # asked again for a minute, then it stops
        # The real tool's refusal (status 2, on its stderr): only the last of the six is a STOP.
        self.assertEqual((p.stdout.count('STOP undo-dataset (status 2'), p.stdout.count('WAIT undo-dataset: ')), (1, 5), p.stdout)
        s = json.loads(zfs.read_text())
        s['ds']['zroot/hfs-canary/' + RUN]['used'] = 98304
        zfs.write_text(json.dumps(s))
        self.cleaned()


class Kept(Steps):
    def typed(self, name, *args):
        """kept at a terminal, where NAME is typed."""
        master, slave = pty.openpty()
        self.addCleanup(os.close, master)
        os.write(master, (name + '\n').encode())
        (self.t / 'steps').write_text('')
        p = subprocess.run(['bash', str(self.repo / 'tools/lab/canary-window.sh'), 'kept', '--run', RUN, '--evidence', str(self.e), *args],
                           stdin=slave, capture_output=True, text=True, timeout=240, env=self.env)
        os.close(slave)
        self.lock_free()
        return p

    def test_a_served_volume_is_kept_and_a_person_closes_it(self):
        self.prepared()
        vol = self.t / ('f3root/var/tmp/hfs-nfs7-%s/canary' % RUN)
        (vol / 'life-1').mkdir()  # a lifetime served it: no verdict here
        for _ in (1, 2):
            p = self.act('cleanup', '--apply')
            self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
            self.assertRegex(p.last, r'^RESULT KEPT cleanup: the volume canary was served or is marked failed \(VOLUME present lives=1 failed=no\).*kept --run %s --evidence \S+ --apply$' % RUN)
            self.assertEqual(set(p.changing), {'stop', 'net-rollback', 'remove-rocky', 'jail-rollback'})
        self.assertEqual(len([l for l in self.journal() if l.startswith('kept ')]), 1)
        self.owes()
        ds, files, state = self.hosts_now()
        self.assertEqual((ds, state), (['zroot', 'zroot/hfs-canary', 'zroot/hfs-canary/' + RUN], STATE))  # jail and network are gone
        self.assertTrue((vol / 'life-1').is_dir())
        self.assertEqual(files['rocky'], ['var/tmp/hfs-nfs7-keep'])
        now = self.hosts_now()
        # Its end is a person's: at a terminal, with the run's name typed.
        p = self.act('kept', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn("kept is a person's decision", p.stderr)
        p = self.act('kept')
        self.assertEqual(p.returncode, 2)
        p = self.typed('canary-20261225-r2', '--apply')
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertIn('the typed name is not', p.stderr)
        self.assertFalse((self.e / 'KEPT.md').exists())
        self.owes()
        p = self.typed(RUN, '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT KEPT CLOSED %s: nothing was removed; what stays is in %s/KEPT.md' % (RUN, self.e))
        self.assertEqual(self.hosts_now(), now)
        self.assertEqual([s for s in (self.t / 'steps').read_text().split() if s in CHANGING], [])
        text = (self.e / 'KEPT.md').read_text()
        for want in ('the dataset zroot/hfs-canary/' + RUN, 'on f3: /var/tmp/hfs-nfs7-' + RUN, 'on f3: /var/tmp/hfs-nfs7-keep/' + RUN, 'Nothing was removed'):
            self.assertIn(want, text)
        self.assertRegex(self.journal()[-2], r'^closed-kept by-hand KEPT.md=%s$' % sha(self.e / 'KEPT.md'))
        self.assertEqual(self.journal()[-1], 'undone')
        self.assertIn('owes nothing', self.lock.read_text())
        # Its names stay refused.
        p = self.typed(RUN, '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('owes nothing: it is closed already', p.stderr)
        p = self.act('prepare', '--apply')
        self.assertEqual((p.returncode, p.steps), (2, []))
        p = self.check()
        self.assertEqual(p.bad, {'B13'}, p.stdout)

    def test_kept_only_after_a_cleanup_that_said_so(self):
        self.prepared()
        p = self.typed(RUN, '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn("no line 'kept' or 'differs'", p.stderr)
        self.cleaned()

    def test_a_volume_marked_failed_is_kept(self):
        self.prepared()
        (self.t / ('f3root/var/tmp/hfs-nfs7-%s/canary/FAILED' % RUN)).write_text('')
        p = self.act('cleanup', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('RESULT KEPT cleanup', p.last)
        self.assertNotIn('vol-cleanup', p.changing)

    def test_hosts_that_differ_are_closed_by_a_person(self):
        self.prepared()
        jls = self.t / 'hoststate/f3/jls'
        jls.write_text(jls.read_text() + 'other\n')
        self.act('cleanup', '--apply')
        p = self.typed(RUN, '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        text = (self.e / 'KEPT.md').read_text()
        self.assertIn('    f3: > other', text)
        self.assertNotIn('the dataset', text)
        self.assertEqual(self.journal()[-1], 'undone')


class Static(unittest.TestCase):
    TOOL = HERE / 'canary-steps.sh'

    def test_parse_lint_and_function_length(self):
        subprocess.run(['bash', '-n', str(self.TOOL)], check=True)
        with self.subTest(part='shellcheck'):  # of its own, so that a skip is seen (hl5)
            if not shutil.which('shellcheck'):
                self.skipTest('shellcheck is not installed: the lint of canary-window.sh did not run')
            p = subprocess.run(['shellcheck', '-x', '-P', str(HERE), '-e', 'SC2015', '-S', 'warning', str(HERE / 'canary-window.sh')], capture_output=True, text=True)
            self.assertEqual(p.returncode, 0, p.stdout)
        name, start = None, 0
        for i, line in enumerate(self.TOOL.read_text().splitlines()):
            if line.endswith('() {'):
                name, start = line, i
            elif line == '}' and name:
                self.assertLess(i - start + 1, 50, name)
                name = None

    def test_what_it_never_holds(self):
        """No VM, service or network command of its own, no rm, no kill, no pattern that removes: the tools' own undo, and files by name and hash."""
        code = [l for l in self.TOOL.read_text().splitlines() if not l.lstrip().startswith('#')]
        for word in (r'vms\.sh', r'\bvm (start|stop|destroy|poweroff)', r'zfs (destroy|create|rollback|set|rename) [^.]', r'(^|[ ;|&(])rm ', r'\bp?kill ',
                     r'\bservice ', r'systemctl (start|stop|restart|enable|disable|mask)', r'nmcli connection (add|delete|modify|up|down)', r'nft (add|delete|flush)',
                     r'pfctl -[a-zA-Z]*[fFdeE]', r'\bjail -[cmr]', r'--force|-rf\b', r'unlink "\$[a-z]+"/\*', r'iormesh', r'hfs-zq3'):
            self.assertFalse([l for l in code if re.search(word, l)], word)
        # Root's shell gets a command line of the driver's own only to take a file on stdin: to NAME.part, renamed when its hash is right.
        own = [l.strip() for l in code if 'doas -n /bin/sh -c' in l]
        self.assertEqual(len(own), 4, own)  # the program, the serve tool, the watcher, the way back of F2
        self.assertTrue(all(re.fullmatch(r"\"\$\{F3\[@\]\}\" \"doas -n /bin/sh -c '\$\(stage_text \"\$dir\" \S+ \"\$\{WANT\[\S+\]\}\" 0[67]00\)'\" <.* \|\| return", l) for l in own), own)
        # A file goes only by unlink of one name with its hash, a directory only by rmdir.
        removing = [l.strip() for l in code if re.search(r'\b(unlink|rmdir) "\$p"', l)]
        self.assertEqual(len(removing), 2, removing)
        self.assertTrue(all('[ "$(sum "$p")" = "$want" ] && unlink "$p"' in l or l.startswith('rmdir) rmdir "$p"') for l in removing), removing)


if __name__ == '__main__':
    unittest.main()
