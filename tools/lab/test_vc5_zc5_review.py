"""Attacks of the independent review of vc5-zc5-lock (REVIEW-vc5-zc5.md, round 1).

Together, Killed and Pins are guards: what the review found right, green. Each
method test_f<N>_* of Findings and FindingPower is one finding of the report and
red until that finding is settled. On fake hosts only; those that need a full or
read-only disk mount a tmpfs and are skipped without root.

    python3 -B -m unittest discover -s tools/lab -p 'test_vc5_zc5_review.py' -v
"""
from pathlib import Path
import itertools
import os
import shutil
import subprocess
import sys
import tempfile
import time
import unittest

import test_fence_endings as fe
import test_fence_owed as fo
import test_fence_two_runs as tr
import test_fence_window as fw
import test_nfs7_tools as nt
import test_nfs7_window as nw
import test_power_cut as pc

HERE = Path(__file__).resolve().parent
LOCK = '.hfs-fence.lock'
DEBT = 'fence-20261224-r1'

# How each driver takes the lock: its own functions, in its own order. $E is the
# run's folder. What stands for the window is a folder that only one can make.
INSIDE = 'if mkdir "$T/in"; then echo IN; sleep 0.3; rmdir "$T/in"; else echo BOTH; fi\n'
TAKE = {
    'nfs7': 'source "$LAB0/nfs7-window.sh"; RUN=nfs7-20261224-r9 E=$T/n RESULT_NAME=W1 APPLY=1; go; window_lock; ' + INSIDE,
    'rollback': 'source "$LAB0/nfs7-window.sh"; RUN=nfs7-20261224-r9 E=$T/n RESULT_NAME=rollback APPLY=1; go; window_lock; ' + INSIDE,
    'gate': 'source "$LAB0/guestgate.sh"; RUN=nfs7-20261224-r8 E=$T/g ACTION=run APPLY=1; inside() { ' + INSIDE + '}; go; locked inside',
    'fence': 'source "$LAB0/fence-window.sh"; FRUN=fence-20261224-r1 E=$T/e SELF=$T/e ACTION=window APPLY=1; go; take_lock; note_lock || die no; ' + INSIDE,
    'power': 'source "$LAB0/power-cut-window.sh"; FRUN=power-cut-20261224-r2 E=$T/p SELF=$T/p ACTION=window APPLY=1; go; take_lock; note_lock || die no; ' + INSIDE,
}
GO = 'go() { : >"$T/ready.$$"; until [ -e "$T/go" ]; do :; done; }\n'
BEFORE = {
    'none': None,
    'empty': '',
    'no run yet': 'no run yet\n',
    'as main writes it': 'pid 1, fence-20261224-r1 facts since 2026-12-24T10:00:00Z, log %s/e/driver.log\n',
    'of a killed window': 'pid 1, nfs7-20261224-r9 W6 since 2026-12-24T10:00:00Z, log %s/n/W6.log\n',
}


class Together(unittest.TestCase):
    """Attack 1: two drivers in the same moment, from two checkouts."""

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='together-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.labs = []
        for n in 'ab':
            lab = self.t / n / 'tools/lab'
            lab.mkdir(parents=True)
            for f in HERE.glob('*.sh'):
                shutil.copy(f, lab)
            self.labs.append(lab)
        for d in 'ngep':
            (self.t / d).mkdir()
            (self.t / d / 'state').write_text('1 plan passed\n')

    def start(self, kind, lab):
        env = dict(os.environ, T=str(self.t), HOME=str(self.t), LAB0=str(lab), GUESTGATE_LOCK=str(self.t / 'gate.lock'))
        return subprocess.Popen(['bash', '-c', GO + TAKE[kind], 'driver'], env=env, text=True, stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT)

    def together(self, a, b):
        for f in list(self.t.glob('ready.*')) + [self.t / 'go']:
            f.unlink(missing_ok=True)
        ps = [self.start(k, lab) for k, lab in zip((a, b), self.labs)]
        while len(list(self.t.glob('ready.*'))) < 2:
            self.assertEqual([p.poll() for p in ps], [None, None])
            time.sleep(0.01)
        (self.t / 'go').touch()
        return [p.communicate(timeout=30)[0] for p in ps]

    def test_every_pair_and_every_lock_file(self):
        for before, text in BEFORE.items():
            for a, b in itertools.combinations_with_replacement(TAKE, 2):
                with self.subTest(before=before, a=a, b=b):
                    lock = self.t / LOCK
                    lock.unlink(missing_ok=True)
                    if text is not None:
                        lock.write_text(text % self.t if '%s' in text else text)
                    out = self.together(a, b)
                    self.assertNotIn('BOTH', ''.join(out))
                    self.assertEqual(sum('IN\n' in o for o in out), 1, out)
                    self.assertEqual(sum('another driver holds' in o for o in out), 1, out)
                    # And nothing of it bars the next one.
                    self.assertEqual(sum('IN\n' in o for o in self.together(b, a)), 1)


