"""Review attacks on tr3's stop of a service that is not enabled. No host, no real daemon.

They run with a short model of rc.subr. With HFS_RC_SUBR=/path/to/rc.subr they run with that one
too: FreeBSD 15.1's own passed under dash.
"""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


HERE = Path(__file__).resolve().parent
RC = (HERE / 'homelabfs').read_text()
START = ['zfs-unlocked', 'identity-policy', 'authority', 'supervisor onestart', 'mount-session-volume']
# What run_rc_command of FreeBSD 15.1 does with a prefix, rcvar and *_cmd. Without a command or
# procname it finds no process itself. run_rc_script sources a script in a subshell with $1 set.
MODEL = r'''
warn() { echo "$*" >&2; }
load_rc_config() { :; }
checkyesno() { eval "_v=\$$1"; [ "$_v" = YES ]; }
run_rc_command() {
    _arg=$1
    case $_arg in
    fast*) _arg=${_arg#fast} ;;
    quiet*) _arg=${_arg#quiet} ;;
    one*) _arg=${_arg#one}; [ -z "$rcvar" ] || eval "$rcvar=YES" ;;
    force*) _arg=${_arg#force}; [ -z "$rcvar" ] || eval "$rcvar=YES" ;;
    esac
    case $_arg in
    enabled) checkyesno $rcvar; return ;;
    status) ;;
    start|stop|restart) [ -z "$rcvar" ] || checkyesno $rcvar || return 0 ;;
    *) return 1 ;;
    esac
    eval "_cmd=\$${_arg}_cmd"
    $_cmd || return 1
}
run_rc_script() {
    unset name rcvar command procname
    _file=$1
    ( set $2; . $_file )
}
'''
OTHER = '''#!/bin/sh
. RCSUBR
name=other
rcvar=other_enable
load_rc_config $name
: ${other_enable:=NO}
start_cmd="echo other start"
stop_cmd="echo other stop"
run_rc_command "$1"
'''


class ReviewStop(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = Path(tmp.name)
        (self.dir / 'bin').mkdir()
        self.program('bin/sysctl', '#!/bin/sh\necho 0\n')
        self.program('bin/kenv', '#!/bin/sh\nexit 1\n')
        self.program('gate', '#!/bin/sh\necho "$1"\n')
        self.program('supervisor', '#!/bin/sh\necho "supervisor $1"\nexit "${REFUSE:-0}"\n')
        (self.dir / 'model').write_text(MODEL)
        self.subrs = [str(self.dir / 'model')]
        if real := os.environ.get('HFS_RC_SUBR'):
            self.subrs.append(real)

    def program(self, name, text):
        (self.dir / name).write_text(text)
        (self.dir / name).chmod(0o700)

    def each(self):
        for subr in self.subrs:
            text = RC.replace('. /etc/rc.subr', '. ' + subr)
            for name, path in (('gate', 'homelabfs-boot-check'), ('supervisor', 'homelabfs_supervise')):
                text = text.replace('/usr/local/libexec/' + path, str(self.dir / name))
            self.program('homelabfs', text)
            self.program('other', OTHER.replace('RCSUBR', subr))
            with self.subTest(subr):
                yield subr

    def run_sh(self, *args, enable='NO', refuse='0'):
        env = {'PATH': f'{self.dir}/bin:{os.defpath}', 'homelabfs_enable': enable, 'REFUSE': refuse}
        return subprocess.run(['sh', *args], check=False, env=env, capture_output=True, text=True)

    def service(self, action, **how):
        run = self.run_sh(str(self.dir / 'homelabfs'), action, **how)
        return run.returncode, [line for line in run.stdout.splitlines() if line and 'Cannot' not in line]

    def test_every_prefix(self):
        for _ in self.each():
            for enable in ('NO', 'YES'):
                for prefix in ('', 'fast', 'quiet', 'one', 'force'):
                    with self.subTest(f'{enable} {prefix}'):
                        self.assertEqual(self.service(prefix + 'stop', enable=enable), (0, ['supervisor onestop']))
                        # The refusal of a stop is no success, whoever asks.
                        self.assertEqual(self.service(prefix + 'stop', enable=enable, refuse='1')[0], 1)
                        runs = enable == 'YES' or prefix in ('one', 'force')
                        self.assertEqual(self.service(prefix + 'start', enable=enable), (0, START if runs else []))
                        self.assertEqual(self.service(prefix + 'restart', enable=enable), (int(runs), []))

    def test_only_stop_forgets_the_key(self):
        for _ in self.each():
            self.assertNotEqual(self.service('enabled')[0], 0)
            self.assertEqual(self.service('enabled', enable='YES')[0], 0)
            for action in ('poststop', 'nonstop'):
                self.assertEqual(self.service(action), (1, []))

    def test_boot_and_shutdown_source_the_script(self):
        # /etc/rc and rc.shutdown source every script from one shell, by run_rc_script. What the stop
        # forgets must not reach the next script: that one is not enabled and stays alone.
        for subr in self.each():
            for action, calls in (('faststop', ['supervisor onestop']), ('faststart', []), ('quietstart', [])):
                with self.subTest(action):
                    run = self.run_sh('-c', f'set autoboot; . {subr}; for f in homelabfs other; do run_rc_script {self.dir}/$f {action}; done')
                    self.assertEqual(run.stdout.splitlines(), calls, run.stderr)

    def test_service_still_finds_the_key(self):
        # `service -e` and `service -R` do not run the script: they evaluate its lines "^rcvar".
        self.assertEqual([line for line in RC.splitlines() if line.startswith('rcvar')], ['rcvar=homelabfs_enable'])


if __name__ == '__main__':
    unittest.main()
