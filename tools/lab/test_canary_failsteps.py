"""The planned failures F1 to F3 of the first canary (task wk5, CN8): canary-window.sh fail.
docs/design/Canary-plan/07-failures.md.

No host. The driver is real and so is canary-fail.sh, which runs behind the played ssh on a
played ifconfig, jls and daemon(8), with its seconds shortened; the guard is a real process that
outlives the driver. Played: nfs7-serve.sh, canary-watch.sh, nfs7-client.sh, canary-load.sh
(test_canary_load.py runs that one), and vms.sh's text on f3. Nothing assumes the order of a
directory's list, root's rights, small PIDs or dash:

    python3 -B -m unittest discover -s tools/lab -p test_canary_failsteps.py -v
"""
import json
import re
import signal
import subprocess
import time
import unittest

import canary_eval as ev
import test_canary_eval as te
import test_canary_steps as cs
import test_canary_watchsteps as ws
from test_canary_steps import HERE, RUN

RUNDIR, VOL = ws.RUNDIR, ws.VOL
OUT = RUNDIR + '/failures'
PACE = 300

PLAYS = r'''
HS = T + '/hoststate/'
def rocky_model(**change):
    m = json.load(open(HS + 'rocky/load.json'))
    if change:
        m.update(change)
        open(HS + 'rocky/load.json.new', 'w').write(json.dumps(m))
        os.replace(HS + 'rocky/load.json.new', HS + 'rocky/load.json')
    return m

def serves_now():
    v = '%s/f3root/var/tmp/hfs-nfs7-%s/canary/' % (T, run)
    return os.path.exists(v + 'alive') and not os.path.exists(v + 'failed') and open(HS + 'f3/link').read() == 'UP'

def load():
    m, w = rocky_model(), rundir + '/workload'
    now = int(time.time()) + m.get('clock', 0)
    if words[0] == 'status':
        if m['unit'] == 'active' and m['mounted'] and m['hurt'] and serves_now() and not m.get('stuck'):
            m = rocky_model(hurt=False, n=m['n'] + 1, intent_at=now, ended_at=now, errors=m['errors'] + m.get('will_err', 0))
        print('UNIT %s\nLIVES %d\nLOG yes\nINTENT %d %d\nENDED %d %d\nOPEN %s\nERRORS %d\nSTARTS %d\nNOW %d\nLOAD END' % (
            m['unit'], m['lives'], m['n'], m['intent_at'], m['n'] - (m['open'] == 'yes'), m['ended_at'], m['open'], m['errors'], m['lives'], now))
    elif words[0] == 'check':
        v = m['check'].pop(0) if len(m['check']) > 1 else m['check'][0]
        rocky_model(check=m['check'])
        print('PROGRESS check 1 x ok 0.1\nRESULT ' + json.dumps({'workload': 'check', 'verdict': v}, sort_keys=True))
        sys.exit({'pass': 0, 'fail': 1}.get(v, 3))
    elif words[0] == 'stop':
        rocky_model(unit='inactive')
        print('PASS stop: it ended')
    elif words[0] == 'kernlog':
        print('LEFT OUT 0 other lines\nEND')
    elif words[0] == 'start':
        if m['unit'] != 'inactive' or not m['mounted'] or '--resume' not in words:
            sys.exit(print('REFUSED start') or 2)
        open('%s/paced-%02d.out' % (w, m['lives'] + 1), 'w').write('START\n')
        rocky_model(unit='active', lives=m['lives'] + 1, hurt=True)
        print('PASS start: lifetime %d' % (m['lives'] + 1))

def client():
    m = rocky_model()
    if words[0] == 'status':
        return print('HOLDER %s%s' % ('4190001' if m['holder'] else 'none', '\nMOUNT /mnt-a' if m['mounted'] else ''))
    if words[0] == 'superblock':
        sys.exit(print('NFSFS ALIVE after 60 s') or 3 if m['mounted'] or m.get('superblock') else print('NFSFS GONE after 0 s'))
    if words[0] == 'ns-up':
        rocky_model(holder=True)
        return print('PASS ns-up')
    if words[0] == 'mount':
        if not m['holder'] or not serves_now():
            sys.exit(print('FAIL mount') or 1)
        rocky_model(mounted=True)
        return print('PASS mount a')
    if words[0] == 'umount':
        if m['mounted'] and (m.get('pinned') or not os.path.exists('%s/f3root/var/tmp/hfs-nfs7-%s/canary/alive' % (T, run))):  # refuse-all answers too
            sys.exit(print('PINNED') or 3)
        rocky_model(mounted=False)
        return print('PASS umount a')
    if m['mounted']:
        sys.exit(print('REFUSED mounted') or 2)
    rocky_model(holder=False)
    print('PASS ns-down' if m['holder'] else 'no live holder')

def kill9():
    guard = subprocess.run(['sh', '-s'], input=text.split('\n', 1)[0] + '\n', text=True)
    if guard.returncode:
        sys.exit(guard.returncode)
    vol = rundir + '/canary'
    if not os.path.exists(vol + '/alive'):
        sys.exit(print('REFUSED no live nfs-serve to kill') or 2)
    lives = len([d for d in os.listdir(vol) if d.startswith('life-')])
    os.unlink(vol + '/alive')  # its dead-man goes on
    for l in list(state('ps')):
        if ' nfs-serve --config ' in l:
            state('ps', drop=l)
    rocky_model(hurt=True)
    print('KILLED pid=419910 life=%d status=%s' % (lives, open(HS + 'f3/kill-status').read()))

def fail_tool():
    """The real canary-fail.sh, with short seconds, on the played commands."""
    t = text.replace('\nROOT=\n', '\nROOT=%s\n' % root, 1)
    p = subprocess.run(['sh', '-s', '--', *words], input=t, text=True, env={'PATH': T + '/failbin:/usr/bin:/bin', 'T': T, 'LC_ALL': 'C', 'RUN': run})
    if words[0] == 'cut' and p.returncode == 0:
        rocky_model(hurt=True)
    sys.exit(p.returncode)

def vms():
    what, f = words[0].strip("'"), T + '/answers/f3'
    t = open(f).read()
    if what == 'stop-rocky':
        open(HS + 'f3/running', 'w').write(t)
        if rocky_model()['mounted']:
            open(HS + 'f3/STOPPED-WITH-A-MOUNT', 'w').close()
        if rocky_model().get('no_stop'):
            sys.exit(print('Rocky still runs; not forced') or 1)
        t = re.sub(r'Running \(\d+\)', 'Stopped', t).replace('== vmm\nrocky\n', '== vmm\n').replace('38514 5960860 bhyve: rocky (bhyve)\n', '')
        t = t.replace('== age\n38514 3600\n', '== age\n')
        t = re.sub(r'v_free_count: \d+', 'v_free_count: %s' % open(HS + 'f3/free-after').read(), t)
        open(f, 'w').write(t)
        rocky_model(unit='inactive', holder=False, mounted=False)
        return print('rocky stopped')
    assert what == 'start-rocky', what
    if 'rocky      default    uefi       4    12G     127.0.0.1:5900  Yes [1]  Stopped' not in t:
        sys.exit(print('rocky is not stopped') or 1)
    open(f, 'w').write(open(HS + 'f3/running').read())
    b = root.replace('f3root', 'rockyroot') + '/proc/sys/kernel/random/boot_id'
    n = int(open(b).read().split('-')[1]) + 1
    open(b, 'w').write('boot-%d\n' % n)
    print('Starting rocky')
'''
HOSTS = ws.HOSTS.replace('import fcntl, os,', 'import fcntl, json, os,', 1)
HOSTS = HOSTS.replace('def own_text():', PLAYS.lstrip('\n') + '\ndef own_text():', 1)
HOSTS = HOSTS.replace("if own:\n    key, play =", r'''if host == 'f3' and cmd == 'doas -n zrepl status --mode dump':
    key, play = 'zrepl', lambda: print('idle')
elif host == 'f3' and words and words[0] in ("'stop-rocky'", "'start-rocky'"):
    key, play = words[0].strip("'"), vms
elif host == 'f3' and words and words[0] == 'kill9':
    key, play = 'kill9', kill9
elif host == 'f3' and words and '# canary-fail.sh' in head:
    key, play = 'fail-' + words[0] + ('' if '--apply' in words or words[0] in ('now', 'link') else '-dry'), fail_tool
elif host == 'rocky' and words and '# canary-load.sh' in head:
    key, play = 'load-' + words[0], load
elif host == 'rocky' and words and '# nfs7-client.sh' in head and words[0] != 'left':
    key, play = 'c-' + words[0], client
elif host == 'rocky' and words and words[0] == 'boot-check':
    key, play = 'boot-check', lambda: print('PASS boot-check')
elif host == 'rocky' and words and words[0] == 'pin-check' and rocky_model()['mounted']:
    key, play = 'pin-check', lambda: sys.exit(print('RESULT PINNED: Rocky must not be stopped') or 3)
elif own:
    key, play =''', 1)
