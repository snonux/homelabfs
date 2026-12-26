#!/usr/bin/env python3
"""canary_eval.py (task uk5, CN6): the evidence of a canary run and its verdict.

docs/design/Canary-plan.md, step 6 "Evidence"; the form of every file is in
docs/design/Canary-plan/05-evidence.md. It reads the files of one evidence directory and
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

A file that was changed after the sums is still looked at, apart: if it tells
a loss, the output says so loudly ("NOT TAKEN"), and the verdict stays what the
whole files give. The output is plain ASCII, the same bytes under any locale.

Exit status: 0 PASS, 1 FAIL, 3 INCONCLUSIVE, 2 usage, 4 the evaluator crashed,
5 it could not run or could not write its output (a module is missing, the
disk is full, the reader of its output is gone). 4 and 5 are no verdict.
"""
import sys

NOT_RUN = 5  # never 1, which reads as FAIL (review uk5, second look)
try:
    import argparse
    import calendar
    import hashlib
    import importlib.util
    import json
    import os
    import re
    import time
    from pathlib import Path

    HERE = Path(__file__).resolve().parent
    sys.path.insert(0, str(HERE))
    import canary_smoke as smoke  # noqa: E402

    _spec = importlib.util.spec_from_file_location('canary_client', HERE / 'canary-client.py')
    cc = importlib.util.module_from_spec(_spec)
    _spec.loader.exec_module(cc)
except Exception as _e:  # a module of Python's or of this directory is missing or broken
    if __name__ != '__main__':
        raise
    sys.stderr.write('NOT RUN %s: canary_eval.py lacks a module; no verdict\n' % type(_e).__name__)
    sys.exit(NOT_RUN)

PASS, FAIL, INCONCLUSIVE = 'PASS', 'FAIL', 'INCONCLUSIVE'
EXIT = {PASS: 0, FAIL: 1, INCONCLUSIVE: 3}
MIB = 1 << 20
RSS_LIMIT = 512 * MIB
RSS_RISE = 32 * MIB            # the last full hour's mean over the second hour's: more is "rising"
DATASET_LIMIT = 2560 * MIB     # 2.5 GiB of 4
OPERATIONS = 16384
LOGICAL = 64 * MIB
UNREAD_FEW = 3                 # words of the dead-man in a row that it has no reading (D103)
UNREAD_GAP = 600               # further apart they are not in a row: it speaks at every twelfth look, and a look with a slow ps takes 35 s
UNREAD = re.compile(r'without a reading|is NOT KNOWN at this moment|dead-man: NO SIG[A-Z0-9]+ was sent')  # nfs7-serve.sh: ps_late, not_known_said, unproved
MINUTE_GAP = 180               # seconds between two of the watcher's lines
ROUND_WAIT = 60                # seconds for one round outside a planned failure
BETWEEN_FAILURES = 900         # seconds of good watching between two
RESUMED = 120                  # seconds until writes go on after F1 and F2
SKIPPED_PART = 50              # more skipped rounds than one for 50 that ran: the pace was not kept
SKIPPED_ROW = 3                # so many skipped in a row: the same
CLOCK = 5                      # seconds that two machines' clocks may differ; every comparison across two allows them
EXCUSE = {'F1': 300, 'F2': 300, 'F3': 1800}  # seconds that a planned failure excuses, from its own record on f3
MAX_FILE = 64 * MIB            # a larger file of the evidence is not read: a gap
SHOWN = 20                     # reasons of one kind that a part shows; the others are counted
CRASHED = 4                    # exit status when the evaluator itself failed outside every part
MARK = 'hfs-canary-mark'       # the driver's word in the guest's kernel log at `watch` and `stop-workload`
RUN = re.compile(r'canary-\d{8}-r\d+')
CRASH = re.compile(r'panic: |fatal error: |SIGQUIT: quit|goroutine \d+ \[')  # how Go begins the lines of a crash or a dump
USE_LINE = re.compile(r'homelabfs_history_use\{[^}]*\blimit="operations"[^}]*\} \d+')
ISO = r'\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ'
STEPS = ('check', 'prepare', 'smoke-before', 'restart', 'smoke-after', 'watch', 'F1', 'F2', 'F3',
         'stop-workload', 'remount', 'final-check', 'cleanup')
PLANNED = ('F1', 'F2', 'F3')
STATE_KEYS = ('datasets', 'listeners', 'pf_rules', 'vms')
MINUTE_KEYS = ('at', 'boot_at', 'daemon_pid', 'daemon_started', 'dataset_used_bytes', 'free_bytes', 'guard', 'heartbeat', 'history_operations', 'inactive_bytes',
               'laundry_bytes', 'rss_bytes', 'serving', 'swap_bytes', 'swap_out_pages', 'swap_total_bytes')
MINUTE_NUMBERS = tuple(k for k in MINUTE_KEYS if k not in ('at', 'guard', 'heartbeat', 'serving', 'daemon_started'))
DAEMON_KEYS = ('daemon_pid', 'daemon_started', 'dataset_used_bytes', 'history_operations', 'rss_bytes', 'serving')  # null while no daemon runs
UNREAD_PART = 50               # a line with a value that the watcher could not read: at most one of so many, all values together,
UNREAD_ROW = 2                 # and never so many lines in a row (the operator, 2026-12-25; review vk5, W15)
NEW_DAEMONS = {'F1': 1, 'F2': 0, 'F3': 1}  # the daemons that begin in each planned failure (review vk5, W10)
SWAP_WARN, SWAP_END = 50, 75   # percent of f3's swap in use: said, and where the watcher ends the canary
LOW_FREE = 1024 * MIB          # under so much free memory, pages that go out to swap count
STEADY = 240                   # seconds: five lines a minute apart, each with pages going out and little free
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
    ('plan.json', 'CN5', 'run, binary_sha256, min_rounds, watch_hours, pace_seconds, artifacts'),
    ('plan.sha256', 'CN5', 'the SHA-256 of plan.json'),
    ('reviewed/NAME', 'CN5', 'the reviewed copy of every artifact of the plan but the program, with the plan\'s hash'),
    ('nfs-status.json', 'CN5', 'serving, the plan\'s binary, 64 MiB'),
    ('journal', 'CN5', 'intent and result rc=0 of every step, in order'),
    ('clocks.json', 'CN5', 'run, f3_seconds, rocky_seconds: each clock less the workstation\'s at `check`, at most 5 s'),
    ('driver.log', 'CN5', 'kept; its last line begins with RESULT PASS and names the run; no other run in it'),
    ('taken.list', 'CN5', 'TIME RUN SHA256  NAME, written when the driver takes a file that does not name its run itself'),
    ('state-before.json', 'CN5', 'vms, datasets, listeners, pf_rules as `check` read them'),
    ('state-after.json', 'CN5', 'the same lists after `cleanup`: equal'),
    ('smoke/NAME.out', 'CN5', 'the nine outputs of canary_smoke.py\'s list'),
    ('smoke/use.json', 'CN5', 'run, before, after: the history\'s operations around the smoke'),
    ('workload/acks.log', 'CN4', 'the log of acknowledged writes; its seed is the run\'s name'),
    ('workload/acks.log.run', 'CN4', 'the run\'s identity, as in the log\'s first line'),
    ('workload/paced-NN.out', 'CN5', 'the output of every lifetime of the workload, of this run, from `watch` to `stop-workload`'),
    ('workload/check-final.out', 'CN5', 'the last check, on a fresh mount, in `final-check`: pass, direct, all rounds'),
    ('watcher/minutes.jsonl', 'CN7', 'a line a minute, no gap over 3 min, the limits, f3\'s swap and memory, an end line with the run'),
    ('watcher/ended', 'CN7', 'only if the watcher ended the volume: the time and the reason; "host:" is f3\'s memory'),
    ('watcher/watcher.log', 'CN7', 'kept if there: what the watcher noted'),
    ('watcher/state', 'CN7', 'kept if there: its last look'),
    ('watcher/swap-warning', 'CN7', 'kept if there: when f3\'s swap passed 50%'),
    ('watcher/read-only', 'CN7', 'kept if there: when the history passed 80%'),
    ('failures/Fn.json', 'CN8', 'F1, F2, F3: run, ok, began, ended (inside the journal\'s step), facts'),
    ('failures/Fn-check.out', 'CN8', 'a check of the workload\'s log after each, in its step: pass'),
    ('client/kernel.log', 'CN5', 'the guest\'s kernel log with times and the two marks; "not responding" only in a planned failure; ends with END'),
    ('metrics.prom', 'CN7', 'kept; whole lines, the history\'s series in it'),
    ('daemon.log', 'CN5', 'kept; whole lines'),
    ('watchdog.log', 'CN5', 'what the dead-man said; at most %d times in a row that it has no reading; empty if it said nothing' % UNREAD_FEW),
)
FIXED = ('plan.json', 'plan.sha256', 'nfs-status.json', 'journal', 'clocks.json', 'driver.log', 'taken.list', 'state-before.json', 'state-after.json',
         'smoke/use.json', 'workload/acks.log', 'workload/acks.log.run', 'workload/paced-01.out', 'workload/check-final.out',
         'watcher/minutes.jsonl', 'client/kernel.log', 'metrics.prom', 'daemon.log', 'watchdog.log')
