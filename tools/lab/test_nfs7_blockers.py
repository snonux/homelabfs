"""Offline tests for the W0 blockers B1-B3 of the NFS7 window (task a55).

docs/lab/results/20261218-nfs7/README.md lists the blockers W0 found;
docs/lab/NFS7-window-plan.md and docs/lab/NFS7-lan-pin.md hold the fix.
Fakes only: no host is contacted, except a throwaway sshd on 127.0.0.1
(skipped when sshd is missing) that proves the Rocky ssh options pin the
host key. Covered:

- B1: the vm-bhyve 1.7.5 slot model ("0:5 function 1") in plan,
  nfs7-net.sh and W5b; Rocky's LAN name pin (lan-pin, lan-check,
  lan-unpin); the NetworkManager binding by MAC; W1b's reboot proof as the
  gate for W5b; the read-only console check; a lost SSH stops the window
  without forcing Rocky.
- B2: every Rocky ssh carries HostKeyAlias=rocky, strict checking against
  docs/lab/rocky-known_hosts; an unpinned key still fails.
- B3: only the f3_to_f2_freebsd job decides; the one known prune error
  (job local_zfs_snapshots, dataset zroot/ROOT/default, dependent clones)
  is tolerated, any other error anywhere fails.
- iormesh: iom1-3 (and any other unknown VM) running stops admission and
  W0; the window never stops one.

Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_nfs7_*.py' -v
"""
from pathlib import Path
import json
import os
import re
import shutil
import socket
import subprocess
import tempfile
import time
import unittest

import nfs7_fixtures as fx
import test_nfs7_tools as T
import test_nfs7_window as W

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
RUN = W.RUN
RESULTS = REPO / 'docs/lab/results'
EVIDENCE = REPO / 'docs/lab/results/20261218-nfs7/W0-preflight/zrepl-full-0737.txt'
LAN_MAC = fx.LAN_MAC
NIC_MAC = fx.NIC_MAC
L = fx.lan()  # Rocky's recorded LAN: interface, address, MAC, NM connection and binding


# --- B3: the replication check -----------------------------------------------------

