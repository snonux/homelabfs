#!/usr/bin/env python3
"""old_workspaces_judge.py DIRECTORY (task fl5, D6): the verdict on the window of a local pair of VMs.

docs/lab/Old-workspaces-pair.md, "PASS", has the rules. It reads nothing but the evidence, says
PASS only if everything that the rules want is there, and names each thing that is not. It works
as well on evidence that evidence_scrub.py has cleaned: a workspace's name may be any word.

The logs are read whole (old_workspaces_log.py): a line that nobody expected is a FAIL, whatever its level.

The verdict has two halves: data and evidence, and time. The start after two kills in a row is only measured: over the
limit, or refused once, it is told, each by its name, also in the line of a PASS, and makes no FAIL. The runs before task 7m5 have no such step, and no load.

Exit: 0 PASS, 1 FAIL, 2 usage.
"""
import hashlib
import json
import re
import sys
from pathlib import Path

import old_workspaces_log as logs

READY_S, STOP_S = 15, 15  # those of nfs7-serve.sh; test_old_workspaces_pair.py compares them
SLACK = 2 << 20           # free bytes over the reserve that still count as full
BOOT_S = 5                # by so much a corrected clock may move the boot time
CLOCK_S = 60              # so far apart the clocks of the two VMs may be. The certificates begin an hour before they are made
SLIP_S = 30               # by so much a VM's clock may slip against the laptop's in the whole run
MARGIN_S = 5              # between the two VMs in the one turn `writes`, where both clocks are set against the laptop's afresh: whole seconds, two connections, a slip
EIO_S = 30                # so long after the kill Rocky's client may take to get its error
FEWEST = 50               # files; a volume that is full with less was not filled by this run
CLEAN = ('clean-1', 'clean-2', 'clean-3')
NEW = ('first-kill', 'second-kill', 'room', 'writes', 'written', 'clean-5')  # what the runs before task 7m5 do not have: their plan has no line "steps"
KILLS = ('kill', 'first-kill', 'second-kill')  # each with a start in the same step
MEASURED = ('second-kill',)  # where a start over READY_S is a measurement: the sheet says so before the run
ORDER = CLEAN + ('kill', 'clean-4', 'snapshot', 'held', 'freed') + NEW
RESTARTS = tuple(s for s in ORDER if s not in ('room', 'writes'))
AFTER_REFUSING = ('freed', 'written')  # no daemon is there before them
REREADS = ('written', 'clean-5')
MORE = 384 << 20          # by so much `room` makes the quota larger; the script's MORE
FEWEST_WRITES, WRITES_S = 100, 60  # before the kill of `writes`: so long, that the index has committed some of them
FORM = '2'
STOPPING = CLEAN + ('clean-4', 'snapshot', 'held', 'clean-5')  # SIGHUP to a supervisor whose daemon serves
STARTS = ('begin',) + tuple(s for s in RESTARTS if s != 'held')
STEPS = ('begin', 'full') + ORDER + ('end',)
CHECKS = ('full',) + STARTS[1:]
SYSTEMS = {'freebsd': r'^OK release 15\.1-\S+$', 'rocky': r'^OK release (rocky 9\.9|9\.9 rocky),'}


class Missing(Exception):
    """The evidence does not have what a rule asks about."""


def turns_of(order_):
    """Whose turn it was, from the first look to the last change."""
    return (['freebsd facts', 'rocky facts', 'freebsd setup', 'freebsd install', 'freebsd begin', 'rocky setup', 'rocky ready',
             'rocky stage', 'rocky fill', 'freebsd full', 'rocky check'] +
            [t for s in order_ for t in ['freebsd ' + s] + ['rocky write'] * (s == 'writes') + ['rocky check'] * (s in CHECKS) +
             ['rocky reread'] * (s in REREADS)] + ['rocky unstage', 'freebsd end'])


class Step:
    """What old-workspaces-pair.sh wrote in one step."""

    def __init__(self, name, text):
        self.name, self.read, self.status = name, {}, None
        self.spaces = {'BEFORE': {}, 'KILLED': {}, 'LEFT': {}, 'AFTER': {}}
        self.states, self.said, self.log, self.cpu, self.disk = [], [], [], [], []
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
                self.said.append(rest)
                self.states.append(json.loads(rest))
            elif kind == 'STATUS':
                self.status = json.loads(rest)
            elif kind in ('LOG', 'CPU', 'DISK'):
                {'LOG': self.log, 'CPU': self.cpu, 'DISK': self.disk}[kind].append(rest)

    def space(self, into, words):
        if len(words) != 9 or words[1::2] != ['marker', 'progress', 'files', 'bytes'] or words[0] in into:
            raise Missing('%s: a workspace is not to be read: %s' % (self.name, ' '.join(words)))
        into[words[0]] = dict(zip(words[1::2], words[2::2]))

    def number(self, key):
        if not re.fullmatch(r'[0-9]{1,18}', self.read.get(key, '')):
            raise Missing('%s: no number %s' % (self.name, key))
        return int(self.read[key])

    def said_by_status(self, key):
        """A number of nfs-status."""
        value = (self.status or {}).get(key)
        if type(value) is not int:
            raise Missing('%s: nfs-status has no %s' % (self.name, key))
        return value


