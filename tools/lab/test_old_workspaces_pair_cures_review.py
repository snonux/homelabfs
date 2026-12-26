#!/usr/bin/env python3
"""Attacks on the cures of G1 and G2, the second look in docs/reviews/20261226-fl5-more.md.

The clocks are played at random with a fixed seed, and Rocky's own `reread` reads files that are really there. No
played run is needed. What the judge does not see at 3d846190 is marked expectedFailure. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_old_workspaces_pair_cures_review.py' -v
"""
from pathlib import Path
from types import SimpleNamespace
import contextlib
import hashlib
import importlib.util
import io
import random
import shutil
import tempfile
import unittest

import old_workspaces_judge as verdict
import test_old_workspaces_pair as author

RUN = 'old-pair-20270105-r1'
_spec = importlib.util.spec_from_file_location('old_workspaces_pair_rocky', author.ROCKY)
rocky = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(rocky)


def times(eio, first=-85.0, lag=(0.3, 0.3), ahead=(0.0, 0.0), drift=(0.0, 0.0), at=1798000000.4, looked=5.0):
    """What the judge says of the times of `writes`. All in true seconds: the error and the first write are `eio` and `first` from the kill. For
    (FreeBSD, Rocky): how long its connection took, how far its clock is ahead, and how much of that it gains until the kill."""
    kill = at + 95
    said = lambda who, t: int(t + ahead[who] + drift[who] * (t - at) / 95)
    step = verdict.Step('writes', 'READ step_began %d\nREAD writes_seen %d\nREAD killed %d\nREAD step_ended %d\n' %
                        (said(0, at + lag[0]), said(0, kill + first + looked), said(0, kill), said(0, kill + 3)))
    text = 'READ clock %d\nREAD first %d\nREAD cut %d\n' % (said(1, at + lag[1]), said(1, kill + first), said(1, kill + eio))
    turns = [['32', 'freebsd', 'writes', '0', str(int(at)), str(int(kill + 3))], ['33', 'rocky', 'write', '0', str(int(at)), str(int(kill + eio))]]
    return list(verdict.writes_time(SimpleNamespace(old=False, steps={'writes': step}, turns=turns, text=lambda name: text)))


class Clocks(unittest.TestCase):
    def setUp(self):
        self.r = random.Random(20261226)

    def played(self):
        """A run of the pair, worse than r1 and r2, whose connections took a second at most: clocks a minute apart, 3 s of slip in this turn between them."""
        between = lambda a, b: self.r.uniform(a, b)
        slip = between(-3, 3)
        part = between(0, 1)
        return {'lag': (between(0, 1), between(0, 1)), 'ahead': (between(-60, 60), between(-60, 60)), 'drift': (slip * part, slip * (part - 1)), 'at': 1798000000 + between(0, 1)}

    def test_a_good_run_never_fails(self):
        for _ in range(20000):
            how, eio, first = self.played(), self.r.uniform(0, 25), self.r.uniform(-90, -80)
            self.assertEqual(times(eio, first, **how), [], (eio, first, how))

    def test_an_error_well_before_the_kill_never_passes(self):
        """5 s are the rule's own, 3 the slip, 1 the connections, 2 the whole seconds of four readings and the turn's."""
        for _ in range(20000):
            how, eio = self.played(), self.r.uniform(-40, -11)
            self.assertRegex(' '.join(times(eio, **how)), 'not what ended the writes', (eio, how))

    def test_too_few_seconds_of_writes_never_pass(self):
        """However early something else made the dataset grow."""
        for _ in range(20000):
            how, first = self.played(), self.r.uniform(-59, -1)
            self.assertRegex(' '.join(times(1, first, looked=first and -85 - first, **how)), 'after the first write', (first, how))

    def test_a_slow_connection_to_rocky_fails_a_good_run(self):
        """The safe side: a FAIL for a person to read, never a PASS."""
        self.assertRegex(' '.join(times(0.5, lag=(0.3, 9))), 'by the clocks')

    def test_open_a_slow_connection_to_freebsd_hides_an_early_error(self):
        """Its first reading comes 10 s after the turn began, so the kill counts as 10 s earlier than it was. The end of the turn shows it."""
        self.assertNotEqual(times(-14, lag=(10.3, 0.3)), [])


