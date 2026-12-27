#!/usr/bin/env python3
"""restart_pair_total.py EVIDENCE... (task 8m5): whether several runs of K2 together have enough kills inside a call.

docs/lab/Restart-pair.md, "K2 over several runs", has the rule. One run says PASS for a kind as soon as one kill came
inside such a call. The review of mc5's evidence wants 20 of them for each kind, and a run has less: a kill hits
one call, of whatever kind. This adds up the evidence of runs that are over and judges each run anew with
restart_pair_judge.py. Name every run that was made: a FAIL in one of them is a FAIL here, and one that stopped
is a FAIL too, also at its end. Runs of another program do not count together, so they are refused.

Exit: 0 every kind is PASS, 1 a FAIL, 2 usage or evidence that does not fit together, 3 no FAIL, but a kind has too few.
"""
import sys
from pathlib import Path

import restart_pair_inside as inside
import restart_pair_judge as verdict

ENOUGH = 20                    # kills inside a call of a kind, over all runs
SAME = ('commit', 'homelabfs.freebsd')  # of plan.txt: the program that was killed
END = ['end-freebsd', 'freebsd', '0']  # the last turn of a run that did not stop


class Unfit(Exception):
    """These directories say nothing together."""


def program(e):
    return tuple(e.plan[key] for key in SAME)


class Run:
    """One run: its verdicts, and for each kind the calls that every kill came inside of."""

    def __init__(self, directory):
        try:
            e = verdict.Evidence(directory)
            self.name, self.program = e.plan['run'], program(e)
        except (verdict.Missing, ValueError, KeyError, OSError) as err:
            raise Unfit('%s: %r' % (directory, err)) from None
        if e.names != ['k2']:
            raise Unfit('%s: its steps are %s, not k2 alone' % (directory, ' '.join(e.names)))
        self.found, self.inside, self.kills = verdict.judge(directory), {kind: [] for kind in inside.KINDS}, ()
        self.unproved = 0
        self.whole = self.found.get('k2', ('FAIL',))[0] == 'PASS' and e.turns[-1] == END
        if self.whole:
            wires = e.step('k2').wires.values()
            self.unproved = sum(len(w.unproved(kind)) for w in wires for kind in inside.KINDS)
            self.kills = tuple(w.read['at'] for w in wires)
            self.inside = {kind: [w.inside(kind) for w in wires] for kind in inside.KINDS}

    def failed(self, kind):
        return not self.whole or self.found['k2 ' + kind][0] == 'FAIL'


def together(directories):
    runs = [Run(d) for d in directories]
    if len({r.name for r in runs}) != len(runs):
        raise Unfit('a run is there twice')
    if len({r.kills for r in runs if r.whole}) != sum(r.whole for r in runs):
        raise Unfit('two runs have the same kills: one is a copy')
    if len({r.program for r in runs}) != 1:
        raise Unfit('the runs are of more than one program')
    return runs


def beside(directories, runs):
    """The runs of K2 of the same program that lie beside these and were not named: a FAIL may be among them."""
    known, found, given = {r.name for r in runs}, set(), {Path(d).resolve() for d in directories}
    for parent in {Path(d).resolve().parent for d in directories}:
        for plan in parent.glob('*/plan.txt'):
            if plan.parent.resolve() in given:
                continue
            try:
                e = verdict.Evidence(plan.parent)
                if 'k2' in e.names and program(e) == runs[0].program:
                    found.add(e.plan['run'])
            except (verdict.Missing, ValueError, KeyError):
                found.add('%s (cannot be read)' % plan.parent.name)
    return sorted(found - known)


def total(kind, runs):
    """(verdict, kills inside a call, calls that had been carried out, the runs that failed)"""
    kills = [calls for r in runs for calls in r.inside[kind]]
    hit = sum(map(bool, kills))
    done = sum(a['done'] == 'yes' for calls in kills for a in calls)
    bad = [r.name for r in runs if r.failed(kind)]
    if bad:
        return 'FAIL', hit, done, bad
    return 'PASS' if hit >= ENOUGH and (done or kind == 'fsync') else 'NOT SHOWN', hit, done, bad


def table(runs, others=()):
    kills = sum(len(r.inside['fsync']) for r in runs)
    lines = ['%d runs, %d kills; commit %s' % (len(runs), kills, runs[0].program[0]), '',
             '| Kind | Verdict | Kills inside a call, of %d wanted | Calls that had been carried out | Runs with a FAIL |' % ENOUGH, '|---|---|---|---|---|']
    lines[1:1] = ['Runs: ' + ', '.join(r.name + ('' if r.whole else ' (stopped, or its own evidence is not right)') for r in runs)]
    if others:
        lines[2:2] = ['LEFT OUT, of the same program and beside these: ' + ', '.join(others)]
    for kind in inside.KINDS:
        word, hit, done, bad = total(kind, runs)
        lines.append('| %s | %s | %d | %s | %s |' % (kind, word, hit, 'nobody can tell' if kind == 'fsync' else done, ', '.join(bad) or '-'))
    unproved = sum(r.unproved for r in runs)
    if unproved:
        lines += ['', '%d CALLS rm OR mv THAT WAITED BEHIND ANOTHER FOUND NO FILE: carried out, or the file was lost. Look at the captures.' % unproved]
    return '\n'.join(lines)


def main(argv):
    if not argv or any(a.startswith('-') for a in argv):
        print(__doc__, file=sys.stderr)
        return 2
    try:
        runs = together(argv)
    except Unfit as e:
        print('REFUSED %s' % e, file=sys.stderr)
        return 2
    print(table(runs, beside(argv, runs)))
    words = {total(kind, runs)[0] for kind in inside.KINDS}
    return 1 if 'FAIL' in words else 3 if 'NOT SHOWN' in words else 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
