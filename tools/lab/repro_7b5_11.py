"""Reviewer's reproductions, round 6 at 68595444 (review branch only, dropped at merge).

The new rule turned round: does a healthy or irrelevant state bar a window, or finish?
They print and assert nothing.
"""
import shutil
import unittest

import repro_7b5_8 as r8
from test_fence_window import write

LOCK = '.hfs-fence.lock'
NEW = r8.NEW


class Finish(r8.Two):
    """Rocky is down and this run owes. finish --apply must bring it back."""
    def fin(self, title, *args):
        r = self.drive(*(args or ('finish', '--apply')))
        print('\n### %s: rc %s; rocky up: %s\n%s' % (title, r.returncode, bool(self.pid('rocky')), r.stdout[-500:]), flush=True)
        return r

    def test_the_lock_cannot_be_synced(self):
        write(self.t / 'bin/sync', '#!/bin/sh\ncase "$*" in *hfs-fence.lock*) exit 1 ;; esac\nexec /usr/bin/sync "$@"\n')
        self.fin('finish, the lock file does not reach the disk')
        self.fin('again')

    def test_damaged_locks(self):
        write(self.t / LOCK, 'garbage\0\0\n')
        self.fin('finish with a damaged lock')
        print('lock now:', self.read(LOCK))

    def test_no_lock_and_a_broken_neighbour(self):
        (self.t / LOCK).unlink()
        (self.t / 'old/state').unlink()
        self.fin('finish without a lock file, beside a run without a state')

    def test_a_clock_that_jumped_back(self):
        write(self.t / 'e/journal', '')
        self.vm('start', 'rocky')
        self.journal('intent rocky-stopped', ago=-7200)
        self.fin('close by hand, request 2 h in the future', 'finish', '--close-by-hand', 'clock', '--apply')
        self.fin('finish, request 2 h in the future')


class Window(r8.Two):
    """Everything is well; a new run wants its window."""
    def setUp(self):
        super().setUp()
        self.drive('finish', '--apply')

    def new(self, title, name='new'):
        r = self.other(NEW, name, 'window')
        print('\n### %s: dry window rc %s\n%s' % (title, r.returncode, '\n'.join(l for l in r.stdout.splitlines() if 'REFUSED' in l or 'OWES' in l or 'RESULT' in l)), flush=True)

    def test_healthy(self):
        self.plan_old(NEW, 'new', None)
        self.new('an old finished run and a cancelled one')
        (self.t / LOCK).unlink()
        self.new('no lock file')

    def test_a_plan_that_was_interrupted(self):
        self.plan_old(NEW, 'new', None)
        half = self.t / 'half'
        half.mkdir()
        write(half / 'run', 'fence-20261224-r5\n')
        self.new('a folder with only `run`: plan died there')
        for args in (('finish', '--apply'), ('finish', '--close-by-hand', 'only planned', '--apply')):
            r = self.other('fence-20261224-r5', 'half', *args)
            print(args[1], 'of that run: rc', r.returncode, r.stdout[-420:])

    def test_only_facts_then_its_folder_went_to_a_branch(self):
        self.plan_old('fence-20261224-r5', 'five', None)
        print('facts of r5: rc', self.other('fence-20261224-r5', 'five', 'facts').returncode, self.read(LOCK))
        self.plan_old(NEW, 'new', None)
        shutil.move(self.t / 'five', self.t / 'root/five')
        self.new('r5 had only facts, its folder is away')
        shutil.move(self.t / 'root/five', self.t / 'five')
        self.new('its folder is back')
        shutil.move(self.t / 'five', self.t / 'root/five')
        self.new('and away again, after one step of the new run')


if __name__ == '__main__':
    unittest.main()
