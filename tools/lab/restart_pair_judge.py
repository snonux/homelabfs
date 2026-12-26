#!/usr/bin/env python3
"""restart_pair_judge.py DIRECTORY (tasks mc5, 8m5): the plan and the verdict of M1 to M8 and K2 on a local pair of VMs.

docs/lab/Restart-pair.md, "PASS", has the rules. plan() says which command each step sends to which
VM, and in which order; restart-pair-drive.py carries it out. The verdict reads nothing but the
evidence: a step is PASS only if all that its rule wants is there, and what is missing is a FAIL.
It works as well on evidence that evidence_scrub.py has cleaned. K2 (restart_pair_inside.py) has a line for each
kind of call too, which is NOT SHOWN if no kill came inside such a call.

Exit: 0 every step is PASS (M7: INCONCLUSIVE, always), 1 a FAIL or a step that did not run, 2 usage,
3 no FAIL and no PASS either: M7 alone, or a kind of K2 is NOT SHOWN.
"""
import contextlib
import json
import math
import re
import sys
from collections import namedtuple
from pathlib import Path

import restart_pair_inside as inside

CALL_S, UMOUNT_S, HELD_S, ENDED_S = 60, 15, 60, 190  # M1, M4, M6; the longest gap of the design
CLOCK_S = 2          # by so much the clocks of the two VMs may be apart
BOOT_S = 5           # by so much a corrected clock may move the boot time
GAPS = (5, 30, 120, 300)
ROUNDS = 20
SEEN_S = 1           # the supervisor asks its daemon each second, so it may say late that it serves
BLOCKED = ('pulse', 'sync', 'sync2', 'names')  # writers whose every call needs an answer; the others fill Rocky's cache
FLOOD = 512          # so many records are in the file of a flood: restart-pair-rocky.py, KINDS
RESTARTING = 'restarting the daemon by itself, once'

# who: freebsd, rocky or driver (a pause). The label is the name of its evidence file.
Turn = namedtuple('Turn', 'label who action args')


class Steps:
    """Collects the turns of one step; each gets the next number."""

    def __init__(self, name):
        self.name, self.turns = name, []

    def add(self, who, action, *args):
        self.turns.append(Turn('%s-%03d-%s' % (self.name, len(self.turns) + 1, action), who, action, args))

    def f(self, action, *args):
        self.add('freebsd', action, *(args or ('a',)))

    def r(self, action, *args):
        self.add('rocky', action, *(args or ('a',)))

    def writer(self, action, kind, v='a'):
        self.r(action, '%s-%s' % (self.name, kind), v)

    def pause(self, seconds):
        self.add('driver', 'pause', seconds)

    def enter(self, v='a', start='up'):
        self.f(start, v)
        self.r('stage', v)
        self.r('mount', v)

    def leave(self, v='a', end='down'):
        self.r('umount', v)
        self.r('unstage', v)
        self.f(end, v)

    def again(self):
        """A new mount, so that no answer comes from Rocky's cache."""
        self.r('umount')
        self.r('mount')


def m1(s):
    s.enter(start='alone')
    s.writer('begin', 'pulse')
    s.pause(5)
    for gap in GAPS:
        for _ in range(3):
            s.f('gap', 'a', gap)
            s.pause(5)
    s.writer('finish', 'pulse')
    s.again()
    s.writer('verify', 'pulse')
    s.leave(end='alone-end')


def killed_while(s, *kinds):
    s.enter()
    for kind in kinds:
        s.writer('begin', kind)
    s.pause(5)
    s.f('kill')
    s.f('look')
    s.pause(5)
    for kind in kinds:
        s.writer('finish', kind)
    s.again()
    for kind in kinds:
        s.writer('verify', kind)
    s.f('hup')
    s.leave()


def m4(s):
    s.enter()
    for _ in range(ROUNDS):
        s.f('kill')
        s.r('umount')
        s.f('hup')
        s.r('mount')
    # Once more, and the guest gives its stage back before the operator sends SIGHUP (review 3, C1).
    s.f('kill')
    s.r('umount')
    s.r('unstage')
    s.f('look')
    s.f('hup')
    s.f('down')


