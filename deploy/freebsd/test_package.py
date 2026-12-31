"""Build-only checks. No rc.subr, supervisor, host or installed package needed."""
import json
import os
from pathlib import Path
import subprocess
import unittest


HERE = Path(__file__).resolve().parent
STEPS = ['zfs-unlocked', 'identity-policy', 'authority', 'onestart', 'mount-session-volume']


class Boot(unittest.TestCase):
    def run_rc(self, fail='', action='start'):
        # Substitute only the FreeBSD service framework and external programs.
        script = (HERE / 'homelabfs').read_text().replace('. /etc/rc.subr', '''
load_rc_config() { :; }
warn() { echo "$@" >&2; }
record() { echo "$1"; [ "$1" != "$fail" ]; }
run_rc_command() {
    [ "$homelabfs_enable" = NO ] || exit 2
    gate=record
    supervisor=record
    case "$1" in
        start) "$start_cmd" ;;
        stop) "$stop_cmd" ;;
        status) "$status_cmd" ;;
        restart) "$restart_cmd" ;;
    esac
}
''')
        return subprocess.run(['sh', '-c', script, 'homelabfs', action], check=False,
                              env={'PATH': os.defpath, 'fail': fail}, capture_output=True, text=True)

    def test_boot_order_and_failures(self):
        run = self.run_rc()
        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertEqual(run.stdout.splitlines(), STEPS)
        for i, step in enumerate(STEPS):
            with self.subTest(step):
                run = self.run_rc(step)
                self.assertNotEqual(run.returncode, 0)
                self.assertEqual(run.stdout.splitlines(), STEPS[:i+1])

    def test_stop_when_the_service_is_not_enabled(self):
        # The rule of FreeBSD 15.1's rc.subr, as it was seen in a VM: without a running process that rc.subr knows
        # itself, `stop` of a service that is not enabled only prints a hint and succeeds. The lab starts
        # the service by `onestart`, and a host shutdown calls `faststop`.
        script = (HERE / 'homelabfs').read_text().replace('. /etc/rc.subr', '''
load_rc_config() { :; }
record() { echo "$1"; }
run_rc_command() {
    supervisor=record
    case "$1" in one*) eval "$rcvar=YES" ;; esac
    if [ -n "$rcvar" ]; then
        eval "[ \\"\\$$rcvar\\" = YES ]" || return 0
    fi
    case "$1" in
        *stop) "$stop_cmd" ;;
        *start) echo started ;;
    esac
}
''')
        for action, calls in (('stop', ['onestop']), ('faststop', ['onestop']), ('onestop', ['onestop']),
                              ('start', []), ('faststart', []), ('onestart', ['started'])):
            with self.subTest(action):
                run = subprocess.run(['sh', '-c', script, 'homelabfs', action], check=False,
                                     env={'PATH': os.defpath}, capture_output=True, text=True)
                self.assertEqual((run.returncode, run.stdout.splitlines()), (0, calls), run.stderr)

    def test_stop_needs_no_admission(self):
        run = self.run_rc('onestop', 'stop')
        self.assertEqual(run.stdout.splitlines(), ['onestop'])
        self.assertNotEqual(run.returncode, 0)

    def test_status_checks_the_mount(self):
        run = self.run_rc('mount-session-volume', 'status')
        self.assertNotEqual(run.returncode, 0)
        self.assertEqual(run.stdout.splitlines(), [*STEPS[:3], 'onestatus', STEPS[-1]])

    def test_restart_refused(self):
        run = self.run_rc(action='restart')
        self.assertNotEqual(run.returncode, 0)
        self.assertEqual(run.stdout, '')


class Launch(unittest.TestCase):
    """The service that writes the launch of the guest. How it runs at a boot is shown in a VM (TestRealVM)."""

    def test_off_before_the_daemon_and_silent_about_nothing(self):
        script = (HERE / 'homelabfs_launch').read_text()
        self.assertIn('# BEFORE: homelabfs\n', script)
        for given, answer in (('', 'off'), ('no', 'failed'), ('yes', 'fine')):
            fake = script.replace('. /etc/rc.subr', '''
load_rc_config() { [ -z "$given" ] || homelabfs_launch_enable=YES; }
warn() { echo "$@" >&2; }
mkdir() { :; }
rm() { :; }
run_rc_command() { [ "$homelabfs_launch_enable" = YES ] || { echo off; return; }; if "$start_cmd"; then echo fine; else echo failed; fi; }
''').replace('/sbin/mount -p', 'echo tmpfs /var/db/homelabfs-guest').replace('/usr/local/bin/homelabfs guest-launch', '[ "$given" = yes ] && echo')
            with self.subTest(answer):
                run = subprocess.run(['sh', '-c', fake, 'homelabfs_launch', 'start'], check=False,
                                     env={'PATH': os.defpath, 'given': given}, capture_output=True, text=True)
                self.assertEqual(run.stdout.splitlines()[-1], answer, run.stderr)
                self.assertEqual('will not start' in run.stderr, answer == 'failed')


class Package(unittest.TestCase):
    def test_payload(self):
        m = json.loads((HERE / 'manifest.json').read_text())
        self.assertEqual(m['abi'], 'FreeBSD:15:amd64')
        self.assertEqual(m['annotations']['normal_serving'], 'unvalidated')
        self.assertNotIn('scripts', m)
        self.assertEqual({name for name, f in m['files'].items() if f['perm'] == '0555'}, {
            '/usr/local/bin/homelabfs', '/usr/local/etc/rc.d/homelabfs',
            '/usr/local/etc/rc.d/homelabfs_launch', '/usr/local/libexec/homelabfs_supervise'})
        for f in m['files'].values():
            self.assertEqual((f['uname'], f['gname']), ('root', 'wheel'))


if __name__ == '__main__':
    unittest.main()