class Replication(unittest.TestCase):
    """repl_done reads only the push job; the local job may carry exactly the
    known prune error and nothing else."""

    def setUp(self):
        self.b = W.Bash(self)
        self.real = EVIDENCE.read_text()
        self.assertTrue(self.real.startswith('== zrepl\n'))

    def done(self, text):
        (self.b.t / 'f3').write_text(text)
        return self.b.run('repl_done "$T/f3"; echo rc=$?')

    def test_known_local_prune_error_alone_passes(self):
        """The W0 dump itself: push job done, local job ExecErr on
        zroot/ROOT/default only (dependent clones)."""
        p = self.done(self.real)
        self.assertIn('rc=0', p.stdout, p.stdout + p.stderr)

    def test_push_job_error_fails(self):
        bad = fx.FAULTS['zrepl: push job error'](self.real)
        self.assertNotEqual(bad, self.real)
        p = self.done(bad)
        self.assertIn('rc=1', p.stdout)
        self.assertIn('f3_to_f2_freebsd', p.stdout)

    def test_push_job_planning_error_fails(self):
        bad = fx.FAULTS['zrepl: push job planning-error'](self.real)
        p = self.done(bad)
        self.assertIn('rc=1', p.stdout)

    def test_other_error_in_the_local_job_fails(self):
        for name in ('zrepl: exit status 1 without its dependent-clones line', 'zrepl: another dataset fails',
                     'zrepl: another reason on the known dataset', 'zrepl: a snapshotting error'):
            text = fx.FAULTS[name](self.real)
            with self.subTest(name):
                self.assertNotEqual(text, self.real)
                p = self.done(text)
                self.assertIn('rc=1', p.stdout, p.stdout)
                self.assertIn('local_zfs_snapshots', p.stdout)

    def test_missing_push_job_or_another_job_with_error_fails(self):
        self.assertIn('rc=1', self.done(fx.FAULTS['zrepl: no push job'](self.real)).stdout)
        self.assertIn('rc=1', self.done(fx.FAULTS['zrepl: the known error in a third job'](self.real)).stdout)

    # --- a target that is out, as a person stated (205) ---

    AWAY = 'dial tcp 192.0.2.7:8888: connect: no route to host'

    def away(self, replication=None, receiver=None):
        """The W0 dump with the push job as zrepl 0.6 shows it without a target."""
        head, rest = self.real.split('Replication:\n', 1)
        _, rest = rest.split('Pruning Sender:\n', 1)
        sender, rest = rest.split('Pruning Receiver:\n', 1)
        _, rest = rest.split('Snapshotting:\n', 1)
        replication = replication or ('   Attempt #1\n   Status: planning-error\n   Last Run: 2026-12-26 12:26:14 +0200 EET (lasted 3s)\n'
                                      '   Problem: %s\n   \n' % self.AWAY)
        receiver = receiver or '   Status: PlanErr\n   Error: %s\n   \n' % self.AWAY
        return ('%sReplication:\n%sPruning Sender:\n%sPruning Receiver:\n%sSnapshotting:\n%s' % (head, replication, sender, receiver, rest))

    def stated(self, text):
        (self.b.t / 'f3').write_text(text)
        return self.b.run('repl_done "$T/f3" no-target; echo rc=$?').stdout

    def test_a_target_that_is_out_passes_only_when_stated(self):
        self.assertIn('rc=1', self.done(self.away()).stdout)
        out = self.stated(self.away())
        self.assertIn('rc=0', out)
        self.assertIn('NOTE job f3_to_f2_freebsd has no target', out)

    def test_the_statement_takes_what_zrepl_shows_while_it_tries_again(self):
        """Ten minutes of each try are a wait for the target; the pruning comes after it."""
        text = self.away(
            '   Connectivity: reconnecting with exponential backoff (since 2026-12-26 12:26:14 +0200 EET) (hard fail in 9m1s @ 2026-12-26 12:36:14 +0200 EET)\n'
            '   Attempt #2. Previous attempts failed with the following statuses:\n'
            '      #1: planning-error (failed at 2026-12-26 12:20:14 +0200 EET) (ran 3s)\n      \n'
            '   Status: planning-error\n   Last Run: 2026-12-26 12:26:14 +0200 EET (lasted 3s)\n   Problem: %s\n   \n' % self.AWAY, '   ...\n')
        self.assertIn('rc=0', self.stated(text))
        self.assertIn('rc=1', self.done(text).stdout)

    def test_the_statement_takes_a_job_that_was_removed(self):
        text = re.sub(r'(?ms)^Job: f3_to_f2_freebsd$.*?(?=^Job: )', '', self.real)
        self.assertNotEqual(text, self.real)
        self.assertIn('rc=0', self.stated(text))
        self.assertIn('rc=1', self.stated('== zrepl\n== end\n'))  # zrepl said nothing at all

    def test_a_job_under_another_name_may_have_a_target(self):
        text = self.real.replace('Job: f3_to_f2_freebsd\n', 'Job: f3_to_somewhere\n')
        self.assertNotEqual(text, self.real)
        self.assertIn('f3_to_somewhere: Type: push, and no job', self.stated(text))
        text = re.sub(r'(?ms)^Job: f3_to_f2_freebsd$.*?(?=^Job: )', '', self.real)
        for line in ('   Status: fan-out-filesystems\n', '     * zroot/bhyve/rocky STEPPING (step 1/2, 1 GiB/2 GiB)\n'):
            self.assertIn('rc=1', self.stated(text.replace('Type: snap\n', 'Type: snap\n' + line, 1)), line)

    def test_what_f3_really_said_without_a_target(self):
        """Two dumps of December: f2 was off, in the wait between two tries and after zrepl had given up."""
        for run in ('20261218-nfs7', '20261218-nfs7-r2'):
            text = (RESULTS / run / 'W0-preflight/f3.txt').read_text()
            with self.subTest(run):
                self.assertIn('planning-error', text)
                self.assertIn('rc=0', self.stated(text))
                self.assertIn('rc=1', self.done(text).stdout)

    def test_the_statement_takes_a_dataset_that_was_never_sent(self):
        never = ('   Status: ExecErr\n   zroot/new ERROR: replication cursor bookmark does not exist '
                 '(one successful replication is required before pruning works)\n')
        text = self.away().replace('Pruning Sender:\n', 'Pruning Sender:\n' + never, 1)
        self.assertIn('rc=0', self.stated(text))
        self.assertIn('rc=1', self.done(text).stdout)
        self.assertIn('rc=1', self.stated(text.replace(never, never + '   zroot/b ERROR: dataset is busy\n')))
        self.assertIn('rc=1', self.stated(text.replace(never, '   Status: ExecErr\n')))

    def test_a_transfer_is_busy(self):
        """zrepl 0.6 has neither "replicating" nor "planning" in a transfer that runs."""
        for line, busy in (('   Status: fan-out-filesystems', True), ('     * zroot/a STEPPING (step 1/2)', True), ('   Status: done', False), ('   Status: planning-error', False)):
            (self.b.t / 'dump').write_text('Job: a\n%s\n' % line)
            out = self.b.run('f() { cat "$T/dump"; }; F3=(f); REPL_WAIT=0; repl_idle; echo rc=$?').stdout
            self.assertIn('rc=%d' % busy, out, line)

    def test_the_statement_changes_nothing_while_the_target_is_there(self):
        self.assertIn('rc=0', self.stated(self.real))
        self.assertNotIn('NOTE', self.stated(self.real))

    def test_the_statement_covers_nothing_else(self):
        away, real = self.away(), self.real
        other = '   Attempt #1\n   Status: planning-error\n   Problem: %s\n   \n'
        again = ('   Attempt #2. Previous attempts failed with the following statuses:\n      #1: planning-error (failed at T) (ran 3s)\n      \n'
                 '   Status: %s\n   Started: T (lasting 1s)\n   \n')
        faults = {
            'another planning error': self.away(other % 'dataset zroot/bhyve: permission denied'),
            'planning-error without a reason': fx.FAULTS['zrepl: push job planning-error'](real),
            'a transfer that failed': fx.FAULTS['zrepl: push job error'](real),
            'a try that runs': self.away(again % 'planning'),
            'a transfer that runs': self.away(again % 'fan-out-filesystems' + '     * zroot/bhyve/rocky STEPPING (step 1/2)  error\n'),
            'the target prunes badly': self.away(receiver='   Status: ExecErr\n   zroot/bhyve/rocky ERROR: dataset is busy\n'),
            'the target refuses': self.away(receiver='   Status: PlanErr\n   Error: permission denied\n'),
            'no snapshots part': away.replace('Snapshotting:\n', 'Something:\n', 1),
        }
        for part, line in (('Pruning Sender:\n', '   Status: PlanErr\n   Error: %s\n' % self.AWAY),
                           ('Snapshotting:\n', '   Status: ErrorWait\n')):
            self.assertEqual(away.count(part) > 0, True)
            faults['an error under ' + part.strip()] = away.replace(part, part + line, 1)
        for name in ('zrepl: another dataset fails', 'zrepl: a snapshotting error', 'zrepl: the known error in a third job'):
            faults[name] = fx.FAULTS[name](away)
            self.assertNotEqual(faults[name], away)
        for name, text in faults.items():
            with self.subTest(name):
                self.assertIn('rc=1', self.stated(text))

    def test_w0_checks_use_it(self):
        self.assertIn(self.real.split('\n== end')[0], fx.f3_pre('A'))
        (self.b.t / 'f3').write_text(fx.f3_pre('A'))
        (self.b.t / 'r').write_text(fx.rocky_pre('A'))
        p = self.b.run('w0_checks "$T/f3" "$T/r" 0; echo rc=$?')
        self.assertIn('rc=0', p.stdout, p.stdout)


