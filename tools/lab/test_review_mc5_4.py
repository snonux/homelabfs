"""Fourth review of mc5: attacks on the run on a pair of VMs (docs/lab/Restart-pair.md, at ad19bf3f).

Each test says what should be so. Those with "was red" were red at ad19bf3f: they are the findings of
REVIEW-mc5-4.md (branch mc5-review-4), and are cured since. The driver, the judge, Rocky's writers and the
FreeBSD script are the real ones; the VMs are those that test_restart_pair.py plays. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_review_mc5_4.py' -v
"""
from pathlib import Path
from unittest import mock
import contextlib
import io
import re
import shutil
import tempfile
import unittest

import restart_pair_judge as verdict
import test_restart_pair as author

RUN = author.RUN
drive, rocky = author.drive, author.rocky


def labels(step, action):
    return [t.label for t in verdict.plan([step]) if t.action == action]


class Judge(unittest.TestCase):
    """Forged and cut evidence of a run that was good."""

    @classmethod
    def setUpClass(cls):
        cls.run_ = author.Run(cls)
        cls.status = cls.run_.go()

    def setUp(self):
        self.assertEqual(self.status, 0, self.run_.said)
        self.e = Path(tempfile.mkdtemp(prefix='hfs-review-mc5-4-')) / 'e'
        self.addCleanup(shutil.rmtree, self.e.parent)
        shutil.copytree(self.run_.evidence, self.e)

    def verdict(self, step):
        return verdict.judge(self.e)[step]

    def test_a_step_of_another_run_is_no_evidence(self):
        """(Was red.) All of M4 and M5 come from an older run of another program: nothing in a file names its run."""
        with mock.patch.object(author, 'RUN', 'restart-pair-20260101-r9'):
            old = author.Run(type(self))
            self.assertEqual(old.go(), 0, old.said)
        for step in ('m4', 'm5'):
            for f in old.evidence.glob(step + '-*.txt'):
                shutil.copy(f, self.e / f.name)
        self.assertEqual({s: self.verdict(s)[0] for s in ('m4', 'm5')}, {'m4': 'FAIL', 'm5': 'FAIL'})

    def test_one_round_copied_twenty_times_is_not_twenty_rounds(self):
        # Was red.
        for action in ('kill', 'umount', 'hup'):
            first, *others = labels('m4', action)
            text = (self.e / (first + '.txt')).read_text()
            for label in others:
                (self.e / (label + '.txt')).write_text(text.replace(first, label))
        found = self.verdict('m4')
        self.assertEqual(found[0], 'FAIL', '21 restarts with the same PIDs and the same times: %s' % (found,))

    def test_a_killed_json_without_a_verdict_is_not_gone(self):
        # Was red.
        path = self.e / (labels('m2', 'hup')[0] + '.txt')
        text = path.read_text()
        for left in ('{}', 'null', '{"spent":true}'):
            path.write_text(text.replace('KILLED none', 'KILLED ' + left))
            with self.subTest(left=left):
                self.assertEqual(self.verdict('m2')[0], 'FAIL')

    def test_a_cut_file_never_passes(self):
        """Whatever a file is cut to: at every line of every file of M2, M5 and M8."""
        for step in ('m2', 'm5', 'm8'):
            for path in sorted(self.e.glob(step + '-*.txt')):
                text = path.read_text()
                lines = text.splitlines(True)
                for n in range(len(lines)):
                    path.write_text(''.join(lines[:n]))
                    self.assertEqual(self.verdict(step)[0], 'FAIL', '%s cut to %d lines' % (path.name, n))
                path.write_text(text)

    def test_two_steps_that_change_places_never_pass(self):
        """Each file of M2 gets the text of another one of M2, its last line included."""
        paths = sorted(self.e.glob('m2-*.txt'))
        texts = [p.read_text() for p in paths]
        for i, path in enumerate(paths):
            for j, text in enumerate(texts):
                if text != texts[i]:
                    path.write_text(text)
                    self.assertEqual(self.verdict('m2')[0], 'FAIL', '%s has the text of %s' % (path.name, paths[j].name))
            path.write_text(texts[i])


