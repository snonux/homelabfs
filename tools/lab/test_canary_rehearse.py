"""Tests of the canary's rehearsal (task yk5): canary-rehearse.sh, canary_rehearse.py, canary_c6.py.

No VM and no host. Whole runs: the real script, the real driver, the real sheet and the real
helper, on the played hosts of test_canary_whole.py (the real workload, check and evaluator; its hours
are played by one clock), which stand behind an adapter (ADAPTER) in the place of the real ssh. The prelude (the played commands of f3) and the power agent are
tested apart, against the driver's own functions, because those hosts play vms.sh as a whole.
So nothing here shows how a VM, an NFS client or a daemon behaves.

Nothing depends on the speed of the machine, small PIDs, dash, root or a directory's order:

    python3 -B -m unittest discover -s tools/lab -p test_canary_rehearse.py -v
"""
import json
import os
from pathlib import Path
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import unittest.mock

import canary_c6
import canary_pair as pair
import canary_rehearse as cr
import canary_sheet
import test_canary_whole as tw
from test_canary_steps import HERE, STATE

REPO = HERE.parent.parent
PAGE = REPO / 'docs/lab/Canary-rehearsal.md'
HOSTS = ('F3_SSH=ssh -p 2201 lab@127.0.0.1\nROCKY_SSH=ssh -p 2202 root@localhost\nROCKY_STATE=echo running\n'
         'ROCKY_START=true\nROCKY_STOP=true\nIMAGES=/tmp\n')

# The real ssh's place. -G as ssh answers it; the reads of `look`; the power agent's texts; the plain
# commands of the sheet. Everything else goes to the played hosts, without the prelude.
ADAPTER = r"""#!/usr/bin/env python3
import json, os, re, subprocess, sys, time
T = os.environ['T']
a, port, g = sys.argv[1:], '', False
if '-O' in a:  # is a connection open already?
    sys.exit(0 if os.path.exists(T + '/master') else 255)
while a[0].startswith('-'):
    if a[0] == '-G':
        g, a = True, a[1:]
        continue
    port = a[1] if a[0] == '-p' else port
    a = a[2:]
target = a[0].split('@')[-1]
if g:
    conf = T + '/ssh-G'
    print('hostname ' + target + ('\n' + open(conf).read() if os.path.exists(conf) else ''))
    sys.exit(0)
assert target in ('127.0.0.1', 'localhost'), sys.argv
host, cmd = {'2201': 'f3', '2202': 'rocky'}[port], ' '.join(a[1:])
script = re.match(r'(doas -n /bin/sh -s|bash -s)( -- .*)?$', cmd)
data = sys.stdin.buffer.read() if script or 'cat >' in cmd else b''
MARK = b'# canary_rehearse.py: the end of the played commands\n'
if MARK in data:
    data = data.split(MARK, 1)[1]
root = '%s/%sroot' % (T, host)
if b'echo "GUEST' in data:
    said = json.load(open(T + '/look.json'))[host]
    print('\n'.join('%s %s' % kv for kv in said.items()) + '\nNOW %d\nEND' % time.time())
    sys.exit(0)
if b'/var/run/hfs-rehearse' in data:
    sys.exit(0)
if 'kern.boottime' in cmd or '/proc/uptime' in cmd:
    up = float(open('/proc/uptime').read().split()[0])
    shift = json.load(open(T + '/shift.json')).get(host, [0, 0]) if os.path.exists(T + '/shift.json') else [0, 0]
    sys.exit(print('%d %d' % (time.time() + shift[0], up + shift[1])))
if not script and 'umask 077' not in cmd:
    for d in ('/var/tmp', '/run'):
        cmd = re.sub(r'(?<![A-Za-z0-9.])' + d + r'(?=[/ ;])', root + d, cmd)
    path = ':'.join([T + '/plainbin'] + ([T + '/rockybin'] if host == 'rocky' else []) + [T + '/hostbin', '/usr/bin', '/bin'])
    sys.exit(subprocess.run(['sh', '-c', cmd], env={'PATH': path, 'T': T, 'PLAYED_HOST': host}).returncode)
sys.exit(subprocess.run([T + '/bin/ssh-hosts', 'f3' if host == 'f3' else 'root@rocky.lan', cmd], input=data).returncode)
"""
# `ip` of a network that has the loopback alone; more of it from files.
IP = '''#!/bin/sh
case "$*" in
*link*) echo '1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536'; cat "$T/links" 2>/dev/null ;;
-6*) echo 'local ::1 dev lo table local proto kernel metric 0 pref medium' ;;
*) echo 'local 127.0.0.0/8 dev lo table local proto kernel'; cat "$T/routes" 2>/dev/null ;;
esac
exit 0
'''
INHIBIT = '''#!/bin/sh
echo "$@" >"$T/inhibit"
while :; do case $1 in --*) shift ;; *) break ;; esac; done
"$@"
exit $?
'''
GOOD = {'f3': {'OS': 'FreeBSD 15.1-RELEASE', 'GUEST': 'kvm', 'VMM': 'no', 'UID': '0', 'POOL': 'zroot ONLINE', 'BRIDGE': 'yes 1 0', 'PF': 'yes', 'ZREPL': 'no', 'MEM': str(2 << 30), 'ARC': str(512 << 20), 'SWAP': '2097152 0', 'LEFT': ''},
        'rocky': {'OS': 'rocky 9.9', 'GUEST': 'kvm', 'UID': '0', 'LAN': '0', 'CARD': '1', 'SELINUX': 'Enforcing', 'UTILS': '1', 'MISSING': '', 'WHO': '0', 'LEFT': ''}}


def setUpModule():
    tw.setUpModule()


class Rig(tw.Whole):
    def setUp(self):
        self.day = time.strftime('%Y%m%d', time.gmtime())
        super().setUp()
        (self.t / 'bin/ssh').rename(self.t / 'bin/ssh-hosts')
        for d in ('plainbin', 'power', 'rockyroot/run'):
            (self.t / d).mkdir()
        for name, text in (('bin/ssh', ADAPTER), ('bin/systemd-inhibit', INHIBIT), ('bin/ip', IP), ('plainbin/doas', '#!/bin/sh\nshift\nexec "$@"\n')):
            self.command(name, text)
        (self.t / 'meminfo').write_text('MemTotal: 16000000 kB\nMemAvailable: 12000000 kB\n')
        self.say(GOOD)
        self.file = self.t / 'hosts.txt'
        self.file.write_text(HOSTS)
        self.work = self.t / 'work'
        for name in ('Canary-run.md', 'Canary-rehearsal.md'):
            shutil.copy(REPO / 'docs/lab' / name, self.repo / 'docs/lab' / name)
        self.env.update(REHEARSE_AGAIN_S='100', REHEARSE_BACK_S='300', CANARY_SNAP_S='0', REHEARSE_POWER_S='0.5', PAIR_MEMINFO=str(self.t / 'meminfo'),
                        PAIR_POWER=str(self.t / 'power'), PAIR_EVERY_S='0.5', PAIR_GUESTS_S='5', PAIR_SLOW_S='100')
        self.of_run('r901')

    def of_run(self, number):
        """The played hosts know the run that the script will make."""
        self.run_name, self.e = 'canary-%s-%s' % (self.day, number), self.work / ('checkout/docs/lab/results/%s-canary-%s' % (self.day, number))
        self.env['PLAYED_JOURNAL'] = str(self.e / 'journal')
        for name in ('systemctl', 'systemd-run', 'nsenter'):
            self.command('rockybin/' + name, tw.SYSTEMD.replace(tw.RUN, self.run_name))

    def all_ends(self):
        super().all_ends()
        lock = self.t / ('f3root/var/tmp/hfs-nfs7-%s/watcher/lock' % self.run_name)
        if lock.is_dir():
            lock.rmdir()

    def say(self, look):
        (self.t / 'look.json').write_text(json.dumps(look))

    def rehearse(self, *args, code=None):
        p = subprocess.run(['bash', str(self.repo / 'tools/lab/canary-rehearse.sh'), '--hosts', str(self.file), '--bin', str(self.bin), '--work', str(self.work), *args],
                           text=True, capture_output=True, env=self.env, stdin=subprocess.DEVNULL, timeout=900)
        p.last = (p.stdout.splitlines() or [''])[-1][10:]
        if code is not None:
            self.assertEqual(p.returncode, code, self.told(p))
        return p

    def told(self, p):
        outs = sorted((self.work / 'steps').glob('*.out')) if self.work.exists() else []
        return p.stdout[-3000:] + p.stderr[-1500:] + ''.join('\n--- %s\n%s' % (f.name, f.read_text()[-2500:]) for f in outs[-1:])

    def rows(self):
        return [tuple(l.split('\t')[:2]) for l in (self.work / 'steps.tsv').read_text().splitlines()[1:]]

    def nothing_left(self, kept=True):
        m = self.model()
        self.assertEqual((m['unit'], m['mounts'], m['holder']), ('inactive', [], False))
        self.assertFalse(list((self.t / 'rockyroot/var/tmp').glob('hfs-nfs7-canary*')) or list((self.t / 'rockyroot/run').iterdir()))
        self.assertEqual((self.t / 'hoststate/f3/jls').read_text() + (self.t / 'hoststate/f3/ps').read_text(), '')
        self.assertEqual((self.t / ('f3root/var/tmp/hfs-nfs7-' + self.run_name)).exists(), kept)
        self.assertEqual('zroot/hfs-canary/' + self.run_name in self.hosts_now()[0], kept)
        self.assertFalse((self.t / 'hoststate/f3/STOPPED-WITH-A-MOUNT').exists())


