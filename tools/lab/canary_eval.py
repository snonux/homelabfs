#!/usr/bin/env python3
"""canary_eval.py (task uk5, CN6): the evidence of a canary run and its verdict.

docs/design/Canary-plan.md, step 6 "Evidence"; the form of every file is in
docs/design/Canary-plan/03-evidence.md. It reads the files of one evidence directory and
nothing else: no host, no clock, no network. The same files give the same
output, byte for byte, on any machine.

    canary_eval.py evaluate EVIDENCE [--json]   the verdict
    canary_eval.py files                        what a run must hold, and who writes it
    canary_eval.py sums EVIDENCE                write SHA256SUMS, once, when the run has ended

Verdicts, for a part and for the run:
  FAIL          a whole file shows that an acknowledged entry or file was lost
                or changed, that a limit of the plan was broken, or that a
                planned failure was not survived; whatever else is missing.
  INCONCLUSIVE  nothing of that kind is shown, but something needed for a pass
                is missing, cut, changed, unknown or not good. A file that is
                not the one SHA256SUMS names is not read at all: what it says
                is not known. So damage can turn a FAIL into INCONCLUSIVE, and
                nothing into PASS.
  PASS          every file is there and whole, and every value is good.

Exit status: 0 PASS, 1 FAIL, 3 INCONCLUSIVE, 2 usage.
"""
import argparse
import calendar
import hashlib
import importlib.util
import json
import os
import re
import sys
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import canary_smoke as smoke  # noqa: E402

_spec = importlib.util.spec_from_file_location('canary_client', HERE / 'canary-client.py')
cc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(cc)

PASS, FAIL, INCONCLUSIVE = 'PASS', 'FAIL', 'INCONCLUSIVE'
EXIT = {PASS: 0, FAIL: 1, INCONCLUSIVE: 3}
MIB = 1 << 20
RSS_LIMIT = 512 * MIB
RSS_RISE = 32 * MIB            # the last full hour's mean over the second hour's: more is "rising"
DATASET_LIMIT = 2560 * MIB     # 2.5 GiB of 4
OPERATIONS = 16384
LOGICAL = 64 * MIB
MINUTE_GAP = 180               # seconds between two of the watcher's lines
ROUND_WAIT = 60                # seconds for one round outside a planned failure
BETWEEN_FAILURES = 900         # seconds of good watching between two
RESUMED = 120                  # seconds until writes go on after F1 and F2
SKIPPED_PART = 10              # more skipped rounds than one for 10 that ran: the pace was not kept
RUN = re.compile(r'canary-\d{8}-r\d+')
ISO = r'\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ'
STEPS = ('check', 'prepare', 'smoke-before', 'restart', 'smoke-after', 'watch', 'F1', 'F2', 'F3',
         'stop-workload', 'remount', 'final-check', 'cleanup')
