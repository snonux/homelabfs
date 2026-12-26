"""Offline tests of nfs7-window.sh (task a55 phase 2), the window driver.

docs/lab/NFS7-window-plan.md sections 2, 5, 5a and 6. The driver is sourced
in bash (it runs main only as a command) and its remote calls are replaced:
`serve`, `client`, `f3_snapshot`, `pin_state` and friends become shell
functions that log, and ssh is a logging fake on PATH. Covered: the
hard-mount watchdog (JUKEBOX replies are not progress; completed operations
and non-JUKEBOX replies are; fail, never stop, after HFS_NFS_WATCHDOG or at
the cap; hung after the grace; refuse-all at once without a daemon), the
memory rule, the plan hash, step order, the pin on STOP and rollback after
an apply that was cut short, and dry runs that change nothing. The fake f3
and Rocky answer with W0's recording in the plan's phase states A, B and C
(nfs7_fixtures.py); no host state is written here. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_nfs7_*.py' -v
"""
from pathlib import Path
import fcntl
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

import nfs7_fixtures as fx

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / 'nfs7-window.sh'
RUN = 'nfs7-20261218-r1'
# A dry run's last line (task bc5), in the driver and in every tool that takes
# --apply: never the RESULT PASS or PASS line an apply ends with.
DRY_END = 'RESULT DRY RUN %s: nothing was done'
GIB = 1 << 30

PRELUDE = '''
source "$SCRIPT"
RUN=%s E=$T/e STEP=W6 APPLY=1 AF=(--apply) POLL=1 GRACE=3
mkdir -p "$E/W6"
log() { echo "$*" >> "$T/calls"; }
''' % RUN

# serve fake for the watchdog: status answers from $T/scenario.
WATCH_SERVE = r'''
serve() {
	log "serve $*"
	case $1 in
	status)
		n=$(cat "$T/n" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" > "$T/n"
		echo "LIFETIME life-1 MODE $(cat "$T/mode" 2>/dev/null || echo run)"
		echo "ALIVE $(cat "$T/alive" 2>/dev/null || echo yes) PID 7"
		echo "RSS $(cat "$T/rss" 2>/dev/null || echo 300000)"
		echo "SWAP $(cat "$T/swap" 2>/dev/null || echo 0)"
		case $(cat "$T/scenario") in
		jukebox) echo "NFSSTATUS {\"calls\": $((10 + 5 * n)), \"jukebox_replies\": $((5 * n)), \"dropped_replies\": 0}" ;;
		replies) echo "NFSSTATUS {\"calls\": $((10 + 5 * n)), \"jukebox_replies\": 3, \"dropped_replies\": 0}" ;;
		mute) [ -f "$T/failed" ] || echo "NFSSTATUS {\"calls\": 10, \"jukebox_replies\": 0, \"dropped_replies\": 0}" ;;
		static) echo "NFSSTATUS {\"calls\": 10, \"jukebox_replies\": 0, \"dropped_replies\": 0}" ;;
		esac
		;;
	fail) [ -f "$T/fail-refused" ] && return 2; touch "$T/failed" ;;
	hung | hold) touch "$T/$1" ;;
	esac
	return 0
}
'''


def blocked_writer(after=0):
    """A workload that completes AFTER operations, then blocks (a hard-mount
    call answered JUKEBOX or not at all) until fail or hung arrives."""
    return r'''(
	for i in $(seq 1 %d); do echo "PROGRESS writer $i write ok 1.0" >> "$T/out"; sleep 0.2; done
	while [ ! -f "$T/failed" ] && [ ! -f "$T/hung" ]; do sleep 0.1; done
	echo "ERROR writer 9 write EIO 5000.0" >> "$T/out"
	echo 'RESULT {"error": "EIO", "ok": true}' >> "$T/out"
) &
''' % after


def steady_writer(seconds):
    return r'''(
	end=$(( $(date +%%s) + %d ))
	i=0
	while [ "$(date +%%s)" -lt "$end" ] && [ ! -f "$T/failed" ]; do i=$((i + 1)); echo "PROGRESS writer $i write ok 1.0" >> "$T/out"; sleep 0.3; done
	echo 'RESULT {"ok": true}' >> "$T/out"
) &
''' % seconds


def silent(seconds):
    return '( sleep %d; echo \'RESULT {"ok": true}\' >> "$T/out" ) &\n' % seconds


class Bash:
    def __init__(self, test):
        self.t = Path(tempfile.mkdtemp(prefix='nfs7-window-'))
        test.addCleanup(shutil.rmtree, self.t, True)
        self.fakebin = self.t / 'bin'
        self.fakebin.mkdir()
        ssh = self.fakebin / 'ssh'
        ssh.write_text('#!/bin/sh\nfor a; do last=$a; done\necho "ssh $last :: $(head -c 400 | sed -n 2p)" >> "$T/ssh"\n'
                       'case "$last" in *nfs7-rocky.sh*) exit 0;; esac\nexit 0\n')
        ssh.chmod(0o755)

    def run(self, body, timeout=90, env=None):
        e = dict(os.environ, T=str(self.t), SCRIPT=str(SCRIPT), PATH='%s:%s' % (self.fakebin, os.environ['PATH']))
        e.update(env or {})
        p = subprocess.run(['bash', '-c', PRELUDE + body], text=True, capture_output=True, timeout=timeout, env=e,
                           stdin=subprocess.DEVNULL)
        p.calls = (self.t / 'calls').read_text().splitlines() if (self.t / 'calls').exists() else []
        return p


class Watchdog(unittest.TestCase):
    def setUp(self):
        self.b = Bash(self)

    def watch(self, scenario, workload, cap=60, wd=3, planned=''):
        (self.b.t / 'scenario').write_text(scenario)
        return self.b.run(WATCH_SERVE + workload + 'watch w6 "$T/out" $! %d %d %s; rc=$?\n'
                          'echo "rc=$rc acted=$WD_ACTED failed_at=$W_FAILED_AT t0=$W_T0 planned=$PLANNED_AT phase=$W_PHASEC"\n' % (cap, wd, planned))

    def verdict(self, p):
        line = [l for l in p.stdout.splitlines() if l.startswith('rc=')][-1]
        return dict(kv.split('=') for kv in line.split())

    def serve_calls(self, p):
        return [c.split()[1] for c in p.calls if c.startswith('serve ') and c.split()[1] != 'status' and c.split()[1] != 'heartbeat']

    def test_jukebox_replies_are_not_progress(self):
        """Calls and JUKEBOX replies rise on every retry; nothing completes:
        the watchdog fails the lifetime after HFS_NFS_WATCHDOG, never stops it."""
        p = self.watch('jukebox', blocked_writer())
        v = self.verdict(p)
        self.assertEqual((v['rc'], v['acted']), ('0', 'fail'), p.stdout + p.stderr + (self.b.t / 'out').read_text() + '\n'.join(p.calls))
        self.assertEqual(self.serve_calls(p), ['fail'])
        self.assertGreaterEqual(int(v['failed_at']) - int(v['t0']), 3)
        self.assertIn('no progress for', (self.b.t / 'e/watchdog.log').read_text())
        self.assertFalse([c for c in p.calls if c.startswith('serve stop')])

    def test_completed_operations_are_progress(self):
        p = self.watch('jukebox', steady_writer(6))
        v = self.verdict(p)
        self.assertEqual(v['acted'], 'none', p.stdout)
        self.assertEqual(self.serve_calls(p), [])

    def test_non_jukebox_replies_are_progress(self):
        p = self.watch('replies', silent(6))
        self.assertEqual(self.verdict(p)['acted'], 'none', p.stdout)
        self.assertEqual(self.serve_calls(p), [])

    def test_silence_with_jukebox_only_still_fails(self):
        """Nothing completes and only JUKEBOX replies rise: fail; the workload
        stays silent after it, so hung follows after the grace."""
        p = self.watch('jukebox', silent(10))
        self.assertEqual(self.serve_calls(p), ['fail', 'hung'], p.stdout)

    def test_hung_after_grace_without_any_answer(self):
        """After fail: no completed operation and no nfs-status reply within
        the grace: hung (SIGQUIT, refuse-all)."""
        p = self.watch('mute', r'''(
	while [ ! -f "$T/hung" ]; do sleep 0.1; done
	echo "ERROR writer 1 write EIO 1.0" >> "$T/out"
) &
''')
        v = self.verdict(p)
        self.assertEqual(v['acted'], 'hung', p.stdout)
        self.assertEqual(self.serve_calls(p), ['fail', 'hung'])

    def test_no_daemon_goes_to_refuse_all_at_once(self):
        (self.b.t / 'alive').write_text('no')
        p = self.watch('jukebox', blocked_writer(), wd=30)
        v = self.verdict(p)
        self.assertEqual(v['acted'], 'nodaemon', p.stdout)
        self.assertEqual(self.serve_calls(p)[0], 'hung')
        self.assertNotIn('fail', self.serve_calls(p))

    def test_cap_fails_whatever_the_progress(self):
        p = self.watch('replies', steady_writer(30), cap=3, wd=30)
        v = self.verdict(p)
        self.assertEqual(v['acted'], 'cap', p.stdout)
        self.assertEqual(self.serve_calls(p), ['fail'])

    def test_refused_fail_takes_the_hung_path(self):
        (self.b.t / 'fail-refused').touch()
        p = self.watch('jukebox', blocked_writer())
        self.assertEqual(self.serve_calls(p), ['fail', 'hung'], p.stdout)
        self.assertIn('fail refused: hung path', (self.b.t / 'e/watchdog.log').read_text())

    def test_jukebox_drill_cap_leaves_room_for_the_watchdog(self):
        """An operation that completes just after the hold restarts the
        no-progress time: with a cap equal to HFS_NFS_WATCHDOG the cap came
        first and the drill failed (the rehearsal of fill r7)."""
        p = self.b.run('STEP=W6 APPLY=0; life() { :; }; mnt() { :; }\n'
                       'workload() { echo "cap=$3 wd=$4 room=$((WATCHDOG + 2 * POLL))"; }\nw6_jukebox_drill\n')
        v = dict(kv.split('=') for kv in [l for l in p.stdout.splitlines() if l.startswith('cap=')][0].split())
        self.assertGreater(int(v['cap']), int(v['room']), p.stdout)
        self.assertGreater(int(v['cap']), int(v['wd']))

    def test_jukebox_drill(self):
        """W6.3: the planned hold after 2 completed operations, then the
        watchdog (not the drill) fails the lifetime."""
        p = self.watch('jukebox', blocked_writer(after=3), planned='2 hold')
        v = self.verdict(p)
        self.assertEqual(self.serve_calls(p), ['hold', 'fail'], p.stdout)
        self.assertEqual(v['acted'], 'fail')
        self.assertGreaterEqual(int(v['failed_at']) - int(v['planned']), 2)

    def test_status_reply_without_progress_is_not_an_answer(self):
        """After fail the admin socket still answers but nothing completes and
        no non-JUKEBOX reply rises: the NFS path is stuck, so hung follows."""
        p = self.watch('static', r'''(
	while [ ! -f "$T/hung" ]; do sleep 0.1; done
	echo "ERROR writer 1 write EIO 1.0" >> "$T/out"
) &
''')
        self.assertEqual(self.serve_calls(p), ['fail', 'hung'], p.stdout)
        self.assertEqual(self.verdict(p)['acted'], 'hung')

    def test_planned_fail_arms_the_grace(self):
        """W6.2: a planned fail that gets no answer within the grace goes to
        hung at once, not after the next HFS_NFS_WATCHDOG."""
        p = self.watch('mute', r'''(
	for i in 1 2 3; do echo "PROGRESS writer $i write ok 1.0" >> "$T/out"; sleep 0.2; done
	while [ ! -f "$T/hung" ]; do sleep 0.1; done
	echo "ERROR writer 9 write EIO 1.0" >> "$T/out"
) &
''', wd=60, planned='3 fail')
        self.assertEqual(self.serve_calls(p), ['fail', 'hung'], p.stdout)

    def test_phase_c_daemon_rss_over_512_mib_fails_and_stops(self):
        """Plan section 2, phase C: the daemon's RSS stays <= 512 MiB."""
        (self.b.t / 'rss').write_text(str(512 * 1024 + 1))
        p = self.watch('replies', blocked_writer(), wd=60)
        self.assertEqual(self.serve_calls(p), ['fail'], p.stdout)
        self.assertIn('phase=1', p.stdout)
        self.assertIn('phase C: daemon RSS', (self.b.t / 'e/watchdog.log').read_text())

    def test_phase_c_swap_in_use_fails_and_stops(self):
        (self.b.t / 'swap').write_text('4')
        p = self.watch('replies', blocked_writer(), wd=60)
        self.assertEqual(self.serve_calls(p), ['fail'], p.stdout)
        self.assertIn('phase=1', p.stdout)
        self.assertIn('phase C: f3 swap', (self.b.t / 'e/watchdog.log').read_text())

    def test_phase_c_unreadable_rss_or_swap_fails_closed(self):
        for name in ('rss', 'swap'):
            with self.subTest(name):
                for f in ('rss', 'swap', 'n', 'failed', 'out', 'calls', 'hung'):
                    (self.b.t / f).unlink(missing_ok=True)
                (self.b.t / name).write_text('-')
                p = self.watch('replies', blocked_writer(), wd=60)
                self.assertEqual(self.serve_calls(p), ['fail'], p.stdout)
                self.assertIn('phase=1', p.stdout)

    def test_phase_c_breach_makes_the_workload_stop(self):
        (self.b.t / 'scenario').write_text('replies')
        (self.b.t / 'rss').write_text(str(600 * 1024))
        p = self.b.run(WATCH_SERVE + r'''
client() {
	echo "PROGRESS writer 1 write ok 1.0"
	while [ ! -f "$T/failed" ]; do sleep 0.1; done
	echo "ERROR writer 2 write EIO 1.0"
	echo 'RESULT {"error": "EIO", "ok": true}'
}
WATCHDOG=60
workload 9-writer w6 60 60 a '' -- writer; echo "rc=$?"
''')
        self.assertIn('rc=1', p.stdout, p.stdout + p.stderr)
        self.assertIn('STOP W6: phase C', p.stdout)

    def test_watchdog_value_is_respected(self):
        p = self.watch('jukebox', silent(5), wd=30)
        self.assertEqual(self.verdict(p)['acted'], 'none', p.stdout)


