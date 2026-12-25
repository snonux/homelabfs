#!/usr/bin/env python3
"""canary-client.py (task sk5, CN4): the paced workload of the canary and its check.

docs/design/Canary-plan.md, step 3 "Watching". It runs on the client host
beside nfs7-client.py, whose Run class (PROGRESS, ERROR and RESULT lines),
mount check and O_DIRECT reader it uses. Nothing starts it by itself; the
canary's driver (CN5) will.

  paced  a round every --interval seconds (300), at most --rounds in this
         lifetime and 300 on one volume, until --max-seconds or SIGTERM.
         --first: the run begins here; --resume: it goes on, so a lost log
         is told. A round whose time has passed is skipped and counted.
  check  compare the volume with the log outside it

One round, in --dir (a directory of the canary's own below the mount point):
  1. append one line to `ledger` and fsync it
  2. write 4 KiB to `tmp-N`, fsync, rename it to `f-N`
  3. remove the oldest data file when more than 8 are kept
  4. read one older data file back with O_DIRECT and compare it
The directory and the root of its mount are held open. Every call goes to the
held directory and follows no symbolic link; before a round both are compared
with what the paths lead to now, and the kernel is asked which mount an open
directory is on, so nothing is written beside the mount or on one that hides it.
A list of the directory alone never says that a file is missing: a name that
the log wants and the list lacks is opened by its name too.

The log outside the volume (--log) begins with the run's own random identity,
which the ledger's chain starts from: no two runs have the same ledger. It
gets a line before the round (INTENT) and one after every step that the
volume acknowledged (ACK), then END. Before each check and each read-back
it gets CHECK, synced, and after it the result (CHECKED, READ, READONLY, or
FAILED and BAD, which stay). A CHECK without a result makes the run unknown
for good; if CHECK cannot be written, nothing is checked or read. A line carries its own checksum. LOG.run keeps the
identity, and a check compares the two. A lock on the log itself and on
LOG.lock keeps a second workload out, whatever name the log is given by.

  fail     an acknowledged entry or file is missing, changed or in another
           place; the volume has an entry or a file that the log does not
           know; the directory is gone; the log has a damaged line, a gap, a
           round without its lines, or an earlier failure
  unknown  a round was cut off before its END (what it had not acknowledged
           may or may not be there), no round was completed, the log is
           lost or not this run's, a line of it was torn between two rounds
           or a CHECK has no result (both for good),
           the directory is no longer the one that was opened, a list and an
           open by name do not agree, the client's own .nfsXXXX name of a
           removed file is still there, or something could not be read
  pass     everything else. A cut round is never counted as passed.

Exit status: 0 pass, 1 fail, 2 refused, 3 unknown.
"""
import argparse
import errno
import fcntl
import hashlib
import importlib.util
import math
import os
import re
import signal
import stat
import sys
import time
from pathlib import Path

_spec = importlib.util.spec_from_file_location('nfs7_client', Path(__file__).resolve().parent / 'nfs7-client.py')
base = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(base)

SIZE = 4096
KEEP = 8
INTERVAL = 300
MAX_ROUNDS = 300  # on one volume: 288 are a day; the history has no room for many more
STEPS = ('ledger', 'file', 'remove')
MARKS = ('START', 'STOP', 'READONLY', 'SKIP', 'RERR', 'TORN')  # lines between rounds
EXIT = {'pass': 0, 'fail': 1, 'unknown': 3}
NOFOLLOW = os.O_NOFOLLOW | os.O_CLOEXEC
OWN_NAME = re.compile(r'\.nfs[0-9a-f]{24}')  # Linux' NFS client: a removal of an open file is a rename to this
TORN_END = b' ~\n'  # ends a line that a lifetime died in: with it the line's seal never fits
RESULTS = ('CHECKED', 'FAILED', 'BAD', 'READ', 'READONLY', 'ERR', 'RERR')  # what ends a CHECK


class Gone(str):
    """The error of an open by name, for a name that a newly opened directory does not list either."""


class Moved(Exception):
    """The paths no longer lead to the directory and the mount that were opened."""


def errname(e):
    return errno.errorcode.get(e.errno, str(e.errno))


def sha(data):
    return hashlib.sha256(data).hexdigest()


def shown(name):
    """A name from the volume for a line of text: a damaged directory may hold one that is no
    text, or one with a line break."""
    return name if re.fullmatch(r'[A-Za-z0-9._-]+', name) else ascii(name)


