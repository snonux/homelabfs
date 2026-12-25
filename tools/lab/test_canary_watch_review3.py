"""Last look of the independent review of task vk5 (CN7), at 19cc6415: the proof before every signal on f3,
and the cures of X1 to X10. No host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_watch_review3.py' -v

The marks of expected failures (Y1 to Y7 in REVIEW-vk5.md, "Last look") are
off since their cures on vk5-canary-watcher.
"""
from pathlib import Path
import os
import re
import resource
import shutil
import signal
import subprocess
import sys
import time
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_canary_watch as tw  # noqa: E402

RUN, NAME = tw.RUN, tw.NAME
DAEMON = '/var/tmp/hfs-nfs7-%s/bin/homelabfs nfs-serve --config /var/tmp/hfs-nfs7-%s/%s/config.json --disposable-validation' % (RUN, RUN, NAME)


def function(text, name):
    return re.search(r'(?ms)^%s\(\) \{.*?^\}\n|^%s\(\) \{[^\n]*\}\n' % (name, name), text).group(0)


class Proof(unittest.TestCase):
    """`proved` of both tools alone, with ps's answer given: the time since boot is 5000 s, the daemon began at 1000,
    the jail is 3, the user 0. ME stands for the shell's own PID."""

    HEAD = '''JAIL=hfsnfs7 RUNDIR=/x APPLY=1 SAME_S=2 JBIN=/var/tmp/hfs-nfs7-%s/bin/homelabfs JCONFIG=/var/tmp/hfs-nfs7-%s/%s/config.json
jls() { case $3 in jid) echo 3 ;; path) echo /x ;; esac; }
id() { echo 0; }
ps() { sed "s/ME/$$/" "$T/ps"; }
sysctl() { echo '{ sec = 1000, usec = 0 } x'; }
now() { echo 6000; }
kill() { echo "kill $*" >>"$T/kills"; }
cmd() { "$@"; }
refuse() { exit 2; }
jail_up() { :; }
''' % (RUN, RUN, NAME)

    def setUp(self):
        tw.need_sh(self)
        self.tmp = Path(subprocess.run(['mktemp', '-d', '/var/tmp/canary-proof-XXXXXX'], capture_output=True, text=True).stdout.strip())
        self.addCleanup(shutil.rmtree, self.tmp, True)

    def ask(self, tool, rows, pid='777', since='1000\n', child=''):
        """The signals that were sent for PID when ps answers ROWS."""
        text = (HERE / tool).read_text()
        (self.tmp / 'ps').write_text(''.join(r + '\n' for r in ['ME 1 9 0 0 sh'] + rows))
        (self.tmp / 'since').write_text(since)
        (self.tmp / 'kills').write_text('')
        names = ('mono', 'whole', 'proved', 'send') if tool == 'nfs7-serve.sh' else ('number', 'mono', 'proved')
        last = 'send USR1 "$P" "$T/since" "$K"\n' if tool == 'nfs7-serve.sh' else 'proved "$P" "$(cat "$T/since")" && kill -USR1 "$P"\n'
        script = self.HEAD + ''.join(function(text, n) for n in names) + last
        p = subprocess.run([*tw.SH, '-c', script], env={'PATH': '/usr/bin:/bin', 'T': str(self.tmp), 'P': pid, 'K': child}, capture_output=True, text=True, timeout=20)
        self.assertNotIn('not found', p.stderr)
        self.assertNotIn('yntax', p.stderr)
        return (self.tmp / 'kills').read_text()

    def row(self, pid=777, ppid=1, age=4000, jid=3, uid=0, command=DAEMON):
        return '%s %s %s %s %s %s' % (pid, ppid, age, jid, uid, command)

    def test_the_daemon_itself(self):
        for tool in ('nfs7-serve.sh', 'canary-watch.sh'):
            self.assertEqual(self.ask(tool, [self.row()]), 'kill -USR1 777\n')

    def test_what_is_not_the_daemon(self):
        row = self.row
        cases = {
            'a bhyve': [row(command='bhyve: rocky (bhyve)', jid=0)],
            'a bhyve with the words': [row(command='bhyve -c 4 %s' % DAEMON, jid=0)],
            'the wrapper of the lifetime': [row(command='/bin/sh -c cd "$1"; jexec "$4" "$2" nfs-serve --config "$3" nfs7-life /x %s' % DAEMON.split()[0], jid=0)],
            'jexec before it is in the jail': [row(command='jexec hfsnfs7 ' + DAEMON, jid=0)],
            'a shell in the jail that names the parts': [row(command='sh %s --config nfs-serve x' % DAEMON.split()[0])],
            'a config that begins the same': [row(command=DAEMON.replace('config.json', 'config.json.old'))],
            'two rows of the PID': [row(), row(command='bhyve: rocky (bhyve)', jid=0)],
            'an age that is no number': [row(age='-')],
            'an age below zero': [row(age='-4000')],
            'a user that is no number': [row(uid='root')],
            'no row': [], 'an empty command': [row(command='')],
            'begun three seconds before': [row(age=4003)], 'begun three seconds after': [row(age=3997)]}
        for tool in ('nfs7-serve.sh', 'canary-watch.sh'):
            for what, rows in cases.items():
                with self.subTest(tool=tool, what=what):
                    self.assertEqual(self.ask(tool, rows), '')

    def test_a_pid_or_a_since_that_is_no_number(self):
        for tool in ('nfs7-serve.sh', 'canary-watch.sh'):
            for pid in ('', '0', '1', '-1', '00000', '777 778', '777\n778', '7777777777777', '-777', '$$', '*'):
                with self.subTest(tool=tool, pid=pid):
                    self.assertEqual(self.ask(tool, [self.row(pid=0, command='[kernel]', jid=0), self.row()], pid=pid), '')
            for since in ('', '\n', '-', '-1000\n', '1000 1000\n', '1000\n1000\n', '1e3\n', '9' * 20 + '\n'):
                with self.subTest(tool=tool, since=since):
                    self.assertEqual(self.ask(tool, [self.row()], since=since), '')

    def test_the_supervisor(self):
        """777 is the supervisor, 888 its daemon."""
        sup, tool = self.row(jid=0, command='daemon: homelabfs[888] (daemon)'), 'nfs7-serve.sh'
        kid = lambda **kw: self.row(**dict(dict(pid=888, ppid=777, age=20), **kw))
        self.assertEqual(self.ask(tool, [sup, kid()], child='888'), 'kill -USR1 777\n')
        for what, rows in {'its daemon has another parent': [sup, kid(ppid=1)], 'its daemon is on the host': [sup, kid(jid=0)],
                           'its daemon is another program': [sup, kid(command='bhyve: rocky (bhyve)')], 'no daemon': [sup],
                           'it is in a jail': [self.row(command='daemon'), kid()], 'it began later': [self.row(jid=0, age=20, command='daemon'), kid()],
                           'two daemons of that PID': [sup, kid(), kid(ppid=1)]}.items():
            with self.subTest(what):
                self.assertEqual(self.ask(tool, rows, child='888'), '')
        for child in ('0', '1', '888 1', 'x'):
            self.assertEqual(self.ask(tool, [sup, kid()], child=child), '')


