"""Checks of tools/lab/nfs-guard.sh (task 665): private mount namespace,
run directories under /var/tmp or /run, and the no-progress watchdog.

This container has no NFS client; a server "that stops answering" is a
process stopped with SIGSTOP, or a stub that ignores SIGTERM. The real
hfs-nfs1-dev is used where go is available.

    python3 -B -m unittest discover -s tools/lab -p test_nfs_guard.py -v
"""
from pathlib import Path
import os
import re
import shutil
import socket
import subprocess
import tempfile
import time
import unittest

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
GUARD = HERE / 'nfs-guard.sh'


def bash(script, env=None, timeout=120):
    full = f'set -u\nsource "{GUARD}"\n' + script
    return subprocess.run(['bash', '-c', full], capture_output=True, text=True, timeout=timeout,
                          env=env if env is not None else dict(os.environ))


class RunBase(unittest.TestCase):
    def setUp(self):
        self.var = tempfile.mkdtemp(prefix='hfs-guard-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, self.var, True)

    def base(self, value, **extra):
        env = dict(os.environ, **extra)
        if value is None:
            env.pop('HFS_NFS_RUN_BASE', None)
        else:
            env['HFS_NFS_RUN_BASE'] = value
        return bash('nfs_guard_run_base', env=env)

    def test_default_is_var_tmp_and_tmpdir_is_ignored(self):
        p = self.base(None, TMPDIR='/home')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(p.stdout.strip(), os.path.realpath('/var/tmp'))

    def test_under_var_tmp_is_accepted(self):
        p = self.base(self.var)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(p.stdout.strip(), self.var)

    def test_home_is_refused(self):
        home = tempfile.mkdtemp(prefix='hfs-guard-home-', dir=os.path.expanduser('~'))
        self.addCleanup(shutil.rmtree, home, True)
        for value in (home, '/tmp', '/var', '/var/tmpx'):
            p = self.base(value)
            self.assertNotEqual(p.returncode, 0, value)
            self.assertEqual(p.stdout, '', value)

    def test_symlink_out_of_var_tmp_is_refused(self):
        outside = tempfile.mkdtemp(prefix='hfs-guard-out-')
        self.addCleanup(shutil.rmtree, outside, True)
        link = os.path.join(self.var, 'link')
        os.symlink(outside, link)
        p = self.base(link)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('not under /var/tmp or /run', p.stderr)

    def test_mktemp_refuses_outside_the_private_namespace(self):
        p = bash('nfs_guard_mktemp hfs-x', env=dict(os.environ, HFS_NFS_RUN_BASE=self.var))
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('not in the private mount namespace', p.stderr)
        self.assertEqual(os.listdir(self.var), [])


@unittest.skipUnless(os.geteuid() == 0 and shutil.which('unshare'), 'needs root and unshare')
class PrivateNamespace(unittest.TestCase):
    def test_enter_runs_the_script_in_a_new_mount_namespace(self):
        var = tempfile.mkdtemp(prefix='hfs-guard-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, var, True)
        script = Path(var) / 'probe.sh'
        script.write_text(f'source "{GUARD}"\nnfs_guard_enter "$0" "$@"\n'
                          'echo "ns=$(readlink /proc/self/ns/mnt) args=$*"\n'
                          'nfs_guard_in_private_ns && echo PRIVATE\n'
                          'd=$(nfs_guard_mktemp probe) && echo "run=$d"\n'
                          'mount -t tmpfs probe "$d" && findmnt -n -M "$d" >/dev/null && echo MOUNTED\n'
                          'cat /proc/self/mountinfo >"$d.mi"\n')
        host = os.readlink('/proc/self/ns/mnt')
        # A stale HFS_NFS_GUARD_HOST_NS naming this namespace must not count.
        env = dict(os.environ, HFS_NFS_RUN_BASE=var, HFS_NFS_GUARD_HOST_NS=host)
        p = subprocess.run(['bash', str(script), 'a b', 'c'], capture_output=True, text=True, env=env, timeout=60)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('PRIVATE', p.stdout)
        self.assertIn('MOUNTED', p.stdout)
        self.assertIn('args=a b c', p.stdout)
        ns = [l for l in p.stdout.splitlines() if l.startswith('ns=')][0].split()[0][3:]
        self.assertNotEqual(ns, host)
        run = [l for l in p.stdout.splitlines() if l.startswith('run=')][0][4:]
        self.assertTrue(run.startswith(var + '/probe.'), run)
        # The mount never existed in the host namespace and is gone now.
        host_mounts = Path('/proc/self/mountinfo').read_text()
        self.assertNotIn(run, host_mounts)
        # Inside, mounts were private (no shared: propagation tag).
        inner = Path(run + '.mi').read_text()
        self.assertIn(run, inner)
        self.assertNotIn('shared:', inner)


class Watchdog(unittest.TestCase):
    """The run makes no progress; the watchdog must stop only its own
    server: SIGTERM (with SIGCONT), then SIGQUIT, then SIGKILL."""

    # A server that stops answering: it ignores SIGTERM and exits with a
    # dump on SIGQUIT. Python, not bash: a background bash cannot trap
    # SIGQUIT (ignored on entry); Go installs its SIGQUIT handler anyway.
    STUB = '''#!/usr/bin/env python3
import signal, sys, time
def dump(*_):
    sys.stderr.write('goroutine 1 [stub dump]\\n'); sys.stderr.flush(); sys.exit(2)
signal.signal(signal.SIGTERM, signal.SIG_IGN)
signal.signal(signal.SIGQUIT, dump)
print('{"listen":"stub"}', flush=True)
while True:
    time.sleep(0.1)
'''

    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix='hfs-guard-wd-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, self.dir, True)
        self.stub = os.path.join(self.dir, 'stub-server')
        Path(self.stub).write_text(self.STUB)
        os.chmod(self.stub, 0o755)

    def drive(self, body, **env):
        e = dict(os.environ)
        e.update({'HFS_NFS_WATCHDOG': '2', 'HFS_NFS_WATCHDOG_GRACE': '1'}, **env)
        e.pop('HFS_NFS_RUN_BASE', None)
        return bash(f'D={self.dir}\n' + body, env=e)

    def test_term_ignored_then_quit_dumps(self):
        p = self.drive(f'''
"{self.stub}" serve --dir "$D/volume" 2>"$D/server.err" & pid=$!
nfs_guard_watchdog_start "$D" "--dir $D/" 120
nfs_guard_server $pid
wait $pid; echo "server-status=$?"
nfs_guard_watchdog_stop
''')
        self.assertIn('server-status=2', p.stdout, p.stdout + p.stderr)
        out = p.stdout
        self.assertLess(out.index('SIGTERM to server PID'), out.index('SIGQUIT'))
        self.assertNotIn('SIGKILL', out)
        self.assertIn('stub dump', Path(self.dir, 'server.err').read_text())
        self.assertIn('SIGQUIT', Path(self.dir, 'watchdog.log').read_text())

    def test_stopped_server_gets_term(self):
        # SIGSTOP: the server stops answering; SIGTERM alone would stay pending.
        p = self.drive('''
python3 -c 'import time; time.sleep(600)' --dir "$D/volume" & pid=$!
# Stop it only after its exec (before it, cmdline is still this shell's).
for _ in $(seq 1 100); do tr '\\0' ' ' </proc/$pid/cmdline | grep -q -- --dir && break; sleep 0.05; done
kill -STOP $pid
nfs_guard_watchdog_start "$D" "--dir $D/" 120
nfs_guard_server $pid
# wait returns for a stopped child too; poll until it is gone.
for _ in $(seq 1 200); do [ "$(ps -o stat= -p $pid)" = T ] || break; sleep 0.1; done
wait $pid; echo "server-status=$?"
nfs_guard_watchdog_stop
''')
        self.assertIn('server-status=143', p.stdout, p.stdout + p.stderr)
        self.assertNotIn('not signalled', p.stdout)
        self.assertIn('SIGTERM to server PID', p.stdout)
        self.assertNotIn('SIGQUIT', p.stdout)

    def test_sigkill_is_the_last_resort(self):
        p = self.drive('''
bash -c 'trap "" TERM QUIT; while :; do sleep 0.1; done' x --dir "$D/volume" & pid=$!
nfs_guard_watchdog_start "$D" "--dir $D/" 120
nfs_guard_server $pid
wait $pid; echo "server-status=$?"
nfs_guard_watchdog_stop
''')
        self.assertIn('server-status=137', p.stdout, p.stdout + p.stderr)
        self.assertIn('still running after SIGQUIT; SIGKILL', p.stdout)

    def test_never_signals_a_foreign_process(self):
        p = self.drive('''
sleep 30 & other=$!
nfs_guard_watchdog_start "$D" "--dir $D/" 120
nfs_guard_server $other
sleep 4
kill -0 $other && echo OTHER-ALIVE
kill $other
nfs_guard_watchdog_stop
''')
        self.assertIn('OTHER-ALIVE', p.stdout, p.stdout + p.stderr)
        self.assertIn("is not this run's live server; not signalled", p.stdout)
        self.assertNotIn('SIGTERM', p.stdout)

    def test_progress_keeps_the_server(self):
        p = self.drive('''
python3 -c 'import time; time.sleep(30)' --dir "$D/volume" & pid=$!
nfs_guard_watchdog_start "$D" "--dir $D/" 120
nfs_guard_server $pid
for i in 1 2 3 4 5 6 7 8; do nfs_guard_progress; sleep 0.5; done
kill -0 $pid && echo SERVER-ALIVE
kill $pid
nfs_guard_watchdog_stop
''')
        self.assertIn('SERVER-ALIVE', p.stdout, p.stdout + p.stderr)
        self.assertNotIn('WATCHDOG', p.stdout)

    def test_no_server_only_reports(self):
        p = self.drive('''
nfs_guard_watchdog_start "$D" "--dir $D/" 120
sleep 3.5
nfs_guard_watchdog_stop
''')
        self.assertIn('no hfs server of this run to stop', p.stdout, p.stdout + p.stderr)

    def test_bad_settings_are_refused(self):
        for k, v in (('HFS_NFS_WATCHDOG', '0'), ('HFS_NFS_WATCHDOG', 'x'), ('HFS_NFS_WATCHDOG_GRACE', '1x')):
            p = self.drive('nfs_guard_watchdog_start "$D" x 120 || echo REFUSED', **{k: v})
            self.assertIn('REFUSED', p.stdout, (k, v))

    def test_watchdog_ends_with_its_script(self):
        p = self.drive('''
bash -c 'source "$GUARD"; nfs_guard_watchdog_start "$D" x 120; echo "$NFS_GUARD_WD_PID" >"$D/wd"' >/dev/null &
wait $!
sleep 2.5
kill -0 "$(cat "$D/wd")" 2>/dev/null && echo WD-ALIVE || echo WD-GONE
''', GUARD=str(GUARD))
        self.assertIn('WD-GONE', p.stdout, p.stdout + p.stderr)

    def test_unreaped_server_counts_as_gone(self):
        # Review 665 note: an exited server whose parent cannot reap it
        # (a zombie) must not get SIGQUIT and SIGKILL after SIGTERM ended it.
        py = ('import subprocess, sys, time\n'
              f'p = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)", "--dir", "{self.dir}/volume"])\n'
              f'open("{self.dir}/server.pid", "w").write(str(p.pid))\n'
              'time.sleep(6)\n'
              'p.kill(); p.wait()\n')
        Path(self.dir, 'parent.py').write_text(py)
        p = self.drive('''
nfs_guard_watchdog_start "$D" "--dir $D/" 120
python3 "$D/parent.py"
nfs_guard_watchdog_stop
''')
        self.assertIn('SIGTERM to server PID', p.stdout, p.stdout + p.stderr)
        self.assertNotIn('SIGQUIT', p.stdout)
        self.assertNotIn('SIGKILL', p.stdout)

    @unittest.skipUnless(shutil.which('go'), 'needs go')
    def test_real_server_that_stops_answering(self):
        """hfs-nfs1-dev is stopped (SIGSTOP) while a client waits on its
        socket; the watchdog stops it and the client gets an error instead
        of waiting forever."""
        binp = os.path.join(self.dir, 'hfs-nfs1-dev')
        subprocess.run(['go', 'build', '-o', binp, './cmd/hfs-nfs1-dev'], cwd=REPO, check=True)
        subprocess.run([binp, 'init', '--dir', self.dir + '/volume', '--root-mode', '0755'], check=True, capture_output=True)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        p = self.drive(f'''
"{binp}" serve --dir "$D/volume" --listen 127.0.0.1:{port} --disposable-validation >"$D/out" 2>"$D/err" & pid=$!
for _ in $(seq 1 100); do grep -q listen "$D/out" && break; sleep 0.1; done
exec 3<>/dev/tcp/127.0.0.1/{port}
kill -STOP $pid
nfs_guard_watchdog_start "$D" "--dir $D/volume " 120
nfs_guard_server $pid
# An RPC record marker with a garbage call; no answer while stopped.
printf '\\x80\\x00\\x00\\x04abcd' >&3
start=$SECONDS
timeout 30 cat <&3 >/dev/null; echo "client-read-status=$? after $((SECONDS - start)) s"
wait $pid; echo "server-status=$?"
nfs_guard_watchdog_stop
''')
        out = p.stdout
        self.assertIn('SIGTERM to server PID', out, out + p.stderr)
        # EOF or a reset, well before the 30 s timeout (status 124).
        m = re.search(r'client-read-status=(\d+) after (\d+) s', out)
        self.assertTrue(m, out)
        self.assertNotEqual(m.group(1), '124')
        self.assertLess(int(m.group(2)), 20)
        self.assertRegex(out, r'server-status=\d+')

    @unittest.skipUnless(shutil.which('go'), 'needs go')
    def test_real_server_dumps_on_sigquit_in_the_background(self):
        """Started with & (SIGQUIT ignored on entry), hfs-nfs1-dev still
        dumps its goroutines on SIGQUIT: the watchdog's dump step works."""
        binp = os.path.join(self.dir, 'hfs-nfs1-dev')
        subprocess.run(['go', 'build', '-o', binp, './cmd/hfs-nfs1-dev'], cwd=REPO, check=True)
        subprocess.run([binp, 'init', '--dir', self.dir + '/volume', '--root-mode', '0755'], check=True, capture_output=True)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        p = self.drive(f'''
"{binp}" serve --dir "$D/volume" --listen 127.0.0.1:{port} --disposable-validation >"$D/out" 2>"$D/err" & pid=$!
for _ in $(seq 1 100); do grep -q listen "$D/out" && break; sleep 0.1; done
kill -QUIT $pid
wait $pid; echo "server-status=$?"
''')
        self.assertIn('server-status=2', p.stdout, p.stdout + p.stderr)
        self.assertIn('goroutine', Path(self.dir, 'err').read_text())


class EnvironmentHandOver(unittest.TestCase):
    """Review 665 B1: no environment value may reach sudo's argv (ps,
    /proc/PID/cmdline, sudo's log). A fake sudo records its argv; a fake id
    makes the guard take the non-root branch for any test user."""

    SECRET = 'x-secret-value-7731'

    FAKE_SUDO = '''#!/bin/bash
[ "$*" = "-n true" ] && exit 0
printf '%s\\n' "$@" >"$HFS_TEST_DIR/argv"
tr '\\0' '\\n' </proc/$$/cmdline >"$HFS_TEST_DIR/cmdline"
for a; do
	if [ -f "$a" ] && [ "${a##*/}" = env ]; then stat -c %a "$a" >"$HFS_TEST_DIR/file-mode"; tr '\\0' '\\n' <"$a" >"$HFS_TEST_DIR/file"; fi
done
exit 0
'''

    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix='hfs-guard-env-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, self.dir, True)
        fake = os.path.join(self.dir, 'fakebin')
        os.mkdir(fake)
        Path(fake, 'id').write_text('#!/bin/sh\ncase "$1" in -u|-g) echo 4242 ;; *) exec /usr/bin/id "$@" ;; esac\n')
        Path(fake, 'sudo').write_text(self.FAKE_SUDO)
        for n in ('id', 'sudo'):
            os.chmod(os.path.join(fake, n), 0o755)
        self.probe = Path(self.dir, 'probe.sh')
        self.probe.write_text(f'source "{GUARD}"\nnfs_guard_enter "$0" "$@"\necho NOT-REACHED\n')
        # HFS_TEST_DIR is read by the fake sudo before the guard hands over.
        self.env = dict(os.environ, PATH=fake + ':' + os.environ['PATH'], SECRET=self.SECRET,
                        HFS_KEEP='keep-value-55', GOPROXY='https://user:token-99@proxy.example',
                        HFS_NFS_GUARD_PID='1', HFS_TEST_DIR=self.dir)

    def run_probe(self):
        p = subprocess.run(['bash', str(self.probe)], env=self.env, capture_output=True, text=True, timeout=60)
        self.assertNotIn('NOT-REACHED', p.stdout, p.stdout + p.stderr)
        self.assertTrue(Path(self.dir, 'argv').exists(), p.stdout + p.stderr)
        # The fake sudo never runs the loader, which would delete the file.
        for line in Path(self.dir, 'argv').read_text().splitlines():
            if line.endswith('/env') and os.path.isfile(line):
                shutil.rmtree(os.path.dirname(line))
        return p

    def test_no_environment_value_in_sudo_argv(self):
        self.run_probe()
        argv = Path(self.dir, 'argv').read_text() + Path(self.dir, 'cmdline').read_text()
        for value in (self.SECRET, 'keep-value-55', 'token-99', self.env['PATH']):
            self.assertNotIn(value, argv, f'{value!r} is on sudo argv')
        for line in argv.splitlines():
            self.assertNotRegex(line, r'^[A-Za-z_][A-Za-z0-9_]*=', f'an assignment on sudo argv: {line!r}')
        self.assertIn('--init-groups', argv)
        self.assertIn('setpriv', argv)

    def test_handover_file_is_private_and_allowlisted(self):
        self.run_probe()
        self.assertTrue(Path(self.dir, 'file').exists(), 'no hand-over file on sudo argv')
        self.assertEqual(Path(self.dir, 'file-mode').read_text().strip(), '600')
        handed = Path(self.dir, 'file').read_text()
        self.assertIn('HFS_KEEP=keep-value-55', handed)
        self.assertRegex(handed, r'(?m)^PATH=')
        self.assertNotIn(self.SECRET, handed)
        self.assertNotIn('token-99', handed)
        self.assertNotIn('HFS_NFS_GUARD_PID', handed)


@unittest.skipUnless(os.geteuid() == 0 and shutil.which('unshare'), 'needs root and unshare')
class EnvironmentInside(unittest.TestCase):
    def setUp(self):
        self.var = tempfile.mkdtemp(prefix='hfs-guard-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, self.var, True)
        self.probe = Path(self.var, 'probe.sh')
        self.probe.write_text(f'source "{GUARD}"\nnfs_guard_enter "$0" "$@"\n'
                              'echo "ns=$(readlink /proc/self/ns/mnt)"\nenv\n')

    def run_probe(self, **extra):
        env = dict(os.environ, HFS_NFS_RUN_BASE=self.var, SECRET='x-secret-value-7731', HFS_KEEP='k1', **extra)
        p = subprocess.run(['bash', str(self.probe)], capture_output=True, text=True, env=env, timeout=60)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        return p.stdout

    def test_only_allowlisted_variables_cross(self):
        out = self.run_probe()
        self.assertNotIn('x-secret-value-7731', out)
        self.assertIn('HFS_KEEP=k1\n', out)
        self.assertRegex(out, r'(?m)^PATH=')
        self.assertEqual(os.listdir(self.var), ['probe.sh'])

    def test_stale_guard_variables_do_not_skip_the_namespace(self):
        # Review 665 note: a preset HFS_NFS_GUARD_HOST_NS must fail closed.
        out = self.run_probe(HFS_NFS_GUARD_HOST_NS='bogus', HFS_NFS_GUARD_PID='1')
        ns = re.search(r'ns=(\S+)', out).group(1)
        self.assertNotEqual(ns, os.readlink('/proc/self/ns/mnt'))


@unittest.skipUnless(os.geteuid() == 0 and os.environ.get('HFS_TEST_SUDO_USER') and shutil.which('sudo'),
                     'needs root and HFS_TEST_SUDO_USER: a user with passwordless sudo')
class RealSudoPath(unittest.TestCase):
    """The non-root path for real: uid dropped back, no capabilities, new
    mount namespace, no secret inside and none in ps while it runs."""

    def test_probe_as_sudo_user(self):
        user = os.environ['HFS_TEST_SUDO_USER']
        var = tempfile.mkdtemp(prefix='hfs-guard-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, var, True)
        os.chmod(var, 0o755)
        guard = Path(var, 'nfs-guard.sh')
        shutil.copy(GUARD, guard)
        probe = Path(var, 'probe.sh')
        probe.write_text(f'source "{guard}"\nnfs_guard_enter "$0" "$@"\n'
                         'echo "uid=$(id -u) gid=$(id -g)"\ngrep -E "^Cap(Eff|Prm):" /proc/self/status\n'
                         'echo "ns=$(readlink /proc/self/ns/mnt)"\n'
                         'ps -eo args\nenv\n')
        ids = subprocess.run(['id', '-u', user], capture_output=True, text=True).stdout.strip()
        gid = subprocess.run(['id', '-g', user], capture_output=True, text=True).stdout.strip()
        # The secret comes from a file, so no command line of the test shows it.
        Path(var, 'secret').write_text('x-secret-value-7731')
        os.chmod(Path(var, 'secret'), 0o644)
        cmd = f'cd /; export SECRET=$(cat {var}/secret) HFS_KEEP=k1; bash {probe}'
        p = subprocess.run(['su', user, '-c', cmd], capture_output=True, text=True, timeout=60)
        out = p.stdout
        self.assertEqual(p.returncode, 0, out + p.stderr)
        self.assertIn(f'uid={ids} gid={gid}', out)
        self.assertIn('CapEff:\t0000000000000000', out)
        self.assertIn('CapPrm:\t0000000000000000', out)
        self.assertNotEqual(re.search(r'ns=(\S+)', out).group(1), os.readlink('/proc/self/ns/mnt'))
        self.assertNotIn('x-secret-value-7731', out)  # neither in env nor in ps
        sudo_lines = [l for l in out.splitlines() if l.startswith('sudo ')]
        self.assertTrue(sudo_lines, 'ps did not show the sudo parent')
        self.assertIn('HFS_KEEP=k1', out)


SAMPLE = """device rootfs mounted on / with fstype rootfs
device 127.0.0.1:/ mounted on {mnt} with fstype nfs statvers=1.1
\topts:\trw,vers=3
per-op statistics
\t        NULL: 0 0 0 0 0 0 0 0 0
\t       WRITE: {ops} {ops} {timeouts} {sent} {recv} 0 0 0 0
\t        READ: 2 2 0 200 {recv2} 0 0 0 0
device 127.0.0.1:/ mounted on /elsewhere/mnt with fstype nfs statvers=1.1
per-op statistics
\t       WRITE: 9 9 0 {sent} {other} 0 0 0 0
"""


class ReplyBytes(unittest.TestCase):
    """Review 665 B2: progress is bytes RECEIVED ($6 of the per-op line
    `OP: ops ntrans timeouts bytes_sent bytes_recv ...`). A soft-mount RPC
    that timed out without a reply grows bytes_sent only: no progress."""

    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix='hfs-guard-rx-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, self.dir, True)
        self.stats = os.path.join(self.dir, 'mountstats')

    def write(self, **kw):
        v = dict(mnt=self.dir + '/mnt', ops=1, timeouts=0, sent=100, recv=50, recv2=300, other=0)
        v.update(kw)
        Path(self.stats).write_text(SAMPLE.format(**v))

    def rx(self):
        p = bash(f'_nfs_guard_rx "{self.dir}" "{self.stats}"')
        self.assertEqual(p.returncode, 0, p.stderr)
        return p.stdout.strip()

    def test_counts_received_bytes_of_this_runs_mounts_only(self):
        self.write(recv=50, recv2=300, other=7777)
        self.assertEqual(self.rx(), '350')

    def test_sent_bytes_of_timed_out_rpcs_are_no_progress(self):
        self.write(ops=1, timeouts=0, sent=100)
        before = self.rx()
        self.write(ops=5, timeouts=4, sent=900000)
        self.assertEqual(self.rx(), before)

    def test_received_bytes_are_progress(self):
        self.write(recv=50)
        before = self.rx()
        self.write(recv=51)
        self.assertNotEqual(self.rx(), before)

    def watch(self, grow):
        """Run the watchdog (limit 3 s) for 5 s while GROW edits the sample."""
        e = dict(os.environ, HFS_NFS_WATCHDOG='3', HFS_NFS_WATCHDOG_GRACE='1')
        return bash(f'''
D={self.dir}
F={self.stats}
NFS_GUARD_MOUNTSTATS=$F
nfs_guard_watchdog_start "$D" "--dir $D/" 120
for i in $(seq 1 25); do
	{grow}
	sleep 0.2
done
nfs_guard_watchdog_stop
''', env=e)

    def test_watchdog_fires_while_only_bytes_sent_grow(self):
        self.write()
        p = self.watch('sed -i "s/WRITE: [0-9]* [0-9]* [0-9]* [0-9]* 50 /WRITE: $i $i $i $((100 * i)) 50 /" "$F"')
        self.assertIn('WATCHDOG no progress', p.stdout, p.stdout + p.stderr)

    def test_watchdog_quiet_while_replies_arrive(self):
        self.write()
        p = self.watch('sed -i "s/READ: 2 2 0 200 [0-9]*/READ: 2 2 0 200 $((300 + i))/" "$F"')
        self.assertNotIn('WATCHDOG', p.stdout, p.stdout + p.stderr)


class Syntax(unittest.TestCase):
    def test_bash_parses(self):
        subprocess.run(['bash', '-n', str(GUARD)], check=True)


if __name__ == '__main__':
    unittest.main()
