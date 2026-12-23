"""Whether Rocky comes back (task 7b5, review round 2, R1 to R3 and N1 to N7).

What bars Rocky's restart must be seen before its stop; no signal but SIGKILL
may end `finish` without a word. Same fakes as test_fence_window.py.
"""
import os
from pathlib import Path
import signal
import unittest

import test_fence_endings as fe
import test_fence_window as fw

GIB = 1 << 30
# f3 with 12.5 GiB available while Rocky runs and 12.9 GiB without it: free and
# inactive pages of both states, and the RSS of Rocky's bhyve in KiB.
SHORT = {'mem-up': '2925109 300000', 'mem-down': '3306673 20000', 'rss': str(4 * (3306673 - 2925109)),
         'guest-pages': '1000'}
QUIET = (signal.SIGQUIT, signal.SIGTSTP, signal.SIGTTIN, signal.SIGTTOU, signal.SIGUSR1, signal.SIGUSR2, signal.SIGPIPE)


def children(pid):
    out = []
    for p in Path('/proc').glob('[0-9]*/stat'):
        try:
            if p.read_text().rsplit(')', 1)[1].split()[1] == str(pid):
                out.append(int(p.parent.name))
        except OSError:
            pass
    return out


def cmdline(pid):
    try:
        return Path('/proc/%d/cmdline' % pid).read_text().replace('\0', ' ')
    except OSError:
        return ''


class Restart(fe.Endings):
    def cancelled(self, **files):
        """The window must cancel before it asks Rocky to stop."""
        for name, value in files.items():
            fw.write(self.t / name.replace('_', '-'), value)
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertEqual(self.calls(), [], out)
        self.assertIn('CANCELLED: Rocky was not asked to stop', out)
        self.assertTrue(self.pid('rocky'))
        return out


