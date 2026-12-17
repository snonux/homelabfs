"""Offline checks of the NFS kernel-client scripts (tasks 455 and 655).

nfs1-gonogo.sh, nfs3-f1-diag.sh and nfs2-namespace.sh (task 555) mount a
real NFS export on a real machine; this container has no NFS client. These tests check what can be
checked here:

- bash parses both scripts;
- every loop variable in a function is declared local. bash locals are
  dynamically scoped: an unscoped `for f in ...` in snapshot() once
  overwrote sequence()'s file path, so the diagnostic wrote its payload to
  a relative file "volumes" instead of the NFS mount (found by the
  orchestrator on Fedora 45);
- with mount doubles (a tmpfs named 127.0.0.1:/ instead of NFS, root
  only), every script refuses to write: a file that is not on an NFS mount
  fails the run, and nothing is written to the caller's directory.

    python3 -B -m unittest discover -s tools/lab -p test_nfs_scripts.py -v
"""
from pathlib import Path
import os
import re
import shutil
import socket
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
SCRIPTS = [HERE / 'nfs1-gonogo.sh', HERE / 'nfs3-f1-diag.sh', HERE / 'nfs2-namespace.sh']
# nfs5-daemon.sh (task 855) mounts over a private veth link in a network
# namespace; it gets the static checks only.
STATIC_ONLY = [HERE / 'nfs5-daemon.sh']


def functions(text):
    """Yield (name, body lines) of every top-level `name() {` function."""
    lines = text.splitlines()
    i = 0
    while i < len(lines):
        m = re.match(r'^([A-Za-z_][A-Za-z0-9_]*)\(\) \{\s*$', lines[i])
        if not m:
            i += 1
            continue
        body = []
        i += 1
        heredoc = None
        while i < len(lines) and lines[i] != '}':
            if heredoc is not None:  # another language's text, not bash
                if lines[i].strip() == heredoc:
                    heredoc = None
            else:
                h = re.search(r"<<-?\s*'?([A-Za-z_]+)'?", lines[i])
                if h:
                    heredoc = h.group(1)
                body.append(lines[i])
            i += 1
        yield m.group(1), body


def unscoped_loop_variables(text):
    out = []
    for name, body in functions(text):
        declared = set()
        for line in body:
            m = re.match(r'^\s*local\s+(.*)$', line)
            if m:
                for word in m.group(1).split():
                    declared.add(word.split('=', 1)[0])
        for line in body:
            m = re.match(r'^\s*for\s+([A-Za-z_][A-Za-z0-9_]*)\s+in\b', line)
            if m and m.group(1) != '_' and m.group(1) not in declared:
                out.append((name, m.group(1)))
    return out


class StaticChecks(unittest.TestCase):
    def test_bash_parses(self):
        for script in SCRIPTS + STATIC_ONLY:
            subprocess.run(['bash', '-n', str(script)], check=True)

    def test_loop_variables_are_local(self):
        for script in SCRIPTS + STATIC_ONLY:
            self.assertEqual(unscoped_loop_variables(script.read_text()), [], script.name)

    def test_checker_finds_the_original_bug(self):
        bug = 'snapshot() {\n\tlocal out=x\n\tfor f in servers volumes; do :; done\n}\n'
        self.assertEqual(unscoped_loop_variables(bug), [('snapshot', 'f')])
        fixed = bug.replace('local out=x', 'local out=x f')
        self.assertEqual(unscoped_loop_variables(fixed), [])

    def test_writes_are_proven(self):
        for script in SCRIPTS:
            text = script.read_text()
            self.assertIn('stat -f -c %T', text, script.name)
            self.assertIn('findmnt -n -o TARGET -T', text, script.name)
            self.assertRegex(text, r'op_count ("\$(MNT|d)" )?WRITE', script.name)


@unittest.skipUnless(os.geteuid() == 0 and shutil.which('go') and shutil.which('findmnt'),
                     'needs root (tmpfs double), go and findmnt')