class Whole(Rig):
    def test_the_whole_sheet(self):
        """From the first look to PASS, and nothing is left on either host."""
        p = self.rehearse(code=4)
        sheet = canary_sheet.steps(REPO / 'docs/lab/Canary-run.md')
        want = [(s['name'], 'SKIP' if s['on'] == 'lab' else 'PASS') for s in sheet if s['on'] != 'bad']
        self.assertEqual(self.rows(), want)
        self.assertEqual(p.last, 'RESULT PASS WITH SKIPS: ' + ' '.join(n for n, r in want if r == 'SKIP'))
        self.nothing_left(kept=False)
        self.assertEqual((self.e / 'verdict.txt').read_text().splitlines()[-1], 'RESULT PASS')
        self.assertEqual(json.loads((self.work / 'summary.json').read_text())['result'], 'PASS WITH SKIPS')
        self.assertEqual(sorted(f.name for f in (self.e / 'failures').glob('F?.json')), ['F1.json', 'F2.json', 'F3.json'])
        played = (self.work / 'played.log').read_text()
        for what in ('zrepl status', 'lan-check', 'boot-check'):
            self.assertIn(what, played)
        self.assertFalse(list((self.repo / 'docs/lab/results').glob('*-canary-r901')))  # only the copy has the run

    def test_a_damaged_ledger_is_told(self):
        """8 bytes of the real ledger: the last check says fail, the volume stays, the verdict is FAIL."""
        self.rehearse('--lost-write', code=4)
        rows = dict(self.rows())
        self.assertEqual([rows[n] for n in ('lost-write', 'unload', 'cleanup', 'kept', 'verdict')], ['PASS'] * 5)
        self.assertIn('"verdict": "fail"', (self.e / 'workload/check-final.out').read_text())
        self.nothing_left()

    def test_c6_has_a_run_of_its_own(self):
        """No capture is possible here, so C6 itself does not pass; its mount and the way back do."""
        p = self.rehearse('--c6', code=1)
        self.assertEqual(p.last, 'RESULT FAIL AT c6')
        rows = [n for n, r in self.rows() if r == 'PASS']
        self.assertEqual(rows[rows.index('watch'):], ['watch', 'c6-mount', 'cleanup', 'kept', 'verdict', 'owed-after', 'state-after', 'left-f3', 'left-rocky'])
        self.nothing_left()


class Again(Rig):
    def test_a_stopped_load_is_tried_again_as_the_sheet_says(self):
        """R1 of the review of 3m5: the day ended at the first `RESULT STOP load`. A refusal still ends the step at once."""
        self.env['REHEARSE_AGAIN_S'] = '1'
        (self.t / 'kill').write_text('load-mark 1 fail')
        p = self.rehearse('--kill', 'load-start', code=4)
        self.assertEqual(p.stdout.count('the sheet tries again'), 1, p.stdout)
        self.assertRegex(p.stdout, r"RESULT STOP load .*: the sheet tries again")
        self.assertNotIn(('load', 'FAIL'), self.rows())
        self.nothing_left()

    def test_what_is_tried_again(self):
        sheet, out = REPO / 'docs/lab/Canary-run.md', self.t / 'out'
        for name, rc, last, want in (('load', 1, 'RESULT STOP load (above): the watcher goes on.', 1), ('load', 4, 'RESULT NOT KNOWN load at load-mark: x', 1),
                                     ('load', 2, 'canary-window.sh: this canary cannot pass any more', 3), ('load', 1, '', 3), ('F1-dry', 1, 'RESULT STOP fail F1', 1),
                                     ('load', 0, 'RESULT PASS load R', 0)):
            with self.subTest(name=name, last=last):
                out.write_text('x\n%s\n' % last)
                p = subprocess.run(['python3', '-B', str(REPO / 'tools/lab/canary_sheet.py'), 'good', str(sheet), name, 'R', str(rc), str(out)], capture_output=True, text=True)
                self.assertEqual(p.returncode, want, p.stdout + p.stderr)
        bad = self.t / 'sheet.md'
        bad.write_text('```bash step=a on=both rc=0 again="x"\ntrue\n```\n')
        with self.assertRaises(canary_sheet.Bad):
            canary_sheet.steps(bad)


class Laptop(Rig):
    """24 hours on the laptop pair, and a laptop that did not run through."""

    def test_the_day(self):
        self.env['REHEARSE_HOUR_S'] = '40'  # F1 at 840 s: F2 and F3 wait their 900 s, and F3 needs 2700 s before the played plan's two hours end
        self.of_run('r924')
        f = self.repo / 'docs/lab/canary-values.json'
        f.write_text(json.dumps(dict(json.loads(f.read_text()), pace_seconds=300)))
        p = self.rehearse('--day', '--i-may-stay-on', code=4)
        for step, at in (('F1-dry', '21:00'), ('F2-dry', '21:30'), ('F3-dry', '22:00'), ('unload-dry', '24:02')):
            self.assertIn('%s waits for T0 + %s\n' % (step, at), p.stdout)
        self.assertIn('not the canary on f3; zk5 stays open', p.stdout)
        self.assertGreater([n for n, _ in self.rows()].count('look'), 3)
        about = (self.e / 'README.md').read_text()
        self.assertTrue(about.startswith('# 24 hours on the laptop pair: canary-%s-r924\n' % self.day) and 'not the canary on f3' in about, about)
        self.assertIn('--what=sleep:idle:handle-lid-switch --mode=block', (self.t / 'inhibit').read_text())
        self.assertFalse((self.work / 'pair/interrupted').exists())
        self.nothing_left(kept=False)

    def test_the_day_has_the_plans_own_times(self):
        own = json.loads((REPO / 'docs/lab/canary-values.json').read_text())
        for day, want in (('1', [own[k] for k in ('watch_hours', 'pace_seconds', 'min_rounds')]), ('0', [1, 300, 8])):
            with unittest.mock.patch.dict(os.environ, REHEARSE_DAY=day):
                self.assertEqual(list(cr.times(REPO).values()), want)

    def test_a_clock_that_was_set_interrupts(self):
        def later():
            while not (self.work / 'steps.tsv').exists() or 'plan-dry' not in (self.work / 'steps.tsv').read_text():
                if done.wait(0.1):
                    return
            (self.t / 'shift.new').write_text('{"f3": [100, 0]}')
            (self.t / 'shift.new').rename(self.t / 'shift.json')
        done = threading.Event()
        t = threading.Thread(target=later)
        t.start()
        self.addCleanup(t.join)
        self.addCleanup(done.set)
        p = self.rehearse(code=5)
        self.assertRegex(p.last, r'^RESULT INTERRUPTED the clock of the VM f3 was moved by \d+ s \(')
        self.assertNotIn('RESULT FAIL', p.stdout)
        self.assertEqual(json.loads((self.work / 'summary.json').read_text())['result'], 'INTERRUPTED')
        self.assertNotIn('cleanup', dict(self.rows()))  # nothing goes on, the VMs stay

    def test_the_word_the_power_and_the_memory(self):
        for args, change, code, why in (
                (('--day',), None, 2, 'stays on'), (('--day', '--i-may-stay-on', '--kill', 'F1'), None, 2, 'belong to the rehearsal'),
                ((), 'battery', 1, 'connect the power'), ((), 'memory', 1, 'of memory are available')):
            with self.subTest(args=args, change=change):
                if change == 'battery':
                    (self.t / 'power/BAT0').mkdir()
                    (self.t / 'power/BAT0/type').write_text('Battery\n')
                if change == 'memory':
                    (self.t / 'meminfo').write_text('MemAvailable: 4000000 kB\n')
                p = self.rehearse(*args, code=code)
                self.assertIn(why, p.stdout + p.stderr)
                self.assertFalse(self.work.exists())

    def test_without_an_inhibitor_nothing_begins(self):
        self.env['HFS_PAIR_INHIBITED'] = '1'  # said, but not true
        self.assertIn('no sleep inhibitor holds', self.rehearse(code=1).stdout)
        self.assertFalse(self.work.exists())


