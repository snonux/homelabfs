#!/usr/bin/env python3
"""nfs6-client.py (task 955, NFS6): what a second NFS client sees, and when.

nfs6-profile.sh runs it inside the guard's private mount namespace. It adds
three workloads to those of nfs7-client.py (put, verify, mmap, locks, sqlite,
rename), which it reuses unchanged with their mount check, PROGRESS lines,
mutation budget and exit statuses:

  views       --dir changes, --other watches; the delay for each kind of look
  late-dirty  --dir's unflushed old data against --other's newer write
  locks-two   do locks taken through --dir hold against --other?

    nfs6-client.py WORKLOAD --source SERVER --dir MNT_A --other MNT_B [...]
    nfs6-client.py report DIR     Markdown table of a run's DIR/pN/*.out
"""
from pathlib import Path
import errno
import fcntl
import importlib.util
import json
import mmap
import os
import re
import statistics
import sys
import time

_spec = importlib.util.spec_from_file_location('nfs7_client', Path(__file__).resolve().parent / 'nfs7-client.py')
n7 = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(n7)

PAGE = 4096
# Allowed over the profile's attribute-cache limit: polling and the calls.
MARGIN = 5.0
STEP = 0.05
KINDS = ('reopen', 'stat', 'held', 'negative', 'unlink', 'readdir', 'mmap')


class View:
    """The second client's long-lived looks: an open file and a mapping."""

    def __init__(self, writer, reader):
        self.writer, self.reader, self.changed = writer, reader, {}
        self.fd = os.open(self.path('held'), os.O_RDONLY)
        fd = os.open(self.path('mmap'), os.O_RDONLY)
        self.map = mmap.mmap(fd, PAGE, mmap.MAP_SHARED, mmap.PROT_READ)
        os.close(fd)

    def path(self, kind, rep=None, base=None):
        base = os.path.join(base or self.reader, 'views', kind)
        return os.path.join(base, 'f' if rep is None else 'x%d' % rep)

    def close(self):
        os.close(self.fd)
        self.map.close()


def fill(rep):
    return bytes([ord('a') + rep]) * PAGE


def observe(view, kind, rep):
    """One look through the second client: is change number rep visible?"""
    if kind == 'reopen':
        return n7.slurp(view.path(kind)) == fill(rep)
    if kind == 'stat':
        return os.stat(view.path(kind)).st_size == PAGE + rep
    if kind == 'held':
        return os.pread(view.fd, PAGE, 0) == fill(rep)
    if kind == 'negative':
        return os.path.exists(view.path(kind, rep))
    if kind == 'unlink':
        return not os.path.exists(view.path(kind, rep))
    if kind == 'readdir':
        return 'x%d' % rep in os.listdir(os.path.dirname(view.path(kind)))
    return view.map[:] == fill(rep)


def overwrite(path, data, offset=0):
    """Write in place, fsync, close: what a careful writer does."""
    fd = os.open(path, os.O_WRONLY)
    try:
        os.pwrite(fd, data, offset)
        os.fsync(fd)
    finally:
        os.close(fd)


def change(view, kind, rep):
    """Change number rep of one kind, through the first client."""
    if kind in ('reopen', 'held', 'mmap'):
        overwrite(view.path(kind, base=view.writer), fill(rep))
    elif kind == 'stat':
        overwrite(view.path(kind, base=view.writer), b'+', PAGE + rep - 1)
    elif kind == 'unlink':
        os.unlink(view.path(kind, rep, view.writer))
    else:
        os.close(os.open(view.path(kind, rep, view.writer), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600))