class WrongPlaceFails(unittest.TestCase):
    """A tmpfs named 127.0.0.1:/ stands in for the NFS mount: the scripts
    must refuse to write to it and leave the caller's directory alone."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.mkdtemp(prefix='hfs-nfs-scripts-')
        cls.bin = os.path.join(cls.tmp, 'hfs-nfs1-dev')
        subprocess.run(['go', 'build', '-o', cls.bin, './cmd/hfs-nfs1-dev'], cwd=REPO, check=True)
        fake = os.path.join(cls.tmp, 'fakebin')
        os.mkdir(fake)
        doubles = {
            'mount.nfs': '#!/bin/sh\nexit 0\n',
            'mount': '#!/bin/sh\nfor a; do last=$a; done\nexec /usr/bin/mount -t tmpfs 127.0.0.1:/ "$last"\n',
        }
        for name, body in doubles.items():
            path = os.path.join(fake, name)
            with open(path, 'w') as f:
                f.write(body)
            os.chmod(path, 0o755)
        cls.env = dict(os.environ, PATH=fake + ':' + os.environ['PATH'], HFS_NFS1_BIN=cls.bin, TMPDIR=cls.tmp)

    @classmethod
    def tearDownClass(cls):
        out = subprocess.run(['findmnt', '-rn', '-o', 'TARGET'], capture_output=True, text=True).stdout
        for target in out.split():
            if target.startswith(cls.tmp):
                subprocess.run(['umount', target])
        shutil.rmtree(cls.tmp)

    def run_script(self, script):
        cwd = tempfile.mkdtemp(dir=self.tmp)
        p = subprocess.run(['bash', str(script)], cwd=cwd, env=self.env, capture_output=True, text=True, timeout=300)
        self.assertEqual(os.listdir(cwd), [], 'the script wrote into the caller directory')
        mounted = subprocess.run(['findmnt', '-rn', '-o', 'TARGET'], capture_output=True, text=True).stdout
        self.assertNotIn(self.tmp, mounted, 'the script left a mount behind')
        return p

    def test_gonogo_refuses_a_non_nfs_mount(self):
        p = self.run_script(SCRIPTS[0])
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('FAIL write:', p.stdout)
        self.assertIn('is not on the NFS mount', p.stdout)
        self.assertIn('RESULT NO-GO', p.stdout)
        self.assertNotIn('PASS write', p.stdout)

    def test_diag_refuses_a_non_nfs_mount(self):
        p = self.run_script(SCRIPTS[1])
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('FAIL on-mount', p.stdout)
        self.assertIn('is not on the NFS mount', p.stdout)
        self.assertNotIn('PASS hfs write', p.stdout)

    def test_namespace_refuses_a_non_nfs_mount(self):
        p = self.run_script(SCRIPTS[2])
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('FAIL on-mount', p.stdout)
        self.assertIn('is not on the NFS mount', p.stdout)
        self.assertNotIn('PASS mkdir', p.stdout)
        self.assertNotIn('RESULT ALL STEPS PASS', p.stdout)

    def test_killed_variant_works_with_repeat(self):
        env = dict(self.env, HFS_NFS3_DIAG_REPEAT='2', HFS_NFS3_DIAG_STOP='killed')
        cwd = tempfile.mkdtemp(dir=self.tmp)
        p = subprocess.run(['bash', str(SCRIPTS[1])], cwd=cwd, env=env, capture_output=True, text=True, timeout=600)
        self.assertIn('=== run 2 of 2', p.stdout)
        self.assertIn('server stop: killed', p.stdout)
        self.assertIn('REPEAT SUMMARY: 2 runs:', p.stdout)
        self.assertEqual(os.listdir(cwd), [])

    def test_diag_repeat_counts_every_run(self):
        env = dict(self.env, HFS_NFS3_DIAG_REPEAT='2')
        cwd = tempfile.mkdtemp(dir=self.tmp)
        p = subprocess.run(['bash', str(SCRIPTS[1])], cwd=cwd, env=env, capture_output=True, text=True, timeout=600)
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('=== run 2 of 2', p.stdout)
        self.assertIn('REPEAT SUMMARY: 2 runs: F1 not reproduced 0, F1 reproduced 0, incomplete or data lost 2, cleanup failed 0', p.stdout)
        self.assertEqual(os.listdir(cwd), [])


class RepeatRefusals(unittest.TestCase):
    def test_repeat_refuses_kernel_tracing(self):
        env = dict(os.environ, HFS_NFS3_DIAG_REPEAT='3', HFS_NFS3_DIAG_KERNEL='1')
        p = subprocess.run(['bash', str(SCRIPTS[1])], env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(p.returncode, 1)
        self.assertIn('tracing hides F1', p.stdout)
        self.assertNotIn('=== run', p.stdout)

    def test_repeat_must_be_a_count(self):
        env = dict(os.environ, HFS_NFS3_DIAG_REPEAT='x')
        p = subprocess.run(['bash', str(SCRIPTS[1])], env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(p.returncode, 1)
        self.assertIn('HFS_NFS3_DIAG_REPEAT must be a positive whole number', p.stdout)


class KilledServerVariant(unittest.TestCase):
    """HFS_NFS3_DIAG_STOP=killed: the restart kills only the script's own
    server, by PID, with SIGKILL; the G8 allowance applies only there."""

    def test_stop_mode_must_be_clean_or_killed(self):
        env = dict(os.environ, HFS_NFS3_DIAG_STOP='term')
        p = subprocess.run(['bash', str(SCRIPTS[1])], env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(p.returncode, 1)
        self.assertIn('HFS_NFS3_DIAG_STOP must be clean or killed', p.stdout)

    def test_kill_is_by_own_pid_only(self):
        text = SCRIPTS[1].read_text()
        for word in ('pkill', 'killall', 'kill -9 -', 'kill -KILL -'):
            self.assertNotIn(word, text)
        kill_lines = [l.strip() for l in text.splitlines() if re.search(r'\bkill -(KILL|9)\b', l)]
        self.assertTrue(kill_lines)
        for line in kill_lines:
            self.assertIn('"$SERVER_PID"', line, line)
        self.assertIn('/proc/$SERVER_PID/cmdline', text)

    def kill_server_source(self):
        return dict(functions(SCRIPTS[1].read_text()))['kill_server']

    @unittest.skipUnless(shutil.which('go'), 'needs go')
    def test_kill_server_kills_only_its_own_server(self):
        tmp = tempfile.mkdtemp(prefix='hfs-kill-')
        self.addCleanup(shutil.rmtree, tmp)
        binp = os.path.join(tmp, 'hfs-nfs1-dev')
        subprocess.run(['go', 'build', '-o', binp, './cmd/hfs-nfs1-dev'], cwd=REPO, check=True)
        subprocess.run([binp, 'init', '--dir', tmp + '/volume', '--root-mode', '0755'], check=True, capture_output=True)
        body = '\n'.join(self.kill_server_source())
        with socket.socket() as sock:  # a free high port; the server refuses port 0
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        script = f"""
say() {{ printf '%s\\n' "$*"; }}
kill_server() {{
{body}
}}
RUN={tmp}
sleep 300 & other=$!
SERVER_PID=$other
kill_server && echo WRONG-KILLED
kill -0 $other && echo OTHER-ALIVE
kill $other
"{binp}" serve --dir "$RUN/volume" --listen 127.0.0.1:{port} --disposable-validation >"$RUN/out" 2>"$RUN/err" &
SERVER_PID=$!
for _ in $(seq 1 100); do grep -q listen "$RUN/out" && break; sleep 0.1; done
pid=$SERVER_PID
kill_server && echo KILLED
wait $pid 2>/dev/null; echo "status=$?"
[ -z "$SERVER_PID" ] && echo CLEARED
"""
        p = subprocess.run(['bash', '-c', script], capture_output=True, text=True, timeout=120)
        out = p.stdout
        self.assertIn("is not this run's server", out, out + p.stderr)
        self.assertNotIn('WRONG-KILLED', out)
        self.assertIn('OTHER-ALIVE', out)
        self.assertIn('KILLED', out)
        self.assertIn('server killed with SIGKILL', out)
        self.assertIn('CLEARED', out)
        # Killed by SIGKILL (128 + 9), not stopped cleanly.
        self.assertIn('status=137', out)

    def test_g8_rule_depends_on_stop_mode(self):
        text = SCRIPTS[1].read_text()
        self.assertIn('a clean stop must unmount at the first try', text)


if __name__ == '__main__':
    unittest.main()
