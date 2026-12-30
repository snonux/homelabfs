"""Second independent review of canary tools at 075bd9a8 (vs a80ac077).

No host. Novel attacks only: D99 from one line to the next, D103 during F3 and
with SIGKILL, watchdog.log as a link, an empty file that is there, a second
take, taken.list, the host of the fetch and of the evidence path, a second
asker while a lost hand-over's loop still writes. The author's tests and the
first review's are not repeated.

    python3 -B -m unittest discover -s tools/lab -p 'test_zk5_final_review.py' -v
"""
from pathlib import Path
import json
import os
import sys
import tempfile
import time
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import canary_eval as ce  # noqa: E402
import test_canary_eval as te  # noqa: E402
import test_canary_watchsteps as ws  # noqa: E402
import test_vk5_gaps_review2 as second  # noqa: E402


def setUpModule():
    global LOG
    log = tempfile.TemporaryDirectory(prefix='zk5-final-')
    unittest.addModuleCleanup(log.cleanup)
    LOG = Path(log.name)
    ws.setUpModule()


def dump_log(name, text):
    (LOG / name).write_text(text)


def ps_one(tool):
    text = (HERE / tool).read_text()
    return next(line for line in text.splitlines() if line.startswith('PS_ONE='))


class ClockLineToNext(te.Whole):
    """D99: over 5 s from one line to the next is INCONCLUSIVE; 5 s is allowed."""

    def rows(self):
        return [json.loads(line) for line in (self.ev / 'watcher' / 'minutes.jsonl').read_text().splitlines()]

    def put_rows(self, rows):
        self.put('watcher/minutes.jsonl', ''.join(te.dump(r) for r in rows))

    def consecutive(self, rows):
        boots = [r['boot_at'] for r in rows[:-1]]
        return max(abs(b - a) for a, b in zip(boots, boots[1:]))

    def test_two_steps_of_three_seconds_stay_within_five_from_one_line_to_the_next(self):
        rows = self.rows()
        for r in rows[40:-1]:
            r['boot_at'] += 3
        for r in rows[80:-1]:
            r['boot_at'] += 3
        self.assertEqual(self.consecutive(rows), 3)
        self.put_rows(rows)
        v = self.verdict()
        dump_log('boot-two-threes.json', json.dumps(v, indent=2))
        self.assertEqual(v['verdict'], ce.PASS, v)

    def test_two_steps_of_five_seconds_are_still_allowed_from_one_line_to_the_next(self):
        rows = self.rows()
        for r in rows[40:-1]:
            r['boot_at'] += 5
        for r in rows[80:-1]:
            r['boot_at'] += 5
        self.assertEqual(self.consecutive(rows), 5)
        self.put_rows(rows)
        v = self.verdict()
        dump_log('boot-two-fives.json', json.dumps(v, indent=2))
        self.assertEqual(v['verdict'], ce.PASS, v)


