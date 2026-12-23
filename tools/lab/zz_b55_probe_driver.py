"""Review of b55's fill: the real guestgate.sh and evaluator on the fake hosts of
test_guestgate_runner.py. Prints what happened; no host. Round 2: from test_r2_ on.

    python3 -B tools/lab/zz_b55_probe_driver.py [Probe.test_NAME]
"""
import hashlib
import re
import shutil
import subprocess
import sys
import threading
import time
import unittest
from pathlib import Path

LAB = Path(__file__).resolve().parent
sys.path.insert(0, str(LAB))
import test_guestgate_runner as r  # noqa: E402

Base = r.Driver


def show(p, what=''):
    print('\n%s exit %d' % (what, p.returncode))
    print('\n'.join(l[:300] for l in (p.stdout + p.stderr).splitlines() if re.search('VERDICT|RESULT|WATCHDOG|REFUSED|STOP|did not start|kept', l)))


class Probe(Base):
    def when(self, call, act):
        """ACT as soon as the driver makes the first remote call that matches CALL."""
        def look():
            end = time.time() + 120
            while time.time() < end:
                if any(re.match(call, c) for c in self.calls()):
                    return act()
                time.sleep(0.01)
        threading.Thread(target=look, daemon=True).start()

    def test_daemon_dies_before_the_stop(self):
        """It dies by itself while the driver unmounts after the workload."""
        self.prepared()
        self.when('rocky umount', lambda: self.tell('up', '0'))
        show(self.do('run', '--gate', 'G1', '--apply'))
        print('stop.txt of mount-01:', repr((self.e / 'G1/mount-01/stop.txt').read_text()))

    def test_no_start_after_the_loss_of_authority(self):
        for word in ('fail', 'no'):  # no answer (255), and an answered FAIL
            with self.subTest(word):
                self.doCleanups()
                self.setUp()
                self.prepared()
                self.smoke()
                r.fx.attempt(self.e, 'G10', 'revoked', 1)
                for n in (1, 2):
                    r.fx.attempt(self.e, 'G10', 'stopped', n)
                self.tell('faults', 'start-again 1 ' + word)
                show(self.do('run', '--gate', 'G10', '--apply'), word)

    def test_a_tool_changes_during_the_run(self):
        """In a copy of tools/lab, as after a merge in the checkout of the run."""
        lab = self.t / 'repo/tools/lab'
        shutil.copytree(LAB, lab)
        (self.t / 'repo/docs/lab').mkdir(parents=True)
        shutil.copy(LAB.parent.parent / 'docs/lab/rocky-known_hosts', self.t / 'repo/docs/lab')

        def run(action, *args):
            p = subprocess.run(['bash', str(lab / 'guestgate.sh'), action, '--run', r.RUN, '--evidence', str(self.e), *args], text=True, capture_output=True,
                               env=self.env, stdin=subprocess.DEVNULL, timeout=200)
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
            return p
        run('plan', '--bin', str(self.t / 'homelabfs'), '--mount-bin', str(self.t / 'mount'))
        run('prepare', '--apply')
        tool = lab / 'guestgate-rocky.sh'
        self.when('rocky workload', lambda: tool.write_text(tool.read_text().replace('gate_main "$@"\n', 'echo not reviewed\ngate_main "$@"\n')))
        show(run('run', '--gate', 'G1', '--apply'))
        # The fake ssh leaves a file parsed-SHA for each script that it was sent.
        sent = ''.join((lab / 'nfs7-client.sh').read_text().splitlines(True)[:-1]) + tool.read_text()
        print('the changed script was sent to Rocky:', (self.t / ('parsed-' + hashlib.sha256(sent.encode()).hexdigest())).exists())

    def test_r2_a_copy_is_damaged_while_mounted(self):
        """Each tool of the copy in turn, during the first workload; then run and cleanup,
        the file put back, cleanup."""
        for name in ('nfs7-client.sh', 'nfs7-serve.sh', 'guestgate-pins.sh', 'guestgate_eval.py', 'nfs7-window.sh'):
            with self.subTest(name):
                self.doCleanups()
                self.setUp()
                self.prepared()
                tool = self.e / 'reviewed/tools/lab' / name
                good = tool.read_bytes()
                self.when('rocky workload', lambda: tool.write_bytes(good + b'\n# damaged\n'))
                show(self.do('run', '--gate', 'G1', '--apply'), name + ': run')
                mounts = self.t / 'mounts'
                print('mounted:', repr(mounts.read_text()), 'daemon up:', (self.t / 'up').read_text())
                show(self.do('cleanup', '--apply'), 'cleanup with the damaged copy')
                tool.write_bytes(good)
                show(self.do('cleanup', '--apply'), 'cleanup after it was put back')

    def test_r2_other_damage_and_cleanup(self):
        self.prepared()
        for f in ('homelabfs.bin', 'guestgate-mount.bin', 'plan.sha256', 'reviewed/docs/lab/rocky-known_hosts'):
            p = self.e / f
            good = p.read_bytes()
            p.unlink()
            show(self.do('cleanup', '--apply'), 'cleanup without ' + f)
            p.write_bytes(good)
        show(self.do('cleanup', '--apply'), 'cleanup, all there again')

    def test_r2_a_plan_that_was_interrupted(self):
        """plan ends before plan.sha256 and before the binaries are copied."""
        self.plan()
        for f in ('plan.sha256', 'homelabfs.bin', 'guestgate-mount.bin'):
            (self.e / f).unlink()
        again = ('plan', '--bin', str(self.t / 'homelabfs'), '--mount-bin', str(self.t / 'mount'))
        for args in (again, ('check',), ('cleanup', '--apply')):
            show(self.do(*args), args[0])

    def test_r2_the_stop_has_no_answer(self):
        """The daemon died by itself, and the one answer that says so is lost."""
        self.prepared()

        def die():
            self.tell('up', '0')
            self.tell('faults', 'stop 1 fail')
        self.when('rocky umount', die)
        show(self.do('run', '--gate', 'G1', '--apply'))
        print('stop.txt of mount-01:', repr((self.e / 'G1/mount-01/stop.txt').read_text()))


if __name__ == '__main__':
    unittest.main(argv=sys.argv[:1] + (sys.argv[1:] or ['Probe']))