# --- iormesh VMs: observed, never touched ---------------------------------------------

def snap_iom(phase='B', **states):
    """The recorded vm list holds iom1-3 (Stopped); STATES runs some."""
    return fx.vary(fx.snapshot(phase), vm=states)


class Iormesh(unittest.TestCase):
    def setUp(self):
        self.b = W.Bash(self)

    def test_admission_refuses_a_running_iom_vm(self):
        (self.b.t / 's').write_text(snap_iom())
        self.assertIn('rc=0', self.b.run('admit_rocky "$T/s"; echo rc=$?').stdout)
        for vm in ('iom1', 'iom2', 'iom3'):
            with self.subTest(vm):
                (self.b.t / 's').write_text(snap_iom(**{vm: fx.RUNNING}))
                p = self.b.run('admit_rocky "$T/s"; echo rc=$?')
                self.assertIn('rc=1', p.stdout)
                self.assertIn('foreign VM %s' % vm, p.stdout)

    def test_w0_stops_on_a_running_iom_vm(self):
        (self.b.t / 'f3').write_text(fx.vary(fx.f3_pre('A'), vm={'iom2': fx.RUNNING}))
        (self.b.t / 'r').write_text(fx.rocky_pre('A'))
        p = self.b.run('w0_checks "$T/f3" "$T/r" 0; echo rc=$?')
        self.assertIn('rc=1', p.stdout)
        self.assertIn('foreign VM iom2', p.stdout)

    def test_the_window_never_stops_a_foreign_vm(self):
        """No tool names an iom VM or stops a VM by a name it computed:
        vms.sh stops only hfs-test0..2 and rocky by fixed names."""
        for tool in ('nfs7-window.sh', 'nfs7-net.sh', 'nfs7-rocky.sh', 'nfs7-serve.sh', 'nfs7-client.sh'):
            text = '\n'.join(l for l in (HERE / tool).read_text().splitlines() if not l.lstrip().startswith('#'))
            with self.subTest(tool):
                self.assertIsNone(re.search(r'\bvm\s+stop\b', text))
        vms = (HERE / 'vms.sh').read_text()
        self.assertIn('stop-lab) for i in 0 1 2; do stop_vm "hfs-test$i"; done', vms)
        self.assertNotIn('iom', vms)


# --- B2: the Rocky host key ---------------------------------------------------------------

