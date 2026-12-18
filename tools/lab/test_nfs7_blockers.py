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

import test_nfs7_tools as T
import test_nfs7_window as W

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
RUN = W.RUN
EVIDENCE = REPO / 'docs/lab/results/20261218-nfs7/W0-preflight/zrepl-full-0737.txt'
LAN_MAC = '58:9c:fc:4c:38:84'
NIC_MAC = '58:9c:fc:0a:55:02'
GIB = W.GIB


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
        bad = self.real.replace('     zroot/bhyve/rocky                   DONE (step 21/21',
                                '     zroot/bhyve/rocky                   ERROR (step 20/21', 1)
        self.assertNotEqual(bad, self.real)
        p = self.done(bad)
        self.assertIn('rc=1', p.stdout)
        self.assertIn('f3_to_f2_freebsd', p.stdout)

    def test_push_job_planning_error_fails(self):
        bad = self.real.replace('   Status: done\n', '   Status: planning-error\n', 1)
        p = self.done(bad)
        self.assertIn('rc=1', p.stdout)

    def test_other_error_in_the_local_job_fails(self):
        cases = {
            'an exit status 1 without its dependent-clones line': self.real.replace(
                "      ), (@2026-08-11-00:05:56-0: zfs exited with error: exit status 1\n",
                "      ), (@2026-08-11-00:05:56-0: zfs exited with error: exit status 1\n"
                "      ), (@2026-09-01-00:00:00-0: zfs exited with error: exit status 1\n      stderr:\n", 1),
            'another dataset': self.real.replace(
                '   zroot/var/log                                 Completed  (destroy 1 of 21 snapshots)',
                '   zroot/var/log                                 ERROR:destroys failed: (@x: dataset is busy\n      )', 1),
            'another reason on the known dataset': self.real.replace(
                "snapshot has dependent clones", 'dataset is busy', 1),
            'a snapshotting error': self.real.replace(
                '   State: waiting\n', '   State: waiting\n   zroot/usr SnapErr: zfs snapshot failed\n', 1),
        }
        for name, text in cases.items():
            with self.subTest(name):
                self.assertNotEqual(text, self.real)
                p = self.done(text)
                self.assertIn('rc=1', p.stdout, p.stdout)
                self.assertIn('local_zfs_snapshots', p.stdout)

    def test_missing_push_job_or_another_job_with_error_fails(self):
        no_push = self.real.replace('Job: f3_to_f2_freebsd', 'Job: something_else', 1)
        self.assertIn('rc=1', self.done(no_push).stdout)
        third = self.real.replace('== end', 'Job: third\nType: snap\n   Status: ExecErr\n== end')
        self.assertIn('rc=1', self.done(third).stdout)

    def test_w0_checks_use_it(self):
        f3 = W.snap(rocky='Running (42)') + ('== switch list\nNAME TYPE\npublic standard\n== ifconfig\nem0\n== routes\n'
                                            '== rocky.conf\nnetwork0_type: virtio-net\n== run dirs\n'
                                            + CONSOLE_OK + self.real)
        (self.b.t / 'f3').write_text(f3)
        (self.b.t / 'r').write_text(W.ROCKY_PRE)
        p = self.b.run('w0_checks "$T/f3" "$T/r" 0; echo rc=$?')
        self.assertIn('rc=0', p.stdout, p.stdout)


# --- iormesh VMs: observed, never touched ---------------------------------------------

IOM = ''.join('%s default uefi 2 2G - No {%s}\n' % (n, n) for n in ('iom1', 'iom2', 'iom3'))


def snap_iom(rocky='Stopped', **states):
    text = W.snap(rocky=rocky)
    rows = IOM.format(**{n: states.get(n, 'Stopped') for n in ('iom1', 'iom2', 'iom3')})
    return text.replace('== vmm\n', rows + '== vmm\n', 1)