def m4a(s):
    s.enter()
    s.f('fence')
    s.r('io')
    s.f('hup')
    s.r('works')
    s.leave()


def m5(s):
    s.enter()
    for _ in range(2):
        s.f('kill')
        s.f('look')
    s.r('io')
    s.f('hup')
    s.r('works')
    s.leave()


def m6(s):
    s.enter('a')
    s.enter('b')
    for kind, other in (('pulse', 'sync'), ('flood', 'sync2')):
        s.writer('begin', kind)
        s.writer('begin', other, 'b')
        s.pause(5)
        s.f('hold')
        s.pause(HELD_S)
        s.f('release')
        s.pause(5)
        s.writer('finish', other, 'b')
        s.writer('finish', kind)
        s.f('hup')
    s.again()
    s.writer('verify', 'pulse')
    s.writer('verify', 'flood')
    s.leave('a')
    s.r('umount', 'b')
    s.r('mount', 'b')
    s.writer('verify', 'sync', 'b')
    s.writer('verify', 'sync2', 'b')
    s.leave('b')


def m7(s):
    s.enter()
    s.writer('begin', 'pulse')
    s.pause(5)
    s.f('hold')
    s.f('expire')
    s.pause(5)
    s.writer('finish', 'pulse')
    s.r('umount')
    s.f('hup')
    s.r('mount')
    s.writer('verify', 'pulse')
    s.leave()


def m8(s):
    s.enter()
    s.writer('begin', 'pulse')
    s.writer('begin', 'flood')
    s.pause(5)
    s.f('hold')
    s.add('rocky', 'leave')
    s.f('expire')  # before "back": it says when the IO came, however long Rocky takes
    s.add('rocky', 'back')
    s.f('hup')
    s.r('mount')
    s.writer('verify', 'pulse')
    s.r('umount')
    s.r('unstage-booted')
    s.f('down')


STEPS = {'m1': m1, 'm2': lambda s: killed_while(s, 'sync', 'plain'), 'm3': lambda s: killed_while(s, 'names'),
         'm4': m4, 'm4a': m4a, 'm5': m5, 'm6': m6, 'm7': m7, 'k2': inside.plan, 'm8': m8}
USUAL = tuple(s for s in STEPS if s != 'k2')  # K2 has a run of its own: its many names make every later start slower


def plan(names, kills=None):
    """The turns of these steps, in the order of the sheet: M8 is the last. kills: K2 ended by plan after so many."""
    turns = []
    for name, build in STEPS.items():
        if name in names:
            s = Steps(name)
            build(s, kills) if name == 'k2' else build(s)
            turns += s.turns
    return turns


# --- the evidence --------------------------------------------------------------------------------------

class Missing(Exception):
    """The evidence does not have what a rule asks about."""


class NotRun(Exception):
    """Nobody began the step: that is no fault of what it asks about."""


class Part:
    """What one turn wrote."""

    def __init__(self, turn, text):
        self.label, self.action, self.args = turn.label, turn.action, turn.args
        self.read, self.states, self.log, self.slow, self.errors, self.killed = {}, [], [], [], {}, 'unknown'
        self.lines = lines = text.splitlines()
        end = [turn.label] if turn.who == 'freebsd' else [turn.action, *turn.args]
        self.ok = bool(lines) and lines[-1] == ' '.join(['RESULT OK', *map(str, end)])
        for line in lines:
            kind, _, rest = line.partition(' ')
            if kind == 'READ':
                key, *words = rest.split()
                if key in self.read:
                    raise Missing('%s: two readings of %s' % (self.label, key))
                self.read[key] = words
            elif kind == 'STATE':
                self.states.append(json.loads(rest))
            elif kind == 'KILLED':
                # Only "none" is no file: one that is empty or says null is there, and damaged.
                self.killed = None if rest == 'none' else json.loads(rest) or {'verdict': 'damaged'}
            elif kind == 'LOG':
                self.log.append(rest)
            elif kind == 'SLOW':
                self.slow.append(tuple(map(float, rest.split()[1:3])))
            elif kind == 'ERROR':
                self.errors[rest.split()[0]] = int(rest.split()[1])

    def word(self, key, at=0):
        try:
            return self.read[key][at]
        except (KeyError, IndexError):
            raise Missing('%s: no reading %s' % (self.label, key)) from None

    def number(self, key, at=0):
        try:
            n = float(self.word(key, at))
        except ValueError:
            n = math.nan
        if not math.isfinite(n):  # no limit is ever passed by "nan"
            raise Missing('%s: %s is no number' % (self.label, key))
        return n

    def said(self, state, pid=False):
        return [s for s in self.states if s['supervisor'] == state and (not pid or s.get('pid'))]