class Slow(tw.Played):
    def test_a_host_that_is_slow(self):
        """Y5: the host swaps, which is just when the canary must end, and ps takes 5 s. The time since boot is read before it,
        so the daemon seems to have begun 5 s earlier: no proof, in all 12 tries."""
        ps = (self.bin / 'ps').read_text()
        slow = '''case "$*" in *jid=*) echo $(($(/bin/cat "$FAKE/clock") + 5)) >"$FAKE/clock" ;; esac\n'''
        self.program(self.bin / 'ps', ps.replace('#!/bin/sh\n', '#!/bin/sh\n' + slow, 1))
        (self.fake / 'fail-refused').touch()
        self.swap(int(2 * 1024 * 1024 * 0.8))
        self.watch(100)
        self.assertEqual({k for k, _ in self.kills()}, {'-USR1 %d' % tw.PID}, self.log())


class Status(tw.Played):
    def guard(self):
        out = self.act('status').stdout
        return re.search(r'(?m)^GUARD (.*)$', out).group(1)

    def test_an_end_that_was_not_made(self):
        """Y6: `ended` is written before the first try, and `not-ended` after the last: the canary runs, and nobody needs to guard it?"""
        (self.w / 'ended').write_text('2026-12-24T00:30:10Z host: swap\n')
        (self.w / 'not-ended').write_text('2026-12-24T00:32:10Z the volume could not be ended\n')
        self.assertNotIn('none needed', self.guard())

    def test_a_dead_man_that_hangs_and_no_watcher(self):
        """Y6: it has held its lock for 2000 s, and the heartbeat is as old: it does not guard."""
        (self.vol / 'lock').mkdir()
        (self.vol / 'lock/pid').write_text((self.vol / 'deadman.pid').read_text())
        (self.vol / 'lock/since').write_text('%d\n' % (tw.START - 2000))
        (self.vol / 'heartbeat').write_text('%d\n' % (tw.START - 2000))
        self.assertIn('nobody', self.guard())