class Evidence:
    def __init__(self, directory):
        self.dir = Path(directory)
        self.plan = dict(line.split(' ', 1) for line in self.text('plan.txt').splitlines())
        if self.plan.get('steps', FORM) != FORM:
            raise Missing('plan.txt names steps that this judge does not know')
        self.old = 'steps' not in self.plan
        self.starts, self.checks, self.restarts, self.names, self.order = map(self.only, (STARTS, CHECKS, RESTARTS, STEPS, ORDER))
        self.steps = {s: Step(s, self.text(s + '.txt')) for s in self.names}
        self.config = json.loads(self.text('config.json'))
        self.turns = [line.split() for line in self.text('turns.txt').splitlines()]
        self.acked = self.files('rocky-fill.txt')
        self.loads = self.load()
        self.wrote = ([], []) if self.old else self.writes()

    def only(self, names):
        """The steps of these that this evidence must have."""
        return tuple(s for s in names if not (self.old and s in NEW))

    def text(self, name):
        try:
            return (self.dir / name).read_text(errors='replace')
        except OSError:
            raise Missing('no %s' % name) from None

    def writes(self):
        """([(n, name, offset, size, sha256)] of the writes that were acknowledged, the same with the error of the one that was not)."""
        found = {'WROTE': [], 'CUT': []}
        for line in self.text('rocky-write.txt').splitlines():
            m = re.fullmatch(r'(WROTE|CUT) (\d{1,6}) (w[a-z0-9]+) (\d{1,9}) (\d{1,9}) ([0-9a-f]{64})( [A-Z0-9]+)?', line)
            if m and (m[1] == 'CUT') == bool(m[7]):
                found[m[1]].append((int(m[2]), m[3], int(m[4]), int(m[5]), m[6]) + ((m[7].strip(),) if m[7] else ()))
            elif line.startswith(('WROTE', 'CUT')):
                raise Missing('rocky-write.txt: a line is not to be read')
        return found['WROTE'], found['CUT']

    def load(self):
        """[(step, {what: number})] of load.txt, in its order. No number of it is ever needed."""
        try:
            lines = self.text('load.txt').splitlines()
        except Missing:
            return []
        return [(x.split(' ', 1)[0], {k: float(v) for k, v in re.findall(r' (\S+)=(\d{1,12}(?:\.\d{1,6})?)(?= |$)', x)}) for x in lines if x.strip()]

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

def turn_files(order_=ORDER):
    """The evidence file of each turn, in the order of turns_of."""
    names = {'check': iter(['full'] + [s for s in order_ if s in CHECKS]), 'reread': iter([s for s in order_ if s in REREADS])}
    for who, action in (t.split() for t in turns_of(order_)):
        if action in names:
            yield 'rocky-%s-%s.txt' % (action, next(names[action]))
        else:
            yield action + '.txt' if action in STEPS else '%s-%s.txt' % (who, action)


def order(e):
    """Every turn once, in the order of the sheet, each with exit 0 and its last line."""
    if [' '.join(t[1:3]) for t in e.turns] != turns_of(e.order) or any(len(t) != 6 or t[3] != '0' for t in e.turns):
        yield 'turns.txt is not the order of the sheet, each with exit 0'
    size = sum(n for n, _ in e.acked.values())
    want = {'fill': 'RESULT OK fill: %d files, %d bytes acknowledged' % (len(e.acked), size), 'check': 'RESULT OK check: %d files read' % len(e.acked),
            'write': 'RESULT OK write: %d writes acknowledged' % len(e.wrote[0]), 'reread': 'RESULT OK reread: %d places read' % len({x[1:4] for x in e.wrote[0] + e.wrote[1]})}
    for turn, name in zip(turns_of(e.order), turn_files(e.order)):
        action = turn.split()[1]
        last = (e.text(name).splitlines() or [''])[-1]
        if name in ('freebsd-setup.txt', 'freebsd-install.txt'):
            good = last.startswith('OK ')
        elif action in want:
            good = last == want[action]
        else:
            good = last.startswith('RESULT OK ' + action)
        if not good:
            yield '%s did not end with its RESULT OK, or that counts other files than are listed: %s' % (name[:-4], last[:80])


def facts(e):
    for who, system in SYSTEMS.items():
        text = e.text(who + '-facts.txt')
        if not re.search(system, text, re.M) or re.search('^BAD', text, re.M):
            yield '%s-facts.txt: another system than the sheet names, or a fact is BAD' % who


def belongs(e):
    """Both sides and the plan are of one run. Each file's bytes are made from the run and its name, so its hash says so too."""
    run, dataset = e.plan.get('run', ''), e.plan.get('dataset', '')
    if not run or not dataset.endswith('/hfs-' + run):
        yield 'plan.txt does not name its run and its dataset'
    for s, step in e.steps.items():
        if (step.read.get('run'), step.read.get('dataset')) != (run, dataset):
            yield '%s: it is of another run or dataset than the plan' % s
    for name in turn_files(e.order):
        if name.startswith('rocky-') and 'READ run %s' % run not in e.text(name).splitlines():
            yield '%s: it is of another run than the plan' % name
    for name, (size, digest) in e.acked.items():
        if hashlib.sha256(hashlib.shake_128(('%s %s' % (run, name)).encode()).digest(size)).hexdigest() != digest:
            yield 'rocky-fill.txt: %s has not the bytes of this run' % name
            break
    if e.steps['full'].read.get('quota') != e.plan.get('quota'):
        yield 'full: the quota is not that of the plan'


def program(e):
    if e.config.get('remove_old_workspaces') is not True or e.config.get('trim'):
        yield 'the configuration does not have remove_old_workspaces on and trim off'
    want = e.plan.get('homelabfs.freebsd', '')
    for s in e.starts:
        if not want or (e.steps[s].status or {}).get('binary_sha256') != want:
            yield '%s: the daemon is not the program of the plan' % s


def offsets(turns, texts):
    """{who: by how many seconds its clock is ahead of the laptop's}, from the two facts; None without a clock."""
    found = {}
    for turn in turns:
        words = turn.split() if isinstance(turn, str) else turn
        clock = re.search(r'^READ clock (\d{1,12})$', texts.get(words[1], ''), re.M)
        if words[2] == 'facts' and clock:
            found[words[1]] = int(clock[1]) - (int(words[4]) + int(words[5])) / 2
    return found if len(found) == 2 else None


def clocks_apart(turns, texts):
    found = offsets(turns, texts)
    return None if found is None else round(abs(found['freebsd'] - found['rocky']))


