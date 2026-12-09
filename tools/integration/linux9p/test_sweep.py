# SPDX-License-Identifier: GPL-2.0-only
"""sweep.py logic over fake harness directories; no kernel tree or compiler.

Each test builds a throwaway tests/ directory whose run.py files pass, fail,
sleep or record their argv, and drives sweep.main() with an injected registry,
--no-verify and a private lock file. The last class checks the real HARNESSES
table against the real tests/ directory, so a harness directory added without
a table entry fails here, before anybody runs a sweep.
"""
import contextlib
import fcntl
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import time
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import sweep  # noqa: E402

PASS = 'import sys\nprint("ran fine")\n'
FAIL = 'import sys\nprint("boom: implicit declaration")\nsys.exit(3)\n'
# Starts a shell child in the harness's process group, records its pid next
# to the output directory, then hangs until the sweep's timeout.
CHILD = ('import subprocess, sys, time\nfrom pathlib import Path\n'
         'child = subprocess.Popen(["sh", "-c", {shell!r}])\n'
         'Path(sys.argv[sys.argv.index("--output") + 1] + ".pid")'
         '.write_text(str(child.pid))\n'
         'time.sleep(60)\n')
ARGV = ('import json, sys\nfrom pathlib import Path\n'
        'Path(sys.argv[sys.argv.index("--output") + 1] + ".argv")'
        '.write_text(json.dumps(sys.argv[1:]))\n')


class FakeTree(unittest.TestCase):
    """A temporary root with tests/, a fake source tree and a lock path."""

    def setUp(self):
        holder = tempfile.TemporaryDirectory()
        self.addCleanup(holder.cleanup)
        self.root = Path(holder.name)
        self.tests = self.root / 'tests'
        self.tests.mkdir()
        self.source = self.root / 'linux'
        self.source.mkdir()
        self.output = self.root / 'out'

    def harness(self, name, body=None, script='run.py'):
        (self.tests / name).mkdir()
        if body is not None:
            (self.tests / name / script).write_text(body)

    def sweep(self, registry, *extra):
        argv = ['--source', str(self.source), '--output', str(self.output),
                '--no-verify', '--lock', str(self.root / 'lock'), *extra]
        text = io.StringIO()
        with contextlib.redirect_stdout(text):
            code = sweep.main(argv, tests_dir=self.tests, registry=registry)
        return code, text.getvalue().splitlines()

    def line(self, lines, name):
        found = [x for x in lines if x.split()[1:2] == [name]
                 or x.split()[1:2] == [name + ':']]
        self.assertEqual(len(found), 1, lines)
        return found[0]


