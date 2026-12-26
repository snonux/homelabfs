"""Independent review of vk5-gaps at f00adbc1 and vk5-gaps-look at 162acb8f: the cures of A1 to A6. No host.

    python3 -B -m unittest discover -s tools/lab -p 'test_vk5_gaps_review.py' -v

A test marked expectedFailure is a gap; its number (B1, B2, ...) is the condition's in REVIEW-vk5.md, "vk5-gaps".
The author's tests are not run again.
"""
from pathlib import Path
import os
import re
import signal
import subprocess
import sys
import time
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import test_canary_watch as tw  # noqa: E402
import test_canary_watch_review5 as fifth  # noqa: E402

gap = unittest.expectedFailure
RUN, NAME = tw.RUN, tw.NAME


def setUpModule():
    fifth.setUpModule()


class Cures(tw.Real):
    """The real nfs7-serve.sh, its dead-man at 6 s and a look each 0.2 s."""

    def setUp(self):
        super().setUp()
        self.daemon = int((self.vol / 'life-1/server.pid').read_text())
        self.addCleanup(self.let_go)

    def let_go(self):
        """Every ps that still hangs ends."""
        (self.r.fake / 'ps-hangs').unlink(missing_ok=True)
        for pid in self.hanging():
            os.kill(pid, signal.SIGKILL)

    def call(self, action, *args):
        return self.r.run(action, '--run', RUN, '--name', NAME, '--apply', *args)

    def ps(self, lines):
        """LINES at the head of the fake ps."""
        ps = self.r.bin / 'ps'
        new = self.r.bin / 'ps.new'
        new.write_text(ps.read_text().replace('#!/bin/sh\n', '#!/bin/sh\n' + lines, 1))
        new.chmod(0o755)
        new.replace(ps)

    def hang(self, deaf):
        self.ps('if [ -e "$FAKE/ps-hangs" ]; then %secho $$ >>"$FAKE/hung"; while [ -e "$FAKE/ps-hangs" ]; do /bin/sleep 0.2; done; fi\n'
                % ("trap '' TERM; " if deaf else ''))
        (self.r.fake / 'ps-hangs').touch()

    def hanging(self):
        f = self.r.fake / 'hung'
        return [int(p) for p in (f.read_text().split() if f.exists() else []) if tw.alive(int(p))]

    def full_disk(self):
        """The file for ps's answer can be made and takes no byte; `timeout` is the system's own."""
        for name, body in (('mktemp', 'f=/var/tmp/hfs-ps.full.$$; /bin/ln -s /dev/full "$f" && echo "$f"\n'), ('timeout', 'exec /usr/bin/timeout "$@"\n')):
            (self.r.bin / name).write_text('#!/bin/sh\n' + body)
            (self.r.bin / name).chmod(0o755)

    def no_words(self):
        for name in ('watchdog.log', 'serve.journal'):
            f = self.rundir / name
            if f.is_file():
                f.rename(self.rundir / (name + '.kept'))
            f.mkdir(exist_ok=True)

    def alone(self):
        """The test acts alone: the dead-man goes home."""
        (self.vol / 'deadman.stop').write_text('the test\n')
        time.sleep(1.5)

    # A2

    def test_a_full_disk_still_gives_a_reading(self):
        """A2: also no word can be written (A3), all at once: the last guard sends its signal."""
        self.assertEqual(self.call('heartbeat').returncode, 0)
        self.full_disk()
        p = self.r.run('status', '--run', RUN, '--name', NAME)
        self.assertIn('\nALIVE yes PID %d\n' % self.daemon, p.stdout)
        self.no_words()
        self.assertIsNotNone(self.failed_within(tw.DEADMAN + 6))
        self.assertEqual(list(Path('/var/tmp').glob('hfs-ps.full.*')), [])

    def test_a_full_disk_and_a_ps_that_hangs(self):
        """A2: a ps that takes a signal ends in time there too; that is no reading."""
        self.alone()
        self.full_disk()
        self.hang(deaf=False)
        t0 = time.time()
        p = self.r.run('status', '--run', RUN, '--name', NAME)
        self.assertIn('\nALIVE unknown (no reading)\n', p.stdout)
        self.assertLess(time.time() - t0, 30)
        self.assertEqual(self.hanging(), [])

    @gap
    def test_a_slow_ps_is_still_a_reading(self):
        """B1: on a host that swaps ps takes seconds; the proof takes up to 30 s (SLOW_S; Y5). With 7 s for each ps the dead-man at
        082d7d90 sent its signal; now PS_S = 5 makes each of them no reading, for as long as the host is slow."""
        self.assertEqual(self.call('heartbeat').returncode, 0)
        self.ps('/bin/sleep 7\n')
        self.assertIsNotNone(self.failed_within(tw.DEADMAN + 44))

    @gap
    def test_the_ps_that_hang_do_not_pile_up(self):
        """B2: timeout ends the shell around ps and never ps: each look leaves one or two more, on a host with other people's VMs."""
        (self.vol / 'heartbeat').write_text('0\n')
        self.hang(deaf=False)  # it would end at once if it got a signal
        time.sleep(26)
        self.assertLessEqual(len(self.hanging()), 2)

    # A4

    def refusing(self):
        """A refuse-all lifetime whose server has died; its supervisor is a process of the test."""
        self.assertEqual(self.call('stop', '--pin', 'held', '--then-refuse-all').returncode, 0)
        two = self.vol / 'life-2'
        self.assertEqual((two / 'mode').read_text(), 'refuse-all\n')
        server = int((two / 'server.pid').read_text())
        other = subprocess.Popen(['/bin/sleep', '90'])
        self.addCleanup(other.wait)
        self.addCleanup(other.kill)
        (two / 'supervisor.pid').write_text('%d\n' % other.pid)
        os.kill(server, signal.SIGTERM)
        return other

    def test_when_the_supervisor_is_gone_too(self):
        """A4: while it lives nothing is launched; when it is gone the dead-man launches one, and only one."""
        self.refusing()
        (self.vol / 'heartbeat').write_text('0\n')
        time.sleep(2)
        self.assertEqual((self.vol / 'current').read_text(), '2\n')
        (self.vol / 'life-2/supervisor.pid').write_text('99999999\n')
        until = time.time() + 10
        while time.time() < until and (self.vol / 'current').read_text() == '2\n':
            time.sleep(0.1)
        time.sleep(2)
        self.assertEqual((self.vol / 'current').read_text(), '3\n')

    def test_a_supervisor_pid_that_another_process_has_now(self):
        """A4's price: any process with that PID keeps the lifetime from "gone". Nothing is started, nothing is signalled."""
        other = self.refusing()
        self.alone()
        for args in (('start',), ('stop', '--pin', 'clear'), ('fail',), ('hung',)):
            with self.subTest(args=args):
                p = self.call(*args)
                self.assertNotEqual(p.returncode, 0)
                self.assertRegex(p.stdout + p.stderr, 'not known')
                self.assertIsNone(other.poll())
        self.assertEqual((self.vol / 'current').read_text(), '2\n')

    # A1

    def test_cleanup_over_a_daemon_that_was_not_read(self):
        """A1: "unknown" is no "no lifetime runs" for cleanup either: the volume stays."""
        os.kill(int((self.vol / 'deadman.pid').read_text()), signal.SIGKILL)
        (self.vol / 'PASSED').touch()
        self.ps('case "$*" in *command=*) exit 1 ;; esac\n')
        p = self.call('cleanup', '--pin', 'clear')
        self.assertTrue(tw.alive(self.daemon))
        self.assertTrue(self.vol.is_dir(), p.stdout + p.stderr)
        self.assertIn('nothing is removed', p.stderr)


