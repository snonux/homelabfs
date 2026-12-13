#!/usr/local/bin/python3.12
# SPDX-License-Identifier: GPL-2.0-only
"""Driver skeleton for the native multi-mount transaction lab plan (SN25).

NOT EXECUTABLE against the lab. See tools/lab/native-txn-plan.md. The driver
only prints the plan or checks it. Every run request is refused (exit 2),
because the W8 preconditions are open: multi-mount process identity, the alias
and mmap gate, and the SN23/SN24 engine. A future extension must add the
native target, guard integration and the owner's approval. No 9p.
"""
import argparse
import json
import sys

GUESTS = ('hfs-test0', 'hfs-test1', 'hfs-test2')

# Case families of internal/txconformance.Cases(); the Go test
# TestLabPlanCoversEveryFamily keeps this tuple equal to the suite.
FAMILIES = ('rename', 'hardlink', 'negatives', 'duplicates',
            'delayed-apply', 'closure-recovery', 'cache')

STAGES = (
    {'id': 'P0', 'what': 'inspect VM state; pin host keys', 'families': []},
    {'id': 'P1', 'what': 'create run-owned canaries; seed DefaultFixture', 'families': []},
    {'id': 'P2', 'what': 'CrossMountPOSIX between mounts', 'families': ['exdev']},
    {'id': 'P3', 'what': 'native transaction cases',
     'families': ['rename', 'hardlink', 'negatives', 'duplicates']},
    {'id': 'P4', 'what': 'held apply via daemon failpoint', 'families': ['delayed-apply']},
    {'id': 'P5', 'what': 'crash after decision; normal restart', 'families': ['closure-recovery']},
    {'id': 'P6', 'what': 'mmap helper across mounts and restart', 'families': ['cache']},
    {'id': 'P7', 'what': 'normal unmount; preserve failures', 'families': []},
)

PRECONDITIONS = (
    'multi-mount process identity (docs/spec/FUSE-adapter.md:24-30)',
    'alias/mmap coherence gate (docs/spec/Transactions.md:272-280)',
    'SN23/SN24 engine serving fsapi.TransactionService (zq3)',
    'native txconformance.Target adapter',
    'explicit owner approval of the VM window',
)


def plan():
    """Return the plan document."""
    return {'task': 'SN25', 'executed': False, 'guests': list(GUESTS),
            'ninep': False, 'preconditions': list(PRECONDITIONS),
            'stages': list(STAGES)}


def check():
    """Return a list of plan defects; empty means consistent."""
    defects = []
    covered = {f for stage in STAGES for f in stage['families']}
    for family in FAMILIES:
        if family not in covered:
            defects.append(f'family {family} has no stage')
    ids = [stage['id'] for stage in STAGES]
    if ids != [f'P{i}' for i in range(len(STAGES))]:
        defects.append(f'stage ids out of order: {ids}')
    if any('9p' in stage['what'] for stage in STAGES):
        defects.append('9p must not appear in the native matrix')
    return defects


def main(argv):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--plan', action='store_true', help='print the plan as JSON')
    mode.add_argument('--check', action='store_true', help='check plan consistency')
    mode.add_argument('--approved-run', action='store_true', help='refused: W8 gate')
    args = parser.parse_args(argv)
    if args.plan:
        json.dump(plan(), sys.stdout, indent=2)
        print()
        return 0
    if args.check:
        defects = check()
        for defect in defects:
            print(defect, file=sys.stderr)
        return 1 if defects else 0
    print('refused: the native transaction plan is not executable; open preconditions:',
          file=sys.stderr)
    for item in PRECONDITIONS:
        print(f'  - {item}', file=sys.stderr)
    return 2


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
