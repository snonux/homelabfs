"""Independent review of canary tools at f2fb544b (wk5 failures, 4 commits on a80ac077).

No host. Novel attacks only: a ps that lives on after the beat loop ends, a clock step
shown only in boot_at, watchdog.log taken on cleanup, start's two refusals, D103 during
a planned failure, G2/K1. The author's own tests are not repeated.

    python3 -B -m unittest discover -s tools/lab -p 'test_zk5_codex_review.py' -v
"""
from pathlib import Path
import argparse
import contextlib
import io
import json
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import canary_eval as ce  # noqa: E402
import test_canary_eval as te  # noqa: E402
import test_canary_watch as tw  # noqa: E402
import test_canary_watchsteps as ws  # noqa: E402
import test_vk5_gaps_review2 as second  # noqa: E402


def setUpModule():
    global LOG
    log = tempfile.TemporaryDirectory(prefix='zk5-codex-')
    unittest.addModuleCleanup(log.cleanup)
    LOG = Path(log.name)
    ws.setUpModule()


def dump_log(name, text):
    (LOG / name).write_text(text)


class HandOver(unittest.TestCase):
    """PS_ONE: the beat loop ends; a ps that still lives holds the question by its fifo."""

    TOOL = 'nfs7-serve.sh'

    def rig(self):
        q = type('Rig', (second.Question,), {'TOOL': self.TOOL})('test_one_after_the_other')
        q.setUp()
        self.addCleanup(q.doCleanups)
        return q

    def wait_loop_gone(self, q):
        """The loop sleeps 1 s between writes: one miss is not its end."""
        until = time.time() + second.LIMIT + 7 + 8
        gone = None
        while time.time() < until:
            if q.loop():
                gone = None
            else:
                gone = gone or time.time()
                if time.time() - gone > 1.5:
                    return
            time.sleep(0.05)
        self.fail('the beat loop still writes after s+7')

    def unkillable_ps(self, q):
        """timeout -k cannot end this ps while hold is there: a ps hung in the kernel."""
        q.program('timeout', '''
k=0
for a in "$@"; do [ "$a" = -k ] && k=1; done
if [ "$k" = 1 ] && [ -e "$T/hold" ]; then
	while [ $# -gt 0 ]; do
		case $1 in
		--foreground) shift ;;
		-k) shift 2 ;;
		-*) shift ;;
		*) break ;;
		esac
	done
	shift
	exec "$@"
fi
exec /usr/bin/timeout "$@"
''')

    def test_a_ps_that_lives_on_holds_the_question_after_the_loop_ends(self):
        """The commit says a living ps still holds by the fifo. After s+7 the loop is gone."""
        q = self.rig()
        self.unkillable_ps(q)
        (q.tmp / 'hold').touch()
        first = q.ask()
        q.wait(q.began, 'no ps')
        self.assertEqual(q.said(first), 'rc 124\n')
        self.wait_loop_gone(q)
        self.assertTrue(q.under_way(), 'the hanging ps died with the loop')
        began = time.time()
        said = q.said(q.ask())
        dump_log('%s-hang.txt' % self.TOOL, said)
        self.assertEqual(said, 'rc 124\n')
        self.assertLess(time.time() - began, second.SAY + 3, 'a second ps was started beside the living one')
        self.assertEqual(len(q.began()), 1, q.began())
        (q.tmp / 'hold').unlink()
        q.wait(lambda: not q.under_way(), 'the hanging ps did not end', 10)

    def test_after_the_living_ps_ends_a_new_ask_gets_a_row(self):
        q = self.rig()
        self.unkillable_ps(q)
        (q.tmp / 'hold').touch()
        first = q.ask()
        q.wait(q.began, 'no ps')
        self.assertEqual(q.said(first), 'rc 124\n')
        self.wait_loop_gone(q)
        (q.tmp / 'hold').unlink()
        q.wait(lambda: not q.under_way(), 'the hanging ps did not end', 10)
        time.sleep(second.GONE + 1)
        self.assertEqual(q.said(q.ask()), q.ROW)


class WatcherHandOver(HandOver):
    TOOL = 'canary-watch.sh'


