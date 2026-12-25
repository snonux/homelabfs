"""The review's last look at task sk5, at 72324e3e: attacks on the cures of D1, D6 and D7.
No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_review4.py' -v

The tests that were marked as expected failures (D8 to D10 in REVIEW-sk5.md) are
ordinary tests since the cures of the branch sk5-check-line. One body changed with
the cure: test_a_wrong_read_back_on_a_log_that_takes_nothing, see there.
"""
from pathlib import Path
from unittest import mock
import errno
import importlib.util
import os
import shutil
import unittest

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location('canary_review', HERE / 'test_canary_review.py')
first = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(first)
cc = first.cc
NFS = '.nfs000000000000002a00000001'


class Rig(first.Rig):
    def disk(self, room, error=errno.ENOSPC):
        """The log's disk takes room more bytes; what does not fit is cut there."""
        real, left, log = os.write, [room], os.path.realpath(self.log)

        def write(fd, data):
            if os.readlink('/proc/self/fd/%d' % fd) != log:
                return real(fd, data)
            part = bytes(data)[:left[0]]
            if not part:
                raise OSError(error, 'attack')
            left[0] -= len(part)
            return real(fd, part)
        return mock.patch.object(cc.os, 'write', write)

    def missing(self, look):
        """f-000002 is not there at the nth reading of the volume, and back at the next."""
        real, looks = cc.read_volume, []

        def read(run, a):
            ledger, files = real(run, a)
            looks.append(1)
            if len(looks) == look:
                files.pop('f-000002')
            return ledger, files
        return mock.patch.object(cc, 'read_volume', read)

    def again(self, state):
        """The volume and the log as they were kept in state."""
        for path in (self.vol, *self.top.glob('acks.log*')):
            shutil.rmtree(path) if path.is_dir() else path.unlink()
        for path in state.iterdir():
            shutil.copytree(path, self.top / path.name) if path.is_dir() else shutil.copy(path, self.top)

    def keep(self):
        state = self.top / 'state'
        state.mkdir()
        shutil.copytree(self.vol, state / 'volume')
        for path in self.top.glob('acks.log*'):
            shutil.copy(path, state)
        return state


class Forgotten(Rig):
    """D8: a failure whose line did not get to the log at all."""

    def sweep(self, after):
        """The log's disk is full after each number of bytes, while a check of the lifetime fails.
        The rooms with which a later check passes, though that lifetime had told a failure."""
        self.good(3)
        state, passed, told = self.keep(), [], 0
        size = self.log.stat().st_size
        with self.missing(2):
            self.paced(1, '--check-every', '1')
        room = self.log.stat().st_size - size
        for at in range(room + 1):
            self.again(state)
            with self.disk(at), self.missing(2):
                result = self.paced(1, '--check-every', '1')[1]
            told += result['verdict'] == 'fail'
            after()
            if result['verdict'] == 'fail' and self.check()['verdict'] == 'pass':
                passed.append(at)
        self.assertGreater(told, 20)
        return passed

    def test_full_disk_at_every_byte(self):
        self.assertEqual(self.sweep(lambda: None), [])

    def test_full_disk_at_every_byte_and_a_new_start(self):
        self.assertEqual(self.sweep(lambda: self.paced(1)), [])

    def test_a_wrong_read_back_on_a_log_that_takes_nothing(self):
        """Other bytes come back while a round only reads, and the log's disk has gone read-only.

        Changed with the cure of D8. The review wanted 'fail' here. The cure writes CHECK before
        each read-back, and if the log cannot take that line, nothing is read: no wrong bytes are
        seen, the answer is 'unknown', and no later check can know more. The second half is the
        case that the cure is for: the log takes CHECK and then nothing."""
        self.good(3)
        flag, real, reads = self.top / 'read-only', cc.read_older, []
        flag.touch()

        def zeros(a, name):
            reads.append(name)
            return b'\0' * cc.SIZE

        def read(room):
            def older(run, a, log, st, tag):
                with mock.patch.object(cc, 'read_name', zeros), self.disk(room, errno.EROFS):
                    return real(run, a, log, st, tag)
            return mock.patch.object(cc, 'read_older', older)
        with read(0):
            code, result = self.paced(1, '--read-only-flag', str(flag))
        self.assertEqual((code, result['verdict'], reads), (3, 'unknown', []))
        with read(len(cc.seal('CHECK read 1'))):
            code, result = self.paced(1, '--read-only-flag', str(flag))
        self.assertEqual(len(reads), 1)
        self.assertNotEqual(code, 0)
        self.assertEqual((result['verdict'], self.check()['verdict'] == 'pass'), ('fail', False))


