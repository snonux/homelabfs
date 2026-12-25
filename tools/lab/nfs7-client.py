#!/usr/bin/env python3
"""nfs7-client.py (task a55 phase 2): the W6-W8 workloads on Rocky.

docs/lab/NFS7-window-plan.md sections 4, 5 and 6 (W6-W8). nfs7-client.sh
runs it inside the run's private mount namespace, as root, against the
hard mounts mnt-a and mnt-b of 172.31.254.1:/.

Progress for the hard-mount watchdog (section 5): one line

    PROGRESS <workload> <seq> <op> <result> <elapsed_ms>

per COMPLETED operation, printed only after the call returned, with its
result. A call that the server answers with JUKEBOX does not return on a
hard mount, so it prints nothing: JUKEBOX replies are never progress. The
last line is `RESULT {json}`; exit 0 pass, 1 fail, 2 refused (not on the
run's NFS mount, or the mutation budget would be exceeded).

Every workload refuses a directory that is not on an NFS mount from
172.31.254.1 (the mount check reads /proc/self/mountinfo) and counts its
mutations (create, write, fsync of written data, rename, unlink, mkdir,
truncate): a lifetime stays under 400 (section 6, W8).
"""
import argparse
import errno
import fcntl
import hashlib
import json
import mmap
import os
import sys
import time

SOURCE = '172.31.254.1:'
BUDGET = 400
IO = 64 * 1024
# Tests set this to None to run the workloads on a local directory.
REQUIRE_MOUNT = True


class Refused(Exception):
    pass


class Run:
    """Counts completed operations and mutations; prints PROGRESS lines."""

    def __init__(self, name, budget, out=sys.stdout):
        self.name, self.budget, self.out = name, budget, out
        self.seq = self.mutations = 0
        self.result = {'workload': name}

    def plan(self, mutations):
        if mutations > self.budget:
            raise Refused('%s plans %d mutations, budget %d' % (self.name, mutations, self.budget))

    def op(self, what, fn, *args, mutation=False):
        start = time.monotonic()
        try:
            value = fn(*args)
        except OSError as e:
            ms = (time.monotonic() - start) * 1000
            self.out.write('ERROR %s %d %s %s %.1f\n' % (self.name, self.seq + 1, what, errno.errorcode.get(e.errno, e.errno), ms))
            self.out.flush()
            raise
        ms = (time.monotonic() - start) * 1000
        self.seq += 1
        if mutation:
            self.mutations += 1
            if self.mutations > self.budget:
                raise Refused('mutation budget %d exceeded' % self.budget)
        self.out.write('PROGRESS %s %d %s ok %.1f\n' % (self.name, self.seq, what, ms))
        self.out.flush()
        return value, ms

    def finish(self, ok, **fields):
        self.result.update(fields, ok=ok, operations=self.seq, mutations=self.mutations)
        self.out.write('RESULT %s\n' % json.dumps(self.result, sort_keys=True))
        self.out.flush()
        return 0 if ok else 1


def mount_of(path, mountinfo='/proc/self/mountinfo'):
    """(fstype, source) of the mount holding path: the longest mount point,
    and of two mounts on one point the later one, which lies on top."""
    real = os.path.realpath(path)
    best = (-1, None, None)
    with open(mountinfo) as f:
        for line in f:
            fields = line.split()
            sep = fields.index('-')
            point = fields[4].replace('\\040', ' ')
            if (real == point or real.startswith(point.rstrip('/') + '/')) and len(point) >= best[0]:
                best = (len(point), fields[sep + 1], fields[sep + 2])
    return best[1], best[2]


def require_nfs(path):
    if REQUIRE_MOUNT is None:
        return
    fstype, source = mount_of(path)
    if fstype not in ('nfs', 'nfs4') or not (source or '').startswith(SOURCE):
        raise Refused('%s is not on an NFS mount from %s (%s %s)' % (path, SOURCE, fstype, source))