PLANNED = ('F1', 'F2', 'F3')
STATE_KEYS = ('datasets', 'listeners', 'pf_rules', 'vms')
MINUTE_KEYS = ('at', 'dataset_used_bytes', 'heartbeat', 'history_operations', 'rss_bytes', 'serving', 'swap_bytes')
FACTS = {  # what CN8 records of each planned failure: key -> (its type, the rule a value must keep)
    'F1': {'daemon_status': (int, lambda v: v == 137), 'daemons_ended': (int, lambda v: v == 1),
           'ready_seconds': (int, lambda v: v <= 100), 'writes_resumed_seconds': (int, lambda v: v <= RESUMED)},
    'F2': {'link_down_seconds': (int, lambda v: 55 <= v <= 90), 'link_up': (bool, lambda v: v), 'daemon_restarted': (bool, lambda v: not v),
           'io_errors': (int, lambda v: v == 0), 'writes_resumed_seconds': (int, lambda v: v <= RESUMED)},
    'F3': {'pin_clear': (bool, lambda v: v), 'same_kernel': (bool, lambda v: v), 'mounted': (bool, lambda v: v)},
}
# name, written by, how it is judged. NN counts the workload's lifetimes from 01.
FILES = (
    ('SHA256SUMS', 'CN6', 'names every other file but README.md, with its SHA-256'),
    ('plan.json', 'CN5', 'run, binary_sha256, min_rounds, artifacts'),
    ('plan.sha256', 'CN5', 'the SHA-256 of plan.json'),
    ('reviewed/NAME', 'CN5', 'the reviewed copy of every artifact of the plan, with the plan\'s hash'),
    ('nfs-status.json', 'CN5', 'serving, the plan\'s binary, 64 MiB'),
    ('journal', 'CN5', 'intent and result rc=0 of every step, in order'),
    ('driver.log', 'CN5', 'kept; not judged'),
    ('state-before.json', 'CN5', 'vms, datasets, listeners, pf_rules as `check` read them'),
    ('state-after.json', 'CN5', 'the same lists after `cleanup`: equal'),
    ('smoke/NAME.out', 'CN5', 'the nine outputs of canary_smoke.py\'s list'),
    ('smoke/use.json', 'CN5', 'before, after: the history\'s operations around the smoke'),
    ('workload/acks.log', 'CN4', 'the log of acknowledged writes; its seed is the run\'s name'),
    ('workload/acks.log.run', 'CN4', 'the run\'s identity, as in the log\'s first line'),
    ('workload/paced-NN.out', 'CN5', 'the output of every lifetime of the workload'),
    ('workload/check-final.out', 'CN5', 'the last check, on a fresh mount: pass, direct, all rounds'),
    ('watcher/minutes.jsonl', 'CN7', 'a line a minute, no gap over 3 min, the limits, an end line'),
    ('failures/Fn.json', 'CN8', 'F1, F2, F3: ok, began, ended, facts'),
    ('failures/Fn-check.out', 'CN8', 'a check of the workload\'s log after each: pass'),
    ('client/kernel.log', 'CN5', 'the guest\'s kernel log with times; "not responding" only in a planned failure; ends with END'),
    ('metrics.prom', 'CN7', 'kept; not judged'),
    ('daemon.log', 'CN5', 'kept; not judged'),
)
UNLISTED = ('SHA256SUMS', 'README.md')  # the report is written from the verdict


class Gap(Exception):
    """Something needed for a pass is missing, cut, changed or unknown."""


class Part:
    """The findings of one part of the evidence."""

    def __init__(self):
        self.fails, self.gaps = [], []

    def fail(self, what):
        self.fails.append(what)

    def gap(self, what):
        self.gaps.append(what)

    def verdict(self):
        return FAIL if self.fails else INCONCLUSIVE if self.gaps else PASS


def seconds(text, what):
    """Seconds since 1970 of a time as the journal writes it."""
    if not isinstance(text, str) or not re.fullmatch(ISO, text):
        raise Gap('%s: %r is no time' % (what, text))
    try:
        return calendar.timegm(time.strptime(text, '%Y-%m-%dT%H:%M:%SZ'))
    except ValueError:
        raise Gap('%s: %r is no time' % (what, text))


def whole_number(v):
    return type(v) is int and v >= 0


class Evidence:
    """The files of one run. Every list is read anew from the directory's name."""

    def __init__(self, root):
        self.root = Path(root)
        self._journal = None
        self.sealed = {}  # name -> hash, once SHA256SUMS was read whole
        try:
            self.sealed = read_sums(self)
        except Gap:
            pass  # told by the part `files`

    def names(self):
        """Every file below the root, as sorted relative names; a link is named with '@'."""
        out = []
        for top, dirs, files in os.walk(self.root):
            dirs.sort()
            for name in files + [d for d in dirs if (Path(top) / d).is_symlink()]:
                p = Path(top) / name
                out.append(p.relative_to(self.root).as_posix() + ('@' if p.is_symlink() or not p.is_file() else ''))
        return sorted(out)

    def raw(self, name):
        p = self.root / name
        try:
            if p.is_symlink() or not p.is_file():
                raise Gap('%s is missing' % name)
            return p.read_bytes()
        except OSError as e:
            raise Gap('%s cannot be read: %s' % (name, e.strerror))

    def data(self, name):
        """The bytes of a file, if it is the one SHA256SUMS names."""
        data = self.raw(name)
        if name in self.sealed and hashlib.sha256(data).hexdigest() != self.sealed[name]:
            raise Gap('%s was cut or changed after the run ended' % name)
        return data

    def text(self, name):
        try:
            return self.data(name).decode('utf-8')
        except UnicodeDecodeError:
            raise Gap('%s is no text' % name)

    def lines(self, name):
        """The lines of a file whose last line is whole."""
        text = self.text(name)
        if not text.endswith('\n'):
            raise Gap('%s is cut: its last line has no end' % name)
        return text.splitlines()

    def json(self, name, text=None):
        if text is None:
            text = self.text(name)
            if not text.endswith('\n'):
                raise Gap('%s is cut: its last line has no end' % name)
        try:
            value = json.loads(text, parse_constant=lambda c: None)
        except ValueError:
            raise Gap('%s is no JSON: cut or changed' % name)
        if not isinstance(value, dict):
            raise Gap('%s is no JSON object' % name)
        return value

    def result(self, name, workload):
        """The one RESULT of a workload's output."""
        r = smoke.result_of(self.text(name))
        if r is None:
            raise Gap('%s has not exactly one RESULT line at its end' % name)
        if r.get('workload') != workload:
            raise Gap('%s is the output of %r, not of %s' % (name, r.get('workload'), workload))
        return r

    def journal(self):
        """{step: (intent, result)} in seconds; checked by the part `journal`."""
        if self._journal is None:
            self._journal = read_journal(self)
        return self._journal

    def windows(self):
        """The times of the planned failures: there the server may be away."""
        times = self.journal()
        # one without its result is taken as short as can be: nothing is excused by it
        return [(times[f][0], times[f][0] if times[f][1] is None else times[f][1]) for f in PLANNED if f in times]


