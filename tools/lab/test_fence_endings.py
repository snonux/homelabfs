"""How fence-window.sh ends (task 7b5, review round 1, B1 to B5 and N1 to N9).

After every failure, hang, signal or second start: which state is Rocky in,
and who tells the operator? Same fakes as test_fence_window.py. A fault is a
file $T/fault-CALL with "fail|lose|hang COUNT" (see the fake ssh there).
"""
import os
from pathlib import Path
import signal
import subprocess
import time
import unittest

import test_fence_window as fw

HEALTHY = 'PASS Rocky is healthy'


class Endings(fw.Lab):
    def bg(self, action, *args, stdout=subprocess.PIPE):
        """The driver in its own process group, as a terminal gives it."""
        p = subprocess.Popen([str(fw.WINDOW), action, '--run', fw.RUN, '--evidence', str(self.t / 'e'), *args], env=self.env,
                             text=True, stdout=stdout, stderr=subprocess.STDOUT, start_new_session=True)

        def stop():
            try:
                os.killpg(p.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            p.wait()
            if p.stdout:
                p.stdout.close()
        self.addCleanup(stop)
        return p

    def until(self, what, p, seconds=60):
        end = time.time() + seconds
        while not what():
            self.assertIsNone(p.poll(), 'the driver ended too early')
            self.assertLess(time.time(), end)
            time.sleep(0.05)

    def suspended(self):
        """A window, stopped by the test while its guest is suspended."""
        fw.write(self.t / 'budget', '20')
        p = self.bg('window', '--apply')
        self.until((self.t / 'e/lost-supervisor/exercise/journal.jsonl').exists, p, 120)
        return p

    def fault(self, call, mode, count=1):
        fw.write(self.t / ('fault-' + call), '%s %d\n' % (mode, count))

    def suspend(self):
        pid, start = self.ok(self.host('guest')).split()
        self.ok(self.host('suspend', pid, start, 'apply'))
        fw.write(self.t / 'e/suspended', '%s %s\n' % (pid, start))
        return pid

    def fast_sleep(self):
        fw.write(self.t / 'f3/sleep', '#!/bin/sh\nexec /usr/bin/sleep 0.01\n')

    def log(self):
        return self.read('e/driver.log')


class OneDriver(Endings):  # B1
    def test_a_second_driver_is_refused(self):
        self.to_window()
        fw.write(self.t / 'budget', '8')
        p = self.bg('window', '--apply')
        self.until((self.t / 'e/clean-stop').exists, p)
        os.kill(p.pid, signal.SIGHUP)
        before = self.calls()
        for action in (('finish', '--apply'), ('finish',), ('facts',), ('install', '--apply'), ('window', '--apply'), ('uninstall', '--apply')):
            out = self.ok(self.drive(*action), 2)
            self.assertIn('another driver', out)
            self.assertIn('pid %d' % p.pid, out)
        self.assertNotIn('start rocky', self.calls()[len(before):])
        self.assertIsNone(p.poll())
        os.kill(p.pid, signal.SIGTERM)
        self.assertIn(HEALTHY, p.communicate(timeout=120)[0])

    def test_a_dead_driver_leaves_no_lock(self):
        self.to_window()
        p = self.suspended()
        os.kill(p.pid, signal.SIGKILL)
        p.wait()
        self.assertEqual(self.pid('rocky'), '')
        end = time.time() + 60
        while True:  # its last remote call may still run; that is refused too
            r = self.drive('finish', '--apply')
            if r.returncode != 2:
                break
            self.assertIn('another driver', r.stdout)
            self.assertLess(time.time(), end)
            time.sleep(0.5)
        self.assertIn(HEALTHY, self.ok(r))
        self.assertEqual(self.calls()[-1], 'start rocky')

    def test_a_start_still_in_flight_blocks_the_other_start(self):
        """A call cut on this side may go on on f3."""
        self.owed()
        fw.write(self.t / 'extra-ps', '88 /bin/sh -s -- start-guest0')
        self.assertIn('lifecycle call', self.ok(self.drive('finish', '--apply'), 1))
        self.assertNotIn('start rocky', self.calls())
        for name, line in (('rocky-down', "88 tcsh -c doas -n /bin/sh -s -- 'start-rocky'"), ('guests-down', '88 /bin/sh -s -- stop-lab')):
            fw.write(self.t / 'extra-ps', line)
            self.assertIn('BAD lifecycle call', self.ok(self.host(name), 1))
        (self.t / 'extra-ps').unlink()
        self.assertIn(HEALTHY, self.ok(self.drive('finish', '--apply')))


class BeforeTheStop(Endings):  # B2
    def test_rocky_is_not_stopped_if_it_could_not_come_back(self):
        self.to_window()
        state = self.read('e/state')
        for name, value in (('swap', '4'), ('swap', 'unread'), ('other-iom1', '1'), ('other-hfs-test1', '1'), ('pinned', '0'), ('pinned', '255'),
                            ('fault-snapshot', 'fail 99')):
            with self.subTest(name, value=value):
                fw.write(self.t / name, value)
                out = self.ok(self.drive('window', '--apply'), 1)
                (self.t / name).unlink()
                self.assertEqual(self.calls(), [], out)
                self.assertIn('CANCELLED', out)
                self.assertTrue(self.pid('rocky'))
                fw.write(self.t / 'e/state', state)
                (self.t / '.hfs-fence.lock').unlink()  # it knows of the window

    def test_facts_need_swap_read_and_a_possible_start(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        for name, value, want in (('swap', 'unread', 'FAIL f3 swap 0'), ('other-iom1', '1', 'FAIL Rocky could be started again'),
                                  ('zrepl', 'Job: f3_to_f2_freebsd\n  Status: Error\n', 'FAIL replication done')):
            fw.write(self.t / name, value)
            self.assertIn(want, self.ok(self.drive('facts'), 1))
            (self.t / name).unlink()


class Bounded(Endings):  # B3
    def setUp(self):
        super().setUp()
        self.env.update(HFS_FENCE_CALL='15', HFS_FENCE_VMS_CALL='15')

    def test_a_hung_start_is_cut_and_repeated(self):
        self.owed()
        self.fault('start-rocky', 'hang')
        self.env['HFS_FENCE_RETRY'] = '40'
        p = self.bg('finish', '--apply')
        self.assertIn(HEALTHY, p.communicate(timeout=90)[0])

    def test_a_connection_that_stays_dead_is_a_loud_stop(self):
        self.owed()
        self.fault('start-rocky', 'hang', 99)
        self.env.update(HFS_FENCE_VMS_CALL='3')
        p = self.bg('finish', '--apply')
        self.until(lambda: "'start-rocky'" in self.read('ssh'), p)
        os.killpg(p.pid, signal.SIGINT)
        os.killpg(p.pid, signal.SIGTERM)
        out = p.communicate(timeout=90)[0]
        self.assertIn('STOP: Rocky is down', out)
        self.assertIn('RESULT STOP finish', out)

    def test_every_call_is_bounded(self):
        self.owed()
        self.ok(self.drive('finish', '--apply'))
        calls = [l for l in self.read('ssh').splitlines() if not l.endswith('observe') and '-q f3' not in l]
        for part in ('start-rocky', 'root@rocky.lan', '-- key-off', '-- facts'):
            self.assertTrue(any(part in l for l in calls), part)
        for l in calls:
            for option in ('ServerAliveInterval=', 'ServerAliveCountMax=', 'ConnectTimeout=', 'ControlPath=none'):
                self.assertIn(option, l)


class OneFailure(Endings):  # B4
    def one(self, call, mode='fail', guest=False, count=1):
        self.owed(guest)
        if guest:
            self.suspend()
        self.fault(call, mode, count)
        self.fast_sleep()
        self.env['HFS_FENCE_RETRY'] = '30'
        out = self.ok(self.drive('finish', '--apply'))
        self.assertIn(HEALTHY, out)
        self.assertEqual(self.calls().count('start rocky'), 1)
        self.assertEqual(self.pid('hfs-test0'), '')
        self.assertNotIn('restrict', self.keys.read_text())
        self.assertFalse((self.t / 'e/suspended').exists())

    def test_resume(self): self.one('resume', guest=True)
    def test_resume_fails_longer(self): self.one('resume', guest=True, count=5)
    def test_stop_guest(self): self.one('stop-lab', guest=True)
    def test_snapshot(self): self.one('snapshot')
    def test_snapshot_fails_longer(self): self.one('snapshot', count=4)
    def test_start_rocky(self): self.one('start-rocky')
    def test_start_rocky_reply_lost(self): self.one('start-rocky', 'lose')
    def test_key_off(self): self.one('key-off')

    def test_a_lost_stop_reply_waits_for_the_stop(self):
        """vms.sh loses its connection at once: Rocky still says running."""
        self.to_window()
        self.env['HFS_FENCE_SETTLE'] = '20'
        self.fault('stop-rocky', 'fail')
        with open(self.t / 'out', 'w') as out:
            p = self.bg('window', '--apply', stdout=out)
        self.until(lambda: 'CANCELLED' in self.read('out'), p)
        time.sleep(1)
        self.assertNotIn(HEALTHY, self.read('out'))
        self.vm('stop', 'rocky')
        p.wait(timeout=90)
        self.assertIn(HEALTHY, self.read('out'))
        self.assertEqual(self.calls(), ['stop rocky', 'start rocky'])


class Signals(Endings):  # B5, N6
    def test_a_dead_reader_and_ctrl_c_still_reach_finish(self):
        self.to_window()
        read, write = os.pipe()
        fw.write(self.t / 'budget', '20')
        p = self.bg('window', '--apply', stdout=write)
        os.close(write)
        self.until((self.t / 'e/lost-supervisor/exercise/journal.jsonl').exists, p, 120)
        os.close(read)  # tee died of the same Ctrl-C
        os.killpg(p.pid, signal.SIGINT)
        self.assertEqual(p.wait(timeout=120), 1)
        self.assertEqual((bool(self.pid('rocky')), self.pid('hfs-test0')), (True, ''))
        self.assertNotIn('restrict', self.keys.read_text())
        self.assertIn(HEALTHY, self.log())
        self.assertIn('RESULT STOP window', self.log())

    def test_finish_alone_is_not_interrupted(self):
        self.owed()
        self.fault('start-rocky', 'fail')
        p = self.bg('finish', '--apply')
        self.until(lambda: "'start-rocky'" in self.read('ssh'), p)
        for s in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            os.killpg(p.pid, s)
        self.assertIn('RESULT PASS finish', p.communicate(timeout=60)[0])

    def test_ctrl_z_and_a_lost_terminal_are_ignored(self):
        self.to_window()
        p = self.bg('window', '--apply')
        self.until((self.t / 'e/clean-stop').exists, p)
        ignored = next(int(l.split()[1], 16) for l in Path('/proc/%d/status' % p.pid).read_text().splitlines() if l.startswith('SigIgn'))
        for s in (signal.SIGTSTP, signal.SIGHUP, signal.SIGPIPE):
            self.assertTrue(ignored >> (s - 1) & 1, s)

    def test_an_unexpected_exit_still_reaches_finish(self):
        """`exit` inside a reused function must not end the window early."""
        self.to_window()
        src = fw.WINDOW.read_text()
        self.assertIn('case_clean_stop() {', src)
        tree = self.t / 'tree'
        for d in ('tools/lab', 'internal/fencebroker/sshexec', 'docs/lab'):
            (tree / d).parent.mkdir(parents=True, exist_ok=True)
            (tree / d).symlink_to(fw.REPO / d) if d != 'tools/lab' else (tree / d).mkdir()
        for f in fw.HERE.iterdir():
            if f.name != 'fence-window.sh':
                (tree / 'tools/lab' / f.name).symlink_to(f)
        fw.write(tree / 'tools/lab/fence-window.sh', src.replace('case_clean_stop() {', 'case_clean_stop() {\n\texit 7'))
        plan = self.t / 'e/plan.sha256sums'
        lines = plan.read_text().splitlines()
        digest = subprocess.run(['sha256sum', str(tree / 'tools/lab/fence-window.sh')], text=True, stdout=subprocess.PIPE, check=True).stdout.split()[0]
        lines[0] = '%s  tools/lab/fence-window.sh' % digest
        plan.write_text('\n'.join(lines) + '\n')
        r = subprocess.run(['bash', str(tree / 'tools/lab/fence-window.sh'), 'window', '--apply', '--run', fw.RUN, '--evidence', str(self.t / 'e')],
                           env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)
        self.assertIn(HEALTHY, self.ok(r, 1))
        self.assertEqual(self.pid('hfs-test0'), '')


class OwnPass(Endings):
    def test_every_stop_names_the_state_of_rocky(self):
        self.owed()
        fw.write(self.t / 'swap', '4')
        self.assertIn('Rocky on f3 now: stopped', self.ok(self.drive('finish', '--apply'), 1))
        (self.t / 'swap').unlink()
        self.vm('start', 'rocky')
        self.assertIn(HEALTHY, self.ok(self.drive('finish', '--apply')))

    def test_a_guest_suspended_again_is_continued_again(self):
        """A cut suspend call may still act after the first SIGCONT."""
        self.owed(guest=True)
        pid = self.suspend()
        self.fault('stop-lab', 'fail')
        self.fast_sleep()
        p = self.bg('finish', '--apply')
        self.until(lambda: "'stop-lab'" in self.read('ssh'), p)
        os.kill(int(pid), signal.SIGSTOP)
        self.assertIn(HEALTHY, p.communicate(timeout=90)[0])

    def test_running_is_no_answer_while_the_stop_call_runs(self):
        self.owed(down=False)
        self.journal('intent rocky-stopped', ago=200)
        fw.write(self.t / 'extra-ps', "88 tcsh -c doas -n /bin/sh -s -- 'stop-rocky'")
        self.env['HFS_FENCE_LATE'] = '60'
        p = self.bg('finish', '--apply')
        self.until(lambda: 'is-system-running' in self.read('ssh'), p)
        time.sleep(3)
        self.assertNotIn(HEALTHY, self.log())
        self.assertIsNone(p.poll())
        self.vm('stop', 'rocky')
        (self.t / 'extra-ps').unlink()
        self.assertIn(HEALTHY, p.communicate(timeout=60)[0])
        self.assertEqual(self.calls(), ['stop rocky', 'start rocky'])


class NotOurs(Endings):  # N3, N4
    def test_other_guests_are_left_alone(self):
        self.owed(guest=True)
        fw.write(self.t / 'other-hfs-test1', '1')
        self.fast_sleep()
        self.assertIn('hfs-test1', self.ok(self.drive('finish', '--apply'), 1))
        self.assertNotIn('stop hfs-test1', self.calls())
        self.assertNotIn('start rocky', self.calls())
        self.assertEqual(self.pid('hfs-test0'), '')

    def test_a_guest_this_run_did_not_start_is_left_alone(self):
        self.owed()
        self.vm('start', 'hfs-test0')
        self.fast_sleep()
        self.assertIn('did not start', self.ok(self.drive('finish', '--apply'), 1))
        self.assertTrue(self.pid('hfs-test0'))
        self.assertNotIn('start rocky', self.calls())

    def test_rocky_that_someone_else_stopped_is_left_alone(self):
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        self.vm('stop', 'rocky')
        self.assertIn('did not stop it', self.ok(self.drive('finish', '--apply'), 1))
        self.assertNotIn('start rocky', self.calls())

    def test_finish_without_a_debt_is_refused(self):
        self.to_window()
        self.assertIn('no window', self.ok(self.drive('finish', '--apply'), 2))
        with open(self.t / 'e/state', 'a') as f:
            f.write('1 window failed\n1 finish passed\n')
        self.assertIn('finish passed already', self.ok(self.drive('finish', '--apply'), 2))

    def test_a_reused_pid_does_not_block_finish(self):
        self.owed()
        fw.write(self.t / 'e/suspended', '%d Thu_Dec_24_09:00:00_2026\n' % os.getpid())
        self.assertIn(HEALTHY, self.ok(self.drive('finish', '--apply')))
        self.assertFalse((self.t / 'e/suspended').exists())


class Keys(Endings):  # N1, N2, N7
    def test_a_missing_final_newline_comes_back(self):
        fw.write(self.keys, 'ssh-ed25519 AAAAother paul@laptop', 0o600)
        before = self.keys.read_bytes()
        self.to_window()
        self.assertIn('byte-identical', self.ok(self.drive('uninstall', '--apply')))
        self.assertEqual(self.keys.read_bytes(), before)

    def test_a_key_that_stays_is_named(self):
        self.owed()
        self.fault('key-off', 'fail', 99)
        out = self.ok(self.drive('finish', '--apply'), 1)
        self.assertIn(HEALTHY, out)
        self.assertIn('key is STILL ENABLED', out)

    def test_no_temporary_key_file_is_left(self):
        temp = Path(str(self.keys) + '.s15')
        fw.write(self.t / 'f3/mv', '#!/bin/sh\ncase "$*" in *authorized_keys.s15*) exit 1 ;; esac\nexec /usr/bin/mv "$@"\n')
        self.ok(self.host('install-dirs', fw.RUN, 'apply'))
        (self.root / 'bin/hfs-fence-host.new').write_bytes(fw.HELPER.read_bytes())
        self.ok(self.host('install-finish', fw.RUN, self.read('helper-sha'), fw.KEY, 'apply'), 1)
        self.assertFalse(temp.exists())
        self.assertNotIn('restrict', self.keys.read_text())
        (self.t / 'f3/mv').unlink()
        fw.write(temp, 'left by a killed shell')
        self.ok(self.host('key-off', fw.RUN, fw.KEY, 'apply'))
        self.assertFalse(temp.exists())


class Guards(Endings):  # N9: guards that no other script repeats
    def test_window_order_and_age(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        self.assertIn('needs install', self.ok(self.drive('window', '--apply'), 2))
        self.ok(self.drive('facts'))
        self.ok(self.drive('install', '--apply'))
        self.env['HFS_FENCE_FACTS_AGE'] = '0'
        time.sleep(1.1)
        self.assertIn('run facts again', self.ok(self.drive('window', '--apply'), 2))
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        self.assertIn('window ran already', self.ok(self.drive('window', '--apply'), 2))
        self.assertIn('baseline', self.ok(self.drive('facts'), 2))
        self.assertIn('finish has not passed', self.ok(self.drive('uninstall', '--apply'), 2))
        self.assertEqual(self.calls(), [])

    def test_no_new_case_after_the_limit(self):
        self.to_window()
        self.env['HFS_FENCE_LIMIT'] = '0'
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('no new case', out)
        self.assertIn(HEALTHY, out)
        self.assertEqual(self.calls(), ['stop rocky', 'start rocky'])

    def test_a_late_stop_is_waited_for(self):
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window failed\n' % time.time())
        self.journal('intent rocky-stopped', ago=200)
        fw.write(self.t / 'rocky-stopping', '1')
        self.env['HFS_FENCE_LATE'] = '30'
        p = self.bg('finish', '--apply')
        self.until(lambda: 'is-system-running' in self.read('ssh'), p)
        time.sleep(1)
        self.assertIsNone(p.poll())
        self.vm('stop', 'rocky')
        (self.t / 'rocky-stopping').unlink()
        self.assertIn(HEALTHY, p.communicate(timeout=60)[0])
        self.assertEqual(self.calls(), ['stop rocky', 'start rocky'])

    def test_another_kernel_unit_or_the_old_boot_is_a_stop(self):
        self.owed()
        for change, want in ((lambda s: s.replace('5.14.0-741', '5.14.0-742'), 'another kernel'), (lambda s: s.replace('k3s inactive', 'k3s failed'), 'named unit'),
                             (lambda s: s.replace('kernel 5', 'kernel 6'), 'another default kernel'), (lambda s: s + 'nfs /data/nfs\n', 'NFS mount')):
            fw.write(self.t / 'rocky-look', change(fw.LOOK))
            self.assertIn(want, self.ok(self.drive('finish', '--apply'), 1))
        fw.write(self.t / 'rocky-look', fw.LOOK)
        base = self.t / 'e/facts/rocky.txt'
        base.write_text(base.read_text().replace(base.read_text().splitlines()[0], 'boot b' + self.pid('rocky')))
        self.assertIn('still the old boot', self.ok(self.drive('finish', '--apply'), 1))

    def test_changed_launch_must_not_arm(self):
        self.to_window()
        fw.write(self.t / 'defect', 'arms-changed')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('FAIL it armed or stopped', out)
        self.assertIn(HEALTHY, out)

    def test_signals_need_title_and_binary(self):
        self.vm('start', 'hfs-test0')
        pid, start = self.ok(self.host('guest')).split()
        for name, value in (('title', 'bhyve: other (bhyve)'), ('binary', '/usr/sbin/other')):
            fw.write(self.t / name, value)
            self.assertIn('REFUSED', self.ok(self.host('suspend', pid, start, 'apply'), 2))
            (self.t / name).unlink()

    def test_remove_and_key_off_refuse(self):
        self.to_window()
        text = self.keys.read_text()
        line = text.splitlines()[1]
        self.keys.write_text(text + line + '\n')
        self.assertIn('more than one line', self.ok(self.host('key-off', fw.RUN, fw.KEY, 'apply'), 2))
        self.keys.write_text(text)
        self.ok(self.host('key-off', fw.RUN, fw.KEY, 'apply'))
        fw.write(self.t / 'extra-ps', '88 /bin/sh /var/db/homelabfs-fence/bin/hfs-fence-host --watch x\n89 pwait -v 77')
        self.assertIn('supervisor', self.ok(self.host('remove', fw.RUN, 'apply'), 2))
        (self.t / 'extra-ps').unlink()
        self.vm('start', 'hfs-test0')
        self.assertIn('not down', self.ok(self.host('remove', fw.RUN, 'apply'), 2))
        self.assertTrue(self.root.exists())


if __name__ == '__main__':
    unittest.main()
