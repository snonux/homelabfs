"""Attacks of the review of qc5-window-2 (REVIEW-qc5-window-2.md), with the fakes of
test_guest_vm.py. Every program file is written before a driver runs. The tests of class
Asked hold what the review asks for and fail at b69c02da on purpose. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_review3_qc5.py' -v
"""
import os
import re
import signal
import subprocess
import sys
import time
import unittest

import test_guest_vm as gv
import test_guest_vm_aborts as aborts

write = gv.write


class Away(aborts.Witnessed):
    """f3's ssh is gone while $T/away is there: nothing reaches f3, Rocky or a guest."""
    def setUp(self):
        super().setUp()
        ssh = (self.t / 'bin/ssh').read_text()
        write(self.t / 'bin/ssh', ssh.replace('#!/bin/sh\n', '#!/bin/sh\n[ ! -e "$T/away" ] || { echo "ssh: no route" >&2; exit 255; }\n', 1))

    def gone_at(self, what, rocky_down=True):
        """f3 away from there on until the driver gives up; then a person follows the sheet."""
        self.to_window()
        p = self.background()
        try:
            self.until(what, p)
        except AssertionError as e:
            self.fail('%s\n%s' % (e, self.read('e/driver.log')[-3000:]))
        write(self.t / 'away', '1')
        out = p.communicate(timeout=280)[0]
        self.assertEqual(p.returncode, 1, out)
        self.assertIn('RESULT STOP window', out)
        owed = self.ok(self.drive('owed'), 1)
        self.assertIn('OWES FINISH ' + gv.RUN, owed)
        self.assertIn('finish --run ' + gv.RUN, owed)
        self.assertEqual(self.pid('rocky') == '', rocky_down)
        (self.t / 'away').unlink()
        self.back()
        self.assertRegex(self.ok(self.drive('owed')), r'none of the \d+ runs')

    def case(self, name):
        return lambda: '== case ' + name in self.read('e/driver.log')

    def test_before_rockys_stop(self):
        self.gone_at((self.t / 'e/before-end/kill.txt').exists, rocky_down=False)

    def test_in_guest_end(self):
        self.gone_at(self.case('guest-end'))

    def test_while_hfs_test1_starts(self):
        self.gone_at(lambda: 'intent guest2-started' in self.read('e/journal'))

    def test_with_the_doubled_address(self):
        self.gone_at((self.t / 'e/duplicate/round1-vm0.txt').exists)

    def test_while_hfs_test0_reboots(self):
        self.gone_at(lambda: 'ended=false' in self.read('e/end-reboot/watch.txt'))

    def test_when_rocky_should_start(self):
        self.gone_at(lambda: 'PASS case end-stop' in self.read('e/driver.log'))


class Second(aborts.Witnessed):
    def test_a_second_driver_does_nothing(self):
        """The same run and another one, while the first has both guests up."""
        self.to_window()
        self.ok(self.plan(run='guest-vm-20270105-r2', evidence='e2'))
        p = self.background()
        self.until((self.t / 'e/two-guests/vm1-address1.txt').exists, p)
        for args in (('window', '--apply'), ('finish', '--apply'), ('install', '--apply'), ('uninstall', '--reviewed', '--apply'),
                     ('finish', '--close-by-hand', 'I am sure', '--apply')):
            self.assertIn('another driver holds', self.ok(self.drive(*args), 2), args)
        self.assertIn('another driver holds', self.ok(self.drive('window', '--apply', run='guest-vm-20270105-r2', evidence='e2'), 2))
        self.assertIn('A DRIVER LIVES', self.drive('owed').stdout)
        out = p.communicate(timeout=280)[0]
        self.assertIn('RESULT PASS window', out)
        self.assertEqual((self.calls().count('start rocky'), self.calls().count('start hfs-test1'), self.read('together')), (1, 1, ''))

    def test_the_way_back_without_the_workstation(self):
        """Sheet 6.1: both guests down and Rocky up by hand; the old workstation then ends the debt."""
        self.killed_at((self.t / 'e/duplicate/round1-vm1.txt').exists)
        for v in ('hfs-test1', 'hfs-test0'):
            os.kill(int(self.pid(v)), signal.SIGTERM)
        self.until(lambda: self.pid('hfs-test0') == self.pid('hfs-test1') == '', type('P', (), {'poll': lambda s: None})())
        subprocess.run([str(gv.HERE / 'vms.sh'), '--approved-action', 'start-rocky'], env=self.env, check=True, stdout=subprocess.DEVNULL)
        rocky = self.pid('rocky')
        self.back()
        self.assertEqual((self.pid('rocky'), self.calls().count('start rocky')), (rocky, 1))


class Guest(aborts.Witnessed):
    def test_hfs_test1_that_never_answers(self):
        """It boots into nothing that has ssh, but takes vm stop: Rocky comes back."""
        ssh = (self.t / 'bin/ssh').read_text()
        write(self.t / 'bin/ssh', ssh.replace("p=$(cat \"$T/pid-$v\" 2>/dev/null) &&", "[ $v != hfs-test1 ] || exit 255\n\tp=$(cat \"$T/pid-$v\" 2>/dev/null) &&", 1))
        self.assertIn('[ $v != hfs-test1 ] || exit 255', (self.t / 'bin/ssh').read_text())
        self.to_window()
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('hfs-test1 gives no ssh', out)
        self.assertIn('PASS Rocky is healthy', out)
        self.assertIn('stop hfs-test1', self.calls())

    def test_swap_after_the_guests_keeps_rocky_down(self):
        """What memory that does not come back in time leaves behind: a loud STOP with Rocky down."""
        self.to_window()
        p = self.background()
        self.until(lambda: '== case end-stop' in self.read('e/driver.log'), p)
        (self.t / 'swap').write_text('8')
        out = p.communicate(timeout=280)[0]
        self.assertIn('admission: swap in use', out)
        self.assertIn('Rocky is down and was not started', out)
        self.assertEqual(self.pid('rocky'), '')
        (self.t / 'swap').unlink()
        self.back()


