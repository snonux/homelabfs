"""The driver's steps around the daemon and its watcher (task tk5, CN5 with CN7): watch, look,
unwatch, driver.log, taken.list and the plan's numbers. docs/design/Canary-plan/04-driver.md,
"The daemon and its watcher". No host: nfs7-serve.sh and canary-watch.sh are played as changes
of files below the played f3, with their last lines; a cut is played before and after every
changing call. Nothing assumes the order of a directory's list or root's rights:

    python3 -B -m unittest discover -s tools/lab -p test_canary_watchsteps.py -v
"""
import hashlib
import json
import re
import unittest

import canary_eval as ev
import test_canary_steps as cs
from test_canary_steps import HERE, RUN

DS = 'zroot/hfs-canary/' + RUN
RUNDIR = 'var/tmp/hfs-nfs7-' + RUN
VOL = RUNDIR + '/canary'
W = RUNDIR + '/watcher'

# The played daemon and watcher: files below the run's directory on f3.
#   canary/alive      a daemon of this lifetime lives        canary/deadman   its dead-man runs
#   canary/failed     nfs7-serve.sh fail reached it          watcher/lock     a watcher runs
# $T/hoststate/f3/watch-status, if it is there, is what `canary-watch.sh status` prints.
# The played PIDs have seven digits: a Linux machine with pid_max 4194304 gives such, and FreeBSD's ps knows none over 99999.
PLAYS = r'''
def serve():
    name = words[words.index('--name') + 1]
    vol = rundir + '/' + name
    alive = os.path.exists(vol + '/alive')
    if words[0] == 'logs':
        return print('2026-12-25T10:00:01Z ready\nLOGS END')
    if words[0] == 'status':
        lives = len([d for d in os.listdir(vol) if d.startswith('life-')]) if os.path.isdir(vol) else 0
        print('VOLUME %s\nJAIL up\nLIFETIME life-%d MODE run' % (vol, lives))
        print('ALIVE yes PID 419910\nRSS 20000' if alive else 'ALIVE no\nRSS -')
        print('SWAP 0\nREADY {"fail_for_good":true}')
        if alive:
            print('NFSSTATUS {"serving":%s,"domain_closed":false,"binary_sha256":"%s","logical_bytes":67108864}' % (
                'false' if os.path.exists(vol + '/failed') else 'true', open(rundir + '/bin.sha256').read().strip()))
        return print('HEARTBEAT age 3 s')
    if '--apply' not in words:
        return print('RESULT DRY RUN %s: nothing was done' % words[0])
    note(rundir, 'serve.journal', '%s intent %s' % (name, words[0]))
    if words[0] == 'volume-init':
        if not os.access(rundir + '/bin/homelabfs', os.X_OK) or 'hfsnfs7' not in state('jls') or os.path.exists(vol):
            sys.exit(print('FAIL volume-init: no binary, no jail, or the volume exists') or 1)
        os.mkdir(vol)
        open(rundir + '/bin.sha256', 'w').write(words[words.index('--bin-sha') + 1] + '\n')
        print('PASS volume-init ' + vol)
    elif words[0] == 'mark':
        open(vol + ('/PASSED' if '--passed' in words else '/FAILED'), 'w').close()
    elif words[0] == 'cleanup':
        if os.path.isdir(vol):
            if not os.path.exists(vol + '/PASSED') or os.path.exists(vol + '/FAILED'):
                sys.exit(print('REFUSED %s is not a passed volume; kept for inspection' % vol) or 2)
            shutil.rmtree(vol)
    elif words[0] == 'start':
        if alive or not os.path.isdir(vol):
            sys.exit(print('REFUSED lifetime still runs; stop it first, or no volume') or 2)
        os.mkdir('%s/life-%d' % (vol, len([d for d in os.listdir(vol) if d.startswith('life-')]) + 1))
        for f in ('alive', 'deadman', 'heartbeat'):
            open(vol + '/' + f, 'w').close()
        state('ps', add='  419900 /bin/sh %s/bin/nfs7-serve.sh deadman --run %s --name %s --apply' % (rundir.replace(root, ''), run, name))
        state('ps', add='  419910 %s/bin/homelabfs nfs-serve --config %s/config.json --disposable-validation' % (rundir.replace(root, ''), vol.replace(root, '')))
        print('+ lifetime: in jail hfsnfs7')
    elif words[0] == 'heartbeat':
        open(vol + '/heartbeat', 'w').close()
    elif words[0] == 'fail':
        if not alive:
            sys.exit(print('REFUSED no live nfs-serve of ' + vol) or 2)
        if os.path.exists(vol + '/fail-blind'):  # its ps gave no answer: it finds no daemon, though one lives
            sys.exit(print('REFUSED no live nfs-serve of ' + vol) or 2)
        if os.path.exists(vol + '/fail-late'):  # the daemon died after look's last reading
            os.unlink(vol + '/alive')
            sys.exit(print('REFUSED no live nfs-serve of ' + vol) or 2)
        if os.path.exists(vol + '/fail-refuses'):
            sys.exit(print('REFUSED the daemon is not proved at this moment: no signal') or 2)
        open(vol + '/failed', 'w').close()
    elif words[0] == 'stop':
        if '--pin' not in words:
            sys.exit(print('REFUSED stop needs --pin clear|held') or 2)
        if not alive:
            return print('no live lifetime')
        for f in ('alive', 'deadman'):
            os.unlink(vol + '/' + f)
        for l in list(state('ps')):
            if ' deadman --run ' in l or ' nfs-serve --config ' in l:
                state('ps', drop=l)
        print('exit status 0')

def watch():
    w, vol = rundir + '/watcher', rundir + '/' + words[words.index('--name') + 1]
    minutes, runs = w + '/minutes.jsonl', os.path.isdir(w + '/lock')
    line = '  419950 /bin/sh %s/bin/canary-watch.sh run --run %s --name canary --apply' % (rundir.replace(root, ''), run)
    if words[0] == 'status':
        over = '%s/hoststate/f3/watch-status' % T
        if os.path.exists(over):
            sys.stdout.write(open(over).read())
            return
        dm = os.path.exists(vol + '/deadman')
        def of(name):
            return open(w + '/' + name).read().strip() if os.path.exists(w + '/' + name) else 'no'
        print('WATCHER %s\nEND - NOW 1\nSTATE -' % ('runs PID 419950' if runs else 'no'))
        print('ENDED %s\nNOTENDED %s\nREADONLY %s\nSWAPWARNING %s' % (of('ended'), of('not-ended'), of('read-only'), of('swap-warning')))
        print('DEADMAN %s\nLOCK free\nHEARTBEAT 4 s old; the dead-man\'s time is 120 s' % ('runs PID 419900' if dm else 'not seen (deadman.pid: none)'))
        print('GUARD ' + ('the watcher' + ('' if dm else '; NO dead-man behind it') if runs else
                          'the dead-man only: the watcher does not run' if dm else 'nobody: the watcher does not run and no dead-man is seen: end the canary by hand'))
        return print('LAST -')
    if '--apply' not in words:
        return print('RESULT DRY RUN %s: nothing was done' % words[0])
    if words[0] == 'start':
        for f in ('nfs7-serve.sh', 'canary-watch.sh'):
            if not os.path.isfile(rundir + '/bin/' + f):
                sys.exit(print('REFUSED %s must be staged' % f) or 2)
        if runs or os.path.exists(w + '/ended') or not os.path.exists(vol + '/deadman') or os.path.exists(vol + '/no-watcher'):
            sys.exit(print('REFUSED a watcher runs, the volume was ended, or no dead-man is seen') or 2)
        os.makedirs(w + '/lock', exist_ok=True)
        if '--end' in words:
            open(w + '/end', 'w').write(words[words.index('--end') + 1] + '\n')
        open(w + '/dataset', 'w').write(words[words.index('--dataset') + 1] + '\n')
        with open(minutes, 'a') as f:
            f.write('{"at":"2026-12-25T10:00:00Z","heartbeat":true}\n')
        os.makedirs(w + '/metrics', exist_ok=True)  # as the real watcher: a directory with the one file of the node
        open(w + '/metrics/homelabfs-node.prom', 'w').write('homelabfs_history_use{limit="operations"} 12\n')
        open(w + '/watcher.log', 'a').write('began\n')
        state('ps', add=line)
        print('PASS watcher 419950 of %s runs' % run)
    elif words[0] == 'stop':
        if not os.path.isdir(w):
            sys.exit(print('REFUSED no watcher directory ' + w) or 2)
        open(w + '/stop', 'w').close()
        if runs:
            os.rmdir(w + '/lock')
        state('ps', drop=line)
        print('PASS no watcher of %s runs' % run)
    elif words[0] == 'finish':
        if runs or not os.path.exists(minutes):
            sys.exit(print('REFUSED a watcher runs, or no minutes') or 2)
        text = open(minutes).read()
        if text.splitlines()[-1].startswith('{"end":'):
            sys.exit(print('REFUSED %s has its end line' % minutes) or 2)
        open(minutes, 'a').write('{"end":"2026-12-25T11:00:00Z","minutes":%d,"run":"%s"}\n' % (len(text.splitlines()), run))
        print('+ end line')
'''
A = cs.HOSTS.index('def serve():')
B = cs.HOSTS.index('def own_text():')
HOSTS = (cs.HOSTS[:A] + PLAYS.lstrip('\n') + '\n' + cs.HOSTS[B:]).replace(
    "elif host == 'f3' and words and '# nfs7-serve.sh' in head:",
    "elif host == 'f3' and words and '# canary-watch.sh' in head:\n    key, play = 'watch-' + words[0], watch\nelif host == 'f3' and words and '# nfs7-serve.sh' in head:")
