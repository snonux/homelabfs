#!/usr/bin/env python3
"""canary_smoke.py (task sk5, CN4): the fixed smoke list of the canary and its verdict.

docs/design/Canary-plan.md, step 2 "Smoke". The list names the existing
workloads of nfs7-client.py and guestgate-client.py in their order, with a time
limit each; it starts nothing. The canary's driver (CN5) runs the commands on
the client host and keeps each one's output as NAME.out; the daemon's clean
stop and start come between the phases "before" and "after".

  list                         the list as JSON
  commands --dir D --other O --outputs DIR
                               the command lines of both phases; those after
                               the restart need the outputs of those before
  evaluate DIR [--use-before N --use-after N]
                               the verdict from DIR/NAME.out and from the use
                               of the history's limit "operations" around the
                               smoke (homelabfs_history_use)

Verdict of one workload: pass for exactly one RESULT line, the last, with
"ok": true; fail for one with "ok": false, or whose PROGRESS lines add up to
more than its time limit; unknown for anything else: no output, no RESULT
line, two of them, a cut line. The verdict knows nothing of the run's name,
of a killed workload or of when an output was written: CN6 binds those. The whole smoke is fail if
one failed or more than 2,000 operations were used, else unknown if anything
is unknown (a use that was not given is), else pass.

Exit status: 0 pass, 1 fail, 2 usage, 3 unknown.
"""
import argparse
import hashlib
import json
import os
import sys

OPERATIONS = 2000  # of the history, for the whole smoke (the plan's step 2)
SECONDS = 900      # 15 minutes
NFS7, GATE = 'nfs7-client.py', 'guestgate-client.py'
EXIT = {'pass': 0, 'fail': 1, 'unknown': 3}

# name, phase, tool, arguments, seconds, the workload's name in its RESULT, and
# an estimate of the history operations (from the cost of each call in
# TestCanaryRoundHistoryCost and the calls the workload is assumed to make; no
# kernel client measured them: evaluate takes the measured use).
SMOKE = (
    ('basic', 'before', NFS7, ('basic', '--dir', '{dir}', '--total', '67108864'), 60, 'basic', 10),
    ('rename', 'before', NFS7, ('rename', '--dir', '{dir}', '--other', '{other}'), 120, 'rename', 30),
    ('locks', 'before', NFS7, ('locks', '--dir', '{dir}'), 60, 'locks', 5),
    ('mmap', 'before', NFS7, ('mmap', '--dir', '{dir}', '--other', '{other}'), 180, 'mmap', 200),
    ('ids', 'before', GATE, ('ids', '--dir', '{dir}'), 60, 'ids', 150),
    ('sqlite-paced', 'before', GATE, ('sqlite-paced', '--dir', '{dir}', '--interval', '0'), 180, 'sqlite', 250),
    ('verify-basic', 'after', NFS7, ('verify', '--dir', '{dir}', '--direct', '--file', 'basic.bin', '--sha256', '{sha:basic}'), 60, 'verify', 0),
    ('verify-mmap', 'after', NFS7, ('verify', '--dir', '{dir}', '--direct', '--file', 'mmap.bin', '--sha256', '{sha:mmap}'), 60, 'verify', 0),
    ('sqlite-check', 'after', GATE, ('sqlite-check', '--dir', '{dir}'), 60, 'sqlite-check', 10),
)
FIELDS = ('name', 'phase', 'tool', 'args', 'seconds', 'workload', 'estimate')


def entries():
    return [dict(zip(FIELDS, row)) for row in SMOKE]


def mmap_sha():
    """What the mmap workload leaves: 4 MiB of zeros with 8 at the start of every page."""
    page = b'\x08' + b'\0' * 4095
    return hashlib.sha256(page * 1024).hexdigest()


def result_of(text):
    """The RESULT of one output, or None when it has not exactly one, as its last line."""
    if not text or not text.endswith('\n'):
        return None
    lines = text.splitlines()
    if sum(line.startswith('RESULT ') for line in lines) != 1 or not lines[-1].startswith('RESULT '):
        return None
    try:
        r = json.loads(lines[-1][len('RESULT '):])
    except ValueError:
        return None
    return r if isinstance(r, dict) and isinstance(r.get('ok'), bool) else None


def seconds_of(text):
    """The time of the completed operations, from the PROGRESS lines; None if one cannot be read."""
    total = 0.0
    for line in text.splitlines():
        if line.startswith('PROGRESS '):
            try:
                total += float(line.split()[-1]) / 1000
            except ValueError:
                return None
    return total


