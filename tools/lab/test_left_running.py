"""left_running.py: what a test left running in its directory is found, waited for and ended."""
import os
import shutil
import subprocess
import sys
import tempfile
import time
import unittest

import left_running

# A child in a session of its own, as a killed driver leaves one: it writes into its
# directory until it is told to end, or for ever.
WRITER = '''import os, sys, time
d, seconds = sys.argv[1], float(sys.argv[2])
end = time.time() + seconds
n = 0
while time.time() < end:
    n += 1
    with open(os.path.join(d, 'sub', 'f%d' % n), 'w') as f:
        f.write('x')
    time.sleep(0.001)
'''


@unittest.skipUnless(os.path.isdir('/proc/self'), 'no /proc: what a test left running is not known here')
class LeftRunning(unittest.TestCase):
    def setUp(self):
        self.t = tempfile.mkdtemp(prefix='left-')
        os.mkdir(os.path.join(self.t, 'sub'))

    def writer(self, seconds, how):
        """HOW the process names the directory: by its command line, its environment or its working directory."""
        args, env, cwd = [self.t, str(seconds)], dict(os.environ), None
        if how == 'environ':
            self.addCleanup(shutil.rmtree, os.path.join(tempfile.gettempdir(), 'sub'), True)  # its own, beside the directory
            os.makedirs(os.path.join(tempfile.gettempdir(), 'sub'), exist_ok=True)
            args, env, cwd = ['.', str(seconds)], dict(os.environ, HFS_TEST_DIR=self.t), tempfile.gettempdir()
        if how == 'cwd':
            args, cwd = ['.', str(seconds)], self.t
        p = subprocess.Popen([sys.executable, '-c', WRITER, *args], env=env, cwd=cwd, start_new_session=True)
        self.addCleanup(p.wait)
        self.addCleanup(lambda: p.poll() is None and p.kill())
        return p

    def test_it_waits_for_a_writer_that_ends_and_the_directory_goes(self):
        for how in ('cmdline', 'environ', 'cwd'):
            with self.subTest(how=how):
                p = self.writer(0.5, how)
                self.assertEqual(left_running.pids(self.t), [p.pid])
                self.assertEqual(left_running.wait(self.t, 0), [p.pid])
                self.assertEqual(left_running.wait(self.t, 30), [])
                p.wait()
        shutil.rmtree(self.t)  # no error is ignored: nothing writes any more

    def test_the_cleanup_ends_a_writer_that_would_not_end(self):
        p = self.writer(900, 'cmdline')
        kept = self.writer(900, 'cwd')
        self.assertEqual(left_running.wait(self.t, 0.2, but=[str(kept.pid)]), [p.pid])
        begin = time.monotonic()
        self.assertEqual(left_running.end(self.t), [])
        self.assertLess(time.monotonic() - begin, 10)
        self.assertEqual((p.wait(), kept.wait()), (-9, -9))
        shutil.rmtree(self.t)

    def test_a_directory_of_another_test_is_not_touched(self):
        other = tempfile.mkdtemp(prefix='left-')
        self.addCleanup(shutil.rmtree, other)
        os.mkdir(os.path.join(other, 'sub'))
        mine, self.t = self.t, other
        p = self.writer(900, 'cmdline')
        self.t = mine
        self.assertEqual((left_running.pids(self.t), left_running.end(self.t)), ([], []))
        self.assertIsNone(p.poll())
        self.assertEqual(left_running.end(other), [])
        shutil.rmtree(self.t)


if __name__ == '__main__':
    unittest.main()
