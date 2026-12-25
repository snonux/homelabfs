"""'Nothing owed' only if everything that could say otherwise was found and read
(task 7b5, review round 5: W1, W2, X1 to X5, Y1 to Y3). The reviewer's steps are
those of repro_7b5_9.py and repro_7b5_10.py on the review branch.
"""
from pathlib import Path
import fcntl
import os
import shutil
import signal
import subprocess
import tempfile
import threading
import time
import unittest

import test_fence_dry_run as dr
import test_fence_endings as fe
import test_fence_two_runs as tr
import test_fence_window as fw

LOCK = '.hfs-fence.lock'


class Owed(tr.TwoRuns):
    def owed_says(self, rc, at='e'):
        return self.ok(self.bash('tools/lab/fence-window.sh owed --evidence %s' % (self.t / at), fw.REPO), rc)

    def gone(self, out):
        self.assertNotIn('none of the', out)
        self.assertIn('OWES FINISH %s (its folder ~/e is not there' % fw.RUN, out)
        for place in ('branch', 'stash', 'checkout'):
            self.assertIn(place, out)


class Found(Owed):  # W1
    def git(self, *args):
        r = subprocess.run(['git', '-c', 'user.name=x', '-c', 'user.email=x@example.invalid', '-c', 'commit.gpgsign=false', *args],
                           cwd=self.t, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.assertEqual(r.returncode, 0, r.stdout)

    def test_evidence_committed_then_another_branch(self):
        self.two()
        self.git('init', '-q', '-b', 'main')
        self.git('commit', '-q', '--allow-empty', '-m', 'main')
        self.git('switch', '-q', '-c', 'evidence-r1')
        self.git('add', 'e')
        self.git('commit', '-q', '-m', 'evidence of r1')
        self.assertEqual(list(self.look()), [fw.RUN])
        self.git('switch', '-q', 'main')
        self.assertFalse((self.t / 'e').exists())
        self.gone(self.owed_says(1))  # beside another, finished run
        self.gone(self.ok(self.drive('finish', '--apply'), 2))  # the lost run itself
        # Neither facts of a new run nor its window lose or pass the pointer.
        self.plan(tr.NEW, 'new')
        self.gone(self.ok(self.other(tr.NEW, 'new', 'facts'), 1))
        self.gone(self.owed_says(1))
        out = self.ok(self.other(tr.NEW, 'new', 'window'), 2)
        self.assertIn('no new window', out)
        self.gone(out)
        shutil.rmtree(self.t / 'old')
        shutil.rmtree(self.t / 'new')
        self.assertIn('OWES FINISH %s (its folder ~/e ' % fw.RUN, self.owed_says(1))  # no other run at all
        # Found again, it is a run like any other.
        self.git('switch', '-q', 'evidence-r1')
        self.assertIn(fe.HEALTHY, self.ok(self.bash(self.look()[fw.RUN])))

    def test_a_run_that_ended_well_may_go_away(self):
        """Section 8: its evidence is committed on a branch, and main is checked out again."""
        self.two()
        self.ok(self.drive('finish', '--apply'))
        (self.t / 'e').rename(self.t / 'root/e')
        self.assertIn('none of the', self.owed_says(0))

    def test_every_owing_run_stays_in_the_lock(self):
        self.two()
        self.plan(tr.NEW, 'new')
        self.ok(self.other(tr.NEW, 'new', 'facts'), 1)
        self.assertIn('owes a finish: %s, log %s/driver.log\n' % (fw.RUN, self.t / 'e'), self.read(LOCK))
        (self.t / 'e').rename(self.t / 'root/e')
        self.gone(self.owed_says(1))

    def test_a_folder_without_its_run(self):
        self.two()
        shutil.rmtree(self.t / 'e')
        (self.t / 'e').mkdir()
        self.assertIn('OWES FINISH %s (its folder ~/e holds no run' % fw.RUN, self.owed_says(1))

    def test_a_lock_that_says_nothing(self):
        self.two()
        self.ok(self.drive('finish', '--apply'))
        good = self.read(LOCK)
        self.assertIn('none of the', self.owed_says(0))
        for bad in ('', 'pid 1, fence\n', good + '\0\0\0', 'x' + good):
            fw.write(self.t / LOCK, bad)
            out = self.owed_says(1)
            self.assertIn('OWES FINISH ? (~/%s is empty or damaged' % LOCK, out)
            self.assertNotIn('none of the', out)
        self.plan(tr.NEW, 'new')
        self.assertIn('OWES FINISH ?', self.ok(self.other(tr.NEW, 'new', 'facts'), 1))  # 1: r1 is still installed
        self.assertIn('OWES FINISH ?', self.owed_says(1))  # not forgotten
        # 5.1's way out, once Rocky was checked by hand.
        (self.t / LOCK).rename(self.t / 'lock.old')
        self.assertIn('NO RECORD', self.owed_says(1))
        self.ok(self.other(tr.NEW, 'new', 'facts'), 1)
        self.assertIn('none of the', self.owed_says(0))

    def test_a_first_step_that_was_refused_leaves_no_alarm(self):
        self.ok(self.drive('facts'), 2)
        out = self.owed_says(1)
        # The committed runs in docs/lab/results count too, so it is one of the two.
        self.assertRegex(out, 'NO RUN|NO RECORD')
        self.assertNotIn('OWES', out)

    def test_a_living_driver_is_the_first_line(self):  # X2
        self.owed()
        self.fault('start-rocky', 'hang')
        self.env['HFS_FENCE_VMS_CALL'] = '15'
        p = self.bg('finish', '--apply')
        self.until(lambda: "'start-rocky'" in self.read('ssh'), p)
        self.assertTrue(self.owed_says(1).startswith('A DRIVER LIVES'))


class LockThatCannotBeWritten(Owed):  # review round 6, Z1
    def test_only_finish_goes_on(self):
        """A full home disk must not keep Rocky down; every other step is still refused."""
        self.owed()
        self.plan(tr.NEW, 'new')
        fw.write(self.t / 'bin/sync', '#!/bin/sh\ncase "$*" in *%s*) exit 1 ;; esac\nexec /usr/bin/sync "$@"\n' % LOCK)
        self.assertIn('cannot write', self.ok(self.other(tr.NEW, 'new', 'facts'), 2))
        out = self.ok(self.drive('finish', '--apply'), 1)
        self.assertIn(fe.HEALTHY, out)
        self.assertIn('STOP: the step has ended, but ~/%s cannot be written' % LOCK, out)
        self.assertIn('start rocky', self.calls())
        self.assertIn('finish passed', self.read('e/state'))

    def test_an_interrupted_window_names_it(self):  # zc5, batch review 7 N7
        self.to_window()
        full = self.t / 'full'  # from now on; bash keeps the path of the first sync it ran
        fw.write(self.t / 'bin/sync', '#!/bin/sh\ncase "$*" in *%s*) [ ! -e %s ] || exit 1 ;; esac\nexec /usr/bin/sync "$@"\n' % (LOCK, full))
        p = self.bg('window', '--apply')
        self.until((self.t / 'e/clean-stop').exists, p)
        full.touch()
        os.kill(p.pid, signal.SIGTERM)
        out = p.communicate(timeout=180)[0]
        self.assertIn(fe.HEALTHY, out)
        self.assertIn('STOP: the step has ended, but ~/%s cannot be written' % LOCK, out)
        self.assertTrue(out.rstrip().endswith('RESULT STOP window'), out[-500:])

    def test_evidence_that_cannot_be_written_is_named(self):  # zc5, N6
        """Rocky stays down (the sheet says so), but the line names the disk, not f3."""
        self.owed()
        (self.t / 'e/finish').mkdir(exist_ok=True)
        (self.t / 'e/finish/f3.txt').unlink(missing_ok=True)
        (self.t / 'e/finish/f3.txt').symlink_to('/dev/full')
        out = self.ok(self.drive('finish', '--apply'), 1)
        self.assertIn('STOP: ~/e/finish/f3.txt cannot be written (a full disk?)', out)
        self.assertNotIn('f3 gives no answer', out)
        self.assertNotIn('start rocky', self.calls())


class FullDisk(unittest.TestCase):  # zc5, batch review 7 N9
    """A write of the lock that fails keeps what the file named."""
    NAMES = ['owes a finish: fence-20261224-r%d, log %%s/gone%d/driver.log' % (n, n) for n in range(1, 40)]

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='full-disk-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.names = [n % self.t for n in self.NAMES]
        (self.t / LOCK).write_text('\n'.join(self.names) + '\n')

    def bash(self, body):
        prelude = 'source "$1"; REPO=$2 E= SELF= FRUN=fence-20261225-r1 ACTION=facts APPLY=0; stamp() { echo now; }; say() { echo "$*"; }\n'
        return subprocess.run(['bash', '-c', prelude + body, '-', str(fw.HERE / 'fence-owed.sh'), str(self.t)], text=True,
                              capture_output=True, env=dict(os.environ, HOME=str(self.t)), timeout=60)

    def test_a_write_that_fails_keeps_every_name(self):
        # The file may grow by 1 KiB at most: the new text does not fit.
        p = self.bash('(trap "" XFSZ; ulimit -f 1; note_lock); echo rc=$?')
        self.assertIn('rc=1', p.stdout, p.stderr)
        self.assertEqual((self.t / LOCK).read_text().splitlines(), self.names)
        self.assertFalse((self.t / (LOCK + '.new')).exists())

    def test_a_copy_that_was_cut_is_read_too(self):
        """The new text was written beside it, its copy into the lock was cut."""
        (self.t / (LOCK + '.new')).write_text('owes a finish: fence-20261225-r7, log %s/away/driver.log\n' % self.t)
        p = self.bash('lock_read')
        self.assertIn('fence-20261225-r7\twindow\t%s/away\n' % self.t, p.stdout, p.stderr)
        self.assertIn('fence-20261224-r39\twindow\t', p.stdout)
        self.assertEqual(len(p.stdout.splitlines()), 40)  # each once
        p = self.bash('note_lock; echo rc=$?')
        self.assertIn('rc=0', p.stdout, p.stderr)
        self.assertIn('owes a finish: fence-20261225-r7, log %s/away/driver.log' % self.t, (self.t / LOCK).read_text())
        self.assertFalse((self.t / (LOCK + '.new')).exists())


def journal(*lines):
    return ''.join('2026-12-24T10:00:%02dZ %s\n' % (i, l) for i, l in enumerate(lines))


# A window's journal (W6 stopped by a kill), and a gate's after its prepare.
KILLED_W6 = journal('intent W1a', 'result W1a rc=0', 'intent rocky-stopped', 'result rocky-stopped rc=0', 'intent W3',
                    'result W3 rc=0', 'intent rocky-started', 'result rocky-started rc=0', 'intent W6')
PREPARED = journal('intent stage-f3', 'result stage-f3 rc=0', 'intent jail', 'result jail rc=0')


class LockLines(unittest.TestCase):  # F1, F2, F4, F10 of round 1; round 2 of the review of vc5-zc5
    """An NFS7 window's or a gate's line owes what its journal shows, whatever the
    line says; a child of a driver keeps no lock; a copy cut before its truncate is read once."""
    W, G = 'nfs7-20261224-r9', 'nfs7-20261224-r8'

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='lock-lines-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.window = 'pid 1, %s W6 since x, log %s/n/W6.log\n' % (self.W, self.t)
        self.gate = 'pid 2, %s gate-run since x, log %s/g/guestgate.log\n' % (self.G, self.t)
        for d, text in (('n', KILLED_W6), ('g', PREPARED)):
            (self.t / d).mkdir()
            (self.t / d / 'journal').write_text(text)

    def bash(self, body):
        return FullDisk.bash(self, body)

    def test_each_kind_of_line(self):
        ended = self.window.replace(' since x,', ' since x, owes nothing,')
        for line, want in ((self.window, (self.W, 'w9', 'n')),
                           (ended, (self.W, 'w9', 'n')),  # the journal decides, not the end mark
                           (self.gate, (self.G, 'cleanup', 'g')),
                           ('owes a rollback: %s, log %s/n/journal\n' % (self.W, self.t), (self.W, 'w9', 'n')),
                           ('owes a cleanup: %s, log %s/g/journal\n' % (self.G, self.t), (self.G, 'cleanup', 'g'))):
            with self.subTest(line):
                (self.t / LOCK).write_text(line)
                p = self.bash('lock_read')
                self.assertEqual(p.stdout, '%s\t%s\t%s/%s\n' % (want[0], want[1], self.t, want[2]), p.stderr)
        (self.t / 'n/journal').write_text(KILLED_W6 + journal('undone'))
        for line in (self.window, ended):
            with self.subTest('undone', line=line):
                (self.t / LOCK).write_text(line)
                self.assertEqual(self.bash('lock_read').stdout, '%s\tnothing\t%s/n\n' % (self.W, self.t))

    def test_a_gate_after_close_line_stays_a_gate(self):  # round 4: close-line's line takes a gate's place
        (self.t / 'g/reviewed/tools/lab').mkdir(parents=True)
        (self.t / 'g/reviewed/tools/lab/guestgate.sh').write_text('')
        (self.t / LOCK).write_text('pid 3, %s close-line since x, log %s/g/journal\n' % (self.G, self.t))
        self.assertEqual(self.bash('lock_read').stdout, '%s\tcleanup\t%s/g\n' % (self.G, self.t))
        (self.t / 'g/journal').write_text(PREPARED + 'cut\n')
        self.assertEqual(self.bash('lock_read').stdout, '%s\tcleanup-close %d\t%s/g\n' % (self.G, len(PREPARED.splitlines()) + 1, self.t))
        p = self.bash('note_lock_test() { FRUN=x E=$2/other ACTION=facts APPLY=1 SINCE=now; note_lock; }; note_lock_test; cat "$2/%s"' % LOCK)
        self.assertIn('owes a cleanup: %s, log %s/g/journal' % (self.G, self.t), p.stdout, p.stderr)
        self.assertIn('nfs7-window.sh close-line --line', self.bash('owing').stdout)

    def test_the_way_out_of_each_and_of_no_one_its_own(self):
        (self.t / LOCK).write_text(self.window + self.gate)
        out = self.bash('owing').stdout
        self.assertIn('OWES CLEANUP %s (its journal %s/n/journal: W6 was cut off; ' % (self.W, self.t), out)
        # Neither REPO here nor the folder's place is a checkout with vms.sh (G6).
        way = ' && tools/lab/nfs7-window.sh cleanup --run %s --evidence %s/n --apply' % (self.W, self.t)
        self.assertIn('cd <a checkout of this repository: one with tools/lab/vms.sh>' + way, out)
        self.assertIn('cd %s%s' % (fw.REPO, way), self.bash('CHECKOUT=%s; owing' % fw.REPO).stdout)
        self.assertIn('OWES CLEANUP %s (its journal %s/g/journal: jail is not undone; stage-f3 is not undone)' % (self.G, self.t), out)
        self.assertIn('%s/g/reviewed/tools/lab/guestgate.sh cleanup --run %s --evidence %s/g --apply' % (self.t, self.G, self.t), out)
        out = self.bash('FRUN=%s E=$2/n; owing' % self.W).stdout
        self.assertNotIn(self.W, out)
        self.assertIn('OWES CLEANUP %s' % self.G, out)

    def test_an_end_takes_the_place_of_its_runs_line(self):
        """Only when its journal shows nothing done and not undone."""
        (self.t / LOCK).write_text(self.window + self.gate)
        end = 'FRUN=%s E=$2/n ACTION=W7 APPLY=1; note_lock ended; echo rc=$?' % self.W
        self.assertIn('rc=0', self.bash(end).stdout)
        lines = (self.t / LOCK).read_text().splitlines()
        self.assertRegex(lines[0], r'^pid \d+, %s W7 since now, log ' % self.W)
        self.assertEqual(lines[1:], ['owes a cleanup: %s, log %s/g/journal' % (self.G, self.t)])
        (self.t / 'n/journal').write_text(KILLED_W6 + journal('result W6 rc=1', 'undone'))
        p = self.bash(end)
        self.assertIn('rc=0', p.stdout, p.stderr)
        lines = (self.t / LOCK).read_text().splitlines()
        self.assertRegex(lines[0], r'^pid \d+, %s W7 since now, owes nothing, log ' % self.W)
        self.assertEqual(lines[1:], ['owes a cleanup: %s, log %s/g/journal' % (self.G, self.t)])

    def test_a_child_keeps_no_lock(self):
        for close, held in (('lock_closed; ', False), ('', True)):
            with self.subTest(close=close):
                p = self.bash('take_lock; ( %sexec sleep 30 ) </dev/null >/dev/null 2>&1 & echo $!' % close)
                self.addCleanup(subprocess.run, ['kill', '-KILL', p.stdout.strip()], stderr=subprocess.DEVNULL)
                # Its exec comes after lock_closed: only from then on the answer is final. Asked once,
                # because a lock that is kept is free too when the sleep ends.
                end = time.time() + 10
                while Path('/proc/%s/comm' % p.stdout.strip()).read_text() != 'sleep\n':
                    self.assertLess(time.time(), end, 'the child does not begin')
                    time.sleep(0.01)
                with open(self.t / LOCK) as f:
                    try:
                        fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
                        got = False
                    except BlockingIOError:
                        got = True
                self.assertEqual(got, held, 'the driver ended; its child %s the lock' % ('keeps' if got else 'does not keep'))

    def test_a_copy_cut_before_its_truncate(self):
        new = 'owes a finish: fence-20261225-r7, log %s/away/driver.log\n' % self.t
        (self.t / (LOCK + '.new')).write_text(new)
        (self.t / LOCK).write_text(new + 'g\n')  # the end of a longer old text
        self.assertEqual(self.bash('lock_read').stdout, 'fence-20261225-r7\twindow\t%s/away\n' % self.t)
        (self.t / LOCK).write_text('x' + new)  # not copied in: both are read
        self.assertIn('?\tunread\t', self.bash('lock_read').stdout)


STOP = ('intent rocky-stopped', 'result rocky-stopped rc=0')
START = ('intent rocky-started', 'result rocky-started rc=0')
W1B = ('intent W1b',) + STOP + START + ('result W1b rc=0',)
W3 = ('intent W2',) + STOP + ('result W2 rc=0', 'intent W3', 'result W3 rc=0')


class JournalDebt(unittest.TestCase):  # round 2 of the review of vc5-zc5: G1, G2, G3, G5
    """What a journal shows done and not undone, and the one way out of it."""
    CASES = [
        ('nothing yet', (), []),
        ('W1 stays by design', ('intent W1', 'result W1 rc=0'), []),
        ('W1b stops and starts', W1B, []),
        ('W1a', ('intent W1a', 'result W1a rc=0'), ['open W1a', 'way rollback']),
        ('W2', ('intent W2',) + STOP + ('result W2 rc=0',), ['rocky stopped', 'way rollback']),
        ('W4 and W5 with Rocky down (G1)', W3 + ('intent W4', 'intent vol w6', 'result W4 rc=0', 'intent W5', 'intent guest0-started',
                                                'result guest0-started rc=0 stopped', 'result W5 rc=0'),
         ['open W3', 'open W4', 'open vol w6', 'rocky stopped', 'way rollback']),
        ('W1b killed, W1a again (G1)', ('intent W1b',) + STOP + ('intent W1a', 'result W1a rc=0'),
         ['cut W1b', 'open W1a', 'rocky stopped', 'way rollback']),
        ('after W5b (G2)', W3 + ('intent W5b',) + START + ('result W5b rc=0', 'intent W6'), ['cut W6', 'open W3', 'way w9']),
        # Round 4: while Rocky may be down from this run, the rollback (it starts
        # Rocky, or sees it run and notes that; then W9, below).
        ('W5b cut in its start', W3 + ('intent W5b', 'intent rocky-started'), ['cut W5b', 'open W3', 'rocky starting', 'way rollback']),
        ('the rollback saw it run (H2)', W3 + ('intent W5b', 'intent rocky-started', 'rocky-seen-running', 'result rollback rc=1'),
         ['cut W5b', 'open W3', 'way w9']),
        ('W5b cut before its start', W3 + ('intent W5b',), ['cut W5b', 'open W3', 'rocky stopped', 'way rollback']),
        ('W9 found it stopped', W3 + ('intent W5b', 'intent rocky-started', 'intent W9', 'result W9 rc=1'),
         ['cut W5b', 'open W3', 'rocky starting', 'way rollback']),
        ('a journal of round 3 with rocky-seen-stopped', W3 + ('intent W5b', 'intent rocky-started', 'intent W9', 'rocky-seen-stopped', 'result W9 rc=1'),
         ['cut W5b', 'open W3', 'rocky starting', 'way rollback']),
        ('W9 saw it run, and passed', W3 + ('intent W5b', 'intent rocky-started', 'intent W9', 'rocky-seen-running', 'result W9 rc=0'), []),
        ('a passed rollback', W3 + ('intent W4', 'result W4 rc=1', 'result rocky-conf-w0 rc=0', 'intent rocky-started', 'undone'), []),
        ('a rollback cut after its start', W3 + ('result rocky-conf-w0 rc=0', 'intent rocky-started'),
         ['open W3', 'rocky starting', 'way rollback']),
        ('undo-w3 cut after its rollback (G3)', ('intent undo-w3', 'undo-w3-from nfs7-20261224-r1') + STOP
         + ('intent undo-net', 'result undo-net rc=0', 'intent rocky-started'), ['cut undo-w3', 'rocky starting', 'way undo-w3']),
        ('undo-w3 that passed', ('intent undo-w3',) + STOP + START + ('result undo-w3 rc=0',), []),
        ('a gate prepared', ('intent jail', 'result jail rc=0', 'intent net'), ['cut net', 'open jail', 'way rollback']),
        ('a gate cleaned up', ('intent jail', 'result jail rc=0', 'intent jail-rollback', 'result jail-rollback rc=0', 'undone'), []),
    ]

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='journal-debt-'))
        self.addCleanup(shutil.rmtree, self.t, True)

    def debt(self, d='e'):
        return FullDisk.bash(self, 'journal_debt "$2/%s"' % d).stdout.splitlines()

    def test_each_state(self):
        (self.t / 'e').mkdir()
        for name, lines, want in self.CASES:
            with self.subTest(name):
                (self.t / 'e/journal').write_text(journal(*lines))
                self.assertEqual(self.debt(), want)

    def test_what_cannot_be_read_is_a_debt(self):
        # No journal to read: no command can run there; a person finds it (look).
        self.assertEqual(self.debt('gone'), ['unread its folder %s/gone is not there or cannot be read' % self.t, 'way look'])
        (self.t / 'e').mkdir()
        self.assertEqual(self.debt(), [])  # no journal, no state: nothing was done
        (self.t / 'e/state.json').write_text('{"W0": {"outcome": "passed"}}')
        self.assertEqual(self.debt(), [])
        (self.t / 'e/state.json').write_text('{"W0": {"outcome": "passed"}, "W1a": {"outcome": "passed"}}')
        self.assertEqual(self.debt(), ['unread %s/e/journal is missing, but a step ran' % self.t, 'way look'])
        (self.t / 'e/journal').write_text(journal('intent W1', 'result W1 rc=0') + 'xxxx\n')
        self.assertEqual(self.debt(), ['line 3', 'way close 3'])

    def test_a_cut_line_is_closed_by_hand_and_the_rest_still_decides(self):  # H1
        (self.t / 'e').mkdir()
        cut = journal('intent W2') + '2026-12-24T10:00:0'  # a full disk cut it
        (self.t / 'e/journal').write_text(cut + '\n' + journal('intent rocky-stopped'))
        self.assertEqual(self.debt(), ['cut W2', 'line 2', 'rocky stopped', 'way close 2'])
        (self.t / 'e/journal').write_text(cut + '\n' + journal('intent rocky-stopped', 'closed-by-hand line 2'))
        self.assertEqual(self.debt(), ['cut W2', 'rocky stopped', 'way rollback'])
        (self.t / 'e/journal').write_text(cut + '\n' + journal('closed-by-hand line 9'))
        self.assertEqual(self.debt(), ['cut W2', 'line 2', 'way close 2'], 'only the line it names')