def inside(windows, begin, end=None):
    end = begin if end is None else end
    return any(begin <= w[1] and end >= w[0] for w in windows)


def outside(windows, begin, end):
    """The seconds from begin to end that no planned failure covers."""
    return end - begin - sum(max(0, min(end, w[1]) - max(begin, w[0])) for w in windows)


# --- the parts ------------------------------------------------------------------------------

def read_sums(ev):
    listed = {}
    text = ev.raw('SHA256SUMS').decode('utf-8', 'replace')
    if not text.endswith('\n'):
        raise Gap('SHA256SUMS is cut: its last line has no end')
    for line in text.splitlines():
        m = re.fullmatch(r'([0-9a-f]{64})  ([A-Za-z0-9._/-]+)', line)
        if not m or m[2] in listed or m[2] in UNLISTED:
            raise Gap('SHA256SUMS is damaged: %r' % line[:100])
        listed[m[2]] = m[1]
    return listed


def part_sums(ev, c):
    listed = read_sums(ev)
    there = [n for n in ev.names() if n not in UNLISTED]
    for name in sorted(set(there) ^ set(listed)):
        if name.endswith('@'):
            c.gap('%s is no plain file' % name[:-1])
        else:
            c.gap('%s is %s' % (name, 'missing' if name in listed else 'not in SHA256SUMS'))
    for name in sorted(set(there) & set(listed)):
        data = ev.raw(name)
        if hashlib.sha256(data).hexdigest() != listed[name]:
            c.gap('%s was cut or changed after the run ended' % name)
        if name.endswith('.bin') or b'PRIVATE KEY' in data:
            c.gap('%s is a binary or looks like a key: it does not belong into the evidence' % name)


def part_plan(ev, c):
    raw = ev.data('plan.json')
    if ev.text('plan.sha256') != '%s  plan.json\n' % hashlib.sha256(raw).hexdigest():
        c.gap('plan.sha256 is not the hash of plan.json')
    plan = ev.json('plan.json')
    if not isinstance(plan.get('run'), str) or not RUN.fullmatch(plan['run']):
        c.gap('plan.json: run is no canary-YYYYMMDD-rN')
    if not whole_number(plan.get('min_rounds')) or not 1 <= plan['min_rounds'] <= cc.MAX_ROUNDS:
        c.gap('plan.json: min_rounds is no number from 1 to %d' % cc.MAX_ROUNDS)
    artifacts = plan.get('artifacts')
    if not isinstance(artifacts, dict) or not artifacts:
        raise Gap('plan.json names no artifacts')
    for name in sorted(artifacts):
        try:
            if not re.fullmatch(r'[A-Za-z0-9._-]+', name) or hashlib.sha256(ev.data('reviewed/' + name)).hexdigest() != artifacts[name]:
                c.gap('reviewed/%s is not the artifact of the plan' % name)
        except Gap as e:
            c.gap(str(e))
    status = ev.json('nfs-status.json')
    if status.get('binary_sha256') != plan.get('binary_sha256') or not re.fullmatch('[0-9a-f]{64}', str(plan.get('binary_sha256'))):
        c.fail('nfs-status.json: the daemon ran binary %s, the plan has %s' % (status.get('binary_sha256'), plan.get('binary_sha256')))
    if status.get('serving') is not True or status.get('logical_bytes') != LOGICAL:
        c.gap('nfs-status.json: not serving %d bytes' % LOGICAL)