class ClockAndDeadMan(te.Whole):
    """D99 and D103: boot_at alone, F3 pause, unread words during a planned failure."""

    def rows(self):
        return [json.loads(line) for line in (self.ev / 'watcher' / 'minutes.jsonl').read_text().splitlines()]

    def put_rows(self, rows):
        self.put('watcher/minutes.jsonl', ''.join(te.dump(r) for r in rows))

    def test_boot_at_alone_shows_a_step_when_the_stamps_do_not(self):
        rows = self.rows()
        for r in rows[40:-1]:
            r['boot_at'] += 6
        self.put_rows(rows)
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', "f3's clock was set")

    def test_a_step_across_the_f3_pause_is_seen(self):
        rows = self.rows()
        f3 = te.STEP_AT['F3']
        seen_pause = False
        for r in rows[:-1]:
            at = ce.seconds(r['at'], 'minutes') - te.T0
            if at > f3:
                seen_pause = True
                r['boot_at'] -= 60
        self.assertTrue(seen_pause)
        self.put_rows(rows)
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', "f3's clock was set")

    def test_five_seconds_of_boot_at_still_pass(self):
        rows = self.rows()
        for r in rows[40:-1]:
            r['boot_at'] += 5
        self.put_rows(rows)
        self.assertVerdict(ce.PASS)

    def test_boot_at_missing_is_no_pass(self):
        rows = self.rows()
        for r in rows[:-1]:
            r.pop('boot_at', None)
        self.put_rows(rows)
        v = self.verdict()
        self.assertNotEqual(v['verdict'], ce.PASS, v)

    def says(self, *offsets, extra=''):
        lines = []
        for i, off in enumerate(offsets):
            kind = (
                'dead-man: ps has given no answer for 5 s: waiting for it up to 30 s; it signals and starts nothing without a reading, and asks again at every look',
                'dead-man: whether a daemon of life-1 lives is NOT KNOWN at this moment (ps gave no answer, or no PID is written down while port 2049 is in use; try 12): x; it asks again at every look',
                'dead-man: NO SIGUSR1 was sent: the daemon of life-1 is not proved at this moment (try 12); it asks again at every look',
            )[i % 3]
            lines.append('%s canary %s\n' % (te.iso(off), kind))
        self.put('watchdog.log', ''.join(lines) + extra)

    def test_four_unread_words_during_f1_are_no_pass(self):
        t = te.STEP_AT['F1'] + 10
        self.says(t, t + 60, t + 120, t + 180)
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', '4 times in a row')

    def test_three_unread_words_still_pass(self):
        t = te.STEP_AT['F1'] + 10
        self.says(t, t + 60, t + 120)
        self.assertVerdict(ce.PASS)

    def test_a_reading_between_unread_words_does_not_hide_four_unread(self):
        """D103 counts unread words at most 600 s apart. A SIGUSR1 line between them is recorded as the tool wrote it."""
        t = 5000
        unread = 'dead-man: NO SIGUSR1 was sent: the daemon of life-1 is not proved at this moment (try 1); it asks again at every look'
        seen = 'SIGUSR1 to nfs-serve PID 4242 (life-1, fail_for_good)'
        text = ''.join([
            '%s canary %s\n' % (te.iso(t), unread),
            '%s canary %s\n' % (te.iso(t + 30), unread),
            '%s canary %s\n' % (te.iso(t + 40), seen),
            '%s canary %s\n' % (te.iso(t + 70), unread),
            '%s canary %s\n' % (te.iso(t + 100), unread),
        ])
        self.put('watchdog.log', text)
        v = self.verdict()
        dump_log('unread-between.txt', json.dumps(v, indent=2))
        # Spec D103: more than 3 words in a row, each at most 600 s after the one before.
        self.assertEqual(v['verdict'], ce.INCONCLUSIVE, v)

    def test_unread_words_601s_apart_are_not_in_a_row(self):
        self.says(5000, 5601, 6202, 6803)
        self.assertVerdict(ce.PASS)

    def test_watchdog_line_without_z_is_no_time(self):
        self.put('watchdog.log', '2026-12-24T02:00:00 canary dead-man: x without a reading\n')
        self.assertVerdict(ce.INCONCLUSIVE, 'watcher', 'a line without its time')


class TakeOnCleanup(ws.Rig):
    def test_cleanup_takes_watchdog_log_when_unwatch_did_not(self):
        self.watched()
        said = '2026-12-25T10:30:00Z canary dead-man: cleanup path\n'
        self.f3(ws.RUNDIR + '/watchdog.log').write_text(said)
        p = self.act('cleanup', '--apply')
        dump_log('cleanup-take.txt', p.stdout + p.stderr)
        self.assertTrue((self.e / 'watchdog.log').exists(), p.stdout + p.stderr)
        self.assertEqual((self.e / 'watchdog.log').read_text(), said)
        names = [line.split()[-1] for line in (self.e / 'taken.list').read_text().splitlines()]
        self.assertIn('watchdog.log', names)

    def test_cleanup_absent_watchdog_is_an_empty_file(self):
        self.watched()
        log = self.f3(ws.RUNDIR + '/watchdog.log')
        if log.exists():
            log.unlink()
        p = self.act('cleanup', '--apply')
        dump_log('cleanup-absent.txt', p.stdout + p.stderr)
        self.assertTrue((self.e / 'watchdog.log').exists(), p.stdout + p.stderr)
        self.assertEqual((self.e / 'watchdog.log').read_text(), '')