class Evidence:
    def __init__(self, directory):
        self.dir = Path(directory)
        self.plan = dict(line.split(' ', 1) for line in self.text('plan.txt').splitlines())
        self.names = self.plan.get('steps', '').split()
        self.turns = [line.split() for line in self.text('turns.txt').splitlines()]
        # A run that stopped before its first step has none. A step without them is a FAIL: clocks_agree.
        clocks = self.text('clocks.txt') if (self.dir / 'clocks.txt').exists() else ''
        self.clocks = dict(line.split() for line in clocks.splitlines())
        self.boot, self.loads = None, self.load()

    def text(self, name):
        try:
            return (self.dir / name).read_text(errors='replace')
        except OSError:
            raise Missing('no %s' % name) from None

    def load(self):
        """{when: {what: number}}. It is for the reader and no rule, so what is missing is only "unknown"."""
        try:
            lines = [line.split() for line in self.text('load.txt').splitlines()]
        except Missing:
            return {}
        return {x[0]: {k: float(v) for k, v in (word.split('=') for word in x[1:])} for x in lines if x}

    def step(self, name):
        return Step(self, name)

    def after(self, name):
        """The next look at the clocks and the load after this step."""
        return [*self.names, 'end'][self.names.index(name) + 1]

    def load_of(self, name):
        """The load at the start and the end of the step, and the CPU time that was taken from the VMs meanwhile."""
        a = self.loads.get(name, {})
        b = self.loads.get(self.after(name), self.loads.get('stop', {}))

        def at(x, key):
            return '%.1f' % x[key] if key in x else 'unknown'
        yield 'load ' + ', '.join('%s %s to %s' % (who, at(a, who + '.load'), at(b, who + '.load')) for who in ('laptop', 'freebsd', 'rocky'))
        for key, words in (('rocky.stolen', 'stolen from rocky'), ('laptop.vms_waited', 'both VMs waited for a CPU of the laptop')):
            took = b[key] - a[key] if key in a and key in b else None
            # The counter of a VM that has booted again begins at 0.
            yield '%s %s' % (words, 'unknown' if took is None else '%.1f s' % (took if took >= 0 else b[key]))

    def clocks_agree(self, name):
        """Before the step and after it: the rules compare times of both VMs."""
        for at in (name, self.after(name)):
            if not float(self.clocks.get(at, 'nan')) <= CLOCK_S:
                yield 'before %s the clocks of the VMs were %s s apart' % (at, self.clocks.get(at, 'unknown'))


