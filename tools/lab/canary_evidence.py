#!/usr/bin/env python3
"""canary_evidence.py (CN5 of docs/design/Canary-plan.md): the run's evidence directory.

The driver keeps everything of a run in one working directory: reads, answers, the program.
canary_eval.py judges a directory that holds only the files of its own list. This makes the
second from the first. docs/design/Canary-plan/08-load.md, "The evidence".

  state FILE                     the state text of f3 (canary-steps.sh, state_read) as the four
                                 lists of state-before.json and state-after.json, on stdout
  assemble RUNDIR OUT [--as-if-cleaned TIME]
                                 OUT must not exist. Copies, writes SHA256SUMS, changes nothing
                                 in RUNDIR. A file that is missing is left out: the evaluator
                                 says so. --as-if-cleaned adds what a cleanup that ends well
                                 would add (its result, its last line, the same state): the
                                 driver asks with it, and its own time, whether a served volume may go

Exit status: 0 done, 1 not done, 2 usage.
"""
import argparse
import hashlib
import json
import re
import shutil
import sys
from pathlib import Path

import canary_eval as ev

LISTS = {'vms': 'vms', 'datasets': 'datasets', 'listeners': 'listeners', 'pf rules': 'pf_rules'}


def state(text):
    """{list: lines}; every section must be there, and no command in them may have failed."""
    out, at = {}, None
    lines = text.splitlines()
    if lines[-1:] != ['== end']:
        sys.exit('the state text has no end')
    for line in lines:
        if line.startswith('== '):
            at = LISTS.get(line[3:])
            if at:
                out[at] = []
        elif line.startswith('FAILED'):
            sys.exit('a command of the state text failed: %s' % line)
        elif at:
            out[at].append(' '.join(line.split()))
    if sorted(out) != sorted(LISTS.values()):
        sys.exit('the state text has not the four lists')
    return out


def wanted(name):
    """A name of the evaluator's list, or later bytes of one: those are put in to be seen."""
    return ev.known(re.sub(r'\.later-[0-9TZ]+$', '', name))


def copies(run, plan):
    """{name in the evidence: file of the run} for what is there."""
    out = {}
    for d in ('', 'smoke', 'workload', 'watcher', 'failures', 'client'):
        for p in sorted((run / d).iterdir()) if (run / d).is_dir() else []:
            name = p.relative_to(run).as_posix()
            if p.is_file() and name not in ('journal', 'SHA256SUMS', 'plan.sha256') and wanted(name):
                out[name] = p
    if (run / 'steps.journal').is_file():
        out['journal'] = run / 'steps.journal'
    places = {'rocky-known_hosts': run / 'reviewed/docs/lab/rocky-known_hosts', 'full-suite': run / 'full-suite.txt'}
    for name in plan['artifacts']:
        p = places.get(name, run / 'reviewed/tools/lab' / name)
        if name != ev.PROGRAM and p.is_file():
            out['reviewed/' + name] = p
    return out


def as_if_cleaned(out, run_name, now):
    before = out / 'state-before.json'
    if before.is_file():
        shutil.copyfile(before, out / 'state-after.json')
        with open(out / 'taken.list', 'a') as f:
            f.write('%s %s %s  state-after.json\n' % (now, run_name, hashlib.sha256(before.read_bytes()).hexdigest()))
    for name, line in (('journal', '%s result cleanup rc=0' % now), ('driver.log', 'RESULT PASS cleanup %s' % run_name)):
        with open(out / name, 'a') as f:
            f.write(line + '\n')


def assemble(run, out, cleaned):
    raw = (run / 'plan.json').read_bytes()
    sha = hashlib.sha256(raw).hexdigest()
    if (run / 'plan.sha256').read_text().strip() != sha:
        sys.exit('plan.json is not the one whose hash was recorded')
    plan = json.loads(raw)
    out.mkdir(mode=0o755)
    for name, p in copies(run, plan).items():
        (out / name).parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(p, out / name)
    (out / 'plan.sha256').write_text('%s  plan.json\n' % sha)
    if cleaned:
        as_if_cleaned(out, plan['run'], cleaned)
    print('EVIDENCE %s: %d files' % (out, ev.write_sums(out)))


def main():
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = p.add_subparsers(dest='command', required=True)
    sub.add_parser('state').add_argument('file')
    a = sub.add_parser('assemble')
    a.add_argument('run')
    a.add_argument('out')
    a.add_argument('--as-if-cleaned', metavar='TIME')
    a = p.parse_args()
    if a.command == 'state':
        print(json.dumps(state(Path(a.file).read_text()), sort_keys=True))
        return 0
    try:
        assemble(Path(a.run), Path(a.out), a.as_if_cleaned)
    except (OSError, ValueError, KeyError, ev.Gap) as e:
        sys.exit('%s: %s' % (type(e).__name__, e))
    return 0


if __name__ == '__main__':
    sys.exit(main())