class OutcomeTests(FakeTree):
    def test_pass_only_exits_zero(self):
        self.harness('good', PASS)
        code, lines = self.sweep({'good': (sweep.Run('good'),)})
        self.assertEqual(code, 0)
        self.assertTrue(self.line(lines, 'good').startswith('PASS'))
        self.assertIn('ran fine', (self.output / 'good.log').read_text())

    def test_failure_exits_nonzero_and_names_exit_and_log(self):
        self.harness('good', PASS)
        self.harness('bad', FAIL)
        code, lines = self.sweep({'good': (sweep.Run('good'),),
                                  'bad': (sweep.Run('bad'),)})
        self.assertEqual(code, 1)
        line = self.line(lines, 'bad')
        self.assertTrue(line.startswith('FAIL'))
        self.assertIn('exit 3', line)
        self.assertIn(str(self.output / 'bad.log'), line)
        # A failure does not stop the sweep: the next harness still ran.
        self.assertTrue(self.line(lines, 'good').startswith('PASS'))

    def timed_out_child(self, shell):
        """Sweep a harness that starts `shell` and hangs; return the child pid."""
        self.harness('slow', CHILD.format(shell=shell))
        started = time.monotonic()
        code, lines = self.sweep({'slow': (sweep.Run('slow'),)}, '--timeout', '2')
        self.assertLess(time.monotonic() - started, 30)
        self.assertEqual(code, 1)
        line = self.line(lines, 'slow')
        self.assertTrue(line.startswith('FAIL'))
        self.assertIn('timeout after 2s', line)
        return int((self.output / 'slow.pid').read_text())

    def assert_gone(self, pid):
        # The orphan is reaped by init or a subreaper; allow it a moment.
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            try:
                os.kill(pid, 0)
            except ProcessLookupError:
                return
            time.sleep(0.05)
        os.kill(pid, 9)
        self.fail(f'child {pid} outlived the timed-out harness')

    def test_timeout_fails_and_kills_the_harness_and_its_child(self):
        self.assert_gone(self.timed_out_child('sleep 60'))

    def test_timeout_kills_a_child_that_ignores_sigterm(self):
        # The harness itself dies on SIGTERM; its child does not, so only a
        # SIGKILL to the whole group ends it.
        self.assert_gone(self.timed_out_child('trap "" TERM; sleep 60'))

    def test_go_no_tests_to_run_is_a_failure(self):
        # A Go -run pattern that matches nothing exits 0: a no-op, not a pass.
        self.harness('noop', 'print("ok  \\tpkg\\t0.01s [no tests to run]")\n')
        code, lines = self.sweep({'noop': (sweep.Run('noop'),)})
        self.assertEqual(code, 1)
        line = self.line(lines, 'noop')
        self.assertTrue(line.startswith('FAIL'))
        self.assertIn('no tests to run', line)

    def test_no_tests_to_run_in_a_stage_log_is_a_failure(self):
        # Harnesses keep stage output in their own directory, not on stdout.
        self.harness('noop', 'import sys\nfrom pathlib import Path\n'
                     'out = Path(sys.argv[sys.argv.index("--output") + 1])\n'
                     'out.mkdir()\n(out / "host.log").write_text('
                     '"testing: warning: no tests to run\\nPASS\\n")\n')
        code, lines = self.sweep({'noop': (sweep.Run('noop'),)})
        self.assertEqual(code, 1)
        self.assertIn(str(self.output / 'noop' / 'host.log'), self.line(lines, 'noop'))

    def test_registered_skip_names_its_reason_and_passes(self):
        self.harness('support')
        code, lines = self.sweep({'support': (sweep.Skip('support files only'),)})
        self.assertEqual(code, 0)
        self.assertEqual(self.line(lines, 'support'),
                         'SKIPPED support: support files only')

    def test_results_file_records_every_line(self):
        self.harness('good', PASS)
        self.harness('bad', FAIL)
        self.sweep({'good': (sweep.Run('good'),), 'bad': (sweep.Run('bad'),)})
        results = json.loads((self.output / 'sweep.json').read_text())
        self.assertEqual({r['name']: r['status'] for r in results['results']},
                         {'good': 'PASS', 'bad': 'FAIL'})

    def test_summary_counts(self):
        self.harness('good', PASS)
        self.harness('bad', FAIL)
        self.harness('support')
        _, lines = self.sweep({'good': (sweep.Run('good'),),
                               'bad': (sweep.Run('bad'),),
                               'support': (sweep.Skip('x'),)})
        self.assertEqual(lines[-1], 'sweep: 1 passed, 1 failed, 1 skipped')


class InputTests(FakeTree):
    REGISTRY = {'heavy': (sweep.Run('heavy', needs=('budget-root', 'kernel-headers')),)}

    def test_missing_inputs_skip_and_name_every_missing_option(self):
        self.harness('heavy', FAIL)
        code, lines = self.sweep(self.REGISTRY, '--budget-root', str(self.root))
        self.assertEqual(code, 0)
        self.assertEqual(self.line(lines, 'heavy'),
                         'SKIPPED heavy: needs --kernel-headers (not given)')
        # Skipped means not run: the failing script left no log.
        self.assertFalse((self.output / 'heavy.log').exists())

    def test_given_inputs_reach_the_harness(self):
        self.harness('heavy', ARGV)
        code, _ = self.sweep(self.REGISTRY, '--budget-root', str(self.root),
                             '--kernel-headers', str(self.source))
        self.assertEqual(code, 0)
        argv = json.loads((self.output / 'heavy.argv').read_text())
        self.assertEqual(argv, ['--source', str(self.source),
                                '--output', str(self.output / 'heavy'),
                                '--budget-root', str(self.root),
                                '--kernel-headers', str(self.source)])

    def test_variants_scripts_and_repo_paths(self):
        self.harness('calc', ARGV, script='bounds.py')
        registry = {'calc': (
            sweep.Run('calc', script='bounds.py', source=False),
            sweep.Run('calc-fixture', script='bounds.py',
                      args=('--fixture', '{repo}/docs/x.json')))}
        code, lines = self.sweep(registry)
        self.assertEqual(code, 0)
        self.assertEqual(json.loads((self.output / 'calc.argv').read_text()),
                         ['--output', str(self.output / 'calc')])
        self.assertEqual(
            json.loads((self.output / 'calc-fixture.argv').read_text())[-2:],
            ['--fixture', str(sweep.REPO / 'docs/x.json')])
        self.assertTrue(self.line(lines, 'calc-fixture').startswith('PASS'))