class Step:
    """The parts of one step. Every turn must have run once, in the plan's order, and ended well."""

    def __init__(self, e, name, upto=None):
        """upto: only so many turns, of a run that stopped later."""
        want = [t for t in plan([name]) if t.who != 'driver']
        ran = [t for t in e.turns if len(t) == 3 and t[0].split('-')[0] == name]
        if not ran:
            raise NotRun
        if name == 'k2':
            want = self.ended_by_plan(want, ran)
        want, ran = want[:upto], ran[:upto]
        labels, wanted, good = [t[0] for t in ran], [t.label for t in want], all(t[2] == '0' for t in ran[:-1])
        if labels == wanted[:len(ran)] and good and (ran[-1][2] != '0' or len(ran) < len(want)):
            raise Missing(self.stopped(e, *ran[-1]))
        if labels != wanted or not good:
            raise Missing('its turns are not those of the plan, each with exit 0')
        self.parts = [Part(t, e.text(t.label + '.txt')) for t in want]
        for p in self.parts:
            if not p.ok:
                raise Missing('%s did not end with RESULT OK' % p.label)
            if 'boot' in p.read:
                e.boot = e.boot or p.number('boot')
                if abs(p.number('boot') - e.boot) > BOOT_S:
                    raise Missing('%s: the FreeBSD VM has booted since the run began' % p.label)
        self.of_this_run(e, want)
        self.wires = {p.label: inside.Wire(p.label, e.text(p.label + '.calls')) for p in self.all('wire')}
        for p in self.all('wire'):
            if not p.read.get('dropped') and (e.dir / (p.label + '.dropped')).exists():  # it was asked for once more
                p.read['dropped'] = e.text(p.label + '.dropped').split()

    @staticmethod
    def ended_by_plan(want, ran):
        """The turns of K2 if the driver made no more kills after a slow start; judge_k2 asks whether there was one."""
        short = [t for t in plan(['k2'], max(1, sum(t[0].endswith('-strike') for t in ran))) if t.who != 'driver']
        labels = [t[0] for t in ran]
        return want if labels == [t.label for t in want[:len(ran)]] else short if labels == [t.label for t in short[:len(ran)]] else want

    @staticmethod
    def stopped(e, label, _who, status):
        """What the turn said that ended the run, and not only that it did."""
        said = [line for line in e.text(label + '.txt').splitlines() if line.startswith('RESULT STOP')] if status != '0' else []
        return '%s: %s' % (label, said[-1] if said else 'the run ended after it, with %s' % status)

    def of_this_run(self, e, want):
        """Each file names the run, and began after the one before it, also by the other VM's clock."""
        last = {}
        for turn, p in zip(want, self.parts):
            if p.word('run') != e.plan.get('run'):
                raise Missing('%s is of another run: %s' % (p.label, p.word('run')))
            at = p.number('at')
            if any(at <= then - (0 if who == turn.who else CLOCK_S) for who, then in last.items()):
                raise Missing('%s did not begin after the turn before it' % p.label)
            if turn.action != 'strike':  # it waits for the writers of the turn after it, so the two begin together
                last[turn.who] = at

    def all(self, action, *args):
        return [p for p in self.parts if p.action == action and p.args[:len(args)] == args]

    def one(self, action, *args):
        found = self.all(action, *args)
        if len(found) != 1:
            raise Missing('%d parts %s' % (len(found), action))
        return found[0]


# --- the rules: each yields what is wrong, and puts the numbers for the table into facts --------------------

def restarted(p):
    """The kill was followed by one restart, and that serves."""
    if not p.said('serving') or p.said('refusing') or p.word('pid') == p.word('old_pid'):
        yield '%s: the daemon does not serve again as a new process' % p.label
    if len(p.said('starting', pid=True)) != 1 or sum(RESTARTING in x for x in p.log) != 1:
        yield '%s: not one start and one line "%s"' % (p.label, RESTARTING)
    if not 0 < gap_of(p) <= ENDED_S:
        yield '%s: a gap of %.1f s' % (p.label, gap_of(p))


def left(p, daemons, verdict, spent, reason=''):
    """What is there afterwards: the daemons, killed.json and the alarm."""
    k = p.killed
    if p.number('daemons') != daemons:
        yield '%s: %s daemons, not %d' % (p.label, p.word('daemons'), daemons)
    if verdict is None and k is not None or verdict and (not isinstance(k, dict) or k.get('verdict') != verdict or reason not in k.get('reason', '')):
        yield '%s: killed.json is not "%s" with "%s": %s' % (p.label, verdict, reason, k)
    if p.number('spent') != spent:
        yield '%s: the alarm says %s, not %d' % (p.label, p.word('spent'), spent)


def allowed(s):
    """After each SIGHUP: a daemon serves, killed.json is gone and the alarm is over."""
    for p in s.all('hup'):
        yield from left(p, 1, None, 0)


