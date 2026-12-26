"""Independent review attacks for tr3 packaging. No host, install or real daemon."""
import json
import os
from pathlib import Path
import stat
import subprocess
import tempfile
import unittest


HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
RC = (HERE / 'homelabfs').read_text()
BUILD = (HERE / 'build.py').read_text()
MANIFEST = json.loads((HERE / 'manifest.json').read_text())
START_ORDER = [
    'zfs-unlocked', 'identity-policy', 'authority',
    'supervisor onestart', 'mount-session-volume',
]
RC_SUBR = r'''
warn() { printf '%s\n' "$*" >&2; }
load_rc_config() { :; }
checkyesno() {
    eval "_value=\${$1}"
    case $_value in
        [Yy][Ee][Ss]|[Tt][Rr][Uu][Ee]|[Oo][Nn]|1) return 0 ;;
        *) return 1 ;;
    esac
}
run_rc_command() {
    case "$1" in
        start)
            checkyesno "$rcvar" || return 1
            "$start_cmd"
            ;;
        stop) "$stop_cmd" ;;
        status) "$status_cmd" ;;
        restart) "$restart_cmd" ;;
        *) return 1 ;;
    esac
}
'''
HELPER = r'''#!/bin/sh
printf '%s\n' "$1" >> "$HFS_REVIEW_LOG"
[ "$1" != "$HFS_REVIEW_FAIL" ]
'''
SUPERVISOR = r'''#!/bin/sh
printf 'supervisor %s\n' "$1" >> "$HFS_REVIEW_LOG"
[ "$1" != "$HFS_REVIEW_FAIL" ]
'''


def write_exec(path, text):
    path.write_text(text)
    path.chmod(path.stat().st_mode | stat.S_IEXEC)


class ReviewBoot(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)
        self.log = self.dir / 'calls'
        self.log.write_text('')
        write_exec(self.dir / 'gate', HELPER)
        write_exec(self.dir / 'supervisor', SUPERVISOR)
        (self.dir / 'rc.subr').write_text(RC_SUBR)

    def tearDown(self):
        self.tmp.cleanup()

    def script(self, gate=None, supervisor=None):
        text = RC.replace('. /etc/rc.subr', '. ' + str(self.dir / 'rc.subr'))
        text = text.replace('gate=/usr/local/libexec/homelabfs-boot-check',
                            'gate=' + str(gate or self.dir / 'gate'))
        text = text.replace('supervisor=/usr/local/libexec/homelabfs_supervise',
                            'supervisor=' + str(supervisor or self.dir / 'supervisor'))
        path = self.dir / 'homelabfs'
        path.write_text(text)
        return path

    def run_rc(self, action='start', enable='YES', fail='', shell='sh',
               gate=None, supervisor=None):
        env = {
            'PATH': os.defpath,
            'homelabfs_enable': enable,
            'HFS_REVIEW_LOG': str(self.log),
            'HFS_REVIEW_FAIL': fail,
        }
        return subprocess.run(
            [shell, str(self.script(gate, supervisor)), action],
            check=False, env=env, capture_output=True, text=True)

    def calls(self):
        return [line for line in self.log.read_text().splitlines() if line]

    def test_disabled_start_calls_nothing(self):
        run = self.run_rc(enable='NO')
        self.assertNotEqual(run.returncode, 0, run.stderr)
        self.assertEqual(self.calls(), [])

    def test_default_enable_is_no_in_the_script(self):
        self.assertIn(': "${homelabfs_enable:=NO}"', RC)
        self.assertIn('# REQUIRE: FILESYSTEMS NETWORKING zfs', RC)
        self.assertIn('# BEFORE: vm', RC)
        for banned in ('vm start', 'bhyve', 'pkg add', 'pkg install'):
            self.assertNotIn(banned, RC)

    def test_start_order_and_each_failure_stops_later_steps(self):
        run = self.run_rc()
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertEqual(self.calls(), START_ORDER)
        for index, step in enumerate(START_ORDER):
            with self.subTest(step):
                self.log.write_text('')
                fail = 'onestart' if step.startswith('supervisor') else step
                run = self.run_rc(fail=fail)
                self.assertNotEqual(run.returncode, 0)
                self.assertEqual(self.calls(), START_ORDER[:index + 1])

    def test_status_uses_onestatus_and_still_checks_the_mount(self):
        run = self.run_rc(action='status', fail='mount-session-volume')
        self.assertNotEqual(run.returncode, 0)
        self.assertEqual(self.calls(), [
            'zfs-unlocked', 'identity-policy', 'authority',
            'supervisor onestatus', 'mount-session-volume',
        ])

    def test_stop_and_restart_need_no_admission(self):
        run = self.run_rc(action='stop', enable='NO', fail='zfs-unlocked')
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertEqual(self.calls(), ['supervisor onestop'])
        self.log.write_text('')
        run = self.run_rc(action='restart')
        self.assertNotEqual(run.returncode, 0)
        self.assertEqual(self.calls(), [])

    def test_missing_site_verifier_fails_closed_before_supervisor(self):
        missing = Path('/usr/local/libexec/homelabfs-boot-check')
        self.assertFalse(missing.exists())
        run = self.run_rc(gate=missing)
        self.assertNotEqual(run.returncode, 0)
        self.assertEqual(self.calls(), [])

    def test_missing_supervisor_does_not_reach_mount_check(self):
        missing = Path('/usr/local/libexec/homelabfs_supervise')
        self.assertFalse(missing.exists())
        run = self.run_rc(supervisor=missing)
        self.assertNotEqual(run.returncode, 0)
        self.assertEqual(self.calls(), START_ORDER[:3])

    def test_order_holds_under_bash_without_dash(self):
        run = self.run_rc(shell='bash')
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertEqual(self.calls(), START_ORDER)


