"""Reviewer's reproductions, round 4 (kept on the review branch, dropped at merge).

They print what happened and assert nothing.
"""
import os
import re
import signal
import subprocess
import unittest

import repro_7b5_2 as r2
import test_fence_window as fw
from test_fence_window import write

SHEET = fw.HERE.parent.parent / 'docs/lab/Fence-exercise-sheet.md'


def block():
    """The first bash block of 5.1, as the operator pastes it."""
    return re.search(r'### 5\.1 .*?```bash\n(.*?)```', SHEET.read_text(), re.S).group(1)


class Several(r2.Base):
    """r2's window was killed with Rocky down; one slip names another run."""
    def other(self, run, name, *args):
        return subprocess.run([str(fw.WINDOW), *args, '--run', run, '--evidence', str(self.t / name)], env=self.env,
                              text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)

    def look(self, title):
        out = subprocess.run(['bash', '-c', block()], cwd=self.t, env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT).stdout
        print('\n### 5.1 %s; rocky up: %s\n%s' % (title, bool(self.pid('rocky')), out), flush=True)

    def setUp(self):
        super().setUp()
        self.owed()                      # this run: window started, Rocky down, driver dead
        old = self.t / 'old'             # an earlier run of the same day, cancelled and finished
        r = self.other('fence-20261224-r7', 'old', 'plan', '--bin', str(self.t / 'hfs-fence'))
        self.assertEqual(r.returncode, 0, r.stdout)
        with open(old / 'state', 'a') as f:
            f.write('1 window started\n2 window failed\n3 finish passed\n')

    def test_slip_to_a_finished_run(self):
        self.look('before the slip')
        r = self.other('fence-20261224-r7', 'old', 'finish', '--apply')
        print('the slip:', r.returncode, r.stdout)
        self.look('after the slip')

    def test_slip_to_a_run_that_does_not_exist(self):
        r = self.other('fence-20261225-r1', 'none', 'finish', '--apply')
        print('the slip:', r.returncode, r.stdout)
        self.look('after the slip to no run')

    def test_step_of_a_new_run(self):
        r = self.other('fence-20261224-r8', 'new', 'plan', '--bin', str(self.t / 'hfs-fence'))
        r = self.other('fence-20261224-r8', 'new', 'facts')
        print('facts of the new run:', r.returncode, r.stdout[-300:])
        self.look('after facts of a new run')


class Order(r2.Base):
    def test_slow_calls(self):
        """Every ssh takes 3 s: can the window start with 60 s?"""
        self.to_window()
        self.head('/usr/bin/sleep 3\n')
        self.env['HFS_FENCE_LIMIT'] = '0'
        r = self.drive('window', '--apply')
        self.show('each call 3 s', (r.returncode, r.stdout[:900]))

    def test_too_old(self):
        self.to_window()
        self.head('case "$*" in *"rocky.lan who") /usr/bin/sleep 3 ;; esac\n')
        self.env['HFS_FENCE_CHECK_AGE'] = '1'
        r = self.drive('window', '--apply')
        self.show('too old', (r.returncode, r.stdout))
        print('state', self.read('e/state'), 'journal', self.read('e/journal'))

    def sync_fails(self, when):
        self.to_window()
        write(self.t / 'bin/sync', '#!/bin/sh\necho "$*" >>"$T/syncs"\n%s\nexec /usr/bin/sync "$@"\n' % when)
        r = self.drive('window', '--apply')
        self.show('sync fails: ' + when, (r.returncode, r.stdout))
        print('journal', self.read('e/journal'))

    def test_sync_of_the_stop(self): self.sync_fails('tail -n 1 "$1" | grep -q "intent rocky-stopped" && exit 1')
    def test_sync_after_the_stop(self): self.sync_fails('tail -n 1 "$1" | grep -q "result rocky-stopped" && exit 1')
    def test_sync_of_the_guest(self): self.sync_fails('tail -n 1 "$1" | grep -q "intent guest-started" && exit 1')

    def test_power_cut_right_after_the_stop_request(self):
        """Only what was synced is left: here, what the files held at the last sync."""
        self.to_window()
        write(self.t / 'bin/sync', '#!/bin/sh\nfor f; do [ -d "$f" ] || cp "$f" "$T/disk-$(basename "$f")"; done\n')
        p = self.bg('window', '--apply')
        self.until(lambda: 'stop rocky' in self.calls(), p)
        os.killpg(p.pid, signal.SIGKILL)
        p.wait()
        for n in ('state', 'journal'):
            write(self.t / 'e' / n, self.read('disk-' + n))
        r = self.drive('finish', '--apply')
        while 'another driver' in r.stdout:
            r = self.drive('finish', '--apply')
        self.show('power cut after the stop request', (r.returncode, r.stdout))


if __name__ == '__main__':
    unittest.main()