def wrote(p, facts, errors=False):
    named = {k: n for k, n in p.errors.items() if k != 'mkdir-EEXIST'}
    if p.word('ended') != 'yes' or p.number('done') < 3 or named and not errors:
        yield '%s: a writer got an error or did not end: %s' % (p.label, p.errors)
    if p.number('errors') != sum(named.values()):
        yield '%s: %s errors, and the lines name %d' % (p.label, p.word('errors'), sum(named.values()))
    # A client that does not come back holds up a call, or the close if the calls only fill its cache.
    # "finish" waits for both, so how long they took has to be asked here.
    close = '' if kind_of(p) == 'names' else ', close %.1f s' % p.number('close')
    if close and p.number('close') > CALL_S:
        yield '%s: the close took %.1f s' % (p.label, p.number('close'))
    facts.append('%s %d records, slowest %.1f s%s' % (kind_of(p), p.number('done'), slowest(p), close))


def there(p):
    if p.number('records') < 3 or p.number('missing') or p.number('wrong') or p.read.get('twice', ['0']) != ['0']:
        yield '%s: %s of %s records are missing, %s are wrong, %s are there twice' % (
            p.label, p.word('missing'), p.word('records'), p.word('wrong'), p.read.get('twice', ['0'])[0])
    if p.number('holes'):
        yield "%s: the writer's log has no line for %s records" % (p.label, p.word('holes'))


def kind_of(p):
    return p.args[0].split('-')[1]


def slowest(p):
    return max((took for _, took in p.slow), default=0)


def across(writers, start, end):
    """Each writer wrote before the gap and after it, whichever VM's clock is asked."""
    for p in writers:
        if not p.number('first') + CLOCK_S < start or not end + CLOCK_S < p.number('last'):
            yield '%s: it did not write before and after the gap' % p.label


def waited(writers, start, end, until=math.inf):
    """Each writer that needs an answer had a call under way in the gap, which came back when it was over.
    And no call of any writer, that one included, was without an answer for longer after the gap than M1
    lets Rocky take to connect again. until: when the next gap begins, which later calls may meet."""
    for p in writers:
        if kind_of(p) in BLOCKED and not any(
                began < end and began + took > end - CLOCK_S - SEEN_S and took >= (end - start) / 2 for began, took in p.slow):
            yield '%s: no call of the writer waited for the end of the gap of %.1f s' % (p.label, end - start)
        for began, took in p.slow:
            back = began + took
            if began < end < back - CALL_S:  # every such call: a second one may begin just before the end is seen
                yield '%s: a call that waited came back only %.1f s after the gap' % (p.label, back - end)
            elif end <= began and min(back, until) - began > CALL_S:
                yield '%s: a call that began after the gap took %.1f s' % (p.label, took)


def closed(p, end):
    """The close of a writer that only fills the cache came back in the same time after the gap, where no other
    writer of its volume shows that. The evidence has no time for the begin of a close, only for that of the last
    call before it: what is compared is too early by as long as that call took, if it is not among the slow ones,
    and by the writer's pause of 0.1 s."""
    last = p.number('last')
    back = last + max((took for began, took in p.slow if began == last), default=0) + p.number('close')
    if back - end > CALL_S:
        yield '%s: the close came back only %.1f s after the gap' % (p.label, back - end)


def gap_of(p):
    return p.number('settled') - p.number('killed')


def all_read_back(s):
    """What is read back is all that was written, and not only a part of it."""
    checked = {p.args: p for p in s.all('verify')}
    for p in s.all('finish'):
        want = p.number('done') + p.number('exists')
        if kind_of(p) == 'flood':
            want = min(want, FLOOD)
        if p.args not in checked or checked[p.args].number('records') != want:
            yield '%s: not all of its %d records were read back' % (p.label, want)
        elif checked[p.args].number('errors') != sum(n for k, n in p.errors.items() if k != 'mkdir-EEXIST' and not k.startswith('close-')):
            yield '%s: the log that was read back has other errors' % p.label


def umounts(s):
    for p in s.all('umount'):
        if p.number('umount') > UMOUNT_S:
            yield '%s: the umount took %.1f s' % (p.label, p.number('umount'))


def data(s, facts):
    for p in s.all('finish'):
        yield from wrote(p, facts)
    for p in s.all('verify'):
        yield from there(p)
    yield from all_read_back(s)