class StartRefusals(unittest.TestCase):
    def driver(self):
        d = tw.Driver('test_start_refuses')
        d.setUp()
        self.addCleanup(d.doCleanups)
        return d

    def test_ps_gave_no_answer_is_not_called_a_missing_dead_man(self):
        d = self.driver()
        (d.fake / 'ps-fails').write_text('')
        p = d.start('--end', str(tw.START + 3600), '--apply')
        dump_log('start-ps-fails.txt', p.stdout + p.stderr)
        self.assertEqual(p.returncode, 2, p.stderr)
        self.assertIn('ps gave no answer: start again in a minute', p.stderr)
        self.assertNotIn('nfs7-serve.sh start starts it', p.stderr)
        self.assertFalse((d.w / 'end').exists())

    def test_a_dead_man_that_is_gone_keeps_the_old_refusal(self):
        d = self.driver()
        (d.vol / 'deadman.pid').unlink()
        p = d.start('--end', str(tw.START + 3600), '--apply')
        dump_log('start-gone.txt', p.stdout + p.stderr)
        self.assertEqual(p.returncode, 2, p.stderr)
        self.assertIn('nfs7-serve.sh start starts it', p.stderr)
        self.assertNotIn('ps gave no answer', p.stderr)


class Guards(unittest.TestCase):
    def refused(self, host):
        import importlib.util
        spec = importlib.util.spec_from_file_location('rocky', HERE / 'restart-pair-rocky.py')
        rocky = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(rocky)
        with tempfile.TemporaryDirectory(prefix='zk5-guard-') as root:
            out = io.StringIO()
            with contextlib.ExitStack() as stack:
                stack.enter_context(mock.patch.object(rocky, 'ROOT', root))
                stack.enter_context(mock.patch.object(rocky.os, 'uname', lambda: argparse.Namespace(nodename=host)))
                stack.enter_context(mock.patch.object(rocky.subprocess, 'run', lambda *_, **__: argparse.Namespace(returncode=0)))
                stack.enter_context(contextlib.redirect_stderr(out))
                stack.enter_context(contextlib.redirect_stdout(io.StringIO()))
                try:
                    return rocky.main(['clock', 'restart-pair-20261226-r1']), out.getvalue()
                except SystemExit as e:
                    return e.code, out.getvalue()

    def test_plain_rocky_and_hfs_test1_are_refused_pair_names_are_not(self):
        for host in ('rocky', 'hfs-test1', 'hfs-test0.lab'):
            status, said = self.refused(host)
            self.assertEqual(status, 2, (host, said))
            self.assertIn('lab host', said)
        for host in ('rocky-pair', 'pair-rocky'):
            status, said = self.refused(host)
            self.assertEqual(status, 0, (host, said))


class MonitorPath(unittest.TestCase):
    def test_107_bytes_is_not_refused_for_length_108_is(self):
        t = Path(tempfile.mkdtemp(prefix='zk5-mon-', dir='/tmp')).resolve()
        self.addCleanup(shutil.rmtree, t, True)
        vm = HERE / 'canary-pair-vm.sh'
        # A short path must reach the network check, never QEMU.
        ip = t / 'ip'
        ip.write_text('#!/bin/sh\necho "1: simulated:"\n')
        ip.chmod(0o755)
        short = 'n' * (107 - len(str(t) + '/.mon'))
        long = short + 'n'
        for name, over in ((short, False), (long, True)):
            for end in ('.qcow2', '.args'):
                (t / (name + end)).write_text('')
            p = subprocess.run(['bash', str(vm), str(t / name), 'on'], capture_output=True, text=True,
                               env={'PATH': '%s:/usr/bin:/bin' % t}, timeout=10)
            dump_log('mon-%d.txt' % len(name), p.stdout + p.stderr)
            self.assertEqual('over 107 bytes' in p.stderr, over, p.stderr)
            self.assertEqual(p.returncode, 2, p.stderr)
            if not over:
                self.assertIn('more than the loopback', p.stderr)


if __name__ == '__main__':
    unittest.main()