HOSTS = HOSTS.replace("print('ALIVE yes PID 419910\\nRSS 20000'", "print('ALIVE yes PID %d\\nRSS 20000' % (419909 + lives)")  # each lifetime has its PID
assert '419909' in HOSTS
assert 'fail_tool' in HOSTS and "'boot-check'" in HOSTS

# f3's commands for canary-fail.sh. The pair is there as long as the jail is.
FAILCMD = r'''#!/usr/bin/env python3
import os, subprocess, sys
T, name, a = os.environ['T'], os.path.basename(sys.argv[0]), sys.argv[1:]
hs, run = T + '/hoststate/f3/', os.environ['RUN']
jail = 'hfsnfs7' in open(hs + 'jls').read().split()
if name == 'jls':
    path = '%s/f3root/var/tmp/hfs-nfs7-%s' % (T, run)
    sys.exit(0 if jail and not print(open(hs + 'jail-path').read() or path) else 1)
if name == 'daemon':
    if os.path.exists(hs + 'no-daemon'):
        sys.exit(1)
    text = open(a[2]).read().replace('\nROOT=\n', '\nROOT=%s/f3root\n' % T, 1)
    for k, v in (('ARM_S=60', 'ARM_S=4'), ('CUT_S=60', 'CUT_S=' + open(hs + 'cut-s').read()), ('SETTLE_S=30', 'SETTLE_S=2')):
        assert '\n%s\n' % k in text
        text = text.replace('\n%s\n' % k, '\n%s\n' % v)
    os.makedirs(T + '/guard/bin', exist_ok=True)
    open(T + '/guard/bin/canary-fail.sh', 'w').write(text)
    n = open(os.devnull, 'r+')
    subprocess.Popen(['/bin/sh', T + '/guard/bin/canary-fail.sh', *a[3:]], stdin=n, stdout=n, stderr=n, start_new_session=True)
    sys.exit(0)
if a[0] == 'vm-hfsnfs':
    print('vm-hfsnfs: flags=1008843<UP,BROADCAST> metric 0 mtu 1500\n\tmember: ' + open(hs + 'member').read() + ' flags=143<LEARNING>')
    sys.exit(0)
assert a[0] == 'hfsnfs7h', a  # no other interface is ever named
if not jail:
    sys.exit(print('ifconfig: interface hfsnfs7h does not exist', file=sys.stderr) or 1)
if a[1:]:
    assert a[1:] in (['up'], ['down']), a
    if a[1] == 'up' and os.path.exists(hs + 'stays-down'):
        sys.exit(1)
    open(hs + 'link', 'w').write(a[1].upper())
    open(hs + 'link.log', 'a').write(a[1] + '\n')
else:
    print('hfsnfs7h: flags=1008%s<%sBROADCAST,RUNNING> metric 0 mtu 1500' % (('943', 'UP,') if open(hs + 'link').read() == 'UP' else ('942', '')))
'''
ROCKYCMD = r'''#!/usr/bin/env python3
import os, sys
T, name = os.environ['T'], os.path.basename(sys.argv[0])
if name == 'uname':
    print(open(T + '/hoststate/rocky/kernel').read().strip())
elif name == 'who':
    sys.stdout.write(open(T + '/hoststate/rocky/who').read())
elif sys.argv[1] == 'is-system-running':
    print('running')
else:
    os.execv(T + '/hostbin/systemctl-state', ['systemctl', *sys.argv[1:]])
'''
CHANGING = ws.CHANGING | {'kill9', 'fail-began', 'fail-arm', 'fail-cut', 'fail-up', 'fail-disarm', 'fail-record', 'load-stop', 'load-start', 'c-umount', 'c-ns-down',
                          'c-ns-up', 'c-mount', 'stop-rocky', 'start-rocky', 'release'}
