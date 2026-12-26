#!/usr/bin/env python3
"""old_workspaces_judge.py DIRECTORY (task fl5, D6): the verdict on the window of a local pair of VMs.

docs/lab/Old-workspaces-pair.md, "PASS", has the rules. It reads nothing but the evidence, says
PASS only if everything that the rules want is there, and names each thing that is not. It works
as well on evidence that evidence_scrub.py has cleaned: a workspace's name may be any word.

Exit: 0 PASS, 1 FAIL, 2 usage.
"""
import json
import re
import sys
from pathlib import Path

READY_S, STOP_S = 15, 15  # those of nfs7-serve.sh; test_old_workspaces_pair.py compares them
SLACK = 2 << 20           # free bytes over the reserve that still count as full
BOOT_S = 5                # by so much a corrected clock may move the boot time
FEWEST = 50               # files; a volume that is full with less was not filled by this run
CLEAN = ('clean-1', 'clean-2', 'clean-3')
RESTARTS = CLEAN + ('kill', 'clean-4', 'snapshot')
STARTS = ('begin',) + RESTARTS
STEPS = ('begin', 'full') + RESTARTS + ('end',)
CHECKS = ('full',) + RESTARTS
# Whose turn it was, from the first change to the last.
TURNS = (['freebsd facts', 'rocky facts', 'freebsd setup', 'freebsd install', 'freebsd begin', 'rocky setup', 'rocky ready',
          'rocky stage', 'rocky fill', 'freebsd full', 'rocky check'] +
         [t for s in RESTARTS for t in ('freebsd ' + s, 'rocky check')] + ['rocky unstage', 'freebsd end'])
REMOVED = re.compile(r'INFO removed a workspace of an earlier start volume=\S+ workspace=(\S+) marker=([A-Z]+) files=\d+ bytes=\d+$')
STAYS = re.compile(r'INFO a workspace of an earlier start stays volume=\S+ workspace=(\S+) reason="it did not stop cleanly: evidence ')


class Missing(Exception):
    """The evidence does not have what a rule asks about."""


class Step:
    """What old-workspaces-pair.sh wrote in one step."""

    def __init__(self, name, text):
        self.name, self.read, self.status = name, {}, None
        self.spaces = {'BEFORE': {}, 'KILLED': {}, 'AFTER': {}}
        self.states, self.log = [], []
        lines = text.splitlines()
        self.ok = bool(lines) and lines[-1] == 'RESULT OK ' + name
        for line in lines:
            kind, _, rest = line.partition(' ')
            if kind == 'READ':
                key, _, value = rest.partition(' ')
                if key in self.read:
                    raise Missing('%s: two readings of %s' % (name, key))
                self.read[key] = value.strip()
            elif kind in self.spaces:
                self.space(self.spaces[kind], rest.split())
            elif kind == 'STATE':
                self.states.append(json.loads(rest))
            elif kind == 'STATUS':
                self.status = json.loads(rest)
            elif kind == 'LOG':
                self.log.append(rest)

    def space(self, into, words):
        if len(words) != 9 or words[1::2] != ['marker', 'progress', 'files', 'bytes'] or words[0] in into:
            raise Missing('%s: a workspace is not to be read: %s' % (self.name, ' '.join(words)))
        into[words[0]] = dict(zip(words[1::2], words[2::2]))

    def number(self, key):
        if not re.fullmatch(r'[0-9]{1,18}', self.read.get(key, '')):
            raise Missing('%s: no number %s' % (self.name, key))
        return int(self.read[key])

    def said(self, key):
        """A number of nfs-status."""
        value = (self.status or {}).get(key)
        if type(value) is not int:
            raise Missing('%s: nfs-status has no %s' % (self.name, key))
        return value

    def removed(self):
        """{workspace: marker} of the log's lines."""
        return {m[1]: m[2] for m in map(REMOVED.search, self.log) if m}


class Evidence:
    def __init__(self, directory):
        self.dir = Path(directory)
        self.steps = {s: Step(s, self.text(s + '.txt')) for s in STEPS}
        self.plan = dict(line.split(' ', 1) for line in self.text('plan.txt').splitlines())
        self.config = json.loads(self.text('config.json'))
        self.acked = self.files('rocky-fill.txt')

    def text(self, name):
        try:
            return (self.dir / name).read_text(errors='replace')
        except OSError:
            raise Missing('no %s' % name) from None

    def files(self, name):
        """{file: (size, sha256)} of Rocky's lines."""
        found = {}
        for line in self.text(name).splitlines():
            words = line.split()
            if words[:1] != ['FILE']:
                continue
            if len(words) != 4 or words[1] in found or not words[2].isdigit() or not re.fullmatch('[0-9a-f]{64}', words[3]):
                raise Missing('%s: a line is not to be read' % name)
            found[words[1]] = (int(words[2]), words[3])
        return found


# --- the rules: each yields what is wrong ------------------------------------------------------------

