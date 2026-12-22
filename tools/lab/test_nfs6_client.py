"""Offline tests of nfs6-client.py and nfs6-profile.sh (task 955, NFS6).

No NFS client is needed: the workloads run against a local temporary
directory (the mount check is off and O_DIRECT reads become plain reads), or
against a view double that shows a second client old data for a set time.
Such a run proves the tool's verdicts, never a property of NFS.

    python3 -B -m unittest discover -s tools/lab -p test_nfs6_client.py -v
"""
from pathlib import Path
from unittest import mock
import importlib.util
import io
import json
import os
import re
import shutil
import subprocess
import tempfile
import time
import unittest

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / 'nfs6-profile.sh'
spec = importlib.util.spec_from_file_location('nfs6_client', HERE / 'nfs6-client.py')
client = importlib.util.module_from_spec(spec)
spec.loader.exec_module(client)
n7 = client.n7


def plain(path):
    with open(path, 'rb') as f:
        return f.read()


class Local(unittest.TestCase):
    """One local directory stands in for both mounts."""

    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix='nfs6-client-')
        self.addCleanup(shutil.rmtree, self.dir)
        for p in (mock.patch.object(n7, 'REQUIRE_MOUNT', None), mock.patch.object(n7, 'read_direct', plain)):
            p.start()
            self.addCleanup(p.stop)

    def run_w(self, *args):
        out = io.StringIO()
        rc = client.main(list(args) + ['--source', '192.168.251.1', '--dir', self.dir, '--other', self.dir], out)
        lines = [l for l in out.getvalue().splitlines() if l.startswith('RESULT ')]
        return rc, json.loads(lines[-1][7:])

    def test_views_all_kinds_measured(self):
        rc, r = self.run_w('views', '--count', '2', '--warm', '0', '--bound', '0')
        self.assertEqual(rc, 0, r)
        self.assertEqual(set(r['delay_s']), {'reopen', 'stat', 'held', 'negative', 'unlink', 'readdir', 'mmap'})
        self.assertEqual({k: len(v) for k, v in r['delay_s'].items() if k != 'mmap'},
                         dict.fromkeys(['reopen', 'stat', 'held', 'negative', 'unlink', 'readdir'], 2))
        self.assertEqual(len(r['delay_s']['mmap']), 1, 'the mmap reader is waited for once only')
        self.assertLess(r['mutations'], 400)

    def views_with(self, kind, delay, *args):
        """The second client sees KIND's change only DELAY s after its first look."""
        real, first = client.observe, {}

        def late(view, k, rep):
            seen = real(view, k, rep)
            if k != kind or not seen or view.changed.get(k) is None:
                return seen
            return time.monotonic() - first.setdefault(rep, time.monotonic()) >= delay
        with mock.patch.object(client, 'observe', late):
            return self.run_w('views', '--count', '1', '--warm', '0', *args)

    def test_stale_reopen_fails(self):
        rc, r = self.views_with('reopen', 0.2, '--bound', '5')
        self.assertEqual(rc, 1)
        self.assertFalse(r['reopen_first_look'])

    def test_stat_within_bound_passes_and_is_reported(self):
        rc, r = self.views_with('stat', 0.3, '--bound', '1')
        self.assertEqual(rc, 0, r)
        self.assertGreaterEqual(r['delay_s']['stat'][0], 0.3)

    def test_stat_over_bound_fails(self):
        with mock.patch.object(client, 'MARGIN', 0.1):
            rc, r = self.views_with('stat', 0.4, '--bound', '0')
        self.assertEqual(rc, 1)
        self.assertIn('stat', r['over_bound'])

    def test_never_seen_is_null_and_fails_except_mmap(self):
        with mock.patch.object(client, 'MARGIN', 0.2):
            rc, r = self.views_with('held', 60, '--bound', '0')
            self.assertEqual((rc, r['delay_s']['held']), (1, [None]))
            shutil.rmtree(os.path.join(self.dir, 'views'))
            rc, r = self.views_with('mmap', 60, '--bound', '0')
        self.assertEqual((rc, r['delay_s']['mmap']), (0, [None]), 'an mmap reader has no promised bound')

    def test_late_dirty_records_the_last_flush(self):
        rc, r = self.run_w('late-dirty')
        self.assertEqual(rc, 0, r)
        # Locally both share one page cache, so the last write (B) stays.
        self.assertEqual(r['final'], 'B')
        self.assertFalse(r['old_overwrote_new'])

    def test_locks_two_reports_a_shared_lock_domain(self):
        rc, r = self.run_w('locks-two')
        self.assertEqual(rc, 0)
        self.assertEqual(r['conflicts'], {'flock': True, 'fcntl': True}, 'one inode: the local kernel sees both')

    def test_nfs7_workloads_are_reachable(self):
        rc, r = self.run_w('locks')
        self.assertEqual((rc, r['conflicts']), (0, {'flock': True, 'fcntl': True}))

    def test_refuses_what_is_not_the_mount(self):
        with mock.patch.object(n7, 'REQUIRE_MOUNT', True):
            rc, r = self.run_w('views')
        self.assertEqual(rc, 2)
        self.assertIn('is not on an NFS mount from 192.168.251.1:', r['refused'])
        self.assertEqual(os.listdir(self.dir), [])


