"""Offline tests of nfs7-jail.sh (task a55, fill r8, blocker B3).

The tool runs for real, fed on stdin as over ssh, against the ASSUMED model
of f3's jails, epairs, bridge and pf in nfs7_jailmodel.py. Covered: apply,
verify, self-test and rollback; every refusal; an apply cut after any
command, then resumed or rolled back; that nothing it did not make is
touched; and that every behaviour the model assumes has a check on the lab
that fails when the behaviour is not so. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_nfs7_*.py' -v
"""
from pathlib import Path
import hashlib
import json
import os
import re
import signal
import subprocess
import time
import unittest

import nfs7_fixtures as fx
import nfs7_jailmodel as model
import test_nfs7_tools as T

HERE = Path(__file__).resolve().parent
RUN = T.RUN
CHANGES = re.compile(r'(jail -(c|r|R)|kldload|ifconfig .*(create|name|addm|deletem|destroy|vnet|ether|up$|txcsum|ifdisabled))')
FORBIDDEN = re.compile(r'service|pfctl .*-(f|F|e|d|a)\b|sysctl .*=|kldunload|vm (stop|poweroff)|sysrc')


class Jail(unittest.TestCase):
    def setUp(self):
        self.r = T.Rig(self, 'nfs7-jail.sh', T.SERVE_FAKES)
        T.f3_host(self.r)
        T.serve_host(self.r)
        self.r.text = self.r.text.replace('\nGONE_S=10\n', '\nGONE_S=1\n') \
            .replace('\nset -eu\n', '\nset -eu\necho $$ >"$FAKE/../shell"\n', 1)
        self.rundir = self.r.root / ('var/tmp/hfs-nfs7-%s' % RUN)
        self.keep = self.r.root / ('var/tmp/hfs-nfs7-keep/%s' % RUN)
        self.keep.mkdir(parents=True)
        self.sha = hashlib.sha256(T.HOMELABFS.encode()).hexdigest()
        self.addCleanup(self.reap)

    def jl(self, *args, **kw):
        return self.r.run(args[0], '--run', RUN, *args[1:], **kw)

    def ok(self, *args):
        p = self.jl(*args)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        return p

    def state(self):
        f = self.r.fake / 'jailmodel.json'
        return json.loads(f.read_text()) if f.exists() else {'ifs': {}, 'jails': {}, 'members': [], 'module': False}

    def world(self):
        """What of f3 the tool may change: jails, interfaces, members."""
        s = self.state()
        return sorted(s['jails']), sorted(s['ifs']), sorted(s['members'])

    def journal(self):
        f = self.keep / 'jail.journal'
        return f.read_text() if f.exists() else ''

    def stage(self):
        """What the driver's stage_f3 leaves: homelabfs (the stub) and the
        real nfs7-serve.sh, its waits cut short."""
        (self.rundir / 'bin').mkdir(parents=True, exist_ok=True)
        (self.rundir / 'bin/homelabfs').write_text(T.HOMELABFS)
        (self.rundir / 'bin/homelabfs').chmod(0o700)
        text = (HERE / 'nfs7-serve.sh').read_text().replace('\nROOT=\n', '\nROOT=%s\n' % self.r.root, 1)
        for a, b in (('POLL_S=5', 'POLL_S=0.2'), ('GRACE_S=10', 'GRACE_S=1'), ('READY_S=15', 'READY_S=5')):
            self.assertIn('\n%s\n' % a, text)
            text = text.replace('\n%s\n' % a, '\n%s\n' % b)
        (self.rundir / 'bin/nfs7-serve.sh').write_text(text)

    def ready(self):
        self.ok('apply', '--apply')
        self.stage()

    def serving(self):
        return (self.r.fake / 'port').exists()

    def reap(self):
        """End what a killed self-test left (its server and dead-man)."""
        if (self.rundir / 'selftest').exists():
            (self.rundir / 'selftest/deadman.stop').write_text('test end\n')
        for f in self.rundir.glob('selftest/*/server.pid'):
            try:
                os.kill(int(f.read_text() or 0) or 2 ** 22, 15)
            except ProcessLookupError:
                pass
        time.sleep(0.3)

    # --- apply and verify -----------------------------------------------------------

    def test_dry_run_changes_nothing(self):
        t0 = T.tree(self.r.root, self.r.fake)
        for args in (('dry-run',), ('apply',), ('rollback', '--pin-clear'), ('self-test', '--bin-sha', self.sha), ('status',)):
            p = self.ok(*args)
            self.assertFalse([c for c in p.calls if CHANGES.search(c)], args)
        self.assertEqual(T.tree(self.r.root, self.r.fake), t0)
        out = self.ok('dry-run').stdout
        for line in ('+ kldload if_epair', '+ ifconfig hfsnfs7h -txcsum -txcsum6', '+ ifconfig vm-hfsnfs addm hfsnfs7h',
                     '+ ifconfig hfsnfs7j ether 58:9c:fc:0a:55:01', '+ ifconfig hfsnfs7j vnet hfsnfs7',
                     '+ ifconfig -j hfsnfs7 hfsnfs7j inet 172.31.254.1/24 up'):
            self.assertIn(line, out)
        for a in ('dry-run', 'verify', 'status'):
            self.assertEqual(self.jl(a, '--apply').returncode, 2)

    def test_a_dry_run_ends_with_its_own_line(self):
        """Task bc5: a dry run that passed ends with its own line, never the
        PASS line its apply ends with; verify and status only read."""
        self.ready()
        for args in (('dry-run',), ('apply',), ('rollback', '--pin-clear'), ('self-test', '--bin-sha', self.sha)):
            with self.subTest(args[0]):
                p = self.ok(*args)
                self.assertEqual(T.dry_end(list(args), p), [], p.stdout[-1500:])
        for a in ('verify', 'status'):
            self.assertNotIn('RESULT DRY RUN', self.ok(a).stdout)

    def test_apply_makes_the_jail_and_verify_passes(self):
        p = self.ok('apply', '--apply')
        s = self.state()
        self.assertEqual(self.world(), (['hfsnfs7'], ['hfsnfs7h', 'hfsnfs7j'], ['hfsnfs7h']))
        self.assertEqual((s['ifs']['hfsnfs7j']['vnet'], s['ifs']['hfsnfs7j']['inet']), ('hfsnfs7', '172.31.254.1'))
        self.assertIsNone(s['ifs']['hfsnfs7h']['inet'], 'f3 must have no address on the bridge')
        self.assertEqual(s['jails']['hfsnfs7'], {'name': 'hfsnfs7', 'path': str(self.rundir), 'host.hostname': 'hfsnfs7',
                                                 'vnet': True, 'persist': True, 'children.max': '0'})
        self.assertEqual(oct(self.rundir.stat().st_mode & 0o777), '0o700')
        self.assertEqual((self.rundir / ('var/tmp/hfs-nfs7-%s/' % RUN)).resolve(), self.rundir.resolve())
        self.assertFalse([c for c in p.calls if FORBIDDEN.search(c)])
        off, member = (next(i for i, c in enumerate(p.calls) if x in c) for x in ('hfsnfs7h -txcsum', 'addm hfsnfs7h'))
        self.assertLess(off, member, 'checksum offload goes off before the pair joins the bridge')
        self.assertIn('PASS verify', self.ok('verify').stdout)
        again = self.ok('apply', '--apply')
        self.assertFalse([c for c in again.calls if re.search(r'create|addm|vnet hfsnfs7$|jail -c|kldload', c)])

    def test_the_tool_never_touches_pf_sysctls_or_etc(self):
        code = '\n'.join(l for l in (HERE / 'nfs7-jail.sh').read_text().splitlines() if not l.lstrip().startswith('#'))
        for bad in (r'pfctl[^|\n]*\s-[fFedaA]\b', r'\bservice\b', r'\bsysrc\b', r'sysctl [^-]', r'/etc\b', r'kldunload', r'\bkill\b'):
            self.assertIsNone(re.search(bad, code), bad)

    def test_apply_needs_the_bridge(self):
        (self.r.fake / 'bridge-hfsnfs').unlink()
        p = self.jl('apply', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('bridge vm-hfsnfs is absent', p.stderr)
        self.assertEqual(self.world(), ([], [], []))
        self.assertIn('checked then', self.ok('dry-run').stdout)

    def test_a_foreign_jail_or_interface_is_refused_and_left(self):
        for kind, name in (('jails', 'hfsnfs7'), ('ifs', 'hfsnfs7h'), ('ifs', 'hfsnfs7j')):
            with self.subTest(name=name):
                state = {'ifs': {}, 'jails': {}, 'bridge': True, 'members': [], 'module': True, 'pf': {}, 'next': 3}
                state[kind][name] = ({'name': name, 'path': '/'} if kind == 'jails' else
                                     {'pair': 9, 'vnet': None, 'up': False, 'inet': None, 'txcsum': True, 'mac': 'x'})
                (self.r.fake / 'jailmodel.json').write_text(json.dumps(state))
                for action in (('apply',), ('rollback', '--pin-clear')):
                    p = self.jl(*action, '--apply')
                    self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
                    self.assertIn('this run did not make it', p.stderr)
                self.assertEqual(self.state(), state)

    def test_verify_fails_on_each_wrong_fact(self):
        self.ok('apply', '--apply')
        good = self.state()
        cases = fx.jail_wrong_facts(good)
        for msg, state in cases.items():
            with self.subTest(msg):
                (self.r.fake / 'jailmodel.json').write_text(json.dumps(state))
                p = self.jl('verify')
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertIn(msg, p.stdout)
        (self.r.fake / 'jailmodel.json').write_text(json.dumps(good))
        (self.r.fake / 'forwarding').write_text(fx.FAULT_ANSWERS['sysctl -n net.inet.ip.forwarding (on)'])
        self.assertIn('BAD: net.link.bridge.pfil_member is 0', self.jl('verify').stdout)

    def test_pflog0_is_expected_and_nothing_else(self):
        """B4: with pflog loaded (f3) every new stack has a pflog0; without it
        only lo0. Any other interface is refused: enc0 and pfsync0, which the
        kernel would add the same way, and a second pflog."""
        self.ok('apply', '--apply')
        self.assertIn('pflog0', self.ok('verify').stdout, 'the model answers as f3: pflog0 is there')
        extra = self.r.fake / 'stack-ifs'
        extra.write_text(fx.STACK_IFS_WITHOUT_PFLOG)
        self.assertNotIn('hfsnfs7j pflog0', self.ok('verify').stdout)
        for ifs in fx.STACK_IFS_WRONG:
            with self.subTest(ifs):
                extra.write_text(ifs)
                p = self.jl('verify')
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertIn('BAD: jail hfsnfs7 has its own network stack: lo0 and hfsnfs7j only', p.stdout)

    # --- cut short ----------------------------------------------------------------------

    def cut(self, n, *args):
        """Run ARGS with the N-th changing command killing the tool after it."""
        (self.r.fake / 'cut').write_text('%d\n' % n)
        p = self.jl(*args)
        cut = not (self.r.fake / 'cut').exists()
        (self.r.fake / 'cut').unlink(missing_ok=True)
        return p, cut

    CREATE_AT = 2  # kldload, then `ifconfig epair create`

    def cut_apply(self, *then):
        for n in range(1, 40):
            self.doCleanups()
            self.setUp()
            _, cut = self.cut(n, 'apply', '--apply')
            if not cut:
                break
            with self.subTest(n=n):
                for action in then:
                    p = self.jl(*action, '--apply')
                    if n == self.CREATE_AT:  # the create itself was cut: no name is known, so none is guessed
                        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
                        self.assertIn('an epair may be left from a cut-short create: epair0a epair0b', p.stderr)
                        self.assertEqual(self.world()[1], ['epair0a', 'epair0b'])
                    else:
                        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
                if n != self.CREATE_AT:
                    self.assertEqual(self.world(), ([], [], []))
        self.assertGreater(n, 12)

    def test_apply_cut_after_any_command_resumes(self):
        self.cut_apply(('apply',), ('rollback', '--pin-clear'))

    def test_apply_cut_after_any_command_rolls_back(self):
        self.cut_apply(('rollback', '--pin-clear'))

    # --- rollback -------------------------------------------------------------------------

    def test_rollback_leaves_f3_as_before(self):
        self.ok('apply', '--apply')
        p = self.ok('rollback', '--pin-clear', '--apply')
        self.assertEqual(self.world(), ([], [], []))
        self.assertTrue(self.state()['module'], 'if_epair stays loaded')
        self.assertIn("if_epair stays loaded until f3's next reboot", p.stdout)
        self.assertEqual([x.name for x in self.rundir.iterdir()], [])
        self.assertTrue(self.journal().endswith(' result jail-rollback rc=0\n'))
        order = [next(i for i, c in enumerate(p.calls) if x in c) for x in ('hfsnfs7j -vnet', 'jail -R hfsnfs7', 'hfsnfs7h destroy')]
        self.assertEqual(order, sorted(order))
        self.ok('rollback', '--pin-clear', '--apply')

    def test_a_foreign_epair_with_an_old_name_is_left(self):
        """The journal names epair0a from this run's create; after the
        renames, or the rollback, that name can be someone else's."""
        foreign = {'epair0a': {'pair': 7, 'vnet': None, 'up': True, 'inet': None, 'txcsum': True, 'mac': 'x'}}
        self.ok('apply', '--apply')
        for _ in range(2):
            s = self.state()
            s['ifs'].update(foreign)
            (self.r.fake / 'jailmodel.json').write_text(json.dumps(s))
            self.ok('rollback', '--pin-clear', '--apply')
            self.assertEqual(self.world(), ([], ['epair0a'], []))

    def test_rollback_refusals(self):
        self.ok('apply', '--apply')
        before = self.world()
        self.assertEqual(self.jl('rollback', '--apply').returncode, 2)
        marker = self.r.path('var/tmp/hfs-nfs7-PINNED')
        marker.write_text('PINNED run %s since x\n' % RUN)
        self.assertEqual(self.jl('rollback', '--pin-clear', '--apply').returncode, 3)
        marker.unlink()
        # A lifetime of the window's own volume runs: the driver stops it first.
        self.stage()
        for args in (['volume-init', '--bin-sha', self.sha], ['start']):
            self.sv(*args)
        p = self.jl('rollback', '--pin-clear', '--apply')
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertIn('processes run in jail hfsnfs7', p.stderr)
        (self.r.fake / 'fault-ps').touch()
        self.assertEqual(self.jl('rollback', '--pin-clear', '--apply').returncode, 1)
        self.assertEqual(self.world(), before)
        self.sv('stop', '--pin', 'clear')

    def sv(self, *args):
        env = {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % self.r.bin, 'FAKE': str(self.r.fake), 'LC_ALL': 'C'}
        p = subprocess.run(['sh', str(self.rundir / 'bin/nfs7-serve.sh'), args[0], '--run', RUN, '--name', 'w6', *args[1:], '--apply'],
                           text=True, capture_output=True, env=env, timeout=60)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)

    # --- the self-test ------------------------------------------------------------------------

    def test_self_test_passes_and_removes_the_tester(self):
        self.ready()
        before = self.world()
        p = self.ok('self-test', '--bin-sha', self.sha, '--apply')
        self.assertEqual(p.stdout.count('PASS verify'), 2)
        self.assertNotIn('BAD', p.stdout)
        self.assertEqual(self.world(), before)
        calls = '\n'.join(p.calls)
        for want in ('-s 172.31.254.2 -p 905 172.31.254.1 32049', '-s 172.31.254.2 -p 40905 172.31.254.1 32049',
                     'jail -c name=hfsnfs7t path=/', 'hfsnfs7tj ether ' + fx.NIC_MAC):
            self.assertIn(want, calls)
        self.assertIn('result tester-remove rc=0', self.journal())
        self.assertFalse(self.serving())
        self.assertFalse((self.rundir / 'selftest').exists(), 'a passed self-test leaves no volume')
        self.assertFalse([c for c in p.calls if FORBIDDEN.search(c)])

    def test_self_test_refusals(self):
        self.assertEqual(self.jl('self-test', '--apply').returncode, 2)
        self.assertEqual(self.jl('self-test', '--bin-sha', self.sha, '--apply').returncode, 1)
        self.ok('apply', '--apply')
        p = self.jl('self-test', '--bin-sha', self.sha, '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('nfs7-serve.sh is not staged', p.stderr)
        self.stage()
        p = self.jl('self-test', '--bin-sha', '0' * 64, '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('does not match --bin-sha', p.stderr)
        self.assertEqual(self.world()[0], ['hfsnfs7'])
        (self.rundir / 'selftest').mkdir(exist_ok=True)
        p = self.jl('self-test', '--bin-sha', self.sha, '--apply')
        self.assertIn('an earlier self-test failed; kept for inspection', p.stderr)

    # The self-test's or verify's line that shows each modelled behaviour.
    SHOWN = {
        'bridge-pfil': 'BAD: pf counted no IPv4 packet on',
        'bridge-broadcast': "BAD: control: a broadcast ping raises pf's block counter",
        'epair-txcsum': 'BAD: hfsnfs7j has transmit checksum offload off',
        'epair-mac': 'BAD: hfsnfs7j has MAC',
        'epair-create': 'not epairNa',
        'epair-destroy': 'is still there after 1 s',
        'jail-reserved-port': 'BAD: NULL call from port 905 is answered',
        'netstat-j': 'is already in use in jail hfsnfs7, or netstat failed',
        'no-answer': 'BAD: NULL call from port 905 is answered',
        'accepts-any-port': 'BAD: NULL call from port 40905 gets no answer',
        'refusal-not-counted': 'BAD: the daemon counted that refusal',
        'ping': 'BAD: ping 172.31.254.1 from 172.31.254.2',
        'jail-remove': 'jail: "hfsnfs7t" not found',
        'pfctl': "BAD: pf's counters of",
        'ps': 'cannot read the processes of jail',
    }

    def test_every_modelled_fault_is_seen_before_rocky_stops(self):
        self.assertEqual(set(self.SHOWN), set(model.FAULTS))
        for name, msg in self.SHOWN.items():
            with self.subTest(name):
                self.doCleanups()
                self.setUp()
                early = name in ('epair-txcsum', 'epair-mac', 'epair-create', 'ps')
                if not early or name == 'ps':
                    self.ready()
                (self.r.fake / ('fault-' + name)).touch()
                if name == 'ps':
                    p = self.jl('rollback', '--pin-clear', '--apply')
                else:
                    p = self.jl(*(['apply'] if early else ['self-test', '--bin-sha', self.sha]), '--apply')
                self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
                self.assertIn(msg, p.stdout + p.stderr)
                self.assertFalse(self.serving(), 'the server was left')
                if not early and name not in ('jail-remove', 'epair-destroy'):
                    self.assertEqual(self.world()[0], ['hfsnfs7'], 'the tester was left')
                    self.assertNotIn('hfsnfs7th', self.world()[1])
                    self.assertTrue((self.rundir / 'selftest/FAILED').exists() or name == 'netstat-j')

    def test_a_tester_that_stays_is_named(self):
        self.ready()
        (self.r.fake / 'fault-epair-destroy').touch()
        p = self.jl('self-test', '--bin-sha', self.sha, '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('the tester is still there; Rocky must not get 172.31.254.2', p.stdout)
        self.assertNotIn('result tester-remove', self.journal())
        self.assertFalse(self.serving())

    def test_self_test_cut_after_any_command_removes_the_tester(self):
        """A failed command or a signal: the EXIT trap removes the tester; a
        killed shell leaves it, and the next self-test or rollback takes it."""
        for n in range(1, 40):
            self.doCleanups()
            self.setUp()
            self.ready()
            _, cut = self.cut(n, 'self-test', '--bin-sha', self.sha, '--apply')
            if not cut:
                break
            with self.subTest(n=n):
                p = self.jl('rollback', '--pin-clear', '--apply')
                if n == 1:  # the tester's create itself was cut: refused, by name
                    self.assertIn('inspect, then ifconfig NAME destroy', p.stderr)
                    continue
                self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
                self.assertEqual(self.world(), ([], [], []))
                self.assertFalse(self.serving())
        self.assertGreater(n, 8)

    def test_self_test_term_removes_the_tester(self):
        self.ready()
        (self.r.fake / 'slow-nc').touch()
        out = self.r.tmp / 'st.out'
        p = self.r.spawn(out, 'self-test', '--run', RUN, '--bin-sha', self.sha, '--apply')
        deadline = time.time() + 20
        while not (self.r.fake / 'in-nc').exists() and time.time() < deadline:
            time.sleep(0.02)
        self.assertIn('hfsnfs7t', self.world()[0])
        p.send_signal(signal.SIGTERM)
        (self.r.fake / 'slow-nc').unlink()
        self.assertNotEqual(p.wait(timeout=30), 0)
        self.assertEqual(self.world()[0], ['hfsnfs7'], out.read_text())
        self.assertFalse(self.serving())

    def lose_ssh(self, before=lambda: None):
        """The self-test's output pipe closes while it runs, as when ssh is
        lost: no signal is sent. BEFORE runs just before that."""
        self.ready()
        (self.r.fake / 'slow-nc').touch()
        env = {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % self.r.bin, 'FAKE': str(self.r.fake), 'LC_ALL': 'C'}
        p = subprocess.Popen(['sh', '-s', '--', 'self-test', '--run', RUN, '--bin-sha', self.sha, '--apply'], text=True, env=env,
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        p.stdin.write(self.r.text)
        p.stdin.close()
        deadline = time.time() + 20
        while not (self.r.fake / 'in-nc').exists() and time.time() < deadline:
            time.sleep(0.02)
        self.assertIn('hfsnfs7t', self.world()[0])
        before()
        p.stdout.close()
        (self.r.fake / 'slow-nc').unlink()
        return p

    def lost(self, p):
        self.assertNotEqual(p.wait(timeout=40), 0)
        self.assertEqual(self.world()[0], ['hfsnfs7'], 'the tester was left')
        self.assertFalse(self.serving(), 'the server was left')
        self.assertIn('result tester-remove rc=0', self.journal())
        self.assertTrue((self.rundir / 'selftest/FAILED').exists())

    def test_self_test_lost_ssh_removes_the_tester(self):
        self.lost(self.lose_ssh())

    def test_self_test_lost_ssh_stops_the_server_after_a_held_lock(self):
        """Review of r8, N2: a dead-man tick holds the volume lock, so stop has
        to say that it waits, into a pipe that is closed."""
        lock = self.rundir / 'selftest/lock'

        def hold():
            deadline = time.time() + 20
            while time.time() < deadline:
                try:
                    lock.mkdir()
                    break
                except FileExistsError:
                    time.sleep(0.005)
            (lock / 'pid').write_text('%d\n' % os.getpid())
        p = self.lose_ssh(hold)
        end = self.keep / 'self-test-end.log'
        deadline = time.time() + 15
        while p.poll() is None and time.time() < deadline and not (end.exists() and 'waiting for the lock' in end.read_text()):
            time.sleep(0.02)
        p.send_signal(signal.SIGPIPE)  # review 2, P4: self_end ignores it to its end
        (lock / 'pid').unlink()
        lock.rmdir()
        self.lost(p)

    # --- the model ----------------------------------------------------------------------------

    def test_every_assumption_has_a_source_and_a_lab_check(self):
        for key, (what, source, tool, check) in model.ASSUMPTIONS.items():
            with self.subTest(key):
                self.assertTrue(what and source)
                self.assertIn(check, (HERE / tool).read_text())
        doc = (HERE.parent.parent / 'docs/lab/NFS7-r8-jail.md').read_text()
        for key in model.ASSUMPTIONS:
            self.assertIn('`%s`' % key, doc, 'the unproven list of NFS7-r8-jail.md')

    def test_the_null_call_is_the_proven_one(self):
        """44 bytes: record mark, xid, CALL, RPC 2, NFS 3, NULL, no auth
        (answered by the real daemon under chroot, NFS7-r8-jail.md)."""
        text = (HERE / 'nfs7-jail.sh').read_text()
        call = re.search(r"null_call\(\) \{\n\tprintf '([^']+)'", text).group(1)
        self.assertEqual(bytes(int(o, 8) for o in call.split('\\')[1:]),
                         bytes.fromhex('80000028' '72380001' '00000000' '00000002' '000186a3' '00000003') + bytes(20))
        self.assertEqual(re.search(r'\nNULL_REPLY=(\w+)', text).group(1), model.NULL_REPLY.hex())


if __name__ == '__main__':
    unittest.main()