class Iormesh(unittest.TestCase):
    def setUp(self):
        self.b = W.Bash(self)

    def test_admission_refuses_a_running_iom_vm(self):
        (self.b.t / 's').write_text(snap_iom())
        self.assertIn('rc=0', self.b.run('admit_rocky "$T/s"; echo rc=$?').stdout)
        for vm in ('iom1', 'iom2', 'iom3'):
            with self.subTest(vm):
                (self.b.t / 's').write_text(snap_iom(**{vm: 'Running (77)'}))
                p = self.b.run('admit_rocky "$T/s"; echo rc=$?')
                self.assertIn('rc=1', p.stdout)
                self.assertIn('foreign VM %s' % vm, p.stdout)

    def test_w0_stops_on_a_running_iom_vm(self):
        base = snap_iom(rocky='Running (42)', iom2='Running (77)') + (
            '== switch list\n== ifconfig\n== routes\n== rocky.conf\n== run dirs\n' + CONSOLE_OK
            + EVIDENCE.read_text())
        (self.b.t / 'f3').write_text(base)
        (self.b.t / 'r').write_text(W.ROCKY_PRE)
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

VMLOG_REAL = ('Dec 17 12:27:09:  [bhyve options: -c 4 -m 12G -AHPw -s 0:7:0,virtio-9p,homelabfs_poc=/x -u]\n'
              'Dec 17 12:27:09:  [bhyve devices: -s 0,hostbridge -s 31,lpc -s 0:4:0,nvme,/zroot/bhyve/rocky/disk0.img '
              '-s 0:5:0,virtio-net,tap0,mac=58:9c:fc:4c:38:84 -s 0:6:0,fbuf,tcp=127.0.0.1:5900,vga=io]\n')
CONF_REAL = T.CONF.replace('-s 7:0,virtio-9p', '-s 0:7:0,virtio-9p')