for _name in [n for n in dir(tw.Real) if n.startswith('test_')]:
    setattr(Cures, _name, None)


class Look(fifth.Look):
    """A5: `ALIVE unknown` between other answers. y, n, u: what each status says, in turn; the last one stays."""

    def answers(self, turns):
        ssh = self.t / 'bin/ssh'
        old = "print('ALIVE yes PID 419910\\nRSS 20000' if alive else 'ALIVE no\\nRSS -')"
        text = ssh.read_text()
        self.assertIn(old, text)
        left = self.t / 'turns'
        ssh.write_text(text.replace(old, '''turns = open(%r).read()
        open(%r, 'w').write(turns[1:] or turns)
        print({'y': 'ALIVE yes PID 419910\\nRSS 20000', 'n': 'ALIVE no\\nRSS -', 'u': 'ALIVE unknown (no reading)\\nRSS -'}[turns[0]])''' % (str(left), str(left))))
        left.write_text(turns)

    def test_a_silence_between_other_answers(self):
        """A silence is no vote: it neither ends the canary nor makes one `no` two; two real `no` still count."""
        self.watched()
        self.answers('y')
        for turns, last in (('uuy', '^RESULT GOOD look'), ('unu', '^RESULT NOT KNOWN look'), ('nuu', '^RESULT NOT KNOWN look'), ('unn', '^RESULT (?!GOOD|NOT KNOWN)')):
            with self.subTest(turns=turns):
                (self.t / 'turns').write_text(turns)
                p = self.act('look', '--apply')
                self.assertRegex(p.last, last, p.stdout)
                if turns != 'unn':
                    self.assertEqual(p.changing, [], p.stdout)


