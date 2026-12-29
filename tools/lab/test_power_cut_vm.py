"""Offline tests of power-cut-vm.sh (task o55).

The VM is a process named qemu-fake and a folder; vssh runs the real guest script with
the fake zfs of test_power_cut.py and the real hfs-powercut, as there. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_power_cut_vm.py' -v
"""
import json
import os
import pathlib
import re
import shutil
import signal
import subprocess
import tempfile
import time
import unittest

import left_running
import test_power_cut as pc
from test_power_cut import RUN, write

SCRIPT = pc.HERE / 'power-cut-vm.sh'
RUN_SH = '#!/bin/sh\n[ ! -e "$T/no-boot" ] || exit 1\n"$T/vm/qemu-fake" &\necho $! > "$T/vm/vm.pid"\nwait\n'
LATE_REAPER = """#!/usr/bin/env python3
import os, subprocess, time
vm = os.environ['T'] + '/vm/'
p = subprocess.Popen([vm + 'qemu-fake'])
open(vm + 'vm.pid', 'w').write(str(p.pid))
while open('/proc/%d/stat' % p.pid).read().split()[2] != 'Z':
    time.sleep(0.01)
time.sleep(1)
p.wait()
"""
# The writer ends with the VM, and the unsynced control loses its end.
VSSH = r"""#!/bin/bash
export T=%s
p=$(cat "$T/vm/vm.pid")
# Killed and not reaped yet is dead: no guest answers, and what ran in it has ended.
alive() { grep -q '^State:.[^Z]' "/proc/$p/status" 2>/dev/null; }
alive || exit 255
export PATH="$T/guest:/usr/bin:/bin"
c=${1//\/pc-power-cut/$T/groot/pc-power-cut}
case $c in
*'hfs-powercut write '*)
	"$T/tool" write -round "${c##* }" <&0 & w=$!
	(while alive; do sleep 0.02; done; kill -KILL $w; for f in "$T"/groot/pc-*/frames/r*-control/stream-0; do truncate -s 40960 "$f"; done) >/dev/null 2>&1 &
	wait $w ;;
*segment.test*TestZFSFull*)
	echo "$c" >> "$T/segment"
	echo '=== RUN   TestZFSFull'
	case $c in
	*_STOP=*) at=${c#*_STOP=}; echo "POWER OFF NOW (${at%% *}); then HFS_ZFS_FULL_ACKED=41"; while alive; do sleep 0.02; done; exit 255 ;;
	*zfsfull-failed-*-front*)
		[ "$(stat -c %%s "$T"/groot/pc-*/zfsfull-failed-1-front/segments/s/1.open.hfj)" = 5000 ] || exit 1
		cat "$T/front"; ! grep -q want "$T/front"; exit ;;
	*zfsfull-failed-*) d=${c#*HFS_ZFS_FULL=}; d=${d%%%% *}; mkdir -p "$d/segments/s"; truncate -s 9000 "$d/segments/s/1.open.hfj"; cat "$T/refused"; exit 1 ;;
	esac ;;
'/bin/sh -s -- '*)
	sed -e "s#^P=\$#P=$T/groot#" -e 's#^PATH=/sbin.*#:#' > "$T/gstdin"
	sed -i "s#^\(.*\)\"\$ROOT/bin/storagecrash.test\"#\1$T/storagecrash#" "$T/gstdin"
	case $c in *'-- tool '* | *'-- extra '*) ;; *) sed -i "s#^	TOOL=.*#	TOOL=$T/tool#" "$T/gstdin" ;; esac
	eval "sh $T/gstdin ${1#*-- }" ;;
'cat >'*'.json '*) sed "s#\"/pc-#\"$T/groot/pc-#" > "$T/in"; eval "cat $T/in | (${c/ && sync/})" ;;
*) eval "$c" ;;
esac
"""
# hfs-powercut in the guest of the start cases, which run a real daemon there: this one says
# what that would say, and the shell, `plan-start`, `record` and `judge-start` are the real ones.
# $T/lost: the case whose cut takes acknowledged commands; the counter-test (6) always does.
START_TOOL = r"""#!/usr/bin/env python3
import json, os, sys, time
t = os.environ['T']
r = json.load(open(sys.argv[3]))
job, control = r['jobs']
c = job['start']['case']
with open(t + '/start-calls', 'a') as f:
    print(sys.argv[1], c, r['number'], job['dir'].split('/pc-power-cut')[1].split('/', 1)[1], file=f)
def space(name, marker, number):
    return {'id': name, 'marker': marker, 'number': number, 'progress': True, 'files': 9, 'bytes': 900}
def look(last, *spaces):
    return {'last': last, 'reuse': '', 'first': 1, 'spaces': [space('bare', '', 0), *spaces]}
def step(journal, after, said=()):
    return {'journal': journal, 'trim': False, 'error': '', 'served': True, 'swept': True, 'said': list(said), 'taken': '', 'after': after}
if sys.argv[1] == 'init':
    os.makedirs(job['dir'], exist_ok=True)
elif sys.argv[1] == 'write':
    for n in range(control['min_acks']):
        print('A control.0', n + 1)
    sys.stdout.flush()
    while sys.stdin.readline().strip() != 'G':
        pass
    for line in ('W old found ' + json.dumps(look('old', space('old', 'STOPPED', 2))), 'W old starting new', 'W old last new', 'W old serves new', *('A old %d' % (n + 1) for n in range(5)), 'P old ' + job['point']):
        print(line)
    sys.stdout.flush()
    time.sleep(600)
elif sys.argv[1] == 'verify':
    acks = json.load(open(sys.argv[5]))['count']
    lost = c == 6 or os.path.exists(t + '/lost') and open(t + '/lost').read() == str(c)
    base = {'error': '', 'reused': False, 'fallback': '', 'block': None, 'unverified': 0, 'tail': None, 'zeros': None, 'journal': None,
            'unmeasured': '', 'streams': None}
    old, new = space('old', 'STOPPED', 2), space('new', 'WORKSPACE', 3)
    cut = look('new', old, new)
    said = ['ERROR the journal has lost its end workspace=new error="the journal does not have all that this workspace knows: operation 9"']
    steps = [step('older', look('older', old, new, space('older', 'STOPPED', 4)), said) for _ in range(2)] + [step('cut', look('next', space('next', 'STOPPED', 5)))]
    n = acks['old']
    print(json.dumps([
        dict(base, job='old', outcome='lost' if lost else 'ok', logged=n, at=n - 3 if lost else n, start={'cut': cut, 'since': 2, 'steps': steps}),
        dict(base, job='control', outcome='ok', logged=0, at=0, streams=[{'key': 'control.0', 'logged': acks['control.0'], 'whole': 3, 'rest': 0, 'prefix': False, 'missing': False}])]))
else:
    sys.exit('unexpected ' + sys.argv[1])
"""
# What TestZFSFull prints when half a frame refuses the start, and when it starts.
TORN = '    undo_zfs_test.go:180: incomplete journal tail segments/s/1.open.hfj at 5000 of 9000\n--- FAIL: TestZFSFull (0.01s)\nFAIL\n'
OPENS = '    undo_zfs_test.go:187: the journal opens with %d records\n'
LOST = OPENS % 3 + '    undo_zfs_test.go:189: 3 records, want the 41 acknowledged ones\n--- FAIL: TestZFSFull (0.01s)\nFAIL\n'


