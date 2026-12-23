"""Reviewer's reproductions, round 5 (kept on the review branch, dropped at merge).

They print what happened and assert nothing. `owed` is called as in 5.1, without
--evidence; it finds the folders here through the lock file.
"""
import re
import shutil
import subprocess
import unittest

import repro_7b5_2 as r2
import test_fence_window as fw
from test_fence_window import write

OLD, NEW = 'fence-20261224-r7', 'fence-20261224-r8'


class Two(r2.Base):
    def other(self, run, name, *args):
        return subprocess.run([str(fw.WINDOW), *args, '--run', run, '--evidence', str(self.t / name)], env=self.env,
                              text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)

    def bash(self, text, cwd='/'):
        r = subprocess.run(['bash', '-c', text], cwd=cwd, env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        return r.returncode, r.stdout

    def look(self, title, *args):
        rc, out = self.bash(' '.join(('tools/lab/fence-window.sh owed',) + args), fw.REPO)
        print('\n### %s; rocky up: %s; owed: rc %s\n%s' % (title, bool(self.pid('rocky')), rc, out), flush=True)
        return out

    def setUp(self):
        super().setUp()
        self.owed()
        self.plan_old(OLD, 'old', '1 window started\n2 window failed\n3 finish passed\n')

    def plan_old(self, run, name, state):
        r = self.other(run, name, 'plan', '--bin', str(self.t / 'hfs-fence'))
        self.assertEqual(r.returncode, 0, r.stdout)
        if state is not None:
            write(self.t / name / 'state', state)


class U1(Two):
    def test_slip_then_copy(self):
        self.look('before the slip')
        r = self.other(OLD, 'old', 'finish', '--apply')
        print('the slip:', r.returncode, r.stdout)
        out = self.look('after the slip')
        rc, done = self.bash(re.search(r': (cd .*)', out).group(1))
        print('copied command: rc', rc, done[-60:])
        self.look('after the copied command')

    def test_no_such_run_and_facts_of_a_new_one(self):
        r = self.other('fence-20261225-r1', 'none', 'finish', '--apply')
        print('no such run:', r.returncode, r.stdout)
        self.plan_old(NEW, 'new', None)
        r = self.other(NEW, 'new', 'facts')
        print('facts of a new run:', r.returncode, r.stdout[-330:])
        self.look('after both')


class Missed(Two):
    def test_the_folder_is_gone(self):
        """Evidence committed on a branch (section 8), then another branch checked out: the folder vanishes."""
        shutil.move(self.t / 'e', self.t / 'root/e')
        print('lock:', self.read('.hfs-fence.lock'))
        self.look('the folder that the lock names is gone')
        self.plan_old(NEW, 'new', None)
        r = self.other(NEW, 'new', 'facts')
        print('facts of a new run:', r.returncode, 'OWES' in r.stdout)
        print('lock:', self.read('.hfs-fence.lock'))
        shutil.move(self.t / 'root/e', self.t / 'e')
        self.look('the folder is back')

    def test_renamed_beside_the_others(self):
        shutil.move(self.t / 'e', self.t / 'old name')
        out = self.look('renamed in the same place')
        rc, done = self.bash(re.search(r': (cd .*)', out).group(1))
        print('copied command: rc', rc, done[-60:])

    def test_copied(self):
        shutil.copytree(self.t / 'e', self.t / 'copy')
        out = self.look('a copy beside it')
        for command in re.findall(r': (cd .*)', out):
            rc, done = self.bash(command)
            print('copied command: rc', rc, done[-60:])
        self.look('after both')

    def test_empty_lock_and_another_checkout(self):
        """Power cut before the lock file reached the disk; owed runs in a checkout that has only finished runs."""
        away = self.t / 'away/results'
        away.mkdir(parents=True)
        shutil.move(self.t / 'old', away / 'old')
        write(self.t / '.hfs-fence.lock', '')
        self.look('empty lock, other checkout', '--evidence', str(away / 'x'))


class Stuck(Two):
    def test_new_kernel(self):
        look = self.read('rocky-look')
        write(self.t / 'rocky-look', look.replace('741.35.1', '750.1.1'))
        for _ in range(2):
            r = self.drive('finish', '--apply')
            print('finish: rc', r.returncode, r.stdout[-420:])
        self.look('after two finishes')
        self.plan_old(NEW, 'new', None)
        r = self.other(NEW, 'new', 'window')
        print('new window:', r.returncode, r.stdout)

    def test_a_run_without_a_window_and_an_empty_state(self):
        """Power cut during facts: state is there but empty, and so is the baseline. This run never stopped Rocky."""
        self.drive('finish', '--apply')
        self.plan_old(NEW, 'new', '')
        write(self.t / 'new/facts/rocky.txt', '')
        self.look('a run with an empty state')
        r = self.other(NEW, 'new', 'finish', '--apply')
        print('its finish: rc', r.returncode, r.stdout[-500:])
        self.look('after its finish')


if __name__ == '__main__':
    unittest.main()