def when(e):
    """The clocks agree, and what a step says of its time lies in the turn in which the driver had it."""
    texts = {who: e.text(who + '-facts.txt') for who in SYSTEMS}
    ahead = offsets(e.turns, texts)
    if ahead is None or clocks_apart(e.turns, texts) > CLOCK_S:
        yield 'the clocks of the two VMs are more than %d s apart, or were not read' % CLOCK_S
        return
    before = last = 0
    rocky_start = None
    freebsd = []
    for turn, name in zip(e.turns, turn_files(e.order)):
        began, ended = int(turn[4]), int(turn[5])
        if name == 'rocky-write.txt':
            if not began <= last <= ended:
                yield '%s: Rocky did not write while the step beside it ran' % name
        elif not before <= began <= ended:
            yield '%s: its turn is not after the one before' % name
        before, last = max(before, ended), began
        if name[:-4] in e.names:
            times = times_of(e.steps[name[:-4]])
        elif name.startswith('rocky-'):
            times = [int(x) for x in re.findall(r'^READ (?:clock|first|cut) (\d{1,12})$', e.text(name), re.M)]
        else:
            continue
        # The first of them was read as the turn began.
        low, high = began + ahead[turn[1]] - SLIP_S, ended + ahead[turn[1]] + SLIP_S
        if not times or times != sorted(times) or not low <= times[0] <= began + ahead[turn[1]] + SLIP_S or times[-1] > high:
            yield '%s: its times are not those of its turn' % name
        # A common offset at both ends need not hold at the kill or error.
        # Use a single margin across FreeBSD's initial and adjacent readings,
        # never a fresh allowance for each successive pair. one_life checks
        # that these steps still have the boot time recorded at begin.
        if not e.old and name in ('begin.txt', 'room.txt', 'writes.txt'):
            freebsd.extend((times[0] - began, times[-1] - ended))
            if name == 'writes.txt':
                yield from freebsd_write_clock(e.steps['writes'], freebsd, began, ended)
        if name in ('rocky-write.txt', 'rocky-check-written.txt'):
            clocks = re.findall(r'^READ clock (\d{1,12})$', e.text(name), re.M)
            if len(clocks) != 1:
                yield '%s: expected one Rocky clock reading' % name
            elif name == 'rocky-write.txt':
                rocky_start = int(clocks[0]) - began
            elif rocky_start is None or abs(int(clocks[0]) - began - rocky_start) > MARGIN_S:
                yield 'rocky-write.txt: its times are not consistent with the next Rocky clock'


def freebsd_write_clock(step, offsets, began, ended):
    """The signal precedes the turn's return. Charge that delay to the same
    five seconds as the connections. The live daemon samples bound both ends
    independently of the step timestamps."""
    pid = step.number('old_pid')
    live = [int(m[1]) for line in step.cpu if (m := re.match(r'^(\d{1,12}) pid %d age \d+ ' % pid, line))]
    if not live or live != sorted(live):
        yield 'writes: FreeBSD clock has no ordered CPU readings of the live daemon'
        return
    signal = step.number('killed')
    readings = [*offsets, signal - ended, live[0] - began, live[-1] - ended]
    if max(readings) - min(readings) > MARGIN_S:
        yield 'writes: FreeBSD clock disagrees with the end of room, begin, the signal or the live daemon readings'


def times_of(step):
    """The step's times in the order in which they must be. Of a start that was asked for, each is needed."""
    keys = ['step_began'] + [k for k in ('writes_seen', 'killed') if k in step.read]
    for again in ('_refused', ''):
        if 'asked' + again in step.read:
            keys += [k + again for k in ('asked', 'launched', 'served')]
    return [step.number(k) for k in keys + ['looked'] * ('looked' in step.read) + ['step_ended']]


def one_life(e):
    """One boot, one supervisor, and each daemon follows the one before."""
    first, before = e.steps['begin'], None
    for s in e.names:
        step = e.steps[s]
        if abs(step.number('boot') - first.number('boot')) > BOOT_S:
            yield '%s: the VM has booted since begin' % s
        if s in AFTER_REFUSING:
            if step.read.get('old_pid') != 'none':
                yield '%s: a daemon was there before it' % s
        elif s in RESTARTS + ('writes', 'end'):
            if step.number('old_pid') != before:
                yield '%s: the daemon before it is not the one of the last start' % s
        if s in e.starts:
            if step.number('supervisor') != first.number('supervisor') or step.number('pid') == before:
                yield '%s: another supervisor, or no new daemon' % s
            before = step.number('pid')


def readings(e):
    """What decides nothing by itself: the free bytes, and the load, without which a red of limits says little."""
    for s in e.starts:
        step = e.steps[s]
        for name in ('free_served', 'free_settled'):
            step.number(name)
        daemon(step)
        if not step.cpu or not samples(step):
            yield '%s: no readings of CPU or disk' % s
    if not e.steps['begin'].read.get('cpu_of_sha256_256mib') or e.steps['begin'].number('ncpu') < 1:
        yield 'begin: no reading of what the CPU can do'


def daemon(step):
    """(PID, age, CPU seconds) of the new daemon when it began to serve, by ps."""
    m = re.fullmatch(r'pid (\d+) age (\d+) time ((?:\d+:)*\d+(?:\.\d+)?)', step.read.get('daemon_served', ''))
    if not m:
        raise Missing('%s: no reading of the daemon' % step.name)
    return int(m[1]), int(m[2]), clock_time(m[3])


def clock_time(text):
    """The seconds of ps's [[H:]M:]S."""
    found = 0.0
    for part in text.split(':'):
        found = found * 60 + float(part)
    return found


def seconds(step):
    """(stop or None, start), one more than read: the clock has whole seconds. The daemon's age by ps
    counts if it is more than what the script saw: a VM that stalls sees the launch late."""
    asked, launched, served = (step.number(k) for k in ('asked', 'launched', 'served'))
    if not asked <= launched <= served:
        raise Missing('%s: the times are not in order' % step.name)
    pid, age, _ = daemon(step)
    if step.name != 'held' and pid != step.number('pid'):
        raise Missing('%s: ps read another daemon' % step.name)
    if age > served - asked + 1:
        raise Missing('%s: by ps the daemon is older than the signal that asked for it' % step.name)
    launched = max(asked, min(launched, served - age))
    return (launched - asked + 1 if step.name in STOPPING else None), served - launched + 1


