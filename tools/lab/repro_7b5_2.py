"""Reviewer's reproductions, round 2 (never committed). Scripts under test unchanged."""
import os
from pathlib import Path
import signal
import subprocess
import threading
import time
import unittest

import test_fence_endings as fe
import test_fence_window as fw
from test_fence_window import write


def alive(p):
    try:
        return open('/proc/%s/stat' % p).read().rsplit(')', 1)[1].split()[0] != 'Z'
    except OSError:
        return False


class Base(fe.Endings):
    def show(self, title, r):
        print('\n### %s: rc %s\n%s\ncalls %s; rocky up: %s; guest up: %s; key line left: %s' % (
            title, r[0], r[1][-1800:], self.calls(), bool(self.pid('rocky')), bool(self.pid('hfs-test0')), 'restrict' in self.keys.read_text()), flush=True)

    def head(self, lines):
        write(self.t / 'bin/ssh', fw.SSH.replace('#!/bin/sh\n', '#!/bin/sh\n' + lines, 1))


class Round1(Base):
    def test_b1_lost_terminal_then_finish(self):
        self.to_window()
        write(self.t / 'slow', '0.4')
        both, stop = [], threading.Event()

        def sample():
            while not stop.is_set():
                r, g = self.read('pid-rocky'), self.read('pid-hfs-test0')
                if r and g and alive(r) and alive(g):
                    both.append(time.time())
                time.sleep(0.02)
        w = self.bg('window', '--apply')
        self.until(lambda: 'intent exercise clean-stop' in self.read('e/journal'), w, 90)
        threading.Thread(target=sample, daemon=True).start()
        os.kill(w.pid, signal.SIGHUP)
        codes = []
        for _ in range(12):
            codes.append(self.drive('finish', '--apply').returncode)
            time.sleep(0.6)
        out = w.communicate(timeout=300)[0]
        stop.set()
        self.show('B1 window', (w.returncode, out))
        print('finish codes', codes, 'both alive samples', len(both))

    def test_b5_tee_and_ctrl_c(self):
        self.to_window()
        write(self.t / 'budget', '20')
        cmd = '%s window --run %s --evidence %s --apply 2>&1 | tee %s' % (fw.WINDOW, fw.RUN, self.t / 'e', self.t / 'terminal')
        p = subprocess.Popen(['bash', '-c', cmd], env=self.env, start_new_session=True, stdout=subprocess.DEVNULL)
        self.until((self.t / 'e/suspended').exists, p, 120)
        os.killpg(p.pid, signal.SIGINT)
        p.wait(timeout=120)
        self.until2(lambda: 'RESULT' in self.log().split('window apply=1')[-1])
        self.show('B5', (p.returncode, self.log()))

    def until2(self, what, seconds=90):
        end = time.time() + seconds
        while not what():
            self.assertLess(time.time(), end)
            time.sleep(0.1)


class StartRefused(Base):
    """What the start needs and could_return does not read again."""
    def one(self, line):
        self.to_window()
        write(self.t / 'extra-ps', line)
        r = self.drive('window', '--apply')
        self.show('session on f3 after facts: ' + line, (r.returncode, r.stdout))

    def test_console_rocky(self): self.one('77 vm console rocky')
    def test_console_other_guest(self): self.one('77 vm console hfs-test1')