assert 'watch-' in HOSTS
WATCH = ('start', 'heartbeat', 'watch-start')
UNWATCH = ('watch-stop', 'stop', 'watch-finish')
CHANGING = cs.CHANGING | set(WATCH) | set(UNWATCH) | {'fail', 'stage-canary-watch.sh'}
STATUS = ('WATCHER runs PID 419950\nEND - NOW 1\nSTATE -\nENDED no\nNOTENDED no\nREADONLY no\nSWAPWARNING no\nDEADMAN runs PID 419900\nLOCK free\n'
          "HEARTBEAT 4 s old; the dead-man's time is 120 s\nGUARD the watcher\nLAST -\n")


def setUpModule():
    cs.setUpModule()


class Rig(cs.Steps):
    def setUp(self):
        super().setUp()
        self.env['CANARY_LOOK_S'] = '1'  # between two readings of look; 5 s on the lab
        (self.t / 'bin/ssh').write_text(HOSTS)
        (self.t / 'bin/ssh').chmod(0o755)

    def act(self, *args, **kw):
        p = super().act(*args, **kw)
        p.changing = [s[0] for s in p.steps if s[0] in CHANGING]
        return p

    def f3(self, name):
        return self.t / 'f3root' / name

    def serving(self):
        """(a daemon lives, a watcher runs) on the played f3."""
        return self.f3(VOL + '/alive').exists(), self.f3(W + '/lock').is_dir()

    def watched(self):
        self.prepared()
        p = self.act('watch', '--apply')
        self.assertEqual((p.returncode, p.last[:len('RESULT PASS watch ' + RUN)]), (0, 'RESULT PASS watch ' + RUN), p.stdout + p.stderr)
        self.assertEqual(self.serving(), (True, True))
        return p

    def status(self, **change):
        """The watcher's status with these lines in place of the good ones."""
        text = STATUS
        for key, value in change.items():
            text = re.sub(r'(?m)^%s .*$' % key, '%s %s' % (key, value), text)
        (self.t / 'hoststate/f3/watch-status').write_text(text)

    def kept(self, why=''):
        """cleanup after a daemon served: nothing runs, the volume is kept, the run is owed."""
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT KEPT cleanup'), '%s\n%s%s' % (why, p.stdout, p.stderr))
        self.assertEqual(self.serving(), (False, False), why)
        self.assertEqual((self.t / 'hoststate/f3/ps').read_text(), '', why)
        return p

    def log(self):
        return (self.e / 'driver.log').read_text().splitlines()

    def taken(self):
        rows = {}
        for line in (self.e / 'taken.list').read_text().splitlines():
            m = re.fullmatch(r'(%s) (\S+) ([0-9a-f]{64})  ([A-Za-z0-9._/-]+)' % ev.ISO, line)
            self.assertTrue(m and m[4] not in rows and m[2] == RUN, line)
            self.assertEqual(hashlib.sha256((self.e / m[4]).read_bytes()).hexdigest(), m[3], line)
            rows[m[4]] = m[3]
        return rows