def space_comes_back(e):
    """What the key is for: what went after the start is free again, but under a snapshot. A file takes no less than its bytes."""
    for s in e.starts:
        step = e.steps[s]
        late = set(logs.removed(step.log)) - set(logs.removed(step.log, before_serving=True))
        if s == 'snapshot' or not late:
            continue
        # Of one whose removal had begun before the start, only the rest is still to come.
        begun = {w for w, marker in logs.removed(step.log).items() if marker == 'REMOVING'}
        want = sum(logs.bytes_of(step.log, w) if w in begun else int(step.spaces['BEFORE'][w]['bytes']) for w in late) - SLACK
        least = min([step.number('free_served')] + [int(m[1]) for m in (re.search(r' free (\d+)$', line) for line in step.cpu) if m])
        came = step.number('free_settled') - least
        if came < want:
            yield '%s: the space of what it removed did not come back: %d bytes of at least %d' % (s, came, want)


def limits(e):
    """The time, and nothing else: parts_of tells it from the rest by this rule."""
    for s in e.starts:
        stop, start = seconds(e.steps[s])
        if start > READY_S and s not in MEASURED:
            yield '%s: the start took up to %d s, over %d' % (s, start, READY_S)
        if stop is not None and stop > STOP_S:
            yield '%s: the stop took up to %d s, over %d' % (s, stop, STOP_S)


def reminders(e):
    """The supervisor's reminder that a daemon is still starting belongs to a start that was as long, and to that daemon."""
    for s in e.starts:
        step = e.steps[s]
        pids = [m[1] for m in map(logs.LONG.fullmatch, step.log) if m]
        began = min(int(step.read[k]) for k in ('asked', 'asked_refused') if k in step.read)
        if len(pids) * logs.REMINDER_S > step.number('served') - began + 2 or not set(pids) <= set(re.findall(r'"supervisor":"starting",.*"pid":(\d+)', '\n'.join(step.said))):
            yield '%s: the supervisor says that a start takes long, and it was not so, or another daemon' % s


def serving(e):
    for s in e.starts:
        step = e.steps[s]
        whole = logs.took(step.log)
        if s != 'begin' and (whole is None or whole > step.number('served') - step.number('asked') + 2):
            yield "%s: the supervisor's log has %s s from the signal to serving, more than the script saw" % (s, whole)
        last = step.states[-1] if step.states else {}
        # nfs-status says "serving" only with a stage, which the guest takes after begin.
        if last.get('supervisor') != 'serving' or last.get('pid') != step.number('pid') or (s != 'begin' and (step.status or {}).get('serving') is not True):
            yield '%s: the new daemon does not serve at the end of the step' % s


def refused(step):
    """Whether the first start of the step was refused, so that there was a second one. Only second-kill goes on after that."""
    return 'asked_refused' in step.read


def signals(e):
    for s in e.restarts:
        step, states = e.steps[s], [x.get('supervisor') for x in e.steps[s].states]
        if step.read.get('signal_supervisor') != 'HUP':
            yield '%s: no SIGHUP' % s
        want = ['ending', 'starting', 'starting', 'serving']
        if s in KILLS:
            reasons = [x.get('reason', '') for x in step.states if x.get('supervisor') == 'refusing']
            if step.read.get('signal_daemon') != 'KILL' or len(reasons) != 1 + refused(step) or 'signal: killed' not in reasons[0]:
                yield '%s: the supervisor does not say that a SIGKILL ended the daemon, and nothing else' % s
            if refused(step) and (states != ['refusing', 'starting'] * 2 + ['serving'] or step.read.get('signal_supervisor_refused') != 'HUP'):
                yield '%s: not one refused start and then one that serves: %s' % (s, states)
            continue
        if s == 'held':
            want[-1] = 'refusing'
        if s in AFTER_REFUSING:
            want = want[-2:]
        if 'signal_daemon' in step.read or states != want:
            yield '%s: not a clean restart, want %s: %s' % (s, want, states)
    if e.steps['end'].read.get('signal_supervisor') != 'TERM':
        yield 'end: no SIGTERM to the supervisor'


def log(e):
    yield from logs.whole(e.text('supervise.log').splitlines(), [(s, e.steps[s].log) for s in e.names])
    if e.text('state.log').splitlines() != [line for s in e.names for line in e.steps[s].said]:
        yield 'state.log: the supervisor said something between the steps, or the steps are not of this log'
    yield from logs.etcd(e.text('etcd.log').splitlines())


def full(e):
    fill, step = e.text('rocky-fill.txt').splitlines(), e.steps['full']
    if not any(re.fullmatch(r'REFUSED \S+ 4096 ENOSPC', x) for x in fill):
        yield 'full: no file of 4 KiB got ENOSPC'
    if len(e.acked) < FEWEST:
        yield 'full: only %d files were acknowledged' % len(e.acked)
    over = step.number('free_settled') - step.said_by_status('reserve_bytes')
    if over > SLACK:
        yield 'full: the dataset has room: %d bytes over the reserve' % over
    if step.said_by_status('used_bytes') + SLACK > step.said_by_status('logical_bytes'):
        yield "full: the volume's budget is used up, so the dataset may not be what was full"


def kept_files(e):
    for s in e.checks:
        name = 'rocky-check-%s.txt' % s
        text, back = e.text(name).splitlines(), e.files(name)
        lost = sorted(n for n in e.acked if back.get(n) != e.acked[n])
        if lost:
            yield '%s: %d ACKNOWLEDGED FILES ARE LOST OR CHANGED, first %s' % (s, len(lost), lost[0])
        if set(back) - set(e.acked) or any(x.startswith(('UNREAD', 'EXTRA')) for x in text):
            yield '%s: names that do not belong there, or files that were not read' % s