def snap(phase='B', **edits):
    """f3_snapshot's output in a phase state (nfs7_fixtures), with the named
    test variation applied (fx.vary)."""
    return fx.vary(fx.snapshot(phase), **edits) if edits else fx.snapshot(phase)


LOW = {'vm.stats.vm.v_free_count': 1000000}  # available 11.4 GiB < 13 GiB


class Memory(unittest.TestCase):
    def setUp(self):
        self.b = Bash(self)

    def admit(self, text):
        (self.b.t / 's').write_text(text)
        return self.b.run('mem_available "$T/s"; admit_rocky "$T/s"; echo rc=$?')

    def test_available_counts_arc_above_c_min(self):
        # W0's M0 (README): (1684037 + 532297) pages * 4096 + ARC above c_min.
        self.assertIn('14252776896', self.admit(snap('A')).stdout)
        p = self.admit(snap('B'))
        self.assertIn(str(14252776896 + 12 * GIB), p.stdout)
        self.assertIn('rc=0', p.stdout)

    def test_admission_refusals(self):
        cases = {
            'guest running': (snap('B guest'), 'hfs-test0 is not stopped'),
            'Rocky running': (snap('A'), 'vmm contexts exist: rocky'),
            'vmm context': (fx.FAULTS['snapshot: a vmm context for hfs-test0'](snap()), 'vmm contexts exist'),
            'zq3 launch': (fx.FAULTS['snapshot: a zq3 launch'](snap()), 'run daemon or hfs-zq3'),
            'run daemon': (fx.FAULTS['snapshot: a run daemon'](snap()), 'run daemon'),
            'swap': (snap(swap=10), 'swap in use'),
            'memory': (snap(sysctl=LOW), '< 13 GiB'),
        }
        for name, (text, msg) in cases.items():
            with self.subTest(name):
                p = self.admit(text)
                self.assertIn('rc=1', p.stdout)
                self.assertIn(msg, p.stdout)

    def test_rocky_start_retries_then_stops(self):
        (self.b.t / 's').write_text(snap(sysctl=LOW))
        # Whether f3's replication is idle is asked first, over ssh too: that is no start.
        p = self.b.run('f3_snapshot() { log snapshot; cat "$T/s"; }\nsleep() { :; }\nMEM_WAIT=0\nrepl_idle() { log repl_idle; }\n'
                       'rocky_start; echo rc=$?')
        self.assertIn('rc=1', p.stdout)
        self.assertIn('Rocky stays stopped', p.stdout)
        self.assertEqual(p.calls[0], 'repl_idle')
        self.assertNotIn('ssh', ''.join(p.calls))
        # The one call is the wait for the replication, which only reads and comes before the memory.
        self.assertEqual([l.rstrip(' :') for l in (self.b.t / 'ssh').read_text().splitlines()], ['ssh doas -n zrepl status --mode dump'],
                         'vms.sh start-rocky must not run')

    def test_rocky_start_calls_vms_after_admission(self):
        (self.b.t / 'low').write_text(snap(sysctl=LOW))
        (self.b.t / 'ok').write_text(snap('B'))
        vms = self.b.t / 'vms.sh'
        vms.write_text('#!/bin/sh\necho "vms.sh $*" >> "$T/calls"\n')
        vms.chmod(0o755)
        p = self.b.run('n=0\nf3_snapshot() { n=$((n + 1)); if [ $n -lt 3 ]; then cat "$T/low"; else cat "$T/ok"; fi; }\n'
                       'sleep() { log sleep; }\nrepl_idle() { :; }\nLAB=$T\nrocky_start; echo rc=$?')
        self.assertIn('rc=0', p.stdout, p.stderr)
        self.assertEqual(p.calls, ['sleep', 'sleep', 'vms.sh --approved-action start-rocky'])


class Driver(unittest.TestCase):
    def setUp(self):
        self.b = Bash(self)
        self.e = self.b.t / 'e'
        for name in ('hbin', 'nft'):
            (self.b.t / name).write_bytes(name.encode())

    def main(self, *args, env=None):
        e = dict(os.environ, T=str(self.b.t), PATH='%s:%s' % (self.b.fakebin, os.environ['PATH']))
        e.update(env or {})
        p = subprocess.run(['bash', str(SCRIPT)] + list(args) + ['--run', RUN, '--evidence', str(self.e)],
                           text=True, capture_output=True, timeout=60, env=e, stdin=subprocess.DEVNULL)
        p.ssh = (self.b.t / 'ssh').read_text().splitlines() if (self.b.t / 'ssh').exists() else []
        return p

    def plan(self):
        p = self.main('plan', '--bin', str(self.b.t / 'hbin'), '--nfsfront-test', str(self.b.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        return p

    def test_plan_records_hashes(self):
        self.plan()
        plan = json.loads((self.e / 'plan.json').read_text())
        self.assertEqual(plan['expect_slot'], '5:1')
        self.assertEqual(set(plan['artifacts']), {'homelabfs', 'nfsfront.test', 'vms.sh', 'nfs7-net.sh', 'nfs7-jail.sh', 'nfs7-rocky.sh',
                                                   'nfs7-serve.sh', 'nfs7-client.sh', 'nfs7-client.py', 'nfs7-window.sh', 'fence-owed.sh'})
        self.assertEqual(len((self.e / 'plan.sha256').read_text().strip()), 64)

    def test_plan_needs_slot_and_binaries(self):
        p = self.main('plan', '--bin', str(self.b.t / 'hbin'), '--nfsfront-test', str(self.b.t / 'nft'))
        self.assertEqual(p.returncode, 2)
        self.assertIn('--expect-slot', p.stderr)

    def test_only_the_reviewed_fill_runs(self):
        self.plan()
        (self.e / 'homelabfs.bin').write_bytes(b'changed')
        p = self.main('run', '--step', 'W1')
        self.assertEqual(p.returncode, 2)
        self.assertIn('homelabfs differs from the reviewed fill', p.stderr)
        self.plan()
        plan = (self.e / 'plan.json').read_text()
        (self.e / 'plan.json').write_text(plan.replace('"port":32049', '"port":2049'))
        p = self.main('run', '--step', 'W1')
        self.assertEqual(p.returncode, 2)
        self.assertIn('plan.json changed', p.stderr)

    def test_step_order(self):
        self.plan()
        p = self.main('run', '--step', 'W3')
        self.assertEqual(p.returncode, 2)
        self.assertIn('W3 needs W2 passed', p.stderr)
        p = self.main('run', '--step', 'W5b')
        self.assertIn('W5b needs W5 run', p.stderr)
        (self.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in ('W0', 'W1', 'W1a', 'W2', 'W3', 'W4', 'W5b', 'W5c')} | {'W5': {'outcome': 'failed'}}))
        p = self.main('run', '--step', 'W6')
        self.assertIn('W6 needs W5 passed', p.stderr)

    def test_dry_run_step_calls_tools_without_apply(self):
        self.plan()
        (self.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in ('W0', 'W1', 'W2')}))
        (self.e / 'W0-preflight').mkdir()
        (self.e / 'W0-preflight/facts.json').write_text('{"conf_sha": "%s", "kernel": "k"}' % ('a' * 64))
        p = self.main('run', '--step', 'W3')
        tools = [l for l in p.ssh if 'nfs7-net.sh' in l]
        self.assertFalse(any('switch-apply' in l for l in tools), 'W1a makes the switch, not W3')
        self.assertTrue(any('nfs7-jail.sh' in l and ' verify --run %s' % RUN in l for l in p.ssh), p.ssh)
        self.assertTrue(any('nic-apply --run %s --conf-sha %s' % (RUN, 'a' * 64) in l for l in tools), p.ssh)
        self.assertFalse([l for l in p.ssh if '--apply' in l], 'a dry run passed --apply')
        self.assertFalse((self.e / 'journal').exists())

    def test_unsafe_remote_argument_refused(self):
        p = self.b.run('safe_args a "b;rm -rf /"; echo rc=$?')
        self.assertIn('unsafe argument', p.stderr)