class Plan(Rig):
    def test_the_plan_has_the_numbers_that_the_evidence_reads(self):
        plan = json.loads((self.e / 'plan.json').read_text())
        self.assertEqual((plan['watch_hours'], plan['pace_seconds'], plan['min_rounds']), (24, 300, 259))
        self.assertEqual(plan['binary_sha256'], plan['artifacts']['homelabfs'])
        self.assertEqual(plan['artifacts']['canary-watch.sh'], cs.sha(HERE / 'canary-watch.sh'))
        self.assertIn('canary-watchsteps.sh', plan['artifacts'])
        for key in ('min_rounds', 'watch_hours', 'pace_seconds'):  # as canary_eval.py's part `plan` asks
            self.assertTrue(ev.whole_number(plan[key]), key)
        shipped = json.loads((HERE.parent.parent / 'docs/lab/canary-values.json').read_text())
        self.assertEqual([shipped[k] for k in ('watch_hours', 'pace_seconds', 'min_rounds')], [24, 300, 259])

    def planned_with(self, **values):
        for f in ('plan.json', 'plan.sha256'):
            (self.e / f).unlink(missing_ok=True)
        cs.shutil.rmtree(self.e / 'reviewed', ignore_errors=True)
        f = self.repo / 'docs/lab/canary-values.json'
        v = {k: x for k, x in json.loads(f.read_text()).items() if k not in ('watch_hours', 'pace_seconds', 'min_rounds')}
        f.write_text(json.dumps(dict(v, **values)))
        return self.do('plan', '--bin', str(self.bin), '--suite', str(self.suite), '--apply')

    def test_numbers_out_of_their_range_refuse_the_plan(self):
        for bad in ({'watch_hours': 26}, {'watch_hours': 0}, {'watch_hours': '24'}, {'pace_seconds': 0}, {'pace_seconds': 3601}, {'pace_seconds': 4.5},
                    {'min_rounds': 0}, {'min_rounds': 301}, {'watch_hours': True}):
            with self.subTest(bad):
                p = self.planned_with(**bad)
                self.assertEqual((p.returncode, (self.e / 'plan.json').exists()), (2, False), p.stdout + p.stderr)
                self.assertIn('is no whole number in its range', p.stderr)
        for values, want in (({}, (24, 300, 259)), ({'watch_hours': 1}, (1, 300, 10)), ({'watch_hours': 25, 'pace_seconds': 60}, (25, 60, 300)),
                             ({'watch_hours': 1, 'pace_seconds': 3600}, (1, 3600, 1)), ({'watch_hours': 2, 'min_rounds': 7}, (2, 300, 7))):
            with self.subTest(values):
                p = self.planned_with(**values)
                self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
                plan = json.loads((self.e / 'plan.json').read_text())
                self.assertEqual((plan['watch_hours'], plan['pace_seconds'], plan['min_rounds']), want)

    def test_prepare_stages_the_watcher_and_cleanup_takes_it(self):
        self.prepared()
        staged = self.f3(RUNDIR + '/bin/canary-watch.sh')
        self.assertEqual(cs.sha(staged), cs.sha(HERE / 'canary-watch.sh'))
        self.assertEqual(staged.stat().st_mode & 0o777, 0o600)
        p = self.cleaned()
        self.assertEqual(self.log()[-1], p.last)
        self.assertIn(RUN, p.last.split())  # the run as a word of its own, as canary_eval.py reads the last line
        self.assertEqual({m for line in self.log() for m in ev.RUN.findall(line)}, {RUN})
        self.assertEqual(sorted(self.taken()), ['state-after.json', 'state-before.json'])  # the hosts before and after; no daemon ran: nothing else to take

    def test_a_cut_staging_of_the_watcher(self):
        p = self.act('prepare', '--apply', kill='stage-canary-watch.sh 1 cut')
        self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
        self.assertTrue(self.f3(RUNDIR + '/bin/canary-watch.sh.part').exists())
        self.cleaned()


class Log(Rig):
    def test_only_applied_actions_write_the_log(self):
        for args in (('check',), ('prepare',), ('status',), ('state',), ('cleanup',)):
            self.act(*args)
        self.assertFalse((self.e / 'driver.log').exists())
        self.prepared()
        heads = [l for l in self.log() if l.startswith('== ')]
        self.assertEqual(len(heads), 1)
        self.assertRegex(heads[0], r'^== %s prepare %s$' % (ev.ISO, RUN))
        self.assertRegex(self.log()[-1], '^RESULT PASS prepare')
        n = len(self.log())
        for args in (('cleanup',), ('watch',), ('status',)):
            self.act(*args)
        self.assertEqual(len(self.log()), n)
        self.cleaned()
        n = len(self.log())
        for args in (('cleanup', '--apply'), ('cleanup',), ('watch', '--apply'), ('look',)):  # a closed run writes nothing more
            self.assertEqual(self.act(*args).returncode, 2)
        self.assertEqual(len(self.log()), n)


class Watch(Rig):
    def test_a_volume_that_failed_while_the_watcher_came_is_no_pass(self):
        """Review of 3m5, V2: the dead-man fired after a slow start, a second before `watch` said PASS. The daemon is asked again at the end."""
        self.prepared()
        ssh = (self.t / 'bin/ssh').read_text()
        old = "        print('PASS watcher 419950 of %s runs' % run)\n"
        self.assertEqual(ssh.count(old), 1)
        (self.t / 'bin/ssh').write_text(ssh.replace(old, "        open(vol + '/failed', 'w').close()\n" + old))
        p = self.act('watch', '--apply')
        self.assertEqual((p.returncode, p.last[:17]), (1, 'RESULT STOP watch'), p.stdout + p.stderr)
        self.assertIn('the daemon does not serve', ''.join(f.read_text() for f in (self.e / 'watch').glob('*watcher*.txt')))
        self.assertFalse(self.serving()[0])
        self.assertEqual(self.act('cleanup', '--apply').last[:19], 'RESULT KEPT cleanup')

    def test_a_ps_without_an_answer_is_asked_again(self):
        """ALIVE unknown (the watcher asks ps the same at that moment) is no dead daemon, after the start and after the watcher's."""
        self.prepared()
        ssh = (self.t / 'bin/ssh').read_text()
        old = "        print('ALIVE yes PID 419910\\nRSS 20000' if alive else 'ALIVE no\\nRSS -')\n"
        self.assertEqual(ssh.count(old), 1)
        (self.t / 'bin/ssh').write_text(ssh.replace(old, """        turn = T + '/asked'
        n = int(open(turn).read()) + 1 if os.path.exists(turn) else 1
        open(turn, 'w').write(str(n))
        print('ALIVE unknown (no reading)\\nRSS -' if n % 2 else 'ALIVE yes PID 419910\\nRSS 20000' if alive else 'ALIVE no\\nRSS -')
"""))
        p = self.act('watch', '--apply')
        self.assertEqual((p.returncode, p.last[:17]), (0, 'RESULT PASS watch'), p.stdout + p.stderr)
        self.assertEqual((self.t / 'asked').read_text(), '4')

    def test_watch_starts_the_daemon_and_at_once_its_watcher(self):
        p = self.watched()
        self.assertEqual(p.changing, list(WATCH))
        self.assertTrue(all(s[1] == 'held' for s in p.steps if s[0] in WATCH))
        j = self.journal()
        self.assertEqual([l for l in j if l.split()[0] in ('intent', 'result') and ('daemon' in l or 'watcher' in l)],
                         ['intent daemon', 'result daemon rc=0', 'intent watcher', 'result watcher rc=0'])
        end = int(re.fullmatch(r'watching end=(\d+)', j[-1])[1])
        self.assertAlmostEqual(end, cs.time.time() + 25 * 3600, delta=120)  # the plan's 24 h and one for the clean end
        self.assertEqual(self.f3(W + '/end').read_text().strip(), str(end))
        self.assertEqual(self.f3(W + '/dataset').read_text().strip(), DS)
        status = json.loads((self.e / 'nfs-status.json').read_text())
        self.assertEqual((status['serving'], status['logical_bytes'], status['binary_sha256']), (True, 67108864, cs.sha(self.bin)))
        self.assertEqual(sorted(self.taken()), ['nfs-status.json', 'state-before.json'])
        self.assertEqual(self.log()[-1], p.last)
        p = self.act('look')
        self.assertEqual((p.returncode, p.last[:16], p.changing), (0, 'RESULT GOOD look', []), p.stdout + p.stderr)

    def test_watch_without_apply_changes_nothing(self):
        self.prepared()
        now, j = self.hosts_now(), self.journal()
        p = self.act('watch')
        self.assertEqual((p.returncode, p.last, p.steps), (3, 'RESULT DRY RUN watch: nothing was changed', []))
        self.assertEqual((self.hosts_now(), self.journal()), (now, j))

    def test_when_watch_is_refused(self):
        for action in ('watch', 'look', 'unwatch'):
            p = self.act(action, '--apply')  # no prepare
            self.assertEqual((p.returncode, p.steps), (2, []), action)
        self.act('prepare', '--apply', kill='volume-init 1 fail')  # a prepare that did not pass
        self.assertEqual(self.act('watch', '--apply').returncode, 2)
        self.cleaned()
        self.back('planned')
        self.watched()
        p = self.act('watch', '--apply')  # once
        self.assertEqual((p.returncode, p.steps), (2, []))
        self.assertIn('watch runs once', p.stderr)
        self.back('planned')
        self.prepared()
        self.act('cleanup', '--apply', kill='net-rollback 1 before')
        p = self.act('watch', '--apply')  # after a cleanup began
        self.assertEqual((p.returncode, p.steps), (2, []))
        self.cleaned()

    def test_no_daemon_stays_without_its_watcher(self):
        """The watcher is refused, fails, gives another last line, or does not say that it guards: the daemon is stopped at once."""
        self.prepared()
        self.save('prepared')
        for name, kill, mark in (('refused', None, 'no-watcher'), ('fails', 'watch-start 1 fail', None), ('the heartbeat fails', 'heartbeat 1 fail', None)):
            with self.subTest(name):
                self.back('prepared')
                if mark:
                    self.f3(VOL + '/' + mark).write_text('')
                p = self.act('watch', '--apply', kill=kill)
                self.assertEqual((p.returncode, p.last[:17]), (1, 'RESULT STOP watch'), p.stdout + p.stderr)
                self.assertEqual((p.changing[-1], self.serving()), ('stop', (False, False)))
                self.assertIn('intent daemon-stop', self.journal())
                self.assertEqual(self.act('watch', '--apply').returncode, 2)
                self.kept(name)
        self.back('prepared')
        self.status(GUARD='the watcher; NO dead-man behind it')
        p = self.act('watch', '--apply')
        self.assertEqual((p.returncode, p.changing[-1], self.f3(VOL + '/alive').exists()), (1, 'stop', False), p.stdout)
        self.kept('a watcher without a dead-man')

    def test_a_stop_that_does_not_come_through_reads_the_host_before_it_names_the_dead_man(self):
        """Review 5, F4: a lost start may have left a daemon without a dead-man; the driver says what the host shows."""
        self.prepared()
        self.f3(VOL + '/alive').write_text('')  # the play's start refuses: a lifetime runs
        self.save('alive')
        for status, said in ((dict(), r'Its dead-man runs \(DEADMAN runs PID 419900\): the dead-man ends the volume 120 s after the last heartbeat'),
                             (dict(DEADMAN='not seen (deadman.pid: none)'), r'NO dead-man is seen \(DEADMAN not seen \(deadman.pid: none\)\): if a daemon runs, nobody ends it. AT ONCE: bash \S+ look .* --apply'),
                             (None, r'f3 was not read \(.*\): whether the dead-man ends the volume is not known. As soon as f3 answers: bash \S+ look ')):
            with self.subTest(said[:20]):
                self.back('alive')
                if status is None:
                    (self.t / 'hoststate/f3/watch-status').write_text('FAILED ps\n')
                else:
                    self.status(**status)
                p = self.act('watch', '--apply', kill='stop 1 fail')
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertRegex(p.stdout, 'the daemon was NOT stopped by the driver[.,] .*' + said)

    def test_a_daemon_that_does_not_come(self):
        self.prepared()
        p = self.act('watch', '--apply', kill='start 1 fail')
        self.assertEqual((p.returncode, p.changing, self.serving()), (1, ['start', 'stop'], (False, False)), p.stdout)
        self.cleaned()  # no lifetime ever served: the volume goes, the run ends clean
        self.assertRegex(self.log()[-1], r'^RESULT PASS cleanup %s \(' % RUN)


