"""Every step and every kill point of the NFS7 window's step table (round 2 of the
review of vc5-zc5, G1 to G3): a SIGKILL before any line of the journal leaves
what that journal shows; `owed` then names one way out, and that command, with
its arguments as printed, settles it: `owed` ends 0 and Rocky runs. On
test_nfs7_window's fake hosts; the printed command runs through the same
harness as every test there (its tools directory has the fake vms.sh).

The sweep is one part per step (its world brought there by the steps before it,
run to their ends) and one for undo-w3; Sweep runs all parts at once, each in a
process of its own, and fails with the output of every part that failed.

    python3 -B -m unittest discover -s tools/lab -p test_nfs7_way_out.py -v
    WAY_OUT_PART=W4 python3 -B -m unittest test_nfs7_way_out.Part   (one part, from tools/lab)
"""
import os
import re
import shlex
import shutil
import signal
import subprocess
import sys
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import left_running
import test_fence_window as fw
import test_nfs7_r5 as r5
import test_nfs7_window as nw

# The driver killed directly before its KILL_AT-th line of the journal: a step,
# a rollback or an undo-w3, whatever writes it.
KILLED = r'''journal() {
	[ "$APPLY" = 1 ] || return 0
	n=$(($(cat "$T/kills" 2>/dev/null) + 1))
	printf '%s\n' "$n" >"$T/kills"
	[ "$n" != "$KILL_AT" ] || kill -KILL $$
	printf '%s %s\n' "$(stamp)" "$*" >>"$E/journal"
}
main "$@"'''
# The fake f3 answers every undo-check; the real one refuses an f3 on which W3's
# rollback ran (its journal, rocky.conf, the switch). So does this one, from the
# end of that rollback ($T is restored with the world before each kill point).
REFUSING_F3 = r'''eval "real_$(declare -f f3_tool)"
f3_tool() {
	if [ "$1 $2" = 'nfs7-net.sh undo-check' ] && [ -e "$T/net-rolled-back" ]; then
		return 1 # the exit is the answer; its words are the real tool's
	fi
	real_f3_tool "$@" || return
	if [ "$1 $2" = 'nfs7-net.sh rollback' ]; then : >"$T/net-rolled-back"; fi
}
'''
# CLOSE-LINE says what a person does first, then its command, as the others do.
WAY = re.compile(r'(?:\): |, then closes it: )cd (\S+) && tools/lab/nfs7-window\.sh (.*)$')


def step_args(step):
    return ('cleanup', '--apply') if step == 'W9' else ('run', '--step', step, '--apply')


