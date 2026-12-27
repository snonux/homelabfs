#!/usr/bin/env python3
"""disk_log.py: what a power cut can leave of a disk, from one recorded run.

QEMU's block driver `blklogwrites` writes down every write and every flush of a disk, in the
format of Linux's dm-log-writes. From that log this module builds the disk as it can be
behind a power cut before any entry of the log, in two ways:

  kept     every write that was completed before the cut is there: the disk had no cache;
  dropped  what the last flush before the cut covers is there, and of each later write nothing,
           all of it, or its first sectors: a disk that loses its cache, as its contract allows.

A `mark` is a block that the program under test wrote to a raw partition of the same disk
(internal/daemoncli/cl5_cut_disk_test.go). Its place in the log says what the program had
reported as done before a cut.

Softer than a real disk: QEMU writes an entry down when it is completed and not when it is
begun. So a write in flight at the cut is missing from the log, and one that completed while
a flush was running counts as covered by it, though a disk does not owe that.
"""
import ctypes
import json
import os
import random
import struct

MAGIC, VERSION = 0x6A736677736872, 1
FLUSH, FUA, DISCARD = 1, 2, 4
MARK = b"HFSCUT1 "
SECTOR = 512
_PUNCH, _KEEP_SIZE = 2, 1  # fallocate(2)
_libc = ctypes.CDLL(None, use_errno=True)


class Entry:
    """One entry of the log. data is where its bytes are in the log's file."""

    __slots__ = ("offset", "size", "flags", "data")

    def __init__(self, offset, size, flags, data):
        self.offset, self.size, self.flags, self.data = offset, size, flags, data


class DiskLog:
    def __init__(self, name):
        self.f = open(name, "rb")  # kept open for the whole run
        try:
            self.entries = list(self._read())
        except ValueError:
            self.f.close()
            raise
        self.marks = [(i, m) for i, e in enumerate(self.entries) if (m := self._mark(e)) is not None]
        self.flushes = [i for i, e in enumerate(self.entries) if e.flags & FLUSH]

    def _read(self):
        magic, version, _, sector = struct.unpack("<QQQI", self.f.read(28))
        if (magic, version, sector) != (MAGIC, VERSION, SECTOR):
            raise ValueError(f"no log of writes with sectors of {SECTOR}: {magic:#x} {version} {sector}")
        at, end = SECTOR, os.fstat(self.f.fileno()).st_size
        # The number of entries in the head is written only now and then; the entries say where they end.
        while at + 32 <= end:
            self.f.seek(at)
            where, count, flags, _ = struct.unpack("<QQQQ", self.f.read(32))
            if not count and not flags:
                return
            at += SECTOR
            size = 0 if flags & DISCARD else count * SECTOR
            if at + size > end:
                return  # the recorder was stopped within this entry
            yield Entry(where * SECTOR, count * SECTOR, flags, at)
            at += size

    def _bytes(self, e, size=None):
        self.f.seek(e.data)
        return self.f.read(e.size if size is None else size)

    def _mark(self, e):
        if e.flags & DISCARD or not e.size:
            return None
        head = self._bytes(e, min(e.size, 4096))
        return json.loads(head[len(MARK):head.index(b"\n")]) if head.startswith(MARK) else None

    def marks_before(self, cut):
        """The marks of a run that was cut before entry `cut`."""
        return [m for i, m in self.marks if i < cut]

    def last_flush(self, cut):
        """The entry from which on nothing is safe at a cut before `cut`.

        A flush entry can carry bytes; they go to the disk behind the flush, so they are not
        safe themselves unless the entry asks for that (FUA).
        """
        done = [i for i in self.flushes if i < cut]
        if not done:
            return 0
        i = done[-1]
        return i + 1 if self.entries[i].flags & FUA or not self.entries[i].size else i

    def apply(self, disk, e, size=None):
        size = e.size if size is None else size
        if e.flags & DISCARD:
            punch(disk, e.offset, size)
        elif size:
            os.pwrite(disk, self._bytes(e, size), e.offset)


def punch(fd, offset, size):
    if _libc.fallocate(fd, _PUNCH | _KEEP_SIZE, ctypes.c_long(offset), ctypes.c_long(size)):
        raise OSError(ctypes.get_errno(), "fallocate")


def copy_onto(source, target, size):
    """Make target equal to source in place: a VM has target open. Both are sparse."""
    punch(target, 0, size)
    at = 0
    while at < size:
        try:
            begin = os.lseek(source, at, os.SEEK_DATA)
        except OSError:
            return
        at = os.lseek(source, begin, os.SEEK_HOLE)
        while begin < at:
            begin += os.sendfile(target, source, begin, at - begin) if _seek(target, begin) else 0


def _seek(fd, offset):
    os.lseek(fd, offset, os.SEEK_SET)
    return True


class Disks:
    """Builds the disks of many cuts. Cuts that come in rising order are cheap."""

    def __init__(self, log, base, size):
        self.log, self.size = log, size
        self.base = os.open(base, os.O_RDWR | os.O_CREAT, 0o600)
        self._reset()

    def _reset(self):
        os.ftruncate(self.base, 0)
        os.ftruncate(self.base, self.size)
        self.have = 0

    def build(self, cut, mode, target, seed=0):
        """Write the disk behind a cut before entry `cut` onto target; returns how many writes it lost."""
        safe = cut if mode == "kept" else self.log.last_flush(cut)
        if safe < self.have:
            self._reset()
        for e in self.log.entries[self.have:safe]:
            self.log.apply(self.base, e)
        self.have = safe
        copy_onto(self.base, target, self.size)
        chance, lost = random.Random(f"{seed}/{cut}"), 0
        for e in self.log.entries[safe:cut]:
            keep = chance.choice((0, e.size, chance.randrange(0, e.size // SECTOR + 1) * SECTOR))
            lost += keep < e.size
            self.log.apply(target, e, keep)
        return lost