class Cuts(Rig):
    """A cut between two steps: the driver is killed before or after each changing call, or loses it. Then cleanup."""

    def cut(self, action, keys, ends):
        self.save('ready')
        for key in keys:
            for mode in ('before', 'after', 'lost', 'hang-after'):
                with self.subTest(action + ' ' + key + ' ' + mode):
                    self.back('ready')
                    p = self.act(action, '--apply', kill='%s 1 %s' % (key, mode), CANARY_CALL_S='15')
                    self.assertNotEqual(p.returncode, 0, p.stdout + p.stderr)
                    j = self.journal()
                    self.assertTrue(any(l.startswith('intent ') for l in j[-3:]) or j[-1].startswith(('not-known', 'result')), j[-3:])  # the intent is on the disk first
                    ends(key + ' ' + mode)

    def test_watch_cut_at_each_call(self):
        self.prepared()

        def ends(why):
            if not self.f3(VOL + '/life-1').exists():
                self.cleaned()  # the daemon never began
                return
            self.assertEqual(self.act('watch', '--apply').returncode, 2, why)  # never a second daemon
            self.kept(why)
        self.cut('watch', WATCH, ends)

    def test_unwatch_cut_at_each_call(self):
        self.watched()

        def ends(why):
            p = self.act('unwatch', '--apply')  # the same command goes on
            self.assertEqual((p.returncode, p.last[:len('RESULT PASS unwatch ' + RUN)]), (0, 'RESULT PASS unwatch ' + RUN), '%s\n%s%s' % (why, p.stdout, p.stderr))
            self.assertEqual(self.serving(), (False, False))
            self.assertEqual(len(re.findall('"end"', (self.e / 'watcher/minutes.jsonl').read_text())), 1, why)
            self.kept(why)
        self.cut('unwatch', UNWATCH, ends)

    def test_unwatch_cut_and_then_cleanup_alone(self):
        self.watched()
        self.cut('unwatch', UNWATCH, self.kept)

    def test_look_cut_at_its_fail(self):
        self.watched()
        self.status(GUARD='nobody: the watcher does not run and no dead-man is seen: end the canary by hand', WATCHER='no')
        self.cut('look', ('fail',), self.kept)

    def test_cleanup_with_a_watcher_cut_at_each_call(self):
        self.watched()
        self.save('ready')
        for key in ('watch-stop', 'stop', 'net-rollback', 'jail-rollback'):
            for mode in ('before', 'after'):
                with self.subTest(key + ' ' + mode):
                    self.back('ready')
                    self.act('cleanup', '--apply', kill='%s 1 %s' % (key, mode))
                    self.kept(key + ' ' + mode)