class Places(unittest.TestCase):
    """The failed write went into a new file, or over a block, and Rocky's own script reads what a start left there."""

    def data(self, n):
        name, _, size = rocky.place(n)
        return hashlib.shake_128(('%s %s %d' % (RUN, name, n)).encode()).digest(size)

    def volume(self, cut):
        where = Path(tempfile.mkdtemp(prefix='hfs-cures-'))
        self.addCleanup(shutil.rmtree, where, ignore_errors=True)
        p = rocky.Pair(RUN)
        p.mnt, p.wrote = str(where / 'mnt'), str(where / 'written.txt')
        (where / 'mnt').mkdir()
        (where / 'mnt/wblocks').write_bytes(b'')
        lines = []
        for n in range(cut + 1):
            name, offset, size = rocky.place(n)
            lines.append((n, name, offset, size, hashlib.sha256(self.data(n)).hexdigest()))
            if n < cut:
                self.put(p, n)
        Path(p.wrote).write_text(''.join('%d %s %d %d %s\n' % x for x in lines[:-1]))
        return p, (lines[:-1], [lines[-1] + ('EIO',)])

    def put(self, p, n, data=None):
        name, offset, _ = rocky.place(n)
        with open(p.mnt + '/' + name, 'r+b' if name == 'wblocks' else 'wb') as f:
            f.seek(offset)
            f.write(self.data(n) if data is None else data)

    def judged(self, p, wrote, change):
        """What the judge says of two readings, between which change happens."""
        said = {}
        for step, act in (('written', lambda: None), ('clean-5', change)):
            act()
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                rocky.reread(p)
            said['rocky-reread-%s.txt' % step] = out.getvalue()
        return list(verdict.read_again(SimpleNamespace(wrote=wrote, text=said.get)))

    def test_a_new_file(self):
        cut = 160
        self.assertNotEqual(rocky.place(cut)[0], 'wblocks')
        absent, empty, part, whole = None, b'', self.data(cut)[:4096], self.data(cut)
        for first in (absent, empty, part, whole, b'\0' * len(whole)):
            for second in (absent, empty, part, whole):
                with self.subTest(first=first and len(first), second=second and len(second), zeros=first == b'\0' * len(whole)):
                    p, wrote = self.volume(cut)

                    def put(data):
                        Path(p.mnt, rocky.place(cut)[0]).unlink(missing_ok=True)
                        if data is not None:
                            self.put(p, cut, data)
                    put(first)
                    got = self.judged(p, wrote, lambda: put(second))
                    self.assertEqual(not got, first == second != part, got)

    def test_a_block(self):
        cut = 161
        self.assertEqual(rocky.place(cut)[0], 'wblocks')
        before = max(n for n in range(cut) if rocky.place(n) == rocky.place(cut))
        oldest = min(n for n in range(cut) if rocky.place(n) == rocky.place(cut))
        for first in (oldest, before, cut):
            for second in (oldest, before, cut):
                with self.subTest(first=first, second=second):
                    p, wrote = self.volume(cut)
                    self.put(p, cut, self.data(first))
                    got = self.judged(p, wrote, lambda: self.put(p, cut, self.data(second)))
                    self.assertEqual(not got, first == second != oldest, got)

    def test_an_acknowledged_file_beside_it(self):
        """What the new file of the failed write may be, an acknowledged one may not: empty, or not there."""
        for change in (lambda f: f.write_bytes(b''), Path.unlink):
            p, wrote = self.volume(160)
            change(Path(p.mnt, rocky.place(156)[0]))
            self.assertRegex(' '.join(self.judged(p, wrote, lambda: None)), 'written: 1 ACKNOWLEDGED .*clean-5: 1 ACKNOWLEDGED')


if __name__ == '__main__':
    unittest.main()