class WindowLock(unittest.TestCase):
    """vc5 (bc5 review round 3, point 2): an apply takes the one lock of
    fence-owed.sh. A second driver is refused at once, also a step that only
    undoes; what only reads takes none."""
    OTHER = 'pid 1, fence-20261224-r1 window since x, log /x/e/driver.log\n'
    main, plan = Driver.main, Driver.plan

    def setUp(self):
        Driver.setUp(self)
        self.home = self.b.t / 'home'
        self.home.mkdir()
        self.lock = self.home / '.hfs-fence.lock'
        self.plan()

    def go(self, *args, **env):
        return self.main(*args, env=dict(env, HOME=str(self.home)))

    def hold(self, seconds=None):
        """Another driver holds the lock (until SECONDS, else the end of the test)."""
        self.lock.write_text(self.OTHER)
        f = open(self.lock)
        fcntl.flock(f, fcntl.LOCK_EX)
        self.addCleanup(f.close)
        if seconds:
            t = threading.Timer(seconds, f.close)
            t.start()
            self.addCleanup(t.cancel)

    def passed(self, *steps):
        (self.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in steps}))

    def last(self, p):
        return p.stdout.rstrip('\n').splitlines()[-1]

    def test_an_apply_is_refused_while_another_driver_holds_it(self):
        self.passed('W0')
        self.hold()
        p = self.go('run', '--step', 'W1', '--apply')
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertTrue(self.last(p).startswith('RESULT REFUSED W1: another driver holds %s: %s' % (self.lock, self.OTHER.strip())), p.stdout)
        self.assertEqual(p.ssh, [])
        self.assertFalse((self.e / 'journal').exists())
        self.assertEqual(self.lock.read_text(), self.OTHER)

    def test_a_dry_run_and_w0_take_none(self):
        self.passed('W0')
        self.hold()
        for args in (('run', '--step', 'W1'), ('preflight', '--apply')):
            p = self.go(*args)
            self.assertNotIn('another driver', p.stdout + p.stderr, args)
        self.assertEqual(self.lock.read_text(), self.OTHER)

    def test_the_lock_names_the_step_and_owes_no_finish(self):
        """F1 of the review of vc5-zc5: a step that passed ends its line."""
        self.passed('W0')
        self.go('run', '--step', 'W1', '--apply')
        first = self.lock.read_text().splitlines()[0]
        self.assertRegex(first, r'^pid \d+, %s W1 since \S+, owes nothing, log %s/W1\.log$' % (RUN, re.escape(str(self.e))))
        p = subprocess.run(['bash', '-c', 'source "$1"; lock_read', '-', str(HERE / 'fence-owed.sh')],
                           text=True, capture_output=True, env=dict(os.environ, HOME=str(self.home)))
        self.assertEqual(p.stdout, '%s\tnothing\t%s\n' % (RUN, self.e), p.stderr)

    def test_no_rollback_while_another_driver_runs(self):
        """The reviewer's case: no rollback PASS while W1 still runs."""
        self.hold(seconds=2)
        p = self.go('rollback', '--apply')
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertTrue(self.last(p).startswith('RESULT REFUSED rollback: another driver holds'), p.stdout)
        self.assertEqual(p.ssh, [])
        time.sleep(2.5)  # it has ended
        p = self.go('rollback', '--apply')
        self.assertNotIn('REFUSED', self.last(p), p.stdout + p.stderr)
        # Round 2 of the review: the end follows the journal; this run changed nothing.
        journal = (self.e / 'journal').read_text() if (self.e / 'journal').exists() else ''
        self.assertNotRegex(journal, r' intent (W1a|W3|W4|rocky-stopped|rocky-started)\b')
        self.assertRegex(self.lock.read_text().splitlines()[0], r'^pid \d+, %s rollback since \S+, owes nothing, log %s/journal$' % (RUN, re.escape(str(self.e))))

    def test_a_lock_that_cannot_be_written(self):
        """Only a step that undoes goes on (as fence-window.sh's finish)."""
        self.passed('W0')
        sync = self.b.fakebin / 'sync'
        sync.write_text('#!/bin/sh\ncase "$*" in *.hfs-fence.lock*) exit 1 ;; esac\nexec /usr/bin/sync "$@"\n')
        sync.chmod(0o755)
        p = self.go('run', '--step', 'W1', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('RESULT REFUSED W1: cannot write %s' % self.lock, self.last(p))
        p = self.go('rollback', '--apply')
        self.assertNotIn('REFUSED', self.last(p), p.stdout + p.stderr)


# --- the real steps against fake hosts --------------------------------------------
#
# The harness runs the real driver (main, run_step and every step function)
# with ssh replaced by FAKE_SSH on PATH and vms.sh replaced in a copy of the
# tools directory. FAKE_SSH answers like f3, Rocky and the guest, and logs
# every remote command with what its stdin carried (a tool, a heredoc, a
# binary) to $T/ssh.log, so a test can tell read-only calls from changes.

FAKE_SSH = r"""#!PYTHON -S
import hashlib, json, os, sys, time
T = os.environ['T']
sys.path.insert(0, 'LABDIR')
import nfs7_recorded as R  # the chain's bookkeeping: harness_read and harness_write only (p65)
cmd = sys.argv[-1]
host = sys.argv[-2]
data = sys.stdin.buffer.read() if not sys.stdin.isatty() else b''
kind = None
if data:
    kind = json.load(open(T + '/kinds.json')).get(hashlib.sha256(data).hexdigest())
    if kind is None:
        kind = 'heredoc:' + data.decode(errors='replace').splitlines()[0]
with open(T + '/ssh.log', 'a') as f:
    f.write(json.dumps({'host': host, 'cmd': cmd, 'stdin': kind,
                        'sha': hashlib.sha256(data).hexdigest() if data else None,
                        'state': R.harness_read(T, 'state')}) + '\n')
# The whole-chain test (B7): while the hosts are in the state the recordings
# were made in (start), a recorded answer wins; a tool's apply (other than
# pin-check's marker) moves the hosts to a new state. The bookkeeping holds
# labels of R.HARNESS only (p65, nfs7_fakescan), never an answer.
if os.path.exists(T + '/recorded.json'):
    state = R.harness_read(T, 'state')
    if state == R.harness_read(T, 'start'):
        for a in json.load(open(T + '/recorded.json')):
            if a['host'] == host and a['cmd'] == ' '.join(cmd.split()) \
                    and (a['sha'] == (hashlib.sha256(data).hexdigest() if data else None)):
                sys.stdout.write(a['out'])
                sys.exit(a['rc'])
    step = R.harness_read(T, 'step')
    if ' -- ' in cmd and '--apply' in cmd.split() and cmd.split(' -- ', 1)[1].split()[0] != 'pin-check' \
            and not state.startswith('in %s, ' % step):
        # One state per apply from its first change on: poll order never splits it.
        # A state outside R.HARNESS is a KeyError: add it to R.STATE_CHANGES.
        R.harness_write(T, 'state', R.HARNESS['in %s, from %s %s on' % (step, kind, cmd.split(' -- ', 1)[1].split()[0])])
args = cmd.split(' -- ', 1)[1].split() if ' -- ' in cmd else []
apply = '--apply' in args
st = T + '/state/'
def get(name, default):
    return open(st + name).read().strip() if os.path.exists(st + name) else default
def put(name, value):
    open(st + name, 'w').write(value)
def out(text):
    sys.stdout.write(text)
    sys.stdout.flush()
if host == 'root@rocky.lan' and os.path.exists(T + '/rocky-no-ssh'):
    sys.exit(255)  # ssh: Rocky runs but does not answer (B1, section 8)
if kind == 'nfs7-rocky.sh' and os.path.exists(T + '/rocky-unreachable'):
    sys.exit(255)  # ssh: Rocky cannot be reached
if kind == "heredoc:echo '== vm list'; vm list" and os.path.exists(T + '/snap-fails'):
    sys.exit(255)  # ssh: the f3 snapshot cannot be read
if (os.path.exists(T + '/real') and kind in ('nfs7-serve.sh', 'nfs7-jail.sh', 'nfs7-client.sh', 'homelabfs.bin', 'nfs7-client.py')) or \
        (os.path.exists(T + '/real-net') and kind == 'nfs7-net.sh' and args):
    # Real hosts' state (r3 W4): the tool runs in its host's fake root, and
    # staging writes there, so a dry run sees only what earlier applies left.
    # real-net (B7): nfs7-net.sh runs too, on a fake f3 built from evidence.
    import re, subprocess
    side = 'rocky' if kind.startswith('nfs7-client') else 'f3'
    root = open(T + '/root-' + side).read().strip()
    text = data.decode().replace('\nROOT=\n', '\nROOT=%s\n' % root, 1).encode() if kind.endswith('.sh') else data
    if args:
        env = {'PATH': '%s/%s-bin:/usr/bin:/bin:/usr/sbin:/sbin' % (T, side), 'FAKE': '%s/%s-fake' % (T, side), 'LC_ALL': 'C'}
        sys.exit(subprocess.run(['sh' if side == 'f3' else 'bash', '-s', '--'] + args, input=text, env=env).returncode)
    path = root + re.search(r"cat >([^ ']+)", cmd).group(1)
    os.makedirs(os.path.dirname(path), mode=0o700, exist_ok=True)
    open(path, 'wb').write(text)
    os.chmod(path, 0o700 if kind == 'homelabfs.bin' else 0o600)
    if kind == 'nfs7-client.py':
        os.chmod(os.path.dirname(os.path.dirname(path)), 0o700)
    sys.exit(0)
if kind in ('nfs7-serve.sh', 'nfs7-client.sh', 'nfs7-rocky.sh') and not args:
    sys.exit(0)  # staged by cat, not run
if kind == 'nfs7-serve.sh':
    act = args[0]
    if apply and os.path.exists(T + '/serve-fails-' + act):
        out('FAIL %s (fake)\n' % act)
        sys.exit(1)  # that nfs7-serve.sh action fails on f3 (batch review 6, N4)
    if act == 'status':
        mode = get('mode', 'run')
        out('LIFETIME life-1 MODE %s\nALIVE yes PID 7\nRSS 300000\nSWAP 0\n' % mode)
        if mode == 'run':
            out('NFSSTATUS {"calls": 9, "jukebox_replies": 1, "dropped_replies": 0, "refused_connections": %d, '
                '"serving": true, "client": "172.31.254.2"}\n' % int(get('refused', '0')))
    elif apply and act == 'start':
        put('mode', 'refuse-all' if '--refuse-all' in args else 'run')
    elif apply and act in ('fail', 'hung'):
        put('failed', '1')
        if act == 'hung':
            put('mode', 'refuse-all')
    elif apply and act == 'stop' and '--restart' in args:
        put('mode', 'run')
    elif apply and act == 'stop' and '--then-refuse-all' in args:
        put('mode', 'refuse-all')
    sys.exit(0)
if kind == 'nfs7-client.sh':
    if args[0] == 'mountstats':
        out(open(T + '/rec/mountstats-' + get('read', 'put')).read())  # READ counts only after an O_DIRECT read
    if args[0] != 'workload' or not apply:
        sys.exit(0)
    name = args[args.index('--') + 1]
    put('read', 'direct' if name == 'verify' and '--direct' in args else 'put')
    if name == 'writer':
        if os.path.exists(st + 'failed'):
            os.unlink(st + 'failed')
        for i in range(3):
            out('PROGRESS writer %d write ok 1.0\n' % (i + 1))
        deadline = time.time() + 60
        while not os.path.exists(st + 'failed') and time.time() < deadline:
            time.sleep(0.05)
        out('ERROR writer 4 write EIO 1000.0\nRESULT {"error": "EIO", "ok": true}\n')
    elif name == 'verify' and get('mode', 'run') == 'refuse-all':
        out('ERROR verify 1 read EIO 10.0\nRESULT {"error": "EIO", "ok": false}\n')
    else:
        out('PROGRESS %s 1 op ok 1.0\nRESULT {"ok": true, "sha256": "ab", "wait_s": 1.0}\n' % name)
    sys.exit(0)
if kind == 'nfs7-rocky.sh' and os.path.exists(T + '/rocky-fails-' + args[0]):
    out('FAIL %s (fake)\n' % args[0])
    sys.exit(1)  # that nfs7-rocky.sh action fails on Rocky (B6 wiring)
if kind == 'nfs7-rocky.sh':
    sys.exit(3 if args[0] == 'pin-check' and os.path.exists(T + '/rocky-pinned') else 0)
if kind == 'nfs7-net.sh' and apply and args[0] == 'rollback' and os.path.exists(T + '/net-rollback-fails'):
    sys.exit(1)  # W3's rollback fails on f3 (undo-w3, B6)
if kind == 'nfs7-net.sh' and apply and args[0] == 'rollback' and os.path.exists(T + '/switch-stays') and '--keep-switch' not in args:
    sys.exit(1)  # only the switch's part of it does
if kind == 'nfs7-net.sh' and args[0] == 'rollback':
    if os.path.exists(T + '/net-pinned' + ('--keep-switch' if '--keep-switch' in args else '')):
        sys.exit(3)
if kind == 'nfs7-net.sh' and apply and args[0] == 'nic-apply':
    put('nic', '1')  # W3: rocky.conf has network1, Rocky's next start is phase C
if kind == 'nfs7-net.sh' and apply and args[0] == 'rollback' and os.path.exists(st + 'nic'):
    os.unlink(st + 'nic')
if kind == 'nfs7-jail.sh':
    if apply and os.path.exists(T + '/jail-pinned-' + args[0]):
        sys.exit(3)
    sys.exit(1 if os.path.exists(T + '/jail-fails-' + args[0]) and (apply or args[0] == 'verify') else 0)
if kind in ('nfs7-net.sh', 'rocky-iormesh-check.sh'):
    sys.exit(0)
if kind == "heredoc:echo '== vm list'; vm list":
    out(open(T + '/snap').read())
    sys.exit(0)
if kind == 'heredoc:c=/zroot/bhyve/rocky/rocky.conf':
    out(open(T + '/f3pre').read())
    sys.exit(0)
if kind == "heredoc:echo '== uname'; uname -r":
    out(open(T + '/rpre').read())
    sys.exit(0)
def rec(name):
    return open(T + '/rec/' + name).read()
answers = {
    'test -e /var/tmp/hfs-nfs7-PINNED': (None, 0 if os.path.exists(T + '/f3-pinned') else 1),
    'doas -n zrepl status --mode dump': (rec('zrepl'), 0),
    'who': (rec('who'), 0),
    'true': ('', 0),
    'uname -r': (rec('kernel'), 0),
    'uname -a': (rec('guest-uname'), 0),
    'ip -br link': (rec('links-C'), 0),
    'uname -r; findmnt -n -t nfs,nfs4 || true': (rec('kernel'), 0),
}
if cmd.startswith('doas -n cat /var/tmp/hfs-nfs7-keep/') and cmd.endswith('/rocky.conf.before'):
    # W3's second copy: nic-apply's byte copy exists only after its apply.
    answers[cmd] = (rec('conf-copy'), 0) if os.path.exists(st + 'nic') else ('', 1)
if cmd in answers:
    text, rc = answers[cmd]
    out(text or '')
    sys.exit(rc)
if cmd.startswith('doas -n grep -F'):
    out(rec('devices-' + ('C' if os.path.exists(st + 'nic') else 'A')))
elif cmd.startswith('mkdir -m 0755'):
    out(hashlib.sha256(data).hexdigest() + '\n')
elif '-test.list' in cmd:
    out('TestSendQueueCountsUnacknowledgedBytes\n')
elif '-test.run' in cmd:
    out('=== RUN   TestSendQueueCountsUnacknowledgedBytes\n--- PASS: TestSendQueueCountsUnacknowledgedBytes (0.01s)\nPASS\n')
elif cmd.startswith('doas -n zfs list'):
    ds = cmd.split()[-1].split('zroot/bhyve/', 1)[-1]
    out(json.loads(rec('guids.json')).get(ds, '') + '\n')
sys.exit(0)
"""

FAKE_SSH = FAKE_SSH.replace('PYTHON', sys.executable, 1).replace('LABDIR', str(HERE), 1)

# vms.sh's log line and, in the whole chain (B7), its state move: Python, so
# the bookkeeping goes through R.harness_read and R.harness_write only (p65).
# In the chain, a stop also checks the assumed stopped snapshot: snap-stopped
# must be fx.snapshot_after_stop(snap-running), the one named ASSUMED helper,
# and nothing else; any other content stops vms.sh loudly.
FAKE_VMS_STATE = r"""#!PYTHON -S
import json, os, sys
T = os.environ['T']
sys.path.insert(0, 'LABDIR')
import nfs7_recorded as R
args = sys.argv[1:]
state = R.harness_read(T, 'state')
with open(T + '/ssh.log', 'a') as f:
    f.write(json.dumps({'host': 'local', 'cmd': 'vms.sh ' + ' '.join(args), 'stdin': None, 'state': state}) + '\n')
if args[:1] == ['--approved-action'] and state is not None:
    step = R.harness_read(T, 'step')
    if not state.startswith('in %s, ' % step):
        R.harness_write(T, 'state', R.HARNESS['in %s, from vms.sh %s on' % (step, args[1])])
    if args[1] in ('stop-rocky', 'stop-lab'):
        R.check_stopped_snapshot(T)
"""
FAKE_VMS_STATE = FAKE_VMS_STATE.replace('PYTHON', sys.executable, 1).replace('LABDIR', str(HERE), 1)

FAKE_VMS = r"""#!/bin/sh
# The log line and the chain's state move (FAKE_VMS_STATE); it stops loudly on a bad label.
vms-state "$@" || exit 1
case "$*" in
"--approved-action stop-rocky") cp "$T/snap-stopped" "$T/snap" ;;
"--approved-action start-rocky") if [ -e "$T/state/nic" ]; then cp "$T/snap-C" "$T/snap"; else cp "$T/snap-running" "$T/snap"; fi ;;
"--approved-action start-guest0") cp "$T/snap-guest" "$T/snap" ;;
"--approved-action stop-lab") cp "$T/snap-stopped" "$T/snap" ;;
esac
# real-net (B7): the fake f3's own `vm list` follows the stop and the start.
if [ -e "$T/real-net" ]; then
	case "$*" in
	"--approved-action stop-rocky") cp "$T/f3-fake/vm-list-stopped" "$T/f3-fake/vm-list" ;;
	"--approved-action start-rocky") cp "$T/f3-fake/vm-list-running" "$T/f3-fake/vm-list" ;;
	esac
fi
exit 0
"""

STEPS = ['W0', 'W1', 'W1a', 'W1b', 'W2', 'W3', 'W4', 'W5', 'W5b', 'W5c', 'W6', 'W7', 'W8', 'W9']
TOOL_KINDS = {'nfs7-net.sh', 'nfs7-jail.sh', 'nfs7-rocky.sh', 'nfs7-serve.sh', 'nfs7-client.sh'}
READ_ONLY_HEREDOCS = {"heredoc:echo '== vm list'; vm list", 'heredoc:c=/zroot/bhyve/rocky/rocky.conf',
                      "heredoc:echo '== uname'; uname -r"}
READ_ONLY_CMDS = [r'doas -n zrepl status --mode dump', r'test -e /var/tmp/hfs-nfs7-PINNED', r'who', r'true',
                  r'uname -r', r'uname -a', r'ip -br link', r'uname -r; findmnt -n -t nfs,nfs4 \|\| true',
                  r'doas -n grep -F "bhyve devices:" /zroot/bhyve/rocky/vm-bhyve\.log',
                  r'doas -n zfs list -H -t snapshot -o guid -s creation \S+',
                  r'doas -n cat /var/tmp/hfs-nfs7-keep/%s/rocky\.conf\.before' % RUN]


def read_only(e):
    """True for a call that cannot change f3, Rocky, f2 or the guest: a
    tool's dry run, a reviewed read-only heredoc or check, a listed read."""
    cmd, kind = e['cmd'], e['stdin']
    if e['host'] == 'local':
        return cmd == 'vms.sh --dry-run start-guest0'
    if kind in TOOL_KINDS:
        return cmd.startswith(('doas -n /bin/sh -s -- ', 'bash -s -- ')) and '--apply' not in cmd.split()
    if kind == 'rocky-iormesh-check.sh':
        return cmd == 'bash -s'
    if kind in READ_ONLY_HEREDOCS:
        return cmd in ('doas -n /bin/sh -s', 'bash -s')
    if kind is None:
        return any(re.fullmatch(r, cmd) for r in READ_ONLY_CMDS)
    return False


PIN_CHECK = 'nfs7-rocky.sh pin-check --run %s --apply' % RUN


def changes(entries):
    """The calls that can change a host, less Rocky's pin-check, whose apply
    only writes or clears Rocky's own PINNED marker (section 5a)."""
    return {c for c, e in zip(calls(entries), entries) if not read_only(e)} - {PIN_CHECK}


class Hosts:
    """A temporary workstation: the tools directory (vms.sh faked), fake ssh,
    an evidence directory, and the hosts' answers."""

    def __init__(self, cleanup):
        self.t = Path(tempfile.mkdtemp(prefix='nfs7-hosts-'))
        cleanup(shutil.rmtree, self.t, True)
        self.e, self.lab, fakebin = self.t / 'e', self.t / 'lab', self.t / 'bin'
        for d in (self.lab, fakebin, self.t / 'state'):
            d.mkdir()
        for f in HERE.iterdir():
            if f.name.startswith('nfs7-') or f.name in ('rocky-iormesh-check.sh', 'fence-owed.sh'):
                shutil.copy(f, self.lab / f.name)
        for name, body in (('vms.sh', FAKE_VMS), ('../bin/ssh', FAKE_SSH), ('../bin/vms-state', FAKE_VMS_STATE)):
            (self.lab / name).write_text(body)
            (self.lab / name).chmod(0o755)
        for name in ('hbin', 'nft'):
            (self.t / name).write_bytes(name.encode() * 10)
        kinds = {sha(self.lab / f.name): f.name for f in self.lab.iterdir()}
        kinds.update({sha(self.t / 'hbin'): 'homelabfs.bin', sha(self.t / 'nft'): 'nfsfront.test.bin'})
        (self.t / 'kinds.json').write_text(json.dumps(kinds))
        for name, phase in (('running', 'A'), ('stopped', 'B'), ('guest', 'B guest'), ('C', 'C')):
            (self.t / ('snap-' + name)).write_text(fx.snapshot(phase))
        (self.t / 'f3pre').write_text(fx.f3_pre('A'))
        (self.t / 'rpre').write_text(fx.rocky_pre('A'))
        rec = self.t / 'rec'
        rec.mkdir()
        for name, text in (('zrepl', fx.zrepl_dump()), ('kernel', fx.kernel() + '\n'),
                           ('devices-A', fx.devices_line('A')), ('devices-C', fx.devices_line('C')),
                           ('links-C', fx.ip_link_c()), ('guids.json', json.dumps(fx.guids())),
                           ('mountstats-put', fx.mountstats_w7('put')), ('mountstats-direct', fx.mountstats_w7_direct()),
                           ('who', fx.who()), ('conf-copy', fx.conf_copy_r3()), ('guest-uname', fx.NOT_RECORDED['uname -a@hfs-test0'])):
            (rec / name).write_text(text)
        self.world('running')
        # HOME: a lock of its own (vc5). A window that a test cuts off owes its
        # rollback there, which must not refuse the next test's window.
        self.env = dict(os.environ, T=str(self.t), SCRIPT=str(SCRIPT), LABDIR=str(self.lab), HOME=str(self.t),
                        PATH='%s:%s' % (fakebin, os.environ['PATH']), HFS_NFS_WATCHDOG='1',
                        HFS_NFS_WATCHDOG_GRACE='1', HFS_NFS7_POLL='0', HFS_NFS7_MEM_RETRY='0',
                        HFS_NFS7_MEM_WAIT='0', HFS_NFS7_REPL_WAIT='0')

    def world(self, rocky, pinned=False, rocky_only=False, *faults):
        """Rocky running (phase A), stopped (B) or C; pinned: Rocky's pin-check sees a mount
        and (unless rocky_only) the f3 marker exists; faults: rocky-unreachable,
        snap-fails."""
        shutil.copy(self.t / ('snap-%s' % rocky), self.t / 'snap')
        for f in ('f3-pinned', 'rocky-pinned', 'rocky-unreachable', 'snap-fails', 'rocky-no-ssh'):
            (self.t / f).unlink(missing_ok=True)
        if pinned:
            (self.t / 'rocky-pinned').touch()
            if not rocky_only:
                (self.t / 'f3-pinned').touch()
        for f in faults:
            (self.t / f).touch()

    def bash(self, body, *args, timeout=240):
        """Source the driver with this tools directory, then run BODY."""
        prelude = 'source "$SCRIPT"\nLAB=$LABDIR\n' + ('REPO=$REPODIR\n' if 'REPODIR' in self.env else '')
        return subprocess.run(['bash', '-c', prelude + body, 'nfs7-window.sh'] + list(args), text=True,
                              capture_output=True, timeout=timeout, env=self.env, stdin=subprocess.DEVNULL)

    def main(self, *args, timeout=240):
        p = self.bash('main "$@"', *(list(args) + ['--run', RUN, '--evidence', str(self.e)]), timeout=timeout)
        return p

    def log(self):
        f = self.t / 'ssh.log'
        entries = [json.loads(l) for l in f.read_text().splitlines()] if f.exists() else []
        f.unlink(missing_ok=True)
        return entries

    def journal(self):
        f = self.e / 'journal'
        return f.read_text().splitlines() if f.exists() else []


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


FILL_README = (fx.REC_R2.parent / 'README.md').read_text()  # r2's fill README, recorded


def produce(cls):
    """The whole window W0-W9 with --apply through the real steps. Returns
    the hosts, per step the journal lines after it, and per step the calls."""
    h = Hosts(cls.addClassCleanup)
    p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
    if p.returncode:
        raise AssertionError(p.stderr)
    after, logs = {}, {}
    (h.e / 'README.md').write_text(FILL_README)  # the fill's own README; W9 must keep it
    h.log()
    for step in STEPS:
        if step == 'W0':
            p = h.main('preflight')
        elif step == 'W9':
            p = h.main('cleanup', '--apply')
        else:
            p = h.main('run', '--step', step, '--apply')
        if p.returncode:
            raise AssertionError('%s\n%s\n%s' % (step, p.stdout[-3000:], p.stderr[-2000:]))
        after[step] = h.journal()
        logs[step] = h.log()
    return h, after, logs


def calls(entries):
    return ['%s %s' % (e['stdin'] or e['host'], ' '.join(e['cmd'].split(' -- ', 1)[-1].split())) for e in entries]


class Rollback(unittest.TestCase):
    """Rollback and W9 on journals the real steps wrote (never by hand)."""

    @classmethod
    def setUpClass(cls):
        cls.h, cls.after, cls.logs = produce(cls)

    def rollback(self, journal, rocky, pinned=False, apply=True):
        h = self.h
        h.world(rocky, pinned)
        (h.e / 'journal').write_text('\n'.join(journal) + '\n')
        h.log()
        p = h.main('rollback', *(['--apply'] if apply else []))
        return p, h.log()

    def test_w9_keeps_the_fill_readme(self):
        self.assertEqual((self.h.e / 'README.md').read_text(), FILL_README)
        self.assertTrue((self.h.e / 'W9-README.md').read_text().startswith('# NFS7 window %s' % RUN))
        (self.h.e / 'W9-README.2.md').write_text('kept')
        p = self.h.bash('E=%s; w9_readme' % self.h.e)
        self.assertEqual(p.stdout.strip(), str(self.h.e / 'W9-README.3.md'))

    def test_w3_takes_the_second_copy(self):
        """The plan's second copy in W3/ (r3's operator took it by hand):
        f3's byte copy, read only, its SHA-256 W0's conf_sha."""
        d = self.h.e / 'W3'
        conf_sha = json.loads((self.h.e / 'W0-preflight/facts.json').read_text())['conf_sha']
        self.assertEqual((d / 'rocky.conf.before').read_text(), fx.conf_copy_r3())
        self.assertEqual((d / 'rocky.conf.before.sha256').read_text().strip(), conf_sha)
        self.assertEqual(sha(d / 'rocky.conf.before'), conf_sha)
        w3 = calls(self.logs['W3'])
        self.assertIn('f3 doas -n cat /var/tmp/hfs-nfs7-keep/%s/rocky.conf.before' % RUN, w3)
        self.assertFalse([e['cmd'] for e in self.logs['W3'] if 'rocky.conf.before' in e['cmd'] and not read_only(e)])

    def test_the_real_steps_journal_volume_w6_and_its_verdict(self):
        w4 = self.after['W4']
        self.assertIn('intent vol w6', ' '.join(w4))
        self.assertEqual(len([l for l in self.after['W9'] if l.endswith(' intent vol w6')]), 1)
        self.assertIn('result vol w6 passed', ' '.join(self.after['W7']))

    def test_after_w7_rollback_stops_w6_and_its_dead_man(self):
        p, log = self.rollback(self.after['W7'], 'running')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        c = calls(log)
        self.assertIn('nfs7-serve.sh stop --run %s --name w6 --pin clear --apply' % RUN, c)
        self.assertIn('nfs7-client.sh ns-down --run %s --apply' % RUN, c)
        self.assertIn('W3 rollback skipped', p.stdout)

    def test_after_a_stop_in_w6_rollback_stops_w6(self):
        cut = self.after['W6']
        cut = cut[:next(i for i, l in enumerate(cut) if 'intent W6-3-writer' in l) + 1]
        p, log = self.rollback(cut, 'running')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('nfs7-serve.sh stop --run %s --name w6 --pin clear --apply' % RUN, calls(log))

    def test_cut_short_w5_rolls_back_in_reverse_order(self):
        """STOP during W5 (guest started, result missing): stop w6's dead-man,
        stop the lab, W3's rollback with Rocky stopped, then Rocky's start."""
        cut = self.after['W5']
        cut = cut[:next(i for i, l in enumerate(cut) if 'intent guest0-started' in l) + 1]
        p, log = self.rollback(cut, 'stopped')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        changes = [c for c, e in zip(calls(log), log) if not read_only(e)]
        self.assertEqual(changes, ['nfs7-serve.sh stop --run %s --name w6 --pin clear --apply' % RUN,
                                   'local vms.sh --approved-action stop-lab',
                                   'nfs7-jail.sh rollback --run %s --pin-clear --apply' % RUN,
                                   'nfs7-net.sh rollback --run %s --pin-clear --conf-sha %s --apply' % (RUN, fx.section(fx.f3_a(), 'rocky.conf sha256')[0]),
                                   'local vms.sh --approved-action start-rocky'])

    def failing(self, name):
        (self.h.t / name).touch()
        self.addCleanup((self.h.t / name).unlink)

    def rocky_back(self, cut):
        """Rollback of journal CUT with Rocky stopped: its changing calls."""
        p, log = self.rollback(cut, 'stopped')
        return p, [c for c, e in zip(calls(log), log) if not read_only(e)]

    CONF_SHA = fx.section(fx.f3_a(), 'rocky.conf sha256')[0]
    NET = 'nfs7-net.sh rollback --run %s --pin-clear --conf-sha %s ' % (RUN, CONF_SHA)
    START = 'local vms.sh --approved-action start-rocky'

    def test_a_failed_jail_rollback_still_starts_rocky(self):
        """Review of r8, N1: rocky.conf goes back to W0's bytes, so Rocky
        needs no switch; the switch stays; Rocky starts; still rc 1."""
        self.failing('jail-fails-rollback')
        for step in ('W3', 'W2'):
            with self.subTest(step):
                p, c = self.rocky_back(self.after[step])
                self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
                self.assertEqual(c[-2:], [self.NET + '--keep-switch --apply', self.START])
                self.assertNotIn(self.NET + '--apply', c, 'the switch stays')
                self.assertIn('jail is not removed', p.stdout)

    def test_a_failed_switch_destroy_still_starts_rocky(self):
        self.failing('switch-stays')
        p, c = self.rocky_back(self.after['W3'])
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertEqual(c[-3:], [self.NET + '--apply', self.NET + '--keep-switch --apply', self.START])

    def test_rocky_stays_stopped_when_its_conf_is_not_w0s(self):
        self.failing('net-rollback-fails')
        self.failing('jail-fails-rollback')
        p, c = self.rocky_back(self.after['W3'])
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertNotIn(self.START, c)
        self.assertIn("rocky.conf is not proven to be W0's; Rocky is not started", p.stdout)
        # bc5 review round 3, N3: section 7 is the evidence layout.
        self.assertIn("compare it with the byte copy (W3's Rollback in the plan)", p.stdout)

    def test_a_pin_seen_by_the_jail_tool_starts_nothing(self):
        """The pin rules come first: nfs7-jail.sh's exit 3 ends the rollback."""
        self.failing('jail-pinned-rollback')
        p, c = self.rocky_back(self.after['W3'])
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        self.assertFalse([x for x in c if x.startswith('nfs7-net.sh') or x == self.START])

    def test_a_failed_jail_rollback_keeps_the_switch_while_rocky_runs(self):
        self.failing('jail-fails-rollback')
        for step in ('W1a', 'W3'):
            p, log = self.rollback(self.after[step], 'running')
            self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
            self.assertFalse([x for x in calls(log) if x.startswith('nfs7-net.sh') or 'start-rocky' in x])

    def test_the_switch_goes_once_rocky_conf_is_w0s(self):
        """Review 2, P2: a rollback whose jail part fails starts Rocky on W0's
        rocky.conf; the next one, Rocky running, removes the switch, or says
        that it stays and ends with 1."""
        (self.h.t / 'jail-fails-rollback').touch()
        p, _ = self.rocky_back(self.after['W3'])
        (self.h.t / 'jail-fails-rollback').unlink()
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        for fails in (True, False):
            if fails:
                (self.h.t / 'switch-stays').touch()
            else:
                (self.h.t / 'switch-stays').unlink()
            p = self.h.main('rollback', '--apply')
            c = calls(self.h.log())
            self.assertEqual(p.returncode, int(fails), p.stdout + p.stderr)
            self.assertIn(self.NET + '--apply', c)
            self.assertNotIn(self.START, c)
            self.assertEqual('W3 rollback skipped' in p.stdout, fails)

    def test_a_pin_seen_by_the_net_tool_ends_as_pinned(self):
        """Review 2, P3 and P4: exit 3 of each call of W3's rollback."""
        for name, more, step, rocky in (('net-pinned', (), 'W3', 'stopped'), ('net-pinned', (), 'W1a', 'running'),
                                        ('net-pinned--keep-switch', ('jail-fails-rollback',), 'W3', 'stopped')):
            with self.subTest(name=name, step=step):
                for f in (name,) + more:
                    (self.h.t / f).touch()
                p, log = self.rollback(self.after[step], rocky)
                for f in (name,) + more:
                    (self.h.t / f).unlink()
                self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
                self.assertEqual(calls(log)[-1], 'nfs7-serve.sh pin --run %s --set --apply' % RUN)
                self.assertNotIn(self.START, calls(log))

    def test_w3_rollback_skipped_while_rocky_runs(self):
        p, log = self.rollback(self.after['W5c'], 'running')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('W3 rollback skipped', p.stdout)
        self.assertIn(self.NET + '--apply', p.stdout, 'the command for later')
        c = calls(log)
        self.assertIn('nfs7-rocky.sh rollback --run %s --apply' % RUN, c)
        self.assertIn('nfs7-jail.sh rollback --run %s --pin-clear --apply' % RUN, c)  # needs no Rocky stop
        self.assertFalse([x for x in c if x.startswith('nfs7-net.sh') or 'start-rocky' in x])

    def test_pinned_stop_rolls_nothing_back(self):
        p, log = self.rollback(self.after['W8'], 'running', pinned=True)
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        changes = [c for c, e in zip(calls(log), log) if not read_only(e)]
        self.assertEqual(changes, ['nfs7-serve.sh pin --run %s --set --apply' % RUN])
        self.assertTrue((self.h.e / 'PINNED.md').read_text().startswith('PINNED %s' % RUN))
        self.assertEqual((self.h.e / 'README.md').read_text(), FILL_README)

    def test_rocky_pin_without_f3_marker_stops_rollback_and_w9(self):
        """Section 5a: a mount only Rocky's pin-check sees (no f3 marker yet)
        holds the pin: rollback and W9 return 3 and change only the marker.
        (Replaces round 1's test_pinned_stop_rolls_nothing_back variant that
        set the f3 marker, which short-circuits before pin-check.)"""
        h = self.h
        for action in (['rollback', '--apply'], ['cleanup', '--apply']):
            with self.subTest(action=action[0]):
                h.world('running', pinned=True, rocky_only=True)
                (h.e / 'journal').write_text('\n'.join(self.after['W8']) + '\n')
                h.log()
                p = h.main(*action)
                self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
                log = h.log()
                self.assertEqual(changes(log), {'nfs7-serve.sh pin --run %s --set --apply' % RUN})
                self.assertIn(PIN_CHECK, calls(log))

    def test_pin_state_fails_closed(self):
        """Restored from round 1 (deleted in 53a45a9), on the Hosts rig:
        pin-check unreachable or an unreadable f3 snapshot is held; clear
        only when Rocky is stopped or its pin-check says not pinned."""
        h = self.h
        body = 'APPLY=1 AF=(--apply) RUN=%s E=%s\npin_state\n' % (RUN, h.e)
        for world, want in ((('running', False, False, 'rocky-unreachable'), 'held'),
                            (('running', False, False, 'snap-fails'), 'held'),
                            (('stopped', False, False, 'snap-fails'), 'held'),
                            (('running', True, True), 'held'),
                            (('running',), 'clear'),
                            (('stopped', False, False, 'rocky-unreachable'), 'clear')):
            with self.subTest(world=world):
                h.world(*world)
                p = h.bash(body)
                self.assertEqual(p.stdout.strip(), want, p.stderr)
        h.world('running')

    def test_stop_clean_refused_while_pinned(self):
        """Restored from round 1 (deleted in 53a45a9), on the Hosts rig:
        stop_clean with the pin held (Rocky's pin-check only) calls nothing
        that changes a host and returns 3."""
        h = self.h
        for world in (('running', True, True), ('running', False, False, 'rocky-unreachable'),
                      ('running', False, False, 'snap-fails')):
            with self.subTest(world=world):
                h.world(*world)
                h.log()
                p = h.bash('APPLY=1 AF=(--apply) RUN=%s E=%s STEP=W6\nstop_clean w6; echo rc=$?\n' % (RUN, h.e))
                self.assertIn('rc=3', p.stdout, p.stderr)
                log = h.log()
                self.assertEqual(changes(log), set())
                self.assertFalse([c for c in calls(log) if 'stop' in c])
        h.world('running')

    def test_w9_cleans_w6_after_it_passed(self):
        c = calls(self.logs['W9'])
        self.assertIn('nfs7-serve.sh cleanup --run %s --name w6 --pin clear --apply' % RUN, c)


class W3Copy(unittest.TestCase):
    """W3's second copy fails closed: a byte copy that is not W0's, or an
    earlier copy in W3/ that differs, stops W3; neither is overwritten."""

    def setUp(self):
        h = self.h = Hosts(self.addCleanup)
        p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        for step in ('W0', 'W1', 'W1a', 'W1b', 'W2'):
            p = h.main('preflight') if step == 'W0' else h.main('run', '--step', step, '--apply')
            self.assertEqual(p.returncode, 0, p.stdout[-2000:])

    def test_dry_run_prints_the_copy(self):
        p = self.h.main('run', '--step', 'W3')
        self.assertEqual(p.returncode, 0, p.stdout[-2000:])
        self.assertIn('+ copy f3:/var/tmp/hfs-nfs7-keep/%s/rocky.conf.before (read-only)' % RUN, p.stdout)
        self.assertFalse((self.h.e / 'W3/rocky.conf.before').exists())

    def test_a_byte_copy_other_than_w0s_stops_w3(self):
        (self.h.t / 'rec/conf-copy').write_text(fx.conf_copy_r3() + fx.rocky_conf_file())
        p = self.h.main('run', '--step', 'W3', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout[-2000:])
        self.assertIn("is not W0's", p.stdout)
        self.assertFalse((self.h.e / 'W3/rocky.conf.before').exists())

    def test_an_earlier_copy_that_differs_is_kept(self):
        d = self.h.e / 'W3'
        d.mkdir()
        (d / 'rocky.conf.before').write_text(fx.rocky_conf_file())
        p = self.h.main('run', '--step', 'W3', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout[-2000:])
        self.assertIn('exists and differs', p.stdout)
        self.assertEqual((d / 'rocky.conf.before').read_text(), fx.rocky_conf_file())


class DryRun(unittest.TestCase):
    """Plan section 4: without --apply only read-only checks reach a host.
    Every driver action runs as a dry run on every journal state the real
    steps produced (each prefix of the full window's journal: an apply cut
    short leaves a prefix, and W5's failure leaves a prefix too), with Rocky
    running, stopped, and with the pin held. Prefixes that end in a workload
    line ("intent W6-2-writer") are skipped: rollback and W9 read only step,
    volume and guest lines (journaled, volumes), so they equal the prefix
    before them. With the pin held both return before they read the journal
    (section 5a), so the pinned worlds run on the full journal only."""

    @classmethod
    def setUpClass(cls):
        cls.h, cls.after, cls.logs = produce(cls)

    def test_the_classifier_sees_changes(self):
        self.h.world('running')
        (self.h.e / 'journal').write_text('\n'.join(self.after['W7']) + '\n')
        self.h.log()
        self.h.main('rollback', '--apply')
        self.assertTrue([e for e in self.h.log() if not read_only(e)])

    def test_every_action_on_every_journal_state(self):
        h = self.h
        full = self.after['W9']
        states = h.t / 'states'
        states.mkdir(exist_ok=True)
        for k in range(len(full) + 1):
            if k and re.search(r' (intent|result) W[0-9]+[abc]?-', full[k - 1]):
                continue
            (states / ('%04d' % k)).write_text(''.join(l + '\n' for l in full[:k]))
        body = r"""
APPLY=0 AF=() RUN=%s E=%s
[ ! -e "$T/f3-pinned" ] || ls "$T"/states/* | head -n -1 | xargs rm -f
mark() { printf '{"host": "mark", "cmd": "%%s", "stdin": null}\n' "$*" >> "$T/ssh.log"; }
for j in "$T"/states/*; do
	cp "$j" "$E/journal"
	mark "rollback ${j##*/}"; (STEP=rollback; rollback_all) >/dev/null 2>&1
	mark "w9 ${j##*/}"; (STEP=W9; w9) >/dev/null 2>&1
done
for s in %s; do
	mark "step $s"; (STEP=$s; mkdir -p "$E/$s"; "$(step_fn "$s")") >/dev/null 2>&1
done
true
""" % (RUN, h.e, ' '.join(STEPS))
        for world in (('running', False), ('stopped', False), ('running', True), ('stopped', True)):
            with self.subTest(world=world):
                h.world(*world)
                h.log()
                p = h.bash(body, timeout=600)
                self.assertEqual(p.returncode, 0, p.stderr)
                where, bad, seen = '', [], 0
                for e in h.log():
                    if e['host'] == 'mark':
                        where = e['cmd']
                        continue
                    seen += 1
                    if not read_only(e):
                        bad.append('%s: %s %s' % (where, e['stdin'] or e['host'], e['cmd']))
                self.assertGreater(seen, 50)
                self.assertEqual(bad, [])
        for action in (['rollback'], ['cleanup'], ['run', '--step', 'W7']):
            with self.subTest(action=action):
                h.world('stopped')
                (h.e / 'journal').write_text(''.join(l + '\n' for l in full))
                h.log()
                h.main(*action)
                self.assertEqual([e['cmd'] for e in h.log() if not read_only(e)], [])


class W1a(unittest.TestCase):
    """Fill r8 (B3): f3's side is made and proven before Rocky is stopped."""

    @classmethod
    def setUpClass(cls):
        h = cls.h = Hosts(cls.addClassCleanup)
        p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        assert p.returncode == 0, p.stderr
        for step in ('W0', 'W1'):
            p = h.main('preflight') if step == 'W0' else h.main('run', '--step', step, '--apply')
            assert p.returncode == 0, p.stdout[-2000:]
        cls.start = {n: (h.e / n).read_text() for n in ('state.json', 'journal')}

    def setUp(self):
        for n, text in self.start.items():
            (self.h.e / n).write_text(text)
        for f in self.h.t.glob('jail-fails-*'):
            f.unlink()
        self.h.world('running')
        self.h.log()

    def test_order_and_no_rocky_change(self):
        p = self.h.main('run', '--step', 'W1a', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        log = [e for e in self.h.log() if not read_only(e)]
        self.assertEqual([c.split(' --run ')[0] for c in calls(log) if ' --run ' in c],
                         ['nfs7-net.sh switch-apply', 'nfs7-jail.sh apply', 'nfs7-jail.sh self-test'])
        self.assertEqual({e['host'] for e in log}, {'f3'}, 'W1a changes f3 only, with Rocky running')

    def test_a_failed_self_test_stops_the_window_before_rocky(self):
        (self.h.t / 'jail-fails-self-test').touch()
        p = self.h.main('run', '--step', 'W1a', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('RESULT STOP W1a', p.stdout)
        c = calls(e for e in self.h.log() if not read_only(e))
        self.assertIn('nfs7-jail.sh rollback --run %s --pin-clear --apply' % RUN, c)
        self.assertEqual(c[-1].split(' --run ')[0], 'nfs7-net.sh rollback', 'the switch goes last, Rocky running')
        self.assertFalse([x for x in c if 'stop-rocky' in x])
        p = self.h.main('run', '--step', 'W1b')
        self.assertIn('W1b needs W1a passed', p.stderr)

    def test_a_changed_jail_stops_w3_and_w5b(self):
        (self.h.t / 'jail-fails-verify').touch()
        for body, msg in (('w3', "the server's jail is not as W1a left it"),
                          ('rocky_start() { :; }; slot_after() { :; }; rocky_wait() { touch "$T/waited"; }; w5b', "the server's jail changed")):
            with self.subTest(body[-3:]):
                p = self.h.bash('APPLY=1 AF=(--apply) RUN=%s E=%s STEP=W3; mkdir -p "$E/W3"\n%s; echo rc=$?' % (RUN, self.h.e, body))
                self.assertIn('rc=1', p.stdout, p.stdout + p.stderr)
                self.assertIn(msg, p.stdout)
                self.assertFalse((self.h.t / 'waited').exists())
                self.assertFalse([c for c in calls(self.h.log()) if 'nic-apply' in c])


class W6Checks(unittest.TestCase):
    """r7's second review, N1 and N2: W6.1's f3 count and W6.3's rules, each
    with a test that fails without it."""

    def setUp(self):
        self.b = Bash(self)

    def refusal(self, before, after):
        for name, n in (('count', before), ('count-after', after)):
            (self.b.t / name).write_text('%s\n' % n)
        return self.b.run('life() { :; }; client() { cp "$T/count-after" "$T/count"; }\n'
                          'serve() { echo "NFSSTATUS {\\"refused_connections\\": $(cat "$T/count")}"; }\n'
                          'w6_refusal; echo rc=$?')

    def test_w6_1_fails_when_f3_counts_the_probe(self):
        self.assertIn('rc=0', self.refusal(3, 3).stdout)
        p = self.refusal(3, 4)
        self.assertIn('rc=1', p.stdout)
        self.assertIn('f3 counted a refused connection (3 -> 4)', p.stdout)
        self.assertIn('rc=1', self.refusal('', '').stdout, 'no count read: fail closed')

    def jukebox(self, acted='fail', after=130, eio_ms=130000, status='"jukebox_replies": 4'):
        (self.b.t / 'e/W6').mkdir(parents=True, exist_ok=True)
        (self.b.t / 'e/W6/status.log').write_text(status + '\n')
        (self.b.t / 'e/W6/3-writer.out').write_text(
            'ERROR writer 4 write EIO %d.0\nRESULT {"error": "EIO", "ok": true}\n' % eio_ms)
        p = self.b.run('POLL=5 GRACE=10 WATCHDOG=120 SSH_S=2\n'
                          'life() { :; }; mnt() { :; }; umnt() { :; }; stop_clean() { :; };\n'
                          'workload() { echo "cap=$3"; WD_ACTED=%s PLANNED_AT=1000 W_FAILED_AT=%d; }\n'
                          'w6_jukebox_drill' % (acted, 1000 + after))
        return p.stdout + 'rc=%d' % p.returncode

    LIMIT, CAP, EIO_S = 140, 150, 147

    def test_w6_3_limits(self):
        self.assertIn('rc=0', self.jukebox(after=self.LIMIT))
        out = self.jukebox(after=self.LIMIT + 1)
        self.assertIn('rc=1', out)
        self.assertIn('fail came %d s after the hold' % (self.LIMIT + 1), out)
        self.assertIn('cap=%d' % self.CAP, out)
        self.assertIn('rc=0', self.jukebox(eio_ms=(self.EIO_S + 1) * 1000))
        self.assertIn('EIO after', self.jukebox(eio_ms=(self.EIO_S + 1) * 1000 + 1))

    def test_w6_3_accepts_only_the_watchdogs_fail(self):
        for acted in ('cap', 'hung', 'nodaemon', 'none', 'refused'):
            out = self.jukebox(acted=acted)
            self.assertIn('rc=1', out, acted)
            self.assertIn('the watchdog did not fail the held lifetime (%s)' % acted, out)
        self.assertIn('no JUKEBOX reply seen', self.jukebox(status='"jukebox_replies": 0'))

    def test_w6_3_limits_hold_for_two_seconds_per_ssh_call(self):
        """watch()'s loop in a model: sleep POLL, read the clock, two ssh
        calls, then the act. Every phase of the last completed operation and
        every ssh time up to 2 s stays within the limits and below the cap."""
        import itertools
        import math
        poll, wd = 5, 120
        for ssh, frac, part in itertools.product((0.0, 0.3, 0.7, 1.0, 1.5, 1.9, 2.0), (0.0, 0.3, 0.6, 0.99), (0.0, 0.5, 1.0)):
            clock = 1000 + frac
            clock += poll
            planned = last = math.floor(clock)          # the tick that plans the hold
            held = clock + 2 * ssh + ssh * part          # the hold acts somewhere in its call
            clock += 3 * ssh
            seen = False
            while True:
                clock += poll
                t = math.floor(clock)
                clock += 2 * ssh
                if not seen:
                    last, seen = t, True                 # an operation done before HELD is counted now
                self.assertFalse(t - last < wd and t - planned >= self.CAP, 'the cap came first (ssh %s s)' % ssh)
                if t - last >= wd:
                    break
            self.assertLessEqual(t - planned, self.LIMIT, 'ssh %s s' % ssh)
            eio = clock + ssh + 5                        # the fail's call, the client's next try
            self.assertLessEqual(eio - held, self.EIO_S + 1, 'ssh %s s' % ssh)


class ResultReaders(unittest.TestCase):
    """Task bc5: the driver's readers of a workload's RESULT line (result_of,
    w8_summary) skip a dry run's own last line, which holds no JSON."""

    def test_a_dry_runs_line_is_not_a_result(self):
        b = Bash(self)
        p = b.run('STEP=W8; mkdir -p "$E/W8/p1/a"\n'
                  'printf \'%s\\n\' \'RESULT {"ok": true}\' \'RESULT DRY RUN workload: nothing was done\' >"$E/W8/x.out"\n'
                  'cp "$E/W8/x.out" "$E/W8/p1/a/put.out"\n'
                  'echo "field=$(result_field x ok)"; w8_summary; echo "summary rc=$?"; cat "$E/W8/summary.json"')
        self.assertIn('field=True', p.stdout, p.stdout + p.stderr)
        self.assertIn('summary rc=0', p.stdout, p.stderr)
        self.assertEqual(json.loads(p.stdout.split('summary rc=0\n', 1)[1])['results'],
                         {'p1/a/put': {'ok': True}, 'x': {'ok': True}})


# The ends of a driver action (bc5 review round 1): the step's function, or the
# rollback's rollback_all, is replaced by one of these bodies. No host answer:
# each only returns, refuses, fails as bash does, or signals the driver.
ENDS = {'pass': 'return 0', 'fail': 'return 1', 'pinned': 'return 3', 'refused': 'die "test refusal"',
        'error': ': "$NO_SUCH_VARIABLE_IN_THE_TEST"', 'signal': 'kill -TERM $$; :'}
DRY = ' (dry run: nothing was done)'


def progress(name, e, apply):
    """Review round 2, B2: what an apply cut off without its own line adds
    (no parts named: the stubs replace the functions that name them)."""
    if not apply:
        return ''
    nxt = {'W9': 'cleanup --run %s' % RUN, 'undo-w3': 'undo-w3 --run %s --from nfs7-20261218-r5' % RUN}.get(
        name, 'rollback --run %s' % RUN)
    return '; changes of %s may be done (journal %s/journal); next: inspect, then nfs7-window.sh %s --evidence %s --apply' % (
        name, e, nxt, e)


def last_line(name, end, apply, e):
    """The driver's last stdout line and exit status for END of action NAME
    (evidence folder E)."""
    dry = '' if apply or name == 'W0' else DRY
    if end == 'pass':
        if apply or name == 'W0':
            return 'RESULT PASS %s' % name, 0
        return DRY_END % name, 0
    if end == 'refused':
        return 'RESULT REFUSED %s: test refusal%s' % (name, dry), 2
    if end == 'error':
        return 'RESULT STOP %s rc 127: ended without its own line (an error above)%s%s' % (
            name, progress(name, e, apply), dry), 127  # bash: unbound
    if end == 'signal':
        return 'RESULT STOP %s SIGTERM: ended by a signal, not finished%s%s' % (name, progress(name, e, apply), dry), 143
    rc = 1 if end == 'fail' else 3
    if name == 'rollback':
        if end == 'pinned':
            return 'RESULT STOP PINNED rollback' + dry, 3
        return 'RESULT STOP rollback rc 1' + ('' if dry else ' (failed resources kept)') + dry, 1
    if not apply:  # exit status 1 for a failed dry run, as before
        if name == 'W0':
            return 'RESULT STOP W0 rc %d (read-only: nothing to roll back)' % rc, 1
        return 'RESULT STOP %s (dry run: nothing to roll back)' % name, 1
    if end == 'pinned':
        return 'RESULT STOP PINNED %s' % name, 3
    if name == 'W5':
        return 'RESULT FAIL W5: W6-W8 do not run; next W5b, then W9', 1
    if name in ('W9', 'undo-w3'):  # round 2's sweep: no rollback ran, none is reported
        return 'RESULT STOP %s rc 1 (no rollback after %s: what it did stays; failed resources kept)' % (name, name), 1
    return 'RESULT STOP %s rc 1 (rollback rc 0; failed resources kept)' % name, 1


class LastLine(unittest.TestCase):
    """bc5 review round 1 (B1 and the task): every end of every driver
    action prints its own last RESULT line on stdout: a pass, a dry run, a
    failure, the pin, a refusal, an error and a signal; the exit status is
    the one before. Every step W0-W9, the rollback and undo-w3, each with
    and without --apply (W0 has no apply). No case goes without a line."""

    @classmethod
    def setUpClass(cls):
        cls.h = Hosts(cls.addClassCleanup)
        p = cls.h.main('plan', '--bin', str(cls.h.t / 'hbin'), '--nfsfront-test', str(cls.h.t / 'nft'), '--expect-slot', '5:1')
        if p.returncode:
            raise AssertionError(p.stderr)

    def end(self, args, stub, state=True):
        h = self.h
        (h.e / 'journal').write_text('')
        (h.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in STEPS} if state else {}))
        body = stub + '\nrocky_lost() { return 1; }\nmark_pinned() { :; }\nmain "$@"'
        return h.bash(body, *(list(args) + ['--run', RUN, '--evidence', str(h.e)]))

    def cases(self):
        for step in STEPS:
            action = ['preflight'] if step == 'W0' else ['cleanup'] if step == 'W9' else ['run', '--step', step]
            fn = self.h.bash('step_fn %s' % step).stdout.strip()
            for apply in ((False,) if step == 'W0' else (False, True)):
                yield step, action, fn + '() { %s; }\nrollback_all() { return 0; }', apply
        for apply in (False, True):
            yield 'rollback', ['rollback'], 'rollback_all() { %s; }', apply
            yield 'undo-w3', ['undo-w3', '--from', 'nfs7-20261218-r5'], 'undo_w3() { %s; }', apply

    def test_every_end_of_every_action_has_its_own_last_line(self):
        bad, n = [], 0
        for name, action, stub, apply in self.cases():
            for end, body in ENDS.items():
                args = action + (['--apply'] if apply else [])
                p = self.end(args, stub % body)
                lines = p.stdout.rstrip('\n').splitlines() or ['']
                want = last_line(name, end, apply, self.h.e)
                n += 1
                if (lines[-1], p.returncode) != want:
                    bad.append('%s %s: got %r rc %d, want %r rc %d' % (' '.join(args), end, lines[-1], p.returncode, *want))
        self.assertEqual(bad, [], '\n'.join(bad))
        self.assertEqual(n, 6 * (1 + 2 * 13 + 2 * 2))

    def test_refusals_before_the_step_have_their_line(self):
        """A gate, a changed plan, a missing --from: refused, with the line."""
        for args, stub, state, want in (
                (['run', '--step', 'W2'], '', False,
                 'RESULT REFUSED W2: W2 needs W1b passed (state: none)' + DRY),
                (['run', '--step', 'W2', '--apply'], '', False, 'RESULT REFUSED W2: W2 needs W1b passed (state: none)'),
                (['rollback'], 'plan_ok() { die "plan.json changed (test)"; }', True,
                 'RESULT REFUSED rollback: plan.json changed (test)' + DRY),
                (['undo-w3', '--apply'], '', True, 'RESULT REFUSED undo-w3: usage (nothing was done)')):
            with self.subTest(args=args):
                p = self.end(args, stub, state)
                self.assertEqual((p.stdout.rstrip('\n').splitlines() or [''])[-1], want, p.stderr[-1500:])
                self.assertEqual(p.returncode, 2)


class Interrupted(unittest.TestCase):
    """bc5 review round 2: an action that is cut off, or run again."""

    @classmethod
    def setUpClass(cls):
        cls.h = Hosts(cls.addClassCleanup)
        p = cls.h.main('plan', '--bin', str(cls.h.t / 'hbin'), '--nfsfront-test', str(cls.h.t / 'nft'), '--expect-slot', '5:1')
        if p.returncode:
            raise AssertionError(p.stderr)

    def reset(self, journal=''):
        h = self.h
        h.world('running')
        (h.e / 'journal').write_text(journal)
        (h.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in STEPS}))

    def group(self, args, stub, sig):
        """The driver in its own process group, as a terminal starts it; once
        STUB touched $T/at, SIG goes to the whole group (tee included)."""
        h = self.h
        at = h.t / 'at'
        at.unlink(missing_ok=True)
        prelude = 'source "$SCRIPT"\nLAB=$LABDIR\n'
        body = stub + '\nrocky_lost() { return 1; }\nmain "$@"'
        p = subprocess.Popen(['bash', '-c', prelude + body, 'nfs7-window.sh'] + list(args) + ['--run', RUN, '--evidence', str(h.e)],
                             text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=h.env,
                             stdin=subprocess.DEVNULL, start_new_session=True)
        deadline = time.time() + 60
        while not at.exists() and time.time() < deadline and p.poll() is None:
            time.sleep(0.05)
        self.assertTrue(at.exists(), 'the step never began')
        os.killpg(p.pid, sig)
        out, err = p.communicate(timeout=60)
        return p.returncode, out, err

    def test_a_terminal_signal_to_the_group_leaves_the_line(self):
        """R2-B1: the tee of run_step died with the group, the driver's line
        went into a broken pipe and SIGPIPE ended it with 141."""
        sigs = {signal.SIGINT: ('INT', 130), signal.SIGTERM: ('TERM', 143), signal.SIGHUP: ('HUP', 129)}
        for args, name, stub in ((['run', '--step', 'W1', '--apply'], 'W1', 'w1() { touch "$T/at"; sleep 30; }'),
                                 (['cleanup', '--apply'], 'W9', 'w9() { touch "$T/at"; sleep 30; }'),
                                 (['rollback', '--apply'], 'rollback', 'rollback_all() { touch "$T/at"; sleep 30; }')):
            for sig, (sname, code) in sigs.items():
                with self.subTest(name=name, sig=sname):
                    self.reset()
                    rc, out, err = self.group(args, stub, sig)
                    want = 'RESULT STOP %s SIG%s: ended by a signal, not finished%s' % (name, sname, progress(name, self.h.e, True))
                    self.assertEqual((out.rstrip('\n').splitlines() or [''])[-1], want, err[-1500:])
                    self.assertEqual(rc, code)
                    if name != 'rollback':
                        log = (self.h.e / ('%s.log' % name)).read_text().rstrip('\n').splitlines()
                        self.assertEqual(log[-1], want, 'the step log has the line too')

    def test_a_signal_in_a_rollback_says_what_is_done(self):
        """R2-B2: the line said "nothing rolled back" although parts were
        done. A real rollback_all on the fake hosts, cut off in its jail part:
        what is behind, what was cut off, what did not start, the next command."""
        self.reset('t intent W1a\nt result W1a rc=0\nt intent W2\nt intent rocky-stopped\n')
        h = self.h
        p = h.bash('jail_rollback() { kill -TERM $$; :; }\nrocky_lost() { return 1; }\nmain "$@"',
                   'rollback', '--apply', '--run', RUN, '--evidence', str(h.e))
        # Review round 3, N4: "done or not needed" was not true of a part that
        # failed and was gone past (rollback_all goes on after a failed jail).
        want = ('RESULT STOP rollback SIGTERM: ended by a signal, not finished; rollback parts behind it (see their lines above): '
                'pin-check stops rocky-net lab-stop; cut off in: jail; not started: rocky.conf-switch rocky-start; '
                'Rocky may be stopped (vm list on f3); next: inspect, then nfs7-window.sh rollback --run %s '
                '--evidence %s --apply' % (RUN, h.e))
        self.assertEqual(p.stdout.rstrip('\n').splitlines()[-1], want, p.stderr[-1500:])
        self.assertEqual(p.returncode, 143)
        self.assertNotIn('nothing rolled back', p.stdout)

    def test_usage_errors_have_their_line(self):
        """R2-N3: parse's own refusals came before the trap."""
        h = self.h
        u = ': usage (nothing was done)'
        for args, want in ((['rollback', '--bogus'], 'RESULT REFUSED rollback' + u),
                           (['run', '--step', 'W2', '--apply', '--bogus'], 'RESULT REFUSED run' + u),
                           (['cleanup', '--run'], 'RESULT REFUSED W9' + u),
                           (['frobnicate'], 'RESULT REFUSED frobnicate' + u)):
            with self.subTest(args=args):
                p = h.bash('main "$@"', *args)
                self.assertEqual((p.stdout.rstrip('\n').splitlines() or [''])[-1], want, p.stderr[-800:])
                self.assertEqual(p.returncode, 2)
        p = h.bash('main "$@"', 'plan', '--bogus')
        self.assertNotIn('RESULT', p.stdout, 'plan changes no host and has no line')

    def test_a_background_function_prints_no_line(self):
        """R2-N2: a background function signalled before bash reset its traps
        ran the driver's exit trap and printed a false line."""
        p = self.h.bash('result_trap W6\nf() { sleep 5; }\nfor i in 1 2 3 4 5; do f & kill -TERM $!; wait $!; done\n'
                        'trap - EXIT\necho done')
        self.assertEqual(p.stdout, 'done\n', p.stderr[-800:])

    def test_w0_after_an_applied_step_keeps_w0s_record(self):
        """Round 2's sweep: a second W0 after W3 wrote the changed rocky.conf's
        SHA-256 as W0's conf_sha, which the rollback proves rocky.conf against."""
        h = self.h
        d = h.e / 'W0-preflight'
        d.mkdir(exist_ok=True)
        (d / 'facts.json').write_text('{"conf_sha":"w0s","kernel":"k"}\n')
        self.reset('t intent W1\nt result W1 rc=0\n')
        p = h.main('preflight')
        self.assertEqual(p.returncode, 2, p.stdout[-1500:])
        self.assertIn('W0 ran before', p.stdout.rstrip('\n').splitlines()[-1])
        self.assertEqual((d / 'facts.json').read_text(), '{"conf_sha":"w0s","kernel":"k"}\n')