class Interrupt(Base):
    def test_sigterm_during_the_checks_before_the_stop(self):
        self.to_window()
        write(self.t / 'slow', '0.3')
        self.head('case "$*" in *"rocky.lan bash -s") [ -e "$T/e/before-stop/f3.txt" ] && sleep 2 ;; esac\n')
        p = self.bg('window', '--apply')
        self.until((self.t / 'e/before-stop/rocky.txt').exists, p)
        os.kill(p.pid, signal.SIGTERM)
        out = p.communicate(timeout=120)[0]
        self.show('SIGTERM during could_return', (p.returncode, out))
        print('state:', self.read('e/state'))

    def test_sigquit_to_the_group(self):
        self.to_window()
        write(self.t / 'budget', '8')
        p = self.bg('window', '--apply')
        self.until((self.t / 'e/suspended').exists, p, 120)
        for _ in range(5):
            os.killpg(p.pid, signal.SIGQUIT)
            time.sleep(0.5)
        out = p.communicate(timeout=120)[0]
        self.show('Ctrl-\\ in a case', (p.returncode, out))

    def test_sigquit_in_finish(self):
        self.owed()
        self.fault('snapshot', 'fail', 3)
        p = self.bg('finish', '--apply')
        self.until(lambda: '== finish' in self.log(), p)
        for _ in range(8):
            if p.poll() is None:
                os.killpg(p.pid, signal.SIGQUIT)
            time.sleep(0.3)
        out = p.communicate(timeout=120)[0]
        self.show('Ctrl-\\ in finish', (p.returncode, out))


class Runner(Base):
    def test_a_failed_case_leaves_its_runner(self):
        self.to_window()
        write(self.t / 'budget', '40')
        self.fault('resume', 'fail')
        r = self.drive('window', '--apply')
        self.show('case fails while hfs-fence runs', (r.returncode, r.stdout))
        left = subprocess.run(['pgrep', '-af', str(self.t) + '/hfs-fence-.*/hfs-fence|hfs-' + fw.RUN + '/hfs-fence exercise'], text=True, stdout=subprocess.PIPE).stdout
        print('runner after RESULT:', repr(left))
        r = self.drive('finish', '--apply')
        print('next start: rc', r.returncode, r.stdout[-400:])


class Killed(Base):
    def test_sigkill_of_the_driver_during_finish(self):
        self.owed()
        self.fault('start-rocky', 'fail', 2)
        self.env['HFS_FENCE_RETRY'] = '30'
        self.env['HFS_FENCE_TICK'] = '2'
        p = self.bg('finish', '--apply')
        self.until(lambda: "'start-rocky'" in self.read('ssh'), p)
        os.kill(p.pid, signal.SIGKILL)
        p.wait()
        codes = []
        end = time.time() + 90
        while time.time() < end:
            r = self.drive('finish', '--apply')
            codes.append(r.returncode)
            if 'another driver' not in r.stdout:
                break
            time.sleep(1)
        self.show('SIGKILL in finish; codes of the repeats %s' % codes, (r.returncode, r.stdout))
        print(self.log()[-900:])


class F3Reboot(Base):
    def reboot(self):
        for vm in ('rocky', 'hfs-test0'):
            if self.pid(vm):
                os.kill(int(self.pid(vm)), signal.SIGKILL)
        self.vm('start', 'rocky')  # autostart

    def test_during_a_case(self):
        p = None
        self.to_window()
        write(self.t / 'budget', '8')
        p = self.bg('window', '--apply')
        self.until((self.t / 'e/suspended').exists, p, 120)
        self.reboot()
        out = p.communicate(timeout=200)[0]
        self.show('f3 reboots while the guest is suspended', (p.returncode, out))

    def test_during_the_start_admission(self):
        self.owed()
        write(self.t / 'swap', '4')
        self.env['HFS_FENCE_RETRY'] = '30'
        p = self.bg('finish', '--apply')
        self.until(lambda: 'admission: swap' in self.log(), p)
        self.reboot()
        out = p.communicate(timeout=200)[0]
        self.show('f3 reboots during the admission wait', (p.returncode, out))


class Locked(Base):
    """vm-bhyve prints `Locked (HOST)` for a stale run.lock; its last word is in brackets too."""
    def test_rocky_locked(self):
        self.owed()
        f3 = (self.t / 'f3/.f3').read_text()
        write(self.t / 'f3/.f3', f3.replace("    for vm in ('hfs-test1', 'iom1'):", "    if rd('locked'): fx._vm(s, 'rocky', 'Locked (f3.lan)')\n    for vm in ('hfs-test1', 'iom1'):"))
        write(self.t / 'locked', '1')
        r = self.drive('finish', '--apply')
        self.show('Rocky is Locked (stale lock)', (r.returncode, r.stdout))


if __name__ == '__main__':
    unittest.main()
