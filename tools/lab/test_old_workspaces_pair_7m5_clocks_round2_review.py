#!/usr/bin/env python3
"""Independent review of 7m5 J2 follow-up 08f910db: FreeBSD offsets at both ends of writes.

The judge is asked only of copies of the recorded r3 and r4 evidence. No pair is driven.
A common shift of both writes endpoints hid an early EIO at 9511680f; this look asks whether
the preceding room reading is an independent bound. What the judge still misses is marked
expectedFailure. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_old_workspaces_pair_7m5_clocks_round2_review.py' -v
"""
from pathlib import Path
import re
import shutil
import tempfile
import unittest

import old_workspaces_judge as verdict

RESULTS = Path(__file__).resolve().parent.parent.parent / 'docs/lab/results'
RUNS = {r: RESULTS / ('20261226-old-workspaces-pair-' + r) for r in ('r3', 'r4')}


def reads(d, name, key):
    return int(re.search(r'^READ %s (\d+)$' % key, (d / name).read_text(), re.M)[1])


def shift_reads(path, keys, move):
    text = path.read_text()
    path.write_text(re.sub(r'^READ (%s) (\d+)$' % keys, lambda m: 'READ %s %d' % (m[1], int(m[2]) + move), text, flags=re.M))


def shift_rocky_write_end(path, move):
    text = path.read_text()
    path.write_text(re.sub(r'^(\d+ rocky write 0 \d+ )(\d+)$', lambda m: m[1] + str(int(m[2]) + move), text, flags=re.M))


class Clocks(unittest.TestCase):
    """r4, with FreeBSD writes endpoints moved together so an early EIO looks timely."""

    def copy_run(self, run='r4'):
        to = Path(tempfile.mkdtemp(prefix='hfs-7m5-r2-')) / 'e'
        self.addCleanup(shutil.rmtree, to.parent, ignore_errors=True)
        shutil.copytree(RUNS[run], to)
        return to

    def judged(self, d):
        return verdict.judge(d)[0]

    def hide_early_eio(self, d, shift=10, room_end=0):
        """Move both writes endpoints, leave killed, and put Rocky's return on the early cut."""
        if room_end:
            shift_reads(d / 'room.txt', 'step_ended', room_end)
        shift_reads(d / 'writes.txt', 'step_began|writes_seen|step_ended', shift)
        cut_move = -(7 + shift)
        shift_reads(d / 'rocky-write.txt', 'cut', cut_move)
        shift_rocky_write_end(d / 'turns.txt', cut_move)
        return d

    def test_recorded_runs_still_pass(self):
        for run, src in RUNS.items():
            with self.subTest(run):
                self.assertEqual(verdict.judge(src)[0], [])

    def test_writes_endpoints_alone_no_longer_hide_an_early_eio(self):
        """The 9511680f hole: both writes endpoints +10 s, killed unmoved, cut 14 s before the kill."""
        d = self.hide_early_eio(self.copy_run())
        self.assertLess(reads(d, 'rocky-write.txt', 'cut'), reads(d, 'writes.txt', 'killed') - 5)
        got = self.judged(d)
        self.assertNotEqual(got, [])
        self.assertRegex(' '.join(got), 'FreeBSD clock disagrees with the end of room')

    def test_room_disagreement_of_six_seconds_fails(self):
        d = self.hide_early_eio(self.copy_run(), shift=6)
        self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock disagrees with the end of room')

    def test_room_end_alone_must_agree_with_writes(self):
        d = self.copy_run()
        shift_reads(d / 'room.txt', 'step_ended', 6)
        self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock disagrees with the end of room')

    def test_one_writes_endpoint_still_fails(self):
        d = self.copy_run()
        shift_reads(d / 'writes.txt', 'step_ended', 6)
        self.assertRegex(' '.join(self.judged(d)), 'clock offset changed')

    def test_margin_of_five_seconds_against_room_still_passes_r4(self):
        d = self.copy_run()
        shift_reads(d / 'room.txt', 'step_ended', -5)
        self.assertEqual(self.judged(d), [])

    @unittest.expectedFailure
    def test_open_room_end_moved_with_writes_endpoints_hides_an_early_eio(self):
        """Room's last reading is the new bound. Move it with the writes endpoints and the early EIO passes again."""
        d = self.hide_early_eio(self.copy_run(), shift=10, room_end=10)
        self.assertEqual(reads(d, 'writes.txt', 'killed'), reads(RUNS['r4'], 'writes.txt', 'killed'))
        self.assertLess(reads(d, 'rocky-write.txt', 'cut'), reads(d, 'writes.txt', 'killed') - 5)
        self.assertNotEqual(self.judged(d), [])


if __name__ == '__main__':
    unittest.main()