class OtherDrivers(Owed):  # vc5
    """An NFS7 window and a guest gate hold the same lock: they keep a fence
    run out, also its finish. They owe no finish themselves, but their rollback
    or cleanup while their line has no end (F1 of the review of vc5-zc5)."""
    def held_by_a_window(self, seconds=None):
        fw.write(self.t / LOCK, 'pid 1, nfs7-20261224-r9 W6 since x, log %s/w/W6.log\n' % self.t + self.read(LOCK))
        f = open(self.t / LOCK)
        fcntl.flock(f, fcntl.LOCK_EX)
        self.addCleanup(f.close)
        if seconds:
            t = threading.Timer(seconds, f.close)
            t.start()
            self.addCleanup(t.cancel)

    def test_a_window_owes_no_finish(self):
        self.owed()
        self.held_by_a_window()
        out = self.owed_says(1)
        self.assertTrue(out.startswith('A DRIVER LIVES (pid 1, nfs7-20261224-r9 W6'), out)
        self.assertIn('tail -F ~/w/W6.log', out)
        self.assertNotIn('OWES FINISH nfs7', out)
        self.assertNotIn('OWES FINISH ?', out)
        self.assertIn('another driver holds', self.ok(self.drive('window', '--apply'), 2))

    def test_finish_after_it(self):
        self.owed()
        self.held_by_a_window(seconds=3)
        self.assertIn('another driver holds', self.ok(self.drive('finish', '--apply'), 2))
        time.sleep(3.5)  # the window has ended
        self.assertIn(fe.HEALTHY, self.ok(self.drive('finish', '--apply')))
        # W6 had no end: a fence driver's line keeps its debt, in a form of its own.
        self.assertIn('owes a rollback: nfs7-20261224-r9, log %s/w/journal' % self.t, self.read(LOCK))
        self.assertIn('OWES ROLLBACK nfs7-20261224-r9', self.owed_says(1))


