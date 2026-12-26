#!/usr/bin/env python3
"""Attacks of the independent review of task 7m5 (E4, E5, question 6): docs/reviews/20261226-fl5-more.md.

Evidence of two played runs, one of them with a refused start after two kills, is broken by hand. What the judge
did not see at 75477c13, eight gaps that were marked expectedFailure, is mended, and these tests hold it shut. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_old_workspaces_pair_more_review.py' -v
"""
from pathlib import Path
import concurrent.futures
import re
import shutil
import subprocess
import tempfile
import unittest

import old_workspaces_judge as verdict
import old_workspaces_play as play
import test_old_workspaces_pair as author

RESULTS = author.HERE.parent.parent / 'docs/lab/results'


def sub(name, pattern, new):
    """Changes the first line of a file that the pattern finds."""
    def edit(d):
        text = (d / name).read_text()
        changed, count = re.subn(pattern, new, text, count=1, flags=re.M)
        assert count == 1 and changed != text, (name, pattern)
        (d / name).write_text(changed)
    return edit


def number(d, name, key):
    return int(re.search(r'^READ %s (\d+)$' % key, (d / name).read_text(), re.M)[1])


def from_the_kill(key, seconds):
    """Sets a time of Rocky's writes to so many seconds from the kill."""
    return lambda d: sub('rocky-write.txt', r'^READ %s .*' % key, 'READ %s %d' % (key, number(d, 'writes.txt', 'killed') + seconds))(d)


def the_block_goes_back(d):
    """The write that failed went over an older block. `written` reads its bytes there, and `clean-5` the older ones again."""
    path = d / 'rocky-write.txt'
    lines = path.read_text().splitlines()
    wrote = [x.split() for x in lines if x.startswith('WROTE')]
    last = max(i for i, x in enumerate(wrote) if x[2] == 'wblocks')
    cut, n = wrote[last], last
    before = next(x for x in reversed(wrote[:last]) if x[2:5] == cut[2:5])
    new = [x for x in lines if not x.startswith(('WROTE', 'CUT', 'READ cut', 'RESULT'))] + [' '.join(x) for x in wrote[:last]]
    path.write_text('\n'.join(new + ['CUT %s EIO' % ' '.join(cut[1:])] + [x for x in lines if x.startswith('READ cut')] + ['RESULT OK write: %d writes acknowledged' % n, '']))
    places = {tuple(x[2:5]) for x in wrote[:last]}
    for step, digest in (('written', cut[5]), ('clean-5', before[5])):
        back = d / ('rocky-reread-%s.txt' % step)
        kept = [x for x in back.read_text().splitlines() if not x.startswith(('BACK', 'RESULT'))]
        old = [x for x in back.read_text().splitlines() if x.startswith('BACK') and tuple(x.split()[1:4]) in places]
        old = [' '.join(x.split()[:4] + [digest]) if x.split()[1:4] == cut[2:5] else x for x in old]
        back.write_text('\n'.join(kept + old + ['RESULT OK reread: %d places read' % len(places), '']))


# name: (the run, the change, what the judge must say)
SEEN = {
    'the_eio_long_after_the_kill': ('plain', from_the_kill('cut', 40), 'by the clocks'),
    'the_kill_after_less_than_a_minute': ('plain', lambda d: sub('writes.txt', r'^READ writes_seen .*', 'READ writes_seen %d' % (number(d, 'writes.txt', 'killed') - 59))(d), 'before the index'),
    'the_refused_start_took_the_last_evidence': ('refused', sub('second-kill.txt', r'^LEFT .*\n', ''), 'touched the evidence'),
    'refused_for_another_reason': ('refused', sub('second-kill.txt', r'^LOG homelabfs: .*', 'LOG homelabfs: the volume was not opened: the journal has lost its end'), 'another reason than space'),
    # Not seen at 75477c13.
    'the_eio_came_before_the_kill': ('plain', from_the_kill('cut', -25), 'by the clocks: the error came -25 s after it'),
    'rocky_began_after_its_writes_were_seen': ('plain', from_the_kill('clock', -20), 'write.txt: its times are not those of its turn'),
    'the_writes_were_seen_before_the_step': ('plain', sub('writes.txt', r'^READ writes_seen .*', 'READ writes_seen 1000'), 'writes.txt: its times are not'),
    'a_block_that_was_read_goes_back': ('plain', the_block_goes_back, '^clean-5: WHAT WAS READ'),
    'the_older_evidence_changed_before_the_second_kill': ('plain', sub('second-kill.txt', r'^(KILLED \S+-4009-.* bytes) \d+', r'\1 7'), 'older evidence changed after first-kill'),
    'the_refused_start_changed_last': ('refused', sub('second-kill.txt', r'^READ last_LEFT .*', 'READ last_LEFT x'), r'LAST does not name .*\(LEFT\)'),
    'the_refused_start_has_no_time': ('refused', sub('second-kill.txt', r'^READ served_refused .*\n', ''), 'no number served_refused'),
}