class RockyHostKey(unittest.TestCase):
    def rocky_opts(self):
        b = W.Bash(self)
        p = b.run('printf "%s\\n" "${ROCKY[@]}"')
        return p.stdout.splitlines()

    def test_every_rocky_ssh_pins_the_alias(self):
        opts = self.rocky_opts()
        self.assertEqual(opts[0], 'ssh')
        self.assertEqual(opts[-1], 'root@rocky.lan')
        joined = ' '.join(opts)
        for want in ('StrictHostKeyChecking=yes', 'HostKeyAlias=rocky',
                     'UserKnownHostsFile=%s/docs/lab/rocky-known_hosts' % REPO, 'BatchMode=yes'):
            self.assertIn(want, joined)
        # No other Rocky ssh outside the ROCKY array in the tools.
        for tool in ('nfs7-window.sh', 'nfs7-rocky.sh', 'nfs7-client.sh', 'nfs7-net.sh', 'nfs7-serve.sh'):
            for line in (HERE / tool).read_text().splitlines():
                if 'rocky.lan' in line and 'ssh' in line:
                    with self.subTest(tool=tool, line=line):
                        self.assertIn('HostKeyAlias=rocky', line)

    def test_the_pin_file_names_the_alias(self):
        first = (REPO / 'docs/lab/rocky-known_hosts').read_text().split()[0]
        self.assertIn('rocky', first.split(','))

    @unittest.skipUnless(shutil.which('sshd') or Path('/usr/sbin/sshd').exists(), 'needs sshd')
    @unittest.skipUnless(shutil.which('ssh') and shutil.which('ssh-keygen'), 'needs ssh and ssh-keygen')
    def test_real_ssh_accepts_only_the_pinned_key(self):
        """A throwaway sshd: the tools' options against the repo's pin file
        (another key) fail host key verification; a known_hosts that pins
        this key under the alias `rocky` passes it (authentication then
        fails, which is after the host key check); a pin under `rocky.lan`
        only (the W0 B2 situation) fails."""
        t = Path(tempfile.mkdtemp(prefix='nfs7-sshd-'))
        self.addCleanup(shutil.rmtree, t, True)
        subprocess.run(['ssh-keygen', '-q', '-t', 'ed25519', '-N', '', '-f', str(t / 'hk')], check=True)
        with socket.socket() as s:
            s.bind(('127.0.0.1', 0))
            port = s.getsockname()[1]
        (t / 'cfg').write_text('ListenAddress 127.0.0.1\nPort %d\nHostKey %s\nPidFile %s\nUsePAM no\n'
                               'AuthorizedKeysFile none\nPasswordAuthentication no\nKbdInteractiveAuthentication no\n'
                               'StrictModes no\n' % (port, t / 'hk', t / 'pid'))
        sshd = shutil.which('sshd') or '/usr/sbin/sshd'
        Path('/run/sshd').mkdir(exist_ok=True) if os.geteuid() == 0 else None
        d = subprocess.Popen([sshd, '-D', '-e', '-f', str(t / 'cfg')], stderr=subprocess.PIPE, text=True)
        self.addCleanup(d.wait, 5)
        self.addCleanup(d.terminate)
        for _ in range(50):
            with socket.socket() as s:
                if s.connect_ex(('127.0.0.1', port)) == 0:
                    break
            time.sleep(0.1)
        opts = self.rocky_opts()[1:-1]
        key = (t / 'hk.pub').read_text().split()

        def connect(known):
            o = [x if not x.startswith('UserKnownHostsFile=') else 'UserKnownHostsFile=%s' % known for x in opts]
            return subprocess.run(['ssh'] + o + ['-F', '/dev/null', '-p', str(port), '-i', '/dev/null',
                                                 'root@127.0.0.1', 'true'],
                                  capture_output=True, text=True, timeout=30, stdin=subprocess.DEVNULL)

        p = connect(REPO / 'docs/lab/rocky-known_hosts')
        self.assertNotEqual(p.returncode, 0)
        self.assertRegex(p.stderr, r'Host key verification failed|REMOTE HOST IDENTIFICATION HAS CHANGED')
        (t / 'kh-lan').write_text('rocky.lan %s %s\n' % (key[0], key[1]))
        p = connect(t / 'kh-lan')
        self.assertIn('Host key verification failed', p.stderr)
        (t / 'kh-alias').write_text('rocky,10.20.0.123 %s %s\n' % (key[0], key[1]))
        p = connect(t / 'kh-alias')
        self.assertNotIn('Host key verification failed', p.stderr)
        self.assertIn('Permission denied', p.stderr)


# --- B1: the slot model ---------------------------------------------------------------------

VMLOG_REAL = ''.join(l + '\n' for l in fx.section(fx.f3_a(), 'vm-bhyve.log'))  # recorded
CONF_REAL = fx.rocky_conf_file()  # recorded (sysrc -a), in file form