class Serve(tw.Real):
    """The real nfs7-serve.sh, its dead-man at 6 s. The author's tests are not run again."""

    def setUp(self):
        real = shutil.which('mkdir', path='/usr/bin:/bin')
        mkdir = """%s "$@" || exit 1
case "$*" in */lock) ! /bin/rm "$FAKE/term-once" 2>/dev/null || { echo $PPID >"$FAKE/termed"; kill -TERM $PPID; } ;; esac""" % real
        with mock.patch.object(tw.nt, 'SERVE_FAKES', dict(tw.nt.SERVE_FAKES, mkdir=mkdir)):
            super().setUp()
        ps = self.r.bin / 'ps'
        ps.write_text(ps.read_text().replace('#!/bin/sh\n', '''#!/bin/sh
case "$*" in *etimes=*)
	[ ! -e "$FAKE/ps-down" ] || exit 1
	! /bin/rm "$FAKE/ps-once" 2>/dev/null || exit 1 ;;
esac
case "$*" in "-o etimes= -p "*) ! /bin/rm "$FAKE/since-once" 2>/dev/null || exit 1 ;; esac
''', 1))

    def call(self, action, *args):
        return self.r.run(action, '--run', RUN, '--name', NAME, '--apply', *args)

    def beat(self):
        self.assertEqual(self.call('heartbeat').returncode, 0)

    def watchdog(self):
        f = self.rundir / 'watchdog.log'
        return f.read_text() if f.exists() else ''

    def test_kill9_has_the_proof_too(self):
        """Y1: guestgate-f3.sh, on top of nfs7-serve.sh on f3, sends SIGKILL to the PID of server.pid after `alive` alone: no start,
        no jail, no user. The canary's plan names it for F1. Here ps says that the process is on the host, in no jail."""
        self.beat()
        head, main = self.r.text.rstrip('\n').rsplit('\n', 1)
        self.assertEqual(main, 'main "$@"')
        (self.r.fake / 'ps-jid').write_text('0\n')
        pid = int((self.vol / 'life-1/server.pid').read_text())
        p = subprocess.run([*tw.SH, '-s', '--', 'kill9', '--run', RUN, '--name', NAME, '--apply'], input=head + '\n' + (HERE / 'guestgate-f3.sh').read_text(),
                           env=self.env, capture_output=True, text=True, timeout=60)
        self.assertTrue(tw.alive(pid), p.stdout + p.stderr)

    def test_a_signal_while_the_lock_is_made(self):
        """Y7: SIGTERM (or a lost ssh session's SIGHUP) during `mkdir lock`: the trap runs when mkdir is done and before LOCKED=1.
        The lock stays without a PID, which nobody ever removes: every action and the dead-man are shut out."""
        dead_man = int((self.vol / 'deadman.pid').read_text())
        (self.r.fake / 'term-once').touch()
        until = time.time() + 10
        while tw.alive(dead_man) and time.time() < until:
            time.sleep(0.02)
        self.assertEqual((self.r.fake / 'termed').read_text(), '%d\n' % dead_man)
        self.assertFalse(tw.alive(dead_man))
        self.assertFalse((self.vol / 'lock').exists(), 'its PID file: %s' % (self.vol / 'lock/pid').exists())

    def test_the_way_without_a_fault(self):
        self.beat()
        self.assertIsNotNone(self.failed_within(tw.DEADMAN + 4))
        self.assertNotIn('QUIT', self.log())

    def test_the_dead_man_when_ps_gives_no_answer_for_a_moment(self):
        """Y2: it marks the lifetime as fired, then the proof fails, for SIGUSR1 and for SIGQUIT. It never tries again: the last
        guard is gone, and the volume goes on."""
        self.beat()
        (self.r.fake / 'ps-down').touch()
        # With the cure (the author, vk5): the mark deadman.fired now means "SIGUSR1 was sent", so it is not there
        # while the proof fails; the dead-man's own line in watchdog.log says that it tried and asks again.
        fired, said, until = self.vol / 'life-1/deadman.fired', lambda: 'NO SIGUSR1 was sent' in self.watchdog(), time.time() + tw.DEADMAN + 5
        while not said() and time.time() < until:
            time.sleep(0.05)
        self.assertTrue(said())
        self.assertFalse(fired.exists())
        time.sleep(1.5)
        (self.r.fake / 'ps-down').unlink()
        self.assertIsNotNone(self.failed_within(tw.DEADMAN + 6))

    def test_the_dead_man_when_ps_fails_once(self):
        """Y2: only the proof for SIGUSR1 fails. A refused `fail` is taken for a daemon that hangs: SIGQUIT to a healthy one, and refuse-all."""
        self.beat()
        (self.r.fake / 'ps-once').touch()
        time.sleep(tw.DEADMAN + 3)
        self.assertFalse((self.r.fake / 'ps-once').exists())
        self.assertNotIn('QUIT', self.log())

    def test_a_restart_whose_start_could_not_be_written_down(self):
        """Y3: the new daemon is ready, and the one reading for server.since fails. `stop --restart` takes that for a daemon that did
        not start and launches refuse-all over it: `current` leaves the living daemon, and no tool finds it."""
        (self.r.fake / 'since-once').touch()
        p = self.call('stop', '--pin', 'clear', '--restart')
        self.assertFalse((self.r.fake / 'since-once').exists())
        second = int((self.vol / 'life-2/server.pid').read_text())
        self.assertFalse(tw.alive(second) and (self.vol / 'current').read_text() != '2\n', p.stdout + p.stderr)

    def test_a_start_whose_start_could_not_be_written_down(self):
        """Y3: `start` fails, the daemon runs without a dead-man, and `stop` refuses it for good."""
        self.assertEqual(self.call('stop', '--pin', 'clear').returncode, 0)
        time.sleep(1)
        (self.r.fake / 'since-once').touch()
        self.call('start')
        self.assertFalse((self.r.fake / 'since-once').exists())
        p = self.call('stop', '--pin', 'clear')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)

    def test_a_lifetime_s_directory_that_was_left(self):
        """Y4: at the edge of the quota `mkdir life-2` passes and its `mode` cannot be written: `launch` gives up and leaves the
        directory. With room again every later launch wants life-2 too, finds it there and gives up: no server ever."""
        os.kill(int((self.vol / 'deadman.pid').read_text()), signal.SIGTERM)
        os.kill(int((self.vol / 'life-1/server.pid').read_text()), signal.SIGKILL)
        time.sleep(1)
        shutil.rmtree(self.vol / 'lock', True)
        (self.r.fake / 'port').unlink()  # the killed fake daemon's listener
        (self.vol / 'heartbeat').write_text('5\n')

        def no_bytes():
            signal.signal(signal.SIGXFSZ, signal.SIG_IGN)
            resource.setrlimit(resource.RLIMIT_FSIZE, (0, 0))
        p = subprocess.Popen([*tw.SH, str(self.rundir / 'bin/nfs7-serve.sh'), 'deadman', '--run', RUN, '--name', NAME, '--apply'],
                             env=self.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, preexec_fn=no_bytes)
        time.sleep(3)
        p.terminate()
        p.wait()
        (self.vol / 'deadman.pid').unlink(missing_ok=True)
        self.assertEqual((self.vol / 'current').read_text(), '1\n')
        q = self.call('start')
        self.assertEqual(q.returncode, 0, q.stdout + q.stderr)


for _name in [n for n in dir(tw.Real) if n.startswith('test_')]:
    setattr(Serve, _name, None)


if __name__ == '__main__':
    unittest.main()
