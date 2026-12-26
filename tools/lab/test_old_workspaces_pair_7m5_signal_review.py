#!/usr/bin/env python3
"""Independent look at 7m5 J2 be07b751: bind the signal and live CPU samples.

The judge is asked only of copies of the recorded r3 and r4 evidence. No pair is driven.
The previous look (51fd557b) showed two hides on be783cc7: READ killed moved back, and
all six FreeBSD endpoints moved together. This look asks whether those hides now fail,
and whether a 6 s disagreement of the signal, the live samples or the return still fails.
Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_old_workspaces_pair_7m5_signal_review.py' -v
"""
from pathlib import Path
import re
import shutil
import tempfile
import unittest

import old_workspaces_judge as verdict

RESULTS = Path(__file__).resolve().parent.parent.parent / 'docs/lab/results'
RUNS = {r: RESULTS / ('20261226-old-workspaces-pair-' + r) for r in ('r3', 'r4')}
LIVE = {'r3': '9085', 'r4': '8324'}


def reads(d, name, key):
    return int(re.search(r'^READ %s (\d+)$' % key, (d / name).read_text(), re.M)[1])


def shift_reads(path, keys, move):
    text = path.read_text()
    path.write_text(re.sub(r'^READ (%s) (\d+)$' % keys,
                           lambda m: 'READ %s %d' % (m[1], int(m[2]) + move), text, flags=re.M))


def shift_cpu(path, move):
    path.write_text(re.sub(r'(?m)^CPU (\d+)', lambda m: 'CPU %d' % (int(m[1]) + move), path.read_text()))


def shift_rocky_write_end(path, move):
    path.write_text(re.sub(r'^(\d+ rocky write 0 \d+ )(\d+)$',
                           lambda m: m[1] + str(int(m[2]) + move), path.read_text(), flags=re.M))


def delay_after_rocky_write(d, delta):
    """Keep Rocky writing beside writes, and keep later turns after a longer FreeBSD return."""
    lines = []
    for line in (d / 'turns.txt').read_text().splitlines():
        words = line.split()
        n = int(words[0])
        if words[1] == 'freebsd' and words[2] == 'writes':
            words[5] = str(int(words[5]) + delta)
            line = ' '.join(words)
        elif n > 33:
            words[4] = str(int(words[4]) + delta)
            words[5] = str(int(words[5]) + delta)
            line = ' '.join(words)
        lines.append(line)
    (d / 'turns.txt').write_text('\n'.join(lines) + '\n')