class SlotModel(unittest.TestCase):
    def setUp(self):
        self.r = T.Rig(self, 'nfs7-net.sh', {'vm': T.VM, 'ifconfig': T.IFCONFIG, 'sysrc': T.SYSRC})
        T.f3_host(self.r)
        self.conf = self.r.path('zroot/bhyve/rocky/rocky.conf')
        self.conf.write_text(CONF_REAL)
        self.log = self.r.path('zroot/bhyve/rocky/vm-bhyve.log')
        self.log.write_text(VMLOG_REAL)

    def net(self, *args):
        return self.r.run('dry-run', '--run', RUN, *args)

    def test_network1_is_function_1_of_network0s_slot(self):
        p = self.net('--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('PASS slot check: network1 gets 0:5:1, free', p.stdout)

    def test_the_old_model_is_refused(self):
        for slot, msg in (('6', 'usage'), ('6:0', 'vm-bhyve gives network1 0:5:1'), ('5:2', 'vm-bhyve gives network1 0:5:1')):
            with self.subTest(slot):
                p = self.net('--expect-slot', slot)
                self.assertNotEqual(p.returncode, 0)
                self.assertIn(msg, (p.stdout + p.stderr).lower() if msg == 'usage' else p.stderr)

    def test_function_or_slot_in_use_is_refused(self):
        cases = {
            'function in use': (VMLOG_REAL.replace(' -s 0:6:0', ' -s 0:5:1,ahci -s 0:6:0'), CONF_REAL, 'already used'),
            'slot in bhyve_options': (VMLOG_REAL, CONF_REAL + 'bhyve_options="-s 0:5:3,virtio-rnd"\n', 'bhyve_options'),
        }
        for name, (log, conf, msg) in cases.items():
            with self.subTest(name):
                self.log.write_text(log)
                self.conf.write_text(conf)
                p = self.net('--expect-slot', '5:1')
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertIn(msg, p.stderr)


class SlotAfter(unittest.TestCase):
    """W5b reads the new bhyve devices line: network1 at 0:5 function 1."""

    def setUp(self):
        self.b = W.Bash(self)
        (self.b.t / 'e').mkdir()
        (self.b.t / 'e/plan.json').write_text(json.dumps({'expect_slot': '5:1'}))

    def check(self, line):
        (self.b.t / 'line').write_text(line)
        return self.b.run('slot_line_ok "$(cat "$T/line")"; echo rc=$?')

    def test_function_1_passes(self):
        p = self.check(fx.devices_line('C').strip())
        self.assertIn('rc=0', p.stdout, p.stdout)

    def test_wrong_place_or_duplicate_fails(self):
        a = fx.devices_line('A').strip()
        cases = {
            'slot 6': fx.FAULTS['devices: network1 at slot 6'](a),
            'missing': a,
            'duplicate': fx.FAULTS['devices: network1 twice at 0:5:1'](a),
        }
        for name, line in cases.items():
            with self.subTest(name):
                self.assertIn('rc=1', self.check(line).stdout)


class PlanSlot(unittest.TestCase):
    def test_plan_records_slot_and_function(self):
        b = W.Bash(self)
        for n in ('hbin', 'nft'):
            (b.t / n).write_bytes(n.encode())
        e = b.t / 'e'
        env = dict(os.environ, T=str(b.t), PATH='%s:%s' % (b.fakebin, os.environ['PATH']))
        run = lambda slot: subprocess.run(['bash', str(W.SCRIPT), 'plan', '--bin', str(b.t / 'hbin'), '--nfsfront-test',
                                           str(b.t / 'nft'), '--expect-slot', slot, '--run', RUN, '--evidence', str(e)],
                                          text=True, capture_output=True, env=env, timeout=60)
        p = run('5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(json.loads((e / 'plan.json').read_text())['expect_slot'], '5:1')
        p = run('5')
        self.assertEqual(p.returncode, 2)
        self.assertIn('SLOT:FUNCTION', p.stderr)


# --- B1: the console check ------------------------------------------------------------------------

CONSOLE_OK = fx.render_section(fx.f3_a(), 'console')  # A: log line and VNC
CONSOLE_B = fx.render_section(fx.f3_b(), 'console')   # B: Rocky stopped, no VNC


class Console(unittest.TestCase):
    def setUp(self):
        self.b = W.Bash(self)

    def ok(self, text):
        (self.b.t / 'c').write_text(text)
        return self.b.run('console_ok "$T/c"; echo rc=$?')

    def test_vnc_is_the_console(self):
        self.assertIn('rc=0', self.ok(CONSOLE_OK).stdout)

    def test_nmdm_alone_is_no_console(self):
        """R2: the nmdm device (r2's recorded line) gives no login on Rocky."""
        p = self.ok(CONSOLE_B + fx.nmdm())
        self.assertIn('rc=1', p.stdout)
        self.assertIn('no login', p.stdout)

    def test_no_console_fails(self):
        p = self.ok(CONSOLE_B)
        self.assertIn('rc=1', p.stdout)
        self.assertIn('no VNC listener', p.stdout)

    def test_w0_stops_without_a_console(self):
        f3 = fx.vary(fx.f3_pre('A'), sections={'console': fx.section(fx.f3_b(), 'console')})
        (self.b.t / 'f3').write_text(f3)
        (self.b.t / 'r').write_text(fx.rocky_pre('A'))
        p = self.b.run('w0_checks "$T/f3" "$T/r" 0; echo rc=$?')
        self.assertIn('rc=1', p.stdout)
        self.assertIn('no VNC listener', p.stdout)


# --- B1: the step order and a lost SSH -------------------------------------------------------------

class Gate(unittest.TestCase):
    def setUp(self):
        self.b = W.Bash(self)
        (self.b.t / 'e').mkdir()

    def gate(self, states, step):
        (self.b.t / 'e/state.json').write_text(json.dumps({s: {'outcome': o} for s, o in states.items()}))
        return self.b.run('(step_gate %s) 2>&1; echo rc=$?' % step)

    def test_w5b_needs_the_recorded_pin_proof(self):
        done = {s: 'passed' for s in ('W0', 'W1', 'W2', 'W3', 'W4', 'W5')}
        p = self.gate(done, 'W5b')
        self.assertIn('W5b needs W1b passed', p.stdout)
        p = self.gate(dict(done, W1b='failed'), 'W5b')
        self.assertIn('W5b needs W1b passed', p.stdout)
        p = self.gate(dict(done, W1b='passed'), 'W5b')
        self.assertIn('rc=0', p.stdout, p.stdout)

    def test_w1b_follows_w1_and_w2_follows_w1b(self):
        self.assertIn('W1a needs W1 passed', self.gate({'W0': 'passed'}, 'W1a').stdout)
        self.assertIn('W1b needs W1a passed', self.gate({'W0': 'passed', 'W1': 'passed'}, 'W1b').stdout)
        self.assertIn('W2 needs W1b passed', self.gate({'W0': 'passed', 'W1': 'passed'}, 'W2').stdout)


class W1bDryRun(unittest.TestCase):
    """Review a55b round 1: W1b's dry run with Rocky running. The live
    snapshot lists `rocky` under vmm (as the real f3 does), so the start
    admission is evaluated as the stop would leave it: W0's recorded M0 plus
    Rocky's 12 GiB, Rocky's context dropped. The commands are only printed."""

    def setUp(self):
        self.h = W.Hosts(self.addCleanup)
        h = self.h
        p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        h.world('running')
        self.assertEqual(fx.section(fx.parse((h.t / 'snap').read_text()), 'vmm'), ['rocky'])
        (h.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in ('W0', 'W1', 'W1a')}))
        (h.e / 'W0-preflight').mkdir(exist_ok=True)
        (h.e / 'W0-preflight/f3.txt').write_text(fx.f3_pre('A'))  # W0's record: M0 13.27 GiB
        (h.e / 'W0-preflight/facts.json').write_text(json.dumps({'conf_sha': fx.section(fx.f3_a(), 'rocky.conf sha256')[0], 'kernel': fx.kernel()}))

    def w1b(self):
        self.h.log()
        p = self.h.main('run', '--step', 'W1b')
        p.log = self.h.log()
        return p

    def test_dry_run_passes_and_only_prints(self):
        p = self.w1b()
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual(p.stdout.rstrip('\n').splitlines()[-1], W.DRY_END % 'W1b')   # task bc5
        self.assertNotIn('RESULT PASS', p.stdout)
        self.assertIn('+ vms.sh --approved-action stop-rocky', p.stdout)
        self.assertIn('+ vms.sh --approved-action start-rocky', p.stdout)
        self.assertIn('projected', p.stdout)
        self.assertNotIn('stays stopped', p.stdout)
        self.assertEqual([e['cmd'] for e in p.log if not W.read_only(e)], [])
        self.assertNotIn('W1b', json.loads((self.h.e / 'state.json').read_text()))  # a dry run records no state

    def test_dry_run_refuses_a_low_m0_without_claiming_rocky_stopped(self):
        # W0's record with M0 0: 12 GiB < 13 GiB.
        (self.h.e / 'W0-preflight/f3.txt').write_text(fx.vary(fx.f3_pre('A'), sysctl={
            'vm.stats.vm.v_free_count': 0, 'vm.stats.vm.v_inactive_count': 0, 'kstat.zfs.misc.arcstats.size': 527494912}))
        p = self.w1b()
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('RESULT STOP W1b', p.stdout)
        self.assertIn('Rocky is running', p.stdout)
        self.assertNotIn('stays stopped', p.stdout)

    def test_dry_run_still_refuses_what_the_stop_does_not_change(self):
        (self.h.t / 'snap').write_text(fx.vary(fx.snapshot('A'), vm={'hfs-test0': fx.RUNNING}))
        p = self.w1b()
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('hfs-test0 is not stopped', p.stdout)

    def test_dry_run_needs_w0s_record(self):
        (self.h.e / 'W0-preflight/f3.txt').unlink()
        p = self.w1b()
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('no W0 memory record', p.stdout)