def views_once(run, view, rep, warm, limit, kinds):
    """Prime the second client's caches, keep them unchanged for warm
    seconds, change everything, and time each kind of look."""
    if 'unlink' in kinds:
        path = view.path('unlink', rep, view.writer)
        run.op('create', lambda: os.close(os.open(path, os.O_WRONLY | os.O_CREAT, 0o600)), mutation=True)
    view.changed = {}
    end = time.monotonic() + warm
    while True:
        for kind in kinds:
            if observe(view, kind, rep):
                raise OSError(errno.EPROTO, '%s: change %d seen before it was made' % (kind, rep))
        if time.monotonic() >= end:
            break
        time.sleep(1)
    delay, first = dict.fromkeys(kinds), {}
    for kind in kinds:
        run.op('change-' + kind, change, view, kind, rep, mutation=True)
        view.changed[kind] = time.monotonic()
        first[kind] = observe(view, kind, rep)
        if first[kind]:
            delay[kind] = round(time.monotonic() - view.changed[kind], 3)
    while None in delay.values():
        time.sleep(STEP)
        now = time.monotonic()
        waiting = [k for k in kinds if delay[k] is None and now - view.changed[k] <= limit]
        if not waiting:
            break
        for kind in waiting:
            if observe(view, kind, rep):
                delay[kind] = round(time.monotonic() - view.changed[kind], 3)
    return delay, first


def w_views(run, a):
    """The first round keeps the second client's caches unchanged for --warm
    seconds, so the kernel has stretched its attribute timeout to the
    profile's maximum; later rounds see the minimum. A reopen must see the
    change at the first look; every other kind within --bound plus MARGIN.
    An mmap reader has no bound, so it is recorded, once."""
    run.plan(16 + 8 * a.count)
    for kind in KINDS:
        d = os.path.join(a.dir, 'views', kind)
        run.op('mkdir', os.makedirs, d, 0o700, mutation=True)
        if kind in ('reopen', 'stat', 'held', 'mmap'):
            n7.write_file(run, os.path.join(d, 'f'), fill(0))
    limit = a.bound + MARGIN
    delays, over, fresh = {k: [] for k in KINDS}, set(), True
    view = View(a.dir, a.other)
    try:
        for rep in range(1, a.count + 1):
            kinds = KINDS if rep == 1 else KINDS[:-1]
            delay, first = views_once(run, view, rep, a.warm if rep == 1 else 0, limit, kinds)
            fresh = fresh and first['reopen']
            for kind in kinds:
                delays[kind].append(delay[kind])
                if kind != 'mmap' and (delay[kind] is None or delay[kind] > limit):
                    over.add(kind)
    finally:
        view.close()
    return run.finish(fresh and not over, delay_s=delays, reopen_first_look=fresh, over_bound=sorted(over),
                      warm_s=a.warm, bound_s=a.bound)


def w_late_dirty(run, a):
    """The first client holds unflushed data A; the second writes B and
    fsyncs; then the first one flushes. Recorded, not judged: the plan's
    cache domain rule says that late dirty pages may replace newer data."""
    run.plan(6)
    mine, theirs = os.path.join(a.dir, 'late'), os.path.join(a.other, 'late')
    n7.write_file(run, mine, b'0' * PAGE)
    fd = os.open(mine, os.O_WRONLY)
    try:
        run.op('write-unflushed', os.pwrite, fd, b'A' * PAGE, 0, mutation=True)
        before, _ = run.op('read-direct', n7.read_direct, theirs)
        run.op('other-write-fsync', overwrite, theirs, b'B' * PAGE, mutation=True)
        run.op('late-fsync', os.fsync, fd, mutation=True)
    finally:
        os.close(fd)
    final, _ = run.op('read-direct', n7.read_direct, theirs)
    last = final[:1].decode('ascii', 'replace')
    ok = len(final) == PAGE and final == final[:1] * PAGE and last in 'AB'
    return run.finish(ok, final=last, old_overwrote_new=last == 'A', unflushed_visible=before[:1] == b'A')