F1 = ['fail-began', 'kill9', 'start', 'fail-record']
F2 = ['fail-arm', 'fail-cut', 'fail-record']
F3 = ['fail-began', 'load-stop', 'c-umount', 'c-ns-down', 'watch-stop', 'heartbeat', 'stop', 'release', 'stop-rocky', 'start-rocky', 'prep-net', 'start', 'heartbeat',
      'watch-start', 'c-ns-up', 'c-mount', 'load-start', 'fail-record']


def setUpModule():
    ws.setUpModule()


class Rig(ws.Rig):
    CUT_S = 3

    def setUp(self):
        super().setUp()
        # The recorded f3 also has iom1 to iom3, stopped: they are not the lab's, and F3 is refused there (D80,
        # test_wk5_review_1). The host of these tests has the lab's VMs only.
        f3 = self.t / 'answers/f3'
        text, n = re.subn(r'(?m)^iom[1-3] .* Stopped *\n', '', f3.read_text())
        self.assertEqual(n, 3)
        f3.write_text(text)
        (self.t / 'bin/ssh').write_text(HOSTS)
        (self.t / 'failbin').mkdir()
        for name in ('ifconfig', 'jls', 'daemon'):
            self.command('failbin/' + name, FAILCMD)
        (self.t / 'hostbin/systemctl').rename(self.t / 'hostbin/systemctl-state')
        self.command('hostbin/systemctl-state', cs.HOSTCMD.replace('os.path.basename(sys.argv[0])', "'systemctl'"))
        for name in ('uname', 'who', 'systemctl'):
            self.command('hostbin/' + name, ROCKYCMD)
        for f, text in {'f3/link': 'UP', 'f3/member': 'hfsnfs7h', 'f3/jail-path': '', 'f3/cut-s': str(self.CUT_S), 'f3/kill-status': '137', 'f3/free-after': '1600000',
                        'rocky/kernel': '6.12.0-1\n', 'rocky/who': ''}.items():
            (self.t / 'hoststate' / f).write_text(text)
        boot = self.t / 'rockyroot/proc/sys/kernel/random'
        boot.mkdir(parents=True)
        (boot / 'boot_id').write_text('boot-1\n')
        self.model(new=True)
        self.env.update(CANARY_POLL_S='1', CANARY_ADMIT_S='3', CANARY_BOOT_S='5', MEM_RETRY='1')
        if self.CUT_S < 55:  # the plan's 60 s are cut for real in Slow; the copy that plan takes gets the short limits
            f = self.repo / 'tools/lab/canary-failsteps.sh'
            text = f.read_text()
            for a, b in (('\nLINK_DOWN_S=55 ', '\nLINK_DOWN_S=1 '), ('\nLINK_UP_S=90 ', '\nLINK_UP_S=9 '), ('\nSHORT_S=300 ', '\nSHORT_S=8 ')):
                self.assertIn(a, text)
                text = text.replace(a, b)
            f.write_text(text)
            for f in ('plan.json', 'plan.sha256'):
                (self.e / f).unlink()
            cs.shutil.rmtree(self.e / 'reviewed')
            self.plan()
        self.addCleanup(self.no_guard)
        self.running()

    def command(self, name, text):
        (self.t / name).write_text(text)
        (self.t / name).chmod(0o755)

    def model(self, new=False, **change):
        f = self.t / 'hoststate/rocky/load.json'
        m = {'unit': 'active', 'lives': 1, 'n': 7, 'intent_at': 0, 'ended_at': 0, 'open': 'no', 'errors': 0, 'check': ['pass'], 'hurt': False,
             'holder': True, 'mounted': False} if new else json.loads(f.read_text())
        m.update(change)
        f.write_text(json.dumps(m))
        return m

    def due(self, seconds=45):
        """The next round is due so many seconds from now."""
        at = int(time.time()) + seconds - PACE
        self.model(intent_at=at, ended_at=at + 2)

    def running(self):
        """The canary watches, and the workload runs on its mount, as the driver's later steps start them."""
        self.watched()
        r = self.t / 'rockyroot' / RUNDIR
        (r / 'workload').mkdir()
        (r / 'mnt-a').mkdir()
        for name in ('client.journal', 'client.log', 'holder.pid', 'holder.log', 'workload/acks.log', 'workload/acks.log.run', 'workload/paced-01.out'):
            (r / name).write_text(name + '\n')
        (r / 'workload/acks.log.lock').write_text('')
        self.model(mounted=True)
        self.due()
        self.save('running')

    def act(self, *args, **kw):
        p = super().act(*args, **kw)
        p.changing = [s[0] for s in p.steps if s[0] in CHANGING]
        return p

    def guards(self):
        out = subprocess.run(['ps', '-ax', '-ww', '-o', 'pid=', '-o', 'args='], text=True, capture_output=True, check=True).stdout
        return [int(l.split()[0]) for l in out.splitlines() if str(self.t) + '/guard/bin/canary-fail.sh guard' in l]

    def no_guard(self):
        for pid in self.guards():
            try:
                cs.os.kill(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass

    def guard_ends(self):
        for _ in range(300):
            if not self.guards():
                return
            time.sleep(0.1)
        self.fail('the guard does not end')

    def back(self, name):
        self.guard_ends()
        super().back(name)
        self.due()

    def link(self):
        return (self.t / 'hoststate/f3/link').read_text()

    def record(self, f, ok=True):
        r = json.loads(self.f3(OUT + '/%s.json' % f).read_text())
        self.assertEqual((sorted(r), r['run'], r['failure'], r['ok']), (['began', 'ended', 'facts', 'failure', 'ok', 'run'], RUN, f, ok))
        return r

    def passed(self, f):
        p = self.act('fail', f, '--apply')
        self.assertEqual((p.returncode, p.last[:len('RESULT PASS fail Fn ' + RUN)]), (0, 'RESULT PASS fail %s %s' % (f, RUN)), p.stdout + p.stderr)
        self.assertEqual((self.e / ('failures/%s.json' % f)).read_bytes(), self.f3(OUT + '/%s.json' % f).read_bytes())
        self.assertRegex((self.e / ('failures/%s-check.out' % f)).read_text().splitlines()[-1], '^RESULT ')
        self.assertEqual(self.serving(), (True, True))
        self.assertEqual((self.model()['unit'], self.model()['mounted'], self.link()), ('active', True, 'UP'))
        r = self.record(f)
        for key, (kind, rule) in ev.FACTS[f].items():
            if key == 'link_down_seconds' and self.CUT_S < 55:
                rule = lambda v: self.CUT_S <= v <= 9
            self.assertTrue(type(r['facts'].get(key)) is kind and rule(r['facts'][key]), (key, r))
        self.assertEqual(sorted(r['facts']), sorted(ev.FACTS[f]))
        return p

    def aged(self, f, seconds=1000):
        """The failure F passed SECONDS earlier than it did."""
        def old(text):
            return time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(ev.seconds(text, 'x') - seconds))
        j = self.e / 'failures' / (f + '.json')
        r = json.loads(j.read_text())
        j.write_text(json.dumps(dict(r, began=old(r['began']), ended=old(r['ended']))))
        g = self.e / 'journal'
        g.write_text(re.sub(r'(?m)^(\S+)( result %s rc=0)$' % f, lambda m: old(m[1]) + m[2], g.read_text()))
        self.due()

    def after(self, *failures):
        for f in failures:
            self.passed(f)
            self.aged(f)

    def as_passed(self, *failures):
        """The journal and the records as after these failures, without making them."""
        (self.e / 'failures').mkdir(exist_ok=True)
        at = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(time.time() - 1000))
        for f in failures:
            with open(self.e / 'journal', 'a') as g:
                g.write('%s intent %s\n%s result %s rc=0\n' % (at, f, at, f))
            (self.e / ('failures/%s.json' % f)).write_text(json.dumps({'run': RUN, 'failure': f, 'ok': True, 'began': at, 'ended': at, 'facts': {}}))

    def refused(self, f, why, code=1):
        """Nothing is begun: no changing call, the journal as it was."""
        j = self.journal()
        p = self.act('fail', f, '--apply')
        self.assertEqual((p.returncode, p.changing, self.journal()), (code, [], j), p.stdout + p.stderr)
        self.assertRegex(p.stdout + p.stderr, why)
        return p

    def over(self, f):
        """After a failure that did not pass no other one is made, and cleanup ends the canary."""
        for g in ('F1', 'F2', 'F3'):
            if g == 'F3' == f:
                continue
            p = self.act('fail', g, '--apply')
            self.assertEqual((p.returncode, p.steps), (2, []), p.stdout + p.stderr)
            self.assertIn('is open or did not pass', p.stderr)
        self.ended()

    def ended(self):
        self.guard_ends()
        if self.model()['mounted'] and not self.f3(VOL + '/alive').exists():
            # Nobody answers the hard mount yet: cleanup stops and says so. Then 120 s are over, and the dead-man's refuse-all answers.
            p = self.act('cleanup', '--apply')
            self.assertEqual((p.returncode, p.last[:19], self.model()['mounted']), (3, 'RESULT STOP cleanup', True), p.stdout + p.stderr)
            self.assertIn('refuse-all', p.last)
            self.assertTrue(self.f3(VOL + '/deadman').exists())
            for f in ('alive', 'failed'):
                self.f3(VOL + '/' + f).write_text('')
        self.kept()
        m = self.model()
        for f in ev.PLANNED:  # what f3 recorded is in the evidence, also when its way home was cut
            self.assertEqual((self.e / ('failures/%s.json' % f)).exists() or not self.f3(OUT + '/%s.json' % f).exists(), True, f)
        self.assertEqual((m['unit'], m['mounted'], m['holder']), ('inactive', False, False))
        self.assertFalse((self.t / 'rockyroot' / RUNDIR).exists())
        self.assertEqual((self.e / 'workload/acks.log').read_text(), 'workload/acks.log\n')
        self.assertFalse((self.t / 'hoststate/f3/STOPPED-WITH-A-MOUNT').exists())