class Evidence(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.pairs = {'plain': author.Pair(cls), 'refused': author.Pair(cls, 'late-space')}
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            statuses = list(pool.map(author.Pair.drive, cls.pairs.values()))
        assert statuses == [0, 0], [p.said for p in cls.pairs.values()]

    def judged(self, run, edit):
        to = Path(tempfile.mkdtemp(prefix='hfs-more-')) / 'evidence'
        self.addCleanup(shutil.rmtree, to.parent, ignore_errors=True)
        shutil.copytree(self.pairs[run].evidence, to)
        edit(to)
        return verdict.judge(to)

    def test_the_block_that_goes_back_is_well_made(self):
        """With the same bytes in both readings, the evidence that the_block_goes_back makes is a PASS."""
        def edit(d):
            the_block_goes_back(d)
            text = (d / 'rocky-reread-written.txt').read_text()
            (d / 'rocky-reread-clean-5.txt').write_text(text)
        self.assertEqual(self.judged('plain', edit)[0], [])

    def test_the_result_says_that_a_start_was_refused(self):
        """The export did not come back by itself. "BUT over 15 s" is another thing."""
        self.assertIn('refused', verdict.but(verdict.judge(self.pairs['refused'].evidence)[1]).lower())


def broken(run, edit, says):
    def test(self):
        wrong = self.judged(run, edit)[0]
        self.assertTrue(any(re.search(says, w) for w in wrong), wrong)
    return test


for _name, _what in SEEN.items():
    setattr(Evidence, 'test_' + _name, broken(*_what))


class AskedOfEachStart(unittest.TestCase):
    """F2 of the review of r1 and r2, at every start of both and not at one."""

    def test_space_and_last(self):
        for run in ('r1', 'r2'):
            e = verdict.judge(RESULTS / ('20261226-old-workspaces-pair-' + run))[1]
            for s in ('clean-1', 'clean-2', 'clean-3', 'clean-4', 'freed'):
                with self.subTest(run=run, step=s):
                    read = e.steps[s].read
                    was = read['free_settled']
                    self.assertEqual(list(verdict.space_comes_back(e)), [])
                    read['free_settled'] = str((int(read['free_served']) + int(was)) // 2)  # half of it came back
                    self.assertRegex(' '.join(verdict.space_comes_back(e)), '^%s: ' % s)
                    read['free_settled'] = was
            for s in e.restarts:
                with self.subTest(run=run, last=s):
                    was, e.steps[s].read['last_BEFORE'] = e.steps[s].read['last_BEFORE'], 'x'
                    self.assertRegex(' '.join(verdict.last_named(e)), '^%s: LAST' % s)
                    e.steps[s].read['last_BEFORE'] = was


class Stops(unittest.TestCase):
    """The way back after a stop in a new step: no mount on Rocky, and the stage can be given back."""

    def lost(self, who, at, body):
        pair = author.Pair(type(self))
        real = pair.prefix(who)
        play.program(pair.t / 'lost', 'case "$1" in *" %s "*) %s; exit 255 ;; esac' % (at, body % {'real': real, 't': pair.t}), 'exec %s "$1"' % real)
        pair.prefix = lambda who_, was=pair.prefix: str(pair.t / 'lost') if who_ == who else was(who_)
        return pair

    def test_the_way_back(self):
        # The third loses Rocky in its writes. The played FreeBSD would wait for more of them, so the played file gets them once.
        cases = {'room': self.lost('freebsd', 'room', '%(real)s "$1"'), 'clean-5': self.lost('freebsd', 'clean-5', ':'),
                 'after the kill': self.lost('freebsd', 'writes', '%(real)s "$1"'),
                 'write': self.lost('rocky', 'write', '%(real)s "$1" | head -n 9; for f in %(t)s/rocky/var/tmp/*/written.txt; do yes x | head -n 200 >>"$f"; done')}
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            statuses = list(pool.map(author.Pair.drive, cases.values()))
        for (name, pair), status in zip(cases.items(), statuses):
            with self.subTest(name):
                self.assertEqual((status, 'RESULT STOP' in pair.said), (1, True), pair.said)
                self.assertEqual((pair.t / 'rocky/mountinfo').read_text(), '', 'no mount is left on Rocky')
                self.assertTrue(pair.world()['stage'])
                with open(author.ROCKY, 'rb') as script:
                    done = subprocess.run(pair.prefix('rocky').split() + ['exec python3 -I - unstage ' + author.RUN], stdin=script, capture_output=True, text=True, check=False)
                self.assertEqual((done.returncode, pair.world()['stage']), (0, False), done.stdout + done.stderr)


if __name__ == '__main__':
    unittest.main()