def read_journal(ev):
    """{step: (intent, result, rc)}; a result comes right after its own intent."""
    times, last = {}, None
    for line in ev.lines('journal'):
        m = re.fullmatch(r'(%s) (intent|result) (\S+?)(?: rc=(\d+))?' % ISO, line)
        if not m or (m[2] == 'result') != (m[4] is not None):
            raise Gap('journal: a line that cannot be read: %r' % line[:100])
        at, step = seconds(m[1], 'journal'), m[3]
        if last and at < last[0]:
            raise Gap('journal: the time goes back at %s %s' % (m[2], step))
        if m[2] == 'intent':
            if step in times:
                raise Gap('journal: step %s twice' % step)
            times[step] = (at, None, None)
        elif not last or last[1:] != ('intent', step):
            raise Gap('journal: a result of %s without its intent right before it' % step)
        else:
            times[step] = (times[step][0], at, m[4])
        last = (at, m[2], step)
    return times


def part_journal(ev, c):
    times = ev.journal()
    if list(times) != list(STEPS[:len(times)]):
        c.gap('journal: the steps are %s, not %s in this order' % (' '.join(times), ' '.join(STEPS)))
    for step in STEPS:
        if step not in times:
            c.gap('journal: step %s is missing' % step)
        elif times[step][1] is None:
            c.gap('journal: step %s has no result' % step)
        elif times[step][2] != '0':
            c.gap('journal: step %s ended with rc=%s' % (step, times[step][2]))


def part_state(ev, c):
    before, after = ev.json('state-before.json'), ev.json('state-after.json')
    for name, state in (('state-before.json', before), ('state-after.json', after)):
        if sorted(state) != list(STATE_KEYS) or not all(isinstance(state[k], list) for k in STATE_KEYS):
            raise Gap('%s has not exactly the lists %s' % (name, ', '.join(STATE_KEYS)))
    for key in STATE_KEYS:
        if before[key] != after[key]:
            c.gap('%s after the cleanup are not as before the run' % key)


def part_smoke(ev, c):
    outputs = {}
    for e in smoke.entries():
        try:
            outputs[e['name']] = ev.text('smoke/%s.out' % e['name'])
        except Gap:
            outputs[e['name']] = None
    try:
        use = ev.json('smoke/use.json')
    except Gap as e:
        use = {}
        c.gap(str(e))
    before, after = (use.get(k) if whole_number(use.get(k)) else None for k in ('before', 'after'))
    v = smoke.evaluate(outputs, before, after)
    for name in sorted(v['workloads']):
        row = v['workloads'][name]
        if row['verdict'] != 'pass':
            (c.fail if row['verdict'] == 'fail' else c.gap)('smoke %s: %s' % (name, row['why']))


def of_the_log(failure):
    """A failure that the workload's check tells of its log, not of the volume: damaged evidence."""
    earlier = 'outside log: an earlier check failed: '
    while failure.startswith(earlier):
        failure = failure[len(earlier):]
    return failure.startswith('outside log: ') and 'read back with other bytes' not in failure


def told(c, name, r):
    """Take what a RESULT of the workload or its check says; True for a whole pass."""
    failures = r.get('failures') if isinstance(r.get('failures'), list) else []
    for f in failures:
        (c.gap if of_the_log(str(f)) else c.fail)('%s: %s' % (name, f))
    if r.get('verdict') == 'fail' and not failures:
        c.fail('%s: the verdict is fail%s' % (name, ', %s was read back with other bytes' % r['bad'] if 'bad' in r else ''))
    if r.get('verdict') != 'pass' or r.get('ok') is not True:
        unknown = r.get('unknown') if isinstance(r.get('unknown'), list) and r.get('unknown') else [r.get('error') or r.get('refused') or 'no pass']
        c.gap('%s: %s' % (name, '; '.join(str(u) for u in unknown)))
    elif r.get('direct') is not True:
        c.gap('%s: not read with O_DIRECT' % name)
    else:
        return True
    return False