class Look(Rig):
    def looks(self, rc, last, changing=(), apply=False, **status):
        self.status(**status)
        p = self.act('look', *(['--apply'] if apply else []))
        self.assertEqual((p.returncode, p.changing), (rc, list(changing)), p.stdout + p.stderr)
        self.assertRegex(p.last, last)
        return p

    BAD = ((dict(NOTENDED='2026-12-25T10:00:00Z another process has the PID'), 'the watcher could not end the volume'),
           (dict(GUARD='nobody: the watcher does not run and no dead-man is seen: end the canary by hand', WATCHER='no'), 'nobody guards'),
           (dict(GUARD='nobody if this stays: the watcher does not run, and while the volume\'s lock is held by PID 7 the dead-man cannot look', WATCHER='died (its lock is left)'), 'nobody guards'),
           (dict(WATCHER='no', GUARD='the dead-man only: the watcher does not run'), 'the watcher does not run'),
           (dict(HEARTBEAT="120 s old; the dead-man's time is 120 s"), 'no heartbeat'),
           (dict(HEARTBEAT='not readable'), 'no heartbeat'),
           (dict(GUARD='the watcher; NO dead-man behind it', DEADMAN='not seen (deadman.pid: none)'), 'no dead-man'))

    def test_what_look_says_and_does(self):
        self.watched()
        self.save('watched')
        for status, why in self.BAD:
            with self.subTest(why + str(sorted(status))):
                self.back('watched')
                j = self.journal()
                p = self.looks(1, '^RESULT END IT look: %s .*With --apply: nfs7-serve.sh fail --apply, then: bash \\S+canary-window.sh cleanup ' % re.escape(why), **status)
                self.assertEqual((self.journal(), self.f3(VOL + '/failed').exists()), (j, False))  # dry: only read
                p = self.looks(1, '^RESULT END IT look: %s .*The volume was ended. The one command: bash \\S+canary-window.sh cleanup ' % re.escape(why), ['fail'], apply=True, **status)
                self.assertTrue(self.f3(VOL + '/failed').exists())
                self.assertEqual(self.journal()[-2:], ['intent end-volume', 'result end-volume rc=0'])
                self.assertEqual(self.log()[-1], p.last)
                (self.t / 'hoststate/f3/watch-status').unlink()
                self.kept(why)

    def test_a_good_look_and_its_warnings(self):
        self.watched()
        self.looks(0, '^RESULT GOOD look')
        self.looks(0, '^RESULT GOOD look', HEARTBEAT="119 s old; the dead-man's time is 120 s")
        p = self.looks(0, '^RESULT GOOD look', apply=True, READONLY='2026-12-25T10:00:00Z history 13107', SWAPWARNING='2026-12-25T10:00:00Z swap 50%')
        self.assertIn('READ ONLY: the history is at 80%', p.stdout)
        self.assertIn('SWAP WARNING on f3', p.stdout)
        self.assertEqual(self.serving(), (True, True))

    def test_a_volume_that_the_watcher_ended(self):
        self.watched()
        self.f3(VOL + '/failed').write_text('')  # the watcher's signal reached it: it lives and does not serve
        j = self.journal()
        p = self.looks(1, '^RESULT ENDED look: 2026-12-25T10:00:00Z memory 600 MiB. The one command: ', ENDED='2026-12-25T10:00:00Z memory 600 MiB', GUARD='none needed: the watcher ended the volume')
        self.assertNotIn('AT ONCE', p.last)
        self.assertEqual(self.journal(), j)
        p = self.looks(1, '^RESULT ENDED look: .*host: swap.*cleanup AT ONCE: only it frees the daemon\'s memory on f3', apply=True,
                       ENDED='2026-12-25T10:00:00Z host: swap 1600000 of 2000000 bytes', GUARD='none needed: the watcher ended the volume', WATCHER='no')
        self.assertEqual(self.journal()[-1], 'ended-by-watcher 2026-12-25T10:00:00Z host: swap 1600000 of 2000000 bytes')
        self.looks(1, '^RESULT ENDED look', apply=True, ENDED='2026-12-25T10:00:00Z host: swap 1600000 of 2000000 bytes', WATCHER='no')
        self.assertEqual(len([l for l in self.journal() if l.startswith('ended-by-watcher')]), 1)  # written once
        (self.t / 'hoststate/f3/watch-status').unlink()
        self.kept()

    def test_a_status_that_is_not_read(self):
        self.watched()
        for text in ('', STATUS.replace('LAST -\n', ''), STATUS.replace('GUARD the watcher\n', ''), STATUS + 'GUARD nobody\nLAST -\n', 'FAILED ps\n' + STATUS):
            with self.subTest(text[-40:]):
                (self.t / 'hoststate/f3/watch-status').write_text(text)
                for args in ((), ('--apply',)):
                    p = self.act('look', *args)
                    self.assertEqual((p.returncode, p.changing, p.last[:21]), (4, [], 'RESULT NOT KNOWN look'), p.stdout + p.stderr)
        self.assertEqual(self.serving(), (True, True))

    def test_a_fail_that_does_not_end_the_volume(self):
        """nfs7-serve.sh's proof says no: the driver sends nothing itself, says so loudly, and a person looks."""
        self.watched()
        self.f3(VOL + '/fail-refuses').write_text('')
        p = self.looks(1, '^RESULT NOT ENDED look: nobody guards .*The driver sends nothing itself: a person looks at f3 now', ['fail'], apply=True,
                       GUARD='nobody: the watcher does not run and no dead-man is seen: end the canary by hand', WATCHER='no')
        self.assertEqual(self.journal()[-1], 'result end-volume rc=2')
        self.assertFalse(self.f3(VOL + '/failed').exists())

    def test_a_dead_daemon_is_said_as_dead(self):
        """Review 5, F2: never GOOD, and nothing to end: no `fail` is sent after a daemon that is gone."""
        self.watched()
        for f in ('alive', 'deadman'):
            self.f3(VOL + '/' + f).unlink()
        (self.t / 'hoststate/f3/ps').write_text('  419950 /bin/sh /%s/bin/canary-watch.sh run --run %s --name canary --apply\n' % (RUNDIR, RUN))
        for args in ((), ('--apply',)):
            p = self.act('look', *args)
            self.assertEqual((p.returncode, p.changing), (1, []), p.stdout)
            self.assertRegex(p.last, r'^RESULT DEAD look: no daemon of the volume lives \(ALIVE no\): nothing serves.* cleanup ')
        self.assertRegex(self.act('status').stdout, '(?m)^RESULT DEAD look')
        self.kept()

    def test_what_the_daemon_says_decides(self):
        """F2, F8: GOOD needs one ALIVE yes, MODE run and an NFSSTATUS that serves with its domain open."""
        self.watched()
        ssh = (self.t / 'bin/ssh').read_text()
        line = '"serving":%s,"domain_closed":false,'
        self.assertIn(line, ssh)
        for new, rc, last in ((line, 0, '^RESULT GOOD look'), ('"serving":%s,"domain_closed":true,', 1, '^RESULT ENDED look: the daemon lives and does not serve'),
                              ('"serving":%s,', 4, '^RESULT NOT KNOWN look: the daemon gave no NFSSTATUS line that says serving and domain_closed'),
                              ('"serving":"%s","domain_closed":false,', 4, '^RESULT NOT KNOWN look'), ('"domain_closed":false,"x":%s,', 4, '^RESULT NOT KNOWN look')):
            with self.subTest(new):
                (self.t / 'bin/ssh').write_text(ssh.replace(line, new))
                for args in ((), ('--apply',)):
                    p = self.act('look', *args)
                    self.assertEqual((p.returncode, p.changing), (rc, []), p.stdout)
                    self.assertRegex(p.last, last)
        for old, new in (('LIFETIME life-%d MODE run', 'LIFETIME life-%d MODE other'), ('LIFETIME life-%d MODE run', 'LIFETIME life-%d'), ("'ALIVE yes PID 419910\\nRSS 20000'", "'ALIVE yes PID 419910\\nALIVE no\\nRSS 20000'")):
            with self.subTest(new):
                self.assertIn(old, ssh)
                (self.t / 'bin/ssh').write_text(ssh.replace(old, new))
                p = self.act('look', '--apply')
                self.assertEqual((p.returncode, p.changing, p.last[:21]), (4, [], 'RESULT NOT KNOWN look'), p.stdout)
        (self.t / 'bin/ssh').write_text(ssh)
        # F8: the watcher wrote `ended` and the daemon still serves: that is no end.
        p = self.looks(1, '^RESULT END IT look: the watcher wrote its end, but the daemon serves .*The volume was ended', ['fail'], apply=True,
                       ENDED='2026-12-25T10:00:00Z memory 600 MiB', GUARD='none needed: the watcher ended the volume', WATCHER='no')

    def test_a_refuse_all_server_in_the_canarys_place(self):
        """Review 5, S1: the dead-man put it there after the daemon died: the canary is over, and cleanup is named."""
        self.watched()
        ssh = (self.t / 'bin/ssh').read_text()
        (self.t / 'bin/ssh').write_text(ssh.replace('LIFETIME life-%d MODE run', 'LIFETIME life-%d MODE refuse-all'))
        j = self.journal()
        for args in ((), ('--apply',)):
            p = self.act('look', *args)
            self.assertEqual((p.returncode, p.changing), (1, []), p.stdout)
            self.assertRegex(p.last, r"^RESULT ENDED look: the canary's daemon is gone, a refuse-all server stands in its place \(LIFETIME life-1 MODE refuse-all\). The one command: bash \S+ cleanup ")
            self.assertNotIn('reading again', p.stdout)
        self.assertEqual(self.journal(), j)  # the watcher wrote no end: no line says that it did

    def test_a_heartbeat_from_a_clock_that_was_set_back(self):
        """S5: up to 5 s in the future is taken as fresh, as the watcher does; more, or not readable, needs a second reading."""
        self.watched()
        for hb in ('-1', '-5'):
            p = self.looks(0, '^RESULT GOOD look', apply=True, HEARTBEAT="%s s old; the dead-man's time is 120 s" % hb)
        self.assertFalse(self.f3(VOL + '/failed').exists())
        p = self.looks(1, '^RESULT END IT look: no heartbeat .*The volume was ended', ['fail'], apply=True, HEARTBEAT="-6 s old; the dead-man's time is 120 s")
        self.assertEqual(p.stdout.count('reading again in 1 s: no heartbeat'), 1, p.stdout)

    def test_a_stale_heartbeat_is_firm(self):
        self.watched()
        p = self.looks(1, '^RESULT END IT look: no heartbeat', ['fail'], apply=True, HEARTBEAT="120 s old; the dead-man's time is 120 s")
        self.assertNotIn('reading again', p.stdout)

    def test_a_fail_that_finds_no_daemon_proves_no_end(self):
        """S4: its ps may have given no answer. The status is read again; only ALIVE no there is "no daemon lives"."""
        self.watched()
        self.save('watched')
        nobody = dict(GUARD='nobody: the watcher does not run and no dead-man is seen: end the canary by hand', WATCHER='no')
        self.f3(VOL + '/fail-blind').write_text('')
        p = self.looks(1, r'^RESULT NOT ENDED look: nobody guards .* fail found no live daemon or had no answer about it, and the status does not say that none lives: no signal was sent .*At once again: bash \S+ look .* --apply$',
                       ['fail'], apply=True, **nobody)
        self.assertEqual((self.journal()[-1], self.f3(VOL + '/failed').exists()), ('result end-volume rc=3', False))
        self.assertNotIn('was ended', p.stdout)
        self.back('watched')
        self.f3(VOL + '/fail-late').write_text('')
        p = self.looks(1, r'^RESULT END IT look: nobody guards .*No signal was needed: no daemon of the volume lives any more', ['fail'], apply=True, **nobody)
        self.assertEqual(self.journal()[-1], 'result end-volume rc=0')
        self.assertNotIn('The volume was ended', p.stdout)

    def test_not_known_names_the_dead_man_only_if_it_was_read(self):
        """S2: "the dead-man acts by itself" is said only with DEADMAN runs in the reading."""
        self.watched()
        p = self.looks(4, '^RESULT NOT KNOWN look: a ps on f3 gave no answer .*The dead-man needs no reader: it acts by itself$', apply=True,
                       WATCHER='not known (its lock is there)', GUARD='not known: ps gave no answer about the watcher or the dead-man: look again')
        p = self.looks(4, '^RESULT NOT KNOWN look: a ps on f3 gave no answer .*Nothing was changed, and no dead-man was read as running: look again now$', apply=True,
                       DEADMAN='not read (ps gave no answer; deadman.pid: 419900)', GUARD='not known: ps gave no answer about the watcher or the dead-man: look again')
        # A daemon that hangs (no NFSSTATUS) and nobody guards: END IT, after two readings.
        ssh = (self.t / 'bin/ssh').read_text()
        (self.t / 'bin/ssh').write_text(ssh.replace('"serving":%s,"domain_closed":false,', '"x":%s,'))
        p = self.looks(4, '^RESULT NOT KNOWN look: the daemon gave no NFSSTATUS line', apply=True)
        self.assertEqual(p.stdout.count('reading again in 1 s'), 2)
        p = self.looks(1, '^RESULT END IT look: nobody guards .*The volume was ended', ['fail'], apply=True, WATCHER='no', DEADMAN='not seen (deadman.pid: none)',
                       GUARD='nobody: the watcher does not run and no dead-man is seen: end the canary by hand')
        self.assertEqual(p.stdout.count('reading again in 1 s: nobody guards'), 1)

    def test_a_ps_without_an_answer_ends_nothing(self):
        """F6: not known is read again and stays not known; what is missing must be missing twice."""
        self.watched()
        for status in (dict(WATCHER='not known (its lock is there)', GUARD='not known: ps gave no answer about the watcher or the dead-man: look again'),
                       dict(DEADMAN='not read (ps gave no answer; deadman.pid: 419900)', GUARD='not known: ps gave no answer about the watcher or the dead-man: look again')):
            p = self.looks(4, '^RESULT NOT KNOWN look: a ps on f3 gave no answer', apply=True, **status)
            self.assertEqual(p.stdout.count('reading again in 1 s'), 2, p.stdout)  # three readings
        self.assertFalse(self.f3(VOL + '/failed').exists())
        # Missing in the first reading and there in the second: the second decides.
        ssh = (self.t / 'bin/ssh').read_text()
        once = "        if os.path.exists(over):\n"
        self.assertIn(once, ssh)
        (self.t / 'bin/ssh').write_text(ssh.replace(once, "        if os.path.exists(over) and not os.path.exists(over + '.read'):\n            open(over + '.read', 'w').close()\n"))
        p = self.looks(0, '^RESULT GOOD look', apply=True, WATCHER='no', GUARD='the dead-man only: the watcher does not run')
        self.assertEqual(p.stdout.count('reading again in 1 s: the watcher does not run'), 1, p.stdout)
        self.assertEqual(self.serving(), (True, True))

    def test_status_shows_both_and_changes_nothing(self):
        self.prepared()
        self.assertNotIn('WATCHER', self.act('status').stdout)  # no daemon yet: nothing to show
        self.assertEqual(self.act('watch', '--apply').returncode, 0)
        now, j = self.hosts_now(), self.journal()
        p = self.act('status')
        for line in ('WATCHER runs PID 419950', 'GUARD the watcher', 'DEADMAN runs PID 419900', 'ALIVE yes PID 419910', 'RESULT GOOD look'):
            self.assertIn(line + '\n' if line != 'RESULT GOOD look' else line, p.stdout)
        self.status(GUARD='nobody: the watcher does not run and no dead-man is seen: end the canary by hand', WATCHER='no')
        p = self.act('status')
        self.assertEqual((p.returncode, p.changing), (0, []))
        self.assertRegex(p.stdout, r'(?m)^RESULT END IT look: nobody guards .* look --run %s .* --apply$' % RUN)
        (self.t / 'hoststate/f3/watch-status').unlink()
        self.assertEqual((self.hosts_now(), self.journal()), (now, j))