for _name in [n for n in dir(fifth.Look) if n.startswith('test_')]:
    setattr(Look, _name, None)


class VmScript(unittest.TestCase):
    """canary-alive-vm.sh, on this machine behind a uname that says FreeBSD. A mutant of the tool must not pass its checks."""

    MUTANTS = {
        'a ps that ended with 1 is an answer': ('-p "$pid${al_k:+,$al_k},$$" 2>/dev/null) || return 1', '-p "$pid${al_k:+,$al_k},$$" 2>/dev/null) || true', 'a-ps-that-ends-with-1-is-no-gone'),
        'the supervisor is not asked': ("!d && !u && !v && n <= 1", "!d && !u && n <= 1", 'a-supervisor-that-lives-is-no-gone'),
        'a word ends the dead-man': ('2>/dev/null || [ "$ACTION" = deadman ]', '2>/dev/null', 'a-word-never-ends-the-dead-man'),
    }

    def test_it_sees_a_tool_without_the_cure(self):
        tw.need_sh(self)
        tmp = Path(tw.tempfile.mkdtemp(prefix='vk5-gaps-vm-', dir='/var/tmp'))
        self.addCleanup(tw.shutil.rmtree, tmp, True)
        (tmp / 'uname').write_text('#!/bin/sh\ncase "$*" in -s) echo FreeBSD ;; *) echo fake ;; esac\n')
        (tmp / 'uname').chmod(0o755)
        text = (HERE / 'nfs7-serve.sh').read_text()
        runs = {}
        for i, (name, (old, new, red)) in enumerate(self.MUTANTS.items()):
            self.assertIn(old, text)
            tool = tmp / ('serve-%d.sh' % i)
            tool.write_text(text.replace(old, new))
            (tmp / ('t%d' % i)).mkdir()
            runs[name] = (red, subprocess.Popen([*tw.SH, str(HERE / 'canary-alive-vm.sh'), str(tool)], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                                                env={'PATH': '%s:/usr/sbin:/usr/bin:/sbin:/bin' % tmp, 'TMPDIR': str(tmp / ('t%d' % i))}))
        for name, (red, p) in runs.items():
            out = p.communicate(timeout=200)[0]
            left = re.search(r'files in (/var/tmp/canary-alive-vm\.\w+) ', out)
            if left:
                self.addCleanup(tw.shutil.rmtree, left[1], True)
            with self.subTest(mutant=name):
                self.assertRegex(out, r'(?m)^not ok %s\b' % red)


if __name__ == '__main__':
    unittest.main()
