#!/usr/bin/env python3
"""The review of the runs r3 and r4 of the local pair (task 7m5, E3): docs/reviews/20261226-fl5-pair-r4.md.

It reads their raw files without the judge's rules, and then breaks r4 where a clock that steps would hide something.
No run is played. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_old_workspaces_pair_r4_review.py' -v
"""
from pathlib import Path
import hashlib
import re
import shutil
import tempfile
import unittest

import old_workspaces_judge as verdict

RESULTS = Path(__file__).resolve().parent.parent.parent / 'docs/lab/results'
RUNS = {r: RESULTS / ('20261226-old-workspaces-pair-' + r) for r in ('r3', 'r4')}


def number(d, name, key):
    return int(re.search(r'^READ %s (\d+)$' % key, (d / name).read_text(), re.M)[1])


def lines(d, name, *kinds):
    return [x.split() for x in (d / name).read_text().splitlines() if x.split(' ', 1)[0] in kinds]


def made(d, name, size, *n):
    """The SHA-256 of the bytes that this run's name makes."""
    run = re.search(r'^run (\S+)$', (d / 'plan.txt').read_text(), re.M)[1]
    return hashlib.sha256(hashlib.shake_128(' '.join([run, name, *n]).encode()).digest(int(size))).hexdigest()


def spaces(d, name, kind):
    return {x[1]: (int(x[7]), int(x[9])) for x in lines(d, name, kind)}


class RawFiles(unittest.TestCase):
    def each(self):
        for run, d in RUNS.items():
            with self.subTest(run):
                yield d

    def test_every_byte(self):
        for d in self.each():
            files = {x[1]: x[2:] for x in lines(d, 'rocky-fill.txt', 'FILE')}
            self.assertEqual([n for n, (size, digest) in files.items() if made(d, n, size) != digest], [])
            checks = sorted(d.glob('rocky-check-*.txt'))
            self.assertEqual(len(checks), 12)
            for check in checks:
                self.assertEqual({x[1]: x[2:] for x in lines(d, check.name, 'FILE')}, files, check.name)
            wrote = lines(d, 'rocky-write.txt', 'WROTE')
            self.assertEqual([x for x in wrote if made(d, x[2], x[4], x[1]) != x[5]], [])
            last = {tuple(x[2:5]): x[5] for x in wrote}
            for name in ('rocky-reread-written.txt', 'rocky-reread-clean-5.txt'):
                back = {tuple(x[1:4]): x[4] for x in lines(d, name, 'BACK')}
                self.assertEqual({k: back.get(k) for k in last}, last, name)

    def test_the_kill_was_in_a_write(self):
        """The failed write's new file is there, and empty: the dead daemon had made its name durable and not its bytes. The error came after the kill."""
        for d in self.each():
            (cut,) = lines(d, 'rocky-write.txt', 'CUT')
            for name in ('rocky-reread-written.txt', 'rocky-reread-clean-5.txt'):
                self.assertIn(['BACK', *cut[2:5], 'unread:length=0'], lines(d, name, 'BACK'))
            self.assertGreaterEqual(number(d, 'rocky-write.txt', 'cut') - number(d, 'writes.txt', 'killed'), 2)

    def test_no_clock_stepped(self):
        """How far each VM's clock is ahead of the laptop's is bounded from both ends of each turn: 0 s, or 1 s of rounding."""
        for d in self.each():
            for turn, name in zip(lines(d, 'turns.txt', *map(str, range(1, 99))), verdict.turn_files()):
                began, ended = int(turn[4]), int(turn[5])
                read = [int(x) for x in re.findall(r'^READ (?:step_began|step_ended|clock|cut) (\d+)$', (d / name).read_text(), re.M)]
                if read:
                    self.assertTrue(read[0] - began in (0, 1) and read[-1] <= ended, (turn, read))
            self.assertEqual(len({number(d, s + '.txt', 'boot') for s in verdict.STEPS}), 1)

    def test_the_dead_workspace_knew_new_objects(self):
        """Question 6 asks the journal for each object that has a directory. The dead daemon had made one, of two files, for each new name,
        also for the one that failed. That its index had committed is not to be read here: checksums go into index.db at each write, so it grows without that."""
        for d in self.each():
            before, after = spaces(d, 'writes.txt', 'BEFORE'), spaces(d, 'writes.txt', 'KILLED')
            (own,) = [w for w in after if after[w] != before[w]]
            made_by_it = {x[2] for x in lines(d, 'rocky-write.txt', 'WROTE', 'CUT')}
            self.assertGreater(len(made_by_it), 500)
            self.assertEqual(after[own][0] - before[own][0], 2 * len(made_by_it))


