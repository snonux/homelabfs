#!/usr/bin/env python3
"""Attacks of the independent review of rc5-window-prep (REVIEW-rc5-window.md).

A test that holds what the review asks for, and that 2e603792 does not do, fails there.
"""
import re
import unittest

import test_power_cut as pc
from test_power_cut import REPO, RUN, write


def setUpModule():
    pc.setUpModule()


def tearDownModule():
    pc.tearDownModule()


ARGS = ('--trimmed', '--bound', '--short', '--last', '1')


class BoundReview(pc.Lab):
    def window(self, history):
        """A window whose test binary answers `bound history` with these lines and exit 0."""
        write(self.t / 'storagecrash', "#!/bin/sh\ncase $2 in *Repeated*) echo '    x_test.go:1: k=5: frames redone' ;; *) printf '%s' ;; esac\n" % history)
        self.plan_all()
        self.ok(self.drive('facts', *ARGS))
        return self.drive('window', *ARGS, '--apply').stdout

    def test_review_a_bound_that_was_not_measured_is_no_pass(self):
        """W5: Go says "no tests to run" and exits 0 if the binary does not have the test."""
        out = self.window('testing: warning: no tests to run\\nPASS\\n')
        self.assertNotRegex(out, r'(?m)^RESULT PASS window --short: without j0, bench and full$')


class RulesReview(unittest.TestCase):
    def test_review_the_names_of_the_bounds_exist(self):
        """The guest asks for two tests by name; they are in the package, with the lines that the driver looks for."""
        source = (REPO / 'internal/storage/storagecrash/s6b_bound_test.go').read_text()
        names = re.findall(r't=(Test\w+)', pc.GUEST.read_text())
        self.assertEqual(len(names), 2)
        for name in names:
            self.assertIn('func %s(t *testing.T)' % name, source)
        self.assertIn('t.Logf("N=%6d: ', source)
        self.assertIn('t.Logf("k=%d: ', source)


class AddressReview(pc.Lab):
    def test_review_an_address_on_two_interfaces_is_refused(self):
        """lo0 has it, and so has a network: the daemon would serve there."""
        self.vm('start', 'hfs-test0')
        self.ok(self.guest('setup', RUN))
        root = self.t / 'groot' / ('pc-' + RUN)
        write(root / 'r01.json', '{"run": "%s", "number": 1, "jobs": []}' % RUN)
        write(root / 'bin/homelabfs', 'x')
        for lines in ('lo0 10.254.254.1\nvtnet1 10.254.254.1\n', 'vtnet1 10.254.254.2\nlo0 10.254.254.2\n'):
            write(self.t / 'addresses', lines)
            self.assertIn('is in use on', self.ok(self.guest('round', RUN, '01'), 2))
        # A longer address that begins with it is another one.
        write(self.t / 'addresses', 'vtnet1 10.254.254.10\n')
        self.guest('round', RUN, '01')
        self.assertIn('lo0 10.254.254.1\n', self.read('addresses'))


if __name__ == '__main__':
    unittest.main()