def content(seed, n):
    """The 4 KiB of round n."""
    out = b''.join(hashlib.sha256(b'%s %d %d' % (seed.encode(), n, i)).digest() for i in range(SIZE // 32))
    return out[:SIZE]


def name_of(n):
    return 'f-%06d' % n


def genesis(seed, ident):
    """Where a run's chain starts: from its own identity, so no two runs have one ledger."""
    return sha(('canary %s %s' % (seed, ident)).encode())


def chain_of(prev, n, sha256):
    return sha(('%s %d %s %s' % (prev, n, name_of(n), sha256)).encode())


def entry(seed, n, prev):
    """The ledger entry of round n after an entry with chain prev."""
    digest = sha(content(seed, n))
    return {'n': n, 'name': name_of(n), 'sha': digest, 'prev': prev, 'chain': chain_of(prev, n, digest)}


def ledger_line(e):
    return '%d %s %s %s %s\n' % (e['n'], e['name'], e['sha'], e['prev'], e['chain'])


def seal(text):
    """A line of the outside log: the text and a checksum of it."""
    return '%s %s\n' % (text, sha(text.encode())[:8])


def unseal(line):
    text, _, mark = line.rpartition(' ')
    return text if text and mark == sha(text.encode())[:8] else None


def header(seed, ident):
    return 'LOG 2 %s %s' % (seed, ident)


def ident_of(text):
    """The run's identity from the log's first line, or None."""
    fields = (unseal(text.split('\n', 1)[0]) or '').split()
    return fields[3] if len(fields) == 4 and fields[:2] == ['LOG', '2'] else None


# --- the outside log ------------------------------------------------------------------

def _intent(fields, seed, first, rounds, bad):
    """A new round from an INTENT line, or None."""
    last = rounds[-1]['n'] if rounds else 0
    try:
        n, prev, remove = int(fields[1]), fields[2], fields[3]
    except (IndexError, ValueError):
        return bad('a line INTENT that cannot be read')
    if n != last + 1:
        return bad('round %d follows round %d' % (n, last))
    allowed, at = {first}, len(rounds) - 1
    while at >= 0:  # the last entry that may be on the volume: every cut round's, and the last acknowledged one
        allowed.add(rounds[at]['chain'])
        if 'ledger' in rounds[at]['acks']:
            allowed.discard(first)
            break
        at -= 1
    if prev not in allowed:
        return bad('round %d does not continue the ledger' % n)
    return dict(entry(seed, n, prev), remove=remove, acks=[], reads=[], state='open')


def _step(fields, cur, bad):
    """ACK, READ, END or ERR of the open round; True when it closed."""
    try:
        n = int(fields[1])
    except (IndexError, ValueError):
        n = None
    if cur is None or n != cur['n']:
        bad('a line %s outside its round' % fields[0])
        return False
    wanted = [s for s in STEPS if s != 'remove' or cur['remove'] != '-']
    if fields[0] == 'ACK':
        if len(fields) != 3 or wanted[:len(cur['acks']) + 1] != cur['acks'] + [fields[2]]:
            bad('round %d: acknowledgement %s out of place' % (n, ' '.join(fields[2:])))
        else:
            cur['acks'].append(fields[2])
    elif fields[0] == 'READ':
        if len(fields) == 3 and fields[2].isdigit():
            cur['reads'].append(int(fields[2]))
    elif fields[0] == 'ERR':
        cur['state'], cur['error'] = 'cut', ' '.join(fields[2:])
        return True
    else:  # END
        if cur['acks'] != wanted:
            bad('round %d ended without its acknowledgements' % n)
        cur['state'] = 'complete'
        return True
    return False


def _texts(text, seed, bad):
    """([(line number, text)] after the first line, the chain's start). Damaged lines in a row
    that a lifetime's START follows, or that end the log, were torn while they were written,
    by a kill or a full disk: they become one TORN, not damage. A last line without its line
    break is torn, also if all the rest of it is there: its write did not end."""
    lines = text.split('\n')
    texts = [unseal(line) for line in lines[:-1]] + ([None] if lines[-1] else [])
    if not texts or (any(texts) and (not texts[0] or ident_of(text) is None or texts[0].split()[2] != seed)):
        bad('it does not begin with this run\'s seed')
    out, torn = [], False
    for i in range(len(texts) - 1, 0, -1):  # backwards: is a START or the end behind this line?
        if texts[i] is None and (torn or i + 1 == len(texts) or (texts[i + 1] or '').startswith('START ')):
            if not torn:
                out.append((i + 1, 'TORN'))
            torn = True
        else:
            out.append((i + 1, texts[i] or ''))
            torn = False
    if texts and texts[0] is None and (torn or len(texts) == 1):
        out.append((1, 'TORN'))  # the first line itself never got whole
    return out[::-1], genesis(seed, ident_of(text) or '')


def parse_log(text, seed):
    """(rounds, failures) of the outside log. A round is complete or cut."""
    return read_rounds(text, seed)[:2]


def read_rounds(text, seed, own=False):
    """(rounds, failures, lost). lost: why the run is unknown for good, whatever the volume
    holds later. A line torn while no round was open may have been a FAILED. A CHECK without
    its result is a check or a read-back whose outcome never reached the log. own: the reader
    is the check whose CHECK ends the log, so that one is not without a result yet."""
    rounds, failures, lost, cur, pending = [], [], [], None, None

    def bad(what):
        failures.append('outside log: ' + what)

    texts, first = _texts(text, seed, bad)
    for i, t in texts:
        fields = t.split()
        pending = _pending(pending, i, fields, lost)
        if not fields:
            bad('line %d is damaged' % i)
        elif fields[0] in ('CHECK', 'CHECKED'):
            pass  # between rounds or in one: it changes no round
        elif fields[0] in MARKS:
            if fields[0] == 'TORN' and not cur:
                lost.append('line %d was torn between two rounds: what it said is not known' % i)
            if cur:
                cur['state'], cur = 'cut', None
            if fields[0] == 'READONLY' and rounds and fields[-1].isdigit():
                rounds[-1]['reads'].append(int(fields[-1]))
        elif fields[0] == 'INTENT':
            if cur:
                bad('round %d has no END before the next' % cur['n'])
                cur['state'] = 'cut'
            cur = _intent(fields, seed, first, rounds, bad)
            if cur:
                rounds.append(cur)
        elif fields[0] == 'ERR' and not cur and rounds and rounds[-1]['state'] == 'complete' and fields[1:2] == [str(rounds[-1]['n'])]:
            pass  # END was in the log and its fsync failed: the log's own disk, after the round was whole
        elif fields[0] in ('ACK', 'READ', 'END', 'ERR'):
            if _step(fields, cur, bad):
                cur = None
        elif fields[0] == 'BAD':
            bad('%s was read back with other bytes than were written' % ' '.join(fields[1:]))
        elif fields[0] == 'FAILED':
            bad('an earlier check failed: %s' % ' '.join(fields[1:]))
        else:
            bad('line %d is of no known kind' % i)
    if cur:
        cur['state'] = 'cut'
    if not own:
        _pending(pending, 0, ['END OF LOG'], lost)
    return rounds, failures, lost


def _pending(pending, i, fields, lost):
    """The CHECK that waits for its result after line i. A torn line may have been the result,
    so the wait goes on over it, and ends at the next whole line."""
    if fields[:1] == ['TORN']:
        return pending
    if pending and fields and fields[0] not in RESULTS:
        lost.append('line %d: a check (%s) began and its result is not in the log' % (pending[0], ' '.join(pending[1])))
    return (i, fields[1:]) if fields[:1] == ['CHECK'] else None


# --- the ledger and the files on the volume -------------------------------------------------

def parse_ledger(data, first):
    """(entries by round, failures, cut): cut is a last line without its end."""
    entries, failures, prev, last = {}, [], first, 0
    lines = data.split(b'\n')
    cut = bool(lines.pop())
    for i, raw in enumerate(lines, 1):
        f = raw.decode('ascii', 'replace').split(' ')
        try:
            e = {'n': int(f[0]), 'name': f[1], 'sha': f[2], 'prev': f[3], 'chain': f[4]}
            whole = len(f) == 5 and ledger_line(e).encode() == raw + b'\n' and e['chain'] == chain_of(e['prev'], e['n'], e['sha'])
        except (IndexError, ValueError):
            whole = False
        if not whole or e['name'] != name_of(e['n']):
            failures.append('ledger line %d is changed' % i)
            continue
        if e['n'] <= last or e['prev'] != prev:
            failures.append('ledger entry %d does not follow entry %d: one was removed or moved' % (e['n'], last))
        entries[e['n']], prev, last = e, e['chain'], e['n']
    return entries, failures, cut


def expected_files(rounds):
    """(present, maybe): rounds whose data file must be there, and may be.

    The steps have a fixed order: a round without `ACK file` never sent its
    removal, so the old file stays certain. A file that a later line read
    back was there, whatever its own round acknowledged."""
    present, maybe = set(), set()
    for r in rounds:
        (present if 'file' in r['acks'] else maybe).add(r['n'])
        if r['remove'] != '-':
            old = int(r['remove'])
            if 'remove' in r['acks']:
                present.discard(old)
                maybe.discard(old)
            elif 'file' in r['acks'] and old in present:  # the removal may have been sent
                present.discard(old)
                maybe.add(old)
        for m in r['reads']:
            if m in maybe:
                maybe.discard(m)
                present.add(m)
    return present, maybe


def judge_ledger(rounds, entries, cut, failures, unknown):
    continued = {r['prev'] for r in rounds}  # an entry that a later round went on from was there
    for r in rounds:
        e, n = entries.get(r['n']), r['n']
        same = e is not None and all(e[k] == r[k] for k in ('name', 'sha', 'prev', 'chain'))
        if e is not None and not same:
            failures.append('ledger entry %d is not the one that was written' % n)
        elif e is None and 'ledger' in r['acks']:
            failures.append('ledger entry %d was acknowledged and is missing from the volume' % n)
        elif e is None and r['chain'] in continued:
            failures.append('ledger entry %d was there for the next round and is missing from the volume' % n)
        if r['state'] == 'cut':
            what = 'ledger entry %s' % ('present' if e else 'absent')
            unknown.append('round %d was cut off after %s: %s' % (n, ', '.join(r['acks']) or 'no step', what))
    known = {r['n'] for r in rounds}
    for n in sorted(set(entries) - known):
        failures.append('ledger entry %d is on the volume and not in the outside log' % n)
    if cut:
        last = rounds[-1] if rounds else None
        if last and last['state'] == 'cut' and 'ledger' not in last['acks']:
            unknown.append('the ledger ends in a cut line')
        else:
            failures.append('the ledger ends in a cut line that no cut round explains')


def judge_files(seed, rounds, files, failures, unknown):
    """files: name -> bytes, or the name of the error that reading it gave."""
    present, maybe = expected_files(rounds)
    tmp = {'tmp-%06d' % r['n'] for r in rounds if r['state'] == 'cut' and 'file' not in r['acks']}
    for n in sorted(present | maybe):
        data = files.get(name_of(n))
        if isinstance(data, Gone):
            if n in present:
                failures.append('%s was acknowledged; a directory opened anew does not list it and it cannot be opened: %s' % (name_of(n), data))
        elif isinstance(data, str):
            unknown.append('%s cannot be read: %s' % (name_of(n), data))
        elif data is None:
            if n in present:
                failures.append('%s was acknowledged and is missing from the volume' % name_of(n))
        elif data != content(seed, n):
            failures.append('%s is not what was written' % name_of(n))
    wanted, written = {name_of(n) for n in present | maybe} | tmp, {r['sha'] for r in rounds}
    for name in sorted(set(files) - wanted):
        data = files[name]
        if OWN_NAME.fullmatch(name) and isinstance(data, str):
            unknown.append('%s cannot be read: %s' % (name, data))
        elif OWN_NAME.fullmatch(name) and sha(data) in written:  # removed while a process on this client had it open
            unknown.append('%s is the client\'s own name of a removed file that is still open' % name)
        else:
            failures.append('%s is on the volume and belongs to no round' % shown(name))


def judge(seed, log_text, ledger, files, own=False):
    """The verdict from the outside log, the ledger's bytes and the files.
    log_text or ledger may be the name of an error instead. `unreadable` says
    that something could not be read at all: then nothing may be written."""
    failures, unknown, rounds, unreadable, lost = [], [], [], False, []
    if not isinstance(log_text, str) or log_text.startswith('!'):
        unknown.append('the outside log cannot be read: %s' % str(log_text).lstrip('!'))
        unreadable = True
    else:
        rounds, failures, lost = read_rounds(log_text, seed, own)
    if isinstance(ledger, Gone):
        failures.append('the ledger was acknowledged; a directory opened anew does not list it and it cannot be opened: %s' % ledger)
    elif isinstance(ledger, str):
        if ledger == 'ENOENT' and any(r['acks'] for r in rounds):
            failures.append('the volume\'s directory is gone: everything acknowledged is lost')
        else:
            unknown.append('the volume cannot be read: %s' % ledger)
            unreadable = True
    elif not unreadable:
        entries, more, cut = parse_ledger(ledger, genesis(seed, ident_of(log_text) or ''))
        failures += more
        judge_ledger(rounds, entries, cut, failures, unknown)
        judge_files(seed, rounds, files, failures, unknown)
    unknown += ['outside log: ' + why for why in lost]
    complete = sum(r['state'] == 'complete' for r in rounds)
    if not complete and not unreadable:
        unknown.append('no round was completed')
    verdict = 'fail' if failures else 'unknown' if unknown else 'pass'
    return {'verdict': verdict, 'failures': failures, 'unknown': unknown, 'rounds': len(rounds), 'unreadable': unreadable,
            'complete': complete, 'cut': [r['n'] for r in rounds if r['state'] == 'cut']}


# --- the place: the directory and its mount, held open ------------------------------------------

def picked(path, mountinfo='/proc/self/mountinfo'):
    """(mount point, mount ID) for path as nfs7-client.py's mount_of picks it: the longest
    point, and of equal ones the last. A mount over a parent, or one moved over the point,
    hides that one: on_top asks the kernel."""
    best = ('', None)
    with open(mountinfo) as f:
        for line in f:
            fields = line.split()
            point = fields[4].replace('\\040', ' ')
            if (path == point or path.startswith(point.rstrip('/') + '/')) and len(point) >= len(best[0]):
                best = (point, fields[0])
    return best


def mount_point(path, mountinfo='/proc/self/mountinfo'):
    return picked(path, mountinfo)[0]


def mount_id(fd):
    """The mount that an open file is on, as the kernel says it; None if it does not say."""
    try:
        with open('/proc/self/fdinfo/%d' % fd) as f:
            for line in f:
                if line.startswith('mnt_id:'):
                    return line.split()[1]
    except OSError:
        pass
    return None


def on_top(fd, path):
    """True if the mount that was looked at for path is the one fd is really on."""
    return mount_id(fd) is not None and mount_id(fd) == picked(path)[1]


def same(a, b):
    return (a.st_dev, a.st_ino) == (b.st_dev, b.st_ino)


def open_place(a):
    """Open --dir and the root of its mount; every later call goes through them."""
    real = os.path.realpath(a.dir)
    a.point = mount_point(real)
    if real == a.point:
        raise base.Refused('%s is a mount point: give a directory of the canary\'s own below it' % a.dir)
    try:
        a.rootfd = os.open(a.point, os.O_RDONLY | os.O_DIRECTORY | os.O_CLOEXEC)
        a.held.append(a.rootfd)
        a.dirfd = os.open(real, os.O_RDONLY | os.O_DIRECTORY | NOFOLLOW)
        a.held.append(a.dirfd)
    except OSError as e:
        if e.errno in (errno.ELOOP, errno.ENOTDIR):
            raise base.Refused('%s is no directory' % a.dir)
        raise
    base.require_nfs(a.dir)  # again: what was opened is what was looked at
    if os.fstat(a.dirfd).st_dev != os.fstat(a.rootfd).st_dev:
        raise base.Refused('%s is not on the mount at %s' % (a.dir, a.point))
    if not (on_top(a.dirfd, real) and on_top(a.rootfd, real)):
        raise base.Refused('%s is not on the mount that /proc/self/mountinfo names for it: another mount hides that one' % a.dir)


def still_there(a):
    """Before a round: the paths lead to the held directory and the held mount."""
    try:
        ok = same(os.stat(a.point), os.fstat(a.rootfd)) and same(os.stat(os.path.realpath(a.dir), follow_symlinks=False), os.fstat(a.dirfd))
        ok = ok and mount_point(os.path.realpath(a.dir)) == a.point and reached(os.path.realpath(a.dir))
        base.require_nfs(a.dir)
    except (OSError, base.Refused) as e:
        raise Moved('%s cannot be compared with the directory that was opened: %s' % (a.dir, e))
    if not ok:
        raise Moved('%s is no longer the directory that was opened, or its mount is another' % a.dir)


def reached(path):
    """True if a new open of path lands on the mount that was looked at for it."""
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | NOFOLLOW)
    try:
        return on_top(fd, path)
    finally:
        os.close(fd)


def read_name(a, name):
    """A file of the held directory as the server has it; no link is followed."""
    if not stat.S_ISREG(os.stat(name, dir_fd=a.dirfd, follow_symlinks=False).st_mode):
        raise OSError(errno.ELOOP, 'not a regular file')
    return (base.slurp if a.buffered else base.read_direct)('/proc/self/fd/%d/%s' % (a.dirfd, name))


def list_names(dirfd):
    """The names in the held directory now, through an open of its own: what was made after a
    directory was opened need not be in a list read from that open (POSIX readdir; btrfs leaves
    it out, ext4 does not)."""
    fd = os.open('.', os.O_RDONLY | os.O_DIRECTORY | os.O_CLOEXEC, dir_fd=dirfd)
    try:
        return os.listdir(fd)
    finally:
        os.close(fd)


LOOKS = 3  # at a name that the list and an open by name do not agree on


def wanted_names(a):
    """The names that the log says must or may be on the volume."""
    text = read_log(a.log)
    if text.startswith('!'):
        return []
    rounds, _ = parse_log(text, a.seed)
    present, maybe = expected_files(rounds)
    return ['ledger'] + [name_of(n) for n in sorted(present | maybe)]


def look(run, a, wanted):
    """(names, read, hidden): one list through an open of its own, every name of it and every
    wanted one read by its name. hidden: the wanted names that the list lacks and the open finds."""
    def get(name):
        try:
            return run.op('read-direct', read_name, a, name)[0]
        except FileNotFoundError:
            return None  # the list had it and it is gone, or neither has it
        except OSError as e:
            return errname(e)
    names = run.op('list', list_names, a.dirfd)[0]
    read = {n: get(n) for n in sorted(set(names) | set(wanted))}
    return names, read, sorted(n for n in wanted if n not in names and read[n] is not None)


def read_volume(run, a):
    """(ledger, files) of the held directory; an error is kept by its name.

    A list alone never says that a file is missing: a client may list from its memory, and a
    list of several replies may end early. A name that the log wants and the list lacks is
    opened by its name too. Missing is what both say. If they differ after LOOKS looks, the
    name is in a.hidden: its bytes are judged, and if they are right it is still not known why
    the list lacks it. If the open cannot say (ESTALE) and the directory was opened anew for
    this check, the file is gone."""
    a.hidden = []
    try:
        wanted = wanted_names(a)
        for i in range(LOOKS):
            names, read, hidden = look(run, a, wanted)
            if not hidden:
                break
            if i + 1 < LOOKS:
                time.sleep(0.2)
    except OSError as e:
        return errname(e), {}
    for name in hidden:
        if not isinstance(read[name], str):
            a.hidden.append(name)
        elif a.fresh and read[name] == 'ESTALE':
            read[name] = Gone(read[name])
        else:
            read[name] = '%s by its name, and the list of the directory does not show it' % read[name]
    ledger = read.pop('ledger', None)
    return (b'' if ledger is None else ledger), {n: data for n, data in read.items() if data is not None}


def judged(a, text, ledger, files, own=False):
    """judge, with what the look at the volume and the files beside the log add."""
    v = judge(a.seed, text, ledger, files, own)
    for name in a.hidden:
        v['unknown'].append('%s: the list of the directory does not show it, an open by its name finds it' % name)
        v['unreadable'] = v['unreadable'] or name == 'ledger'  # no write while the ledger is not surely whole
    v['verdict'] = 'fail' if v['failures'] else 'unknown' if v['unknown'] else 'pass'
    return identified(a, text, v)


def read_log(path):
    try:
        with open(path, encoding='ascii', errors='replace') as f:
            return f.read()
    except OSError as e:
        return '!' + errname(e)


def other_run(a, text):
    """Why this log is not the log of the run that LOG.run names, or None."""
    if text.startswith('!'):
        return None
    try:
        with open(a.log + '.run', encoding='ascii', errors='replace') as f:
            kept = f.read()
    except OSError as e:
        return 'the run\'s identity beside the log cannot be read: %s' % errname(e)
    if kept != '%s\n' % ident_of(text):
        return 'the log is of another run than the identity beside it'
    return None


def identified(a, text, v):
    """v, never a pass for a log that is not shown to be this run's."""
    why = other_run(a, text)
    if why:
        v['unknown'].append(why)
        v['verdict'] = 'fail' if v['failures'] else 'unknown'
    return v


def full_check(run, a):
    """The verdict of the volume and the log as they are together: the log is read
    before and after the volume, and both again if a workload wrote meanwhile."""
    if a.dirfd is None:
        try:
            open_place(a)
        except OSError as e:
            return judge(a.seed, read_log(a.log), errname(e), {})
    for _ in range(3):
        before = read_log(a.log)
        ledger, files = read_volume(run, a)
        if read_log(a.log) == before:
            return judged(a, before, ledger, files, a.own)
        time.sleep(0.2)
    v = judge(a.seed, before, 'busy', {})
    v['unknown'] = ['a workload wrote to the log every time the volume was read: check again when it has stopped']
    return v


def w_check(run, a):
    a.fresh = True  # the directory is opened for this check: its list is no older than that
    v = full_check(run, a)
    run.finish(v['verdict'] == 'pass', direct=not a.buffered, **v)
    return EXIT[v['verdict']]


# --- the paced workload ----------------------------------------------------------------

def write_all(fd, data):
    while data:
        data = data[os.write(fd, data):]


def lock(fd, what):
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        raise base.Refused('another workload holds %s' % what)


class Log:
    """The outside log: every line is on the disk before the next step. The lifetime holds
    a lock on the log itself; `locked` says that take_lock has it already."""

    def __init__(self, path, first, locked=False):
        self.fd = os.open(path, os.O_RDWR | os.O_APPEND | os.O_CREAT | os.O_CLOEXEC, 0o600)
        try:
            if not locked:
                lock(self.fd, path)
            if not os.fstat(self.fd).st_size:
                self.add(first)
        except BaseException:
            os.close(self.fd)
            raise

    def add(self, text):
        self.put(b'', text)

    def put(self, lead, text):
        text = text.encode('ascii', 'backslashreplace').decode().replace('\n', '\\n')  # one line, whatever a name holds
        write_all(self.fd, lead + seal(text).encode())
        os.fsync(self.fd)

    def start(self, text):
        """A lifetime's first line. If the last lifetime died in a line, the end of that line
        goes out in the same call: nothing lies between the torn line and this START. The end is
        a mark and a line break, not the break alone (review sk5, D11): a line that lacked only
        its line break would become a whole, sealed line that no lifetime ever saw as written,
        and a round's INTENT so completed stood before the same round's second INTENT."""
        size = os.fstat(self.fd).st_size
        self.put(TORN_END if size and os.pread(self.fd, 1, size - 1) != b'\n' else b'', text)

    def close(self):
        if self.fd is not None:
            os.close(self.fd)  # and the lock on the log is free
            self.fd = None


def one_round(run, a, log, st):
    """Round st['n']: every step is noted outside once the volume acknowledged it."""
    still_there(a)
    n, at = st['n'], a.dirfd
    e, data = entry(a.seed, n, st['prev']), content(a.seed, n)
    old = n - KEEP if n - KEEP in st['files'] else None
    log.add('INTENT %d %s %s %.3f' % (n, st['prev'], old if old else '-', time.time()))
    st['open'] = True
    fd, _ = run.op('open-ledger', lambda: os.open('ledger', os.O_WRONLY | os.O_APPEND | os.O_CREAT | NOFOLLOW, 0o600, dir_fd=at))
    try:
        run.op('append', write_all, fd, ledger_line(e).encode(), mutation=True)
        run.op('fsync', os.fsync, fd)
    finally:
        os.close(fd)
    log.add('ACK %d ledger' % n)
    st['prev'] = e['chain']
    tmp = 'tmp-%06d' % n
    fd, _ = run.op('create', lambda: os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | NOFOLLOW, 0o600, dir_fd=at), mutation=True)
    try:
        run.op('write', write_all, fd, data, mutation=True)
        run.op('fsync', os.fsync, fd)
    finally:
        os.close(fd)
    run.op('rename', lambda: os.rename(tmp, e['name'], src_dir_fd=at, dst_dir_fd=at), mutation=True)
    log.add('ACK %d file' % n)
    if old:
        run.op('remove', lambda: os.unlink(name_of(old), dir_fd=at), mutation=True)
        log.add('ACK %d remove' % n)
        st['files'].discard(old)
    ok = read_older(run, a, log, st, 'READ %d' % n)
    st['files'].add(n)
    if ok:
        log.add('END %d %.3f' % (n, time.time()))
        st['open'] = False
    return ok


