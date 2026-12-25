"""left_running.py: what a test left running in its directory is found, waited for and ended;
and nothing else is: it refuses every directory that is not a test's own."""
import os
import pwd
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest import mock

import left_running

HERE = os.path.dirname(os.path.abspath(__file__))

# A child in a session of its own, as a killed driver leaves one: it writes into its
# directory (from the environment, or the first argument) until its time ends or it is told to.
WRITER = '''import os, sys, time
d, seconds = os.environ.get('HFS_TEST_DIR') or sys.argv[1], float(sys.argv[2])
end = time.time() + seconds
n = 0
while time.time() < end and not os.path.exists(os.path.join(d, 'stop')):
    n += 1
    with open(os.path.join(d, 'sub', 'f%d' % n), 'w') as f:
        f.write('x')
    time.sleep(0.001)
'''

# A process whose parent names the directory asks for the directory's end.
CHILD = '''import sys
sys.path.insert(0, sys.argv[1])
import left_running
print(left_running.pids(sys.argv[2]), left_running.end(sys.argv[2], 2))
'''
PARENT = 'import subprocess, sys\nsys.exit(subprocess.call([sys.executable, "-c", sys.argv[1], sys.argv[2], sys.argv[3]]))\n'


class Own(unittest.TestCase):
    """A directory from mkdtemp, with 'sub' in it; nothing is made beside it."""

    def setUp(self):
        self.t = self.made()

    def made(self):
        t = tempfile.mkdtemp(prefix='left-')
        os.mkdir(os.path.join(t, 'sub'))
        return t

    def writer(self, seconds, how, t=None):
        """HOW the process names the directory: by its command line, its environment or its working directory."""
        t = t or self.t
        args, env, cwd = [t, str(seconds)], dict(os.environ), None
        if how == 'environ':
            args, env = ['', str(seconds)], dict(os.environ, HFS_TEST_DIR=t)
        if how == 'cwd':
            args, cwd = ['.', str(seconds)], t
        p = subprocess.Popen([sys.executable, '-c', WRITER, *args], env=env, cwd=cwd, start_new_session=True)
        self.addCleanup(p.wait)
        self.addCleanup(lambda: p.poll() is None and p.kill())
        return p


@unittest.skipUnless(os.path.isdir('/proc/self'), 'no /proc: what a test left running is not known here')
class LeftRunning(Own):
    def test_it_waits_for_a_writer_that_ends_and_the_directory_goes(self):
        for how in ('cmdline', 'environ', 'cwd'):
            with self.subTest(how=how):
                # It is told to end after the first two looks: a time of its own could pass before them.
                p, stop = self.writer(900, how), os.path.join(self.t, 'stop')
                self.assertEqual(left_running.pids(self.t), [p.pid])
                self.assertEqual(left_running.wait(self.t, 0), [p.pid])
                teller = threading.Timer(0.3, lambda: open(stop, 'w').close())
                teller.start()
                self.assertEqual(left_running.wait(self.t, 60), [])
                teller.join()
                self.assertEqual(p.wait(), 0)
                os.unlink(stop)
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
        other = self.made()
        p = self.writer(900, 'cmdline', other)
        self.assertEqual((left_running.pids(self.t), left_running.end(self.t)), ([], []))
        self.assertIsNone(p.poll())
        self.assertEqual(left_running.end(other), [])
        shutil.rmtree(other)
        shutil.rmtree(self.t)

    def test_a_sibling_with_the_same_beginning_is_not_touched(self):
        """/tmp/x1 is not /tmp/x12: the match ends at a path boundary."""
        sibling = self.t + '2'
        os.mkdir(sibling)  # a name of this test's own: mkdtemp's, and one character
        os.mkdir(os.path.join(sibling, 'sub'))
        writers = [self.writer(900, how, sibling) for how in ('cmdline', 'environ', 'cwd')]
        self.assertEqual((left_running.pids(self.t), left_running.end(self.t)), ([], []))
        self.assertEqual([p.poll() for p in writers], [None] * 3)
        self.assertEqual(left_running.end(sibling), [])
        shutil.rmtree(sibling)
        shutil.rmtree(self.t)

    def test_an_ancestor_that_names_the_directory_is_never_killed(self):
        p = subprocess.run([sys.executable, '-c', PARENT, CHILD, HERE, self.t], env=dict(os.environ, HFS_TEST_DIR=self.t),
                           text=True, stdout=subprocess.PIPE, timeout=120)
        self.assertEqual((p.returncode, p.stdout), (0, '[] []\n'))
        shutil.rmtree(self.t)

    def test_a_pid_that_is_another_process_by_now_is_not_hit(self):
        """The second look, right before the signal: the start time is not that of the process that was found."""
        p = self.writer(900, 'cmdline')
        found = left_running._found(self.t)
        self.assertEqual(list(found), [p.pid])
        left_running._kill(p.pid, found[p.pid] + 1, self.t)
        with mock.patch.object(left_running, '_names', return_value=False):  # or it names the directory no more
            left_running._kill(p.pid, found[p.pid], self.t)
        time.sleep(0.2)
        self.assertIsNone(p.poll())
        left_running._kill(p.pid, found[p.pid], self.t)
        self.assertEqual(p.wait(), -9)
        shutil.rmtree(self.t)


