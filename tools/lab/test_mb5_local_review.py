"""Attacks of the review of mb5-local on vms.sh (REVIEW-mb5-local.md).

Offline: the HOST script over the stubs of test_vms_sh.py; no SSH, VM or host.
"""
import os
import pathlib
import subprocess
import tempfile
import unittest

from test_vms_sh import HostRig

GUESTS = ['hfs-test0', 'hfs-test1', 'hfs-test2']


class TheWindow(HostRig):
    def test_start_rocky_beside_running_guests_says_why(self):
        """Finding B1: start-rocky ended with 1 and no word while the guests ran,
        as after a broken window."""
        self.inventory(running=GUESTS)
        for shell, proc, log in self.run_action('start-rocky'):
            with self.subTest(shell=shell):
                self.assertEqual(proc.returncode, 1)
                self.assertIn('Refusing start-rocky: hfs-test0 is not Stopped', proc.stderr)
                self.assertIn('stop-lab first', proc.stderr)
                self.assertIn('Nothing was started.', proc.stderr)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def test_known_gap_off_looks_successful_with_closed_guests(self):
        """Finding N2: with closed configurations and the switch off, start-lab and
        start-guest0 end with 0 and no word, while no guest runs."""
        script = self.script.replace('launch_guard=on', 'launch_guard=off')
        self.assertEqual(script.count('launch_guard=off'), 1)
        self.script = script
        for action, started in (('start-lab', GUESTS), ('start-guest0', GUESTS[:1])):
            for shell, proc, log in self.run_action(action):
                with self.subTest(action=action, shell=shell):
                    self.assertEqual((proc.returncode, proc.stderr), (0, ''))
                    self.assertEqual([c for c in log if c.startswith('vm ')], ['vm start ' + g for g in started])
                    # The stub's guests stay Stopped, as bhyve's status 4 leaves them.
                    self.assertNotIn('Running', proc.stdout)

    def test_rocky_starts_as_before_whatever_the_switch(self):
        """The production start path: the same one command, guard on or off."""
        for state in ('off', 'on'):
            script = self.script.replace('launch_guard=on', 'launch_guard=off').replace('launch_guard=off', 'launch_guard=' + state)
            self.script = script
            for shell, proc, log in self.run_action('start-rocky'):
                with self.subTest(state=state, shell=shell):
                    self.assertEqual(proc.returncode, 0, proc.stderr)
                    self.assertEqual([c for c in log if c.startswith(('vm ', 'guard '))], ['vm start rocky'])


class TheLock(unittest.TestCase):
    def test_the_sheets_shell_holds_the_lab_lock(self):
        """Finding W2: the shell of the sheet, as it stands there, keeps other drivers out
        until it ends, also from a command that it runs."""
        root = pathlib.Path(__file__).resolve().parents[2]
        script = root.joinpath('docs/lab/Fence-store.md').read_text().split("  ```sh\n  bash -c '\n", 1)[1].split('\n  ```\n', 1)[0]
        with tempfile.TemporaryDirectory() as home:
            env = dict(os.environ, HOME=home)
            lock = pathlib.Path(home, '.hfs-fence.lock')

            def window(inside):
                return subprocess.run(['bash', '-c', "bash -c '\n" + script], input=inside, env=env, cwd=root, capture_output=True, text=True, timeout=30)
            free = 'flock -n "$HOME/.hfs-fence.lock" true && echo free || echo held\n'
            first = window(free)
            self.assertEqual((first.returncode, first.stdout.splitlines()[-1]), (0, 'held'), first.stderr)
            self.assertIn('lab lock held', first.stdout)
            self.assertEqual(subprocess.run(['flock', '-n', lock, 'true'], timeout=30).returncode, 0)
            before = lock.read_text()
            other = subprocess.run(['flock', '-n', lock, 'bash', '-c', "bash -c '\n" + script], input='echo inside\n', env=env, cwd=root, capture_output=True, text=True, timeout=30)
            self.assertEqual(other.returncode, 1)
            self.assertIn('another driver holds', other.stderr)
            self.assertNotIn('inside', other.stdout)
            self.assertEqual(lock.read_text(), before)


del HostRig  # its base class is not a test of this file

if __name__ == '__main__':
    unittest.main()
