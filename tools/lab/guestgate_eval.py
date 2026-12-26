#!/usr/bin/env python3
"""guestgate_eval.py (task tb5): the verdicts of the NFS guest gate, G1-G10.

docs/lab/Guest-gate.md holds the rules in words; this file applies them to
SAVED evidence and never touches a host, so it can run again at any time:

    guestgate_eval.py evaluate EVIDENCE [--gate Gn] [--json]
    guestgate_eval.py next EVIDENCE GATE        what guestgate.sh does next
    guestgate_eval.py attempt EVIDENCE GATE CASE-NN
    guestgate_eval.py placeholders FILE         0 only if every one is set
    guestgate_eval.py limits FILE               the set values as JSON
    guestgate_eval.py table                     GATE CASE RUNS REPEATS

Verdicts, for an attempt, a case and a gate:
  FAIL          the evidence shows that the gate's rule was broken. One
                failed attempt fails the gate; nothing after it changes that.
  INCONCLUSIVE  nothing was shown to be broken, but something needed for a
                pass is missing, unread, damaged, impossible or not measured.
  PASS          every needed value was read, is possible and is good.
An inconclusive attempt is listed and repeated at most REPEATS times for its
case; when they are used up the gate is INCONCLUSIVE. It is never a pass.

Exit status: 0 PASS, 1 FAIL, 3 INCONCLUSIVE, 2 usage. `next` prints "RUN CASE
NN" or "DONE VERDICT" and exits 0.
"""
import argparse
import hashlib
import json
import math
import re
import sys
from functools import partial
from pathlib import Path

PASS, FAIL, INCONCLUSIVE = 'PASS', 'FAIL', 'INCONCLUSIVE'
EXIT = {PASS: 0, FAIL: 1, INCONCLUSIVE: 3}

SERVER = '172.31.254.1'
SERVER_HEX = 'ac1ffe01'  # as /proc/fs/nfsfs/volumes prints it
LOGICAL = 67108864
JOURNAL_LOGICAL = 16777216  # G4 journal only: guestgate-f3.sh's JOURNAL_LOGICAL
UMOUNT_WINDOW_NS = 15 * 10**9
KILLED_STATUS = 137  # 128 + SIGKILL, from nfs7-serve.sh's wrapper
RECORD = 4096
MMAP_ROUNDS = 8
POD_ROUNDS = 20
SQLITE_TX = 50
NAMES_FILES = 1500
MIB = 1 << 20

# G4: where a full volume must stop. The limits are those of internal/nfsbudget and
# internal/fsservice/journal_budget.go: what grows the volume may use 7/8 of each.
OPERATIONS = 16384  # StorageOperations; never freed with Trim off, as nfs-serve runs
SEGMENT = MIB       # SegmentBytes; the journal has 4 x the logical bytes
IO = 64 * 1024      # IOBytes, the largest write
# One empty file, as Linux makes it with O_EXCL: each of these is one operation.
# The create brings the verifier; before task 8m5 a setattr of its own did, and a file took five.
FILE_OPERATIONS = ('create', 'setattr of the client', 'pin', 'release')
# The only reviewed five-operation build in the saved guest gates. Neither the
# directory name nor the measured number of files identifies the program.
OLD_CREATE_COMMIT = '772ac14a1819bf91ffd180a3b3bd5eebd40eac49'
OLD_CREATE_BINARY = '5504a9f2da0be5521f323f07943ec3149ca8fcf3921ddd8e0aecf59571634e23'


def file_operations(limits):
    commit, binary = limits.get('HOMELABFS_COMMIT'), limits.get('HOMELABFS_SHA256')
    if not (isinstance(commit, str) and re.fullmatch(r'[0-9a-f]{40}', commit)
            and isinstance(binary, str) and re.fullmatch(HEX64, binary)):
        raise Gap('objects: missing or invalid homelabfs build identity')
    if (commit == OLD_CREATE_COMMIT) != (binary == OLD_CREATE_BINARY):
        raise Gap('objects: the commit and binary disagree about the historical homelabfs build')
    if binary == OLD_CREATE_BINARY:
        return 5  # included a separate SETATTR of the verifier
    return len(FILE_OPERATIONS)