class W9FailedStop(unittest.TestCase):
    """Batch review 6, N4 (4b5's W9 part): a clean stop already outlives a
    dead driver (test_nfs7_tools: the dead-man ends and starts no refuse-all).
    A failed stop did not count: unwind_mounts ended it with || true, so W9
    removed a passed volume whose stop failed (exit status not 0, or the port
    still in use) and could end with 0. Now W9 ends with 1 and keeps it."""

    @classmethod
    def setUpClass(cls):
        cls.h, cls.after, cls.logs = produce(cls)

    def w9(self, fails, action='cleanup'):
        h = self.h
        h.world('running')
        (h.e / 'journal').write_text('\n'.join(self.after['W8']) + '\n')
        (h.t / 'serve-fails-stop').unlink(missing_ok=True)
        if fails:
            (h.t / 'serve-fails-stop').touch()
            self.addCleanup((h.t / 'serve-fails-stop').unlink, True)
        h.log()
        p = h.main(action, '--apply')
        return p, calls(h.log())

    def test_a_failed_stop_keeps_its_volume_and_fails_w9(self):
        p, c = self.w9(fails=True)
        self.assertEqual(p.returncode, 1, p.stdout[-3000:] + p.stderr[-2000:])
        self.assertIn('W9: volume w6 kept: its stop failed', p.stdout)
        self.assertFalse([x for x in c if 'nfs7-serve.sh cleanup' in x], c)
        # Review round 2, B3: marked failed, so no later call removes it
        # (test_nfs7_stepdry.W9Twice, with the real tool).
        self.assertIn('nfs7-serve.sh mark --run %s --name w6 --failed --apply' % RUN, c)

    def test_a_rollback_marks_a_volume_whose_stop_failed(self):
        """Review round 2, B3 and N1: the rollback goes on (Rocky must still
        start), marks the volume failed and names it in its last line."""
        p, c = self.w9(fails=True, action='rollback')
        self.assertIn('nfs7-serve.sh mark --run %s --name w6 --failed --apply' % RUN, c)
        last = p.stdout.rstrip('\n').splitlines()[-1]
        self.assertIn('w6', last, p.stdout[-2000:])
        self.assertTrue(last.startswith('RESULT '), last)

    def test_clean_stops_clean_up(self):
        p, c = self.w9(fails=False)
        self.assertEqual(p.returncode, 0, p.stdout[-3000:] + p.stderr[-2000:])
        self.assertNotIn('its stop failed', p.stdout)
        self.assertIn('nfs7-serve.sh cleanup --run %s --name w6 --pin clear --apply' % RUN, c)


