#!/usr/bin/env python3
"""Final independent look at 7m5 J2 be783cc7: one 5 s envelope over six FreeBSD readings.

The judge is asked only of copies of the recorded r3 and r4 evidence. No pair is driven.
Prior looks moved writes endpoints, then room's end with them. This look asks whether
begin, room and writes share one margin, and whether the kill itself stays on that clock.
What the judge still misses is marked expectedFailure. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_old_workspaces_pair_7m5_clocks_final_review.py' -v
"""
from pathlib import Path
import re
import shutil
import tempfile
import unittest

import old_workspaces_judge as verdict

RESULTS = Path(__file__).resolve().parent.parent.parent / 'docs/lab/results'
RUNS = {r: RESULTS / ('20261226-old-workspaces-pair-' + r) for r in ('r3', 'r4')}
SIX = (('begin.txt', 'step_began'), ('begin.txt', 'step_ended'),
       ('room.txt', 'step_began'), ('room.txt', 'step_ended'),
       ('writes.txt', 'step_began'), ('writes.txt', 'step_ended'))


def reads(d, name, key):
    return int(re.search(r'^READ %s (\d+)$' % key, (d / name).read_text(), re.M)[1])


def shift_reads(path, keys, move):
    text = path.read_text()
    path.write_text(re.sub(r'^READ (%s) (\d+)$' % keys,
                           lambda m: 'READ %s %d' % (m[1], int(m[2]) + move), text, flags=re.M))


def shift_rocky_write_end(path, move):
    text = path.read_text()
    path.write_text(re.sub(r'^(\d+ rocky write 0 \d+ )(\d+)$',
                           lambda m: m[1] + str(int(m[2]) + move), text, flags=re.M))


def keep_sorted(d, name, key, move):
    """Move one of the six endpoint readings without making that step's times unsorted."""
    if name == 'begin.txt' and key == 'step_began':
        shift_reads(d / name, 'step_began|asked|launched|served|looked', move)
    elif name == 'writes.txt' and key == 'step_began':
        shift_reads(d / name, 'step_began|writes_seen', move)
    elif name == 'writes.txt' and key == 'step_ended' and move < 0:
        shift_reads(d / name, 'killed|step_ended', move)
    else:
        shift_reads(d / name, key, move)