class FullDiskIsNoLoss(Rig):
    def test_starts_on_a_disk_that_stays_full(self):
        """D9: the volume is whole. Two starts on a full log disk, then there is room: never a fail."""
        self.good(2)
        state, wrong = self.keep(), []
        for one in (0, 5, 40, 150):
            for two in range(0, 40, 3):
                self.again(state)
                for room in (one, two):
                    with self.disk(room):
                        self.paced(1)
                before = self.check()['verdict']
                self.paced(1)
                if 'fail' in (before, self.check()['verdict']):
                    wrong.append((one, two))
        self.assertEqual(wrong, [])


class ReallyGone(Rig):
    def answers(self, name, error=None, listed=True):
        """The name in every list or in none, and the open by name ends with error."""
        names, read = cc.list_names, cc.read_name

        def lists(fd):
            return sorted({n for n in names(fd) if n != name} | ({name} if listed else set()))

        def reads(a, n):
            if n == name and error:
                raise OSError(error, 'attack')
            return read(a, n)
        return mock.patch.multiple(cc, list_names=lists, read_name=reads)

    def verdict(self, name, **kw):
        with self.answers(name, **kw):
            return self.check()

    def test_neither_list_nor_open(self):
        self.good(5)
        for name in ('f-000005', 'ledger'):
            self.assertEqual(self.verdict(name, error=errno.ENOENT, listed=False)['verdict'], 'fail', name)

    def test_only_the_list_has_it(self):
        self.good(5)
        for name in ('f-000005', 'ledger'):
            self.assertEqual(self.verdict(name, error=errno.ENOENT)['verdict'], 'fail', name)

    def test_only_the_open_finds_it(self):
        """Its bytes are there, so nothing is lost; it is never a pass, and the name is told."""
        self.good(5)
        result = self.verdict('f-000005', listed=False)
        self.assertEqual(result['verdict'], 'unknown')
        self.assertIn('f-000005', result['unknown'][0])

    def test_wrong_bytes_that_only_the_open_finds(self):
        """D10: what was read is thrown away, and a changed file is unknown for ever."""
        self.good(5)
        self.damage(5)
        self.assertEqual(self.verdict('f-000005', listed=False)['verdict'], 'fail')

    def test_not_in_the_list_and_stale(self):
        """D10: the list lacks it and its handle is stale at every look: nothing "finds" it."""
        self.good(5)
        self.assertEqual(self.verdict('f-000005', error=errno.ESTALE, listed=False)['verdict'], 'fail')


class BehindTheClientsName(Rig):
    def test_never_a_pass_and_no_loss_hidden(self):
        self.good(3)
        (self.vol / NFS).write_bytes(cc.content(first.SEED, 1))
        self.assertEqual(self.check()['verdict'], 'unknown')
        (self.vol / 'f-000002').rename(self.vol / (NFS + '2'))  # an acknowledged file under such a name
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_a_foreign_file(self):
        """D10: a real one holds the bytes of a file that the run removed. These are not."""
        self.good(10)
        (self.vol / NFS).write_bytes(b'foreign')
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_a_real_one_after_a_removal(self):
        self.good(10)
        (self.vol / NFS).write_bytes(cc.content(first.SEED, 1))
        self.assertEqual(self.check()['verdict'], 'unknown')
        (self.vol / NFS).unlink()
        self.assertEqual(self.check()['verdict'], 'pass')


class SecondLog(Rig):
    def test_other_names_and_copies(self):
        self.good(4)
        os.link(self.log, self.top / 'hard.log')
        self.assertEqual(self.check(log=self.top / 'hard.log')['verdict'], 'unknown')  # no identity beside it
        self.assertEqual(self.paced(1, '--first', log=self.top / 'new.log')[0], 2)
        for end in ('', '.run'):
            shutil.copy(str(self.log) + end, str(self.top / 'copy.log') + end)
        self.paced(1, log=self.top / 'copy.log')  # a copy went on: the first log no longer fits
        self.assertEqual(self.check()['verdict'], 'fail')


if __name__ == '__main__':
    unittest.main()
