"""Offline tests of nfs7-window.sh (task a55 phase 2), the window driver.

docs/lab/NFS7-window-plan.md sections 2, 5, 5a and 6. The driver is sourced
in bash (it runs main only as a command) and its remote calls are replaced:
`serve`, `client`, `f3_snapshot`, `pin_state` and friends become shell
functions that log, and ssh is a logging fake on PATH. Covered: the
hard-mount watchdog (JUKEBOX replies are not progress; completed operations
and non-JUKEBOX replies are; fail, never stop, after HFS_NFS_WATCHDOG or at
the cap; hung after the grace; refuse-all at once without a daemon), the
memory rule, the plan hash, step order, the pin on STOP and rollback after
an apply that was cut short, and dry runs that change nothing. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_nfs7_*.py' -v
"""
from pathlib import Path
import json
import os
import shutil
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / 'nfs7-window.sh'
RUN = 'nfs7-20261218-r1'
GIB = 1 << 30

PRELUDE = '''
source "$SCRIPT"
RUN=%s E=$T/e STEP=W6 APPLY=1 AF=(--apply) POLL=1 GRACE=2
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
		case $(cat "$T/scenario") in
		jukebox) echo "NFSSTATUS {\"calls\": $((10 + 5 * n)), \"jukebox_replies\": $((5 * n)), \"dropped_replies\": 0}" ;;
		replies) echo "NFSSTATUS {\"calls\": $((10 + 5 * n)), \"jukebox_replies\": 3, \"dropped_replies\": 0}" ;;
		mute) [ -f "$T/failed" ] || echo "NFSSTATUS {\"calls\": 10, \"jukebox_replies\": 0, \"dropped_replies\": 0}" ;;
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
                          'echo "rc=$rc acted=$WD_ACTED failed_at=$W_FAILED_AT t0=$W_T0 planned=$PLANNED_AT"\n' % (cap, wd, planned))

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
        self.assertEqual((v['rc'], v['acted']), ('0', 'fail'), p.stdout + p.stderr)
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
        p = self.watch('jukebox', silent(8))
        self.assertEqual(self.verdict(p)['acted'], 'fail', p.stdout)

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

    def test_jukebox_drill(self):
        """W6.3: the planned hold after 2 completed operations, then the
        watchdog (not the drill) fails the lifetime."""
        p = self.watch('jukebox', blocked_writer(after=3), planned='2 hold')
        v = self.verdict(p)
        self.assertEqual(self.serve_calls(p), ['hold', 'fail'], p.stdout)
        self.assertEqual(v['acted'], 'fail')
        self.assertGreaterEqual(int(v['failed_at']) - int(v['planned']), 2)

    def test_watchdog_value_is_respected(self):
        p = self.watch('jukebox', silent(5), wd=30)
        self.assertEqual(self.verdict(p)['acted'], 'none', p.stdout)


SNAP = '''== vm list
NAME DATASTORE LOADER CPU MEMORY VNC AUTO STATE
rocky default uefi 4 12G - No {rocky}
freebsd default uefi 2 6G - No Stopped
hfs-test0 default uefi 2 2G - No {g0}
hfs-test1 default uefi 2 2G - No Stopped
hfs-test2 default uefi 2 2G - No Stopped
== vmm
{vmm}
== swap
Device 1K-blocks Used Avail Capacity
/dev/ada0p3 4194304 {swap} 4194304 0%
== sysctl
hw.physmem: 17179869184
hw.pagesize: 4096
vm.stats.vm.v_free_count: {free}
vm.stats.vm.v_inactive_count: 0
kstat.zfs.misc.arcstats.size: {arc}
kstat.zfs.misc.arcstats.c_min: 1073741824
net.inet.ip.forwarding: 0
== daemons
{daemons}
== sockstat
'''


def snap(rocky='Stopped', g0='Stopped', vmm='', swap=0, free=GIB * 14 // 4096, arc=GIB, daemons=''):
    return SNAP.format(rocky=rocky, g0=g0, vmm=vmm, swap=swap, free=free, arc=arc, daemons=daemons)


class Memory(unittest.TestCase):
    def setUp(self):
        self.b = Bash(self)

    def admit(self, text):
        (self.b.t / 's').write_text(text)
        return self.b.run('mem_available "$T/s"; admit_rocky "$T/s"; echo rc=$?')

    def test_available_counts_arc_above_c_min(self):
        p = self.admit(snap(free=GIB * 10 // 4096, arc=4 * GIB))
        self.assertIn(str(13 * GIB), p.stdout)
        self.assertIn('rc=0', p.stdout)

    def test_admission_refusals(self):
        cases = {
            'guest running': (snap(g0='Running (5)'), 'hfs-test0 is not stopped'),
            'vmm context': (snap(vmm='hfs-test0'), 'vmm contexts exist'),
            'zq3 launch': (snap(daemons=' 77 bhyve: hfs-zq3-r1'), 'run daemon or hfs-zq3'),
            'run daemon': (snap(daemons=' 78 homelabfs nfs-serve --config /var/tmp/hfs-nfs7-x/w6/config.json'), 'run daemon'),
            'swap': (snap(swap=10), 'swap in use'),
            'memory': (snap(free=GIB * 12 // 4096, arc=GIB), '< 13 GiB'),
        }
        for name, (text, msg) in cases.items():
            with self.subTest(name):
                p = self.admit(text)
                self.assertIn('rc=1', p.stdout)
                self.assertIn(msg, p.stdout)

    def test_rocky_start_retries_then_stops(self):
        (self.b.t / 's').write_text(snap(free=GIB * 12 // 4096))
        p = self.b.run('f3_snapshot() { log snapshot; cat "$T/s"; }\nsleep() { :; }\nMEM_WAIT=0\n'
                       'rocky_start; echo rc=$?')
        self.assertIn('rc=1', p.stdout)
        self.assertIn('Rocky stays stopped', p.stdout)
        self.assertNotIn('ssh', ''.join(p.calls))
        self.assertFalse((self.b.t / 'ssh').exists(), 'vms.sh start-rocky must not run')

    def test_rocky_start_calls_vms_after_admission(self):
        (self.b.t / 'low').write_text(snap(free=GIB * 12 // 4096))
        (self.b.t / 'ok').write_text(snap())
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
        p = self.main('plan', '--bin', str(self.b.t / 'hbin'), '--nfsfront-test', str(self.b.t / 'nft'), '--expect-slot', '6')
        self.assertEqual(p.returncode, 0, p.stderr)
        return p

    def test_plan_records_hashes(self):
        self.plan()
        plan = json.loads((self.e / 'plan.json').read_text())
        self.assertEqual(plan['expect_slot'], 6)
        self.assertEqual(set(plan['artifacts']), {'homelabfs', 'nfsfront.test', 'vms.sh', 'nfs7-net.sh', 'nfs7-rocky.sh',
                                                   'nfs7-serve.sh', 'nfs7-client.sh', 'nfs7-client.py', 'nfs7-window.sh'})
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
        (self.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in ('W0', 'W1', 'W2', 'W3', 'W4', 'W5b', 'W5c')} | {'W5': {'outcome': 'failed'}}))
        p = self.main('run', '--step', 'W6')
        self.assertIn('W6 needs W5 passed', p.stderr)

    def test_dry_run_step_calls_tools_without_apply(self):
        self.plan()
        (self.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in ('W0', 'W1', 'W2')}))
        (self.e / 'W0-preflight').mkdir()
        (self.e / 'W0-preflight/facts.json').write_text('{"conf_sha": "%s", "kernel": "k"}' % ('a' * 64))
        p = self.main('run', '--step', 'W3')
        tools = [l for l in p.ssh if 'nfs7-net.sh' in l]
        self.assertTrue(any('switch-apply --run %s' % RUN in l for l in tools), p.ssh)
        self.assertTrue(any('nic-apply --run %s --conf-sha %s' % (RUN, 'a' * 64) in l for l in tools), p.ssh)
        self.assertFalse([l for l in p.ssh if '--apply' in l], 'a dry run passed --apply')
        self.assertFalse((self.e / 'journal').exists())

    def test_unsafe_remote_argument_refused(self):
        p = self.b.run('safe_args a "b;rm -rf /"; echo rc=$?')
        self.assertIn('unsafe argument', p.stderr)


ROLLBACK_FAKES = r'''
serve() { log "serve $*"; }
client() { log "client $*"; }
rocky_tool() { log "rocky_tool $*"; }
f3_tool() { log "f3_tool $*"; }
rocky_start() { log rocky_start; }
f3_snapshot() { cat "$T/snap"; }
LAB=$T
'''


class Rollback(unittest.TestCase):
    def setUp(self):
        self.b = Bash(self)
        (self.b.t / 'e').mkdir()
        vms = self.b.t / 'vms.sh'
        vms.write_text('#!/bin/sh\necho "vms.sh $*" >> "$T/calls"\n')
        vms.chmod(0o755)

    def journal(self, *lines):
        (self.b.t / 'e/journal').write_text(''.join('t intent %s\n' % l for l in lines))

    def test_pinned_stop_rolls_nothing_back(self):
        self.journal('W3', 'rocky-stopped', 'W5c', 'W6', 'vol w6')
        p = self.b.run(ROLLBACK_FAKES + 'pin_state() { echo held; }\nrollback_all; echo rc=$?')
        self.assertIn('rc=3', p.stdout)
        self.assertEqual([c for c in p.calls if not c.startswith('f3_tool nfs7-serve.sh pin')], [])
        self.assertIn('f3_tool nfs7-serve.sh pin --run %s --set --apply' % RUN, p.calls)
        self.assertTrue((self.b.t / 'e/README.md').read_text().startswith('PINNED %s' % RUN))

    def test_cut_short_window_rolls_back_in_reverse_order(self):
        """STOP during W5 (guest started, result missing): stop the lab,
        W3's rollback with Rocky stopped, then Rocky's start (memory rule)."""
        self.journal('W1', 'W2', 'rocky-stopped', 'W3', 'W4', 'vol w6', 'W5', 'guest0-started')
        (self.b.t / 'snap').write_text(snap())
        p = self.b.run(ROLLBACK_FAKES + 'pin_state() { echo clear; }\nrollback_all; echo rc=$?')
        self.assertIn('rc=0', p.stdout, p.stderr)
        self.assertEqual(p.calls, ['serve stop --name w6 --pin clear --apply',
                                   'vms.sh --approved-action stop-lab',
                                   'f3_tool nfs7-net.sh rollback --run %s --pin-clear --apply' % RUN,
                                   'rocky_start'])

    def test_w3_rollback_skipped_while_rocky_runs(self):
        self.journal('W3', 'rocky-stopped', 'rocky-started', 'W5c', 'W6', 'vol w6')
        (self.b.t / 'snap').write_text(snap(rocky='Running (42)'))
        p = self.b.run(ROLLBACK_FAKES + 'pin_state() { echo clear; }\nrollback_all; echo rc=$?')
        self.assertIn('rc=0', p.stdout, p.stderr)
        self.assertIn('W3 rollback skipped', p.stdout)
        self.assertIn('client ns-down --apply', p.calls)
        self.assertIn('rocky_tool nfs7-rocky.sh rollback --run %s --apply' % RUN, p.calls)
        self.assertFalse([c for c in p.calls if 'nfs7-net.sh' in c or c == 'rocky_start'])

    def test_pin_state_fails_closed(self):
        p = self.b.run('f3_snapshot() { return 1; }\npin_state')
        self.assertEqual(p.stdout.strip(), 'held')
        (self.b.t / 'snap').write_text(snap(rocky='Running (42)'))
        p = self.b.run('f3_snapshot() { cat "$T/snap"; }\nF3=(false)\nrocky_tool() { return 2; }\npin_state')
        self.assertEqual(p.stdout.strip(), 'held')
        (self.b.t / 'snap').write_text(snap())
        p = self.b.run('f3_snapshot() { cat "$T/snap"; }\nF3=(false)\npin_state')
        self.assertEqual(p.stdout.strip(), 'clear', 'Rocky stopped and no f3 marker: no mount can exist')

    def test_stop_clean_refused_while_pinned(self):
        p = self.b.run(ROLLBACK_FAKES + 'pin_state() { echo held; }\nstop_clean w6; echo rc=$?')
        self.assertIn('rc=3', p.stdout)
        self.assertEqual(p.calls, [])


class Preflight(unittest.TestCase):
    def test_w0_checks(self):
        b = Bash(self)
        f3 = snap(rocky='Running (42)') + ('== switch list\nNAME TYPE\npublic standard\n== ifconfig\nem0\n== routes\n'
                                          '== rocky.conf\nnetwork0_type: virtio-net\n== run dirs\n== zrepl\nState: done\n')
        rocky = '== uname\n5.14.0-741.33.1.el9_9.x86_64\n== grubby\n/boot/vmlinuz-5.14.0-741.33.1.el9_9.x86_64\n== addr\n== route\n== podman\n== nfs mounts\n'
        (b.t / 'f3').write_text(f3)
        (b.t / 'r').write_text(rocky)
        p = b.run('w0_checks "$T/f3" "$T/r" 0; echo rc=$?')
        self.assertIn('rc=0', p.stdout, p.stdout)
        bad = {
            'Rocky found stopped': f3.replace('Running (42)', 'Stopped'),
            'M0 ': f3.replace('vm.stats.vm.v_free_count: %d' % (GIB * 14 // 4096), 'vm.stats.vm.v_free_count: 100'),
            'already in f3 routes': f3.replace('== routes\n', '== routes\n172.31.254.0/24 link#9\n'),
            'network1 keys': f3.replace('network0_type: virtio-net\n', 'network0_type: virtio-net\nnetwork1_type: virtio-net\n'),
            'no record explains': f3.replace('== run dirs\n', '== run dirs\n/var/tmp/hfs-nfs7-old\n'),
            'replication is not DONE': f3.replace('State: done', 'State: replicating'),
            'listens on 32049': f3 + '== sockstat\nroot homelabfs 1 3 tcp4 *:32049\n',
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
        (b.t / 'r').write_text(rocky.replace('== nfs mounts\n', '== nfs mounts\n/mnt 10.0.0.1:/x nfs\n'))
        self.assertIn('Rocky has an NFS mount', b.run('w0_checks "$T/f3" "$T/r" 0').stdout)


if __name__ == '__main__':
    unittest.main()
