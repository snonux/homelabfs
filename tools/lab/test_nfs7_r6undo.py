"""B7: undo-w3 on the real state of its r6 dry run (2026-12-19).

The dry run of `undo-w3 --from r5` on the real hosts STOPPED with nothing
applied (docs/lab/results/20261219-nfs7-r6-undo/): `nfs7-net.sh status`
ran W0's slot check, which wants one virtio-net, so it always failed while
network1 existed, the state undo-w3 is for. This file rebuilds f3 from that
evidence (Rocky's slots, rocky.conf with SHA-256 b0ed1e08..., the keep copy
c101adf1..., r5's net.journal, pf, the pin snapshot's vm list and memory)
and runs the real nfs7-net.sh on it, alone and under the driver:

- the fake reproduces the evidence's read-only lines; `status` reports
  without exiting 1; `undo-check` passes there and fails closed, with a
  named reason, on a third NIC, another slot, another switch, another
  config SHA-256, a missing journal line, a pin, or --apply;
- undo-w3's dry run passes and reaches every D4 step in order, with the
  rollback's read-only part and the admission really read (G1, G2); each
  fault stops it with its reason and changes nothing; its apply restores
  the byte copy and destroys the switch;
- one run name, one evidence folder: the lookups refuse two, and a window
  never runs in undo-w3's folder (nor undo-w3 in a window's).
"""
from pathlib import Path
import hashlib
import json
import re
import shutil
import subprocess
import tempfile
import unittest

import nfs7_fixtures as fx
import test_nfs7_keep as K
import test_nfs7_tools as T
import test_nfs7_window as W

REPO = W.HERE.parent.parent
EV = REPO / 'docs/lab/results/20261219-nfs7-r6-undo'
R5 = fx.R5
UNDO = 'nfs7-20261219-r7'   # the tests' undo run: a name no committed folder holds
GIT_KEYS = {k: v for k, v in K.GIT_ENV.items() if k.startswith('GIT_CONFIG_')}
FACTS = json.loads((fx.REC_R5 / 'W0-preflight/facts.json').read_text())
CONF_SHA, KERNEL = FACTS['conf_sha'], FACTS['kernel']
SLOT = json.loads((fx.REC_R5 / 'plan.json').read_text())['expect_slot']
CONF_BEFORE = fx.conf_copy_r3()          # W3's byte copy, as recorded (r3; r5's W0 SHA-256)
CONF_AFTER = fx.conf_after_w3()           # + sysrc's three keys: the evidence's SHA-256
assert CONF_AFTER.startswith(CONF_BEFORE)
VMLOG = fx.vm_bhyve_log().replace(fx.devices_line('A'), fx.devices_line('C'))
assert VMLOG != fx.vm_bhyve_log()
VMLOG_THIRD = VMLOG.replace(fx.devices_line('C'), fx.devices_line_third())
VMLOG_MOVED = VMLOG.replace(fx.devices_line('C'), fx.devices_line_moved('0:8:0'))
assert VMLOG not in (VMLOG_THIRD, VMLOG_MOVED)
BRIDGE = fx.section(fx.f3_c(), 'switch list')[-1].split()[2]   # the switch's interface, recorded
NET_FAKES = {'vm': T.VM, 'ifconfig': T.IFCONFIG, 'sysrc': T.SYSRC}


def sha(text):
    return hashlib.sha256(text.encode()).hexdigest()


def ev(name):
    return (EV / name).read_text()


def ev_state():
    """undo-w3.log's read-only state lines: rocky to the last slot."""
    lines = ev('undo-w3.log').splitlines()
    return lines[lines.index('f3 state for %s (read-only)' % R5):
                 lines.index('vm-bhyve slot code (read-only, for the reviewer):')]


def ev_journal():
    """r5's net.journal on f3, as component 3 read it."""
    return [l for l in ev('undo-w3-components.txt').splitlines() if re.match(r'\S+Z (intent|result) ', l)]


