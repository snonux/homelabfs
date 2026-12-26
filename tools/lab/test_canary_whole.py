"""The first canary from prepare to its verdict, with no command typed by hand (CN5 to CN8).
docs/design/Canary-plan/08-load.md.

Real: canary-window.sh with every step file, canary-load.sh, canary-client.py on a local directory,
canary-fail.sh, canary_smoke.py, canary_evidence.py, canary_eval.py. Played: ssh, the VMs, the jail,
nfs7-serve.sh, canary-watch.sh, nfs7-client.sh, systemd, the kernel's log. No host, no NFS, no root.

The hours are played too. $T/offset is how far the played clock is ahead of the real one; `date`, `sleep`
and Python's time read it. A sleep of the driver, or of a tool that it waits for, moves it; what runs in
the background (the workload, F2's guard, the watcher) sleeps until the clock is there. So no test waits
for an hour, and a slow machine changes nothing but how long this takes:

    python3 -B -m unittest discover -s tools/lab -p test_canary_whole.py -v
"""
import json
import re
import unittest

import canary_eval as ev
import test_canary_failsteps as fs
import test_canary_load as tl
import test_canary_loadsteps as ls
import test_canary_steps as cs
from test_canary_steps import RUN

RUNDIR = ls.RUNDIR
# Every python3 of this test that has it on its PYTHONPATH.
CLOCK = r'''
import fcntl, os, time
T = os.environ['T']
_sleep, _time, _mono = time.sleep, time.time, time.monotonic

def offset(more=0):
    with open(T + '/offset.lock', 'a') as l:
        fcntl.flock(l, fcntl.LOCK_EX)
        now = float(open(T + '/offset').read())
        if more:
            with open(T + '/offset.new', 'w') as f:
                f.write(repr(now + more) + '\n')
            os.replace(T + '/offset.new', T + '/offset')
        return now + more

def answers():
    """The server answers over the link: a hard mount waits for that, however long."""
    v = '%s/f3root/var/tmp/hfs-nfs7-%s/canary/' % (T, os.environ['VRUN'])
    return os.path.exists(v + 'alive') and not os.path.exists(v + 'failed') and open(T + '/hoststate/f3/link').read() == 'UP'

def sleep(seconds):
    if seconds < 1 and 'VBG' not in os.environ:
        return _sleep(seconds)
    end = _mono() + offset() + seconds
    while True:
        left = end - _mono() - offset()
        if left <= 0 and ('VRUN' not in os.environ or answers()):
            return
        if left > 0 and 'VBG' not in os.environ:
            offset(min(left, 2.0))
        _sleep(0.01)

time.time = lambda: _time() + offset()
time.monotonic = lambda: _mono() + offset()
time.sleep = sleep
_gmtime = time.gmtime
time.gmtime = lambda at=None: _gmtime(time.time() if at is None else at)
_strftime = time.strftime
time.strftime = lambda form, at=None: _strftime(form, at if at is not None else time.gmtime())
'''
# -I would leave the clock out; without -S the start is slower.
SLEEP = '#!/bin/sh\nPYTHONPATH=%(t)s/clock T=%(t)s exec /usr/bin/env python3 -c "import sys, time; time.sleep(float(sys.argv[1]))" "$1"\n'
DATE = '''#!/bin/sh
for a; do case $a in -d* | -r) exec /usr/bin/date "$@" ;; esac; done
read -r o <%(t)s/offset || o=0
exec /usr/bin/date -d "@$(awk -v o="$o" -v n="$(/usr/bin/date +%%s.%%N)" 'BEGIN {printf "%%.3f", n + o}')" "$@"
'''
# Rocky's commands for canary-load.sh: test_canary_load's systemd and nsenter, and the kernel's log.
SYSTEMD = tl.PLAY.replace(tl.RUN, RUN).replace("start_new_session=True)", "start_new_session=True, env=dict(os.environ, VBG='1', VRUN='%s'))" % RUN)
JOURNALCTL = r'''#!/usr/bin/env python3
import os, sys, time
T = os.environ['T']
kmsg, log = T + '/rockyroot/dev/kmsg', T + '/hoststate/rocky/kernel.log'
new = open(kmsg).read().splitlines()
open(kmsg, 'w').close()
with open(log, 'a') as f:
    for l in new:
        f.write('%.0f %s\n' % (time.time(), l))
since = int(sys.argv[sys.argv.index('--since') + 1][1:]) if '--since' in sys.argv else 0
for l in open(log).read().splitlines():
    at, text = l.split(' ', 1)
    if int(at) >= since:
        print(time.strftime('%Y-%m-%dT%H:%M:%S+0000', time.gmtime(int(at))), 'rocky kernel:', text)
'''
# The smoke's two programs do not run (their own tests do that); every other Python does.
PYTHON = r'''#!/bin/sh
case ${1-}:${2-} in -B:*/nfs7-client.py | -B:*/guestgate-client.py) exec %(python)s %(t)s/smoke.py "$@" ;; esac
exec %(python)s "$@"
'''
SMOKE = r'''
import json, sys
a = [x for x in sys.argv[1:] if not x.startswith('-')]
what = a[1]
more = {'basic': {'sha256': '5f' * 32}, 'verify': {'sha256': sys.argv[sys.argv.index('--sha256') + 1] if '--sha256' in sys.argv else ''}}.get(what, {})
print('PROGRESS %s 1 x ok 0.1\nRESULT %s' % (what, json.dumps(dict(more, workload={'sqlite-paced': 'sqlite'}.get(what, what), ok=True), sort_keys=True)))
'''
PLAYS = r'''
def rocky_env():
    return dict(os.environ, PATH='%s/rockybin:%s' % (T, os.environ['PATH']))

def load():
    """The real canary-load.sh."""
    p = subprocess.run(['bash', '-s', '--', *words], input=text.replace('\nROOT=\n', '\nROOT=%s\n' % root, 1), text=True, capture_output=True, env=rocky_env())
    sys.stdout.write(p.stdout)
    sys.stderr.write(p.stderr)
    m = rocky_model()
    if words[0] in ('start', 'stop') and '--apply' in words:
        rocky_model(unit='active' if words[0] == 'start' else 'inactive', lives=m['lives'] + (words[0] == 'start'))
    sys.exit(p.returncode)

def mounted_now():
    """What the played mounts look like: the volume behind the run's directories, and the holder's /proc."""
    m, proc = rocky_model(), root + '/proc/4190001'
    for x in 'ab':
        d = '%s/mnt-%s' % (rundir, x)
        if x in m['mounts'] and not os.path.islink(d):
            os.rmdir(d)
            os.symlink(T + '/volume', d)
        elif x not in m['mounts'] and os.path.islink(d):
            os.unlink(d)
            os.mkdir(d)
    os.makedirs(proc, exist_ok=True)
    open(proc + '/cmdline', 'w').write('systemd-inhibit\0--who=hfs-nfs7\0sleep\0infinity\0' if m['holder'] else '')
    open(proc + '/mountinfo', 'w').write(''.join('90 30 0:55 / %s/mnt-%s rw - nfs4 172.31.254.1:/v rw,hard\n' % (rundir, x) for x in m['mounts']))
    if m['holder'] and os.path.isdir(rundir):
        open(rundir + '/holder.pid', 'w').write('4190001\n')

def client_and_mounts():
    client()
    if words[0] in ('ns-up', 'mount', 'umount', 'ns-down'):
        mounted_now()

def minutes_run():
    """The watcher's lines: one a minute, until it is stopped."""
    os.environ['VBG'] = '1'
    w = rundir + '/watcher'
    vol, me = rundir + '/canary', open(w + '/run').read()
    def there():
        return os.path.isdir(w + '/lock') and open(w + '/run').read() == me
    while there():
        time.sleep(60)
        lives = len([d for d in os.listdir(vol) if d.startswith('life-')])
        n = sum(1 for _ in open(w + '/minutes.jsonl'))
        row = {'at': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()), 'daemon_pid': 419909 + lives, 'daemon_started': 'Fri Dec 25 1%d:00:00 2026' % lives,
               'rss_bytes': 100 << 20, 'swap_bytes': 0, 'history_operations': 700 + n, 'dataset_used_bytes': 1 << 30, 'serving': True, 'heartbeat': True, 'guard': True,
               'swap_total_bytes': 2 << 30, 'swap_out_pages': 0, 'free_bytes': 3 << 30, 'inactive_bytes': 1 << 30, 'laundry_bytes': 0, 'boot_at': 1700000000}
        if there():
            with open(w + '/minutes.jsonl', 'a') as f:
                f.write(json.dumps(row, sort_keys=True) + '\n')

def minutes_begin(w):
    open(w + '/run', 'w').write(str(os.getpid()))
    sys.stdout.flush()
    if os.fork() == 0:
        os.setsid()
        n = os.open(os.devnull, os.O_RDWR)
        for fd in (0, 1, 2):
            os.dup2(n, fd)
        os.closerange(3, 1024)  # the driver's lock is one of them
        minutes_run()
        os._exit(0)
'''


