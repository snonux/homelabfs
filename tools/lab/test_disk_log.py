import json
import os
import struct
import tempfile
import unittest

import disk_log
from disk_log import DISCARD, FLUSH, FUA, SECTOR, Disks, DiskLog

SIZE = 64 * SECTOR


def entry(sector, data=b"", flags=0, count=None):
    count = len(data) // SECTOR if count is None else count
    return struct.pack("<QQQQ", sector, count, flags, 0).ljust(SECTOR, b"\0") + data


def mark(**fields):
    return (disk_log.MARK + json.dumps(fields).encode() + b"\n").ljust(4096, b"\0")


class LogCase(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)

    def path(self, name):
        return os.path.join(self.dir.name, name)

    def log(self, *entries, tail=b""):
        head = struct.pack("<QQQI", disk_log.MAGIC, disk_log.VERSION, 0, SECTOR).ljust(SECTOR, b"\0")
        with open(self.path("log"), "wb") as f:
            f.write(head + b"".join(entries) + tail)
        log = DiskLog(self.path("log"))
        self.addCleanup(log.f.close)
        return log

    def disk(self, log, cut, mode, seed=0, disks=None):
        with open(self.path("target"), "wb") as f:
            f.write(b"\xee" * SIZE)  # what an earlier cut left there
        disks = disks or Disks(log, self.path("base"), SIZE)
        fd = os.open(self.path("target"), os.O_RDWR)
        try:
            lost = disks.build(cut, mode, fd, seed)
        finally:
            os.close(fd)
        with open(self.path("target"), "rb") as f:
            return f.read(), lost


A, B, C = (bytes([c]) * SECTOR for c in b"ABC")


class TestDiskLog(LogCase):
    def test_kept_has_every_write_before_the_cut_and_nothing_else(self):
        log = self.log(entry(0, A), entry(1, B), entry(0, flags=FLUSH), entry(0, C))
        raw, lost = self.disk(log, 2, "kept")
        self.assertEqual((raw[:2 * SECTOR], lost), (A + B, 0))
        self.assertEqual(raw[2 * SECTOR:], bytes(SIZE - 2 * SECTOR))
        self.assertEqual(self.disk(log, 4, "kept")[0][:SECTOR], C)

    def test_dropped_keeps_what_was_flushed_and_loses_the_rest_in_some_order(self):
        log = self.log(entry(0, A), entry(0, flags=FLUSH), entry(1, B), entry(2, C))
        seen = set()
        for seed in range(60):
            raw, _ = self.disk(log, 4, "dropped", seed)
            self.assertEqual(raw[:SECTOR], A)
            seen.add((raw[SECTOR:2 * SECTOR] == B, raw[2 * SECTOR:3 * SECTOR] == C))
        self.assertEqual(seen, {(x, y) for x in (True, False) for y in (True, False)})

    def test_dropped_can_tear_a_write_at_a_sector(self):
        log = self.log(entry(0, A + B + C))
        lengths = {len(self.disk(log, 1, "dropped", seed)[0].rstrip(b"\0")) for seed in range(80)}
        self.assertEqual(lengths, {0, SECTOR, 2 * SECTOR, 3 * SECTOR})

    def test_the_bytes_of_a_flush_are_not_covered_by_it_unless_it_says_so(self):
        for flags, safe in ((FLUSH, 1), (FLUSH | FUA, 2)):
            log = self.log(entry(0, A), entry(1, B, flags))
            self.assertEqual(log.last_flush(2), safe)
        self.assertEqual(self.log(entry(0, A)).last_flush(1), 0)

    def test_a_discard_empties_and_has_no_bytes_in_the_log(self):
        log = self.log(entry(0, A), entry(0, flags=DISCARD, count=1), entry(1, B))
        self.assertEqual(self.disk(log, 3, "kept")[0][:2 * SECTOR], bytes(SECTOR) + B)

    def test_a_cut_before_an_earlier_one_starts_anew(self):
        log = self.log(entry(0, A), entry(1, B))
        disks = Disks(log, self.path("base"), SIZE)
        self.disk(log, 2, "kept", disks=disks)
        self.assertEqual(self.disk(log, 1, "kept", disks=disks)[0][:2 * SECTOR], A + bytes(SECTOR))

    def test_marks_say_what_was_reported_before_the_cut(self):
        log = self.log(entry(0, A), entry(8, mark(do="writing")), entry(1, B), entry(16, mark(do="written")))
        self.assertEqual([m["do"] for m in log.marks_before(3)], ["writing"])
        self.assertEqual([m["do"] for m in log.marks_before(4)], ["writing", "written"])

    def test_the_end_of_a_log_that_was_stopped(self):
        self.assertEqual(len(self.log(entry(0, A), tail=entry(1, B)[:SECTOR + 10]).entries), 1)
        self.assertEqual(len(self.log(entry(0, A), tail=bytes(4096)).entries), 1)

    def test_another_file_is_refused(self):
        with open(self.path("log"), "wb") as f:
            f.write(bytes(4096))
        with self.assertRaises(ValueError):
            DiskLog(self.path("log"))


if __name__ == "__main__":
    unittest.main()
