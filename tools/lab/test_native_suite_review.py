"""The independent review of task 205: attacks on the driver, on the fake lab of
native_suite_fakes.py. Each test says what ought to happen; a red one is a finding."""
import unittest

import native_suite_fakes as fakes


class Review205(fakes.Lab):
    def setUp(self):
        super().setUp()
        fakes.write(self.t / 'real/hfs-native', '#!/bin/sh\ncase $1 in\nparts) printf "%s\\n" routes etcd sessions delivery catch-up partition kill pause ;;\n'
                    'make) for n in 0 1 2; do mkdir -p "$5/node$n"; echo $n > "$5/node$n/self"; done; echo {} > "$5/topology.json" ;;\n'
                    '*) exit 9 ;;\nesac\n')

    def test_review205_a_verdict_that_turned_bad_later_is_no_pass(self):
        """etcd held when it was judged, and a member died during a later part: only the last
        judgement sees it, since the services' record is fetched again after each part."""
        self.to_window()
        judge = self.t / 'native'
        fakes.write(judge, judge.read_text().replace('p=all;', 'p=all; [ "$2" = -part ] || { echo "PART etcd FAILED"; exit 1; };'))
        # The first plan has the old judge's sum: a new run.
        r = fakes.RUN[:-1] + '2'
        self.ok(self.plan(run=r, evidence='e2'))
        self.ok(self.drive('facts', run=r, evidence='e2'))
        out = self.drive('window', '--apply', run=r, evidence='e2')
        self.assertIn('PART etcd FAILED', out.stdout)
        self.assertNotIn('RESULT PASS window', out.stdout.splitlines()[-1])
        self.assertNotEqual(out.returncode, 0)

    def test_review205_undo_of_another_run_leaves_the_routes(self):
        """tools/cloud/native-suite.sh has no lock. A second one is stopped by its look for daemons,
        and then undoes "its" run in each VM: that takes the cut and the address of the first."""
        for n in range(3):
            self.start_guest_fake(n)
        first, second = 'native-suite-20270102-r1', 'native-suite-20270102-r2'
        for args in (('setup', first), ('cut', first, '1')):
            r = self.guest(0, *args)
            self.assertEqual(r.returncode, 0, r.stdout)
        self.assertEqual(self.read('g0/routes').split(), ['172.31.253.22'])
        self.guest(0, 'undo', second)
        self.assertEqual(self.read('g0/routes').split(), ['172.31.253.22'], 'the cut of the first run is gone')
        self.assertIn('172.31.253.21', self.read('g0/addresses').split(), 'the address of the first run is gone')

    def start_guest_fake(self, n):
        import subprocess
        p = subprocess.Popen(['/usr/bin/sleep', '120'], env=self.env)
        self.addCleanup(lambda: (p.kill(), p.wait()))
        fakes.write(self.t / ('pid-hfs-test%d' % n), str(p.pid))


if __name__ == '__main__':
    unittest.main()