class WayOut(unittest.TestCase):
    """The kill, the way out as printed, and the check (no tests of its own)."""
    prelude = ''  # bash before main, in the killed driver and in the way out

    def fresh(self):
        self.h = nw.Hosts(self.addCleanup)
        # The parts run at once: a workload's watchdog of 1 s would fail on a
        # loaded machine, not on what is tested here (no case here hangs).
        self.h.env['HFS_NFS_WATCHDOG'] = '30'
        self.saved = Path(str(self.h.t) + '-saved')
        self.addCleanup(shutil.rmtree, self.saved, True)

    def ok(self, p):
        self.assertEqual(p.returncode, 0, p.stdout[-3000:] + p.stderr[-2000:])
        return p

    def owed(self):
        return subprocess.run(['bash', str(fw.WINDOW), 'owed'], env=self.h.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)

    def rocky(self):
        return [l.split()[-1] for l in (self.h.t / 'snap').read_text().splitlines() if l.startswith('rocky')][0]

    def save(self):
        shutil.rmtree(self.saved, True)
        shutil.copytree(self.h.t, self.saved, symlinks=True)

    def restore(self):
        # The kill took the driver's session. A child in a session of its own would still
        # write into the state that is restored here.
        self.assertEqual(left_running.end(self.h.t), [], 'processes of the killed driver that do not end')
        shutil.rmtree(self.h.t)
        shutil.copytree(self.saved, self.h.t, symlinks=True)

    def run_killed(self, args, k, run, e):
        """In a session of its own: the kill takes the driver, and then its
        children go too, as when an operator's session ends; none of them is
        left to write into the state the next case restores."""
        (self.h.t / 'kills').unlink(missing_ok=True)
        prelude = 'source "$SCRIPT"\nLAB=$LABDIR\n' + ('REPO=$REPODIR\n' if 'REPODIR' in self.h.env else '') + self.prelude
        p = subprocess.Popen(['bash', '-c', prelude + KILLED, 'nfs7-window.sh', *args, '--run', run, '--evidence', str(e)],
                             env=dict(self.h.env, KILL_AT=str(k)), stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                             stderr=subprocess.STDOUT, text=True, start_new_session=True)
        try:
            p.stdout_text = p.communicate(timeout=240)[0]
        finally:
            try:
                os.killpg(p.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        p.stdout = p.stdout_text
        return p

    def settle(self, where):
        """The one way out that owed names, as printed, run to its end; then nothing
        is owed. A rollback that finds Rocky running with W3's NIC ends 1 by design
        (plan section 9) and owed names W9: so at most two, never the same twice."""
        r, said = self.owed(), []
        while r.returncode != 0:
            ways = [l for l in r.stdout.splitlines() if l.startswith('OWES ')]
            self.assertEqual(len(ways), 1, '%s: %s' % (where, r.stdout))
            m = WAY.search(ways[0])
            self.assertTrue(m, ways[0])
            self.assertTrue((Path(m.group(1)) / 'tools/lab/vms.sh').exists(), ways[0])
            self.assertLess(len(said), 2, '%s\n%s\nthen owed: %s' % (where, '\n'.join(said), r.stdout))
            self.assertNotIn(m.group(2), [s.split('\n')[0] for s in said], '%s: the same way twice\n%s' % (where, '\n'.join(said)))
            # As a shell reads it: an unquoted ~/ at a word's start is the home.
            home = self.h.env['HOME']
            args = [home + w[1:] if w.startswith('~/') else w for w in shlex.split(m.group(2))]
            p = self.h.bash(self.prelude + 'main "$@"', *args)
            said.append('%s\nit said: %s' % (m.group(2), p.stdout[-1500:]))
            r = self.owed()
        self.assertNotEqual(self.rocky(), 'Stopped', '%s: Rocky is down and nothing is owed\n%s' % (where, '\n'.join(said)))

    def sweep(self, args, label, keep=True, run=nw.RUN, e=None, rc=0, share=(1, 1)):
        """Every kill point of ARGS from the state now, or those of this SHARE (I of
        N), each settled; then ARGS runs to its end with RC, and its state stays if
        KEEP. Returns the kill points it took."""
        self.save()
        k, took = share[0], 0
        while True:
            p = self.run_killed(args, k, run, e or self.h.e)
            if p.returncode != -9:
                break
            with self.subTest(label, kill=k):
                self.settle('%s, killed before line %d of its journal' % (label, k))
            self.restore()
            k, took = k + share[1], took + 1
        self.assertGreater(took, 0, '%s: no kill point: %s' % (label, p.stdout[-3000:]))
        # The run to its end: the plain driver, from the state before any kill.
        self.restore()
        p = self.h.bash(self.prelude + 'main "$@"', *args, '--run', run, '--evidence', str(e or self.h.e))
        self.assertEqual(p.returncode, rc, label + ': ' + p.stdout[-3000:])
        if not keep:
            self.restore()
        return took


# The two steps with the most kill points are shared out: share I of N takes the
# kill points I, I+N, I+2N, ... of the step, so the shares together take each one.
SHARES = {'W6': 3, 'W8': 6}
PARTS = ['%s:%d/%d' % (s, i, SHARES[s]) if s in SHARES else s
         for s in nw.STEPS[1:] for i in range(1, SHARES.get(s, 1) + 1)] + ['undo-w3']


class Part(WayOut):
    """One part of the sweep, named by WAY_OUT_PART (Sweep sets it): a step of one
    window from W0, or a share of its kill points (SHARES), with the steps before
    it run to their ends, and the rollbacks after W4 and W5c; or undo-w3."""

    def setUp(self):
        self.part = os.environ.get('WAY_OUT_PART')
        if not self.part:
            self.skipTest('a part of Sweep, which runs every part')
        self.assertIn(self.part, PARTS)
        self.part, _, share = self.part.partition(':')
        self.share = tuple(map(int, (share or '1/1').split('/')))
        self.fresh()

    def test_part(self):
        if self.part == 'undo-w3':
            self.undo_w3()
        else:
            self.step(self.part)
        if self.part in ('W9', 'undo-w3'):  # the end of the window, and of undo-w3, owe nothing
            self.assertEqual(self.owed().returncode, 0)

    def undo_w3(self):
        """undo-w3 of r5's W3 by run r6, on test_nfs7_r5's world (G3): every kill
        point, also those after its rollback of W3, has its way out; one after
        the rollback of W3 also with an f3 whose undo-check refuses since that
        rollback ran, as the real one does (review round 3, H3)."""
        self.h.env.update(r5.GIT_KEYS, REPODIR=str(r5.REPO))
        self.ok(self.h.bash('main "$@"', 'plan', '--run', r5.R6, '--evidence', str(self.h.e), '--bin', str(self.h.t / 'hbin'),
                            '--nfsfront-test', str(self.h.t / 'nft'), '--expect-slot', '5:1'))
        (self.h.t / 'f3pre').write_text(r5.fx.render(r5.fx.f3_r5_end()))
        (self.h.t / 'rpre').write_text(r5.fx.render(r5.fx.rocky_r5_end()))
        self.prelude = REFUSING_F3
        self.assertGreater(self.sweep(('undo-w3', '--from', r5.R5, '--apply'), 'undo-w3', run=r5.R6), 2)

    def step(self, step):
        """STEP of one window from W0, at each kill point. The rollback with Rocky
        down, at each kill point; with Rocky up with its NIC it changes nothing,
        ends 1 by design (plan section 9), and the way out owed then names
        settles it."""
        self.ok(self.h.main('plan', '--bin', str(self.h.t / 'hbin'), '--nfsfront-test', str(self.h.t / 'nft'), '--expect-slot', '5:1'))
        self.ok(self.h.main('preflight'))
        for before in nw.STEPS[1:nw.STEPS.index(step)]:
            self.ok(self.h.bash('main "$@"', *step_args(before), '--run', nw.RUN, '--evidence', str(self.h.e)))
        self.assertGreater(self.sweep(step_args(step), step, share=self.share), 0, step)
        if step == 'W4':
            self.sweep(('rollback', '--apply'), 'rollback after W4', keep=False)
        if step == 'W5c':
            self.save()
            self.assertEqual(self.h.main('rollback', '--apply').returncode, 1)
            self.assertIn('OWES CLEANUP', self.owed().stdout)
            self.settle('rollback after W5c')
            self.restore()


class CloseLine(WayOut):
    """A journal line cut by a full disk (review round 3, H1): what is written
    after it stays readable, owed names close-line for it, and that, a person's
    command, ends it; the rest of the journal still decides."""
    CUT = '2026-12-24T10:00:0'

    def setUp(self):
        self.fresh()
        self.ok(self.h.main('plan', '--bin', str(self.h.t / 'hbin'), '--nfsfront-test', str(self.h.t / 'nft'), '--expect-slot', '5:1'))
        self.ok(self.h.main('preflight'))
        for step in nw.STEPS[1:nw.STEPS.index('W2') + 1]:
            self.ok(self.h.main(*step_args(step)))
        self.assertEqual(self.rocky(), 'Stopped')
        with open(self.h.e / 'journal', 'a') as f:
            f.write(self.CUT)
        self.n = len((self.h.e / 'journal').read_text().splitlines())

    def test_lines_after_it_stay_readable(self):
        self.assertEqual(self.h.main('rollback', '--apply').returncode, 0)
        lines = (self.h.e / 'journal').read_text().splitlines()
        self.assertEqual(lines[self.n - 1], self.CUT)
        self.assertIn('undone', lines[-1])
        out = self.owed().stdout
        self.assertEqual(len([l for l in out.splitlines() if l.startswith('OWES CLOSE-LINE ')]), 1, out)
        self.assertIn('line %d is no journal line' % self.n, out)
        self.assertNotIn('Rocky is stopped', out)
        self.settle('cut, then the rollback')

    def test_closed_then_the_rollback_starts_rocky(self):
        out = self.owed().stdout
        self.assertIn('close-line --line %d --run %s' % (self.n, nw.RUN), out)
        self.assertIn('Rocky is stopped by this run', out)
        self.settle('cut, Rocky stopped')  # close-line, then the rollback it names

    def test_only_a_line_that_cannot_be_read(self):
        before = (self.h.e / 'journal').read_text()
        p = self.h.main('close-line', '--line', '1', '--apply')
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertIn('nothing was done', p.stderr)
        self.assertEqual((self.h.e / 'journal').read_text(), before)
        self.assertEqual(self.h.main('close-line', '--line', 'x', '--apply').returncode, 2)


class Sweep(unittest.TestCase):
    """Every part at once, each a process of its own (Part); all must pass."""

    def test_every_step_and_every_kill_point(self):
        here = Path(__file__).resolve().parent

        def run(part):
            p = subprocess.run([sys.executable, '-B', '-m', 'unittest', 'test_nfs7_way_out.Part'], cwd=here,
                               env=dict(os.environ, WAY_OUT_PART=part), text=True,
                               stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=3600)
            return part, p

        with ThreadPoolExecutor(max_workers=min(len(PARTS), max(2, os.cpu_count() or 2))) as pool:
            done = list(pool.map(run, PARTS))
        failed = ['== %s (rc %d)\n%s' % (part, p.returncode, p.stdout[-6000:]) for part, p in done
                  if p.returncode != 0 or 'skipped' in p.stdout.splitlines()[-1]]
        self.assertEqual(failed, [], '\n'.join(failed))


if __name__ == '__main__':
    unittest.main()