class Processes(Restart):  # R1
    def one(self, line, want):
        self.to_window()
        self.assertIn(want, self.cancelled(extra_ps=line))

    def test_a_console_of_rocky(self): self.one('77 vm console rocky', 'they name rocky')
    def test_a_console_of_another_guest(self): self.one('77 vm console hfs-test1', 'processes name hfs-test1')
    def test_a_lifecycle_call_of_a_guest(self): self.one("77 tcsh -c doas -n /bin/sh -s -- 'start-lab'", 'lifecycle call')
    def test_a_lifecycle_call_of_rocky(self): self.one('77 /bin/sh -s -- start-rocky', 'lifecycle call')
    def test_a_direct_launch(self): self.one('77 4: hfs-zq3-r40 (4)', 'direct launch')

    def test_facts_sees_them_too(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        for line in ('77 vm console hfs-test2', '77 /bin/sh -s -- stop-rocky'):
            fw.write(self.t / 'extra-ps', line)
            self.assertIn('FAIL every fact on f3', self.ok(self.drive('facts'), 1))


class Memory(Restart):  # R2
    def test_too_little_after_the_stop_cancels(self):
        self.to_window()
        for name, value in SHORT.items():
            fw.write(self.t / name, value)
        out = self.cancelled()
        self.assertIn('FAIL Rocky could be started again', out)
        self.assertRegex(out, r'admission: available \d+ < 13 GiB')

    def test_too_little_fails_facts(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        for name, value in SHORT.items():
            fw.write(self.t / name, value)
        self.assertIn('FAIL Rocky could be started again', self.ok(self.drive('facts'), 1))

    def test_an_unread_value_cancels(self):
        self.to_window()
        state = self.read('e/state')
        for name, value in (('guest-pages', 'unread'), ('rss', 'unread'), ('rss', '0'), ('rss', '-'), ('sysctl-unread', 'vm.stats.vm.v_free_count'), ('sysctl-unread', 'hw.pagesize'),
                            ('sysctl-unread', 'kstat.zfs.misc.arcstats.c_min')):
            with self.subTest(name, value=value):
                self.assertIn('memory was not read', self.cancelled(**{name.replace('-', '_'): value}))
                (self.t / name).unlink()
                fw.write(self.t / 'e/state', state)

    def test_r8_passes_and_is_not_overestimated(self):
        """r8 on f3: 13.9 GiB available with Rocky up, 14.4 GiB after its stop."""
        out = self.ok(self.host('before-stop'))
        after = [int(l.split()[1]) for l in out.splitlines() if l.startswith('AFTER-STOP ')]
        self.assertEqual(len(after), 1, out)
        self.assertGreater(after[0], 13 * GIB)
        self.assertLessEqual(after[0], 15439611400)  # measured: W1b-after.txt


    def after(self):
        out = self.host('before-stop').stdout
        return int(next(l.split()[1] for l in out.splitlines() if l.startswith('AFTER-STOP ')))

    def test_the_larger_of_rss_and_guest_memory_counts_once(self):
        """f3, 2026-12-23: RSS 1193092 KiB, the guest's object 619835 pages."""
        fw.write(self.t / 'rss', '1193092')
        fw.write(self.t / 'guest-pages', '1000')
        small = self.after()
        fw.write(self.t / 'guest-pages', '619835')
        self.assertEqual(self.after() - small, 619835 * 4096 - 1193092 * 1024)


class Silent(Restart):  # R3
    def group(self, p, *signals):
        for s in signals:
            os.killpg(p.pid, s)

    def hung_finish(self):
        """`finish` while its start of Rocky hangs."""
        self.owed()
        self.fault('start-rocky', 'hang')
        self.env['HFS_FENCE_VMS_CALL'] = '15'
        p = self.bg('finish', '--apply')
        self.until(lambda: "'start-rocky'" in self.read('ssh'), p)
        return p

    def test_finish_alone(self):
        self.owed()
        self.fault('start-rocky', 'fail')
        p = self.bg('finish', '--apply')
        self.until(lambda: "'start-rocky'" in self.read('ssh'), p)
        self.group(p, signal.SIGQUIT, signal.SIGUSR1, signal.SIGUSR2)
        self.assertIn('RESULT PASS finish', p.communicate(timeout=60)[0])
        self.assertTrue(self.pid('rocky'))

    def test_finish_of_the_window(self):
        self.to_window()
        self.env['HFS_FENCE_LIMIT'] = '0'
        self.fault('start-rocky', 'fail')
        p = self.bg('window', '--apply')
        self.until(lambda: "'start-rocky'" in self.read('ssh'), p)
        self.group(p, signal.SIGQUIT)
        out = p.communicate(timeout=60)[0]
        self.assertIn(fe.HEALTHY, out)
        self.assertIn('RESULT STOP window', out)

    def test_in_a_case(self):
        """hfs-fence dies of it (Go does); the terminal must still say all."""
        self.to_window()
        p = self.suspended()
        self.group(p, signal.SIGQUIT)
        out = p.communicate(timeout=120)[0]
        self.assertIn('FAIL case lost-supervisor', out)
        self.assertIn(fe.HEALTHY, out)
        self.assertIn('RESULT STOP window', out)

    def test_every_shell_ignores_them(self):
        """The driver, the subshell of finish and the tail."""
        p = self.hung_finish()
        kids = {('tail' if cmdline(c).startswith('tail ') else 'finish'): c for c in children(p.pid)}
        self.assertEqual(sorted(kids), ['finish', 'tail'])
        for name, pid in dict(kids, driver=p.pid).items():
            ignored = next(int(l.split()[1], 16) for l in Path('/proc/%d/status' % pid).read_text().splitlines() if l.startswith('SigIgn'))
            for s in QUIET + (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
                self.assertTrue(ignored >> (s - 1) & 1, (name, s))

    def test_a_finish_that_dies_is_named(self):
        p = self.hung_finish()
        for c in children(p.pid):
            if 'fence-window.sh' in cmdline(c):
                os.kill(c, signal.SIGKILL)
        out = p.communicate(timeout=60)[0]
        self.assertIn('Rocky on f3 now: stopped', out)
        self.assertIn('RESULT STOP finish', out)


class Interrupted(Restart):  # N1, N2
    def one(self, s):
        self.to_window()
        self.assertIn('restrict', self.keys.read_text())
        p = self.bg('window', '--apply')
        self.until((self.t / 'e/before-stop').exists, p)
        os.killpg(p.pid, s)
        out = p.communicate(timeout=60)[0]
        self.assertNotIn('restrict', self.keys.read_text(), out)
        self.assertIn(fe.HEALTHY, out)
        self.assertEqual(self.calls(), [])

    def test_sigterm_during_the_checks_still_removes_the_key(self): self.one(signal.SIGTERM)
    def test_ctrl_c_during_the_checks_still_removes_the_key(self): self.one(signal.SIGINT)

    def test_a_failed_case_leaves_no_runner(self):
        """Its pwait is gone, so hfs-fence would observe to the end of its budget."""
        self.to_window()
        fw.write(self.t / 'budget', '90')
        self.fault('resume', 'fail')
        self.assertIn('FAIL case lost-supervisor', self.ok(self.drive('window', '--apply'), 1))
        left = [c for c in (cmdline(int(p.name)) for p in Path('/proc').glob('[0-9]*')) if str(self.t / ('hfs-' + fw.RUN)) in c]
        self.assertEqual(left, [])
        self.assertNotIn('another driver', self.drive('finish', '--apply').stdout)


class Locked(Restart):  # N3: f3 crashed; vm list says "Locked (HOST)"
    def test_a_guest(self):
        self.owed()
        self.journal('intent guest-started')
        self.vm('start', 'rocky')  # f3's autostart
        fw.write(self.t / 'locked-hfs-test0', '1')
        self.assertIn(fe.HEALTHY, self.ok(self.drive('finish', '--apply')))
        self.assertIn('run.lock', self.ok(self.host('guests-down')))
        self.ok(self.drive('uninstall', '--reviewed', '--apply'))
        self.assertEqual(self.calls(), ['stop rocky', 'start rocky'])

    def test_a_locked_guest_cancels_before_the_stop(self):
        """vms.sh starts Rocky only beside guests that are Stopped."""
        self.to_window()
        self.cancelled(locked_hfs_test0='1')

    def test_rocky_is_down_not_running(self):
        self.owed()
        fw.write(self.t / 'locked-rocky', '1')
        out = self.ok(self.drive('finish', '--apply'), 1)
        self.assertIn('Rocky on f3 now: locked', out)
        self.assertNotIn('start rocky', self.calls())


class Small(Restart):  # N4, N7
    def test_no_suspend_without_its_record(self):
        self.to_window()
        p = self.bg('window', '--apply')
        self.until(lambda: self.calls().count('start hfs-test0') == 2, p)
        self.until(lambda: not (self.t / 'e/suspended').exists(), p)
        os.symlink('/dev/full', self.t / 'e/suspended')
        out = p.communicate(timeout=120)[0]
        self.assertIn('FAIL case lost-supervisor', out)
        self.assertNotIn('-- suspend ', self.read('ssh'))
        self.assertIn(fe.HEALTHY, out)

    def test_another_guest_that_starts_later_is_not_stopped(self):
        self.owed(guest=True)
        os.kill(int(self.pid('hfs-test0')), signal.SIGSTOP)  # ignores every request
        self.fast_sleep()
        p = self.bg('finish', '--apply')
        self.until(lambda: "'stop-lab'" in self.read('ssh'), p)
        fw.write(self.t / 'other-hfs-test1', '1')
        out = p.communicate(timeout=120)[0]
        self.assertIn('hfs-test1', out)
        self.assertEqual(self.read('ssh').count("'stop-lab'"), 1)
        self.assertNotIn('start rocky', self.calls())


if __name__ == '__main__':
    unittest.main()