class Pair(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-pair-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        (self.t / 'pair').mkdir()
        old = os.environ.get('REHEARSE_WORK')
        os.environ['REHEARSE_WORK'] = str(self.t)
        self.addCleanup(lambda: os.environ.pop('REHEARSE_WORK') if old is None else os.environ.update(REHEARSE_WORK=old))

    def test_what_the_laptops_clocks_say(self):
        def at(real, mono, boot):
            return {'real': 1e9 + real, 'mono': 50 + mono, 'boot': 900 + boot}
        zero = at(0, 0, 0)
        for last, now, want in ((at(80000, 80000, 80000), at(80005, 80005, 80005), ''), (zero, at(605, 5, 605), 'slept for 600 s'),
                                (zero, at(300, 300, 300), 'stood still for 300 s'), (zero, at(-55, 5, 5), 'moved by -60 s'), (zero, at(65, 5, 5), 'moved by 60 s'),
                                (zero, at(9, 5, 5), '')):
            got = pair.host_moved(zero, last, now)
            self.assertTrue(want in got and bool(want) == bool(got), (got, want))

    def test_what_a_vms_clocks_say(self):
        def at(real=0.0, up=0.0, wait=0.1):  # the host's time less the guest's
            return {'real': pair.span(1e6, 1e6 + wait, 1e6 - real), 'up': pair.span(5e5, 5e5 + wait, 5e5 - 300 - up)}
        self.assertEqual(pair.guest_moved('rocky', at(), at(real=4, up=3), False), ('', False))
        self.assertIn('stopped or restarted', pair.guest_moved('f3', at(), at(up=600), False)[0])
        self.assertEqual(pair.guest_moved('rocky', at(), at(up=600), True), ('', True))
        self.assertRegex(pair.guest_moved('rocky', at(), at(real=60, up=600), True)[0], r'moved by -5\d s')
        self.assertRegex(pair.guest_moved('f3', at(), at(real=-62), False)[0], r'moved by (5\d|60|61) s')
        self.assertEqual(pair.guest_moved('f3', at(), at(real=-20, up=-20, wait=25), False), ('', False))  # a slow answer is no jump

    def guests(self, looks, end):
        rows = [dict(more, vm=name, boot=at) for name, at, more in looks] + ([{'end': True, 'boot': end}] if end else [])
        (self.t / 'pair/guests.jsonl').write_text(''.join(json.dumps(r) + '\n' for r in rows))

    def test_nobody_read_the_vms(self):
        (self.t / 'pair/host.jsonl').write_text('{"boot": 0}\n{"end": true}\n')
        no, slow, down = {'unread': True}, {'slow': True}, {'unread': True, 'down': True}
        f3 = [('f3', at, {}) for at in range(0, 7201, 60)]

        def rocky(what, first, last):
            return [('rocky', at, what if first <= at <= last else {}) for at in range(0, 7201, 60)]
        for looks, end, want in ((f3 + rocky({}, 0, 0), 7210, 'CLEAN'), (f3 + rocky(no, 60, 540), 7210, 'CLEAN'), (f3 + rocky(no, 60, 660), 7210, 'rocky was not read for 12 min'),
                                 (f3 + rocky(slow, 60, 660), 7210, 'rocky was not read for 12 min'), (f3 + rocky(down, 60, 3000), 7210, 'CLEAN'),
                                 (f3 + rocky(down, 60, 5000), 7210, 'rocky was not read'), (f3 + rocky(no, 0, 7200), 7210, 'rocky was never read'),
                                 (f3 + rocky({}, 0, 0), 9000, 'was not read for 30 min'), (f3, 7210, 'rocky was never read'), (f3 + rocky({}, 0, 0), 0, 'not read to the end')):
            self.guests(looks, end)
            self.assertIn(want, pair.judge())

    def test_silence_excuses_no_failed_step(self):
        for failed, code, last in (('F1', 1, 'RESULT FAIL AT F1'), ('', 5, 'RESULT INTERRUPTED nobody')):
            p = subprocess.run(['bash', '-c', '. "$1"; W=$2 RUN=canary-20270101-r901 E=$W FAILED=$3; pair() { echo UNREAD nobody; }; printf "step\\n" >"$W/steps.tsv"; finish', 'x',
                                str(HERE / 'canary-rehearse.sh'), str(self.t), failed], capture_output=True, text=True, stdin=subprocess.DEVNULL)
            self.assertEqual((p.returncode, p.stdout.splitlines()[-1][10:]), (code, last), p.stdout + p.stderr)

    def test_when_the_driver_has_rocky_down(self):
        w = pair.Watch.__new__(pair.Watch)
        w.journal = self.t / 'journal'
        self.assertFalse(w.rocky_down())
        for line, want in (('intent rocky-stopped', True), ('result rocky-stopped rc=0', True), ('intent rocky-started', True), ('result rocky-started rc=0', False),
                           ('intent rocky-stopped', True), ('rocky-seen-running', False)):
            with open(w.journal, 'a') as f:
                f.write('2027-01-01T00:00:00Z %s\n' % line)
            self.assertEqual(w.rocky_down(), want, line)

    def test_the_last_word(self):
        host = self.t / 'pair/host.jsonl'
        self.assertTrue(pair.judge().startswith('INTERRUPTED the clocks were not watched'))
        host.write_text('{"boot_id": "another"}\n')
        self.assertTrue(pair.judge().startswith('INTERRUPTED'))
        self.assertIn('restarted or lost its power', pair.after())
        host.write_text(json.dumps({'boot_id': Path('/proc/sys/kernel/random/boot_id').read_text().strip()}) + '\n')
        self.assertIn('was not restarted', pair.after())
        host.write_text('{"boot": 0}\n{"end": true}\n')
        self.assertTrue(pair.judge(5.0).startswith('UNREAD'))
        self.guests([(n, at, {}) for at in range(0, 1201, 60) for n in ('f3', 'rocky')], 1230)
        self.assertEqual(pair.judge(5.0), 'CLEAN')
        (self.t / 'pair/interrupted').write_text('{"why": "W", "good_until": 100.0, "at": "A"}\n')
        self.assertEqual((pair.judge(), pair.judge(101.0), pair.judge(99.0)), ('INTERRUPTED W (A)', 'INTERRUPTED W (A)', 'BEFORE W'))
        self.assertEqual(pair.after(), 'INTERRUPTED W (A)')
        (self.t / 'summary.json').write_text('{"result": "FAIL"}')
        self.assertEqual(pair.after(), 'ENDED FAIL')

    def test_after_by_the_script(self):
        (self.t / 'pair/host.jsonl').write_text('{"boot_id": "another"}\n')
        p = subprocess.run(['bash', str(HERE / 'canary-rehearse.sh'), '--after', str(self.t)], capture_output=True, text=True, stdin=subprocess.DEVNULL)
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1][10:]), (5, 'RESULT INTERRUPTED the laptop was restarted or lost its power'), p.stderr)

    def test_the_power(self):
        for name, files in (('mouse', {'type': 'Battery', 'scope': 'Device'}), ('BAT0', {'type': 'Battery'}), ('AC', {'type': 'Mains', 'online': '0'})):
            (self.t / name).mkdir()
            for k, v in files.items():
                (self.t / name / k).write_text(v + '\n')
            self.assertEqual(pair.power(self.t), 'none' if name == 'mouse' else 'battery')
        (self.t / 'AC/online').write_text('1\n')
        self.assertEqual(pair.power(self.t), 'mains')


