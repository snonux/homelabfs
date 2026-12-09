#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Run every tests/* harness against one prepared tree; one result line each.

Nothing else compiles the harnesses against the current kernel source, so one
can stop building without anybody noticing (zt4: reclaim after kt4/et4). This
sweep takes one prepare.py tree, runs each harness that needs nothing beyond
that tree and the repository, and prints PASS, FAIL or SKIPPED (with the
reason) per harness. A harness compiles and runs in one step; none has a
compile-only mode. Exit status: 0 no failure, 1 at least one FAIL.

The sweep holds the shared harness flock itself (do not wrap it in flock(1)
on the same path). It sets no memory limit: run it under a cap, for example
  systemd-run --user --scope -q -p MemoryMax=6G -p MemorySwapMax=0 \\
      python3 tools/integration/linux9p/sweep.py --source TREE --output NEW
No kernel, VM, mount or lab host is touched.
"""
import argparse
import contextlib
import dataclasses
import fcntl
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent
REPO = HERE.parents[2]
TESTS = HERE / 'tests'
DEFAULT_LOCK = Path('/home/paul/tmp/claude/harness.lock')
# prepare.py hashes the whole tree; a fresh preparation may also download the
# pinned archive (60 s socket timeout per read, 256 MiB at most).
PREPARE_TIMEOUT = 1800
# Inputs only the operator can supply. A harness needing one that was not
# given is SKIPPED with the missing options named.
INPUTS = ('budget-root', 'kernel-headers', 'host-tree')
# Go's marker for a -run pattern that matched nothing (it still exits 0).
NO_TESTS = b'no tests to run'


@dataclasses.dataclass(frozen=True)
class Run:
    """One harness invocation: a result line and an output subdirectory."""
    name: str
    script: str = 'run.py'
    args: tuple = ()        # extra argv; '{repo}' expands to the checkout
    needs: tuple = ()       # INPUTS passed through as --<input> PATH
    source: bool = True     # False: the script takes no --source
    note: str = ''          # appended to the result line


@dataclasses.dataclass(frozen=True)
class Skip:
    """A directory that is deliberately not run, and why."""
    reason: str


@dataclasses.dataclass(frozen=True)
class Problem:
    """A table/directory mismatch: reported as FAIL without running."""
    reason: str


def sanitized(name):
    return (Run(name, args=('--sanitize',)),)


FIXTURES = '{repo}/docs/spec/retained9p-fixtures'
# One entry per directory under tests/. A new directory without an entry is
# still reported (see plan()), and test_sweep.py fails until it has one.
# The budget-root harnesses run bounded Go overlay tests and keep their own
# temporaries index in that root; --output must then lie inside it.
HARNESSES = {
    'capture': (Run('capture'),),
    'codec': sanitized('codec'),
    'common': (Skip('no harness: support files shared by other harnesses '
                    '(its *_test.py are unit tests without kernel source)'),),
    'controlled': (Run('controlled', needs=('budget-root',)),),
    'controlled_crypto': (Run('controlled_crypto',
                              needs=('budget-root', 'kernel-headers')),),
    'controlled_provider': (Run(
        'controlled_provider', needs=('budget-root', 'kernel-headers'),
        args=('--fixture', '{repo}/internal/controlledruntime/testdata/guest-artifacts.json')),),
    'controlled_received': (Run('controlled_received',
                                needs=('budget-root', 'host-tree')),),
    'cursor': sanitized('cursor'),
    # dirty always builds with the sanitizers; its fixture is in the checkout.
    'dirty': (Run('dirty', args=('--fixture', FIXTURES + '/views.json')),),
    'huge': (Run('huge'),),
    # A closed-union size calculator: no kernel source, but it is cheap and
    # its vectors feed dirty/host_codec.py, so it runs.
    'leases': (Run('leases', script='bounds.py', source=False),),
    'mapped': (Run('mapped', needs=('budget-root',)),),
    'mount_hello': sanitized('mount_hello'),
    'policy': sanitized('policy'),
    'pressure': (Skip('no run.py: view/run.py --pressure builds these sources '
                      '(line view-pressure)'),),
    # Compile only: the consumer binary is driven by a Go host test.
    'readdir_cleanup': (Run('readdir_cleanup', script='build.py',
                            args=('--sanitize',)),),
    'reclaim': sanitized('reclaim'),
    'requests': (Run('requests'),),
    'root': sanitized('root'),
    'setattr': sanitized('setattr'),
    'tag': sanitized('tag'),
    'transport': sanitized('transport'),
    'view': (Run('view', args=('--sanitize',)),
             Run('view-pressure', args=('--pressure', '--sanitize'))),
}


def plan(tests_dir, registry):
    """Return (directory, Run|Skip|Problem) for every directory and entry.

    Directories and table entries are both walked, so neither a new
    directory nor a stale entry can drop out of the report.
    """
    present = {p.name for p in tests_dir.iterdir()
               if p.is_dir() and p.name != '__pycache__'}
    steps = []
    for name in sorted(present | set(registry)):
        if name not in present:
            steps.append((name, Problem(f'registered in HARNESSES but tests/{name} is missing')))
        elif name in registry:
            steps += [(name, check_script(tests_dir / name, entry))
                      for entry in registry[name]]
        elif (tests_dir / name / 'run.py').is_file():
            steps.append((name, Run(name, note='unregistered: ran with default '
                                    'arguments; add it to HARNESSES in sweep.py')))
        else:
            steps.append((name, Problem('unregistered directory with no run.py: '
                                        'add it to HARNESSES in sweep.py')))
    return steps


def check_script(directory, entry):
    if isinstance(entry, Run) and not (directory / entry.script).is_file():
        return Problem(f'{entry.name}: {entry.script} is missing')
    return entry


def command(run, directory, source, output, inputs):
    argv = [sys.executable, str(directory / run.script)]
    if run.source:
        argv += ['--source', str(source)]
    argv += ['--output', str(output / run.name)]
    argv += [arg.replace('{repo}', str(REPO)) for arg in run.args]
    for need in run.needs:
        argv += ['--' + need, str(inputs[need])]
    return argv


def stop(process):
    """End a timed-out harness and whatever it started (its own session).

    SIGTERM gives the group 5 s to clean up. SIGKILL then goes to the group
    in every case: the leader exiting says nothing about a member that
    ignores SIGTERM, and the group outlives its leader while one remains.
    """
    with contextlib.suppress(ProcessLookupError):
        os.killpg(process.pid, signal.SIGTERM)
    with contextlib.suppress(subprocess.TimeoutExpired):
        process.wait(timeout=5)
    with contextlib.suppress(ProcessLookupError):
        os.killpg(process.pid, signal.SIGKILL)
    process.wait()


def noop_log(run, output):
    """The first log saying Go ran no test, or None.

    `go test -run` with a pattern that matches nothing exits 0, so a renamed
    test would turn a harness into a passing no-op. The harness's stdout and
    the stage logs in its own output directory are both searched.
    """
    logs = [output / (run.name + '.log')]
    if (output / run.name).is_dir():
        logs += sorted((output / run.name).rglob('*.log'))
    for log in logs:
        if log.is_file() and NO_TESTS in log.read_bytes():
            return log
    return None


@dataclasses.dataclass(frozen=True)
class Sweep:
    """What every harness of one sweep shares."""
    tests: Path
    source: Path
    output: Path
    inputs: dict
    timeout: int


def execute(run, directory, sweep):
    """Run one harness; return (status, detail) with its output in a log."""
    output, timeout = sweep.output, sweep.timeout
    log = output / (run.name + '.log')
    argv = command(run, sweep.tests / directory, sweep.source, output, sweep.inputs)
    # No bytecode: the harnesses import each other from the checkout.
    environment = dict(os.environ, PYTHONDONTWRITEBYTECODE='1')
    with log.open('w') as stream:
        stream.write('argv=' + json.dumps(argv) + '\n')
        stream.flush()
        process = subprocess.Popen(argv, cwd=output, stdin=subprocess.DEVNULL,
                                   stdout=stream, stderr=subprocess.STDOUT,
                                   env=environment, start_new_session=True)
        try:
            code = process.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            stop(process)
            return 'FAIL', f'timeout after {timeout}s; log {log}'
    if code < 0:
        # SIGKILL here is usually the memory cap: a finding, not a retry.
        return 'FAIL', f'killed by signal {-code}; log {log}'
    if code:
        return 'FAIL', f'exit {code}; log {log}'
    empty = noop_log(run, output)
    if empty:
        return 'FAIL', f'exit 0 but Go reported "no tests to run"; log {empty}'
    return 'PASS', ''


def result(directory, step, sweep):
    """Turn one plan step into a result record, running it if it is a Run."""
    record = {'directory': directory, 'name': directory, 'seconds': 0.0}
    if isinstance(step, Skip):
        return dict(record, status='SKIPPED', detail=step.reason)
    if isinstance(step, Problem):
        return dict(record, status='FAIL', detail=step.reason)
    record['name'] = step.name
    missing = [need for need in step.needs if need not in sweep.inputs]
    if missing:
        options = ', '.join('--' + need for need in missing)
        return dict(record, status='SKIPPED', detail=f'needs {options} (not given)')
    started = time.monotonic()
    status, detail = execute(step, directory, sweep)
    detail = '; '.join(part for part in (detail, step.note) if part)
    return dict(record, status=status, detail=detail,
                seconds=round(time.monotonic() - started, 1))


def line(record):
    text = f'{record["status"]:<7} {record["name"]}'
    if record['detail']:
        text += ': ' + record['detail']
    if record['status'] != 'SKIPPED' and record['seconds']:
        text += f' ({record["seconds"]}s)'
    return text


def take_lock(path, wait):
    """Take the exclusive harness flock, waiting at most `wait` seconds."""
    path.parent.mkdir(parents=True, exist_ok=True)
    descriptor = os.open(path, os.O_RDWR | os.O_CREAT, 0o600)
    deadline = time.monotonic() + wait
    while True:
        try:
            fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
            return descriptor
        except BlockingIOError:
            if time.monotonic() >= deadline:
                os.close(descriptor)
                raise SystemExit(f'refuse: harness lock {path} still held after {wait}s')
            time.sleep(1)


def source_command(args):
    """The prepare.py argv for this sweep's tree, or None with --no-verify."""
    argv = [sys.executable, str(HERE / 'prepare.py'), '--destination', str(args.source)]
    if args.prepare:
        return argv + (['--archive', str(args.archive)] if args.archive else [])
    return None if args.no_verify else argv + ['--verify']


