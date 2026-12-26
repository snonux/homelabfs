"""Review 5 of tk5 (REVIEW-tk5-watcher.md): the driver over the REAL nfs7-serve.sh (with guestgate-f3.sh) and
the REAL canary-watch.sh, where the author's tests play both. No host. Real here: the driver, both tools, the
dead-man, every signal and its proof, real PIDs. Fake: homelabfs, daemon(8), jls, zfs, swapinfo, sysctl
(test_nfs7_tools, test_canary_watch) and the jail. Times are short; the driver's texts are the shipped ones.

A test of a finding asserts what is WANTED and is marked open_finding (expectedFailure) while the finding is open: when it is
cured, unittest says "unexpected success" and the mark goes.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_review_seam.py' -v
"""
import os
import shutil
import signal
import subprocess
import time
import unittest

import nfs7_jailmodel as model
import test_canary_steps as cs
import test_canary_watch as tw
import test_canary_watchsteps as ws
import test_nfs7_tools as nt
from test_canary_watchsteps import RUN, RUNDIR, VOL, W

DEADMAN = 12
# With HFS_SHOW=1 an open finding fails and says why.
open_finding = (lambda f: f) if os.environ.get('HFS_SHOW') else unittest.expectedFailure
SERVE_TIMES = (('GRACE_S=10', 'GRACE_S=1'), ('POLL_S=5', 'POLL_S=0.2'), ('DEADMAN_S=120', 'DEADMAN_S=%d' % DEADMAN))
WATCH_TIMES = (('TICK_S=10 ', 'TICK_S=1 '), ('LATE_S=120 ', 'LATE_S=%d ' % DEADMAN), ('ASK_S=30 ', 'ASK_S=5 '), ('FAIL_S=60 ', 'FAIL_S=5 '))
# In the played ssh: the two tools' texts run as f3's sh runs them, below the played root.
REAL = r'''
def real():
    t = text.replace('\nROOT=\n', '\nROOT=%s\n' % root, 1)
    for a, b in SERVE_TIMES if '# nfs7-serve.sh' in head else WATCH_TIMES:
        t = t.replace('\n' + a, '\n' + b, 1)
    env = {'PATH': T + '/realbin:/usr/bin:/bin:/usr/sbin:/sbin', 'FAKE': T + '/realfake', 'LC_ALL': 'C'}
    p = subprocess.run(['sh', '-s', '--'] + words, input=t, text=True, env=env)
    sys.exit(p.returncode)
serve = watch = real
'''


def setUpModule():
    cs.setUpModule()


def in_call(action, what):
    """Text for a played ps: WHAT is done if it is asked by the driver's own call ACTION, whose text comes on stdin (sh -s -- ACTION).
    The tools ask ps through `timeout` and a small shell, so that call is one of the next above it, not always its parent."""
    return '''p=$PPID
for i in 1 2 3 4 5; do
	case "$(tr "\\0" " " </proc/$p/cmdline)" in *"-s -- %s "*) %s; break ;; esac
	p=$(sed "s/.*) . //; s/ .*//" /proc/$p/stat)
	[ "$p" -gt 1 ] || break
done
''' % (action, what)