class Kills(Rig):
    def killed(self, point, kept=True, back=False):
        p = self.rehearse('--kill', point, code=4)
        names = [n for n, _ in self.rows()]
        self.assertIn('kill at ' + point, names)
        self.assertEqual('rocky-back' in names, back, names)
        self.assertEqual(('kept' in names, 'verdict' in names), (kept, kept), names)
        self.assertIn('SIGKILL to the driver', p.stdout)
        self.nothing_left(kept)
        return p

    def test_in_prepare(self):
        self.killed('stage-rocky', kept=False)

    def test_in_smoke(self):
        self.killed('smoke-restart')

    def test_in_load(self):
        self.killed('load-start')

    def test_while_the_link_is_cut(self):
        self.killed('F2-cut')

    def test_while_rocky_is_down(self):
        self.killed('rocky-started', back=True)

    def test_in_cleanup_after_a_good_canary(self):
        """The evidence was judged PASS before the volume went: cleanup again ends as well."""
        self.killed('undo-net', kept=False)

    def test_a_point_that_never_comes(self):
        p = self.rehearse('--kill', 'no-such-step', code=1)
        self.assertEqual(p.last, 'RESULT FAIL AT kill at no-such-step')


class Refusals(Rig):
    def refused(self, why, *args, code=2):
        p = self.rehearse(*args, code=code)
        self.assertRegex(p.stdout + p.stderr, why)
        self.assertFalse(self.work.exists())

    def test_the_hosts_file(self):
        good = HOSTS
        for old, new, why in (
                ('lab@127.0.0.1', 'paul@f3', 'names a host of the lab'), ('lab@127.0.0.1', 'f0.lan', 'names a host of the lab'),
                ('root@localhost', 'root@rocky.lan', 'names a host of the lab'), ('lab@127.0.0.1', '10.0.0.7', 'does not go to the loopback'),
                ('lab@127.0.0.1', 'example.org', 'does not go to the loopback'), ('ROCKY_STOP=true', 'ROCKY_STOP=virsh destroy rocky', 'by force'),
                ('ROCKY_STOP=true', 'ROCKY_STOP=ssh f3 vm stop rocky', 'names a host'), ('ROCKY_STOP=true\n', '', 'has not all of'),
                ('ssh -p 2201 lab@127.0.0.1', 'ssh -p 2202 root@localhost', 'the same host'), ('ssh -p 2201', 'mosh', 'is not "ssh'), ('ROCKY_START', 'ROCKY_BEGIN', 'not one of'), ('IMAGES=/tmp', 'IMAGES=/nowhere/at/all', 'no directory'),
                ('lab@127.0.0.1', 'lab@127.0.0.1 ssh other', 'nothing behind it'), ('lab@127.0.0.1', '-o LocalCommand=x lab@127.0.0.1', 'would run a command'),
                ('lab@127.0.0.1', '-W a:1 lab@127.0.0.1', 'the option -W'), ('ssh -p 2201 lab@127.0.0.1', 'ssh -p 2201', 'the host must be its last word'),
                ('ROCKY_STOP=true', 'ROCKY_STOP=sudo systemctl poweroff', 'switch this machine off'), ('ROCKY_STOP=true', "ROCKY_STOP=sh -c 'shutdown -h now'", 'switch this machine off'),
                *(('ROCKY_STOP=true', 'ROCKY_STOP=' + c, 'switch this machine off') for c in (
                    'timeout 9 poweroff', 'nohup shutdown now', 'env A=1 poweroff', 'setsid -w halt', 'nice /sbin/reboot', 'virsh list; poweroff', 'timeout 9 sh -c "halt"',
                    'busctl call org.freedesktop.login1 /org/freedesktop/login1 org.freedesktop.login1.Manager PowerOff b false')),
                ('ROCKY_STATE=echo running', 'ROCKY_STATE=virsh -c qemu+tls://198.51.100.7/system domstate x', 'on another host')):
            with self.subTest(new=new):
                self.file.write_text(good.replace(old, new))
                self.refused(why)
        for c in ('virsh -c qemu:///system shutdown rocky', 'timeout 20 virsh shutdown rocky', "virsh -c 'qemu:///system' shutdown rocky", 'sh /home/x/rocky-off', 'sh -c "echo system_powerdown | socat - UNIX:/x/shutdown.sock"'):
            self.file.write_text(good.replace('ROCKY_STOP=true', 'ROCKY_STOP=' + c))
            self.rehearse('--dry-run', code=3)
        self.file.write_text(good.replace('echo running', 'echo rocky is running'))  # a VM of this machine may have that name
        self.rehearse('--dry-run', code=3)

    def test_a_file_in_the_repository(self):
        self.file = self.repo / 'docs/hosts.txt'
        self.file.write_text(HOSTS)
        self.refused('outside the repository')

    def test_another_host_in_between(self):
        for conf in ('proxyjump f3', 'proxycommand nc %h %p'):
            (self.t / 'ssh-G').write_text(conf + '\n')
            self.refused('goes through another host')

    def test_a_network_with_more_than_the_loopback(self):
        for name, text in (('links', '2: eth0: <UP> mtu 1500'), ('routes', 'default via 198.51.100.1 dev eth0'), ('routes', 'unreachable default'), ('master', '')):
            with self.subTest(name=name, text=text):
                (self.t / name).write_text(text + '\n')
                self.refused('ControlMaster' if name == 'master' else 'more than the loopback', '--dry-run')
                self.assertIn('WARNING', self.rehearse('--dry-run', '--f3-can-be-reached', code=3).stdout)
                (self.t / name).unlink()
        (self.t / 'bin/ip').write_text('#!/bin/sh\nexit 1\n')
        self.refused('were not read', '--dry-run')

    def test_what_is_no_vm_of_a_rehearsal(self):
        for host, key, value, code in (('f3', 'GUEST', 'none', 2), ('f3', 'VMM', 'yes', 2), ('f3', 'OS', 'Linux 6', 2), ('rocky', 'GUEST', 'bhyve', 2), ('rocky', 'GUEST', 'none', 2),
                                       ('rocky', 'LAN', '1', 2), ('rocky', 'SELINUX', 'Permissive', 1), ('rocky', 'LEFT', '/run/hfs-c6', 1), ('rocky', 'MISSING', 'socat ', 1), ('rocky', 'GUEST', 'qemu', 1), ('f3', 'GUEST', 'generic', 1), ('f3', 'BRIDGE', 'no', 1),
                                       ('f3', 'BRIDGE', 'yes 1 1', 1), ('f3', 'POOL', '', 1), ('f3', 'ARC', '0', 1), ('f3', 'MEM', str(1 << 30), 1), ('f3', 'SWAP', '2097152 4', 1), ('rocky', 'CARD', '0', 1), ('f3', 'LEFT', 'zroot/hfs-canary/x', 1)):
            with self.subTest(host=host, key=key, value=value):
                self.say(dict(GOOD, **{host: dict(GOOD[host], **{key: value})}))
                self.refused('REFUSED' if code == 2 else 'NOT READY', code=code)

    def test_the_dry_run(self):
        p = self.rehearse('--dry-run', code=3)
        self.assertRegex(p.last, r'^RESULT DRY-RUN \(')
        self.assertFalse(self.work.exists())
        self.assertIn('\nrocky-stop(SKIP)\n', p.stdout)

    def test_arguments(self):
        for args in (('--kill', 'F1;x'), ('--kill',), ('--fast',), ('--kill', 'F1', '--lost-write'), ('--c6', '--lost-write'), ('--day', '--i-may-stay-on', '--c6')):
            self.assertEqual(self.rehearse(*args).returncode, 2, args)
        self.assertFalse(self.work.exists())

    def test_a_folder_that_is_not_empty(self):
        self.work.mkdir()
        (self.work / 'x').write_text('')
        self.rehearse(code=2)
        self.assertEqual([f.name for f in self.work.iterdir()], ['x'])

    def test_a_program_that_no_clean_commit_made(self):
        self.bin.write_bytes(self.bin.read_bytes().replace(b'modified=false', b'modified=true'))
        self.assertIn('clean checkout', self.rehearse(code=2).stderr)