def goes(step, removed, own, files):
    """After the start only its own workspace is there, and log and status name what went."""
    named = logs.removed(step.log)
    if named != removed:
        yield '%s: the log names %s as removed, want %s' % (step.name, named, removed)
    if (step.said_by_status('old_workspaces_removed'), step.said_by_status('old_workspaces_kept')) != (len(removed), 0):
        yield '%s: nfs-status does not say that %d went and none stays' % (step.name, len(removed))
    yield from serves(step, own, files)


def serves(step, own, files):
    new = step.spaces['AFTER'][own]
    if new['marker'] != 'WORKSPACE' or step.read.get('last_AFTER') != own:
        yield '%s: the marker or LAST does not say that the new workspace serves' % step.name
    if int(new['files']) < files:
        yield '%s: the workspace that serves has fewer files than the volume' % step.name


def last_named(e):
    """LAST names the workspace that served last, before each step that starts or ends a daemon, and after a start that was refused."""
    own = None
    for s in e.names:
        step = e.steps[s]
        for when_ in ['BEFORE'] * (s in RESTARTS + ('writes', 'end')) + ['KILLED'] * ('signal_daemon' in step.read) + ['LEFT'] * refused(step):
            if step.read.get('last_' + when_) != own:
                yield '%s: LAST does not name the workspace that served last (%s)' % (s, when_)
        own = chain(e)[s][1] if s in STARTS else own


def chain(e):
    """{step: (the workspaces that must be there before, the new one)}: each start finds what the last one left."""
    found, left = {}, []
    for s in e.starts:
        step = e.steps[s]
        new = [w for w in step.spaces['AFTER'] if w not in left]
        if len(new) != 1:
            raise Missing('%s: %d new workspaces AFTER, want 1' % (s, len(new)))
        found[s] = (left, new[0])
        left = sorted(step.spaces['AFTER'])
    return found


def old_go(e):
    starts = chain(e)
    for s, (left, new) in starts.items():
        step = e.steps[s]
        if sorted(step.spaces['BEFORE']) != left:
            yield '%s: other workspaces before it than the last start left' % s
        if s in KILLS + ('written',):
            continue
        if list(step.spaces['AFTER']) != [new]:
            yield '%s: %d workspaces AFTER, want 1' % (s, len(step.spaces['AFTER']))
        old = {w: 'STOPPED' for w in left}
        if s == 'clean-4':
            old[starts['kill'][0][0]] = 'WORKSPACE'
            if logs.removed(step.log, before_serving=True) != {starts['kill'][0][0]: 'WORKSPACE'}:
                yield 'clean-4: the evidence of the kill did not go before the start, or not alone'
        if s == 'clean-5':
            old[starts['second-kill'][1]] = 'WORKSPACE'
        yield from goes(step, old, new, len(e.acked) if s in CHECKS else 0)
    last, own = e.steps[e.starts[-1]].spaces['AFTER'], starts[e.starts[-1]][1]
    end = {w: x['marker'] for w, x in e.steps['end'].spaces['AFTER'].items()}
    if end != {w: 'STOPPED' if w == own else x['marker'] for w, x in last.items()}:
        yield 'end: the last workspace is not marked STOPPED, or another one came, went or changed'


def evidence_stays(e):
    for s in e.only(('kill', 'first-kill')):
        yield from stays_after(e, e.steps[s], *chain(e)[s])


def second_kill(e):
    """Two dead ones and no room: the older one goes before the start, the newer one stays as the kill left it."""
    if e.old:
        return
    step, first = e.steps['second-kill'], chain(e)['first-kill']
    (older,), newer = first
    new = chain(e)['second-kill'][1]
    was, left, now = (step.spaces[k] for k in ('KILLED', 'LEFT', 'AFTER'))
    for w in (older, newer):
        if not is_whole(was.get(w), e):
            yield 'second-kill: %s is not there with all its files after the kill' % w
    kept = e.steps['first-kill'].spaces['AFTER'][older]
    if step.spaces['BEFORE'].get(older) != kept or was.get(older) != kept:
        yield 'second-kill: the older evidence changed after first-kill, before this start'
    if set(was) != {older, newer} or set(now) != {newer, new} or now[newer] != was[newer]:
        yield 'second-kill: not exactly the last killed workspace, as the kill left it, and the new one are there'
    if refused(step) and (left.get(newer) != was[newer] or not set(left) <= {older, newer}):
        yield 'second-kill: the refused start touched the evidence of the last kill'
    if sum(bool(logs.NO_ROOM.search(x)) for x in step.log) != refused(step):
        yield 'second-kill: a start was refused for another reason than space, or the readings do not have it'
    # Its removal has 3 s. If they cut it and the room is there all the same, the rest goes beside the daemon, as REMOVING.
    gone = logs.removed(step.log)
    if gone != {older: 'REMOVING'} and (gone != {older: 'WORKSPACE'} or gone != logs.removed(step.log, before_serving=True)):
        yield 'second-kill: the log does not say that the older evidence went alone, and that this began before the start: %s' % gone
    if logs.stays(step.log) != [newer]:
        yield 'second-kill: the log does not say that the last evidence stays'
    # The number is the daemon's own: what the refused one removed is not in it.
    if (step.said_by_status('old_workspaces_removed'), step.said_by_status('old_workspaces_kept')) != (int(not refused(step) or older in left), 1):
        yield 'second-kill: nfs-status does not say what went and that one stays'
    yield from serves(step, new, len(e.acked))