class Good(Rig):
    def test_the_three_in_their_order_then_cleanup(self):
        end = self.f3(ws.W + '/end').read_text()  # F3's new watcher keeps the end time of the first
        p = self.passed('F1')
        self.assertEqual(p.changing, F1)
        self.assertTrue(all(s[1] == 'held' for s in p.steps))
        self.assertEqual(self.record('F1')['facts']['daemon_status'], 137)
        self.refused('F2', r'NOT TRUE 900 s of good watching since F1 ended')
        self.aged('F1')
        p = self.passed('F2')
        self.assertEqual(p.changing, F2)
        self.assertEqual((self.t / 'hoststate/f3/link.log').read_text(), 'down\nup\n')
        self.aged('F2')
        self.guard_ends()
        p = self.passed('F3')
        self.assertEqual(p.changing, F3)
        self.assertEqual([l for l in self.journal() if 'rocky-st' in l],
                         ['intent rocky-stopped', 'result rocky-stopped rc=0', 'intent rocky-started', 'result rocky-started rc=0'])
        self.assertEqual(self.f3(ws.W + '/end').read_text(), end)
        for f in ('F1', 'F2', 'F3'):
            p = self.act('fail', f, '--apply')
            self.assertEqual((p.returncode, p.steps), (2, []))
            self.assertIn('passed already: each failure is made once', p.stderr)
        self.ended()

    def test_a_ps_without_an_answer_is_asked_again(self):
        """Every second status says ALIVE unknown, as while the watcher asks ps the same: F1 passes all the same."""
        ssh = (self.t / 'bin/ssh').read_text()
        old = "        print('ALIVE yes PID "
        self.assertEqual(ssh.count(old), 1)
        line = next(l for l in ssh.splitlines(True) if l.startswith(old))
        (self.t / 'bin/ssh').write_text(ssh.replace(line, """        turn = T + '/asked'
        n = int(open(turn).read()) + 1 if os.path.exists(turn) else 1
        open(turn, 'w').write(str(n))
        if n % 2:
            print('ALIVE unknown (no reading)\\nRSS -')
        else:
    """ + line))
        self.passed('F1')

    def test_a_dry_run_reads_and_changes_nothing(self):
        for f in ('F1', 'F2', 'F3'):
            with self.subTest(f):
                self.back('running')
                self.as_passed(*('F1', 'F2')[:int(f[1]) - 1])
                now, j = self.hosts_now(), self.journal()
                p = self.act('fail', f)
                self.assertEqual((p.returncode, p.last, p.changing), (3, 'RESULT DRY RUN fail %s: nothing was changed' % f, []), p.stdout + p.stderr)
                self.assertEqual((self.hosts_now(), self.journal(), self.link()), (now, j, 'UP'))
                self.model(errors=1)
                p = self.act('fail', f)
                self.assertEqual((p.returncode, p.changing), (1, []))

    def test_the_words(self):
        for args in ((), ('F4', '--apply'), ('F1', 'F2'), ('f1',)):
            self.assertEqual(self.act('fail', *args).returncode, 2, args)
        self.assertEqual(self.act('look', 'F1').returncode, 2)


