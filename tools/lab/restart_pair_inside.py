"""restart_pair_inside.py (task 8m5): the plan and the rules of K2, kills that land inside a call.

docs/lab/Restart-pair.md, "K2", has them in words. restart_pair_judge.py asks for both. Writers of all five
kinds run at every kill, so one kill is a kill under each of them. A kind is NOT SHOWN, and never PASS, if the server
was at work on no call of it at any kill: one that it had begun, that got no answer, and was sent again with the same XID.
But for fsync, where nobody can tell, it is NOT SHOWN also if none of these had been carried out: then nothing says what a
repeated one gets.
"""
import re
from collections import Counter

from restart_pair_wire import KINDS

KILLS, WANT = 40, 20           # so many kills; so many must have come while a kind was being written
SLOW_S = 60                    # no more kills after a start as long as this: at 120 s the supervisor gives up, and refuses
SLACK_S = 2                    # by so much later than SIGKILL the connection may end
WRITERS = {'sync': 2, 'excl': 2, 'mkdir': 2, 'rm': 3, 'mv': 3}  # restart-pair-rocky.py: INSIDE
MAKES = {'sync': ('fsync',), 'excl': ('excl',), 'mkdir': ('mkdir',), 'rm': ('excl', 'rm'), 'mv': ('mv',)}
# What the spec allows a repeated call to answer, and what the program then sees (docs/design/Restart-after-kill.md).
ANSWERS = {'fsync': {'0': None}, 'excl': {'0': None}, 'mkdir': {'0': None, '17': 'EEXIST'},
           'rm': {'0': None, '2': 'ENOENT'}, 'mv': {'0': None, '2': 'ENOENT'}}
SAYS = {'fsync': 'every fsync succeeded', 'excl': 'O_EXCL never failed for its own file', 'mkdir': 'EEXIST for its own directory',
        'rm': 'ENOENT for its own file', 'mv': 'ENOENT for its own file'}


def bytes_before(n):
    """The kill comes when the capture has so many bytes: another moment each time, whatever the machine's speed."""
    return 20000 + n * 7919 % 45000  # each writer's first call is there at about 10000, and one round of all is about 35000


def plan(s, kills=None):
    """All turns; with kills those of a run that ended by plan after so many, because the starts took too long."""
    s.enter()
    s.r('stock', 1, 'a')
    for n in range(1, (kills or KILLS) + 1):
        s.f('arm')
        s.f('strike', 'a', bytes_before(n))
        s.r('burst', n, 'a')
        s.f('wire')
    s.f('hup')
    s.again()
    s.r('audit')
    s.leave()


class Wire:
    """What restart_pair_wire.py told of one capture."""

    def __init__(self, label, text):
        self.label, self.calls, self.made, self.again, self.lost, self.read = label, {}, {}, [], [], {}
        if re.search(r'(?m)^AGAIN .* (un)?answered \S+ \S+$|^CALLS .* later \d+$', text):
            raise ValueError('%s: an older reader made this. Read the captures again: docs/lab/Restart-pair.md, "To judge a run again"' % label)
        for line in text.splitlines():
            kind, *words = line.split()
            if kind == 'CALLS':
                self.once(self.calls, words[0], int(words[8]))
                self.made[words[0]] = int(words[2]) + int(words[4]) - int(words[6])
            elif kind == 'AGAIN':
                self.again.append(dict(zip(('kind', 'proc', 'name', 'xid', 'at', 'was', 'status', 'done', 'later'), words, strict=True)))
            elif kind == 'LOST':
                self.lost.append(words)
            else:
                for key, value in zip(words[::2], words[1::2], strict=True):
                    self.once(self.read, key, value)
        if len({(a['kind'], a['xid'], a['name']) for a in self.again}) != len(self.again):
            raise ValueError('%s: a call is there twice' % label)
        if set(self.calls) != set(KINDS) or not {'packets', 'connections', 'unread', 'at', 'closed'} <= set(self.read):
            raise ValueError('%s: the capture was not read as a whole' % label)

    def once(self, where, key, value):
        if key in where:
            raise ValueError('%s: %s is there twice' % (self.label, key))
        where[key] = value

    def inside(self, kind):
        """The calls that count: begun by the server, no answer before the kill, and sent again with the same XID. One that
        waited behind another counts only if it is there: a folder or a file of its name, which nobody else makes, shows that
        its answer was written and never sent. "No such file" for a rm or mv shows nothing there: the file may be lost."""
        never = self.out_of_order()
        return [a for a in self.again if a['kind'] == kind and a not in never and (a['was'] == 'begun' or a['was'] == 'behind' and a['done'] in ('yes', 'half') and kind in ('excl', 'mkdir'))]

    def out_of_order(self):
        """Calls that seem to have been carried out, although an older one that waited was not. The server works on a connection
        in order, and Rocky has one, so it never had them: "no such file" then says that the file was lost, not that rm worked."""
        waited = sorted((a for a in self.again if a['was'] in ('begun', 'behind')), key=lambda a: float(a['at']))
        undone = next((i for i, a in enumerate(waited) if a['done'] == 'no'), len(waited))
        return [a for a in waited[undone:] if a['done'] in ('yes', 'half')]

    def unproved(self, kind):
        """Those of rm and mv that waited behind another and then found no file: carried out, or the file was lost."""
        return [a for a in self.again if a['kind'] == kind and kind in ('rm', 'mv') and a['was'] == 'behind' and a['done'] == 'yes']

    def waited(self, kind):
        return sum(a['kind'] == kind and a['was'] == 'behind' for a in self.again) - sum(a['was'] == 'behind' for a in self.inside(kind))