class Driver(unittest.TestCase):
    def test_rocky_whose_clock_does_not_answer_agrees_with_nobody(self):
        """(Was red.) From the start the run is refused; if it falls silent later, the run stops. One silent look of three is no number."""
        for silent, status, clocks in ((range(99), 2, None), (range(3, 99), 1, 'm2 nan\n'), ((0, 1, 3, 5, 6, 7), 0, 'm2 0.00\nend 0.00\n')):
            with self.subTest(silent=silent):
                r, looks = author.Run(type(self), ('m2',)), iter(range(999))
                answer = r.world.answer
                r.world.answer = lambda who, command, *a, answer=answer, looks=looks, silent=silent: (
                    (255, b'') if who == 'rocky' and '- clock ' in command and next(looks) in silent else answer(who, command, *a))
                self.assertEqual(r.go(), status, r.said)
                path = r.evidence / 'clocks.txt'
                self.assertEqual(path.read_text() if path.exists() else None, clocks)

    def test_freebsd_whose_clock_does_not_answer(self):
        r = author.Run(type(self), ('m2',))
        answer = r.world.answer
        r.world.answer = lambda who, command, *a: (255, b'') if who == 'freebsd' and '-- clock ' in command else answer(who, command, *a)
        self.assertEqual(r.go(), 2, r.said)

    def test_a_run_of_m7_alone_is_no_pass(self):
        # Was red.
        r = author.Run(type(self), ('m7',))
        r.go()
        self.assertNotIn('RESULT PASS', r.said, 'its only verdict is INCONCLUSIVE')

    def test_a_step_that_never_ran_is_not_called_a_fail(self):
        """(Was red.) After a STOP in M2 the table has the same words for M2, which failed, and for M5, which nobody tried."""
        r = author.Run(type(self), ('m2', 'm5'), {'m2-007-kill': author.stops})
        self.assertEqual(r.go(), 1)
        rows = dict(re.findall(r'(?m)^\| (M\w+) \| (.*) \|$', (r.evidence / 'verdict.txt').read_text()))
        self.assertNotEqual(rows['M2'], rows['M5'])

    def test_no_prefix_that_jumps_over_a_lab_host(self):
        # Was red.
        for prefix in ('ssh -J f3 root@pair', 'ssh -oProxyJump=root@f3.lan pair', 'ssh root@hfs-test0', 'ssh -Jf3 root@pair', 'ssh -Jroot@f3:22 pair', 'ssh -W[f3]:22 pair'):
            with self.subTest(prefix=prefix), mock.patch.object(drive.Drive, 'send', side_effect=AssertionError('it was called')):
                out = io.StringIO()
                with contextlib.redirect_stderr(out), contextlib.redirect_stdout(out):
                    status = drive.main(['--run', RUN, '--bin', '/none', '--pool', 'tank', '--freebsd', prefix, '--rocky', 'x', '--facts'])
                self.assertEqual((status, 'is a lab host' in out.getvalue()), (2, True))

    def test_the_evidence_shows_the_load(self):
        """(Was red.) When a limit is broken, a loaded host and a slow product look the same."""
        for path in (author.DRIVE, author.FREEBSD, author.ROCKY):
            with self.subTest(script=path.name):
                self.assertTrue(re.search(r'loadavg|steal', path.read_text()), 'nothing about the load')


class Clock:
    """The time of a VM that only the test moves."""

    def __init__(self):
        self.now = 1000.0

    def time(self):
        return self.now


