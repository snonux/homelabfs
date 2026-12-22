"""Tests of guestgate.sh and its two remote parts (task tb5). No host.

The driver runs as a command, with a fake `ssh` on PATH that plays f3 and
Rocky: it keeps the daemon's lifetime, the mounts and the faults of the test
in a directory and answers with the evidence of guestgate_fixtures.py. The
real nfs7-window.sh, the real evaluator and the real joined scripts (parsed,
not run) are used. guestgate-f3.sh runs for real behind nfs7-serve.sh in the
rig of test_nfs7_tools.py.

The five faults of REVIEW-7b5 are tests here: two drivers, a stop although
nothing may be stopped (there is no such step), a hung ssh, one failed call,
and a lost terminal.

    python3 -B -m unittest discover -s tools/lab -p 'test_guestgate_runner.py' -v
"""
from pathlib import Path
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402
import test_nfs7_tools as nfs7  # noqa: E402

RUN = fx.RUN
SCRIPT = HERE / 'guestgate.sh'

SSH = r'''#!/usr/bin/env python3
import hashlib, json, os, re, subprocess, sys, time
from pathlib import Path
sys.path.insert(0, os.environ['HERE'])
import guestgate_eval as ev, guestgate_fixtures as fx
T = Path(os.environ['T'])
host = 'rocky' if 'root@rocky.lan' in sys.argv else 'f3'
command = sys.argv[-1]
data = sys.stdin.buffer.read() if not os.isatty(0) else b''
m = re.search(r'(?:bash|/bin/sh) -s(?: -- (.*))?$', command)
words = (m[1] or '').split() if m else []
action = words[0] if words else ''
name = words[words.index('--name') + 1] if '--name' in words else ''
extra = words[words.index('--') + 1:] if '--' in words else []
with open(T / 'calls', 'a') as f:
    f.write('%s %s\n' % (host, ' '.join(words) if words else ('SNAPSHOT' if m else command)))
if m and data:
    shell, seen = 'bash' if host == 'rocky' else 'sh', T / ('parsed-' + hashlib.sha256(data).hexdigest())
    if not seen.exists():
        p = subprocess.run([shell, '-n'], input=data, capture_output=True)
        if p.returncode:
            (T / 'bad-script').write_bytes(p.stderr)
        seen.touch()
def get(n, d=''):
    return (T / n).read_text() if (T / n).exists() else d
def put(n, v):
    (T / n).write_text(str(v))
def out(s, rc=0):
    sys.stdout.write(s if s.endswith('\n') or not s else s + '\n')
    sys.stdout.flush()
    sys.exit(rc)
# A fault of the test: "WORD COUNT KIND" lines; COUNT calls of that action fail.
faults = [l.split() for l in get('faults').splitlines()]
for i, (word, count, kind) in enumerate(faults):
    if word == (action or ('SNAPSHOT' if m else command.split()[0])) and int(count) > 0:
        faults[i][1] = str(int(count) - 1)
        put('faults', '\n'.join(' '.join(x) for x in faults))
        if kind == 'hang':
            time.sleep(600)
        out('', 255)
life = int(get('life', '0'))
if name:
    put('volume', name)
vol = get('volume')
g, _, case = vol.partition('-')
case = re.sub(r'-\d\d$', '', case)
files = fx.files_of(g.upper(), case) if g else {}
if host == 'f3':
    if not action:
        if m:
            out(get('f3.txt'))
        if 'PINNED' in command:
            out('yes' if get('marker') else 'no')
        out('')
    if action == 'status':
        up = get('up') == '1'
        out('LIFETIME life-%d MODE %s\nALIVE %s PID 7\nRSS 300000\nSWAP 0\nNFSSTATUS {"calls": %d, "jukebox_replies": 0, "dropped_replies": 0}'.replace('300000', get('rss', '300000')) % (
            life, get('mode', 'run'), 'yes' if up else 'no', int(time.time() * 10) if not get('silent') else 5))
    if action == 'start':
        put('life', life + 1); put('up', '1'); put('mode', 'run')
        out(fx.READY.replace('67108864', '16777216') if vol.startswith('g4-journal') else fx.READY)
    if action == 'stop':
        was = get('up'); put('up', '0')
        if '--restart' in words:
            put('life', life + 1); put('up', '1')
            out(fx.RESTARTED)
        out('exit status 0\n')
    if action == 'kill9':
        out('KILLED pid=4711 life=%d status=137\n' % life)
    if action == 'fail':
        put('failed', '1')
    if action == 'hung':
        put('up', '1'); put('mode', 'refuse-all')
    out('')
mounts = set(get('mounts').split())
if not action:
    out(str(int(time.time())) if command.startswith('date') else '')
if action == 'pin-check':
    out('', 3 if mounts else 0)
if action in ('mount', 'mount-context'):
    put('mounts', ' '.join(mounts | {words[words.index('--mnt') + 1]}))
    out('PASS mount')
if action == 'umount':
    x = words[words.index('--mnt') + 1]
    if x not in mounts:
        out('not mounted')
    if get('busy'):
        out('FAIL umount /x: still mounted', 3)
    put('mounts', ' '.join(mounts - {x}))
    out('PASS umount /var/tmp/x/mnt-%s (first try)' % x)
if action in ('workload', 'workload-root', 'pods'):
    wl = 'pods' if action == 'pods' else extra[0]
    file = {'acks-check': 'check', 'names-check': 'fresh', 'fill-check': 'check', 'sqlite-paced': 'sqlite', 'sqlite-check': 'check'}.get(wl, wl)
    if wl == 'root-id':
        out('RESULT ' + json.dumps({'workload': 'root-id', 'ok': True, 'operations': 0, 'inode': 77}))
    put('workload', file)
    lines = files[file + '.out'].splitlines(True)
    if get('lost') and file == 'check':
        lines = [l for l in lines if 'HAVE sync 0 ' not in l]
        lines[-1] = lines[-1].replace('"records": 60', '"records": 59')
    planned = ev.PLANNED.get((g.upper(), case)) and file in ('acks', 'sqlite')
    for n, line in enumerate(lines):
        if planned and n == min(20, len(lines) - 2):
            sys.stdout.flush()
            for _ in range(400):
                if get('life') != str(life) or get('failed') or get('up') == '0':
                    break
                time.sleep(0.02)
        if get('slow'):
            sys.stdout.flush(); time.sleep(0.2)
        sys.stdout.write(line)
    (T / 'failed').unlink(missing_ok=True)
    out('')
if action == 'mountstats':
    out(files.get(get('workload') + '.mountstats', fx.mountstats()))
if action == 'facts':
    out(json.dumps(fx.FACTS))
if action == 'kernlog':
    out('KERNLOG BEGIN\nKERNLOG END rc=0')
if action == 'superblock':
    out('NFSFS GONE after 1 s')
if action == 'avc':
    out('AVC count=0 rc=0')
if action == 'below':
    out(next((l for l in files['below.txt'].splitlines() if l.startswith('BELOW ' + extra[0])), ''))
if action == 'nm':
    if extra[0] == 'stage' and '--file-id' not in extra:
        out('', 1)
    put('mounts', ' '.join(mounts | {'n'} if extra[0] == 'stage' else mounts - {'n'}))
    out('{"ok": true}')
if action == 'nm-record':
    out(json.dumps(fx.record(case)))
out('')
'''