class W7ReadBack(unittest.TestCase):
    """Task 4b5: in window r8 Rocky's page cache answered W7's read-back
    (mountstats: READ 0). It must be an O_DIRECT read, and the server must
    have answered READ calls for it."""

    def w7(self, put, read):
        b = Bash(self)
        for name, text in (('put', put), ('read', read)):
            if text is not None:
                (b.t / (name + '.stats')).write_text(text)
        p = b.run('STEP=W7; mkdir -p "$E/W7"\n'
                  'stage_rocky() { :; }; life() { :; }; mnt() { :; }; serve() { :; }; client() { :; }\n'
                  'umnt() { log umnt; }; stop_clean() { log stop; }\n'
                  'workload() { log "$@"; WD_ACTED=none; [ ! -e "$T/$1.stats" ] || cp "$T/$1.stats" "$E/W7/$1.mountstats"\n'
                  'echo \'RESULT {"ok": true, "sha256": "ab", "wait_s": 1.0}\' >"$E/W7/$1.out"; }\n'
                  'w7_body; echo rc=$?')
        return p

    def test_reads_with_o_direct_and_passes_when_the_server_answered(self):
        p = self.w7(fx.mountstats_w7('put'), fx.mountstats_w7_direct())
        self.assertIn('rc=0', p.stdout, p.stdout + p.stderr)
        read = [c for c in p.calls if c.startswith('read ')]
        self.assertEqual(len(read), 1, p.calls)
        self.assertIn(' verify --file w7.bin --direct --sha256 ab', read[0])
        self.assertIn('W7: 5 READ calls', p.stdout)

    def test_window_r8s_own_read_is_refused(self):
        p = self.w7(fx.mountstats_w7('put'), fx.mountstats_w7('read'))
        self.assertIn('rc=1', p.stdout)
        self.assertIn('W7: the server answered no READ', p.stdout)
        self.assertNotIn('umnt', p.calls)

    def test_reads_before_the_restart_do_not_count(self):
        p = self.w7(fx.mountstats_w7_direct(), fx.mountstats_w7_direct())
        self.assertIn('rc=1', p.stdout)

    def test_unread_or_doubled_counts_fail_closed(self):
        good = fx.mountstats_w7_direct()
        for name, put, read in (('no put', None, good), ('no read', fx.mountstats_w7('put'), None),
                                ('empty', fx.mountstats_w7('put'), ''), ('two mounts', fx.mountstats_w7('put'), good + good),
                                ('no READ line', fx.mountstats_w7('put'), fx.mountstats_w7_no_read())):
            with self.subTest(name):
                self.assertIn('rc=1', self.w7(put, read).stdout)


