#!/usr/bin/env python3
"""canary-client.py (task sk5, CN4): the paced workload of the canary and its check.

docs/design/Canary-plan.md, step 3 "Watching". It runs on the client host
beside the unchanged nfs7-client.py, whose Run class (PROGRESS, ERROR and
RESULT lines), mount check and O_DIRECT reader it uses. Nothing starts it by
itself; the canary's driver (CN5) will.

  paced  a round every --interval seconds (300), at most --rounds in this
         lifetime and 300 on one volume, until --max-seconds or SIGTERM
  check  compare the volume with the log outside it

One round, in --dir (a directory of the canary's own on the volume):
  1. append one line to `ledger` and fsync it
  2. write 4 KiB to `tmp-N`, fsync, rename it to `f-N`
  3. remove the oldest data file when more than 8 are kept
  4. read one older data file back with O_DIRECT and compare it
The 4 KiB of round N come from --seed and N alone, so the check needs no copy.

The log outside the volume (--log) gets a line before the round (INTENT) and
one after every step that the volume acknowledged (ACK), then END. A line
carries its own checksum. The check judges from both:

  fail     an acknowledged entry or file is missing, changed or in another
           place; the volume has an entry or a file that the log does not
           know; the log has a damaged line, a gap or a round without its
           lines
  unknown  a round was cut off before its END (the volume may or may not
           have what was not acknowledged), or something could not be read
  pass     everything else. A cut round is never counted as passed.

Exit status: 0 pass, 1 fail, 2 refused, 3 unknown.
"""
import argparse
import errno
import hashlib
import importlib.util
import os
import signal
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
EXIT = {'pass': 0, 'fail': 1, 'unknown': 3}


def errname(e):
    return errno.errorcode.get(e.errno, str(e.errno))


def sha(data):
    return hashlib.sha256(data).hexdigest()