STAMP = re.compile(r'(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:[.,]\d+)?(?:Z|\+00:?00) ')  # journalctl -k --utc -o short-iso or short-iso-precise
MARKED = re.compile(STAMP.pattern + r'\S+ (?:kernel|unknown): ' + MARK + r' ')  # journald's name for a line that a program wrote to /dev/kmsg is "unknown" (Rocky 9.9)


def taken_names():
    """The files that name neither their run nor their time (review uk5, E9): taken.list ties them to the run."""
    return ('nfs-status.json', 'state-before.json', 'state-after.json', 'daemon.log', 'metrics.prom', 'watchdog.log') + tuple(
        'smoke/%s.out' % e['name'] for e in smoke.entries())


def required():
    """Every name a run holds, whatever happened in it (the plan's artifacts are named by the plan)."""
    return sorted(FIXED + tuple('smoke/%s.out' % e['name'] for e in smoke.entries())
                  + tuple('failures/%s%s' % (f, end) for f in PLANNED for end in ('.json', '-check.out')))
OPTIONAL = ('watcher/ended', 'watcher/watcher.log', 'watcher/state', 'watcher/swap-warning', 'watcher/read-only')
KEY_WORDS = b'PRIVATE' + b' KEY'  # in two parts: this file is itself a reviewed copy in the evidence
PROGRAM = 'homelabfs'  # the plan's one artifact that is no text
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


def iso_of(at):
    return time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(at))


def seconds(text, what):
    """Seconds since 1970 of a time as the journal writes it."""
    if not isinstance(text, str) or not re.fullmatch(ISO, text):
        raise Gap('%s: %r is no time' % (what, text))
    try:
        return calendar.timegm(time.strptime(text, '%Y-%m-%dT%H:%M:%SZ'))
    except ValueError:
        raise Gap('%s: %r is no time' % (what, text))


def plain(text):
    """A reason as it is printed: printable ASCII in one line, anything else as ascii() writes it."""
    text = str(text)
    return text if text.isascii() and text.isprintable() else ascii(text)[1:-1]


def whole_number(v):
    return type(v) is int and v >= 0


class Evidence:
    """The files of one run. Every list is read anew from the directory's name."""

    def __init__(self, root, sealed=True):
        self.root = Path(root)
        self._journal = self._excuse = self._stepped = None
        self.notes = []   # what the output says beside the verdicts: how long, how much, what was not judged
        self.sealed = {}  # name -> hash, once SHA256SUMS was read whole
        try:
            self.sealed = read_sums(self) if sealed else {}
        except Gap:
            pass  # told by the part `files`

    def names(self):
        """Every file below the root, as sorted relative names; a link is named with '@'."""
        out = []
        for top, dirs, files in os.walk(self.root):
            for name in files + [d for d in dirs if (Path(top) / d).is_symlink()]:
                p = Path(top) / name
                out.append(plain(p.relative_to(self.root).as_posix()) + ('@' if p.is_symlink() or not p.is_file() else ''))
        return sorted(out)

    def raw(self, name):
        p = self.root / name
        try:
            if p.is_symlink() or not p.is_file():
                raise Gap('%s is missing' % name)
            if p.stat().st_size > MAX_FILE:
                raise Gap('%s has %d bytes; a file of the evidence has at most %d' % (name, p.stat().st_size, MAX_FILE))
            return p.read_bytes()
        except OSError as e:
            raise Gap('%s cannot be read: %s' % (name, e.strerror))

    def whole_lines(self, name):
        """(the whole lines, cut): a last line without its end is left out and said."""
        text = self.text(name)
        return (text.splitlines(), False) if text.endswith('\n') or not text else (text.splitlines()[:-1], True)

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
        except (ValueError, RecursionError):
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

    def step(self, name):
        """(intent, result) of a step of the journal that has both."""
        t = self.journal().get(name)
        if not t or t[1] is None:
            raise Gap('the journal does not say when %s began and ended' % name)
        return t[0], t[1]

    def failure(self, f):
        """(began, ended, record) of a planned failure, as f3 recorded it inside the journal's step."""
        r = self.json('failures/%s.json' % f)
        began, ended = seconds(r.get('began'), 'failures/%s.json' % f), seconds(r.get('ended'), 'failures/%s.json' % f)
        lo, hi = self.step(f)
        if ended < began or began < lo - CLOCK or ended > hi + CLOCK:
            raise Gap('failures/%s.json: %s to %s is not inside the journal\'s step %s' % (f, r['began'], r['ended'], f))
        return began, ended, r

    def span(self, c, begin, end):
        """(lo, hi): from where begin() says to where end() says; (None, None) and a gap if the
        journal or a record does not say. What an output tells is taken all the same."""
        try:
            return begin(), end()
        except Gap as e:
            c.gap(str(e))
            return None, None

    def stepped(self):
        """[(at, seconds)]: from which line of the watcher on f3's clock was so far from where it
        was at the first line: `boot_at` moves with each step of the clock, and only then."""
        if self._stepped is None:
            self._stepped, first, last = [], None, None
            try:
                lines = self.whole_lines('watcher/minutes.jsonl')[0]
            except Gap:
                lines = []
            for line in lines:
                try:
                    row = self.json('watcher/minutes.jsonl', line)
                except Gap:
                    continue
                boot = row.get('boot_at')
                if not whole_number(boot):
                    continue
                # D99 detects a step between successive readings, but reports
                # the offset from the first one for comparison with the journal.
                if first is None:
                    first = boot
                elif abs(boot - last) > CLOCK:
                    self._stepped.append((str(row.get('at'))[:20], boot - first))
                last = boot
        return self._stepped

    def excuse(self):
        """(windows, maybe): the times in which the server may be away. A window is a failure's
        own record, at most its limit long, and the clocks' difference wider on both sides.
        Maybe: where a record that cannot be used could have excused (review uk5, E12): its own
        step of the journal, at most its limit long; nothing if the step never began in a
        journal that can be read; every time if the journal cannot be read. If f3's clock was
        set (D99), its records and its lines are that far from the journal: as much wider."""
        if self._excuse is None:
            windows, maybe, off = [], [], max((abs(by) for _, by in self.stepped()), default=0)
            for f in PLANNED:
                try:
                    began, ended, _ = self.failure(f)
                    windows.append((began - CLOCK, min(ended, began + EXCUSE[f]) + CLOCK))
                except Gap:
                    try:
                        step = self.journal().get(f)
                    except Gap:
                        step = (0, None)
                        maybe.append((float('-inf'), float('inf')))
                    if step and step[0]:
                        maybe.append((step[0] - CLOCK - off, min(step[1] or step[0] + EXCUSE[f], step[0] + EXCUSE[f]) + CLOCK + off))
            self._excuse = (windows, maybe)
        return self._excuse

    def windows(self):
        return self.excuse()[0]

    def unexcused(self, c, what, begin, end=None):
        """Something that only a planned failure excuses, outside every known one: a FAIL, but for
        the time that a failure whose record cannot be used may have covered."""
        if inside(self.excuse()[1], begin, end):
            c.gap('%s; the time of a planned failure is not known' % what)
        else:
            c.fail(what)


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