class Writers(author.Writers):
    """Rocky's writers, with a server that is played. The author's own tests are not run again."""

    def setUp(self):
        super().setUp()
        self.clock = Clock()
        for patch in (mock.patch.object(rocky.time, 'time', self.clock.time), mock.patch.object(rocky.time, 'sleep', self.pass_)):
            patch.start()
            self.addCleanup(patch.stop)

    def pass_(self, seconds):
        self.clock.now += seconds

    def stop(self, name):
        Path(self.p.file(name, 'a', 'stop')).touch()

    def part(self, step, action, name, text):
        turn = next(t for t in verdict.plan([step]) if t.action == action and t.args == (name, 'a'))
        return verdict.Part(turn, text + 'RESULT OK %s %s a\n' % (action, name))

    def test_a_client_that_connects_again_within_the_limit_of_m1_passes_m2(self):
        """(Was red.) The gap is 45 s and Rocky connects 30 s after it: M1 allows 60 s. The rules of the writer
        want a call more than 2 s after the gap, but "finish" lets it end with the call that waited."""
        killed, settled, back = 1010.0, 1055.0, 1085.0
        fsync = rocky.os.fsync

        def slow(fd):
            fsync(fd)
            if self.clock.now >= killed and not Path(self.p.file('m2-sync', 'a', 'stop')).exists():
                self.stop('m2-sync')  # the driver sends "finish" some 11 s after the gap, while this call still waits
                self.clock.now = back
        with mock.patch.object(rocky.os, 'fsync', slow):
            rocky.Writer(self.p, 'm2-sync', 'a').run()
        self.said()
        rocky.summary(self.p, 'm2-sync', 'a', 0)
        p = self.part('m2', 'finish', 'm2-sync', self.said()[1])
        self.assertEqual((list(verdict.wrote(p, [])), list(verdict.waited([p], killed, settled))), ([], []), 'no error, and its call waited')
        self.assertEqual(list(verdict.across([p], killed, settled)), [])

    def test_a_volume_b_that_stands_still_in_the_second_round_of_m6_is_seen(self):
        """(Was red.) Its writer "plain" only fills Rocky's cache: all that waits for the server is close."""
        said = {}
        for name, took in (('m6-plain', 0.1), ('m6-plain-stood', 70.0)):
            def close(fd, took=took, real=rocky.os.close):
                real(fd)
                self.clock.now += took
            real_open = rocky.os.open
            self.clock.now = 1000.0
            self.p = rocky.Pair(RUN)
            self.p.dir += '' if took < 1 else '-2'
            if took > 1:
                Path(self.p.mnt('a')).mkdir(parents=True)

            def opened(path, flags, *a):
                if 'mnt-' in str(path):
                    self.clock.now += 5  # so long nothing is written; then finish
                    self.stop('m6-plain')
                return real_open(path, flags, *a)
            w = rocky.Writer(self.p, 'm6-plain', 'a')
            records = iter([False] * 9)
            with mock.patch.object(rocky.os, 'close', close), mock.patch.object(rocky.os.path, 'exists', lambda _: next(records, True)):
                w.run()
            self.said()
            rocky.summary(self.p, 'm6-plain', 'a', 9)
            said[name] = self.said()[1]
        self.assertNotEqual(*said.values(), 'a close of 70 s leaves no word in the evidence')

    def test_m8_tells_of_errors_before_the_kill_and_of_a_log_with_holes(self):
        """(Was red.) M8 has no "finish", so "verify" is all that is said of its writer."""
        self.write('m8-pulse', 20)
        log = Path(self.p.file('m8-pulse', 'a', 'log'))
        lines = log.read_text().splitlines(True)
        good = self.told('m8-pulse')
        log.write_text(''.join(line.replace(' ok', ' EIO') if 3 < i < 9 else line for i, line in enumerate(lines)))
        errors = self.told('m8-pulse')
        log.write_text(''.join(lines[:3] + lines[17:]))
        holes = self.told('m8-pulse')
        self.assertIn('no line for 14 records', ' '.join(verdict.there(self.part('m8', 'verify', 'm8-pulse', holes))))
        for name, text in (('5 calls got EIO', errors), ('14 records are not in the log', holes)):
            with self.subTest(name=name):
                self.assertNotEqual(re.sub(r'(?m)^READ (records|bytes) .*\n', '', text), re.sub(r'(?m)^READ (records|bytes) .*\n', '', good))

    def told(self, name):
        self.said()
        rocky.verify(self.p, name, 'a')
        return self.said()[1]

    def test_finish_may_be_asked_again(self):
        """(Was red.) The way back says: finish; if it does not end, answer the calls first, and then again."""
        self.write('m2-sync', 5)
        self.stop('m2-sync')  # what the first finish left when its 300 s were over
        try:
            rocky.finish(self.p, 'm2-sync', 'a')
        except OSError as e:
            self.fail('the second finish stops with %r' % e)