class Shim(unittest.TestCase):
    """canary_rehearse.py ssh, with an ssh that says what it was given."""

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-shim-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        (self.t / 'bin').mkdir()
        (self.t / 'work/bin').mkdir(parents=True)
        (self.t / 'hosts').write_text(HOSTS)
        f = self.t / 'bin/ssh'
        f.write_text('#!/bin/sh\ncase " $* " in *" -G "*) echo "hostname 127.0.0.1"; exit ;; esac\nprintf "ARG %s\\n" "$@"\ncat\nexit 7\n')
        f.chmod(0o755)
        self.env = {'PATH': '%s/work/bin:%s/bin:/usr/bin:/bin' % (self.t, self.t), 'REHEARSE_HOSTS': str(self.t / 'hosts'), 'REHEARSE_WORK': str(self.t / 'work')}

    def ssh(self, *args, text=''):
        return subprocess.run([sys.executable, '-B', str(HERE / 'canary_rehearse.py'), 'ssh', *args], input=text, text=True, capture_output=True, env=self.env)

    def test_a_call_goes_to_the_vm_with_the_vms_own_options(self):
        p = self.ssh('-o', 'HostKeyAlias=rocky', '-o', 'UserKnownHostsFile=/lab', 'root@rocky.lan', 'uname -r')
        self.assertEqual(p.returncode, 7)
        self.assertTrue(p.stdout.endswith('ARG -p\nARG 2202\nARG root@localhost\nARG uname -r\n'), p.stdout)
        self.assertNotIn('/lab', p.stdout)
        p = self.ssh('f3', "doas -n /bin/sh -s -- 'stop-rocky'", text='echo mine\n')
        self.assertTrue(p.stdout.endswith(cr.PRELUDE + 'echo mine\n'))
        self.assertIn('ARG lab@127.0.0.1\n', p.stdout)

    def test_it_says_who_it_is(self):
        p = self.ssh('--who')
        self.assertEqual((p.returncode, p.stdout), (0, 'STAND-IN %s/work\n' % self.t))

    def test_the_run_takes_all_from_its_own_copy(self):
        env = dict(os.environ, W=str(self.t / 'own'), HOSTS=str(self.t / 'hosts'))
        text = '. "$1"; helper() { :; }; BIN=x; make_work; sheet steps | head -n 1; environment && printf "%s\\n" "$LAB" "$REPO"'
        p = subprocess.run(['bash', '-c', text.replace('make_work;', 'W=$2; make_work;'), 'x', str(HERE / 'canary-rehearse.sh'), env['W']], capture_output=True, text=True, env=env, stdin=subprocess.DEVNULL)
        self.assertEqual(p.stdout.split(), ['name', 'both'] + [env['W'] + d for d in ('/checkout/tools/lab', '/checkout')], p.stderr)

    def test_what_is_left_and_what_is_not(self):
        tmp = self.t / 'tmp'
        tmp.mkdir()

        def left():
            return subprocess.run(['sh', '-c', cr.RUNS_LEFT.replace('/var/tmp', str(tmp))], capture_output=True, text=True).stdout.split()
        self.assertEqual(left(), [])
        keep = tmp / 'hfs-nfs7-keep'
        keep.mkdir()
        self.assertEqual(left(), [])  # what the good cleanup leaves
        (keep / '.x').write_text('')
        self.assertEqual(left(), [str(keep)])
        (keep / '.x').unlink()
        (tmp / 'hfs-nfs7-canary-1').symlink_to('nowhere')
        self.assertEqual(left(), [str(tmp / 'hfs-nfs7-canary-1')])
        keep.rmdir()
        keep.symlink_to(self.t)
        self.assertEqual(len(left()), 2)
        for text in (cr.LOOK_F3, cr.LOOK_ROCKY):
            self.assertIn(cr.RUNS_LEFT, text)

    def test_no_other_host_and_no_other_command(self):
        for args in (('f2', 'true'), ('rocky.lan', 'true'), ('paul@f3', 'true'), ('-J', 'f3', 'f3', 'true'), ('f3',), ('f3', 'doas -n vm list'), ('f3', 'doas -n shutdown -r now')):
            p = self.ssh(*args)
            self.assertEqual((p.returncode, p.stdout), (2, ''), args)

    def test_the_answers_that_reach_no_vm(self):
        rocky = (HERE / 'nfs7-rocky.sh').read_text()
        for args, text, last in ((('f3', 'doas -n zrepl status --mode dump'), '', 'idle (played: there is no zrepl on the VM)'),
                                 (('root@rocky.lan', 'bash -s -- lan-check --run X --with-nic'), rocky, 'PASS lan-check: played'),
                                 (('root@rocky.lan', 'bash -s -- boot-check --run X'), rocky, 'PASS boot-check: played'),
                                 (('root@rocky.lan', 'bash -s'), (HERE / 'rocky-iormesh-check.sh').read_text(), 'iormesh-check: clean')):
            p = self.ssh(*args, text=text)
            self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, last))
        self.assertIn('ARG', self.ssh('root@rocky.lan', 'bash -s -- pin-check --run X', text=rocky).stdout)


