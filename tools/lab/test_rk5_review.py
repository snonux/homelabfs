"""Attacks of the independent review of rk5-canary-kind (e7a22722).

test_r<N>_* are its findings and red until settled; the others are guards. Fake
hosts only.

    python3 -B -m unittest discover -s tools/lab -p test_rk5_review.py -v
"""
from pathlib import Path
import hashlib
import json
import re
import shutil
import subprocess
import unittest

import canary_kind_record as rec
import test_canary_kind as ck
import test_nfs7_tools as T

HERE = Path(__file__).resolve().parent
CR = ck.CR
W = 'nfs7-20261224-r9'
LINE = 'pid 1, %s canary-watch since 2026-12-24T10:00:00Z, log %s/c/canary.log\n'
STEPS = ('intent prepare', 'result prepare rc=0', 'intent smoke', 'result smoke rc=0')


class Journal(ck.World):
    def setUp(self):
        super().setUp()
        self.lock.write_text(LINE % (CR, self.t))

    def owes(self, *lines):
        self.journal(*lines)
        out = self.sh('tools/lab/fence-window.sh owed --evidence %s/e' % self.t, None)
        self.assertIn('OWES CLEANUP ' + CR, out, 'an unfinished canary owes nothing: %s' % (lines,))

    def sh(self, text, rc=0):
        if rc is not None:
            return super().sh(text, rc)
        return subprocess.run(['bash', '-c', text], env=self.env, cwd=ck.REPO, text=True, stdin=subprocess.DEVNULL,
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120).stdout

    # D13: "every journaled step but W0, until undone".

    def test_r1_the_results_of_the_window_s_last_steps(self):
        """'result W9 rc=0' settles a window; the text gives a canary one end only."""
        for step in ('W9', 'undo-w3'):
            with self.subTest(step):
                self.owes(*STEPS, 'intent ' + step, 'result %s rc=0' % step)

    def test_r2_an_empty_journal_beside_a_state_that_names_steps(self):
        """A missing journal is a debt then; one that a crash left empty is not."""
        (self.t / 'c/state.json').write_text(json.dumps({'prepare': {'outcome': 'passed'}, 'watch': {'outcome': 'passed'}}))
        self.assertIn('OWES', self.sh('tools/lab/fence-window.sh owed --evidence %s/e' % self.t, None))
        (self.t / 'c/journal').write_text('')
        self.assertIn('OWES CLEANUP ' + CR, self.sh('tools/lab/fence-window.sh owed --evidence %s/e' % self.t, None))

    def test_damaged_lines(self):
        for last in ('intent', 'intent watch extra words', 'intent vol a', 'intent undone', 'attempt undone', 'undone-not', 'Undone',
                     'result prepare rc=1', 'result watch rc=0', 'rocky-seen-running', 'intent W0', 'result W0 rc=0'):
            with self.subTest(last):
                self.journal(*STEPS, last)
                self.assertIn('OWES', self.sh('tools/lab/fence-window.sh owed --evidence %s/e' % self.t, None))

    def test_the_line_of_the_lock(self):
        """Whatever its first line says, the journal decides while the folder is there."""
        self.journal(*STEPS)
        for text in (LINE % (CR, self.t),
                     'pid 1, %s canary-cleanup since x, owes nothing, log %s/c/canary.log\n' % (CR, self.t),
                     'pid 1, %s gate-cleanup since x, owes nothing, log %s/c/guestgate.log\n' % (CR, self.t),
                     'pid 1, %s W9 (dry run) since x, owes nothing, log %s/c/W9.log\n' % (CR, self.t),
                     'owes a rollback: %s, log %s/c/journal\n' % (CR, self.t),
                     'owes a finish: %s, log %s/c/journal\n' % (CR, self.t)):
            with self.subTest(text):
                self.lock.write_text(text)
                out = self.owed()
                self.assertIn('OWES CLEANUP %s (' % CR, out)
                self.assertIn('canary-window.sh cleanup', out)

    def test_r3_close_line_under_a_window_s_name(self):
        """close-line looks at no plan: with a window's name it takes the canary's place
        in the lock, and the window's list knows no step of the canary."""
        self.journal(*STEPS, end='\n2026-12-24T10:0')
        self.assertIn('CLOSE-LINE ' + CR, self.owed())
        out = self.sh('tools/lab/nfs7-window.sh close-line --line 5 --run %s --evidence %s/c --apply' % (W, self.t), None)
        said = self.sh('tools/lab/fence-window.sh owed --evidence %s/e' % self.t, None)
        self.assertIn(CR, said, 'the canary is not named any more. close-line: %s\nowed: %s\nlock: %s' % (out[-300:], said, self.lock.read_text()))

    def test_r3_close_line_under_a_canary_s_name(self):
        """And the other way: Rocky, stopped by a window, is then named with a cleanup that starts no VM."""
        self.journal('intent W1b', 'intent rocky-stopped', 'result rocky-stopped rc=0', d='n', end='\n2026-12-24T10:0')
        self.lock.write_text('pid 1, %s W1b since x, log %s/n/W1b.log\n' % (W, self.t))
        self.assertIn('CLOSE-LINE ' + W, self.owed())
        lock = self.lock.read_text()
        out = self.sh('tools/lab/nfs7-window.sh close-line --line 4 --run %s --evidence %s/n --apply' % (CR, self.t), None)
        said = self.owed()
        self.assertIn('Rocky is stopped', said)
        # The cure refuses (C1), so line 4 stays unread and the window's way out is still
        # its own close-line first: the rollback cannot be named before that (the author
        # of the cure changed this assertion and said so). What must hold: the window is
        # named with its own tool and name, never as a canary, and nothing was written.
        self.assertIn('REFUSED', out)
        self.assertIn('is the folder of %s, not of %s' % (W, CR), out)
        self.assertEqual(self.lock.read_text(), lock)
        self.assertNotIn('closed-by-hand', (self.t / 'n/journal').read_text())
        self.assertIn('nfs7-window.sh close-line --line 4 --run %s ' % W, said, 'the way out of the window is not named any more')
        self.assertNotIn('canary-window.sh', said)
        self.assertNotIn(CR, said)
        # Closed under its own name, the way out that starts Rocky is named.
        self.sh('tools/lab/nfs7-window.sh close-line --line 4 --run %s --evidence %s/n --apply' % (W, self.t), None)
        said = self.owed()
        self.assertIn('Rocky is stopped', said)
        self.assertIn('nfs7-window.sh rollback', said, 'the way out that starts Rocky is not named any more')