class WayBack(author.FreeBSD):
    """What the sheet tells a person to do after a STOP."""

    def begun(self, text):
        d = self.made()
        (d / 'evidence/begin.txt').write_text(text)
        (d / 'log').mkdir()
        (d / 'root').mkdir()
        return d

    def end(self, label='end', **plays):
        d = self.t / 'var/tmp' / ('hfs-' + RUN)
        for v, pid in (('a', 4100001), ('b', 4100002)):
            (d / ('etcd-%s.pid' % v)).write_text('%d\n' % pid)
        did = self.t / 'did'
        self.preamble = 'kill() { echo "$@" >>%s; }\n' % did
        ps = 'for x; do :; done; grep -q "TERM $x" %s 2>/dev/null || echo "$x 1 7 0 /bin/hfs-lab -test.run"' % did
        plays = {'ps': ps, 'jls': 'case "$*" in *path) echo %s ;; *) echo 7 ;; esac' % (d / 'root'), 'pgrep': 'exit 1', 'jail': 'echo jail "$@" >>%s' % did, **plays}
        return self.script('do', RUN, label, 'end', '-', **plays)

    def test_the_end_after_a_good_begin(self):
        self.begun('RESULT OK begin\n')
        self.assertEqual(self.end(), 0, self.said)
        self.assertIn('jail -r hfsmc5pair', (self.t / 'did').read_text())

    def test_the_end_after_a_begin_that_stopped(self):
        """(Was red.) The jail, its devfs and a claim store are there, and the dataset is busy until they are gone."""
        self.begun('RESULT STOP begin: the claim store is not ready\n')
        self.assertEqual(self.end(), 0, self.said)

    def test_the_end_again_after_an_end_that_stopped(self):
        """(Was red.) The driver's own "end" has used the label that the sheet's command has."""
        self.begun('RESULT OK begin\n')
        self.assertEqual(self.end(pgrep='echo 5'), 1, self.said)
        for label in ('end', 'x-end'):  # both claim stores have ended by now, and the jail is empty
            with self.subTest(label=label):
                self.assertEqual(self.end(label), 0, self.said)

    def test_begin_stops_if_the_jail_does_not_see_failmode_wait(self):
        """(Was red.) The sheet: "begin looks from inside the jail and stops if the answer is not wait"."""
        self.begun('')
        (self.t / 'var/tmp' / ('hfs-' + RUN) / 'evidence/begin.txt').unlink()
        self.assertEqual(self.script('begin', RUN, jexec='echo continue', zfs=':', umount=':'), 1, self.said)
        self.assertIn('READ failmode_in_jail continue', self.said)
        self.assertRegex(self.said, r'(?m)^RESULT STOP begin: .*failmode')

    def test_no_tcpdump_is_left_when_nobody_listens_after_a_gap(self):
        # Was red.
        d = self.begun('RESULT OK begin\n')
        did, clock = self.t / 'did', self.t / 'clock'
        (d / 'log/alone-a.log').write_text('')
        (d / 'alone-a.pid').write_text('4100001\n')
        self.preamble = 'kill() { echo "$@" >>%s; }\n' % did
        plays = {'date': 'echo x >>%s; n=$(wc -l <%s); echo $((1000 + 50 * n))' % (clock, clock), 'tcpdump': 'exec sleep 0',
                 'ps': 'test -e %s || echo 4100001 1 7 0 /bin/homelabfs nfs-serve --config /lab-a/config.json' % did, 'sleep': ':',
                 'jls': 'case "$*" in *path) echo %s ;; *) echo 7 ;; esac' % (d / 'root')}
        self.assertEqual(self.script('do', RUN, 'x', 'gap', 'a', '5', **plays), 1, self.said)
        self.assertIn('nobody listens', self.said)
        self.assertEqual(len(did.read_text().splitlines()), 2, 'one signal to the daemon, and one to tcpdump')


# Only what is new here runs: the two classes above take the author's for their setUp and helpers.
for ours, theirs in ((Writers, author.Writers), (WayBack, author.FreeBSD)):
    for name in [n for n in vars(theirs) if n.startswith('test_')]:
        setattr(ours, name, None)
del ours, theirs


if __name__ == '__main__':
    unittest.main()