class StateAndJournal(Owed):  # X1
    def test_a_state_older_than_the_journal(self):
        self.owed()
        fw.write(self.t / 'e/state', '1 facts passed\n2 install passed\n')
        self.assertEqual(list(self.look()), [fw.RUN])
        self.assertIn(fe.HEALTHY, self.ok(self.drive('finish', '--apply')))
        self.assertIn('none of the', self.owed_says(0))

    def test_a_folder_older_than_the_lock(self):
        """The whole folder was put back as it was before the window."""
        self.to_window()
        fw.write(self.t / LOCK, 'pid 1, %s window since x, log %s/e/driver.log\n' % (fw.RUN, self.t))
        self.assertEqual(list(self.look()), [fw.RUN])
        self.assertIn(fe.HEALTHY, self.ok(self.drive('finish', '--apply')))

    def test_a_dry_window_owes_nothing(self):
        self.to_window()
        self.dry('window')
        self.assertIn('window (dry run) since', self.read(LOCK))
        self.assertIn('none of the', self.owed_says(0))

    def test_a_missing_state(self):
        self.two()
        self.assertRegex(self.read('e/state'), r'^\d+ plan passed\n')
        (self.t / 'old/state').unlink()
        self.assertIn(tr.OLD, self.look())


class PowerCut(Owed):
    """o55's runs lie in the same folder, and its driver uses the same functions."""
    def test_its_runs_are_named_with_its_driver(self):
        self.two()
        self.ok(self.drive('finish', '--apply'))
        name = 'power-cut-20261225-r2'
        fw.write(self.t / 'pc/run', name + '\n')
        fw.write(self.t / 'pc/state', '1 plan passed\n2 window started\n3 cut-01 passed\n')
        self.assertIn('tools/lab/power-cut-window.sh finish --run %s --evidence ~/pc --apply' % name, self.look()[name])
        fw.write(self.t / 'pc/state', '1 plan passed\n2 window started\n3 j0 passed\n4 finish passed\n')
        self.assertIn('none of the', self.owed_says(0))

    def test_the_functions_are_in_one_file(self):
        text = fw.WINDOW.read_text()
        for f in ('owing', 'debt_of', 'known_runs', 'take_lock', 'note_lock', 'fence_owed'):
            self.assertNotIn('\n%s() {' % f, text)
            self.assertIn('\n%s() {' % f, (fw.HERE / 'fence-owed.sh').read_text())
        self.assertIn('tools/lab/fence-owed.sh', text.split('FENCE_TOOLS=(')[1].split(')')[0])


