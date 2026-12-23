"""Reviewer's reproduction, round 2: one Ctrl-\\ (never committed)."""
import os
import signal
import subprocess
import time
import unittest

import repro_7b5_2 as r2
from test_fence_window import write


class Quit(r2.Base):
    def one(self, action, ready, prepare, sig=signal.SIGQUIT):
        prepare()
        self.env.update(HFS_FENCE_RETRY='60', HFS_FENCE_TICK='1')
        p = self.bg(action, '--apply')
        self.until(ready, p, 120)
        at = self.log().splitlines()[-1:]
        os.killpg(p.pid, sig)
        out = p.communicate(timeout=200)[0]
        time.sleep(1)
        left = subprocess.run(['pgrep', '-af', 'fence-window.sh.*' + str(self.t)], text=True, stdout=subprocess.PIPE).stdout
        print('\n### %s, one %s; log at that moment: %s\nrc %s; terminal ends: %r\nlog ends:\n%s\nstate: %s\nrocky up: %s; guest up: %s; drivers left: %r' % (
            action, sig.name, at, p.returncode, out[-200:], self.log()[-700:], self.read('e/state').split('\n')[-3:],
            bool(self.pid('rocky')), bool(self.pid('hfs-test0')), left), flush=True)

    def test_finish_alone(self):
        def prepare():
            self.owed()
            self.fault('snapshot', 'fail', 6)
        self.one('finish', (self.t / 'e/finish/f3.txt').exists, prepare)

    def test_the_windows_finish(self):
        def prepare():
            self.to_window()
            self.env['HFS_FENCE_LIMIT'] = '0'
            self.fault('start-rocky', 'fail', 3)
        self.one('window', lambda: "'start-rocky'" in self.read('ssh'), prepare)


if __name__ == '__main__':
    unittest.main()