def read_direct(path):
    """Read a whole file with O_DIRECT (page-aligned buffer)."""
    fd = os.open(path, os.O_RDONLY | os.O_DIRECT)
    try:
        size = os.fstat(fd).st_size
        buf = mmap.mmap(-1, max(IO, (size + 4095) // 4096 * 4096))
        data = bytearray()
        while True:
            n = os.readv(fd, [memoryview(buf)[:IO]])
            if n <= 0:
                break
            data += buf[:n]
        return bytes(data[:size])
    finally:
        os.close(fd)


def slurp(path):
    """open, read, close: each call is a fresh open (close-to-open)."""
    with open(path, 'rb') as f:
        return f.read()


def sha(data):
    return hashlib.sha256(data).hexdigest()


def write_file(run, path, data, sync=True, flags=0):
    """Create path, write data in IO chunks (each a mutation), fsync."""
    fd, _ = run.op('create', os.open, path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | flags, 0o600, mutation=True)
    try:
        for i in range(0, len(data), IO):
            run.op('write', os.write, fd, data[i:i + IO], mutation=True)
        if sync:
            run.op('fsync', os.fsync, fd)
    finally:
        os.close(fd)


def w_drill(run, a):
    """W6.2: 64 KiB x 16 with fsync (the dd of the fail drill)."""
    run.plan(17)
    data = os.urandom(IO * 16)
    write_file(run, os.path.join(a.dir, 'drill'), data)
    return run.finish(True, sha256=sha(data))


def w_writer(run, a):
    """W6.2/W6.3: a synchronous writer, one 64 KiB O_SYNC write a second,
    until an error answers it (EIO is the expected end) or max seconds."""
    path = os.path.join(a.dir, 'writer')
    fd, _ = run.op('create', os.open, path, os.O_WRONLY | os.O_CREAT | os.O_SYNC, 0o600, mutation=True)
    start = time.monotonic()
    try:
        while time.monotonic() - start < a.max_seconds:
            run.op('write', os.pwrite, fd, os.urandom(IO), 0, mutation=True)
            time.sleep(a.interval)
    except OSError as e:
        name = errno.errorcode.get(e.errno, str(e.errno))
        return run.finish(e.errno == errno.EIO, error=name, seconds=round(time.monotonic() - start, 1))
    finally:
        os.close(fd)
    return run.finish(False, error=None, seconds=a.max_seconds)


def w_basic(run, a):
    """W6.5: 256 KiB with fsync, O_DIRECT read back, statfs total 64 MiB."""
    run.plan(6)
    data = os.urandom(256 * 1024)
    path = os.path.join(a.dir, 'basic.bin')
    write_file(run, path, data)
    back, _ = run.op('read-direct', read_direct, path)
    st, _ = run.op('statfs', os.statvfs, a.dir)
    total = st.f_blocks * st.f_frsize
    ok = back == data and (a.total is None or total == a.total)
    return run.finish(ok, sha256=sha(data), read_sha256=sha(back), statfs_total=total)


def w_put(run, a):
    """W7 and W8-a: write and fsync a file of --size bytes (or --count
    writes of 4 KiB, each fsynced, with latency); print its SHA-256."""
    path = os.path.join(a.dir, a.file)
    if a.count:
        run.plan(a.count + 1)
        data, lat = b'', []
        fd, _ = run.op('create', os.open, path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600, mutation=True)
        try:
            for _ in range(a.count):
                chunk = os.urandom(4096)
                run.op('write', os.write, fd, chunk, mutation=True)
                lat.append(round(run.op('fsync', os.fsync, fd)[1], 1))
                data += chunk
        finally:
            os.close(fd)
        return run.finish(True, sha256=sha(data), fsync_ms=lat)
    run.plan(a.size // IO + 2)
    data = os.urandom(a.size)
    write_file(run, path, data)
    return run.finish(True, sha256=sha(data))


def w_verify(run, a):
    """Read --file back (O_DIRECT with --direct) and compare --sha256."""
    path = os.path.join(a.dir, a.file)
    start = time.monotonic()
    data, _ = run.op('read', read_direct if a.direct else slurp, path)
    ok = sha(data) == a.sha256
    return run.finish(ok, sha256=sha(data), wait_s=round(time.monotonic() - start, 3))


def w_mmap(run, a):
    """W8-b: 4 MiB MAP_SHARED, 1 byte per 4 KiB page, msync, 8 rounds;
    each round checked with O_DIRECT via --other. One msync of the 4 MiB
    of dirty pages is counted as size / --wsize WRITE calls plus a COMMIT
    (the client's estimate; the server's own count is in nfs-status)."""
    size, path = 4 << 20, os.path.join(a.dir, 'mmap.bin')
    per_round = -(-size // a.wsize) + 1
    run.plan(1 + size // IO + 8 * per_round)
    write_file(run, path, b'\0' * size, sync=True)
    times, ok = [], True
    with open(path, 'r+b') as f:
        m = mmap.mmap(f.fileno(), size, mmap.MAP_SHARED)
        try:
            for r in range(8):
                for page in range(0, size, 4096):
                    m[page] = (r + 1) & 0xff
                _, ms = run.op('msync', m.flush, mutation=True)
                run.mutations += per_round - 1
                times.append(round(ms, 1))
                back, _ = run.op('read-direct', read_direct, os.path.join(a.other, 'mmap.bin'))
                ok = ok and all(back[p] == (r + 1) & 0xff for p in range(0, size, 4096)) and ms <= 60000
        finally:
            m.close()
    return run.finish(ok, msync_ms=times)


def w_locks(run, a):
    """W8-c: flock and fcntl conflicts between two processes in one mount."""
    run.plan(1)
    path = os.path.join(a.dir, 'locks')
    write_file(run, path, b'x' * 4096, sync=False)
    seen = {}
    for kind, lock, unlock in (('flock', lambda fd: fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB), lambda fd: fcntl.flock(fd, fcntl.LOCK_UN)),
                               ('fcntl', lambda fd: fcntl.lockf(fd, fcntl.LOCK_EX | fcntl.LOCK_NB, 100, 0), lambda fd: fcntl.lockf(fd, fcntl.LOCK_UN, 100, 0))):
        r, w = os.pipe()
        pid = os.fork()
        if pid == 0:
            fd = os.open(path, os.O_RDWR)
            lock(fd)
            os.write(w, b'1')
            time.sleep(1.0)
            unlock(fd)
            os._exit(0)
        os.read(r, 1)
        fd = os.open(path, os.O_RDWR)
        try:
            lock(fd)
            seen[kind] = False
        except OSError as e:
            seen[kind] = e.errno in (errno.EWOULDBLOCK, errno.EAGAIN, errno.EACCES)
        os.waitpid(pid, 0)
        run.op(kind + '-take', lock, fd)
        os.close(fd)
    return run.finish(all(seen.values()), conflicts=seen)


def sqlite_tx(db, tx):
    """One transaction of 10 rows (BEGIN, INSERT x 10, COMMIT)."""
    db.execute('BEGIN')
    db.executemany('INSERT INTO t VALUES (?, ?)', [(tx * 10 + i, os.urandom(64)) for i in range(10)])
    db.execute('COMMIT')


def w_sqlite(run, a):
    """W8-d: WAL, synchronous=FULL, 50 transactions of 10 rows, checkpoint;
    with --check: integrity_check and the row count after the restart. A
    commit is counted as three mutations (WAL frames, their sync, the
    index), an estimate of the client's calls."""
    import sqlite3
    path = os.path.join(a.dir, 'wal.db')
    if a.check:
        db = sqlite3.connect(path)
        try:
            (check,), _ = run.op('integrity', lambda: db.execute('PRAGMA integrity_check').fetchone())
            (rows,), _ = run.op('count', lambda: db.execute('SELECT count(*) FROM t').fetchone())
        finally:
            db.close()
        return run.finish(check == 'ok' and rows == 500, integrity=check, rows=rows)
    run.plan(50 * 3 + 10)
    db = sqlite3.connect(path, isolation_level=None)
    try:
        run.op('wal', lambda: db.execute('PRAGMA journal_mode=WAL').fetchone(), mutation=True)
        db.execute('PRAGMA synchronous=FULL')
        run.op('create', db.execute, 'CREATE TABLE t (i INTEGER, v BLOB)', mutation=True)
        for tx in range(50):
            run.op('tx', sqlite_tx, db, tx, mutation=True)
            run.mutations += 2
        run.op('checkpoint', lambda: db.execute('PRAGMA wal_checkpoint(TRUNCATE)').fetchone(), mutation=True)
    finally:
        db.close()
    return run.finish(True, transactions=50, rows=500)


def poll_until(cond, limit, step=0.05):
    """The seconds until COND held: exactly 0.0 if the first look saw it,
    however long that look took (--must-see), at least 0.001 if a later one
    did; None after LIMIT."""
    start, first = time.monotonic(), True
    while time.monotonic() - start < limit:
        if cond():
            return 0.0 if first else max(round(time.monotonic() - start, 3), 0.001)
        first = False
        time.sleep(step)
    return None


def w_rename(run, a):
    """W8-e: rename in a directory, across directories, over an existing
    file in --dir; --other (mnt-b) times until the new name resolves and
    the old one gives ENOENT."""
    run.plan(12)
    d1, d2 = os.path.join(a.dir, 'r1'), os.path.join(a.dir, 'r2')
    for d in (d1, d2):
        run.op('mkdir', os.makedirs, d, 0o700, True, mutation=True)
    cases, ok = {}, True
    write_file(run, os.path.join(d1, 'over'), b'old', sync=True)
    for case, src, dst in (('same-dir', 'r1/a', 'r1/b'), ('cross-dir', 'r1/b', 'r2/c'), ('over-existing', 'r2/c', 'r1/over')):
        if case == 'same-dir':
            write_file(run, os.path.join(a.dir, src), b'payload', sync=True)
        run.op('rename-' + case, os.rename, os.path.join(a.dir, src), os.path.join(a.dir, dst), mutation=True)
        other_new, other_old = os.path.join(a.other, dst), os.path.join(a.other, src)
        delay = poll_until(lambda: os.path.exists(other_new) and not os.path.exists(other_old), 120)
        content = slurp(other_new) if delay is not None else None
        cases[case] = delay
        ok = ok and delay is not None and content == b'payload'
    return run.finish(ok, delay_s=cases)


def w_staleness(run, a):
    """W8-f: --other (mnt-b) caches the file; --dir (mnt-a) writes, fsyncs
    and closes; mnt-b polls (open/read/close, stat) every 50 ms up to 120 s;
    repeated --count times; a fresh open after the close must see new data
    with --must-see (P3)."""
    run.plan(2 * a.count + 2)
    name = 'stale.txt'
    write_file(run, os.path.join(a.dir, name), b'v0', sync=True)
    other = os.path.join(a.other, name)
    slurp(other)
    delays, ok = [], True
    for rep in range(1, a.count + 1):
        want = ('v%d' % rep).encode() * 64
        write_file(run, os.path.join(a.dir, name), want, sync=True)
        data_d = poll_until(lambda: slurp(other) == want, 120)
        size_d = poll_until(lambda: os.stat(other).st_size == len(want), 120)
        delays.append({'data_s': data_d, 'size_s': size_d})
        ok = ok and data_d is not None and size_d is not None
        if a.must_see and data_d != 0.0:
            ok = False  # P3: the first fresh open after the close saw old data
    return run.finish(ok, delays=delays)


WORKLOADS = {'drill': w_drill, 'writer': w_writer, 'basic': w_basic, 'put': w_put, 'verify': w_verify, 'mmap': w_mmap,
             'locks': w_locks, 'sqlite': w_sqlite, 'rename': w_rename, 'staleness': w_staleness}


def parser():
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument('workload', choices=sorted(WORKLOADS))
    p.add_argument('--dir', required=True)
    p.add_argument('--other', help='the same export through mnt-b')
    p.add_argument('--file', default='data.bin')
    p.add_argument('--size', type=int, default=1 << 20)
    p.add_argument('--count', type=int, default=0)
    p.add_argument('--sha256')
    p.add_argument('--direct', action='store_true')
    p.add_argument('--check', action='store_true')
    p.add_argument('--must-see', action='store_true')
    p.add_argument('--total', type=int)
    p.add_argument('--interval', type=float, default=1.0)
    p.add_argument('--max-seconds', type=float, default=300.0)
    p.add_argument('--budget', type=int, default=BUDGET)
    p.add_argument('--wsize', type=int, default=1 << 20, help='the server\'s I/O size (mmap estimate)')
    return p


def main(argv=None, out=sys.stdout):
    a = parser().parse_args(argv)
    run = Run(a.workload, min(a.budget, BUDGET), out)
    try:
        for d in (a.dir, a.other):
            if d:
                require_nfs(d)
        return WORKLOADS[a.workload](run, a)
    except Refused as e:
        out.write('REFUSED %s\n' % e)
        run.finish(False, refused=str(e))
        return 2
    except OSError as e:
        return run.finish(False, error=errno.errorcode.get(e.errno, str(e.errno)))


if __name__ == '__main__':
    sys.exit(main())
