"""Review of qc5, round 1: what guest-vm-window.sh does in cases that its own tests
do not have. Same fakes as test_guest_vm.py. A test named test_gap_* shows a
finding of REVIEW-qc5.md: it passes as long as the gap is there. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_review_qc5.py' -v
"""
import os
import signal
import subprocess
import time
import unittest

import test_fence_window as fence
import test_guest_vm as gv

write = fence.write

# vm, with a witness: a start of Rocky beside a guest, or of a guest beside Rocky.
WITNESS = r'''#!/bin/sh
up() { p=$(cat "$T/pid-$1" 2>/dev/null) && [ -n "$p" ] && [ -d "/proc/$p" ] && ! grep -q '^State:.Z' "/proc/$p/status"; }
if [ "$1" = start ]; then
	case $2 in
	rocky) for o in hfs-test0 hfs-test1; do if up $o; then echo "rocky beside $o" >> "$T/together"; fi; done ;;
	*) if up rocky; then echo "$2 beside rocky" >> "$T/together"; fi ;;
	esac
fi
exec "$T/f3real/vm" "$@"
'''


class Review(gv.Lab):
    def setUp(self):
        super().setUp()
        (self.t / 'f3/vm').unlink()
        (self.t / 'f3real/vm').symlink_to('../f3/.f3')
        write(self.t / 'f3/vm', WITNESS)

    def bg(self, action='window'):
        p = subprocess.Popen([str(gv.WINDOW), action, '--run', gv.RUN, '--evidence', str(self.t / 'e'), '--apply'], env=self.env,
                             text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, start_new_session=True)

        def stop():
            try:
                os.killpg(p.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            p.wait()
            p.stdout.close()
        self.addCleanup(stop)
        return p

    def until(self, what, p, seconds=120):
        end = time.time() + seconds
        while not what():
            self.assertIsNone(p.poll(), 'the driver ended too early')
            self.assertLess(time.time(), end)
            time.sleep(0.05)

    def finish(self):
        """finish, again while the last call of the killed driver holds the lock."""
        for _ in range(60):
            r = self.drive('finish', '--apply')
            if 'another driver holds' not in r.stdout:
                return r
            time.sleep(1)
        self.fail('the lock stays')

    def killed_at(self, what):
        """The workstation dies there: the driver and all of its processes at once."""
        self.to_window()
        p = self.bg()
        self.until(what, p)
        os.killpg(p.pid, signal.SIGKILL)
        p.wait()

    def back(self):
        self.assertIn('PASS Rocky is healthy', self.ok(self.finish()))
        self.assertEqual((self.pid('hfs-test0'), self.pid('hfs-test1'), self.canary(), self.read('together')), ('', '', [], ''))
        self.assertTrue(self.pid('rocky'))


class Aborts(Review):
    def test_killed_with_the_doubled_address(self):
        self.killed_at((self.t / 'e/duplicate/round1-vm1.txt').exists)
        self.assertTrue(self.pid('hfs-test1'))
        self.assertIn('OWES FINISH ' + gv.RUN, self.ok(self.drive('owed'), 1))
        self.assertIn('window ran already', self.ok(self.drive('window', '--apply'), 2))
        self.back()

    def test_killed_while_the_guest_reboots(self):
        self.killed_at(lambda: 'ended=false' in self.read('e/end-reboot/watch.txt'))
        self.back()

    def test_killed_between_the_end_and_the_kill(self):
        self.killed_at(lambda: 'releasing' in self.read('e/guest-end/ending.txt'))
        self.assertEqual(self.pid('rocky'), '')
        self.back()

    def test_interrupted_while_the_second_guest_starts(self):
        self.to_window()
        p = self.bg()
        self.until(lambda: 'intent guest2-started' in self.read('e/journal'), p)
        p.send_signal(signal.SIGINT)
        p.send_signal(signal.SIGTERM)
        out = p.communicate(timeout=200)[0]
        self.assertIn('PASS Rocky is healthy', out)
        self.assertEqual((self.pid('hfs-test0'), self.pid('hfs-test1'), self.read('together')), ('', '', ''))

    def test_a_whole_window_never_has_both(self):
        self.to_window()
        self.ok(self.drive('facts'))  # sheet 3.1: repeated after the install
        self.ok(self.drive('window', '--apply'))
        self.assertEqual(self.read('together'), '')


class Crash(Review):
    """f3 crashed with both guests; vm-bhyve then says Locked (HOST) for them."""
    def crashed(self, *guests):
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        for what in ('intent rocky-stopped', 'result rocky-stopped rc=0', 'intent guest-started', 'intent guest2-started'):
            self.journal(what)
        self.vm('stop', 'rocky')
        self.vm('start', 'rocky')  # f3's autostart
        for g in guests:
            write(self.t / ('locked-' + g), '1')

    def test_hfs_test0_locked_is_down(self):
        self.crashed('hfs-test0')
        self.assertIn('PASS Rocky is healthy', self.ok(self.finish()))

    def test_gap_hfs_test1_locked_keeps_the_debt(self):
        self.crashed('hfs-test0', 'hfs-test1')
        out = self.ok(self.finish(), 1)
        self.assertIn('hfs-test1 does not stop; it is not forced', out)
        self.assertTrue(self.pid('rocky'))


class Vacuous(Review):
    def test_gap_an_unseen_canary_passes_the_install_and_rocky_stops_for_nothing(self):
        """If ps shows the canary in another form than assumed, nothing stops the driver."""
        write(self.t / 'f3/ps', gv.PS.replace('echo "8750 ', 'echo "daemon '))
        self.ok(self.plan())
        self.ok(self.drive('facts'))
        out = self.ok(self.drive('install', '--apply'))
        self.assertRegex(out, r'OK serve runs, pid *\n')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('stop rocky', self.calls())
        self.assertIn('OK etcd does not run', out)
        self.assertIn('FAIL case guest-end', out)
        self.assertEqual(self.canary(), ['etcd', 'serve'])  # both run on, with "OK ... does not run"

    def test_gap_right_passes_without_the_test(self):
        """A test binary without TestRealClient exits with 0: `right` does not look for its PASS."""
        self.to_window()
        tool = self.t / ('root/var/tmp/hfs-%s/bin/hfs-vmproc' % gv.RUN)
        tool.chmod(0o755)
        write(tool, '#!/bin/sh\necho "testing: warning: no tests to run"\necho PASS\n')
        self.assertIn('OK VM 2 with the address of VM 2: right', self.ok(self.host('client', '2', '2', 'right')))
        self.ok(self.host('client', '0', '1', 'wrong'), 1)
        self.ok(self.host('table'), 1)


class Owing(Review):
    def test_the_fence_window_and_this_one_see_each_other(self):
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())

        def fw(action, *args):
            return subprocess.run([str(fence.WINDOW), action, '--run', fence.RUN, '--evidence', str(self.t / 'f'), *args], env=self.env,
                                  text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=300)
        self.ok(fw('plan', '--bin', str(self.t / 'hfs-fence')))
        for args in (('window',), ('window', '--apply')):
            self.assertIn('OWES FINISH ' + gv.RUN, self.ok(fw(*args), 2))
        self.ok(self.finish())
        self.assertIn('none of the 2 runs', self.ok(self.drive('owed')))
        # The other way round.
        with open(self.t / 'f/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        write(self.t / '.hfs-fence.lock', 'pid 1, %s window since x, log %s/driver.log\n' % (fence.RUN, self.t / 'f'))
        self.ok(self.plan(run='guest-vm-20270105-r2', evidence='g'))
        out = self.ok(self.drive('window', '--apply', run='guest-vm-20270105-r2', evidence='g'), 2)
        self.assertIn('tools/lab/fence-window.sh finish --run ' + fence.RUN, out)


def load_tests(loader, _tests, _pattern):
    """Only this file's tests, not those of the imported classes."""
    suite = unittest.TestSuite()
    for c in (Aborts, Crash, Vacuous, Owing):
        suite.addTests(c(n) for n in vars(c) if n.startswith('test'))
    return suite


if __name__ == '__main__':
    unittest.main()
