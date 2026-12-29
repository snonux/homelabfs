#!/usr/bin/env python3
"""Independent review of the start cases of power-cut-vm.sh (REVIEW-6m5-starts.md)."""
import unittest

import test_power_cut_vm as vm


def setUpModule():
    vm.setUpModule()


def tearDownModule():
    vm.tearDownModule()


class Review(vm.VM):
    def test_a_run_that_stopped_leaves_no_pass(self):
        """The verifier of start case 2 dies after its first cut. What verdict.txt then says was
        made before that, and is about the counter-test alone."""
        self.starts()
        vm.write(self.t / 'tool', vm.START_TOOL.replace("elif sys.argv[1] == 'verify':", "elif sys.argv[1] == 'verify' and c == 2:\n    sys.exit(1)\nelif sys.argv[1] == 'verify':"))
        self.assertIn('STOP: round s2-01: verify', self.drive('--last', '1', 'start-counter', 'start-2', want=1))
        verdict = (self.t / 'e/verdict.txt').read_text()
        self.assertNotIn('PASS all start cases', verdict)


# Only the tests of this file: those of the author have run.
for name in dir(vm.VM):
    if name.startswith('test_'):
        setattr(Review, name, None)


if __name__ == '__main__':
    unittest.main()