F3_TXT = '''== vm list
NAME       DATASTORE  LOADER     CPU  MEMORY  VNC             AUTO     STATE
freebsd    default    bhyveload  4    1G      -               No       Stopped
iom1       default    uefi       2    2G      -               No       Stopped
rocky      default    uefi       4    12G     127.0.0.1:5900  Yes [1]  Running (6387)
hfs-test0  hfslab     bhyveload  2    2G      -               No       Stopped
hfs-test1  hfslab     bhyveload  2    2G      -               No       Stopped
hfs-test2  hfslab     bhyveload  2    2G      -               No       Stopped
== vmm
rocky
== swap
Device          1K-blocks     Used    Avail Capacity
/dev/ada0p3       2097152        0  2097152     0%
== sysctl
hw.physmem: 16879837184
hw.pagesize: 4096
vm.stats.vm.v_free_count: 3211853
vm.stats.vm.v_inactive_count: 395577
kstat.zfs.misc.arcstats.size: 664540568
kstat.zfs.misc.arcstats.c_min: 527494912
net.inet.ip.forwarding: 0
== daemons
== sockstat
'''


class Driver(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='guestgate-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.addCleanup(self.reap)
        self.e = self.t / 'e'
        (self.t / 'bin').mkdir()
        for name, text in (('ssh', SSH), ('sleep', '#!/bin/sh\nexec /bin/sleep 0.05\n')):
            (self.t / 'bin' / name).write_text(text)
            (self.t / 'bin' / name).chmod(0o755)
        (self.t / 'f3.txt').write_text(F3_TXT)
        for name in ('homelabfs', 'mount'):
            (self.t / name).write_text(name)
        values = dict(fx.VALUES, HOMELABFS_SHA256=nfs7.sha(self.t / 'homelabfs'))
        self.list = self.t / 'list.json'
        self.list.write_text(json.dumps({'placeholders': [{'name': k, 'value': v, 'from': 'test'} for k, v in values.items()]}))
        self.env = dict(os.environ, T=str(self.t), HERE=str(HERE), PATH='%s:%s' % (self.t / 'bin', os.environ['PATH']), HFS_NFS7_POLL='1',
                        PYTHONPYCACHEPREFIX=str(self.t / 'pyc'), GUESTGATE_LOCK=str(self.t / 'lock'), GUESTGATE_PLACEHOLDERS=str(self.list), GUESTGATE_RETRY_S='1')

    def reap(self):
        """No driver outlives its test."""
        for p in Path('/proc').glob('[0-9]*/cmdline'):
            try:
                words = p.read_bytes().split(b'\0')
            except OSError:
                continue
            if str(self.e).encode() in words:
                try:
                    os.kill(int(p.parent.name), signal.SIGKILL)
                except ProcessLookupError:
                    pass

    def argv(self, action, *args):
        return ['bash', str(SCRIPT), action, '--run', RUN, '--evidence', str(self.e), *args]

    def do(self, action, *args, timeout=240, **env):
        return subprocess.run(self.argv(action, *args), text=True, capture_output=True, timeout=timeout, env=dict(self.env, **env), stdin=subprocess.DEVNULL)

    def plan(self):
        p = self.do('plan', '--bin', str(self.t / 'homelabfs'), '--mount-bin', str(self.t / 'mount'))
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)

    def prepared(self):
        self.plan()
        p = self.do('prepare', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        (self.t / 'calls').unlink()

    def calls(self):
        p = self.t / 'calls'
        return p.read_text().splitlines() if p.exists() else []

    def tell(self, name, text):
        (self.t / name).write_text(text)

    def wait_for(self, what, seconds=30):
        end = time.time() + seconds
        while time.time() < end:
            if what():
                return
            time.sleep(0.05)
        self.fail('waited %d s; log:\n%s' % (seconds, (self.e / 'guestgate.log').read_text()))


class Gates(Driver):
    """Each gate, start to end, on a server and a client that do all right."""

    def passes(self, *gates):
        """One real attempt of every case; the earlier ones are good evidence
        put there, because counting is the evaluator's and is tested there."""
        self.prepared()
        for gate in gates:
            for case, runs, _ in ev.TABLE[gate]:
                for n in range(1, runs):
                    fx.attempt(self.e, gate, case, n)
            p = self.do('run', '--gate', gate, '--apply')
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
            self.assertIn('RESULT %s PASS' % gate, p.stdout)
            for case, runs, _ in ev.TABLE[gate]:
                self.assertIn('VERDICT %s %s-%02d PASS' % (gate, case, runs), p.stdout)
        self.assertFalse((self.t / 'bad-script').exists())
        self.assertEqual((self.t / 'mounts').read_text().split(), [])

    def test_g1_g2_g5_g6_g7(self):
        self.passes('G1', 'G2', 'G5', 'G6', 'G7')

    def test_g3_g4(self):
        self.passes('G3', 'G4')
        self.assertEqual(len([c for c in self.calls() if c.startswith('f3 kill9')]), 1)

    def test_g8(self):
        self.passes('G8')
        for v in ('g8-clean', 'g8-killed'):
            self.assertTrue([c for c in self.calls() if c.startswith('f3 cleanup') and v in c])

    def test_g9_g10(self):
        self.passes('G9', 'G10')


class Order(Driver):
    def test_the_server_stops_only_after_the_mounts_are_gone(self):
        self.prepared()
        self.do('run', '--gate', 'G3', '--apply')
        mounted = False
        for c in self.calls():
            w = c.split()
            mounted = mounted or w[:2] == ['rocky', 'mount']
            if w[:2] == ['rocky', 'superblock']:
                mounted = False
            if w[:2] == ['f3', 'stop']:
                self.assertFalse(mounted, c)
        self.assertIn('--pin clear', ' '.join(c for c in self.calls() if c.startswith('f3 stop')))

    def test_a_dry_run_changes_nothing(self):
        self.plan()
        for args in (('prepare',), ('run', '--gate', 'all'), ('cleanup',)):
            p = self.do(*args)
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertFalse([c for c in self.calls() if '--apply' in c or 'cat >' in c])
        self.assertFalse((self.e / 'G1').exists() or (self.e / 'journal').exists())

    def test_nothing_can_stop_or_start_rocky(self):
        text = SCRIPT.read_text() + (HERE / 'guestgate-f3.sh').read_text() + (HERE / 'guestgate-rocky.sh').read_text()
        code = '\n'.join(l for l in text.splitlines() if not l.lstrip().startswith('#'))
        self.assertNotRegex(code, r'vms\.sh|\bvm (stop|start|poweroff|reset)|shutdown|reboot|poweroff|umount -[fl]')
        for fn in ('rocky_stop', 'rocky_start', 'w1b', 'w2', 'w3', 'rollback_all', 'act'):
            p = subprocess.run(['bash', '-c', '. "$1"; %s x' % fn, 'test', str(SCRIPT)], capture_output=True, text=True, env=self.env)
            self.assertEqual((p.returncode, 'never stops or starts a VM' in p.stderr), (2, True), fn + p.stdout + p.stderr)
        self.assertEqual(self.calls(), [])

    def test_a_failed_attempt_is_final_and_its_volume_stays(self):
        self.prepared()
        self.tell('lost', '1')
        p = self.do('run', '--gate', 'G3', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('RESULT G3 FAIL', p.stdout)
        self.assertEqual([d.name for d in (self.e / 'G3').iterdir()], ['kill-01'])
        self.assertTrue([c for c in self.calls() if c.startswith('f3 mark') and '--failed' in c])
        self.assertFalse([c for c in self.calls() if c.startswith('f3 cleanup')])
        n = len(self.calls())
        self.assertEqual(self.do('run', '--gate', 'G3', '--apply').returncode, 1)
        self.assertEqual(len(self.calls()), n, 'a failed gate ran again')


class Admission(Driver):
    def refused(self, old, new, why):
        self.tell('f3.txt', F3_TXT.replace(old, new))
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
        self.assertRegex(p.stdout, why)
        self.assertFalse([c for c in self.calls() if re.match('f3 (start|volume-init)', c)])
        self.assertFalse((self.e / 'G1').exists())

    def test_read_again_before_every_attempt(self):
        self.prepared()
        self.refused('hfs-test1  hfslab     bhyveload  2    2G      -               No       Stopped', 'hfs-test1  hfslab bhyveload 2 2G - No Running (99)', 'hfs-test1 is not stopped')
        self.refused('iom1       default    uefi       2    2G      -               No       Stopped', 'iom1 default uefi 2 2G - No Running (9)', 'iom1 runs')
        self.refused('Yes [1]  Running (6387)', 'Yes [1]  Stopped', 'Rocky does not run')
        self.refused('2097152        0 ', '2097152        8 ', 'swap')
        self.refused('v_free_count: 3211853\nvm.stats.vm.v_inactive_count: 395577', 'v_free_count: 1000\nvm.stats.vm.v_inactive_count: 1000', '1 GiB needed')
        self.refused('v_free_count: 3211853', 'v_free_count: x', 'memory was not read')
        self.refused('== daemons', '== daemons\n77 homelabfs nfs-serve --config /var/tmp/hfs-nfs7-x/w6/config.json', 'nfs-serve')
        self.refused(F3_TXT, '', 'admission')
        self.tell('mounts', 'a')
        self.refused('x', 'x', 'a mount from the server is left')

    def test_a_pin_marker(self):
        self.prepared()
        self.tell('marker', '1')
        self.refused('x', 'x', 'mount from the server is left')


class Plan(Driver):
    def test_no_placeholder_no_plan(self):
        for name in fx.VALUES:
            j = json.loads(self.list.read_text())
            for e in j['placeholders']:
                if e['name'] == name:
                    e['value'] = None
            self.tell('other.json', json.dumps(j))
            p = self.do('plan', '--bin', str(self.t / 'homelabfs'), '--mount-bin', str(self.t / 'mount'), GUESTGATE_PLACEHOLDERS=str(self.t / 'other.json'))
            self.assertEqual(p.returncode, 2)
            self.assertIn(name, p.stdout + p.stderr)
            self.assertFalse(self.e.exists())

    def test_the_committed_list_refuses(self):
        env = {k: v for k, v in self.env.items() if k != 'GUESTGATE_PLACEHOLDERS'}
        p = subprocess.run(self.argv('plan', '--bin', str(self.t / 'homelabfs'), '--mount-bin', str(self.t / 'mount')), env=env, capture_output=True, text=True)
        self.assertEqual(p.returncode, 2, p.stdout)

    def test_another_binary_than_the_windows(self):
        self.tell('homelabfs', 'another')
        p = self.do('plan', '--bin', str(self.t / 'homelabfs'), '--mount-bin', str(self.t / 'mount'))
        self.assertEqual(p.returncode, 2)
        self.assertIn('HOMELABFS_SHA256', p.stderr)

    def test_a_changed_plan_or_binary(self):
        self.plan()
        for name in ('plan.json', 'homelabfs.bin', 'guestgate-mount.bin'):
            good = (self.e / name).read_text()
            (self.e / name).write_text(good + ' ')
            self.assertEqual(self.do('prepare', '--apply').returncode, 2, name)
            (self.e / name).write_text(good)
        self.assertEqual(self.calls(), [])

    def test_every_tool_that_runs_is_in_the_plan(self):
        self.plan()
        arts = json.loads((self.e / 'plan.json').read_text())['artifacts']
        for name in set(re.findall(r'(?:nfs7|guestgate)[-_a-z0-9]*\.(?:sh|py)', SCRIPT.read_text())):
            self.assertIn(name, arts)

    def test_no_gate_before_prepare_and_no_second_prepare(self):
        self.plan()
        self.assertEqual(self.do('run', '--gate', 'G1', '--apply').returncode, 2)
        self.assertEqual(self.calls(), [])
        self.assertEqual(self.do('prepare', '--apply').returncode, 0)
        self.assertEqual(self.do('prepare', '--apply').returncode, 2)


class Review7b5(Driver):
    """The five faults, one test each or more."""

    def start(self, *args):
        p = subprocess.Popen(self.argv(*args), env=self.env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                             text=True, start_new_session=True)
        self.addCleanup(p.stdout.close)
        self.addCleanup(p.wait)
        return p

    def running(self):
        self.wait_for(lambda: any(c.startswith('rocky workload') for c in self.calls()))

    def test_1_two_drivers_at_once(self):
        self.prepared()
        self.tell('slow', '1')
        first = self.start('run', '--gate', 'G1', '--apply')
        self.running()
        for args in (('run', '--gate', 'G2'), ('cleanup',), ('prepare',)):
            p = self.do(*args, '--apply')
            self.assertEqual(p.returncode, 2, p.stdout)
            self.assertIn('another driver holds', p.stdout)
        self.assertFalse([c for c in self.calls() if ' rollback ' in c or 'g2-' in c])
        self.assertEqual(self.do('status').returncode, 0)
        self.assertEqual(self.do('stop').returncode, 0)
        self.assertEqual(first.wait(60), 4)
        self.assertEqual(self.do('cleanup', '--apply').returncode, 0)

    def test_3_a_hung_ssh_ends(self):
        self.prepared()
        self.tell('faults', 'umount 1 hang')
        t = time.time()
        p = self.do('run', '--gate', 'G1', '--apply', GUESTGATE_CALL_S='3')
        self.assertLess(time.time() - t, 60)
        # The first umount gave no answer: that attempt cannot pass; settle took
        # the mount down, and the gate went on with a repeat.
        self.assertIn('VERDICT G1 mount-01 INCONCLUSIVE', p.stdout)
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertEqual(len(list((self.e / 'G1').iterdir())), 4)

    def test_3_a_workload_whose_ssh_hangs(self):
        """The watchdog fails the volume, then the daemon, then gives up on the
        workload: bounded, and the mount counts as pinned."""
        self.tell('faults', 'workload 1 hang')
        self.tell('up', '1')
        body = """. "$1"; RUN=%s E="$T/e" G=G2 CASE=ids NN=01 STEP=G2/ids-01 APPLY=1 AF=(--apply) VOL=g2-ids-01
D=$E/$STEP; mkdir -p "$D"; wl ids 4 3 a '' -- ids; echo "rc=$? why=$WHY acts=${ACTS[*]}" """ % RUN
        t = time.time()
        p = subprocess.run(['bash', '-c', body, 'test', str(SCRIPT)], text=True, capture_output=True, timeout=90, stdin=subprocess.DEVNULL,
                           env=dict(self.env, HFS_NFS_WATCHDOG='3', HFS_NFS_WATCHDOG_GRACE='1'))
        self.addCleanup(subprocess.run, ['pkill', '-f', str(self.t / 'bin')])
        self.assertLess(time.time() - t, 60)
        self.assertIn('rc=3 why=ids does not end; its mount is kept', p.stdout, p.stderr)
        self.assertEqual([c.split()[1] for c in self.calls() if re.match('f3 (fail|hung|stop)', c)][:1], ['fail'])

    def test_a_stop_for_memory_stays_one_when_the_daemon_then_hangs(self):
        self.tell('faults', 'workload 1 hang')
        self.tell('up', '1')
        self.tell('rss', '592896')
        self.tell('silent', '1')
        body = """. "$1"; RUN=%s E="$T/e" G=G4 CASE=journal NN=01 STEP=G4/journal-01 APPLY=1 AF=(--apply) VOL=g4-journal-01
D=$E/$STEP; mkdir -p "$D"; wl fill 4 3 a '' -- fill --kind journal; echo "why=$WHY acts=${ACTS[*]}" """ % RUN
        p = subprocess.run(['bash', '-c', body, 'test', str(SCRIPT)], text=True, capture_output=True, timeout=90, stdin=subprocess.DEVNULL,
                           env=dict(self.env, HFS_NFS_WATCHDOG='3', HFS_NFS_WATCHDOG_GRACE='1'))
        self.addCleanup(subprocess.run, ['pkill', '-f', str(self.t / 'bin')])
        self.assertIn('acts=fill=phase-c', p.stdout, p.stderr)
        self.assertIn('f3 hung', '\n'.join(self.calls()))  # it did hang, and the log says so
        self.assertIn('hung', (self.e / 'watchdog.log').read_text())

    def test_4_one_failed_read_is_read_again_and_three_end_it(self):
        self.prepared()
        self.tell('faults', 'SNAPSHOT 2 fail\npin-check 1 fail\nfacts 2 fail')
        p = self.do('run', '--gate', 'G2', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout)
        self.tell('faults', 'SNAPSHOT 3 fail')
        p = self.do('run', '--gate', 'G6', '--apply')
        self.assertEqual(p.returncode, 4, p.stdout)
        self.assertIn('f3 was not read', p.stdout)

    def test_4_a_failed_changing_call_is_not_repeated(self):
        self.prepared()
        self.tell('faults', 'start 1 fail')
        p = self.do('run', '--gate', 'G2', '--apply')
        self.assertIn('VERDICT G2 ids-01 INCONCLUSIVE', p.stdout)
        starts = [c for c in self.calls() if c.startswith('f3 start') and 'ids-01' in c]
        self.assertEqual(len(starts), 1)

    def test_5_ctrl_c_and_a_lost_terminal_end_only_the_view(self):
        for sig in (signal.SIGINT, signal.SIGHUP, signal.SIGTERM):
            with self.subTest(sig=sig):
                self.setUp()
                self.prepared()
                self.tell('slow', '1')
                view = self.start('run', '--gate', 'G2', '--apply')
                self.running()
                os.killpg(view.pid, sig)  # as the terminal does: the whole foreground group
                self.assertEqual(view.wait(20), 130)
                self.assertIn('the run goes on', view.stdout.read())
                self.wait_for(lambda: 'RESULT G2 PASS' in (self.e / 'guestgate.log').read_text(), 90)
                self.assertEqual((self.t / 'mounts').read_text().split(), [])

    def test_5_a_broken_pipe(self):
        self.prepared()
        self.tell('slow', '1')
        p = subprocess.run(['bash', '-c', '"$@" | head -n 1', '-', *self.argv('run', '--gate', 'G2', '--apply')], env=self.env, capture_output=True, text=True, timeout=120)
        self.assertEqual(p.returncode, 0)
        self.wait_for(lambda: 'RESULT G2 PASS' in (self.e / 'guestgate.log').read_text(), 90)

    def test_stop_ends_after_the_attempt(self):
        self.prepared()
        self.tell('slow', '1')
        run = self.start('run', '--gate', 'all', '--apply')
        self.running()
        self.do('stop')
        self.assertEqual(run.wait(60), 4)
        self.assertEqual([p.name for p in self.e.glob('G*/*')], ['mount-01'])
        self.assertIn('Rocky runs', (self.e / 'guestgate.log').read_text())
        self.assertEqual((self.t / 'mounts').read_text().split(), [])

    def test_sigterm_to_the_driver_is_a_stop(self):
        self.prepared()
        self.tell('slow', '1')
        run = self.start('run', '--gate', 'G2', '--apply')
        self.running()
        os.kill(int(re.findall(r' pid (\d+) ', (self.t / 'lock').read_text())[-1]), signal.SIGTERM)
        self.assertEqual(run.wait(60), 4)
        self.assertIn('VERDICT G2 ids-01 PASS', (self.e / 'guestgate.log').read_text())
        self.assertEqual([p.name for p in self.e.glob('G2/*')], ['ids-01'])

    def test_a_killed_driver_leaves_an_open_attempt_that_never_passes(self):
        self.prepared()
        self.tell('slow', '1')
        self.start('run', '--gate', 'G2', '--apply')
        self.running()
        self.reap()
        self.assertNotIn('ended', json.loads((self.e / 'G2/ids-01/attempt.json').read_text()))
        (self.t / 'slow').unlink()
        # The mount is still there: no attempt starts, cleanup does not stop the server.
        self.wait_for(lambda: self.do('run', '--gate', 'G2', '--apply').returncode == 4, 60)
        self.assertEqual(self.do('cleanup', '--apply').returncode, 3)
        self.tell('mounts', '')
        self.assertEqual(self.do('run', '--gate', 'G2', '--apply').returncode, 0)
        self.assertIn('ids-01', json.dumps(json.loads(subprocess.run([sys.executable, '-B', str(HERE / 'guestgate_eval.py'), 'evaluate', str(self.e), '--gate', 'G2', '--json'],
                                                                     capture_output=True, text=True).stdout)))


class Pinned(Driver):
    def test_a_umount_that_fails_pins_everything(self):
        self.prepared()
        self.tell('busy', '1')
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertEqual(p.returncode, 3, p.stdout)
        self.assertIn('RESULT PINNED', p.stdout)
        self.assertTrue((self.e / 'PINNED.md').exists())
        calls = self.calls()
        self.assertFalse([c for c in calls if c.startswith('f3 stop') or 'rollback' in c])
        self.assertEqual(self.do('cleanup', '--apply').returncode, 3)
        self.assertFalse([c for c in self.calls() if c.startswith('f3 stop') or 'rollback' in c])
        # The mount ended by itself: cleanup goes through, and can run again.
        (self.t / 'busy').unlink()
        self.tell('mounts', '')
        for _ in range(2):
            p = self.do('cleanup', '--apply')
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)

    def test_a_failed_prepare_is_undone(self):
        self.plan()
        self.tell('faults', 'prep-net 1 fail')
        p = self.do('prepare', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('Rocky runs as before', p.stdout)
        self.assertEqual(self.do('cleanup', '--apply').returncode, 0)
        undone = [c.split()[1] for c in self.calls() if ' rollback ' in c]
        self.assertEqual(len(undone), 2)


class Kill(nfs7.Serve):
    """guestgate-f3.sh behind the real nfs7-serve.sh, a real process."""

    def setUp(self):
        super().setUp()
        lines = self.r.text.splitlines(True)
        assert lines[-1] == 'main "$@"\n'
        self.plain, self.joined = self.r.text, ''.join(lines[:-1]) + (HERE / 'guestgate-f3.sh').read_text()

    def gate(self, *args, **kw):
        self.r.text = self.joined
        try:
            return self.sv(*args, **kw)
        finally:
            self.r.text = self.plain

    def test_kill_then_start(self):
        self.init()
        self.start()
        vid = json.loads((self.vol / 'config.json').read_text())['volume_id']
        control = self.vol / 'control'
        control.mkdir(exist_ok=True)
        import socket
        s = socket.socket(socket.AF_UNIX)
        self.addCleanup(s.close)
        cwd = os.getcwd()
        os.chdir(control)
        try:
            s.bind('admin-%s.sock' % vid)
        finally:
            os.chdir(cwd)
        p = self.gate('kill9', '--name', 'w6', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertRegex(p.stdout, r'(?m)^KILLED pid=\d+ life=1 status=137$')
        self.assertEqual(list(control.iterdir()), [])
        self.assertFalse((self.vol / 'lock').exists())
        (self.r.fake / 'port').unlink()  # the kernel closes a killed process's socket
        p = self.gate('start', '--name', 'w6', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('ready: {', p.stdout)

    def test_the_small_volume_of_g4_journal(self):
        """nfs7-serve.sh's own volume-init with another LOGICAL."""
        self.init()
        self.assertEqual(json.loads((self.vol / 'config.json').read_text())['nfs_logical_bytes'], ev.LOGICAL)
        p = self.gate('init-small', '--name', 'w7', '--bin-sha', nfs7.sha(self.binary), '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual(json.loads((self.rundir / 'w7/config.json').read_text())['nfs_logical_bytes'], ev.JOURNAL_LOGICAL)
        self.assertEqual(self.gate('volume-init', '--name', 'w8').returncode, 2)

    def test_refusals(self):
        self.init()
        self.assertEqual(self.gate('kill9', '--name', 'w6', '--apply').returncode, 2)
        self.start()
        pid = int((self.vol / 'life-1/server.pid').read_text())
        p = self.gate('kill9', '--name', 'w6')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('kill -KILL', p.stdout)
        self.assertTrue(nfs7.alive(pid))
        self.assertEqual(self.gate('hung', '--name', 'w6', '--apply').returncode, 2)
        # A PID that is another process now is never killed.
        (self.vol / 'life-1/server.pid').write_text('%d\n' % os.getpid())
        self.assertEqual(self.gate('kill9', '--name', 'w6', '--apply').returncode, 2)
        (self.vol / 'life-1/server.pid').write_text('%d\n' % pid)
        self.assertTrue(nfs7.alive(pid))

    def test_a_refuse_all_server_is_never_killed(self):
        self.init()
        self.start()
        (self.vol / 'life-1/mode').write_text('refuse-all\n')
        p = self.gate('kill9', '--name', 'w6', '--apply')
        self.assertEqual(p.returncode, 2, p.stdout)
        self.assertIn("last answer", p.stderr)


for _name in [n for n in dir(nfs7.Serve) if n.startswith('test_')]:
    if _name not in Kill.__dict__:
        setattr(Kill, _name, None)  # only the rig is reused, not its tests


class RockyPart(unittest.TestCase):
    """The read-only actions of guestgate-rocky.sh behind nfs7-client.sh."""

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='guestgate-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        (self.t / 'proc/fs/nfsfs').mkdir(parents=True)
        (self.t / 'bin').mkdir()
        text = (HERE / 'nfs7-client.sh').read_text().splitlines(True)
        self.text = ''.join(text[:-1]).replace('\nROOT=\n', '\nROOT=%s\n' % self.t) + (HERE / 'guestgate-rocky.sh').read_text()
        self.assertIn('ROOT=%s' % self.t, self.text)

    def fake(self, name, body):
        (self.t / 'bin' / name).write_text('#!/bin/sh\n' + body)
        (self.t / 'bin' / name).chmod(0o755)

    def do(self, *args):
        action, *rest = args
        return subprocess.run(['bash', '-s', '--', action, '--run', RUN, *rest], input=self.text, text=True, capture_output=True,
                              env=dict(os.environ, PATH='%s:%s' % (self.t / 'bin', os.environ['PATH'])))

    def test_superblock(self):
        v = self.t / 'proc/fs/nfsfs/volumes'
        head = 'NV SERVER   PORT DEV          FSID                              FSC\n'
        v.write_text(head + 'v3 ac1ffe01 7d31 0:52         1:0                               no\n')
        p = self.do('superblock', '--', '1')
        self.assertEqual(p.returncode, 3)
        self.assertIn('NFSFS ALIVE after 1 s', p.stdout)
        v.write_text(head + 'v3 0a140001 0801 0:52         1:0                               no\n')
        self.assertRegex(self.do('superblock', '--', '1').stdout, r'NFSFS GONE after 0 s\n$')
        v.write_text('something else\n')
        self.assertEqual(self.do('superblock', '--', '1').returncode, 1)
        v.unlink()
        (self.t / 'proc/modules').write_text('ext4 1 1 - Live 0x0\n')
        self.assertRegex(self.do('superblock', '--', '1').stdout, r'NFSFS ABSENT after 0 s\n$')
        (self.t / 'proc/modules').write_text('nfs 1 1 - Live 0x0\n')
        self.assertEqual(self.do('superblock', '--', '1').returncode, 1)

    def test_kernel_log(self):
        self.fake('journalctl', 'echo "a line"\n')
        self.assertEqual(self.do('kernlog', '--', '1798797600').stdout, 'KERNLOG BEGIN\na line\nKERNLOG END rc=0\n')
        self.fake('journalctl', 'exit 1\n')
        self.assertIn('KERNLOG END rc=1', self.do('kernlog', '--', '1798797600').stdout)
        self.assertEqual(self.do('kernlog', '--', 'yesterday').returncode, 2)

    def test_audit_log(self):
        self.fake('ausearch', 'echo "<no matches>" >&2; exit 1\n')
        self.assertEqual(self.do('avc', '--', '1798797600').stdout, 'AVC count=0 rc=0\n')
        self.fake('ausearch', 'echo "Error opening config file" >&2; exit 1\n')
        self.assertEqual(self.do('avc', '--', '1798797600').stdout, 'AVC count=0 rc=1\n')
        self.fake('ausearch', 'echo "type=AVC avc: denied { read } scontext=system_u:system_r:container_t:s0:c1,c2 tcontext=x"; '
                              'echo "type=AVC avc: denied { read } scontext=system_u:system_r:sshd_t:s0 tcontext=x"\n')
        self.assertRegex(self.do('avc', '--', '1798797600').stdout, r'(?m)^AVC count=1 rc=0$')

    def test_record(self):
        state = self.t / 'var/tmp' / ('hfs-nfs7-' + RUN) / 'nm/state'
        state.mkdir(parents=True)
        self.assertEqual(self.do('nm-record', '--', '3').returncode, 1)
        (state / 'g8-clean-s3-g0.json').write_text('{"x": 1}')
        (state / 'g8-clean-s13-g0.json').write_text('{"x": 2}')
        self.assertEqual(self.do('nm-record', '--', '3').stdout, '{"x": 1}')

    def test_below_twice(self):
        """A second attempt finds the marker of the first; other files stop it."""
        run = self.t / 'var/tmp' / ('hfs-nfs7-' + RUN)
        holder = subprocess.Popen(['sleep', '60'])
        self.addCleanup(holder.kill)
        (run / 'mnt-a').mkdir(parents=True)
        (run / 'holder.pid').write_text(str(holder.pid))
        proc = self.t / 'proc' / str(holder.pid)
        (proc / 'ns').mkdir(parents=True)
        (self.t / 'proc/self/ns').mkdir(parents=True)
        (proc / 'cmdline').write_text('systemd-inhibit\0--who=hfs-nfs7\0')
        (proc / 'ns/mnt').symlink_to('mnt:[1]')
        (self.t / 'proc/self/ns/mnt').symlink_to('mnt:[2]')
        (proc / 'mountinfo').write_text('')
        self.fake('nsenter', 'while [ "$1" != -- ]; do shift; done; shift; exec "$@"\n')
        lines = [self.do('below', '--mnt', 'a', '--apply', '--', w) for w in ('before', 'after', 'before', 'after')]
        for p in lines:
            self.assertRegex(p.stdout, r'^BELOW (before|after) names=BELOW-MARKER sha=[0-9a-f]{64}\n$', p.stderr)
        self.assertEqual(len({p.stdout.split('sha=')[1] for p in lines}), 1)
        (run / 'mnt-a/other').write_text('x')
        self.assertEqual(self.do('below', '--mnt', 'a', '--apply', '--', 'before').returncode, 1)

    def test_facts(self):
        for name, body in (('getenforce', 'echo Enforcing\n'), ('rpm', 'echo "Rocky Enterprise Software Foundation"\n'), ('modinfo', 'echo "/lib/modules/$(uname -r)/kernel/x.ko"\n')):
            self.fake(name, body)
        (self.t / 'proc/sys/kernel/random').mkdir(parents=True)
        for name, text in (('modules', 'nfs 1 1 - Live 0x0\n'), ('sys/kernel/tainted', '0\n'), ('sys/kernel/random/boot_id', 'b\n')):
            (self.t / 'proc' / name).write_text(text)
        f = json.loads(self.do('facts').stdout)
        self.assertEqual((f['selinux'], f['kernel_vendor'], f['foreign_modules']), ('Enforcing', 'Rocky Enterprise Software Foundation', []))
        self.assertEqual(set(f), set(fx.FACTS))

    def test_the_two_pods_script(self):
        """POD_SH in two plain shells on one directory."""
        script = re.search(r"^POD_SH='(.*?)'$", self.text, re.M | re.S)[1].replace('cd /data', 'cd "%s"' % self.t)
        ps = [subprocess.Popen(['sh', '-c', script, 'sh', me, peer, '3'], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True) for me, peer in ('ab', 'ba')]
        for p, me in zip(ps, 'ab'):
            out = p.communicate(timeout=60)[0]
            self.assertEqual(p.returncode, 0, out)
            self.assertRegex(out, r'PROGRESS pods-%s 3 round ok \d+\n(tr: .*\n)?POD %s DONE rounds=3 label=' % (me, me))

    def test_dry_runs_and_usage(self):
        for args in (('nm', '--', 'umount', '--stage', '1'), ('staged', '--', 'a', 'b'), ('pods', '--mnt', 'a', '--', 'c' * 64), ('below', '--mnt', 'a', '--', 'before')):
            p = self.do(*args)
            self.assertEqual((p.returncode, p.stdout[:2]), (0, '+ '), p.stdout + p.stderr)
        for args in (('pods', '--mnt', 'a', '--', 'alpine'), ('unknown',), ('superblock', '--', 'x')):
            self.assertEqual(self.do(*args).returncode, 2, args)


if __name__ == '__main__':
    unittest.main()
