"""What the operator reads (task 7b5, review round 3, S1 and T1 to T7).

A dry run must never look like a step that was done, least of all while Rocky
is down. Same fakes as test_fence_window.py.
"""
import os
import re
import signal
import subprocess
import time
import unittest

import test_fence_endings as fe
import test_fence_window as fw

SHEET = fw.REPO / 'docs/lab/Fence-exercise-sheet.md'
DRY = 'RESULT DRY RUN %s: nothing was done'


def look_first():
    """5.1's block that only reads, as the operator pastes it."""
    return SHEET.read_text().split('### 5.1 ')[1].split('```bash\n')[1].split('```')[0]


class Round3(fe.Endings):
    def dry(self, action, *args, failed=False):
        """A dry run: its last line, its own exit code, nothing done."""
        before = (self.calls(), self.keys.read_bytes(), self.root.exists(), self.read('e/state'), self.pid('rocky'))
        out = self.ok(self.drive(action, *args), 1 if failed else 3)
        self.assertEqual(out.splitlines()[-1], DRY % action + (', and a check FAILED' if failed else ''))
        self.assertNotIn('RESULT PASS', out)
        self.assertEqual(before, (self.calls(), self.keys.read_bytes(), self.root.exists(), self.read('e/state'), self.pid('rocky')))
        return out

    def head(self, lines):
        """Lines that the fake ssh runs first."""
        fw.write(self.t / 'bin/ssh', fw.SSH.replace('#!/bin/sh\n', '#!/bin/sh\n' + lines, 1))

    def short(self):
        """A window without any case."""
        self.to_window()
        self.env['HFS_FENCE_LIMIT'] = '0'