class Clocks(unittest.TestCase):
    """r4 with an error from before the kill, and a clock that stepped in between, so that it looks like one from the kill."""

    def judged(self, *edits, return_shift=0):
        to = Path(tempfile.mkdtemp(prefix='hfs-r4-')) / 'e'
        self.addCleanup(shutil.rmtree, to.parent, ignore_errors=True)
        shutil.copytree(RUNS['r4'], to)
        if return_shift:
            path = to / 'turns.txt'
            path.write_text(re.sub(r'^(\d+ rocky write 0 \d+ )(\d+)$', lambda m: m[1] + str(int(m[2]) + return_shift), path.read_text(), flags=re.M))
        for names, keys, move in edits:
            for path in sorted(to.glob(names)):
                text = path.read_text()
                path.write_text(re.sub(r'^READ (%s) (\d+)$' % keys, lambda m: 'READ %s %d' % (m[1], int(m[2]) + move), text, flags=re.M))
        return verdict.judge(to)[0]

    def test_the_window(self):
        """The error came 3 s after the kill. The judge would take it from 5 s before the kill on."""
        self.assertEqual(self.judged(('rocky-write.txt', 'cut', -8), return_shift=-8), [])
        self.assertRegex(' '.join(self.judged(('rocky-write.txt', 'cut', -9), return_shift=-9)), 'not what ended the writes')
        self.assertRegex(' '.join(self.judged(('rocky-write.txt', 'cut', -8))), 'clock')

    def test_freebsd_steps_back(self):
        """20 s before the kill is read. The boot time, which moves with the clock, tells it at the next step."""
        later = [(s + '.txt', r'\w+', -20) for s in ('written', 'clean-5', 'end')]
        got = self.judged(('writes.txt', 'killed|step_ended', -20), ('rocky-write.txt', 'cut', -25), *later)
        self.assertRegex(' '.join(got), 'has booted since begin')

    def test_open_rocky_steps_forward(self):
        """A 20 s jump hides an early error at cut, but is visible at the next check."""
        later = [('rocky-%s.txt' % s, 'clock', 20) for s in ('check-written', 'reread-written', 'check-clean-5', 'reread-clean-5', 'unstage')]
        self.assertNotEqual(self.judged(('rocky-write.txt', 'cut', -5), *later), [])

    def test_write_turn_ends(self):
        for name, key in [('writes.txt', 'step_ended'), ('rocky-write.txt', 'cut')]:
            with self.subTest(name):
                self.assertEqual(self.judged((name, key, 5)), [])
                self.assertRegex(' '.join(self.judged((name, key, 6))), 'clock')

    def test_freebsd_endpoints_move_together(self):
        """A common shift at the endpoints hides an early EIO if the kill did not move."""
        got = self.judged(('writes.txt', 'step_began|writes_seen|step_ended', 10),
                          ('rocky-write.txt', 'cut', -17), return_shift=-17)
        self.assertRegex(' '.join(got), 'FreeBSD clock')

    def test_room_moves_with_writes(self):
        """A shifted room cannot vouch for the same shift of both writes endpoints."""
        for shift in (6, 10):
            with self.subTest(shift):
                got = self.judged(('room.txt', 'step_ended', shift),
                                  ('writes.txt', 'step_began|writes_seen|step_ended', shift),
                                  ('rocky-write.txt', 'cut', -7 - shift), return_shift=-7 - shift)
                self.assertRegex(' '.join(got), 'FreeBSD clock')

    def test_steady_clocks(self):
        for d in RUNS.values():
            self.assertEqual(verdict.judge(d)[0], [])

    def test_only_live_samples_of_the_recorded_daemon_bound_the_clock(self):
        for change in (lambda s: re.sub(r'(?m)^(CPU \d+ pid )\d+', r'\g<1>1', s),
                       lambda s: re.sub(r'(?m)^CPU (\d+)', lambda m: 'CPU %d' % (int(m[1]) + 6), s)):
            with tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp) / 'e'
                shutil.copytree(RUNS['r4'], root)
                writes = root / 'writes.txt'
                writes.write_text(change(writes.read_text()))
                self.assertRegex(' '.join(verdict.judge(root)[0]), 'FreeBSD clock')


if __name__ == '__main__':
    unittest.main()