def kill_under_writes(e):
    """The daemon died in the middle of writes. Its workspace is the evidence then, and may go only if the journal has what it knows."""
    if e.old:
        return
    room, step, start = (e.steps[s] for s in ('room', 'writes', 'written'))
    if room.number('quota') != int(e.plan.get('quota', 0)) + MORE:
        yield 'room: the quota is not larger by what the sheet says'
    before, (left, new) = e.steps['second-kill'].spaces['AFTER'], chain(e)['written']
    dead = chain(e)['second-kill'][1]
    (older,) = set(left) - {dead}
    if [x.get('supervisor') for x in step.states] != ['refusing'] or 'signal: killed' not in step.states[0].get('reason', '') or step.read.get('signal_daemon') != 'KILL':
        yield 'writes: the supervisor does not say that a SIGKILL ended the daemon, and nothing else'
    if set(step.spaces['BEFORE']) != set(before) or set(step.spaces['KILLED']) != set(before) or step.spaces['KILLED'][older] != before[older]:
        yield 'writes: other workspaces than the last start left, or the older evidence was touched'
    was, now = step.spaces['KILLED'][dead], start.spaces['AFTER']
    if not is_whole(was, e) or set(now) != {dead, new} or now[dead] != was:
        yield 'written: the workspace of the daemon that died in the writes is not there as the kill left it: %s, then %s' % (was, now.get(dead))
    if logs.removed(start.log) != {older: 'WORKSPACE'} or logs.stays(start.log) != [dead]:
        yield 'written: the log does not say that the older evidence went, and the last one stays'
    if (start.said_by_status('old_workspaces_removed'), start.said_by_status('old_workspaces_kept')) != (1, 1):
        yield 'written: nfs-status does not say that one went and one stays'
    yield from serves(start, new, len(e.acked))


def written_files(e):
    """Each write that was acknowledged is there, up to the last one before the kill. The next one may be there or not."""
    if e.old:
        return
    wrote, cut = e.wrote
    if len(wrote) < FEWEST_WRITES or [x[0] for x in wrote + cut] != list(range(len(wrote) + 1)) or len(cut) != 1 or cut[0][5] != 'EIO':
        yield 'writes: want %d writes or more in their order, and then one that got EIO: %d and %s' % (FEWEST_WRITES, len(wrote), [x[5] for x in cut])
        return
    for n, name, _, size, digest in [x[:5] for x in wrote + cut]:
        if hashlib.sha256(hashlib.shake_128(('%s %s %d' % (e.plan.get('run'), name, n)).encode()).digest(size)).hexdigest() != digest:
            yield 'writes: write %d has not the bytes of this run' % n
            break
    yield from read_again(e)


def writes_time(e):
    """An I/O error counts only from the kill on, and the minute of writes only from the first one that was acknowledged.
    Compare offsets at both ends of each VM's own turn. An unexplained delay
    in setup or teardown costs a verdict just like a clock correction."""
    if e.old:
        return
    step = e.steps['writes']
    turns = {t[1]: (int(t[4]), int(t[5])) for t in e.turns if t[2] in ('write', 'writes')}
    said = {k: re.findall(r'^READ %s (\d{1,12})$' % k, e.text('rocky-write.txt'), re.M) for k in ('clock', 'first', 'cut')}
    if any(len(x) != 1 for x in said.values()):
        yield 'writes: the kill is not what ended the writes, or not known to be: Rocky says not once when it began, had its first write acknowledged and got the error'
        return
    clock, first, cut = (int(said[k][0]) for k in ('clock', 'first', 'cut'))
    start = step.number('step_began')
    killed = step.number('killed') - start + turns['freebsd'][0]
    first, failed = first - clock + turns['rocky'][0], cut - clock + turns['rocky'][0]
    if not -MARGIN_S <= failed - killed <= EIO_S:
        yield 'writes: the kill is not what ended the writes, by the clocks: the error came %d s after it, want %d to %d' % (failed - killed, -MARGIN_S, EIO_S)
    else:
        for who, opened, closed in (('freebsd', start, step.number('step_ended')), ('rocky', clock, cut)):
            began, ended = turns[who]
            change = (closed - ended) - (opened - began)
            if abs(change) > MARGIN_S:
                yield 'writes: %s clock offset changed by %d s across its turn, at most %d allowed' % (who, change, MARGIN_S)
    if step.number('killed') - step.number('writes_seen') < WRITES_S:
        yield 'writes: the kill came before the index had to commit a write'
    if killed - first < WRITES_S + MARGIN_S:
        yield 'writes: the kill came %d s after the first write that was acknowledged, before the index had to commit it: want %d' % (killed - first, WRITES_S + MARGIN_S)


def back_from(e, s):
    """{(name, offset, size): what was read there} after step s."""
    back = {}
    for words in (x.split() for x in e.text('rocky-reread-%s.txt' % s).splitlines() if x.startswith('BACK ')):
        where = (words[1], int(words[2]), int(words[3]))
        if where in back:
            raise Missing('%s: two readings of %s' % (s, where))
        back[where] = words[4]
    return back


def read_again(e):
    """What was acknowledged is there. Where the write that failed went, `written` may show it or what was there before: for
    a new file nothing, or an empty one. Whatever it was, a client has read it now, and `clean-5` must show the same."""
    wrote, ((_, *where, digest, _),) = e.wrote
    where, last = tuple(where), {x[1:4]: {x[4]} for x in wrote}
    may, seen = last.get(where, {'unread:ENOENT', 'unread:length=0'}) | {digest}, None
    if where in last:
        last[where] = may
    for s in REREADS:
        back = back_from(e, s)
        lost = sorted(k for k in last if back.get(k) not in last[k])
        if lost:
            yield '%s: %d ACKNOWLEDGED WRITES ARE LOST OR CHANGED, first %s' % (s, len(lost), lost[0])
        if set(back) - set(last) - {where}:
            yield '%s: places were read that nobody wrote' % s
        now = back.get(where)
        if where not in last and now not in may:
            yield '%s: the new file of the write that failed is neither whole, nor empty, nor absent: %s' % (s, now)
        if seen not in (None, now):
            yield '%s: WHAT WAS READ WHERE THE FAILED WRITE WENT IS ANOTHER NOW: %s, then %s' % (s, seen, now)
        seen = now


def is_whole(w, e):
    """A workspace that a kill left, with all its files, and no removal of it began."""
    return w is not None and w['marker'] == 'WORKSPACE' and w['progress'] == 'yes' and int(w['files']) >= len(e.acked)


