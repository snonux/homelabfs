"""Actual driver CLI with owned local fake SSH children; no host contact."""
import contextlib
import errno
import hashlib
import io
import json
import os
from pathlib import Path
import re
import runpy
import select
import shlex
import signal
import socket
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / 'wait-lab-ready.py'
NATIVE_KEYS = HERE.parents[1] / 'docs/lab/f3-known_hosts'
# The driver's real per-command bound, read from the script, never changed here.
COMMAND_SECONDS = int(re.search(r'^COMMAND_SECONDS = (\d+)$', SCRIPT.read_text(), re.MULTILINE).group(1))
# A fake SSH child that prints nothing and keeps stdout open, as a stuck real
# SSH does. Its only correct outcome is the driver's command timeout, so
# run_cli moves the injected clock past that bound when it launches one
# instead of waiting it out in real time. It sleeps far past RUN_CLI_SECONDS,
# so a driver that stops enforcing the bound meets the guard below instead of
# finishing when the child exits (review 345 M6).
HANG = 'import time; time.sleep(600)'
# Hard real-time guard on one in-process CLI run. A correct run takes well
# under a second; the guard fails the test instead of hanging the suite.
RUN_CLI_SECONDS = 60


class GuardExpired(BaseException):
    """run_cli's real-time guard fired; BaseException so the driver cannot absorb it."""


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def plan_hash(plan):
    raw = json.dumps(plan, ensure_ascii=False, separators=(',', ':'), allow_nan=False)
    for char, escaped in (('&', r'\u0026'), ('<', r'\u003c'), ('>', r'\u003e'),
                          ('\u2028', r'\u2028'), ('\u2029', r'\u2029')):
        raw = raw.replace(char, escaped)
    return hashlib.sha256(raw.encode()).hexdigest()


def inventory(mode, states=None):
    running = {'hfs-test0', 'hfs-test1', 'hfs-test2'} if mode == 'native-boot' else {'rocky'}
    rows = ['NAME DATASTORE LOADER CPU MEMORY VNC AUTO STATE']
    for name in ('hfs-test0', 'hfs-test1', 'hfs-test2', 'rocky', 'freebsd'):
        state = 'Running (1234)' if name in running else 'Stopped'
        if states and name in states:
            state = states[name]
        rows.append(f'{name} lab uefi 2 2G - Yes [1] {state}')
    return '\n'.join(rows) + '\n'


def command_records(stdout):
    return [json.loads(line) for line in stdout.splitlines() if line.startswith('{')]


