#!/usr/bin/env python3
"""R34-1 (zq3-r34): an EAGAIN during the payload release.

T2's release failed with BlockingIOError errno 11 on 'sync' at the
authentication inventory's payload stat (r34 stdout_events 12; see
docs/lab/R34-1-release-eagain.md). The release never retries (task 225 round
1, B2): any EAGAIN ends it at once as a failure naming its syscall, so r35
cannot hide a recurrence. Real local syscalls as in GuestRetentionTests; the
EAGAIN is injected by wrapping os.unlink/os.stat for one name. Local logic
only, never 9p or filesystem acceptance.
"""
import contextlib
import errno
import io
import json
import os
import re
import unittest
from unittest import mock

import test_preparation
from test_preparation import guest

TOKEN_SHAPED = re.compile(r"[0-9A-Fa-f]{32,}")


def failing(real, name, codes):
    """real(), except that calls on `name` first raise each errno in codes."""
    left = list(codes)

    def call(path, *args, **kwargs):
        if path == name and left:
            code = left.pop(0)
            raise OSError(code, os.strerror(code), path)
        return real(path, *args, **kwargs)
    return call


class ReleaseEagainTests(test_preparation.GuestRetentionTests):
    def setUp(self):
        super().setUp()
        sleeps = mock.patch.object(guest.time, "sleep")
        self.sleeps = sleeps.start()
        self.addCleanup(sleeps.stop)

    def release_main(self, retained, **patches):
        """guest.main() over a release request: every event, token included."""
        request = {**self.request, "version": guest.RELEASE_VERSION,
                   "token": retained["release_token"],
                   "inventory_sha256": retained["inventory_sha256"],
                   "correlation_sha256": "c" * 64}
        printed = io.StringIO()
        with contextlib.ExitStack() as stack:
            stack.enter_context(contextlib.redirect_stdout(printed))
            stack.enter_context(mock.patch.object(guest, "admit", lambda req, roots: roots.extend(
                os.dup(fd) for fd in self.roots)))
            stack.enter_context(mock.patch.object(guest.sys, "stdin", mock.Mock(
                buffer=io.BytesIO(json.dumps(request).encode()))))
            stack.enter_context(mock.patch.object(guest.sys, "argv", ["guest.py"]))
            stack.enter_context(mock.patch.object(guest.resource, "setrlimit"))
            for name, value in patches.items():
                stack.enter_context(mock.patch.object(guest.os, name, value))
            code = guest.main()
        return code, [json.loads(line) for line in printed.getvalue().splitlines()]

    def failure(self, events):
        return next(event for event in events if event["event"] == "failure")

    def assert_not_retried(self, events):
        self.sleeps.assert_not_called()
        self.assertFalse([event for event in events if event["event"] == "release-retry"])

    def test_stat_eagain_fails_at_once_before_consumption(self):
        """The r34 shape: one EAGAIN on the payload stat is a failure, not a retry."""
        retained = self.run_case()
        stat = mock.Mock(side_effect=failing(os.stat, "sync", [errno.EAGAIN]))
        code, events = self.release_main(retained, stat=stat)
        self.assertEqual(code, 1, events)
        self.assert_not_retried(events)
        self.assertEqual([call.args[0] for call in stat.call_args_list].count("sync"), 1)
        failure = self.failure(events)
        self.assertEqual((failure["syscall"], failure["role"], failure["errno"],
                          failure["record_consumed"], failure["payload_index"]),
                         ("stat", "payload", errno.EAGAIN, False, 1))
        # PM-1: the stat is a recorded call, so its errno is also a reply event.
        failed = [event for event in events if event["event"] == "reply" and event["errno"]]
        self.assertEqual([(event["operation"], event["errno"]) for event in failed],
                         [("stat-retained-payload", errno.EAGAIN)])
        # Not consumed: the record and the whole leaf stay as they were.
        self.assertTrue((self.run_dir / "release-sync.json").exists())
        self.assertFalse((self.run_dir / "released-sync.json").exists())
        self.assertEqual(len(list(self.leaf().iterdir())), 4)
        self.assertFalse(events[-1]["payload_released"])

    def test_unlink_eagain_fails_at_once_after_consumption(self):
        retained = self.run_case()
        code, events = self.release_main(
            retained, unlink=failing(os.unlink, "sync", [errno.EAGAIN]))
        self.assertEqual(code, 1)
        self.assert_not_retried(events)
        failure = self.failure(events)
        self.assertEqual((failure["syscall"], failure["role"], failure["errno"],
                          failure["record_consumed"], failure["payload_index"]),
                         ("unlink", "payload", errno.EAGAIN, True, 1))
        # Consumed record, partial leaf: preserved, never a second release.
        self.assertTrue((self.run_dir / "released-sync.json").exists())
        self.assertTrue((self.leaf() / "sync").exists())
        self.assertFalse((self.leaf() / "ordinary").exists())

    def test_leaf_open_eagain_fails_at_once(self):
        retained = self.run_case()
        leaf, real, calls = "zq3-test-sync", guest.owned, {"n": 0}

        def flaky(path, *args, **kwargs):
            if path == leaf:
                calls["n"] += 1
                # 1st: the inventory's open; 2nd: the release's leaf open.
                if calls["n"] == 2:
                    raise OSError(errno.EAGAIN, os.strerror(errno.EAGAIN), path)
            return real(path, *args, **kwargs)
        with mock.patch.object(guest, "owned", flaky):
            code, events = self.release_main(retained)
        self.assertEqual(code, 1, events)
        self.assert_not_retried(events)
        failure = self.failure(events)
        self.assertEqual((failure["syscall"], failure["role"], failure["record_consumed"]),
                         ("open", "leaf", True))

    def test_failure_carries_its_wall_clock_instant(self):
        retained = self.run_case()
        with mock.patch.object(guest.time, "time_ns", return_value=1_800_000_000_123_456_789):
            _, events = self.release_main(
                retained, stat=failing(os.stat, "sync", [errno.EAGAIN]))
        self.assertEqual(self.failure(events)["wall_ns"], 1_800_000_000_123_456_789)

    def with_directory(self):
        """The sync case plus a payload directory "d" holding "d/f", in the
        shape of credentials' setgid/created (PAYLOAD_DIRS, PAYLOAD_FILES)."""
        stack = contextlib.ExitStack()
        stack.enter_context(mock.patch.dict(guest.PAYLOAD_DIRS, {"sync": ["d"]}))
        stack.enter_context(mock.patch.dict(
            guest.PAYLOAD_FILES, {"sync": guest.PAYLOAD_FILES["sync"] + ["d/f"]}))
        self.addCleanup(stack.close)

    def run_case_with_directory(self):
        real_sync = guest.sync

        def sync_and_mkdir(probe):
            real_sync(probe)
            (self.leaf() / "d").mkdir()
            (self.leaf() / "d" / "f").touch()
        self.with_directory()
        with mock.patch.object(guest, "sync", sync_and_mkdir):
            return self.run_case()

    def test_rmdir_failure_index_is_offset_by_the_files(self):
        """payload_index: the release unlinks files 0..n-1, then rmdirs at n.."""
        retained = self.run_case_with_directory()
        code, events = self.release_main(retained, rmdir=failing(os.rmdir, "d", [errno.EAGAIN]))
        self.assertEqual(code, 1, events)
        failure = self.failure(events)
        files = guest.payload_files(self.request)
        self.assertEqual((failure["syscall"], failure["role"], failure["record_consumed"],
                          failure["payload_index"]), ("rmdir", "payload", True, len(files)))
        self.assertTrue((self.leaf() / "d").is_dir())

    def failed_index(self, **patches):
        """(syscall, payload_index) of a release of the sync case with "d"."""
        retained = self.run_case_with_directory()
        code, events = self.release_main(retained, **patches)
        self.assertEqual(code, 1, events)
        failure = self.failure(events)
        return failure["syscall"], failure["payload_index"]

    # e25 (PM6): one payload_index order. A name's inventory stat and its
    # release unlink/rmdir carry the same index (files 0..n-1, then the
    # directories from n, as test_rmdir_failure_index_is_offset_by_the_files
    # pins for the rmdir), so the index alone names the entry.
    def test_inventory_stat_index_of_a_directory_matches_its_rmdir(self):
        self.assertEqual(self.failed_index(stat=failing(os.stat, "d", [errno.EAGAIN])),
                         ("stat", len(guest.payload_files(self.request))))

    def test_inventory_stat_index_of_a_file_matches_its_unlink(self):
        stat = self.failed_index(stat=failing(os.stat, "d/f", [errno.EAGAIN]))
        self.assertEqual(stat, ("stat", guest.payload_files(self.request).index("d/f")))

    def test_unlink_index_of_a_file_matches_its_inventory_stat(self):
        unlink = self.failed_index(unlink=failing(os.unlink, "d/f", [errno.EAGAIN]))
        self.assertEqual(unlink, ("unlink", guest.payload_files(self.request).index("d/f")))

    def test_other_errno_is_not_retried(self):
        retained = self.run_case()
        code, events = self.release_main(
            retained, unlink=failing(os.unlink, "sync", [errno.EIO]))
        self.assertEqual(code, 1)
        self.assert_not_retried(events)
        failure = self.failure(events)
        self.assertEqual((failure["syscall"], failure["errno"]), ("unlink", errno.EIO))

    def test_clean_release_has_no_failure(self):
        retained = self.run_case()
        code, events = self.release_main(retained)
        self.assertEqual(code, 0, events)
        self.assertFalse([event for event in events if event["event"] == "failure"])
        self.assertTrue(events[-1]["payload_released"])
        self.assertFalse(self.leaf().exists())

    def test_refused_token_is_tagged_before_consumption(self):
        retained = self.run_case()
        code, events = self.release_main({**retained, "release_token": "0" * 64})
        self.assertEqual(code, 1)
        failure = self.failure(events)
        self.assertEqual((failure["error"], failure["role"], failure["record_consumed"]),
                         ("Refused", "record", False))
        self.assertTrue((self.run_dir / "release-sync.json").exists())

    def test_release_tags_are_token_free_words(self):
        retained = self.run_case()
        _, events = self.release_main(
            retained, unlink=failing(os.unlink, "sync", [errno.EAGAIN]))
        failure = self.failure(events)
        for name in ["syscall", "role"]:
            self.assertRegex(failure[name], r"\A[a-z-]{1,24}\Z")
        tags = json.dumps({k: failure[k] for k in guest.RELEASE_TAGS if k in failure})
        self.assertIsNone(TOKEN_SHAPED.search(tags), tags)
        self.assertNotIn(retained["release_token"], tags)


def load_tests(loader, tests, pattern):
    """Only this module's own tests; the inherited ones run in test_preparation."""
    own = [name for name, value in vars(ReleaseEagainTests).items() if name.startswith("test_")]
    return unittest.TestSuite(ReleaseEagainTests(name) for name in sorted(own))


if __name__ == "__main__":
    unittest.main()