class Preflight(unittest.TestCase):
    def test_w0_reads_what_the_steps_need(self):
        """r7's second review, N1: the slot checks use uniq; pf is read; and
        what the server's jail uses is asked for before anything is made."""
        tools = fx.tool_list('F3_TOOLS')
        for c in ('uniq', 'nc', 'pfctl', 'jail', 'jexec', 'jls', 'kldload', 'kldstat', 'netstat', 'ping', 'od', 'ln', 'readlink', 'rmdir'):
            self.assertIn(c, tools)
        p = Bash(self).run('F3=(sh -c cat x); f3_preflight')
        for read in ('pfctl -s info', 'pfctl -s Anchors', 'pfctl -s rules', 'pfctl -s ethernet', 'jls name',
                     'net.link.bridge.pfil_member', 'net.link.bridge.pfil_bridge', 'net.link.bridge.ipfw'):
            self.assertIn(read, p.stdout)

    def test_each_jail_fact_stops_w0(self):
        """Fill r8 (B3): each fact the jail rests on, false or unread."""
        b = Bash(self)
        (b.t / 'r').write_text(fx.rocky_pre('A'))
        for name, (edit, msg) in fx.JAIL_FAULTS.items():
            with self.subTest(name):
                secs = fx.f3_a()
                edit(secs)
                (b.t / 'f3').write_text(fx.render(secs))
                p = b.run('w0_checks "$T/f3" "$T/r" 0; echo rc=$?')
                self.assertIn('rc=1', p.stdout)
                self.assertIn(msg, p.stdout)

    def test_w0_checks(self):
        b = Bash(self)
        f3, rocky = fx.f3_pre('A'), fx.rocky_pre('A')
        (b.t / 'f3').write_text(f3)
        (b.t / 'r').write_text(rocky)
        p = b.run('w0_checks "$T/f3" "$T/r" 0; echo rc=$?')
        self.assertIn('rc=0', p.stdout, p.stdout)
        outage = fx.parse(fx.recorded('f3.txt'))  # the 07:29 read: f2 unreachable
        bad = {
            'Rocky found stopped': fx.f3_pre('B'),
            'M0 ': fx.vary(f3, sysctl={'vm.stats.vm.v_free_count': 0, 'vm.stats.vm.v_inactive_count': 0,
                                       'kstat.zfs.misc.arcstats.size': 527494912}),
            'already in f3 routes': fx.vary(f3, add={'routes': [fx.NOT_RECORDED['route hfsnfs'].rstrip()]}),
            'network1 keys': fx.vary(f3, sections={'rocky.conf': fx.section(fx.f3_c(), 'rocky.conf')}),
            'hfs-nfs7-old: not a run directory name': fx.FAULTS['f3: a run directory with another name'](f3),
            'replication is not DONE': fx.vary(f3, sections={'zrepl': fx.section(outage, 'zrepl')}),
            'listens on 32049': fx.FAULTS['f3: a daemon on the plan port'](f3),
        }
        for msg, text in bad.items():
            with self.subTest(msg):
                (b.t / 'f3').write_text(text)
                p = b.run('w0_checks "$T/f3" "$T/r" 0; echo rc=$?')
                self.assertIn('rc=1', p.stdout)
                self.assertIn(msg, p.stdout)
        (b.t / 'f3').write_text(f3)
        p = b.run('w0_checks "$T/f3" "$T/r" 1; echo rc=$?')
        self.assertIn('iormesh-check is not clean', p.stdout)
        (b.t / 'r').write_text(fx.FAULTS['rocky: an NFS mount'](rocky))
        self.assertIn('Rocky has an NFS mount', b.run('w0_checks "$T/f3" "$T/r" 0').stdout)


if __name__ == '__main__':
    unittest.main()