class Report(unittest.TestCase):
    def test_missing_step_is_not_measured(self):
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        Path(d, 'p1').mkdir()
        Path(d, 'p1', 'mmap.out').write_text('RESULT {"ok": true, "msync_ms": [1, 9, 2]}\n')
        Path(d, 'p1', 'views.out').write_text(
            'RESULT {"ok": true, "delay_s": {"stat": [2.5, 58.1], "mmap": [null]}}\n')
        Path(d, 'p2').mkdir()
        # noac makes write() itself wait: the cost is write plus fsync.
        Path(d, 'p2', 'fsync.out').write_text(
            'PROGRESS put 1 create ok 9.0\nPROGRESS put 2 write ok 20.0\nPROGRESS put 3 fsync ok 0.5\n'
            'PROGRESS put 4 write ok 30.0\nPROGRESS put 5 fsync ok 0.5\nRESULT {"ok": true, "fsync_ms": [0.5, 0.5]}\n')
        Path(d, 'p2', 'mmap.out').write_text('RESULT {"ok": false, "error": "EIO"}\n')
        out = io.StringIO()
        client.report(d, out)
        rows = {l.split('|')[1].strip(): [c.strip() for c in l.split('|')[2:-1]] for l in out.getvalue().splitlines()
                if l.startswith('|')}
        self.assertEqual(rows['msync of 4 MiB, ms'], ['2.0 / 9.0', 'FAIL', 'not measured'])
        self.assertEqual(rows['write + fsync of 4 KiB, ms'], ['not measured', '25.5 / 30.5', 'not measured'])
        self.assertEqual(rows['stale: stat, max s'], ['58.10', 'not measured', 'not measured'])
        self.assertEqual(rows['stale: mmap, max s'], ['not seen', 'not measured', 'not measured'])


class Script(unittest.TestCase):
    text = SCRIPT.read_text()

    def dry(self, **env):
        return subprocess.run(['bash', str(SCRIPT), '--dry-run'], env=dict(os.environ, **env), capture_output=True,
                              text=True, timeout=30)

    def test_same_profiles_as_the_window(self):
        """NFS6 and the NFS7 window (W8) must test the same options."""
        window = (HERE / 'nfs7-client.sh').read_text()
        hard = re.search(r'^HARD=(.*)$', window, re.M).group(1)
        soft = hard.replace(',hard,timeo=600,retrans=2', ',soft,timeo=30,retrans=2')
        self.assertNotEqual(hard, soft)
        out = self.dry(HFS_NFS6_PORT='32049').stdout
        extra = {'p1': '', 'p2': ',actimeo=1,lookupcache=positive', 'p3': ',noac'}
        self.assertIn('p2) opts+=,actimeo=1,lookupcache=positive ;; p3) opts+=,noac', window)
        for p, more in extra.items():
            self.assertIn(f'DRY-RUN {p} client a: {soft}{more}\n', out)
            self.assertIn(f'DRY-RUN {p} client b: {soft}{more},nosharecache\n', out)

    def test_never_hard_forced_or_lazy(self):
        code = '\n'.join(l for l in self.text.splitlines() if not l.lstrip().startswith('#'))
        self.assertNotRegex(code, r'umount\s+-|,hard\b')
        self.assertNotIn('hard', self.dry().stdout)

    def test_bad_settings_are_refused(self):
        for env, why in (({'HFS_NFS6_PORT': '2049'}, 'port'), ({'HFS_NFS6_NET': '8.8.8'}, 'private'),
                         ({'HFS_NFS6_PROFILES': 'p1 p9'}, 'HFS_NFS6_PROFILES'), ({'HFS_NFS6_DEADLINE': 'x'}, 'HFS_NFS6_DEADLINE')):
            with self.subTest(env=env):
                p = self.dry(**env)
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertIn(why, p.stdout)


