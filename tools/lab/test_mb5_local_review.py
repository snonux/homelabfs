"""Attacks of the review of mb5-local on vms.sh (REVIEW-mb5-local.md).

Offline: the HOST script over the stubs of test_vms_sh.py; no SSH, VM or host.
"""
import unittest

from test_vms_sh import HostRig

GUESTS = ['hfs-test0', 'hfs-test1', 'hfs-test2']


class TheWindow(HostRig):
    def test_start_rocky_after_the_way_back_says_why_not(self):
        """Finding W1: "The whole way back" ends with three running guests. Then
        start-rocky does not start Rocky. It gave no reason until 2026-12-25; now it names them."""
        self.inventory(running=GUESTS)
        for shell, proc, log in self.run_action('start-rocky'):
            with self.subTest(shell=shell):
                self.assertEqual(proc.returncode, 1)
                self.assertIn('not stopped: ' + ' '.join(GUESTS), proc.stderr)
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


del HostRig  # its base class is not a test of this file

if __name__ == '__main__':
    unittest.main()
