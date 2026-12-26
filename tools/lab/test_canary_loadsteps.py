"""The canary's middle and its verdict (CN5): canary-window.sh smoke, load, unload, verdict, and
what cleanup does with a served volume. docs/design/Canary-plan/08-load.md.

No host. The driver, canary_smoke.py, canary_evidence.py and canary_eval.py are real. Played:
nfs7-serve.sh, canary-watch.sh, nfs7-client.sh and canary-load.sh (that one is real in
test_canary_load.py and in test_canary_whole.py, which makes a whole run). Nothing assumes the
order of a directory's list, root's rights, small PIDs, dash or a fast machine:

    python3 -B -m unittest discover -s tools/lab -p test_canary_loadsteps.py -v
"""
import json
import os
import re
import subprocess
import time
import unittest

import canary_evidence
import canary_smoke
import test_canary_eval as te
import test_canary_failsteps as fs
import test_canary_steps as cs
import test_canary_watchsteps as ws
from test_canary_steps import HERE, RUN

RUNDIR, VOL = ws.RUNDIR, ws.VOL
BEFORE = [e['name'] for e in canary_smoke.entries() if e['phase'] == 'before']
AFTER = [e['name'] for e in canary_smoke.entries() if e['phase'] == 'after']

PLAYS = r'''
def iso(at):
    return time.strftime('%Y-%m-%dT%H:%M:%S+0000', time.gmtime(at))

def load():
    m, w = rocky_model(), rundir + '/workload'
    now = int(time.time()) + m.get('clock', 0)
    if words[0] == 'status':
        if m['unit'] == 'active' and m['mounted'] and m['hurt'] and serves_now() and not m.get('stuck'):
            m = rocky_model(hurt=False, n=m['n'] + 1, intent_at=now, ended_at=now, errors=m['errors'] + m.get('will_err', 0))
        print('UNIT %s\nLIVES %d\nLOG yes\nINTENT %d %d\nENDED %d %d\nOPEN %s\nERRORS %d\nSTARTS %d\nNOW %d\nLOAD END' % (
            m['unit'], m['lives'], m['n'], m['intent_at'], m['n'] - (m['open'] == 'yes'), m['ended_at'], m['open'], m['errors'], m['lives'], now))
    elif words[0] == 'check':
        if not m['mounted']:
            sys.exit(print('REFUSED no mount') or 2)
        v = m['check'].pop(0) if len(m['check']) > 1 else m['check'][0]
        rocky_model(check=m['check'])
        print('PROGRESS check 1 x ok 0.1\nRESULT ' + json.dumps({'workload': 'check', 'verdict': v}, sort_keys=True))
        sys.exit({'pass': 0, 'fail': 1}.get(v, 3))
    elif words[0] == 'stop':
        rocky_model(unit='inactive')
        print('PASS stop: it ended')
    elif words[0] == 'start':
        if m['unit'] != 'inactive' or not m['mounted'] or ('--resume' in words) != (m['lives'] > 0):
            sys.exit(print('REFUSED start') or 2)
        os.makedirs(w, exist_ok=True)
        for f in ('acks.log', 'acks.log.run', 'acks.log.lock', 'paced-%02d.out' % (m['lives'] + 1)):
            open('%s/%s' % (w, f), 'a').write('START\n')
        rocky_model(unit='active', lives=m['lives'] + 1, hurt=True, seconds=int(words[words.index('--max-seconds') + 1]))
        print('PASS start: lifetime %d' % (m['lives'] + 1))
    elif words[0] == 'mark':
        k = 'hfs-canary-mark %s %s' % (run, words[words.index('--step') + 1])
        if not [l for l in m['kernel'] if l.endswith(k)]:
            rocky_model(kernel=m['kernel'] + ['%s rocky unknown: %s' % (iso(now), k)])
        print('PASS mark ' + words[words.index('--step') + 1])
    elif words[0] == 'kernlog':
        print('\n'.join(m['kernel'] + ['LEFT OUT 7 other lines', 'END']))
    elif words[0] == 'read-only':
        open(w + '/read-only', 'w').close()
        print('PASS read-only')
    elif words[0] == 'smoke':
        what = words[words.index('--') + 1]
        if sorted(m['mounts']) != ['a', 'b'] or not serves_now():
            sys.exit(print('REFUSED no mount') or 2)
        if what in m['bad']:
            sys.exit(print('PROGRESS %s 1 x ok 0.1\nRESULT {"ok": false, "workload": "%s"}' % (what, what)) or 1)
        more = {'basic': {'sha256': '5f' * 32}, 'verify': {'sha256': words[words.index('--sha256') + 1] if '--sha256' in words else ''}}.get(what, {})
        print('PROGRESS %s 1 x ok 0.1\nRESULT %s' % (what, json.dumps(dict(more, workload={'sqlite-paced': 'sqlite'}.get(what, what), ok=True), sort_keys=True)))

def client():
    m = rocky_model()
    mounts = lambda l: rocky_model(mounts=sorted(l), mounted='a' in l or 'b' in l)
    mnt = words[words.index('--mnt') + 1] if '--mnt' in words else ''
    if words[0] == 'status':
        return print('HOLDER %s%s' % ('4190001' if m['holder'] else 'none', ''.join('\nMOUNT /var/tmp/hfs-nfs7-%s/mnt-%s' % (run, x) for x in m['mounts'])))
    if words[0] == 'superblock':
        sys.exit(print('NFSFS ALIVE after 60 s') or 3 if m['mounts'] or m.get('superblock') else print('NFSFS GONE after 0 s'))
    if words[0] == 'ns-up':
        if m['holder']:
            return print('holder 4190001 already holds the namespace')
        os.makedirs(rundir, exist_ok=True)
        for f in ('client.journal', 'client.log', 'holder.pid', 'holder.log'):
            open(rundir + '/' + f, 'a').write(f + '\n')
        rocky_model(holder=True)
        return print('PASS ns-up')
    if words[0] == 'mount':
        if not m['holder'] or not serves_now() or mnt in m['mounts']:
            sys.exit(print('FAIL mount') or 1)
        os.makedirs(rundir + '/mnt-' + mnt, exist_ok=True)
        mounts(m['mounts'] + [mnt])
        return print('PASS mount ' + mnt)
    if words[0] == 'umount':
        if not m['holder']:
            sys.exit(print('FAIL no live holder (ns-up first)') or 1)  # nfs7-client.sh's need_holder
        if mnt not in m['mounts']:
            return print('mnt-%s is not mounted' % mnt)
        if m.get('pinned') or not os.path.exists('%s/f3root/var/tmp/hfs-nfs7-%s/canary/alive' % (T, run)):  # refuse-all answers too
            sys.exit(print('PINNED') or 3)
        mounts([x for x in m['mounts'] if x != mnt])
        return print('PASS umount ' + mnt)
    if m['mounts']:
        sys.exit(print('REFUSED mounted') or 2)
    rocky_model(holder=False)
    print('PASS ns-down' if m['holder'] else 'no live holder')

'''
A, B = fs.HOSTS.index('def load():'), fs.HOSTS.index('def kill9():')
HOSTS = fs.HOSTS[:A] + PLAYS.lstrip('\n') + fs.HOSTS[B:]
RESTART = r'''    elif words[0] == 'stop' and '--restart' in words:
        if not alive or '--pin' not in words:
            sys.exit(print('REFUSED no live lifetime') or 2)
        os.mkdir('%s/life-%d' % (vol, len([d for d in os.listdir(vol) if d.startswith('life-')]) + 1))
        print('exit status 0\n+ lifetime: in jail hfsnfs7')
'''
assert HOSTS.count("    elif words[0] == 'stop':\n        if '--pin' not in words:") == 1
HOSTS = HOSTS.replace("    elif words[0] == 'stop':\n        if '--pin' not in words:", RESTART + "    elif words[0] == 'stop':\n        if '--pin' not in words:")
HOSTS = HOSTS.replace("holder=False, mounted=False)\n        return print('rocky stopped')", "holder=False, mounted=False, mounts=[], kernel=[])\n        return print('rocky stopped')")
assert 'kernel=[])' in HOSTS
JEXEC = r'''#!/usr/bin/env python3
import os, sys
a, hs = sys.argv[1:], os.environ['T'] + '/hoststate/f3/'
assert a[0] == 'hfsnfs7' and a[2:4] == ['metrics', '--config'] and a[5] == '--textfile', a
# The path as the jail names it: its root is the run's directory, where /var/tmp/hfs-nfs7-RUN is a link. The
# program refuses a path with a link in it (checkPath in internal/daemoncli/config.go).
root, d = os.path.dirname(os.path.dirname(a[4])), a[6]
if d.startswith(os.environ['T']):
    d = d[len(os.environ['T'] + '/f3root'):]
if d.startswith('/var/tmp/hfs-nfs7-'):
    sys.exit('path component is not a real directory: ' + '/'.join(d.split('/')[:4]))
if os.path.exists(hs + 'metrics-fails'):
    sys.exit('metrics of volume v: no answer')
n = int(open(hs + 'use').read())
open(hs + 'use', 'w').write(str(n + int(open(hs + 'use-more').read())))
open(root + d + '/homelabfs-node.prom', 'w').write('homelabfs_history_use{limit="operations",volume="v"} %d\nhomelabfs_history_use{limit="bytes",volume="v"} 1\n' % n)
'''
CHANGING = fs.CHANGING | {'load-smoke', 'load-mark', 'load-read-only'}
SMOKE = (['start', 'heartbeat', 'c-ns-up', 'c-mount', 'c-mount'] + ['load-smoke'] * len(BEFORE) + ['stop'] + ['load-smoke'] * len(AFTER)
         + ['c-umount', 'c-umount', 'c-ns-down', 'stop'])
