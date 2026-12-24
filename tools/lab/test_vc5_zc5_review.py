"""Attacks of the independent review of vc5-zc5-lock (REVIEW-vc5-zc5.md, round 1).

Together, Killed and Pins are guards: what the review found right. Each test_f<N>_*
is a finding of round 1 and each test_g<N>_* one of round 2 (settled in d63bcdb4 and
c715ae20, so guards now), each test_h<N>_* one of round 3 (settled in 14a18967), each
test_j<N>_* one of round 4 and red until it is settled. On fake hosts only; those that need a full or
read-only disk mount a tmpfs and are skipped without root.

    python3 -B -m unittest discover -s tools/lab -p 'test_vc5_zc5_review.py' -v
"""
from pathlib import Path
import fcntl
import itertools
import os
import re
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest

import test_fence_endings as fe
import test_fence_owed as fo
import test_fence_two_runs as tr
import test_fence_window as fw
import test_guestgate_runner as gg
import test_nfs7_r6undo as r6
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
# What these name as owed (F1, F4): it may refuse both, and has its way out.
OWED = {'empty': 'OWES FINISH ? (', 'of a killed window': 'OWES ROLLBACK nfs7-20261224-r9 ('}
UNDO_RUN = 'nfs7-20261224-r3'
SETTLED = 'pid 1, nfs7-20261224-r9 rollback since 2026-12-24T11:00:00Z, owes nothing, log %s/n/journal\n'
UNDO = {
    'rollback': TAKE['rollback'],
    'finish': 'source "$LAB0/fence-window.sh"; FRUN=fence-20261224-r1 E=$T/e SELF=$T/e ACTION=finish APPLY=1; go; take_lock; note_lock || :; ' + INSIDE,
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
        for d, run in zip('ngep', ('', '', 'fence-20261224-r1\n', 'power-cut-20261224-r2\n')):
            (self.t / d).mkdir()
            (self.t / d / 'state').write_text('1 plan passed\n')
            if run:
                (self.t / d / 'run').write_text(run)
        self.home = self.t

    def start(self, kind, lab):
        env = dict(os.environ, T=str(self.t), HOME=str(self.home), LAB0=str(lab), GUESTGATE_LOCK=str(self.t / 'gate.lock'))
        return subprocess.Popen(['bash', '-c', GO + dict(TAKE, **UNDO)[kind], 'driver'], env=env, text=True, stdin=subprocess.DEVNULL,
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

    def never_two(self, out):
        """At most one is in, and each of the others says why not. How many are in."""
        self.assertNotIn('BOTH', ''.join(out))
        for o in out:
            if 'IN\n' not in o:
                self.assertRegex(o, r'(?s)REFUSED another driver holds|OWES .*REFUSED another run owes its end')
        n = sum('IN\n' in o for o in out)
        self.assertLessEqual(n, 1, out)
        return n

    def test_every_pair_and_every_lock_file(self):
        """Never two in together. None at all only beside a debt; that is named, a
        step that undoes still gets in, and once it is settled exactly one does."""
        lock = self.t / LOCK
        for before, text in BEFORE.items():
            for a, b in itertools.combinations_with_replacement(TAKE, 2):
                with self.subTest(before=before, a=a, b=b):
                    lock.unlink(missing_ok=True)
                    if text is not None:
                        lock.write_text(text % self.t if '%s' in text else text)
                    out = self.together(a, b)
                    if not self.never_two(out):
                        self.assertIn(OWED.get(before, 'nothing is owed, so one must get in'), ''.join(out))
                        (self.t / 'go').touch()
                        self.assertIn('IN\n', self.start('rollback', self.labs[0]).communicate(timeout=30)[0])
                    lock.write_text(SETTLED % self.t)
                    self.assertEqual(self.never_two(self.together(b, a)), 1)

    def test_a_read_only_home(self):
        """take_lock opens the file only for reading there: still one at a time,
        and nothing that opens a window gets in."""
        self.home = self.t / 'home'
        self.home.mkdir()
        (self.home / LOCK).write_text(SETTLED % self.t)
        on_tmpfs(self, self.home)
        subprocess.run(['mount', '-o', 'remount,ro', str(self.home)], check=True)
        for _ in range(3):
            for a, b in itertools.combinations_with_replacement(UNDO, 2):
                with self.subTest(a=a, b=b):
                    self.assertEqual(self.never_two(self.together(a, b)), 1)
        for kind in TAKE:
            if kind != 'rollback':
                with self.subTest(kind):
                    self.assertNotIn('IN\n', self.start(kind, self.labs[0]).communicate(timeout=30)[0])
        # One that came while it was read-only keeps out one that comes after.
        with open(self.home / LOCK) as f:
            fcntl.flock(f, fcntl.LOCK_EX)
            subprocess.run(['mount', '-o', 'remount,rw', str(self.home)], check=True)
            self.assertIn('another driver holds', self.start('rollback', self.labs[0]).communicate(timeout=30)[0])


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


    # --- round 2 ---

    def step(self, h, step, passes=True):
        p = h.main('run', '--step', step, '--apply')
        if passes:
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        return p

    def killed_in(self, h, step, function):
        """STEP --apply, the driver killed where it calls FUNCTION."""
        p = h.bash(function + '() { kill -KILL $$; }\nmain "$@"', 'run', '--step', step, '--apply', '--run', nw.RUN, '--evidence', str(h.e))
        self.assertEqual(p.returncode, -9, p.stdout + p.stderr)
        self.assertEqual(self.owed(h).returncode, 1)

    def test_a_killed_window_bars_another_run_and_its_way_out_works(self):
        """Two runs, one HOME: the debt of one is the other's refusal (guard)."""
        h = self.hosts()
        self.killed_in(h, 'W1b', 'rocky_start')
        run, e = 'nfs7-20261224-r4', h.t / 'e4'
        self.assertEqual(h.bash('main "$@"', 'plan', '--run', run, '--evidence', str(e), '--bin', str(h.t / 'hbin'),
                                '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1').returncode, 0)
        fw.write(e / 'state.json', '{"W0": {"outcome": "passed"}}')

        def other():
            return h.bash('main "$@"', 'run', '--step', 'W1', '--apply', '--run', run, '--evidence', str(e)).stdout
        out = other()
        self.assertIn('RESULT REFUSED W1: another run owes its end', out)
        self.assertIn('nfs7-window.sh rollback --run %s --evidence %s --apply' % (nw.RUN, h.e), out)
        self.assertIn('RESULT PASS rollback', h.main('rollback', '--apply').stdout)
        self.assertNotEqual(self.rocky(h), 'Stopped')
        self.assertEqual(self.owed(h).returncode, 0)
        self.assertIn('RESULT PASS W1', other())

    def test_g1_no_end_of_the_line_while_rocky_is_down(self):
        """W2 stops Rocky and W5b starts it: W4 and W5 pass in between."""
        h = self.hosts()
        for step in ('W1b', 'W2', 'W3', 'W4', 'W5'):
            self.step(h, step)
            if step != 'W1b':
                with self.subTest(step):
                    self.assertEqual(self.rocky(h), 'Stopped')
                    self.assertEqual(self.owed(h).returncode, 1, 'Rocky is down after %s and nothing is owed' % step)

    def test_g1_an_earlier_step_again_does_not_settle_a_kill(self):
        h = self.hosts()
        self.killed_in(h, 'W1b', 'rocky_start')
        self.step(h, 'W1a', passes=False)
        self.assertEqual(self.rocky(h), 'Stopped')
        self.assertEqual(self.owed(h).returncode, 1, 'Rocky is down and nothing is owed')

    def test_g2_the_way_out_of_a_window_killed_after_w5b_settles_it(self):
        """Rocky runs with its NIC, so rollback ends 1 (section 9). Only a passed
        cleanup ends the line, and nothing names it."""
        h = self.hosts()
        for step in ('W1b', 'W2', 'W3', 'W4', 'W5', 'W5b', 'W5c'):
            self.step(h, step)
        self.killed_in(h, 'W6', 'w6')
        named = self.owed(h).stdout
        for action in ('rollback', 'cleanup'):
            if 'nfs7-window.sh %s --run' % action in named:
                h.main(action, '--apply')
        self.assertEqual(self.owed(h).returncode, 0, 'the named way out ran, and still: ' + self.owed(h).stdout)

    def undo_run(self, h):
        """A window up to W5b, and a planned undo-w3 of it: its arguments."""
        for step in ('W1b', 'W2', 'W3', 'W4', 'W5', 'W5b'):
            self.step(h, step)
        repo = h.t / 'repo'
        (repo / 'docs/lab').mkdir(parents=True)
        shutil.copy(HERE.parent.parent / 'docs/lab/rocky-known_hosts', repo / 'docs/lab')
        day, n = nw.RUN.split('-')[1:]
        shutil.copytree(h.e, repo / 'docs/lab/results' / ('%s-nfs7-%s' % (day, n)))
        h.env['REPODIR'] = str(repo)
        own = ['--run', UNDO_RUN, '--evidence', str(h.t / 'undo')]
        p = h.bash('main "$@"', 'plan', *own, '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        return ['undo-w3', '--from', nw.RUN, *own, '--apply']

    def named(self, h, run):
        """The arguments of the one command that owed prints for RUN, or None."""
        lines = [l for l in self.owed(h).stdout.splitlines() if re.match(r'OWES \S+ %s ' % run, l)]
        self.assertLessEqual(len(lines), 1, lines)
        if not lines:
            return None
        words = shlex.split(re.search(r'&& tools/lab/nfs7-window\.sh (.*)$', lines[0]).group(1))
        return [re.sub('^~/', h.env['HOME'] + '/', w) for w in words]

    def settle(self, h, run, tries=2):
        """What owed prints for RUN, as printed; W9 may say that the rollback comes first."""
        said = ''
        for _ in range(tries):
            args = self.named(h, run)
            if not args:
                break
            said += h.bash('main "$@"', *args).stdout[-600:]
        self.assertIsNone(self.named(h, run), 'the printed way out ran, and still: %s\nit said: %s' % (self.owed(h).stdout, said))
        return said

    def test_g3_the_way_out_of_a_killed_undo_w3_brings_rocky_up(self):
        """As printed. The window whose W3 it undoes has a debt of its own (its
        jail and volume): that one is named too, and its way out ends it."""
        h = self.hosts()
        p = h.bash('rocky_start() { kill -KILL $$; }\nmain "$@"', *self.undo_run(h))
        self.assertEqual((p.returncode, self.rocky(h)), (-9, 'Stopped'), p.stdout + p.stderr)
        self.assertIsNotNone(self.named(h, UNDO_RUN), 'Rocky is down')
        self.settle(h, UNDO_RUN, 1)
        self.assertNotEqual(self.rocky(h), 'Stopped')
        self.settle(h, nw.RUN, 1)
        self.assertNotEqual(self.rocky(h), 'Stopped')
        self.assertEqual(self.owed(h).returncode, 0)

    def test_g4_a_refused_step_leaves_no_debt(self):
        """The lock stays as it was: after W1a, whose switch is a debt, and after
        the rollback of it, when nothing is owed."""
        h = self.hosts()
        for owes in (True, False):
            with self.subTest(owes=owes):
                self.assertEqual(self.owed(h).returncode, int(owes))
                before = (h.t / LOCK).read_text()
                self.assertIn('RESULT REFUSED W3: W3 needs W2 passed', self.step(h, 'W3', passes=False).stdout)
                self.assertEqual((h.t / LOCK).read_text(), before)
                self.assertEqual(self.owed(h).returncode, int(owes))
            self.assertEqual(h.main('rollback', '--apply').returncode, 0)

    def test_g5_a_rollback_does_not_start_a_rocky_that_its_run_brought_back(self):
        """W1b stopped and started Rocky; then somebody else stopped it."""
        h = self.hosts()
        self.step(h, 'W1b')
        h.world('stopped')
        h.log()
        h.main('rollback', '--apply')
        self.assertEqual([c for c in nw.calls(h.log()) if 'start-rocky' in c], [])

    # --- round 3 ---

    def test_h1_a_line_that_was_cut_is_a_debt_that_its_way_out_ends(self):
        """A full disk took the first bytes of a line; then there was space again."""
        h = self.hosts()
        with open(h.e / 'journal', 'a') as f:
            f.write('2026-12-2')
        self.assertEqual(self.owed(h).returncode, 1)
        self.settle(h, nw.RUN)

    def test_h1_a_cut_line_does_not_hide_the_stop_of_rocky(self):
        """The next line is written behind the cut one: 'intent rocky-stopped'."""
        h = self.hosts()
        p = h.bash('eval "real_$(declare -f rocky_stop)"\nrocky_stop() { printf "2026-12-2" >>"$E/journal"; real_rocky_stop; }\n'
                   'rocky_start() { kill -KILL $$; }\nmain "$@"', 'run', '--step', 'W1b', '--apply', '--run', nw.RUN, '--evidence', str(h.e))
        self.assertEqual((p.returncode, self.rocky(h)), (-9, 'Stopped'), p.stdout + p.stderr)
        text = (h.e / 'journal').read_text()
        (h.e / 'journal').write_text(text[:text.index(' intent rocky-started') - 20])  # killed before that line
        self.assertEqual(self.owed(h).returncode, 1)
        said = ''.join(h.bash('main "$@"', *(self.named(h, nw.RUN) or ['rollback'])).stdout[-500:] for _ in range(2))
        self.assertNotEqual(self.rocky(h), 'Stopped', 'the printed way out: ' + said)

    def test_h2_rocky_brought_back_by_somebody_else_after_w3(self):
        """By hand, or by f3's own start: it runs, with the NIC."""
        h = self.hosts()
        for step in ('W1b', 'W2', 'W3'):
            self.step(h, step)
        h.world('C')
        self.settle(h, nw.RUN)

    def test_h3_undo_w3_killed_before_the_result_of_its_rollback(self):
        """nfs7-net.sh undo-check refuses an f3 on which that rollback ran (its own
        journal, rocky.conf, the switch); the fake f3 answers so here."""
        h = self.hosts()
        again = self.undo_run(h)
        p = h.bash('eval "real_$(declare -f journal)"\njournal() { [ "$*" != "result undo-net rc=0" ] || kill -KILL $$; real_journal "$@"; }\nmain "$@"', *again)
        self.assertEqual((p.returncode, self.rocky(h)), (-9, 'Stopped'), p.stdout + p.stderr)
        args = self.named(h, UNDO_RUN)
        p = h.bash('eval "real_$(declare -f f3_tool)"\nf3_tool() { case $2 in undo-check) echo "FAIL undo-check: the journal holds a rollback already"; return 1 ;; esac; real_f3_tool "$@"; }\nmain "$@"', *args)
        self.assertNotEqual(self.rocky(h), 'Stopped', 'the printed way out: ' + p.stdout)

    def test_h4_undo_w3_does_not_start_a_rocky_that_somebody_else_stopped(self):
        """Killed before it stopped anything; then somebody else stopped Rocky."""
        h = self.hosts()
        p = h.bash('undo_w3() { kill -KILL $$; }\nmain "$@"', *self.undo_run(h))
        self.assertEqual(p.returncode, -9)
        h.world('stopped')
        h.log()
        h.bash('main "$@"', *self.named(h, UNDO_RUN))
        self.assertEqual([c for c in nw.calls(h.log()) if 'start-rocky' in c], [])

    def test_h5_the_same_run_name_in_another_folder_does_not_hide_rocky(self):
        h = self.hosts()
        self.killed_in(h, 'W1b', 'rocky_start')
        e = h.t / 'other'
        a = ['--run', nw.RUN, '--evidence', str(e)]
        self.assertEqual(h.bash('main "$@"', 'plan', *a, '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1').returncode, 0)
        h.bash('main "$@"', 'rollback', *a, '--apply')
        self.assertEqual(self.rocky(h), 'Stopped')
        self.assertEqual(self.owed(h).returncode, 1, 'Rocky is down and nothing is owed')

    def test_h6_a_run_that_ended_well_may_go_away(self):
        """Its evidence is on a branch, and main is checked out again."""
        h = self.hosts()
        self.assertEqual(h.main('rollback', '--apply').returncode, 0)
        self.assertIn(', owes nothing, log', (h.t / LOCK).read_text())
        self.assertEqual(self.owed(h).returncode, 0)
        h.e.rename(h.t / 'gone')
        self.assertNotIn('OWES', self.owed(h).stdout)

    # --- round 4 ---

    def down_is_named(self, h, what):
        """Runs what owed prints, up to three commands. Never down and nothing owed."""
        said = ''
        for _ in range(3):
            args = self.named(h, nw.RUN)
            if not args:
                break
            said += h.bash('main "$@"', *args).stdout[-300:]
        r = self.owed(h)
        self.assertFalse(self.rocky(h) == 'Stopped' and r.returncode == 0, '%s: Rocky is down and owed says: %s\nbefore it: %s' % (what, r.stdout, said))

    def test_j1_a_stop_on_its_way_is_not_a_rocky_that_runs(self):
        """Ctrl-C while Rocky shuts down, then the printed command at once: the call on
        this side is gone, f3 and Rocky go on. Rocky goes down after the rollback, or
        after 40 s, if that waits."""
        h = self.hosts()
        vms = h.lab / 'vms.sh'
        text = vms.read_text()
        old = '"--approved-action stop-rocky") cp "$T/snap-stopped" "$T/snap" ;;\n"--approved-action start-rocky")'
        self.assertEqual(text.count(old), 1)
        vms.write_text(text.replace(old, """"--approved-action stop-rocky")
	setsid bash -c 'for f in /proc/$$/fd/*; do f=${f##*/}; [ $f -le 2 ] || eval "exec $f>&-"; done
		n=0; while [ ! -e "$T/down-now" ] && [ $n -lt 400 ]; do sleep 0.1; n=$((n + 1)); done; cp "$T/snap-stopped" "$T/snap"; : >"$T/is-down"' </dev/null >/dev/null 2>&1 &
	: >"$T/asked"; sleep 60 ;;
"--approved-action start-rocky")"""))
        self.plan(h)  # it pins vms.sh
        p = subprocess.Popen(['bash', '-c', 'source "$SCRIPT"\nLAB=$LABDIR\nmain "$@"', 'nfs7-window.sh', 'run', '--step', 'W1b', '--apply', '--run', nw.RUN,
                              '--evidence', str(h.e)], env=h.env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, start_new_session=True)
        end = time.time() + 60
        while not (h.t / 'asked').exists():
            self.assertLess(time.time(), end)
            self.assertIsNone(p.poll())
            time.sleep(0.05)
        os.killpg(p.pid, signal.SIGTERM)
        out = p.communicate(timeout=60)[0]
        self.assertIn('not finished', out)
        self.assertNotEqual(self.rocky(h), 'Stopped')
        named = self.named(h, nw.RUN)
        self.assertEqual(named[0], 'rollback')
        said = h.bash('main "$@"', *named).stdout[-400:]
        (h.t / 'down-now').touch()
        while not (h.t / 'is-down').exists():
            self.assertLess(time.time(), end + 120)
            time.sleep(0.05)
        r = self.owed(h)
        self.assertFalse(self.rocky(h) == 'Stopped' and r.returncode == 0, 'Rocky is down. The printed command said: %s\nowed says: %s' % (said, r.stdout))

    def test_j1_a_stop_that_took_longer_than_the_wait(self):
        """No person needed: vms.sh gives up after its bounded wait, Rocky still answers
        ssh, W1b's own rollback runs, and then Rocky does go down."""
        h = self.hosts()
        vms = h.lab / 'vms.sh'
        text = vms.read_text()
        old = '"--approved-action stop-rocky") cp "$T/snap-stopped" "$T/snap" ;;'
        self.assertEqual(text.count(old), 1)
        vms.write_text(text.replace(old, '"--approved-action stop-rocky") echo "Timed out stopping rocky" >&2; exit 1 ;;'))
        self.plan(h)
        p = h.main('run', '--step', 'W1b', '--apply')
        self.assertNotEqual(p.returncode, 0)
        h.world('stopped')
        r = self.owed(h)
        self.assertFalse(r.returncode == 0, 'Rocky is down. W1b said: %s\nowed says: %s' % (p.stdout[-600:], r.stdout))

    def test_j2_a_vm_list_without_rocky_is_not_a_rocky_that_runs(self):
        """f3 answers, but its `vm list` failed once, in the rollback's snapshot."""
        h = self.hosts()
        self.killed_in(h, 'W1b', 'rocky_start')
        h.bash('eval "real_$(declare -f f3_snapshot)"\nf3_snapshot() { if [ "${FUNCNAME[1]}" = rollback_all ]; then '
               'real_f3_snapshot | awk \'/^== /{s = $0} s != "== vm list" || /^== /\'; else real_f3_snapshot; fi; }\nmain "$@"',
               *self.named(h, nw.RUN))
        self.assertEqual(self.rocky(h), 'Stopped')
        self.down_is_named(h, 'vm list failed once')

    def test_j3_a_failed_undo_does_not_start_a_rocky_that_somebody_else_stopped(self):
        """The rest of H4: W3's rollback fails, and that branch starts Rocky unasked."""
        h = self.hosts()
        again = self.undo_run(h)
        h.world('stopped')
        (h.t / 'net-rollback-fails').touch()
        h.log()
        h.bash('main "$@"', *again)
        self.assertEqual([c for c in nw.calls(h.log()) if 'start-rocky' in c], [])

    def power_loss_at_the_stop(self, h, *args):
        """ARGS until Rocky is down; then the operator's machine loses power, and of
        the journal only what was synced is left (steps before this call are)."""
        e = Path(args[args.index('--evidence') + 1])
        durable = h.t / 'durable'
        if (e / 'journal').exists():
            shutil.copy(e / 'journal', durable)
        p = h.bash('sync() { command sync "$@"; [ ! -e "$E/journal" ] || case " $* " in "  "|*"$E/journal "*) cp "$E/journal" "$HOME/durable" ;; esac; }\n'
                   'eval "real_$(declare -f f3_snapshot)"\n'
                   'f3_snapshot() { ! grep -q " intent rocky-stopped$" "$E/journal" 2>/dev/null || kill -KILL $$; real_f3_snapshot; }\nmain "$@"', *args)
        self.assertEqual((p.returncode, self.rocky(h)), (-9, 'Stopped'), p.stdout + p.stderr)
        self.assertIn('intent rocky-stopped', (e / 'journal').read_text())
        if durable.exists():
            shutil.copy(durable, e / 'journal')
        else:
            (e / 'journal').unlink()
        r = self.owed(h)
        self.assertIn(args[args.index('--run') + 1], r.stdout, 'this run is not named; the lock: ' + (h.t / LOCK).read_text())
        self.assertEqual(r.returncode, 1, 'Rocky is down and owed says: %s\nthe lock: %s' % (r.stdout, (h.t / LOCK).read_text()))

    def test_a_power_loss_while_w1b_stops_rocky(self):
        """W1a, on the disk since long, keeps the run named (guard)."""
        h = self.hosts()
        self.power_loss_at_the_stop(h, 'run', '--step', 'W1b', '--apply', '--run', nw.RUN, '--evidence', str(h.e))

    def test_j4_a_power_loss_while_undo_w3_stops_rocky(self):
        """A run of its own: nothing of it was on the disk before."""
        h = self.hosts()
        self.power_loss_at_the_stop(h, *self.undo_run(h))

    def test_a_closed_line_that_was_the_stop_of_rocky(self):
        """Closed without a look: the step that asked for the stop was cut off too, so
        the run still owes, and no tool starts Rocky or says that all is well (guard)."""
        for torn in ('2026-12-2', '2026-12-24T10:00:00Z ', '2026-12-24T10:00:00Z intent rocky-sto'):
            with self.subTest(torn):
                h = self.hosts()
                self.step(h, 'W1b')
                with open(h.e / 'journal', 'a') as f:
                    f.write('2026-12-24T10:00:00Z intent W2\n' + torn)
                h.world('stopped')
                h.log()
                self.down_is_named(h, torn)
                self.assertEqual([c for c in nw.calls(h.log()) if 'start-rocky' in c], [])
                self.assertIsNotNone(self.named(h, nw.RUN))


class NetRollbackTwice(r6.NetOnR6Undo):
    """undo_w3_again's call on the real nfs7-net.sh: twice, and after a cut (guard)."""

    def back(self):
        return self.net('rollback', '--pin-clear', '--conf-sha', r6.CONF_SHA, '--apply')

    def test_twice_and_after_a_cut(self):
        (self.r.fake / 'vm-list').write_text(r6.VM_STOPPED)
        switches = (self.r.fake / 'switches').read_text()
        for what in ('first', 'again', 'cut before the switch went'):
            with self.subTest(what):
                if what.startswith('cut'):
                    (self.r.fake / 'switches').write_text(switches)
                p = self.back()
                self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
                self.assertEqual(self.conf.read_text(), r6.CONF_BEFORE)
                self.assertNotIn('hfsnfs', (self.r.fake / 'switches').read_text())

    def test_again_beside_a_running_rocky_changes_no_configuration(self):
        p = self.back()
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertEqual(self.conf.read_text(), r6.CONF_AFTER)


class FindingGate(gg.Driver):
    def owed(self):
        return subprocess.run(['bash', str(fw.WINDOW), 'owed'], env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT).stdout

    def test_g4_a_refused_gate_leaves_no_debt(self):
        self.plan()
        p = self.do('run', '--gate', 'G1', '--apply')
        self.assertIn('prepare has not passed', p.stdout + p.stderr)
        self.assertNotIn('OWES', self.owed())

    def test_g6_the_gate_names_a_way_out_that_can_start_rocky(self):
        """It runs from its own copy, which has no vms.sh; the checkout has."""
        self.plan()
        # A window whose journal shows Rocky stopped by it: its rollback is named.
        # (A folder that is not there names no command since round 4: a person
        # finds it; a rollback cannot run without it.)
        n = Path(self.env['HOME']) / 'n'
        n.mkdir()
        fw.write(n / 'journal', fo.journal('intent W2', 'intent rocky-stopped', 'result rocky-stopped rc=0'))
        fw.write(Path(self.env['HOME']) / LOCK, 'pid 1, nfs7-20261224-r9 W3 since 2026-12-24T10:00:00Z, log %s/W3.log\n' % n)
        p = self.do('prepare', '--apply')
        self.assertIn('REFUSED another run owes its end', p.stdout + p.stderr)
        at = re.search(r'cd (\S+) && tools/lab/nfs7-window.sh rollback', p.stdout).group(1)
        self.assertTrue((Path(at) / 'tools/lab/vms.sh').exists(), 'cd ' + at)


class FindingFence(fo.Owed):
    def test_h7_finish_does_not_start_a_rocky_that_it_had_brought_back(self):
        """Finish started Rocky and failed on replication; then somebody else stopped it."""
        self.owed()
        fw.write(self.t / 'zrepl', 'Job: f3_to_f2_freebsd\n  Status: Error\n')
        r = self.drive('finish', '--apply')
        self.assertEqual(r.returncode, 1, r.stdout)
        self.assertTrue(self.pid('rocky'), r.stdout)
        before = len(self.calls())
        self.ok(self.bash('PATH=%s/f3:$PATH vm stop rocky' % self.t))
        self.assertFalse(self.pid('rocky'))
        self.drive('finish', '--apply')
        self.assertNotIn('start rocky', self.calls()[before:])

    def test_a_finished_run_in_the_form_of_main_owes_nothing(self):
        """Lines of main have no end; the run's own state says that it is done (guard)."""
        self.owed()
        self.ok(self.drive('finish', '--apply'))
        for action in ('window', 'facts', 'finish'):
            fw.write(self.t / LOCK, 'pid 1, %s %s since 2026-12-20T10:00:00Z, log %s/e/driver.log\n' % (fw.RUN, action, self.t))
            with self.subTest(action):
                self.owed_says(0)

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
    for c in (Together, Killed, Pins, Findings, NetRollbackTwice, FindingGate, FindingFence, FindingPower):
        s.addTests(c(n) for n in loader.getTestCaseNames(c) if n in vars(c))
    return s


if __name__ == '__main__':
    unittest.main()
