#!/usr/bin/env python3
"""Independent review of task 7m5 J2 at 9511680f: both VM clocks at both ends of writes.

The judge is asked of r4's raw files, edited by hand, and of writes_time alone.
No pair driver, no VM. What the judge still misses is marked expectedFailure.
Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_old_workspaces_pair_j2_review.py' -v
"""
from pathlib import Path
from types import SimpleNamespace
import re
import shutil
import tempfile
import unittest

import old_workspaces_judge as verdict

R4 = Path(__file__).resolve().parent.parent.parent / 'docs/lab/results/20261226-old-workspaces-pair-r4'
R3 = Path(__file__).resolve().parent.parent.parent / 'docs/lab/results/20261226-old-workspaces-pair-r3'
LATER_ROCKY = ('rocky-check-written.txt', 'rocky-reread-written.txt', 'rocky-check-clean-5.txt',
               'rocky-reread-clean-5.txt', 'rocky-unstage.txt')


def add_read(d, name, key, delta):
    path = d / name
    text, n = re.subn(r'^READ %s (\d+)$' % key, lambda m: 'READ %s %d' % (key, int(m.group(1)) + delta),
                      path.read_text(), flags=re.M)
    if n < 1:
        raise AssertionError('%s has no READ %s' % (name, key))
    path.write_text(text)


def add_turn(d, n, began=0, ended=0):
    path = d / 'turns.txt'
    lines = path.read_text().splitlines()
    words = lines[n - 1].split()
    if int(words[0]) != n:
        raise AssertionError(words)
    words[4], words[5] = str(int(words[4]) + began), str(int(words[5]) + ended)
    lines[n - 1] = ' '.join(words)
    path.write_text('\n'.join(lines) + '\n')


def shift_later_turns(d, after, delta):
    path = d / 'turns.txt'
    lines = []
    for line in path.read_text().splitlines():
        words = line.split()
        if int(words[0]) > after:
            words[4], words[5] = str(int(words[4]) + delta), str(int(words[5]) + delta)
            line = ' '.join(words)
        lines.append(line)
    path.write_text('\n'.join(lines) + '\n')


def isolated(eio, lag=(0.0, 0.0), end_lag=0.0, first=-85.0, at=1798000000.0):
    """writes_time alone. lag is (FreeBSD, Rocky) seconds after the laptop turn began."""
    kill = at + 95
    step = verdict.Step('writes', 'READ step_began %d\nREAD writes_seen %d\nREAD killed %d\nREAD step_ended %d\n' %
                        (at + lag[0], kill + first + 5, kill, kill + 3 + end_lag))
    text = 'READ clock %d\nREAD first %d\nREAD cut %d\n' % (at + lag[1], kill + first, kill + eio)
    turns = [['32', 'freebsd', 'writes', '0', str(int(at)), str(int(kill + 3))],
             ['33', 'rocky', 'write', '0', str(int(at)), str(int(kill + eio))]]
    return list(verdict.writes_time(SimpleNamespace(old=False, steps={'writes': step}, turns=turns, text=lambda name: text)))


