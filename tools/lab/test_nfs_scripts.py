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
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
SCRIPTS = [HERE / 'nfs1-gonogo.sh', HERE / 'nfs3-f1-diag.sh', HERE / 'nfs2-namespace.sh']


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
        for script in SCRIPTS:
            subprocess.run(['bash', '-n', str(script)], check=True)

    def test_loop_variables_are_local(self):
        for script in SCRIPTS:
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


if __name__ == '__main__':
    unittest.main()