def replaced(text, *pairs):
    for a, b in pairs:
        assert text.count(a) == 1, (text.count(a), a)
        text = text.replace(a, b)
    return text


A, B = ls.HOSTS.index('def load():'), ls.HOSTS.index('def client():')
HOSTS = ls.HOSTS[:A] + PLAYS.lstrip('\n') + '\n' + ls.HOSTS[B:]
HOSTS = replaced(
    HOSTS, ("'c-' + words[0], client\n", "'c-' + words[0], client_and_mounts\n"),
    ("""        with open(minutes, 'a') as f:\n            f.write('{"at":"2026-12-25T10:00:00Z","heartbeat":true}\\n')\n""", "        open(minutes, 'a').close()\n        minutes_begin(w)\n"),
    ("""if text.splitlines()[-1].startswith('{"end":'):""", """if text.splitlines()[-1].startswith('{"end"'):"""),
    ("""'{"end":"2026-12-25T11:00:00Z","minutes":%d,"run":"%s"}\\n' % (""", """'{"end": "%s", "minutes": %d, "run": "%s"}\\n' % (time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()), """),
    ('homelabfs_history_use{limit="operations"} 12\\n', 'homelabfs_history_use{limit="operations",volume="v"} 900\\n'),
    ("    f.write('2026-12-25T10:00:00Z %s\\n' % line)" if False else "        return print('rocky stopped')", "        open(HS + 'rocky/kernel.log', 'w').close()  # that boot's log\n        return print('rocky stopped')"))
