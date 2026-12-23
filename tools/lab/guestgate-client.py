#!/usr/bin/env python3
"""guestgate-client.py (task tb5): the workloads of the NFS guest gate that
nfs7-client.py does not have (docs/lab/Guest-gate.md: G2, G3, G4, G8, G9, G10).

It runs on Rocky as root, started by guestgate-rocky.sh, beside the unchanged
nfs7-client.py, whose Run class (PROGRESS, ERROR and RESULT lines, the
watchdog's only sign of progress), mount check and O_DIRECT reader it uses.
Exit status as there: 0 pass, 1 fail, 2 refused.

Extra lines:
  ACK KIND I SHA     record I was written and the call that makes it durable
                     (O_SYNC write, or fsync) returned success
  HAVE KIND I SHA    record I as read back with O_DIRECT
  AT I BEGIN END     Rocky's clock (seconds) around acknowledged operation I: a
                     record, or a transaction of sqlite-paced
"""
import argparse
import errno
import hashlib
import importlib.util
import os
import sqlite3
import sys
import tempfile
import time
from pathlib import Path

_spec = importlib.util.spec_from_file_location('nfs7_client', Path(__file__).resolve().parent / 'nfs7-client.py')
base = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(base)

RECORD = 4096
PROBE_OFFSET = 4 << 20  # above every record
MIB = 1 << 20
CHUNK = 64 * 1024
NAMES_FILES, NAMES_RENAMED, NAMES_LINKED, NAMES_UNLINKED, NAMES_DATA = 1500, 750, 100, 300, 50
FILL_MAX = {'objects': 4200, 'payload': 80, 'journal': 80}
KINDS = ('sync', 'fsync')


def errname(e):
    return errno.errorcode.get(e.errno, str(e.errno))


def at(run, i, begin):
    run.out.write('AT %d %.3f %.3f\n' % (i, begin, time.time()))
    run.out.flush()


# --- G3, G8, G10: acknowledged records -------------------------------------------------

def record(i):
    head = b'REC %08d ' % i
    return head + os.urandom(RECORD - len(head))


def acks_name(a, kind):
    return 'acks%s-%s.bin' % (a.tag, kind)


def outcome(fn):
    """'ok' or the name of the error; an opened file is closed again."""
    try:
        fd = fn()
    except OSError as e:
        return errname(e)
    if type(fd) is int:
        try:
            os.close(fd)
        except OSError:
            pass
    return 'ok'


def probes(a, fd):
    """What still works on a mount whose server has no authority: nothing may."""
    new = os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_SYNC

    def write_open():
        os.pwrite(fd, b'PROBE' * 100, PROBE_OFFSET)

    def write_new():
        f = os.open(os.path.join(a.dir, 'probe-write-%d' % time.monotonic_ns()), new, 0o600)
        try:
            os.write(f, b'PROBE')
        finally:
            os.close(f)
    calls = {'write-open-file': write_open, 'write-new': write_new,
             'create': lambda: os.open(os.path.join(a.dir, 'probe-new-%d' % time.monotonic_ns()), new, 0o600),
             'list': lambda: os.listdir(a.dir) and None,
             'open-below': lambda: os.open(os.path.join(a.dir, 'BELOW-MARKER'), os.O_RDONLY)}
    seen = {name: [] for name in calls}
    for n in range(3):
        for name, fn in calls.items():
            seen[name].append(outcome(fn))
        if n < 2:
            time.sleep(1)
    return seen


