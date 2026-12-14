#!/usr/bin/env python3
"""R34-1 (zq3-r34): an EAGAIN during the payload release.

T2's release failed with BlockingIOError errno 11 on 'sync', either the
authentication inventory's stat (record not yet consumed) or the payload
unlink (record consumed). Real local syscalls as in GuestRetentionTests; the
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

    def test_unlink_eagain_is_retried_and_releases(self):
        retained = self.run_case()
        code, events = self.release_main(
            retained, unlink=failing(os.unlink, "sync", [errno.EAGAIN, errno.EAGAIN]))
        self.assertEqual(code, 0, events)
        self.assertFalse(self.leaf().exists())
        self.assertTrue((self.run_dir / "released-sync.json").exists())
        retries = [event for event in events if event["event"] == "release-retry"]
        self.assertEqual([(e["syscall"], e["role"], e["errno"], e["attempt"], e["record_consumed"])
                          for e in retries],
                         [("unlink", "payload", errno.EAGAIN, 1, True),
                          ("unlink", "payload", errno.EAGAIN, 2, True)])
        self.assertEqual(self.sleeps.call_count, 2)
        self.assertEqual(events[-1]["event"], "terminal")
        self.assertTrue(events[-1]["payload_released"])

    def test_inventory_stat_eagain_is_retried_before_the_record_is_consumed(self):
        retained = self.run_case()
        code, events = self.release_main(retained, stat=failing(os.stat, "sync", [errno.EAGAIN]))
        self.assertEqual(code, 0, events)
        retry = next(event for event in events if event["event"] == "release-retry")
        self.assertEqual((retry["syscall"], retry["role"], retry["record_consumed"]),
                         ("stat", "payload", False))
        self.assertFalse(self.leaf().exists())
        # PM-1: the stat is a recorded call, so its errno is a reply event.
        failed = [event for event in events if event["event"] == "reply" and event["errno"]]
        self.assertEqual([(event["operation"], event["errno"]) for event in failed],
                         [("stat-retained-payload", errno.EAGAIN)])

    def test_persistent_stat_eagain_fails_before_consumption(self):
        retained = self.run_case()
        code, events = self.release_main(retained, stat=failing(os.stat, "sync", [errno.EAGAIN] * 50))
        self.assertEqual(code, 1)
        failure = self.failure(events)
        self.assertEqual((failure["syscall"], failure["role"], failure["record_consumed"],
                          failure["payload_index"]), ("stat", "payload", False, 1))
        # Not consumed: the record and the whole leaf stay as they were.
        self.assertTrue((self.run_dir / "release-sync.json").exists())
        self.assertFalse((self.run_dir / "released-sync.json").exists())
        self.assertEqual(len(list(self.leaf().iterdir())), 4)

    def test_persistent_eagain_fails_bounded_and_names_the_syscall(self):
        retained = self.run_case()
        code, events = self.release_main(
            retained, unlink=failing(os.unlink, "sync", [errno.EAGAIN] * 50))
        self.assertEqual(code, 1)
        failure = self.failure(events)
        self.assertEqual((failure["syscall"], failure["role"], failure["errno"],
                          failure["record_consumed"], failure["payload_index"]),
                         ("unlink", "payload", errno.EAGAIN, True, 1))
        self.assertEqual(failure["attempt"], len(guest.RELEASE_EAGAIN_PAUSES) + 1)
        self.assertEqual(self.sleeps.call_count, len(guest.RELEASE_EAGAIN_PAUSES))
        # Consumed record, partial leaf: preserved, never a second release.
        self.assertTrue((self.run_dir / "released-sync.json").exists())
        self.assertTrue((self.leaf() / "sync").exists())
        self.assertFalse((self.leaf() / "ordinary").exists())

    def test_enoent_after_eagain_stays_uncertain(self):
        # Negative: the first unlink may have taken effect before its EAGAIN;
        # ENOENT on the retry is never read as success.
        retained = self.run_case()
        code, events = self.release_main(
            retained, unlink=failing(os.unlink, "sync", [errno.EAGAIN, errno.ENOENT]))
        self.assertEqual(code, 1)
        failure = self.failure(events)
        self.assertEqual((failure["syscall"], failure["errno"], failure["after_eagain"]),
                         ("unlink", errno.ENOENT, True))
        self.assertFalse(events[-1]["payload_released"])

    def test_other_errno_is_not_retried(self):
        retained = self.run_case()
        code, events = self.release_main(
            retained, unlink=failing(os.unlink, "sync", [errno.EIO]))
        self.assertEqual(code, 1)
        self.assertFalse([event for event in events if event["event"] == "release-retry"])
        failure = self.failure(events)
        self.assertEqual((failure["syscall"], failure["errno"], failure["attempt"],
                          failure["after_eagain"]), ("unlink", errno.EIO, 1, False))
        self.sleeps.assert_not_called()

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
            retained, unlink=failing(os.unlink, "sync", [errno.EAGAIN] * 50))
        for event in events:
            if event["event"] in {"failure", "release-retry"}:
                for name in ["syscall", "role"]:
                    self.assertRegex(event[name], r"\A[a-z-]{1,24}\Z")
                tags = json.dumps({k: event[k] for k in guest.RELEASE_TAGS if k in event})
                self.assertIsNone(TOKEN_SHAPED.search(tags), tags)
                self.assertNotIn(retained["release_token"], tags)

    def test_leaf_open_eagain_is_retried(self):
        retained = self.run_case()
        leaf = "zq3-test-sync"
        real = guest.owned

        calls = {"n": 0}

        def flaky(path, *args, **kwargs):
            if path == leaf:
                calls["n"] += 1
                # 1st: the inventory's open; 2nd: the release's leaf open.
                if calls["n"] == 2:
                    raise OSError(errno.EAGAIN, os.strerror(errno.EAGAIN), path)
            return real(path, *args, **kwargs)
        with mock.patch.object(guest, "owned", flaky):
            code, events = self.release_main(retained)
        self.assertEqual(code, 0, events)
        retry = next(event for event in events if event["event"] == "release-retry")
        self.assertEqual((retry["syscall"], retry["role"], retry["record_consumed"]),
                         ("open", "leaf", True))


def load_tests(loader, tests, pattern):
    """Only this module's own tests; the inherited ones run in test_preparation."""
    own = [name for name, value in vars(ReleaseEagainTests).items() if name.startswith("test_")]
    return unittest.TestSuite(ReleaseEagainTests(name) for name in sorted(own))


if __name__ == "__main__":
    unittest.main()