class OldCheckout(ck.World):
    """fence-owed.sh and the window of origin/main at the branch's base, beside a canary."""
    BASE = 'b968371b23f391095d2feb0a4c72de08b61b50d8'

    def setUp(self):
        super().setUp()
        self.old = self.t / 'old'
        self.old.mkdir()
        text = subprocess.run('git -C %s archive %s tools/lab | tar -x -C %s' % (ck.REPO, self.BASE, self.old), shell=True, stderr=subprocess.PIPE, text=True)
        if text.returncode:
            self.skipTest('the base is not in this clone: ' + text.stderr)
        self.env['LAB0'] = str(self.old / 'tools/lab')

    def test_an_unfinished_canary_keeps_old_drivers_out(self):
        for i, text in enumerate((LINE % (CR, self.t), 'no run yet\nowes a cleanup: %s, log %s/c/journal\n' % (CR, self.t))):
            self.journal(*STEPS)
            for kind in ('gate', 'nfs7', 'fence', 'power'):
                with self.subTest(kind=kind, form=i):
                    self.lock.write_text(text)
                    p = subprocess.Popen(['bash', '-c', 'go() { :; }\n' + ck.OWING[kind], 'driver'], env=self.env, text=True,
                                         stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
                    out = p.communicate(timeout=60)[0]
                    self.assertNotEqual(p.returncode, 0, out)
                    self.assertIn('OWES FINISH ?', out)
                    self.assertEqual(self.lock.read_text(), text)

    def test_an_old_step_that_undoes_leaves_the_lab_closed(self):
        """It drops the canary's name and folder from the lock, but what stays still refuses."""
        self.journal(*STEPS)
        self.lock.write_text(LINE % (CR, self.t))
        self.sh('source "$LAB0/nfs7-window.sh"; RUN=%s E=$T/n RESULT_NAME=rollback APPLY=1; window_lock; journal undone; window_end' % W)
        kept = self.lock.read_text()
        self.assertNotIn(CR, kept)
        self.assertIn('OWES FINISH ?', self.owed())
        self.env['LAB0'] = str(HERE)
        self.assertIn('OWES FINISH ?', self.once('nfs7'))
        # The canary's own cleanup gets in and is named again; the mark of the loss stays.
        self.assertIn('OWES FINISH ?', self.canary('canary_lock cleanup; journal undone; canary_end cleanup'))
        self.assertIn(CR + ' canary-cleanup', self.lock.read_text())
        self.assertIn('OWES FINISH ?', self.owed())


class Names(unittest.TestCase):
    BAD = ('canary-20261218-r1/..', '../canary-20261218-r1', 'canary-20261218-r1 ', ' canary-20261218-r1', 'canary-20261218-r1;id', 'canary-20261218-r$(id)',
           'canary-20261218-r1234', 'canary-20261218-r', 'canary-2026121-r1', 'Canary-20261218-r1', 'canary-nfs7-20261218-r1', 'nfs7-canary-20261218-r1',
           'canary-20261218-r1|nfs7-20261218-r1', 'canary', '-', '--apply', 'canary-20261218-r*')
    LINES = ('canary-20261218-r1\n', 'canary-20261218-r1\n/../x', 'nfs7-x\ncanary-20261218-r1', 'canary-x\nnfs7-20261218-r1')
    TOOLS = {'nfs7-jail.sh': ('apply', '--apply'), 'nfs7-serve.sh': ('volume-init', '--name', 'w6', '--bin-sha', 'a' * 64, '--apply'),
             'nfs7-net.sh': ('switch-apply', '--apply'), 'nfs7-rocky.sh': ('prep-net', '--apply'), 'nfs7-client.sh': ('ns-up', '--py-sha', 'a' * 64, '--apply')}

    def refused(self, names):
        for tool, args in self.TOOLS.items():
            for name in names:
                with self.subTest(tool=tool, name=name):
                    t = rec.Tool(HERE, tool, {}, **({'base': '/var/tmp'} if 'client' in tool else {}))
                    self.addCleanup(t.keep.close)
                    before = sorted(str(p) for p in t.r.root.rglob('*'))
                    p = t.call(args[0], '--run', name, *args[1:])
                    self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
                    self.assertEqual(sorted(str(p) for p in t.r.root.rglob('*')), before)

    def test_crafted_names_change_nothing(self):
        self.refused(self.BAD)

    def test_r4_a_name_of_two_lines(self):
        """grep takes a name if one of its lines is one (jail, serve, net; as before rk5)."""
        self.refused(self.LINES)

    def test_the_last_run_counts(self):
        """--run twice: what a canary may do is asked of the name that is used."""
        for tool, args in (('nfs7-rocky.sh', ('lan-unpin', '--apply')), ('nfs7-net.sh', ('switch-apply', '--apply')), ('nfs7-rocky.sh', ('rollback', '--packages', '--apply'))):
            with self.subTest(tool=tool, args=args):
                t = rec.Tool(HERE, tool, {})
                self.addCleanup(t.keep.close)
                p = t.call(args[0], '--run', 'nfs7-20261218-r1', *args[1:], '--run', 'canary-20261218-r1')
                self.assertEqual(p.returncode, 2)
                self.assertIn('REFUSED', p.stdout + p.stderr)


class Keep(ck.World):
    """W0 of a later NFS window, with what a canary leaves: refused by its name, nothing read as a window's."""

    def judge(self, host, dirs='', keep='', entries=''):
        (self.t / 'read').write_text('== run dirs\n%s== keep\n%s== run dir entries\n%s== end\n' % (dirs, keep, entries))
        return self.sh('source "$LAB0/nfs7-window.sh"; RUN=%s E=$T/n; keep_ok $T/read %s; echo "rc=$?"' % (W, host))

    def test_what_a_canary_leaves_refuses_w0(self):
        self.assertIn('rc=0', self.judge('f3'))
        for host, journal in (('f3', 'jail.journal'), ('rocky', 'rocky.journal')):
            with self.subTest(host=host):
                out = self.judge(host, keep='D %s\nF %s/%s\nJ %s/%s 2026-12-24T10:00:00Z result jail-rollback rc=0\n' % (CR, CR, journal, CR, journal))
                self.assertIn(CR + ': not a run name', out)
                self.assertNotIn('rc=0\n', out)
                out = self.judge(host, dirs='/var/tmp/hfs-nfs7-%s\n' % CR, entries='D hfs-nfs7-%s\n' % CR)
                self.assertRegex(out, 'not a run directory name|a run directory on Rocky')
                self.assertNotIn('rc=0\n', out)


TK5_ROLLBACK = """rolled_back() {
	[ -f "$JOURNAL" ] || return 1
	grep -E ' intent (jail-apply|tester-make|self-test)$| result jail-rollback rc=0$' "$JOURNAL" | tail -n 1 | grep -q ' result jail-rollback rc=0$'
	if rolled_back; then
		for i in "$HEND" "$JEND" "$THEND" "$TJEND"; do
			! on_host "$i" || refuse "interface $i is there after this run's rollback came to its end: it is another run's; left as it is"
		if jail_up "$JAIL" || jail_up "$TJAIL"; then
			refuse "a jail is up after this run's rollback came to its end: it is another run's; left as it is"
		fi
		say "this run's rollback came to its end before; nothing is left"
	if jail_up "$JAIL" && [ "$(jls -j "$JAIL" path 2>/dev/null)" != "$RUNDIR" ]; then
		refuse "jail $JAIL is up with another path than $RUNDIR: it is another run's; left as it is"
""".splitlines()


class OldPaths(unittest.TestCase):
    """The apply paths that the recorder does not take: the code of jail and serve is
    main's but for the name, the usage, the one more key, and lines that a later review read."""

    # nfs7-serve.sh: 168 more lines since vk5 (the watcher's canary): the proof before a signal, the guard that asks
    # again, the dead-man's own lock, the launch. REVIEW-vk5.md (branch vk5-review-1) read them up to 70cd6a65; 81b121ac
    # changed two places after it (no PID named twice, an if-then), run on FreeBSD 15.1 as nobody and as root. They
    # are held by the hash of all of them in order: a line more, less or changed is red until somebody read it.
    # 175 since review 5 of tk5 (F4): two more, the `say` that never ends the tool and the `trap '' HUP PIPE` after a
    # launch, so that a start whose ssh is lost still starts its dead-man. Part 2 of REVIEW-tk5-watcher.md read all
    # 175 at c46a1ee2 merged with e4ba1310, and every other user of the tool (the guest gate, the NFS7 window).
    # 280 since vk5-alive (review vk5, Z1 to Z5; nobody has read these against a review yet): 111 new lines and 6 of
    # the 175 changed or gone (the hash of the 175 was 917f5828...). They are: alive's three answers and what goes by
    # them (live, gone, dead, not_known, mode_known, answers; start, stop with after_stop, hung, cleanup, the failed
    # restart); the dead-man's tick in parts (heartbeat_read, deadman_lives, not_known_said, the tries' count that
    # goes back); record_since and mono_again (the start only from a reading with the time since boot close before
    # and after); the journal line after SIGUSR1 that may fail; three more if-then forms for shellcheck 0.11.0; and
    # the reads with a bound (READ_MAX, ready_line, nfs-status in status).
    # 314 since vk5-gaps (review vk5, A1 to A4; the review's last look read the 280 at 082d7d90, hash c7fe001a...): 36
    # new lines and 4 of the 280 changed or gone. They are: journal and watchdog that decide nothing in the dead-man
    # (A3); the function `ps` with its limit PS_S (and ps alone under timeout where no file takes the answer) and
    # ps_late, the word of a dead-man that waits (A2); in alive the supervisor's PID, the ps that ended with an error
    # and the awk program with `[name]` and the supervisor's row (A1, A4); in after_stop refuse-all and the dead-man's
    # going home only if `dead && port_free` (A1).
    # 347 since B1 and B2 (review vk5-gaps; that review read the 314 at f00adbc1, hash 38b4d270...): 42 new lines and 9
    # of the 314 changed or gone. They are: the function `ps` again, with PS_SAY_S, PS_S = 30, PS_GONE_S, PS_ONE (ps
    # under its own `timeout -k`, in the background of the small shell, and a loop that writes the time beside it)
    # and ps_free (of one question one ps at a time; an answer that nobody took is dropped; a ps without a sign of
    # life is forgotten; the rest after a ps that had to be ended); ps_late with its word as an argument; in alive
    # the first question's exit status (124: no second question); in status one question.
    # 373 since C1 to C4 (second review of vk5-gaps-look, which read the 347 at 437af3dd): 43 new lines, 18 of those
    # changed or gone. They are: ps_dir (the directory of the questions: below /var/run for root, else checked by
    # ls -ldn), ps_take (the question's file by noclobber, its fifo), ps_held (the fifo says whether an earlier ps
    # lives); in ps, PS_ONE and ps_free the answer and exit status in the asker's own files, the fifo as 3, the rest
    # after a ps that was ended, mv in place of rm; in wait_exit the seconds.
    # 373 since C1 to C4 (second review of vk5-gaps-look, which read the 347 at 437af3dd): 43 new lines, 18 of those
    # changed or gone. They are: ps_dir (the directory of the questions: below /var/run for root, else checked by
    # ls -ldn), ps_take (the question's file by noclobber, its fifo), ps_held (the fifo says whether an earlier ps
    # lives); in ps, PS_ONE and ps_free the answer and exit status in the asker's own files, the fifo as 3, the rest
    # after a ps that was ended, mv in place of rm; in wait_exit the seconds.
    # 383 since D1 (third review, which read the 373 at 40d02671): 11 new lines, 2 of those changed or gone: ps_take
    # says 2 when the question's file takes no line, and ps then asks without a file.
    # 383 still, one of them changed (PS_ONE; no review has read it yet): its loop ends 5 s after the last moment of
    # `timeout -k`, so that a shell killed before the hand-over leaves no question that is under way for good.
    VK5_SERVE = 'e04def24b737456e06d24a7f01e193e8a25bea1797b28241ddefcd5632996d0e'

    def test_the_code_differs_only_there(self):
        def code(text):
            text = re.sub(r'(?ms)^usage\(\) \{.*?^\}\n', '', text)
            return [l for l in text.splitlines() if l.strip() and not l.lstrip().startswith('#')]
        # nfs7-jail.sh: 12 more lines since tk5 (reviews of tk5, D1 and E5), all in rollback, each held below: it leaves
        # a jail whose path is another run's, and takes nothing after its own rollback came to its end.
        for tool, lines in (('nfs7-jail.sh', 13), ('nfs7-client.sh', 1), ('nfs7-serve.sh', 383)):
            with self.subTest(tool):
                p = subprocess.run(['git', '-C', str(ck.REPO), 'show', OldCheckout.BASE + ':tools/lab/' + tool], text=True, capture_output=True)
                if p.returncode:
                    self.skipTest('the base is not in this clone')
                old, new = code(p.stdout), code((HERE / tool).read_text())
                more = [l for l in new if l not in old]
                self.assertEqual(len(more), lines, more)
                if tool == 'nfs7-serve.sh':
                    self.assertEqual(hashlib.sha256('\n'.join(more).encode()).hexdigest(), self.VK5_SERVE, more)
                    continue
                for l in more:
                    if l not in TK5_ROLLBACK:
                        self.assertRegex(l, r'nfs7\|canary|MORE_|nfs_logical_bytes')


if __name__ == '__main__':
    unittest.main()