def w_acks(run, a):
    """Records in turn with O_SYNC and with write plus fsync, both files open
    all the time. With --until-error the error is the expected end, and the
    dead mount is probed."""
    fds, errors, acked, slowest, seen, error_at = {}, [], 0, 0.0, {}, None
    try:
        for kind, flags in (('sync', os.O_SYNC), ('fsync', 0)):
            path = os.path.join(a.dir, acks_name(a, kind))
            fds[kind] = run.op('create', os.open, path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | flags, 0o600, mutation=True)[0]
        for i in range(a.count):
            kind, data, begin = KINDS[i % 2], record(i), time.time()
            _, ms = run.op('write', os.pwrite, fds[kind], data, i // 2 * RECORD, mutation=True)
            if kind == 'fsync':
                ms += run.op('fsync', os.fsync, fds[kind])[1]
            slowest, acked = max(slowest, ms), acked + 1
            run.out.write('ACK %s %d %s\n' % (kind, i, base.sha(data)))
            at(run, i, begin)
            time.sleep(a.interval)
    except OSError as e:
        errors.append(errname(e))
        error_at = round(time.time(), 3)
        if a.until_error and fds:
            seen = probes(a, fds['sync'])
    for fd in fds.values():
        try:
            os.close(fd)
        except OSError as e:
            if not a.until_error:
                errors.append('close: ' + errname(e))
    ok = errors == ['EIO'] if a.until_error else not errors
    more = {'probes': seen, 'error_at': error_at} if a.until_error else {}
    return run.finish(ok, acked=acked, planned=a.count, errors=errors, slowest_ms=round(slowest, 1), **more)


def w_acks_check(run, a):
    records, left = 0, []
    for kind in KINDS:
        data, _ = run.op('read-direct', base.read_direct, os.path.join(a.dir, acks_name(a, kind)))
        if len(data) > PROBE_OFFSET:
            left.append(acks_name(a, kind) + ' beyond its records')
        for k in range(min(len(data), PROBE_OFFSET) // RECORD):
            r = data[k * RECORD:(k + 1) * RECORD]
            if r.strip(b'\0'):
                run.out.write('HAVE %s %d %s\n' % (kind, 2 * k + KINDS.index(kind), base.sha(r)))
                records += 1
    names, _ = run.op('list', os.listdir, a.dir)
    left += sorted(n for n in names if n.startswith('probe-'))
    return run.finish(True, records=records, probe_files=left)


# --- G4: names -------------------------------------------------------------------------------

def compare(run, path, step, expected):
    """One listing against the names that must be there: count and set."""
    listed, _ = run.op('list-' + step, os.listdir, path)
    got = set(listed)
    return {'step': step, 'expected': len(expected), 'listed': len(listed), 'unique': len(got),
            'missing': len(expected - got), 'extra': len(got - expected)}


def good(s):
    return s['missing'] == s['extra'] == 0 and s['listed'] == s['unique']


def names_plan():
    """The renames, links and unlinks, and the names after each step."""
    files = ['f%05d' % i for i in range(NAMES_FILES)]
    renames = [(f, 'r' + f[1:]) for f in files[:NAMES_RENAMED]]
    links = [(new, 'l' + new[1:]) for _, new in renames[:NAMES_LINKED]]
    unlinks = files[-NAMES_UNLINKED:]
    sets = {'create': set(files)}
    sets['rename'] = sets['create'] - {f for f, _ in renames} | {r for _, r in renames}
    sets['link'] = sets['rename'] | {l for _, l in links}
    sets['unlink'] = sets['link'] - set(unlinks)
    return files, renames, links, unlinks, sets


def w_names(run, a):
    d = os.path.join(a.dir, 'names')
    files, renames, links, unlinks, sets = names_plan()
    run.op('mkdir', os.mkdir, d, 0o700, mutation=True)
    p = lambda n: os.path.join(d, n)

    def create(i, name):
        fd = os.open(p(name), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        try:
            if i < NAMES_DATA:
                os.write(fd, name.encode())
        finally:
            os.close(fd)
    for i, name in enumerate(files):
        run.op('create', create, i, name, mutation=True)
    seen = [compare(run, d, 'create', sets['create'])]
    for old, new in renames:
        run.op('rename', os.rename, p(old), p(new), mutation=True)
    seen.append(compare(run, d, 'rename', sets['rename']))
    for old, new in links:
        run.op('link', os.link, p(old), p(new), mutation=True)
    seen.append(compare(run, d, 'link', sets['link']))
    for name in unlinks:
        run.op('unlink', os.unlink, p(name), mutation=True)
    seen.append(compare(run, d, 'unlink', sets['unlink']))
    data_ok = all(run.op('read', base.slurp, p(new))[0] == old.encode() for old, new in renames[:NAMES_DATA])

    def same(old, new):
        x, y = os.stat(p(old)), os.stat(p(new))
        return x.st_ino == y.st_ino and x.st_nlink == y.st_nlink == 2
    links_ok = all([run.op('stat-link', same, o, n)[0] for o, n in links])
    links_ok = links_ok and all(run.op('read', base.slurp, p(n))[0] == b'f' + n[1:].encode() for _, n in links[:NAMES_DATA])
    return run.finish(all(map(good, seen)) and data_ok and links_ok, listings=seen, data_ok=data_ok, links_ok=links_ok)


def w_names_check(run, a):
    s = compare(run, os.path.join(a.dir, 'names'), 'fresh', names_plan()[4]['unlink'])
    return run.finish(good(s), listings=[s])


# --- G4: exhausted budgets ----------------------------------------------------------------------

def chunk(kind, n, c):
    return hashlib.sha256(b'%s %d %d' % (kind.encode(), n, c)).digest() * (CHUNK // 32)


def fill_name(a, kind, n):
    return os.path.join(a.dir, 'fill-journal.bin' if kind == 'journal' else 'fill-%05d' % n)


def gone_name(a, kind):
    """What is removed from the full volume before the restart: the second file.
    `journal` has only the file that is read back, so it gets an empty one more."""
    return os.path.join(a.dir, 'fill-gone') if kind == 'journal' else fill_name(a, kind, 1)


def removed(run, name):
    try:
        run.op('unlink', os.unlink, name, mutation=True)
        return True
    except OSError:
        return False


def fill_one(a, kind, n):
    """One empty file, one fsynced file of 1 MiB, or 1 MiB overwritten."""
    flags = os.O_WRONLY | os.O_CREAT | (0 if kind == 'journal' else os.O_EXCL)
    fd = os.open(fill_name(a, kind, n), flags, 0o600)
    try:
        if kind != 'objects':
            for c in range(MIB // CHUNK):
                os.pwrite(fd, chunk(kind, n, c), c * CHUNK)
            os.fsync(fd)
    finally:
        os.close(fd)


def w_fill(run, a):
    made, error, full = 0, None, {}
    try:
        if a.kind == 'journal':
            os.close(run.op('create', os.open, gone_name(a, a.kind), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, mutation=True)[0])
        while made < FILL_MAX[a.kind]:
            run.op(a.kind, fill_one, a, a.kind, made, mutation=True)
            made += 1
    except OSError as e:
        error = errname(e)
    if error in (None, 'ENOSPC'):
        full = {'remove_ok': removed(run, gone_name(a, a.kind))}
    return run.finish(error in (None, 'ENOSPC') and all(full.values()), kind=a.kind, made=made, error=error, **full)


def w_fill_check(run, a):
    """Everything that `fill` was told is durable (--made and the removed file),
    and one remove."""
    kind, found, data_ok = a.kind, 0, True
    names = set(run.op('list', os.listdir, a.dir)[0])
    gone_ok = os.path.basename(gone_name(a, kind)) not in names
    if kind == 'journal':
        data, _ = run.op('read-direct', base.read_direct, fill_name(a, kind, 0))
        # The round that got ENOSPC may have written some of its chunks.
        data_ok = len(data) == MIB and all(data[c * CHUNK:(c + 1) * CHUNK] in (chunk(kind, a.made - 1, c), chunk(kind, a.made, c)) for c in range(MIB // CHUNK))
        found = a.made if data_ok else 0
    else:
        kept = [n for n in range(a.made) if n != 1]
        there = [n for n in kept if 'fill-%05d' % n in names]
        found = len(there)
        if kind == 'payload':
            for n in there:
                data, _ = run.op('read-direct', base.read_direct, fill_name(a, kind, n))
                data_ok = data_ok and data == b''.join(chunk(kind, n, c) for c in range(MIB // CHUNK))
    remove_ok = removed(run, fill_name(a, kind, 0))
    all_there = found == (a.made if kind == 'journal' else len(kept))
    return run.finish(all_there and data_ok and gone_ok and remove_ok, kind=kind, found=found, data_ok=data_ok, gone_ok=gone_ok, remove_ok=remove_ok)


# --- G2: owners and permissions ---------------------------------------------------------------------

A, B, GA, GS, GO = 20001, 20002, 30001, 30002, 40000


def as_user(uid, gid, groups, fn):
    """fn's outcome ('ok' or an error name) in a child with these ids."""
    r, w = os.pipe()
    pid = os.fork()
    if pid == 0:
        try:
            os.setgroups(groups)
            os.setgid(gid)
            os.setuid(uid)
            os.umask(0o022)  # the modes below do not depend on the caller's
            text = outcome(fn)
        except BaseException as e:  # the parent must hear of everything
            text = 'child: %r' % (e,)
        os.write(w, text.encode())
        os._exit(0)
    os.close(w)
    with os.fdopen(r, 'rb') as f:
        text = f.read().decode()
    os.waitpid(pid, 0)
    return text


def create_as(at, name, uid, gid, directory=False):
    """Creates name as this user, in no other group, and gives the outcome."""
    if directory:
        return as_user(uid, gid, [], lambda: os.mkdir(name, 0o755, dir_fd=at))
    return as_user(uid, gid, [], lambda: os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644, dir_fd=at))


# (check, path, directory). A new object has its creator's uid and always its
# parent's gid, with or without setgid there (docs/spec/Filesystem-service.md);
# a new directory also inherits setgid.
CREATED = (('created-owner', 'd1777/mine', False), ('created-group', 'dgroup/mine', False),
           ('created-setgid', 'dsetgid/mine', False), ('created-setgid-dir', 'dsetgid/sub', True))


OWNERS = {
    'chown': {'uid': A, 'gid': GS, 'mode': '0640'},
    'created-owner': {'uid': A, 'gid': 0, 'mode': '0644'},
    'created-group': {'uid': A, 'gid': GS, 'mode': '0644'},
    'created-setgid': {'uid': A, 'gid': GS, 'mode': '0644'},
    'created-setgid-dir': {'uid': A, 'gid': GS, 'mode': '2755'},
}


def owner_of(at, name):
    st = os.stat(name, dir_fd=at)
    return {'uid': st.st_uid, 'gid': st.st_gid, 'mode': '%04o' % (st.st_mode & 0o7777)}


def w_ids(run, a):
    top = os.path.join(a.dir, 'ids')
    run.op('mkdir', os.mkdir, top, 0o755, mutation=True)
    # The children start from this directory: the run directory above is 0700.
    at = os.open(top, os.O_RDONLY | os.O_DIRECTORY)

    def put(name, mode, uid, gid):
        fd = os.open(name, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=at)
        os.write(fd, b'data')
        os.close(fd)
        own(name, mode, uid, gid)

    def own(name, mode, uid, gid):
        os.chown(name, uid, gid, dir_fd=at)
        os.chmod(name, mode, dir_fd=at)
    for spec in (('f600', 0o600, A, GA), ('f640', 0o640, A, GA), ('f640s', 0o640, A, GS), ('f644', 0o644, A, GA)):
        run.op('put', put, *spec, mutation=True)
    for spec in (('d700', 0o700, A, GA), ('d755', 0o755, A, GA), ('d1777', 0o1777, 0, 0),
                 ('dgroup', 0o755, A, GS), ('dsetgid', 0o2755, A, GS)):
        run.op('mkdir', lambda s=spec: (os.mkdir(s[0], 0o700, dir_fd=at), own(*s)), mutation=True)
    for name in ('d700/x', 'd1777/x'):
        run.op('put', put, name, 0o644, A, GA, mutation=True)
    opened = lambda name, flags: lambda: os.open(name, flags, 0o644, dir_fd=at)
    # What the server has; the evaluator compares it with the rule.
    owners = {'chown': run.op('stat', owner_of, at, 'f640s')[0]}
    checks = {}
    tries = [
        ('owner-read', A, GA, [], opened('f600', os.O_RDONLY), {'ok'}),
        ('other-read-denied', B, GO, [], opened('f600', os.O_RDONLY), {'EACCES'}),
        ('group-read', B, GA, [], opened('f640', os.O_RDONLY), {'ok'}),
        ('supplementary-read', B, GO, [GS], opened('f640s', os.O_RDONLY), {'ok'}),
        ('other-write-denied', B, GO, [], opened('f644', os.O_WRONLY), {'EACCES'}),
        ('group-write-denied', B, GA, [], opened('f640', os.O_WRONLY), {'EACCES'}),
        ('chown-denied', A, GA, [], lambda: os.chown('f644', B, GA, dir_fd=at), {'EPERM'}),
        ('chmod-denied', B, GO, [], lambda: os.chmod('f644', 0o666, dir_fd=at), {'EPERM'}),
        ('dir-search-denied', B, GO, [], opened('d700/x', os.O_RDONLY), {'EACCES'}),
        ('dir-create-denied', B, GO, [], opened('d755/new', os.O_WRONLY | os.O_CREAT), {'EACCES'}),
        ('sticky-unlink-denied', B, GO, [], lambda: os.unlink('d1777/x', dir_fd=at), {'EPERM', 'EACCES'}),
        ('truncate-denied', B, GO, [], opened('f644', os.O_WRONLY | os.O_TRUNC), {'EACCES'}),
    ]
    seen = {}
    for name, uid, gid, groups, fn, want in tries:
        seen[name], _ = run.op(name, as_user, uid, gid, groups, fn)
        checks[name] = seen[name] in want
    for name, path, directory in CREATED:
        seen[name], _ = run.op(name, create_as, at, path, A, GA, directory, mutation=True)
        owners[name] = run.op('stat', owner_of, at, path)[0] if seen[name] == 'ok' else {'error': seen[name]}
    os.close(at)
    return run.finish(all(checks.values()) and owners == OWNERS, checks=checks, answers=seen, owners=owners)


def w_sqlite_paced(run, a):
    """nfs7-client.py's sqlite workload with a pause after each transaction, so
    that the driver's restart falls into it."""
    plain = base.sqlite_tx

    def paced(db, tx):
        begin = time.time()
        plain(db, tx)
        at(run, tx, begin)
        time.sleep(a.interval)
    base.sqlite_tx = paced
    try:
        run.name = run.result['workload'] = 'sqlite'
        a.check = False
        return base.w_sqlite(run, a)
    finally:
        base.sqlite_tx = plain


def w_sqlite_check(run, a):
    """G9 after the restart: the database and its WAL as the server has them,
    read with O_DIRECT and checked in a local copy, then checked in place. In
    place alone proves little: on the old mount the page cache may answer
    (window r8, W7)."""
    def look(path):
        db = sqlite3.connect(path)
        try:
            return db.execute('PRAGMA integrity_check').fetchone()[0], db.execute('SELECT count(*) FROM t').fetchone()[0]
        except sqlite3.Error as e:  # a damaged database is an answer, not a missing one
            return str(e), -1
        finally:
            db.close()
    copies = {}
    for name in ('wal.db', 'wal.db-wal'):
        path = os.path.join(a.dir, name)
        if name == 'wal.db' or os.path.exists(path):
            copies[name] = run.op('read-direct', base.read_direct, path)[0]
    direct, more = (None, None), {}
    try:
        with tempfile.TemporaryDirectory(prefix='hfs-gate-', dir='/var/tmp') as local:
            for name, data in copies.items():
                Path(local, name).write_bytes(data)
            direct, _ = run.op('direct-check', look, os.path.join(local, 'wal.db'))
    except OSError as e:  # the guest's own disk, not the server
        more = {'local': errname(e)}
    place, _ = run.op('check', look, os.path.join(a.dir, 'wal.db'))
    return run.finish(direct == place == ('ok', 500), integrity=place[0], rows=place[1], direct_integrity=direct[0], direct_rows=direct[1], **more)


def w_root_id(run, a):
    """The inode number of the volume's root, which nodemount must be told."""
    st, _ = run.op('stat', os.stat, a.dir)
    return run.finish(True, inode=st.st_ino)


WORKLOADS = {'acks': w_acks, 'acks-check': w_acks_check, 'names': w_names, 'names-check': w_names_check, 'fill': w_fill,
             'fill-check': w_fill_check, 'ids': w_ids, 'root-id': w_root_id, 'sqlite-paced': w_sqlite_paced,
             'sqlite-check': w_sqlite_check}


def main(argv=None, out=sys.stdout):
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument('workload', choices=sorted(WORKLOADS))
    p.add_argument('--dir', required=True)
    p.add_argument('--count', type=int, default=20)
    p.add_argument('--interval', type=float, default=0.0)
    p.add_argument('--until-error', action='store_true')
    p.add_argument('--kind', choices=sorted(FILL_MAX), default='objects')
    p.add_argument('--made', type=int, default=0)
    p.add_argument('--tag', default='', help='keeps the files of attempts on one volume apart')
    a = p.parse_args(argv)
    run = base.Run(a.workload, 10**6, out)
    try:
        if not 0 < a.count <= 1000:
            raise base.Refused('--count is 1 to 1000')
        base.require_nfs(a.dir)
        return WORKLOADS[a.workload](run, a)
    except base.Refused as e:
        out.write('REFUSED %s\n' % e)
        run.finish(False, refused=str(e))
        return 2
    except OSError as e:
        return run.finish(False, error=errname(e))
    except sqlite3.Error as e:  # a transaction that failed
        return run.finish(False, error=str(e))


if __name__ == '__main__':
    sys.exit(main())