class Burst:
    """What the writers said of one kill: {writer: (calls, those that returned well, those begun after it)}, and each other word."""

    def __init__(self, part):
        self.label, self.wrote, self.odd, self.first, self.made = part.label, {}, [], [], None
        for line in part.lines:
            kind, *words = line.split()
            if kind == 'WROTE':
                name, *numbers = words
                if name in self.wrote:
                    raise ValueError('%s: %s is there twice' % (part.label, name))
                self.wrote[name] = tuple(map(int, numbers))
            elif kind == 'ODD':
                self.odd.append(tuple(words))
            elif kind == 'FIRST':  # what a writer with fsync got for its own first file, if it was not "ok"
                self.first.append(('excl', *words))
            elif kind == 'MADE':
                self.made = {k: int(n) for k, n in zip(words[::2], words[1::2], strict=True)}
        self.ended = part.word('ended') == 'yes'


def wire_is_whole(part, wire):
    """The capture has every packet, and the kill in it is the one of this turn."""
    if part.number('dropped') or int(wire.read['unread']) or int(wire.read['packets']) < 3:
        yield '%s: the capture is not whole: %s packets dropped, %s streams not read' % (part.label, part.word('dropped'), wire.read['unread'])
    if wire.read['closed'] == 'never' or not 0 <= float(wire.read['closed']) <= SLACK_S:
        yield '%s: on the wire the connection did not end with the kill: %s' % (part.label, wire.read['closed'])
    for words in wire.lost:
        yield '%s: a call got no answer and was never sent again: %s' % (part.label, ' '.join(words))


def writers_ran(burst):
    want = {'%s-%d' % (kind, n) for kind, many in WRITERS.items() for n in range(1, many + 1)}
    if set(burst.wrote) != want or not burst.ended:
        yield '%s: not all writers ran and ended' % burst.label
    for name, (calls, ok, after) in burst.wrote.items():
        odd = sum(len(o) == 3 and o[1].startswith(name + '-') for o in burst.odd)
        if ok + odd != calls or not 0 < after <= calls:  # none before the kill is no fault: verdict_of counts the kills under a kind
            yield '%s: %s did not write after the kill, or a call is not accounted for' % (burst.label, name)


