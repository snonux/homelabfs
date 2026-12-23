"""Review of b55's fill: the real guestgate.sh and evaluator on the fake hosts of
test_guestgate_runner.py. Prints what happened; no host.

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


def show(p):
    print('\nexit', p.returncode)
    print('\n'.join(l[:260] for l in p.stdout.splitlines() if re.search('VERDICT|RESULT|WATCHDOG|did not start', l)))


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
        self.prepared()
        self.smoke()
        r.fx.attempt(self.e, 'G10', 'revoked', 1)
        for n in (1, 2):
            r.fx.attempt(self.e, 'G10', 'stopped', n)
        self.tell('faults', 'start-again 1 fail')
        show(self.do('run', '--gate', 'G10', '--apply'))

    def test_a_tool_changes_during_the_run(self):
        """In a copy of tools/lab, as after a merge in the checkout of the run."""
        lab = self.t / 'repo/tools/lab'
        shutil.copytree(LAB, lab)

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


if __name__ == '__main__':
    unittest.main(argv=sys.argv[:1] + (sys.argv[1:] or ['Probe']))