class SlotModel(unittest.TestCase):
    def setUp(self):
        self.r = T.Rig(self, 'nfs7-net.sh', {'vm': T.VM, 'ifconfig': T.IFCONFIG, 'sysrc': T.SYSRC})
        self.conf = self.r.path('zroot/bhyve/rocky/rocky.conf')
        self.conf.write_text(CONF_REAL)
        self.log = self.r.path('zroot/bhyve/rocky/vm-bhyve.log')
        self.log.write_text(VMLOG_REAL)
        (self.r.fake / 'vm-list').write_text(T.vm_list())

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
        line = VMLOG_REAL.splitlines()[1].replace(' -s 0:6:0', ' -s 0:5:1,virtio-net,tap1,mac=%s -s 0:6:0' % NIC_MAC)
        p = self.check(line)
        self.assertIn('rc=0', p.stdout, p.stdout)

    def test_wrong_place_or_duplicate_fails(self):
        cases = {
            'slot 6': VMLOG_REAL.splitlines()[1] + ' -s 0:6:0,virtio-net,tap1',
            'missing': VMLOG_REAL.splitlines()[1],
            'duplicate': VMLOG_REAL.splitlines()[1].replace(' -s 0:6:0', ' -s 0:5:1,virtio-net,tap1 -s 0:5:1,fbuf -s 0:6:0'),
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

CONSOLE_OK = ('== console\nbhyve console: -l com1,/dev/nmdm-rocky.1A\n'
              'crw-rw----  1 root  dialer  0x9b Dec 17 12:27 /dev/nmdm-rocky.1B\nvnc 127.0.0.1:5900\n')


class Console(unittest.TestCase):
    def setUp(self):
        self.b = W.Bash(self)

    def ok(self, text):
        (self.b.t / 'c').write_text(text)
        return self.b.run('console_ok "$T/c"; echo rc=$?')

    def test_nmdm_or_vnc_is_a_console(self):
        self.assertIn('rc=0', self.ok(CONSOLE_OK).stdout)
        self.assertIn('rc=0', self.ok('== console\nvnc 127.0.0.1:5900\n').stdout)
        self.assertIn('rc=0', self.ok('== console\ncrw-rw----  1 root  dialer  0x9b /dev/nmdm-rocky.1B\n').stdout)

    def test_no_console_fails(self):
        p = self.ok('== console\nls: /dev/nmdm-rocky.1B: No such file or directory\n')
        self.assertIn('rc=1', p.stdout)
        self.assertIn('no console', p.stdout)

    def test_w0_stops_without_a_console(self):
        f3 = W.snap(rocky='Running (42)') + ('== switch list\n== ifconfig\n== routes\n== rocky.conf\n== run dirs\n'
                                            '== console\nnothing\n' + EVIDENCE.read_text())
        (self.b.t / 'f3').write_text(f3)
        (self.b.t / 'r').write_text(W.ROCKY_PRE)
        p = self.b.run('w0_checks "$T/f3" "$T/r" 0; echo rc=$?')
        self.assertIn('rc=1', p.stdout)
        self.assertIn('no console', p.stdout)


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
        self.assertIn('W1b needs W1 passed', self.gate({'W0': 'passed'}, 'W1b').stdout)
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
        self.assertIn('== vmm\nrocky\n', (h.t / 'snap').read_text())
        (h.e / 'state.json').write_text(json.dumps({'W0': {'outcome': 'passed'}, 'W1': {'outcome': 'passed'}}))
        (h.e / 'W0-preflight').mkdir(exist_ok=True)
        self.m0(GIB * 2)
        (h.e / 'W0-preflight/facts.json').write_text('{"conf_sha": "%s", "kernel": "k"}' % ('c' * 64))

    def m0(self, free_bytes, rocky='Running (53521)'):
        """W0's recorded f3 read: available M0 = free_bytes (ARC at c_min)."""
        text = W.snap(rocky=rocky, free=free_bytes // 4096, arc=GIB)
        (self.h.e / 'W0-preflight/f3.txt').write_text(text)

    def w1b(self):
        self.h.log()
        p = self.h.main('run', '--step', 'W1b')
        p.log = self.h.log()
        return p

    def test_dry_run_passes_and_only_prints(self):
        p = self.w1b()
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('RESULT PASS W1b', p.stdout)
        self.assertIn('+ vms.sh --approved-action stop-rocky', p.stdout)
        self.assertIn('+ vms.sh --approved-action start-rocky', p.stdout)
        self.assertIn('projected', p.stdout)
        self.assertNotIn('stays stopped', p.stdout)
        self.assertEqual([e['cmd'] for e in p.log if not W.read_only(e)], [])
        self.assertNotIn('W1b', json.loads((self.h.e / 'state.json').read_text()))  # a dry run records no state

    def test_dry_run_refuses_a_low_m0_without_claiming_rocky_stopped(self):
        self.m0(GIB // 2)  # M0 0.5 GiB + 12 GiB < 13 GiB
        p = self.w1b()
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('RESULT STOP W1b', p.stdout)
        self.assertIn('Rocky is running', p.stdout)
        self.assertNotIn('stays stopped', p.stdout)

    def test_dry_run_still_refuses_what_the_stop_does_not_change(self):
        (self.h.t / 'snap').write_text(W.snap(rocky='Running (53521)', g0='Running (9)'))
        p = self.w1b()
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('hfs-test0 is not stopped', p.stdout)

    def test_dry_run_needs_w0s_record(self):
        (self.h.e / 'W0-preflight/f3.txt').unlink()
        p = self.w1b()
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('no W0 memory record', p.stdout)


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
        self.assertIn('console', p.stdout)
        self.assertIn('rc=1', p.stdout)
        cmds = [e['cmd'] for e in h.log()]
        self.assertFalse([c for c in cmds if c.startswith('vms.sh')], cmds)
        self.assertFalse([c for c in cmds if '--apply' in c.split()], cmds)


# --- B1: Rocky's LAN name pin (nfs7-rocky.sh) --------------------------------------------------------

LAN_FAKES = dict(T.ROCKY_FAKES)
LAN_FAKES['ip'] = T.LOG + '''case "$*" in
"-o -4 addr show") echo "2: enp0s5    inet 10.20.0.123/24 brd 10.20.0.255 scope global noprefixroute enp0s5"; if test -f "$FAKE/nic"; then echo "3: enp0s5f1    inet 172.31.254.2/24 scope global enp0s5f1"; fi ;;
"-o link show") echo "1: lo: <LOOPBACK> link/loopback 00:00:00:00:00:00"; echo "2: enp0s5: <UP> mtu 1500 link/ether 58:9c:fc:4c:38:84"; if test -f "$FAKE/nic"; then echo "3: enp0s5f1: <DOWN> mtu 1500 link/ether 58:9c:fc:0a:55:02"; fi ;;
*) : ;;
esac'''
LAN_FAKES['nmcli'] = T.LOG + '''f="$FAKE/nm"
case "$*" in
"-g GENERAL.CON-UUID device show enp0s5") echo 0123-uuid ;;
"-g connection.id connection show 0123-uuid") echo enp0s5 ;;
"-g connection.interface-name connection show 0123-uuid") cat "$f-if" 2>/dev/null; true ;;
"-g 802-3-ethernet.mac-address connection show 0123-uuid") cat "$f-mac" 2>/dev/null | sed 's/:/\\\\:/g' ;;
"-g match.interface-name connection show 0123-uuid") cat "$f-match" 2>/dev/null; true ;;
"connection modify 0123-uuid "*) shift 3; while [ $# -gt 0 ]; do case $1 in
  connection.interface-name) printf '%s' "$2" > "$f-if" ;; 802-3-ethernet.mac-address) printf '%s' "$2" > "$f-mac" ;; esac; shift 2; done ;;
esac'''
LAN_FAKES['udevadm'] = T.LOG + 'if test -f "$FAKE/linkfile"; then echo "ID_NET_LINK_FILE=$(cat "$FAKE/linkfile")"; fi; echo ID_NET_NAME=enp0s5'
LAN_FAKES['lsinitrd'] = T.LOG + 'echo usr/lib/systemd/network/99-default.link'
LINK = 'etc/systemd/network/10-hfs-lan.link'
LAN_READ_ONLY = T.READ_ONLY_CALLS + [r'ip -o -4 addr show', r'nmcli -g \S+ (device|connection) show \S+',
                                      r'udevadm info -q property /sys/class/net/\S+', r'lsinitrd ?']


class LanPin(unittest.TestCase):
    def setUp(self):
        self.r = T.Rig(self, 'nfs7-rocky.sh', LAN_FAKES)
        (self.r.fake / 'nm-if').write_text('enp0s5')
        self.link = self.r.root / LINK
        self.journal = self.r.root / 'var/tmp/hfs-nfs7-keep' / RUN / 'rocky.journal'

    def rk(self, *args):
        return self.r.run(args[0], '--run', RUN, *args[1:])

    def test_dry_run_changes_nothing(self):
        p = self.rk('lan-pin')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('MACAddress=%s' % LAN_MAC, p.stdout)
        self.assertIn('nmcli connection modify 0123-uuid', p.stdout)
        self.assertFalse(self.link.exists())
        for c in p.calls:
            self.assertTrue(any(re.fullmatch(x, c) for x in LAN_READ_ONLY), c)

    def test_apply_pins_name_and_binds_by_mac_with_rollback(self):
        p = self.rk('lan-pin', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        text = self.link.read_text()
        self.assertIn('[Match]\nMACAddress=%s\n' % LAN_MAC, text)
        self.assertIn('[Link]\nName=enp0s5\n', text)
        self.assertEqual(oct(self.link.stat().st_mode & 0o777), '0o644')
        self.assertEqual((self.r.fake / 'nm-mac').read_text(), LAN_MAC)
        self.assertEqual((self.r.fake / 'nm-if').read_text(), '')
        j = self.journal.read_text()
        self.assertIn('intent lan-link', j)
        self.assertIn('intent lan-conn uuid=0123-uuid if=enp0s5 mac=none', j)
        p = self.rk('lan-pin', '--apply')  # again: nothing to do
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse([c for c in p.calls if 'modify' in c])
        p = self.rk('lan-unpin', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse(self.link.exists())
        self.assertEqual((self.r.fake / 'nm-if').read_text(), 'enp0s5')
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
            'foreign link file': lambda: self.r.path(LINK).write_text('[Match]\nMACAddress=x\n'),
            'other MAC on the connection': lambda: (self.r.fake / 'nm-mac').write_text('58:9C:FC:00:00:09'),
            'match.interface-name set': lambda: (self.r.fake / 'nm-match').write_text('enp*'),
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
        (self.r.fake / 'linkfile').write_text('/etc/systemd/network/10-hfs-lan.link')
        p = self.rk('lan-check')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('PASS lan-check', p.stdout)
        p = self.rk('lan-check', '--with-nic')
        self.assertEqual(p.returncode, 1)
        self.assertIn(NIC_MAC, p.stderr)
        (self.r.fake / 'nic').touch()
        p = self.rk('lan-check', '--with-nic')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('enp0s5f1', p.stdout)
        for c in p.calls:
            self.assertTrue(any(re.fullmatch(x, c) for x in LAN_READ_ONLY), c)

    def test_lan_check_fails_when_the_name_moved(self):
        self.assertEqual(self.rk('lan-pin', '--apply').returncode, 0)
        (self.r.fake / 'linkfile').write_text('/usr/lib/systemd/network/99-default.link')
        p = self.rk('lan-check')
        self.assertEqual(p.returncode, 1)
        self.assertIn('10-hfs-lan.link', p.stderr)


if __name__ == '__main__':
    unittest.main()