def ready_source(args):
    """Prepare a new tree or verify the given one; refuse a missing tree."""
    if args.prepare == args.source.exists():
        raise SystemExit('refuse: --prepare needs a --source that does not exist yet'
                         if args.prepare else
                         'refuse: --source does not exist; pass --prepare to create it')
    argv = source_command(args)
    if argv and subprocess.run(argv, stdin=subprocess.DEVNULL,
                               timeout=PREPARE_TIMEOUT).returncode:
        raise SystemExit('refuse: prepare.py did not accept the source tree')


def arguments():
    parser = argparse.ArgumentParser(description=__doc__,
                                     formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--source', type=Path, required=True,
                        help='prepare.py tree (with --prepare: where to create it)')
    parser.add_argument('--output', type=Path, required=True,
                        help='new directory for logs, harness outputs and sweep.json')
    parser.add_argument('--prepare', action='store_true',
                        help='create --source with prepare.py first')
    parser.add_argument('--archive', type=Path, help='pinned archive for --prepare')
    parser.add_argument('--no-verify', action='store_true',
                        help='skip prepare.py --verify (a tree under edit)')
    parser.add_argument('--timeout', type=int, default=300,
                        help='seconds per harness (default 300)')
    parser.add_argument('--lock', type=Path, default=DEFAULT_LOCK,
                        help=f'flock path (default {DEFAULT_LOCK})')
    parser.add_argument('--lock-wait', type=int, default=1800,
                        help='seconds to wait for the lock (default 1800)')
    for name in INPUTS:
        parser.add_argument('--' + name, type=Path,
                            help='passed to the harnesses that need it; '
                                 'without it they are SKIPPED')
    return parser