def read_older(run, a, log, st, tag):
    """One kept file, another one each time, as the server has it."""
    kept = sorted(st['files'])
    if not kept:
        return True
    m = kept[st['turn'] % len(kept)]
    st['turn'] += 1
    log.add('CHECK read %d' % m)  # first, and on the disk: if this fails, nothing is read
    back, _ = run.op('read-direct', read_name, a, name_of(m))
    if back != content(a.seed, m):
        run.result['bad'] = st['bad'] = name_of(m)  # in the RESULT also if the log takes no more
        try:
            log.add('BAD %s' % name_of(m))
        except OSError as e:
            st['unlogged'] = errname(e)
        return False
    log.add('%s %d' % (tag, m))
    return True


def take_lock(a):
    """One workload on a log: a second one is refused before it writes anything. The log is
    known by where it really is, whatever name was given. Two locks: LOG.lock, for the time
    before the log exists, and the log itself, which nobody tidies away."""
    a.log = os.path.realpath(a.log)
    inside = a.log.startswith(os.path.realpath(a.dir).rstrip('/') + '/')
    if inside or (base.REQUIRE_MOUNT is not None and base.mount_of(os.path.dirname(a.log))[0] in ('nfs', 'nfs4')):
        raise base.Refused('the log %s must be outside the volume' % a.log)
    fd = os.open(a.log + '.lock', os.O_RDWR | os.O_CREAT | os.O_CLOEXEC, 0o600)
    a.held.append(fd)
    lock(fd, a.log + '.lock')
    try:
        fd = os.open(a.log, os.O_RDWR | os.O_APPEND | os.O_CLOEXEC | os.O_NOFOLLOW)
    except FileNotFoundError:
        return  # the first start: Log locks it when it makes it
    a.held.append(fd)
    lock(fd, a.log)
    a.log_locked = True