class Played(unittest.TestCase):
    """The prelude and the power agent against the driver's own texts and functions."""

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-played-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        (self.t / 'bin').mkdir()
        (self.t / ('root' + cr.STATE)).mkdir(parents=True)
        self.d = self.t / ('root' + cr.STATE)
        for name, text in {'ifconfig': '#!/bin/sh\nexit 0\n', 'sockstat': '#!/bin/sh\necho USER\n', 'sysctl': '#!/bin/sh\nfor n; do case $n in vfs.zfs.arc.max) echo "$n: 536870912" ;; *) echo "$n: 0" ;; esac; done\n'}.items():
            (self.t / 'bin' / name).write_text(text)
            (self.t / 'bin' / name).chmod(0o755)
        self.env = {'PATH': '%s/bin:/usr/bin:/bin' % self.t, 'HFS_REHEARSE_ROOT': str(self.t / 'root'), 'HOME': str(self.t), 'LC_ALL': 'C'}

    def f3(self, text, *args, shell='sh'):
        return subprocess.run([shell, '-s', '--', *args], input=cr.PRELUDE + text, text=True, capture_output=True, env=self.env)

    def driver(self, text, read=''):
        """The driver's functions on the first read of f3."""
        (self.t / 'f3.txt').write_text(read)
        return subprocess.run(['bash', '-c', '. "$1"; F=$2\n' + text, 'x', str(HERE / 'canary-window.sh'), str(self.t / 'f3.txt')], text=True, capture_output=True, env=self.env)

    def first(self):
        p = self.driver('printf "%s\\n" "$F3_FIRST"')
        p = self.f3(p.stdout)
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, '== end'), p.stderr)
        self.assertNotIn('FAILED', p.stdout)
        return p.stdout

    def test_the_first_read_while_rocky_runs(self):
        (self.d / 'state').write_text('Running 90001 %d\n' % (time.time() - 100))
        p = self.driver('only_rocky_runs "$F" && b10_swap "$F" && b10_age "$F" && b10_arc "$F" && b10_room "$F" && mem_available "$F" && rocky_holds "$F" && rocky_age "$F"', self.first())
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        free, held, age = map(int, p.stdout.split())
        self.assertEqual((free, held), (6 << 30, 8 << 20))
        self.assertGreaterEqual(age, 100)

    def test_the_first_read_while_rocky_is_down(self):
        (self.d / 'state').write_text('Stopped\n')
        read = self.first()
        self.assertEqual(self.driver('admit_rocky "$F" && [ "$(vm_state_of "$F" rocky)" = Stopped ]', read).returncode, 0)
        self.assertNotEqual(self.driver('only_rocky_runs "$F"', read).returncode, 0)

    def test_without_the_agent_nothing_is_known(self):
        p = self.f3('vm list; echo "rc $?"')
        self.assertEqual(p.stdout, 'rc 1\n')

    def test_the_other_commands_are_the_real_ones(self):
        (self.d / 'state').write_text('Stopped\n')
        (self.t / 'here').mkdir()
        p = self.f3('ls "%s"; vm switch list | tail -n 1; ps -o comm= -p $$; vm poweroff rocky; echo "rc $?"' % self.t)
        self.assertIn('here\n', p.stdout)
        self.assertIn('hfsnfs standard vm-hfsnfs', p.stdout)
        self.assertTrue(p.stdout.endswith('rc 1\n'))

    def agent(self, stop=None):
        """The real agent, whose VM is a file and whose ssh runs the text here."""
        (self.t / 'vm').write_text('running\n')
        (self.t / 'work').mkdir()
        (self.t / 'bin/ssh').write_text('#!/bin/sh\ncase " $* " in *" -G "*) echo "hostname 127.0.0.1"; exit ;; *" -p 2202 "*" true ") if [ -e "%s/other" ]; then exit 0; fi; grep -q running "%s/vm"; exit ;; esac\nsed "s|%s|%s|g" | sh -s\n' % (self.t, self.t, cr.STATE, self.d))
        (self.t / 'bin/ssh').chmod(0o755)
        (self.t / 'off').write_text('#!/bin/sh\necho stopped >"%s/vm"\n' % self.t)
        (self.t / 'on').write_text('#!/bin/sh\necho running >"%s/vm"\n' % self.t)
        hosts = HOSTS.replace('echo running', 'cat %s/vm' % self.t).replace('ROCKY_START=true', 'ROCKY_START=sh %s/on' % self.t).replace(
            'ROCKY_STOP=true', 'ROCKY_STOP=' + (stop or 'sh %s/off' % self.t))
        (self.t / 'hosts').write_text(hosts)
        env = dict(self.env, REHEARSE_HOSTS=str(self.t / 'hosts'), REHEARSE_WORK=str(self.t / 'work'))
        p = subprocess.Popen([sys.executable, '-B', '-c', 'import canary_rehearse as c, sys; c.STOP_S = 3; sys.exit(c.main(["power"]))'], cwd=HERE, env=env, stdout=subprocess.PIPE, text=True)
        self.addCleanup(p.stdout.close)
        self.addCleanup(p.wait)
        self.addCleanup((self.t / 'work/power.stop').write_text, '')
        self.assertEqual(p.stdout.readline(), 'POWER ready\n')
        return p

    def test_vms_sh_stops_and_starts_the_vm_through_the_agent(self):
        text = re.search(r"<<'HOST'\n(.*?)\nHOST\n", (HERE / 'vms.sh').read_text(), re.S)[1] + '\n'
        self.agent()
        p = self.f3(text, 'stop-rocky')
        self.assertEqual((p.returncode, (self.t / 'vm').read_text()), (0, 'stopped\n'), p.stderr)
        self.assertEqual((self.d / 'state').read_text(), 'Stopped\n')
        p = self.f3(text, 'start-rocky')
        self.assertEqual((p.returncode, (self.t / 'vm').read_text()), (0, 'running\n'), p.stderr)
        self.assertRegex((self.d / 'state').read_text(), r'^Running 90002 \d+\n$')  # another bhyve
        for _ in range(100):  # the request goes after the state is written
            if not (self.d / 'request').exists():
                break
            time.sleep(0.1)
        self.assertFalse((self.d / 'request').exists())

    def noted(self, text):
        log = self.t / 'work/played.log'
        for _ in range(600):
            if log.exists() and text in log.read_text():
                break
            time.sleep(0.1)
        self.assertIn(text, log.read_text())

    def test_another_vm_that_went_down_is_told(self):
        (self.t / 'other').write_text('')  # the VM behind ROCKY_SSH is not the one of ROCKY_STATE and ROCKY_STOP
        self.agent()
        self.f3('vm stop rocky\n')
        self.noted('ANOTHER VM WENT DOWN')
        self.assertRegex((self.d / 'state').read_text(), '^Running 90001 ')  # so the driver goes no further

    def test_a_vm_that_does_not_go_down_is_not_forced(self):
        self.agent(stop='true')
        self.f3('vm stop rocky\n')
        self.noted('nothing is forced')
        self.assertRegex((self.d / 'state').read_text(), '^Running 90001 ')


def own_network():
    """May this user make a network namespace? Some systems forbid it."""
    return bool(shutil.which('ip') and shutil.which('unshare')) and subprocess.run([str(NET), 'true'], capture_output=True).returncode == 0


NET, VM = HERE / 'canary-pair-net.sh', HERE / 'canary-pair-vm.sh'


class Network(unittest.TestCase):
    """The real namespace and, if QEMU is here, a real VM without a system."""

    def setUp(self):
        if not own_network():
            self.skipTest('no network namespace for this user: canary-pair-net.sh was not run')
        self.t = Path(tempfile.mkdtemp(prefix='canary-net-'))
        self.addCleanup(shutil.rmtree, self.t, True)

    def net(self, text, *args, **env):
        return subprocess.run([str(NET), 'bash', '-c', text, 'x', *map(str, args)], capture_output=True, text=True, stdin=subprocess.DEVNULL, env=dict(os.environ, **env))

    def test_nothing_but_the_loopback(self):
        p = self.net('awk "NR > 2 {print \\$1}" /proc/net/dev; grep CapEff /proc/self/status; ip link add d0 type dummy 2>/dev/null; echo "$?"; python3 -c "$1"', '''
import socket
a = socket.create_server(("127.0.0.1", 0))
socket.create_connection(a.getsockname()).close()
try:
    socket.create_connection(("198.51.100.7", 22), 5)
except OSError as e:
    print(e.strerror)''')
        out = p.stdout.split('\n')
        self.assertEqual((out[0], out[1].split()[1].strip('0'), out[3]), ('lo:', '', 'Network is unreachable'), p.stdout + p.stderr)
        self.assertNotEqual(out[2], '0')  # and nobody can add a link

    def test_the_script_runs_there_and_not_here(self):
        text = '. "$1"; alone; echo "rc $?"'
        p = self.net(text, HERE / 'canary-rehearse.sh', HOME=str(self.t))
        self.assertEqual(p.stdout, 'rc 0\n', p.stderr)
        links = subprocess.run(['ip', '-o', 'link'], capture_output=True, text=True).stdout.splitlines()
        if len(links) > 1:
            p = subprocess.run(['bash', '-c', text, 'x', str(HERE / 'canary-rehearse.sh')], capture_output=True, text=True, stdin=subprocess.DEVNULL)
            self.assertEqual((p.returncode, p.stdout), (2, ''))
            self.assertIn('more than the loopback', p.stderr)

    def test_a_vm_on_off_save_and_back(self):
        if not shutil.which('qemu-system-x86_64') or not shutil.which('qemu-img'):
            self.skipTest('no QEMU: canary-pair-vm.sh was not run')
        (self.t / 'v.args').write_text('# no system in it\n-machine\nq35,accel=tcg\n-m\n64\n-nic\nnone\n')
        subprocess.run(['qemu-img', 'create', '-q', '-f', 'qcow2', str(self.t / 'v.qcow2'), '8M'], check=True)
        p = self.net(VM_TEXT, VM, self.t / 'v', PAIR_OFF_S='1')
        self.assertEqual(p.stdout.splitlines(), ['back 2', 'shut off', 'save 0', 'save 2', 'on 0', 'running', 'on 2', 'save 2', 'back 2', 'off 1', 'running', 'gone', 'shut off', 'off 0', 'back 0', 'same'], p.stderr)
        self.assertIn('nothing is forced', p.stderr)