def order(e):
    """Every turn once, in the order of the sheet, and each with exit 0."""
    turns = [line.split() for line in e.text('turns.txt').splitlines()]
    if [' '.join(t[1:3]) for t in turns] != TURNS or any(len(t) != 4 or t[3] != '0' for t in turns):
        yield 'turns.txt is not the order of the sheet, each with exit 0'
    for name, step in e.steps.items():
        if not step.ok:
            yield '%s did not end with RESULT OK' % name


def program(e):
    if e.config.get('remove_old_workspaces') is not True or e.config.get('trim'):
        yield 'the configuration does not have remove_old_workspaces on and trim off'
    want = e.plan.get('homelabfs.freebsd', '')
    for s in STARTS:
        if not want or (e.steps[s].status or {}).get('binary_sha256') != want:
            yield '%s: the daemon is not the program of the plan' % s


def one_life(e):
    """One boot, one supervisor, and each daemon follows the one before."""
    first, before = e.steps['begin'], None
    for s in STEPS:
        step = e.steps[s]
        if abs(step.number('boot') - first.number('boot')) > BOOT_S:
            yield '%s: the VM has booted since begin' % s
        if s in RESTARTS or s == 'end':
            if step.number('old_pid') != before:
                yield '%s: the daemon before it is not the one of the last start' % s
        if s in STARTS:
            if step.number('supervisor') != first.number('supervisor') or step.number('pid') == before:
                yield '%s: another supervisor, or no new daemon' % s
            before = step.number('pid')


def readings(e):
    """The free bytes of each start decide nothing but in full, and the task wants them."""
    for s in STARTS:
        for when in ('served', 'settled'):
            e.steps[s].number('free_' + when)
    return ()


def seconds(step):
    """(stop or None, start), one more than read: the clock has whole seconds."""
    asked, launched, served = (step.number(k) for k in ('asked', 'launched', 'served'))
    if not asked <= launched <= served:
        raise Missing('%s: the times are not in order' % step.name)
    return (launched - asked + 1 if step.name in CLEAN + ('clean-4', 'snapshot') else None), served - launched + 1


def limits(e):
    for s in STARTS:
        step = e.steps[s]
        stop, start = seconds(step)
        if start > READY_S:
            yield '%s: the start took up to %d s, over %d' % (s, start, READY_S)
        if stop is not None and stop > STOP_S:
            yield '%s: the stop took up to %d s, over %d' % (s, stop, STOP_S)
        last = step.states[-1] if step.states else {}
        # nfs-status says "serving" only with a stage, which the guest takes after begin.
        if last.get('supervisor') != 'serving' or last.get('pid') != step.number('pid') or (s != 'begin' and (step.status or {}).get('serving') is not True):
            yield '%s: the new daemon does not serve at the end of the step' % s


def signals(e):
    for s in RESTARTS:
        step, states = e.steps[s], [x.get('supervisor') for x in e.steps[s].states]
        if step.read.get('signal_supervisor') != 'HUP':
            yield '%s: no SIGHUP' % s
        if s == 'kill':
            reasons = [x.get('reason', '') for x in step.states if x.get('supervisor') == 'refusing']
            if step.read.get('signal_daemon') != 'KILL' or len(reasons) != 1 or 'signal: killed' not in reasons[0]:
                yield 'kill: the supervisor does not say that a SIGKILL ended the daemon'
        elif 'signal_daemon' in step.read or states != ['ending', 'starting', 'starting', 'serving']:
            yield '%s: not a clean restart: %s' % (s, states)
    end = e.steps['end']
    if end.read.get('signal_supervisor') != 'TERM' or not any('export supervisor stopped; no stage is recorded' in x for x in end.log):
        yield 'end: the supervisor did not stop cleanly'


def full(e):
    fill, step = e.text('rocky-fill.txt').splitlines(), e.steps['full']
    if not any(re.fullmatch(r'REFUSED \S+ 4096 ENOSPC', x) for x in fill):
        yield 'full: no file of 4 KiB got ENOSPC'
    if len(e.acked) < FEWEST:
        yield 'full: only %d files were acknowledged' % len(e.acked)
    if step.number('free_settled') > step.said('reserve_bytes') + SLACK:
        yield 'full: the dataset has room: %d bytes over the reserve' % (step.number('free_settled') - step.said('reserve_bytes'))
    if step.said('used_bytes') + SLACK > step.said('logical_bytes'):
        yield "full: the volume's budget is used up, so the dataset may not be what was full"


def kept_files(e):
    for s in CHECKS:
        name = 'rocky-check-%s.txt' % s
        text, back = e.text(name).splitlines(), e.files(name)
        lost = sorted(n for n in e.acked if back.get(n) != e.acked[n])
        if lost:
            yield '%s: %d ACKNOWLEDGED FILES ARE LOST OR CHANGED, first %s' % (s, len(lost), lost[0])
        if set(back) - set(e.acked) or any(x.startswith(('UNREAD', 'EXTRA')) for x in text):
            yield '%s: names that do not belong there, or files that were not read' % s


def only(step, when):
    names = list(step.spaces[when])
    if len(names) != 1:
        raise Missing('%s: %d workspaces %s, want 1' % (step.name, len(names), when))
    return names[0]


