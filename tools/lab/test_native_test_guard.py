#!/usr/bin/env python3
"""Offline regressions for native-test-guard.py.

No SSH, VM, mount or remote effect: only argument validation, the guard's
working-directory checks and its memory floors run.
"""
import argparse
import contextlib
import importlib.util
import io
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch


def load(name, filename):
    spec = importlib.util.spec_from_file_location(name, Path(__file__).with_name(filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


GUARD = load("native_test_guard", "native-test-guard.py")


class GuardTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve() / "hfs-2026run"
        self.inside = self.root / "src" / "internal" / "controlledruntime"
        self.inside.mkdir(parents=True)

    def test_cwd_accepts_root_and_real_inside_directory(self):
        self.assertEqual(GUARD.resolve_cwd(self.root, None), self.root)
        self.assertEqual(GUARD.resolve_cwd(self.root, self.inside), self.inside)

    def test_cwd_refusals(self):
        outside = self.root.parent / "outside"
        outside.mkdir()
        (self.root / "escape").symlink_to(outside)
        (self.root / "file").write_text("x")
        cases = {
            "relative": Path("src/internal"),
            "root itself": self.root,
            "outside": outside,
            "dotdot": self.inside / ".." / ".." / ".." / "outside",
            "symlink escape": self.root / "escape",
            "missing": self.root / "absent",
            "file": self.root / "file",
        }
        for name, cwd in cases.items():
            with self.subTest(name), self.assertRaises(ValueError):
                GUARD.resolve_cwd(self.root, cwd)
        with patch.object(GUARD.os, "geteuid", return_value=os.geteuid() + 1), self.assertRaisesRegex(ValueError, "owned"):
            GUARD.resolve_cwd(self.root, self.inside)

    def test_guard_options_are_exact(self):
        base = ["--root", "/var/tmp/hfs-2026x", "--stage", "s", "--local-reserved-bytes", "1", "--profile", "guest"]
        args = GUARD.parse_args(base + ["--cwd", "/var/tmp/hfs-2026x/src", "/bin/true"])
        self.assertEqual((args.cwd, args.command), (Path("/var/tmp/hfs-2026x/src"), ["/bin/true"]))
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            GUARD.parse_args(base + ["--cw", "/var/tmp/hfs-2026x/src", "/bin/true"])
        with self.assertRaises(ValueError):
            GUARD.check_request(argparse.Namespace(stage="bad/stage", command=["/bin/true"], local_reserved_bytes=1))


class MemoryFloorTests(unittest.TestCase):
    """free_pages floors: the hard free floor and the host profile's
    reclaimable floor (o54), which counts reclaimable ZFS ARC since au4."""

    GIB = 1 << 30
    SANITY = 3 * GIB + 512 * (1 << 20)

    def output(self, free, inactive, arc=None, page=4096):
        lines = ["hw.pagesize=%d" % page, "vm.stats.vm.v_free_count=%d" % free,
                 "vm.stats.vm.v_inactive_count=%d" % inactive]
        if arc is not None:
            lines += ["kstat.zfs.misc.arcstats.size=%d" % arc[0], "kstat.zfs.misc.arcstats.c_min=%d" % arc[1]]
        return "\n".join(lines) + "\n"

    def check(self, free, inactive, floor, reclaimable_floor=None, arc=None, raw=None):
        output = self.output(free, inactive, arc) if raw is None else raw
        with patch.object(GUARD.subprocess, "check_output", return_value=output) as call:
            result = GUARD.free_pages(floor, reclaimable_floor)
        # One sysctl call reads the page counts and both ARC values (au4).
        self.assertEqual(call.call_args.args[0],
                         ["/sbin/sysctl", "-i", "-e", "hw.pagesize", "vm.stats.vm.v_free_count",
                          "vm.stats.vm.v_inactive_count", "kstat.zfs.misc.arcstats.size",
                          "kstat.zfs.misc.arcstats.c_min"])
        return result

    def test_zq3_r2_host_observation_passes(self):
        # f3 at zq3-r2 Phase 4: 2.87 GB free, 2.62 GB inactive, no ARC counted.
        result = self.check(701267, 638694, self.GIB, self.SANITY)
        self.assertEqual(result["free_plus_inactive_bytes"], (701267 + 638694) * 4096)

    def test_r29_facts_pass_with_reclaimable_arc(self):
        # f3 at the zq3-r29 facts: 636,123 free + 37,235 inactive pages were
        # 244,146 pages short of 3.5 GiB, with the ARC at 10.35 GB (c_min 0.53 GB).
        result = self.check(636123, 37235, self.GIB, self.SANITY, arc=(10354099328, 527494912))
        self.assertEqual(result["reclaimable_arc_bytes"], 10354099328 - 527494912)
        self.assertEqual(result["counted_reclaimable_bytes"],
                         (636123 + 37235) * 4096 + 10354099328 - 527494912)
        self.assertEqual((result["arc_size"], result["arc_c_min"]), (10354099328, 527494912))

    def test_hard_free_floor_still_refuses(self):
        with self.assertRaisesRegex(ValueError, "free-page reserve below floor"):
            self.check(200000, 2000000, self.GIB, 3 * self.GIB)

    def test_hard_free_floor_refuses_even_with_a_large_arc(self):
        # The 1 GiB free floor protects Rocky; reclaimable ARC never counts there.
        with self.assertRaisesRegex(ValueError, "free-page reserve below floor"):
            self.check(262143, 0, self.GIB, self.SANITY, arc=(64 * self.GIB, 0))

    def test_reclaimable_floor_refuses_when_short(self):
        with self.assertRaisesRegex(ValueError, "reclaimable reserve below floor"):
            self.check(300000, 300000, self.GIB, self.SANITY, arc=(self.GIB, 512 * (1 << 20)))

    def test_c_min_above_size_counts_no_arc(self):
        with self.assertRaisesRegex(ValueError, "reclaimable reserve below floor"):
            self.check(300000, 300000, self.GIB, self.SANITY, arc=(1 << 20, 4 * self.GIB))
        result = self.check(300000, 618000, self.GIB, self.SANITY, arc=(1 << 20, 4 * self.GIB))
        self.assertEqual(result["reclaimable_arc_bytes"], 0)

    def test_missing_arc_counts_zero(self):
        with self.assertRaisesRegex(ValueError, "reclaimable reserve below floor"):
            self.check(300000, 300000, self.GIB, self.SANITY)
        result = self.check(300000, 618000, self.GIB, self.SANITY)
        self.assertEqual((result["arc_size"], result["arc_c_min"], result["reclaimable_arc_bytes"]), (None, None, 0))

    def test_exact_boundaries_pass(self):
        gib = self.GIB
        self.check(gib // 4096, self.SANITY // 4096 - gib // 4096, gib, self.SANITY)
        # Exactly at the sanity floor with the ARC making up the difference.
        self.check(gib // 4096, 0, gib, self.SANITY, arc=(self.SANITY - gib + 4096, 4096))
        with self.assertRaisesRegex(ValueError, "reclaimable reserve below floor"):
            self.check(gib // 4096, 0, gib, self.SANITY, arc=(self.SANITY - gib + 4095, 4096))

    def test_without_reclaimable_floor_only_free_counts(self):
        with self.assertRaisesRegex(ValueError, "free-page reserve below floor"):
            self.check(100000, 5000000, 512 * (1 << 20), arc=(64 * self.GIB, 0))
        self.check(140000, 0, 512 * (1 << 20))

    def test_malformed_observations_refuse(self):
        good = self.output(700000, 300000, (self.GIB, 0)).splitlines()
        cases = {
            "partial ARC pair": "\n".join(good[:4]) + "\n",
            "only c_min": "\n".join(good[:3] + good[4:]) + "\n",
            "missing page OID": "\n".join(good[1:]) + "\n",
            "duplicate OID": "\n".join(good + good[:1]) + "\n",
            "unknown OID": "\n".join(good + ["vm.swap_total=0"]) + "\n",
            "no separator": "\n".join(good[:4] + ["kstat.zfs.misc.arcstats.c_min 0"]) + "\n",
            "negative": "\n".join(good[:4] + ["kstat.zfs.misc.arcstats.c_min=-1"]) + "\n",
            "non-decimal": "\n".join(good[:4] + ["kstat.zfs.misc.arcstats.c_min=0x10"]) + "\n",
            "non-ascii digit": "\n".join(good[:4] + ["kstat.zfs.misc.arcstats.c_min=\u0661"]) + "\n",
            "blank line": "\n".join(good[:2] + [""] + good[2:]) + "\n",
            "old -n output": "4096\n700000\n300000\n",
        }
        for name, raw in cases.items():
            with self.subTest(name), self.assertRaisesRegex(ValueError, "observation"):
                self.check(0, 0, self.GIB, self.SANITY, raw=raw)

    def test_page_size_changed_refuses(self):
        with self.assertRaisesRegex(ValueError, "free-page reserve below floor"):
            self.check(0, 0, self.GIB, self.SANITY, raw=self.output(700000, 300000, page=8192))


if __name__ == "__main__":
    unittest.main()