class B4Who(unittest.TestCase):
    """B4 (r2): the tools reach Rocky by ssh without a tty, so `who` is
    empty (r2's recording); empty means nobody is logged in. Root on a tty
    or another user STOPs the clean stop (W1b, W2)."""

    setUp = W1bDryRun.setUp
    w1b = W1bDryRun.w1b

    def who(self, text):
        (self.h.t / 'rec/who').write_text(text)

    def test_recorded_empty_who_passes(self):
        self.assertEqual(fx.who(), '')
        self.who(fx.who())
        p = self.w1b()
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('+ vms.sh --approved-action stop-rocky', p.stdout)
        (self.h.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in ('W0', 'W1', 'W1a', 'W1b')}))
        p = self.h.main('run', '--step', 'W2')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn(W.DRY_END % 'W2', p.stdout)   # a dry run (task bc5)

    def test_a_login_stops(self):
        for name in ('who (root on a tty)', 'who (another user)'):
            with self.subTest(name):
                self.who(fx.NOT_RECORDED[name])
                p = self.w1b()
                self.assertNotEqual(p.returncode, 0)
                self.assertIn('someone is logged in on Rocky', p.stdout)
                self.assertIn(fx.NOT_RECORDED[name].split()[0], p.stdout)
                self.assertNotIn('+ vms.sh --approved-action stop-rocky', p.stdout)


class LostSsh(unittest.TestCase):
    """Rocky runs but does not answer ssh: STOP and report; no rollback, no
    vms.sh call, never a forced stop."""

    def test_stop_without_ssh_rolls_nothing_back(self):
        h = W.Hosts(self.addCleanup)
        p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        h.world('running')
        (h.t / 'rocky-no-ssh').touch()
        (h.e / 'journal').write_text('x intent W1\nx intent rocky-stopped\n')
        h.log()
        p = h.bash('APPLY=1 AF=(--apply) RUN=%s E=%s STEP=W1b; stop_window W1b 1; echo rc=$?' % (RUN, h.e))
        self.assertIn('ROCKY-UNREACHABLE', p.stdout)
        self.assertIn('ssh -L 5900:127.0.0.1:5900 f3', p.stdout)
        self.assertIn('rc=1', p.stdout)
        cmds = [e['cmd'] for e in h.log()]
        self.assertFalse([c for c in cmds if c.startswith('vms.sh')], cmds)
        self.assertFalse([c for c in cmds if '--apply' in c.split()], cmds)