class DryRun(Round3):  # S1
    def test_finish_while_rocky_is_down(self):
        """The reviewer's first way: --apply was forgotten."""
        self.owed()
        self.assertIn('Rocky on f3 now: stopped', self.dry('finish'))
        self.assertIn('restrict', self.keys.read_text())
        self.assertIn(fe.HEALTHY, self.ok(self.drive('finish', '--apply')))
        self.assertRegex(self.read('e/state'), r'(?m)^\d+ finish passed$')

    def test_the_log_after_a_driver_killed_behind_the_stop(self):
        """His second way: 2.4's dry run stands in the log that 5.1 shows."""
        self.short()
        self.dry('window')
        fw.write(self.t / 'f3/sleep', '#!/bin/sh\nexec /usr/bin/sleep 0.5\n')
        p = self.bg('window', '--apply')
        self.until(lambda: "'stop-rocky'" in self.read('ssh'), p)
        os.killpg(p.pid, signal.SIGKILL)
        p.wait()
        # The call behind the stop is in a session of its own and goes on for its 0.5 s. It
        # still writes the log that is read here, and into the directory that the cleanup removes.
        self.assertEqual(self.settled(), [], 'what the killed driver left does not end')
        self.assertNotRegex(self.log(), 'RESULT PASS (window|finish)')
        self.assertNotIn('finish passed', self.read('e/state'))

    def test_every_step(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        self.ok(self.drive('facts'))
        self.dry('install')
        self.ok(self.drive('install', '--apply'))
        for action in ('window', 'finish', 'uninstall'):
            self.dry(action)
        self.assertIn('Rocky on f3 now: running', self.dry('finish'))

    def test_a_state_that_was_not_read_is_said(self):
        self.owed()
        self.fault('snapshot', 'fail', 9)
        self.assertIn('Rocky on f3 now: NOT READ', self.dry('finish'))

    def test_a_failed_check_is_no_good_dry_run(self):
        self.to_window()
        fw.write(self.t / 'swap', '4')
        self.assertIn('FAIL f3 swap 0', self.dry('window', failed=True))

    def test_uninstall_claims_nothing(self):
        self.owed()
        out = self.dry('uninstall', failed=True)
        self.assertNotIn('the key is off', out)
        self.assertIn('finish has not passed', out)
        self.dry('uninstall', '--reviewed')


class Text(Round3):  # S1, T4
    def test_what_must_be_repeated_has_apply(self):
        sheet, driver = SHEET.read_text(), fw.WINDOW.read_text()
        self.assertNotRegex(sheet, r'(?i)repeat(?:ed)?:?\s+`(?:finish|uninstall)(?![^`]*--apply)')
        self.assertNotRegex(sheet, r'`uninstall --reviewed`')
        self.assertNotRegex(driver, r'(?:repeat|run) (?:finish|uninstall)(?! --apply)')
        self.assertNotIn('repeat $ACTION', driver)

    def test_the_sheet_judges_by_the_state_file(self):
        """Not by a RESULT line: 5.1 asks `owed`, which reads every state (round 4)."""
        part = SHEET.read_text().split('### 5.1 ')[1].split('### 5.2 ')[0]
        self.assertIn('fence-window.sh owed', part)
        self.assertRegex(SHEET.read_text().split('## 2. ')[0], r'`state` has\s+a `window` line and no `finish passed`')
        self.assertNotRegex(part, r'no\s+`RESULT PASS`')

    def test_the_block_of_5_1_works_from_anywhere(self):
        """After a reboot: no $RUN, and the driver called from another directory."""
        self.owed()
        self.dry('finish')
        def look():
            text = look_first().replace('tools/lab', str(fw.HERE)).strip() + ' --evidence %s' % (self.t / 'e')
            return subprocess.run(['bash', '-c', text], cwd='/', env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=30).stdout
        out = look()
        self.assertRegex(out, r'^OWES FINISH %s .* finish --run %s .*--apply\n$' % (fw.RUN, fw.RUN))
        self.assertNotIn('A DRIVER LIVES', out)
        self.ok(self.drive('finish', '--apply'))
        # Any number: the real evidence in docs/lab/results counts too.
        self.assertRegex(look(), r'^none of the \d+ runs in .*%s.* owes a finish\n$' % self.t)


class CheckIsFresh(Round3):  # T1
    def test_the_process_check_is_the_last(self):
        self.short()
        seen = len(self.read('ssh').splitlines())
        self.ok(self.drive('window', '--apply'), 1)
        calls = self.read('ssh').splitlines()[seen:]
        last = max(i for i, l in enumerate(calls) if '-- before-stop' in l or "-- 'before-stop'" in l)
        stop = next(i for i, l in enumerate(calls) if "'stop-rocky'" in l)
        # rocky_stop's own: replication, who, iormesh.
        self.assertLessEqual(len(calls[last + 1:stop]), 3, calls[last:stop + 1])

    def test_an_old_check_cancels(self):
        self.short()
        self.env['HFS_FENCE_CHECK_AGE'] = '2'
        self.head('case "$*" in *" who") sleep 4 ;; esac\n')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertEqual(self.calls(), [], out)
        self.assertIn('CANCELLED: Rocky was not asked to stop', out)
        self.assertNotIn('intent rocky-stopped', self.read('e/journal'))
        self.assertNotIn('restrict', self.keys.read_text())
        self.assertIn(fe.HEALTHY, out)
        self.assertEqual(out.splitlines()[-1], 'RESULT STOP window')


class Small(Round3):
    def test_the_other_guests_are_read_again(self):  # T2
        """Two single failed calls, and no guest anywhere."""
        self.owed()
        self.journal('intent guest-started')
        self.fast_sleep()
        self.head('case "$*" in *guests-down*) [ -e "$T/g1" ] || { : >"$T/g1"; exit 255; } ;;\n'
                  '*" f3 doas -n /bin/sh -s") if [ -e "$T/g1" ]; then if [ -e "$T/g2" ]; then [ -e "$T/g3" ] || { : >"$T/g3"; exit 255; }; else : >"$T/g2"; fi; fi ;; esac\n')
        out = self.ok(self.drive('finish', '--apply'))
        self.assertTrue((self.t / 'g3').exists())
        self.assertIn(fe.HEALTHY, out)

    def test_a_changed_checkout_names_the_debt(self):  # T5
        self.to_window()
        plan = self.read('e/plan.sha256sums')
        changed = '0' * 64 + plan[64:]
        fw.write(self.t / 'e/plan.sha256sums', changed)
        self.assertNotIn('ROCKY MAY BE DOWN', self.ok(self.drive('finish', '--apply'), 2))
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        out = self.ok(self.drive('finish', '--apply'), 2)
        self.assertIn('differs from the reviewed fill', out)
        self.assertIn('ROCKY MAY BE DOWN', out)
        self.assertIn(self.read('e/commit').strip(), out)
        self.assertRegex(self.read('e/commit'), r'^([0-9a-f]{40}|unknown)\n$')

    def fake_sync(self):
        """The real sync behind a recorder; $T/no-sync names a file it fails for."""
        fw.write(self.t / 'bin/sync', '#!/bin/sh\n'
                 'echo "$* : started $(grep -c "window started" "$T/e/state") asked $(cat "$T/e/journal" 2>/dev/null | grep -c "intent rocky-stopped")'
                 ' stopped $(cat "$T/calls" 2>/dev/null | grep -c "stop rocky")" >>"$T/synced"\n'
                 'if [ -s "$T/no-sync" ]; then case "$*" in *"$(cat "$T/no-sync")"*) exit 1 ;; esac; fi\nexec /usr/bin/sync "$@"\n')

    def test_both_marks_are_on_disk_before_the_stop(self):  # T6
        self.short()
        self.fake_sync()
        self.ok(self.drive('window', '--apply'), 1)
        synced = self.read('synced')
        self.assertRegex(synced, r'(?m)^\S*e/state .*: started 1 asked 0 stopped 0$')
        self.assertRegex(synced, r'(?m)^\S*e/journal .*: started 1 asked 1 stopped 0$')

    def no_sync(self, name):
        self.short()
        self.fake_sync()
        fw.write(self.t / 'no-sync', name)
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertEqual(self.calls(), [], out)
        self.assertIn('CANCELLED: Rocky was not asked to stop', out)
        self.assertNotIn('restrict', self.keys.read_text())
        self.assertIn(fe.HEALTHY, out)

    def test_a_start_that_cannot_be_kept_cancels(self): self.no_sync('e/state')  # T6
    def test_a_stop_request_that_cannot_be_kept_cancels(self): self.no_sync('e/journal')  # T6

    def test_a_cancel_for_a_guests_session_stops_no_guest(self):  # T7
        self.to_window()
        fw.write(self.t / 'extra-ps', '77 vm console hfs-test1')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('processes name hfs-test1', out)
        self.assertNotIn('Tell Paul', out)
        self.assertNotIn("'stop-lab'", self.read('ssh'))
        self.assertIn(fe.HEALTHY, out)

    def test_a_session_still_bars_the_start(self):  # T7 must not weaken this
        self.owed()
        fw.write(self.t / 'extra-ps', '77 vm console hfs-test1')
        out = self.ok(self.drive('finish', '--apply'), 1)
        self.assertIn('processes name hfs-test1', out)
        self.assertNotIn('start rocky', self.calls())
        self.assertTrue(re.search('Rocky on f3 now: stopped', out))


if __name__ == '__main__':
    unittest.main()