def setUpModule():
    pc.setUpModule()


def tearDownModule():
    pc.tearDownModule()


def grown(directory):
    """What tells that a run goes on: the files of its evidence and their sizes."""
    found = []
    for path, _, names in os.walk(directory):
        for n in names:
            try:
                found.append((path, n, os.stat(os.path.join(path, n)).st_size))
            except OSError:  # it went meanwhile
                pass
    return sorted(found)


class VM(unittest.TestCase):
    def setUp(self):
        self.t = t = pathlib.Path(tempfile.mkdtemp(prefix='pcvm-'))
        self.addCleanup(self.clean)
        self.addCleanup(self.off)
        for name, text in (('zfs', pc.ZFS), ('zpool', '#!/bin/sh\n[ "$1" != list ] || echo ONLINE\n'), ('sysctl', pc.GUEST_SYSCTL),
                           ('gpart', '#!/bin/sh\n'), ('sha256', '#!/bin/sh\nsha256sum "$2" | cut -d" " -f1\n')):
            write(t / 'guest' / name, text)
        write(t / 'vm/run.sh', RUN_SH)
        write(t / 'vm/vssh', VSSH % t)
        write(t / 'vm/qemu-fake', '#!/bin/bash\nwhile :; do sleep 0.1; done\n')
        write(t / 'tool', pc.TOOL)
        write(t / 'storagecrash', pc.STORAGECRASH)
        write(t / 'attempt', json.dumps(pc.ATTEMPT))
        write(t / 'result', json.dumps(pc.RESULT))
        (t / 'groot').mkdir()
        (t / 'real-tool').symlink_to(pc.BUILT / 'tool')
        (t / 'bin').mkdir()
        shutil.copy(pc.BUILT / 'tool', t / 'bin/hfs-powercut')
        write(t / 'bin/hfs-powercut.freebsd', 'fake')
        write(t / 'bin/segment.test', 'fake')
        write(t / 'refused', TORN)
        write(t / 'front', OPENS % 41)
        self.env = dict(os.environ, T=str(t), HFS_POWERCUT_VM_WAIT='60')

    def clean(self):
        """After off: nothing of this test may still write into the directory that goes."""
        self.assertEqual(left_running.end(self.t), [], 'processes of this test that do not end')
        shutil.rmtree(self.t)

    def off(self):
        try:
            os.kill(int((self.t / 'vm/vm.pid').read_text()), signal.SIGKILL)
        except (OSError, ValueError):
            pass

    def drive(self, *args, want=0, evidence='e'):
        """Runs the script. How long its rounds take is the disk's matter (the trimmed ones 7 s
        on ext4, 73 s on btrfs), so no time bounds the whole: it may go on while its evidence
        or its output grows, and is ended after 110 s in which neither did."""
        e, out = self.t / evidence, self.t / 'driver.out'
        with open(out, 'w') as f:
            p = subprocess.Popen([str(SCRIPT), '--vm', str(self.t / 'vm'), '--bin', str(self.t / 'bin'), '--run', RUN, '--evidence', str(e), *args],
                                 env=self.env, stdout=f, stderr=subprocess.STDOUT)
        seen, end = None, time.monotonic() + 110
        while p.poll() is None:
            now = (out.stat().st_size, grown(e))
            if now != seen:
                seen, end = now, time.monotonic() + 110
            if time.monotonic() >= end:
                p.kill()
                p.wait()
                self.fail('the script stood still for 110 s:\n' + out.read_text())
            time.sleep(0.1)
        text = out.read_text()
        self.assertEqual(p.returncode, want, text)
        return text

    def judge(self, *dirs):
        return subprocess.run([str(pc.BUILT / 'tool'), 'judge', *map(str, dirs)], text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT).stdout

    def test_cuts_and_full(self):
        out = self.drive('--last', '2', 'cuts', 'full')
        self.assertIn('NOT the lab', out)
        verdict = (self.t / 'e/verdict.txt').read_text()
        for want in ('2 of 2 rounds count', 'PASS full', 'a VM on a workstation, NOT the lab', 'INCONCLUSIVE flush', 'INCONCLUSIVE all'):
            self.assertIn(want, verdict)
        self.assertRegex((self.t / 'e/state').read_text(), r'window started\n\d+ window passed\n$')
        cuts = [json.loads((self.t / ('e/cut-0%d/cut.json' % n)).read_text()) for n in (1, 2)]
        self.assertEqual(cuts[0]['boot_after'], cuts[1]['boot_before'])
        self.assertNotEqual(cuts[0]['boot_after'], cuts[0]['boot_before'])
        self.assertTrue((self.t / 'e/cut-02/left.json').exists())
        self.assertIn('  hfs-powercut.freebsd\n', (self.t / 'e/plan.sha256sums').read_text())
        lab = pc.REPO / 'docs/lab/results/20261223-power-cut-r3'
        self.assertIn('never counted together', self.judge(lab, self.t / 'e'))
        # A run and its folder are used once.
        self.assertIn('must be new', self.drive('cuts', want=2))

    def test_the_trimmed_cases_and_the_bounds(self):
        self.assertIn('no storagecrash.test.freebsd', self.drive('bound', want=2))
        self.assertIn('no homelabfs.freebsd', self.drive('--daemon', 'cuts', want=2))
        write(self.t / 'bin/storagecrash.test.freebsd', 'fake')
        self.drive('--trimmed', '--last', '2', 'cuts', 'bound')
        verdict = (self.t / 'e/verdict.txt').read_text()
        self.assertIn('INCONCLUSIVE trimmed-start', verdict)
        self.assertNotIn('FAIL', verdict)
        self.assertIn('N=  4000', (self.t / 'e/bound/history.txt').read_text())
        self.assertIn('storagecrash.test.freebsd', (self.t / 'e/plan.sha256sums').read_text())

    def test_a_bound_without_its_numbers_is_a_stop(self):
        write(self.t / 'bin/storagecrash.test.freebsd', 'fake')
        write(self.t / 'storagecrash', "#!/bin/sh\ncase $2 in *Repeated*) echo 'k=5: x' ;; *) echo 'testing: warning: no tests to run' ;; esac\n")
        self.assertIn('without its numbers', self.drive('bound', want=1))

    def test_zfsfull_records_both_boots_and_the_count(self):
        self.drive('--last', '2', 'zfsfull')
        lines = (self.t / 'e/zfsfull/rounds.txt').read_text().splitlines()
        self.assertEqual([l.split()[0] for l in lines], ['undone-1', 'failed-1', 'undone-2', 'failed-2'])
        for line in lines:
            m = re.fullmatch(r'(\w+)-\d acknowledged 41 boot_before (\S+ \S+) boot_after (\S+ \S+) exit (\d)(.*)', line)
            self.assertTrue(m, line)
            self.assertNotEqual(m[2], m[3])
            self.assertEqual(m[4], '1' if m[1] == 'failed' else '0')
            self.assertEqual(m[5], ' half a frame, every acknowledged record in front of it' if m[1] == 'failed' else '')
        # Two second runs at each point, and at "failed" the count in a copy cut at the half frame.
        self.assertEqual((self.t / 'segment').read_text().count('HFS_ZFS_FULL_ACKED=41 '), 6)
        for k in (1, 2):
            self.assertEqual((self.t / ('groot/pc-%s/zfsfull-failed-%d/segments/s/1.open.hfj' % (RUN, k))).stat().st_size, 9000)

    def test_zfsfull_takes_nothing_else_for_the_known_gap(self):
        whole = TORN.replace('5000 of 9000', '9000 of 9000')
        cases = {'records were lost': (LOST, OPENS % 41), 'lost in front of the half frame': (TORN, LOST),
                 'another error': ('    undo_zfs_test.go:180: J0 sync x: input/output error\n', OPENS % 41),
                 'half a frame and another error': (TORN + '    undo_zfs_test.go:189: more\n', OPENS % 41),
                 'no word': ('', OPENS % 41), 'no half frame': (whole, OPENS % 41), 'nothing counted': (TORN, '')}
        for n, (name, (refused, front)) in enumerate(cases.items()):
            with self.subTest(name):
                write(self.t / 'refused', refused)
                write(self.t / 'front', front)
                shutil.rmtree(self.t / 'groot')
                (self.t / 'groot').mkdir()
                for f in ('zfs', 'snaps', 'origins'):
                    if (self.t / f).is_file():
                        (self.t / f).unlink()
                self.assertIn('failed-1: FAIL', self.drive('--last', '1', 'zfsfull', want=1, evidence='e%d' % n))
                self.assertIn('window failed', (self.t / ('e%d/state' % n)).read_text())
                self.assertNotIn('in front', (self.t / ('e%d/zfsfull/rounds.txt' % n)).read_text())

    def test_a_killed_vm_that_nobody_has_reaped_yet_does_not_run(self):
        # run.sh leaves the dead VM in the process table for a second, as init may.
        write(self.t / 'vm/run.sh', LATE_REAPER)
        self.env['HFS_POWERCUT_VM_WAIT'] = '15'
        self.drive('--last', '1', 'zfsfull')
        self.assertEqual(len((self.t / 'e/zfsfull/rounds.txt').read_text().splitlines()), 2)

    def starts(self, lost=''):
        write(self.t / 'tool', START_TOOL)
        write(self.t / 'guest/ifconfig', pc.IFCONFIG)
        write(self.t / 'bin/homelabfs.freebsd', 'fake')
        if lost:
            write(self.t / 'lost', lost)

    def calls(self, name):
        return (self.t / name).read_text().splitlines()

    def test_the_start_cases(self):
        self.starts()
        out = self.drive('--last', '2', '--files', '40', 'start-counter', 'start-2')
        self.assertIn('NOT the lab', out)
        self.assertLess(out.index('start case 6'), out.index('start case 2'))
        verdict = (self.t / 'e/verdict.txt').read_text()
        # Two rounds are too few, and that is no reason to stop. The counter-test has one round.
        for want in ('INCONCLUSIVE start-2', '2 rounds count, 8 needed', 'PASS start-6', 'the judge said FAIL of this round', 'INCONCLUSIVE start cases'):
            self.assertIn(want, verdict)
        self.assertIn('INCONCLUSIVE start cases 2 6', out)
        self.assertRegex((self.t / 'e/state').read_text(), r'window started\n\d+ window passed\n$')
        self.assertEqual(sorted(str(p.relative_to(self.t / 'e')) for p in (self.t / 'e').glob('start-*/*')), ['start-2/cut-01', 'start-2/cut-02', 'start-6/cut-01'])
        self.assertEqual(self.calls('start-calls'), [a + ' ' + b for b in ('6 1 starts/c6/v', '2 1 starts/c2/v', '2 2 starts/c2/v') for a in ('init', 'write', 'verify')])
        # Round 2 goes on from what round 1 left: 5 commands, and 4 of the tool after the cut.
        first, second = (json.loads((self.t / ('e/start-2/cut-0%d/round.json' % n)).read_text())['jobs'][0]['start']['past'] for n in (1, 2))
        self.assertEqual(first, [{'mode': 'base', 'n': 80}, {'mode': 'change', 'n': 4}])
        self.assertEqual(second, first + [{'mode': 'make', 'n': 5}, {'mode': 'change', 'n': 4}])
        # One dataset for a case, and only that of the counter-test takes syncs for nothing.
        zfs = [c.replace('hfsdata0/pc-%s/' % RUN, '') for c in self.calls('zfs-calls') if 'starts/' in c or 'starts@' in c]
        self.assertEqual(zfs, ['zfs create -p -o sync=disabled starts/c6', 'zfs set quota=none starts/c6', 'zfs snapshot starts/c6@r01', 'zfs snapshot starts@c6-r01',
                               'zfs create -p -o sync=standard starts/c2', 'zfs set quota=none starts/c2', 'zfs snapshot starts/c2@r01', 'zfs snapshot starts@c2-r01',
                               'zfs set quota=none starts/c2', 'zfs snapshot starts/c2@r02', 'zfs snapshot starts@c2-r02'])
        self.assertEqual(self.calls('addresses'), ['lo0 10.254.254.1', 'lo0 10.254.254.2'])
        self.assertIn('  homelabfs.freebsd\n', (self.t / 'e/plan.sha256sums').read_text())
        cuts = [json.loads((self.t / ('e/start-2/cut-0%d/cut.json' % n)).read_text()) for n in (1, 2)]
        self.assertNotEqual(cuts[0]['boot_before'], cuts[0]['boot_after'])
        self.assertEqual(cuts[0]['boot_after'], cuts[1]['boot_before'])

    def test_a_loss_in_a_start_case_ends_the_run(self):
        self.starts(lost='2')
        self.assertIn('STOP: FAIL', self.drive('--last', '3', 'start-2', 'start-3', want=1))
        self.assertIn('5 acknowledged', (self.t / 'e/verdict.txt').read_text())
        self.assertIn('window failed', (self.t / 'e/state').read_text())
        self.assertEqual([p.name for p in (self.t / 'e').glob('start-*/*')], ['cut-01'])

    def test_a_counter_test_that_loses_nothing_ends_the_run(self):
        self.starts()
        write(self.t / 'tool', START_TOOL.replace('lost = c == 6 or', 'lost ='))
        self.assertIn('STOP: FAIL', self.drive('start-counter', 'start-2', want=1))
        self.assertIn('FAIL start-6', (self.t / 'e/verdict.txt').read_text())
        self.assertFalse((self.t / 'e/start-2').exists())

    def test_what_the_start_cases_refuse(self):
        self.assertIn('no homelabfs.freebsd', self.drive('start-1', want=2))
        write(self.t / 'bin/homelabfs.freebsd', 'fake')
        for args in (('--trim', 'start-1'), ('--daemon', 'start-1'), ('start-1', 'cuts'), ('start-1', 'zfsfull')):
            self.assertIn('need a run of their own', self.drive(*args, want=2))
        for args in (('start-1', 'start-1'), ('starts', 'start-counter')):
            self.assertIn('named twice', self.drive(*args, want=2))
        for case in ('start-0', 'start-6', 'start-', 'start'):
            self.assertIn('REFUSED ' + case, self.drive(case, want=2))
        self.assertFalse((self.t / 'e').exists())

    def test_refuses(self):
        for args in ((), ('cut',), ('--files', 'x', 'start-1'), ('--files', '0300', 'start-1'), ('--last', '0', 'cuts'), ('--last',)):
            self.assertIn('REFUSED', self.drive(*args, want=2))
        (self.t / 'bin/segment.test').unlink()
        self.assertIn('no segment.test', self.drive('zfsfull', want=2))
        self.assertFalse((self.t / 'e').exists())

    def recorder(self, body):
        """The real tool, but for `record -round FILE -out DIR`: BODY stands in for the recorder."""
        (self.t / 'bin/hfs-powercut').unlink()
        write(self.t / 'bin/hfs-powercut', '#!/bin/bash\ncase $1 in record) D=$5; %s ;; *) exec "$T/real-tool" "$@" ;; esac\n' % body)

    def test_a_round_that_goes_on_is_not_stopped_by_the_time(self):
        """The wait for the cut follows progress: acknowledgements for three times the wait,
        and the script is still there when the recorder itself gives up."""
        self.recorder('for i in $(seq 30); do echo "A plain $i" >>"$D/acks.log"; sleep 0.2; done; touch "$T/recorder-ended"; echo gave up')
        self.env['HFS_POWERCUT_VM_WAIT'] = '2'
        self.assertIn('round 01 never came to its cut: gave up', self.drive('--last', '1', 'cuts', want=1))
        self.assertTrue((self.t / 'recorder-ended').exists(), 'stopped by the time while the round went on')

    def test_a_round_that_stands_still_is_stopped(self):
        self.recorder('echo "A plain 1" >>"$D/acks.log"; echo stands; sleep 600 & trap "kill $!; touch $T/recorder-killed" TERM; wait')
        self.env['HFS_POWERCUT_VM_WAIT'] = '2'
        self.assertIn('round 01 never came to its cut: stands', self.drive('--last', '1', 'cuts', want=1))
        self.assertIn('window failed', (self.t / 'e/state').read_text())

    def test_only_qemu_is_ever_killed(self):
        other = subprocess.Popen(['sleep', '60'])
        self.addCleanup(other.kill)
        write(self.t / 'vm/run.sh', '#!/bin/sh\necho %d > "$T/vm/vm.pid"\n' % other.pid)
        self.env['HFS_POWERCUT_VM_WAIT'] = '2'
        self.assertIn('STOP', self.drive('cuts', want=1))
        self.assertIsNone(other.poll())
        self.assertIn('window failed', (self.t / 'e/state').read_text())


if __name__ == '__main__':
    unittest.main()