def fill_windows(operations):
    """{case: (fewest, most)} acknowledged before ENOSPC."""
    files = OPERATIONS * 7 // 8 // operations
    spare = files // 100  # for operations that are not a file's: the mount, a lookup
    segments = 4 * JOURNAL_LOGICAL // SEGMENT
    segments -= max(3, segments // 8)
    # A segment's own frames leave no room for its last write of 64 KiB.
    rounds = segments * (SEGMENT // IO - 1) * IO // MIB
    return {'objects': (files - spare, files + spare),            # 3,584 +- 35 or 2,867 +- 28
            'payload': (LOGICAL // MIB - 1, LOGICAL // MIB),      # 64: a hard limit; one less for other files
            'journal': (rounds - 1, rounds + 1)}                  # 52 +- 1


# gate -> [(case, passing attempts needed, inconclusive attempts repeated)]
TABLE = {
    'G1': [('mount', 3, 2)],
    'G2': [('ids', 2, 2)],
    'G3': [('kill', 5, 2)],
    'G4': [('names', 2, 2), ('objects', 1, 2), ('payload', 1, 2), ('journal', 1, 2)],
    'G5': [('mmap', 3, 2)],
    'G6': [('locks', 3, 2)],
    'G7': [('pods', 2, 2)],
    'G8': [('open', 3, 2), ('clean', 20, 4), ('killed', 20, 4)],
    'G9': [('between', 2, 2), ('during', 2, 2), ('killed', 2, 2)],
    'G10': [('revoked', 2, 2), ('stopped', 2, 2)],
}
# The planned driver action of a case; every other case must have none.
PLANNED = {('G3', 'kill'): 'kill9', ('G8', 'open'): 'restart9', ('G9', 'during'): 'restart9',
           ('G9', 'killed'): 'kill9', ('G10', 'revoked'): 'fail', ('G10', 'stopped'): 'gstop'}


class Gap(Exception):
    """A needed value is missing, unread, damaged or impossible."""


def no_constant(name):
    raise ValueError('not a number: ' + name)


def no_duplicates(pairs):
    out = dict(pairs)
    if len(out) != len(pairs):
        raise ValueError('a key appears twice')
    return out


def parse_json(text, what):
    try:
        value = json.loads(text, parse_constant=no_constant, object_pairs_hook=no_duplicates)
    except ValueError as e:
        raise Gap('%s is not valid JSON (%s)' % (what, e))
    if not isinstance(value, dict):
        raise Gap('%s is not a JSON object' % what)
    return value


def number(d, key, low, high, what, whole=False):
    """d[key] as a number in [low, high]; anything else is a Gap."""
    v = d.get(key)
    if isinstance(v, bool) or not isinstance(v, int if whole else (int, float)) or not math.isfinite(v):
        raise Gap('%s: %s is missing or no number (%r)' % (what, key, v))
    if not low <= v <= high:
        raise Gap('%s: %s = %r is impossible (%s to %s)' % (what, key, v, low, high))
    return v


def flag(d, key, what):
    v = d.get(key)
    if not isinstance(v, bool):
        raise Gap('%s: %s is missing or no truth value (%r)' % (what, key, v))
    return v


class Attempt:
    """One attempt directory; collects violations, gaps and facts."""

    def __init__(self, root, gate, name, limits, run):
        self.dir = Path(root) / gate / name
        self.gate, self.name, self.case = gate, name, name.rsplit('-', 1)[0]
        self.limits, self.run = limits, run
        self.fails, self.gaps, self.facts = [], [], {}
        self.excused = set()  # workloads ended for the daemon's memory, or by a lost answer
        self.memory = False  # one was ended for the daemon's memory
        self.unanswered = False  # nobody knows whether a start worked

    # -- reading ---------------------------------------------------------------
    def text(self, name):
        try:
            data = (self.dir / name).read_bytes()
        except OSError:
            raise Gap('%s is missing or cannot be read' % name)
        try:
            return data.decode('utf-8')
        except UnicodeDecodeError:
            raise Gap('%s is damaged (no UTF-8)' % name)

    def obj(self, name):
        return parse_json(self.text(name), name)

    def result(self, name, workload):
        """The one RESULT line of a complete workload log NAME.out. Its count
        of operations must be the count of PROGRESS lines, numbered 1..n: a cut
        or mixed log is a gap."""
        name += '.out'
        lines = self.text(name).splitlines()
        results = [l[7:] for l in lines if l.startswith('RESULT ')]
        if len(results) != 1 or not lines[-1].startswith('RESULT '):
            raise Gap('%s has %d RESULT lines, or one that is not the last line' % (name, len(results)))
        r = parse_json(results[0], name + ' RESULT')
        if r.get('workload') != workload:
            raise Gap('%s is of workload %r, not %s' % (name, r.get('workload'), workload))
        seqs = [l.split()[2] for l in lines if re.match(r'PROGRESS %s \d+ \S+ ok [0-9.]+$' % workload, l)]
        ops = number(r, 'operations', 0, 10**7, name, whole=True)
        if len([l for l in lines if l.startswith('PROGRESS ')]) != len(seqs) or seqs != [str(i) for i in range(1, ops + 1)]:
            raise Gap('%s: %d operations, but the PROGRESS lines do not number 1 to %d' % (name, ops, ops))
        flag(r, 'ok', name)
        if 'refused' in r:
            raise Gap('%s: the workload refused to run: %s' % (name, r['refused']))
        return r

    # -- judging ---------------------------------------------------------------
    def rule(self, ok, message):
        if not ok:
            self.fails.append(message)

    def ran(self, name, ok, message):
        """A rule on the end of workload NAME. After a stop for memory or a
        lost answer its errors come from the driver, not from the product."""
        (self.need if name in self.excused else self.rule)(ok, message)

    def need(self, ok, message):
        if not ok:
            self.gaps.append(message)

    def part(self, fn, *args):
        """Run one check; a Gap in it does not hide what the others show."""
        try:
            return fn(*args)
        except Gap as e:
            self.gaps.append(str(e))
        except (KeyError, TypeError, ValueError, IndexError, AttributeError) as e:
            self.gaps.append('%s: damaged evidence (%s: %s)' % (fn.__name__, type(e).__name__, e))
        return None

    def verdict(self):
        return FAIL if self.fails else INCONCLUSIVE if self.gaps else PASS

    def as_dict(self):
        return {'attempt': self.name, 'verdict': self.verdict(), 'stopped_for_memory': self.memory, 'violations': self.fails, 'gaps': self.gaps, 'facts': self.facts}


# --- checks that every attempt needs ----------------------------------------------

def check_sums(a):
    """SHA256SUMS, written when the attempt ended, names every file."""
    listed = {}
    for line in a.text('SHA256SUMS').splitlines():
        m = re.fullmatch(r'([0-9a-f]{64})  ([A-Za-z0-9._-]+)', line)
        if not m or m[2] in listed:
            raise Gap('SHA256SUMS is damaged: %r' % line)
        listed[m[2]] = m[1]
    there = {p.name for p in a.dir.iterdir()} - {'SHA256SUMS'}
    if there != set(listed):
        raise Gap('files and SHA256SUMS differ: %s' % ' '.join(sorted(there ^ set(listed))))
    for name, want in listed.items():
        if hashlib.sha256((a.dir / name).read_bytes()).hexdigest() != want:
            raise Gap('%s changed after the attempt ended' % name)


def check_frame(a):
    """attempt.json: complete, of this run, ended normally, and what the
    watchdog did."""
    j = a.obj('attempt.json')
    if j.get('format') != 1 or j.get('run') != a.run or j.get('gate') != a.gate or j.get('attempt') != a.name:
        raise Gap('attempt.json is of another run, gate or attempt')
    acted = j.get('acted')
    if not isinstance(acted, dict):
        raise Gap('attempt.json: no record of the watchdog')
    # lost: the driver got no answer to its planned action, so perhaps no new
    # lifetime was started; the watchdog's part after that is no finding.
    a.excused = {name for name, what in acted.items() if what in ('phase-c', 'lost')}
    a.memory = 'phase-c' in acted.values()
    allowed = {'none'} | ({'nodaemon'} if (a.gate, a.case) == ('G10', 'stopped') else set())
    for name, what in acted.items():
        a.rule(what not in ('fail', 'cap', 'hung', 'nodaemon') or what in allowed, 'the watchdog had to act during %s: %s' % (name, what))
        a.need(what in allowed | {'fail', 'cap', 'hung', 'nodaemon'}, 'the answer to the planned action during %s was lost' % name if what == 'lost'
               else 'watchdog during %s: %s' % (name, what))
    if not isinstance(j.get('ended'), str) or j.get('rc') is None:
        raise Gap('the attempt never ended (driver, terminal or host lost)')
    a.need(number(j, 'rc', 0, 255, 'attempt.json', whole=True) == 0, 'the driver ended the attempt with status %s: %s' % (j['rc'], j.get('why', '')))
    want = PLANNED.get((a.gate, a.case))
    planned = j.get('planned') or {}
    a.need((planned.get('action') if planned else None) == want, 'planned action %r, not %r' % (planned.get('action'), want))
    if want:
        number(planned, 'at', 1, 2**40, 'planned action', whole=True)


def check_facts(a):
    """Rocky before and after: the same boot, the planned kernel, enforcing."""
    before, after = a.obj('facts-before.json'), a.obj('facts-after.json')
    for f in (before, after):
        for key in ('kernel', 'boot_id', 'selinux'):
            if not isinstance(f.get(key), str) or not f[key]:
                raise Gap('Rocky\'s %s was not read' % key)
    a.need(before['boot_id'] == after['boot_id'], 'Rocky rebooted during the attempt')
    for f in (before, after):
        a.need(f['kernel'] == a.limits['KERNEL'], 'kernel %s, not the planned %s' % (f['kernel'], a.limits['KERNEL']))
        a.need(f['selinux'] == 'Enforcing', 'SELinux is %s, not Enforcing' % f['selinux'])


def check_kernel_log(a):
    """The guest's kernel log of the attempt; G5 and G9 allow no "not
    responding" for the server, for every other gate it is a fact. A handle that
    became another file, or a listing that turns in a circle, is the server's
    fault in every gate."""
    lines = a.text('kernel.log').splitlines()
    if len(lines) < 2 or lines[0] != 'KERNLOG BEGIN' or lines[-1] != 'KERNLOG END rc=0':
        raise Gap('kernel.log was not read to its end')
    hits = [l for l in lines if SERVER in l and 'not responding' in l]
    a.facts['server_not_responding'] = len(hits)
    if a.gate in ('G5', 'G9'):
        (a.need if a.excused else a.rule)(not hits, 'the guest kernel logged "server not responding": %s' % (hits[:1] or ''))
    wrong = [l for l in lines if SERVER in l and 'fileid changed' in l or 'NFS: ' in l and 'readdir loop' in l]
    a.rule(not wrong, 'the guest kernel logged an error of the server: %s' % (wrong[:1] or ''))


def fail_lines(a, name):
    """A FAIL line of the tools in NAME: the server, or the way to it, said no."""
    text = a.text(name)
    for line in re.findall(r'^FAIL.*$', text, re.M):
        (a.need if a.excused else a.rule)(False, '%s: %s' % (name, line))
    return text


def check_starts(a):
    """server.txt: the volume was made and each start of the attempt was answered by
    a ready lifetime. A start with no answer (NO ANSWER, from the driver) is a gap."""
    # Before anything else is read: check_ended asks for it.
    a.unanswered = any(re.search(r'^NO ANSWER', (a.dir / n).read_text(errors='replace'), re.M) for n in STARTS if (a.dir / n).is_file())
    ready = re.findall(r'^ready: (.*)$', fail_lines(a, 'server.txt'), re.M)
    want = 2 if a.gate == 'G10' else 1
    a.need(len(ready) == want, 'server.txt shows %d ready lifetimes, not %d' % (len(ready), want))
    for line in ready:
        parse_json(line, 'server.txt ready line')


def check_mounts(a):
    """mount.txt: every mount through nfs7-client.sh worked."""
    a.need(re.search(r'^PASS mount \S+ \(.*\)$', fail_lines(a, 'mount.txt'), re.M), 'mount.txt shows no finished mount')


# Where nfs7-serve.sh's start, or its stop with a restart, prints its answer.
STARTS = ('server.txt', 'restart.txt', 'kill.txt')


def check_ended(a):
    """A lifetime that ended although no tool ended it (guestgate-f3.sh, before each stop).
    With any status, 0 and an unknown one too: the daemon must serve until it is told to
    stop. It is no finding if the lifetime was never ready, if the answer to a start or to
    the planned action was lost, or after a stop for memory."""
    seen = {}
    for name in ('stop.txt', 'restart.txt', 'dead.txt', 'kill.txt'):
        if (a.dir / name).is_file():
            for life, status, ready in re.findall(r'^ENDED BY ITSELF life=(\d+) status=(\S+) ready=(yes|no)$', a.text(name), re.M):
                seen[life] = (name, status, ready)
    for life, (name, status, ready) in sorted(seen.items()):
        excused = ready == 'no' or a.unanswered or a.excused
        (a.need if excused else a.rule)(False, '%s: the daemon of lifetime %s ended by itself, exit status %s%s' % (
            name, life, status, '' if ready == 'yes' else '; it was never ready'))


def dead_man(a):
    """f3's dead-man ends the volume when the driver has not reached f3 for 120 s, and
    the workload then gets EIO. That stays a FAIL, but whoever reads it must know. The
    volume's log has lines of other attempts too: only those from this one's time."""
    if not (a.dir / 'daemon.log').is_file():
        return
    j = a.obj('attempt.json')
    for when, what in re.findall(r'^(\d{4}-\S+Z) \S+ (dead-man: no heartbeat .*)$', a.text('daemon.log'), re.M):
        if str(j.get('started')) <= when <= str(j.get('ended')):
            a.facts['dead_man'] = '%s %s' % (when, what)
            a.fails = [f + ' [first look at the %s, on f3 at %s]' % (what, when) if IO_ERROR.search(f) else f for f in a.fails]
            return


IO_ERROR = re.compile('EIO|ESTALE|input/output error|stale|disk I/O error', re.I)


def check_umounts(a):
    """umount.txt: each normal umount through nfs7-client.sh worked at once."""
    text = a.text('umount.txt')
    a.rule('FAIL umount' not in text, 'a normal umount failed: see umount.txt')
    a.need(re.search(r'^PASS umount \S+ \(first try\)$', text, re.M), 'umount.txt shows no finished umount')


def check_superblock(a):
    """nfsfs.txt: the kernel no longer listed the export before the server was
    stopped; its columns are NV SERVER PORT DEV FSID FSC."""
    lines = a.text('nfsfs.txt').splitlines()
    if not lines or not re.fullmatch(r'NFSFS (ABSENT|GONE) after \d+ s', lines[-1]):
        raise Gap('it was not seen that the kernel dropped the export (/proc/fs/nfsfs/volumes)')
    a.facts['superblock'] = lines[-1]


# nfs7-serve.sh's stop: the daemon still ran 15 s after SIGTERM.
LATE = re.compile(r'^FAIL .*did not exit within.*$', re.M)


def clean_stop(a, name):
    """NAME holds what nfs7-serve.sh's stop printed. Any other exit status than 0,
    or none after SIGTERM, is the daemon's fault; no status line, or `unknown`,
    shows nothing (check_ended judges a daemon that was gone before). After a stop
    for memory a slow end shows nothing either: the daemon may swap."""
    text = a.text(name)
    codes = re.findall(r'^exit status (\d+)$', text, re.M)
    bad = [c for c in codes if int(c) != 0]
    a.rule(not bad, '%s: the daemon ended with exit status %s at a clean stop' % (name, ' '.join(bad)))
    (a.need if a.memory else a.rule)(not LATE.search(text), '%s: the daemon did not end at a clean stop' % name)
    a.need(codes, '%s shows no clean stop' % name)


def check_last_stop(a):
    """stop.txt: the driver's last stop of every attempt."""
    clean_stop(a, 'stop.txt')


def workload(a, name, kind):
    """A workload that had to succeed; returns its RESULT."""
    r = a.result(name, kind)
    a.ran(name, r['ok'], '%s failed: %s' % (name, r.get('error', 'see its RESULT')))
    return r


def acknowledged(a, name):
    """{(file, index): sha} of the ACK lines: writes that returned success."""
    out = {}
    for line in a.text(name + '.out').splitlines():
        if not line.startswith('ACK'):
            continue
        m = re.fullmatch(r'ACK (sync|fsync) (\d+) ([0-9a-f]{64})', line)
        if not m or (m[1], int(m[2])) in out:
            raise Gap('%s.out: damaged ACK line %r' % (name, line))
        out[m[1], int(m[2])] = m[3]
    return out


def check_acks(a, writer, reader, both=True):
    """Every acknowledged record was read back, from a fresh mount with
    O_DIRECT, as it was written. Returns (writer's RESULT, acknowledged)."""
    w = a.result(writer, 'acks')
    acks = acknowledged(a, writer)
    if number(w, 'acked', 0, 10**6, writer, whole=True) != len(acks) or not acks:
        raise Gap('%s: %s acknowledged records in RESULT, %d ACK lines' % (writer, w['acked'], len(acks)))
    if both and {k for k, _ in acks} != {'sync', 'fsync'}:
        raise Gap('%s: not both O_SYNC and fsync were used' % writer)
    r = a.result(reader, 'acks-check')
    a.ran(reader, r['ok'], '%s failed: %s' % (reader, r.get('error')))
    have = {}
    for line in a.text(reader + '.out').splitlines():
        m = re.fullmatch(r'HAVE (sync|fsync) (\d+) ([0-9a-f]{64})', line)
        if m:
            have[m[1], int(m[2])] = m[3]
        elif line.startswith('HAVE'):
            raise Gap('%s.out: damaged HAVE line %r' % (reader, line))
    if number(r, 'records', 0, 10**6, reader, whole=True) != len(have):
        raise Gap('%s: %s records in RESULT, %d HAVE lines' % (reader, r['records'], len(have)))
    if not r['ok']:
        return w, acks
    lost = sorted(k for k, v in acks.items() if have.get(k) != v)
    a.rule(not lost, '%d of %d acknowledged records are lost or changed, first %s' % (len(lost), len(acks), lost[:1]))
    a.facts['acknowledged'], a.facts['read_back'] = len(acks), len(have)
    a.facts['slowest_ms'] = w.get('slowest_ms')
    from_server(a, reader, len(have) * RECORD)
    return w, acks


def times_of(a, name, n):
    """[(begin, end)] of the n acknowledged operations of NAME.out: its AT lines,
    by Rocky's clock."""
    lines = [l for l in a.text(name + '.out').splitlines() if l.startswith('AT')]
    m = [re.fullmatch(r'AT (\d+) (\d{9,11}\.\d{3}) (\d{9,11}\.\d{3})', l) for l in lines]
    if not all(m) or [int(x[1]) for x in m] != list(range(n)):
        raise Gap('%s.out: not the times of all %d acknowledged operations' % (name, n))
    times = [(float(x[2]), float(x[3])) for x in m]
    flat = [t for pair in times for t in pair]
    if flat != sorted(flat):
        raise Gap('%s.out: the times go backwards' % name)
    return times


def action_span(a):
    """Rocky's clock, read by the driver before and after the planned action."""
    planned = a.obj('attempt.json').get('planned') or {}
    first, last = (number(planned, k, 1, 2**40, "planned action, Rocky's clock") for k in ('from', 'to'))
    if first > last:
        raise Gap("planned action: Rocky's clock went backwards")
    return first, last


def both_sides(a, name, n):
    """The action hit a running workload only if an acknowledged operation had
    ended before it, and one began after it. One that waits over the action
    counts for neither."""
    first, last = action_span(a)
    times = times_of(a, name, n)
    before, after = sum(1 for _, end in times if end <= first), sum(1 for begin, _ in times if begin >= last)
    a.facts['acknowledged_before_and_after'] = [before, after]
    a.need(before and after, '%s: %d acknowledged operations before the planned action, %d after it; both are needed' % (name, before, after))


def op_calls(a, name):
    """({operation: calls}, bytes read from the server, bytes sent to it) of the
    one mount in NAME.mountstats, which the driver saved right after workload NAME."""
    name += '.mountstats'
    text = a.text(name)
    mounts = text.count('device %s:/ ' % SERVER)
    if mounts != 1:
        raise Gap('%s shows %d mounts of the server, not one' % (name, mounts))
    calls = {k: int(v) for k, v in re.findall(r'^\s+([A-Z]+): (\d+) \d+ ', text, re.M)}
    moved = re.findall(r'^\s+bytes:\s+((?:\d+ ){8})', text, re.M)
    if len(moved) != 1 or not {'READ', 'WRITE', 'READDIR', 'READDIRPLUS', 'COMMIT'} <= set(calls):  # COMMIT is the last line
        raise Gap('%s was not read to its end' % name)
    return calls, int(moved[0].split()[4]), int(moved[0].split()[5])


def counters(a, name):
    """(READ calls, listing calls, bytes read from the server) of NAME."""
    calls, got, _ = op_calls(a, name)
    return calls['READ'], calls['READDIR'] + calls['READDIRPLUS'], got


def from_server(a, name, size=1, since=None, listing=False):
    """Finding of window r8 (W7): the read after a restart was answered by the
    client's page cache, with READ 0. What workload NAME saw counts only if the
    kernel asked the server: at least one READ and `size` bytes, or a listing
    call. `since` is an earlier workload on the same mount, whose counts are
    taken off; a new mount starts at zero."""
    reads, lists, got = counters(a, name)
    if since:
        r, l, g = counters(a, since)
        reads, lists, got = reads - r, lists - l, got - g
        if min(reads, lists, got) < 0:
            raise Gap('%s.mountstats has fewer than before (%s): another mount' % (name, since))
    a.facts['%s_reads' % name] = lists if listing else reads
    if listing:
        a.need(lists > 0, '%s: no READDIR call; the names came from the page cache' % name)
    else:
        a.need(reads > 0 and got >= size, '%s: %d READ calls, %d of %d bytes from the server; the rest came from the page cache' % (name, reads, got, size))


def check_killed(a, name='kill.txt'):
    """guestgate-f3.sh's record: this run's daemon died of SIGKILL."""
    m = re.findall(r'^KILLED pid=\d+ life=(\d+) status=(\d+)$', a.text(name), re.M)
    if len(m) != 1 or int(m[0][1]) != KILLED_STATUS:
        raise Gap('%s does not show one daemon that ended by SIGKILL (%s)' % (name, m))
    return check_ready(a, name)


def volume_bytes(a):
    return JOURNAL_LOGICAL if (a.gate, a.case) == ('G4', 'journal') else LOGICAL


def check_ready(a, name):
    """The ready line of the one new lifetime: complete, serving (no
    refuse-all) and with the same volume size as before. True if it is there."""
    text = LATE.sub('', a.text(name))  # that line is clean_stop's
    if re.search(r'^FAIL', text, re.M):
        a.rule(False, 'the daemon did not start again: see %s' % name)
        return False
    lines = re.findall(r'^ready: (.*)$', text, re.M)
    if len(lines) != 1:
        raise Gap('%s shows %d ready lifetimes, not one' % (name, len(lines)))
    r = parse_json(lines[0], name + ' ready line')
    a.need(r.get('refuse_all') is False and r.get('fail_for_good') is True, '%s: the new lifetime does not serve the volume' % name)
    want = volume_bytes(a)
    a.need(r.get('logical_bytes') == want, '%s: the new lifetime has other settings (%s bytes)' % (name, r.get('logical_bytes')))
    return True


# --- the gates ---------------------------------------------------------------------

def g1(a):
    def stock():
        f = a.obj('facts-after.json')
        taint = number(f, 'tainted', 0, 2**32, 'facts', whole=True)
        number(f, 'modules_loaded', 1, 10**4, 'facts', whole=True)
        if not isinstance(f.get('foreign_modules'), list) or not isinstance(f.get('kernel_vendor'), str):
            raise Gap('the owner of kernel and modules was not read')
        a.rule('Rocky' in f['kernel_vendor'], 'the kernel is of %r, not stock' % f['kernel_vendor'])
        a.rule(not f['foreign_modules'], 'modules not from the kernel package: %s' % f['foreign_modules'])
        a.rule(not taint & (1 << 1 | 1 << 12 | 1 << 13), 'kernel taint %d: a forced, foreign or unsigned module' % taint)

    def data():
        r = workload(a, 'basic', 'basic')
        shas = [r.get('sha256'), r.get('read_sha256')]
        if not all(isinstance(s, str) and re.fullmatch('[0-9a-f]{64}', s) for s in shas):
            raise Gap('basic: no checksums')
        a.rule(shas[0] == shas[1], 'the data read back differs')
        a.rule(number(r, 'statfs_total', 1, 2**60, 'basic', whole=True) == LOGICAL, 'statfs total %s, not %d' % (r['statfs_total'], LOGICAL))
    a.part(stock)
    a.part(data)


IDS = ('owner-read', 'other-read-denied', 'group-read', 'supplementary-read', 'other-write-denied', 'group-write-denied',
       'chown-denied', 'chmod-denied', 'dir-search-denied', 'dir-create-denied', 'sticky-unlink-denied', 'truncate-denied')
# (uid, gid, mode). A new object has its creator's uid and always its parent's
# gid, with or without setgid there; a new directory also inherits setgid
# (docs/spec/Filesystem-service.md). The creator 20001:30001 is in none of the
# parents' groups 0 and 30002.
OWNERS = {'chown': (20001, 30002, '0640'), 'created-owner': (20001, 0, '0644'), 'created-group': (20001, 30002, '0644'),
          'created-setgid': (20001, 30002, '0644'), 'created-setgid-dir': (20001, 30002, '2755')}


def g2(a):
    r = workload(a, 'ids', 'ids')
    checks, answers, owners = r.get('checks'), r.get('answers'), r.get('owners')
    if not isinstance(checks, dict) or set(checks) != set(IDS) or not all(isinstance(v, bool) for v in checks.values()):
        raise Gap('ids: not all %d permission checks were made' % len(IDS))
    if not isinstance(owners, dict) or set(owners) != set(OWNERS) or not all(isinstance(v, dict) for v in owners.values()):
        raise Gap('ids: not all %d owners were recorded' % len(OWNERS))
    answers = answers if isinstance(answers, dict) else {}
    bad = ['%s=%s' % (k, answers.get(k)) for k, v in sorted(checks.items()) if not v]
    a.ran('ids', not bad, 'permission rule broken: %s' % ' '.join(bad))
    for name, want in OWNERS.items():
        have = owners[name]
        if 'error' in have:
            a.ran('ids', False, '%s: not created, %s' % (name, have['error']))
            continue
        uid, gid = (number(have, k, 0, 2**32 - 1, name, whole=True) for k in ('uid', 'gid'))
        if not isinstance(have.get('mode'), str) or not re.fullmatch('[0-7]{4}', have['mode']):
            raise Gap('ids: %s has no mode' % name)
        a.rule((uid, gid, have['mode']) == want, '%s: is %d:%d %s, not %d:%d %s' % ((name, uid, gid, have['mode']) + want))


def g3(a):
    a.part(check_killed, a)
    a.part(check_acks, a, 'acks', 'check')
    a.part(complete_writer, a)
    a.part(lambda: both_sides(a, 'acks', len(acknowledged(a, 'acks'))))


def complete_writer(a):
    """The writer that had its files open over the restart went on: I/O waited,
    nothing failed."""
    w = a.result('acks', 'acks')
    planned = number(w, 'planned', 1, 10**6, 'acks', whole=True)
    a.ran('acks', w['ok'] and w.get('errors') == [] and w['acked'] == planned, 'the open files did not go on after the restart: %s of %d, errors %s' % (w.get('acked'), planned, w.get('errors')))


def check_listing(a, name, kind):
    r = workload(a, name, kind)
    steps = r.get('listings')
    if not isinstance(steps, list) or not steps:
        raise Gap('%s: no listing was compared' % name)
    for s in steps:
        what = '%s %s' % (name, s.get('step'))
        want, listed, unique = (number(s, k, 0, 10**5, what, whole=True) for k in ('expected', 'listed', 'unique'))
        missing, extra = (number(s, k, 0, 10**5, what, whole=True) for k in ('missing', 'extra'))
        if unique > listed or want - missing + extra != unique:
            raise Gap('%s: the counts contradict each other' % what)
        a.rule(missing == 0, '%s: %d of %d names missing (a short listing)' % (what, missing, want))
        a.rule(extra == 0, '%s: %d names too many' % (what, extra))
        a.rule(listed == unique, '%s: names listed twice' % what)
    return r, steps


def fill_stopped(a, made, full):
    """The volume stopped where its limits say. The window holds only for the
    calls and the settings it is computed from; else it shows nothing."""
    calls, _, sent = op_calls(a, 'fill')
    a.facts['fill_calls'] = {k: calls.get(k, 0) for k in ('CREATE', 'SETATTR', 'WRITE', 'REMOVE')}
    operations = len(FILE_OPERATIONS)
    if a.case == 'objects':
        operations = a.facts['file_operations'] = file_operations(a.limits)
        # The refused call is the CREATE or the SETATTR of one file more.
        usual = calls.get('CREATE') == made + full and calls.get('SETATTR') in (made, made + full)
        a.need(usual, '%s CREATE and %s SETATTR for %d files: a file did not take the %d operations of the window' % (
            calls.get('CREATE'), calls.get('SETATTR'), made, operations))
    else:
        few, all_sent = calls['WRITE'] <= (made + 2) * MIB // IO, sent >= made * MIB
        usual = few and all_sent
        a.need(few, '%d WRITE calls for %d MiB: not of 64 KiB, so the volume\'s operations or other segments may have set the end' % (calls['WRITE'], made))
        a.need(all_sent, 'only %d bytes of %d MiB were sent to the server' % (sent, made))
    # The first ready line: the restart may be missing.
    sizes = re.findall(r'^ready: .*"logical_bytes": ?(\d+)', a.text('server.txt'), re.M)
    a.need(sizes == [str(volume_bytes(a))], 'server.txt: the filled volume was of %s bytes, not %d' % (sizes, volume_bytes(a)))
    if usual and sizes == [str(volume_bytes(a))]:
        low, high = fill_windows(operations)[a.case]
        a.rule(made <= high and (made >= low or not full), '%s: %d fit, not %d to %d: the volume stopped too early or too late' % (a.case, made, low, high))


def g4(a):
    if a.case == 'names':
        r, steps = check_listing(a, 'names', 'names')
        wanted = ['create', 'rename', 'link', 'unlink']
        a.need([s['step'] for s in steps] == wanted, 'names: not all of %s were compared' % wanted)
        a.need(steps[0]['expected'] == NAMES_FILES, 'names: %d files, not %d' % (steps[0]['expected'], NAMES_FILES))
        a.rule(flag(r, 'links_ok', 'names'), 'a hard link has another inode, count or content')
        a.rule(flag(r, 'data_ok', 'names'), 'a renamed file has other content')
        _, fresh = check_listing(a, 'fresh', 'names-check')
        a.part(lambda: from_server(a, 'fresh', listing=True))
        a.need(fresh[0]['expected'] == steps[-1]['expected'], 'the fresh mount was compared with another set')
        return
    r = a.result('fill', 'fill')
    # One rule for every other error, whatever came after it.
    a.ran('fill', r.get('error') in (None, 'ENOSPC'), 'fill ended with %s, not ENOSPC' % r.get('error'))
    if r.get('kind') != a.case:
        raise Gap('fill was of kind %r' % r.get('kind'))
    full = r.get('error') == 'ENOSPC'
    a.need(full, 'the %s budget was not exhausted (%s): nothing was tested' % (a.case, r.get('error')))
    made = number(r, 'made', 0, 10**4, 'fill', whole=True)
    a.facts['made'] = made
    a.part(fill_stopped, a, made, full)
    if r.get('error') in (None, 'ENOSPC'):  # task 2c5: a full volume can be emptied, also before it was started again
        a.part(lambda: a.ran('fill', flag(r, 'remove_ok', 'fill'), 'the volume refused a remove before the restart'))
    # The rule of finding NFS11-F1: an exhausted volume opens again, with the same settings.
    if a.part(restarted, a) is False:
        return
    kept = made if a.case == 'journal' else max(made - 1, 0)  # one was removed from the full volume
    a.part(lambda: from_server(a, 'check', {'payload': kept << 20, 'journal': 1 << 20}.get(a.case, 0), listing=a.case == 'objects'))
    c = workload(a, 'check', 'fill-check')
    found = number(c, 'found', 0, 10**5, 'check', whole=True)
    a.rule(found == kept, '%d of %d acknowledged %s are there after the restart' % (found, kept, a.case))
    a.rule(flag(c, 'gone_ok', 'check') or r.get('remove_ok') is not True, 'the file removed before the restart is back after it')
    a.rule(flag(c, 'data_ok', 'check'), 'acknowledged data differs after the restart')
    a.ran('check', flag(c, 'remove_ok', 'check'), 'the exhausted volume does not allow a remove')


# podman's own error for the volume (its other files are the guest's), in its words.
SERVER_IO = re.compile(r'^(?!POD ).*/mnt-[ab]\b.*(?:input/output error|stale (?:nfs )?file handle).*$', re.I | re.M)
SIGBUS_STATUS = 135  # 128 + SIGBUS


def mapped(a, *names):
    """These workloads map a file of the mount. A page of it that the server does not
    give is a SIGBUS, not an error number: the workload dies without a RESULT, and
    guestgate.sh notes its status."""
    why = a.obj('attempt.json').get('why')
    for name in names:
        a.ran(name, why != '%s gave no result (rc %d)' % (name, SIGBUS_STATUS), '%s ended by SIGBUS: a page of a mapped file was not read or written' % name)


def g5(a):
    a.part(mapped, a, 'mmap')
    r = workload(a, 'mmap', 'mmap')
    ms = r.get('msync_ms')
    if not isinstance(ms, list) or len(ms) != MMAP_ROUNDS:
        raise Gap('mmap: not %d msync times' % MMAP_ROUNDS)
    times = [number({'msync': v}, 'msync', 0.01, 10**7, 'mmap') for v in ms]
    a.facts['msync_ms'] = times
    a.rule(max(times) <= a.limits['MSYNC_LIMIT_MS'], 'msync of 4 MiB took %s ms, limit %s' % (max(times), a.limits['MSYNC_LIMIT_MS']))


def g6(a):
    # The first process is a fork: its error is a RESULT more, which result()
    # would only call a damaged log.
    errors = re.findall(r'^RESULT .*"error": "([^"]+)"', a.text('locks.out'), re.M)
    if errors:
        a.ran('locks', False, 'locks failed: %s' % ' '.join(errors))
        return
    r = a.result('locks', 'locks')
    c = r.get('conflicts')
    if not isinstance(c, dict) or set(c) != {'flock', 'fcntl'} or not all(isinstance(v, bool) for v in c.values()):
        raise Gap('locks: not both kinds were tried')
    a.ran('locks', r['ok'] and all(c.values()), 'a second process got a lock that was held: %s' % c)


def g7(a):
    text = a.text('pods.out')
    lines = text.splitlines()
    labels = {}
    failed = [l for l in lines if re.match('POD [ab] FAIL', l)]
    broken = SERVER_IO.findall(text)
    a.ran('pods', not broken, 'pods: %s' % ' '.join(broken[:1]))
    for l in failed:
        # A pod that waited in vain shows nothing if podman never started the other.
        alone = re.search('nothing from ([ab]) after', l)
        if alone and not re.search(r'^(POD|PROGRESS pods-)%s%s ' % (' ?', alone[1]), text, re.M):
            a.need(False, 'pod %s was not started: %s' % (alone[1], l))
        else:
            a.ran('pods', False, 'pods: %s' % l)
    if failed or broken:
        return
    # Both pods share one client cache: without a WRITE the server saw nothing of them.
    a.part(lambda: a.need(op_calls(a, 'pods')[0]['WRITE'] > 0, 'pods: no WRITE call: the server was not asked'))
    for pod in ('a', 'b'):
        rounds = re.findall(r'^PROGRESS pods-%s (\d+) round ok [0-9.]+$' % pod, text, re.M)
        done = re.findall(r'^POD %s DONE rounds=(\d+) label=(\S+)$' % pod, text, re.M)
        if len(done) != 1 or int(done[0][0]) != POD_ROUNDS or rounds != [str(i) for i in range(1, POD_ROUNDS + 1)]:
            raise Gap('pod %s did not finish %d rounds' % (pod, POD_ROUNDS))
        labels[pod] = done[0][1]
    for pod, label in labels.items():
        if not re.fullmatch(r'\w+:\w+:container_t:s0:c\d+,c\d+', label):
            raise Gap('pod %s ran as %s, not confined as container_t with its own categories' % (pod, label))
    a.need(labels['a'] != labels['b'], 'both pods had the same SELinux label')
    m = re.findall(r'^AVC count=(\d+) rc=(\d+) control=(\d)$', a.text('avc.txt'), re.M)
    if len(m) != 1 or m[0][1] != '0':
        raise Gap('the audit log was not read')
    # No denial counts only if the same search finds what we know is there.
    a.need(m[0][2] == '2', 'the audit log has %s of our 2 records from before and after the pods: no positive control' % m[0][2])
    a.rule(m[0][0] == '0', '%s SELinux denials' % m[0][0])


def check_wait(a, stop):
    """Gate G8's umount rule on nodemount's durable record (not its log)."""
    r = a.obj('record.json')
    if r.get('format') != 1 or r.get('source') != SERVER + ':/':
        raise Gap('record.json is no format 1 record of this server')
    volume, stage = 'g8-' + a.case, int(a.name.rsplit('-', 1)[1])
    who = r.get('id') if isinstance(r.get('id'), dict) else {}
    if (who.get('volume'), who.get('stage')) != (volume, stage) or not str(r.get('target')).endswith('/hfs-nfs7-%s/nm/%s/mnt' % (a.run, volume)):
        raise Gap('record.json is of another attempt (%s, %s)' % (who, r.get('target')))
    waits = r.get('waits')
    if not isinstance(waits, list) or len(waits) != 1 or not isinstance(waits[0], dict):
        raise Gap('record.json holds %s waits, not one' % (len(waits) if isinstance(waits, list) else 'no'))
    w = waits[0]
    for key in ('overrun', 'overrun_unproven', 'upper_bound', 'starting', 'unreported'):
        if not isinstance(w.get(key, False), bool):
            raise Gap('record.json: %s is no truth value' % key)
    if w.get('server_stop') != stop or w.get('window') is not True:
        raise Gap('the wait is not after a %s stop with a new authority' % stop)
    attempts = number(w, 'attempts', 0, 20, 'wait', whole=True)
    unconfirmed = number({'n': w.get('unconfirmed_attempts', 0)}, 'n', 0, 1000, 'wait', whole=True)
    done = number({'n': w.get('done_ns', 0)}, 'n', 0, 3600 * 10**9, 'wait', whole=True)
    gave_up = number({'n': w.get('gave_up_ns', 0)}, 'n', 0, 3600 * 10**9, 'wait', whole=True)
    a.facts.update(attempts=attempts, done_s=round(done / 1e9, 3), gone_s=round((w.get('gone_ns') or 0) / 1e9, 3), outcome=w.get('outcome'))
    # A retry after a clean stop is on record: that is a failure, whatever else is open.
    a.rule(not w.get('defect'), 'umount needed a retry after a clean stop')
    if stop == 'clean':
        a.rule(attempts <= 1 and not gave_up, 'after a clean stop the first umount did not work (%d attempts)' % attempts)
    unproven = w.get('overrun_unproven', False) or unconfirmed > 0
    a.need(not unproven, 'the 15 s rule is neither kept nor broken: overrun_unproven %s, %d unconfirmed attempts' % (w.get('overrun_unproven', False), unconfirmed))
    if not unproven:
        a.rule(not w.get('overrun', False) and done <= UMOUNT_WINDOW_NS, 'umount took more than 15 s (%.1f s)' % (done / 1e9))
        a.rule(w.get('outcome') not in ('failed', 'blocked', 'busy'), 'umount gave up: %s' % w.get('outcome'))
    a.need(attempts >= 1 and done > 0 and w.get('outcome') == 'unmounted' and r.get('phase') == 'unmounted', 'the umount did not end (%s, %s)' % (r.get('phase'), w.get('outcome')))
    a.need(isinstance(w.get('gone_ns'), int) and w['gone_ns'] >= done > 0, 'the end of the superblock is not on record')


def check_stage(a):
    """nm.txt: guestgate-mount's answers. nodemount's mount was made and ended."""
    good = set()
    for line in a.text('nm.txt').splitlines():
        if not line.startswith('{'):
            continue
        r = parse_json(line, 'nm.txt')
        if flag(r, 'ok', 'nm.txt'):
            good.add(r.get('op'))
        elif r.get('op') == 'stage':
            # ENOSPC is of its records, on the guest's own disk.
            own = a.excused or 'no space left' in str(r.get('error'))
            (a.need if own else a.rule)(False, 'nodemount could not mount: %s' % r.get('error'))
    a.need(good == {'stage', 'umount'}, 'nm.txt does not show nodemount\'s mount and its umount')


def g8(a):
    if a.case != 'open':
        a.part(check_stage, a)
        a.part(workload, a, 'root-id', 'root-id')
    a.part(check_acks, a, 'acks', 'check')
    a.part(complete_writer, a)
    if a.case == 'open':
        a.part(restarted, a)
        a.part(lambda: both_sides(a, 'acks', len(acknowledged(a, 'acks'))))
        return
    # Without a new lifetime there is nobody to answer the umount.
    if a.part(check_killed if a.case == 'killed' else restarted, a):
        a.part(check_wait, a, a.case)


def restarted(a):
    """restart.txt: exit status 0 of the old daemon, then a ready new one."""
    clean_stop(a, 'restart.txt')
    return check_ready(a, 'restart.txt')


SQLITE_IO = ('disk I/O error', 'unable to open database file')


def g9(a):
    a.part(mapped, a, 'sqlite', 'check', 'fresh')  # wal.db-shm
    w = workload(a, 'sqlite', 'sqlite')
    a.need(w.get('rows') == 500, 'sqlite did not write 500 rows')
    a.part(check_killed if a.case == 'killed' else restarted, a)
    if a.case != 'between':
        a.part(both_sides, a, 'sqlite', SQLITE_TX)
    for name in ('check', 'fresh'):  # the old mount after the restart, then a new one
        a.part(from_server, a, name, 1, 'sqlite' if name == 'check' else None)
        a.part(check_database, a, name)


def check_database(a, name):
    c = a.result(name, 'sqlite-check')
    if 'integrity' not in c and c.get('error'):
        a.ran(name, False, '%s: %s' % (name, c['error']))
        return
    # In place, and the server's own bytes, read with O_DIRECT and checked in a copy
    # on the guest's own disk. If that one is full, nothing is said of the server.
    local = c.get('local') or (c.get('direct_integrity') if c.get('direct_integrity') == 'database or disk is full' else None)
    a.need(not local, "%s: the guest's own /var/tmp: %s" % (name, local))
    for way in ('',) if local else ('', 'direct_'):
        if not isinstance(c.get(way + 'integrity'), str) or way + 'rows' not in c:
            raise Gap('%s: no integrity check (%sintegrity)' % (name, way))
        # An I/O error is no answer about the data: a stop for memory causes it too.
        tell = partial(a.ran, name) if c[way + 'integrity'] in SQLITE_IO else a.rule
        tell(c[way + 'integrity'] == 'ok', '%s: %sintegrity_check says %s' % (name, way, c[way + 'integrity']))
        tell(c[way + 'rows'] == 500, '%s: %srows %s of 500 rows' % (name, way, c[way + 'rows']))


PROBES = ('write-open-file', 'create', 'list', 'open-below', 'write-new')
REFUSALS = {'EIO', 'ESTALE'}  # what a server without authority answers


def writer_error(a):
    """The writer's error came from the loss of authority: not before it, and it is a
    refusal. Any other one is a failure of the server."""
    w = a.result('acks', 'acks')
    errors = w.get('errors') or []
    a.ran('acks', set(errors) <= REFUSALS, 'the writer ended with %s' % ' '.join(errors))
    if errors and (a.obj('attempt.json').get('planned') or {}).get('at') == 0:
        a.ran('acks', False, 'the writer ended with %s before the authority was ended' % ' '.join(errors))
    elif errors:
        a.ran('acks', number(w, 'error_at', 1, 2**40, 'time of the first error') >= action_span(a)[0], 'the first error came before the authority was gone')


def authority_ended(a):
    """No write that began after the authority was gone was acknowledged, and the
    writer's first error came after the driver ended the authority."""
    first, last = action_span(a)
    times = times_of(a, 'acks', len(acknowledged(a, 'acks')))
    error_at = number(a.result('acks', 'acks'), 'error_at', 1, 2**40, 'time of the first error')
    a.facts.update(authority_ended=[first, last], last_acknowledged=times[-1][1] if times else None, first_error=error_at)
    late = [i for i, (begin, _) in enumerate(times) if begin >= last]
    a.rule(not late, '%d writes that began after the authority was gone were acknowledged, first %s' % (len(late), late[:1]))
    a.need(times and times[0][1] <= first, 'no acknowledged write before the authority was gone')
    a.need(not times or error_at >= times[-1][1], 'the first error came before the last acknowledged write')


def g10(a):
    a.part(check_acks, a, 'acks', 'check', False)
    a.part(writer_error, a)
    a.part(authority_ended, a)
    a.part(check_below, a)
    a.part(clean_stop, a, 'dead.txt')  # the daemon whose authority had ended
    w = a.result('acks', 'acks')
    probes = w.get('probes')
    if not isinstance(probes, dict) or set(probes) != set(PROBES) or not all(isinstance(v, list) and v for v in probes.values()):
        raise Gap('acks: the dead mount was not probed with all of %s' % (PROBES,))
    for name, seen in probes.items():
        good = [s for s in seen if s == 'ok']
        a.rule(not good, '%s worked %d times without the server\'s authority' % (name, len(good)))
        a.ran('acks', set(seen) <= {'ok'} | REFUSALS, '%s ended with %s' % (name, sorted(set(seen))))
    a.need(w.get('errors') == ['EIO'], 'the writer ended with %s, not EIO' % w.get('errors'))
    c = a.result('check', 'acks-check')
    if 'probe_files' not in c:  # check_acks names its error
        raise Gap('check: the files of the probes were not looked for')
    a.rule(c['probe_files'] == [], 'files of the probes are in the volume: %s' % c['probe_files'])


def check_below(a):
    """below.txt: the directory under the mount point, before and after."""
    text = a.text('below.txt')
    m = re.findall(r'^BELOW (before|after) names=(\S*) sha=([0-9a-f]{64})$', text, re.M)
    if [x[0] for x in m] != ['before', 'after'] or m[0][1] != 'BELOW-MARKER':
        raise Gap('the directory below the mount point was not read before and after')
    a.rule(m[0][1:] == m[1][1:], 'the directory below the mount point changed: %s' % (m[1][1],))


GATES = {'G1': g1, 'G2': g2, 'G3': g3, 'G4': g4, 'G5': g5, 'G6': g6, 'G7': g7, 'G8': g8, 'G9': g9, 'G10': g10}


def judge(root, gate, name, limits, run):
    a = Attempt(root, gate, name, limits, run)
    for fn in (check_sums, check_frame, check_starts, check_ended, check_mounts, check_facts, check_kernel_log, check_umounts, check_superblock, check_last_stop, GATES[gate], dead_man):
        a.part(fn, a)
    return a


# --- a case, a gate, a run --------------------------------------------------------------

def attempts_of(root, gate, case):
    """The numbers of the attempts of a case, and whether they are 1..n."""
    d = Path(root) / gate
    seen = sorted(int(m[1]) for p in (d.iterdir() if d.is_dir() else ()) for m in [re.fullmatch(re.escape(case) + r'-(\d{2})', p.name)] if m)
    return seen, seen == list(range(1, len(seen) + 1))


def recorded(root, gate):
    """guestgate.sh's journal: ([names whose attempt was begun], {name: [status
    of each end]}), in its order. A line that cannot be read counts as a name."""
    try:
        lines = (Path(root) / 'journal').read_text().splitlines()
    except (OSError, UnicodeDecodeError):
        return [], {}
    begun, ended = [], {}
    for line in lines:
        m = re.fullmatch(r'\S+ (intent|result) attempt (G\d+)/(\S+)(?: rc=(\d+))?', line)
        if not m:
            if re.search(r' (intent|result) attempt\b', line):
                begun.append(line)
        elif m[2] == gate and m[1] == 'intent':
            begun.append(m[3])
        elif m[2] == gate:
            ended.setdefault(m[3], []).append(m[4])
    return begun, ended


def one_to_one(root, gate, case, judged):
    """Why the journal and the attempt directories of a case differ, or None:
    each was begun once, in this order, and each that passed ended once."""
    begun, ended = recorded(root, gate)
    begun, there = [n for n in begun if n.rsplit('-', 1)[0] == case], [a.name for a in judged]
    if begun != there:
        return 'the journal has the attempts %s, the evidence %s' % (begun, there)
    for a in judged:
        if a.verdict() == PASS and ended.get(a.name) != ['0']:
            return 'the journal has the end of %s as %s, not once with status 0' % (a.name, ended.get(a.name))
    return None


def judge_case(root, gate, case, runs, repeats, limits, run):
    seen, whole = attempts_of(root, gate, case)
    judged = [judge(root, gate, '%s-%02d' % (case, n), limits, run) for n in seen]
    differ = one_to_one(root, gate, case, judged)
    count = {v: sum(1 for a in judged if a.verdict() == v) for v in (PASS, FAIL, INCONCLUSIVE)}
    out = {'case': case, 'needed': runs, 'repeats': repeats, 'passed': count[PASS], 'failed': count[FAIL], 'inconclusive': count[INCONCLUSIVE],
           'stopped_for_memory': [a.name for a in judged if a.memory], 'attempts': [a.as_dict() for a in judged], 'open': False}
    if count[FAIL]:
        out['verdict'] = FAIL
    elif not whole:
        out['verdict'], out['why'] = INCONCLUSIVE, 'an attempt is missing: %s' % seen
    elif differ:
        out['verdict'], out['why'] = INCONCLUSIVE, differ
    elif count[INCONCLUSIVE] > repeats:
        out['verdict'], out['why'] = INCONCLUSIVE, 'more than %d inconclusive attempts' % repeats
    elif count[PASS] >= runs:
        out['verdict'] = PASS
    else:
        out['verdict'], out['why'], out['open'] = INCONCLUSIVE, '%d of %d passing attempts' % (count[PASS], runs), True
    return out


def load_plan(root, gate=None):
    """The run and its values, from the plan whose hash was reviewed."""
    try:
        data = (Path(root) / 'plan.json').read_bytes()
        plan = parse_json(data.decode('utf-8'), 'plan.json')
    except (OSError, UnicodeDecodeError):
        raise Gap('plan.json is missing or cannot be read')
    try:
        want = (Path(root) / 'plan.sha256').read_text().strip()
    except (OSError, UnicodeDecodeError):
        raise Gap('plan.sha256 is missing or cannot be read')
    if hashlib.sha256(data).hexdigest() != want:
        raise Gap('plan.json is not the plan of plan.sha256')
    problems, limits = check_placeholders(plan.get('placeholders'))
    if problems or not isinstance(plan.get('run'), str):
        raise Gap('plan.json does not hold the run and its values: %s' % '; '.join(problems))
    if gate in (None, 'G4'):
        artifacts = plan.get('artifacts')
        if not isinstance(artifacts, dict) or artifacts.get('homelabfs') != limits['HOMELABFS_SHA256']:
            raise Gap('plan.json: missing homelabfs artifact or digest differs from the reviewed build')
    return plan['run'], limits


def judge_gate(root, gate, run, limits):
    cases = [judge_case(root, gate, c, n, r, limits, run) for c, n, r in TABLE[gate]]
    verdicts = [c['verdict'] for c in cases]
    known = {c for c, _, _ in TABLE[gate]}
    named = lambda n: bool(re.fullmatch(r'\w+-\d{2}', n)) and n[:-3] in known
    d = Path(root) / gate
    strange = sorted({p.name for p in (d.iterdir() if d.is_dir() else ()) if not named(p.name)} |
                     {'journal: ' + n for n in recorded(root, gate)[0] if not named(n)})
    verdict = FAIL if FAIL in verdicts else PASS if set(verdicts) == {PASS} and not strange else INCONCLUSIVE
    return {'gate': gate, 'verdict': verdict, 'cases': cases, 'unknown_entries': strange}


def next_step(root, gate, run, limits):
    """RUN CASE NN for the next attempt, or DONE VERDICT."""
    g = judge_gate(root, gate, run, limits)
    if g['verdict'] == FAIL or g['unknown_entries']:
        return 'DONE %s' % g['verdict']
    for c in g['cases']:
        if c['verdict'] == INCONCLUSIVE and not c['open']:
            return 'DONE INCONCLUSIVE'
        if c['open']:
            return 'RUN %s %02d' % (c['case'], len(c['attempts']) + 1)
    return 'DONE %s' % g['verdict']


# --- the placeholders ---------------------------------------------------------------------

HEX64 = r'[0-9a-f]{64}'
# name -> (kind, rule). The r8 window, a look at Rocky after it, or the review of
# the gate's build has them.
PLACEHOLDERS = {
    'R8_RUN': ('text', r'nfs7-\d{8}-r\d{1,3}'),
    'R8_W9': ('text', r'passed'),
    'KERNEL': ('text', r'5\.14\.0-[0-9.]+\.el9[_0-9]*\.x86_64'),
    'PROFILE': ('text', r'p2'),
    'HOMELABFS_COMMIT': ('text', r'[0-9a-f]{40}'),
    'HOMELABFS_SHA256': ('text', HEX64),
    'MSYNC_LIMIT_MS': ('number', (1, 60000)),
    'OP_SLOWEST_MS': ('number', (1, 500)),
    'G7_IMAGE': ('text', HEX64),
}


def check_placeholders(entries):
    """(problems, {name: value}) of a list of {name, value, from}."""
    problems, values = [], {}
    if not isinstance(entries, list):
        return ['no list of placeholders'], {}
    for e in entries:
        name = e.get('name') if isinstance(e, dict) else None
        if name not in PLACEHOLDERS or name in values:
            problems.append('unknown or repeated placeholder %r' % name)
            continue
        kind, rule = PLACEHOLDERS[name]
        v = values[name] = e.get('value')
        if v is None:
            problems.append('%s is not set (%s)' % (name, e.get('from', '?')))
        elif kind == 'text' and not (isinstance(v, str) and re.fullmatch(rule, v)):
            problems.append('%s = %r does not match %s' % (name, v, rule))
        elif kind == 'number' and (isinstance(v, bool) or not isinstance(v, (int, float)) or not rule[0] <= v <= rule[1]):
            problems.append('%s = %r is not in %s to %s' % (name, v, *rule))
    problems += ['%s is missing' % n for n in PLACEHOLDERS if n not in values]
    return problems, values


def read_placeholders(path):
    try:
        return check_placeholders(parse_json(Path(path).read_text(), path).get('placeholders'))
    except (OSError, UnicodeDecodeError) as e:
        return ['%s cannot be read (%s)' % (path, e)], {}
    except Gap as e:
        return [str(e)], {}


# --- command line ------------------------------------------------------------------------------

def show(g, out):
    out.write('%s %s\n' % (g['gate'], g['verdict']))
    for c in g['cases']:
        out.write('  %s %s: %d of %d passed, %d failed, %d inconclusive (at most %d)%s\n' % (
            c['case'], c['verdict'], c['passed'], c['needed'], c['failed'], c['inconclusive'], c['repeats'], '; ' + c['why'] if 'why' in c else ''))
        if c['stopped_for_memory']:  # no finding by decision, but whoever reads a PASS must see it
            out.write('    stopped for memory: %s\n' % ' '.join(c['stopped_for_memory']))
        for a in c['attempts']:
            for kind, items in (('FAIL', a['violations']), ('INCONCLUSIVE', a['gaps'])):
                for text in items:
                    out.write('    %s %s: %s\n' % (a['attempt'], kind, text))
    for name in g['unknown_entries']:
        out.write('  unknown entry: %s\n' % name)


def c_evaluate(a, out):
    try:
        run, limits = load_plan(a.evidence, a.gate)
    except Gap as e:
        out.write('INCONCLUSIVE: %s\n' % e)
        return EXIT[INCONCLUSIVE]
    gates = [judge_gate(a.evidence, g, run, limits) for g in ([a.gate] if a.gate else TABLE)]
    if a.json:
        out.write(json.dumps({'run': run, 'limits': limits, 'gates': gates}, indent=1, sort_keys=True) + '\n')
    else:
        for g in gates:
            show(g, out)
    verdicts = {g['verdict'] for g in gates}
    return EXIT[FAIL if FAIL in verdicts else PASS if verdicts == {PASS} else INCONCLUSIVE]


def c_next(a, out):
    try:
        run, limits = load_plan(a.evidence, a.gate)
    except Gap as e:
        out.write('INCONCLUSIVE: %s\n' % e)
        return EXIT[INCONCLUSIVE]
    out.write(next_step(a.evidence, a.gate, run, limits) + '\n')
    return 0


def c_attempt(a, out):
    try:
        run, limits = load_plan(a.evidence, a.gate)
    except Gap as e:
        out.write('INCONCLUSIVE: %s\n' % e)
        return EXIT[INCONCLUSIVE]
    j = judge(a.evidence, a.gate, a.name, limits, run)
    out.write(json.dumps(j.as_dict(), sort_keys=True) + '\n')
    return EXIT[j.verdict()]


def c_placeholders(a, out):
    problems, values = read_placeholders(a.file)
    for p in problems:
        out.write('PLACEHOLDER %s\n' % p)
    if not problems:
        out.write('all %d placeholders are set\n' % len(values))
    return 1 if problems else 0


def c_limits(a, out):
    problems, values = read_placeholders(a.file)
    if problems:
        return c_placeholders(a, out)
    out.write(json.dumps(values, sort_keys=True) + '\n')
    return 0


def c_table(_, out):
    for gate, cases in TABLE.items():
        for case in cases:
            out.write('%s %s %d %d\n' % ((gate,) + case))
    return 0


def main(argv=None, out=sys.stdout):
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = p.add_subparsers(dest='command', required=True)
    e = sub.add_parser('evaluate')
    e.add_argument('evidence')
    e.add_argument('--gate', choices=TABLE)
    e.add_argument('--json', action='store_true')
    e.set_defaults(fn=c_evaluate)
    n = sub.add_parser('next')
    n.add_argument('evidence')
    n.add_argument('gate', choices=TABLE)
    n.set_defaults(fn=c_next)
    t = sub.add_parser('attempt')
    t.add_argument('evidence')
    t.add_argument('gate', choices=TABLE)
    t.add_argument('name')
    t.set_defaults(fn=c_attempt)
    for name, fn in (('placeholders', c_placeholders), ('limits', c_limits)):
        q = sub.add_parser(name)
        q.add_argument('file')
        q.set_defaults(fn=fn)
    sub.add_parser('table').set_defaults(fn=c_table)
    a = p.parse_args(argv)
    return a.fn(a, out)


if __name__ == '__main__':
    sys.exit(main())