class Seam(ws.Rig):
    def setUp(self):
        super().setUp()
        play = 'SERVE_TIMES, WATCH_TIMES = %r, %r\n' % (SERVE_TIMES, WATCH_TIMES) + REAL
        text = ws.HOSTS.replace('\ndef own_text():', '\n' + play + '\ndef own_text():', 1)
        self.assertIn('serve = watch = real', text)
        self.prepared()  # with the author's play; from here on the two tools are real
        (self.t / 'bin/ssh').write_text(text)
        self.real()

    def real(self):
        bin_, self.fake = self.t / 'realbin', self.t / 'realfake'
        bin_.mkdir()
        self.fake.mkdir()
        fakes = dict({**nt.COMMON, **nt.SERVE_FAKES}, zfs=tw.ZFS_REAL, sysctl=tw.SYSCTL_REAL, swapinfo=tw.SWAPINFO_REAL)
        for name, body in fakes.items():
            (bin_ / name).write_text(body if body.startswith('#!') else '#!/bin/sh\n' + body + '\n')
            (bin_ / name).chmod(0o755)
        nt.start(self.fake)
        run = self.f3(RUNDIR)
        shutil.rmtree(self.f3(VOL))
        shutil.rmtree(run / 'var', ignore_errors=True)
        model.ready_jail(self.fake, run)
        for name, value in (('used', 1 << 30), ('history', 2500), ('boot', int(time.time()) - 5000), ('swap-kib', 0)):
            (self.fake / name).write_text('%d\n' % value)
        self.nfs()
        binary = run / 'bin/homelabfs'
        binary.write_text(tw.HOMELABFS)
        binary.chmod(0o700)
        for name, times in (('nfs7-serve.sh', SERVE_TIMES), ('canary-watch.sh', WATCH_TIMES)):  # the staged copies: the dead-man and the watcher
            text = (cs.HERE / name).read_text().replace('\nROOT=\n', '\nROOT=%s\n' % (self.t / 'f3root'), 1)
            for a, b in times:
                self.assertIn('\n' + a, text)
                text = text.replace('\n' + a, '\n' + b, 1)
            (run / 'bin' / name).write_text(text)
        self.addCleanup(self.reap)
        p = self.tool('nfs7-serve.sh', 'volume-init', '--bin-sha', cs.sha(binary), '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)

    def nfs(self, serving='true', extra=None):
        """The fake daemon's answer; its hash is the plan's, as watch asks since F3."""
        if extra is None:
            extra = ',"binary_sha256":"%s"' % cs.json.loads((self.e / 'plan.json').read_text())['binary_sha256']
        (self.fake / 'status.json').write_text((tw.NFSSTATUS % (serving, 'false'))[:-1] + extra + '}')

    def tool(self, name, action, *args):
        env = {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % (self.t / 'realbin'), 'FAKE': str(self.fake), 'LC_ALL': 'C'}
        return subprocess.run(['sh', str(self.f3(RUNDIR) / 'bin' / name), action, '--run', RUN, '--name', 'canary', *args], env=env, text=True, capture_output=True, timeout=60)

    def reap(self):
        if self.f3(VOL).is_dir():
            (self.f3(VOL) / 'deadman.stop').write_text('test end\n')
        if self.f3(W).is_dir():
            (self.f3(W) / 'stop').touch()
        pids = (self.fake / 'spawned').read_text().split() if (self.fake / 'spawned').exists() else []
        pids += [p.read_text().strip() for p in self.f3(VOL).glob('life-*/server.pid')]
        for pid in pids:
            for sig in (signal.SIGCONT, signal.SIGTERM):
                try:
                    os.kill(int(pid), sig)
                except (ProcessLookupError, ValueError):
                    pass
        time.sleep(0.3)

    def daemon_pid(self):
        return int((self.f3(VOL) / 'life-1/server.pid').read_text())

    def watcher_pid(self):
        return int((self.f3(W) / 'lock/owner').read_text().split('|')[0])

    def deadman_pid(self):
        return int((self.f3(VOL) / 'deadman.pid').read_text())

    def got(self, *signals):
        f = self.fake / 'homelabfs.log'
        return [l for l in (f.read_text().splitlines() if f.exists() else []) if l.split()[0] in signals]

    def begun(self):
        p = self.act('watch', '--apply')
        self.assertEqual((p.returncode, p.last[:17]), (0, 'RESULT PASS watch'), p.stdout + p.stderr + self.steps_text('watch'))
        return p

    def steps_text(self, d):
        return ''.join('--- %s\n%s' % (f.name, f.read_text(errors='replace')[-1500:]) for f in sorted((self.e / d).glob('*.txt')))

    def until(self, what, seconds, why=''):
        end = time.time() + seconds
        while time.time() < end:
            if what():
                return
            time.sleep(0.05)
        self.fail('not within %s s: %s' % (seconds, why))


class Holds(Seam):
    """What the driver does right with the real tools."""

    def test_watch_look_and_cleanup(self):
        self.begun()
        for pid in (self.daemon_pid(), self.watcher_pid(), self.deadman_pid()):
            self.assertTrue(tw.alive(pid))
        time.sleep(DEADMAN + 2)  # longer than the dead-man's time: the watcher alone keeps the volume
        p = self.act('look')
        self.assertEqual((p.returncode, p.last[:16]), (0, 'RESULT GOOD look'), p.stdout + p.stderr)
        self.assertEqual(self.got('USR1', 'TERM', 'QUIT'), [])
        daemon, watcher = self.daemon_pid(), self.watcher_pid()
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT KEPT cleanup'), p.stdout + p.stderr)
        self.assertFalse(tw.alive(daemon) or tw.alive(watcher))
        self.assertEqual(self.got('USR1', 'TERM', 'QUIT'), ['TERM %d' % daemon])

    def test_a_watcher_that_dies(self):
        """look --apply ends the volume by the real `fail`, one SIGUSR1; without a look the dead-man does it."""
        self.begun()
        os.kill(self.watcher_pid(), signal.SIGKILL)
        p = self.act('look')
        self.assertRegex(p.last, '^RESULT END IT look: the watcher does not run')
        p = self.act('look', '--apply')
        self.assertRegex(p.last, 'The volume was ended', p.stdout)
        time.sleep(DEADMAN + 1)
        self.assertEqual(self.got('USR1'), ['USR1 %d' % self.daemon_pid()] * 2, 'one by look, one by the dead-man; both to the daemon')
        self.assertTrue(tw.alive(self.daemon_pid()))

    def test_the_pid_belongs_to_a_stranger(self):
        """The daemon died and a stranger has its PID: no signal reaches it, by look, unwatch or cleanup."""
        self.begun()
        os.kill(self.daemon_pid(), signal.SIGKILL)
        stranger = subprocess.Popen(['sleep', '300'])
        self.addCleanup(stranger.wait)
        self.addCleanup(stranger.kill)
        (self.f3(VOL) / 'life-1/server.pid').write_text('%d\n' % stranger.pid)
        os.kill(self.watcher_pid(), signal.SIGKILL)
        p = self.act('look', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.act('unwatch', '--apply')
        self.act('cleanup', '--apply')
        self.assertIsNone(stranger.poll())

    def test_the_real_logs_change_by_a_stop_of_nothing(self):
        """What F1 rests on: a second `stop`, with no daemon, writes into the text that `logs` gives."""
        self.begun()
        text = (cs.HERE / 'nfs7-serve.sh').read_text().replace('\nmain "$@"\n', '\n') + (cs.HERE / 'guestgate-f3.sh').read_text()
        env = {'PATH': '%s:/usr/bin:/bin' % (self.t / 'realbin'), 'FAKE': str(self.fake), 'LC_ALL': 'C'}
        logs = []
        for action in (['stop', '--pin', 'clear', '--apply'], ['logs']) * 2:
            p = subprocess.run(['sh', '-s', '--', *action, '--run', RUN, '--name', 'canary'], input=text.replace('\nROOT=\n', '\nROOT=%s\n' % (self.t / 'f3root'), 1),
                               env=env, text=True, capture_output=True, timeout=60)
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
            logs.append(p.stdout)
        self.assertEqual(logs[3].count('intent stop'), logs[1].count('intent stop') + 1)

    def test_a_mount_on_rocky_stops_every_end_but_look(self):
        self.begun()
        self.answer('rocky-pins', 'PIN 4242 nfs /mnt/a\n', 1)
        for action, rc in (('unwatch', 3), ('cleanup', 3)):
            p = self.act(action, '--apply')
            self.assertEqual((p.returncode, 'PINNED' in p.last), (rc, True), p.stdout)
        self.assertEqual(self.got('USR1', 'TERM', 'QUIT'), [])
        self.assertTrue(tw.alive(self.watcher_pid()) and tw.alive(self.daemon_pid()))


class Findings(Seam):
    """Each asserts what is wanted."""

    def test_F0_the_real_watchers_files_come_home(self):
        """watcher/metrics is a directory on f3; the driver fetches it as a file, and then takes nothing at all."""
        self.begun()
        p = self.act('unwatch', '--apply')
        self.assertTrue((self.f3(W) / 'metrics').is_dir() and (self.f3(W) / 'metrics/node.prom').is_file())
        self.assertEqual((p.returncode, (self.e / 'watcher/minutes.jsonl').exists(), (self.e / 'metrics.prom').exists()), (0, True, True), p.stdout)

    def test_F2_a_dead_daemon_is_not_good(self):
        self.begun()
        os.kill(self.daemon_pid(), signal.SIGKILL)
        self.until(lambda: not tw.alive(self.daemon_pid()), 5)
        p = self.act('look')
        self.assertIn('ALIVE no', p.stdout)
        self.assertNotRegex(p.last, '^RESULT GOOD', p.stdout)

    def test_F2_a_volume_that_does_not_serve_is_not_good(self):
        self.begun()
        self.nfs(serving='false')
        p = self.act('look')
        self.assertNotRegex(p.last, '^RESULT GOOD', p.stdout)

    def test_F3_a_status_without_the_binary_is_not_taken(self):
        """The daemon hashes its program in the background after its ready line: the first answer may lack it."""
        self.nfs(extra='')
        self.act('watch', '--apply')
        f = self.e / 'nfs-status.json'
        self.assertFalse(f.exists() and 'binary_sha256' not in f.read_text(), 'taken for good, and the evidence can never pass')
        self.assertFalse(f.exists())
        self.assertIn('result daemon rc=1', self.journal())
        self.assertFalse(tw.alive(self.daemon_pid()), 'no daemon stays without its watcher')

    def test_F3_the_hash_comes_a_little_later_and_another_hash_ends_the_start(self):
        self.nfs(extra='')
        w = subprocess.Popen(['bash', str(self.repo / 'tools/lab/canary-window.sh'), 'watch', '--run', RUN, '--evidence', str(self.e), '--apply'],
                             env=self.env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        self.until(lambda: len(list((self.e / 'watch').glob('*daemon-status*.txt'))) >= 2, 60)
        self.nfs()
        out = w.communicate(timeout=120)[0]
        self.assertEqual(w.returncode, 0, out)
        self.assertIn(cs.sha(self.bin), (self.e / 'nfs-status.json').read_text())
        self.act('cleanup', '--apply')
        self.reap()

    def test_F3_another_program_than_the_plans(self):
        self.nfs(extra=',"binary_sha256":"%s"' % ('a' * 64))
        p = self.act('watch', '--apply')
        self.assertEqual((p.returncode, (self.e / 'nfs-status.json').exists()), (1, False), p.stdout)
        self.assertIn("the daemon runs another program than the plan's", self.steps_text('watch'))
        self.assertFalse(tw.alive(self.daemon_pid()))

    def test_F3_no_answer_of_the_daemon_is_not_taken(self):
        (self.fake / 'status-mute').touch()
        self.act('watch', '--apply')
        f = self.e / 'nfs-status.json'
        self.assertFalse(f.exists() and not f.read_text().strip(), 'an empty line was taken as nfs-status.json')

    def lost_start(self):
        """ssh is lost while start waits for the ready line, and the net stays away: start's shell gets SIGPIPE at its next line."""
        text = (self.t / 'bin/ssh').read_text()
        text = text.replace("    p = subprocess.run(['sh', '-s', '--'] + words, input=t, text=True, env=env)\n", """    if words[0] == 'stop' and os.path.exists(T + '/net-gone'):
        sys.exit(255)
    if words[0] == 'start' and '# nfs7-serve.sh' in head:
        p = subprocess.Popen(['sh', '-s', '--'] + words, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, env=env,
                             preexec_fn=lambda: signal.signal(signal.SIGPIPE, signal.SIG_DFL))
        p.stdin.write(t.encode()); p.stdin.close()
        for line in p.stdout:
            if line.startswith(b'+ lifetime'):
                break
        p.stdout.close()
        p.wait()
        open(T + '/net-gone', 'w').close()
        sys.exit(255)
    p = subprocess.run(['sh', '-s', '--'] + words, input=t, text=True, env=env)
""")
        self.assertIn('net-gone', text)
        (self.t / 'bin/ssh').write_text(text)
        return self.act('watch', '--apply')

    def test_F4_a_start_that_is_lost_leaves_a_dead_man(self):
        p = self.lost_start()
        self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
        self.assertIn('the dead-man ends', p.stdout)  # what the driver says
        self.until(lambda: self.got('serve'), 5)
        self.assertTrue(tw.alive(self.daemon_pid()))
        self.assertTrue((self.f3(VOL) / 'deadman.pid').exists(), 'the daemon serves, and there is no dead-man that could end it')

    def prepare_lock_sample(self):
        """Put mkdir in place before the dead-man's shell caches its path."""
        mkdir = self.t / 'realbin/mkdir'
        self.assertFalse(mkdir.exists())
        staged = self.fake / 'mkdir'
        staged.write_text('''#!/bin/sh
case "$1" in
    */canary/lock)
        if [ -e "$FAKE/sample" ] && [ "$PPID" = "$(cat "${1%/lock}/deadman.pid" 2>/dev/null)" ]; then
            if [ -f "$FAKE/unsigned" ]; then /bin/mkdir "$@" || exit 1; fi
            echo "$PPID" >"$FAKE/at-lock"
            left=300
            while [ -e "$FAKE/sample" ] && [ "$left" -gt 0 ]; do
                /bin/sleep 0.05
                left=$((left - 1))
            done
            if [ "$left" -eq 0 ]; then : >"$FAKE/expired"; fi
            if [ -f "$FAKE/unsigned" ]; then exit 0; fi
        fi ;;
esac
exec /bin/mkdir "$@"
''')
        staged.chmod(0o755)
        staged.rename(mkdir)

    def sample_lock(self, unsigned):
        """Pause the played dead-man before or just after mkdir, before lock_sign."""
        if unsigned:
            (self.fake / 'unsigned').touch()
        sample = self.fake / 'sample'
        sample.touch()
        try:
            mark = self.fake / 'at-lock'
            self.until(lambda: mark.exists() and mark.read_text().strip() == str(self.deadman_pid()), 5, 'dead-man at mkdir')
            self.assertEqual((self.f3(VOL) / 'lock').exists(), unsigned)
            self.assertFalse((self.f3(VOL) / 'lock/pid').exists())
            last = self.act('look').last
            self.assertFalse((self.fake / 'expired').exists())
            return last
        finally:
            sample.unlink()

    def look_after_lost_start(self, unsigned, expected):
        self.prepare_lock_sample()
        p = self.lost_start()
        self.assertRegex(p.stdout, r'Its dead-man runs \(DEADMAN runs PID %d\)' % self.deadman_pid())  # read from the host, not assumed
        (self.t / 'net-gone').unlink()
        self.assertRegex(self.sample_lock(unsigned), expected)
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT KEPT cleanup'), p.stdout + p.stderr)
        self.assertFalse(tw.alive(self.daemon_pid()))

    def test_after_a_lost_start_look_and_cleanup_find_the_way(self):
        # Since F4 the lost start has its dead-man: the watcher is what is missing.
        self.look_after_lost_start(False, '^RESULT END IT look: the watcher does not run')

    def test_look_while_the_deadman_has_not_signed_its_lock(self):
        self.look_after_lost_start(True, r"^RESULT END IT look: nobody guards \(GUARD nobody if this stays: "
                                         r"the watcher does not run, and while the volume's lock is held by PID none "
                                         r"the dead-man cannot look\)")

    def test_F6_one_ps_that_fails_does_not_end_a_healthy_canary(self):
        self.begun()
        real = (self.t / 'realbin/ps').read_text()
        # The first ps of look's own status call gives no answer; the watcher's own do.
        quiet = '#!/bin/sh\n' + in_call('status', '! mkdir "%s/one" 2>/dev/null || exit 1' % self.t)
        (self.t / 'realbin/ps').write_text(real.replace('#!/bin/sh\n', quiet, 1))
        p = self.act('look', '--apply')
        self.assertTrue((self.t / 'one').is_dir())
        self.assertEqual(self.got('USR1'), [], p.last)

    def test_F7_cleanup_does_not_stumble_over_the_watchers_own_question(self):
        self.begun()
        (self.t / 'hoststate/f3/ps').write_text('  %d /bin/sh /%s/bin/nfs7-serve.sh status --run %s --name canary\n' % (self.watcher_pid() + 1, RUNDIR, RUN))
        p = self.act('cleanup', '--apply')
        self.assertNotIn('still runs on f3', p.stdout)

    def test_F7_another_call_of_the_staged_tool_still_stops_cleanup(self):
        """Only its `status` is left out: a `fail` of the watcher that still runs is a call, after three looks."""
        self.begun()
        (self.t / 'hoststate/f3/ps').write_text('  %d /bin/sh /%s/bin/nfs7-serve.sh fail --run %s --name canary --apply\n' % (self.watcher_pid() + 1, RUNDIR, RUN))
        p = self.act('cleanup', '--apply')
        self.assertIn('a call of this run still runs on f3', p.stdout)
        self.assertEqual(len(list((self.e / 'cleanup').glob('*calls-f3.txt'))), 3)
        self.assertTrue(tw.alive(self.watcher_pid()))

    def test_F8_ended_is_not_believed_while_the_daemon_serves(self):
        """The watcher writes `ended` before its first try and is killed there: the volume still serves."""
        self.begun()
        os.kill(self.watcher_pid(), signal.SIGKILL)
        (self.f3(W) / 'ended').write_text('2026-12-25T10:00:00Z the dead-man of the volume is gone\n')
        os.kill(self.deadman_pid(), signal.SIGKILL)
        p = self.act('look', '--apply')
        self.assertIn('ALIVE yes', p.stdout)
        self.assertNotRegex(p.last, '^RESULT ENDED', 'nobody guards a daemon that serves')


class Played(ws.Rig):
    """Findings that need no real tool."""

    def test_F1_the_daemons_log_is_the_same_after_a_clean_unwatch(self):
        """The real `logs` ends with serve.journal's lines, and cleanup's `stop` writes two more, daemon or not."""
        text = (self.t / 'bin/ssh').read_text()
        new = "print('2026-12-25T10:00:01Z ready\\n' + open(rundir + '/serve.journal').read() + 'LOGS END')"
        old = "print('2026-12-25T10:00:01Z ready\\nLOGS END')"
        self.assertIn(old, text)
        (self.t / 'bin/ssh').write_text(text.replace(old, new))
        self.watched()
        self.assertEqual(self.act('unwatch', '--apply').returncode, 0)
        p = self.act('cleanup', '--apply')
        self.assertNotIn('TAKEN TWICE', p.stdout)

    def test_F5_a_closed_run_stays_closed(self):
        """A daemon that never came: cleanup closes the run. look --apply then reopens it."""
        self.prepared()
        self.act('watch', '--apply', kill='start 1 fail')
        self.cleaned()
        log = (self.e / 'driver.log').read_text()
        p = self.act('look', '--apply')
        self.assertEqual((self.journal()[-1], (self.e / 'driver.log').read_text() == log), ('undone', True), p.stdout)

    def test_F5_a_kept_and_closed_run_stays_closed(self):
        self.watched()
        self.kept()
        with (self.e / 'journal').open('a') as f:  # as `kept` closes it at the terminal
            f.write('2026-12-25T12:00:00Z undone\n')
        self.act('unwatch', '--apply')
        self.assertEqual(self.journal()[-1], 'undone')

    def test_F9_look_beside_a_watch_that_is_at_work(self):
        """A look --apply between the daemon's start and the watcher's: the canary that just begins is ended."""
        self.prepared()
        ssh = (self.t / 'bin/ssh').read_text()
        (self.t / 'bin/ssh').write_text(ssh.replace("lock = os.environ['HOME']", "if key == 'watch-start':\n    open(T + '/at-start', 'w').close()\n    while not os.path.exists(T + '/go-on'):\n        time.sleep(0.05)\nlock = os.environ['HOME']", 1))
        w = subprocess.Popen(['bash', str(self.repo / 'tools/lab/canary-window.sh'), 'watch', '--run', RUN, '--evidence', str(self.e), '--apply'],
                             env=self.env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        for _ in range(600):
            if (self.t / 'at-start').exists():
                break
            time.sleep(0.05)
        p = self.do('look', '--apply')
        (self.t / 'go-on').touch()
        out = w.communicate(timeout=120)[0]
        self.assertFalse(self.f3(VOL + '/failed').exists(), p.stdout + out)
        self.assertRegex(p.stdout, r'RESULT END IT look: the watcher does not run .*Nothing was done: a watch of this run is under way \(pid \d+\)')
        self.assertNotIn('intent end-volume', self.journal())
        # Another holder does not stop it: nobody else would end this volume.
        self.status(GUARD='nobody: the watcher does not run and no dead-man is seen: end the canary by hand', WATCHER='no')
        with self.lock.open() as f:
            cs.fcntl.flock(f, cs.fcntl.LOCK_EX)
            p = self.do('look', '--apply')
        self.assertRegex(p.stdout, r'another driver holds \S+ \(.*\): look acts without it')
        self.assertEqual(('intent end-volume' in self.journal(), self.f3(VOL + '/failed').exists()), (True, True), p.stdout)

    def test_F10_watch_starts_nothing_while_another_run_owes(self):
        self.prepared()
        self.lock.write_text(self.lock.read_text() + 'owes a cleanup: canary-20261201-r1, log %s/journal\n' % (self.t / 'ev/20261201-canary-r1'))
        p = self.act('watch', '--apply')
        self.assertEqual((p.returncode, p.changing), (2, []), p.stdout)
        self.assertIn('another run owes its end (the lines above): watch starts nothing', p.stderr)

    def test_F10_watch_reads_swap_and_rocky_again(self):
        """prepare may be long ago: B9 and B10 must be true again before a daemon starts."""
        self.prepared()
        self.save('prepared')
        for key, old, new, said in (('f3', '== swap\nDevice', '== swap\nNo swap', 'B10 NOT TRUE'), ('rocky-iormesh', 'iormesh-check: clean', 'iormesh-check: NOT clean', 'B9 NOT TRUE')):
            with self.subTest(said):
                self.back('prepared')
                self.change(key, old, new)
                p = self.act('watch', '--apply')
                self.assertEqual((p.returncode, p.changing), (1, []), p.stdout)
                self.assertIn(said, p.stdout)
                self.assertRegex(p.last, '^RESULT STOP watch: a point is not true .*no daemon was started')
                self.assertFalse(ws.Rig.serving(self)[0] or 'intent daemon' in self.journal())
                self.good(key)
                self.assertEqual(self.act('watch', '--apply').returncode, 0)  # nothing was begun: watch may run when the point is true

    def test_F11_a_cut_start_of_the_watcher_is_not_known(self):
        self.prepared()
        p = self.act('watch', '--apply', kill='watch-start 1 lost')
        self.assertIn('not-known watcher', '\n'.join(self.journal()), p.last)
        self.assertEqual((p.returncode, p.changing[-1], self.serving()[0]), (4, 'stop', False), p.stdout)  # and the daemon is stopped all the same


if __name__ == '__main__':
    unittest.main()