FAILCMD = replaced(fs.FAILCMD, ("(('ARM_S=60', 'ARM_S=4'), ('CUT_S=60', 'CUT_S=' + open(hs + 'cut-s').read()), ('SETTLE_S=30', 'SETTLE_S=2'))", '()'),
                   ('start_new_session=True)', "start_new_session=True, env=dict(os.environ, VBG='1'))"))


def setUpModule():
    ls.setUpModule()


class Whole(ls.Rig):
    CUT_S = 60  # the plan's own limits, all of them

    def setUp(self):
        super().setUp()
        (self.t / 'bin/ssh').write_text(HOSTS)

    def values(self, **values):
        super().values(**values)
        f = self.repo / 'docs/lab/canary-values.json'
        f.write_text(json.dumps(dict(json.loads(f.read_text()), watch_hours=1, min_rounds=8)))

    def plan(self):
        """The client's copy that is planned and staged takes a directory for a mount."""
        f = self.repo / 'tools/lab/nfs7-client.py'
        text = f.read_text()
        if '\nREQUIRE_MOUNT = True\n' in text:
            f.write_text(text.replace('\nREQUIRE_MOUNT = True\n', '\nREQUIRE_MOUNT = None\n'))
        return super().plan()

    def running(self):
        self.command('hostbin/jexec', ls.JEXEC)
        for name, text in (('use', '40'), ('use-more', '600')):
            (self.t / 'hoststate/f3' / name).write_text(text)
        (self.t / 'bin/ssh').write_text(HOSTS)
        self.model(unit='inactive', lives=0, n=0, holder=False, mounted=False, mounts=[], kernel=[], bad=[])
        at = {'t': self.t, 'python': cs.sys.executable if hasattr(cs, 'sys') else '/usr/bin/python3'}
        for d in ('clock', 'rockybin', 'volume', 'rockyroot/dev'):
            (self.t / d).mkdir()
        (self.t / 'offset').write_text('0\n')
        (self.t / 'clock/sitecustomize.py').write_text(CLOCK)
        (self.t / 'smoke.py').write_text(SMOKE)
        for f in ('rockyroot/dev/kmsg', 'hoststate/rocky/kernel.log'):
            (self.t / f).write_text('')
        for d in ('bin', 'hostbin', 'failbin'):
            self.command(d + '/sleep', SLEEP % at)
            self.command(d + '/date', DATE % at)
        self.command('failbin/daemon', FAILCMD)
        for name in ('systemctl', 'systemd-run', 'nsenter'):
            self.command('rockybin/' + name, SYSTEMD)
        self.command('rockybin/journalctl', JOURNALCTL)
        self.command('rockybin/python3', PYTHON % at)
        self.env.update(PYTHONPATH=str(self.t / 'clock'), CANARY_POLL_S='3', CANARY_ADMIT_S='900', CANARY_BOOT_S='300', CANARY_LOOK_S='5')
        self.addCleanup(self.all_ends)
        self.before = self.hosts_now()

    def all_ends(self):
        """What was started here ends: the workload's process and the watcher's lines."""
        try:
            cs.os.kill(int((self.t / 'unit').read_text()), 9)
        except (OSError, ValueError):
            pass
        lock = self.f3(RUNDIR + '/watcher/lock')
        if lock.is_dir():
            lock.rmdir()

    def wait(self, seconds):
        """So long nothing happens but what runs by itself."""
        cs.subprocess.run([str(self.t / 'bin/sleep'), str(seconds)], env=self.env, check=True)

    def until_unload(self):
        self.prepared()
        self.ok('smoke')
        self.ok('watch')
        self.ok('load')
        for f in ev.PLANNED:
            self.wait(910)
            self.act('look')
            p = self.act('fail', f, '--apply')
            self.assertEqual((p.returncode, p.last[:len('RESULT PASS fail Fn ' + RUN)]), (0, 'RESULT PASS fail %s %s' % (f, RUN)), p.stdout + p.stderr)
        p = self.act('unload', '--apply')
        if p.returncode == 2:
            self.wait(int(re.search(r'are over in (\d+) s', p.stderr)[1]) + 1)

    def verdict(self, want):
        p = self.act('verdict', '--apply')
        self.assertEqual(p.last[:len('RESULT VERDICT ' + want)], 'RESULT VERDICT ' + want, p.stdout + p.stderr)
        self.assertEqual((p.returncode, p.steps), (0 if want == 'PASS' else 1, []))
        with cs.subprocess.Popen(['python3', '-B', str(cs.HERE / 'canary_eval.py'), 'evaluate', str(self.e / 'evidence')], stdout=cs.subprocess.PIPE, text=True) as q:
            self.assertEqual(q.stdout.read().splitlines()[-1], 'RESULT ' + want)  # a stranger's look at the same files
        return p


class Pass(Whole):
    def test_from_prepare_to_pass(self):
        self.until_unload()
        self.ok('unload')
        self.ok('unwatch')
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)
        self.assertFalse(self.f3(RUNDIR).exists())
        ds, files, state = self.hosts_now()
        self.assertEqual(ds, self.before[0])
        self.assertEqual(state, self.before[2])
        self.verdict('PASS')


class Lost(Whole):
    def test_a_lost_write_is_fail(self):
        """An acknowledged entry is not on the volume any more. Everything else is as in the good run."""
        self.until_unload()
        names = sorted(f for f in (self.t / 'volume/canary').rglob('*') if f.is_file())
        self.assertTrue(names)
        names[len(names) // 2].unlink()
        p = self.act('unload', '--apply')
        self.assertEqual((p.returncode, p.last[:20]), (1, 'RESULT FAILED unload'), p.stdout + p.stderr)
        self.ok('unwatch')
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT KEPT cleanup'), p.stdout + p.stderr)
        self.assertTrue(self.f3(ls.VOL).is_dir())
        self.assertIn('zroot/hfs-canary/' + RUN, self.hosts_now()[0])
        self.verdict('FAIL')


if __name__ == '__main__':
    unittest.main()
