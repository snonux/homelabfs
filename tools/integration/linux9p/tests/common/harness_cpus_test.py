#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Unit tests for harness_cpus (du4) with fake /proc and /sys trees.

Nothing here pins this process or reads the real /proc/stat: every reader
gets a temporary root and pick_cpus gets a fake sleep.
"""
from pathlib import Path
import sys
import tempfile
import unittest

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import harness_cpus  # noqa: E402

# A laptop like the one cr4 measured: 8 CPUs, SMT pairs (n, n+4).
LAPTOP_CORES = {cpu: (cpu % 4, cpu % 4 + 4) for cpu in range(8)}


def stat_text(ticks):
    """A /proc/stat with one cpuN line per {cpu: (busy, idle)} entry."""
    lines = ["cpu  1 2 3 4 5 6 7 8 0 0"]
    for cpu, (busy, idle) in sorted(ticks.items()):
        # user nice system idle iowait irq softirq steal guest guest_nice
        lines.append(f"cpu{cpu} {busy} 0 0 {idle} 0 0 0 0 0 0")
    lines.append("intr 1 2 3")
    return "\n".join(lines) + "\n"


class FakeRoots:
    """Temporary /proc and /sys trees for one machine."""

    def __init__(self, online, cores, stats):
        self.dir = tempfile.TemporaryDirectory(prefix="hfs-du4-cpus-")
        root = Path(self.dir.name)
        self.proc, self.sys = root / "proc", root / "sys"
        self.proc.mkdir()
        self.stats = list(stats)
        self.write_stat()
        cpu_dir = self.sys / "devices/system/cpu"
        cpu_dir.mkdir(parents=True)
        (cpu_dir / "online").write_text(online + "\n")
        for cpu, siblings in cores.items():
            topology = cpu_dir / f"cpu{cpu}/topology"
            topology.mkdir(parents=True)
            (topology / "core_cpus_list").write_text(
                ",".join(map(str, siblings)) + "\n")

    def write_stat(self):
        (self.proc / "stat").write_text(stat_text(self.stats.pop(0)))

    def close(self):
        self.dir.cleanup()


class ChooseTests(unittest.TestCase):
    def test_busiest_cpus_zero_and_one_are_avoided(self):
        # The cr4 forced case: busy loops on CPUs 0-1, the rest idle.
        busy = {cpu: 0.0 for cpu in range(8)}
        busy.update({0: 1.0, 1: 1.0})
        chosen = harness_cpus.choose_cpus(set(range(8)), LAPTOP_CORES, busy)
        self.assertEqual(chosen, [2, 3])

    def test_chosen_cpus_are_on_distinct_cores(self):
        busy = {cpu: 0.5 for cpu in range(8)}
        busy.update({2: 0.0, 6: 0.01, 3: 0.02})
        chosen = harness_cpus.choose_cpus(set(range(8)), LAPTOP_CORES, busy)
        self.assertEqual(chosen, [2, 3])

    def test_busy_sibling_counts_against_its_core(self):
        # CPU 1 is idle, but its sibling 5 is saturated; core (3,7) is
        # slightly busier per CPU but quiet as a whole.
        busy = {cpu: 0.5 for cpu in range(8)}
        busy.update({0: 0.0, 4: 0.0, 1: 0.0, 5: 1.0, 3: 0.1, 7: 0.1})
        chosen = harness_cpus.choose_cpus(set(range(8)), LAPTOP_CORES, busy)
        self.assertEqual(chosen, [0, 3])

    def test_only_allowed_cpus_are_chosen(self):
        busy = {cpu: 0.0 for cpu in range(8)}
        busy.update({4: 1.0, 5: 1.0})
        chosen = harness_cpus.choose_cpus({4, 5, 6}, LAPTOP_CORES, busy)
        self.assertEqual(chosen, [4, 6])

    def test_one_core_falls_back_to_its_siblings(self):
        cores = {0: (0, 1), 1: (0, 1)}
        chosen = harness_cpus.choose_cpus({0, 1}, cores, {0: 0.9, 1: 0.1})
        self.assertEqual(chosen, [0, 1])

    def test_unknown_topology_and_load(self):
        # No topology: each CPU is its own core. No load figure: least
        # preferred, then lowest number.
        chosen = harness_cpus.choose_cpus({0, 1, 2, 3}, {}, {3: 0.2})
        self.assertEqual(chosen, [0, 3])

    def test_override_restores_old_pinning(self):
        busy = {cpu: 0.0 for cpu in range(8)}
        busy.update({0: 1.0, 1: 1.0})
        chosen = harness_cpus.choose_cpus(set(range(8)), LAPTOP_CORES, busy,
                                          override="0-1")
        self.assertEqual(chosen, [0, 1])

    def test_override_outside_allowed_or_empty_is_refused(self):
        for override in ["8", "1,9", " ", "x", "3-1"]:
            with self.subTest(override=override):
                with self.assertRaises(ValueError):
                    harness_cpus.choose_cpus(set(range(8)), LAPTOP_CORES, {},
                                             override=override)

    def test_no_allowed_cpu_is_refused(self):
        with self.assertRaises(ValueError):
            harness_cpus.choose_cpus(set(), LAPTOP_CORES, {})


class ParseTests(unittest.TestCase):
    def test_cpu_list(self):
        self.assertEqual(harness_cpus.cpu_list("0-2,5,7-8\n"), [0, 1, 2, 5, 7, 8])
        self.assertEqual(harness_cpus.format_cpu_list([5, 0, 1, 2, 7]), "0-2,5,7")
        for bad in ["", "a", "1-", "3-1", "-1"]:
            with self.subTest(bad=bad):
                with self.assertRaises(ValueError):
                    harness_cpus.cpu_list(bad)

    def test_busy_between_two_samples(self):
        before = {0: (100, 1000), 1: (100, 1000), 2: (500, 1000)}
        after = {0: (200, 1100), 1: (100, 1100), 2: (400, 900)}
        busy = harness_cpus.busy_between(before, after)
        self.assertEqual(busy, {0: 1.0, 1: 0.0})  # 2 went backwards: unknown


class PickTests(unittest.TestCase):
    def test_pick_reads_fake_proc_and_sys(self):
        # Two samples, (busy, idle) ticks: CPUs 0, 1 and 5 busy; 2-3 idle;
        # 6 lightly busy, so core (2,6) is 5 % busy and (3,7) wins.
        first = {cpu: (0, 0) for cpu in range(8)}
        second = {cpu: (0, 100) for cpu in range(8)}
        second.update({0: (100, 0), 1: (100, 0), 5: (90, 10), 6: (10, 90)})
        roots = FakeRoots("0-7", LAPTOP_CORES, [first, second])
        self.addCleanup(roots.close)
        choice = harness_cpus.pick_cpus(
            set(range(8)), env={}, proc_root=roots.proc, sys_root=roots.sys,
            sleep=lambda _: roots.write_stat())
        self.assertEqual(choice["cpus"], [2, 3])
        self.assertEqual(choice["rule"], "least busy CPUs on distinct cores")
        self.assertEqual(choice["busy_percent"], {"2": 0.0, "3": 0.0})
        self.assertEqual(choice["core_busy_percent"], {"2": 5.0, "3": 0.0})
        self.assertEqual(choice["candidates"], "0-7")

    def test_pick_drops_offline_cpus(self):
        first = {cpu: (0, 0) for cpu in range(4)}
        second = {cpu: (0, 100) for cpu in range(4)}
        second.update({0: (100, 0)})
        cores = {cpu: (cpu,) for cpu in range(4)}
        roots = FakeRoots("0-1,3", cores, [first, second])
        self.addCleanup(roots.close)
        choice = harness_cpus.pick_cpus(
            {0, 1, 2, 3}, env={}, proc_root=roots.proc, sys_root=roots.sys,
            sleep=lambda _: roots.write_stat())
        self.assertEqual(choice["cpus"], [1, 3])
        self.assertEqual(choice["candidates"], "0-1,3")

    def test_pick_keeps_to_an_affinity_narrower_than_the_online_set(self):
        # All of 0-7 are online and 0-3 are idle, but the process may only
        # run on 4-6, where 4 is busy: the choice must stay inside 4-6.
        first = {cpu: (0, 0) for cpu in range(8)}
        second = {cpu: (0, 100) for cpu in range(8)}
        second.update({4: (100, 0)})
        roots = FakeRoots("0-7", LAPTOP_CORES, [first, second])
        self.addCleanup(roots.close)
        choice = harness_cpus.pick_cpus(
            {4, 5, 6}, env={}, proc_root=roots.proc, sys_root=roots.sys,
            sleep=lambda _: roots.write_stat())
        self.assertEqual(choice["cpus"], [5, 6])
        self.assertEqual(choice["candidates"], "4-6")

    def test_pick_says_the_load_is_unknown_when_no_counter_advanced(self):
        # Both samples are equal, so no CPU has a busy figure: the choice
        # falls back to the lowest numbers and the log line must say why.
        same = {cpu: (10, 90) for cpu in range(8)}
        roots = FakeRoots("0-7", LAPTOP_CORES, [same, same])
        self.addCleanup(roots.close)
        choice = harness_cpus.pick_cpus(
            set(range(8)), env={}, proc_root=roots.proc, sys_root=roots.sys,
            sleep=lambda _: roots.write_stat())
        self.assertEqual(choice["cpus"], [0, 1])
        self.assertEqual(
            harness_cpus.describe(choice),
            "harness cpus: pinned to 0-1 (least busy CPUs on distinct cores, "
            "from 0-7 over 1.0 s); load unknown: no CPU counters advanced")

    def test_describe_override_does_not_claim_an_unknown_load(self):
        # No sample was taken under the override, so nothing is said of load.
        choice = dict(cpus=[0, 1], rule="HFS_HARNESS_CPUS=0-1", candidates="0-7",
                      sample_seconds=0.0, busy_percent={}, core_busy_percent={})
        self.assertEqual(harness_cpus.describe(choice),
                         "harness cpus: pinned to 0-1 (HFS_HARNESS_CPUS=0-1, from 0-7)")

    def test_pick_override_accepts_one_cpu_or_more_than_two(self):
        roots = FakeRoots("0-7", LAPTOP_CORES, [{}])
        self.addCleanup(roots.close)
        for override, cpus in [("3", [3]), ("0-2,5", [0, 1, 2, 5])]:
            with self.subTest(override=override):
                choice = harness_cpus.pick_cpus(
                    set(range(8)), env={"HFS_HARNESS_CPUS": override},
                    proc_root=roots.proc, sys_root=roots.sys)
                self.assertEqual(choice["cpus"], cpus)

    def test_pick_empty_override_is_refused(self):
        roots = FakeRoots("0-7", LAPTOP_CORES, [{}])
        self.addCleanup(roots.close)
        with self.assertRaises(ValueError):
            harness_cpus.pick_cpus(set(range(8)), env={"HFS_HARNESS_CPUS": ""},
                                   proc_root=roots.proc, sys_root=roots.sys)

    def test_pick_override_skips_the_sample(self):
        roots = FakeRoots("0-7", LAPTOP_CORES, [{}])
        self.addCleanup(roots.close)

        def no_sleep(_):
            raise AssertionError("override must not sample")

        choice = harness_cpus.pick_cpus(
            set(range(8)), env={"HFS_HARNESS_CPUS": "0-1"},
            proc_root=roots.proc, sys_root=roots.sys, sleep=no_sleep)
        self.assertEqual(choice["cpus"], [0, 1])
        self.assertEqual(choice["rule"], "HFS_HARNESS_CPUS=0-1")

    def test_describe(self):
        choice = dict(cpus=[2, 3], rule="least busy CPUs on distinct cores",
                      candidates="0-7", sample_seconds=1.0,
                      busy_percent={"2": 0.0, "3": 1.5},
                      core_busy_percent={"2": 3.3, "3": 1.5})
        self.assertEqual(
            harness_cpus.describe(choice),
            "harness cpus: pinned to 2-3 (least busy CPUs on distinct cores, "
            "from 0-7 over 1.0 s); busy % cpu2 0.0 (core 3.3), cpu3 1.5 (core 1.5)")


if __name__ == "__main__":
    unittest.main()
