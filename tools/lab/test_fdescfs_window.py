#!/usr/bin/env python3
"""Offline failure/ownership regressions; every host operation is substituted."""
import copy
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

SPEC = importlib.util.spec_from_file_location("fdescfs_window", Path(__file__).with_name("fdescfs-window.py"))
WINDOW = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(WINDOW)

MODULES = """Id Refs Address Size Name
 1 92 0xffffffff80200000 2351f30 kernel (/boot/kernel/kernel)
    Contains modules:
         Id Name
        402 cubic
        387 if_lo
"""
ADDED = """ 2 1 0xffffffff82000000 100 fdescfs.ko (/boot/kernel/fdescfs.ko)
    Contains modules:
         Id Name
         20 fdescfs
"""
# The plan-declared window module, as loaded by zq3 Phase 4 step 4 (j44).
FUSEFS = """ 3 1 0xffffffff82100000 200 fusefs.ko (/boot/kernel/fusefs.ko)
    Contains modules:
         Id Name
         21 fusefs
"""
OTHER = """ 4 1 0xffffffff82200000 300 if_wg.ko (/boot/kernel/if_wg.ko)
    Contains modules:
         Id Name
         22 wg
"""
FUSEFS_PATH = "/boot/kernel/fusefs.ko"
FUSEFS_SHA = "b" * 64
# The window row setup added (after.json) and a run's leftover native FUSE row.
WINDOW_ROW = "fdescfs /dev/fd fdescfs rw 0 0\n"
FUSE_ROW = "/dev/fuse /var/tmp/hfs-zq3-r1/native fusefs rw 0 0\n"
# The two baseline rows, so a reordered table is expressible.
DEVFS_ROW = "devfs /dev devfs rw 0 0\n"
ZROOT_ROW = "zroot/ROOT/default / zfs rw 0 0\n"


def host(reply, table, calls=None):
    """Fake `command`: `mount -p` lists `table`; anything else is the helper.

    `table` is a string or a callable returning one, so a test can change the
    listing between two dispatches. `calls` collects the helper argvs only.
    """
    def run(argv, **_):
        if argv == [WINDOW.COMMANDS["mount"], "-p"]:
            text = table() if callable(table) else table
            return {"argv": argv, "exit": 0, "stdout": text, "stderr": ""}
        if calls is not None:
            calls.append(argv)
        if isinstance(reply, BaseException):
            raise reply
        return reply
    return run


def descriptor(supported=False, identity="00000000:00000001"):
    return {"mount_type": "fdescfs" if supported else "devfs",
            "mount_id": identity, "supported": supported}


def load_owned(directory):
    return WINDOW.load(directory / "owned.json")


def baseline():
    return {"module": {"exit": 0}, "modules": MODULES + ADDED,
            "descriptor": descriptor(), "mounts": DEVFS_ROW + ZROOT_ROW,
            "boot": "same-boot"}


class WindowTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name) / "run"
        self.directory.mkdir()
        self.plan = {"before": baseline(), "namespace_helper": "/pinned/helper",
                     "module_policy": "preserve-existing-or-retain-new",
                     "window_module": {"path": FUSEFS_PATH, "sha256": FUSEFS_SHA},
                     "sha256": {"/boot/kernel/fdescfs.ko": "a" * 64, FUSEFS_PATH: FUSEFS_SHA}}
        WINDOW.persist(self.directory / "plan.json", self.plan)

    def own(self):
        owned = descriptor(True)
        WINDOW.persist(self.directory / "owned.json", owned)
        WINDOW.persist(self.directory / "module-baseline.json", self.plan["before"])
        # Setup's post-mount facts: the baseline plus exactly the window row.
        WINDOW.persist(self.directory / "after.json",
                       dict(self.plan["before"], descriptor=owned,
                            mounts=self.plan["before"]["mounts"] + WINDOW_ROW))
        return owned

    def live(self, *extra):
        """Live `mount -p` before the unmount: baseline, window row, extras."""
        return self.plan["before"]["mounts"] + WINDOW_ROW + "".join(extra)

    def test_changed_fsid_never_unmounts(self):
        self.own()
        with patch.object(WINDOW, "inspect", return_value=descriptor(True, "changed")), patch.object(WINDOW, "command") as command:
            with self.assertRaisesRegex(RuntimeError, "FSID/profile changed"):
                WINDOW.restore(self.plan, self.directory, "/inspector")
            command.assert_not_called()
        self.assertFalse((self.directory / "restore.intent.json").exists())

    def test_uncertain_unmount_cannot_be_replayed(self):
        owned = self.own()
        uncertain = WINDOW.CommandUncertain({"failure": "lost result", "pid": 1234, "stdout_base64": ""})
        calls = []
        with patch.object(WINDOW, "inspect", return_value=owned), patch.object(WINDOW, "command", side_effect=host(uncertain, self.live(), calls)):
            with self.assertRaises(WINDOW.CommandUncertain):
                WINDOW.restore(self.plan, self.directory, "/inspector")
            with self.assertRaisesRegex(RuntimeError, "already dispatched"):
                WINDOW.restore(self.plan, self.directory, "/inspector")
            self.assertEqual(len(calls), 1)
        self.assertTrue((self.directory / "restore.intent.json").exists())
        self.assertEqual(WINDOW.load(self.directory / "restore.uncertain.json")["pid"], 1234)
        self.assertFalse((self.directory / "restore.result.json").exists())

    def test_busy_normal_unmount_retains_ownership(self):
        owned = self.own()
        with patch.object(WINDOW, "inspect", return_value=owned), patch.object(WINDOW, "facts", return_value=self.plan["before"]), patch.object(WINDOW, "command", side_effect=host({"exit": 1, "stdout": "", "stderr": "busy"}, self.live())):
            with self.assertRaisesRegex(RuntimeError, "restore incomplete"):
                WINDOW.restore(self.plan, self.directory, "/inspector")
        self.assertTrue((self.directory / "owned.json").exists())
        self.assertFalse((self.directory / "restoration-summary.json").exists())

    def test_retained_module_is_not_full_restoration(self):
        owned = self.own()
        WINDOW.persist(self.directory / "module-retained.json", {"retained": True})
        with patch.object(WINDOW, "inspect", return_value=owned), patch.object(WINDOW, "facts", return_value=self.plan["before"]), patch.object(WINDOW, "command", side_effect=host({"exit": 0, "stdout": json.dumps({"unmounted_fsid": owned["mount_id"]})}, self.live())):
            WINDOW.restore(self.plan, self.directory, "/inspector")
        summary = WINDOW.load(self.directory / "restoration-summary.json")
        self.assertTrue(summary["mount_restored"])
        self.assertTrue(summary["module_retained_by_reviewed_plan"])
        self.assertFalse(summary["full_original_system_state_restored"])

    def restore_after(self, modules, file_sha=FUSEFS_SHA, plan=None, **changes):
        """Restore with substituted post-unmount facts; return the refusal or None.

        Only the inspector, facts, helper command and file digest boundaries
        are substituted; intent/result/summary evidence is real.
        """
        plan = plan or self.plan
        owned = self.own()
        after = dict(plan["before"], modules=modules, **changes)
        reply = {"exit": 0, "stdout": json.dumps({"unmounted_fsid": owned["mount_id"]})}
        with patch.object(WINDOW, "inspect", return_value=owned), \
                patch.object(WINDOW, "facts", return_value=after), \
                patch.object(WINDOW, "command", side_effect=host(reply, self.live())), \
                patch.object(WINDOW, "digest", return_value=file_sha):
            try:
                WINDOW.restore(plan, self.directory, "/inspector")
            except RuntimeError as failure:
                self.assertTrue((self.directory / "owned.json").exists())
                self.assertFalse((self.directory / "restoration-summary.json").exists())
                return failure
        return None

    def test_declared_window_module_is_accepted(self):
        self.assertIsNone(self.restore_after(MODULES + ADDED + FUSEFS))
        summary = WINDOW.load(self.directory / "restoration-summary.json")
        self.assertTrue(summary["mount_restored"])
        self.assertEqual(summary["window_module"], self.plan["window_module"])
        self.assertEqual(summary["window_module_loaded"][0][3:], ["fusefs.ko", FUSEFS_PATH])
        self.assertFalse(summary["full_original_system_state_restored"])

    def test_declared_window_module_may_stay_unloaded(self):
        self.assertIsNone(self.restore_after(MODULES + ADDED))
        summary = WINDOW.load(self.directory / "restoration-summary.json")
        self.assertIsNone(summary["window_module_loaded"])
        self.assertTrue(summary["full_original_system_state_restored"])

    def test_window_module_other_differences_refuse(self):
        cases = {
            "other_module": (MODULES + ADDED + OTHER, {}, "unexpected module"),
            "extra_unexpected_module": (MODULES + ADDED + FUSEFS + OTHER, {}, "unexpected module"),
            "wrong_hash": (MODULES + ADDED + FUSEFS, {"file_sha": "c" * 64}, "file hash changed"),
            "missing_fdescfs": (MODULES + FUSEFS, {}, "changed or missing"),
            "foreign_pathname": (MODULES + ADDED + FUSEFS.replace("(/boot/kernel/", "(/tmp/"),
                                 {}, "pathname changed"),
            "unregistered": (MODULES + ADDED + FUSEFS.replace(" 21 fusefs", " 21 other"),
                             {}, "not registered"),
            "changed_mounts": (MODULES + ADDED + FUSEFS,
                               {"mounts": "devfs /dev devfs rw 0 0\n/dev/fuse /mnt fusefs rw 0 0\n"},
                               "restore incomplete"),
        }
        for name, (modules, changes, pattern) in cases.items():
            with self.subTest(name=name):
                self.setUp()
                self.assertRegex(str(self.restore_after(modules, **changes)), pattern)

    def test_undeclared_window_module_refuses(self):
        plan = dict(self.plan, window_module=None)
        WINDOW.persist(self.directory / "plan.json.tmp", plan)
        (self.directory / "plan.json.tmp").replace(self.directory / "plan.json")
        self.assertRegex(str(self.restore_after(MODULES + ADDED + FUSEFS, plan=plan)),
                         "unexpected module")

    def test_window_module_declaration_is_checked(self):
        WINDOW.check_window_module(self.plan)
        WINDOW.check_window_module(dict(self.plan, window_module=None))
        cases = {
            "fdescfs": {"path": "/boot/kernel/fdescfs.ko", "sha256": "a" * 64},
            "foreign": {"path": "/tmp/fusefs.ko", "sha256": FUSEFS_SHA},
            "unpinned_hash": {"path": FUSEFS_PATH, "sha256": "d" * 64},
            "extra_key": {"path": FUSEFS_PATH, "sha256": FUSEFS_SHA, "name": "fusefs"},
            "not_object": [FUSEFS_PATH, FUSEFS_SHA],
        }
        for name, declared in cases.items():
            with self.subTest(name=name), self.assertRaises(RuntimeError):
                WINDOW.check_window_module(dict(self.plan, window_module=declared))

    def attempt(self, table, calls, after=None):
        """One restore against live `table`; return the refusal or None."""
        owned = load_owned(self.directory)
        reply = {"exit": 0, "stdout": json.dumps({"unmounted_fsid": owned["mount_id"]})}
        with patch.object(WINDOW, "inspect", return_value=owned), \
                patch.object(WINDOW, "facts", return_value=after or self.plan["before"]), \
                patch.object(WINDOW, "command", side_effect=host(reply, table, calls)):
            try:
                WINDOW.restore(self.plan, self.directory, "/inspector")
            except RuntimeError as failure:
                return failure
        return None

    def snapshot(self):
        """sha256 and mode of every file in the run directory."""
        return {str(path.relative_to(self.directory)):
                (hashlib.sha256(path.read_bytes()).hexdigest(), path.stat().st_mode)
                for path in sorted(self.directory.rglob("*")) if path.is_file()}

    def assert_nothing_dispatched(self, calls, before):
        """No helper call, no intent or summary, and a byte-identical run directory."""
        self.assertEqual(calls, [])
        self.assertEqual(self.snapshot(), before)
        self.assertFalse((self.directory / "restore.intent.json").exists())
        self.assertFalse((self.directory / "restoration-summary.json").exists())
        self.assertTrue((self.directory / "owned.json").exists())

    def test_leftover_native_mount_refuses_before_intent_then_retry_succeeds(self):
        # zq3-r29 R29-5: the operator skipped the native unmount. The first
        # restore must refuse before spending its one shot; once the mount is
        # unmounted normally, the second restore completes.
        self.own()
        calls = []
        before = self.plan["before"]
        unrestored = dict(before, mounts=before["mounts"] + FUSE_ROW)
        snapshot = self.snapshot()
        failure = self.attempt(self.live(FUSE_ROW), calls, after=unrestored)
        self.assertRegex(str(failure), "/var/tmp/hfs-zq3-r1/native")
        self.assertRegex(str(failure), "unmount it normally first")
        self.assertRegex(str(failure), "never forced")
        self.assert_nothing_dispatched(calls, snapshot)
        self.assertIsNone(self.attempt(self.live(), calls))
        self.assertEqual(calls, [["/pinned/helper", "unmount", descriptor(True)["mount_id"]]])
        summary = WINDOW.load(self.directory / "restoration-summary.json")
        self.assertTrue(summary["mount_restored"])

    def refusal(self, table):
        """Restore against live `table`; assert nothing dispatched; return the text."""
        self.setUp()
        self.own()
        calls = []
        snapshot = self.snapshot()
        after = dict(self.plan["before"], mounts=table.replace(WINDOW_ROW, "", 1))
        failure = self.attempt(table, calls, after)
        self.assertIsInstance(failure, RuntimeError)
        self.assert_nothing_dispatched(calls, snapshot)
        self.assertRegex(str(failure), "nothing dispatched$")
        return str(failure)

    def test_foreign_or_missing_mounts_also_refuse_before_intent(self):
        # The plan records no native mount point, so "of the run" cannot be
        # told apart: any mount difference the final comparison would reject
        # refuses first, a foreign FUSE mount included.
        cases = {
            "foreign_fuse": self.live("/dev/fuse /mnt/other fusefs rw 0 0\n"),
            "tmpfs": self.live("tmpfs /tmp/x tmpfs rw 0 0\n"),
            "missing_baseline_rows": WINDOW_ROW,
            "reordered": ZROOT_ROW + DEVFS_ROW + WINDOW_ROW,
            "duplicated_baseline_row": self.live(DEVFS_ROW),
        }
        for name, table in cases.items():
            with self.subTest(name=name):
                self.refusal(table)

    def test_each_difference_kind_has_its_own_message(self):
        # An extra row is unmounted normally and restore rerun; a vanished
        # baseline row must not be met with a blind rerun; an order or
        # duplicate difference has no row to unmount. Mixed lists each.
        extra, missing = "unmount it normally first (never forced), then rerun restore", \
            "missing baseline row: " + ZROOT_ROW.strip()
        order = "differs from baseline in order or duplicates"
        vanished = "vanished; do not rerun restore blindly, investigate and restore it"
        cases = {
            "extra": (self.live(FUSE_ROW), [extra, FUSE_ROW.strip()], [vanished, order]),
            "missing": (DEVFS_ROW + WINDOW_ROW, [missing, vanished], [extra, order]),
            "reordered": (ZROOT_ROW + DEVFS_ROW + WINDOW_ROW, [order], [extra, vanished, "missing baseline row"]),
            "duplicate": (self.live(DEVFS_ROW), [order], [extra, vanished, "missing baseline row"]),
            "mixed": (DEVFS_ROW + WINDOW_ROW + FUSE_ROW, [extra, missing, vanished], [order]),
            "all": (DEVFS_ROW + DEVFS_ROW + WINDOW_ROW + FUSE_ROW,
                    [extra, missing, vanished, order], []),
        }
        for name, (table, present, absent) in cases.items():
            with self.subTest(name=name):
                text = self.refusal(table)
                for phrase in present:
                    self.assertIn(phrase, text)
                for phrase in absent:
                    self.assertNotIn(phrase, text)
        self.assertIn(" | ", self.refusal(self.live(FUSE_ROW, "tmpfs /tmp/x tmpfs rw 0 0\n")))

    def test_precheck_agrees_with_compare_restored(self):
        # Same predicate: the pre-check refuses a live table exactly when
        # compare_restored would refuse that table minus the window row, and
        # both refuse a reordered or duplicate-row table (before 3y4 the
        # final check required exact text equality).
        baseline = self.plan["before"]
        accepted = (self.live(), WINDOW_ROW + baseline["mounts"])
        refused = tuple(self.live(extra) for extra in (
            FUSE_ROW, "/dev/fuse /mnt/other fusefs rw 0 0\n",
            "tmpfs /tmp/x tmpfs rw 0 0\n", FUSE_ROW + FUSE_ROW, DEVFS_ROW)) + (
            WINDOW_ROW, self.live() + WINDOW_ROW,
            ZROOT_ROW + DEVFS_ROW + WINDOW_ROW, DEVFS_ROW + WINDOW_ROW + ZROOT_ROW + ZROOT_ROW)
        for table in accepted + refused:
            with self.subTest(table=table):
                self.setUp()
                self.own()
                projected = table.replace(WINDOW_ROW, "", 1)
                try:
                    WINDOW.compare_restored(self.plan, baseline, dict(baseline, mounts=projected))
                    final_refuses = False
                except RuntimeError:
                    final_refuses = True
                self.assertEqual(final_refuses, table in refused)
                calls = []
                self.attempt(table, calls, after=dict(baseline, mounts=projected))
                self.assertEqual(not calls, final_refuses)

    def test_failed_mount_listing_refuses_before_intent(self):
        def broken():
            raise WINDOW.CommandUncertain({"failure": "deadline"})
        for name, table in {"exit_1": None, "uncertain": broken}.items():
            with self.subTest(name=name):
                self.setUp()
                self.own()
                calls = []
                snapshot = self.snapshot()
                if table is None:
                    reply = {"exit": 1, "stdout": "", "stderr": "mount: failed"}
                    with patch.object(WINDOW, "inspect", return_value=descriptor(True)), \
                            patch.object(WINDOW, "command", side_effect=lambda argv, **_: calls.append(argv) or reply):
                        with self.assertRaisesRegex(RuntimeError, "facts command failed"):
                            WINDOW.restore(self.plan, self.directory, "/inspector")
                    self.assertEqual(calls, [[WINDOW.COMMANDS["mount"], "-p"]])
                    calls.clear()
                else:
                    self.assertIsInstance(self.attempt(table, calls), WINDOW.CommandUncertain)
                self.assert_nothing_dispatched(calls, snapshot)

    def test_unclear_window_row_refuses_before_intent(self):
        # The window row is what setup added; without exactly one (none, or
        # two), the projection is unknown, so restore refuses rather than
        # guess, and names the two files to inspect.
        for name, added in {"zero_rows": "", "two_rows": WINDOW_ROW + FUSE_ROW}.items():
            with self.subTest(name=name):
                self.setUp()
                self.own()
                (self.directory / "after.json").unlink()
                before = self.plan["before"]
                WINDOW.persist(self.directory / "after.json",
                               dict(before, mounts=before["mounts"] + added))
                calls = []
                snapshot = self.snapshot()
                text = str(self.attempt(self.live(), calls))
                self.assertIn("exactly one window row", text)
                self.assertIn("after.json", text)
                self.assertIn("module-baseline.json", text)
                self.assertIn("nothing dispatched", text)
                self.assert_nothing_dispatched(calls, snapshot)

    def test_earlier_preconditions_refuse_first(self):
        # Order: plan.json unchanged, no restore.intent.json, owned descriptor,
        # then the mount table. Each earlier refusal keeps its own message
        # with a leftover mount listed, and the table is not even read.
        listings = []
        table = lambda: listings.append(1) or self.live(FUSE_ROW)
        self.own()
        WINDOW.persist(self.directory / "restore.intent.json", {"argv": []})
        self.assertRegex(str(self.attempt(table, [])), "already dispatched")
        (self.directory / "restore.intent.json").unlink()
        changed = dict(self.plan, run_id="other")
        with patch.object(WINDOW, "command", side_effect=host({}, table)):
            with self.assertRaisesRegex(RuntimeError, "plan changed"):
                WINDOW.restore(changed, self.directory, "/inspector")
        with patch.object(WINDOW, "inspect", return_value=descriptor(True, "changed")), \
                patch.object(WINDOW, "command", side_effect=host({}, table)):
            with self.assertRaisesRegex(RuntimeError, "FSID/profile changed"):
                WINDOW.restore(self.plan, self.directory, "/inspector")
        self.assertEqual(listings, [])
        self.assertFalse((self.directory / "restore.intent.json").exists())

    def test_existing_mount_preserved(self):
        original = descriptor(True)
        WINDOW.persist(self.directory / "existing.json", original)
        with patch.object(WINDOW, "inspect", return_value=original), patch.object(WINDOW, "command") as command:
            WINDOW.restore(self.plan, self.directory, "/inspector")
            command.assert_not_called()

    def test_module_load_rejects_unrelated_change(self):
        before = baseline()
        before["module"] = {"exit": 1}
        before["modules"] = MODULES
        after = copy.deepcopy(before)
        after.update(module={"exit": 0}, modules=MODULES + ADDED, boot="changed")
        with patch.object(WINDOW, "command", return_value={"exit": 0}), patch.object(WINDOW, "facts", return_value=after):
            with self.assertRaisesRegex(RuntimeError, "unrelated state changed"):
                WINDOW.load_module(self.plan, self.directory, "/inspector", before)
        self.assertFalse((self.directory / "module-baseline.json").exists())

    def test_module_load_records_retention(self):
        before = baseline()
        before["module"] = {"exit": 1}
        before["modules"] = MODULES
        after = copy.deepcopy(before)
        after.update(module={"exit": 0}, modules=MODULES + ADDED)
        with patch.object(WINDOW, "command", return_value={"exit": 0}), patch.object(WINDOW, "facts", return_value=after):
            self.assertEqual(WINDOW.load_module(self.plan, self.directory, "/inspector", before), after)
        self.assertTrue((self.directory / "module-retained.json").exists())

    def test_module_load_rejects_foreign_pathname(self):
        before = baseline()
        before["module"] = {"exit": 1}
        before["modules"] = MODULES
        after = copy.deepcopy(before)
        after.update(module={"exit": 0}, modules=MODULES + ADDED.replace("/boot/kernel/fdescfs.ko", "/foreign/fdescfs.ko"))
        with patch.object(WINDOW, "command", return_value={"exit": 0}), patch.object(WINDOW, "facts", return_value=after):
            with self.assertRaisesRegex(RuntimeError, "pathname changed"):
                WINDOW.load_module(self.plan, self.directory, "/inspector", before)
        self.assertFalse((self.directory / "module-retained.json").exists())

    def test_live_module_refs_do_not_change_identity(self):
        self.assertEqual(WINDOW.module_files(MODULES), WINDOW.module_files(MODULES.replace(" 1 92 ", " 1 93 ")))

    def test_actual_selected_host_inventory_preserves_pathnames(self):
        actual = Path(__file__).with_name("testdata") / "fdescfs-kldstat-f3-20261105.txt"
        groups = WINDOW.module_files(actual.read_text())
        self.assertEqual(len(groups), 24)
        self.assertEqual(groups["kernel"][0], ["1", "0xffffffff80200000", "2351f30", "kernel", "/boot/kernel/kernel"])
        self.assertEqual(groups["vmm.ko"][0][-1], "/boot/kernel/vmm.ko")
        changed = actual.read_text().replace("(/boot/kernel/vmm.ko)", "(/foreign/vmm.ko)")
        self.assertNotEqual(groups, WINDOW.module_files(changed))

    def test_malformed_module_inventory_refuses(self):
        cases = {
            "missing_path": MODULES.replace(" (/boot/kernel/kernel)", ""),
            "relative_path": MODULES.replace("/boot/kernel/kernel", "kernel"),
            "unclosed_path": MODULES.replace("kernel)", "kernel"),
            "wrong_columns": MODULES.replace("Address Size", "Address Bytes"),
            "missing_block_heading": MODULES.replace("    Contains modules:\n", ""),
            "missing_module_columns": MODULES.replace("         Id Name\n", ""),
            "invalid_entry": MODULES + "not a module row\n",
            "malformed_later_file": MODULES + ADDED.replace(" (/boot/kernel/fdescfs.ko)", ""),
            "duplicate_file": MODULES + MODULES.split("\n", 1)[1],
            "duplicate_file_id": MODULES + ADDED.replace(" 2 1 ", " 1 1 "),
            "incomplete_block": MODULES.split("    Contains modules:")[0],
        }
        for name, text in cases.items():
            with self.subTest(name=name), self.assertRaises(RuntimeError):
                WINDOW.module_files(text)

    def setup_attempt(self, before, after, helper_fsid="00000000:00000001", name="new-run"):
        # Only the root-UID admission boundary is substituted. Real private
        # directories and durable evidence are exercised; no host command runs.
        # `name` gives each subtest its own fresh run directory (no replay).
        directory = Path(self.temp.name) / name
        plan = dict(self.plan, before=before)
        original_stat = Path.stat

        def root_stat(path, *args, **kwargs):
            values = list(original_stat(path, *args, **kwargs))
            values[4] = 0
            return os.stat_result(values)

        with patch.object(Path, "stat", root_stat), patch.object(WINDOW, "facts", side_effect=[before, after]), patch.object(WINDOW, "command", return_value={"exit": 0, "stdout": json.dumps({"mounted_fsid": helper_fsid})}) as command:
            try:
                WINDOW.execute(plan, directory, "/inspector")
            except RuntimeError as failure:
                return directory, command.call_count, failure
        return directory, command.call_count, None

    def test_only_completed_matching_mount_gets_ownership(self):
        before = baseline()
        after = copy.deepcopy(before)
        after.update(descriptor=descriptor(True), mounts=before["mounts"] + "fdescfs /dev/fd fdescfs rw,nosuid 0 0\n")
        directory, calls, failure = self.setup_attempt(before, after)
        self.assertIsNone(failure)
        self.assertEqual(calls, 1)
        self.assertEqual(WINDOW.load(directory / "owned.json"), after["descriptor"])

    def test_masked_freebsd_151_row_gets_ownership(self):
        # Exact row zq3-r1 recorded on f3: fdesc_statfs masks nosuid, so
        # `mount -p` shows only rw although the helper set MNT_NOSUID.
        before = baseline()
        after = copy.deepcopy(before)
        after.update(descriptor=descriptor(True),
                     mounts=before["mounts"] + "fdescfs\t\t\t/dev/fd\t\t\tfdescfs\trw\t\t0 0\n")
        directory, calls, failure = self.setup_attempt(before, after)
        self.assertIsNone(failure)
        self.assertEqual(calls, 1)
        self.assertEqual(WINDOW.load(directory / "owned.json"), after["descriptor"])

    def test_other_mounted_profiles_refuse_without_ownership(self):
        rows = ("fdescfs /dev/fd fdescfs ro 0 0", "fdescfs /dev/fd fdescfs rw,noexec 0 0",
                "fdescfs /dev/fd fdescfs rw,nosuid,noexec 0 0", "fdescfs /dev/fd fdescfs rw,ignore 0 0",
                "fdescfs /dev/fd fdescfs rw,nosuid,nosuid 0 0", "fdescfs /dev/fd fdescfs nosuid,rw 0 0",
                "other /dev/fd fdescfs rw 0 0", "fdescfs /dev/fd devfs rw 0 0", "fdescfs /dev/fd fdescfs rw 0")
        for index, row in enumerate(rows):
            with self.subTest(row=row):
                before = baseline()
                after = copy.deepcopy(before)
                after.update(descriptor=descriptor(True), mounts=before["mounts"] + row + "\n")
                directory, calls, failure = self.setup_attempt(before, after, name="run-%d" % index)
                self.assertIn("unexpected mounted profile", str(failure))
                self.assertEqual(calls, 1)
                self.assertFalse((directory / "owned.json").exists())
                self.assertTrue((directory / "after.json").exists())

    def test_mismatched_helper_fsid_preserves_without_claiming_ownership(self):
        before = baseline()
        after = copy.deepcopy(before)
        after.update(descriptor=descriptor(True), mounts=before["mounts"] + "fdescfs /dev/fd fdescfs rw,nosuid 0 0\n")
        directory, calls, failure = self.setup_attempt(before, after, "foreign")
        self.assertIn("FSID mismatch", str(failure))
        self.assertEqual(calls, 1)
        self.assertFalse((directory / "owned.json").exists())
        self.assertTrue((directory / "mount.result.json").exists())

    def test_existing_foreign_mount_refuses_before_module_load(self):
        before = baseline()
        before["module"] = {"exit": 1}
        before["mounts"] += "foreign /dev/fd/child tmpfs rw 0 0\n"
        directory, calls, failure = self.setup_attempt(before, before)
        self.assertIn("existing /dev/fd mount", str(failure))
        self.assertEqual(calls, 0)
        self.assertFalse((directory / "module-load.intent.json").exists())


if __name__ == "__main__":
    unittest.main()