def snap_section(text, name):
    out, cur = [], None
    for l in text.splitlines():
        if l.startswith('== '):
            cur = l[3:]
        elif cur == name:
            out.append(l)
    return out


SNAP = ev('pin-snapshot.txt')            # f3_snapshot during the dry run (Rocky running)
VM_RUNNING = ''.join(l + '\n' for l in snap_section(SNAP, 'vm list'))
SNAP_STOPPED = fx.snapshot_after_stop(SNAP)   # ASSUMED: Rocky stopped (nfs7_fixtures)
VM_STOPPED = ''.join(l + '\n' for l in snap_section(SNAP_STOPPED, 'vm list'))
assert SNAP_STOPPED.count('Stopped') == 8 and '== vmm\n== swap' in SNAP_STOPPED


def m0(snap):
    """Section 2's available memory of a snapshot, by hand."""
    s = dict(l.split(': ') for l in snap_section(snap, 'sysctl'))
    n = lambda k: int(s[k])
    return ((n('vm.stats.vm.v_free_count') + n('vm.stats.vm.v_inactive_count')) * n('hw.pagesize')
            + max(0, n('kstat.zfs.misc.arcstats.size') - n('kstat.zfs.misc.arcstats.c_min')))


LOW_MEMORY = fx.low_memory(SNAP)
assert m0(LOW_MEMORY) + 12 * 2 ** 30 < 13 * 2 ** 30


def build_f3(root, fake):
    """f3 as the r6-undo dry run read it: r5's W3 and W5b left in place."""
    def put(rel, text):
        p = Path(root) / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)
    put('zroot/bhyve/rocky/rocky.conf', CONF_AFTER)
    put('zroot/bhyve/rocky/vm-bhyve.log', VMLOG)
    keep = 'var/tmp/hfs-nfs7-keep/%s/' % R5
    put(keep + 'rocky.conf.before', CONF_BEFORE)
    put(keep + 'rocky.conf.before.sha256', CONF_SHA + '\n')
    put(keep + 'net.journal', ''.join(l + '\n' for l in ev_journal()))
    fake = Path(fake)
    for name, text in (('vm-list', VM_RUNNING), ('vm-list-running', VM_RUNNING), ('vm-list-stopped', VM_STOPPED),
                       ('switches', ''.join(l + '\n' for l in fx.section(fx.f3_c(), 'switch list'))),
                       ('if-' + BRIDGE, fx.NOT_RECORDED['ifconfig vm-hfsnfs']),
                       ('pf', next(l for l in ev_state() if l.startswith('pf: '))[4:] + '\n')):
        (fake / name).write_text(text)


class Fake(unittest.TestCase):
    """The fake f3 is the evidence's f3."""

    def test_recorded_hashes(self):
        self.assertEqual(sha(CONF_BEFORE), CONF_SHA)
        self.assertIn('rocky.conf sha256: %s' % sha(CONF_AFTER), ev_state())
        self.assertIn(sha(CONF_BEFORE), ev('undo-w3-components.txt'))
        self.assertEqual(len(ev_journal()), 6)