def stays_after(e, step, left, new):
    (dead,), s = left, step.name
    was, now = step.spaces['KILLED'].get(dead), step.spaces['AFTER'].get(dead)
    if now != was or not is_whole(was, e):
        yield s + ': the killed workspace is not there as the kill left it: %s, then %s' % (was, now)
    if set(step.spaces['AFTER']) != {dead, new} or logs.removed(step.log):
        yield s + ': not exactly the killed workspace and the new one are there'
    if logs.stays(step.log) != [dead]:
        yield s + ': the log does not say that it stays as evidence'
    if (step.said_by_status('old_workspaces_removed'), step.said_by_status('old_workspaces_kept')) != (0, 1):
        yield s + ': nfs-status does not say that one stays'
    yield from serves(step, new, len(e.acked))


def snapshot(e):
    """It holds what a start removed, so the second start under it is refused, and without it the volume serves again."""
    name = '%s@pair' % e.plan.get('dataset')
    for s in ('snapshot', 'held'):
        step = e.steps[s]
        if step.read.get('snapshots') != name:
            yield '%s: the snapshot of this dataset is not there, or not alone' % s
        if step.number('held_by_snapshots_settled') == 0:
            yield '%s: the snapshot holds no space' % s
    step = e.steps['held']
    if step.read.get('outcome') != 'refusing' or not any(map(logs.NO_ROOM.search, step.log)):
        yield 'held: the second start under a snapshot was not refused for want of space, as the spec says'
    left = e.steps['snapshot'].spaces['AFTER']
    before, after = step.spaces['BEFORE'], step.spaces['AFTER']
    if set(before) != set(left) or {w: x['marker'] for w, x in after.items()} != {w: 'STOPPED' for w in left}:
        yield 'held: the refused start did not leave the last workspace, and only that'
    elif any(x['progress'] != 'yes' or x['files'] != before[w]['files'] or int(x['bytes']) < int(before[w]['bytes']) for w, x in after.items()):
        yield 'held: the refused start began to remove the last workspace: %s, then %s' % (before, after)
    step = e.steps['freed']
    if step.read.get('snapshots') != '' or step.number('held_by_snapshots_destroyed'):
        yield 'freed: the snapshot is still there'
    for s in e.starts:
        if s != 'snapshot' and e.steps[s].number('held_by_snapshots_settled'):
            yield '%s: a snapshot holds space already, or still' % s


RULES = (order, facts, belongs, when, program, one_life, readings, limits, reminders, serving, signals, log, full, kept_files, old_go, last_named, space_comes_back, evidence_stays, second_kill, kill_under_writes, writes_time, written_files, snapshot)


# --- what a red of the limits means: it changes no verdict ---------------------------------------------------

def samples(step):
    """[(second, operations in it, seconds that they waited for the disk)] of zpool iostat -H -p -l -T u."""
    found, at = [], None
    for words in map(str.split, step.disk):
        if len(words) == 1 and words[0].isdigit():
            at = int(words[0])
        elif len(words) >= 11 and at is not None:
            n = [int(x) if x.isdigit() else 0 for x in words]
            found.append((at, n[3] + n[4], (n[3] * n[9] + n[4] * n[10]) / 1e9))
    return found


def load(step):
    """(CPU seconds of the daemon, share of the VM's CPU that was idle or None, mean of operations waiting for the disk)."""
    launched, served = step.number('served') - daemon(step)[1], step.number('served')
    waits = [wait for at, _, wait in samples(step) if launched <= at <= served + 1]
    ticks = [[int(x) for x in m[2].split()] for m in (re.match(r'(\d+) .* ticks ((?:\d+ ){5})', line) for line in step.cpu) if m and launched <= int(m[1]) <= served]
    idle = None
    if len(ticks) > 1 and sum(ticks[-1]) > sum(ticks[0]):
        idle = (ticks[-1][4] - ticks[0][4]) / (sum(ticks[-1]) - sum(ticks[0]))
    return daemon(step)[2], idle, sum(waits) / len(waits) if waits else 0.0


def parts(step):
    """How many seconds of a start (the daemon computed, it waited for the disk, neither), by the CPU and DISK lines.
    A second is the daemon's if it used 0.6 s of CPU or more in it, and else the disk's if on average a quarter of an
    operation or more waited for it. So a start that computes first and then writes is told as both."""
    launched, served = step.number('served') - daemon(step)[1], step.number('served')
    looks = [(launched, 0.0)]
    for m in (re.match(r'(\d+) pid %d age \d+ time ((?:\d+:)*\d+(?:\.\d+)?) ' % daemon(step)[0], line) for line in step.cpu):
        if m and looks[-1][0] < int(m[1]) <= served:
            looks.append((int(m[1]), clock_time(m[2])))
    waits, found = samples(step), {'cpu': 0, 'disk': 0, 'neither': 0}
    for (a, used), (b, now) in zip(looks, looks[1:]):
        waited = [wait for at, _, wait in waits if a < at <= b]
        if now - used >= 0.6 * (b - a):
            found['cpu'] += b - a
        elif waited and sum(waited) >= 0.25 * len(waited):
            found['disk'] += b - a
        else:
            found['neither'] += b - a
    return found


def why(step, found):
    """Each part that is a quarter of the start or more, in words: with two of them the start is a mixed one."""
    nobody = ("the wait for ZFS to give space back, so the product's design" if logs.removed(step.log, before_serving=True) else
              'neither the daemon nor the disk was busy: look at the CPU and DISK lines, and at what else the laptop did')
    words = {'cpu': "the product's own work on the CPU, which grows with the volume; compare the CPU of this VM (cpu_of_sha256_256mib)",
             'disk': "this VM's disk; it says nothing of the product, and f3's disk decides", 'neither': nobody}
    large = sorted((k for k in found if found[k] and 4 * found[k] >= sum(found.values())), key=lambda k: -found[k])
    said = ', and '.join('%d s %s' % (found[k], words[k]) for k in large)
    return 'MIXED, ' + said if len(large) > 1 else said or 'no two CPU lines, so not to be told'