class Refusals(Rig):
    def test_what_every_failure_wants(self):
        hs = self.t / 'hoststate'
        for name, change, why in (
                ('the watcher does not run', lambda: self.status(WATCHER='no', GUARD='the dead-man only: the watcher does not run'), 'NOT TRUE look is GOOD'),
                ('no heartbeat', lambda: self.status(HEARTBEAT="120 s old; the dead-man's time is 120 s"), 'NOT TRUE look is GOOD'),
                ('the status is not read', lambda: (hs / 'f3/watch-status').write_text('FAILED ps\n'), 'NOT TRUE look is GOOD'),
                ('it only reads', lambda: self.status(READONLY='2026-12-25T10:00:00Z history 13107'), 'NOT TRUE the workload may write'),
                ('no workload', lambda: self.model(unit='inactive'), 'NOT TRUE the workload runs'),
                ('an error', lambda: self.model(errors=2), 'NOT TRUE the workload\'s log has no error: 2'),
                ('Rocky\'s clock', lambda: self.model(clock=-9), 'NOT TRUE Rocky\'s clock is within 3 s of this machine\'s: it is [89] s off'),
                ('no round yet', lambda: self.model(n=0), 'NOT TRUE the workload completed a round')):
            with self.subTest(name):
                self.back('running')
                change()
                self.refused('F1', why)

    def test_the_order_and_the_open_one(self):
        for f, before in (('F2', 'F1'), ('F3', 'F1')):
            self.refused(f, '%s comes after %s, which was not made yet' % (f, before), 2)
        with open(self.e / 'journal', 'a') as g:
            g.write('2026-12-25T10:00:00Z intent F1\n')
        for f in ('F1', 'F2', 'F3'):
            self.refused(f, 'F1 is open or did not pass', 2)
        self.back('running')
        self.as_passed('F1')
        self.model(mounted=False)  # unwatch refuses with a mount
        self.assertEqual(self.act('unwatch', '--apply').returncode, 0)
        self.refused('F2', "this canary's end has begun", 2)

    def test_the_time_before_the_watchers_end(self):
        g = self.e / 'journal'
        for f, left in (('F1', 600), ('F3', 2690)):
            self.back('running')
            self.as_passed(*('F1', 'F2')[:int(f[1]) - 1])
            g.write_text(re.sub(r'watching end=\d+', 'watching end=%d' % (time.time() + left), g.read_text()))
            self.refused(f, r'NOT TRUE \d+ s are left before the watcher ends the volume')

    def test_d45_the_time_before_a_round(self):
        """It waits for the last 60 s before a round is due, and f3 refuses a call that comes after them."""
        self.due(66)
        t = time.time()
        p = self.passed('F1')
        self.assertIn('waiting 8 s (D45)', re.sub(r'waiting [5-9] s', 'waiting 8 s', p.stdout))
        self.assertGreaterEqual(time.time() - t, 5)
        for f, key in (('F1', 'fail-began'), ('F2', 'fail-cut')):  # ssh holds the call up
            self.back('running')
            self.as_passed(*('F1',)[:int(f[1]) - 1])
            ssh = self.t / 'bin/ssh'
            ssh.write_text(HOSTS.replace('if k != key or', "if key == %r:\n    time.sleep(12)\nif k != key or" % key))
            self.due(23)
            p = self.act('fail', f, '--apply', CANARY_POLL_S='1')
            ssh.write_text(HOSTS)
            self.assertEqual((p.returncode, 'kill9' in p.changing, self.link()), (1, False, 'UP'), p.stdout + p.stderr)
            self.assertFalse((self.t / 'hoststate/f3/link.log').exists())
            self.assertFalse(self.f3(OUT + '/%s.json' % f).exists())

    def test_f3_refuses_before_anything_is_touched(self):
        hs = self.t / 'hoststate'
        for name, change, why in (
                ('memory', lambda: self.change('f3', 'v_inactive_count: 1256437', 'v_inactive_count: 256437'), 'NOT TRUE Rocky could be started again'),
                ('swap', lambda: self.change('f3', cs.base.SWAP_NONE, '/dev/ada0p3       2097152     4096  2093056     0%'), 'NOT TRUE Rocky could be started again'),
                ('a guest', lambda: self.change('f3', 'hfs-test0  hfslab     bhyveload  2    2G      -               No       Stopped',
                                                'hfs-test0  hfslab     bhyveload  2    2G      -               No       Running (9)'), 'NOT TRUE only Rocky runs'),
                ('a login', lambda: (hs / 'rocky/who').write_text('someone pts/0\n'), 'NOT TRUE nobody is logged in'),
                ('iormesh', lambda: self.answer('rocky-iormesh', 'iormesh-check: 3 programs\n', 1), 'NOT TRUE iormesh is clean')):
            with self.subTest(name):
                self.back('running')
                self.as_passed('F1', 'F2')
                change()
                self.refused('F3', why)
                self.assertEqual((self.serving(), self.model()['mounted']), ((True, True), True))
                self.good('f3')
                self.good('rocky-iormesh')

    def test_a_pin_keeps_rocky_running(self):
        for name, change in (('the mount stays', dict(pinned=True)), ('the kernel holds the export', dict(superblock=True))):
            with self.subTest(name):
                self.back('running')
                self.as_passed('F1', 'F2')
                self.model(**change)
                p = self.act('fail', 'F3', '--apply')
                self.assertNotEqual(p.returncode, 0)
                self.assertRegex(p.last, '^RESULT FAILED fail F3')
                self.assertFalse({'stop-rocky', 'watch-stop', 'stop', 'release'} & set(p.changing), p.changing)
                self.assertEqual(self.serving(), (True, True))
                self.record('F3', ok=False)
                self.model(pinned=False, superblock=False)
                self.over('F3')