def lost(a, why):
    """The verdict of a start that cannot tell what was acknowledged before."""
    v = judge(a.seed, '!' + why, b'', {})
    return None, v


def first_start(run, a):
    """A new run: its identity, kept beside the log, and an empty directory."""
    if a.resume or os.path.exists(a.log + '.run'):
        return lost(a, 'ENOENT, and this is not the run\'s first start: what it acknowledged before is not known')
    if run.op('list', list_names, a.dirfd)[0]:
        raise base.Refused('%s is not empty and there is no log of it' % a.dir)
    fd = os.open(a.log + '.run', os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_CLOEXEC, 0o600)
    try:
        a.ident = os.urandom(16).hex()
        write_all(fd, (a.ident + '\n').encode())
        os.fsync(fd)
    finally:
        os.close(fd)
    return {'n': 1, 'turn': 1, 'prev': genesis(a.seed, a.ident), 'files': set(), 'open': False}, None


def begin(run, a):
    """(state, verdict): the state to go on from, after a full look at what is
    there; no state when nothing may be written."""
    if not os.path.exists(a.log):
        return first_start(run, a)
    if a.first:
        raise base.Refused('--first, and %s is there' % a.log)
    text = read_log(a.log)
    ledger, files = read_volume(run, a)
    v = judged(a, text, ledger, files)
    if v['failures'] or v['unreadable'] or other_run(a, text) or (ledger and not ledger.endswith(b'\n')):
        return None, v  # no write after a wrong entry, an unreadable volume, a foreign log or a cut ledger line
    a.ident = ident_of(text)
    rounds, _ = parse_log(text, a.seed)
    entries, _, _ = parse_ledger(ledger, genesis(a.seed, a.ident))
    prev = entries[max(entries)]['chain'] if entries else genesis(a.seed, a.ident)
    present, maybe = expected_files(rounds)
    there = {n for n in present | maybe if name_of(n) in files}
    n = (rounds[-1]['n'] if rounds else 0) + 1
    return {'n': n, 'turn': n, 'prev': prev, 'files': there, 'open': False}, v