def known(name):
    """A name that a run's evidence may hold (FILES). Any other file is a gap (review uk5, E8):
    a check that failed and was made again must not lie beside the good one unseen."""
    for form, _, _ in FILES:
        pattern = re.escape(form).replace('NAME', r'[A-Za-z0-9._-]+').replace('NN', r'\d\d').replace('Fn', 'F[123]')
        if re.fullmatch(pattern, name) and (not name.startswith('smoke/') or name == 'smoke/use.json'
                                            or name in ['smoke/%s.out' % e['name'] for e in smoke.entries()]):
            return True
    return False


def part_sums(ev, c):
    listed = read_sums(ev)
    there = [n for n in ev.names() if n not in UNLISTED]
    for name in there:
        if not name.endswith('@') and not known(name):
            c.gap('%s is no file of a run\'s evidence (canary_eval.py files): nobody judged it' % name)
    for name in sorted(set(there) ^ set(listed)):
        if name.endswith('@'):
            c.gap('%s is no plain file' % name[:-1])
        else:
            c.gap('%s is %s' % (name, 'missing' if name in listed else 'not in SHA256SUMS'))
    for name in required():
        if name not in there and name not in listed:
            c.gap('%s is missing: every run holds it' % name)
    for name in sorted(set(there) & set(listed)):
        try:
            data = ev.raw(name)
        except Gap as e:
            c.gap(str(e))
            continue
        if hashlib.sha256(data).hexdigest() != listed[name]:
            c.gap('%s was cut or changed after the run ended' % name)
        if name.endswith('.bin') or KEY_WORDS in data:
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
    if not whole_number(plan.get('watch_hours')) or not 1 <= plan['watch_hours'] <= 48:
        c.gap('plan.json: watch_hours is no number from 1 to 48')
    if pace_of(plan) is None:
        c.gap('plan.json: pace_seconds, the time from one round to the next, is no number from 1 to 3600')
    artifacts = plan.get('artifacts')
    if not isinstance(artifacts, dict) or not artifacts:
        raise Gap('plan.json names no artifacts')
    for name in sorted(artifacts):
        if name == PROGRAM and artifacts[name] == plan.get('binary_sha256'):
            continue  # a binary is not kept: nfs-status.json says which one the daemon ran, below
        try:
            if not re.fullmatch(r'[A-Za-z0-9._-]+', name) or hashlib.sha256(ev.data('reviewed/' + name)).hexdigest() != artifacts[name]:
                c.gap('reviewed/%s is not the artifact of the plan' % name)
        except Gap as e:
            c.gap(str(e))
    for name in sorted(n for n in ev.names() if n.startswith('reviewed/') and n[len('reviewed/'):] not in artifacts):
        c.gap('%s is no artifact of the plan' % name)  # a file beside the reviewed copies is not looked at by anyone (review vk5, W11)
    status = ev.json('nfs-status.json')
    if not all(isinstance(x.get('binary_sha256'), str) and re.fullmatch('[0-9a-f]{64}', x['binary_sha256']) for x in (status, plan)):
        c.gap('the SHA-256 of the binary was not recorded in plan.json and nfs-status.json')
    elif status['binary_sha256'] != plan['binary_sha256']:
        c.fail('nfs-status.json: the daemon ran binary %s, the plan has %s' % (status.get('binary_sha256'), plan.get('binary_sha256')))
    if status.get('serving') is not True or status.get('logical_bytes') != LOGICAL:
        c.gap('nfs-status.json: not serving %d bytes' % LOGICAL)


def seed_of(plan):
    """The seed of the workload's log is the plan's run; a run that is no name seals nothing."""
    run = plan.get('run')
    return run if isinstance(run, str) and RUN.fullmatch(run) else 'no run'


def pace_of(plan):
    """The seconds from one round of the workload to the next, as the plan names them; None if it does not."""
    pace = plan.get('pace_seconds') if isinstance(plan, dict) else None
    return pace if whole_number(pace) and 1 <= pace <= 3600 else None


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


def named(c, name, record, ev):
    """A record carries the name of the plan's run."""
    try:
        run = ev.json('plan.json').get('run')
    except Gap:
        run = None  # told by the part `plan`
    if run is None or record.get('run') != run:
        c.gap('%s is of run %s, the plan\'s is %s' % (name, json.dumps(record.get('run')), json.dumps(run)))