class Refused(Own):
    """No process is looked at, and none is killed, for a directory that is not a test's own."""

    def refused(self, directory, why):
        p = self.writer(900, 'cmdline')
        with mock.patch.object(left_running, '_found', side_effect=AssertionError('it looked at processes')):
            for f in (left_running.pids, lambda d: left_running.wait(d, 0), lambda d: left_running.end(d, 0)):
                with self.assertRaisesRegex(ValueError, why):
                    f(directory)
        self.assertIsNone(p.poll())

    def test_the_empty_string(self): self.refused('', 'no absolute')

    def test_the_root(self): self.refused('/', 'not below the temporary directory')

    def test_the_temporary_directory(self):
        self.refused(tempfile.gettempdir(), 'not below the temporary directory')
        self.refused(tempfile.gettempdir() + '/', 'no absolute, normalised')

    def test_a_home(self):
        """The user's own, from the password file: the fixtures of other tests here set HOME
        to a directory from mkdtemp, and that one would rightly be taken."""
        self.refused(pwd.getpwuid(os.getuid()).pw_dir, 'not below|does not end|No such file')

    def test_a_relative_path(self):
        self.refused(os.path.relpath(self.t), 'no absolute')
        self.refused(os.path.basename(self.t), 'no absolute')

    def test_a_path_that_is_not_normalised(self):
        self.refused(self.t + '/', 'no absolute, normalised')
        self.refused(self.t + '/../' + os.path.basename(self.t), 'no absolute, normalised')
        self.refused('/' + self.t, 'no absolute, normalised')

    def test_a_name_that_mkdtemp_did_not_give(self):
        self.refused(os.path.join(self.t, 'sub'), 'does not end as a name of mkdtemp')

    def test_a_directory_that_is_not_there_a_file_and_a_link(self):
        self.refused(self.t + 'x', 'No such file')
        with open(self.t + 'f', 'w'):
            pass
        self.addCleanup(os.unlink, self.t + 'f')
        self.refused(self.t + 'f', 'no directory of this user')
        os.symlink(self.t, self.t + 'l')
        self.addCleanup(os.unlink, self.t + 'l')
        self.refused(self.t + 'l', 'no directory of this user')

    def test_a_directory_of_another_user(self):
        with mock.patch('os.geteuid', return_value=os.geteuid() + 1):
            self.refused(self.t, 'no directory of this user')

    def test_a_parent_of_the_working_directory(self):
        here = os.getcwd()
        self.addCleanup(os.chdir, here)
        for inside in (self.t, os.path.join(self.t, 'sub')):
            os.chdir(inside)
            self.refused(self.t, 'the working directory of this process is in it')

    def tearDown(self):
        os.chdir(HERE)
        self.assertEqual(left_running.end(self.t), [])
        shutil.rmtree(self.t)


if __name__ == '__main__':
    unittest.main()