def content(seed, n):
    """The 4 KiB of round n."""
    out = b''.join(hashlib.sha256(b'%s %d %d' % (seed.encode(), n, i)).digest() for i in range(SIZE // 32))
    return out[:SIZE]


def name_of(n):
    return 'f-%06d' % n


def genesis(seed):
    return sha(b'canary ' + seed.encode())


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


# --- the outside log ------------------------------------------------------------------

def _intent(fields, seed, rounds, last, bad):
    """A new round from an INTENT line, or None."""
    try:
        n, prev, remove = int(fields[1]), fields[2], fields[3]
    except (IndexError, ValueError):
        return bad('a line INTENT that cannot be read')
    if n != last + 1:
        return bad('round %d follows round %d' % (n, last))
    allowed, at = {genesis(seed)}, len(rounds) - 1
    while at >= 0:  # the last entry that may be on the volume: every cut round's, and the last acknowledged one
        allowed.add(rounds[at]['chain'])
        if 'ledger' in rounds[at]['acks']:
            allowed.discard(genesis(seed))
            break
        at -= 1
    if prev not in allowed:
        return bad('round %d does not continue the ledger' % n)
    return dict(entry(seed, n, prev), remove=remove, acks=[], read=None, state='open')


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
        cur['read'] = fields[2] if len(fields) == 3 else None
    elif fields[0] == 'ERR':
        cur['state'], cur['error'] = 'cut', ' '.join(fields[2:])
        return True
    else:  # END
        if cur['acks'] != wanted:
            bad('round %d ended without its acknowledgements' % n)
        cur['state'] = 'complete'
        return True
    return False


def parse_log(text, seed):
    """(rounds, failures) of the outside log. A round is complete or cut."""
    rounds, failures, cur = [], [], None

    def bad(what):
        failures.append('outside log: ' + what)

    lines = text.split('\n')
    if lines.pop():
        pass  # a last line without its end was cut while it was written: it does not count
    if not lines or unseal(lines[0]) != 'LOG 1 ' + seed:
        bad('it does not begin with this run\'s seed')
    for i, line in enumerate(lines[1:], 2):
        fields = (unseal(line) or '').split()
        if not fields:
            bad('line %d is damaged' % i)
        elif fields[0] in ('START', 'STOP', 'READONLY'):
            if cur:
                cur['state'], cur = 'cut', None
        elif fields[0] == 'INTENT':
            if cur:
                bad('round %d has no END before the next' % cur['n'])
                cur['state'] = 'cut'
            cur = _intent(fields, seed, rounds, rounds[-1]['n'] if rounds else 0, bad)
            if cur:
                rounds.append(cur)
        elif fields[0] in ('ACK', 'READ', 'END', 'ERR'):
            if _step(fields, cur, bad):
                cur = None
        elif fields[0] == 'BAD':
            bad('%s was read back with other bytes than were written' % ' '.join(fields[1:]))
        else:
            bad('line %d is of no known kind' % i)
    if cur:
        cur['state'] = 'cut'
    return rounds, failures


# --- the ledger and the files on the volume -------------------------------------------------

def parse_ledger(data, seed):
    """(entries by round, failures, cut): cut is a last line without its end."""
    entries, failures, prev, last = {}, [], genesis(seed), 0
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
    """(present, maybe): rounds whose data file must be there, and may be."""
    present, maybe = set(), set()
    for r in rounds:
        (present if 'file' in r['acks'] else maybe).add(r['n'])
        if r['remove'] != '-':
            old = int(r['remove'])
            if 'remove' in r['acks']:
                present.discard(old)
                maybe.discard(old)
            elif old in present:  # cut before the acknowledgement
                present.discard(old)
                maybe.add(old)
    return present, maybe


def judge_ledger(rounds, entries, cut, failures, unknown):
    for r in rounds:
        e, n = entries.get(r['n']), r['n']
        same = e is not None and all(e[k] == r[k] for k in ('name', 'sha', 'prev', 'chain'))
        if e is not None and not same:
            failures.append('ledger entry %d is not the one that was written' % n)
        elif 'ledger' in r['acks'] and e is None:
            failures.append('ledger entry %d was acknowledged and is missing from the volume' % n)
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
        if isinstance(data, str):
            unknown.append('%s cannot be read: %s' % (name_of(n), data))
        elif data is None:
            if n in present:
                failures.append('%s was acknowledged and is missing from the volume' % name_of(n))
        elif data != content(seed, n):
            failures.append('%s is not what was written' % name_of(n))
    wanted = {name_of(n) for n in present | maybe} | tmp
    for name in sorted(set(files) - wanted):
        failures.append('%s is on the volume and belongs to no round' % name)


def judge(seed, log_text, ledger, files):
    """The verdict from the outside log, the ledger's bytes and the files.
    log_text or ledger may be the name of an error instead: then unknown."""
    failures, unknown, rounds = [], [], []
    if not isinstance(log_text, str) or log_text.startswith('!'):
        unknown.append('the outside log cannot be read: %s' % str(log_text).lstrip('!'))
    else:
        rounds, failures = parse_log(log_text, seed)
    if isinstance(ledger, str):
        unknown.append('the ledger cannot be read: %s' % ledger)
    elif not unknown:
        entries, more, cut = parse_ledger(ledger, seed)
        failures += more
        judge_ledger(rounds, entries, cut, failures, unknown)
        judge_files(seed, rounds, files, failures, unknown)
    verdict = 'fail' if failures else 'unknown' if unknown else 'pass'
    return {'verdict': verdict, 'failures': failures, 'unknown': unknown, 'rounds': len(rounds),
            'complete': sum(r['state'] == 'complete' for r in rounds), 'cut': [r['n'] for r in rounds if r['state'] == 'cut']}


# --- reading the volume ----------------------------------------------------------------

def read_volume(run, a):
    """(ledger, files) as the server has them; an error is kept by its name."""
    reader = base.slurp if a.buffered else base.read_direct

    def get(path):
        try:
            return run.op('read-direct', reader, path)[0]
        except FileNotFoundError:
            return None
        except OSError as e:
            return errname(e)
    try:
        names = [n for n in run.op('list', os.listdir, a.dir)[0] if n != 'ledger']
    except OSError as e:
        return errname(e), {}
    ledger = get(os.path.join(a.dir, 'ledger'))
    files = {n: get(os.path.join(a.dir, n)) for n in sorted(names)}
    # None: removed between the list and the read
    return (b'' if ledger is None else ledger), {n: data for n, data in files.items() if data is not None}


def read_log(path):
    try:
        with open(path, encoding='ascii', errors='replace') as f:
            return f.read()
    except OSError as e:
        return '!' + errname(e)


def full_check(run, a):
    ledger, files = read_volume(run, a)
    return judge(a.seed, read_log(a.log), ledger, files)


def w_check(run, a):
    v = full_check(run, a)
    run.finish(v['verdict'] == 'pass', direct=not a.buffered, **v)
    return EXIT[v['verdict']]


# --- the paced workload ----------------------------------------------------------------

class Log:
    """The outside log: every line is on the disk before the next step."""

    def __init__(self, path, seed):
        new = not os.path.exists(path)
        self.fd = os.open(path, os.O_WRONLY | os.O_APPEND | os.O_CREAT, 0o600)
        if new:
            self.add('LOG 1 ' + seed)

    def add(self, text):
        os.write(self.fd, seal(text).encode())
        os.fsync(self.fd)

    def close(self):
        os.close(self.fd)


def one_round(run, a, log, st):
    """Round st['n']: every step is noted outside once the volume acknowledged it."""
    n, d = st['n'], a.dir
    e, data = entry(a.seed, n, st['prev']), content(a.seed, n)
    old = n - KEEP if n - KEEP in st['files'] else None
    log.add('INTENT %d %s %s %.3f' % (n, st['prev'], old if old else '-', time.time()))
    fd, _ = run.op('open-ledger', os.open, os.path.join(d, 'ledger'), os.O_WRONLY | os.O_APPEND | os.O_CREAT, 0o600)
    try:
        run.op('append', os.write, fd, ledger_line(e).encode(), mutation=True)
        run.op('fsync', os.fsync, fd)
    finally:
        os.close(fd)
    log.add('ACK %d ledger' % n)
    st['prev'] = e['chain']
    tmp = os.path.join(d, 'tmp-%06d' % n)
    fd, _ = run.op('create', os.open, tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, mutation=True)
    try:
        run.op('write', os.write, fd, data, mutation=True)
        run.op('fsync', os.fsync, fd)
    finally:
        os.close(fd)
    run.op('rename', os.rename, tmp, os.path.join(d, e['name']), mutation=True)
    log.add('ACK %d file' % n)
    if old:
        run.op('remove', os.unlink, os.path.join(d, name_of(old)), mutation=True)
        log.add('ACK %d remove' % n)
        st['files'].discard(old)
    ok = read_older(run, a, log, st, 'READ %d' % n)
    st['files'].add(n)
    if ok:
        log.add('END %d %.3f' % (n, time.time()))
    return ok


def read_older(run, a, log, st, tag):
    """One kept file, another one each round, as the server has it."""
    kept = sorted(st['files'])
    if not kept:
        return True
    m = kept[st['n'] % len(kept)]
    reader = base.slurp if a.buffered else base.read_direct
    back, _ = run.op('read-direct', reader, os.path.join(a.dir, name_of(m)))
    if back != content(a.seed, m):
        log.add('BAD %s' % name_of(m))
        run.result['bad'] = name_of(m)
        return False
    log.add('%s %d' % (tag, m))
    return True


def begin(run, a):
    """The state to go on from, after a full check of what is there."""
    inside = os.path.realpath(a.log).startswith(os.path.realpath(a.dir).rstrip('/') + '/')
    if inside or (base.REQUIRE_MOUNT is not None and base.mount_of(os.path.dirname(os.path.abspath(a.log)))[0] in ('nfs', 'nfs4')):
        raise base.Refused('the log %s must be outside the volume' % a.log)
    ledger, files = read_volume(run, a)
    if isinstance(ledger, str):  # the directory itself cannot be read
        return None, judge(a.seed, seal('LOG 1 ' + a.seed), ledger, {})
    if not os.path.exists(a.log):
        if ledger or files:
            raise base.Refused('%s is not empty and there is no log of it' % a.dir)
        return {'n': 1, 'prev': genesis(a.seed), 'files': set()}, None
    v = judge(a.seed, read_log(a.log), ledger, files)
    if v['failures'] or (v['unknown'] and not v['cut']) or (ledger and not ledger.endswith(b'\n')):
        return None, v  # no write after a wrong entry, an unreadable volume or a cut ledger line
    rounds, _ = parse_log(read_log(a.log), a.seed)
    entries, _, _ = parse_ledger(ledger, a.seed)
    prev = entries[max(entries)]['chain'] if entries else genesis(a.seed)
    present, maybe = expected_files(rounds)
    there = {n for n in present | maybe if name_of(n) in files}
    return {'n': (rounds[-1]['n'] if rounds else 0) + 1, 'prev': prev, 'files': there}, v


def w_paced(run, a):
    st, v = begin(run, a)
    if st is None:
        run.finish(False, **v)
        return EXIT[v['verdict']]
    stop, known = [], len(v['unknown']) if v else 0  # cut rounds of earlier lifetimes stay unknown
    signal.signal(signal.SIGTERM, lambda *_: stop.append('SIGTERM'))
    log, start, done, ok, why = Log(a.log, a.seed), time.monotonic(), 0, True, 'rounds'
    log.add('START %.3f' % time.time())
    try:
        while ok and done < a.rounds and not stop:
            if time.monotonic() - start >= a.max_seconds:
                why = 'max-seconds'
                break
            if st['n'] > MAX_ROUNDS or (a.read_only_flag and os.path.exists(a.read_only_flag)):
                ok = read_older(run, a, log, st, 'READONLY %.3f' % time.time())
            else:
                ok = one_round(run, a, log, st)
                st['n'] += 1
            done += 1
            if ok and a.check_every and done % a.check_every == 0:
                now = full_check(run, a)
                ok = not now['failures'] and len(now['unknown']) <= known
            while ok and done < a.rounds and not stop and time.monotonic() - start < min(done * a.interval, a.max_seconds):
                time.sleep(min(1.0, a.interval))
    except OSError as e:  # the step's outcome is not known: no acknowledgement, the round stays cut
        log.add('ERR %d %s %s' % (st['n'], run.seq + 1, errname(e)))
        log.close()
        run.finish(False, error=errname(e), verdict='unknown', lifetime_rounds=done)
        return EXIT['unknown']
    log.add('STOP %.3f' % time.time())
    log.close()
    v = full_check(run, a)
    if not ok and v['verdict'] == 'pass':
        v['verdict'] = 'fail'
    run.finish(v['verdict'] == 'pass', lifetime_rounds=done, ended_by=stop[0] if stop else why, direct=not a.buffered, **v)
    return EXIT[v['verdict']]


WORKLOADS = {'paced': w_paced, 'check': w_check}


def parser():
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument('workload', choices=sorted(WORKLOADS))
    p.add_argument('--dir', required=True, help='the canary\'s own directory on the volume')
    p.add_argument('--log', required=True, help='the log of acknowledged writes, outside the volume')
    p.add_argument('--seed', default='hfs-canary-1')
    p.add_argument('--rounds', type=int, default=288)
    p.add_argument('--interval', type=float, default=INTERVAL)
    p.add_argument('--max-seconds', type=float, default=25 * 3600.0)
    p.add_argument('--check-every', type=int, default=12, help='a full check after so many rounds; 0 for none')
    p.add_argument('--read-only-flag', help='while this file exists, a round only reads')
    p.add_argument('--buffered', action='store_true', help='read without O_DIRECT (tests on a local directory)')
    return p


def main(argv=None, out=sys.stdout):
    a = parser().parse_args(argv)
    run = base.Run(a.workload, 10**6, out)
    try:
        if not 0 < a.rounds <= MAX_ROUNDS or a.interval < 0 or not a.seed.isascii() or ' ' in a.seed:
            raise base.Refused('--rounds is 1 to %d, --interval not negative, --seed one ASCII word' % MAX_ROUNDS)
        base.require_nfs(a.dir)
        return WORKLOADS[a.workload](run, a)
    except base.Refused as e:
        out.write('REFUSED %s\n' % e)
        run.finish(False, refused=str(e))
        return 2
    except OSError as e:  # outside a round: the log's own disk, or the directory
        run.finish(False, error=errname(e), verdict='unknown')
        return EXIT['unknown']


if __name__ == '__main__':
    sys.exit(main())
