"""The short look at the cures of the window 2 review (REVIEW-qc5-window-2.md, second part),
with the fakes of test_guest_vm.py. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_review4_qc5.py' -v
"""
import os
import re
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import test_guest_vm as gv
import test_guest_vm_aborts as aborts

write = gv.write
PAGE, GUEST = 4096, 524288                    # hfs-test0's pages in the fake
HELD = 4 * (3687153 - 3183975) * 1024         # Rocky's memory in the fake
ABOVE = 739191024 - 527494912                 # its ARC above the floor
ROOM = 14250000000


class Limits(aborts.Witnessed):
    def after_stop(self, n):
        """The free pages that make AFTER-STOP the first page at or above n."""
        write(self.t / 'mem-up', '%d 0' % -((HELD + ABOVE - n) // PAGE))

    def test_c1_in_facts_at_the_edge(self):
        self.ok(self.plan())
        self.after_stop(ROOM - PAGE)
        self.assertIn('this window wants 14250000000', self.ok(self.drive('facts'), 1))
        self.after_stop(ROOM)
        self.ok(self.drive('facts'))

    def test_c1_directly_before_the_stop_and_the_cancel_ends_the_debt(self):
        self.to_window()
        rocky = self.pid('rocky')
        self.after_stop(ROOM - PAGE)
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('this window wants 14250000000', out)
        self.assertIn('CANCELLED: Rocky was not asked to stop', out)
        self.assertEqual((self.pid('rocky'), self.canary(), [c for c in self.calls() if c.startswith('st')]), (rocky, [], []))
        self.assertRegex(self.ok(self.drive('owed')), r'none of the \d+ runs')

    def test_c2_at_the_edge(self):
        self.vm('stop', 'rocky')
        self.vm('start', 'hfs-test0')
        write(self.t / 'arc', '9950490536')
        write(self.t / 'mem-down', '%d 0' % (2 * GUEST - 1))
        self.assertIn('want 2 GiB for hfs-test1 itself', self.ok(self.host('start-lab', 'apply'), 2))
        self.assertEqual(self.pid('hfs-test1'), '')
        write(self.t / 'mem-down', '%d 0' % (2 * GUEST))
        self.ok(self.host('start-lab', 'apply'))
        self.assertTrue(self.pid('hfs-test1'))


class Refused(aborts.Witnessed):
    """hfs-test1 is refused after Rocky's stop."""
    def refused(self, arc):
        self.to_window()
        write(self.t / 'mem-down', '%d 0' % (2 * GUEST - 1))
        p = self.background()
        self.until(lambda: "case guest-end" in self.read('e/driver.log'), p)
        (self.t / 'arc').write_text(str(arc))
        out = p.communicate(timeout=280)[0]
        self.assertEqual(p.returncode, 1, out)
        self.assertIn('want 2 GiB for hfs-test1 itself', out)
        self.assertNotIn('start hfs-test1', self.calls())
        self.assertEqual((self.pid('hfs-test0'), self.read('together')), ('', ''))
        return out

    def test_rocky_comes_back(self):
        out = self.refused(12_000_000_000)
        self.assertIn('PASS Rocky is healthy', out)
        self.assertRegex(self.ok(self.drive('owed')), r'none of the \d+ runs')

    def test_not_while_13_gib_are_missing(self):
        """As after power-cut r4 and r5: the memory that hfs-test1 lacked is missing for Rocky too."""
        out = self.refused(9_950_490_536)
        self.assertRegex(out, r'admission: available \d+ < 13 GiB')
        self.assertIn('Rocky is down and was not started', out)
        self.assertEqual(self.pid('rocky'), '')
        self.assertIn('OWES FINISH ' + gv.RUN, self.ok(self.drive('owed'), 1))
        (self.t / 'arc').write_text('12000000000')
        self.back()


class Sheet(unittest.TestCase):
    """The lines a person sends to f3 by hand, as the login shell and sh get them."""
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='sheet-'))
        self.addCleanup(shutil.rmtree, self.t)
        self.sheet = (gv.REPO / 'docs/lab/Guest-vm-window.md').read_text()

    def send(self, line, swapoff):
        login = shutil.which('tcsh') or '/bin/sh'
        write(self.t / 'ssh', '#!/bin/sh\nshift\nexec %s -c "$*"\n' % login)
        write(self.t / 'doas', '#!/bin/sh\nshift\nexec "$@"\n')
        for name, rc in (('swapoff', swapoff), ('swapon', 0), ('swapinfo', 0)):
            write(self.t / name, '#!/bin/sh\necho "%s $*" >> "%s/calls"\nexit %d\n' % (name, self.t, rc))
        subprocess.run(['bash', '-c', line], env={'PATH': '%s:/usr/bin:/bin' % self.t, 'HOME': str(self.t)}, check=True, timeout=30)
        return (self.t / 'calls').read_text().splitlines()

    def test_swap_is_switched_on_again_whatever_swapoff_does(self):
        line = re.search(r"(?m)^ssh f3 .*swapoff.*$", self.sheet.split('### 6.3')[1]).group(0)
        for rc in (0, 1):
            with self.subTest(swapoff=rc):
                self.assertEqual(self.send(line, rc)[-3:], ['swapoff -a', 'swapon -a', 'swapinfo -k'])

    def test_nothing_by_hand_forces_a_vm(self):
        part = self.sheet.split('### 6.1')[1].split('## 7')[0]
        self.assertNotRegex(part, r'poweroff|destroy|bhyvectl|kill ')

    def test_the_sums_of_the_fill_are_checked(self):
        line = re.search(r"(?m)^(awk .*) \| sha256sum -c$", self.sheet).group(1)
        out = subprocess.run(['bash', '-c', line], cwd=gv.REPO, text=True, stdout=subprocess.PIPE, check=True).stdout
        self.assertEqual(re.findall(r'(?m)^[0-9a-f]{64}  /tmp/qc5/(.*)$', out), ['hfs-lab.linux', 'hfs-lab.freebsd', 'hfs-vmproc.freebsd'])


def load_tests(loader, _tests, _pattern):
    suite = unittest.TestSuite()
    for c in (Limits, Refused, Sheet):
        suite.addTests(c(n) for n in sorted(vars(c)) if n.startswith('test'))
    return suite


if __name__ == '__main__':
    unittest.main()