class DeadManWords(te.Whole):
    """D103: the words of the tool, in a planned failure too; taken.list names the file."""

    UNREAD = (
        'dead-man: NO SIGKILL was sent: the daemon of life-1 is not proved at this moment (try 3); it asks again at every look',
        'dead-man: ps has given no answer for 5 s: waiting for it up to 30 s; it signals and starts nothing without a reading, and asks again at every look',
        'dead-man: whether a daemon of life-1 lives is NOT KNOWN at this moment (ps gave no answer, or no PID is written down while port 2049 is in use; try 12): x; it asks again at every look',
    )

    def says(self, *offsets):
        lines = ['%s canary %s\n' % (te.iso(off), self.UNREAD[i % 3]) for i, off in enumerate(offsets)]
        self.put('watchdog.log', ''.join(lines))

    def test_four_unread_words_during_f3_are_no_pass(self):
        t = te.STEP_AT['F3'] + 10
        self.says(t, t + 60, t + 120, t + 180)
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', '4 times in a row')

    def test_four_sigkill_unread_words_are_no_pass(self):
        line = self.UNREAD[0]
        text = ''.join('%s canary %s\n' % (te.iso(5000 + 60 * i), line) for i in range(4))
        self.put('watchdog.log', text)
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', '4 times in a row')

    def test_watchdog_not_in_taken_list_is_no_pass(self):
        lines = [x for x in (self.ev / 'taken.list').read_text().splitlines(keepends=True) if not x.endswith('  watchdog.log\n')]
        (self.ev / 'taken.list').write_text(''.join(lines))
        self.seal()
        self.assertVerdict(ce.INCONCLUSIVE, None, 'watchdog.log is not in taken.list')

    def test_a_reading_resets_nothing_the_spec_counts_by_the_600s_gap(self):
        """A SIGUSR1 line between unread words is not itself unread; the 600 s gap still holds the row."""
        unread = self.UNREAD[0]
        seen = 'SIGUSR1 to nfs-serve PID 4242 (life-1, fail_for_good)'
        text = ''.join([
            '%s canary %s\n' % (te.iso(5000), unread),
            '%s canary %s\n' % (te.iso(5060), unread),
            '%s canary %s\n' % (te.iso(5090), seen),
            '%s canary %s\n' % (te.iso(5120), unread),
        ])
        self.put('watchdog.log', text)
        self.assertVerdict(ce.PASS)


class TakeSaidHost(ws.Rig):
    """52682028: fetch and the evidence path use the same host; a link is no plain file."""

    def home_watchdog(self):
        return self.e / 'home' / 'f3' / ('hfs-nfs7-%s' % ws.RUN) / 'watchdog.log'

    def test_unwatch_takes_watchdog_from_the_same_host_as_the_fetch(self):
        self.watched()
        said = '2026-12-25T10:30:00Z canary dead-man: host path\n'
        self.f3(ws.RUNDIR + '/watchdog.log').write_text(said)
        p = self.act('unwatch', '--apply')
        dump_log('unwatch-host.txt', p.stdout + p.stderr)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertTrue(self.home_watchdog().exists(), 'the fetch did not leave the file under home/f3')
        self.assertEqual(self.home_watchdog().read_text(), said)
        self.assertEqual((self.e / 'watchdog.log').read_text(), said)
        other = self.e / 'home' / 'rocky' / ('hfs-nfs7-%s' % ws.RUN) / 'watchdog.log'
        self.assertFalse(other.exists())

    def test_an_empty_watchdog_that_is_there_is_taken_as_empty(self):
        self.watched()
        self.f3(ws.RUNDIR + '/watchdog.log').write_text('')
        p = self.act('unwatch', '--apply')
        dump_log('unwatch-empty-there.txt', p.stdout + p.stderr)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertTrue(self.home_watchdog().exists())
        self.assertEqual((self.e / 'watchdog.log').read_text(), '')
        self.assertIn('watchdog.log', self.taken())

    def test_a_symlink_watchdog_is_not_taken(self):
        self.watched()
        log = self.f3(ws.RUNDIR + '/watchdog.log')
        target = self.f3(ws.RUNDIR + '/watchdog.real')
        target.write_text('2026-12-25T10:30:00Z canary dead-man: via a link\n')
        if log.exists() or log.is_symlink():
            log.unlink()
        os.symlink(target.name, log)
        p = self.act('unwatch', '--apply')
        dump_log('unwatch-symlink.txt', p.stdout + p.stderr)
        self.assertNotEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertFalse((self.e / 'watchdog.log').exists())
        take = next((self.e / 'unwatch').glob('*-take.txt')).read_text()
        self.assertIn('watchdog.log is no plain file on f3', take)

    def test_watchdog_taken_twice_with_other_bytes_keeps_the_first(self):
        self.watched()
        first = '2026-12-25T10:30:00Z canary dead-man: first\n'
        self.f3(ws.RUNDIR + '/watchdog.log').write_text(first)
        self.assertEqual(self.act('unwatch', '--apply').returncode, 0)
        self.assertEqual((self.e / 'watchdog.log').read_text(), first)
        self.f3(ws.RUNDIR + '/watchdog.log').write_text('2026-12-25T10:31:00Z canary dead-man: later\n')
        p = self.act('unwatch', '--apply')
        dump_log('unwatch-twice.txt', p.stdout + p.stderr)
        self.assertIn('TAKEN TWICE watchdog.log', p.stdout)
        self.assertEqual((self.e / 'watchdog.log').read_text(), first)
        later = list(self.e.glob('watchdog.log.later-*'))
        self.assertEqual(len(later), 1, later)
        self.assertIn('later', later[0].read_text())

    def test_cleanup_takes_watchdog_before_f3_files_are_removed(self):
        self.watched()
        said = '2026-12-25T10:30:00Z canary dead-man: cleanup order\n'
        self.f3(ws.RUNDIR + '/watchdog.log').write_text(said)
        p = self.act('cleanup', '--apply')
        dump_log('cleanup-order.txt', p.stdout + p.stderr)
        self.assertTrue((self.e / 'watchdog.log').exists(), p.stdout + p.stderr)
        self.assertEqual((self.e / 'watchdog.log').read_text(), said)
        self.assertEqual(self.home_watchdog().read_text(), said)


