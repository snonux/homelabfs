"""canary-load.sh (task wk5, CN8) with the real canary-client.py on a local directory.
docs/design/Canary-plan/07-failures.md.

Played: systemctl and systemd-run (a real process, its group ended with SIGTERM), nsenter, and
Rocky's /proc for the holder. No NFS, no host, no root:

    python3 -B -m unittest discover -s tools/lab -p test_canary_load.py -v
"""
from pathlib import Path
import hashlib
import json
import os
import shutil
import signal
import subprocess
import tempfile
import time
import unittest

HERE = Path(__file__).resolve().parent
RUN = 'canary-20261225-r1'
PID = 4190001  # over FreeBSD's 99999, below Linux's 4194304
UNIT = 'hfs-%s.service' % RUN
PLAY = r'''#!/usr/bin/env python3
import json, os, signal, subprocess, sys
T, name, a = os.environ['T'], os.path.basename(sys.argv[0]), sys.argv[1:]
unit = T + '/unit'
def alive():
    try:
        pid = int(open(unit).read())
        return pid if open('/proc/%d/stat' % pid).read().rsplit(')', 1)[1].split()[0] != 'Z' else 0
    except (OSError, ValueError):
        return 0
if name == 'nsenter':
    assert a[0] == '--target' and a[1] == '@PID@' and '--mount' in a, a
    a = a[3:]
    a = a[1:] if a[0] == '--' else a
    os.execvp(a[0], a)
if name == 'journalctl':
    if os.path.exists(T + '/nojournal'):
        sys.exit(1)
    assert {'-k', '--utc'} <= set(a) and a[a.index('-o') + 1] == 'short-iso', a
    print('2026-12-25T10:00:00+0000 vm kernel: DROP SRC=198.51.100.7\n2026-12-25T10:00:01+0000 vm kernel: nfs: server 172.31.254.1 not responding, still trying')
    print('2026-12-25T10:00:01+0000 vm kernel: NFSD: all clients done reclaiming, ending NFSv4 grace period (net f0000000)')
    if os.path.exists(T + '/root/dev/kmsg') and not os.path.exists(T + '/deaf'):
        for l in open(T + '/root/dev/kmsg'):
            print('2026-12-25T10:00:02+0000 vm unknown: ' + l, end='')
    sys.exit(0)
if name == 'systemctl':
    if a[0] == 'is-active':
        print('active' if alive() else 'inactive')
        sys.exit(0 if alive() else 3)
    assert a == ['stop', '--no-block', '@UNIT@'], a
    if alive():
        os.kill(alive(), signal.SIGTERM)
    sys.exit(0)
assert '--unit=@UNIT@' in a, a
n = open(os.devnull, 'r+')
p = subprocess.Popen(a[a.index('/bin/sh'):], stdin=n, stdout=n, stderr=n, start_new_session=True)
open(unit, 'w').write(str(p.pid))
'''.replace('@PID@', str(PID)).replace('@UNIT@', UNIT)