# SIGKILL of the driver directly before the command whose text begins with KILLAT.
TRAP = '''[ -n "${KILLAT-}" ] && case $0 in *-window.sh) set -T; trap '[[ $BASH_COMMAND != "$KILLAT"* ]] || kill -KILL $$' DEBUG ;; esac
'''


class Killed(fo.Owed):
    """Attack 2: whatever the step, `owed` names the run, and its command, copied
    as it is, brings Rocky back and settles the debt."""

    def killed_at(self, command, down):
        self.to_window()
        fw.write(self.t / 'trap.sh', TRAP)
        env = dict(self.env)
        self.env.update(BASH_ENV=str(self.t / 'trap.sh'), KILLAT=command)
        p = self.bg('window', '--apply', stdout=subprocess.DEVNULL)
        self.assertEqual(p.wait(200), -9)
        self.env.clear()
        self.env.update(env)
        self.assertEqual(not self.pid('rocky'), down)
        for _ in range(60):  # a call that still goes on holds the lock
            r = self.bash('tools/lab/fence-window.sh owed --evidence %s' % (self.t / 'e'), fw.REPO)
            if 'A DRIVER LIVES' not in r.stdout:
                break
            time.sleep(0.5)
        named = dict(tr.OWES.findall(self.ok(r, 1)))
        self.assertEqual(list(named), [fw.RUN])
        self.assertIn(fe.HEALTHY, self.ok(self.bash(named[fw.RUN])))
        self.assertTrue(self.pid('rocky'))
        self.owed_says(0)

    def test_before_the_window_is_marked(self):
        self.killed_at('mark window started', False)

    def test_between_the_note_and_the_stop(self):
        self.killed_at('"$LAB/vms.sh" --approved-action stop-rocky', False)

    def test_after_the_stop_before_its_result(self):
        self.killed_at('journal "result rocky-stopped', True)

    def test_before_the_first_case(self):
        self.killed_at('STOPPED_AT=$(now)', True)


# A process that holds a mount from f3 (a tmpfs with its source). Prints "PID TID".
HOLD = r'''
import ctypes, os, sys, tempfile, threading, time
libc = ctypes.CDLL(None, use_errno=True)
how = sys.argv[2]
d = tempfile.mkdtemp(dir=sys.argv[1])
def own():
    os.unshare(os.CLONE_NEWNS)
    if libc.mount(None, b'/', None, 16384 | 1 << 18, None) or libc.mount(b'172.31.254.1:/', d.encode(), b'tmpfs', 0, b'size=1m'):
        os._exit(1)
def say():
    print(os.getpid(), threading.get_native_id(), flush=True)
def nested():
    own()
    threading.Thread(target=lambda: (say(), time.sleep(60))).start()
def alone():
    own(); time.sleep(0.5); say(); time.sleep(60)
if how == 'nested':
    threading.Thread(target=nested).start()
elif how == 'main ended':
    threading.Thread(target=alone).start(); time.sleep(0.2); libc.syscall(60, 0)
elif how == 'churn':
    say()
    while True:
        ts = [threading.Thread(target=lambda: (os.unshare(os.CLONE_NEWNS), time.sleep(0.001))) for _ in range(20)]
        [t.start() for t in ts]; [t.join() for t in ts]
'''