class Unwatch(Rig):
    def test_the_clean_end_and_what_is_taken(self):
        self.watched()
        p = self.act('unwatch')
        self.assertEqual((p.returncode, p.steps, self.serving()), (3, [], (True, True)))
        p = self.act('unwatch', '--apply')
        self.assertEqual((p.returncode, p.changing, self.serving()), (0, list(UNWATCH), (False, False)), p.stdout + p.stderr)
        self.assertRegex(p.last, r'^RESULT PASS unwatch %s \(' % RUN)
        steps = [l for l in self.journal() if l.startswith(('intent', 'result'))][-8:]
        self.assertEqual(steps, ['intent watcher-stop', 'result watcher-stop rc=0', 'intent daemon-stop', 'result daemon-stop rc=0',
                                 'intent watcher-finish', 'result watcher-finish rc=0', 'intent take', 'result take rc=0'])
        self.assertEqual(sorted(self.taken()), ['daemon.log', 'metrics.prom', 'nfs-status.json', 'state-before.json', 'watchdog.log'])
        minutes = (self.e / 'watcher/minutes.jsonl').read_text()
        self.assertEqual(minutes, self.f3(W + '/minutes.jsonl').read_text())
        self.assertEqual(json.loads(minutes.splitlines()[-1]), {'end': '2026-12-25T11:00:00Z', 'minutes': 1, 'run': RUN})
        self.assertIn('homelabfs_history_use', (self.e / 'metrics.prom').read_text())
        self.assertTrue((self.e / 'watcher/watcher.log').exists())
        self.assertFalse((self.e / 'watcher/ended').exists())
        names = {str(f.relative_to(self.e)) for f in self.e.rglob('*') if f.is_file()}
        self.assertFalse([n for n in names if '.later-' in n or n.endswith('.new')])
        p = self.act('unwatch', '--apply')  # again: every call is good a second time
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual(sorted(self.taken()), ['daemon.log', 'metrics.prom', 'nfs-status.json', 'state-before.json', 'watchdog.log'])
        p = self.kept()
        self.assertRegex(self.log()[-1], '^RESULT KEPT cleanup')  # no RESULT PASS: the evidence says so

    def test_unwatch_with_a_mount_left_begins_nothing(self):
        self.watched()
        self.answer('rocky-pins', 'PIN 4242 nfs /mnt/a\n', 1)
        p = self.act('unwatch', '--apply')
        self.assertEqual((p.returncode, p.changing, self.serving()), (3, [], (True, True)), p.stdout + p.stderr)
        self.assertRegex(p.last, '^RESULT PINNED unwatch')

    def test_cleanup_alone_stops_the_watcher_first_and_takes_its_files(self):
        self.watched()
        self.f3(W + '/ended').write_text('2026-12-25T10:30:00Z memory 600 MiB\n')
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT KEPT cleanup'), p.stdout + p.stderr)
        order = [k for k in p.changing if k in ('watch-stop', 'stop', 'net-rollback', 'jail-rollback')]
        self.assertEqual(order, ['watch-stop', 'stop', 'net-rollback', 'jail-rollback'])
        self.assertEqual(self.serving(), (False, False))
        self.assertEqual((self.e / 'watcher/ended').read_text(), '2026-12-25T10:30:00Z memory 600 MiB\n')
        self.assertNotIn('"end"', (self.e / 'watcher/minutes.jsonl').read_text())  # no finish: the file stays cut, and the evidence says so
        self.assertEqual(sorted(self.taken()), ['daemon.log', 'metrics.prom', 'nfs-status.json', 'state-before.json', 'watchdog.log'])
        self.assertTrue(self.f3(RUNDIR + '/bin/canary-watch.sh').exists())  # kept with the volume

    def test_a_file_taken_twice_with_other_bytes(self):
        self.watched()
        self.act('unwatch', '--apply')
        first = self.taken()
        self.f3(W + '/metrics/homelabfs-node.prom').write_text('homelabfs_history_use{limit="operations"} 99\n')
        self.f3(W + '/watcher.log').write_text('other\n')
        p = self.act('unwatch', '--apply')  # its take runs again; cleanup's does not after a take that passed (review 5, F1)
        self.assertIn('TAKEN TWICE metrics.prom', p.stdout)
        self.assertIn('TAKEN TWICE watcher/watcher.log', p.stdout)
        self.assertEqual(self.taken(), first)  # the first stays, with its line
        later = sorted(f.name.split('.later-')[0] for f in self.e.rglob('*.later-*'))
        self.assertEqual(later, ['metrics.prom', 'watcher.log'])
        self.assertIn('99', next(self.e.glob('metrics.prom.later-*')).read_text())
        self.f3(W + '/watcher.log').write_text('a third\n')
        p = self.kept()
        self.assertNotIn('TAKEN TWICE', p.stdout)
        self.assertEqual(len(list(self.e.rglob('*.later-*'))), 2)

    def test_the_dead_mans_log_is_taken_and_its_absence_is_an_empty_file(self):
        self.watched()
        self.f3(RUNDIR + '/watchdog.log').unlink(missing_ok=True)
        self.assertEqual(self.act('unwatch', '--apply').returncode, 0)
        self.assertEqual((self.e / 'watchdog.log').read_text(), '')  # nothing was said: read, not guessed

    def test_the_dead_mans_log_with_a_line(self):
        self.watched()
        self.f3(RUNDIR + '/watchdog.log').write_text('2026-12-25T10:30:00Z canary dead-man: x\n')
        self.assertEqual(self.act('unwatch', '--apply').returncode, 0)
        self.assertEqual((self.e / 'watchdog.log').read_text(), '2026-12-25T10:30:00Z canary dead-man: x\n')

    def test_a_dead_mans_log_that_is_no_file_is_not_taken(self):
        self.watched()
        self.f3(RUNDIR + '/watchdog.log').unlink(missing_ok=True)
        self.f3(RUNDIR + '/watchdog.log').mkdir()
        p = self.act('unwatch', '--apply')
        self.assertEqual((p.returncode != 0, (self.e / 'watchdog.log').exists()), (True, False), p.stdout)
        self.assertIn('watchdog.log is no plain file on f3', next((self.e / 'unwatch').glob('*-take.txt')).read_text())