def sha_for(name, outputs):
    """The hash a check after the restart has to find, or None while it is not known."""
    if name == 'mmap':
        return mmap_sha()
    r = result_of(outputs.get(name))
    return r.get('sha256') if r and r['ok'] else None


def commands(directory, other, outputs):
    """[(name, phase, seconds, argv or None)]: None while an earlier output is missing."""
    out = []
    for e in entries():
        argv = [e['tool']]
        for arg in e['args']:
            if arg.startswith('{sha:'):
                arg = sha_for(arg[5:-1], outputs)
            elif arg in ('{dir}', '{other}'):
                arg = directory if arg == '{dir}' else other
            argv.append(arg)
        out.append((e['name'], e['phase'], e['seconds'], None if None in argv else argv))
    return out


def judge_one(e, outputs):
    """(verdict, why) of one workload."""
    r = result_of(outputs.get(e['name']))
    if r is None:
        return 'unknown', 'no output' if outputs.get(e['name']) is None else 'not exactly one RESULT line at the end'
    if r.get('workload') != e['workload']:
        return 'unknown', 'the RESULT is of workload %s' % r.get('workload')
    if not r['ok']:
        return 'fail', r.get('error') or r.get('refused') or 'ok is false'
    took = seconds_of(outputs[e['name']])
    if took is None:
        return 'unknown', 'a PROGRESS line whose time cannot be read'
    if took > e['seconds']:
        return 'fail', 'its operations took %.0f s, the limit is %d s' % (took, e['seconds'])
    for arg in e['args']:
        if arg.startswith('{sha:'):
            want = sha_for(arg[5:-1], outputs)
            if want is None:
                return 'unknown', 'the hash of %s is not known' % arg[5:-1]
            if r.get('sha256') != want:
                return 'fail', 'read back %s, written %s' % (r.get('sha256'), want)
    return 'pass', ''


def judge_use(before, after):
    if before is None or after is None or after < before:
        return 'unknown', 'the use of the history before and after the smoke is not known'
    if after - before > OPERATIONS:
        return 'fail', '%d operations used, the budget is %d' % (after - before, OPERATIONS)
    return 'pass', '%d of %d operations' % (after - before, OPERATIONS)


def evaluate(outputs, before=None, after=None):
    """The verdict from the outputs by name (None for a missing one) and the use."""
    rows = {e['name']: judge_one(e, outputs) for e in entries()}
    rows['operations'] = judge_use(before, after)
    verdicts = {v for v, _ in rows.values()}
    verdict = 'fail' if 'fail' in verdicts else 'unknown' if 'unknown' in verdicts else 'pass'
    return {'verdict': verdict, 'ok': verdict == 'pass', 'workloads': {k: {'verdict': v, 'why': why} for k, (v, why) in rows.items()}}


def read_outputs(directory):
    outputs = {}
    for e in entries():
        try:
            with open(os.path.join(directory, e['name'] + '.out'), errors='replace') as f:
                outputs[e['name']] = f.read()
        except OSError:
            outputs[e['name']] = None
    return outputs


def main(argv=None, out=sys.stdout):
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = p.add_subparsers(dest='command', required=True)
    sub.add_parser('list')
    c = sub.add_parser('commands')
    c.add_argument('--dir', required=True)
    c.add_argument('--other', required=True)
    c.add_argument('--outputs', required=True)
    e = sub.add_parser('evaluate')
    e.add_argument('outputs')
    e.add_argument('--use-before', type=int)
    e.add_argument('--use-after', type=int)
    a = p.parse_args(argv)
    if a.command == 'list':
        json.dump({'operations': OPERATIONS, 'seconds': SECONDS, 'workloads': entries()}, out, indent=1, sort_keys=True)
        out.write('\n')
        return 0
    if a.command == 'commands':
        for name, phase, seconds, args in commands(a.dir, a.other, read_outputs(a.outputs)):
            out.write('%s\n' % json.dumps({'name': name, 'phase': phase, 'seconds': seconds, 'argv': args}, sort_keys=True))
        return 0
    v = evaluate(read_outputs(a.outputs), a.use_before, a.use_after)
    out.write('RESULT %s\n' % json.dumps(v, sort_keys=True))
    return EXIT[v['verdict']]


if __name__ == '__main__':
    sys.exit(main())