def reads_as(e):
    """For each start over its limit, how the sheet reads the load beside it. The numbers stand there for a person."""
    lines = []
    for s in e.starts:
        try:
            step = e.steps[s]
            start = seconds(step)[1]
            if start <= READY_S:
                continue
            (cpu, idle, waiting), found = load(step), parts(step)
        except Missing as err:
            lines.append('READS %s: not to be told, %s' % (s, err))
            continue
        lines.append('READS %s: %d s, of them %.1f s CPU of the daemon, VM idle %s, %.1f operations waiting for the disk on average: %s' % (
            s, start, cpu, '-' if idle is None else '%d%%' % (100 * idle), waiting, why(step, found)))
    return lines


def parts_of(wrong, e):
    """The two halves of the verdict: the data with its evidence, and the time. A start of MEASURED is told here and nowhere else."""
    try:
        late = list(limits(e))
        told = [measured(e.steps[s]) for s in e.only(MEASURED)]
    except Missing as err:
        return ['DATA AND EVIDENCE wrong: %d findings' % len(wrong), 'TIME not to be told: %s' % err]
    rest = len([w for w in wrong if w not in late])
    return ['DATA AND EVIDENCE ' + ('wrong: %d findings' % rest if rest else 'right: no file is lost, and what had to go or to stay did'),
            'TIME ' + ('over: ' + '; '.join(late) if late else 'within %d s at each start%s' % (READY_S, ' but those that are only measured' * bool(told)))] + told


def measured(step):
    """The start after two kills. Its time makes no FAIL; the sheet said before the run what a red means there."""
    start, before = seconds(step)[1], logs.until_removed(step.log)
    words = 'TIME %s, measured: ' % step.name
    if refused(step):
        words += 'REFUSED for want of space after up to %d s; the next one, asked for by hand, ' % (step.number('served_refused') - step.number('asked_refused') + 1)
    words += 'served after up to %d s, ' % start + ('over %d' % READY_S if start > READY_S or refused(step) else 'within %d' % READY_S)
    return words + ('. The 3 s cut the removal of the older evidence, and the rest went beside the daemon' if before is None else '. The older evidence was gone up to %.1f s after the first signal' % before)


def loads_as(e):
    """What the laptop and both VMs had to do from the start of each step to the next one, as the driver wrote it down."""
    if not e.loads:
        return ['LOAD unknown: this evidence has no load.txt, so it does not say what else the laptop did']
    lines, say = [], lambda x: 'unknown' if x is None else '%.1f' % x
    for (name, a), (_, b) in zip(e.loads, e.loads[1:]):
        words = ['%s %s to %s' % (who, say(a.get(who + '.load')), say(b.get(who + '.load'))) for who in ('laptop', 'freebsd', 'rocky')]
        for key, what in (('rocky.stolen', 'stolen from Rocky'), ('laptop.vms_waited', 'both VMs waited for a CPU of the laptop')):
            words.append('%s s %s' % (say(b[key] - a[key] if key in a and key in b else None), what))
        lines.append('LOAD %s: %s' % (name, ', '.join(words)))
    return lines


def speed(e):
    begin = e.steps['begin'].read
    return 'The VM has %s CPUs, and SHA-256 of 256 MiB took it (user, system) %s.' % (begin.get('ncpu'), begin.get('cpu_of_sha256_256mib'))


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
        except (Missing, ValueError, KeyError, TypeError, AttributeError, IndexError) as err:
            wrong.append('%s: the evidence does not answer it: %s %s' % (rule.__name__, type(err).__name__, err))
    return wrong, e


def table(e):
    """The readings of each start, as Markdown. Only after a PASS is every one of them there."""
    mib = lambda n: '%.1f' % (n / (1 << 20))
    rows = ['| Start | PID | Workspaces before, after | Free MiB when it serves, when settled | Stop, at most s | Start, at most s | CPU s | Waiting for the disk | Removed, by the log | Files the same |',
            '|---|---:|---|---|---:|---:|---:|---:|---|---:|']
    for s in e.starts:
        step = e.steps[s]
        stop, start = seconds(step)
        cpu, _, waiting = load(step)
        gone = ', '.join('%s (%s)' % x for x in logs.removed(step.log).items()) or '-'
        same = len(e.files('rocky-check-%s.txt' % s)) if s in CHECKS else '-'
        rows.append('| `%s` | %d | %d, %d | %s, %s | %s | %d | %.1f | %.1f | %s | %s |' % (
            s, step.number('pid'), len(step.spaces['BEFORE']), len(step.spaces['AFTER']), mib(step.number('free_served')),
            mib(step.number('free_settled')), stop or '-', start, cpu, waiting, gone, same))
    return '\n'.join(rows)


def but(e):
    """What a PASS must not hide: a start that was refused or was only measured, and the runs that do not have it."""
    if e.old:
        return '; a run before task 7m5, without two kills in a row and without a kill under writes'
    again = [s for s in e.only(MEASURED) if refused(e.steps[s])]
    over = [s for s in e.only(MEASURED) if seconds(e.steps[s])[1] > READY_S]
    return ('; BUT REFUSED once for want of space, and the export answered I/O errors until one more SIGHUP: ' + ', '.join(again) if again else '') + (
        '; BUT over %d s, as measured: %s' % (READY_S, ', '.join(over)) if over else '')


def main(argv):
    if len(argv) != 1 or argv[0].startswith('-') or not Path(argv[0]).is_dir():
        print(__doc__, file=sys.stderr)
        return 2
    wrong, e = judge(argv[0])
    for w in wrong:
        print('WRONG', w)
    if e:
        print('\n'.join(reads_as(e) + loads_as(e) + parts_of(wrong, e)))
    if wrong:
        print('RESULT FAIL old-workspaces-pair: %d rules or readings' % len(wrong))
        return 1
    print(table(e))
    print('RESULT PASS old-workspaces-pair, a local pair, not f3: %d starts, %d acknowledged files, all there after each%s' % (len(e.starts), len(e.acked), but(e)))
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
