"""Offline checks of the window recipe's sysroot record step (task 3u4).

build-fdescfs-window-artifacts.sh used to end by hashing
sysroot-capture/sysroot.tar.gz, an archive that is not a build input and is
gone from the workstation, so the r29 rebuild exited 1 after both builds were
complete. The recipe now verifies and records the captured sysroot the
compiler actually reads (root/capture.json and every file it lists). These
tests source the script (which must not run main when sourced) and call
record_sysroot on stub tool roots: no Go, clang, build, SSH or host. Run with:

    python3 -B -m unittest discover -s tools/lab -p test_build_fdescfs_window_artifacts.py -v
"""
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / 'build-fdescfs-window-artifacts.sh'
FILES = {'usr/include/stub.h': b'#define STUB 1\n', 'lib/libstub.so.1': b'\x7fELFstub'}


def sha256(data):
    return hashlib.sha256(data).hexdigest()


class RecordSysrootTest(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.base = Path(self.temporary.name)
        self.out = self.base / 'out'
        self.out.mkdir()
        self.toolroot = self.base / 'toolroot'
        self.root = self.toolroot / 'sysroot-capture/root'

    def make_capture(self):
        """A stub closed capture in the real format; returns capture.json's hash."""
        rows = {}
        for name, data in FILES.items():
            target = self.root / name
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(data)
            rows[name] = {'bytes': len(data), 'sha256': sha256(data)}
        raw = json.dumps({'version': 'homelabfs-freebsd-cgo-sysroot/1', 'files': rows}).encode()
        (self.root / 'capture.json').write_bytes(raw)
        return sha256(raw)

    def record(self, expected):
        return subprocess.run(
            ['bash', '-c', 'source "$1"; shift; record_sysroot "$@"', 'bash',
             str(SCRIPT), str(self.out), str(self.toolroot), expected],
            capture_output=True, text=True, timeout=60)

    def toolchain_lines(self):
        return (self.out / 'toolchain.sha256').read_text().splitlines()

    def test_archive_absent_capture_present_passes_and_names_the_capture(self):
        expected = self.make_capture()
        result = self.record(expected)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.toolchain_lines(),
                         ['%s  %s' % (expected, self.root / 'capture.json')])
        note = (self.out / 'sysroot-record.txt').read_text()
        self.assertIn('hashed: sysroot capture %s' % (self.root / 'capture.json'), note)
        self.assertIn(expected, note)
        self.assertIn('2 files verified', note)
        self.assertIn('not hashed: archive %s is absent'
                      % (self.toolroot / 'sysroot-capture/sysroot.tar.gz'), note)

    def test_archive_present_is_hashed_as_well(self):
        expected = self.make_capture()
        archive = self.toolroot / 'sysroot-capture/sysroot.tar.gz'
        archive.write_bytes(b'archive bytes')
        result = self.record(expected)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.toolchain_lines(),
                         ['%s  %s' % (expected, self.root / 'capture.json'),
                          '%s  %s' % (sha256(b'archive bytes'), archive)])
        note = (self.out / 'sysroot-record.txt').read_text()
        self.assertIn('hashed: sysroot capture', note)
        self.assertIn('hashed: archive %s' % archive, note)
        self.assertNotIn('not hashed', note)

    def test_capture_hash_mismatch_fails(self):
        self.make_capture()
        result = self.record('0' * 64)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('sysroot capture hash', result.stderr)
        self.assertFalse((self.out / 'sysroot-record.txt').exists())

    def test_changed_sysroot_file_fails(self):
        expected = self.make_capture()
        (self.root / 'usr/include/stub.h').write_bytes(b'#define STUB 2\n')
        result = self.record(expected)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('sysroot capture bytes mismatch: usr/include/stub.h', result.stderr)
        self.assertFalse((self.out / 'sysroot-record.txt').exists())

    def test_unlisted_sysroot_file_fails(self):
        expected = self.make_capture()
        (self.root / 'usr/include/extra.h').write_bytes(b'')
        result = self.record(expected)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('file set differs', result.stderr)

    def test_archive_and_capture_absent_fails(self):
        self.root.mkdir(parents=True)
        result = self.record('0' * 64)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.out / 'sysroot-record.txt').exists())

    def test_archive_alone_does_not_stand_in_for_the_capture(self):
        self.root.mkdir(parents=True)
        (self.toolroot / 'sysroot-capture/sysroot.tar.gz').write_bytes(b'archive bytes')
        result = self.record('0' * 64)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.out / 'sysroot-record.txt').exists())

    def test_sourcing_does_not_run_main(self):
        result = subprocess.run(['bash', '-c', 'source "$1"; echo sourced', 'bash', str(SCRIPT)],
                                capture_output=True, text=True, timeout=60)
        self.assertEqual((result.returncode, result.stdout), (0, 'sourced\n'), result.stderr)


if __name__ == '__main__':
    unittest.main()