def goes(step, removed, own):
    """After the start only its own workspace is there, and log and status name what went."""
    if step.removed() != removed:
        yield '%s: the log names %s as removed, want %s' % (step.name, step.removed(), removed)
    if (step.said('old_workspaces_removed'), step.said('old_workspaces_kept')) != (len(removed), 0):
        yield '%s: nfs-status does not say that %d went and none stays' % (step.name, len(removed))
    if step.spaces['AFTER'][own]['marker'] != 'WORKSPACE' or step.read.get('last_AFTER') != own:
        yield '%s: the marker or LAST does not say that the new workspace serves' % step.name


def old_go(e):
    own = only(e.steps['begin'], 'AFTER')
    for s in CLEAN + ('kill', 'clean-4', 'snapshot'):
        step = e.steps[s]
        if s == 'kill':
            own = next(iter(set(step.spaces['AFTER']) - {own}), own)
            continue
        old = {own: 'STOPPED'}
        if s == 'clean-4':
            old[only(e.steps['kill'], 'BEFORE')] = 'WORKSPACE'
        if set(step.spaces['BEFORE']) != set(old):
            yield '%s: other workspaces before it than the last start left' % s
        new = only(step, 'AFTER')
        if new in old:
            yield '%s: the start has no workspace of its own' % s
        yield from goes(step, old, new)
        own = new
    end = e.steps['end'].spaces['AFTER']
    if list(end) != [own] or end[own]['marker'] != 'STOPPED':
        yield 'end: the last workspace is not marked STOPPED'


def evidence_stays(e):
    step = e.steps['kill']
    dead = only(step, 'BEFORE')
    was, now = step.spaces['KILLED'].get(dead), step.spaces['AFTER'].get(dead)
    if was is None or now != was or was['marker'] != 'WORKSPACE' or was['progress'] != 'yes' or int(was['files']) < len(e.acked):
        yield 'kill: the killed workspace is not there as the kill left it: %s, then %s' % (was, now)
    if len(step.spaces['AFTER']) != 2 or step.removed():
        yield 'kill: not exactly the killed workspace and the new one are there'
    if [m[1] for m in map(STAYS.search, step.log) if m] != [dead]:
        yield 'kill: the log does not say that it stays as evidence'
    if (step.said('old_workspaces_removed'), step.said('old_workspaces_kept')) != (0, 1):
        yield 'kill: nfs-status does not say that one stays'


def snapshot(e):
    step = e.steps['snapshot']
    if not re.fullmatch(r'\S+@pair', step.read.get('snapshots', '')):
        yield 'snapshot: it is not there, or not alone'
    if step.number('held_by_snapshots_settled') == 0:
        yield 'snapshot: it holds no space'
    for s in STARTS[:-1]:
        if e.steps[s].number('held_by_snapshots_settled'):
            yield '%s: a snapshot was there already' % s


RULES = (order, program, one_life, readings, limits, signals, full, kept_files, old_go, evidence_stays, snapshot)


# --- the verdict -------------------------------------------------------------------------------------

def judge(directory):
    """(what is wrong, the evidence or None). Nothing wrong means PASS."""
    try:
        e = Evidence(directory)
    except (Missing, ValueError) as err:
        return ['the evidence is not whole: %s' % err], None
    wrong = []
    for rule in RULES:
        try:
            wrong += rule(e)
        except (Missing, ValueError, KeyError, TypeError, AttributeError) as err:
            wrong.append('%s: the evidence does not answer it: %s %s' % (rule.__name__, type(err).__name__, err))
    return wrong, e


def table(e):
    """The readings of each start, as Markdown. Only after a PASS is every one of them there."""
    mib = lambda n: '%.1f' % (n / (1 << 20))
    rows = ['| Start | PID | Workspaces before, after | Free MiB when it serves, when settled | Stop, at most s | Start, at most s | Removed, by the log | Files the same |',
            '|---|---:|---|---|---:|---:|---|---:|']
    for s in STARTS:
        step = e.steps[s]
        stop, start = seconds(step)
        gone = ', '.join('%s (%s)' % x for x in step.removed().items()) or '-'
        same = len(e.files('rocky-check-%s.txt' % s)) if s in CHECKS else '-'
        rows.append('| `%s` | %d | %d, %d | %s, %s | %s | %d | %s | %s |' % (
            s, step.number('pid'), len(step.spaces['BEFORE']), len(step.spaces['AFTER']), mib(step.number('free_served')),
            mib(step.number('free_settled')), stop or '-', start, gone, same))
    return '\n'.join(rows)


def main(argv):
    if len(argv) != 1 or argv[0].startswith('-') or not Path(argv[0]).is_dir():
        print(__doc__, file=sys.stderr)
        return 2
    wrong, e = judge(argv[0])
    for w in wrong:
        print('WRONG', w)
    if wrong:
        print('RESULT FAIL old-workspaces-pair: %d rules or readings' % len(wrong))
        return 1
    print(table(e))
    print('RESULT PASS old-workspaces-pair, a local pair, not f3: %d starts, %d acknowledged files, all there after each' % (len(STARTS), len(e.acked)))
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
