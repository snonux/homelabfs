"""Offline tests of native-suite-window.sh, -host.sh and -guest.sh (task 205).

f3, Rocky, the VMs and what runs in the guests are the fakes of
native_suite_fakes.py; hfs-native in a guest is a stub, so nothing here says
anything about the daemons. The rehearsal in that file does. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_native_suite.py' -v
"""
import os
import re
import signal
import subprocess
import time
import unittest

import native_suite_fakes as fakes

PARTS = ['routes', 'etcd', 'sessions', 'delivery', 'catch-up', 'partition', 'kill', 'pause']


class Driver(fakes.Lab):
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


class Window(Driver):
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


class Rows(Driver):
    """The parts row-*: a test on this machine, against the three guests."""

    def ready(self):
        self.to_window('--rows', str(self.t / 'rows'))

    def window(self, parts, rc=0, *more):
        return self.ok(self.drive('window', '--parts', parts, '--apply', *more), rc)

    def no_pool_is_left(self):
        for n in range(3):
            for f in ('rowpool', 'rownop', 'rowmd'):
                self.assertFalse((self.t / ('g%d' % n) / f).exists(), (n, f))
        self.assertEqual([c for _, c in self.leftovers() if 'daemon-with-client' in c or 'rows.test' in c], [])
        self.assertFalse((self.t / 'e/row-session').exists())

    def test_a_part_runs_its_test_and_leaves_nothing(self):
        self.ready()
        out = self.window('row-full-disk')
        self.assertEqual(self.parts_begun(out), ['row-full-disk'])
        self.assertIn('TestLabRowFullDiskThreeVMs runs', out)
        self.assertIn('This is no PASS of a row', out.splitlines()[-1])
        self.everything_is_back()
        self.no_pool_is_left()
        self.assertEqual(self.read('row-addresses').split(), ['172.31.253.1%d' % n for n in (1, 2, 3)])
        env = self.read('row-env')
        self.assertIn('HFS_ROWS_LOGS=/ns-20270102-r1/parts/row-full-disk', env)
        self.assertIn('HFS_M1_VMS=hfs-test0 hfs-test1 hfs-test2', env)
        self.assertIn('--- PASS: TestLabRowFullDiskThreeVMs', self.read('e/parts/row-full-disk/test.log'))
        self.assertIn('    from ~/somewhere', self.read('e/parts/row-full-disk/test.log'))
        self.assertIn('"outcome": "complete"', self.read('e/parts/row-full-disk/part.json'))
        # Nothing is done to the guest's own pool, and the broken disk is mended before the pool is asked for anything.
        calls = [c[2:] for c in self.read('row-calls').splitlines() if c[0] == '0']
        self.assertFalse([c for c in calls if 'hfsdata' in c and not c.startswith('zfs set quota=6G hfsdata0/ns-')])
        self.assertLess(calls.index('gnop configure -r 0 -w 0 -q 0 -x 0 md77.nop'), calls.index('zpool clear hfsrow'))

    def test_a_test_that_failed_ends_only_its_part(self):
        self.ready()
        fakes.write(self.t / 'row-says', 'FAIL')
        for part in ('row-slow-pair', 'row-slow-replica'):
            fakes.write(self.t / ('verdict-' + part), 'FAILED')
        out = self.window('row-slow-pair,row-slow-replica', 1)
        self.assertEqual(self.parts_begun(out), ['row-slow-replica', 'row-slow-pair'])
        self.assertIn('not held: row-slow-replica row-slow-pair', out)
        self.assertIn('ended with 1: rows_test.go:1: as it was told', re.sub(r'  +', ' ', self.read('e/parts/row-slow-pair/part.json')))
        self.everything_is_back()
        self.no_pool_is_left()

    def test_an_end_from_outside_ends_the_test_and_brings_rocky_back(self):
        self.ready()
        fakes.write(self.t / 'row-says', 'hang')
        p = subprocess.Popen([str(fakes.WINDOW), 'window', '--run', fakes.RUN, '--evidence', str(self.t / 'e'), '--parts', 'row-broken-disk', '--apply'],
                             env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        while not (self.t / 'row-hangs').exists():
            self.assertIsNone(p.poll())
            time.sleep(0.05)
        p.send_signal(signal.SIGTERM)
        out = p.communicate(timeout=120)[0]
        self.assertEqual(p.returncode, 1, out)
        self.everything_is_back()
        self.no_pool_is_left()

    def test_finish_ends_the_test_of_a_driver_that_died(self):
        self.ready()
        fakes.write(self.t / 'row-says', 'hang')
        p = subprocess.Popen([str(fakes.WINDOW), 'window', '--run', fakes.RUN, '--evidence', str(self.t / 'e'), '--parts', 'row-broken-disk', '--apply'],
                             env=self.env, text=True, stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT)
        while not (self.t / 'row-hangs').exists():
            self.assertIsNone(p.poll())
            time.sleep(0.05)
        os.kill(p.pid, signal.SIGKILL)
        p.wait()
        self.ok(self.drive('finish', '--apply'))
        self.everything_is_back()
        self.no_pool_is_left()

    def test_no_guest_with_a_pool_is_told_to_shut_down(self):
        self.ready()
        fakes.write(self.t / 'busy-1', '')
        self.env['HFS_FENCE_RETRY'] = '1'
        out = self.window('row-full-disk,row-slow-pair', 1)
        self.assertEqual(self.parts_begun(out), ['row-full-disk'])
        self.assertIn('STOP: no further part: the pool of row-full-disk is not proven gone in guest 1', out)
        self.assertIn('"outcome": "complete"', self.read('e/parts/row-full-disk/part.json'))  # the test's own end
        self.assertIn('STOP: guest 1 may still have the pool hfsrow', out)
        self.assertIn('BAD hfsrow is not exported', out)
        self.assertNotIn('stop-lab', out)
        self.assertEqual([bool(self.pid('hfs-test%d' % n)) for n in range(3)] + [self.pid('rocky')], [True] * 3 + [''])
        (self.t / 'busy-1').unlink()
        self.ok(self.drive('finish', '--apply'))
        self.everything_is_back()
        self.no_pool_is_left()

    def test_what_is_not_the_runs_stays(self):
        self.ready()
        for f, text in (('rowpool', ''), ('rownop', ''), ('rowmd', '/somebody/else.img')):
            fakes.write(self.t / 'g1' / f, text)
        out = self.window('row-full-disk', 1)
        self.assertIn('failed: guest 1, rows-facts: BAD a pool hfsrow is there', out)
        self.assertEqual([c for c in self.read('row-calls').splitlines() if c[0] == '1'], [])
        self.assertTrue((self.t / 'g1/rowpool').exists())

    def test_f3_has_room_for_each_part(self):
        self.ready()
        fakes.write(self.t / 'f3-free', str(19 << 30))
        out = self.window('row-full-disk', 1)
        self.assertIn('failed: f3, room for one more part: BAD %d bytes free, want 20 GiB' % (19 << 30), out)
        self.assertEqual(self.read('row-calls'), '')
        self.everything_is_back()

    def test_rows_run_only_by_name_and_with_their_plan(self):
        self.to_window()
        self.assertIn('need a plan with --rows', self.ok(self.drive('window', '--parts', 'row-full-disk'), 2))
        self.ok(self.drive('window', '--parts', 'row-full-disk,kill'), 2)
        self.assertEqual(self.parts_begun(self.ok(self.drive('window'), 3)), PARTS)
        self.ok(self.plan('--rows', str(self.t), run='native-suite-20270102-r2', evidence='e2'), 2)
        fakes.write(self.t / 'rows/rows.test', '#!/bin/sh\necho TestLabRowFullDiskThreeVMs\n')
        self.assertIn('has not the tests', self.ok(self.plan('--rows', str(self.t / 'rows'), run='native-suite-20270102-r3', evidence='e3'), 2))

    def test_a_dry_run_of_a_row_changes_nothing(self):
        self.ready()
        out = self.ok(self.drive('window', '--parts', 'row-full-disk'), 3)
        self.assertIn('+ this machine: TestLabRowFullDiskThreeVMs', out)
        self.assertEqual((self.read('guest-calls'), self.read('row-calls')), ('', ''))

    def test_the_way_to_a_guest_stops_none(self):
        way = [str(fakes.HERE / 'native-suite-way.sh')]
        env = dict(self.env, HFS_ROWS_RUN='x')
        for args in (['cut', 'hfs-test0'], ['stop', 'hfs-test0'], ['start', 'hfs-test0'], ['ssh', 'rocky', 'true'], ['ssh', 'hfs-test3', 'true'],
                     ['address', 'n0'], ['tunnel', 'hfs-test0', '22'], ['tunnel', 'hfs-test0', '2379:x'], []):
            self.assertEqual(subprocess.run(way + args, env=env, capture_output=True).returncode, 2, args)
        self.assertEqual(subprocess.run(way + ['address', 'hfs-test0'], env=self.env, capture_output=True).returncode, 2)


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

    def test_a_pool_that_stays_is_said_and_the_next_part_is_refused(self):
        self.ok(self.guest(1, 'setup', fakes.RUN))
        mine = '65535 count ip from any to any not // orphaned dynamic states counter\n65535 allow ip from any to any\n'
        fakes.write(self.t / 'ipfw-1', mine)  # as a part leaves it
        self.assertNotIn('BAD', self.ok(self.guest(1, 'rows-facts', fakes.RUN)))
        fakes.write(self.t / 'ipfw-1', '00100 deny ip from any to any\n' + mine)
        self.assertIn('BAD ipfw has rules', self.ok(self.guest(1, 'rows-facts', fakes.RUN), 1))
        self.ok(self.guest(1, 'rows-on', fakes.RUN, 'row-full-disk'))
        self.ok(self.guest(1, 'rows-on', fakes.RUN, 'row-slow-pair'), 2)
        fakes.write(self.t / 'busy-1', '')
        self.assertIn('BAD hfsrow is not exported', self.ok(self.guest(1, 'undo', fakes.RUN), 1))
        (self.t / 'busy-1').unlink()
        for _ in range(2):
            self.ok(self.guest(1, 'rows-off', fakes.RUN))
        self.ok(self.guest(1, 'rows-on', fakes.RUN, 'row-full-disk'), 2)  # its disk stays for the review
        self.assertEqual(self.ok(self.guest(1, 'rows-gone', fakes.RUN)).count('BAD'), 0)
        self.ok(self.guest(1, 'rows-on', fakes.RUN, 'row-slow-pair'))
        self.assertIn('BAD', self.ok(self.guest(1, 'rows-gone', fakes.RUN), 1))
        # The files of both parts stay, and each has its room.
        self.assertIn('zfs set quota=10G', self.read('row-calls') + self.read('guest-calls'))

    def test_refusals(self):
        for args in (('cut', self.RUN, '0'), ('cut', self.RUN, '3'), ('cut', self.RUN), ('facts', 'nfs7-20270102-r1'), ('destroy', self.RUN),
                     ('enable', self.RUN, 'x', 'y')):
            self.ok(self.guest(0, *args), 2)
        self.assertEqual(self.read('g0/routes'), '')


del fakes.Lab  # the base has no tests of its own; keep the loader off it

if __name__ == '__main__':
    unittest.main()
