"""Review of qc5, round 2: attacks on what is new since round 1 (REVIEW-qc5.md). Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_review2_qc5.py' -v
"""
from pathlib import Path
import os
import shutil
import subprocess
import tempfile
import time
import unittest

import test_fence_window as fence
import test_guest_vm as gv

write = fence.write
RESULTS = gv.REPO / 'docs/lab/results'
R1, R2 = '20261223-fence-r1', '20261223-fence-r2'


class TodaysRuns(unittest.TestCase):
    """`owed` of all three drivers in a checkout that holds the real evidence of today."""
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='owed-'))
        self.addCleanup(shutil.rmtree, self.t)
        self.repo = self.t / 'repo'
        for f in (gv.REPO / 'tools/lab').glob('*.sh'):
            (self.repo / 'tools/lab').mkdir(parents=True, exist_ok=True)
            shutil.copy(f, self.repo / 'tools/lab')
        self.at = self.repo / 'docs/lab/results'
        for r in (R1, R2):
            shutil.copytree(RESULTS / r, self.at / r)
        self.lock = self.t / '.hfs-fence.lock'
        write(self.lock, 'pid 1, fence-20261223-r2 uninstall since x, owes nothing, log %s/driver.log\n' % (self.at / R2))

    def owed(self, rc):
        out = []
        for kind in ('fence', 'power-cut', 'guest-vm'):
            r = subprocess.run([str(self.repo / ('tools/lab/%s-window.sh' % kind)), 'owed'], env={'HOME': str(self.t), 'PATH': os.environ['PATH']},
                               text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=60)
            self.assertEqual(r.returncode, rc, r.stdout)
            out.append(r.stdout)
        self.assertEqual(len(set(out)), 1, out)  # whichever driver is asked
        return out[0]

    def cut(self, run, *lost):
        f = self.at / run / 'state'
        f.write_text(''.join(l for l in f.read_text().splitlines(True) if not any(x in l for x in lost)))

    def test_as_they_are_nothing_is_owed(self):
        self.assertIn('none of the 2 runs', self.owed(0))

    def test_r2_without_its_finish_is_named_with_its_command(self):
        self.cut(R2, 'finish passed')
        out = self.owed(1)
        self.assertIn('OWES FINISH fence-20261223-r2', out)
        self.assertIn('tools/lab/fence-window.sh finish --run fence-20261223-r2', out)
        self.assertNotIn('fence-20261223-r1', out)

    def test_a_state_that_is_older_than_the_journal_owes(self):
        self.cut(R2, 'window', 'finish')
        self.assertIn('OWES FINISH fence-20261223-r2', self.owed(1))

    def test_a_lost_state_owes(self):
        (self.at / R1 / 'state').unlink()
        self.assertIn('OWES FINISH fence-20261223-r1', self.owed(1))

    def test_one_of_each_kind(self):
        self.cut(R2, 'finish passed')
        for kind in ('guest-vm', 'power-cut'):
            for n, tail in (('1', ''), ('2', '3 finish passed\n')):
                d = self.at / ('20261223-%s-r%s' % (kind, n))
                write(d / 'run', '%s-20261223-r%s\n' % (kind, n))
                write(d / 'state', '1 plan passed\n2 window started\n' + tail)
        out = self.owed(1)
        self.assertEqual(out.count('OWES FINISH'), 3, out)
        for kind in ('fence', 'guest-vm', 'power-cut'):
            run = 'fence-20261223-r2' if kind == 'fence' else kind + '-20261223-r1'
            self.assertIn('tools/lab/%s-window.sh finish --run %s' % (kind, run), out)

    def test_a_fence_run_of_another_checkout_that_is_gone(self):
        write(self.lock, 'pid 1, guest-vm-20261223-r1 facts since x, log %s/driver.log\nowes a finish: fence-20261223-r3, log /gone/20261223-fence-r3/driver.log\n' % (self.at / R2))
        self.assertIn('OWES FINISH fence-20261223-r3 (its folder /gone/20261223-fence-r3 is not there', self.owed(1))