def watched(ev, c):
    """How long the run was watched, against the hours the plan names; always in the output."""
    try:
        hours = ev.json('plan.json').get('watch_hours')
    except Gap:
        hours = None
    try:
        took = ev.step('stop-workload')[1] - ev.step('watch')[0]
    except Gap:
        ev.notes.append('how long the run was watched is not known')
        return
    ev.notes.append('watched for %d h %02d min; the plan wants %s h' % (took // 3600, took % 3600 // 60, json.dumps(hours)))
    if whole_number(hours) and took < hours * 3600:
        c.gap('the run was watched for %d s, the plan wants %d h' % (took, hours))


def taken(ev, c):
    """taken.list: `TIME RUN SHA256  NAME`, a line that the driver writes when it takes a file
    which does not name its run itself. So the smoke, the states, nfs-status.json, the daemon's
    log and the metrics of another run are seen (review uk5, E9)."""
    rows = {}
    for line in ev.lines('taken.list'):
        m = re.fullmatch(r'(%s) (\S+) ([0-9a-f]{64})  ([A-Za-z0-9._/-]+)' % ISO, line)
        if not m or m[4] in rows:
            raise Gap('taken.list: a line that cannot be read, or a name twice: %r' % line[:100])
        rows[m[4]] = (seconds(m[1], 'taken.list'), m[2], m[3])
    try:
        run = ev.json('plan.json').get('run')
    except Gap:
        run = None  # told by the part `plan`
    for name in sorted(n for n in rows if n not in ev.names()):
        c.gap('taken.list: %s was taken and is not in the evidence' % name)  # a check made again, the first one left out (review vk5, W11)
    within = {'state-before.json': ('check', 'check'), 'state-after.json': ('cleanup', 'cleanup')}
    for name in taken_names():
        if name not in rows:
            c.gap('%s is not in taken.list: nothing says that it is of this run' % name)
            continue
        at, of, sha = rows[name]
        first, last = within.get(name, ('check', 'cleanup'))
        lo, hi = ev.span(Part(), lambda: ev.step(first)[0], lambda: ev.step(last)[1])  # a journal without them is told there
        try:
            same = hashlib.sha256(ev.data(name)).hexdigest() == sha
        except Gap:
            continue  # missing or changed: told by the part that reads it
        if run is None or of != run:
            c.gap('taken.list: %s was taken in run %s, the plan\'s is %s' % (name, of, json.dumps(run)))
        elif not same:
            c.gap('%s is not the file that the driver took (taken.list)' % name)
        elif lo is None or not lo - CLOCK <= at <= hi + CLOCK:
            c.gap('taken.list: %s was not taken between %s and %s of this run\'s journal' % (name, first, last))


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
    for a, b in zip(PLANNED, PLANNED[1:]):
        if a in times and b in times and times[a][1] is not None and times[b][0] - times[a][1] < BETWEEN_FAILURES:
            c.gap('journal: %s began %d s after %s ended; %d s of good watching are needed' % (b, times[b][0] - times[a][1], a, BETWEEN_FAILURES))
    watched(ev, c)
    clocks = ev.json('clocks.json')
    for key in ('f3_seconds', 'rocky_seconds'):
        if type(clocks.get(key)) is not int or abs(clocks[key]) > CLOCK:
            c.gap('clocks.json: %s is %s; a clock may differ by %d s from the workstation\'s' % (key, json.dumps(clocks.get(key)), CLOCK))
    named(c, 'clocks.json', clocks, ev)
    try:
        taken(ev, c)
    except Gap as e:
        c.gap(str(e))
    last = ev.lines('driver.log')[-1:]
    if not last or not last[0].startswith('RESULT '):
        c.gap('driver.log does not end with a RESULT line: cut')
    elif not last[0].startswith('RESULT PASS'):  # only the good word is good (review uk5, E8)
        c.gap('driver.log ends with %r: the driver did not pass' % last[0][:80])
    try:
        run = ev.json('plan.json').get('run')
    except Gap:
        run = None  # told by the part `plan`
    if isinstance(run, str):  # the log of another run (review vk5, W11)
        others = sorted({m for line in ev.lines('driver.log') for m in RUN.findall(line)} - {run})
        if others or (last and run not in last[0].split()):
            c.gap('driver.log is not of run %s alone: %s' % (run, ' '.join(others[:3]) or 'its last line does not name it'))
    log = ev.lines('daemon.log')
    if not log:
        c.gap('daemon.log is empty')
    crash = next((line for line in log if CRASH.match(line)), None)
    if crash is not None:  # a planned failure makes none; what it did is for a person to say
        c.gap('daemon.log has a crash of the program: %s' % crash[:100])
    if not any(USE_LINE.fullmatch(line) for line in ev.lines('metrics.prom')):
        c.gap('metrics.prom has no homelabfs_history_use of the operations with its number')


def part_state(ev, c):
    before, after = ev.json('state-before.json'), ev.json('state-after.json')
    for name, state in (('state-before.json', before), ('state-after.json', after)):
        if sorted(state) != list(STATE_KEYS) or not all(isinstance(state[k], list) for k in STATE_KEYS):
            raise Gap('%s has not exactly the lists %s' % (name, ', '.join(STATE_KEYS)))
    for key in STATE_KEYS:
        if sorted(json.dumps(x, sort_keys=True) for x in before[key]) != sorted(json.dumps(x, sort_keys=True) for x in after[key]):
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
    if use:
        named(c, 'smoke/use.json', use, ev)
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
    """What the log of acknowledged writes holds: rounds, lifetimes, the rounds' times
    (spans), the skipped rounds with the span of the round before them, and its identity."""
    text = ev.text('workload/acks.log')
    lines, cut = ev.whole_lines('workload/acks.log')
    if cut:  # what its whole lines tell still counts: a FAILED before the cut is a loss
        c.gap('workload/acks.log is cut: its last line has no end')
    rounds, bad, lost = cc.read_rounds(text, seed)
    for b in bad:
        (c.gap if of_the_log(b) else c.fail)('workload/acks.log: %s' % b[len('outside log: '):])
    for why in lost:  # a line torn between two rounds, a CHECK without its result: unknown for good
        c.gap('workload/acks.log: %s' % why)
    if ev.text('workload/acks.log.run') != '%s\n' % cc.ident_of(text):
        c.gap('workload/acks.log.run is not the identity of the log')
    fields = [(cc.unseal(line) or '').split() for line in lines]
    if not fields or fields[-1][:1] != ['STOP']:
        c.gap('workload/acks.log does not end with the STOP of a lifetime: cut, or the workload did not end')
    if cc.ident_of(text) is None:  # as if the file were missing: no output is compared with it (review uk5, E12)
        c.gap('workload/acks.log: its first line does not give the identity of the log')
    spans, skips, last, lives = {}, [], None, []
    for f in fields:
        try:
            if f[:1] in (['START'], ['STOP']):
                lives.append([float(f[1]), None, 0]) if f[0] == 'START' else lives[-1].__setitem__(1, float(f[1]))
            elif f[:1] == ['INTENT']:
                last = int(f[1])
                lives[-1][2] += 1
                spans[last] = [float(f[4]), None]
            elif f[:1] == ['END'] and int(f[1]) in spans:
                spans[int(f[1])][1] = float(f[2])
            elif f[:1] == ['SKIP']:
                skips.append((int(f[1]), spans.get(last)))
        except (IndexError, ValueError):
            c.gap('workload/acks.log: a round without its times')
    return {'rounds': rounds, 'lifetimes': sum(f[:1] == ['START'] for f in fields), 'spans': spans, 'skips': skips, 'ident': cc.ident_of(text),
            'lives': lives}


def quiet_log(ev):
    """The log's facts for a part that does not judge the log; None if it cannot be used."""
    try:
        return log_facts(ev, Part(), seed_of(ev.json('plan.json')))
    except Gap:
        return None


def own(ev, c, name, workload, log, lo, hi):
    """The RESULT of an output of this run's workload. It names the plan's run and the log's
    identity, or it is not taken; made outside lo to hi (seconds, the journal's) is a gap."""
    r = ev.result(name, workload)
    try:
        run = ev.json('plan.json').get('run')
    except Gap:
        run = None
    if run is None:  # what it tells still counts: a loss is a loss, whatever else is missing
        c.gap('%s cannot be shown to be of this run: plan.json cannot be read' % name)
    elif r.get('seed') != run or (log is not None and log['ident'] is not None and r.get('ident') != log['ident']):
        tells = [str(f) for f in r.get('failures') or []] if isinstance(r.get('failures'), list) else []
        raise Gap('%s is not an output of this run: seed %s, identity %s%s' % (
            name, json.dumps(r.get('seed')), json.dumps(r.get('ident')),
            '; not taken, it tells: %s' % '; '.join(tells[:3]) if tells or r.get('verdict') == 'fail' else ''))
    count = sum(line.split()[:1] in (['PROGRESS'], ['ERROR']) for line in ev.text(name).splitlines())
    if r.get('operations') != count:  # an output that lost its beginning (review uk5, E8)
        c.gap('%s has the lines of %d operations, its RESULT tells of %s: not whole' % (name, count, json.dumps(r.get('operations'))))
    if not whole_number(r.get('began')) or not whole_number(r.get('ended')) or r['ended'] < r['began']:
        c.gap('%s does not say when it began and ended' % name)
        r = dict(r, began=0, ended=0)
    elif lo is not None and (r['began'] < lo - CLOCK or r['ended'] > hi + CLOCK):
        c.gap('%s was made at another time than its step of the journal' % name)
    return r


def seen(c, name, r, log):
    """A check saw the rounds that the log had at its time: those begun before it began, at
    most those begun before it ended. The times are the client's own, in the log and in the RESULT."""
    if log is None:
        return
    lo = sum(span[0] <= r['began'] for span in log['spans'].values())
    hi = sum(span[0] <= r['ended'] for span in log['spans'].values())
    if not whole_number(r.get('rounds')) or not lo <= r['rounds'] <= hi:
        c.gap('%s saw %s rounds; the log had %d to %d at its time' % (name, json.dumps(r.get('rounds')), lo, hi))


def skipped(ev, c, log, told_skipped, pace):
    """Rounds that were not run because the one before took too long. A planned failure that
    held that round explains as many as its own seconds make at the plan's pace, and one more
    (review uk5, E10); of the others one for 50 that ran, and never 3 in a row."""
    free = []
    for n, span in log['skips']:
        held = [w for w in ev.windows() if span and inside([w], span[0], span[0] if span[1] is None else span[1])]
        explained = max((w[1] - w[0]) // pace + 1 for w in held) if held and pace else 0
        free.append(max(0, n - explained))
    if told_skipped is not None and told_skipped != sum(n for n, _ in log['skips']):
        c.gap('the outputs tell of %d skipped rounds, the log of %d' % (told_skipped, sum(n for n, _ in log['skips'])))
    if sum(free) * SKIPPED_PART > len(log['rounds']):
        c.gap('%d rounds were skipped that no planned failure explains, and %d run: more than one in %d' % (sum(free), len(log['rounds']), SKIPPED_PART))
    if free and max(free) >= SKIPPED_ROW:
        c.gap('%d rounds in a row were skipped that no planned failure explains' % max(free))


def paced(ev, c, log, lo, hi, pace):
    """The time without a round, also between two lifetimes, where nothing counts as skipped
    (review uk5, E10): from the journal's watch to stop-workload no stretch outside the planned
    failures is as long as three rounds at the plan's pace."""
    if pace is None or lo is None:
        return
    starts = sorted(span[0] for span in log['spans'].values())
    for a, b in zip([lo] + starts, starts + [hi]):
        if outside(ev.windows(), a, b) >= SKIPPED_ROW * pace + CLOCK:
            c.gap('no round began for %d s from %s, outside the planned failures; the pace is %d s' % (outside(ev.windows(), a, b), iso_of(int(a)), pace))


def waits(ev, c, name, r):
    """The longest wait of one operation (review uk5, E6): every PROGRESS and ERROR line of a
    lifetime's output ends with its milliseconds. Such a line has no time of its own, so an
    operation may take the 60 s and what one planned failure, the longest, covers of its
    lifetime, began to ended: 900 s lie between two failures, so no operation spans two (E13)."""
    excused = max([max(0, min(r['ended'], w[1]) - max(r['began'], w[0])) for w in ev.windows()], default=0)
    for line in ev.text(name).splitlines():
        f = line.split()
        if f[:1] in (['PROGRESS'], ['ERROR']) and len(f) == 6:
            try:
                took = float(f[5]) / 1000
            except ValueError:
                took = None
            if took is None or took != took:
                c.gap('%s: an operation without its time: %s' % (name, line[:80]))
            elif took > ROUND_WAIT + excused:
                ev.unexcused(c, '%s: operation %s (%s) took %.0f s; the limit is %d s and %d s of a planned failure' %
                             (name, f[2], f[3], took, ROUND_WAIT, excused), r['began'], r['ended'])


def beside(c, name, r, life):
    """An output is the one of its own lifetime (review uk5, E8): the log's START and STOP of
    that lifetime lie between its begin and its end (one clock, whole seconds), and it ran the
    rounds that the log has there. So one file under two names is seen."""
    if life is None:
        return
    start, stop, rounds = life
    if not all(r['began'] - 1 <= t <= r['ended'] + 1 for t in (start, stop) if t is not None):
        c.gap('%s did not begin and end beside the START and STOP of its lifetime in the log: of another lifetime' % name)
    elif r.get('lifetime_rounds') != rounds:
        c.gap('%s tells of %s rounds in its lifetime, the log has %d there' % (name, json.dumps(r.get('lifetime_rounds')), rounds))


def lifetimes_told(ev, c, outs, log, lo, hi, pace):
    """Every lifetime's RESULT counts, not only the last check: one fail decides. A lifetime
    that skipped its rounds can pass by itself; here the skipped ones are counted."""
    count, last, all_told = 0, None, True
    for i, name in enumerate(outs):
        try:
            last = own(ev, c, name, 'paced', log, lo, hi)
            beside(c, name, last, log['lives'][i] if log is not None and i < len(log['lives']) else None)
            waits(ev, c, name, last)
            if told(c, name, last):
                if not whole_number(last.get('skipped_rounds')):
                    raise Gap('%s does not say how many rounds it skipped' % name)
                count += last['skipped_rounds']
        except Gap as e:
            last, all_told = None, False
            c.gap(str(e))
    if log is None:
        return
    if last is not None and last.get('rounds') != len(log['rounds']):
        c.gap('%s saw %s rounds at its end, the log has %d' % (outs[-1], last.get('rounds'), len(log['rounds'])))
    skipped(ev, c, log, count if all_told else None, pace)


def final_told(ev, c, plan, log):
    name = 'workload/check-final.out'
    last = own(ev, c, name, 'check', log, *ev.span(c, lambda: ev.step('final-check')[0], lambda: ev.step('final-check')[1]))
    if told(c, name, last) and log is not None:
        rounds = log['rounds']
        complete = sum(r['state'] == 'complete' for r in rounds)
        if (last.get('rounds'), last.get('complete'), last.get('cut')) != (len(rounds), complete, []):
            c.gap('%s is not a check of this log: it saw %s rounds, the log has %d' % (name, last.get('rounds'), len(rounds)))
        if not whole_number(plan.get('min_rounds')) or complete < plan['min_rounds']:
            c.gap('%d rounds were completed, the plan wants %s' % (complete, plan.get('min_rounds')))


def round_times(ev, c, log, lo, hi):
    """Each round ran while the run was watched, and waited at most 60 s outside a planned failure."""
    windows = ev.windows()
    for n in sorted(log['spans']):
        begin, end = log['spans'][n]
        if lo is not None and (begin < lo - CLOCK or (begin if end is None else end) > hi + CLOCK):
            c.gap('round %d ran at another time than the journal\'s watch to stop-workload' % n)
        if end is not None and outside(windows, begin, end) > ROUND_WAIT:
            ev.unexcused(c, 'round %d took %.0f s outside a planned failure; the limit is %d s' % (n, outside(windows, begin, end), ROUND_WAIT), begin, end)


def part_workload(ev, c):
    """What is missing here never hides what another file tells: every output is read."""
    try:
        plan = ev.json('plan.json')
    except Gap as e:
        plan = {}
        c.gap(str(e))
    try:
        log = log_facts(ev, c, seed_of(plan))
    except Gap as e:
        log = None
        c.gap(str(e))
    lo, hi = ev.span(c, lambda: ev.step('watch')[0], lambda: ev.step('stop-workload')[1])
    outs = [n for n in ev.names() if re.fullmatch(r'workload/paced-\d\d\.out', n)]
    if log is not None and (outs != ['workload/paced-%02d.out' % i for i in range(1, log['lifetimes'] + 1)] or not outs):
        c.gap('the log has %d lifetimes, the outputs are: %s' % (log['lifetimes'], ' '.join(outs) or 'none'))
    lifetimes_told(ev, c, outs, log, lo, hi, pace_of(plan))
    try:
        final_told(ev, c, plan, log)
    except Gap as e:
        c.gap(str(e))
    if log is not None:
        round_times(ev, c, log, lo, hi)
        paced(ev, c, log, lo, hi, pace_of(plan))


def right_kind(key, value):
    if key in ('serving', 'heartbeat'):
        return type(value) is bool
    if key == 'guard':  # the watcher's own readings were there; null if one was not (review vk5, X5)
        return value is True
    return isinstance(value, str) and 0 < len(value) < 64 if key == 'daemon_started' else whole_number(value)


def ended_at(ev):
    """When the watcher ended the volume itself (watcher/ended), or None."""
    try:
        return seconds(ev.text('watcher/ended').split(' ', 1)[0], 'watcher/ended') if 'watcher/ended' in ev.names() else None
    except Gap:
        return None


def minute_of(i, row, ev, c, odd, ended=None):
    """The time of one line of the watcher. Each value is judged by itself (review uk5, E11): a
    limit that a number breaks is FAIL whatever else the line lacks, could not read (null) or
    has too much. ODD collects the fields that are missing or not known, with their first line.
    ENDED: from then on the watcher gives no heartbeat because it ended the volume, and the
    reason in watcher/ended decides (review vk5, W13); "not serving" stays a FAIL."""
    if not isinstance(row, dict):
        raise Gap('watcher/minutes.jsonl line %d is no object' % i)
    at = seconds(row.get('at'), 'watcher/minutes.jsonl line %d' % i)
    for key in sorted(set(row) ^ set(MINUTE_KEYS)):
        odd.setdefault(('lacks' if key in MINUTE_KEYS else 'has', key), i)
    for key, bad, what in (('rss_bytes', lambda v: v >= RSS_LIMIT, 'memory %%d bytes, the limit is %d' % RSS_LIMIT),
                           ('history_operations', lambda v: v * 10 >= OPERATIONS * 8, 'history %%d operations, 80%%%% of %d' % OPERATIONS),
                           ('dataset_used_bytes', lambda v: v > DATASET_LIMIT, 'dataset %%d bytes, the limit is %d' % DATASET_LIMIT)):
        if whole_number(row.get(key)) and bad(row[key]):
            c.fail('watcher at %s: %s' % (row['at'], what % row[key]))
    wrong = sorted(k for k in MINUTE_KEYS[1:] if row.get(k) is not None and not right_kind(k, row[k]))
    if wrong or (row.get('heartbeat', False) is None):
        c.gap('watcher/minutes.jsonl line %d has a value that is no number or no flag: %s' % (i, ', '.join(wrong) or 'heartbeat'))
    unread = any(row.get(k) is None for k in MINUTE_KEYS if k in row) or (ended is not None and at >= ended - CLOCK)
    if not inside(ev.windows(), at) and (row.get('serving') is False or (row.get('heartbeat') is False and not unread)):
        ev.unexcused(c, 'watcher at %s: not serving, or no heartbeat, outside a planned failure' % row['at'], at)
    return at


def not_read(ev, placed, c):
    """A value that the watcher could not read is null, and its line has no heartbeat. Such
    lines are counted together, whatever value it was (the operator, 2026-12-25; review vk5, W15): at
    most one line of fifty, and never two in a row. While a planned failure holds the daemon,
    what only the daemon can say is not counted."""
    windows, count, row_of, said = ev.windows(), 0, 0, False
    for at, row in placed:
        keys = sorted(k for k in MINUTE_KEYS[1:] if k in row and row[k] is None and not (k in DAEMON_KEYS and inside(windows, at)))
        count, row_of = count + bool(keys), row_of + 1 if keys else 0
        if row_of >= UNREAD_ROW and not said:
            said = True
            c.gap('watcher: %d lines in a row with a value that was not read, at %s (%s); never %d' % (row_of, row['at'], ', '.join(keys), UNREAD_ROW))
    if count * UNREAD_PART > len(placed):
        c.gap('watcher: a value was not read in %d of %d lines; at most one in %d, all values together' % (count, len(placed), UNREAD_PART))


def odd_fields(odd, c):
    """A watcher and an evaluator of different versions: said once for each field, never a PASS."""
    for (what, key), i in sorted(odd.items()):
        c.gap('watcher/minutes.jsonl %s the field %s (first in line %d); the fields are %s' % (what, key, i, ', '.join(MINUTE_KEYS)))


def host_memory(ev, rows, c):
    """f3's own swap and memory (the operator, 2026-12-25): a full swap makes FreeBSD kill the largest
    process, so the watcher ends the canary before. That is the host's business, not a loss:
    INCONCLUSIVE. ROWS: the whole lines that have the host's numbers. The growth is always said."""
    rows = [r for r in rows if all(whole_number(r.get(k)) for k in ('swap_bytes', 'swap_total_bytes', 'swap_out_pages', 'free_bytes'))]
    if not rows:
        return
    at = [seconds(r['at'], 'watcher/minutes.jsonl') for r in rows]
    top = max(rows, key=lambda r: r['swap_bytes'])
    hours = max(1, at[-1] - at[0]) / 3600
    ev.notes.append('host swap: %d bytes at %s, %d at %s, %d bytes an hour; the most %d of %d' % (
        rows[0]['swap_bytes'], rows[0]['at'], rows[-1]['swap_bytes'], rows[-1]['at'], (rows[-1]['swap_bytes'] - rows[0]['swap_bytes']) / hours,
        top['swap_bytes'], top['swap_total_bytes']))
    for percent, tell in ((SWAP_END, c.gap), (SWAP_WARN, ev.notes.append)):
        over = [r for r in rows if r['swap_total_bytes'] and r['swap_bytes'] * 100 >= r['swap_total_bytes'] * percent]
        if over:
            tell('host: swap at %d%% or more from %s: %d of %d bytes' % (percent, over[0]['at'], over[0]['swap_bytes'], over[0]['swap_total_bytes']))
            break
    since = None
    for t, r in zip(at, rows):
        since = (since if since is not None else t) if r['swap_out_pages'] > 0 and r['free_bytes'] < LOW_FREE else None
        if since is not None and t - since >= STEADY:
            c.gap('host: pages went out to swap from %d s before %s on, with under %d bytes free' % (t - since, r['at'], LOW_FREE))
            break


def ended_by_watcher(ev, c):
    """watcher/ended is there only if the watcher ended the volume itself: never a PASS. A limit of
    HomelabFS (memory, dataset, history) is FAIL also if the minute's line was not written; the
    host's memory, the end time and the clock are not HomelabFS's failure."""
    if 'watcher/ended' not in ev.names():
        return
    text = ' '.join(ev.text('watcher/ended').split())[:300]
    reason = text.split(' ', 1)[1] if ' ' in text else ''
    tell = c.fail if reason.startswith(('memory ', 'dataset ', 'history ')) else c.gap
    tell('the watcher ended the volume: %s' % text)


def failure_windows(ev):
    """The window of each planned failure whose record can be used, by its name."""
    out = {}
    for f in PLANNED:
        try:
            began, ended, _ = ev.failure(f)
            out[f] = (began - CLOCK, min(ended, began + EXCUSE[f]) + CLOCK)
        except Gap:
            pass
    return out


def daemons(ev, placed, c):
    """The lines of each daemon by itself: a new PID or start time is a new daemon (review uk5,
    E14). One that began outside every planned failure is a FAIL: the daemon died by itself.
    Inside one, the plan says how many begin (review vk5, W10): one in F1 and in F3, none in F2.
    More is a FAIL too; fewer shows that the failure was not made."""
    series, last, new, named = [], None, dict.fromkeys(PLANNED, 0), failure_windows(ev)
    for at, row in placed:
        ident = (row.get('daemon_pid'), row.get('daemon_started'))
        if not (whole_number(ident[0]) and isinstance(ident[1], str)):
            continue
        if series and series[-1][0] != ident:
            for f in [f for f, w in named.items() if inside([w], last, at)][:1] or [None]:
                if f is None:
                    ev.unexcused(c, 'watcher at %s: a new daemon (PID %d, started %s) outside a planned failure' % (row['at'], ident[0], ident[1][:40]), last, at)
                else:
                    new[f] += 1
        if not series or series[-1][0] != ident:
            series.append((ident, []))
        last = at
        if whole_number(row.get('rss_bytes')):
            series[-1][1].append((at, row['rss_bytes']))
    for f in [f for f in named if series]:
        if new[f] > NEW_DAEMONS[f]:
            c.fail('watcher: %d new daemons in %s; the plan has %d' % (new[f], f, NEW_DAEMONS[f]))
        elif new[f] < NEW_DAEMONS[f]:
            c.gap('watcher: no new daemon in %s; the plan has %d: the failure was not made, or the lines do not show it' % (f, NEW_DAEMONS[f]))
    return series


def rising(ev, placed, c):
    """Memory from hour to hour after the first, for each daemon by itself (review uk5, E5 and
    E14). In each, the mean of the last full hour against that of the second. What was found
    is always said."""
    for n, (ident, part) in enumerate(daemons(ev, placed, c), 1):
        what, hours = 'of daemon %d (PID %d)' % (n, ident[0]), {}
        for at, rss in part:
            hours.setdefault((at - part[0][0]) // 3600, []).append(rss)
        full = sorted(hours)[1:-1]  # not the first hour, and not the last, which may be short
        if len(full) < 2:
            ev.notes.append('memory %s: not judged, it needs four hours' % what)
            continue
        first, last = (sum(hours[h]) // len(hours[h]) for h in (full[0], full[-1]))
        ev.notes.append('memory %s: %d bytes in hour %d, %d in hour %d, %d bytes an hour' %
                        (what, first, full[0] + 1, last, full[-1] + 1, (last - first) // (full[-1] - full[0])))
        if last > first + RSS_RISE:
            c.gap('memory rises %s: %d bytes in hour %d, %d in hour %d' % (what, first, full[0] + 1, last, full[-1] + 1))


def dead_man(ev, c):
    """The last guard saw the daemon (D103): without a reading it signals nothing. A clock that went back is no pause."""
    lines, cut = ev.whole_lines('watchdog.log')
    if cut:
        c.gap('watchdog.log is cut')
    row, most, last = 0, 0, None
    for line in lines:
        m = re.match('(%s) ' % ISO, line)
        if not m:
            c.gap('watchdog.log: a line without its time')
        elif UNREAD.search(line):
            at = seconds(m[1], 'watchdog.log')
            row = row + 1 if last is not None and at - last <= UNREAD_GAP else 1
            most, last = max(most, row), at
    if most > UNREAD_FEW:
        c.gap('watchdog.log: the dead-man had no reading %d times in a row; at most %d' % (most, UNREAD_FEW))


def part_watcher(ev, c):
    """Every whole line is judged first: a broken limit is told also if the file was cut after
    it, has no end line, or the journal is gone (review uk5, E3)."""
    try:
        dead_man(ev, c)
    except Gap as e:
        c.gap(str(e))
    name = 'watcher/minutes.jsonl'
    lines, cut = ev.whole_lines(name)
    try:
        end = ev.json(name, lines[-1]) if lines else {}
    except Gap:
        end = {}
    body = lines[:-1] if sorted(end) == ['end', 'minutes', 'run'] else lines
    rows, odd, ended = [], {}, ended_at(ev)
    for i, line in enumerate(body, 1):
        try:
            row = ev.json(name, line)
            # Only the last line can be the end's own (D54; review vk5, X6): a watcher that ended writes none after it.
            rows.append((minute_of(i, row, ev, c, odd, ended if i == len(body) else None), row))
        except Gap as e:  # the lines after it are still looked at
            c.gap(str(e))
    odd_fields(odd, c)
    for at, by in ev.stepped():
        c.gap('watcher at %s: f3\'s clock was set, or f3 began anew: it is %+d s from where it was at the first line' % (at, by))
    not_read(ev, rows, c)
    host_memory(ev, [r for _, r in rows], c)
    ended_by_watcher(ev, c)
    if cut or body is lines or end['minutes'] != len(body) or not body:
        raise Gap('%s does not end with its end line and the number of its lines: cut' % name)
    named(c, name, end, ev)
    began, stopped = ev.step('watch')[0], ev.step('stop-workload')[1]
    if not rows:
        return
    windows, at = ev.windows(), [began] + [r[0] for r in rows]
    for a, b in zip(at, at[1:]):
        if b <= a and a != began:
            raise Gap('%s: the time does not go on at %d' % (name, b))
        if outside(windows, a, b) > MINUTE_GAP + (CLOCK if a == began else 0):  # in F3 the watcher pauses
            c.gap('%s: a gap of %d s outside a planned failure; at most %d' % (name, outside(windows, a, b), MINUTE_GAP))
    if at[1] < began - CLOCK:
        c.gap('%s begins before the journal\'s watch' % name)
    if stopped - at[-1] > MINUTE_GAP + CLOCK or seconds(end['end'], name) < at[-1]:
        c.gap('%s ends %d s before the workload was stopped' % (name, stopped - at[-1]))
    rising(ev, rows, c)


def failure_facts(ev, c, f, last_end):
    """One planned failure as CN8 recorded it on f3; returns when it ended."""
    began, ended, r = ev.failure(f)
    if r.get('failure') != f or not isinstance(r.get('facts'), dict) or type(r.get('ok')) is not bool:
        raise Gap('failures/%s.json has not failure, ok, began, ended and facts' % f)
    named(c, 'failures/%s.json' % f, r, ev)
    if not r['ok']:
        c.fail('%s was not survived' % f)
    for key in sorted(FACTS[f]):
        value, (kind, rule) = r['facts'].get(key), FACTS[f][key]
        if type(value) is not kind or (kind is int and value < 0):
            c.gap('%s: %s was not recorded' % (f, key))
        elif not rule(value):
            c.fail('%s: %s is %s' % (f, key, json.dumps(value)))
    if ended - began > EXCUSE[f]:
        c.gap('%s took %d s; a planned failure excuses %d s, the rest is judged as any other time' % (f, ended - began, EXCUSE[f]))
    if last_end is not None and began - last_end < BETWEEN_FAILURES:
        c.gap('%s began %d s after the failure before it; %d s of good watching are needed' % (f, began - last_end, BETWEEN_FAILURES))
    return ended


def part_failures(ev, c):
    last_end, log, rounds = None, quiet_log(ev), 0
    for f in PLANNED:
        try:
            last_end = failure_facts(ev, c, f, last_end)
        except Gap as e:
            c.gap(str(e))
        name = 'failures/%s-check.out' % f
        try:  # the check after it: made after the failure had ended, inside its step
            r = own(ev, c, name, 'check', log, *ev.span(Part(), lambda: ev.failure(f)[1], lambda: ev.step(f)[1]))
            told(c, name, r)
            seen(c, name, r, log)
            if whole_number(r.get('rounds')) and r['rounds'] < rounds:
                c.gap('%s saw %d rounds, the check before it %d' % (name, r['rounds'], rounds))
            rounds = r['rounds'] if whole_number(r.get('rounds')) else rounds
        except Gap as e:
            c.gap(str(e))


def part_client(ev, c):
    """The guest's kernel log: the driver's two marks prove that it covers the watching. Every
    whole line counts first, also in a log that was cut (review uk5, E12)."""
    (lines, cut), windows, marks = ev.whole_lines('client/kernel.log'), ev.windows(), {}
    if cut or lines[-1:] != ['END']:
        c.gap('client/kernel.log does not end with END: cut')
    for line in lines:
        m = STAMP.match(line)
        at = seconds(m[1] + 'Z', 'client/kernel.log') if m else None
        if 'not responding' in line.lower():
            if at is None:
                c.gap('client/kernel.log: a line "not responding" without its time in UTC')
            elif not inside(windows, at):
                ev.unexcused(c, 'client/kernel.log: the server did not respond at %sZ, outside a planned failure' % m[1], at)
        if MARK in line:
            marks.setdefault(' '.join(line.split(MARK, 1)[1].split()), []).append(at if MARKED.search(line) else None)
    run = ev.json('plan.json').get('run')
    for step in ('watch', 'stop-workload'):
        at, (lo, hi) = marks.get('%s %s' % (run, step), []), ev.step(step)
        if len(at) != 1 or at[0] is None or not lo - CLOCK <= at[0] <= hi + CLOCK:
            c.gap('client/kernel.log: the mark "%s %s %s" is not there once, at the time of that step' % (MARK, run, step))


PARTS = (('files', part_sums), ('plan', part_plan), ('journal', part_journal), ('state', part_state), ('smoke', part_smoke),
         ('workload', part_workload), ('watcher', part_watcher), ('failures', part_failures), ('client', part_client))


def judged(ev):
    """Every part's findings, in the fixed order. Whatever a part cannot do is a gap of that part."""
    parts = {}
    for name, fn in PARTS:
        c = Part()
        try:
            fn(ev, c)
        except Gap as e:
            c.gap(str(e))
        except Exception as e:  # hostile or broken content must not look like a FAIL (review uk5, E7)
            c.gap('the files of this part could not be judged: %s' % type(e).__name__)
        parts[name] = {'verdict': c.verdict(), 'fail': shown(c.fails), 'inconclusive': shown(c.gaps)}
    return parts


def shown(reasons):
    """A reason once, with how often it came; then the first SHOWN of a kind and the number of the
    others (review vk5, W12): a file of rubbish must not make an output of its size."""
    times = {}
    for x in reasons:
        times[x] = times.get(x, 0) + 1
    once = [plain(x) + (' (%d times)' % n if n > 1 else '') for x, n in times.items()]
    return once[:SHOWN] + (['%d more of this kind in this part are not shown' % (len(once) - SHOWN)] if len(once) > SHOWN else [])


def not_taken(root, ev, parts):
    """The files that are not the ones SHA256SUMS names, and each loss that they would tell if
    they were taken as they are (review uk5, E3). It changes no verdict."""
    changed = []
    for name in sorted(ev.sealed):
        try:
            ev.data(name)
        except Gap as e:
            if 'after the run ended' in str(e):
                changed.append(name)
    if not changed:
        return {'files': [], 'tells': []}
    known = {line for p in parts.values() for line in p['fail']}
    shadow = judged(Evidence(root, sealed=False))
    tells = [line for name, _ in PARTS for line in shadow[name]['fail'] if line not in known]
    for name in changed:  # and each RESULT line in it, wherever it stands
        try:
            lines = ev.raw(name).decode('utf-8', 'replace').splitlines()
        except Gap:
            continue
        for line in lines:
            try:
                r = json.loads(line[len('RESULT '):]) if line.startswith('RESULT ') else None
            except (ValueError, RecursionError):
                r = None
            if isinstance(r, dict) and (r.get('verdict') == 'fail' or r.get('failures')):
                failures = r['failures'] if isinstance(r.get('failures'), list) and r['failures'] else ['the verdict is fail']
                tells += [plain('%s: %s' % (name, f)) for f in failures]
    return {'files': changed, 'tells': [t for i, t in enumerate(tells) if t not in tells[:i]]}


def evaluate(root):
    """The verdict of the run and of every part, with the reasons, in a fixed order."""
    ev = Evidence(root)
    parts = judged(ev)
    verdicts = {p['verdict'] for p in parts.values()}
    verdict = FAIL if FAIL in verdicts else INCONCLUSIVE if INCONCLUSIVE in verdicts else PASS
    return {'verdict': verdict, 'parts': parts, 'notes': [plain(n) for n in ev.notes], 'not_taken': not_taken(root, ev, parts)}


def report(v):
    out = []
    for name, _ in PARTS:
        p = v['parts'][name]
        out.append('%-12s %s' % (p['verdict'], name))
        out += ['  FAIL          %s' % line for line in p['fail']] + ['  INCONCLUSIVE  %s' % line for line in p['inconclusive']]
    out += ['NOTE %s' % line for line in v['notes']]
    out += ['NOT TAKEN: a file that was changed after the sums tells a loss: %s' % line for line in v['not_taken']['tells']]
    if v['not_taken']['files']:
        out.append('NOT TAKEN, changed after the sums: %s' % ' '.join(v['not_taken']['files']))
    return '\n'.join(out + ['RESULT %s' % v['verdict'], ''])


def write_sums(root):
    """SHA256SUMS of every file that is there; never a second time: that would hide a change."""
    ev = Evidence(root)
    names = [n for n in ev.names() if n not in UNLISTED]
    if any(n.endswith('@') for n in names):
        raise Gap('%s is no plain file' % next(n for n in names if n.endswith('@'))[:-1])
    if any(not re.fullmatch(r'[A-Za-z0-9._/-]+', n) for n in names):
        raise Gap('%s is no name for a file of the evidence' % next(n for n in names if not re.fullmatch(r'[A-Za-z0-9._/-]+', n)))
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
        except OSError as e:
            out.write('REFUSED SHA256SUMS cannot be written: %s\n' % e.strerror)
            return 2
        return 0
    try:
        v = evaluate(a.evidence)
        text = json.dumps(v, sort_keys=True, indent=1) + '\n' if a.json else report(v)
    except Exception as e:  # not a verdict: status 1 would read as FAIL
        out.write('CRASHED %s: no verdict\n' % type(e).__name__)
        return CRASHED
    out.write(text)
    return EXIT[v['verdict']]


def run():
    """main, and its output written for sure: a verdict that could not be written is none."""
    try:
        code = main()
        sys.stdout.flush()
    except OSError as e:  # a full disk, a reader that is gone
        try:
            os.dup2(os.open(os.devnull, os.O_WRONLY), 1)  # so that the interpreter's own last flush cannot fail
            sys.stderr.write('NOT RUN the output could not be written: %s; no verdict\n' % e.strerror)
        except OSError:
            pass
        code = NOT_RUN
    return code


if __name__ == '__main__':
    sys.exit(run())