class Close(tr.CloseByHand):
    def test_refused_while_a_stop_is_still_to_come(self):  # W2
        self.owed(down=False)
        self.journal('intent rocky-stopped', ago=5)
        self.env['HFS_FENCE_SETTLE'] = '240'
        self.refused('may still stop')
        self.vm('stop', 'rocky')
        self.assertEqual(list(self.look()), [fw.RUN])
        self.assertIn(fe.HEALTHY, self.ok(self.drive('finish', '--apply')))

    def test_after_that_time_it_looks_again(self):  # W2
        self.owed(down=False)
        self.journal('intent rocky-stopped', ago=300)
        self.env['HFS_FENCE_SETTLE'] = '240'
        self.ok(self.close('--apply'))

    def test_a_lost_journal_is_no_proof_that_none_is_to_come(self):  # W2
        self.owed(down=False)
        self.env['HFS_FENCE_SETTLE'] = '240'
        self.refused('may still stop')

    def test_without_hfs_fence(self):  # Y1
        self.stuck()
        shutil.rmtree(self.t / ('hfs-' + fw.RUN))
        self.assertIn('differs from the reviewed fill', self.ok(self.drive('finish', '--apply'), 2))
        self.ok(self.close('--apply'))
        self.assertEqual(self.look(0), {})

    def test_a_changed_script_still_refuses(self):  # Y1
        self.stuck()
        plan = self.read('e/plan.sha256sums')
        fw.write(self.t / 'e/plan.sha256sums', '0' * 64 + plan[64:])
        self.refused('differs from the reviewed fill')

    def test_the_word_of_the_sheet_is_no_reason(self):  # Y3
        self.owed(down=False)
        self.refused('needs a reason', why='REASON')


