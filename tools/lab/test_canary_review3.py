"""The review's third look at task sk5: what a list or a directory of an NFS client may
show late or besides, and what canary-client.py then says. At 3a3c12a4. No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_review3.py' -v

A test marked expectedFailure states what should hold and does not yet; its
letter is the finding's in REVIEW-sk5.md.
"""
from pathlib import Path
from unittest import mock
import errno
import importlib.util
import os
import unittest

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location('canary_review', HERE / 'test_canary_review.py')
first = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(first)
cc = first.cc
gap = unittest.expectedFailure


class ShownLate(first.Rig):
    def listing(self, change, times=10**6):
        """Lists of the volume as change makes them, for the first so many looks."""
        real, left = cc.list_names, [times]

        def names(fd):
            left[0] -= 1
            return change(real(fd)) if left[0] >= 0 else real(fd)
        return mock.patch.object(cc, 'list_names', names)

    @gap
    def test_a_name_that_one_list_leaves_out(self):
        """G: the file is there and can be read by its name; only the list lacks it."""
        self.good(5)
        with self.listing(lambda names: [n for n in names if n != 'f-000005']):
            self.assertNotEqual(self.check()['verdict'], 'fail')

    @gap
    def test_a_list_without_the_ledger(self):
        """G: then every entry ever acknowledged is called missing."""
        self.good(5)
        with self.listing(lambda names: [n for n in names if n != 'ledger']):
            self.assertNotEqual(self.check()['verdict'], 'fail')

    @gap
    def test_one_late_list_in_a_lifetime_is_not_for_good(self):
        """G: the periodic check sees one late list, FAILED is written, and the volume is given up."""
        self.good(3)
        lists = [0]

        def once(names):
            lists[0] += 1
            return [n for n in names if n != 'f-000004'] if lists[0] == 2 else names
        with self.listing(once):
            self.paced(1, '--check-every', '1')
        self.assertGreaterEqual(lists[0], 2)
        self.assertNotEqual(self.check()['verdict'], 'fail')

    def test_a_name_that_is_shown_after_its_removal(self):
        """The other way round is harmless: the read by name says that it is gone."""
        self.good(10)
        with self.listing(lambda names: names + ['f-000001', 'tmp-000010']):
            self.assertEqual(self.check()['verdict'], 'pass')

    def test_a_file_that_is_really_gone(self):
        """What must stay a failure when G is cured: no list and no look by name finds it."""
        self.good(5)
        (self.vol / 'f-000005').unlink()
        self.assertEqual(self.check()['verdict'], 'fail')


class ClientsOwnNames(first.Rig):
    """H: an NFS client that removes a file which a process on the same mount has open renames it
    to .nfsXXXX instead and removes that at the last close, or never, if the host dies before."""

    def removal(self):
        real = os.unlink

        def unlink(path, *, dir_fd=None):
            if str(path).startswith('f-'):
                os.rename(path, '.nfs000000000000002a00000001', src_dir_fd=dir_fd, dst_dir_fd=dir_fd)
            else:
                real(path, dir_fd=dir_fd)
        return mock.patch.object(cc.os, 'unlink', unlink)

    @gap
    def test_the_file_that_a_check_beside_had_open(self):
        """`check` beside the workload is allowed. It reads f-000001 while round 9 removes it."""
        self.good(8)
        with self.removal():
            self.paced(1, '--check-every', '1')
        for name in self.vol.glob('.nfs*'):
            name.unlink()  # the check has closed it
        self.assertNotEqual(self.check()['verdict'], 'fail')

    def test_any_other_foreign_name_stays_a_failure(self):
        self.good(3)
        (self.vol / '.other').write_bytes(b'x')
        self.assertEqual(self.check()['verdict'], 'fail')


class HeldDirectory(first.Rig):
    def lifetime(self, error, what):
        """Round 3 gets error from every call of the kind what, in the held directory."""
        real, now = cc.base.Run.op, {}
        one = cc.one_round

        def op(run, name, fn, *args, **kw):
            if now.get('n') == 3 and name in what:
                raise OSError(error, 'attack')
            return real(run, name, fn, *args, **kw)

        def round_(run, a, log, st):
            now['n'] = st['n']
            return one(run, a, log, st)
        with mock.patch.object(cc.base.Run, 'op', op), mock.patch.object(cc, 'one_round', round_):
            return self.paced(5, '--check-every', '1')

    def test_a_stale_handle(self):
        """The held directory or a file of it is another one on the server: ESTALE is never a loss."""
        for what in (('open-ledger',), ('create',), ('rename',), ('read-direct',), ('list',)):
            with self.subTest(what=what):
                self.setUp()
                code, result = self.lifetime(errno.ESTALE, what)
                self.assertEqual((code, result['verdict']), (3, 'unknown'), result)
                self.assertNotIn('FAILED', self.log.read_text())
                self.assertNotEqual(self.check()['verdict'], 'fail')

    def test_the_look_before_a_round_gets_old_attributes(self):
        """A client may answer stat from its cache while the directory is already another one: the
        round goes to the held one, never to the new one."""
        real, held = cc.one_round, {}

        def one(run, a, log, st):
            if st['n'] == 2:
                held['stat'] = os.stat(a.dir)
                self.vol.rename(self.top / 'held')
                self.vol.mkdir()
            return real(run, a, log, st)
        stat = os.stat

        def cached(path, *args, **kw):
            return held['stat'] if held and str(path) == str(self.vol) else stat(path, *args, **kw)
        with mock.patch.object(cc, 'one_round', one), mock.patch.object(cc.os, 'stat', cached):
            self.paced(3)
        self.assertEqual(os.listdir(self.vol), [])
        self.assertEqual(self.check(vol=self.top / 'held')['complete'], 3)


if __name__ == '__main__':
    unittest.main()
