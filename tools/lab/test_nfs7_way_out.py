"""Every step and every kill point of the NFS7 window's step table (round 2 of the
review of vc5-zc5, G1 to G3): a SIGKILL before any line of the journal leaves
what that journal shows; `owed` then names one way out, and that command, with
its arguments as printed, settles it: `owed` ends 0 and Rocky runs. On
test_nfs7_window's fake hosts; the printed command runs through the same
harness as every test there (its tools directory has the fake vms.sh).

    python3 -B -m unittest discover -s tools/lab -p test_nfs7_way_out.py -v
"""
import os
import re
import shlex
import shutil
import signal
import subprocess
import unittest
from pathlib import Path

import test_fence_window as fw
import test_nfs7_r5 as r5
import test_nfs7_window as nw

# The driver killed directly before its KILL_AT-th line of the journal: a step,
# a rollback or an undo-w3, whatever writes it.
KILLED = r'''journal() {
	[ "$APPLY" = 1 ] || return 0
	n=$(($(cat "$T/kills" 2>/dev/null || echo 0) + 1))
	echo "$n" >"$T/kills"
	[ "$n" != "$KILL_AT" ] || kill -KILL $$
	printf '%s %s\n' "$(stamp)" "$*" >>"$E/journal"
}
main "$@"'''
WAY = re.compile(r'\): cd (\S+) && tools/lab/nfs7-window\.sh (.*)$')


def step_args(step):
    return ('cleanup', '--apply') if step == 'W9' else ('run', '--step', step, '--apply')


class WayOut(unittest.TestCase):
    """The kill, the way out as printed, and the check (no tests of its own)."""

    def fresh(self):
        self.h = nw.Hosts(self.addCleanup)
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
        shutil.rmtree(self.h.t)
        shutil.copytree(self.saved, self.h.t, symlinks=True)

    def run_killed(self, args, k, run, e):
        """In a session of its own: the kill takes the driver, and then its
        children go too, as when an operator's session ends; none of them is
        left to write into the state the next case restores."""
        (self.h.t / 'kills').unlink(missing_ok=True)
        prelude = 'source "$SCRIPT"\nLAB=$LABDIR\n' + ('REPO=$REPODIR\n' if 'REPODIR' in self.h.env else '')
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
        """The one way out that owed names, as printed; then nothing is owed."""
        r = self.owed()
        if r.returncode == 0:
            self.assertNotEqual(self.rocky(), 'Stopped', '%s: Rocky is down and nothing is owed' % where)
            return
        ways = [l for l in r.stdout.splitlines() if l.startswith('OWES ')]
        self.assertEqual(len(ways), 1, '%s: %s' % (where, r.stdout))
        m = WAY.search(ways[0])
        self.assertTrue(m, ways[0])
        self.assertTrue((Path(m.group(1)) / 'tools/lab/vms.sh').exists(), ways[0])
        # As a shell reads it: an unquoted ~/ at a word's start is the home.
        home = self.h.env['HOME']
        args = [home + w[1:] if w.startswith('~/') else w for w in shlex.split(m.group(2))]
        p = self.h.bash('main "$@"', *args)
        r = self.owed()
        self.assertEqual(r.returncode, 0, '%s\nnamed: %s\nit said: %s\nthen owed: %s' % (where, ways[0], p.stdout[-1500:], r.stdout))
        self.assertNotEqual(self.rocky(), 'Stopped', '%s: %s' % (where, ways[0]))

    def sweep(self, args, label, keep=True, run=nw.RUN, e=None, rc=0):
        """Every kill point of ARGS from the state now, each settled; then ARGS
        runs to its end with RC, and its state stays if KEEP. Returns the kill points."""
        self.save()
        k = 0
        while True:
            k += 1
            p = self.run_killed(args, k, run, e or self.h.e)
            if p.returncode != -9:
                break
            with self.subTest(label, kill=k):
                self.settle('%s, killed before line %d of its journal' % (label, k))
            self.restore()
        self.assertGreater(k, 1, '%s wrote no line of the journal: %s' % (label, p.stdout[-3000:]))
        # The run to its end: the plain driver, from the state before any kill.
        self.restore()
        p = self.h.bash('main "$@"', *args, '--run', run, '--evidence', str(e or self.h.e))
        self.assertEqual(p.returncode, rc, label + ': ' + p.stdout[-3000:])
        if not keep:
            self.restore()
        return k - 1


class UndoW3(WayOut):
    """undo-w3 of r5's W3 by run r6, on test_nfs7_r5's world (G3): every kill
    point, also those after its rollback of W3, has its way out."""

    def setUp(self):
        self.fresh()
        self.h.env.update(r5.GIT_KEYS, REPODIR=str(r5.REPO))
        self.ok(self.h.bash('main "$@"', 'plan', '--run', r5.R6, '--evidence', str(self.h.e), '--bin', str(self.h.t / 'hbin'),
                            '--nfsfront-test', str(self.h.t / 'nft'), '--expect-slot', '5:1'))
        (self.h.t / 'f3pre').write_text(r5.fx.render(r5.fx.f3_r5_end()))
        (self.h.t / 'rpre').write_text(r5.fx.render(r5.fx.rocky_r5_end()))

    def test_every_kill_point_of_undo_w3(self):
        self.assertGreater(self.sweep(('undo-w3', '--from', r5.R5, '--apply'), 'undo-w3', run=r5.R6), 2)
        self.assertEqual(self.owed().returncode, 0)


class Steps(WayOut):
    """W1 to W9 of one window from W0, and its rollbacks."""

    def setUp(self):
        self.fresh()
        self.ok(self.h.main('plan', '--bin', str(self.h.t / 'hbin'), '--nfsfront-test', str(self.h.t / 'nft'), '--expect-slot', '5:1'))
        self.ok(self.h.main('preflight'))

    def test_every_step_and_every_kill_point(self):
        for step in nw.STEPS[1:]:
            self.assertGreater(self.sweep(step_args(step), step), 0, step)
            # The rollback with Rocky down, at each kill point; with Rocky up with
            # its NIC it changes nothing, ends 1 by design (plan section 9), and
            # the way out owed then names settles it.
            if step == 'W4':
                self.sweep(('rollback', '--apply'), 'rollback after W4', keep=False)
            if step == 'W5c':
                self.save()
                self.assertEqual(self.h.main('rollback', '--apply').returncode, 1)
                self.assertIn('OWES CLEANUP', self.owed().stdout)
                self.settle('rollback after W5c')
                self.restore()
        self.assertEqual(self.owed().returncode, 0)


if __name__ == '__main__':
    unittest.main()