def judge_m1(s, facts):
    gaps = s.all('gap')
    ends = dict(zip([p.label for p in gaps], [p.number('gone') for p in gaps[1:]]))  # when the next one begins
    for gap in GAPS:
        calls = []
        for p in s.all('gap', 'a', gap):
            nobody, took = p.number('listens') - p.number('gone'), p.number('call') - p.number('listens')
            if nobody < gap:
                yield '%s: somebody listened after %.1f s' % (p.label, nobody)
            if not -1 <= took <= CALL_S:  # the look at the port comes up to a second late
                yield '%s: the first call came %.1f s after the daemon listened' % (p.label, took)
            calls.append(max(took, 0))
            yield from waited(s.all('finish'), p.number('gone'), p.number('listens'), ends.get(p.label, math.inf))
        facts.append('after %d s: %s s' % (gap, ', '.join('%.1f' % c for c in calls)))
    yield from data(s, facts)
    yield from across(s.all('finish'), gaps[0].number('gone'), gaps[-1].number('call'))


def judge_killed(s, facts):
    """M2 and M3."""
    k = s.one('kill')
    facts.append('gap %.1f s' % gap_of(k))
    yield from restarted(k)
    yield from left(s.one('look'), 1, 'restarted', 1)
    yield from across(s.all('finish'), k.number('killed'), k.number('settled'))
    yield from waited(s.all('finish'), k.number('killed'), k.number('settled'))
    yield from data(s, facts)
    yield from allowed(s)
    again = s.all('finish')[0].errors.get('mkdir-EEXIST', 0)
    if again:
        facts.append('mkdir said "File exists" %d times' % again)


def judge_m4(s, facts):
    for before, p in zip([s.one('up'), *s.all('hup')], s.all('kill')):
        yield from restarted(p)
        if p.word('old_pid') != before.word('old_pid'):
            yield '%s: it did not kill the daemon that %s has seen' % (p.label, before.label)
    times = [p.number('umount') for p in s.all('umount')]
    facts.append('%d umounts, slowest %.1f s' % (len(times), max(times)))
    facts.append('longest gap %.1f s' % max(map(gap_of, s.all('kill'))))
    yield from left(s.one('look'), 1, 'restarted', 1)
    yield from allowed(s)


def got_io(s, facts):
    p = s.one('io')
    if p.word('io') != 'EIO':
        yield '%s: a new call got %s, not EIO' % (p.label, p.word('io'))
    facts.append('EIO after %.1f s' % p.number('io', 1))


def judge_m4a(s, facts):
    p = s.one('fence')
    if p.said('serving') or not p.said('refusing'):
        yield '%s: the new daemon was not ended before it served' % p.label
    yield from left(p, 0, 'refused', 1, 'SIGUSR1')
    yield from got_io(s, facts)
    yield from allowed(s)


def judge_m5(s, facts):
    (first, second), (one, two) = s.all('kill'), s.all('look')
    yield from restarted(first)
    yield from left(one, 1, 'restarted', 1)
    facts.append('gap %.1f s; IO %.1f s after the second kill' % (gap_of(first), gap_of(second)))
    if second.word('old_pid') != first.word('pid'):
        yield '%s: it did not kill the restarted daemon' % second.label
    if second.said('serving') or second.said('starting') or not second.said('refusing'):
        yield '%s: the second kill was not answered with IO' % second.label
    if two.said('starting'):
        yield '%s: a third daemon' % two.label
    yield from left(two, 0, 'refused', 1, 'the one restart was made')
    yield from got_io(s, facts)
    yield from allowed(s)


def judge_m6(s, facts):
    done = s.all('finish')
    for i, (h, r) in enumerate(zip(s.all('hold'), s.all('release'))):
        other, own = done[2 * i:2 * i + 2]
        yield from across((other, own), h.number('killed'), r.number('settled'))
        yield from waited([own], h.number('killed'), r.number('settled'))
        if kind_of(own) not in BLOCKED:
            yield from closed(own, r.number('settled'))
        if max(slowest(other), other.number('close')) >= HELD_S:
            yield '%s: volume b stood still as long as a' % other.label
        gap = r.number('settled') - h.number('killed')
        facts.append('gap %.0f s' % gap)
        if gap < HELD_S or not r.said('serving') or r.said('refusing'):
            yield '%s: no gap of %d s that ended with a daemon that serves' % (r.label, HELD_S)
        yield from left(r, 1, 'restarted', 1)
    yield from data(s, facts)
    yield from allowed(s)


