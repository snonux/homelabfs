"""Fifth look at mc5: attacks on the cures of D1 to D7 of REVIEW-mc5-4.md (at 3c080296).

Two of them, with "Was red", were red there: small holes in the 60 s of a client that comes back late. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_review_mc5_5.py' -v
"""
from pathlib import Path
from unittest import mock
import contextlib
import io
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

import restart_pair_judge as verdict
import test_restart_pair as author

RUN, rocky = author.RUN, author.rocky


def turn(step, action, nth=0):
    return [t for t in verdict.plan([step]) if t.action == action][nth]


class Judge(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.run_ = author.Run(cls)
        cls.status = cls.run_.go()

    def setUp(self):
        self.assertEqual(self.status, 0, self.run_.said)
        self.e = Path(tempfile.mkdtemp(prefix='hfs-review-mc5-5-')) / 'e'
        self.addCleanup(shutil.rmtree, self.e.parent)
        shutil.copytree(self.run_.evidence, self.e)

    def number(self, t, key):
        return float(re.search(r'(?m)^READ %s (\S+)$' % key, (self.e / (t.label + '.txt')).read_text())[1])

    def changed(self, t, pattern, new):
        path = self.e / (t.label + '.txt')
        text, n = re.subn(pattern, new, path.read_text(), count=1, flags=re.M)
        self.assertEqual(n, 1, t.label)
        path.write_text(text)
        return verdict.judge(self.e)[t.label.split('-')[0]]

    def test_a_call_that_waited_too_long(self):
        """M2: 59 s after the gap is a PASS and 61 s is none, whatever else is well."""
        end, t = self.number(turn('m2', 'kill'), 'settled'), turn('m2', 'finish')
        began = end - 3
        self.assertEqual(self.changed(t, r'^SLOW 0 \S+ \S+', 'SLOW 0 %.3f 62.000' % began)[0], 'PASS')
        found = self.changed(t, r'^SLOW 0 \S+ \S+', 'SLOW 0 %.3f 64.000' % began)
        self.assertEqual((found[0], 'came back only 61.0 s after the gap' in ' '.join(found[1])), ('FAIL', True), found)

    def test_a_second_call_that_began_just_before_the_gap_was_seen_to_end(self):
        """(Was red.) The supervisor says up to a second late that it serves. The call that waited comes back in that
        second, and the next one, which begins in it too, hangs for 200 s: only the better of the two counts."""
        end, t = self.number(turn('m2', 'kill'), 'settled'), turn('m2', 'finish')
        found = self.changed(t, r'^SLOW 0 .*$', 'SLOW 0 %.3f 2.300 ok\nSLOW 1 %.3f 200.000 ok' % (end - 3, end - 0.6))
        self.assertEqual(found[0], 'FAIL', found)

    def test_dirty_pages_that_reach_the_server_70_s_after_the_gap(self):
        """(Was red.) M6, second round: nothing but the close of "flood" waits for the server on a. Its 60 s count from
        when it began, and not from the end of the gap."""
        end, t = self.number(turn('m6', 'release', 1), 'settled'), turn('m6', 'finish', 3)
        self.assertEqual(t.args[0], 'm6-flood')
        self.changed(t, r'^READ last \S+$', 'READ last %.3f' % (end + 11))
        found = self.changed(t, r'^READ close \S+$', 'READ close 59.000')
        self.assertEqual(found[0], 'FAIL', found)

    def test_two_rounds_of_m4_that_changed_places(self):
        for action in ('kill', 'umount', 'hup', 'mount'):
            a, b = [self.e / (turn('m4', action, n).label + '.txt') for n in (3, 4)]
            one, two = a.read_text(), b.read_text()
            a.write_text(two.replace(b.stem, a.stem))
            b.write_text(one.replace(a.stem, b.stem))
            with self.subTest(action=action):
                self.assertEqual(verdict.judge(self.e)['m4'][0], 'FAIL')
            a.write_text(one)
            b.write_text(two)

    def test_the_scrubber_takes_nothing_that_the_judge_needs(self):
        """With a volume's UUID, a private address and a home path in the logs, as a real run has them."""
        before = verdict.judge(self.e)
        with open(self.e / (turn('m5', 'up').label + '.txt'), 'r+') as f:
            text = f.read()
            f.seek(0)
            f.write('STATE {"supervisor":"starting","volume_id":"6f1c2d3e-0a1b-4c5d-8e9f-a0b1c2d3e4f5","listen":"10.99.0.1:32049","by":"/home/somebody/x"}\n' + text)
        done = subprocess.run([sys.executable, '-B', str(author.HERE / 'evidence_scrub.py'), str(self.e)], capture_output=True, text=True, check=False)
        self.assertIn(done.returncode, (0, 1), done.stdout + done.stderr)
        self.assertNotIn('6f1c2d3e', (self.e / (turn('m5', 'up').label + '.txt')).read_text(), 'it did clean')
        self.assertEqual(verdict.judge(self.e), before)

    def test_the_scrubber_leaves_every_run_name_and_time(self):
        lines = ['READ run restart-pair-2026%02d%02d-r%d\nREAD at 17%08d.%03d\nm%d 0.%02d\n' % (m, d, (m * d) % 99 + 1, m * d * 260417, m * d, d % 8 + 1, d)
                 for m in range(1, 13) for d in range(1, 32)]
        path = self.e / 'names.txt'
        path.write_text(''.join(lines))
        subprocess.run([sys.executable, '-B', str(author.HERE / 'evidence_scrub.py'), str(self.e)], capture_output=True, check=False)
        self.assertEqual(path.read_text(), ''.join(lines))


class NeverBack(unittest.TestCase):
    def test_finish_stops_after_300_s(self):
        """The writer is in a call that never returns, so nobody writes "done"; also when it is asked again."""
        t = tempfile.mkdtemp(prefix='hfs-review-mc5-5-')
        self.addCleanup(shutil.rmtree, t)
        (Path(t) / 'var/tmp').mkdir(parents=True)
        with contextlib.ExitStack() as stack:
            now = [0.0]
            stack.enter_context(mock.patch.object(rocky, 'ROOT', t))
            stack.enter_context(mock.patch.object(rocky, 'guards', lambda: None))
            stack.enter_context(mock.patch.object(rocky.time, 'monotonic', lambda: now[0]))
            stack.enter_context(mock.patch.object(rocky.time, 'sleep', lambda s: now.__setitem__(0, now[0] + max(s, 5))))
            out = stack.enter_context(contextlib.redirect_stdout(io.StringIO()))
            p = rocky.Pair(RUN)
            rocky.setup(p)
            Path(p.file('m2-sync', 'a', 'log')).write_text('0 1.000 0.010 ok\n')
            for _ in range(2):
                begun = now[0]
                self.assertEqual(rocky.main(['finish', RUN, 'm2-sync', 'a']), 1)
                self.assertTrue(300 < now[0] - begun < 320)
        self.assertEqual(out.getvalue().count('RESULT STOP finish: m2-sync has not ended after 300 s'), 2)


if __name__ == '__main__':
    unittest.main()