class Static(unittest.TestCase):
    TOOL = HERE / 'canary-watchsteps.sh'

    def test_no_signal_and_no_removal_of_its_own(self):
        code = [l for l in self.TOOL.read_text().splitlines() if not l.lstrip().startswith('#')]
        for word in (r'\bp?kill\b', r'(^|[ ;|&(])rm ', r'vms\.sh', r'\bzfs ', r'\bjail ', r'\bservice ', r'sysrc|pfctl|zrepl|da0', r'--force', r'doas', r'ssh '):
            self.assertFalse([l for l in code if re.search(word, l)], word)
        # A daemon is ended only by the serve tool's fail and stop; the watcher only by its own stop.
        ends = sorted(set(re.findall(r'\b(?:serve|watcher) (?:fail|stop|start|finish|heartbeat|status|logs)\b', '\n'.join(code))))
        self.assertEqual(ends, ['serve fail', 'serve heartbeat', 'serve logs', 'serve start', 'serve status', 'serve stop', 'watcher finish', 'watcher start',
                                'watcher status', 'watcher stop'])

    # A file that is sourced later sets a name of a file it sources: its value there is gone for every function
    # of the earlier file too (review 7 of tk5, V1: LOOK_S, the pause of look, was guestgate.sh's limit of status,
    # heartbeat and fail). Each such name is here with its reason; any other is red.
    CHAIN = {'canary': ('canary-window.sh', 'canary-steps.sh', 'canary-watchsteps.sh', 'canary-failsteps.sh'), 'guestgate.sh': ('guestgate.sh',),
             'nfs7-window.sh': ('nfs7-window.sh',), 'fence-owed.sh': ('fence-owed.sh',)}
    SOURCES = (('canary', 'guestgate.sh'), ('canary', 'nfs7-window.sh'), ('canary', 'fence-owed.sh'), ('guestgate.sh', 'nfs7-window.sh'),
               ('guestgate.sh', 'fence-owed.sh'), ('nfs7-window.sh', 'fence-owed.sh'))
    SETTINGS = {  # a limit or a setting of the sourced file, replaced on purpose
        ('canary', 'guestgate.sh', 'CALL_S'): "the canary's limit of a call, 180 s (above canary-dataset.sh's 60 s); `remotes` is called again with it",
        ('canary', 'guestgate.sh', 'RETRY_S'): "only CANARY_RETRY_S replaces it; the default is the gate's",
        ('canary', 'guestgate.sh', 'LIST'): "the canary's values in place of the gate's placeholders: values_ok and value read LIST",
        ('canary', 'guestgate.sh', 'TOOLS'): "the artifacts that plan records are the canary's",
        ('canary', 'nfs7-window.sh', 'TOOLS'): "the canary's artifacts again, over the window's list",
        ('guestgate.sh', 'nfs7-window.sh', 'TOOLS'): "the gate's own artifacts",
        ('canary', 'guestgate.sh', 'SELF'): "the command that runs, for the handoff and the one command of a last line",
        ('canary', 'guestgate.sh', 'OWN'): "the evidence directory of the reviewed copy that runs",
        ('canary', 'nfs7-window.sh', 'REPO'): "the handoff: from there on the reviewed copy counts (and a subshell for `owing`)",
        ('canary', 'nfs7-window.sh', 'LAB'): "the handoff",
        ('guestgate.sh', 'nfs7-window.sh', 'REPO'): "the gate's handoff",
        ('guestgate.sh', 'nfs7-window.sh', 'LAB'): "the gate's handoff",
        ('guestgate.sh', 'nfs7-window.sh', 'F3'): "`remotes`: every call gets its time limit",
        ('guestgate.sh', 'nfs7-window.sh', 'ROCKY'): "`remotes`: the same for Rocky",
    }
    STATE = {  # what one run works with: empty in the sourced file, filled by whoever parses the command
        ('canary', 'nfs7-window.sh'): 'ACTION AF APPLY BIN E RUN PARTS', ('canary', 'guestgate.sh'): 'D WHY',
        ('guestgate.sh', 'nfs7-window.sh'): 'ACTION AF APPLY BIN E RUN STEP WD_ACTED',
    }
    TOKEN = re.compile(r'(?:^|[\s;({])([A-Z][A-Z0-9_]*)(?:\[[^]]*\])?\+?=')

    def names(self, files, top):
        """The upper-case names that FILES set: at the top level only, or anywhere but in a line of `local`."""
        out = set()
        for f in files:
            for line in (HERE / f).read_text().splitlines():
                s = line.strip()
                if s.startswith(('#', 'local ')) or top and not re.match(r'[A-Z][A-Z0-9_]*(\[[^]]*\])?=', line):
                    continue
                out |= set(self.TOKEN.findall(line))
        return out

    def test_no_file_sets_a_limit_or_setting_of_a_file_it_sources_but_the_named_ones(self):
        found = {(a, b, n) for a, b in self.SOURCES for n in self.names(self.CHAIN[a], False) & self.names(self.CHAIN[b], True)}
        want = set(self.SETTINGS) | {(a, b, n) for (a, b), names in self.STATE.items() for n in names.split()}
        self.assertEqual(found - want, set(), 'set again by a file that sources it, and not named here with a reason')
        self.assertEqual(want - found, set(), 'named here, and no more set twice: take it out')
        self.assertTrue(all(len(r) > 8 for r in self.SETTINGS.values()))
        # The names that are limits (seconds) and are set twice: only these two, and LOOK_S is none of them.
        self.assertEqual({n for _, _, n in found if n.endswith('_S')}, {'CALL_S', 'RETRY_S'})
        # The pause of look has a name that no other script of the lab has.
        for f in HERE.glob('*.sh'):
            if f.name != 'canary-watchsteps.sh':
                self.assertNotRegex(f.read_text(), r'\bREAD_PAUSE_S\b', f.name)
        self.assertNotRegex(self.TOOL.read_text(), r'(?m)^\s*LOOK_S=')

    def test_the_parts_of_the_canary_do_not_set_each_others_settings(self):
        """canary-steps.sh, canary-watchsteps.sh and canary-failsteps.sh are read after canary-window.sh's settings, and one after the other."""
        w, s, ws_, fs = (self.names((f,), True) for f in self.CHAIN['canary'])
        later = self.names(('canary-steps.sh', 'canary-watchsteps.sh'), False)
        self.assertEqual(later & w, {'D'})  # the folder of one action's reads: reads_dir sets it, the steps use it
        self.assertEqual(self.names(('canary-watchsteps.sh',), False) & s, {'STEPS'})  # the folder of one action's steps
        self.assertEqual(ws_ & (w | s), set())
        # canary-failsteps.sh: its folder, the call that is not known with its reason, Rocky's lines for the removal, and BACK,
        # which canary_lock reads; it adds its tools to the list.
        self.assertEqual(self.names(('canary-failsteps.sh',), False) & (w | s | ws_), {'STEPS', 'NOT_KNOWN', 'RD_WHY', 'CLIENT_LINES', 'BACK', 'TOOLS'})
        self.assertEqual(fs & (w | s | ws_), set())

    def test_functions_are_short(self):
        text = self.TOOL.read_text()
        for m in re.finditer(r'(?ms)^(\w+)\(\) \{\n(.*?)^\}', text):
            self.assertLessEqual(len(m[2].splitlines()), 50, m[1])
        for m in re.finditer(r'(?m)^(\w+)\(\) \{ .* \}$', text):
            self.assertLess(len(m[0]), 200, m[1])


if __name__ == '__main__':
    unittest.main()