LOAD = ['load-mark', 'c-ns-up', 'c-mount', 'load-start']
UNLOAD = ['load-mark', 'load-stop', 'c-umount', 'c-mount', 'c-umount', 'c-ns-down']
MODES = ('before', 'after', 'lost', 'fail')


def setUpModule():
    ws.setUpModule()


def points(calls):
    """(KEY, NTH) of each call of the list, without the heartbeats, which come by the clock."""
    seen = {}
    for k in calls:
        seen[k] = seen.get(k, 0) + 1
        if k != 'heartbeat':
            yield k, seen[k]


class Rig(fs.Rig):
    def setUp(self):
        super().setUp()
        (self.t / 'bin/ssh').write_text(HOSTS)

    def running(self):
        """prepare passed; nothing was started."""
        self.command('hostbin/jexec', JEXEC)
        for name, text in (('use', '40'), ('use-more', '600')):
            (self.t / 'hoststate/f3' / name).write_text(text)
        (self.t / 'bin/ssh').write_text(HOSTS)
        self.model(unit='inactive', lives=0, n=0, holder=False, mounted=False, mounts=[], kernel=[], bad=[])
        self.save('planned with its hosts')
        self.prepared()
        self.save('settled')

    def back(self, name):
        cs.Steps.back(self, name)

    def act(self, *args, **kw):
        p = super().act(*args, **kw)
        p.beats = [s[0] for s in p.steps].count('heartbeat')
        p.changing = [s[0] for s in p.steps if s[0] in CHANGING and s[0] != 'heartbeat']
        return p

    def ok(self, action, **kw):
        p = self.act(action, '--apply', **kw)
        want = 'RESULT PASS %s %s' % (action, RUN)
        self.assertEqual((p.returncode, p.last[:len(want)]), (0, want), p.stdout + p.stderr)
        return p

    def steps(self):
        """The evidence's journal, without the times."""
        return [l.split(' ', 1)[1] for l in (self.e / 'steps.journal').read_text().splitlines()]

    def nothing_on_rocky(self):
        m = self.model()
        self.assertEqual((m['unit'], m['mounts'], m['holder']), ('inactive', [], False))
        self.assertFalse((self.t / 'rockyroot' / RUNDIR).exists())

    def closes(self, why=''):
        """cleanup from here: nothing runs, nothing is mounted, the served volume is kept."""
        if self.model()['mounts'] and not self.f3(VOL + '/alive').exists():
            p = self.act('cleanup', '--apply')
            self.assertEqual((p.returncode, p.last[:19]), (3, 'RESULT STOP cleanup'), '%s\n%s' % (why, p.stdout))
            for f in ('alive', 'failed'):  # 120 s are over: the dead-man's refuse-all answers
                self.f3(VOL + '/' + f).write_text('')
        p = self.act('cleanup', '--apply')
        served = self.f3(VOL).exists()
        self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT KEPT cleanup') if served else (0, 'RESULT PASS cleanup'), '%s\n%s%s' % (why, p.stdout, p.stderr))
        self.assertEqual(self.serving(), (False, False), why)
        self.nothing_on_rocky()
        return p

    def hours_ago(self, hours, step='watch'):
        """That step of the evidence's journal began so many hours earlier."""
        f = self.e / 'steps.journal'
        at = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(time.time() - hours * 3600))
        f.write_text(re.sub(r'(?m)^\S+( intent %s)$' % step, at + r'\1', f.read_text()))