def log_facts(ev, c, seed):
    """(rounds, lifetimes, round times) of the log of acknowledged writes."""
    lines = ev.lines('workload/acks.log')
    text = '\n'.join(lines) + '\n'
    rounds, bad, torn = cc.read_rounds(text, seed)
    for b in bad:
        (c.gap if of_the_log(b) else c.fail)('workload/acks.log: %s' % b[len('outside log: '):])
    if torn:
        c.gap('workload/acks.log has %d torn line(s) between two rounds: what was said there is not known' % torn)
    if ev.text('workload/acks.log.run') != '%s\n' % cc.ident_of(text):
        c.gap('workload/acks.log.run is not the identity of the log')
    fields = [(cc.unseal(line) or '').split() for line in lines]
    if not fields or fields[-1][:1] != ['STOP']:
        c.gap('workload/acks.log does not end with the STOP of a lifetime: cut, or the workload did not end')
    spans = {}
    for f in fields:
        try:
            if f[:1] == ['INTENT']:
                spans[int(f[1])] = [float(f[4]), None]
            elif f[:1] == ['END'] and int(f[1]) in spans:
                spans[int(f[1])][1] = float(f[2])
        except (IndexError, ValueError):
            c.gap('workload/acks.log: a round without its times')
    return rounds, sum(f[:1] == ['START'] for f in fields), spans


def lifetimes_told(ev, c, outs, rounds):
    """Every lifetime's RESULT counts, not only the last check: one fail decides. A lifetime
    that skipped its rounds can pass by itself; here the skipped ones are counted."""
    skipped, last = 0, None
    for name in outs:
        try:
            last = ev.result(name, 'paced')
            if told(c, name, last):
                if not whole_number(last.get('skipped_rounds')):
                    raise Gap('%s does not say how many rounds it skipped' % name)
                skipped += last['skipped_rounds']
        except Gap as e:
            last = None
            c.gap(str(e))
    if rounds is None:
        return
    if last is not None and last.get('rounds') != len(rounds):
        c.gap('%s saw %s rounds at its end, the log has %d' % (outs[-1], last.get('rounds'), len(rounds)))
    if skipped * SKIPPED_PART > len(rounds):
        c.gap('%d rounds were skipped and %d run: more than one in %d' % (skipped, len(rounds), SKIPPED_PART))


def part_workload(ev, c):
    """What is missing here never hides what another file tells: every output is read."""
    try:
        plan = ev.json('plan.json')
    except Gap as e:
        plan = {}
        c.gap(str(e))
    try:
        rounds, lifetimes, spans = log_facts(ev, c, str(plan.get('run')))
    except Gap as e:
        rounds, lifetimes, spans = None, None, {}
        c.gap(str(e))
    outs = [n for n in ev.names() if re.fullmatch(r'workload/paced-\d\d\.out', n)]
    if rounds is not None and (outs != ['workload/paced-%02d.out' % i for i in range(1, lifetimes + 1)] or not outs):
        c.gap('the log has %d lifetimes, the outputs are: %s' % (lifetimes, ' '.join(outs) or 'none'))
    lifetimes_told(ev, c, outs, rounds)
    try:
        last = ev.result('workload/check-final.out', 'check')
        if told(c, 'workload/check-final.out', last) and rounds is not None:
            complete = sum(r['state'] == 'complete' for r in rounds)
            if (last.get('rounds'), last.get('complete'), last.get('cut')) != (len(rounds), complete, []):
                c.gap('workload/check-final.out is not a check of this log: it saw %s rounds, the log has %d' % (last.get('rounds'), len(rounds)))
            if not whole_number(plan.get('min_rounds')) or complete < plan['min_rounds']:
                c.gap('%d rounds were completed, the plan wants %s' % (complete, plan.get('min_rounds')))
    except Gap as e:
        c.gap(str(e))
    windows = ev.windows()
    for n in sorted(spans):
        begin, end = spans[n]
        if end is not None and outside(windows, begin, end) > ROUND_WAIT:
            c.fail('round %d took %.0f s outside a planned failure; the limit is %d s' % (n, outside(windows, begin, end), ROUND_WAIT))


