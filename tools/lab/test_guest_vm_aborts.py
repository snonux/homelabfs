"""Offline tests of guest-vm-window.sh: how it ends when something else ends it
(task qc5, mostly from the review of round 1), and single parts of it that a whole
window is too slow for. The fakes are those of test_guest_vm.py. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_guest_vm_aborts.py' -v
"""
import os
import re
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


class Witnessed(gv.Lab):
    def setUp(self):
        super().setUp()
        (self.t / 'f3/vm').unlink()
        (self.t / 'f3real/vm').symlink_to('../f3/.f3')
        write(self.t / 'f3/vm', WITNESS)

    def background(self):
        p = subprocess.Popen([str(gv.WINDOW), 'window', '--run', gv.RUN, '--evidence', str(self.t / 'e'), '--apply'], env=self.env,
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
        p = self.background()
        self.until(what, p)
        os.killpg(p.pid, signal.SIGKILL)
        p.wait()

    def back(self):
        self.assertIn('PASS Rocky is healthy', self.ok(self.finish()))
        self.assertEqual((self.pid('hfs-test0'), self.pid('hfs-test1'), self.canary(), self.read('together')), ('', '', [], ''))
        self.assertTrue(self.pid('rocky'))


class Aborts(Witnessed):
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
        p = self.background()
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


class Crash(Witnessed):
    """f3 crashed with both guests; vm-bhyve then says Locked (HOST) for them."""
    def crashed(self, *guests, autostart=True):
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        for what in ('intent rocky-stopped', 'result rocky-stopped rc=0', 'intent guest-started', 'intent guest2-started'):
            self.journal(what)
        self.vm('stop', 'rocky')
        if autostart:
            self.vm('start', 'rocky')
        for g in guests:
            write(self.t / ('locked-' + g), '1')
        (self.t / 'calls').unlink(missing_ok=True)

    def test_hfs_test0_locked_is_down(self):
        self.crashed('hfs-test0')
        self.assertIn('PASS Rocky is healthy', self.ok(self.finish()))

    def test_both_locked_end_the_debt(self):
        self.crashed('hfs-test0', 'hfs-test1')
        self.assertIn('PASS Rocky is healthy', self.ok(self.finish()))
        self.assertRegex(self.ok(self.drive('owed')), r'none of the \d+ runs')  # any number: the real evidence in docs/lab/results counts too
        self.assertFalse([c for c in self.calls() if c.startswith('st')])

    def test_the_sheets_close_by_hand_ends_the_debt(self):
        sheet = (gv.REPO / 'docs/lab/Guest-vm-window.md').read_text()
        reasons = re.findall(r"--close-by-hand '([^']+)'", sheet)
        self.assertEqual(len(reasons), 2)
        self.crashed('hfs-test0', 'hfs-test1')
        self.assertIn('RESULT DRY RUN close-by-hand', self.ok(self.drive('finish', '--close-by-hand', reasons[0]), 3))
        self.assertIn('RESULT PASS close-by-hand', self.ok(self.drive('finish', '--close-by-hand', reasons[1], '--apply')))
        self.assertIn('CLOSED BY HAND ' + gv.RUN, self.ok(self.drive('owed')))

    def test_locked_with_a_process_or_a_context_is_not_down(self):
        self.crashed('hfs-test1')
        self.assertEqual(self.ok(self.host('state')).strip(), 'Locked')
        # The fakes remove a file that stands for a context at once.
        write(self.t / 'f3/ls', '#!/bin/sh\necho hfs-test1\n')
        self.assertNotIn('Locked', self.ok(self.host('state')))
        (self.t / 'f3/ls').unlink()
        self.assertIn('Locked', self.ok(self.host('state')))
        write(self.t / 'extra-ps', '4242 bhyve: hfs-test1 (bhyve)')
        self.assertNotIn('Locked', self.ok(self.host('state')))

    def test_without_autostart_rocky_stays_down_beside_a_lock(self):
        """vms.sh starts Rocky only beside three Stopped guests: the lock is Paul's to clear."""
        self.crashed('hfs-test1', autostart=False)
        self.assertIn('Rocky is down and was not started', self.ok(self.finish(), 1))
        self.assertNotIn('start rocky', self.calls())
        self.ok(self.drive('finish', '--close-by-hand', 'the lock is not cleared', '--apply'), 2)
        (self.t / 'locked-hfs-test1').unlink()
        self.back()


class Owing(Witnessed):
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
        self.assertRegex(self.ok(self.drive('owed')), r'none of the \d+ runs')
        # The other way round.
        with open(self.t / 'f/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        write(self.t / '.hfs-fence.lock', 'pid 1, %s window since x, log %s/driver.log\n' % (fence.RUN, self.t / 'f'))
        self.ok(self.plan(run='guest-vm-20270105-r2', evidence='g'))
        out = self.ok(self.drive('window', '--apply', run='guest-vm-20270105-r2', evidence='g'), 2)
        self.assertIn('tools/lab/fence-window.sh finish --run ' + fence.RUN, out)

    def test_a_run_whose_name_file_is_lost_is_known_by_its_folder(self):
        folder = self.t / 'results/20270105-guest-vm-r1'
        self.ok(self.plan(evidence='results/20270105-guest-vm-r1'))
        with open(folder / 'state', 'a') as f:
            f.write('%d window started\n' % time.time())
        (folder / 'run').unlink()
        self.assertIn('OWES FINISH ' + gv.RUN, self.ok(self.plan(run='guest-vm-20270105-r2', evidence='results/20270105-guest-vm-r2')) +
                      self.drive('window', run='guest-vm-20270105-r2', evidence='results/20270105-guest-vm-r2').stdout)


class Parts(gv.Lab):
    """Single functions of the driver, with the rest of it replaced."""
    def part(self, script, **env):
        (self.t / 'e/install').mkdir(parents=True, exist_ok=True)
        script = 'source %s\nE=$T/e APPLY=1 FRUN=%s\nmark() { echo "MARK $*"; }\n%s\necho "rc=$?"' % (gv.WINDOW, gv.RUN, script)
        r = subprocess.run(['bash', '-c', script], env={**self.env, **env}, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=60)
        return r.stdout

    def after(self, boot, stage):
        write(self.t / 'e/install/stage.txt', 'LAB {"boot": "one", "stage": 1}\n')
        return self.part('''canary_start() { :; }
probe() { :; }
on_rocky() { echo 'LAB {"boot": "%s", "stage": %d}'; }
gv() { echo 'LAB {"state": "staged", "boot": "%s", "stage": %d, "claim": {"stage": %d, "unproven": 1}}'; }
canary_after''' % (boot, stage, boot, stage, stage))

    def test_after_rocky_the_boot_and_the_stage_must_be_new(self):
        self.assertIn('rc=0', self.after('two', 2))
        for boot, stage in (('one', 2), ('two', 1)):
            out = self.after(boot, stage)
            self.assertIn('FAIL it is not a new boot with a later stage', out)
            self.assertIn('rc=1', out)

    def test_a_failure_after_rockys_return_fails_the_window(self):
        whole = 'base_fence_window() { :; }\ncanary_after() { return %d; }\ncanary_stop() { return %d; }\nfence_window'
        self.assertRegex(self.part(whole % (0, 0)), 'MARK after passed\nrc=0')
        for after, stop in ((1, 0), (0, 1)):
            self.assertRegex(self.part(whole % (after, stop)), 'MARK after failed\nrc=1')

    def test_a_reboot_needs_another_pid(self):
        reboot = '''stop_second() { :; }
zero_up() { :; }
watched() { :; }
guest_ssh() { :; }
GPID=7 GSTART=a
host() { echo "%s b"; }
case_end_reboot'''
        self.assertIn('rc=0', self.part(reboot % '8'))
        self.assertRegex(self.part(reboot % '7'), 'FAIL pid 7, then 7\nrc=1')

    def test_no_case_begins_late(self):
        case = 'case_two_guests() { echo RAN; }\nSTOPPED_AT=$(($(date +%%s) - %d))\nrun_case two-guests'
        self.assertIn('RAN', self.part(case % 2600))
        out = self.part(case % 2701)
        self.assertRegex(out, 'STOP: 2700 s since Rocky stopped; no new case\nrc=1')
        self.assertNotIn('RAN', out)

    def test_the_canary_must_be_seen_before_rocky_stops(self):
        waits = '''records() { :; }
probe() { :; }
gv() { case $1 in kill) [ -z "%s" ] ;; stop) echo "%s" ;; esac; }
canary_waits'''
        self.assertIn('rc=0', self.part(waits % ('', 'OK etcd ended')))
        self.assertIn('rc=1', self.part(waits % ('', 'NOTE etcd does not run as the canary')))
        self.assertIn('rc=1', self.part(waits % ('unseen', 'OK etcd ended')))


def load_tests(loader, _tests, _pattern):
    """Only this file's tests, not those of the imported classes."""
    suite = unittest.TestSuite()
    for c in (Aborts, Crash, Owing, Parts):
        suite.addTests(c(n) for n in vars(c) if n.startswith('test'))
    return suite


if __name__ == '__main__':
    unittest.main()
