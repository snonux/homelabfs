"""Offline tests of native-suite-window.sh, -host.sh and -guest.sh (task 205).

f3, Rocky, the VMs and what runs in the guests are the fakes of
native_suite_fakes.py; hfs-native in a guest is a stub, so nothing here says
anything about the daemons. The rehearsal in that file does. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_native_suite.py' -v
"""
import re
import unittest

import native_suite_fakes as fakes

PARTS = ['routes', 'etcd', 'sessions', 'delivery', 'catch-up', 'partition', 'kill', 'pause']


class Window(fakes.Lab):
    def setUp(self):
        super().setUp()
        # The stub for this workstation asks this for the names of the parts.
        fakes.write(self.t / 'real/hfs-native', '#!/bin/sh\ncase $1 in\nparts) printf "%%s\\n" %s ;;\n'
                    'make) for n in 0 1 2; do mkdir -p "$5/node$n"; echo $n > "$5/node$n/self"; done; echo {} > "$5/topology.json" ;;\n'
                    '*) exit 9 ;;\nesac\n' % ' '.join(PARTS))

    def parts_begun(self, out):
        return re.findall(r'^== part (\S+)', out, re.M)

    def everything_is_back(self):
        self.assertTrue(self.pid('rocky'), 'Rocky is down')
        self.assertEqual([self.pid('hfs-test%d' % n) for n in range(3)], ['', '', ''])

    def test_a_window_runs_every_part_and_brings_rocky_back(self):
        self.to_window()
        out = self.ok(self.drive('window', '--apply'))
        self.assertEqual(self.parts_begun(out), PARTS)
        self.assertIn('This is no PASS of a row', out.splitlines()[-1])
        self.everything_is_back()
        # The cut is taken back, and so is the second address.
        for n in range(3):
            self.assertEqual(self.read('g%d/routes' % n), '')
            self.assertEqual(self.read('g%d/addresses' % n).split(), ['172.31.253.1%d' % (n + 1)])
        for part in PARTS:
            for n in range(3):
                self.assertTrue((self.t / 'e/parts' / part / ('node%d' % n) / 'events.jsonl').exists() or part == 'etcd', (part, n))
        self.assertRegex(self.drive('owed').stdout, r'^none of the \d+ runs')

    def test_a_dry_run_changes_nothing(self):
        self.to_window()
        out = self.ok(self.drive('window'), 3)
        self.assertEqual(self.parts_begun(out), PARTS)
        self.assertTrue(self.pid('rocky'))
        self.assertEqual(self.read('guest-calls'), '')

    def test_a_part_that_failed_does_not_end_the_window(self):
        self.to_window()
        fakes.write(self.t / 'verdict-delivery', 'FAILED')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertEqual(self.parts_begun(out), PARTS)
        self.assertIn('not held: delivery', out)
        self.everything_is_back()

    def test_without_etcd_no_daemon_is_started(self):
        self.to_window()
        fakes.write(self.t / 'verdict-etcd', 'FAILED')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertEqual(self.parts_begun(out), ['routes', 'etcd'])
        self.everything_is_back()

    def test_no_partition_where_a_route_does_not_cut(self):
        self.to_window()
        fakes.write(self.t / 'verdict-routes', 'FAILED')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('part partition is NOT RUN', out)
        self.assertFalse((self.t / 'e/parts/partition').exists())
        self.everything_is_back()

    def test_a_step_that_is_refused_is_a_fault_and_silence_is_none(self):
        self.to_window()
        fakes.write(self.t / 'fail-wait', '')
        self.ok(self.drive('window', '--parts', 'etcd,delivery', '--apply'), 1)
        self.assertIn('"outcome": "failed"', self.read('e/parts/delivery/part.json'))
        self.everything_is_back()

    def test_a_guest_that_falls_silent_ends_the_window(self):
        self.to_window()
        fakes.write(self.t / 'silence-install', '')
        fakes.write(self.t / 'verdict-delivery', 'INCONCLUSIVE')
        out = self.ok(self.drive('window', '--parts', 'etcd,delivery,kill', '--apply'), 1)
        self.assertIn('"outcome": "no-answer"', self.read('e/parts/delivery/part.json'))
        self.assertEqual(self.parts_begun(out), ['etcd', 'delivery'])

    def test_parts_keep_their_order_and_what_they_need(self):
        self.to_window()
        out = self.ok(self.drive('window', '--parts', 'kill,etcd'), 3)
        self.assertEqual(self.parts_begun(out), ['etcd', 'kill'])
        for wrong in ('kill', 'etcd,partition', 'F01'):
            self.ok(self.drive('window', '--parts', wrong), 2)

    def test_plan_wants_freebsd_binaries_and_a_new_run(self):
        fakes.write(self.t / 'not-freebsd', '')
        self.assertIn('must be FreeBSD binaries', self.ok(self.plan(), 2))
        (self.t / 'not-freebsd').unlink()
        self.ok(self.plan())
        self.assertIn('never reused', self.ok(self.plan(), 2))

    def test_facts_refuse_a_host_without_room(self):
        self.ok(self.plan())
        fakes.write(self.t / 'f3-free', '1000')
        self.assertIn('BAD 1000 bytes free', self.read('e/facts/native-suite.txt') or self.drive('facts').stdout + self.read('e/facts/native-suite.txt'))


class Guest(fakes.Lab):
    RUN = fakes.RUN

    def setUp(self):
        super().setUp()
        for n in range(3):
            self.vm('start', 'hfs-test%d' % n)

    def test_setup_is_never_repeated(self):
        self.assertNotIn('BAD', self.ok(self.guest(0, 'facts', self.RUN)))
        self.ok(self.guest(0, 'setup', self.RUN))
        self.ok(self.guest(0, 'setup', self.RUN), 2)
        self.assertIn('BAD', self.ok(self.guest(0, 'facts', self.RUN), 1))

    def test_cut_heal_and_undo(self):
        self.ok(self.guest(0, 'setup', self.RUN))
        for _ in range(2):
            self.ok(self.guest(0, 'cut', self.RUN, '2'))
        self.assertEqual(self.read('g0/routes').split(), ['172.31.253.23'])
        for _ in range(2):
            self.ok(self.guest(0, 'heal', self.RUN, '2'))
        self.assertEqual(self.read('g0/routes'), '')
        self.ok(self.guest(0, 'cut', self.RUN, '1'))
        for _ in range(2):
            self.assertIn('nothing of the run is left', self.ok(self.guest(0, 'undo', self.RUN)))
        self.assertEqual(self.read('g0/routes'), '')
        self.assertEqual(self.read('g0/addresses').split(), ['172.31.253.11'])

    def test_refusals(self):
        for args in (('cut', self.RUN, '0'), ('cut', self.RUN, '3'), ('cut', self.RUN), ('facts', 'nfs7-20270102-r1'), ('destroy', self.RUN),
                     ('enable', self.RUN, 'x', 'y')):
            self.ok(self.guest(0, *args), 2)
        self.assertEqual(self.read('g0/routes'), '')


del fakes.Lab  # the base has no tests of its own; keep the loader off it

if __name__ == '__main__':
    unittest.main()
