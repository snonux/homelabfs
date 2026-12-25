"""Tests of guestgate.sh and its two remote parts (task tb5). No host.

The driver runs as a command, with guestgate_hosts.py as `ssh` on PATH, which
plays f3 and Rocky: its head says what is real there (f3's tcsh, the pin, the
mount table, nodemount, the audit and pod actions) and what is played from
guestgate_fixtures.py. The real nfs7-window.sh and evaluator are used.
guestgate-f3.sh runs for real behind nfs7-serve.sh in the rig of
test_nfs7_tools.py.

The five faults of REVIEW-7b5 are tests here: two drivers, a stop although
nothing may be stopped (there is no such step), a hung ssh, one failed call,
and a lost terminal.

    python3 -B -m unittest discover -s tools/lab -p 'test_guestgate_runner.py' -v
"""
from pathlib import Path
import atexit
import fcntl
import functools
import hashlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402
import guestgate_hosts as hosts  # noqa: E402
import test_nfs7_tools as nfs7  # noqa: E402

RUN = fx.RUN
SCRIPT = HERE / 'guestgate.sh'

TCSH = os.environ.get('HFS_TCSH') or shutil.which('tcsh')
NO_TCSH = 'NO TCSH HERE: f3\'s login shell was not used (install tcsh, or set HFS_TCSH)'
if not TCSH:
    print('\n*** %s ***' % NO_TCSH, file=sys.stderr)