def minute_of(i, row, windows, c):
    """The time of one line of the watcher, after its limits were looked at."""
    if sorted(row) != list(MINUTE_KEYS):
        raise Gap('watcher/minutes.jsonl line %d has not exactly the fields %s' % (i, ', '.join(MINUTE_KEYS)))
    at = seconds(row['at'], 'watcher/minutes.jsonl line %d' % i)
    away = inside(windows, at)
    numbers = ('rss_bytes', 'swap_bytes', 'history_operations', 'dataset_used_bytes')
    if any(row[k] is None for k in numbers) and away:
        return at  # no daemon to ask in a planned failure
    if not all(whole_number(row[k]) for k in numbers) or type(row['serving']) is not bool or type(row['heartbeat']) is not bool:
        raise Gap('watcher/minutes.jsonl line %d has a value that is no number or no flag' % i)
    for bad, what in ((row['rss_bytes'] >= RSS_LIMIT, 'memory %d bytes, the limit is %d' % (row['rss_bytes'], RSS_LIMIT)),
                      (row['swap_bytes'] > 0, 'swap %d bytes' % row['swap_bytes']),
                      (row['history_operations'] * 10 >= OPERATIONS * 8, 'history %d operations, 80%% of %d' % (row['history_operations'], OPERATIONS)),
                      (row['dataset_used_bytes'] > DATASET_LIMIT, 'dataset %d bytes, the limit is %d' % (row['dataset_used_bytes'], DATASET_LIMIT)),
                      (not away and not (row['serving'] and row['heartbeat']), 'not serving, or no heartbeat, outside a planned failure')):
        if bad:
            c.fail('watcher at %s: %s' % (row['at'], what))
    return at