def next_slot(a, life, log, stop):
    """Wait for the next round's time. A round whose time has passed is not run
    late: it is skipped and counted. False when the lifetime is over."""
    elapsed = time.monotonic() - life['start']
    if a.interval > 0 and life['slot'] and elapsed > life['slot'] * a.interval:  # the last round ended after this one's time
        late = min(math.ceil(elapsed / a.interval) - life['slot'], a.rounds - life['done'])
        life['slot'], life['skipped'], life['done'] = life['slot'] + late, life['skipped'] + late, life['done'] + late
        log.add('SKIP %d' % late)
        if life['done'] >= a.rounds:
            return False
    while not stop and time.monotonic() - life['start'] < min(life['slot'] * a.interval, a.max_seconds):
        time.sleep(min(1.0, a.interval))
    if time.monotonic() - life['start'] >= a.max_seconds:
        life['why'] = 'max-seconds'
    return not stop and life['why'] == 'rounds' and life['done'] < a.rounds


def checked(run, a, log, life):
    """A full check in a lifetime, or None if the log cannot take the line that goes before it:
    then no check runs. A failure is written to the log and stays; a CHECK that no result
    follows makes the run unknown for good."""
    try:
        log.add('CHECK full')
    except OSError as e:
        life['unlogged'] = life['unlogged'] or errname(e)
        life['cause'] = life['cause'] or 'the log could not take the line before a check, so no check ran'
        return None
    a.own = True  # the CHECK that ends the log is this check's
    try:
        v = full_check(run, a)
    finally:
        a.own = False
    try:
        log.add('FAILED %s' % v['failures'][0] if v['failures'] else 'CHECKED %s' % v['verdict'])
    except OSError as e:  # the log's own disk: the RESULT still says it
        life['unlogged'] = life['unlogged'] or errname(e)
    if v['failures']:
        life['failed'] = life['failed'] or v['failures'][0]
    elif len(v['unknown']) > len(v['cut']):  # more than the cut rounds of earlier lifetimes, which stay unknown
        life['cause'] = v['unknown'][-1]
    return v