def expired(s, facts):
    h, x = s.one('hold'), s.one('expire')
    gap = x.number('settled') - h.number('killed')
    facts.append('nobody answered for %.0f s' % gap)
    if gap > ENDED_S or x.said('serving') or not x.said('refusing'):
        yield '%s: it did not end with IO within %d s' % (x.label, ENDED_S)
    # The deadline is named in the state; killed.json has the first condition that was not met.
    if not any('did not serve within' in state.get('reason', '') for state in x.said('refusing')):
        yield '%s: the supervisor does not say that the new daemon did not serve in time' % x.label
    yield from left(x, 0, 'refused', 1, 'it was never ready')


def judge_m7(s, facts):
    """The mount's half only: the verdict stays INCONCLUSIVE."""
    yield from expired(s, facts)
    p = s.one('finish')
    yield from wrote(p, facts, errors=True)
    if p.errors.keys() - {'close-EIO'} != {'EIO'}:
        yield '%s: the writer got %s, not EIO' % (p.label, p.errors)
    start, end = s.one('hold').number('killed'), s.one('expire').number('settled')
    yield from across([p], start, end)
    yield from waited([p], start, end)
    yield from there(s.one('verify'))
    yield from all_read_back(s)
    yield from allowed(s)


def judge_m8(s, facts):
    b = s.one('back')
    took = b.number('next_boot') - b.number('asked')
    if took <= 0:
        yield 'Rocky has not booted again'
    yield from expired(s, facts)
    start, end = s.one('hold').number('killed'), s.one('expire').number('settled')
    if not start < b.number('asked') < end:
        yield 'Rocky was not asked to reboot inside the gap'
    facts.append('Rocky booted again %.0f s after it was asked to, %s the gap' % (took, 'inside' if b.number('next_boot') < end else 'after'))
    p = s.one('verify')
    yield from there(p)
    # Its last call began before the kill or in the gap, and never came back.
    if not p.number('first') + CLOCK_S < start or not start - CLOCK_S - 5 < p.number('last'):
        yield '%s: the writer did not write until the kill' % p.label
    # There is no "finish" here, so the log is all that is known of its errors. EIO is right once the export gives it.
    if p.number('errors'):
        facts.append('%d calls got an error' % p.number('errors'))
        if p.errors.keys() != {'EIO'} or not p.number('first_error') > start - CLOCK_S:
            yield '%s: the writer got an error before the kill, or not EIO: %s' % (p.label, p.errors)
    yield from allowed(s)


def slow_at(arm, strike):
    return inside.slow(arm.number('settled') - arm.number('asked'), gap_of(strike))


def judge_k2(s, facts):
    """What is asked of every kill, whatever it hit. The kinds have verdicts of their own: inside.judge."""
    arms, strikes, wires = s.all('arm'), s.all('strike'), s.all('wire')
    facts.append('%d kills, longest gap %.1f s' % (len(strikes), max(map(gap_of, strikes))))
    if s.all('audit') and len(strikes) < inside.KILLS:
        facts.append('ended by plan: a start took %d s or more' % inside.SLOW_S)
        if not slow_at(arms[-1], strikes[-1]):
            yield 'only %d kills, and the last start was not slow' % len(strikes)
    for arm, strike in zip(arms[:-1], strikes[:-1]):
        if slow_at(arm, strike):
            yield '%s: a slow start, and more kills came after it' % strike.label
    for arm, strike, burst, part in zip(arms, strikes, s.all('burst'), wires, strict=True):
        yield from restarted(strike)
        if strike.word('old_pid') != arm.word('old_pid'):
            yield '%s: it did not kill the daemon that %s has seen' % (strike.label, arm.label)
        yield from left(arm, 1, None, 0)
        yield from left(part, 1, 'restarted', 1)
        if s.wires[part.label].read['at'] != strike.word('killed'):
            yield '%s: the capture was read for another kill' % part.label
        yield from inside.wire_is_whole(part, s.wires[part.label])
        yield from inside.writers_ran(inside.Burst(burst))
        yield from inside.both_say_the_same(inside.Burst(burst), s.wires[part.label])
        if not strike.number('killed') - CLOCK_S <= burst.number('broken') <= strike.number('settled') + CLOCK_S:
            yield '%s: Rocky lost its connection at another time than that of the kill' % burst.label
    yield from allowed(s)