class Pins(unittest.TestCase):
    """Attack 5, on this machine's /proc."""

    def setUp(self):
        nt.RockyRealProc.setUp(self)

    def check(self, how, times=1):
        f = self.r.tmp / 'hold.py'
        f.write_text(HOLD)
        h = subprocess.Popen([sys.executable, '-I', str(f), str(self.r.tmp), how], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        self.addCleanup(h.communicate)
        self.addCleanup(h.kill)
        ids = h.stdout.readline().split()
        if len(ids) != 2:
            self.skipTest('no mount namespace here')
        self.r.text = self.r.text.replace('/^nfs4?$/', '/^(nfs4?|tmpfs)$/', 1)
        return ids, [self.r.run('pin-check', '--run', nt.RUN) for _ in range(times)]

    def test_a_namespace_that_went_on_to_a_second_thread(self):
        for how in ('nested', 'main ended'):
            with self.subTest(how):
                (pid, tid), (p,) = self.check(how)
                self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
                self.assertRegex(p.stdout, r'(?m)^PIN mnt:\[\d+\] %s/%s ' % (pid, tid))

    def test_threads_that_come_and_go_are_no_alarm(self):
        self.assertEqual([p.returncode for p in self.check('churn', 8)[1]], [0] * 8)


def on_tmpfs(case, folder, size='4m'):
    """FOLDER becomes a small disk of its own, with what it holds."""
    if os.geteuid():
        case.skipTest('mounts a tmpfs: root')
    kept = folder.with_name(folder.name + '.kept')
    folder.rename(kept)
    folder.mkdir()
    subprocess.run(['mount', '-t', 'tmpfs', '-o', 'size=' + size, 'tmpfs', str(folder)], check=True)
    case.addCleanup(subprocess.run, ['umount', '-l', str(folder)])
    subprocess.run(['cp', '-a', str(kept) + '/.', str(folder)], check=True)
    shutil.rmtree(kept)


def fill(folder):
    subprocess.run('cat /dev/zero >%s/filler' % folder, shell=True, stderr=subprocess.DEVNULL)


class Findings(unittest.TestCase):
    """NFS7 windows on test_nfs7_window's fake hosts."""

    def hosts(self):
        h = nw.Hosts(self.addCleanup)
        h.env['HOME'] = str(h.t)
        self.plan(h)
        for s in ('W0', 'W1', 'W1a'):
            p = h.main('preflight') if s == 'W0' else h.main('run', '--step', s, '--apply')
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        return h

    def plan(self, h):
        p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)

    def owed(self, h):
        return subprocess.run(['bash', str(fw.WINDOW), 'owed'], env=h.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)

    def rocky(self, h):
        return [l.split()[-1] for l in (h.t / 'snap').read_text().splitlines() if l.startswith('rocky')][0]

    def test_f1_a_killed_nfs7_window_is_not_nothing_owed(self):
        h = self.hosts()
        vms = h.lab / 'vms.sh'
        text = vms.read_text()
        self.assertIn('exit 0\n', text)
        vms.write_text(text.replace('exit 0\n', 'case "$*" in *stop-rocky) kill -KILL $PPID ;; esac\nexit 0\n'))
        self.plan(h)  # it pins vms.sh
        h.main('run', '--step', 'W1b', '--apply')
        self.assertEqual(self.rocky(h), 'Stopped')
        time.sleep(0.5)
        r = self.owed(h)
        self.assertEqual(r.returncode, 1, 'Rocky is down and `owed` says: ' + r.stdout)

    def test_f3_the_step_gate_is_read_under_the_lock(self):
        h = self.hosts()
        fw.write(h.t / 'bin/flock', '#!/bin/sh\n[ ! -e "$T/slow" ] || { rm "$T/slow"; : >"$T/waits"; while [ ! -e "$T/on" ]; do sleep 0.05; done; }\nexec /usr/bin/flock "$@"\n')
        (h.t / 'slow').touch()
        a = subprocess.Popen(['bash', '-c', 'source "$SCRIPT"\nLAB=$LABDIR\nmain "$@"', 'x', 'run', '--step', 'W1b', '--apply', '--run', nw.RUN, '--evidence', str(h.e)],
                             env=h.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
        self.addCleanup(a.kill)
        end = time.time() + 60
        while not (h.t / 'waits').exists():
            self.assertLess(time.time(), end)
            time.sleep(0.05)
        self.assertIn('RESULT PASS rollback', h.main('rollback', '--apply').stdout)
        (h.t / 'on').touch()
        self.assertNotIn('RESULT PASS W1b', a.communicate()[0], 'W1b ran after the rollback of its own run')

    def test_f4_an_nfs7_window_names_a_fence_debt(self):
        h = self.hosts()
        d = h.t / 'old'
        d.mkdir()
        fw.write(d / 'run', DEBT + '\n')
        fw.write(d / 'state', '1 window started\n')
        fw.write(d / 'journal', 'x intent rocky-stopped\n')
        fw.write(h.t / LOCK, 'pid 1, %s window since x, log %s/driver.log\n' % (DEBT, d))
        p = h.main('run', '--step', 'W1b', '--apply')
        self.assertIn('OWES FINISH ' + DEBT, p.stdout + p.stderr)

    def test_f5_a_relative_evidence_does_not_damage_the_lock(self):
        h = self.hosts()
        subprocess.run(['bash', '-c', 'source "$SCRIPT"\nLAB=$LABDIR\ncd "$T"; main "$@"', 'x', 'rollback', '--apply', '--run', nw.RUN, '--evidence', 'e'],
                       env=h.env, text=True, capture_output=True, stdin=subprocess.DEVNULL)
        self.assertNotIn('OWES FINISH ?', self.owed(h).stdout)

    def test_f6_a_rollback_with_a_read_only_home(self):
        h = self.hosts()
        home = h.t / 'home'
        home.mkdir()
        fw.write(home / LOCK, 'no run yet\n')
        on_tmpfs(self, home)
        subprocess.run(['mount', '-o', 'remount,ro', str(home)], check=True)
        h.env['HOME'] = str(home)
        self.assertNotIn('REFUSED', h.main('rollback', '--apply').stdout)

    def test_f8_no_stop_of_rocky_without_its_note(self):
        """The evidence disk fills between W1b's checks and its journal line."""
        h = self.hosts()
        on_tmpfs(self, h.e)
        ssh = h.t / 'bin/ssh'
        text = ssh.read_text()
        self.assertIn("args = cmd.split(' -- ', 1)", text)
        ssh.write_text(text.replace("args = cmd.split(' -- ', 1)", """if cmd == 'who' and os.path.exists(T + '/fills'):
    j = T + '/e/journal'
    open(j, 'a').write('x' * (-os.path.getsize(j) % 4096 - 1) + chr(10))
    os.system('cat /dev/zero >%s/e/filler 2>/dev/null' % T)
args = cmd.split(' -- ', 1)""", 1))
        (h.t / 'fills').touch()
        h.log()
        h.main('run', '--step', 'W1b', '--apply')
        self.assertNotIn('intent rocky-stopped', (h.e / 'journal').read_text())
        stopped = [c for c in nw.calls(h.log()) if 'stop-rocky' in c]
        (h.e / 'filler').unlink()
        (h.t / 'fills').unlink()
        p = h.main('rollback', '--apply')
        self.assertEqual((stopped, self.rocky(h) == 'Stopped' and 'RESULT PASS rollback' in p.stdout), ([], False),
                         'Rocky was stopped without a note, and the rollback passes with Rocky down')


class FindingFence(fo.Owed):
    def test_f6_finish_with_a_read_only_home(self):
        home = self.t / 'home'
        home.mkdir()
        self.env['HOME'] = str(home)
        self.owed()
        on_tmpfs(self, home)
        subprocess.run(['mount', '-o', 'remount,ro', str(home)], check=True)
        self.assertIn(fe.HEALTHY, self.drive('finish', '--apply').stdout)

    def test_f7_a_really_full_evidence_disk_is_named(self):
        self.owed()
        on_tmpfs(self, self.t / 'e')
        fill(self.t / 'e')
        out = self.drive('finish', '--apply').stdout
        self.assertIn('a full disk?', out)
        self.assertNotIn('f3 gives no answer', out)

    def test_f10_a_kill_between_copy_and_cut_leaves_no_lasting_alarm(self):
        """lock_copy was killed before its truncate: the old, longer text shows behind the new."""
        self.to_window()
        line = 'pid 1, %s facts since x, log %s/e/driver.log\n' % (fw.RUN, self.t)
        fw.write(self.t / LOCK, line + 'g\n')
        fw.write(self.t / (LOCK + '.new'), line)
        self.assertIn('RESULT', self.drive('facts').stdout)  # any driver that writes the lock again
        self.assertNotIn('OWES FINISH ?', self.owed_says(0))


class FindingPower(pc.Lab):
    @classmethod
    def setUpClass(cls):
        pc.setUpModule()
        cls.addClassCleanup(pc.tearDownModule)

    def test_f2_finish_after_a_kill_in_a_round(self):
        """The recorder must not hold the lock of a dead driver (fd 9 is not the lock any more)."""
        self.to_window()
        self.addCleanup(subprocess.run, ['pkill', '-f', str(self.t)])
        p = subprocess.Popen([str(pc.WINDOW), 'window', '--run', pc.RUN, '--evidence', str(self.t / 'e'), '--only-cuts', '--apply'], env=self.env,
                             text=True, stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT)
        while not (self.t / 'e/cut-01/acks.log').exists():
            self.assertIsNone(p.poll())
            time.sleep(0.02)
        p.kill()
        p.wait()
        self.assertFalse(self.pid('rocky'))
        time.sleep(10)  # an ssh call of the driver itself may still end
        self.assertNotIn('another driver holds', self.drive('finish', '--apply').stdout)


def load_tests(loader, _tests, _pattern):
    # Only the tests of this file, not those that the harness classes bring along.
    s = unittest.TestSuite()
    for c in (Together, Killed, Pins, Findings, FindingFence, FindingPower):
        s.addTests(c(n) for n in loader.getTestCaseNames(c) if n in vars(c))
    return s


if __name__ == '__main__':
    unittest.main()