def rising(rows, c):
    """Memory from hour to hour after the first: the last full hour against the second."""
    start, hours = rows[0][0], {}
    for at, rss in rows:
        if rss is not None:
            hours.setdefault((at - start) // 3600, []).append(rss)
    full = sorted(hours)[1:-1]  # not the first hour, and not the last, which may be short
    if len(full) >= 2:
        first, last = (sum(hours[h]) // len(hours[h]) for h in (full[0], full[-1]))
        if last > first + RSS_RISE:
            c.gap('memory rises: %d bytes in hour %d, %d in hour %d' % (first, full[0] + 1, last, full[-1] + 1))


def part_watcher(ev, c):
    name = 'watcher/minutes.jsonl'
    lines, windows, times = ev.lines(name), ev.windows(), ev.journal()
    if 'watch' not in times or times.get('stop-workload', (None, None))[1] is None:
        raise Gap('the journal does not say when the watching began and ended')
    end = ev.json(name, lines[-1]) if lines else {}
    if sorted(end) != ['end', 'minutes'] or end['minutes'] != len(lines) - 1 or not lines[:-1]:
        raise Gap('%s does not end with its end line and the number of its lines: cut' % name)
    rows = []
    for i, line in enumerate(lines[:-1], 1):
        try:
            row = ev.json(name, line)
            rows.append((minute_of(i, row, windows, c), row['rss_bytes']))
        except Gap as e:  # the lines after it are still looked at
            c.gap(str(e))
    if not rows:
        return
    at = [times['watch'][0]] + [r[0] for r in rows]
    for a, b in zip(at, at[1:]):
        if b <= a and a != times['watch'][0]:
            raise Gap('%s: the time does not go on at %d' % (name, b))
        if outside(windows, a, b) > MINUTE_GAP:  # in F3 the watcher pauses
            c.gap('%s: a gap of %d s outside a planned failure; at most %d' % (name, outside(windows, a, b), MINUTE_GAP))
    if times['stop-workload'][1] - at[-1] > MINUTE_GAP or seconds(end['end'], name) < at[-1]:
        c.gap('%s ends %d s before the workload was stopped' % (name, times['stop-workload'][1] - at[-1]))
    rising(rows, c)


def failure_facts(ev, c, f, last_end):
    """One planned failure as CN8 recorded it; returns when it ended."""
    r = ev.json('failures/%s.json' % f)
    began, ended = seconds(r.get('began'), f), seconds(r.get('ended'), f)
    if r.get('failure') != f or ended < began or not isinstance(r.get('facts'), dict) or type(r.get('ok')) is not bool:
        raise Gap('failures/%s.json has not failure, ok, began, ended and facts' % f)
    if not r['ok']:
        c.fail('%s was not survived' % f)
    for key in sorted(FACTS[f]):
        value, (kind, rule) = r['facts'].get(key), FACTS[f][key]
        if type(value) is not kind or (kind is int and value < 0):
            c.gap('%s: %s was not recorded' % (f, key))
        elif not rule(value):
            c.fail('%s: %s is %s' % (f, key, json.dumps(value)))
    if last_end is not None and began - last_end < BETWEEN_FAILURES:
        c.gap('%s began %d s after the failure before it; %d s of good watching are needed' % (f, began - last_end, BETWEEN_FAILURES))
    return ended


def part_failures(ev, c):
    last_end = None
    for f in PLANNED:
        try:
            last_end = failure_facts(ev, c, f, last_end)
        except Gap as e:
            c.gap(str(e))
        try:
            told(c, 'failures/%s-check.out' % f, ev.result('failures/%s-check.out' % f, 'check'))
        except Gap as e:
            c.gap(str(e))


def part_client(ev, c):
    lines, windows = ev.lines('client/kernel.log'), ev.windows()
    if lines[-1:] != ['END']:
        raise Gap('client/kernel.log does not end with END: cut')
    for line in lines[:-1]:
        if 'not responding' in line.lower():
            m = re.match('(%s) ' % ISO, line)
            if not m:
                c.gap('client/kernel.log: a line "not responding" without its time')
            elif not inside(windows, seconds(m[1], 'client/kernel.log')):
                c.fail('client/kernel.log: the server did not respond at %s, outside a planned failure' % m[1])


PARTS = (('files', part_sums), ('plan', part_plan), ('journal', part_journal), ('state', part_state), ('smoke', part_smoke),
         ('workload', part_workload), ('watcher', part_watcher), ('failures', part_failures), ('client', part_client))


def evaluate(root):
    """The verdict of the run and of every part, with the reasons, in a fixed order."""
    ev, parts = Evidence(root), {}
    for name, fn in PARTS:
        c = Part()
        try:
            fn(ev, c)
        except Gap as e:
            c.gap(str(e))
        parts[name] = {'verdict': c.verdict(), 'fail': c.fails, 'inconclusive': c.gaps}
    verdicts = {p['verdict'] for p in parts.values()}
    verdict = FAIL if FAIL in verdicts else INCONCLUSIVE if INCONCLUSIVE in verdicts else PASS
    return {'verdict': verdict, 'parts': parts}


def report(v):
    out = []
    for name, _ in PARTS:
        p = v['parts'][name]
        out.append('%-12s %s' % (p['verdict'], name))
        out += ['  FAIL          %s' % line for line in p['fail']] + ['  INCONCLUSIVE  %s' % line for line in p['inconclusive']]
    return '\n'.join(out + ['RESULT %s' % v['verdict'], ''])


def write_sums(root):
    """SHA256SUMS of every file that is there; never a second time: that would hide a change."""
    ev = Evidence(root)
    names = [n for n in ev.names() if n not in UNLISTED]
    if any(n.endswith('@') for n in names):
        raise Gap('%s is no plain file' % next(n for n in names if n.endswith('@'))[:-1])
    text = ''.join('%s  %s\n' % (hashlib.sha256(ev.data(n)).hexdigest(), n) for n in names)
    try:
        fd = os.open(ev.root / 'SHA256SUMS', os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644)
    except FileExistsError:
        raise Gap('SHA256SUMS is there already')
    with os.fdopen(fd, 'w') as f:
        f.write(text)
    return len(names)


def main(argv=None, out=sys.stdout):
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = p.add_subparsers(dest='command', required=True)
    e = sub.add_parser('evaluate')
    e.add_argument('evidence')
    e.add_argument('--json', action='store_true')
    sub.add_parser('files')
    sub.add_parser('sums').add_argument('evidence')
    a = p.parse_args(argv)
    if a.command == 'files':
        out.write(''.join('%-26s %-4s %s\n' % row for row in FILES))
        return 0
    if a.command == 'sums':
        try:
            out.write('SHA256SUMS names %d files\n' % write_sums(a.evidence))
        except Gap as e:
            out.write('REFUSED %s\n' % e)
            return 2
        return 0
    v = evaluate(a.evidence)
    out.write(json.dumps(v, sort_keys=True, indent=1) + '\n' if a.json else report(v))
    return EXIT[v['verdict']]


if __name__ == '__main__':
    sys.exit(main())