@unittest.skipUnless(os.geteuid() == 0 and shutil.which('ip') and shutil.which('unshare'), 'needs root, ip and unshare')
class NotNFS(unittest.TestCase):
    """A tmpfs in place of the NFS mount: no workload may run on it."""

    def test_a_tmpfs_is_not_measured(self):
        tmp = tempfile.mkdtemp(prefix='nfs6-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, tmp)
        for name, body in (
                ('mount.nfs', 'exit 0'),
                ('mount', 'for a; do last=$a; done; exec /usr/bin/mount -t tmpfs 192.168.251.1:/ "$last"')):
            Path(tmp, name).write_text('#!/bin/sh\n' + body + '\n')
            os.chmod(Path(tmp, name), 0o755)
        daemon = Path(tmp, 'homelabfs')
        subprocess.run(['go', 'build', '-o', str(daemon), './cmd/homelabfs'], cwd=HERE.parent.parent, check=True)
        env = dict(os.environ, PATH=f'{tmp}:{os.environ["PATH"]}', HFS_NFS6_BIN=str(daemon), HFS_NFS_RUN_BASE=tmp,
                   HFS_NFS6_PROFILES='p2')
        p = subprocess.run(['bash', str(SCRIPT)], env=env, capture_output=True, text=True, timeout=120)
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('is not an NFS mount', p.stdout)
        self.assertNotRegex(p.stdout, r'PASS p2-(fsync|mmap|views)')
        self.assertNotIn('RESULT ALL STEPS PASS', p.stdout)
        self.assertNotIn(tmp, Path('/proc/self/mountinfo').read_text())


@unittest.skipUnless(os.geteuid() == 0 and shutil.which('ip') and shutil.which('go'), 'needs root (a network namespace), ip and go')
class KillAndRestart(unittest.TestCase):
    """The script's own daemon functions, with the real daemon, no mount."""

    def test_restart_after_kill_needs_the_socket_cleared(self):
        tmp = tempfile.mkdtemp(prefix='nfs6-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, tmp)
        subprocess.run(['go', 'build', '-o', f'{tmp}/homelabfs', './cmd/homelabfs'], cwd=HERE.parent.parent, check=True)
        os.mkdir(f'{tmp}/vols')
        body = '\n'.join(re.search(r'^%s\(\) \{.*?^\}$' % f, Script.text, re.M | re.S).group(0)
                         for f in ('new_volume', 'start_server', 'clear_socket', 'stop_server'))
        code = f"""
. {HERE}/nfs-guard.sh
say() {{ printf '%s\\n' "$*"; }}
{body}
ip addr add 192.168.251.1/32 dev lo; ip link set lo up
RUN={tmp} BIN={tmp}/homelabfs SERVER=192.168.251.1 CLIENT=192.168.251.2 PORT=23456 SERVER_PID=
new_volume v && start_server && echo STARTED
clear_socket || echo KEPT-WHILE-ALIVE
stop_server KILL && echo KILLED
start_server || echo REFUSED
stop_server TERM
clear_socket && start_server && echo RESTARTED
stop_server TERM && echo CLEAN
"""
        p = subprocess.run(['unshare', '-n', 'bash', '-c', code], capture_output=True, text=True, timeout=60)
        said = [l for l in p.stdout.splitlines() if l.isupper() or l.startswith('the daemon')]
        self.assertEqual(said, ['STARTED', 'KEPT-WHILE-ALIVE', 'KILLED',
                                'the daemon is not ready: homelabfs: existing admin socket path preserved',
                                'REFUSED', 'RESTARTED', 'CLEAN'], p.stdout + p.stderr)

STUB_DAEMON = """#!/usr/bin/env python3
import signal, sys, time
if sys.argv[1] == 'node-init':
    print('{"node_id":"n"}')
if sys.argv[1] != 'nfs-serve':
    sys.exit(0)
if %r:
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
print('{"listen":"x"}', flush=True)
while True:
    time.sleep(0.1)
"""
# Hangs like a mount against a silent server until that server is gone.
HUNG_MOUNT = """#!/bin/bash
for a; do last=$a; done
pid=$(cat "$(dirname "$last")/server.pid")
while kill -0 "$pid" 2>/dev/null; do sleep 0.1; done
exit 32
"""


@unittest.skipUnless(os.geteuid() == 0 and shutil.which('ip') and shutil.which('unshare'), 'needs root, ip and unshare')
class Hung(unittest.TestCase):
    """A server that never answers: the watchdog or the deadline ends the run."""

    def run_hung(self, net, ignores_term, **settings):
        tmp = tempfile.mkdtemp(prefix='nfs6-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, tmp)
        for name, body in (('mount.nfs', '#!/bin/sh\n'), ('mount', HUNG_MOUNT), ('daemon', STUB_DAEMON % ignores_term)):
            Path(tmp, name).write_text(body)
            os.chmod(Path(tmp, name), 0o755)
        env = dict(os.environ, PATH=f'{tmp}:{os.environ["PATH"]}', HFS_NFS6_BIN=f'{tmp}/daemon', HFS_NFS_RUN_BASE=tmp,
                   HFS_NFS6_NET=net, HFS_NFS6_PROFILES='p2', **settings)
        p = subprocess.run(['bash', str(SCRIPT)], env=env, capture_output=True, text=True, timeout=60)
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('FAIL deadline', p.stdout)
        self.assertIn('not run: deadline', p.stdout)
        self.assertNotIn('PASS p2', p.stdout)
        self.assertEqual(subprocess.run(['pgrep', '-f', f'{tmp}/daemon'], capture_output=True).returncode, 1, 'daemon left')
        return p.stdout

    def test_watchdog_ends_a_hung_mount(self):
        out = self.run_hung('192.168.252', True, HFS_NFS_WATCHDOG='2', HFS_NFS_WATCHDOG_GRACE='1', HFS_NFS6_DEADLINE='5')
        self.assertIn('WATCHDOG no progress', out)
        self.assertIn('SIGQUIT', out)

    def test_deadline_ends_a_hung_mount(self):
        out = self.run_hung('192.168.253', False, HFS_NFS_WATCHDOG='50', HFS_NFS6_DEADLINE='3')
        self.assertNotIn('WATCHDOG', out)


if __name__ == '__main__':
    unittest.main()