class NetOnR6Undo(unittest.TestCase):
    """nfs7-net.sh alone on the r6-undo f3."""

    def setUp(self):
        self.r = T.Rig(self, 'nfs7-net.sh', NET_FAKES)
        build_f3(self.r.root, self.r.fake)
        self.keep = self.r.root / ('var/tmp/hfs-nfs7-keep/%s' % R5)
        self.conf = self.r.root / 'zroot/bhyve/rocky/rocky.conf'
        self.log = self.r.root / 'zroot/bhyve/rocky/vm-bhyve.log'

    def net(self, *args):
        return self.r.run(args[0], '--run', R5, *args[1:])

    def check(self, *extra):
        return self.net('undo-check', '--pin-clear', '--expect-slot', SLOT, '--conf-sha', CONF_SHA, *extra)

    def test_status_reports_the_evidences_state_and_exits_0(self):
        """Red first: status exited 1 here (FAIL slot check, as on f3)."""
        p = self.net('status')
        self.assertEqual(p.returncode, 0, p.stdout[-1500:] + p.stderr)
        out = p.stdout.splitlines()
        i = out.index(ev_state()[0])
        self.assertEqual(out[i:i + len(ev_state())], ev_state())
        self.assertNotIn('FAIL', p.stdout + p.stderr)

    def test_undo_check_passes_and_reads_only(self):
        t0 = T.tree(self.r.root, self.r.fake)
        p = self.check()
        self.assertEqual(p.returncode, 0, p.stdout[-1500:] + p.stderr)
        self.assertIn('PASS slot check (undo): network0 0:5:0, network1 0:5:1, nothing else', p.stdout)
        self.assertIn("PASS undo-check: f3 is as %s's W3 left it; the rollback restores the byte copy (SHA-256 %s)"
                      % (R5, CONF_SHA), p.stdout)
        self.assertEqual(T.tree(self.r.root, self.r.fake), t0)
        self.assertEqual([c for c in p.calls if not any(re.fullmatch(x, c) for x in T.READ_ONLY_CALLS)], [])

    def test_undo_check_faults(self):
        copy = self.keep / 'rocky.conf.before'
        cases = {
            'third NIC': (lambda: self.log.write_text(VMLOG_THIRD), (), 1, 'want network0 and network1 (two virtio-net) as W3 and W5b left them, found: 0:5:0 0:5:1 0:5:2'),
            'wrong slot': (lambda: self.log.write_text(VMLOG_MOVED), (),
                           1, 'network1 is at 0:8:0, the filled plan says 0:5:1'),
            'no network1 start': (lambda: self.log.write_text(fx.vm_bhyve_log()), (), 1, 'found: 0:5:0 '),
            'plan slot differs': (None, ('--expect-slot', '6:1'), 1, 'network1 is at 0:5:1, the filled plan says 0:6:1'),
            'wrong switch': (lambda: self.conf.write_text(CONF_AFTER.replace('switch="hfsnfs"', 'switch="public"')), (),
                             1, "rocky.conf is not the byte copy plus W3's three keys"),
            'another line': (lambda: self.conf.write_text(CONF_AFTER + 'loader="uefi"\n'), (),
                             1, "rocky.conf is not the byte copy plus W3's three keys"),
            'copy changed': (lambda: copy.write_text(CONF_BEFORE.replace('graphics_wait="no"', 'graphics_wait="yes"')), (),
                             1, 'does not match its SHA-256 %s' % CONF_SHA),
            'copy hash recorded differs': (lambda: (self.keep / 'rocky.conf.before.sha256').write_text('0' * 64 + '\n'), (),
                                           1, "the byte copy's recorded SHA-256 %s is not W0's %s" % ('0' * 64, CONF_SHA)),
            'conf-sha differs': (None, ('--conf-sha', 'f' * 64), 1, "is not W0's %s" % ('f' * 64)),
            'no copy': (lambda: copy.unlink(), (), 1, 'no byte copy'),
            'no nic-apply result': (lambda: (self.keep / 'net.journal').write_text(
                ''.join(l + '\n' for l in ev_journal() if 'result nic-apply' not in l)), (), 1, 'no "result nic-apply rc=0"'),
            'rollback begun': (lambda: (self.keep / 'net.journal').write_text(
                ''.join(l + '\n' for l in ev_journal()) + 't intent rollback-conf\n'), (), 1, 'holds a rollback already'),
            'no journal': (lambda: (self.keep / 'net.journal').unlink(), (), 1, 'no journal'),
            'switch absent': (lambda: (self.r.fake / 'switches').write_text(
                ''.join(l + '\n' for l in fx.section(fx.f3_a(), 'switch list'))), (), 1, 'switch hfsnfs is absent'),
            'pinned': (lambda: self.r.path('var/tmp/hfs-nfs7-PINNED').write_text('pinned\n'), (), 3, 'PINNED'),
        }
        for name, (edit, extra, rc, msg) in cases.items():
            with self.subTest(name):
                shutil.rmtree(self.r.root)
                self.r.root.mkdir()
                build_f3(self.r.root, self.r.fake)
                if edit:
                    edit()
                t0 = T.tree(self.r.root, self.r.fake)
                args = ['--pin-clear', '--expect-slot', SLOT, '--conf-sha', CONF_SHA]
                for i in range(0, len(extra), 2):
                    args[args.index(extra[i]) + 1] = extra[i + 1]
                p = self.net('undo-check', *args)
                self.assertEqual(p.returncode, rc, p.stdout[-800:] + p.stderr)
                self.assertIn(msg, p.stdout + p.stderr)
                self.assertNotIn('PASS undo-check', p.stdout)
                self.assertEqual(T.tree(self.r.root, self.r.fake), t0)

    def test_undo_check_refusals(self):
        p = self.check('--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('undo-check is read-only', p.stderr)
        p = self.net('undo-check', '--expect-slot', SLOT, '--conf-sha', CONF_SHA)
        self.assertEqual(p.returncode, 2)
        self.assertIn('rollback needs --pin-clear', p.stderr)
        p = self.net('undo-check', '--pin-clear', '--expect-slot', SLOT)
        self.assertEqual(p.returncode, 2)
        self.assertIn('needs --conf-sha', p.stderr)
        p = self.net('undo-check', '--pin-clear', '--conf-sha', CONF_SHA)
        self.assertEqual(p.returncode, 1)
        self.assertIn('needs --expect-slot', p.stderr)

    def test_rollback_dry_run_as_the_components_saw_it(self):
        """Component 2: refused while Rocky runs; once stopped, it would restore the copy."""
        p = self.net('rollback', '--pin-clear', '--conf-sha', CONF_SHA)
        self.assertEqual(p.returncode, 2)
        self.assertIn('REFUSED Rocky must be stopped to restore rocky.conf (bhyve has no PCI hot-plug)', p.stderr)
        self.assertIn('REFUSED Rocky must be stopped to restore rocky.conf (bhyve has no PCI hot-plug)',
                      ev('undo-w3-components.txt'))
        # G1: the byte copy's SHA-256 is checked in the rollback's own dry run, before that refusal.
        # r6 recorded it as "PASS byte copy ..."; since bc5 review round 1 (N3) a part check
        # says "ok:", and the refusal is not preceded by a PASS line last on stdout.
        self.assertIn('ok: byte copy %s/rocky.conf.before: SHA-256 %s = its record = --conf-sha' % (self.keep, CONF_SHA),
                      p.stdout)
        self.assertNotIn('PASS', p.stdout)
        copy = self.keep / 'rocky.conf.before'
        copy.write_text(CONF_BEFORE + '\n')
        p = self.net('rollback', '--pin-clear', '--conf-sha', CONF_SHA)
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('byte copy %s does not match its SHA-256 %s' % (copy, CONF_SHA), p.stderr)
        self.assertNotIn('REFUSED', p.stderr)
        copy.write_text(CONF_BEFORE)
        p = self.net('rollback', '--pin-clear', '--conf-sha', 'f' * 64)
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn("the byte copy's recorded SHA-256 %s is not W0's --conf-sha %s" % (CONF_SHA, 'f' * 64), p.stderr)
        (self.r.fake / 'vm-list').write_text(VM_STOPPED)
        p = self.net('rollback', '--pin-clear', '--conf-sha', CONF_SHA)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('+ cp -p %s/rocky.conf.before %s' % (self.keep, self.conf), p.stdout)
        self.assertIn('+ vm switch destroy hfsnfs', p.stdout)


class UndoHosts(W.Hosts):
    """W.Hosts whose f3 runs the real nfs7-net.sh on the r6-undo state and
    whose f3 snapshot is the dry run's pin snapshot."""

    def __init__(self, cleanup):
        super().__init__(cleanup)
        self.env.update(GIT_KEYS, REPODIR=str(REPO))
        self.root = self.t / 'f3root'
        self.root.mkdir()
        (self.t / 'root-f3').write_text(str(self.root))
        for d in ('f3-bin', 'f3-fake'):
            (self.t / d).mkdir()
        for name, body in dict(T.COMMON, **NET_FAKES).items():
            p = self.t / 'f3-bin' / name
            p.write_text(body if body.startswith('#!') else '#!/bin/sh\n' + body + '\n')
            p.chmod(0o755)
        build_f3(self.root, self.t / 'f3-fake')
        (self.t / 'snap-running').write_text(SNAP)
        (self.t / 'snap-stopped').write_text(SNAP_STOPPED)
        self.world('running')
        (self.t / 'real-net').touch()


D4 = ['PASS undo-check',                                            # 1: pin, then f3 as W3 left it
      '+ vms.sh --approved-action stop-rocky',                      # 2: W2's checks, clean stop
      '+ nfs7-net.sh rollback --run %s --pin-clear --conf-sha %s --apply' % (R5, CONF_SHA),   # 3
      'dry run: admission projected as after stop-rocky',          # 4: the admission, read now
      '+ vms.sh --approved-action start-rocky',
      '+ wait for ssh; uname -r = %s; nfs7-rocky.sh lan-check; nfs7-rocky.sh boot-check' % KERNEL,  # 5
      W.DRY_END % 'undo-w3']                                         # task bc5: a dry run says so last


class UndoW3OnR6Undo(unittest.TestCase):
    """The driver's undo-w3 on the r6-undo state, nfs7-net.sh real."""

    def setUp(self):
        self.h = UndoHosts(self.addCleanup)
        p = self.main('plan', '--bin', str(self.h.t / 'hbin'), '--nfsfront-test', str(self.h.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.h.log()

    def main(self, *args):
        return self.h.bash('main "$@"', *(list(args) + ['--run', UNDO, '--evidence', str(self.h.e)]))

    def test_a_cut_off_apply_points_to_w3s_rollback(self):
        """bc5 review round 3, N3: the line sent the person to "plan section
        7", which is the evidence layout; W3's rollback is what to finish."""
        p = self.h.bash('f3_snapshot() { kill -TERM $$; }\nmain "$@"',
                        'undo-w3', '--from', R5, '--apply', '--run', UNDO, '--evidence', str(self.h.e))
        last = p.stdout.rstrip('\n').splitlines()[-1]
        self.assertEqual(p.returncode, 143, p.stdout[-1500:] + p.stderr[-1500:])
        logf = self.h.e / 'undo-w3.log'
        self.assertIn("finish by hand: W3's Rollback in docs/lab/NFS7-window-plan.md (and NFS7-r5-fixes.md, D4)", last,
                      p.stdout[-2000:] + '\n--log--\n' + (logf.read_text()[-2000:] if logf.exists() else 'none')
                      + '\n--err--\n' + p.stderr[-2000:])
        self.assertNotIn('section 7', last)
        # The signal came inside "f3_snapshot >$snap": the line went into that
        # file and the action ended without one (fd 9 since this round).
        self.assertTrue(last.startswith('RESULT STOP undo-w3 SIGTERM: ended by a signal'), last)
        self.assertNotIn('RESULT', (self.h.e / 'undo-w3-before.txt').read_text())

    def dry(self):
        t0 = T.tree(self.h.root)
        p = self.main('undo-w3', '--from', R5)
        out = p.stdout + p.stderr
        log = self.h.log()
        self.assertEqual([c for c, e in zip(W.calls(log), log) if not W.read_only(e)], [], out[-2000:])
        self.assertEqual(T.tree(self.h.root), t0, 'the dry run changed f3')
        return p.returncode, out

    def test_dry_run_reaches_every_d4_step(self):
        """Red first: STOP at `nfs7-net.sh status` (FAIL slot check), as on f3."""
        rc, out = self.dry()
        self.assertEqual(rc, 0, out[-3000:])
        at = [out.find(s) for s in D4]
        self.assertNotIn(-1, at, [s for s, i in zip(D4, at) if i < 0])
        self.assertEqual(at, sorted(at), 'D4 order')
        self.assertNotIn('RESULT PASS', out)
        # G2: the projected admission number, from the snapshot read now.
        self.assertIn('available = M0 read now with Rocky running', out)
        self.assertIn('admission: available %d bytes' % (m0(SNAP) + 12 * 2 ** 30), out)
        self.assertNotIn('FAIL', out)

    def test_each_fault_stops_with_its_reason(self):
        h = self.h
        log = h.root / 'zroot/bhyve/rocky/vm-bhyve.log'
        copy = h.root / ('var/tmp/hfs-nfs7-keep/%s/rocky.conf.before' % R5)
        cases = {
            'third NIC': (lambda: log.write_text(VMLOG_THIRD), 'found: 0:5:0 0:5:1 0:5:2'),
            'wrong slot': (lambda: log.write_text(VMLOG_MOVED),
                           'network1 is at 0:8:0, the filled plan says 0:5:1'),
            'wrong switch': (lambda: (h.root / 'zroot/bhyve/rocky/rocky.conf').write_text(
                CONF_AFTER.replace('switch="hfsnfs"', 'switch="public"')), "rocky.conf is not the byte copy plus W3's three keys"),
            'wrong config SHA': (lambda: copy.write_text(CONF_BEFORE + '\n'), 'does not match its SHA-256 %s' % CONF_SHA),
            'too little memory': (lambda: (h.t / 'snap').write_text(LOW_MEMORY),
                                  'admission: available %d < 13 GiB' % (m0(LOW_MEMORY) + 12 * 2 ** 30)),
            'lost SSH': (lambda: (h.t / 'rocky-no-ssh').touch(), 'undo-w3: Rocky runs but does not answer ssh; this call changed nothing'),
        }
        before_stop = {'third NIC', 'wrong slot', 'wrong switch', 'wrong config SHA', 'lost SSH'}
        for name, (edit, msg) in cases.items():
            with self.subTest(name):
                shutil.rmtree(h.root)
                h.root.mkdir()
                build_f3(h.root, h.t / 'f3-fake')
                h.world('running')
                (h.e / 'journal').unlink(missing_ok=True)
                edit()
                rc, out = self.dry()
                self.assertEqual(rc, 1, out[-2000:])
                self.assertIn(msg, out)
                self.assertIn('RESULT STOP undo-w3', out)
                self.assertNotIn('+ vms.sh --approved-action start-rocky', out)
                if name in before_stop:
                    self.assertIn('this call changed nothing', out)  # bc5 review round 2: was "nothing is done"
                    self.assertNotIn('+ vms.sh --approved-action stop-rocky', out)
                if name == 'too little memory':
                    self.assertIn('STOP (dry run): the projected Rocky start is not admitted', out)

    def test_apply_restores_the_copy_and_destroys_the_switch(self):
        p = self.main('undo-w3', '--from', R5, '--apply')
        out = p.stdout + p.stderr
        self.assertEqual(p.returncode, 0, out[-3000:])
        log = self.h.log()
        self.assertEqual([c for c, e in zip(W.calls(log), log) if not W.read_only(e)],
                         ['nfs7-rocky.sh pin-check --run %s --apply' % R5, 'local vms.sh --approved-action stop-rocky',
                          'nfs7-net.sh rollback --run %s --pin-clear --conf-sha %s --apply' % (R5, CONF_SHA),
                          'local vms.sh --approved-action start-rocky'])
        self.assertEqual(sha((self.h.root / 'zroot/bhyve/rocky/rocky.conf').read_text()), CONF_SHA)
        self.assertNotIn('hfsnfs', (self.h.t / 'f3-fake/switches').read_text())
        journal = (self.h.root / ('var/tmp/hfs-nfs7-keep/%s/net.journal' % R5)).read_text()
        for line in ('result rollback-conf rc=0', 'result rollback-switch rc=0'):
            self.assertIn(line, journal)
        self.assertIn('PASS undo-check', out)


class OneRunOneFolder(unittest.TestCase):
    """The evidence lookups are unambiguous, and undo-w3 has its own run."""

    def setUp(self):
        self.h = UndoHosts(self.addCleanup)
        p = self.h.bash('main "$@"', 'plan', '--bin', str(self.h.t / 'hbin'), '--nfsfront-test', str(self.h.t / 'nft'),
                        '--expect-slot', '5:1', '--run', UNDO, '--evidence', str(self.h.e))
        self.assertEqual(p.returncode, 0, p.stderr)

    def main(self, *args):
        return self.h.bash('main "$@"', *(list(args) + ['--run', UNDO, '--evidence', str(self.h.e)]))

    def test_window_steps_refused_in_undo_w3s_folder(self):
        (self.h.e / 'journal').write_text('t intent undo-w3\nt result undo-w3 rc=0\n')
        for args in (('preflight',), ('run', '--step', 'W1'), ('rollback',), ('cleanup',)):
            p = self.main(*args)
            self.assertEqual(p.returncode, 2, (args, p.stdout))
            self.assertIn("is undo-w3's run; a window takes the next run number and its own folder", p.stderr)

    def test_undo_w3_refused_in_a_windows_folder(self):
        # W0 never journals; W1 is the first window step that writes an intent.
        (self.h.e / 'journal').write_text('t intent W1\nt result W1 rc=0\n')
        p = self.main('undo-w3', '--from', R5)
        self.assertEqual(p.returncode, 2, p.stdout)
        self.assertIn("undo-w3 runs under its own run, never a window's", p.stderr)

    def repo_with_two(self, run_folder):
        """A git checkout of docs/lab/results with RUN_FOLDER copied twice."""
        t = Path(tempfile.mkdtemp(prefix='nfs7-repo-'))
        self.addCleanup(shutil.rmtree, t, True)
        res = t / 'docs/lab/results'
        shutil.copytree(REPO / 'docs/lab/results', res)
        shutil.copytree(res / run_folder, res / (run_folder + '-copy'))
        env = dict(K.GIT_ENV, GIT_CONFIG_VALUE_0=str(t))
        for cmd in (['init', '-q'], ['add', 'docs']):
            subprocess.run(['git', '-C', str(t)] + cmd, check=True, env=env, capture_output=True)
        return t, env

    def test_from_evidence_refuses_two_folders(self):
        t, env = self.repo_with_two('20261218-nfs7-r5')
        p = subprocess.run(['bash', '-c', 'source "$1"; REPO=$2; FROM=$3; from_evidence', 'x', str(W.SCRIPT), str(t), R5],
                           capture_output=True, text=True, env=env, timeout=60)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('undo-w3: 2 evidence folders name %s' % R5, p.stderr)

    def test_keep_lookup_refuses_two_folders(self):
        t, env = self.repo_with_two('20261218-nfs7-r3')
        hosts = K.keep_hosts()
        d = Path(tempfile.mkdtemp(prefix='nfs7-keep-'))
        self.addCleanup(shutil.rmtree, d, True)
        for n, text in hosts.items():
            (d / n).write_text(text)
        p = subprocess.run(['bash', '-c', 'source "$1"; RUN=$2; REPO=$3; w0_checks "$4" "$5" 0', 'w0', str(W.SCRIPT),
                            K.RUN_R4, str(t), str(d / 'f3'), str(d / 'rocky')], capture_output=True, text=True,
                           timeout=60, env=env)
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('f3 keep: %s: 2 committed folders name it (one run, one folder; B7)' % K.R3, p.stdout)


if __name__ == '__main__':
    unittest.main()