class Arp(gv.Lab):
    def test_only_one_entry_is_touched(self):
        self.to_window()
        self.ok(self.drive('window', '--apply'))
        arp = [c for c in self.calls() if c.startswith('arp')]
        self.assertEqual(set(arp), {'arp -d 172.31.253.11'})

    def test_no_script_changes_the_network_of_f3(self):
        code = '\n'.join(l for l in gv.HOST.read_text().splitlines() if not l.lstrip().startswith('#'))
        self.assertEqual(re.findall(r'\barp -\S+ .*', code), ['arp -d "$(address_of 0)" ;;'])
        words = [l for l in code.splitlines() if 'for c in arp awk' not in l]  # the list of commands facts looks for
        self.assertNotRegex('\n'.join(words), r'\bifconfig (?!vm-public \|)|\broute\b|sysctl [^-]|service |pfctl -(?!t trusted_lan -T test|sr)')


class Gaps(gv.Lab):
    def test_gap_plan_takes_any_binaries(self):
        """The fill's three SHA-256 are compared only by eye: three scripts pass plan and install."""
        sheet = (gv.REPO / 'docs/lab/Guest-vm-window.md').read_text()
        self.assertEqual(len(re.findall(r'`[0-9a-f]{64}`', sheet)), 3)
        self.to_window()


class Asked(aborts.Witnessed):
    """Red at b69c02da."""
    def test_memory_that_only_zfs_could_give_back(self):
        """20261223-power-cut-r4/guests.txt with hfs-test0 up: 238823 free pages (0.98e9 bytes), ARC 9950490536.
        hfs-test1 may take 2 GiB: the other half is there only if ZFS lets go in time."""
        write(self.t / 'mem-down', '%d 0' % (238823 + 524288))
        write(self.t / 'arc', '9950490536')
        self.vm('stop', 'rocky')
        self.vm('start', 'hfs-test0')
        r = self.host('start-lab', 'apply')
        self.assertEqual((r.returncode, self.pid('hfs-test1')), (2, ''), r.stdout)

    def test_the_tools_hold_the_sheets_memory_limit(self):
        """AFTER-STOP 14.0e9: above 13 GiB, below the sheet's 14.25e9."""
        inactive = 0
        rss = 4 * (3687153 - 3183975) * 1024
        write(self.t / 'mem-up', '%d %d' % ((14_000_000_000 - rss - (739191024 - 527494912)) // 4096, inactive))
        self.ok(self.plan())
        r = self.drive('facts')
        n = int(re.search(r'(?m)^AFTER-STOP (\d+)', (self.t / 'e/facts/f3-facts.txt').read_text()).group(1))
        self.assertTrue(13958643712 < n < 14.25e9, n)
        self.assertEqual(r.returncode, 1, 'facts pass with AFTER-STOP %d' % n)

    def test_a_drop_after_facts_cancels_before_rocky_stops(self):
        """facts saw 14.9e9; the look directly before Rocky's stop sees 14.0e9, which nobody can read
        in time: the number is in the log, and the driver goes on by itself."""
        self.to_window()
        rss = 4 * (3687153 - 3183975) * 1024
        write(self.t / 'mem-up', '%d 0' % ((14_000_000_000 - rss - (739191024 - 527494912)) // 4096))
        self.drive('window', '--apply')
        self.assertIn('AFTER-STOP 13999', self.read('e/before-stop/f3-before.txt'))
        self.assertNotIn('stop rocky', self.calls())

    def test_the_way_back_by_hand_forgets_the_arp_entry(self):
        """After a death in `duplicate` f3 may keep hfs-test1's MAC for 172.31.253.11 when the second
        address is gone: the sheet's ssh to hfs-test0 then gets no answer."""
        sheet = (gv.REPO / 'docs/lab/Guest-vm-window.md').read_text()
        self.assertIn('arp -d 172.31.253.11', sheet.split('### 6.1')[1].split('### 6.2')[0])

    def test_a_forget_that_fails_is_said(self):
        write(self.t / 'f3/arp', '#!/bin/sh\necho "arp: delete: cannot locate" >&2\nexit 1\n')
        self.to_window()
        out = self.ok(self.drive('window', '--apply'))
        self.assertRegex(out.split('== case duplicate')[1].split('PASS case duplicate')[0], '(?i)NOTE.*(arp|entry|forget)')


def load_tests(loader, _tests, _pattern):
    suite = unittest.TestSuite()
    for c in (Away, Second, Guest, Arp, Gaps, Asked):
        suite.addTests(c(n) for n in sorted(vars(c)) if n.startswith('test'))
    return suite


if __name__ == '__main__':
    sys.dont_write_bytecode = True
    unittest.main()