class HandOverBound(unittest.TestCase):
    """PS_ONE ends; a second asker while the leftover loop writes starts no second ps."""
    GONE = 10

    def test_both_tools_end_the_beat_loop_after_s_plus_seven(self):
        serve, watch = ps_one('nfs7-serve.sh'), ps_one('canary-watch.sh')
        self.assertEqual(serve, watch)
        self.assertIn('i=$((s + 7))', serve)
        self.assertIn('[ ! -s "$f.rc" ]', serve)
        for tool in ('nfs7-serve.sh', 'canary-watch.sh'):
            self.assertRegex((HERE / tool).read_text(), r'(?m)^PS_GONE_S=%d\b' % self.GONE)

    def rig(self, tool):
        q = type('Rig', (second.Question,), {'TOOL': tool})('test_one_after_the_other')
        q.setUp()
        self.addCleanup(q.doCleanups)
        # The tools' own time without a beat, not the rig's 2 s: on a busy machine the loop stands still that long.
        text = q.tool.read_text()
        self.assertIn('PS_GONE_S=%d\n' % second.GONE, text)
        q.tool.write_text(text.replace('PS_GONE_S=%d\n' % second.GONE, 'PS_GONE_S=%d\n' % self.GONE))
        return q

    def lost_mv(self, q):
        q.program('mv', 'case "$*" in *".new "*) echo x >>"$T/lost"; exit 1 ;; esac\nexec /bin/mv "$@"\n')

    def wait_loop(self, q):
        until = time.time() + 3
        while time.time() < until:
            if q.loop():
                return True
            time.sleep(0.05)
        return False

    def during_leftover(self, tool):
        q = self.rig(tool)
        self.lost_mv(q)
        self.assertEqual(q.said(q.ask()), 'rc 124\n')
        self.assertTrue((q.tmp / 'lost').exists())
        self.assertTrue(self.wait_loop(q), 'the leftover loop was already gone')
        began = list(q.began())
        said = q.said(q.ask())
        dump_log('%s-during-leftover.txt' % tool, said)
        self.assertEqual(said, 'rc 124\n')
        self.assertEqual(q.began(), began, 'a second ps started while the leftover loop still wrote')
        q.wait(lambda: not self.wait_loop(q), 'the loop runs for good', second.LIMIT + 7 + 8)
        time.sleep(self.GONE + 1)
        (q.bin / 'mv').unlink()
        self.assertEqual(q.said(q.ask()), q.ROW)

    def test_nfs7_serve_a_second_asker_during_the_leftover_loop_starts_no_ps(self):
        self.during_leftover('nfs7-serve.sh')

    def test_canary_watch_a_second_asker_during_the_leftover_loop_starts_no_ps(self):
        self.during_leftover('canary-watch.sh')


if __name__ == '__main__':
    unittest.main()