def w_locks_two(run, a):
    """A child locks through --dir; does a lock through --other conflict?
    Recorded, not judged: nolock promises nothing between clients."""
    run.plan(3)
    n7.write_file(run, os.path.join(a.dir, 'locks2'), b'x' * PAGE)
    seen = {}
    for name, lock in (('flock', fcntl.flock), ('fcntl', fcntl.lockf)):
        ready, tell = os.pipe()
        gate, release = os.pipe()
        pid = os.fork()
        if pid == 0:
            try:
                os.close(release)
                lock(os.open(os.path.join(a.dir, 'locks2'), os.O_RDWR), fcntl.LOCK_EX | fcntl.LOCK_NB)
                os.write(tell, b'1')
                os.read(gate, 1)
            finally:
                os._exit(0)
        os.close(tell)
        os.close(gate)
        held = os.read(ready, 1) == b'1'
        fd = os.open(os.path.join(a.other, 'locks2'), os.O_RDWR)
        try:
            lock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            seen[name] = False
        except OSError as e:
            if e.errno not in (errno.EAGAIN, errno.EACCES):
                raise
            seen[name] = True
        finally:
            os.close(fd)
            os.close(release)
            os.close(ready)
            os.waitpid(pid, 0)
        if not held:
            return run.finish(False, error='the first client could not take the ' + name)
    return run.finish(True, conflicts=seen)


n7.WORKLOADS.update({'views': w_views, 'late-dirty': w_late_dirty, 'locks-two': w_locks_two})
_parser7 = n7.parser


def parser():
    p = _parser7()
    p.add_argument('--source', required=True, help='the server address the mounts must come from')
    p.add_argument('--warm', type=float, default=95.0, help='views: unchanged seconds before the first change')
    p.add_argument('--bound', type=float, default=60.0, help="views: the profile's attribute cache maximum")
    return p


n7.parser = parser


def main(argv=None, out=sys.stdout):
    n7.SOURCE = parser().parse_args(argv).source + ':'
    return n7.main(argv, out)


def _pair(values):
    return '%.1f / %.1f' % (statistics.median(values), max(values))


def _worst(kind):
    def cell(r):
        d = r['delay_s'].get(kind)
        if not d:
            return 'not measured'
        return 'not seen' if None in d else '%.2f' % max(d)
    return cell


ROWS = [
    ('write + fsync of 4 KiB, ms', 'fsync', lambda r: _pair([w + f for w, f in zip(r['ms']['write'], r['ms']['fsync'])])),
    ('fsynced data after kill -9', 'fsync-verify', lambda r: 'intact'),
    ('msync of 4 MiB, ms', 'mmap', lambda r: _pair(r['msync_ms'])),
    ('locks conflict in one mount', 'locks', lambda r: json.dumps(r['conflicts'])),
    ('locks conflict between clients', 'locks-two', lambda r: json.dumps(r['conflicts'])),
    ('SQLite transaction, ms', 'sqlite', lambda r: _pair(r['ms']['tx'])),
    ('SQLite after restart', 'sqlite-check', lambda r: '%s, %d rows' % (r['integrity'], r['rows'])),
    ('rename seen by the other, max s', 'rename', lambda r: '%.2f' % max(r['delay_s'].values())),
] + [('stale: %s, max s' % k, 'views', _worst(k)) for k in KINDS] + [
    ('late dirty page replaced newer data', 'late-dirty', lambda r: str(r['old_overwrote_new'])),
]


def report(directory, out=sys.stdout):
    """Markdown table, median / max; a step without a result is "not
    measured" and a failed one FAIL, never a number."""
    out.write('| Measurement (median / max) | P1 | P2 | P3 |\n|---|---|---|---|\n')
    for title, step, cell in ROWS:
        cells = []
        for profile in ('p1', 'p2', 'p3'):
            path = Path(directory, profile, step + '.out')
            text = path.read_text() if path.exists() else ''
            lines = [l[7:] for l in text.splitlines() if l.startswith('RESULT ')]
            r = json.loads(lines[-1]) if lines else None
            if r is None:
                cells.append('not measured')
            elif not r['ok']:
                cells.append('FAIL')
            else:
                r['ms'] = {}
                for op, ms in re.findall(r'^PROGRESS \S+ \d+ (\S+) ok ([\d.]+)$', text, re.M):
                    r['ms'].setdefault(op, []).append(float(ms))
                cells.append(cell(r))
        out.write('| %s | %s |\n' % (title, ' | '.join(cells)))


if __name__ == '__main__':
    if sys.argv[1:2] == ['report'] and len(sys.argv) == 3:
        report(sys.argv[2])
        sys.exit(0)
    sys.exit(main())