def rounds_of(run, a, log, st, life, stop):
    """The lifetime's rounds; False after a wrong read-back or a check that did not hold."""
    while next_slot(a, life, log, stop):
        if st['n'] > MAX_ROUNDS or (a.read_only_flag and os.path.exists(a.read_only_flag)):
            still_there(a)
            ok = read_older(run, a, log, st, 'READONLY %.3f' % time.time())
        else:
            ok = one_round(run, a, log, st)
            st['n'] += 1
        life['done'], life['slot'], life['ran'] = life['done'] + 1, life['slot'] + 1, life['ran'] + 1
        if ok and a.check_every and life['ran'] % a.check_every == 0:
            v = checked(run, a, log, life)
            ok = v is not None and not v['failures'] and not life['cause']
        if not ok:
            return False
    return True


def stopped(run, a, log, st, life, cause):
    """The end of a lifetime that could not go on: the outcome of its last step is not known."""
    log.add(cause[0] if st['open'] else cause[1])
    run.finish(False, verdict='unknown', lifetime_rounds=life['ran'], skipped_rounds=life['skipped'], **cause[2])
    return EXIT['unknown']


def w_paced(run, a):
    take_lock(a)
    open_place(a)
    st, v = begin(run, a)
    if st is None:
        run.finish(False, **v)
        return EXIT[v['verdict']]
    stop = []
    signal.signal(signal.SIGTERM, lambda *_: stop.append('SIGTERM'))
    life = {'start': time.monotonic(), 'slot': 0, 'done': 0, 'ran': 0, 'skipped': 0, 'why': 'rounds', 'cause': '', 'failed': '', 'unlogged': '', 'bad': ''}
    log = Log(a.log, header(a.seed, a.ident), a.log_locked)
    try:
        return lifetime(run, a, log, st, life, stop)
    finally:  # also when the log could not take a line
        log.close()