def before_the_stop(e):
    """The kinds of call over the kills that are whole, from a run of K2 that stopped later. K2 itself is a FAIL then."""
    ran = [t for t in e.turns if len(t) == 3 and t[0].startswith('k2-')]
    wires = [i for i, t in enumerate(ran, 1) if t[0].endswith('-wire') and t[2] == '0']
    if not wires or ran[-1][0].endswith('-down') and ran[-1][2] == '0':
        return {}  # it stopped before the first whole kill, or not at all: then something else is wrong
    s = Step(e, 'k2', wires[-1])
    return kinds_of_k2(s, list(judge_k2(s, [])), None)


def kinds_of_k2(s, wrong, audit):
    """The lines of the table for each kind of call. None is a PASS if the run's own evidence is not right."""
    found = inside.judge([inside.Burst(p) for p in s.all('burst')], list(s.wires.values()), audit)
    return {'k2 ' + kind: ('FAIL', ['see K2', *w], f) if wrong else (v, w, f) for kind, (v, w, f) in found.items()}


RULES = {'m1': judge_m1, 'm2': judge_killed, 'm3': judge_killed, 'm4': judge_m4, 'm4a': judge_m4a, 'm5': judge_m5,
         'm6': judge_m6, 'm7': judge_m7, 'k2': judge_k2, 'm8': judge_m8}


def judge(directory):
    """{step: (verdict, [what is wrong], [numbers])} of every step that the plan has."""
    try:
        e = Evidence(directory)
    except (Missing, ValueError) as err:
        return {'run': ('FAIL', [str(err)], [])}
    found = {}
    if not e.names or set(e.names) - set(STEPS):
        found['run'] = ('FAIL', ['plan.txt names no steps, or unknown ones'], [])
    for name in [n for n in STEPS if n in e.names]:
        facts, wrong, kinds = [], [], {}
        try:
            s = e.step(name)
            wrong = [*RULES[name](s, facts), *umounts(s), *e.clocks_agree(name)]
            kinds = kinds_of_k2(s, wrong, s.one('audit')) if name == 'k2' else {}
        except NotRun:
            found[name] = ('not run', [], [])
            continue
        except (Missing, ValueError, KeyError, TypeError, IndexError) as err:
            wrong = [*wrong, str(err) or repr(err)]
            if name == 'k2':
                with contextlib.suppress(Missing, ValueError, KeyError, TypeError, IndexError):
                    kinds = before_the_stop(e)
        found[name] = ('FAIL' if wrong else 'INCONCLUSIVE' if name == 'm7' else 'PASS', wrong, [*facts, *e.load_of(name)])
        found.update(kinds)
    return found


def failed(found):
    return any(v not in ('PASS', 'INCONCLUSIVE', 'NOT SHOWN') for v, _, _ in found.values())


def unshown(found):
    return [name for name, (v, _, _) in found.items() if v == 'NOT SHOWN']


def passed(found):
    """INCONCLUSIVE beside a PASS takes nothing from it; alone it is none. NOT SHOWN always does."""
    return not failed(found) and not unshown(found) and any(v == 'PASS' for v, _, _ in found.values())


def title(name):
    return name[0].upper() + name[1:]


def table(found):
    lines = ['| Step | Verdict | Measured |', '|---|---|---|']
    for name, (verdict, wrong, facts) in found.items():
        lines.append('| %s | %s | %s |' % (title(name), verdict, '; '.join(wrong + facts)))
    return '\n'.join(lines)


def main(argv):
    if len(argv) != 1 or not re.fullmatch(r'[^-].*', argv[0]):
        print(__doc__, file=sys.stderr)
        return 2
    found = judge(argv[0])
    print(table(found))
    return 1 if failed(found) else 0 if passed(found) else 3


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