class NewParts(gv.Lab):
    def fence_host(self, *args):
        return fence.Lab.host(self, *args)

    def test_a_cut_stop_or_start_in_the_new_form_bars_rocky(self):
        self.vm('stop', 'rocky')
        self.assertNotIn('BAD', self.ok(self.fence_host('guests-down')))
        for call in ('stop-lab %s 0 apply', 'stop-lab %s 1 apply', 'start-lab %s apply'):
            write(self.t / 'extra-ps', '4242 /bin/sh -s -- ' + call % gv.RUN)
            self.assertIn('BAD lifecycle call still runs', self.ok(self.fence_host('guests-down'), 1))

    def test_only_a_lock_of_this_host_is_locked(self):
        write(self.t / 'f3/hostname', '#!/bin/sh\necho f3.lan\n')
        (self.t / 'f3/vm').unlink()

        def state(row):
            write(self.t / 'f3/vm', '#!/bin/sh\necho "NAME STATE"\necho "hfs-test1 x %s"\n' % row)
            return self.ok(self.host('state')).strip()
        for row, want in (('Locked (f3.lan)', 'Locked'), ('Locked (f2.lan)', '(f2.lan)'), ('Locked (f3)', '(f3)'), ('Running (4242)', '(4242)'),
                          ('Stopped', 'Stopped'), ('Suspended', 'Suspended')):
            self.assertEqual(state(row), want)
        # A guest that is just starting has the lock, and a process that names it.
        for line in ('4242 /bin/sh /usr/local/sbin/vm _run hfs-test1', '4242 /bin/sh /usr/local/sbin/vm start hfs-test1', '4242 bhyve: hfs-test1 (bhyve)'):
            write(self.t / 'extra-ps', line)
            self.assertNotEqual(state('Locked (f3.lan)'), 'Locked')

    def test_no_answer_is_not_down(self):
        script = 'source %s\nfor a in "" "ssh: timed out" "Stopped x" "xStopped" "(4242)" "Locked (f3)"; do gv() { echo "$a"; }; if second_down; then echo "DOWN $a"; fi; done\n' % gv.WINDOW
        r = subprocess.run(['bash', '-c', script], env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=60)
        self.assertNotIn('DOWN', r.stdout)

    def test_a_claim_store_that_cannot_be_logged_cancels(self):
        """The answer of the stop goes through a file: without it Rocky must not be stopped."""
        self.to_window()
        (self.t / 'e/before-end/stop.txt').mkdir(parents=True)
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('CANCELLED', out)
        self.assertNotIn('stop rocky', self.calls())
        self.assertTrue(self.pid('rocky'))
        self.assertEqual(self.canary(), [])

    def test_the_daemon_gone_after_the_probe_cancels(self):
        """serve's pid file is lost: no later kill is possible, so Rocky is not stopped for it."""
        self.to_window()
        pid = self.t / ('root/var/tmp/hfs-%s/home/serve.pid' % gv.RUN)
        pid.unlink()
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('FAIL the daemon could not be killed later', out)
        self.assertNotIn('stop rocky', self.calls())

    def test_an_f3_that_came_back_with_rocky_gets_no_guest(self):
        """f3 rebooted in the window and Rocky autostarted: the driver, still alive, goes on."""
        self.to_window()
        script = '''source %s
E=$T/e APPLY=1 FRUN=%s D=$T/e/x; mkdir -p "$D"
GPID=1 GSTART=x
if both_up; then echo UP; fi
gv start-lab apply''' % (gv.WINDOW, gv.RUN)
        r = subprocess.run(['bash', '-c', script], env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)
        self.assertNotIn('UP\n', r.stdout)
        self.assertIn('rocky is not stopped', r.stdout)
        self.assertEqual((self.pid('hfs-test0'), self.pid('hfs-test1')), ('', ''))
        self.assertTrue(self.pid('rocky'))


def load_tests(loader, _tests, _pattern):
    """Only this file's tests, not those of the imported classes."""
    suite = unittest.TestSuite()
    for c in (TodaysRuns, NewParts):
        suite.addTests(c(n) for n in vars(c) if n.startswith('test'))
    return suite


if __name__ == '__main__':
    unittest.main()
