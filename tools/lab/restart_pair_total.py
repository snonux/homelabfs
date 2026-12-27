#!/usr/bin/env python3
"""restart_pair_total.py EVIDENCE... (task 8m5): whether several runs of K2 together have enough kills inside a call.

docs/lab/Restart-pair.md, "K2 over several runs", has the rule. One run says PASS for a kind as soon as one kill came
inside such a call. The review of mc5's evidence wants 20 of them for each kind, and a run has less: a kill hits
one call, of whatever kind. This adds up the evidence of runs that are over and judges each run anew with
restart_pair_judge.py. Name every run that was made: a FAIL in one of them is a FAIL here, and one that stopped
is a FAIL too. Runs of another program do not count together, so they are refused.

Exit: 0 every kind is PASS, 1 a FAIL, 2 usage or evidence that does not fit together, 3 no FAIL, but a kind has too few.
"""
import sys

import restart_pair_inside as inside
import restart_pair_judge as verdict

ENOUGH = 20                    # kills inside a call of a kind, over all runs
SAME = ('commit', 'homelabfs.freebsd')  # of plan.txt: the program that was killed


class Unfit(Exception):
    """These directories say nothing together."""


class Run:
    """One run: its verdicts, and for each kind the calls that every kill came inside of."""

    def __init__(self, directory):
        try:
            e = verdict.Evidence(directory)
            self.name, self.program = e.plan['run'], tuple(e.plan[key] for key in SAME)
        except (verdict.Missing, ValueError, KeyError, OSError) as err:
            raise Unfit('%s: %r' % (directory, err)) from None
        if e.names != ['k2']:
            raise Unfit('%s: its steps are %s, not k2 alone' % (directory, ' '.join(e.names)))
        self.found, self.inside = verdict.judge(directory), {kind: [] for kind in inside.KINDS}
        self.whole = self.found.get('k2', ('FAIL',))[0] == 'PASS'
        if self.whole:
            wires = e.step('k2').wires.values()
            self.inside = {kind: [w.inside(kind) for w in wires] for kind in inside.KINDS}

    def failed(self, kind):
        return not self.whole or self.found['k2 ' + kind][0] == 'FAIL'


def together(directories):
    runs = [Run(d) for d in directories]
    if len({r.name for r in runs}) != len(runs):
        raise Unfit('a run is there twice')
    if len({r.program for r in runs}) != 1:
        raise Unfit('the runs are of more than one program')
    return runs


def total(kind, runs):
    """(verdict, kills inside a call, calls that had been carried out, the runs that failed)"""
    kills = [calls for r in runs for calls in r.inside[kind]]
    hit = sum(map(bool, kills))
    done = sum(a['done'] == 'yes' for calls in kills for a in calls)
    bad = [r.name for r in runs if r.failed(kind)]
    if bad:
        return 'FAIL', hit, done, bad
    return 'PASS' if hit >= ENOUGH and (done or kind == 'fsync') else 'NOT SHOWN', hit, done, bad


def table(runs):
    kills = sum(len(r.inside['fsync']) for r in runs)
    lines = ['%d runs, %d kills; commit %s' % (len(runs), kills, runs[0].program[0]), '',
             '| Kind | Verdict | Kills inside a call, of %d wanted | Calls that had been carried out | Runs with a FAIL |' % ENOUGH, '|---|---|---|---|---|']
    for kind in inside.KINDS:
        word, hit, done, bad = total(kind, runs)
        lines.append('| %s | %s | %d | %s | %s |' % (kind, word, hit, 'nobody can tell' if kind == 'fsync' else done, ', '.join(bad) or '-'))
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
    print(table(runs))
    words = {total(kind, runs)[0] for kind in inside.KINDS}
    return 1 if 'FAIL' in words else 3 if 'NOT SHOWN' in words else 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