class ReadinessCLI(unittest.TestCase):
    def run_cli(self, mode='native-boot', behavior=None, mutate=None, env_mutate=None,
                expire_after_round=False, spawn_signal=None, spawn_error=None, sleep_advance=0,
                stdout_sink=None, host_tcp=None):
        children, calls = [], []
        self.tcp_calls = []
        real_popen, real_monotonic, real_sleep = subprocess.Popen, time.monotonic, time.sleep
        real_socket = socket.socket
        offset = [0]
        def clock():
            return real_monotonic() * 4 + offset[0]
        def sleep(_seconds):
            # subprocess.wait() also uses time.sleep for short child-exit
            # polls. Only the driver's two-second round wait advances the
            # simulated readiness deadline.
            if _seconds < 0.1:
                real_sleep(_seconds)
                return
            if expire_after_round:
                offset[0] += 200
            else:
                offset[0] += sleep_advance
                real_sleep(0.005)
        def success(argv, _count):
            if argv[-1] == 'doas -n vm list':
                return 'print(' + repr(inventory(mode)) + ', end="")'
            if argv[-1].startswith('exec /usr/bin/nc '):
                return 'pass'
            kernel = 'rocky-kernel' if argv[-2] == 'root@rocky.test' else '15.1-RELEASE'
            return 'print(' + repr(kernel) + '); print("0")'
        def launch(argv, **kwargs):
            self.assertEqual(argv[0], '/usr/bin/ssh')
            self.assertIn('StrictHostKeyChecking=yes', argv)
            self.assertEqual(argv[1:3], ['-F', '/dev/null'])
            calls.append(argv)
            if spawn_error:
                if spawn_signal:
                    os.kill(os.getpid(), spawn_signal)
                raise spawn_error
            script = behavior(argv, len(calls), success) if behavior else success(argv, len(calls))
            if spawn_signal:
                script = ('import signal, time; '
                          'blocked = signal.pthread_sigmask(signal.SIG_BLOCK, set()); '
                          'print("unblocked" if not blocked & {signal.SIGINT, signal.SIGTERM} '
                          'else "blocked", flush=True); time.sleep(10)')
            child = real_popen([sys.executable, '-c', script], **kwargs)
            children.append(child)
            if script == HANG:
                offset[0] += COMMAND_SECONDS
            if spawn_signal:
                self.assertTrue(select.select([child.stdout], [], [], 2)[0], 'fake child must start')
                self.assertEqual(child.stdout.readline(), b'unblocked\n', 'child must restore its signal mask')
                # Popen has created a real child, but command() does not own its
                # returned handle yet. Delivery must wait for that handoff.
                os.kill(os.getpid(), spawn_signal)
            return child
        with real_socket(socket.AF_INET, socket.SOCK_STREAM) as listener, \
                tempfile.TemporaryDirectory() as directory:
            listener.bind(('127.0.0.1', 0))
            local_address = listener.getsockname()
            fixture = self
            class LocalHostConnection(real_socket):
                def connect(self, address):
                    fixture.assertEqual(address, ('192.0.2.133', 22))
                    fixture.assertEqual(self.family, socket.AF_INET)
                    fixture.tcp_calls.append((address, self.gettimeout(), len(calls)))
                    if host_tcp:
                        host_tcp(len(fixture.tcp_calls), listener)
                    else:
                        listener.listen()
                    # Exercise real connect/refusal and socket cleanup locally.
                    return super().connect(local_address)
            root = Path(directory)
            host_keys, guest_keys = root / 'reviewed-host-keys', root / 'reviewed-guest-keys'
            key = NATIVE_KEYS.read_text().splitlines()[0].split()[2]
            host_keys.write_text('f3 ssh-ed25519 ' + key + '\n')
            guest_keys.write_text(NATIVE_KEYS.read_text() + 'rocky.test ssh-ed25519 ' + key + '\n')
            policy_path = root / 'policy.json'
            policy_path.write_text(json.dumps({'host_address': '192.0.2.133',
                                               'host_keys': 'host-pins', 'guest_keys': 'guest-pins'}))
            artifacts = [{'id': identity, 'path': str(path), 'sha256': digest(path)}
                         for identity, path in (('ready', SCRIPT), ('policy', policy_path),
                                                ('host-pins', host_keys), ('guest-pins', guest_keys))]
            args = ['--mode', mode, '--policy-artifact', 'policy']
            plan = {'schema': 1, 'run_id': 'fake-readiness', 'stage': 'stage1', 'prepared_guests': True,
                    'state_dir': str(root),
                    'targets': [{'name': f'hfs-test{i}', 'host': 'f3', 'initial_state': 'Stopped',
                                 'address': f'172.31.253.{11+i}', 'kernel': '15.1-RELEASE'} for i in range(3)] +
                               [{'name': 'rocky', 'host': 'f3', 'initial_state': 'Running',
                                 'address': 'rocky.test', 'kernel': 'rocky-kernel'},
                                {'name': 'freebsd', 'host': 'f3', 'initial_state': 'Stopped',
                                 'address': 'freebsd.test', 'kernel': '15.1-RELEASE'}],
                    'artifacts': artifacts,
                    'steps': [{'contract': 'prepared-lab-preflight-v1', 'args': ['--policy-artifact', 'policy']},
                              {'contract': 'lab-readiness-v1:' + mode, 'action': 'driver', 'effects': 'read-only',
                               'phase': 'setup' if mode == 'native-boot' else 'restore', 'args': args,
                               'artifact': 'ready', 'timeout_seconds': 180, 'max_attempts': 1}]}
            if mutate:
                mutate(plan, root)
            path = root / 'plan.json'
            path.write_text(json.dumps(plan))
            env = {'HFS_LAB_PLAN': str(path), 'HFS_LAB_PLAN_HASH': plan_hash(plan),
                   'HFS_LAB_RUN_ID': 'fake-readiness'}
            if env_mutate:
                env_mutate(env)
            stdout = stdout_sink if stdout_sink is not None else io.StringIO()
            stderr = io.StringIO()
            handlers = {sig: signal.getsignal(sig) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGALRM)}
            original_mask = signal.pthread_sigmask(signal.SIG_BLOCK, set())
            guard_fired = []
            def guard(_signum, _frame):
                guard_fired.append(True)
                raise GuardExpired(f'CLI still running after {RUN_CLI_SECONDS} s')
            signal.signal(signal.SIGALRM, guard)
            signal.setitimer(signal.ITIMER_REAL, RUN_CLI_SECONDS)
            try:
                with mock.patch.dict(os.environ, env), mock.patch.object(subprocess, 'Popen', launch), \
                        mock.patch.object(socket, 'socket', LocalHostConnection), \
                        mock.patch.object(time, 'monotonic', clock), mock.patch.object(time, 'sleep', sleep), \
                        mock.patch.object(sys, 'argv', [str(SCRIPT)] + args), \
                        contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
                    try:
                        runpy.run_path(str(SCRIPT), run_name='__main__')
                    except SystemExit as error:
                        code = error.code
                    except GuardExpired:
                        pass
                    else:
                        self.fail('actual CLI did not return through sys.exit')
            finally:
                signal.setitimer(signal.ITIMER_REAL, 0)
                restored_mask = signal.pthread_sigmask(signal.SIG_BLOCK, set())
                signal.pthread_sigmask(signal.SIG_SETMASK, original_mask)
                for sig, handler in handlers.items():
                    signal.signal(sig, handler)
                unreaped = [child for child in children if child.returncode is None]
                # Keep a regression failure from leaking the fixture itself;
                # the assertion still requires the driver to perform reaping.
                for child in unreaped:
                    try:
                        os.killpg(child.pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                    child.wait()
                    child.stdout.close()
                    child.stderr.close()
            self.assertFalse(guard_fired, f'the CLI ran past the {RUN_CLI_SECONDS} s guard (a lost command bound?)')
            self.assertEqual(restored_mask, original_mask, 'parent must restore its signal mask')
            self.assertFalse(unreaped, 'all local children must be waited/reaped by the driver')
            for call in calls:
                if call[-2].startswith('root@'):
                    self.assertIn('UserKnownHostsFile=' + str(guest_keys), call)
                    proxy = shlex.split(next(item for item in call
                                             if item.startswith('ProxyCommand=')).split('=', 1)[1])
                    self.assertIn('UserKnownHostsFile=' + str(host_keys), proxy)
                    self.assertIn('HostName=192.0.2.133', proxy)
                    self.assertIn('HostKeyAlias=f3', proxy)
                else:
                    self.assertIn('UserKnownHostsFile=' + str(host_keys), call)
                    self.assertIn('HostName=192.0.2.133', call)
                    self.assertIn('HostKeyAlias=f3', call)
            return code, stdout.getvalue(), stderr.getvalue(), calls

    def test_host_tcp_refusal_then_ready_precedes_any_ssh_in_both_modes(self):
        for mode in ('native-boot', 'rocky-restore'):
            with self.subTest(mode=mode):
                def host_tcp(count, listener):
                    if count == 2:
                        listener.listen()
                code, stdout, stderr, calls = self.run_cli(mode, host_tcp=host_tcp)
                self.assertEqual(code, 0, stderr)
                self.assertEqual(len(self.tcp_calls), 2)
                self.assertTrue(all(address == ('192.0.2.133', 22) and 0 < timeout <= 8 and ssh == 0
                                    for address, timeout, ssh in self.tcp_calls))
                self.assertEqual(stdout.count('host TCP not ready:'), 1)
                self.assertIn(os.strerror(errno.ECONNREFUSED), stdout)
                self.assertEqual(calls[0][-1], 'doas -n vm list')
                self.assertEqual(calls[-1][-1], 'doas -n vm list')

    def test_host_tcp_refusal_deadline_never_dispatches_ssh(self):
        for mode in ('native-boot', 'rocky-restore'):
            code, stdout, stderr, calls = self.run_cli(
                mode, host_tcp=lambda *_: None, expire_after_round=True)
            self.assertEqual(code, 20, stderr)
            self.assertIn('host TCP not-ready probes exhausted deadline', json.loads(stderr)['error'])
            self.assertEqual(len(self.tcp_calls), 1)
            self.assertEqual(calls, [])
            self.assertEqual(stdout.count('host TCP not ready:'), 1)

    def test_real_local_connect_timeout_is_bounded_by_remaining_deadline(self):
        readiness = runpy.run_path(str(SCRIPT))
        real_socket = socket.socket
        with real_socket(socket.AF_INET, socket.SOCK_STREAM) as listener, \
                real_socket(socket.AF_INET, socket.SOCK_STREAM) as queued:
            listener.bind(('127.0.0.1', 0))
            listener.listen(0)
            local_address = listener.getsockname()
            queued.settimeout(1)
            queued.connect(local_address)  # Fill the local accept queue.
            timeouts, connections = [], []
            fixture = self
            class LocalHostConnection(real_socket):
                def connect(self, address):
                    fixture.assertEqual(address, ('192.0.2.133', 22))
                    timeouts.append(self.gettimeout())
                    connections.append(self)
                    return super().connect(local_address)
            stdout = io.StringIO()
            started = time.monotonic()
            with mock.patch.object(socket, 'socket', LocalHostConnection), contextlib.redirect_stdout(stdout):
                with self.assertRaisesRegex(readiness['Blocked'], 'host TCP not-ready probes exhausted deadline'):
                    readiness['wait_host_tcp']('192.0.2.133', started + 0.05)
            self.assertLess(time.monotonic() - started, 1)
            self.assertEqual(len(timeouts), 1)
            self.assertTrue(0 < timeouts[0] <= 0.05)
            self.assertEqual(connections[0].fileno(), -1, 'timed-out socket must close')
            self.assertIn('host TCP not ready:', stdout.getvalue())
            self.assertNotIn('host TCP ready:', stdout.getvalue())

    def test_signal_during_host_tcp_gate_never_retries_or_dispatches_ssh(self):
        for sig in (signal.SIGINT, signal.SIGTERM):
            def host_tcp(*_):
                os.kill(os.getpid(), sig)
            code, _, stderr, calls = self.run_cli(host_tcp=host_tcp)
            self.assertEqual(code, 1, stderr)
            self.assertEqual(json.loads(stderr)['status'], 'uncertain')
            self.assertEqual(len(self.tcp_calls), 1)
            self.assertEqual(calls, [])

    def test_unexpected_host_network_errors_never_retry_or_dispatch_ssh(self):
        for number in (errno.EACCES, errno.EBADF, errno.EADDRNOTAVAIL, errno.EINTR):
            with self.subTest(errno=number):
                def host_tcp(*_):
                    raise OSError(number, os.strerror(number))
                code, stdout, stderr, calls = self.run_cli(host_tcp=host_tcp)
                self.assertEqual(code, 20, stderr)
                self.assertEqual(json.loads(stderr)['status'], 'blocked')
                self.assertEqual(len(self.tcp_calls), 1)
                self.assertEqual(calls, [])
                self.assertNotIn('host TCP not ready:', stdout)

    def test_only_known_not_established_host_tcp_errors_can_wait(self):
        errors = [TimeoutError('local connect timeout')]
        errors += [OSError(number, os.strerror(number)) for number in
                   (errno.ETIMEDOUT, errno.EHOSTUNREACH, errno.ENETUNREACH)]
        for error in errors:
            with self.subTest(error=error):
                def host_tcp(count, listener):
                    if count == 1:
                        raise error
                    listener.listen()
                code, stdout, stderr, calls = self.run_cli(host_tcp=host_tcp)
                self.assertEqual(code, 0, stderr)
                self.assertEqual(len(self.tcp_calls), 2)
                self.assertTrue(all(ssh == 0 for _, _, ssh in self.tcp_calls))
                self.assertEqual(stdout.count('host TCP not ready:'), 1)
                self.assertEqual(calls[0][-1], 'doas -n vm list')

    def test_host_tcp_wait_consumes_original_inventory_and_guest_deadline(self):
        for mode in ('native-boot', 'rocky-restore'):
            def host_tcp(count, listener):
                if count == 2:
                    listener.listen()
            def behavior(argv, count, success):
                if argv[-1] == 'doas -n vm list':
                    name = 'hfs-test0' if mode == 'native-boot' else 'rocky'
                    return 'print(' + repr(inventory(mode, {name: 'Stopped'})) + ')'
                return success(argv, count)
            code, _, stderr, calls = self.run_cli(
                mode, behavior=behavior, host_tcp=host_tcp, sleep_advance=95)
            self.assertEqual(code, 20, stderr)
            self.assertIn('completed boot inventories exhausted deadline', json.loads(stderr)['error'])
            self.assertEqual(len(self.tcp_calls), 2)
            self.assertEqual(len(calls), 1, 'host wait must not reset the total deadline')

    def test_both_success_modes_prove_inventory_and_pinned_root_kernel_uid(self):
        for mode, guests in (('native-boot', 3), ('rocky-restore', 1)):
            with self.subTest(mode=mode):
                code, stdout, stderr, calls = self.run_cli(mode)
                self.assertEqual(code, 0, stderr)
                self.assertEqual(len(calls), 2 + guests * 2)
                self.assertEqual(calls[0][-1], 'doas -n vm list')
                self.assertEqual(calls[-1][-1], 'doas -n vm list')
                self.assertEqual(stdout.count('pinned root SSH ready'), guests)
                self.assertEqual(stdout.count('exact completed VM inventory verified'), 2)
                self.assertEqual(sum(call[-1] == '/usr/bin/uname -r; /usr/bin/id -u' for call in calls), guests)
                self.assertEqual(command_records(stdout), [])

    def test_successful_stderr_is_logged_without_changing_exact_stdout_parsing(self):
        warning = b'OpenSSH diagnostic\ncontrol:\x1b invalid:\xff\n'
        for mode in ('native-boot', 'rocky-restore'):
            with self.subTest(mode=mode):
                def behavior(argv, count, success):
                    return (success(argv, count) + '; import sys; '
                            'sys.stderr.buffer.write(' + repr(warning) + ')')
                code, stdout, stderr, calls = self.run_cli(mode, behavior)
                self.assertEqual(code, 0, stderr)
                self.assertEqual(stderr, '')
                records = command_records(stdout)
                self.assertEqual(len(records), len(calls))
                for record, argv in zip(records, calls):
                    self.assertEqual(record['event'], 'ssh-command')
                    self.assertEqual(record['argv'], argv)
                    self.assertEqual(record['returncode'], 0)
                    self.assertEqual(record['stderr'], warning.decode(errors='replace'))
                    self.assertFalse(record['output_truncated'])
                    if argv[-1] == 'doas -n vm list':
                        self.assertEqual(record['stdout'], inventory(mode))
                    elif argv[-1].startswith('exec /usr/bin/nc '):
                        self.assertEqual(record['stdout'], '')
                    else:
                        kernel = 'rocky-kernel' if mode == 'rocky-restore' else '15.1-RELEASE'
                        self.assertEqual(record['stdout'], kernel + '\n0\n')
                self.assertNotIn('\x1b', stdout, 'log must escape terminal controls')

    def test_stdout_diagnostics_are_not_filtered_into_identity_success(self):
        for mode in ('native-boot', 'rocky-restore'):
            def behavior(argv, count, success):
                extra = ('; print("unexpected stdout warning"); import sys; '
                         'sys.stderr.write("retained diagnostic\\n")') if count == 3 else ''
                return success(argv, count) + extra
            code, stdout, stderr, calls = self.run_cli(mode, behavior)
            self.assertEqual(code, 20, stderr)
            self.assertEqual(len(calls), 3)
            record, = command_records(stdout)
            self.assertEqual(record['returncode'], 0)
            self.assertIn('unexpected stdout warning\n', record['stdout'])
            self.assertEqual(record['stderr'], 'retained diagnostic\n')

    def test_uncertain_command_records_observed_status_and_bounded_streams(self):
        streams = ('import sys; sys.stdout.write("partial stdout\\n"); sys.stdout.flush(); '
                   'sys.stderr.write("transport diagnostic\\n"); sys.stderr.flush(); ')
        failures = [('255', streams + 'sys.exit(255)', 255, 'transport lost'),
                    ('signal', streams + 'import os, signal; os.kill(os.getpid(), signal.SIGTERM)',
                     -signal.SIGTERM, 'transport lost'),
                    ('timeout', streams + 'import time; time.sleep(10)', None, 'timeout'),
                    ('overflow', 'import sys; sys.stdout.write("O" * 10240); sys.stdout.flush(); '
                     'sys.stderr.write("E" * 10240); sys.stderr.flush()', None, 'overflow')]
        for position in (1, 3):
            for name, failure, expected_code, reason in failures:
                with self.subTest(position=position, failure=name):
                    def behavior(argv, count, success):
                        return failure if count == position else success(argv, count)
                    code, stdout, stderr, calls = self.run_cli('rocky-restore', behavior)
                    self.assertEqual(code, 1, stderr)
                    self.assertEqual(json.loads(stderr)['status'], 'uncertain')
                    self.assertEqual(len(calls), position, 'uncertainty must never retry')
                    record, = command_records(stdout)
                    self.assertEqual(record['argv'], calls[-1])
                    self.assertEqual(record['returncode'], expected_code)
                    self.assertIn(reason, record['error'])
                    self.assertLessEqual(len(record['stdout'].encode()) + len(record['stderr'].encode()), 16 << 10)
                    self.assertEqual(record['output_truncated'], name == 'overflow')
                    if name == 'overflow':
                        self.assertEqual(len(record['stdout']) + len(record['stderr']), 16 << 10)
                        self.assertEqual(set(record['stdout']), {'O'})
                        self.assertEqual(set(record['stderr']), {'E'})
                    else:
                        self.assertEqual(record['stdout'], 'partial stdout\n')
                        self.assertEqual(record['stderr'], 'transport diagnostic\n')

    def test_exact_combined_output_limit_accepts_and_preserves_both_streams(self):
        expected_stdout = inventory('rocky-restore')
        expected_stderr = 'W' * ((16 << 10) - len(expected_stdout.encode()))
        def behavior(argv, count, success):
            extra = ('; import sys; sys.stderr.write(' + repr(expected_stderr) + ')') if count == 1 else ''
            return success(argv, count) + extra
        code, stdout, stderr, calls = self.run_cli('rocky-restore', behavior)
        self.assertEqual(code, 0, stderr)
        self.assertEqual(len(calls), 4)
        record, = command_records(stdout)
        self.assertEqual(record['stdout'], expected_stdout)
        self.assertEqual(record['stderr'], expected_stderr)
        self.assertEqual(record['returncode'], 0)
        self.assertFalse(record['output_truncated'])

    def test_completed_nonzero_records_context_without_changing_exit_policy(self):
        for position, result, expected_cli, expected_calls in ((1, 2, 20, 1), (2, 1, 0, 5), (3, 2, 20, 3)):
            with self.subTest(position=position, result=result):
                def behavior(argv, count, success):
                    if count == position:
                        return ('import sys; sys.stderr.write("completed diagnostic\\n"); '
                                'sys.exit(' + str(result) + ')')
                    return success(argv, count)
                code, stdout, stderr, calls = self.run_cli('rocky-restore', behavior)
                self.assertEqual(code, expected_cli, stderr)
                self.assertEqual(len(calls), expected_calls)
                record, = command_records(stdout)
                self.assertEqual(record['argv'], calls[position - 1])
                self.assertEqual(record['returncode'], result)
                self.assertEqual(record['stdout'], '')
                self.assertEqual(record['stderr'], 'completed diagnostic\n')
                self.assertFalse(record['output_truncated'])

    def test_diagnostic_write_failure_preserves_original_uncertainty(self):
        class FailedLog(io.StringIO):
            def write(self, _text):
                raise BrokenPipeError('fixture diagnostic sink closed')
        for failure in ('import sys; sys.exit(255)',
                        'import os, signal; os.kill(os.getpid(), signal.SIGTERM)'):
            with self.subTest(failure=failure):
                code, _, stderr, calls = self.run_cli(
                    behavior=lambda *_: failure, stdout_sink=FailedLog())
                self.assertEqual(code, 1, stderr)
                result = json.loads(stderr)
                self.assertEqual(result['status'], 'uncertain')
                self.assertIn('SSH transport lost', result['error'])
                self.assertEqual(len(calls), 1)

    def test_expected_stopped_and_bootloader_inventories_wait_before_guest_probes(self):
        for mode, names in (('native-boot', ('hfs-test0', 'hfs-test1', 'hfs-test2')),
                            ('rocky-restore', ('rocky',))):
            with self.subTest(mode=mode):
                outputs = [inventory(mode, {name: 'Stopped' for name in names}),
                           inventory(mode, {name: 'Bootloader (14489)' for name in names}),
                           inventory(mode, {names[-1]: 'Bootloader (14490)'})]
                if mode == 'native-boot':
                    outputs.insert(1, inventory(mode, {'hfs-test0': 'Bootloader (14489)',
                                                      'hfs-test1': 'Bootloader (14490)',
                                                      'hfs-test2': 'Stopped'}))
                boot_polls = len(outputs)
                def behavior(argv, count, success):
                    return ('print(' + repr(outputs[count - 1]) + ')'
                            if count <= boot_polls else success(argv, count))
                code, stdout, stderr, calls = self.run_cli(mode, behavior)
                self.assertEqual(code, 0, stderr)
                self.assertTrue(all(call[-1] == 'doas -n vm list' for call in calls[:boot_polls + 1]))
                self.assertEqual(len(calls), boot_polls + 2 + len(names) * 2)
                self.assertEqual(stdout.count('completed boot inventory not ready'), boot_polls)
                self.assertEqual(stdout.count('exact completed VM inventory verified'), 2)
                self.assertEqual(stdout.count('pinned root SSH ready'), len(names))

    def test_native_local_locked_waits_for_all_running_before_any_guest_probe(self):
        for name in ('hfs-test0', 'hfs-test1', 'hfs-test2'):
            with self.subTest(name=name):
                locked = inventory('native-boot', {name: 'Locked (f3.lan.buetow.org)'})
                # Preserve the actual N8 rejected row, including its No autostart.
                if name == 'hfs-test0':
                    locked = locked.replace(
                        'hfs-test0 lab uefi 2 2G - Yes [1] Locked (f3.lan.buetow.org)',
                        'hfs-test0  hfslab     bhyveload  2    2G      -    No       Locked (f3.lan.buetow.org)')
                outputs = [locked]
                if name == 'hfs-test0':
                    outputs += [inventory('native-boot', {'hfs-test0': 'Bootloader (14489)',
                                                         'hfs-test1': 'Locked (f3.lan.buetow.org)',
                                                         'hfs-test2': 'Stopped'}),
                                inventory('native-boot', {'hfs-test2': 'Bootloader (14490)'})]
                def behavior(argv, count, success):
                    return ('print(' + repr(outputs[count - 1]) + ')'
                            if count <= len(outputs) else success(argv, count))
                code, stdout, stderr, calls = self.run_cli(behavior=behavior)
                self.assertEqual(code, 0, stderr)
                self.assertTrue(all(call[-1] == 'doas -n vm list' for call in calls[:len(outputs) + 1]))
                self.assertEqual(len(calls), len(outputs) + 8)
                self.assertEqual(stdout.count('completed boot inventory not ready'), len(outputs))
                self.assertEqual(stdout.count('exact completed VM inventory verified'), 2)
                self.assertEqual(stdout.count('pinned root SSH ready'), 3)

    def test_native_local_locked_deadline_is_terminal_without_guest_probes(self):
        output = inventory('native-boot', {f'hfs-test{i}': 'Locked (f3.lan.buetow.org)' for i in range(3)})
        code, stdout, stderr, calls = self.run_cli(
            behavior=lambda *_: 'print(' + repr(output) + ')', expire_after_round=True)
        self.assertEqual(code, 20, stderr)
        self.assertIn('completed boot inventories exhausted deadline', json.loads(stderr)['error'])
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][-1], 'doas -n vm list')
        self.assertNotIn('exact completed VM inventory verified', stdout)
        self.assertNotIn('pinned root SSH ready', stdout)

    def test_native_locked_inventory_failure_never_retries_into_running(self):
        waiting = inventory('native-boot', {'hfs-test0': 'Locked (f3.lan.buetow.org)'})
        failures = [(1, 'import sys; sys.exit(255)'), (1, HANG),
                    (1, "print('X'*17000)"),
                    (1, 'import os, signal, time; os.kill(os.getppid(), signal.SIGTERM); time.sleep(10)'),
                    (20, 'import sys; sys.exit(1)')]
        for expected_code, failure in failures:
            with self.subTest(failure=failure):
                def behavior(argv, count, success):
                    if count == 1:
                        return 'print(' + repr(waiting) + ')'
                    return failure if count == 2 else success(argv, count)
                code, stdout, stderr, calls = self.run_cli(behavior=behavior)
                self.assertEqual(code, expected_code, stderr)
                self.assertEqual(json.loads(stderr)['status'], 'uncertain' if expected_code == 1 else 'blocked')
                self.assertEqual(len(calls), 2)
                self.assertTrue(all(call[-1] == 'doas -n vm list' for call in calls))
                self.assertNotIn('exact completed VM inventory verified', stdout)
                self.assertNotIn('pinned root SSH ready', stdout)

    def test_locked_unexpected_guest_host_or_malformed_inventory_fails_before_guest_probes(self):
        for mode in ('native-boot', 'rocky-restore'):
            expected = 'hfs-test0' if mode == 'native-boot' else 'rocky'
            forbidden = ('rocky', 'freebsd') if mode == 'native-boot' else (
                'hfs-test0', 'hfs-test1', 'hfs-test2', 'rocky', 'freebsd')
            bad_outputs = [inventory(mode, {name: 'Locked (f3.lan.buetow.org)'}) for name in forbidden]
            bad_outputs += [inventory(mode, {expected: state}) for state in (
                'Locked', 'Locked ()', 'Locked (1234)', 'Locked (f2.lan.buetow.org)',
                'Locked (f3)', 'Locked (F3.lan.buetow.org)', 'Locked (f3.lan.buetow.org.)',
                'Locked (f3.lan.buetow.org) trailing', 'Locked ((f3.lan.buetow.org))',
                'Locked (f3.lan.buetow.org extra)',
                'Running (f3.lan.buetow.org)', 'Bootloader (f3.lan.buetow.org)',
                'Stopped (f3.lan.buetow.org)')]
            locked = inventory(mode, {expected: 'Locked (f3.lan.buetow.org)'})
            bad_outputs += [locked + locked.splitlines()[1] + '\n',
                            '\n'.join(locked.splitlines()[:-1]),
                            locked + 'other lab uefi 2 2G - No Locked (f3.lan.buetow.org)\n']
            waiting = inventory(mode, {expected: 'Bootloader (14489)'})
            for output in bad_outputs:
                for position in (1, 2):
                    with self.subTest(mode=mode, output=output, position=position):
                        def behavior(argv, count, success):
                            return 'print(' + repr(output if count == position else waiting) + ')'
                        code, stdout, stderr, calls = self.run_cli(mode, behavior)
                        self.assertEqual(code, 20, stderr)
                        self.assertEqual(len(calls), position)
                        self.assertTrue(all(call[-1] == 'doas -n vm list' for call in calls))
                        self.assertNotIn('exact completed VM inventory verified', stdout)
                        self.assertNotIn('pinned root SSH ready', stdout)

    def test_forbidden_running_and_bootloader_vms_fail_each_boot_inventory(self):
        for mode, expected, forbidden in (
                ('native-boot', 'hfs-test0', ('rocky', 'freebsd')),
                ('rocky-restore', 'rocky', ('hfs-test0', 'hfs-test1', 'hfs-test2', 'freebsd'))):
            for name in forbidden:
                for state in ('Running (4567)', 'Bootloader (4567)'):
                    for position in (1, 2):
                        with self.subTest(mode=mode, name=name, state=state, position=position):
                            waiting = inventory(mode, {expected: 'Bootloader (14489)'})
                            bad = inventory(mode, {expected: 'Bootloader (14489)', name: state})
                            def behavior(argv, count, success):
                                output = bad if count == position else waiting
                                return 'print(' + repr(output) + ')'
                            code, _, stderr, calls = self.run_cli(mode, behavior)
                            self.assertEqual(code, 20, stderr)
                            self.assertIn('forbidden active VM', json.loads(stderr)['error'])
                            self.assertEqual(len(calls), position)

    def test_inventory_mismatch_duplicate_missing_extra_malformed_fail_closed(self):
        for mode in ('native-boot', 'rocky-restore'):
            good = inventory(mode)
            bad_outputs = [inventory('rocky-restore' if mode == 'native-boot' else 'native-boot'),
                           good + good.splitlines()[1] + '\n', '\n'.join(good.splitlines()[:-1]),
                           good + 'other lab uefi 2 2G - No Stopped\n',
                           '', good.replace('NAME DATASTORE', 'NAME OTHER')]
            bad_outputs += [good.replace('Running (1234)', state) for state in (
                'Booting', 'Locked', 'Stopping (1234)', 'Running', 'Running (0)',
                'Bootloader', 'Bootloader (-1)', 'Bootloader (0)', 'Bootloader (bad)',
                'Stopped (1234)', 'Bootloader (1234) trailing')]
            expected = 'hfs-test0' if mode == 'native-boot' else 'rocky'
            waiting = inventory(mode, {expected: 'Bootloader (14489)'})
            bad_outputs.append(waiting + waiting.splitlines()[1] + '\n')
            for output in bad_outputs:
                for position in (1, 2):
                    with self.subTest(mode=mode, output=output, position=position):
                        def behavior(argv, count, success):
                            return 'print(' + repr(output if count == position else waiting) + ')'
                        code, _, stderr, calls = self.run_cli(mode, behavior)
                        self.assertEqual(code, 20, stderr)
                        self.assertEqual(len(calls), position)

    def test_final_inventory_must_still_match(self):
        for mode, expected, final_call in (('native-boot', 'hfs-test0', 9), ('rocky-restore', 'rocky', 5)):
            waiting = inventory(mode, {expected: 'Bootloader (14489)'})
            bad_outputs = ['unavailable', waiting, inventory(mode, {expected: 'Stopped'}),
                           inventory(mode, {expected: 'Locked (f3.lan.buetow.org)'}),
                           inventory(mode, {'freebsd': 'Bootloader (4567)'})]
            for output in bad_outputs:
                with self.subTest(mode=mode, output=output):
                    def behavior(argv, count, success):
                        if count == 1 or count == final_call:
                            return 'print(' + repr(waiting if count == 1 else output) + ')'
                        return success(argv, count)
                    code, _, stderr, calls = self.run_cli(mode, behavior)
                    self.assertEqual(code, 20, stderr)
                    self.assertEqual(len(calls), final_call)

    def test_plan_context_contract_targets_and_key_negatives_before_ssh(self):
        changes = [lambda p, r: p.update(stage='stage2'),
                   lambda p, r: p['steps'][1].update(max_attempts=2),
                   lambda p, r: p['steps'][1].update(timeout_seconds=179),
                   lambda p, r: p['steps'][1].update(effects='run-owned'),
                   lambda p, r: p['steps'][1].update(args=['wrong']),
                   lambda p, r: p['targets'].pop(),
                   lambda p, r: p['targets'].append(p['targets'][0]),
                   lambda p, r: p['targets'][0].update(address='172.31.253.99'),
                   lambda p, r: p['targets'][0].update(host='other'),
                   lambda p, r: p['targets'][0].update(kernel=''),
                   lambda p, r: (r / 'reviewed-guest-keys').write_text('changed'),
                   lambda p, r: (r / 'reviewed-host-keys').write_text('changed'),
                   lambda p, r: p['artifacts'][0].update(path=p['artifacts'][1]['path'])]
        for mutate in changes:
            with self.subTest(mutate=mutate):
                code, _, stderr, calls = self.run_cli(mutate=mutate)
                self.assertEqual(code, 20, stderr)
                self.assertEqual(calls, [])
        for key, value in (('HFS_LAB_PLAN_HASH', '1' * 64), ('HFS_LAB_RUN_ID', 'other')):
            code, _, stderr, calls = self.run_cli(env_mutate=lambda env: env.update({key: value}))
            self.assertEqual(code, 20, stderr)
            self.assertEqual(calls, [])

    def test_repinning_wrong_native_key_or_missing_rocky_key_still_fails(self):
        for mode in ('native-boot', 'rocky-restore'):
            def mutate(plan, root):
                path = root / 'reviewed-guest-keys'
                text = path.read_text()
                if mode == 'native-boot':
                    text = text.replace(text.splitlines()[0].split()[2], text.splitlines()[1].split()[2])
                else:
                    text = '\n'.join(text.splitlines()[:-1]) + '\n'
                path.write_text(text)
                plan['artifacts'][3]['sha256'] = digest(path)
            code, _, stderr, calls = self.run_cli(mode, mutate=mutate)
            self.assertEqual(code, 20, stderr)
            self.assertEqual(calls, [])

    def test_completed_tcp_not_ready_can_retry_then_succeed(self):
        for mode in ('native-boot', 'rocky-restore'):
            def behavior(argv, count, success):
                return 'import sys; sys.exit(1)' if count == 2 else success(argv, count)
            code, _, stderr, calls = self.run_cli(mode, behavior)
            self.assertEqual(code, 0, stderr)
            self.assertEqual(len(calls), 9 if mode == 'native-boot' else 5)

    def test_completed_not_ready_exhaustion_is_terminal(self):
        def behavior(argv, count, success):
            return success(argv, count) if count == 1 else 'import sys; sys.exit(1)'
        code, _, stderr, calls = self.run_cli(behavior=behavior, expire_after_round=True)
        self.assertEqual(code, 20, stderr)
        self.assertEqual(len(calls), 4)

    def test_completed_boot_inventory_exhaustion_is_terminal_without_guest_probes(self):
        for mode, expected in (('native-boot', 'hfs-test0'), ('rocky-restore', 'rocky')):
            for state in ('Stopped', 'Bootloader (14489)'):
                with self.subTest(mode=mode, state=state):
                    output = inventory(mode, {expected: state})
                    code, _, stderr, calls = self.run_cli(
                        mode, lambda *_: 'print(' + repr(output) + ')', expire_after_round=True)
                    self.assertEqual(code, 20, stderr)
                    self.assertIn('completed boot inventories exhausted deadline', json.loads(stderr)['error'])
                    self.assertEqual(len(calls), 1)

    def test_inventory_and_tcp_wait_share_the_original_total_deadline(self):
        for mode, expected, probes in (('native-boot', 'hfs-test0', 3), ('rocky-restore', 'rocky', 1)):
            with self.subTest(mode=mode):
                waiting = inventory(mode, {expected: 'Bootloader (14489)'})
                def behavior(argv, count, success):
                    if count == 1:
                        return 'print(' + repr(waiting) + ')'
                    if argv[-1].startswith('exec /usr/bin/nc '):
                        return 'import sys; sys.exit(1)'
                    return success(argv, count)
                code, _, stderr, calls = self.run_cli(mode, behavior, sleep_advance=95)
                self.assertEqual(code, 20, stderr)
                self.assertIn('completed not-ready probes exhausted deadline', json.loads(stderr)['error'])
                self.assertEqual(len(calls), 2 + probes)

    def test_uncertain_boot_inventory_never_retries_into_later_running_state(self):
        failures = ['import sys; sys.exit(255)', HANG,
                    "print('X'*17000)",
                    'import os, signal, time; os.kill(os.getppid(), signal.SIGTERM); time.sleep(10)']
        for mode, expected in (('native-boot', 'hfs-test0'), ('rocky-restore', 'rocky')):
            for failure in failures:
                with self.subTest(mode=mode, failure=failure):
                    waiting = inventory(mode, {expected: 'Bootloader (14489)'})
                    def behavior(argv, count, success):
                        if count == 1:
                            return 'print(' + repr(waiting) + ')'
                        return failure if count == 2 else success(argv, count)
                    code, _, stderr, calls = self.run_cli(mode, behavior)
                    self.assertEqual(code, 1, stderr)
                    self.assertEqual(json.loads(stderr)['status'], 'uncertain')
                    self.assertEqual(len(calls), 2)

    def test_completed_boot_inventory_command_failure_is_terminal(self):
        for mode, expected in (('native-boot', 'hfs-test0'), ('rocky-restore', 'rocky')):
            waiting = inventory(mode, {expected: 'Stopped'})
            def behavior(argv, count, success):
                if count == 1:
                    return 'print(' + repr(waiting) + ')'
                return 'import sys; sys.exit(1)' if count == 2 else success(argv, count)
            code, _, stderr, calls = self.run_cli(mode, behavior)
            self.assertEqual(code, 20, stderr)
            self.assertEqual(len(calls), 2)

    def test_transport_timeout_overflow_signal_never_retry_into_success(self):
        failures = ['import sys; sys.exit(255)', HANG,
                    "print('X'*17000)",
                    'import os, signal, time; os.kill(os.getppid(), signal.SIGTERM); time.sleep(10)']
        for mode in ('native-boot', 'rocky-restore'):
            for position in (1, 2, 3):
                for failure in failures:
                    with self.subTest(mode=mode, position=position, failure=failure):
                        def behavior(argv, count, success):
                            return failure if count == position else success(argv, count)
                        code, _, stderr, calls = self.run_cli(mode, behavior)
                        self.assertEqual(code, 1, stderr)
                        self.assertEqual(json.loads(stderr)['status'], 'uncertain')
                        self.assertEqual(len(calls), position)
                        self.assertEqual(len(self.tcp_calls), 1, 'SSH uncertainty must not reopen the host gate')

    def test_spawn_boundary_interruption_owns_and_reaps_child_without_retry(self):
        for sig in (signal.SIGINT, signal.SIGTERM):
            with self.subTest(signal=sig):
                code, _, stderr, calls = self.run_cli(spawn_signal=sig)
                self.assertEqual(code, 1, stderr)
                self.assertEqual(json.loads(stderr)['status'], 'uncertain')
                self.assertIn('interrupted', json.loads(stderr)['error'])
                self.assertEqual(len(calls), 1)

    def test_spawn_failure_restores_mask_even_with_pending_interruption(self):
        for error in (OSError('fixture dispatch failed'), subprocess.SubprocessError('fixture child setup failed')):
            for sig in (None, signal.SIGINT, signal.SIGTERM):
                with self.subTest(error=error, signal=sig):
                    code, _, stderr, calls = self.run_cli(spawn_signal=sig, spawn_error=error)
                    self.assertEqual(code, 1, stderr)
                    self.assertEqual(json.loads(stderr)['status'], 'uncertain')
                    self.assertEqual(len(calls), 1)

    def test_unexpected_completed_inventory_or_tcp_result_is_terminal(self):
        for position, failure in ((1, 'import sys; sys.exit(1)'),
                                  (2, 'import sys; sys.exit(2)'), (2, "print('unexpected')")):
            def behavior(argv, count, success):
                return failure if count == position else success(argv, count)
            code, _, stderr, calls = self.run_cli(behavior=behavior)
            self.assertEqual(code, 20, stderr)
            self.assertEqual(len(calls), position)

    def test_completed_kernel_uid_or_command_failure_is_terminal(self):
        for mode in ('native-boot', 'rocky-restore'):
            for failure in ("print('wrong-kernel'); print('0')", "print('15.1-RELEASE'); print('1000')",
                            'import sys; sys.exit(2)'):
                def behavior(argv, count, success):
                    return failure if count == 3 else success(argv, count)
                code, _, stderr, calls = self.run_cli(mode, behavior)
                self.assertEqual(code, 20, stderr)
                self.assertEqual(len(calls), 3)

    def test_identity_mismatch_after_boot_transition_is_still_terminal(self):
        for mode, expected in (('native-boot', 'hfs-test0'), ('rocky-restore', 'rocky')):
            for failure in ("print('wrong-kernel'); print('0')", "print('15.1-RELEASE'); print('1000')"):
                with self.subTest(mode=mode, failure=failure):
                    waiting = inventory(mode, {expected: 'Bootloader (14489)'})
                    def behavior(argv, count, success):
                        if count == 1:
                            return 'print(' + repr(waiting) + ')'
                        return failure if count == 4 else success(argv, count)
                    code, _, stderr, calls = self.run_cli(mode, behavior)
                    self.assertEqual(code, 20, stderr)
                    self.assertEqual(len(calls), 4)


if __name__ == '__main__':
    unittest.main()