class Bad(Rig):
    """A failure that was not survived: its record says so, nothing more is made."""

    def failed(self, f, why, ok=False, **env):
        p = self.act('fail', f, '--apply', **env)
        self.assertEqual((p.returncode, p.last[:len('RESULT FAILED fail F1')]), (1, 'RESULT FAILED fail ' + f), p.stdout + p.stderr)
        self.assertRegex(p.stdout, why)
        self.assertRegex(p.last, 'The one command: .*cleanup --run')
        r = self.record(f, ok)
        self.assertEqual((self.e / ('failures/%s.json' % f)).read_bytes(), self.f3(OUT + '/%s.json' % f).read_bytes())
        return r

    def test_f1(self):
        self.model(will_err=1)
        self.failed('F1', 'the workload got an I/O error')
        self.over('F1')
        for change, why in ((dict(stuck=True), 'no round was acknowledged within 8 s'), (dict(check=['fail']), 'the check of the ledger says fail')):
            self.back('running')
            self.model(**change)
            self.failed('F1', why)
        self.back('running')
        (self.t / 'hoststate/f3/kill-status').write_text('0')
        self.assertEqual(self.failed('F1', 'ended with 0, not 137')['facts']['daemon_status'], 0)
        self.back('running')
        p = self.act('fail', 'F1', '--apply', kill='start 1 fail')
        self.assertEqual((p.returncode, p.changing), (1, ['fail-began', 'kill9', 'start', 'fail-record']))
        self.record('F1', ok=False)
        self.guard_ends()

    def test_a_check_beside_the_workloads_own_is_made_again(self):
        self.model(check=['unknown', 'unknown', 'pass'])
        self.passed('F1')
        self.back('running')
        self.model(check=['unknown'])
        p = self.act('fail', 'F1', '--apply')
        self.assertEqual((p.returncode, p.last[:24]), (4, 'RESULT NOT KNOWN fail F1'), p.stdout)
        self.assertFalse(self.f3(OUT + '/F1.json').exists())

    def test_f2_the_link_stays_down(self):
        self.as_passed('F1')
        stays = self.t / 'hoststate/f3/stays-down'
        stays.write_text('')
        p = self.act('fail', 'F2', '--apply')
        self.assertEqual(p.returncode, 1 if 'RESULT FAILED' in p.last else 4, p.stdout + p.stderr)
        self.assertIn('fail-up', p.changing)
        self.assertEqual((self.link(), len(self.guards())), ('DOWN', 1))  # it goes on trying
        stays.unlink()
        self.guard_ends()
        self.assertEqual(self.link(), 'UP')
        self.over('F2')

    def test_f3_another_kernel(self):
        self.as_passed('F1', 'F2')
        ssh = self.t / 'bin/ssh'
        ssh.write_text(HOSTS.replace("    print('Starting rocky')", "    open(HS + 'rocky/kernel', 'w').write('6.12.0-2\\n')\n    print('Starting rocky')"))
        r = self.failed('F3', 'Rocky came up with another kernel')
        self.assertEqual(r['facts'], {'pin_clear': True, 'same_kernel': False, 'mounted': True})
        ssh.write_text(HOSTS)
        self.over('F3')


