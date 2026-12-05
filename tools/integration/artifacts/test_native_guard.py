# SPDX-License-Identifier: GPL-2.0-only
"""Real owned process groups; no VM, SSH or substituted process oracle."""
import os
import ctypes
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

import native_guard
from native_guard import process_running, finish_process_group, processes, check_build_outputs


class GuardCleanupTests(unittest.TestCase):
    def test_native_output_ceiling_counts_both_roots(self):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            for directory in ("objects", "package"):
                (root / directory).mkdir()
                (root / directory / "data").write_bytes(b'x' * 4096)
            amount = check_build_outputs(root)
            self.assertGreaterEqual(amount, 8192)
            self.assertEqual(check_build_outputs(root, amount), amount)
            with self.assertRaisesRegex(ValueError, "128MiB"):
                check_build_outputs(root, amount - 1)

    def test_actual_ps_inventory_has_numeric_owner_and_birth(self):
        rows = processes()
        parent, group, rss, birth = rows[os.getpid()]
        self.assertEqual(parent, os.getppid())
        self.assertEqual(group, os.getpgrp())
        self.assertGreater(rss, 0)
        self.assertEqual(len(birth), 5)

    def test_exited_leader_and_term_ignoring_child_are_finished(self):
        libc = ctypes.CDLL(None, use_errno=True)
        previous = ctypes.c_int()
        self.assertEqual(libc.prctl(37, ctypes.byref(previous), 0, 0, 0), 0)
        self.assertEqual(libc.prctl(36, 1, 0, 0, 0), 0)
        self.addCleanup(lambda: self.assertEqual(libc.prctl(36, previous.value, 0, 0, 0), 0))
        with tempfile.TemporaryDirectory() as directory:
            pidfile = Path(directory) / 'child'
            script = '''import os,signal,time,sys
pid=os.fork()
if pid:
 sys.exit(0)
signal.signal(signal.SIGTERM,signal.SIG_IGN)
open(sys.argv[1],'w').write(str(os.getpid()))
while True: time.sleep(1)
'''
            # A separate pre-existing process group must survive the cleanup.
            unrelated = subprocess.Popen([sys.executable, '-c', 'import time;time.sleep(30)'], start_new_session=True)
            owned = subprocess.Popen([sys.executable, '-c', script, str(pidfile)], start_new_session=True)
            child, reaped = None, False
            try:
                deadline = time.monotonic() + 3
                while not pidfile.exists() or process_running(owned):
                    if time.monotonic() > deadline:
                        self.fail('owned fixture failed to enter exited-leader state')
                    time.sleep(.01)
                child = int(pidfile.read_text())
                self.assertEqual(finish_process_group(owned, grace=.05), 0)
                deadline = time.monotonic() + 3
                while True:
                    waited, status = os.waitpid(child, os.WNOHANG)
                    if waited:
                        reaped = True
                        self.assertEqual(os.waitstatus_to_exitcode(status), -signal.SIGKILL)
                        break
                    if time.monotonic() > deadline:
                        self.fail('TERM-ignoring owned child survived final group KILL')
                    time.sleep(.01)
                self.assertTrue(process_running(unrelated))
            finally:
                if owned.returncode is None:
                    finish_process_group(owned, grace=.01)
                if child is None and pidfile.exists():
                    child = int(pidfile.read_text())
                if child is not None and not reaped:
                    try:
                        os.kill(child, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                    os.waitpid(child, 0)
                finish_process_group(unrelated, grace=.01)


class RacingWalk:
    """Wrap the real os.walk and run race() right after the first yield is
    produced, before the guard lstat()s its entries or descends: the exact
    window in which make renamed pci_fbuf-*.pieo.tmp during xd4."""

    def __init__(self, race):
        self.race, self.real = race, os.walk

    def __call__(self, *args, **kwargs):
        raced = False
        for entry in self.real(*args, **kwargs):
            if not raced:
                raced = True
                self.race()
            yield entry


class AllocatedRaceTests(unittest.TestCase):
    """Disk walk skips only vanished entries and never drops live ones."""

    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(subprocess.run, ['rm', '-rf', str(self.root)], check=True)
        (self.root / 'kept').write_bytes(b'k' * 65536)
        (self.root / 'object.pieo.tmp').write_bytes(b't' * 65536)
        (self.root / 'sub').mkdir()
        (self.root / 'sub' / 'inner').write_bytes(b'i' * 65536)

    def walk_with(self, race):
        with mock.patch.object(native_guard.os, 'walk', RacingWalk(race)):
            return native_guard.allocated(self.root)

    def live_bytes(self):
        return native_guard.allocated(self.root)

    def test_file_renamed_mid_walk_counts_live_files_only(self):
        def race():
            (self.root / 'object.pieo.tmp').rename(self.root / 'sub' / 'object.pieo')
        total = self.walk_with(race)
        kept = (self.root / 'kept').lstat().st_blocks * 512
        self.assertGreaterEqual(total, kept)
        # The renamed object landed in a not yet walked directory: still counted.
        self.assertEqual(total, self.live_bytes())

    def test_directory_vanishing_mid_walk_is_skipped(self):
        def race():
            subprocess.run(['rm', '-rf', str(self.root / 'sub')], check=True)
        self.assertEqual(self.walk_with(race), self.live_bytes())

    def test_directory_replaced_by_file_is_counted(self):
        def race():
            subprocess.run(['rm', '-rf', str(self.root / 'sub')], check=True)
            (self.root / 'sub').write_bytes(b'f' * 65536)
        total = self.walk_with(race)
        self.assertEqual(total, self.live_bytes())
        self.assertGreaterEqual(total, (self.root / 'sub').lstat().st_blocks * 512)

    def test_missing_root_counts_zero(self):
        self.assertEqual(native_guard.allocated(self.root / 'absent'), 0)

    def test_unreadable_entry_still_fails_closed(self):
        def denied(path):
            raise PermissionError(13, 'denied', str(path))
        with mock.patch.object(native_guard.Path, 'lstat', denied):
            with self.assertRaises(PermissionError):
                native_guard.allocated(self.root)

    def test_walk_error_other_than_vanish_fails_closed(self):
        def walk(top, onerror=None, followlinks=False):
            onerror(PermissionError(13, 'denied', str(top)))
            yield from ()
        with mock.patch.object(native_guard.os, 'walk', walk):
            with self.assertRaises(PermissionError):
                native_guard.allocated(self.root)


PAGE = 4096
FLOOR_PAGES = (3 * native_guard.GIB + 512 * native_guard.MIB) // PAGE
ARC_SIZE = 'kstat.zfs.misc.arcstats.size'
ARC_C_MIN = 'kstat.zfs.misc.arcstats.c_min'


class FakeSysctl:
    """FreeBSD sysctl(8) stand-in honouring -n, -e and -i.

    Without -i an unknown OID makes the real tool exit 1 after printing the
    known ones; with -i it is silently left out (sysctl(8), FreeBSD 15.1).
    """

    def __init__(self, values):
        self.values, self.calls = values, []

    def __call__(self, argv, text, timeout):
        self.calls.append(argv)
        assert argv[0] == '/sbin/sysctl' and text and timeout
        flags = set(''.join(word[1:] for word in argv[1:] if word.startswith('-')))
        lines, missing = [], False
        for name in (word for word in argv[1:] if not word.startswith('-')):
            if name not in self.values:
                missing = True
            elif 'n' in flags:
                lines.append(self.values[name])
            else:
                lines.append(name + ('=' if 'e' in flags else ': ') + self.values[name])
        output = ''.join(line + '\n' for line in lines)
        if missing and 'i' not in flags:
            raise subprocess.CalledProcessError(1, argv, output)
        return output


class MemoryFloorTests(unittest.TestCase):
    """4u4: free pages plus reclaimable ZFS ARC count against the 3.5 GiB floor."""

    def observe(self, free, arc=None, page=PAGE, inactive=1000):
        values = {'hw.pagesize': str(page), 'vm.stats.vm.v_free_count': str(free),
                  'vm.stats.vm.v_inactive_count': str(inactive)}
        if arc is not None:
            values[ARC_SIZE], values[ARC_C_MIN] = map(str, arc)
        return self.observe_raw(values)

    def observe_raw(self, values):
        fake = FakeSysctl(values)
        with mock.patch.object(native_guard.subprocess, 'check_output', fake):
            result = native_guard.memory_observation()
        # One sysctl call reads the page counts and both ARC values together.
        self.assertEqual(len(fake.calls), 1)
        return result

    def test_reclaimable_arc_lifts_low_free_pages_over_floor(self):
        # r29: free fell to 3.17 GiB within a second of copying the archive
        # while the ARC held 9.8 GB; all of it above c_min is reclaimable.
        free = FLOOR_PAGES - 90000
        result = self.observe(free, (9_800_000_000, 1_000_000_000), inactive=7)
        self.assertEqual(result['free_pages'], free)
        self.assertEqual(result['inactive_pages'], 7)
        self.assertEqual(result['arc_size'], 9_800_000_000)
        self.assertEqual(result['arc_c_min'], 1_000_000_000)
        self.assertEqual(result['reclaimable_arc_bytes'], 8_800_000_000)
        self.assertEqual(result['counted_free_bytes'], free * PAGE + 8_800_000_000)
        self.assertEqual(result['physical_free_bytes'], free * PAGE)
        self.assertEqual(result['free_plus_inactive_bytes'], (free + 7) * PAGE)

    def test_free_plus_reclaimable_arc_exactly_at_floor_passes(self):
        short = 90000 * PAGE
        result = self.observe(FLOOR_PAGES - 90000, (5 * native_guard.GIB + short, 5 * native_guard.GIB))
        self.assertEqual(result['counted_free_bytes'], FLOOR_PAGES * PAGE)

    def test_free_plus_reclaimable_arc_below_floor_refuses(self):
        short = 90000 * PAGE
        with self.assertRaisesRegex(ValueError, 'below3GiB\\+512MiB') as caught:
            self.observe(FLOOR_PAGES - 90000, (5 * native_guard.GIB + short - 1, 5 * native_guard.GIB))
        evidence = caught.exception.observation
        self.assertEqual(evidence['reclaimable_arc_bytes'], short - 1)
        self.assertEqual(evidence['counted_free_bytes'], FLOOR_PAGES * PAGE - 1)
        self.assertIn('counted_free_bytes', str(caught.exception))

    def test_c_min_above_size_clamps_reclaimable_to_zero(self):
        result = self.observe(FLOOR_PAGES, (1_000_000_000, 2_000_000_000))
        self.assertEqual(result['reclaimable_arc_bytes'], 0)
        self.assertEqual(result['counted_free_bytes'], FLOOR_PAGES * PAGE)
        with self.assertRaisesRegex(ValueError, 'below3GiB\\+512MiB') as caught:
            self.observe(FLOOR_PAGES - 1, (1_000_000_000, 2_000_000_000))
        self.assertEqual(caught.exception.observation['reclaimable_arc_bytes'], 0)

    def test_missing_arc_sysctls_count_no_arc(self):
        # ZFS not loaded: both kstat OIDs are unknown, so nothing is reclaimable.
        result = self.observe(FLOOR_PAGES)
        self.assertIsNone(result['arc_size'])
        self.assertIsNone(result['arc_c_min'])
        self.assertEqual(result['reclaimable_arc_bytes'], 0)
        self.assertEqual(result['counted_free_bytes'], FLOOR_PAGES * PAGE)
        with self.assertRaisesRegex(ValueError, 'below3GiB\\+512MiB') as caught:
            self.observe(FLOOR_PAGES - 1)
        self.assertIsNone(caught.exception.observation['arc_size'])

    def test_half_present_arc_sysctls_are_refused(self):
        for name in (ARC_SIZE, ARC_C_MIN):
            values = {'hw.pagesize': '4096', 'vm.stats.vm.v_free_count': str(FLOOR_PAGES * 4),
                      'vm.stats.vm.v_inactive_count': '1', name: '1000'}
            with self.subTest(name=name), self.assertRaisesRegex(ValueError, 'ARC observation'):
                self.observe_raw(values)

    def test_missing_page_counts_are_refused(self):
        values = {'hw.pagesize': '4096', 'vm.stats.vm.v_free_count': str(FLOOR_PAGES * 4),
                  ARC_SIZE: '1', ARC_C_MIN: '1'}
        with self.assertRaisesRegex(ValueError, 'memory observation shape'):
            self.observe_raw(values)

    def test_malformed_values_are_refused(self):
        good = {'hw.pagesize': '4096', 'vm.stats.vm.v_free_count': str(FLOOR_PAGES * 4),
                'vm.stats.vm.v_inactive_count': '1', ARC_SIZE: '9800000000', ARC_C_MIN: '1000'}
        for name in good:
            for bad in ('', 'x12', '-5', '1.5', '12 ', '²'):
                values = dict(good, **{name: bad})
                with self.subTest(name=name, value=bad), self.assertRaisesRegex(ValueError, 'memory observation shape'):
                    self.observe_raw(values)

    def test_other_page_size_still_refused(self):
        with self.assertRaisesRegex(ValueError, 'page size'):
            self.observe(FLOOR_PAGES * 4, (9_800_000_000, 1000), page=8192)


if __name__ == '__main__':
    unittest.main()