# --- B1: Rocky's LAN name pin (nfs7-rocky.sh) --------------------------------------------------------

LAN_FAKES = dict(T.ROCKY_FAKES)
LAN_FAKES['ip'] = T.LOG + '''c=a; if test -f "$FAKE/nic"; then c=c; fi
case "$*" in
"-o -4 addr show") cat "$FAKE/addr-$c" ;;
"-o link show") cat "$FAKE/link-$c" ;;
*) : ;;
esac'''
LAN_FAKES['nmcli'] = T.LOG + '''f="$FAKE/nm" u=$(cat "$FAKE/nm-uuid")
case "$*" in
"-g GENERAL.CON-UUID device show $(cat "$FAKE/nm-dev")") echo "$u" ;;
"-g connection.interface-name connection show $u") cat "$f-if" 2>/dev/null; true ;;
"-g 802-3-ethernet.mac-address connection show $u") cat "$f-mac" 2>/dev/null | sed 's/:/\\\\:/g' ;;
"-g match.interface-name connection show $u") cat "$f-match" 2>/dev/null; true ;;
"connection modify $u "*) shift 3; while [ $# -gt 0 ]; do case $1 in
  connection.interface-name) printf '%s' "$2" > "$f-if" ;; 802-3-ethernet.mac-address) printf '%s' "$2" > "$f-mac" ;; esac; shift 2; done ;;
esac'''
LAN_FAKES['udevadm'] = T.LOG + 'cat "$FAKE/udev"'
LAN_FAKES['lsinitrd'] = T.LOG + 'cat "$FAKE/lsinitrd"'


def lan_host(rig):
    """The fake Rocky's LAN answers: recorded (fx.lan(), the udev
    properties) or built from recorded values (NOT_RECORDED)."""
    nr = fx.NOT_RECORDED
    files = {'addr-a': nr['ip -o -4 addr show'], 'addr-c': nr['ip -o -4 addr show (C)'],
             'link-a': nr['ip -o link show'], 'link-c': nr['ip -o link show (C)'],
             'nm-uuid': nr['nmcli GENERAL.CON-UUID'], 'nm-dev': L['if'],
             'nm-if': L['bind_if'], 'nm-mac': L['bind_mac'], 'udev': fx.udev_lan(), 'lsinitrd': nr['lsinitrd']}
    for name, text in files.items():
        (rig.fake / name).write_text(text)


LINK = 'etc/systemd/network/10-hfs-lan.link'
LAN_READ_ONLY = T.READ_ONLY_CALLS + [r'ip -o -4 addr show', r'nmcli -g \S+ (device|connection) show \S+',
                                      r'udevadm info -q property /sys/class/net/\S+', r'lsinitrd ?']


# Another MAC, recorded: f3's vm-public bridge (ifconfig in f3.txt).
F3_PUBLIC_MAC = next(l.split()[1] for l in fx.section(fx.f3_a(), 'ifconfig') if l.strip().startswith('ether 58:9c:fc:10'))