def lifetime(run, a, log, st, life, stop):
    log.start('START %.3f' % time.time())
    try:
        ok = rounds_of(run, a, log, st, life, stop)
    except OSError as e:  # no acknowledgement: the round stays cut; while only reading there is none
        name = errname(e)
        return stopped(run, a, log, st, life, ('ERR %d %d %s' % (st['n'], run.seq + 1, name), 'RERR %s' % name, {'error': name}))
    except Moved as e:
        return stopped(run, a, log, st, life, ('STOP %.3f' % time.time(), 'STOP %.3f' % time.time(), {'moved': str(e)}))
    v = checked(run, a, log, life) or {'failures': [], 'unknown': [], 'unreadable': False, 'cut': []}
    life['bad'], life['unlogged'] = st.get('bad', ''), life['unlogged'] or st.get('unlogged', '')
    try:
        log.add('STOP %.3f' % time.time())
    except OSError as e:
        life['unlogged'] = life['unlogged'] or errname(e)
    return finish(run, a, v, ok, life, stop)


def finish(run, a, v, ok, life, stop):
    """The lifetime's RESULT: what ended it stays in it, also if the last look no longer shows it."""
    if life['failed'] and not v['failures']:
        v['failures'].append('an earlier check in this lifetime failed: %s' % life['failed'])
    elif life['bad'] and not v['failures']:
        v['failures'].append('%s was read back with other bytes than were written' % life['bad'])
    elif not ok and not v['failures'] and not life['cause']:
        v['failures'].append('a read-back in this lifetime failed')
    elif not ok and life['cause'] and life['cause'] not in v['unknown']:
        v['unknown'].append(life['cause'])
    if life['unlogged']:
        v['unknown'].append('the log could not take a line: %s' % life['unlogged'])
    v['verdict'] = 'fail' if v['failures'] else 'unknown' if v['unknown'] else 'pass'
    run.finish(v['verdict'] == 'pass', lifetime_rounds=life['ran'], skipped_rounds=life['skipped'],
               ended_by=stop[0] if stop else life['why'], direct=not a.buffered, **v)
    return EXIT[v['verdict']]