class Envelope(unittest.TestCase):
    """r3 and r4, with one or more of the six FreeBSD endpoint readings moved."""

    def copy_run(self, run='r4'):
        to = Path(tempfile.mkdtemp(prefix='hfs-7m5-final-')) / 'e'
        self.addCleanup(shutil.rmtree, to.parent, ignore_errors=True)
        shutil.copytree(RUNS[run], to)
        return to

    def judged(self, d):
        return verdict.judge(d)[0]

    def hide_early_eio(self, d, shift=10, extra=()):
        """Move writes endpoints, leave killed, put Rocky's return on the early cut."""
        for name, keys in extra:
            shift_reads(d / name, keys, shift)
        shift_reads(d / 'writes.txt', 'step_began|writes_seen|step_ended', shift)
        cut_move = -(7 + shift)
        shift_reads(d / 'rocky-write.txt', 'cut', cut_move)
        shift_rocky_write_end(d / 'turns.txt', cut_move)
        return d

    def test_recorded_runs_still_pass(self):
        for run, src in RUNS.items():
            with self.subTest(run):
                self.assertEqual(verdict.judge(src)[0], [])

    def test_each_of_the_six_readings_is_in_the_envelope(self):
        """A 6 s move of any one of begin, room or writes endpoints must break the shared margin."""
        for run in RUNS:
            for name, key in SIX:
                for move in (6, -6):
                    with self.subTest(run=run, name=name, key=key, move=move):
                        d = self.copy_run(run)
                        keep_sorted(d, name, key, move)
                        self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_five_seconds_on_begin_or_room_start_still_pass(self):
        for name, keys in (('begin.txt', 'step_began|asked|launched|served|looked'),
                           ('room.txt', 'step_began')):
            with self.subTest(name):
                d = self.copy_run()
                shift_reads(d / name, keys, 5)
                self.assertEqual(self.judged(d), [])
                d = self.copy_run()
                shift_reads(d / name, keys, 6)
                self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_spread_across_begin_room_and_writes_fails(self):
        """+3, -3 and +3 on three steps is a 6 s envelope, over the 5 s margin."""
        d = self.copy_run()
        shift_reads(d / 'begin.txt', 'step_began|asked|launched|served|looked', 3)
        shift_reads(d / 'room.txt', 'step_began', -3)
        shift_reads(d / 'writes.txt', 'step_ended', 3)
        self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_begin_still_bounds_room_and_writes_moved_together(self):
        """The last correction: room may no longer vouch for the same shift of writes."""
        d = self.hide_early_eio(self.copy_run(), extra=(('room.txt', 'step_began|step_ended'),))
        self.assertEqual(reads(d, 'writes.txt', 'killed'), reads(RUNS['r4'], 'writes.txt', 'killed'))
        self.assertLess(reads(d, 'rocky-write.txt', 'cut'), reads(d, 'writes.txt', 'killed') - 5)
        self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_honest_early_eio_still_fails(self):
        d = self.copy_run()
        shift_reads(d / 'rocky-write.txt', 'cut', -9)
        shift_rocky_write_end(d / 'turns.txt', -9)
        self.assertLess(reads(d, 'rocky-write.txt', 'cut'), reads(d, 'writes.txt', 'killed') - 5)
        self.assertRegex(' '.join(self.judged(d)), 'not what ended the writes')

    def test_true_common_freebsd_clock_still_rejects_an_early_eio(self):
        d = self.copy_run()
        for step in ('begin', 'full', 'clean-1', 'clean-2', 'clean-3', 'kill', 'clean-4',
                     'snapshot', 'held', 'freed', 'first-kill', 'second-kill', 'room',
                     'writes', 'written', 'clean-5', 'end'):
            shift_reads(d / (step + '.txt'),
                        'step_began|step_ended|asked|launched|served|looked|writes_seen|killed|boot', 10)
        shift_reads(d / 'rocky-write.txt', 'cut', -17)
        shift_rocky_write_end(d / 'turns.txt', -17)
        self.assertRegex(' '.join(self.judged(d)), 'not what ended the writes')

    @unittest.expectedFailure
    def test_open_killed_moved_back_hides_an_early_eio(self):
        """READ killed is not one of the six. Moving it 10 s back makes an EIO 6 s before the kill look timely.
        The CPU line of the same second still shows the daemon alive, and the log still names the original second."""
        d = self.copy_run()
        orig_killed = reads(d, 'writes.txt', 'killed')
        shift_reads(d / 'rocky-write.txt', 'cut', -9)
        shift_rocky_write_end(d / 'turns.txt', -9)
        shift_reads(d / 'writes.txt', 'killed', -10)
        cpu_after = [int(x.split()[1]) for x in (d / 'writes.txt').read_text().splitlines()
                     if x.startswith('CPU ') and int(x.split()[1]) > reads(d, 'writes.txt', 'killed')]
        self.assertTrue(cpu_after)
        self.assertLess(reads(d, 'rocky-write.txt', 'cut'), orig_killed - 5)
        self.assertNotEqual(self.judged(d), [])

    @unittest.expectedFailure
    def test_open_all_six_endpoints_moved_together_hide_an_early_eio(self):
        """The six readings can share a 10 s shift while killed, boot and later steps stay. Early EIO then PASSes."""
        d = self.hide_early_eio(self.copy_run(), extra=(
            ('begin.txt', 'step_began|asked|launched|served|looked|step_ended'),
            ('room.txt', 'step_began|step_ended')))
        self.assertEqual(reads(d, 'writes.txt', 'killed'), reads(RUNS['r4'], 'writes.txt', 'killed'))
        self.assertLess(reads(d, 'rocky-write.txt', 'cut'), reads(d, 'writes.txt', 'killed') - 5)
        self.assertNotEqual(self.judged(d), [])


if __name__ == '__main__':
    unittest.main()