class LanPin(unittest.TestCase):
    def setUp(self):
        self.r = T.Rig(self, 'nfs7-rocky.sh', LAN_FAKES)
        lan_host(self.r)
        self.link = self.r.root / LINK
        self.journal = self.r.root / 'var/tmp/hfs-nfs7-keep' / RUN / 'rocky.journal'

    def rk(self, *args):
        return self.r.run(args[0], '--run', RUN, *args[1:])

    def test_dry_run_changes_nothing(self):
        p = self.rk('lan-pin')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('MACAddress=%s' % LAN_MAC, p.stdout)
        self.assertIn('nmcli connection modify ' + L['uuid'], p.stdout)
        self.assertFalse(self.link.exists())
        for c in p.calls:
            self.assertTrue(any(re.fullmatch(x, c) for x in LAN_READ_ONLY), c)

    def test_apply_pins_name_and_binds_by_mac_with_rollback(self):
        p = self.rk('lan-pin', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        text = self.link.read_text()
        self.assertIn('[Match]\nMACAddress=%s\n' % LAN_MAC, text)
        self.assertIn('[Link]\nName=%s\n' % L['if'], text)
        self.assertEqual(oct(self.link.stat().st_mode & 0o777), '0o644')
        self.assertEqual((self.r.fake / 'nm-mac').read_text(), LAN_MAC)
        self.assertEqual((self.r.fake / 'nm-if').read_text(), '')
        j = self.journal.read_text()
        self.assertIn('intent lan-link', j)
        self.assertIn('intent lan-conn uuid=%s if=%s mac=none' % (L['uuid'], L['bind_if']), j)
        p = self.rk('lan-pin', '--apply')  # again: nothing to do
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse([c for c in p.calls if 'modify' in c])
        p = self.rk('lan-unpin', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse(self.link.exists())
        self.assertEqual((self.r.fake / 'nm-if').read_text(), L['bind_if'])
        self.assertEqual((self.r.fake / 'nm-mac').read_text(), '')
        self.assertIn('reboot', p.stdout)

    def test_connection_already_bound_by_mac_is_left(self):
        (self.r.fake / 'nm-mac').write_text(LAN_MAC.upper())
        p = self.rk('lan-pin', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse([c for c in p.calls if 'modify' in c])
        self.assertIn('bound by MAC', p.stdout)

    def test_refusals(self):
        cases = {
            'foreign link file': lambda: self.r.path(LINK).write_text('[Match]\nMACAddress=%s\n' % F3_PUBLIC_MAC),
            'other MAC on the connection': lambda: (self.r.fake / 'nm-mac').write_text(F3_PUBLIC_MAC),
            'match.interface-name set': lambda: (self.r.fake / 'nm-match').write_text(fx.FAULT_ANSWERS['nmcli match.interface-name']),
        }
        for name, hook in cases.items():
            with self.subTest(name):
                for f in ('nm-mac', 'nm-match'):
                    (self.r.fake / f).unlink(missing_ok=True)
                if self.link.exists():
                    self.link.unlink()
                hook()
                p = self.rk('lan-pin', '--apply')
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertFalse(self.journal.exists() and 'intent lan-conn ' in self.journal.read_text())

    def test_unpin_refused_while_network1_is_present(self):
        self.assertEqual(self.rk('lan-pin', '--apply').returncode, 0)
        (self.r.fake / 'nic').touch()
        p = self.rk('lan-unpin', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('rename', p.stderr)
        self.assertTrue(self.link.exists())

    def test_lan_check(self):
        p = self.rk('lan-check')
        self.assertEqual(p.returncode, 1, p.stdout)  # no pin yet
        self.assertEqual(self.rk('lan-pin', '--apply').returncode, 0)
        (self.r.fake / 'udev').write_text(fx.NOT_RECORDED['udevadm (pinned)'])
        p = self.rk('lan-check')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('PASS lan-check', p.stdout)
        p = self.rk('lan-check', '--with-nic')
        self.assertEqual(p.returncode, 1)
        self.assertIn(NIC_MAC, p.stderr)
        (self.r.fake / 'nic').touch()
        p = self.rk('lan-check', '--with-nic')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn(fx.NIC_IF, p.stdout)
        for c in p.calls:
            self.assertTrue(any(re.fullmatch(x, c) for x in LAN_READ_ONLY), c)

    def w5b(self, f0=False):
        """Rocky after W5b's start: slot 5 has two functions; the initramfs
        names the LAN NIC enp0s5f0, the real root's udev renames it by
        10-hfs-lan.link (r3 W1b.log); F0: the rename did not happen."""
        self.assertEqual(self.rk('lan-pin', '--apply').returncode, 0)
        (self.r.fake / 'nic').touch()
        (self.r.fake / 'udev').write_text(fx.NOT_RECORDED['udevadm (W5b)'])
        if f0:
            for name, key in (('addr-c', 'ip -o -4 addr show (C, f0)'), ('link-c', 'ip -o link show (C, f0)')):
                (self.r.fake / name).write_text(fx.NOT_RECORDED[key])

    def test_w5b_rename_from_f0_by_the_link_file_passes(self):
        self.w5b()
        p = self.rk('lan-check', '--with-nic')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('named by /etc/systemd/network/10-hfs-lan.link', p.stdout)
        self.assertIn('network1: %s' % fx.NIC_IF, p.stdout)

    def test_w5b_lan_nic_left_at_f0_fails_closed(self):
        self.w5b(f0=True)
        p = self.rk('lan-check', '--with-nic')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn("is on '%sf0'" % L['if'], p.stderr)

    def test_w5b_f0_renamed_by_another_link_file_fails_closed(self):
        self.w5b()
        (self.r.fake / 'udev').write_text(fx.FAULT_ANSWERS['udevadm (W5b, default .link)'])
        p = self.rk('lan-check', '--with-nic')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('was not named by 10-hfs-lan.link', p.stderr)

    def test_w5b_network1_mac_on_more_than_one_interface_fails_closed(self):
        self.w5b()
        link = fx.NOT_RECORDED['ip -o link show (C)']
        (self.r.fake / 'link-c').write_text(link + link.splitlines(True)[-1])
        p = self.rk('lan-check', '--with-nic')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('not on one interface', p.stderr)

    def test_lan_check_fails_when_port_111_listens(self):
        """Review a55b round 5, M5: with the pin in place, lan-check fails
        while something listens on port 111 (R1), and names the port."""
        self.assertEqual(self.rk('lan-pin', '--apply').returncode, 0)
        (self.r.fake / 'udev').write_text(fx.NOT_RECORDED['udevadm (pinned)'])
        p = self.rk('lan-check')
        self.assertEqual(p.returncode, 0, p.stderr)  # the same host, port 111 quiet: passes
        (self.r.fake / 'ss-111').write_text(fx.NOT_RECORDED['ss port 111 (listening)'])
        p = self.rk('lan-check')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('port 111', p.stderr)
        self.assertNotIn('PASS lan-check', p.stdout)

    def test_lan_check_fails_when_the_name_moved(self):
        self.assertEqual(self.rk('lan-pin', '--apply').returncode, 0)
        (self.r.fake / 'udev').write_text(fx.udev_lan())  # as recorded: 99-default.link
        p = self.rk('lan-check')
        self.assertEqual(p.returncode, 1)
        self.assertIn('10-hfs-lan.link', p.stderr)


if __name__ == '__main__':
    unittest.main()