class ClockEnds(unittest.TestCase):
    """r4 edited at the ends of writes, and writes_time with delayed readings."""

    def copy(self, src=R4):
        to = Path(tempfile.mkdtemp(prefix='hfs-j2-')) / 'e'
        self.addCleanup(shutil.rmtree, to.parent, ignore_errors=True)
        shutil.copytree(src, to)
        return to

    def judged(self, edit, src=R4):
        to = self.copy(src)
        edit(to)
        return verdict.judge(to)[0]

    def test_r3_and_r4_still_pass(self):
        for src in (R3, R4):
            with self.subTest(src.name):
                self.assertEqual(verdict.judge(src)[0], [])

    def test_a_finding_needs_the_new_clock_rules(self):
        """These four edits passed the judge at 10ba2d00. A do-nothing judge would still pass them."""
        def rocky_step(d):
            add_read(d, 'rocky-write.txt', 'cut', -5)
            for name in LATER_ROCKY:
                add_read(d, name, 'clock', 20)

        def freebsd_end(d):
            add_read(d, 'writes.txt', 'step_ended', 6)

        def rocky_end(d):
            add_read(d, 'rocky-write.txt', 'cut', 6)

        def next_check(d):
            add_read(d, 'rocky-check-written.txt', 'clock', 6)

        for name, edit, says in (
                ('rocky step stays', rocky_step, 'next Rocky clock'),
                ('freebsd end +6', freebsd_end, 'freebsd clock offset changed by 6'),
                ('rocky cut +6', rocky_end, 'rocky clock offset changed by 6'),
                ('next check +6', next_check, 'next Rocky clock')):
            with self.subTest(name):
                got = self.judged(edit)
                self.assertTrue(got, name)
                self.assertRegex(' '.join(got), says)

    def test_margin_of_five_seconds_at_each_end(self):
        self.assertEqual(self.judged(lambda d: add_read(d, 'writes.txt', 'step_ended', 5)), [])
        self.assertEqual(self.judged(lambda d: add_read(d, 'rocky-write.txt', 'cut', 5)), [])
        self.assertRegex(' '.join(self.judged(lambda d: add_read(d, 'writes.txt', 'step_ended', 6))), 'clock')
        self.assertRegex(' '.join(self.judged(lambda d: add_read(d, 'rocky-write.txt', 'cut', 6))), 'clock')

    def test_slow_connection_at_one_end_fails_a_good_run(self):
        """Fail closed: a late first or last reading is a FAIL, even when the EIO is the kill's."""
        self.assertRegex(' '.join(isolated(3, lag=(10.0, 0.0))), 'freebsd clock offset changed')
        self.assertRegex(' '.join(isolated(3, lag=(0.0, 0.0), end_lag=10.0)), 'freebsd clock offset changed')
        self.assertNotEqual(isolated(3, lag=(0.0, 9.0)), [])

        def rocky_return(d):
            add_turn(d, 33, ended=6)
            shift_later_turns(d, 33, 6)

        self.assertRegex(' '.join(self.judged(rocky_return)), 'rocky clock offset changed by -6')

    def test_slow_freebsd_start_no_longer_hides_an_early_error(self):
        """H1: a first reading 10 s late made an EIO 14 s before the kill look timely. The end shows it."""
        self.assertNotEqual(isolated(-14, lag=(10.0, 0.0)), [])
        self.assertEqual(isolated(3), [])
        self.assertRegex(' '.join(isolated(-14)), 'not what ended the writes')

    def test_rocky_step_that_reverts_is_seen_at_cut(self):
        got = self.judged(lambda d: add_read(d, 'rocky-write.txt', 'cut', 20))
        self.assertRegex(' '.join(got), 'rocky clock offset changed by 20')

    def test_steady_offset_and_a_long_client_wait_still_pass(self):
        def steady(d):
            for key in ('clock', 'first', 'cut'):
                add_read(d, 'rocky-write.txt', key, 20)
            for name in LATER_ROCKY:
                add_read(d, name, 'clock', 20)

        def waited(d):
            add_read(d, 'rocky-write.txt', 'cut', 25)
            add_turn(d, 33, ended=25)
            shift_later_turns(d, 33, 25)
            for name in LATER_ROCKY:
                add_read(d, name, 'clock', 25)
            for step in ('written', 'clean-5', 'end'):
                path = d / (step + '.txt')
                path.write_text(re.sub(
                    r'^READ (step_began|step_ended|asked|launched|served|killed|looked) (\d+)$',
                    lambda m: 'READ %s %d' % (m.group(1), int(m.group(2)) + 25),
                    path.read_text(), flags=re.M))

        self.assertEqual(self.judged(steady), [])
        self.assertEqual(self.judged(waited), [])

    def test_r4_next_check_already_uses_one_second_of_the_margin(self):
        """r4's check-written clock is 1 s after its turn began; write began with 0. +4 s still agrees, +5 s does not."""
        self.assertEqual(self.judged(lambda d: add_read(d, 'rocky-check-written.txt', 'clock', 4)), [])
        self.assertRegex(' '.join(self.judged(lambda d: add_read(d, 'rocky-check-written.txt', 'clock', 5))),
                         'next Rocky clock')

    @unittest.expectedFailure
    def test_open_both_freebsd_ends_late_hide_an_early_error(self):
        """Both ends 10 s late agree with each other. killed stays. An EIO 14 s before the kill still PASSes."""
        def edit(d):
            for key in ('step_began', 'writes_seen', 'step_ended'):
                add_read(d, 'writes.txt', key, 10)
            add_read(d, 'rocky-write.txt', 'cut', -17)
            add_turn(d, 33, ended=-17)
        self.assertNotEqual(self.judged(edit), [])


if __name__ == '__main__':
    unittest.main()