class Link(Rig):
    """F2: the way back is f3's own."""

    def test_the_link_comes_back_without_the_driver(self):
        for key, mode in (('fail-cut', 'after'), ('fail-cut', 'lost'), ('fail-cut', 'cut'), ('fail-link', 'before')):
            with self.subTest(key + ' ' + mode):
                self.back('running')
                self.as_passed('F1')
                p = self.act('fail', 'F2', '--apply', kill='%s 1 %s' % (key, mode))
                self.assertNotEqual(p.returncode, 0)
                self.guard_ends()
                self.assertEqual(self.link(), 'UP')
                self.assertFalse(self.f3(OUT + '/F2.json').exists())
                self.over('F2')

    def test_no_cut_without_a_guard(self):
        for name, change in (('daemon(8) fails', lambda: (self.t / 'hoststate/f3/no-daemon').write_text('')),
                             ('the jail is another run\'s', lambda: (self.t / 'hoststate/f3/jail-path').write_text('/var/tmp/hfs-nfs7-canary-20261225-r2')),
                             ('the end is in no bridge', lambda: (self.t / 'hoststate/f3/member').write_text('tap0'))):
            with self.subTest(name):
                self.back('running')
                self.as_passed('F1')
                change()
                p = self.act('fail', 'F2', '--apply')
                self.assertEqual((p.returncode, 'fail-cut' in p.changing, self.link()), (1, False, 'UP'), p.stdout + p.stderr)
                self.assertNotIn('intent F2', self.journal())
                self.assertFalse((self.t / 'hoststate/f3/link.log').exists())

    def test_a_guard_without_a_cut_ends_and_lets_none_begin(self):
        self.as_passed('F1')
        p = self.act('fail', 'F2', '--apply', kill='fail-arm 1 after')
        self.assertEqual(len(self.guards()), 1)
        self.guard_ends()
        self.assertEqual((self.link(), (self.t / 'hoststate/f3/link.log').exists()), ('UP', False))
        self.assertNotIn('intent F2', self.journal())
        self.due()
        self.passed('F2')  # nothing was cut: it may be begun again, with a new guard