class Load(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-load-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.r = self.t / ('root/var/tmp/hfs-nfs7-' + RUN)
        for d in ('bin', 'mnt-a'):
            (self.r / d).mkdir(parents=True)
        (self.t / 'cmd').mkdir()
        for name in ('systemctl', 'systemd-run', 'nsenter', 'journalctl'):
            (self.t / 'cmd' / name).write_text(PLAY)
            (self.t / 'cmd' / name).chmod(0o755)
        shutil.copy(HERE / 'canary-client.py', self.r / 'bin')
        base = (HERE / 'nfs7-client.py').read_text()
        self.assertIn('\nREQUIRE_MOUNT = True\n', base)
        (self.r / 'bin/nfs7-client.py').write_text(base.replace('\nREQUIRE_MOUNT = True\n', '\nREQUIRE_MOUNT = None\n'))
        self.sha = hashlib.sha256((self.r / 'bin/canary-client.py').read_bytes()).hexdigest()
        self.proc = self.t / ('root/proc/%d' % PID)
        self.proc.mkdir(parents=True)
        (self.r / 'holder.pid').write_text('%d\n' % PID)
        self.holder()
        self.log = self.r / 'workload/acks.log'
        self.addCleanup(self.end)

    def holder(self, who='--who=hfs-nfs7', source='172.31.254.1:/v'):
        (self.proc / 'cmdline').write_bytes(b'systemd-inhibit\0' + who.encode() + b'\0sleep\0infinity\0')
        (self.proc / 'mountinfo').write_text('30 1 8:1 / / rw - xfs /dev/sda1 rw\n90 30 0:55 / %s/mnt-a rw,relatime shared:9 - nfs4 %s rw,hard\n' % (self.r, source))

    def end(self):
        try:
            os.kill(int((self.t / 'unit').read_text()), signal.SIGKILL)
        except (OSError, ValueError):
            pass

    def act(self, *args):
        text = (HERE / 'canary-load.sh').read_text().replace('\nROOT=\n', '\nROOT=%s/root\n' % self.t, 1)
        env = dict(os.environ, T=str(self.t), PATH='%s:%s' % (self.t / 'cmd', os.environ['PATH']), PYTHONDONTWRITEBYTECODE='1')
        return subprocess.run(['bash', '-s', '--', args[0], '--run', RUN, *args[1:]], input=text, text=True, capture_output=True, env=env, timeout=120)

    def start(self, how, *more):
        return self.act('start', how, '--pace', '1', '--max-seconds', '600', '--py-sha', self.sha, *more)

    def status(self):
        p = self.act('status')
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, 'LOAD END'), p.stdout + p.stderr)
        return {l.split()[0]: l.split()[1:] for l in p.stdout.splitlines()}

    def rounds(self, n):
        for _ in range(300):
            s = self.status()
            if int(s['ENDED'][0]) >= n:
                return s
            time.sleep(0.1)
        self.fail('no round %d: %s' % (n, s))

    def test_a_life_a_stop_a_second_life_and_the_check(self):
        s = self.status()
        self.assertEqual((s['UNIT'], s['LIVES'], s['LOG'], s['INTENT'], s['ENDED'], s['OPEN'], s['STARTS']), (['inactive'], ['0'], ['no'], ['0', '0'], ['0', '0'], ['no'], ['0']))
        p = self.start('--first')
        self.assertEqual((p.returncode, self.log.exists()), (0, False), p.stdout + p.stderr)
        self.assertIn('RESULT DRY RUN start', p.stdout)
        p = self.start('--first', '--apply')
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, 'PASS start: %s, lifetime 01' % UNIT), p.stdout + p.stderr)
        s = self.rounds(2)
        self.assertEqual((s['UNIT'], s['LIVES'], s['ERRORS'], s['STARTS']), (['active'], ['1'], ['0'], ['1']))
        self.assertTrue(abs(int(s['NOW'][0]) - int(s['ENDED'][1])) < 10)
        self.assertEqual(self.start('--resume', '--apply').returncode, 2)  # one at a time
        self.assertEqual(self.act('stop').returncode, 0)
        self.assertEqual(self.status()['UNIT'], ['active'])  # that was a dry run
        for _ in range(2):  # again: it does not run
            p = self.act('stop', '--apply')
            self.assertEqual((p.returncode, p.stdout.splitlines()[-1][:9]), (0, 'PASS stop'), p.stdout + p.stderr)
        self.assertRegex((self.r / 'workload/paced-01.out').read_text().splitlines()[-1], '^RESULT ')
        s = self.status()
        n = int(s['ENDED'][0])
        self.assertEqual((s['UNIT'], s['OPEN']), (['inactive'], ['no']))
        p = self.start('--resume', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        s = self.rounds(n + 1)
        self.assertEqual((s['LIVES'], s['STARTS'], s['ERRORS']), (['2'], ['2'], ['0']))
        self.act('stop', '--apply')
        p = self.act('check')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual((json.loads(p.stdout.splitlines()[-1][7:])['verdict'], p.stdout.split()[0]), ('pass', 'PROGRESS'))
        (self.r / 'mnt-a/canary').rename(self.r / 'mnt-a/lost')
        (self.r / 'mnt-a/canary').mkdir()
        self.assertNotEqual(self.act('check').returncode, 0)

    def test_what_the_log_says(self):
        def line(text):
            return '%s %s\n' % (text, hashlib.sha256(text.encode()).hexdigest()[:8])
        self.log.parent.mkdir()
        whole = line('START 1.0') + line('INTENT 1 - - 100.9') + line('ACK 1 ledger') + line('END 1 101.2') + line('INTENT 2 - - 400.5')
        self.log.write_text(whole)
        s = self.status()
        self.assertEqual((s['INTENT'], s['ENDED'], s['OPEN'], s['ERRORS'], s['STARTS']), (['2', '400'], ['1', '102'], ['yes'], ['0'], ['1']))
        self.log.write_text(whole + 'END 2 401.0 00000000\n' + line('END 2 401.0')[:-1])  # a broken seal; a line without its end
        self.assertEqual(self.status()['OPEN'], ['yes'])
        self.log.write_text(whole + line('ERR 2 EIO') + line('RERR 1 x') + line('BAD 1') + line('FAILED x') + line('END 2 401.0'))
        s = self.status()
        self.assertEqual((s['ERRORS'], s['OPEN'], s['ENDED']), (['4'], ['no'], ['2', '401']))

    def test_the_flag_ends_the_writing(self):
        self.assertEqual(self.act('read-only', '--apply').returncode, 2)  # no workload was started
        self.assertEqual(self.start('--first', '--apply').returncode, 0)
        flag = self.r / 'workload/read-only'
        self.assertEqual((self.act('read-only').returncode, flag.exists()), (0, False))
        for _ in range(2):
            p = self.act('read-only', '--apply')
            self.assertEqual((p.returncode, p.stdout.splitlines()[-1][:14], flag.exists()), (0, 'PASS read-only', True), p.stdout + p.stderr)
        for _ in range(600):
            if self.log.read_text().count('\nREADONLY ') >= 2:
                break
            time.sleep(0.1)
        lines = [l.split()[0] for l in self.log.read_text().splitlines()]
        after = lines[lines.index('READONLY'):]
        self.assertEqual((after.count('READONLY') >= 2, {'INTENT', 'ACK'} & set(after), self.status()['ERRORS']), (True, set(), ['0']), after)

    def one(self, *words, seconds='30', tool='nfs7-client.py', sha=None, apply=True):
        sha = sha or hashlib.sha256((self.r / 'bin' / tool).read_bytes()).hexdigest()
        return self.act('smoke', '--tool', tool, '--py-sha', sha, '--seconds', seconds, *(['--apply'] if apply else []), '--', *words)

    def test_one_command_of_the_smoke(self):
        d = self.r / 'mnt-a'
        p = self.one('basic', '--dir', '@a', apply=False)
        self.assertEqual((p.returncode, p.stdout), (0, '+ timeout -k 10 30 python3 -B %s/bin/nfs7-client.py basic --dir %s\n' % (self.r, d)))
        self.assertEqual(list(d.iterdir()), [])
        p = self.one('basic', '--dir', '@a')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertTrue(p.stdout.splitlines()[-1].startswith('RESULT {') and list(d.iterdir()), p.stdout)
        for words, more in (  # another file, a path, a mount that is not there, a name that is none
                (('basic', '--dir', '@a'), dict(sha='0' * 64)), (('basic', '--dir', '/etc'), {}), (('basic', '--dir', '../x'), {}),
                (('ids', '--dir', '@b'), {}), (('basic', '--dir', '@c'), {}), (('basic',), dict(seconds='0')), ((), {})):
            self.assertEqual(self.one(*words, **more).returncode, 2, (words, more))
        self.holder(who='--who=other')
        self.assertEqual(self.one('basic', '--dir', '@a').returncode, 2)

    def test_a_smoke_command_that_hangs_is_ended(self):
        (self.r / 'bin/nfs7-client.py').write_text('import signal, time\nsignal.signal(signal.SIGTERM, signal.SIG_IGN)\ntime.sleep(3600)\n')
        text = (HERE / 'canary-load.sh').read_text()
        self.assertIn('timeout -k 10 "$SECS"', text)
        t = time.monotonic()
        p = self.one('basic', '--dir', '@a', seconds='1')
        self.assertIn(p.returncode, (124, 137, -9))  # timeout ends itself as it ended the command
        self.assertGreaterEqual(time.monotonic() - t, 10)

    def test_the_marks_and_the_kernels_log(self):
        kmsg = self.t / 'root/dev/kmsg'
        kmsg.parent.mkdir()
        kmsg.touch()
        self.assertEqual((self.act('mark', '--step', 'watch').returncode, kmsg.read_text()), (0, ''))
        for last in ('PASS mark watch', 'PASS mark watch: it is there already'):
            p = self.act('mark', '--step', 'watch', '--apply')
            self.assertEqual((p.returncode, p.stdout.splitlines()[-1], kmsg.read_text()), (0, last, 'hfs-canary-mark %s watch\n' % RUN), p.stdout + p.stderr)
        self.assertEqual(self.act('mark', '--step', 'F1', '--apply').returncode, 2)
        p = self.act('kernlog', '--since', '1790000000')
        self.assertEqual((p.returncode, p.stdout.splitlines()), (0, [
            '2026-12-25T10:00:01+0000 vm kernel: nfs: server 172.31.254.1 not responding, still trying',
            '2026-12-25T10:00:02+0000 vm unknown: hfs-canary-mark %s watch' % RUN, 'LEFT OUT 2 other lines', 'END']), p.stderr)
        self.assertEqual(self.act('kernlog', '--since', 'yesterday').returncode, 2)
        (self.t / 'nojournal').touch()  # a log that is not read: no mark, no END
        p, q = self.act('kernlog', '--since', '1790000000'), self.act('mark', '--step', 'stop-workload', '--apply')
        self.assertEqual((p.returncode, 'END' in p.stdout, q.returncode, 'stop-workload' in kmsg.read_text()), (1, False, 1, False))

    def test_a_mark_that_does_not_arrive(self):
        (self.t / 'root/dev').mkdir()
        (self.t / 'root/dev/kmsg').touch()
        (self.t / 'deaf').touch()
        p = self.act('mark', '--step', 'watch', '--apply')
        self.assertEqual((p.returncode, 'PASS' in p.stdout), (1, False), p.stdout)

    def test_when_start_and_check_are_refused(self):
        self.assertEqual(self.start('--first', '--apply', '--py-sha', '0' * 64).returncode, 2)
        for change in (dict(who='--who=other'), dict(source='198.51.100.7:/v'), dict(source='/dev/sdb')):
            self.holder(**change)
            self.assertEqual((self.start('--first', '--apply').returncode, self.act('check').returncode), (2, 2), change)
        (self.r / 'holder.pid').unlink()
        self.assertEqual((self.start('--first', '--apply').returncode, self.act('check').returncode), (2, 2))
        self.assertFalse(self.log.exists() or (self.t / 'unit').exists())
        for args in (('start', '--apply'), ('start', '--first', '--resume'), ('kill',), ('status', '--force')):
            self.assertEqual(self.act(*args).returncode, 2, args)


if __name__ == '__main__':
    unittest.main()