@functools.cache
def rig():
    """internal/nodemount's test binary: the real Manager on its fake guest."""
    go = shutil.which('go') or '/usr/local/go/bin/go'
    if not Path(go).exists():
        raise unittest.SkipTest('NO GO HERE: G8 was not tested with the real nodemount')
    d = tempfile.mkdtemp(prefix='guestgate-rig-')
    atexit.register(shutil.rmtree, d, True)
    subprocess.run([go, 'test', '-c', '-o', d + '/nodemount.test', './internal/nodemount'], cwd=HERE.parent.parent, check=True)
    return d + '/nodemount.test'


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
    RIG = False  # the class needs nodemount
    script = SCRIPT

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='guestgate-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.addCleanup(self.reap)
        self.e = self.t / 'e'
        hosts.install(self.t, rig() if self.RIG else None)
        self.marker = self.t / 'f3/var/tmp/hfs-nfs7-PINNED'
        (self.t / 'f3.txt').write_text(F3_TXT)
        for name in ('homelabfs', 'mount'):
            self.binary(name)
        values = dict(fx.VALUES, HOMELABFS_SHA256=nfs7.sha(self.t / 'homelabfs'))
        self.list = self.t / 'list.json'
        self.list.write_text(json.dumps({'placeholders': [{'name': k, 'value': v, 'from': 'test'} for k, v in values.items()]}))
        # HOME: fence-owed.sh's lock of its own, as GUESTGATE_LOCK (vc5).
        self.env = dict(os.environ, T=str(self.t), HOME=str(self.t), F3_SHELL=TCSH or '', PATH='%s:%s' % (self.t / 'bin', os.environ['PATH']), HFS_NFS7_POLL='1',
                        PYTHONPYCACHEPREFIX=str(self.t / 'pyc'), GUESTGATE_LOCK=str(self.t / 'lock'), GUESTGATE_PLACEHOLDERS=str(self.list), GUESTGATE_RETRY_S='1')

    def binary(self, name, commit=fx.VALUES['HOMELABFS_COMMIT'], modified='false'):
        """The build information as go writes it into a binary."""
        (self.t / name).write_text('%s\nbuild\tGOARCH=amd64\nbuild\tvcs.revision=%s\nbuild\tvcs.modified=%s\n' % (name, commit, modified))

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
        return ['bash', str(self.script), action, '--run', RUN, '--evidence', str(self.e), *args]

    def do(self, action, *args, timeout=240, **env):
        return subprocess.run(self.argv(action, *args), text=True, capture_output=True, timeout=timeout, env=dict(self.env, **env), stdin=subprocess.DEVNULL)

    def start(self, *args):
        p = subprocess.Popen(self.argv(*args), env=self.env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                             text=True, start_new_session=True)
        self.addCleanup(p.stdout.close)
        self.addCleanup(p.wait)
        return p

    def plan(self):
        p = self.do('plan', '--bin', str(self.t / 'homelabfs'), '--mount-bin', str(self.t / 'mount'))
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)

    def prepared(self):
        self.plan()
        p = self.do('prepare', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        (self.t / 'calls').unlink()

    def smoke(self):
        """G1 has passed: the condition for every other gate."""
        for n in range(1, ev.TABLE['G1'][0][1] + 1):
            fx.attempt(self.e, 'G1', 'mount', n)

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
        if 'G1' not in gates:
            self.smoke()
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

    def test_g9_g10(self):
        self.passes('G9', 'G10')

    def test_cleanup_after_gates_that_passed(self):
        """B8: the volumes of passed attempts are gone; that is no failure."""
        self.passes('G1', 'G2')
        self.assertFalse(list((self.t / 'f3' / hosts.RUNDIR).glob('g*')))
        for _ in range(2):
            p = self.do('cleanup', '--apply')
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
            self.assertIn('RESULT PASS cleanup', p.stdout)

    def test_a_daemon_that_ends_badly_at_a_stop(self):
        """Review 2, C1: at a restart, and at the last stop of an attempt."""
        self.prepared()
        self.tell('exit', '2')
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('VERDICT G1 mount-01 FAIL', p.stdout)
        self.assertIn('stop.txt: the daemon ended with exit status 2', p.stdout)
        (self.t / 'exit').unlink()
        shutil.rmtree(self.e / 'G1')
        (self.e / 'journal').write_text(re.sub('.* attempt .*\n', '', (self.e / 'journal').read_text()))
        self.smoke()
        self.tell('exit', '2')
        p = self.do('run', '--gate', 'G9', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('restart.txt: the daemon ended with exit status 2', p.stdout)

    def test_an_action_that_came_after_the_workload_is_no_test(self):
        """B6, the reviewer's probe: one status call hangs, the writer ends in
        the meantime, and only then the daemon is killed."""
        self.prepared()
        self.smoke()
        for n in range(1, 5):
            fx.attempt(self.e, 'G3', 'kill', n)
        self.tell('faults', 'status 1 hang')
        p = self.do('run', '--gate', 'G3', '--apply', GUESTGATE_LOOK_S='14')
        self.assertIn('VERDICT G3 kill-05 INCONCLUSIVE', p.stdout, p.stderr)
        self.assertIn('both are needed', p.stdout)
        self.assertIn('VERDICT G3 kill-06 PASS', p.stdout)

    def test_a_lost_start_after_the_kill_is_repeated(self):
        self.prepared()
        self.smoke()
        for n in range(1, 5):
            fx.attempt(self.e, 'G3', 'kill', n)
        self.tell('faults', 'start-again 1 fail')
        p = self.do('run', '--gate', 'G3', '--apply')
        self.assertIn('VERDICT G3 kill-05 INCONCLUSIVE', p.stdout, p.stderr)
        self.assertIn('no daemon while mounted', p.stdout)
        self.assertIn('RESULT G3 PASS (1 inconclusive attempt', p.stdout)
        self.assertEqual(p.returncode, 0, p.stdout)

    def test_g7_without_its_positive_control(self):
        """B5: an audit log that does not get our own record shows nothing."""
        self.prepared()
        self.smoke()
        self.tell('no-audit', '1')
        p = self.do('run', '--gate', 'G7', '--apply')
        self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
        self.assertIn('positive control', p.stdout)

    def test_g7_a_denial_in_the_log(self):
        self.prepared()
        self.smoke()
        with open(self.t / 'audit.log', 'a') as f:
            f.write('type=AVC msg=audit(%d.123:100): avc:  denied  { read } for  pid=5 comm="cat" name="x" scontext=system_u:system_r:container_t:s0:c1,c2 '
                    'tcontext=system_u:object_r:nfs_t:s0 tclass=file permissive=0\n' % (time.time() + 300))
        p = self.do('run', '--gate', 'G7', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('1 SELinux denials', p.stdout)


class FillReview(Driver):
    """The review of the fill: F1, F2 and F3 through the driver, and its smaller points."""

    def when(self, call, act):
        """ACT as soon as the driver makes the first remote call that matches CALL."""
        def look():
            end = time.time() + 120
            while time.time() < end:
                if any(re.match(call, c) for c in self.calls()):
                    return act()
                time.sleep(0.01)
        threading.Thread(target=look, daemon=True).start()

    def test_f1_the_daemon_dies_before_the_stop(self):
        self.prepared()
        self.when('rocky umount', lambda: self.tell('up', '0'))
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('VERDICT G1 mount-01 FAIL', p.stdout)
        self.assertRegex(p.stdout, 'RESULT G1 FAIL')
        self.assertRegex((self.e / 'G1/mount-01/stop.txt').read_text(), '(?m)^ENDED BY ITSELF life=1 status=2 ready=yes$')

    def test_f1_found_by_the_run_after_a_killed_driver(self):
        """The attempt was cut off, but what its daemon did is not lost."""
        self.prepared()
        self.tell('slow', '1')
        self.start('run', '--gate', 'G1', '--apply')
        self.wait_for(lambda: any(c.startswith('rocky workload') for c in self.calls()))
        self.reap()
        (self.t / 'slow').unlink()
        self.tell('mounts', '')
        self.tell('up', '0')
        self.wait_for(lambda: 'another driver' not in (p := self.do('run', '--gate', 'G1', '--apply')).stdout or time.sleep(0.5), 60)
        self.assertIn('RESULT G1 FAIL', (self.e / 'guestgate.log').read_text())
        self.assertIn('ENDED BY ITSELF', (self.e / 'G1/mount-01/stop.txt').read_text())

    def test_f2_no_answer_is_repeated(self):
        self.prepared()
        self.smoke()
        fx.attempt(self.e, 'G10', 'revoked', 1)
        for n in (1, 2):
            fx.attempt(self.e, 'G10', 'stopped', n)
        self.tell('faults', 'start-again 1 fail')
        p = self.do('run', '--gate', 'G10', '--apply')
        self.assertIn('VERDICT G10 revoked-02 INCONCLUSIVE', p.stdout, p.stderr)
        self.assertRegex((self.e / 'G10/revoked-02/server.txt').read_text(), r'(?m)^NO ANSWER rc=255$')
        self.assertIn('RESULT G10 PASS (1 inconclusive attempt)', p.stdout)

    def test_f2_an_answer_that_says_no_is_a_failure(self):
        self.prepared()
        self.smoke()
        for word, gate in (('start', 'G2'), ('mount', 'G6')):
            with self.subTest(word):
                self.tell('faults', word + ' 1 no')
                p = self.do('run', '--gate', gate, '--apply')
                self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
                self.assertIn('RESULT %s FAIL' % gate, p.stdout)
        mounts = self.t / 'mounts'
        self.assertEqual(mounts.read_text().split() if mounts.exists() else [], [])

    def clone(self):
        """A checkout of the tools that a merge can change; SCRIPT for self.do."""
        repo = self.t / 'repo'
        shutil.copytree(HERE, repo / 'tools/lab', ignore=shutil.ignore_patterns('__pycache__'))
        (repo / 'docs/lab').mkdir(parents=True)
        shutil.copy(HERE.parent.parent / 'docs/lab/rocky-known_hosts', repo / 'docs/lab')
        self.script = repo / 'tools/lab/guestgate.sh'
        return repo / 'tools/lab'

    def test_f3_a_change_of_the_checkout_during_the_run_does_nothing(self):
        lab = self.clone()
        self.prepared()

        def merge():
            for f in ('guestgate-rocky.sh', 'guestgate-f3.sh', 'nfs7-serve.sh', 'nfs7-client.sh', 'nfs7-rocky.sh', 'nfs7-window.sh'):
                p = lab / f
                p.write_text(p.read_text().replace('main "$@"\n', 'echo not reviewed\nmain "$@"\n'))
            (lab / 'guestgate_eval.py').write_text('raise SystemExit("not reviewed")\n')
            (lab.parent.parent / 'docs/lab/rocky-known_hosts').write_text('')
        self.when('rocky workload', merge)
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        for args in (('status',), ('check',), ('cleanup', '--apply')):
            p = self.do(*args)
            self.assertEqual(p.returncode, 0, args[0] + p.stdout + p.stderr)
        self.assertIn('RESULT PASS cleanup', p.stdout)
        sent = {f.name for f in self.t.glob('parsed-*')}
        text = lambda name, plan: ((self.e / 'reviewed/tools/lab' if plan else lab) / name).read_text()
        for base, add in (('nfs7-client.sh', 'guestgate-rocky.sh'), ('nfs7-serve.sh', 'guestgate-f3.sh')):
            for plan in (True, False):
                both = ''.join(text(base, plan).splitlines(True)[:-1]) + text(add, plan)
                self.assertEqual('parsed-' + hashlib.sha256(both.encode()).hexdigest() in sent, plan, (base, plan))
                self.assertEqual('parsed-' + hashlib.sha256(text(base, plan).encode()).hexdigest() in sent, plan, (base, plan))

    def test_f3_a_changed_copy_is_never_sent(self):
        """Each call compares: a tool of the copy that changes during the run is not
        sent, and the attempt ends in order."""
        self.prepared()
        tool = self.e / 'reviewed/tools/lab/guestgate-rocky.sh'
        good = tool.read_text()
        self.when('rocky workload', lambda: tool.write_text(good.replace('gate_main "$@"\n', 'echo not reviewed\ngate_main "$@"\n')))
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertNotIn(p.returncode, (0, 1), p.stdout + p.stderr)
        self.assertIn('guestgate-rocky.sh is not as in the plan', (self.e / 'guestgate.log').read_text())
        joined = ''.join((HERE / 'nfs7-client.sh').read_text().splitlines(True)[:-1]) + tool.read_text()
        self.assertFalse((self.t / ('parsed-' + hashlib.sha256(joined.encode()).hexdigest())).exists())
        n = len(self.calls())
        for args in (('run', '--gate', 'G1', '--apply'), ('cleanup', '--apply'), ('check',)):
            self.assertEqual(self.do(*args).returncode, 2, args)
        self.assertEqual(len(self.calls()), n)
        tool.write_text(good)
        self.assertEqual(self.do('cleanup', '--apply').returncode, 0)

    def test_f3_the_copy_is_in_the_plan_and_runs_by_itself(self):
        self.plan()
        arts = json.loads((self.e / 'plan.json').read_text())['artifacts']
        copied = {str(p.relative_to(self.e / 'reviewed')): nfs7.sha(p) for p in (self.e / 'reviewed').rglob('*') if p.is_file()}
        self.assertEqual(set(arts) - {'homelabfs', 'guestgate-mount'}, {Path(p).name for p in copied})
        for path, sha in copied.items():
            self.assertEqual(arts[Path(path).name], sha, path)
        # Without --evidence it knows its own run.
        p = subprocess.run(['bash', str(self.e / 'reviewed/tools/lab/guestgate.sh'), 'check', '--run', RUN], env=self.env, capture_output=True, text=True, stdin=subprocess.DEVNULL)
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, 'PASS check'), p.stderr)
        for f in ('rocky-known_hosts', 'guestgate_eval.py', 'guestgate.sh'):
            path = next(self.e / 'reviewed' / c for c in copied if c.endswith('/' + f))
            good = path.read_text()
            path.write_text(good + '\n')
            p = self.do('check')
            self.assertEqual(p.returncode, 2, f + p.stdout)
            self.assertIn(f, p.stderr)
            path.write_text(good)

    def test_the_daemons_logs_are_fetched_before_its_volume_goes(self):
        self.prepared()
        self.tell('faults', 'logs 6 fail')  # no answer to the first attempt's, nor when it is asked again
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        removed = [c for c in self.calls() if c.startswith('f3 cleanup')]
        self.assertEqual([re.search('mount-..', c)[0] for c in removed], ['mount-02', 'mount-03'])
        self.assertIn('volume g1-mount-01 is kept', p.stdout)
        log = (self.e / 'G1/mount-02/daemon.log').read_text()
        self.assertRegex(log, r'LOGS END\n$')
        self.assertIn('daemon.log', (self.e / 'G1/mount-02/SHA256SUMS').read_text())
        # Cleanup asks again.
        self.assertEqual(self.do('cleanup', '--apply').returncode, 0)
        self.assertRegex((self.e / 'logs/g1-mount-01.log').read_text(), r'LOGS END\n$')
        self.assertFalse(list((self.t / 'f3' / hosts.RUNDIR).glob('g1-*')))

    def test_the_image_of_g7_is_there_and_as_it_was_seen(self):
        self.plan()
        self.assertEqual(self.do('check').returncode, 0)
        good = json.loads((self.t / 'image.json').read_text())
        for change in ({'Entrypoint': ['/bin/x']}, {'Cmd': ['sh']}, {'User': '1000'}, {'Volumes': {'/data': {}}}):
            self.tell('image.json', json.dumps([dict(good[0], Config=dict(good[0]['Config'], **change))]))
            p = self.do('check')
            self.assertEqual(p.returncode, 1, p.stdout)
            self.assertIn('G7_IMAGE', p.stdout)
        (self.t / 'image.json').unlink()
        p = self.do('prepare', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('G7_IMAGE', p.stdout)
        # pin-check only looks.
        self.assertFalse([c for c in self.calls() if '--apply' in c and 'pin-check' not in c])

    def test_check_after_prepare_and_the_disk_before_each_attempt(self):
        self.prepared()
        self.assertEqual(self.do('check').returncode, 0)
        self.tell('df', '8388607')
        p = self.do('check')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('8 GiB', p.stdout)
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
        self.assertFalse((self.e / 'G1').exists())
        (self.t / 'df').unlink()
        self.tell('no-switch', '1')
        self.assertIn('switch', self.do('check').stdout)
        (self.t / 'no-switch').unlink()
        (self.t / 'jail').unlink()
        p = self.do('check')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('jail', p.stdout)

    def test_the_result_line_names_a_stop_for_memory(self):
        self.prepared()
        self.tell('rss', '592896')
        self.tell('slow', '1')
        self.when('f3 fail', lambda: self.tell('rss', '300000'))
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertIn('RESULT G1 PASS (1 inconclusive attempt; stopped for memory: mount-01)', p.stdout, p.stderr)


class Nodemount(Driver):
    """G8 clean and killed with the real nodemount Manager."""
    RIG = True

    def good(self, **have):
        """Good evidence of every attempt of G8, or only of so many of a case."""
        self.prepared()
        self.smoke()
        for case, runs, _ in ev.TABLE['G8']:
            for n in range(1, have.get(case, runs) + 1):
                fx.attempt(self.e, 'G8', case, n)

    def test_clean_then_killed(self):
        """B3: killed starts again with attempt 01 after clean ended with 20."""
        self.good(open=2, clean=19, killed=0)
        run = subprocess.Popen(self.argv('run', '--gate', 'G8', '--apply'), env=self.env, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT)
        self.addCleanup(run.wait)
        log = lambda: (self.e / 'guestgate.log').read_text()
        self.wait_for(lambda: 'VERDICT G8 killed-02' in log() or run.poll() is not None, 200)
        self.do('stop')
        run.wait(120)
        for name in ('open-03', 'clean-20', 'killed-01', 'killed-02'):
            self.assertIn('VERDICT G8 %s PASS' % name, log())
        self.assertFalse((self.t / 'bad-script').exists())
        self.assertNotIn('PINNED', log())

    def test_a_stage_that_never_began_does_not_pin(self):
        """B4: nodemount answers no-record to the umount; Rocky has no mount."""
        self.good(clean=19)
        self.tell('faults', 'nm 1 fail')
        p = self.do('run', '--gate', 'G8', '--apply')
        self.assertIn('VERDICT G8 clean-20 INCONCLUSIVE', p.stdout, p.stderr)
        self.assertIn('no-record', (self.e / 'G8/clean-20/nm.txt').read_text())
        self.assertIn('VERDICT G8 clean-21 PASS', p.stdout)
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertFalse(self.marker.exists() or (self.e / 'PINNED.md').exists())
        for v in ('g8-clean', 'g8-killed'):
            self.assertTrue([c for c in self.calls() if c.startswith('f3 cleanup') and v in c])

    def test_a_killed_driver_and_a_umount_by_hand(self):
        """The run sheet: a plain umount, then run goes on with a newer stage."""
        self.good(clean=18, killed=20)
        table = lambda: json.loads((self.t / 'guest.json').read_text()).get('Table')
        self.start('run', '--gate', 'G8', '--apply')
        self.wait_for(lambda: (self.t / 'guest.json').exists() and table(), 60)
        self.reap()
        self.wait_for(lambda: self.do('run', '--gate', 'G8', '--apply').returncode == 4, 60)
        j = json.loads((self.t / 'guest.json').read_text())
        self.assertEqual([e['Target'][-15:] for e in j['Table']], ['nm/g8-clean/mnt'])
        self.tell('guest.json', json.dumps(dict(j, Table=[])))
        self.tell('faults', 'nm 1 fail')  # its record is not closed: no repeat is used up
        p = self.do('run', '--gate', 'G8', '--apply')
        self.assertEqual(p.returncode, 4, p.stdout)
        self.assertFalse((self.e / 'G8/clean-20').exists())
        p = self.do('run', '--gate', 'G8', '--apply')
        self.assertIn('clean-19 was cut off', p.stdout)
        self.assertIn('VERDICT G8 clean-20 PASS', p.stdout, p.stderr)
        self.assertIn('VERDICT G8 clean-21 PASS', p.stdout)

    def test_a_mount_that_stays_pins(self):
        self.good(clean=19)
        self.tell('nm-busy', '1')
        p = self.do('run', '--gate', 'G8', '--apply')
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        self.assertTrue(self.marker.exists())
        self.assertEqual(self.do('cleanup', '--apply').returncode, 3)
        self.assertFalse([c for c in self.calls() if c.startswith('f3 stop') and 'g8-clean' in c and '--restart' not in c])
        # The person of the run sheet has unmounted it.
        j = json.loads((self.t / 'guest.json').read_text())
        self.assertEqual([e['Target'][-15:] for e in j['Table']], ['nm/g8-clean/mnt'])
        self.tell('guest.json', json.dumps(dict(j, Table=[])))
        self.assertEqual(self.do('cleanup', '--apply').returncode, 0)
        self.assertFalse(self.marker.exists())


class Order(Driver):
    def test_the_server_stops_only_after_the_mounts_are_gone(self):
        self.prepared()
        self.smoke()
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
        """Review 2, C2: and its end never reads as a pass."""
        self.plan()
        for args in (('prepare',), ('run', '--gate', 'G1'), ('run', '--gate', 'all'), ('cleanup',)):
            self.dry(*args)
        self.assertFalse([c for c in self.calls() if '--apply' in c or 'cat >' in c])
        self.assertFalse((self.e / 'G1').exists() or (self.e / 'journal').exists())
        self.assertEqual(self.do('prepare', '--apply').returncode, 0)
        self.dry('cleanup')
        self.assertTrue((self.t / 'jail').exists())

    def dry(self, *args):
        p = self.do(*args)
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT DRY RUN %s: nothing was changed or tested' % ' '.join(a for a in args if a != '--gate'))
        self.assertNotRegex(p.stdout, 'RESULT .*PASS')

    def test_a_dry_run_that_finds_a_fault_keeps_its_code(self):
        self.plan()
        self.tell('f3.txt', F3_TXT.replace('Yes [1]  Running (6387)', 'Yes [1]  Stopped'))
        p = self.do('prepare')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('Rocky does not run', p.stdout)
        self.assertTrue(p.stdout.splitlines()[-1].startswith('RESULT DRY RUN prepare'), p.stdout)

    def test_nothing_can_stop_or_start_rocky(self):
        text = SCRIPT.read_text() + (HERE / 'guestgate-f3.sh').read_text() + (HERE / 'guestgate-rocky.sh').read_text()
        code = '\n'.join(l for l in text.splitlines() if not l.lstrip().startswith('#'))
        self.assertNotRegex(code, r'vms\.sh|\bvm (stop|start|poweroff|reset)|shutdown|reboot|poweroff|umount -[fl]')
        for fn in ('rocky_stop', 'rocky_start', 'w1b', 'w2', 'w3', 'rollback_all', 'act'):
            p = subprocess.run(['bash', '-c', '. "$1"; %s x' % fn, 'test', str(SCRIPT)], capture_output=True, text=True, env=self.env)
            self.assertEqual((p.returncode, 'never stops or starts a VM' in p.stderr), (2, True), fn + p.stdout + p.stderr)
        self.assertEqual(self.calls(), [])

    def test_no_gate_before_the_smoke_case(self):
        """A binary that the window did not run: G1 first, and only a pass."""
        self.prepared()
        for n in (1, 2):
            fx.attempt(self.e, 'G1', 'mount', n)
        for gate in ('G2', 'G10'):
            p = self.do('run', '--gate', gate, '--apply')
            self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
            self.assertIn('G1', p.stdout)
        self.assertEqual(self.calls(), [])
        (self.e / 'G1/mount-02/umount.txt').write_text('FAIL umount\n')
        fx.seal(self.e / 'G1/mount-02')
        p = self.do('run', '--gate', 'all', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertFalse((self.e / 'G2').exists())

    def test_a_failed_attempt_is_final_and_its_volume_stays(self):
        self.prepared()
        self.smoke()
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
        self.marker.write_text('PINNED run %s since 2027-01-01T00:00:00Z\n' % RUN)
        self.refused('x', 'x', 'mount from the server is left')

    def test_a_mount_table_that_cannot_be_read(self):
        self.prepared()
        self.tell('unread', '1')
        self.refused('x', 'x', 'mount from the server is left')
        self.assertEqual(self.do('cleanup', '--apply').returncode, 3)

    @unittest.skipUnless(TCSH, NO_TCSH)
    def test_every_line_for_f3_in_its_login_shell(self):
        """B1: check, admission, prepare, a gate and cleanup through tcsh."""
        self.plan()
        for args in (('check',), ('prepare', '--apply'), ('run', '--gate', 'G1', '--apply'), ('check',), ('cleanup', '--apply')):
            p = self.do(*args)
            self.assertEqual(p.returncode, 0, args[0] + p.stdout + p.stderr)
            self.assertNotRegex(p.stdout + p.stderr, 'Expression Syntax|Command not found|Ambiguous|Undefined variable')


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

    def test_another_build_or_another_commit(self):
        def refused(name, why, **build):
            shutil.rmtree(self.e, True)
            self.binary(name, **build)
            p = self.do('plan', '--bin', str(self.t / 'homelabfs'), '--mount-bin', str(self.t / 'mount'))
            self.assertEqual(p.returncode, 2, p.stdout)
            self.assertIn(why, p.stderr)
            self.binary(name)
        refused('homelabfs', 'HOMELABFS_SHA256', commit='1' * 40)
        for build in ({'commit': '1' * 40}, {'modified': 'true'}):
            refused('mount', 'HOMELABFS_COMMIT', **build)
        # The hash fits, but the build carries no commit (-buildvcs=false).
        self.tell('homelabfs', 'no build information')
        j = json.loads(self.list.read_text())
        next(e for e in j['placeholders'] if e['name'] == 'HOMELABFS_SHA256')['value'] = nfs7.sha(self.t / 'homelabfs')
        self.list.write_text(json.dumps(j))
        p = self.do('plan', '--bin', str(self.t / 'homelabfs'), '--mount-bin', str(self.t / 'mount'))
        self.assertEqual(p.returncode, 2)
        self.assertIn('HOMELABFS_COMMIT', p.stderr)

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
        self.assertLess(time.time() - t, 140)  # without that limit the call alone takes 150 s
        # The first umount gave no answer: that attempt cannot pass; settle took
        # the mount down, and the gate went on with a repeat.
        self.assertIn('VERDICT G1 mount-01 INCONCLUSIVE', p.stdout)
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertEqual(len(list((self.e / 'G1').iterdir())), 4)

    def test_3_a_workload_whose_ssh_hangs(self):
        """The watchdog fails the volume, then the daemon, then gives up on the
        workload: bounded, and the mount counts as pinned."""
        self.plan()
        self.tell('faults', 'workload 1 hang')
        self.tell('up', '1')
        body = """. "$1"; RUN=%s E="$T/e" G=G2 CASE=ids NN=01 STEP=G2/ids-01 APPLY=1 AF=(--apply) VOL=g2-ids-01
D=$E/$STEP; mkdir -p "$D"; wl ids 4 3 a '' -- ids; echo "rc=$? why=$WHY acts=${ACTS[*]}" """ % RUN
        t = time.time()
        p = subprocess.run(['bash', '-c', body, 'test', str(self.e / 'reviewed/tools/lab/guestgate.sh')], text=True, capture_output=True, timeout=90, stdin=subprocess.DEVNULL,
                           env=dict(self.env, HFS_NFS_WATCHDOG='3', HFS_NFS_WATCHDOG_GRACE='1'))
        self.addCleanup(subprocess.run, ['pkill', '-f', str(self.t / 'bin')])
        self.assertLess(time.time() - t, 60)
        self.assertIn('rc=3 why=ids does not end; its mount is kept', p.stdout, p.stderr)
        self.assertEqual([c.split()[1] for c in self.calls() if re.match('f3 (fail|hung|stop)', c)][:1], ['fail'])

    def test_a_stop_for_memory_stays_one_when_the_daemon_then_hangs(self):
        self.plan()
        self.tell('faults', 'workload 1 hang')
        self.tell('up', '1')
        self.tell('rss', '592896')
        self.tell('silent', '1')
        body = """. "$1"; RUN=%s E="$T/e" G=G4 CASE=journal NN=01 STEP=G4/journal-01 APPLY=1 AF=(--apply) VOL=g4-journal-01
D=$E/$STEP; mkdir -p "$D"; wl fill 4 3 a '' -- fill --kind journal; echo "why=$WHY acts=${ACTS[*]}" """ % RUN
        p = subprocess.run(['bash', '-c', body, 'test', str(self.e / 'reviewed/tools/lab/guestgate.sh')], text=True, capture_output=True, timeout=90, stdin=subprocess.DEVNULL,
                           env=dict(self.env, HFS_NFS_WATCHDOG='3', HFS_NFS_WATCHDOG_GRACE='1'))
        self.addCleanup(subprocess.run, ['pkill', '-f', str(self.t / 'bin')])
        self.assertIn('acts=fill=phase-c', p.stdout, p.stderr)
        self.assertIn('f3 hung', '\n'.join(self.calls()))  # it did hang, and the log says so
        self.assertIn('hung', (self.e / 'watchdog.log').read_text())

    def test_4_one_failed_read_is_read_again_and_three_end_it(self):
        self.prepared()
        self.smoke()
        self.tell('faults', 'SNAPSHOT 2 fail\npin-check 1 fail\nfacts 2 fail')
        p = self.do('run', '--gate', 'G2', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout)
        self.tell('faults', 'SNAPSHOT 3 fail')
        p = self.do('run', '--gate', 'G6', '--apply')
        self.assertEqual(p.returncode, 4, p.stdout)
        self.assertIn('f3 was not read', p.stdout)

    def test_4_a_failed_changing_call_is_not_repeated(self):
        self.prepared()
        self.smoke()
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
                self.smoke()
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
        self.smoke()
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
        self.smoke()
        self.tell('slow', '1')
        run = self.start('run', '--gate', 'G2', '--apply')
        self.running()
        os.kill(int(re.findall(r' pid (\d+) ', (self.t / 'lock').read_text())[-1]), signal.SIGTERM)
        self.assertEqual(run.wait(60), 4)
        self.assertIn('VERDICT G2 ids-01 PASS', (self.e / 'guestgate.log').read_text())
        self.assertEqual([p.name for p in self.e.glob('G2/*')], ['ids-01'])

    def test_a_killed_driver_leaves_an_open_attempt_that_never_passes(self):
        self.prepared()
        self.smoke()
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
        # Its daemon still runs: the next run stops that one, and no other.
        self.assertEqual((self.t / 'up').read_text(), '1')
        self.marker.unlink()  # cleanup above found the mount and wrote it
        p = self.do('run', '--gate', 'G2', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('ids-01 was cut off', p.stdout)
        self.assertIn('ids-01', json.dumps(json.loads(subprocess.run([sys.executable, '-B', str(HERE / 'guestgate_eval.py'), 'evaluate', str(self.e), '--gate', 'G2', '--json'],
                                                                     capture_output=True, text=True).stdout)))


class OneLock(Driver):
    """vc5: besides its own lock, a gate that changes something takes the one
    lock of fence-owed.sh, which NFS7 windows, fence and power cut runs take."""

    def setUp(self):
        super().setUp()
        home = self.t / 'home'
        home.mkdir()
        self.env['HOME'] = str(home)
        self.lock = home / '.hfs-fence.lock'

    def hold(self):
        self.lock.write_text('pid 1, fence-20261224-r1 window since x, log /x/e/driver.log\n')
        f = open(self.lock)
        fcntl.flock(f, fcntl.LOCK_EX)
        self.addCleanup(f.close)

    def test_a_fence_run_keeps_a_gate_out(self):
        self.plan()
        self.hold()
        self.assertNotIn('another driver', self.do('prepare').stdout)  # a dry run takes none
        (self.t / 'calls').unlink()
        p = self.do('prepare', '--apply')
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertIn('another driver holds %s: pid 1, fence-20261224-r1 window' % self.lock, p.stdout)
        self.assertEqual(self.calls(), [])

    def test_its_line_and_a_cleanup_while_it_is_held(self):
        self.prepared()
        # Round 2 of the review of vc5-zc5: a prepare that passed leaves its jail
        # and its staging, so its line owes the cleanup; that cleanup ends it.
        self.assertRegex(self.lock.read_text().splitlines()[0], r'^pid \d+, %s gate-prepare since \S+, log %s/guestgate\.log$' % (RUN, re.escape(str(self.e))))
        p = self.do('cleanup', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertRegex(self.lock.read_text().splitlines()[0], r'^pid \d+, %s gate-cleanup since \S+, owes nothing, log %s/guestgate\.log$' % (RUN, re.escape(str(self.e))))
        (self.t / 'calls').unlink(missing_ok=True)
        self.hold()
        p = self.do('cleanup', '--apply')
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertIn('another driver holds %s' % self.lock, p.stdout)
        self.assertEqual(self.calls(), [])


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
        # B2: the mount ended by itself; the marker that the attempt left on f3 is
        # not a mount. Cleanup goes through, and can run again.
        self.assertTrue(self.marker.exists())
        (self.t / 'busy').unlink()
        self.tell('mounts', '')
        self.tell('unread', '1')
        self.assertEqual(self.do('cleanup', '--apply').returncode, 3)
        (self.t / 'unread').unlink()
        for _ in range(2):
            p = self.do('cleanup', '--apply')
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)

    def test_a_dry_run_on_a_pinned_host_names_the_mount(self):
        """Review 3, D1: its end is not that of a normal dry run."""
        self.plan()
        mount = '/%s/mnt-a' % hosts.RUNDIR

        def ends(why, *args):
            p = self.do(*args)
            self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
            self.assertRegex(p.stdout.splitlines()[-1], '^RESULT DRY RUN %s: .*%s' % (' '.join(a for a in args if a != '--gate'), why))
        self.tell('mounts', 'a')
        ends('PINNED.*' + mount, 'prepare')
        self.tell('mounts', '')
        self.assertEqual(self.do('prepare', '--apply').returncode, 0)
        self.tell('mounts', 'a')
        ends('PINNED.*' + mount, 'run', '--gate', 'G1')
        ends('PINNED.*' + mount, 'cleanup')
        self.assertFalse(self.marker.exists() or (self.e / 'PINNED.md').exists())
        self.tell('unread', '1')
        ends('not read', 'cleanup')
        (self.t / 'unread').unlink()
        self.tell('mounts', '')
        self.marker.write_text('PINNED run %s since 2027-01-01T00:00:00Z\n' % RUN)
        ends('marker', 'run', '--gate', 'G1')

    def test_the_marker_of_another_run_stays(self):
        self.prepared()
        self.marker.write_text('PINNED run nfs7-20261223-r8 since 2026-12-23T00:00:00Z\n')
        p = self.do('cleanup', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('another run', p.stdout)
        self.assertTrue(self.marker.exists())
        self.assertFalse([c for c in self.calls() if ' rollback ' in c])

    def test_cleanup_without_the_journal(self):
        """Review 2, C2: another clone has the plan, but not the journal."""
        self.prepared()
        mine, self.e = self.e, self.t / 'other'
        self.e.mkdir()
        for n in ('plan.json', 'plan.sha256', 'homelabfs.bin', 'guestgate-mount.bin'):
            shutil.copy(mine / n, self.e / n)
        shutil.copytree(mine / 'reviewed', self.e / 'reviewed')
        p = self.do('cleanup', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertNotIn('RESULT PASS', p.stdout)
        self.assertRegex(p.stdout.splitlines()[-1], 'RESULT STOP cleanup: .*jail hfsnfs7.*nothing to undo')
        for what in ('connection hfsnfs', 'table inet hfsnfs7', 'holder 4242'):
            self.assertIn(what, p.stdout)
        other, self.e = self.e, mine
        p = self.do('cleanup', '--apply')
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1][:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)
        self.e = other
        p = self.do('cleanup', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertRegex(p.stdout.splitlines()[-1], '^RESULT NOTHING TO UNDO cleanup: ')

    def test_cleanup_passes_only_for_what_it_saw(self):
        self.prepared()
        self.tell('jail-stays', '1')  # the rollback says that it is done
        p = self.do('cleanup', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertRegex(p.stdout.splitlines()[-1], 'RESULT STOP cleanup: .*jail hfsnfs7')
        (self.t / 'jail-stays').unlink()
        self.tell('faults', 'left 3 fail')
        p = self.do('cleanup', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertRegex(p.stdout.splitlines()[-1], 'RESULT STOP cleanup: .*not read')
        p = self.do('cleanup', '--apply')
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1][:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)

    def test_cleanup_removes_only_this_runs_pods(self):
        self.prepared()
        self.tell('pods', 'hfs-gate-a %s\nhfs-gate-b other\nweb x\n' % RUN)
        self.assertEqual(self.do('cleanup', '--apply').returncode, 0)
        self.assertEqual((self.t / 'pods').read_text(), 'hfs-gate-b other\nweb x\n')
        order = [c.split()[1] for c in self.calls() if re.match('rocky (pods-rm|ns-down)', c)]
        self.assertEqual(order, ['pods-rm', 'ns-down'])

    def test_a_pod_that_still_runs_stays_and_shows(self):
        self.prepared()
        self.tell('pods', 'hfs-gate-a %s\n' % RUN)
        self.tell('pod-busy', '1')
        self.assertEqual(self.do('cleanup', '--apply').returncode, 1)
        self.assertNotRegex((self.t / 'podman.log').read_text(), ' (-f|--force)\\b')

    def test_a_failed_prepare_is_undone(self):
        self.plan()
        self.tell('faults', 'prep-net 1 fail')
        p = self.do('prepare', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('Rocky runs as before', p.stdout)
        self.assertEqual(self.do('cleanup', '--apply').returncode, 0)
        undone = [c.split()[1] for c in self.calls() if ' rollback ' in c]
        self.assertEqual(len(undone), 2)


PS_OF_THIS_TEST = r"""#!/bin/sh
# ps -ax: only the processes with this test's FAKE in their environment. Every
# other call is the rig's own ps, which knows the proof before a signal (jid).
[ "$1" = -ax ] || exec "${0%/*}/ps-of-the-rig" "$@"
[ ! -e "$FAKE/ax-fails" ] || exit 1
/bin/ps -ax -o pid= | while read -r pid; do
	tr '\0' '\n' 2>/dev/null <"/proc/$pid/environ" | grep -qxF "FAKE=$FAKE" || continue
	/bin/ps -ww -p "$pid" -o command=
done
exit 0
"""


class NamesOnF3(unittest.TestCase):
    """On f3 guestgate-f3.sh is joined onto nfs7-serve.sh, and canary-watch.sh calls nfs7-serve.sh as a process.
    The static test of the driver's chain (test_canary_watchsteps, names set twice) does not see these three."""

    AGAIN = {  # a name of nfs7-serve.sh that guestgate-f3.sh sets again, each with its reason
        'READY_S': "the gate's start waits 100 s for the ready line; the proof's window from launched.since follows it",
        'LOGICAL': "the journal's limit of the gate's volume, from JOURNAL_LOGICAL",
    }

    def test_the_joined_file_sets_only_the_named_ones_again(self):
        import test_canary_watchsteps as ws
        names = ws.Static('test_functions_are_short').names
        found = names(('guestgate-f3.sh',), False) & names(('nfs7-serve.sh',), True)
        self.assertEqual(found, set(self.AGAIN))
        self.assertTrue(all(len(r) > 8 for r in self.AGAIN.values()))

    def test_the_watcher_and_the_serve_tool_source_nothing(self):
        """Neither takes another file's names; and the driver's names for its pause and its limit are not theirs."""
        for f in ('canary-watch.sh', 'nfs7-serve.sh', 'guestgate-f3.sh'):
            text = (HERE / f).read_text()
            self.assertNotRegex(text, r'(?m)^\s*(\.|source)\s+\S', f)
            self.assertNotRegex(text, r'\b(READ_PAUSE_S|LOOK_S|CANARY_LOOK_S)\b', f)


class Kill(nfs7.Serve):
    """guestgate-f3.sh behind the real nfs7-serve.sh, a real process."""

    def setUp(self):
        super().setUp()
        lines = self.r.text.splitlines(True)
        assert lines[-1] == 'main "$@"\n'
        self.plain, self.joined = self.r.text, ''.join(lines[:-1]) + (HERE / 'guestgate-f3.sh').read_text()
        # The path in a server's command line is the one in the jail, the same in
        # every test. `ps -ax` shows only this test's processes, or two tests that
        # run at once take each other's server for a second one of their volume.
        ps = self.r.bin / 'ps'
        (self.r.bin / 'ps-of-the-rig').write_text(ps.read_text())
        (self.r.bin / 'ps-of-the-rig').chmod(0o700)
        ps.write_text(PS_OF_THIS_TEST)
        ps.chmod(0o700)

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
        # The dead-man takes the same lock for a moment at every tick.
        end = time.time() + 10
        while (self.vol / 'lock').exists() and time.time() < end:
            time.sleep(0.02)
        self.assertFalse((self.vol / 'lock').exists())
        (self.r.fake / 'port').unlink()  # the kernel closes a killed process's socket
        p = self.gate('start', '--name', 'w6', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('ready: {', p.stdout)

    def ends(self, how, life=1):
        """The daemon of LIFE ends, not by a tool; its wrapper writes the status."""
        os.kill(int((self.vol / ('life-%d/server.pid' % life)).read_text()), how)
        out, end = self.vol / ('life-%d/server.exit' % life), time.time() + 10
        while time.time() < end and not (out.exists() and out.read_text()):
            time.sleep(0.02)
        (self.r.fake / 'port').unlink(missing_ok=True)

    def stranger(self, fake):
        """A process that looks like a second server of this volume."""
        config = '/' + str((self.rundir / 'w6/config.json').relative_to(self.r.root))
        p = subprocess.Popen(['/bin/sh', '-c', 'read x; exit 0', 'nfs-serve', '--config', config],
                             stdin=subprocess.PIPE, env={'FAKE': str(fake)})
        self.addCleanup(p.wait)
        self.addCleanup(p.stdin.close)
        self.addCleanup(p.kill)

    def test_a_second_server_of_the_volume(self):
        """After the kill another server of this volume runs: its socket stays. One
        of another test that runs at the same time is not seen."""
        self.init()
        self.gate('start', '--name', 'w6', '--apply')
        self.stranger(self.r.tmp / 'another-test')
        p = self.gate('kill9', '--name', 'w6', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        (self.r.fake / 'port').unlink(missing_ok=True)
        self.gate('start', '--name', 'w6', '--apply')
        self.stranger(self.r.fake)
        p = self.gate('kill9', '--name', 'w6', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('another nfs-serve of', p.stdout + p.stderr)

    def test_a_lifetime_that_ended_by_itself(self):
        """Review of the fill, F1: every stop names it, also the one after a lost
        answer; one that a tool ended is never named."""
        stop = lambda *a: self.gate('stop', '--name', 'w6', '--pin', 'clear', *a, '--apply')
        self.init()
        self.gate('start', '--name', 'w6', '--apply')
        self.assertIn('+ ', self.gate('stop', '--name', 'w6', '--pin', 'clear').stdout)
        self.ends(signal.SIGKILL)
        for _ in range(2):
            p = stop()
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
            self.assertRegex(p.stdout, r'(?m)^ENDED BY ITSELF life=1 status=137 ready=yes$')
            self.assertIn('no live lifetime', p.stdout)
        self.assertEqual((self.rundir / 'serve.journal').read_text().count('w6 found life-1 ended by itself status=137'), 1)
        # The next attempt on this volume (G8) begins with a start: no longer its matter.
        p = self.gate('start', '--name', 'w6', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        p = stop()
        self.assertIn('exit status 0', p.stdout, p.stderr)
        self.assertNotIn('ENDED', p.stdout + stop().stdout)
        # A kill of ours, and what the kill refuses.
        self.gate('start', '--name', 'w6', '--apply')
        self.assertEqual(self.gate('kill9', '--name', 'w6', '--apply').returncode, 0)
        self.assertNotIn('ENDED', stop().stdout)
        (self.r.fake / 'port').unlink(missing_ok=True)
        self.gate('start', '--name', 'w6', '--apply')
        self.ends(signal.SIGKILL, 4)
        p = self.gate('kill9', '--name', 'w6', '--apply')
        self.assertEqual(p.returncode, 2, p.stdout)
        self.assertRegex(p.stdout, r'(?m)^ENDED BY ITSELF life=4 status=137 ready=yes$')

    def test_a_dead_lifetime_behind_refuse_all(self):
        """The dead-man or the watchdog has put refuse-all in its place."""
        self.init()
        self.gate('start', '--name', 'w6', '--apply')
        self.ends(signal.SIGKILL)
        self.assertEqual(self.sv('hung', '--name', 'w6', '--apply').returncode, 0)
        p = self.gate('stop', '--name', 'w6', '--pin', 'clear', '--apply')
        self.assertRegex(p.stdout, r'(?m)^ENDED BY ITSELF life=1 status=137 ready=yes$', p.stderr)

    def test_a_lifetime_that_was_never_ready(self):
        self.init()
        self.gate('start', '--name', 'w6', '--apply')
        self.ends(signal.SIGKILL)
        (self.vol / 'life-1/server.out').write_text('')
        (self.vol / 'life-1/server.exit').unlink()
        self.assertRegex(self.gate('stop', '--name', 'w6', '--pin', 'clear', '--apply').stdout, r'(?m)^ENDED BY ITSELF life=1 status=unknown ready=no$')

    def test_the_logs(self):
        self.init()
        self.gate('start', '--name', 'w6', '--apply')
        (self.vol / 'life-1/server.err').write_text('panic: no newline at the end')
        p = self.gate('logs', '--name', 'w6')
        self.assertEqual(p.returncode, 0, p.stderr)
        for text in ('== life-1/server.err', 'panic: no newline at the end\n', '== life-1/server.out', '== serve.journal', 'w6 intent start life-1 run'):
            self.assertIn(text, p.stdout)
        self.assertEqual(p.stdout.splitlines()[-1], 'LOGS END')
        self.assertEqual(self.gate('logs', '--name', 'w5').stdout.splitlines()[-1], 'LOGS END')
        self.gate('stop', '--name', 'w6', '--pin', 'clear', '--apply')

    def test_the_small_volume_of_g4_journal(self):
        """nfs7-serve.sh's own volume-init with another LOGICAL."""
        self.init()
        self.assertEqual(json.loads((self.vol / 'config.json').read_text())['nfs_logical_bytes'], ev.LOGICAL)
        p = self.gate('init-small', '--name', 'w7', '--bin-sha', nfs7.sha(self.binary), '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual(json.loads((self.rundir / 'w7/config.json').read_text())['nfs_logical_bytes'], ev.JOURNAL_LOGICAL)
        self.assertEqual(self.gate('volume-init', '--name', 'w8').returncode, 2)

    def test_stop_of_a_volume_that_was_removed(self):
        """B8: nothing to stop. Every other stop is nfs7-serve.sh's own."""
        p = self.gate('stop', '--name', 'w6', '--pin', 'clear', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertFalse(self.vol.exists())
        self.assertNotEqual(self.gate('stop', '--name', 'w6', '--pin', 'held', '--restart', '--apply').returncode, 0)
        self.init()
        self.start()
        self.assertEqual(self.gate('stop', '--name', 'w6', '--pin', 'clear', '--apply').returncode, 0)

    def test_a_process_list_without_an_answer_keeps_the_admin_socket(self):
        """Review vk5, Z1: `ps -ax` that fails is not "no other daemon of the volume"."""
        import socket
        self.init()
        self.start()
        vid = json.loads((self.vol / 'config.json').read_text())['volume_id']
        control = self.vol / 'control'
        control.mkdir(exist_ok=True)
        s = socket.socket(socket.AF_UNIX)
        self.addCleanup(s.close)
        cwd = os.getcwd()
        os.chdir(control)
        try:
            s.bind('admin-%s.sock' % vid)
        finally:
            os.chdir(cwd)
        (self.r.fake / 'ax-fails').touch()
        p = self.gate('kill9', '--name', 'w6', '--apply')
        self.assertEqual((p.returncode, 'the process list gave no answer' in p.stdout + p.stderr), (1, True), p.stdout + p.stderr)
        self.assertEqual([f.name for f in control.iterdir()], ['admin-%s.sock' % vid])

    def test_no_sigkill_without_the_proof(self):
        """Review vk5, Y1: f3 runs a production VM. kill9 goes through nfs7-serve.sh's `send`: a PID that ps shows on
        the host, in another jail, or begun at another time is not killed, and no intent is written."""
        self.init()
        self.start()
        life = self.vol / 'life-1'
        pid = int((life / 'server.pid').read_text())
        since = (life / 'server.since').read_text()
        for how in ('ps jid (the host)', 'ps jid (another jail)', 'begun at another time'):
            with self.subTest(how):
                if how.startswith('ps jid'):
                    (self.r.fake / 'ps-jid').write_text(nfs7.fx.ASSUMED[how])
                else:
                    (life / 'server.since').write_text('%d\n' % (int(since) + 5))
                p = self.gate('kill9', '--name', 'w6', '--apply')
                self.assertEqual((p.returncode, 'no SIGKILL' in p.stderr), (2, True), p.stdout + p.stderr)
                self.assertTrue(nfs7.alive(pid))
                self.assertNotIn('intent kill9', (self.vol.parent / 'serve.journal').read_text())
                (self.r.fake / 'ps-jid').unlink(missing_ok=True)
                (life / 'server.since').write_text(since)
        p = self.gate('kill9', '--name', 'w6', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertFalse(nfs7.alive(pid))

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


class Pins(unittest.TestCase):
    """Batch review 8, N5: a mount that only one thread of a live process holds. The
    check is now in nfs7-rocky.sh itself (test_nfs7_tools RockyThreads); the gate
    sends that file unchanged, and guestgate-pins.sh is gone."""

    def test_the_driver_uses_it(self):
        """For every pin-check and for the rollback, which looks at the mounts first."""
        text = SCRIPT.read_text()
        self.assertEqual(re.findall('rocky_tool nfs7-rocky.sh (?:pin-check|rollback)', text), [])
        self.assertEqual(sorted(set(re.findall(r'\bpins (pin-check|rollback)', text))), ['pin-check', 'rollback'])
        self.assertNotIn('guestgate-pins.sh', text)
        self.assertFalse((HERE / 'guestgate-pins.sh').exists())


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
                              env=dict(os.environ, T=str(self.t), PATH='%s:%s' % (self.t / 'bin', os.environ['PATH'])))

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

    def test_left_never_takes_a_failed_read_for_nothing(self):
        (self.t / 'net').touch()
        self.fake('nmcli', hosts.NMCLI.split('\n', 1)[1])
        self.fake('nft', hosts.NFT.split('\n', 1)[1])
        self.assertEqual(self.do('left').stdout, 'LEFT connection hfsnfs\nLEFT table inet hfsnfs7\nLEFT END\n')
        (self.t / 'net').unlink()
        self.assertEqual(self.do('left').stdout, 'LEFT END\n')
        for name in ('nmcli', 'nft'):
            good = (self.t / 'bin' / name).read_text()
            self.fake(name, 'exit 1\n')
            p = self.do('left')
            self.assertEqual((p.returncode, 'LEFT END' in p.stdout), (1, False), p.stderr)
            (self.t / 'bin' / name).write_text(good)

    def test_kernel_log(self):
        self.fake('journalctl', 'echo "a line"\n')
        self.assertEqual(self.do('kernlog', '--', '1798797600').stdout, 'KERNLOG BEGIN\na line\nKERNLOG END rc=0\n')
        self.fake('journalctl', 'exit 1\n')
        self.assertIn('KERNLOG END rc=1', self.do('kernlog', '--', '1798797600').stdout)
        self.assertEqual(self.do('kernlog', '--', 'yesterday').returncode, 2)

    def test_audit_log(self):
        """ausearch as version 3.1.2 behaves, and a record of our own as the
        positive control, written with auditctl -m, never into the file."""
        (self.t / 'audit.log').write_text('')
        self.fake('sleep', '')
        for name, text in (('ausearch', hosts.AUSEARCH), ('auditctl', hosts.AUDITCTL)):
            (self.t / 'bin' / name).write_text(text)
            (self.t / 'bin' / name).chmod(0o755)
        since, token = str(int(time.time()) - 5), 'hfs-gate-x-G7-pods-01'
        look = lambda: self.do('avc', '--apply', '--', since, token)
        self.assertEqual(look().stdout, 'AVC count=0 rc=0 control=1\n')  # no record from the start
        self.assertEqual(self.do('audit-mark', '--apply', '--', token).returncode, 0)
        self.assertEqual(look().stdout, 'AVC count=0 rc=0 control=2\n')
        with open(self.t / 'audit.log', 'a') as f:
            for who in ('container_t:s0:c1,c2', 'sshd_t:s0'):
                f.write('type=AVC msg=audit(%d.123:100): avc:  denied  { read } for  pid=5 comm="cat" scontext=system_u:system_r:%s tcontext=x tclass=file\n' % (time.time(), who))
        self.assertRegex(look().stdout, r'(?m)^AVC count=1 rc=0 control=2$')
        (self.t / 'no-audit').touch()
        self.assertRegex(self.do('avc', '--apply', '--', since, 'hfs-gate-other').stdout, r'(?m)^AVC count=1 rc=0 control=0$')
        self.fake('ausearch', 'echo "Error opening config file" >&2; exit 1\n')
        self.assertEqual(look().stdout, 'AVC count=0 rc=1 control=0\n')
        self.assertEqual(self.do('avc', '--apply', '--', since).returncode, 2)

    def test_record(self):
        state = self.t / 'var/tmp' / ('hfs-nfs7-' + RUN) / 'nm/state'
        state.mkdir(parents=True)
        self.assertEqual(self.do('nm-record', '--', 'g8-clean', '3').returncode, 1)
        for i, (case, stage) in enumerate((('clean', 3), ('clean', 13), ('killed', 3))):
            target = state.parent / ('g8-%s/mnt' % case)
            name = '%s-s%d-g0.json' % (hashlib.sha256(str(target).encode()).hexdigest()[:32], stage)  # as internal/nodemount
            (state / name).write_text('{"x": %d}' % i)
        self.assertEqual(self.do('nm-record', '--', 'g8-clean', '3').stdout, '{"x": 0}')
        self.assertEqual(self.do('nm-record', '--', 'g8-killed', '3').stdout, '{"x": 2}')
        self.assertEqual(self.do('nm-record', '--', '../x', '3').returncode, 2)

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
        for args in (('nm', '--', 'g8-clean', 'umount', '--stage', '1'), ('pods-rm',), ('audit-mark', '--', 'hfs-gate-x'), ('staged', '--', 'a', 'b'), ('pods', '--mnt', 'a', '--', 'c' * 64), ('below', '--mnt', 'a', '--', 'before')):
            p = self.do(*args)
            self.assertEqual((p.returncode, p.stdout[:2]), (0, '+ '), p.stdout + p.stderr)
        for args in (('pods', '--mnt', 'a', '--', 'alpine'), ('unknown',), ('superblock', '--', 'x')):
            self.assertEqual(self.do(*args).returncode, 2, args)


if __name__ == '__main__':
    unittest.main()