class Sheet(unittest.TestCase):
    def test_5_1(self):
        part = dr.SHEET.read_text().split('### 5.1 ')[1].split('### 5.2 ')[0]
        self.assertLess(part.index('another kernel'), part.index('| `Rocky is not healthy`'))  # Y2
        for want in ('is not there', 'OWES FINISH ?', 'NO RECORD', 'git stash', 'the user who ran the window'):
            self.assertIn(want, part)

    def test_a_full_disk_has_its_row(self):  # zc5, batch review 7 N8
        part = dr.SHEET.read_text().split('### 5.1 ')[1].split('### 5.2 ')[0]
        row = [l for l in part.splitlines() if l.startswith('| `cannot be written`')]
        self.assertEqual(len(row), 1, 'one row for the messages of fence-window.sh')
        for want in ('`cannot write`', '`does not take the line`', '.hfs-fence.lock', 'f3.txt', 'driver.log', 'Rocky stays down', '`owed`'):
            self.assertIn(want, row[0])
        for message in ('cannot be written: the lines above', 'f3.txt cannot be written', 'cannot write $E/driver.log', 'does not take the line'):
            self.assertIn(message, (fw.HERE / 'fence-window.sh').read_text() + (fw.HERE / 'fence-host.sh').read_text())


class Language(Owed):  # X5
    def test_sha256sum_speaks_english(self):
        self.owed()
        fw.write(self.t / 'bin/sha256sum', '#!/bin/sh\n[ "$LC_ALL" = C ] || exec /usr/bin/sha256sum "$@" 2>&1 | sed s/FAILED/FEHLSCHLAG/\nexec /usr/bin/sha256sum "$@"\n')
        plan = self.read('e/plan.sha256sums')
        fw.write(self.t / 'e/plan.sha256sums', '0' * 64 + plan[64:])
        self.assertIn('git checkout ', self.ok(self.drive('finish', '--apply'), 2))


def load_tests(loader, _tests, _pattern):
    """Close reuses CloseByHand's helpers, not its tests."""
    suite = unittest.TestSuite()
    for c in (Found, LockThatCannotBeWritten, FullDisk, LockLines, JournalDebt, OtherDrivers, StateAndJournal, PowerCut, Close, Sheet, Language):
        names = [n for n in vars(c) if n.startswith('test')]
        suite.addTests(c(n) for n in names)
    return suite


if __name__ == '__main__':
    unittest.main()
