"""Reviewer's reproductions, round 2, second part (never committed)."""
import os
import signal
import subprocess
import tempfile
import time
import unittest

import repro_7b5_2 as r2
import test_fence_window as fw
from test_fence_window import write


class B2(r2.Base):
    def one(self, name, value):
        self.to_window()
        write(self.t / name, value)
        r = self.drive('window', '--apply')
        self.show('B2 %s %s' % (name, value), (r.returncode, r.stdout))
        self.assertEqual(self.calls(), [])

    def test_swap(self): self.one('swap', '4096')
    def test_iom1(self): self.one('other-iom1', '1')


class B3(r2.Base):
    def test_start_hangs_in_the_windows_finish(self):
        self.to_window()
        write(self.t / 'defect', 'false-stopped')
        self.fault('start-rocky', 'hang', 99)
        self.env.update(HFS_FENCE_VMS_CALL='8', HFS_FENCE_RETRY='20')
        t0 = None
        p = self.bg('window', '--apply')
        self.until(lambda: "'start-rocky'" in self.read('ssh'), p, 120)
        t0 = time.time()
        for s in (signal.SIGINT, signal.SIGTERM):
            os.killpg(p.pid, s)
        out = p.communicate(timeout=120)[0]
        self.show('B3, ended %.0f s after the first hang' % (time.time() - t0), (p.returncode, out))


class B4(r2.Base):
    def one(self, call, guest=False):
        self.owed(guest)
        if guest:
            self.suspend()
        self.fault(call, 'fail')
        self.fast_sleep()
        r = self.drive('finish', '--apply')
        self.show('B4 one failure at ' + call, (r.returncode, r.stdout[-300:]))
        self.assertEqual(r.returncode, 0)

    def test_resume(self): self.one('resume', True)
    def test_snapshot(self): self.one('snapshot')
    def test_start(self): self.one('start-rocky')


class Section9(unittest.TestCase):
    def test_kill_test_with_a_base(self):
        with tempfile.TemporaryDirectory(dir='/home/user/homelabfs', prefix='kill-base-') as d:
            env = dict(os.environ, TMPDIR=d, HFS_FILESTORE_KILL_BASE=d)
            r = subprocess.run(['go', 'test', '-count=1', '-v', '-run', 'TestKilledWriter', './internal/fencebroker/filestore'],
                               cwd='/home/user/homelabfs', env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            print('\n### section 9 kill test with a base:', r.stdout[-700:])


if __name__ == '__main__':
    unittest.main()