WORKLOADS = {'paced': w_paced, 'check': w_check}


def parser():
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument('workload', choices=sorted(WORKLOADS))
    p.add_argument('--dir', required=True, help='the canary\'s own directory below the mount point')
    p.add_argument('--log', required=True, help='the log of acknowledged writes, outside the volume')
    p.add_argument('--seed', default='hfs-canary-1', help='the data of the rounds; the run\'s identity is its own')
    p.add_argument('--first', action='store_true', help='the run begins here: no log yet')
    p.add_argument('--resume', action='store_true', help='the run goes on: a missing log is a lost one')
    p.add_argument('--rounds', type=int, default=288)
    p.add_argument('--interval', type=float, default=INTERVAL)
    p.add_argument('--max-seconds', type=float, default=25 * 3600.0)
    p.add_argument('--check-every', type=int, default=12, help='a full check after so many rounds; 0 for none')
    p.add_argument('--read-only-flag', help='while this file exists, a round only reads')
    p.add_argument('--buffered', action='store_true', help='read without O_DIRECT (tests on a local directory only)')
    return p


def signed(run, a):
    """Every RESULT names its run and its time (review uk5, E2): the seed, the identity of the
    log it worked with (null while none is known), and when the program began and ended, in
    whole seconds of this machine's clock (the begin rounded down, the end up)."""
    began, finish = math.floor(time.time()), run.finish

    def ident():  # a check learns it from the log's first line
        try:
            with open(a.log, errors='replace') as f:
                return a.ident or ident_of(f.readline()) or None
        except OSError:
            return a.ident
    run.finish = lambda ok, **fields: finish(ok, **dict(fields, seed=a.seed, ident=ident(), began=began, ended=math.ceil(time.time())))


def main(argv=None, out=sys.stdout):
    a = parser().parse_args(argv)
    a.held, a.dirfd, a.rootfd, a.ident, a.log_locked, a.hidden, a.fresh, a.own = [], None, None, None, False, [], False, False
    a.log = os.path.realpath(a.log)  # one name for the log, the lock and the identity beside it
    run = base.Run(a.workload, 10**6, out)
    signed(run, a)
    try:
        if not 0 < a.rounds <= MAX_ROUNDS or a.interval < 0 or not a.seed.isascii() or ' ' in a.seed or (a.first and a.resume):
            raise base.Refused('--rounds is 1 to %d, --interval not negative, --seed one ASCII word, --first or --resume' % MAX_ROUNDS)
        if a.buffered and base.REQUIRE_MOUNT is not None:
            raise base.Refused('--buffered reads are no proof on a mount')
        base.require_nfs(a.dir)
        return WORKLOADS[a.workload](run, a)
    except base.Refused as e:
        out.write('REFUSED %s\n' % e)
        run.finish(False, refused=str(e))
        return 2
    except OSError as e:  # outside a round: the log's own disk, or the directory
        run.finish(False, error=errname(e), verdict='unknown')
        return EXIT['unknown']
    finally:  # also when the process is cut: the lock and the directory are let go
        for fd in a.held:
            os.close(fd)


if __name__ == '__main__':
    sys.exit(main())
