"""Offline tests of nfs7-client.py (task a55 phase 2), the W6-W8 workloads.

The workloads run against a local temporary directory: the module's mount
check is switched off (REQUIRE_MOUNT = None) and O_DIRECT reads become plain
reads, since tmpfs refuses O_DIRECT. Covered: PROGRESS only after a
completed operation, the mutation budget, the mount check, and each
workload's verdict. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_nfs7_*.py' -v
"""
from pathlib import Path
import errno
import importlib.util
import io
import json
import os
import shutil
import tempfile
import time
import unittest
from unittest import mock

import nfs7_fixtures as fx

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('nfs7_client', HERE / 'nfs7-client.py')
client = importlib.util.module_from_spec(spec)
spec.loader.exec_module(client)


def plain(path):
    with open(path, 'rb') as f:
        return f.read()


class Workloads(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix='nfs7-client-')
        self.addCleanup(shutil.rmtree, self.dir)
        patches = [mock.patch.object(client, 'REQUIRE_MOUNT', None), mock.patch.object(client, 'read_direct', plain)]
        for p in patches:
            p.start()
            self.addCleanup(p.stop)

    def run_w(self, *args):
        out = io.StringIO()
        rc = client.main(list(args) + ['--dir', self.dir], out)
        lines = out.getvalue().splitlines()
        result = json.loads([l for l in lines if l.startswith('RESULT ')][-1][7:])
        return rc, lines, result

    def test_progress_only_after_completion(self):
        out = io.StringIO()
        run = client.Run('t', 10, out)
        seen = []

        def op():
            seen.append(out.getvalue())
            return 1
        run.op('x', op)
        self.assertEqual(seen, [''], 'a PROGRESS line was printed before the call returned')
        self.assertRegex(out.getvalue(), r'^PROGRESS t 1 x ok \d+\.\d\n$')

    def test_error_is_a_completed_operation(self):
        out = io.StringIO()
        run = client.Run('t', 10, out)

        def eio():
            raise OSError(errno.EIO, 'io')
        with self.assertRaises(OSError):
            run.op('write', eio)
        self.assertRegex(out.getvalue(), r'^ERROR t 1 write EIO ')

    def test_budget(self):
        rc, lines, result = self.run_w('put', '--count', '64', '--budget', '10')
        self.assertEqual(rc, 2)
        self.assertIn('REFUSED put plans 65 mutations, budget 10', lines)
        self.assertFalse(os.listdir(self.dir), 'a refused workload wrote')
        with self.assertRaises(client.Refused):
            r = client.Run('t', 1, io.StringIO())
            r.op('a', lambda: None, mutation=True)
            r.op('b', lambda: None, mutation=True)

    def test_budget_never_above_400(self):
        rc, lines, _ = self.run_w('put', '--count', '450', '--budget', '1000')
        self.assertEqual(rc, 2)
        self.assertIn('budget 400', '\n'.join(lines))

    def test_mount_check_refuses_a_local_directory(self):
        with mock.patch.object(client, 'REQUIRE_MOUNT', True):
            rc, lines, result = self.run_w('drill')
        self.assertEqual(rc, 2)
        self.assertIn('is not on an NFS mount from 172.31.254.1:', result['refused'])

    def test_mount_of(self):
        mi = Path(self.dir) / 'mountinfo'
        mi.write_text(fx.NOT_RECORDED['mountinfo /'] + fx.mountinfo_pin('/var/tmp/hfs-nfs7-x/mnt-a'))
        self.assertEqual(client.mount_of('/var/tmp/hfs-nfs7-x/mnt-a/f', str(mi)), ('nfs', '172.31.254.1:/'))
        self.assertEqual(client.mount_of('/var/tmp/hfs-nfs7-x/mnt-ab', str(mi)), ('xfs', '/dev/mapper/rl-root'))

    def test_drill_basic_put_verify(self):
        self.assertEqual(self.run_w('drill')[0], 0)
        rc, _, result = self.run_w('basic')
        self.assertEqual(rc, 0)
        self.assertEqual(result['sha256'], result['read_sha256'])
        rc, _, result = self.run_w('basic', '--total', '1')
        self.assertEqual(rc, 1, 'statfs total must match --total')
        rc, _, put = self.run_w('put', '--file', 'w7.bin', '--size', str(1 << 20))
        self.assertEqual(rc, 0)
        self.assertEqual(self.run_w('verify', '--file', 'w7.bin', '--sha256', put['sha256'])[0], 0)
        self.assertEqual(self.run_w('verify', '--file', 'w7.bin', '--sha256', '0' * 64)[0], 1)
        rc, _, fs = self.run_w('put', '--file', 'f.bin', '--count', '64')
        self.assertEqual((rc, len(fs['fsync_ms']), fs['mutations']), (0, 64, 65))

    def test_writer_ends_on_eio(self):
        calls = []

        def pwrite(fd, data, off):
            calls.append(off)
            if len(calls) == 3:
                raise OSError(errno.EIO, 'io')
            return len(data)
        with mock.patch.object(client.os, 'pwrite', pwrite), mock.patch.object(client.time, 'sleep', lambda s: None):
            rc, lines, result = self.run_w('writer')
        self.assertEqual(rc, 0)
        self.assertEqual(result['error'], 'EIO')
        self.assertEqual([l.split()[3] for l in lines if l.startswith('PROGRESS')], ['create', 'write', 'write'])

    def test_writer_other_error_fails(self):
        def pwrite(fd, data, off):
            raise OSError(errno.ENOSPC, 'full')
        with mock.patch.object(client.os, 'pwrite', pwrite):
            rc, _, result = self.run_w('writer')
        self.assertEqual((rc, result['error']), (1, 'ENOSPC'))

    def test_two_mount_workloads(self):
        rc, _, r = self.run_w('mmap', '--other', self.dir)
        self.assertEqual(rc, 0, r)
        self.assertEqual(len(r['msync_ms']), 8)
        self.assertLess(r['mutations'], 400)
        rc, _, r = self.run_w('locks')
        self.assertEqual(rc, 0, r)
        self.assertEqual(r['conflicts'], {'flock': True, 'fcntl': True})
        rc, _, r = self.run_w('rename', '--other', self.dir)
        self.assertEqual(rc, 0, r)
        self.assertEqual(set(r['delay_s']), {'same-dir', 'cross-dir', 'over-existing'})
        # A slow first open that already sees the new data is not stale (the
        # rehearsal of fill r7: 0.5 ms on noac mounts counted as old data).
        real = client.slurp
        with mock.patch.object(client, 'slurp', lambda p: (time.sleep(0.002), real(p))[1]):
            rc, _, r = self.run_w('staleness', '--other', self.dir, '--count', '3', '--must-see')
        self.assertEqual((rc, r['delays'][0]['data_s']), (0, 0.0))
        old = iter([b'v0', b'v0'])
        with mock.patch.object(client, 'slurp', lambda p: next(old, None) or real(p)):
            rc, _, r = self.run_w('staleness', '--other', self.dir, '--count', '3', '--must-see')
        self.assertFalse(r['ok'], 'the first open after the close saw old data')
        rc, _, r = self.run_w('staleness', '--other', self.dir, '--count', '3', '--must-see')
        self.assertEqual(rc, 0, r)
        self.assertEqual(len(r['delays']), 3)

    def test_sqlite_and_check(self):
        rc, _, r = self.run_w('sqlite')
        self.assertEqual(rc, 0, r)
        self.assertLess(r['mutations'], 400)
        rc, _, r = self.run_w('sqlite', '--check')
        self.assertEqual((rc, r['integrity'], r['rows']), (0, 'ok', 500))


if __name__ == '__main__':
    unittest.main()