class SignalAndSamples(unittest.TestCase):
    """r3 and r4, with the kill, the live samples or the return moved on their own."""

    def copy_run(self, run='r4'):
        to = Path(tempfile.mkdtemp(prefix='hfs-7m5-signal-')) / 'e'
        shutil.copytree(RUNS[run], to)
        return to

    def judged(self, d):
        return verdict.judge(d)[0]

    def hide_early_eio(self, d, cut_move, extra_reads=()):
        for name, keys, move in extra_reads:
            shift_reads(d / name, keys, move)
        shift_reads(d / 'rocky-write.txt', 'cut', cut_move)
        shift_rocky_write_end(d / 'turns.txt', cut_move)
        return d

    def test_recorded_runs_still_pass(self):
        for run, src in RUNS.items():
            with self.subTest(run):
                self.assertEqual(verdict.judge(src)[0], [])

    def test_killed_moved_back_no_longer_hides_an_early_eio(self):
        """51fd557b: READ killed 11 s back made an EIO 7 s before the original kill look timely."""
        for run in RUNS:
            with self.subTest(run):
                d = self.copy_run(run)
                orig = reads(d, 'writes.txt', 'killed')
                self.hide_early_eio(d, -10, (('writes.txt', 'killed', -11),))
                self.assertLess(reads(d, 'rocky-write.txt', 'cut'), orig - 5)
                self.assertEqual(reads(d, 'writes.txt', 'killed'), orig - 11)
                self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_six_endpoints_moved_together_no_longer_hide_an_early_eio(self):
        """51fd557b: begin, room and writes endpoints +11 s, killed left, early EIO."""
        for run in RUNS:
            with self.subTest(run):
                d = self.copy_run(run)
                orig = reads(d, 'writes.txt', 'killed')
                extra = (('begin.txt', 'step_began|asked|launched|served|looked|step_ended', 11),
                         ('room.txt', 'step_began|step_ended', 11),
                         ('writes.txt', 'step_began|writes_seen|step_ended', 11))
                self.hide_early_eio(d, -18, extra)
                self.assertEqual(reads(d, 'writes.txt', 'killed'), orig)
                self.assertLess(reads(d, 'rocky-write.txt', 'cut'), orig - 5)
                self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_killed_six_seconds_back_fails_even_with_an_honest_eio(self):
        for run in RUNS:
            with self.subTest(run):
                d = self.copy_run(run)
                shift_reads(d / 'writes.txt', 'killed', -6)
                self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_killed_five_seconds_back_still_fits_the_margin(self):
        d = self.copy_run()
        shift_reads(d / 'writes.txt', 'killed', -5)
        self.assertEqual(self.judged(d), [])

    def test_live_cpu_samples_six_seconds_ahead_fail(self):
        for run in RUNS:
            with self.subTest(run):
                d = self.copy_run(run)
                shift_cpu(d / 'writes.txt', 6)
                self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_last_live_sample_six_seconds_late_fails(self):
        d = self.copy_run()
        path = d / 'writes.txt'
        stamp = reads(d, 'writes.txt', 'killed')
        path.write_text(path.read_text().replace(
            'CPU %d pid %s' % (stamp, LIVE['r4']),
            'CPU %d pid %s' % (stamp + 6, LIVE['r4']), 1))
        self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_blanking_the_first_six_live_samples_fails(self):
        d = self.copy_run()
        lines = (d / 'writes.txt').read_text().splitlines()
        seen = 0
        for i, line in enumerate(lines):
            if re.match(r'^CPU \d+ pid %s ' % LIVE['r4'], line):
                lines[i] = re.sub(r'pid %s age \d+ time \S+' % LIVE['r4'],
                                  'pid - age - time -', line)
                seen += 1
                if seen == 6:
                    break
        (d / 'writes.txt').write_text('\n'.join(lines) + '\n')
        self.assertEqual(seen, 6)
        self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_blanking_the_first_five_live_samples_still_fits_the_margin(self):
        d = self.copy_run()
        lines = (d / 'writes.txt').read_text().splitlines()
        seen = 0
        for i, line in enumerate(lines):
            if re.match(r'^CPU \d+ pid %s ' % LIVE['r4'], line):
                lines[i] = re.sub(r'pid %s age \d+ time \S+' % LIVE['r4'],
                                  'pid - age - time -', line)
                seen += 1
                if seen == 5:
                    break
        (d / 'writes.txt').write_text('\n'.join(lines) + '\n')
        self.assertEqual(seen, 5)
        self.assertEqual(self.judged(d), [])

    def test_no_live_cpu_samples_fail_closed(self):
        d = self.copy_run()
        path = d / 'writes.txt'
        path.write_text('\n'.join(line for line in path.read_text().splitlines()
                                  if not line.startswith('CPU ')) + '\n')
        self.assertRegex(' '.join(self.judged(d)), 'no ordered CPU readings')

    def test_unordered_live_cpu_samples_fail_closed(self):
        d = self.copy_run()
        lines = (d / 'writes.txt').read_text().splitlines()
        idx = [i for i, line in enumerate(lines) if line.startswith('CPU ')]
        a, b = idx[3], idx[15]
        ta, tb = lines[a].split()[1], lines[b].split()[1]
        lines[a] = lines[a].replace('CPU ' + ta, 'CPU ' + tb, 1)
        lines[b] = lines[b].replace('CPU ' + tb, 'CPU ' + ta, 1)
        (d / 'writes.txt').write_text('\n'.join(lines) + '\n')
        self.assertRegex(' '.join(self.judged(d)), 'no ordered CPU readings')

    def test_return_six_seconds_after_the_signal_fails(self):
        d = self.copy_run()
        shift_reads(d / 'writes.txt', 'step_ended', 6)
        delay_after_rocky_write(d, 6)
        self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_return_five_seconds_after_the_signal_still_fits_the_margin(self):
        d = self.copy_run()
        shift_reads(d / 'writes.txt', 'step_ended', 5)
        delay_after_rocky_write(d, 5)
        self.assertEqual(self.judged(d), [])

    def test_writes_clocks_moved_with_samples_still_need_begin_and_room(self):
        d = self.copy_run()
        shift_reads(d / 'writes.txt', 'step_began|writes_seen|killed|step_ended', 6)
        shift_cpu(d / 'writes.txt', 6)
        self.assertRegex(' '.join(self.judged(d)), 'FreeBSD clock')

    def test_honest_early_eio_still_fails_without_a_clock_move(self):
        d = self.copy_run()
        self.hide_early_eio(d, -9)
        self.assertLess(reads(d, 'rocky-write.txt', 'cut'), reads(d, 'writes.txt', 'killed') - 5)
        self.assertRegex(' '.join(self.judged(d)), 'not what ended the writes')


if __name__ == '__main__':
    unittest.main()