class ReviewPackage(unittest.TestCase):
    def test_manifest_ships_no_site_check_scripts_or_keys(self):
        files = set(MANIFEST['files'])
        self.assertNotIn('/usr/local/libexec/homelabfs-boot-check', files)
        self.assertNotIn('scripts', MANIFEST)
        self.assertEqual(MANIFEST['abi'], 'FreeBSD:15:amd64')
        self.assertEqual(MANIFEST['annotations']['guest_publication'], 'disabled')
        self.assertEqual(MANIFEST['annotations']['normal_serving'], 'unvalidated')
        for path in files:
            self.assertNotRegex(path, r'(key|token|rc\.conf|supervise\.json)$')

    def test_builder_refuses_bootstrap_install_and_replace(self):
        self.assertIn("Path('/usr/sbin/pkg')", BUILD)
        self.assertIn('os.link(package, destination)', BUILD)
        self.assertNotIn('pkg install', BUILD)
        self.assertNotIn('pkg add', BUILD)
        self.assertNotIn("['pkg', 'bootstrap'", BUILD)

    def test_builder_refuses_relative_and_missing_pkg(self):
        for pkg in ('pkg', '/no/such/pkg'):
            run = subprocess.run(
                ['python3', '-B', str(HERE / 'build.py')],
                cwd=ROOT, check=False, capture_output=True, text=True,
                env=dict(os.environ, HFS_PKG=pkg))
            self.assertNotEqual(run.returncode, 0)
            self.assertIn('built pkg', run.stderr)

    def test_dirty_checkout_is_refused_before_pkg_create(self):
        with tempfile.TemporaryDirectory() as tmp:
            src = Path(tmp) / 'src'
            # Exercise this checkout's builder, including on shallow checkouts.
            subprocess.run(['git', 'init', '-q', str(src)], check=True)
            target = src / 'deploy/freebsd'
            target.mkdir(parents=True)
            (target / 'build.py').write_text(BUILD)
            subprocess.run(['git', '-C', str(src), 'add', 'deploy/freebsd/build.py'], check=True)
            subprocess.run(['git', '-C', str(src), '-c', 'user.name=Test', '-c', 'user.email=test@example.invalid',
                            '-c', 'commit.gpgsign=false', 'commit', '-qm', 'clean builder'], check=True)
            (src / 'dirty-review-marker').write_text('dirty\n')
            dummy = Path(tmp) / 'pkg'
            write_exec(dummy, '#!/bin/sh\necho dummy-pkg\nexit 0\n')
            run = subprocess.run(
                ['python3', '-B', 'deploy/freebsd/build.py'],
                cwd=src, check=False, capture_output=True, text=True,
                env=dict(os.environ, HFS_PKG=str(dummy)))
            self.assertNotEqual(run.returncode, 0)
            self.assertIn('clean checkout', run.stderr)
            self.assertFalse(list((src / 'bin').glob('**/*.pkg')) if (src / 'bin').exists() else [])

    def test_mage_target_is_freeBSDPackage(self):
        mage = (ROOT / 'magefile.go').read_text()
        self.assertIn('func FreeBSDPackage() error', mage)
        self.assertIn('deploy/freebsd/build.py', mage)


if __name__ == '__main__':
    unittest.main()