class Smoke(Rig):
    def test_the_list_then_watch(self):
        p = self.act('smoke')
        self.assertEqual((p.returncode, p.steps, p.last), (3, [], 'RESULT DRY RUN smoke: nothing was changed'))
        for name in BEFORE + AFTER:
            self.assertIn(' %s at most ' % name, p.stdout)
        p = self.ok('smoke')
        self.assertEqual([c for c in p.changing], [c for c in SMOKE if c != 'heartbeat'])
        self.assertGreater(p.beats, len(BEFORE + AFTER))  # one beside every call of the list
        self.assertTrue(all(s[1] == 'held' for s in p.steps))
        self.assertEqual(self.steps(), ['intent check', 'result check rc=0', 'intent prepare', 'result prepare rc=0', 'intent smoke-before', 'result smoke-before rc=0',
                                        'intent restart', 'result restart rc=0', 'intent smoke-after', 'result smoke-after rc=0'])
        self.assertEqual(json.loads((self.e / 'smoke/use.json').read_text()), {'run': RUN, 'before': 40, 'after': 640})
        v = canary_smoke.evaluate({n: (self.e / ('smoke/%s.out' % n)).read_text() for n in BEFORE + AFTER}, 40, 640)
        self.assertEqual(v['verdict'], 'pass')
        self.assertLessEqual({'smoke/%s.out' % n for n in BEFORE + AFTER} | {'state-before.json'}, set(self.taken()))
        self.assertEqual((self.serving(), self.model()['mounts'], self.model()['holder']), ((False, False), [], False))
        self.assertFalse(self.f3(RUNDIR + '/use').exists())
        self.assertEqual(self.act('smoke', '--apply').returncode, 2)  # once
        p = self.ok('watch')
        self.assertIn('NEXT, within 780 s', p.stdout)
        self.assertEqual(self.steps()[-1], 'intent watch')
        self.closes()

    def test_what_ends_it(self):
        for change, why in (({'bad': ['locks']}, 'STOP smoke-locks'), ({'bad': ['sqlite-check']}, 'STOP smoke-sqlite-check'), ({'use-more': '2001'}, 'verdict is not pass')):
            with self.subTest(why):
                self.back('settled')
                self.model(bad=change.get('bad', []))
                (self.t / 'hoststate/f3/use-more').write_text(change.get('use-more', '600'))
                p = self.act('smoke', '--apply')
                self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT FAILED smoke'), p.stdout + p.stderr)
                self.assertIn(why, p.stdout)
                self.assertEqual((self.serving(), self.model()['mounts']), ((False, False), []))
                self.assertRegex(self.steps()[-1], r'^result smoke-(before|after) rc=[1-9]')
                p = self.act('watch', '--apply')
                self.assertEqual((p.returncode, p.steps), (2, []))
                self.assertIn('no watching begins', p.stderr)
                self.closes()

    def test_the_way_back_undoes_only_what_was_begun(self):
        """Trial 2: the use was not read, nothing was mounted yet, and the umount's refusal stood there as a second STOP."""
        fails = self.t / 'hoststate/f3/metrics-fails'
        fails.write_text('')
        p = self.act('smoke', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT FAILED smoke'), p.stdout + p.stderr)
        self.assertRegex(p.stdout, r"(?m)^the read '\d+-smoke-use-before' .* a command in it failed \(\S+-smoke-use-before\.txt; its stderr \S+\.err: metrics of volume v: no answer\): not known$")
        self.assertNotIn('smoke-umount', p.stdout)
        self.assertEqual([k for k in p.changing if k.startswith('c-')], [])
        self.assertEqual(p.changing[-1], 'stop')
        self.closes()
        fails.unlink()
        # Of two mounts the first failed: the second was never begun.
        self.back('settled')
        p = self.act('smoke', '--apply', kill='c-mount 1 fail')
        self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT FAILED smoke'), p.stdout + p.stderr)
        self.assertEqual([k for k in p.changing if k.startswith('c-')], ['c-ns-up', 'c-mount', 'c-umount', 'c-ns-down'])
        self.closes()

    def test_a_point_that_is_not_true_begins_nothing(self):
        self.change('f3', 'vfs.zfs.arc.max: 1610612736', 'vfs.zfs.arc.max: 0')
        p = self.act('smoke', '--apply')
        self.assertEqual((p.returncode, p.changing), (1, []), p.stdout)
        self.assertRegex(p.stdout, r'ZFS cache has no limit .*sysctl vfs\.zfs\.arc\.max=1610612736')
        self.good('f3')
        self.ok('smoke')

    def test_the_heartbeat_goes_on_while_a_call_hangs(self):
        self.replan('canary-loadsteps.sh', '=$(($1 + SMOKE_OVER_S))', '=6')
        p = self.act('smoke', '--apply', kill='load-smoke 2 hang-before', CANARY_BEAT_S='1')
        self.assertEqual((p.returncode, p.last[:22]), (4, 'RESULT NOT KNOWN smoke'), p.stdout + p.stderr)
        keys = [s[0] for s in p.steps]
        at = [i for i, k in enumerate(keys) if k == 'load-smoke'][1]
        self.assertGreaterEqual(keys[at:].count('heartbeat'), 3, keys)
        self.assertEqual(keys[-1], 'heartbeat')  # nothing is started after it
        self.closes()

    def replan(self, name, old, new):
        f = self.repo / 'tools/lab' / name
        self.assertEqual(f.read_text().count(old), 1)
        f.write_text(f.read_text().replace(old, new))
        self.back('planned with its hosts')
        for n in ('plan.json', 'plan.sha256'):
            (self.e / n).unlink()
        cs.shutil.rmtree(self.e / 'reviewed')
        self.plan()
        self.prepared()


class SmokeCuts(Rig):
    PART = (0, 1)

    def test_a_cut_at_every_call(self):
        for i, (key, nth) in enumerate(points(SMOKE)):
            if i % 4 != self.PART[0]:
                continue
            for mode in MODES:
                with self.subTest(key=key, nth=nth, mode=mode):
                    self.back('settled')
                    p = self.act('smoke', '--apply', kill='%s %d %s' % (key, nth, mode))
                    self.assertEqual(p.returncode, {'lost': 4, 'fail': 1}.get(mode, -9), p.stdout + p.stderr)
                    self.assertEqual(self.act('watch', '--apply').returncode, 2)
                    self.closes('%s %s %s' % (key, nth, mode))


class SmokeCuts1(SmokeCuts):
    PART = (1, 4)


class SmokeCuts2(SmokeCuts):
    PART = (2, 4)


class SmokeCuts3(SmokeCuts):
    PART = (3, 4)


class Loaded(Rig):
    def running(self):
        super().running()
        self.ok('smoke')
        self.ok('watch')
        self.save('watching')


class Load(Loaded):
    def test_it_starts_once(self):
        p = self.act('load')
        self.assertEqual((p.returncode, p.changing, p.last), (3, [], 'RESULT DRY RUN load: nothing was changed'), p.stdout + p.stderr)
        p = self.ok('load')
        self.assertEqual(p.changing, LOAD)
        self.assertEqual(self.steps()[-2:], ['intent watch', 'result watch rc=0'])
        m = self.model()
        self.assertEqual((m['unit'], m['mounts'], m['lives']), ('active', ['a'], 1))
        end = int(re.search(r'watching end=(\d+)', '\n'.join(self.journal()))[1])
        self.assertTrue(0 <= end - 1800 - time.time() - m['seconds'] + 120 <= 240, m)  # 30 min before the watcher's end
        self.assertEqual(self.act('load', '--apply').returncode, 2)
        self.closes()
        self.assertTrue((self.e / 'client/kernel.log').read_text().endswith('END\n'))
        self.assertEqual((self.e / 'workload/acks.log').read_text(), 'START\n')

    def test_what_it_refuses(self):
        self.hours_ago(0.3)
        p = self.act('load', '--apply')
        self.assertEqual((p.returncode, p.steps), (2, []))
        self.assertIn('within 780 s', p.stderr)
        self.back('settled')
        self.ok('watch')
        p = self.act('load', '--apply')
        self.assertEqual((p.returncode, p.steps), (2, []))
        self.assertIn('needs a smoke of this run that passed', p.stderr)
        self.back('watching')
        self.status(READONLY='2026-12-25T10:00:00Z')
        p = self.act('load', '--apply')
        self.assertEqual((p.returncode, p.changing, p.last[:16]), (1, [], 'RESULT STOP load'), p.stdout + p.stderr)

    def test_no_first_round(self):
        self.replanned_first_s()
        self.model(stuck=True)
        p = self.act('load', '--apply')
        self.assertEqual((p.returncode, p.last[:16]), (1, 'RESULT STOP load'), p.stdout + p.stderr)
        self.model(stuck=False)
        p = self.ok('load')  # the unit runs: it is not started again
        self.assertEqual((p.changing, self.model()['lives']), (['load-mark'], 1))

    def replanned_first_s(self):
        """This run's own copy with a short wait; its hash in the plan with it."""
        f = self.e / 'reviewed/tools/lab/canary-loadsteps.sh'
        f.write_text(f.read_text().replace('\nFIRST_S=180 ', '\nFIRST_S=2 '))
        plan = json.loads((self.e / 'plan.json').read_text())
        plan['artifacts'][f.name] = cs.sha(f)
        (self.e / 'plan.json').write_text(json.dumps(plan, indent=1, sort_keys=True))
        (self.e / 'plan.sha256').write_text(cs.sha(self.e / 'plan.json') + '\n')

    def test_the_flag_of_the_watcher_is_passed_on_once(self):
        self.ok('load')
        flag = self.t / 'rockyroot' / RUNDIR / 'workload/read-only'
        self.status(READONLY='2026-12-25T10:00:00Z')
        self.act('look')
        self.assertFalse(flag.exists())
        for want in (['load-read-only'], []):
            p = self.act('look', '--apply')
            self.assertEqual((p.returncode, p.changing, flag.exists()), (0, want, True), p.stdout + p.stderr)
        self.closes()


class LoadCuts(Loaded):
    def test_a_cut_at_every_call_and_load_again(self):
        for key, nth in points(LOAD):
            for mode in MODES + ('hang-after',):
                with self.subTest(key=key, mode=mode):
                    self.back('watching')
                    p = self.act('load', '--apply', kill='%s %d %s' % (key, nth, mode), **({'CANARY_CALL_S': '15'} if mode[:4] == 'hang' else {}))
                    self.assertEqual(p.returncode, {'lost': 4, 'fail': 1, 'hang-after': 4}.get(mode, -9), p.stdout + p.stderr)
                    self.assertEqual(self.serving(), (True, True))  # the watcher goes on
                    self.save(key + mode)
                    self.ok('load')
                    m = self.model()
                    self.assertEqual((m['lives'], m['mounts'], len(m['kernel'])), (1, ['a'], 1))
                    self.assertEqual(self.steps()[-2:], ['intent watch', 'result watch rc=0'])
                    self.back(key + mode)
                    self.closes()


class Unloading(Loaded):
    def running(self):
        super().running()
        self.ok('load')
        self.hours_ago(25)
        self.save('loaded')

    def judged(self, want, files=()):
        self.closes()
        self.assertEqual(self.act('verdict').returncode, 3)
        p = self.act('verdict', '--apply')
        self.assertEqual((p.returncode, p.steps, p.last[:len(want)]), (1, [], want), p.stdout + p.stderr)
        self.assertEqual((self.e / 'verdict.txt').read_text().splitlines()[-1], 'RESULT ' + want.split()[2])
        for f in files:
            self.assertTrue((self.e / 'evidence' / f).is_file(), f)
        return p


class Unload(Unloading):
    def test_the_end(self):
        p = self.act('unload')
        self.assertEqual((p.returncode, p.changing, p.last), (3, [], 'RESULT DRY RUN unload: nothing was changed'), p.stdout + p.stderr)
        p = self.ok('unload')
        self.assertEqual(p.changing, UNLOAD)
        self.assertEqual(self.steps()[-6:], ['%s %s%s' % (a, s, b) for s in ('stop-workload', 'remount', 'final-check') for a, b in (('intent', ''), ('result', ' rc=0'))])
        kernel = (self.e / 'client/kernel.log').read_text().splitlines()
        self.assertEqual([l.split()[-1] for l in kernel], ['watch', 'stop-workload', 'lines', 'END'])
        self.assertEqual(self.act('unload', '--apply').returncode, 2)
        self.ok('unwatch')
        p = self.judged('RESULT VERDICT INCONCLUSIVE', ('client/kernel.log', 'smoke/use.json', 'workload/check-final.out', 'state-before.json', 'clocks.json', 'reviewed/canary-load.sh'))
        self.assertNotIn('state-after.json', [f.name for f in (self.e / 'evidence').iterdir()])  # it was kept
        first = (self.e / 'evidence/SHA256SUMS').read_text()
        self.act('verdict', '--apply')
        self.assertEqual((self.e / 'evidence/SHA256SUMS').read_text(), first)

    def test_not_before_the_hours_are_over(self):
        self.hours_ago(23.9)
        p = self.act('unload', '--apply')
        self.assertEqual((p.returncode, p.steps), (2, []))
        self.assertRegex(p.stderr, r'24 h of watching are over in 3\d\d s')

    def test_a_lost_entry_and_an_unknown_one(self):
        self.model(check=['unknown'])
        p = self.act('unload', '--apply')
        self.assertEqual((p.returncode, p.last[:18]), (1, 'RESULT STOP unload'), p.stdout + p.stderr)
        self.assertEqual(self.steps()[-1], 'intent final-check')
        self.model(check=['unknown', 'fail'])
        p = self.act('unload', '--apply')
        self.assertEqual((p.returncode, p.last[:20], self.model()['mounts']), (1, 'RESULT FAILED unload', []), p.stdout + p.stderr)
        self.assertEqual(self.steps()[-1], 'result final-check rc=9')
        self.ok('unwatch')
        self.assertIn('RESULT INCONCLUSIVE before the cleanup', self.closes().last)


class UnloadCuts(Unloading):
    def test_a_cut_at_every_call_and_unload_again(self):
        for key, nth in points(UNLOAD):
            for mode in MODES:
                with self.subTest(key=key, nth=nth, mode=mode):
                    self.back('loaded')
                    p = self.act('unload', '--apply', kill='%s %d %s' % (key, nth, mode))
                    self.assertEqual(p.returncode, {'lost': 4, 'fail': 3 if key == 'x' else 1}.get(mode, -9), p.stdout + p.stderr)
                    self.assertEqual(self.serving(), (True, True))
                    self.save('%s%d%s' % (key, nth, mode))
                    self.ok('unload')
                    m = self.model()
                    self.assertEqual((m['unit'], m['mounts'], m['holder'], len(m['kernel'])), ('inactive', [], False, 2))
                    self.assertEqual([l for l in self.steps() if l.startswith('result')][-3:], ['result %s rc=0' % s for s in ('stop-workload', 'remount', 'final-check')])
                    self.back('%s%d%s' % (key, nth, mode))
                    self.closes()


class Pieces(unittest.TestCase):
    def test_the_state_has_four_lists_or_none(self):
        text = '== vms\nNAME  STATE\n== datasets\nzroot\t7\n== listeners\n== interfaces\nlo0\n== pf rules\nblock all\n== jails\n== end\n'
        self.assertEqual(canary_evidence.state(text), {'vms': ['NAME STATE'], 'datasets': ['zroot 7'], 'listeners': [], 'pf_rules': ['block all']})
        for bad in (text.replace('== end\n', ''), text.replace('block all', 'FAILED pfctl'), text.replace('== vms\n', '')):
            with self.assertRaises(SystemExit):
                canary_evidence.state(bad)

    def test_the_marks_are_the_evaluators(self):
        self.assertIn('\nMARK=%s ' % te.ce.MARK, (HERE / 'canary-load.sh').read_text())

    def test_a_mark_is_the_kernels_or_a_programs_own(self):
        """journald's two names for such a line, and no other: on Rocky 9.9 a line written to /dev/kmsg is `unknown`."""
        for who, good in (('kernel', True), ('unknown', True), ('sshd[7]', False), ('unknown[7]', False), ('kernel: x', False), ('Unknown', False)):
            line = '2026-12-25T22:50:03+0000 rocky %s: %s %s watch' % (who, te.ce.MARK, RUN)
            self.assertEqual(bool(te.ce.MARKED.search(line)), good, line)
            tool = re.search(r'(?m)^marked\(\) .*$', (HERE / 'canary-load.sh').read_text())[0]
            p = subprocess.run(['bash', '-c', 'kernel() { echo "$L"; }\n' + tool + '\nmarked "$M"'], env=dict(os.environ, L=line, M='%s %s watch' % (te.ce.MARK, RUN)), timeout=60)
            self.assertEqual(p.returncode == 0, good, line)

    def test_what_the_files_never_hold(self):
        for name in ('canary-loadsteps.sh', 'canary-verdictsteps.sh', 'canary-hosts.sh', 'canary-load.sh'):
            code = '\n'.join(l for l in (HERE / name).read_text().splitlines() if not l.strip().startswith('#'))
            for word in (r'\bkill -', r'\bpkill\b', r'vm (stop|start|poweroff|destroy|reset)', r'/etc/pf\.conf', r'zrepl', r'\bda0\b', r'umount -[fl]', r'reboot', r'shutdown',
                         r'\brm\b', r'zfs (set|destroy|create)', r'(?<!\$E)/home/'):
                self.assertNotRegex(code, word, name)
            for m in re.finditer(r'(?ms)^(\w+)\(\) \{\n(.*?)^\}', (HERE / name).read_text()):
                self.assertLess(len(m[2].splitlines()) + 2, 50, name + ' ' + m[1])

    def test_the_limit_of_the_zfs_cache(self):
        text = (HERE / 'canary-window.sh').read_text()
        body = re.search(r'(?ms)^b10_arc\(\) \{\n.*?^\}\n', text)[0]
        for value, rc, says in (('1610612736', 0, ''), ('1073741824', 0, ''), ('0', 1, 'has no limit'), ('1610612737', 1, 'at most 1610612736'),
                                ('', 1, 'was not read'), ('-1', 1, 'was not read')):
            p = subprocess.run(['bash', '-uc', '. %s/canary-hosts.sh; sysctl_of() { echo "$V"; }\n%sb10_arc x' % (HERE, body)],
                               env=dict(os.environ, V=value), capture_output=True, text=True, timeout=60)
            self.assertEqual((p.returncode, p.stderr), (rc, ''), value)
            self.assertIn(says, p.stdout)
            if says and says != 'was not read':
                self.assertIn('sysctl vfs.zfs.arc.max=1610612736', p.stdout)

    def test_the_hosts_names_are_in_one_place(self):
        for name in ('canary-loadsteps.sh', 'canary-verdictsteps.sh'):
            code = '\n'.join(l for l in (HERE / name).read_text().splitlines() if not l.strip().startswith('#'))
            self.assertNotRegex(code, r'172\.31|\bhfsnfs7|rocky\.lan|/var/tmp|1610612736|zroot', name)


if __name__ == '__main__':
    unittest.main()