class Monitor(unittest.TestCase):
    def test_a_path_that_is_too_long_for_the_monitor(self):
        """K1: refused before QEMU begins; one byte less goes on to the next question. Bytes count, not letters."""
        t = Path(tempfile.mkdtemp(prefix='canary-mon-', dir='/tmp')).resolve()
        self.addCleanup(shutil.rmtree, t, True)
        for name, long in (('n' * (107 - len(str(t) + '/.mon')), False), ('n' * (108 - len(str(t) + '/.mon')), True), ('\u00e4' * 45, True)):
            for end in ('.qcow2', '.args'):
                (t / (name + end)).write_text('')
            p = subprocess.run(['bash', str(VM), str(t / name), 'on'], capture_output=True, text=True, env={'PATH': '/usr/bin:/bin'})
            self.assertEqual((p.returncode, 'over 107 bytes' in p.stderr), (2, long), p.stderr)


# The VM has no system that hears the power button, so the test ends it itself. `written` stands for a run's data.
VM_TEXT = r'''
do_() { bash "$1" "$2" "$3" >/dev/null; echo "$3 $?"; }
do_ "$1" "$2" back; bash "$1" "$2" state; do_ "$1" "$2" save; do_ "$1" "$2" save
qemu-img convert -O raw "$2.qcow2" "$2.before"
do_ "$1" "$2" on; bash "$1" "$2" state; do_ "$1" "$2" on; do_ "$1" "$2" save; do_ "$1" "$2" back; do_ "$1" "$2" off; bash "$1" "$2" state
p=$(cat "$2.pid"); kill "$p"; while kill -0 "$p" 2>/dev/null; do sleep 0.1; done; echo gone
echo "$p" >"$2.pid"
bash "$1" "$2" state; do_ "$1" "$2" off
qemu-io -c 'write -P 7 0 4096' "$2.qcow2" >/dev/null
do_ "$1" "$2" back
qemu-img convert -O raw "$2.qcow2" "$2.after"; cmp "$2.before" "$2.after" && echo same
'''


def frame(client, port, data, seq, back=False):
    """One Ethernet frame with a TCP segment."""
    a, b = (b'\x0a\0\0\x02', port), (b'\x0a\0\0\x01', canary_c6.PORT)
    if back:
        a, b = b, a
    tcp = struct.pack('>HHIIBBHHH', a[1], b[1], seq, 0, 5 << 4, 24, 0, 0, 0) + data
    return b'\0' * 12 + b'\x08\0' + struct.pack('>BBHHHBBH', 0x45, 0, 20 + len(tcp), 0, 0, 64, 6, 0) + a[0] + b[0] + tcp


def call(xid, proc, args):
    body = struct.pack('>IIIIII', xid, 0, 2, 100003, 3, proc) + struct.pack('>IIII', 1, 4, 9, 0) + struct.pack('>I', 0) + args
    return struct.pack('>I', len(body) | 1 << 31) + body


def opaque(b):
    return struct.pack('>I', len(b)) + b + b'\0' * (-len(b) % 4)


