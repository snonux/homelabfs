"""Offline tests of restart_pair_total.py: several runs of K2 judged together (task 8m5).

    python3 -B -m unittest discover -s tools/lab -p 'test_restart_pair_total.py' -v
"""
from pathlib import Path
import contextlib
import io
import re
import shutil
import tempfile
import unittest

import restart_pair_inside as inside
import restart_pair_total as total
import test_restart_pair_inside as author  # not its classes by name: unittest would run them here once more
from test_restart_pair import RUN


class Together(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        """A good run whose 40 kills hit each kind, and one that ended by plan after 12, as an emulated pair does."""
        cls.t = Path(tempfile.mkdtemp(prefix='hfs-restart-total-'))
        cls.addClassCleanup(shutil.rmtree, cls.t)
        cls.long = author.run_of(cls)
        cls.short = author.run_of(cls, starts=lambda n: 61 if n == 12 else 3)
        assert (cls.long.go(), cls.short.go()) == (0, 3), cls.long.said + cls.short.said

    def named(self, run, n, *edits):
        """A copy of the run's evidence as run rN, with (file, pattern, new) put into it."""
        to = Path(tempfile.mkdtemp(dir=self.t)) / 'e'
        shutil.copytree(run.evidence, to)
        for path in to.iterdir():
            path.write_text(path.read_text().replace(RUN, RUN.rsplit('-', 1)[0] + '-r%d' % n))
        for name, pattern, new in edits:
            changed = re.sub(pattern, new, (to / name).read_text(), flags=re.M)
            self.assertNotEqual(changed, (to / name).read_text(), 'the edit changes nothing')
            (to / name).write_text(changed)
        return str(to)

    def ask(self, *directories):
        out = io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            status = total.main(list(directories))
        return status, out.getvalue()

    def test_runs_that_have_too_few_each(self):
        other = author.run_of(type(self), starts=lambda n: 61 if n == 11 else 3)
        other.go()
        two = [self.named(self.short, 1), self.named(other, 2)]
        self.assertEqual(self.ask(two[0])[0], 3)
        status, said = self.ask(*two)
        self.assertEqual(status, 0, said)
        self.assertIn('2 runs, 23 kills', said)
        self.assertIn('| mkdir | PASS | 23 | 23 | - |', said)
        self.assertIn('| fsync | PASS | 23 | nobody can tell | - |', said)

    def test_a_pass_of_one_run_is_not_enough(self):
        """The judge says PASS for a kind with one kill inside; 19 are still too few here, and 20 are not."""
        calls = sorted(self.long.evidence.glob('*.calls'))
        for hit, want in ((19, 3), (20, 0)):
            with self.subTest(hit=hit):
                # The others: the call was not sent before the kill was over, so no kill came inside it.
                e = self.named(self.long, 1, *((p.name, r'^(AGAIN fsync \S+ \S+ \S+ \S+) \S+', r'\1 answered') for p in calls[hit:]))
                self.assertEqual(total.verdict.judge(e)['k2 fsync'][0], 'PASS')
                status, said = self.ask(e)
                self.assertEqual(status, want, said)
                self.assertIn('| fsync | %s | %d |' % ('PASS' if hit == 20 else 'NOT SHOWN', hit), said)

    def test_none_carried_out_says_nothing(self):
        run = author.run_of(type(self), carried=('excl', 'mkdir', 'rm'))
        run.go()
        self.assertRegex(self.ask(str(run.evidence))[1], r'\| mv \| NOT SHOWN \| 40 \| 0 \|')

    def test_a_fail_stays_one_whatever_the_others_say(self):
        call = sorted(self.short.evidence.glob('*.calls'))[3].name
        bad = self.named(self.short, 2, (call, r'^(AGAIN excl .*) 0 yes', r'\1 17 half'))
        status, said = self.ask(self.named(self.long, 1), bad)
        self.assertEqual(status, 1, said)
        self.assertRegex(said, r'\| excl \| FAIL \| \d+ \| \d+ \| \S+-r2 \|')
        self.assertIn('| mkdir | PASS |', said)

    def test_a_run_that_stopped_is_a_fail_of_every_kind(self):
        stopped = author.run_of(type(self), fault={'k2-017-strike': lambda lines: (1, lines)})
        self.assertEqual(stopped.go(), 1)
        status, said = self.ask(self.named(self.long, 1), self.named(stopped, 2))
        self.assertEqual(status, 1)
        self.assertEqual(said.count('| FAIL |'), len(inside.KINDS), said)

    def test_a_run_beside_them_that_was_not_named(self):
        for n, run in ((1, self.long), (2, self.short), (3, self.short)):
            shutil.copytree(self.named(run, n), self.t / 'beside' / str(n))
        (self.t / 'beside/none').mkdir()
        self.assertRegex(self.ask(str(self.t / 'beside/1'), str(self.t / 'beside/2'))[1], r'LEFT OUT, .*: \S+-r3\n')
        self.assertNotIn('LEFT OUT', self.ask(self.named(self.long, 1))[1])

    def test_what_does_not_fit_together(self):
        one = self.named(self.long, 1)
        for other, why in ((self.named(self.short, 1), 'a run is there twice'),
                           (self.named(self.short, 2, ('plan.txt', '^commit .*', 'commit other')), 'more than one program'),
                           (self.named(self.short, 2, ('plan.txt', '^homelabfs.freebsd .*', 'homelabfs.freebsd 0')), 'more than one program'),
                           (self.named(self.short, 2, ('plan.txt', '^steps .*', 'steps m5')), 'not k2 alone'),
                           (str(self.t / 'nothing'), 'no plan.txt')):
            with self.subTest(why=why):
                status, said = self.ask(one, other)
                self.assertEqual(status, 2)
                self.assertIn(why, said)
        self.assertEqual(self.ask()[0], 2)
        self.assertEqual(self.ask('--help')[0], 2)


if __name__ == '__main__':
    unittest.main()