class Cuts(Rig):
    """The driver dies, or its call is lost, at every changing call. Then the one command."""
    MODES = ('before', 'after', 'lost')

    def cut(self, f, keys, then):
        self.save('ready')
        for i, key in enumerate(keys):
            nth = keys[:i + 1].count(key)
            for mode in self.MODES:
                with self.subTest('%s %d %s' % (key, nth, mode)):
                    self.back('ready')
                    p = self.act('fail', f, '--apply', kill='%s %d %s' % (key, nth, mode))
                    self.assertNotEqual(p.returncode, 0, p.stdout + p.stderr)
                    self.assertFalse((self.t / 'hoststate/f3/STOPPED-WITH-A-MOUNT').exists())
                    then('%s %s' % (key, mode))

    def test_f1(self):
        self.cut('F1', F1, lambda why: self.over('F1'))

    def test_f2(self):
        self.as_passed('F1')

        def then(why):
            self.guard_ends()
            self.assertEqual(self.link(), 'UP', why)
            self.over('F2') if 'intent F2' in self.journal() else self.ended()
        self.cut('F2', F2, then)

    def test_f3(self):
        self.as_passed('F1', 'F2')

        def then(why):
            debt = [l for l in self.journal() if re.fullmatch(r'(intent|result) rocky-st\w+( rc=0)?', l)]
            if debt and debt[-1] != 'result rocky-started rc=0':
                p = self.act('cleanup', '--apply')
                self.assertEqual((p.returncode, p.changing), (1, []), why)
                self.assertIn('fail F3 --run %s' % RUN, p.last)
                g = self.e / 'journal'  # the stop was asked for more than STOP_LATE seconds ago
                g.write_text(re.sub(r'(?m)^\S+( intent rocky-stopped)$', r'2026-12-25T00:00:00Z\1', g.read_text()))
                p = self.act('fail', 'F3', '--apply')
                self.assertEqual((p.returncode, p.last[:29]), (1, 'RESULT ROCKY IS BACK fail F3 '), '%s\n%s%s' % (why, p.stdout, p.stderr))
                self.assertFalse(set(p.changing) - {'start-rocky'}, p.changing)
                self.assertEqual(self.journal().count('intent F3'), 1)
            self.assertIn('Running', (self.t / 'answers/f3').read_text(), why)
            self.over('F3')
        self.cut('F3', F3, then)

    def test_rocky_stays_down_without_13_gib(self):
        self.as_passed('F1', 'F2')
        free = self.t / 'hoststate/f3/free-after'
        free.write_text('700000')
        p = self.act('fail', 'F3', '--apply')
        self.assertEqual((p.returncode, 'start-rocky' in p.changing, p.last[:21]), (1, False, 'RESULT FAILED fail F3'), p.stdout + p.stderr)
        self.assertIn('was not admitted within 3 s', p.stdout)
        self.assertFalse(self.f3(OUT + '/F3.json').exists())  # the host's memory is not HomelabFS's failure
        p = self.act('fail', 'F3', '--apply')
        self.assertEqual((p.returncode, p.changing), (1, []), p.stdout + p.stderr)
        f = self.t / 'answers/f3'
        f.write_text(f.read_text().replace('v_free_count: 700000', 'v_free_count: 1600000'))
        p = self.act('fail', 'F3', '--apply')
        self.assertEqual((p.returncode, p.changing), (1, ['start-rocky']), p.stdout + p.stderr)
        self.over('F3')


class Slow(Rig):
    CUT_S = 60

    def test_the_plans_sixty_seconds(self):
        self.as_passed('F1')
        self.passed('F2')
        down = self.record('F2')['facts']['link_down_seconds']
        self.assertTrue(60 <= down <= 75, down)


class Evaluated(te.Whole):
    """The evaluator on a good run with the driver's own records and journal lines in it."""
    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        rig = Slow('test_the_plans_sixty_seconds')
        cls.addClassCleanup(rig.doCleanups)
        rig.setUp()
        rig.after('F1', 'F2')
        rig.guard_ends()
        rig.passed('F3')
        cls.records = {f: json.loads(rig.f3(OUT + '/%s.json' % f).read_text()) for f in ev.PLANNED}

    def placed(self):
        """Each record at the time of its step in the played run; its length and its facts as they are."""
        for f, r in self.records.items():
            long = ev.seconds(r['ended'], 'x') - ev.seconds(r['began'], 'x')
            self.assertLessEqual(long, te.FAILURE_TAKES[f])
            self.put('failures/%s.json' % f, json.dumps(dict(r, run=te.RUN, began=te.iso(te.STEP_AT[f]), ended=te.iso(te.STEP_AT[f] + long)), sort_keys=True) + '\n')
        return {f: ev.seconds(r['ended'], 'x') - ev.seconds(r['began'], 'x') for f, r in self.records.items()}

    def not_responding(self, at):
        self.put('client/kernel.log', te.kernel_log(((at, 'nfs: server 172.31.254.1 not responding, still trying'),)))

    def test_it_is_taken_and_excuses_its_own_time_only(self):
        long = self.placed()
        for f in ev.PLANNED:
            for at, good in ((te.STEP_AT[f] - 5, True), (te.STEP_AT[f] - 6, False), (te.STEP_AT[f] + long[f] + 5, True), (te.STEP_AT[f] + long[f] + 6, False)):
                with self.subTest(f, at=at - te.STEP_AT[f]):
                    self.not_responding(at)
                    self.assertEqual(ev.evaluate(self.ev)['parts']['client']['verdict'], ev.PASS if good else ev.FAIL)
        self.assertEqual(ev.evaluate(self.ev)['parts']['failures']['verdict'], ev.PASS)


class Static(unittest.TestCase):
    TOOL = HERE / 'canary-failsteps.sh'

    def code(self, name):
        return '\n'.join(l for l in (HERE / name).read_text().splitlines() if not l.strip().startswith('#'))

    def test_what_the_files_never_hold(self):
        for name in ('canary-failsteps.sh', 'canary-fail.sh', 'canary-load.sh'):
            for word in (r'\bkill -', r'\bpkill\b', r'vm (stop|start|poweroff|destroy|reset)', r'bhyvectl', r'/etc/pf\.conf', r'zrepl (?!status)', r'\bda0\b', r'umount -[fl]',
                         r'reboot', r'shutdown', r'\brm\b', r'zfs (set|destroy|create)', r'sysctl [a-z.]+='):
                self.assertNotRegex(self.code(name), word, name)
        self.assertEqual(set(re.findall(r'ifconfig (\S+) (?:up|down)', self.code('canary-fail.sh'))), {'"$HEND"', '$HEND'})
        self.assertEqual(sorted(set(re.findall(r'\bvms (\S+)', self.code('canary-failsteps.sh')))), ['start-rocky', 'stop-rocky'])

    def test_functions_are_short(self):
        for name in ('canary-failsteps.sh', 'canary-fail.sh', 'canary-load.sh'):
            for m in re.finditer(r'(?ms)^(\w+)\(\) \{\n(.*?)^\}', (HERE / name).read_text()):
                self.assertLess(len(m[2].splitlines()) + 2, 50, name + ' ' + m[1])


if __name__ == '__main__':
    unittest.main()