def made(burst):
    """{kind: how many calls the writers' programs made}, those of the writers' own folders and first files among them.
    Rocky says it itself; before 2026-12-26 it did not, and each file that was removed was then made just before."""
    if burst.made is not None:
        return burst.made
    n = dict.fromkeys(KINDS, 0)
    n['mkdir'] = 1 + len(burst.wrote)
    for name, (calls, _, _) in burst.wrote.items():
        kind = name.split('-')[0]
        first = {'sync': 1, 'mv': 1, 'rm': calls // 2}.get(kind, 0)  # made with O_EXCL before what the writer is for
        n['excl'] += first
        if kind != 'sync':
            n[kind] += calls - first
    return n


def both_say_the_same(burst, wire):
    """As many calls on the wire as the programs made. A WRITE or COMMIT may stand for several, so fsync is left out."""
    want = made(burst)
    for kind in KINDS[1:]:
        if wire.made[kind] != want.get(kind):
            yield '%s: %d calls %s on the wire, and the writers made %s' % (wire.label, wire.made[kind], kind, want.get(kind))


def as_the_spec_says(kind, burst, wire):
    """The program's words against the answers on the wire: "exists" or "no such file" only where the same call
    had come before, and wherever the server answered so; nothing else, and O_EXCL and fsync never."""
    want = Counter()
    for a in wire.again:
        if a['kind'] != kind:
            continue
        if a['done'] == 'half':
            want[a['name'], 'EEXIST'] += 1
            yield '%s: %s got "exists" for its own O_EXCL file: it was there, but not as the one of this call' % (wire.label, a['name'])
        elif a['status'] not in ANSWERS[kind]:
            yield '%s: %s %s, sent again, was answered with %s' % (wire.label, kind, a['name'], a['status'])
        elif ANSWERS[kind][a['status']]:
            want[a['name'], ANSWERS[kind][a['status']]] += 1
    for a in wire.out_of_order():
        if a['kind'] == kind:
            yield '%s: %s of %s was answered with %s, but a call before it had not been carried out, so this one had not either' % (wire.label, kind, a['name'], a['status'])
    said = Counter(o[1:] for o in burst.odd + burst.first if o[0] == kind)
    for name, word in sorted(said - want):
        yield '%s: %s of %s got %s, and the wire does not say why' % (burst.label, kind, name, word)
    for name, word in sorted(want - said):
        yield '%s: %s of %s was answered with %s, and the program did not see it' % (burst.label, kind, name, word)


def audited(part, bursts):
    """{kind: [what is wrong]}: the volume, read by a new mount, against the writers' logs. Every writer of every kill is there once."""
    wrong, seen = {kind: [] for kind in KINDS}, {}
    for line in part.lines:
        if line.startswith('AUDIT '):
            _, n, name, *numbers = line.split()
            if (int(n), name) in seen:
                raise ValueError('%s: %s of kill %s is there twice' % (part.label, name, n))
            seen[int(n), name] = tuple(map(int, numbers))
    want = {(n, name): numbers[0] for n, b in enumerate(bursts, 1) for name, numbers in b.wrote.items()}
    if {k: v[0] for k, v in seen.items()} != want:
        raise ValueError('%s: it did not look at all that the writers did' % part.label)
    for (n, name), (_, lost, back, other) in seen.items():
        if lost or back or other:
            for kind in MAKES[name.split('-')[0]]:
                wrong[kind].append('kill %d, %s: %d ACKNOWLEDGED CALLS ARE LOST, %d names are there that should not be, %d were done twice' % (n, name, lost, back, other))
    return wrong


def slow(arm, gap):
    """Whether this kill is the last: its SIGHUP or its restart came near the time after which the supervisor refuses."""
    return max(arm, gap) >= SLOW_S


def verdict_of(kind, wires, wrong):
    """(verdict, what is wrong, the numbers) of one kind."""
    under = sum(w.calls[kind] > 0 for w in wires)
    inside = [w.inside(kind) for w in wires]
    calls = [a for some in inside for a in some]
    done = sum(a['done'] == 'yes' for a in calls)
    facts = ['%d kills under it, %d inside a call' % (under, sum(map(bool, inside))),
             '%d calls that the server had begun, without an answer, sent again with the same XID' % len(calls)]
    waited = sum(w.waited(kind) for w in wires)
    if waited:
        facts.append('%d more waited unread behind another call and do not count' % waited)
    unproved = sum(len(w.unproved(kind)) for w in wires)
    if unproved:
        facts.append('%d OF THOSE FOUND NO FILE, WHICH NOTHING EXPLAINS FOR CERTAIN: look at the captures' % unproved)
    if kind != 'fsync':
        facts.append('%d of them had been carried out' % done + ('' if done else ': WHAT A REPEATED ONE GETS IS NOT SHOWN'))
    half = sum(a['done'] == 'half' for a in calls)
    if half:
        facts.append('%d by half: the file was there, and not as its own (a server of before task 8m5 stored the verifier later)' % half)
    seen = sum(bool(ANSWERS[kind].get(a['status'])) for w in wires for a in w.again if a['kind'] == kind)
    if kind not in ('fsync', 'excl'):
        facts.append('%s %d times' % (SAYS[kind], seen))
    elif not wrong:
        facts.append(SAYS[kind])
    later = sum(a['later'] == 'later' for a in calls)
    if later:
        facts.append('to %d of the repeated ones the server first said "later"' % later)
    answered = sum(a['kind'] == kind and a['was'] == 'answered' for w in wires for a in w.again)
    if answered:
        facts.append('%d more came again although the answer had left the server' % answered)
    if wrong:
        return 'FAIL', wrong, facts
    if not calls or under < WANT or not done and kind != 'fsync':
        return 'NOT SHOWN', [], facts
    return 'PASS', [], facts


def judge(bursts, wires, audit):
    """{kind: (verdict, wrong, facts)}, from the parts of all kills in their order. Without an audit, after a run that
    stopped, nobody read back what the volume has: then a kind can be a FAIL, but no PASS."""
    wrong = audited(audit, bursts) if audit else {kind: [] for kind in KINDS}
    for kind in KINDS:
        for b, w in zip(bursts, wires, strict=True):
            wrong[kind] += as_the_spec_says(kind, b, w)
    found = {kind: verdict_of(kind, wires, wrong[kind]) for kind in KINDS}
    if audit:
        return found
    return {kind: ('NOT SHOWN' if v == 'PASS' else v, w, [*f, 'THE RUN STOPPED, SO THE VOLUME WAS NOT READ BACK']) for kind, (v, w, f) in found.items()}