def main(argv=None, tests_dir=TESTS, registry=None):
    args = arguments().parse_args(argv)
    args.source, output = args.source.absolute(), args.output.absolute()
    if output.exists() or output.is_symlink():
        raise SystemExit('refuse: output must not exist')
    lock = take_lock(args.lock, args.lock_wait)
    try:
        ready_source(args)
        output.mkdir(parents=True, mode=0o700)
        inputs = {name: getattr(args, name.replace('-', '_')) for name in INPUTS}
        inputs = {name: path.absolute() for name, path in inputs.items() if path}
        sweep = Sweep(tests_dir, args.source, output, inputs, args.timeout)
        records = []
        for directory, step in plan(tests_dir, HARNESSES if registry is None else registry):
            records.append(result(directory, step, sweep))
            print(line(records[-1]), flush=True)
    finally:
        os.close(lock)
    (output / 'sweep.json').write_text(json.dumps(
        {'source': str(args.source), 'results': records}, indent=2) + '\n')
    count = {status: sum(r['status'] == status for r in records)
             for status in ('PASS', 'FAIL', 'SKIPPED')}
    print(f'sweep: {count["PASS"]} passed, {count["FAIL"]} failed, {count["SKIPPED"]} skipped')
    return 1 if count['FAIL'] else 0


if __name__ == '__main__':
    sys.exit(main())