class UnknownHarnessTests(FakeTree):
    def test_unregistered_harness_runs_with_defaults_and_says_so(self):
        self.harness('newcomer', ARGV)
        code, lines = self.sweep({})
        self.assertEqual(code, 0)
        line = self.line(lines, 'newcomer')
        self.assertTrue(line.startswith('PASS'))
        self.assertIn('unregistered', line)
        self.assertEqual(json.loads((self.output / 'newcomer.argv').read_text()),
                         ['--source', str(self.source),
                          '--output', str(self.output / 'newcomer')])

    def test_unregistered_broken_harness_fails(self):
        self.harness('newcomer', FAIL)
        code, lines = self.sweep({})
        self.assertEqual(code, 1)
        self.assertIn('unregistered', self.line(lines, 'newcomer'))

    def test_unregistered_directory_without_run_py_fails(self):
        self.harness('mystery')
        code, lines = self.sweep({})
        self.assertEqual(code, 1)
        line = self.line(lines, 'mystery')
        self.assertTrue(line.startswith('FAIL'))
        self.assertIn('no run.py', line)

    def test_registered_harness_whose_directory_is_gone_fails(self):
        code, lines = self.sweep({'gone': (sweep.Run('gone'),)})
        self.assertEqual(code, 1)
        self.assertIn('missing', self.line(lines, 'gone'))

    def test_registered_script_that_is_gone_fails(self):
        self.harness('renamed')
        code, lines = self.sweep({'renamed': (sweep.Run('renamed'),)})
        self.assertEqual(code, 1)
        self.assertIn('run.py is missing', self.line(lines, 'renamed'))


class SetupTests(FakeTree):
    def test_existing_output_is_refused(self):
        self.output.mkdir()
        with self.assertRaises(SystemExit) as caught:
            self.sweep({})
        self.assertIn('output must not exist', str(caught.exception))

    def test_busy_lock_refuses_after_the_bounded_wait(self):
        self.harness('good', PASS)
        held = os.open(self.root / 'lock', os.O_RDWR | os.O_CREAT, 0o600)
        self.addCleanup(os.close, held)
        fcntl.flock(held, fcntl.LOCK_EX)
        with self.assertRaises(SystemExit) as caught:
            self.sweep({'good': (sweep.Run('good'),)}, '--lock-wait', '0')
        self.assertIn('lock', str(caught.exception))
        # Nothing ran and no output was created while the lock was busy.
        self.assertFalse(self.output.exists())

    def test_lock_is_held_while_harnesses_run_and_released_after(self):
        probe = ('import fcntl, os, sys\n'
                 f'fd = os.open({str(self.root / "lock")!r}, os.O_RDWR)\n'
                 'try:\n    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)\n'
                 'except BlockingIOError:\n    sys.exit(0)\n'
                 'sys.exit(4)\n')
        self.harness('probe', probe)
        code, _ = self.sweep({'probe': (sweep.Run('probe'),)})
        self.assertEqual(code, 0)
        free = os.open(self.root / 'lock', os.O_RDWR)
        self.addCleanup(os.close, free)
        fcntl.flock(free, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_source_commands(self):
        parser = sweep.arguments()
        base = ['--source', '/s', '--output', '/o']
        prepare = str(sweep.HERE / 'prepare.py')
        self.assertEqual(sweep.source_command(parser.parse_args(base)),
                         [sys.executable, prepare, '--destination', '/s', '--verify'])
        self.assertIsNone(sweep.source_command(parser.parse_args(base + ['--no-verify'])))
        self.assertEqual(
            sweep.source_command(parser.parse_args(base + ['--prepare', '--archive', '/a'])),
            [sys.executable, prepare, '--destination', '/s', '--archive', '/a'])

    def test_missing_source_without_prepare_is_refused(self):
        self.source.rmdir()
        with self.assertRaises(SystemExit) as caught:
            self.sweep({})
        self.assertIn('--prepare', str(caught.exception))


class RegistryTests(unittest.TestCase):
    """The committed table matches the committed tests/ directory."""

    def test_every_directory_is_registered_and_every_script_exists(self):
        steps = sweep.plan(sweep.TESTS, sweep.HARNESSES)
        problems = [(name, step) for name, step in steps
                    if isinstance(step, sweep.Problem)
                    or (isinstance(step, sweep.Run) and step.note)]
        self.assertEqual(problems, [])

    def test_line_names_are_unique(self):
        names = [step.name for _, step in sweep.plan(sweep.TESTS, sweep.HARNESSES)
                 if isinstance(step, sweep.Run)]
        self.assertEqual(len(names), len(set(names)))

    def test_needs_are_inputs_the_sweep_can_take(self):
        for _, step in sweep.plan(sweep.TESTS, sweep.HARNESSES):
            if isinstance(step, sweep.Run):
                self.assertLessEqual(set(step.needs), set(sweep.INPUTS))


if __name__ == '__main__':
    unittest.main()