class C6(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-c6-'))
        self.addCleanup(shutil.rmtree, self.t, True)

    def pcap(self, frames):
        out = struct.pack('<IHHiIII', 0xa1b2c3d4, 2, 4, 0, 0, 262144, 1)
        for t, f in frames:
            out += struct.pack('<IIII', int(t), round(t % 1 * 1e6), len(f), len(f)) + f
        (self.t / 'x.pcap').write_bytes(out)
        return canary_c6.decode(str(self.t / 'x.pcap'))

    def test_the_calls_of_a_capture(self):
        fh = opaque(b'ledgerfh')
        parts = [call(1, 7, fh + struct.pack('>QII', 0, 200, 2) + opaque(b'x' * 200)),
                 call(2, 7, fh + struct.pack('>QII', 100, 150, 0) + opaque(b'y' * 150)),
                 call(3, 8, opaque(b'dir') + opaque(b'tmp-1') + struct.pack('>IQ', 2, 5)),
                 call(4, 2, fh + struct.pack('>IIIIII', 1, 0o600, 0, 0, 0, 1) + struct.pack('>III', 2, 7, 7) + struct.pack('>I', 0)),
                 call(5, 6, fh + struct.pack('>QI', 4096, 65536))]
        stream, cut = b''.join(parts), 131
        reply = struct.pack('>IIIIIII', 24 | 1 << 31, 2, 1, 0, 0, 0, 0)
        # The segments come out of order, one twice, and the numbers pass 2**32.
        base = 2 ** 32 - 50
        segs = [(10.0 + i / 100, frame(1, 900, stream[at:at + cut], (base + at) % 2 ** 32)) for i, at in enumerate(range(0, len(stream), cut))]
        segs[1], segs[2] = (segs[1][0], segs[2][1]), (segs[2][0], segs[1][1])
        got = self.pcap(segs + [segs[0], (10.5, frame(1, 900, reply, 77, back=True))])
        self.assertEqual([c['proc'] for c in got], ['WRITE', 'WRITE', 'CREATE', 'SETATTR', 'READ'])
        self.assertEqual([(c['offset'], c['count'], c['stable'], c['over_old_data']) for c in got[:2]], [(0, 200, 'FILE_SYNC', False), (100, 150, 'UNSTABLE', True)])
        self.assertEqual((got[2]['how'], got[2]['name'], got[3]['sets'], got[4]['count']), ('EXCLUSIVE', 'tmp-1', ['mode', 'atime:server', 'mtime:client'], 65536))
        self.assertTrue(300 < got[1]['wait_ms'] <= 500 and got[0]['wait_ms'] is None, got[:2])

    def test_mountstats_and_mountinfo(self):
        text = ('device a mounted on /r/mnt-b with fstype nfs statvers=1.1\n\t        READ: 9 9 0 1 1 1 1 1 0\n'
                'device a mounted on /r/mnt-a with fstype nfs statvers=1.1\n\tage:\t5\n\tper-op statistics\n\t        NULL: 0 0 0 0 0 0 0 0 0\n'
                '\t       WRITE: 4 6 1 800 500 1 20 30 0\n')
        self.assertEqual(canary_c6.mountstats(text, '/r/mnt-a'), {'WRITE': [4, 2, 1, 30]})
        info = '36 35 0:55 / /r/mnt-a rw,nosuid - nfs 1.2.3.4:/x rw,vers=3,hard,nocto\n'
        self.assertEqual(canary_c6.options(info, '/r/mnt-a'), ['hard', 'nocto', 'nosuid', 'rw', 'vers=3'])

    def test_the_lists(self):
        out = canary_c6.lists(str(self.t / 'lists'))
        self.assertTrue(out['new_seen_by_its_name'])
        self.assertEqual((out['nfs_name'], out['after_the_close']), (False, []))  # a local file system has no .nfs name
        self.assertFalse((self.t / 'lists').exists())

    # The client and f3: the tool's own remote actions run here, but for the capture, the units and the mount.
    SSH = r"""#!/usr/bin/env python3
import os, re, subprocess, sys
T = os.environ['T']
host, cmd = sys.argv[-2:]
use = T + '/use'
if 'metrics' in cmd:
    n = open(T + '/r/run/hfs-c6/acks.log').read().count('\nEND ')
    print('homelabfs_history_use{node="x",limit="operations"} %d' % (n * int(open(use).read())))
elif ' stats ' in cmd:  # there is no NFS mount here
    n = open(T + '/r/run/hfs-c6/acks.log').read().count('\nEND ')
    print('{"COMMIT": [%d, 0, 0, 5]}' % n)
elif 'ip -o link' in cmd:
    print('eth9')
elif 'systemctl stop' in cmd:
    pass
else:
    cmd = re.sub(r'(?<![A-Za-z0-9.])(/var/tmp|/run)/', T + r'/r\1/', cmd)
    sys.exit(subprocess.run(['sh', '-c', cmd], env=dict(os.environ, PATH=T + '/bin:/usr/bin:/bin')).returncode)
"""

    def whole(self, use):
        r = self.t / ('r/var/tmp/hfs-nfs7-canary-20270101-r1')
        (r / 'mnt-a').mkdir(parents=True)
        (r / 'bin').mkdir()
        (self.t / 'r/run').mkdir()
        (r / 'holder.pid').write_text('1\n')
        (self.t / 'use').write_text(str(use))
        # The real client refuses a directory that is no NFS mount; this one asks for none and reads through the cache.
        text = (HERE / 'canary-client.py').read_text()
        text, n = re.subn(r"('--buffered', action='store_true')", r"\1, default=True", text)
        base = (HERE / 'nfs7-client.py').read_text()
        self.assertEqual((n, base.count('\nREQUIRE_MOUNT = True\n')), (1, 1))
        (r / 'bin/canary-client.py').write_text(text)
        (r / 'bin/nfs7-client.py').write_text(base.replace('\nREQUIRE_MOUNT = True\n', '\nREQUIRE_MOUNT = None\n'))
        (self.t / 'wire.py').write_text(WIRE)
        stubs = {'ssh': self.SSH, 'nsenter': '#!/bin/sh\nwhile [ "$1" != -- ]; do shift; done\nshift\nexec "$@"\n',
                 'systemd-run': PLAYED_UNIT, 'python3': '#!/bin/sh\nexec %s "$@"\n' % sys.executable}
        (self.t / 'bin').mkdir()
        for name, body in stubs.items():
            (self.t / 'bin' / name).write_text(body)
            (self.t / 'bin' / name).chmod(0o755)
        env = dict(os.environ, T=str(self.t), PATH='%s/bin:%s' % (self.t, os.environ['PATH']), C6_INTERVAL_S='3', C6_LATER_S='0', C6_SETTLE_S='0', C6_POLL_S='0.2',
                   HERE=str(HERE))
        p = subprocess.run([sys.executable, '-B', str(HERE / 'canary_c6.py'), 'run', 'canary-20270101-r1', str(self.t / 'out')], env=env, text=True, capture_output=True)
        line = p.stdout.splitlines()[-1]
        self.assertTrue(line.startswith('RESULT {'), p.stdout + p.stderr)
        return p.returncode, json.loads(line[7:])

    def test_the_whole_and_the_budget(self):
        rc, out = self.whole(use=16)
        self.assertEqual((rc, out.get('why'), out['measured']), (1, None, True), out)  # over: this mount is not hard
        self.assertEqual(out['over'], ['the mount is not hard'])
        self.assertEqual((out['plain_round']['operations'], out['checked_round']['operations'], out['later']['operations']), (16, 16, 0))
        self.assertEqual(out['odd_check'], {'listed': [], 'verdict_with_it': 'pass', 'verdict_after_it': 'pass'})
        self.assertEqual([c['proc'] for c in out['wire_round_2']['calls']], ['COMMIT'])
        self.assertFalse((self.t / 'r/run/hfs-c6').exists())

    def test_over_the_budget(self):
        rc, out = self.whole(use=41)
        self.assertEqual((rc, len(out['over'])), (1, 3), out)

    def test_nothing_is_said_when_something_was_not_read(self):
        (self.t / 'out').mkdir()
        p = subprocess.run([sys.executable, '-B', str(HERE / 'canary_c6.py'), 'run', 'canary-20270101-r1', str(self.t / 'new')], text=True, capture_output=True,
                           env={'PATH': str(self.t)})
        self.assertEqual((p.returncode, json.loads(p.stdout.splitlines()[-1][7:])['measured']), (3, False))


# systemd-run of the C6 tests: the rounds run for real, locally; the capture is one COMMIT in each round.
PLAYED_UNIT = r'''#!/usr/bin/env python3
import os, subprocess, sys
T = os.environ['T']
a = [w for w in sys.argv[1:] if not w.startswith('--')] if 'capture' in sys.argv else sys.argv[4:]
null = open(os.devnull, 'r+')
if 'capture' in sys.argv:
    a = [sys.executable, '-B', T + '/wire.py', T]
else:
    a = [w.replace(' /run/', ' ' + T + '/r/run/') for w in a]
    a = [T + '/r' + w if w.startswith('/run/') else w for w in a] + ['--buffered']
subprocess.Popen(a, stdin=null, stdout=null, stderr=null, start_new_session=True)
'''


WIRE = r"""import os, struct, sys, time
sys.path[:0] = [os.environ['HERE']]
import test_canary_rehearse as t
at = sys.argv[1] + '/r/run/hfs-c6/'
open(at + 'wire.pcap', 'wb').write(struct.pack('<IHHiIII', 0xa1b2c3d4, 2, 4, 0, 0, 262144, 1))
seen, seq = 0, 1
while os.path.isdir(at):
    text = open(at + 'acks.log').read() if os.path.exists(at + 'acks.log') else ''
    begun = [float(l.split()[4]) for l in text.splitlines(True) if l.startswith('INTENT ') and l.endswith('\n')]
    for now in begun[seen:]:  # with the round's own time: this process may be slow
        seen += 1
        data = t.call(seen, 21, t.opaque(b'fh') + bytes(12))
        f = t.frame(1, 900, data, seq)
        seq += len(data)
        open(at + 'wire.pcap', 'ab').write(struct.pack('<IIII', int(now), int(now % 1 * 1e6), len(f), len(f)) + f)
    time.sleep(0.002)
"""


class Static(unittest.TestCase):
    def test_the_page_names_everything_that_is_played(self):
        page = PAGE.read_text()
        rows = ['| %s | %s | %s |' % row for row in cr.PLAYED]
        self.assertIn('\n'.join(rows) + '\n', page)
        table = page[page.index(rows[0]):]
        self.assertEqual(len(table[:table.index('\n\n')].splitlines()), len(rows))
        functions = set(re.findall(r'(?m)^(\w+)\(\) \{', cr.PRELUDE)) - {'hfs_state', 'hfs_runs', 'hfs_ask'}
        self.assertEqual(functions, {'vm', 'zrepl', 'swapinfo', 'sysctl', 'ps', 'ls'})

    def test_functions_are_short(self):
        for f in ('canary-rehearse.sh', 'canary-pair-vm.sh', 'canary_pair.py', 'canary_rehearse.py', 'canary_c6.py', 'canary_sheet.py'):
            at = None
            lines = (HERE / f).read_text().splitlines()
            for i, line in enumerate(lines + ['end']):
                if at is not None and (line == '}' or (f.endswith('.py') and line and not line[0].isspace() and line[0] not in ')\'')):
                    self.assertLess(i - at[0], 50, (f, at[1]))
                    at = None
                m = re.match(r'(?:def )?(\w+)\(.*(?:\{|:)$', line)
                if m:
                    at = (i, m[1])

    def test_shellcheck(self):
        if not shutil.which('shellcheck'):
            self.skipTest('shellcheck is not installed: the lint of the scripts did not run')
        p = subprocess.run(['shellcheck', '-x', '-P', str(HERE), '-e', 'SC2015', '-S', 'warning', str(HERE / 'canary-rehearse.sh'), str(NET), str(VM)], capture_output=True, text=True)
        self.assertEqual(p.stdout, '')


if __name__ == '__main__':
    unittest.main()
