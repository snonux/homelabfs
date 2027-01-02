"""Offline tests of the NFS7 window tools (task a55 phase 2).

docs/lab/NFS7-window-plan.md sections 4, 5 and 5a. Nothing here contacts a
host: each tool is fed on stdin, as the driver feeds it over ssh, with its
`ROOT=` line pointed at a temporary tree, and every system command it calls
(vm, sysrc, sha256, ifconfig, sysctl, pfctl, nmcli, nft, dnf, rpm, ip, ping,
socat, daemon, sockstat, nsenter, unshare, mount, umount, homelabfs) is a fake
on PATH that logs its call. Covered: every dry run (prints, changes
nothing), every refusal the plan names, journal resume after an apply that
was cut short, the mount pin, and the f3 side of the hard-mount watchdog
(fail, hold, hung, refuse-all, the dead-man). Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_nfs7_*.py' -v
"""
from pathlib import Path
import fcntl
import hashlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest

import nfs7_fixtures as fx
import nfs7_jailmodel as model
import test_nfs7_window as W

HERE = Path(__file__).resolve().parent
TOOLS = ['nfs7-net.sh', 'nfs7-jail.sh', 'nfs7-rocky.sh', 'nfs7-serve.sh', 'nfs7-client.sh', 'nfs7-window.sh']
POSIX = {'nfs7-net.sh', 'nfs7-jail.sh', 'nfs7-serve.sh'}
RUN = 'nfs7-20261218-r1'

LOG = 'echo "$(basename "$0") $*" >> "$FAKE/calls"\n'
COMMON = {
    'sha256': LOG + 'sha256sum "$2" | cut -d" " -f1',
    # kern.boottime is nfs7-serve.sh's, for when a process began (the proof before a signal); not logged.
    'sysctl': 'if [ "$*" = "-n kern.boottime" ]; then exec cat "$FAKE/boottime"; fi\n' + LOG + 'cat "$FAKE/forwarding"',
    'pfctl': LOG + 'case "$2" in info) cat "$FAKE/pf";; *) :;; esac',
    'sleep': 'exec /bin/sleep "$(awk -v s="$1" "BEGIN {print (s > 0.2) ? 0.2 : s}")"',
}
VM = LOG + '''case "$1 $2" in
"list "*) cat "$FAKE/vm-list" ;;
"switch list") cat "$FAKE/switches" ;;
"switch create") cat "$FAKE/switch-row-$3" >> "$FAKE/switches"; cp "$FAKE/bridge-$3" "$FAKE/if-vm-$3" ;;
"switch destroy") sed -i "/^$3 /d" "$FAKE/switches"; rm -f "$FAKE/if-vm-$3" ;;
esac'''
IFCONFIG = LOG + 'test -f "$FAKE/if-$1" && cat "$FAKE/if-$1"'
SYSRC = '''#!/usr/bin/env python3
import os, re, sys
open(os.environ['FAKE'] + '/calls', 'a').write('sysrc ' + ' '.join(sys.argv[1:]) + '\\n')
a = sys.argv[1:]
f = a[a.index('-f') + 1]
rest = [x for i, x in enumerate(a) if i not in (a.index('-f'), a.index('-f') + 1)]
lines = open(f).read().splitlines()
if rest[0] == '-n':
    for l in lines:
        k, _, v = l.partition('=')
        if k == rest[1]:
            print(v.strip('"'))
    sys.exit(0)
if rest[0] == '-a':
    for l in lines:
        k, _, v = l.partition('=')
        print('%s: %s' % (k, v.strip('"')))
    sys.exit(0)
for kv in rest:
    k, v = kv.split('=', 1)
    lines = [l for l in lines if not l.startswith(k + '=')] + ['%s="%s"' % (k, v)]
open(f, 'w').write('\\n'.join(lines) + '\\n')
'''
F3_JAIL_FAKES = model.fakes(LOG)  # f3's jail side: ASSUMED (nfs7_jailmodel.py)
CONF = fx.rocky_conf_file()     # rocky.conf as W0 recorded it (sysrc -a), in file form
VMLOG = fx.vm_bhyve_log()        # Rocky's vm-bhyve.log lines W0 recorded


def f3_host(rig, phase='B'):
    """The fake f3 in a phase state: vm list, switches, pf and the bridge
    W3 would make, all from nfs7_fixtures (W0's recording)."""
    (rig.fake / 'vm-list').write_text(fx.vm_list(phase))
    (rig.fake / 'switches').write_text(''.join(l + '\n' for l in fx.section(fx.f3_a(), 'switch list')))
    (rig.fake / 'switch-row-hfsnfs').write_text(fx.section(fx.f3_c(), 'switch list')[-1] + '\n')
    (rig.fake / 'bridge-hfsnfs').write_text(fx.NOT_RECORDED['ifconfig vm-hfsnfs'])
    (rig.fake / 'pf').write_text(''.join(l + '\n' for l in fx.section(fx.f3_a(), 'pf')))


def alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    return True


def ended(pid):
    """PID is gone or a zombie. It may go between two looks at it: until 2026-12-25 the
    tests asked alive() and then read its stat, and were red when it ended in between."""
    try:
        return Path('/proc/%d/stat' % pid).read_text().rsplit(')', 1)[1].split()[0] == 'Z'
    except (FileNotFoundError, ProcessLookupError):
        return True


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


# Each fake store's starting answers (fx.NOT_RECORDED, built from recorded
# values, or fx.ASSUMED, the fakes' own): the fakes read these files instead
# of printing a default (task h65).
START = {'forwarding': 'sysctl -n net.inet.ip.forwarding', 'swap-used': 'swapinfo used',
         'dnf-id': 'dnf history id', 'dnf-id-installed': 'dnf history id (after install)',
         'drops': 'nft drops', 'drops-probed': 'nft drops (after the probe)', 'systemctl': 'systemctl (other)',
         'boottime': 'sysctl -n kern.boottime'}


def start(fake):
    for name, key in START.items():
        (fake / name).write_text(fx.ASSUMED[key] if key in fx.ASSUMED else fx.NOT_RECORDED[key])


class Rig:
    """A temporary root, a fake bin directory and a runner for one tool."""

    def __init__(self, test, tool, fakes, base='/tmp'):
        self.tmp = Path(tempfile.mkdtemp(prefix='nfs7-', dir=base))
        test.addCleanup(shutil.rmtree, self.tmp, True)
        self.root, self.fake, self.bin = self.tmp / 'root', self.tmp / 'fake', self.tmp / 'bin'
        for d in (self.root, self.fake, self.bin):
            d.mkdir()
        for name, body in dict(COMMON, **fakes).items():
            p = self.bin / name
            p.write_text(body if body.startswith('#!') else '#!/bin/sh\n' + body + '\n')
            p.chmod(0o755)
        start(self.fake)
        self.tool = tool
        self.text = (HERE / tool).read_text().replace('\nROOT=\n', '\nROOT=%s\n' % self.root, 1)
        assert ('ROOT=%s' % self.root) in self.text

    def shell(self):
        return ['sh', '-s', '--'] if self.tool in POSIX else ['bash', '-s', '--']

    def run(self, *args, timeout=60, env=None):
        e = {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % self.bin, 'FAKE': str(self.fake), 'LC_ALL': 'C'}
        e.update(env or {})
        calls = self.fake / 'calls'
        calls.unlink(missing_ok=True)
        p = subprocess.run(self.shell() + list(args), input=self.text, text=True, capture_output=True,
                           env=e, timeout=timeout)
        p.calls = calls.read_text().splitlines() if calls.exists() else []
        return p

    def spawn(self, out, *args):
        """run's call in the background, its output into the file OUT."""
        e = {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % self.bin, 'FAKE': str(self.fake), 'LC_ALL': 'C'}
        with out.open('w') as f:
            p = subprocess.Popen(self.shell() + list(args), stdin=subprocess.PIPE, stdout=f,
                                 stderr=subprocess.STDOUT, text=True, env=e)
        p.stdin.write(self.text)
        p.stdin.close()
        return p

    def path(self, rel):
        p = self.root / rel.lstrip('/')
        p.parent.mkdir(parents=True, exist_ok=True)
        return p


class Static(unittest.TestCase):
    def test_parse_and_lint(self):
        for tool in TOOLS:
            with self.subTest(tool=tool):
                shell = 'dash' if tool in POSIX and shutil.which('dash') else 'bash'
                subprocess.run([shell, '-n', str(HERE / tool)], check=True)
                if shutil.which('shellcheck'):
                    subprocess.run(['shellcheck'] + (['-s', 'sh'] if tool in POSIX else []) + [str(HERE / tool)], check=True)
        if not shutil.which('shellcheck'):
            self.skipTest('no shellcheck on this machine: the tools were parsed, not linted')

    def test_never_forced(self):
        """No tool sends SIGKILL, forces or lazily unmounts, or powers off."""
        for tool in TOOLS + ['nfs7-client.py']:
            text = '\n'.join(l for l in (HERE / tool).read_text().splitlines() if not l.lstrip().startswith('#'))
            with self.subTest(tool=tool):
                for bad in (r'kill\s+(-s\s+)?-?(9|KILL)\b', r'umount\s+(-[a-zA-Z]*[fl]|--force|--lazy)',
                            r'vm\s+poweroff|bhyvectl|signal\.SIGKILL|os\.kill\([^)]*9\)'):
                    self.assertIsNone(re.search(bad, text), bad)

    def test_functions_are_short(self):
        for tool in TOOLS:
            lines = (HERE / tool).read_text().splitlines()
            for i, line in enumerate(lines):
                m = re.match(r'^([A-Za-z_]\w*)\(\) \{\s*$', line)
                if m:
                    end = lines.index('}', i)
                    self.assertLess(end - i - 1, 50, '%s %s' % (tool, m.group(1)))


# --- nfs7-net.sh -----------------------------------------------------------------

class Net(unittest.TestCase):
    def setUp(self):
        self.r = Rig(self, 'nfs7-net.sh', {'vm': VM, 'ifconfig': IFCONFIG, 'sysrc': SYSRC})
        self.conf = self.r.path('zroot/bhyve/rocky/rocky.conf')
        self.conf.write_text(CONF)
        self.r.path('zroot/bhyve/rocky/vm-bhyve.log').write_text(VMLOG)
        f3_host(self.r)
        self.keep = self.r.root / 'var/tmp/hfs-nfs7-keep' / RUN

    def run_net(self, *args):
        return self.r.run(args[0], '--run', RUN, *args[1:])

    def changed(self, p):
        return [c for c in p.calls if re.match(r'(vm switch (create|destroy)|sysrc -f \S+ network)', c)]

    def test_dry_run_passes_slot_check_and_changes_nothing(self):
        p = self.run_net('dry-run', '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('PASS slot check: network1 gets 0:5:1, free', p.stdout)
        self.assertEqual(self.changed(p), [])
        self.assertFalse(self.keep.exists())
        self.assertEqual(self.conf.read_text(), CONF)

    def test_slot_check_refusals(self):
        cases = {
            'no expect-slot': ((), VMLOG, CONF, 'cannot be determined'),
            'plan disagrees': (('--expect-slot', '9:0'), VMLOG, CONF, 'vm-bhyve gives network1 0:5:1'),
            'slot in use': (('--expect-slot', '5:1'), VMLOG.replace(' -s 0:6:0', ' -s 0:5:1,ahci -s 0:6:0'), CONF, 'already used'),
            'in bhyve_options': (('--expect-slot', '5:1'), VMLOG, CONF + 'bhyve_options="-s 5:3,virtio-rnd"\n', 'appears in bhyve_options'),
            'no log line': (('--expect-slot', '5:1'), 'nothing\n', CONF, 'no bhyve options/devices line'),
        }
        for name, (extra, log, conf, msg) in cases.items():
            with self.subTest(name):
                self.r.path('zroot/bhyve/rocky/vm-bhyve.log').write_text(log)
                self.conf.write_text(conf)
                p = self.run_net('dry-run', *extra)
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertIn(msg, p.stderr)

    def apply_all(self):
        p = self.run_net('switch-apply', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.switch_calls = p.calls
        p = self.run_net('nic-apply', '--apply', '--conf-sha', sha(self.conf))
        self.assertEqual(p.returncode, 0, p.stderr)
        return p

    def test_apply_journals_and_changes_exactly_three_keys(self):
        self.apply_all()
        self.assertIn('vm switch create hfsnfs', self.switch_calls)
        self.assertIn(fx.section(fx.f3_c(), 'switch list')[-1], (self.r.fake / 'switches').read_text())
        added = set(self.conf.read_text().splitlines()) - set(CONF.splitlines())
        want = {l for l in fx.rocky_conf_file_c().splitlines()} - set(CONF.splitlines())
        self.assertEqual(added, want)
        self.assertEqual(len(added), 3)
        self.assertEqual((self.keep / 'rocky.conf.before').read_text(), CONF)
        self.assertEqual(oct((self.keep / 'rocky.conf.before').stat().st_mode & 0o777), '0o600')
        journal = (self.keep / 'net.journal').read_text()
        for line in ('intent switch-apply', 'result switch-apply rc=0', 'intent nic-copy', 'intent nic-apply', 'result nic-apply rc=0'):
            self.assertIn(line, journal)
        self.assertLess(journal.index('intent nic-apply'), journal.index('result nic-apply'))

    def test_nic_apply_refused_while_rocky_runs(self):
        (self.r.fake / 'vm-list').write_text(fx.vm_list('A'))
        p = self.run_net('nic-apply', '--apply', '--conf-sha', sha(self.conf))
        self.assertEqual(p.returncode, 2)
        self.assertIn('Rocky must be stopped', p.stderr)
        self.assertEqual(self.conf.read_text(), CONF)

    def test_nic_apply_refuses_without_or_wrong_w0_hash(self):
        self.assertEqual(self.run_net('nic-apply', '--apply').returncode, 2)
        p = self.run_net('nic-apply', '--apply', '--conf-sha', '0' * 64)
        self.assertEqual(p.returncode, 1)
        self.assertIn('changed since W0', p.stderr)

    def test_switch_apply_refuses_foreign_switch_and_forwarding(self):
        clean = (self.r.fake / 'switches').read_text()
        (self.r.fake / 'switches').write_text(clean + (self.r.fake / 'switch-row-hfsnfs').read_text())
        self.assertIn('did not make it', self.run_net('switch-apply', '--apply').stderr)
        (self.r.fake / 'switches').write_text(clean)
        (self.r.fake / 'forwarding').write_text(fx.FAULT_ANSWERS['sysctl -n net.inet.ip.forwarding (on)'])
        self.assertIn('forwarding', self.run_net('switch-apply', '--apply').stderr)

    def test_nic_apply_resumes_after_cut_short(self):
        """Cut short after the byte copy, before sysrc: a rerun applies."""
        self.keep.mkdir(parents=True)
        shutil.copy(self.conf, self.keep / 'rocky.conf.before')
        (self.keep / 'rocky.conf.before.sha256').write_text(sha(self.conf) + '\n')
        (self.keep / 'net.journal').write_text('t intent nic-copy\nt result nic-copy rc=0\nt intent nic-apply\n')
        p = self.run_net('nic-apply', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(len(set(self.conf.read_text().splitlines()) - set(CONF.splitlines())), 3)

    def test_nic_apply_resumes_after_cut_between_copy_and_hash(self):
        """Cut after `cp -p`, before rocky.conf.before.sha256: the copy is
        trusted only if it matches W0's --conf-sha; rollback converges."""
        self.keep.mkdir(parents=True)
        shutil.copy(self.conf, self.keep / 'rocky.conf.before')
        (self.keep / 'net.journal').write_text('t intent nic-copy\n')
        p = self.run_net('rollback', '--apply', '--pin-clear')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('no recorded SHA-256', p.stderr)
        self.assertEqual(self.run_net('nic-apply', '--apply', '--conf-sha', '0' * 64).returncode, 1)
        p = self.run_net('nic-apply', '--apply', '--conf-sha', sha(self.conf))
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual((self.keep / 'rocky.conf.before.sha256').read_text().strip(), sha(self.keep / 'rocky.conf.before'))
        p = self.run_net('rollback', '--apply', '--pin-clear')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.conf.read_text(), CONF)

    def test_rollback_refusals(self):
        self.apply_all()
        p = self.run_net('rollback', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('--pin-clear', p.stderr)
        self.r.path('var/tmp/hfs-nfs7-PINNED').write_text('PINNED run %s since x\n' % RUN)
        p = self.run_net('rollback', '--apply', '--pin-clear')
        self.assertEqual(p.returncode, 3)
        self.assertIn('PINNED', p.stderr)
        (self.r.root / 'var/tmp/hfs-nfs7-PINNED').unlink()
        (self.r.fake / 'vm-list').write_text(fx.vm_list('A'))
        p = self.run_net('rollback', '--apply', '--pin-clear')
        self.assertEqual(p.returncode, 2)
        self.assertIn('Rocky must be stopped', p.stderr)
        self.assertIn('network1_', self.conf.read_text())

    def test_rollback_restores_and_destroys_switch(self):
        self.apply_all()
        p = self.run_net('rollback', '--apply', '--pin-clear')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.conf.read_text(), CONF)
        self.assertIn('vm switch destroy hfsnfs', p.calls)
        self.assertIn('result rollback-switch rc=0', (self.keep / 'net.journal').read_text())
        # A second rollback (resume) finds nothing left to do.
        p = self.run_net('rollback', '--apply', '--pin-clear')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.changed(p), [])

    def test_rollback_after_cut_short_switch_apply(self):
        """intent journaled, result missing, switch made: rollback undoes it."""
        self.keep.mkdir(parents=True)
        (self.keep / 'net.journal').write_text('t intent switch-apply\n')
        with (self.r.fake / 'switches').open('a') as f:
            f.write((self.r.fake / 'switch-row-hfsnfs').read_text())
        shutil.copy(self.r.fake / 'bridge-hfsnfs', self.r.fake / ('if-' + BRIDGE))
        p = self.run_net('rollback', '--apply', '--pin-clear')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('vm switch destroy hfsnfs', p.calls)

    def test_switch_with_member_is_not_destroyed(self):
        self.apply_all()
        with (self.r.fake / ('if-' + BRIDGE)).open('a') as f:
            f.write('\t' + fx.RECORDED_FORMS['ifconfig member'])
        p = self.run_net('rollback', '--apply', '--pin-clear')
        self.assertEqual(p.returncode, 2)
        self.assertIn('still has members', p.stderr)
        self.assertNotIn('vm switch destroy hfsnfs', p.calls)

    def test_rollback_keep_switch_restores_the_conf_only(self):
        """After a failed jail rollback (review of r8, N1) the bridge still has
        a member: rocky.conf no longer names the switch, which stays."""
        self.apply_all()
        with (self.r.fake / ('if-' + BRIDGE)).open('a') as f:
            f.write('\t' + fx.RECORDED_FORMS['ifconfig member'])
        p = self.run_net('rollback', '--apply', '--pin-clear', '--keep-switch')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.conf.read_text(), CONF)
        self.assertNotIn('vm switch destroy hfsnfs', p.calls)
        self.assertNotIn('rollback-switch', (self.keep / 'net.journal').read_text())
        self.r.path('var/tmp/hfs-nfs7-PINNED').write_text('PINNED run %s since x\n' % RUN)
        self.assertEqual(self.run_net('rollback', '--apply', '--pin-clear', '--keep-switch').returncode, 3)

    def test_a_refused_rollback_never_ends_on_a_pass_line(self):
        """bc5 review round 1, N3: with --conf-sha a part check passed and the
        refusal went to stderr only, so stdout ended 'PASS ...'. Both part
        checks: the byte copy (Rocky running) and rocky.conf itself (W0's,
        then a switch that still has a member)."""
        w0 = sha(self.conf)
        self.apply_all()
        (self.r.fake / 'vm-list').write_text(fx.vm_list('A'))
        bridge = self.r.fake / ('if-' + BRIDGE)
        member = lambda: bridge.write_text(bridge.read_text() + '\t' + fx.RECORDED_FORMS['ifconfig member'])
        for case, prepare in (('byte copy, Rocky runs', lambda: None),
                              ("rocky.conf W0's, switch has a member", lambda: (self.conf.write_text(CONF), member()))):
            with self.subTest(case):
                prepare()
                for apply in ((), ('--apply',)):
                    p = self.run_net('rollback', '--pin-clear', '--conf-sha', w0, *apply)
                    self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
                    self.assertIn('REFUSED', p.stderr)
                    last = (p.stdout.rstrip('\n').splitlines() or [''])[-1]
                    self.assertFalse(last.startswith('PASS'), last)

    def test_rollback_judges_rocky_conf_itself_by_conf_sha(self):
        """Review 2, P1: W0's SHA-256 decides, whatever became of the copy."""
        w0 = sha(self.conf)
        for keep in ((), ('--keep-switch',)):
            for copy in ('missing', 'empty'):
                for conf in ('W3', 'W0'):
                    with self.subTest(copy=copy, conf=conf, keep=keep):
                        self.doCleanups()
                        self.setUp()
                        self.apply_all()
                        for f in ('rocky.conf.before', 'rocky.conf.before.sha256'):
                            (self.keep / f).unlink()
                        if copy == 'empty':
                            (self.keep / 'rocky.conf.before').touch()
                        if conf == 'W0':
                            self.conf.write_text(CONF)
                        before = self.conf.read_text()
                        p = self.run_net('rollback', '--apply', '--pin-clear', '--conf-sha', w0, *keep)
                        self.assertEqual(p.returncode, 0 if conf == 'W0' else 1, p.stdout + p.stderr)
                        self.assertEqual('vm switch destroy hfsnfs' in p.calls, conf == 'W0' and not keep)
                        self.assertEqual(self.conf.read_text(), before)

    def test_rollback_dry_run_changes_nothing(self):
        self.apply_all()
        before = self.conf.read_text()
        p = self.run_net('rollback', '--pin-clear')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('+ cp -p', p.stdout)
        self.assertEqual(self.changed(p), [])
        self.assertEqual(self.conf.read_text(), before)


# --- nfs7-rocky.sh ------------------------------------------------------------------

ROCKY_FAKES = {
    'rpm': LOG + 'test -f "$FAKE/nfs-utils" && cat "$FAKE/rpm-installed" || { cat "$FAKE/rpm-missing"; exit 1; }',
    'dnf': LOG + '''case "$*" in
*assumeno*) cat "$FAKE/dnf-list"; exit 1 ;;
"history info last") sed "s/@ID@/$(cat "$FAKE/dnf-id")/" "$FAKE/dnf-history" ;;
*" -y install"*|"-y install"*) cp "$FAKE/dnf-id-installed" "$FAKE/dnf-id"; touch "$FAKE/nfs-utils" ;;
esac''',
    'needs-restarting': LOG + 'exit 0',
    'systemctl': LOG + 'cat "$FAKE/systemctl"',
    'ss': LOG + 'cat "$FAKE/ss-111" 2>/dev/null; true',
    'mount.nfs': 'exit 0',
    'ip': LOG + '''case "$*" in
"-o link show") cat "$FAKE/ip-link" ;;
"route get "*) cat "$FAKE/ip-route-get" ;;
"route show default") cat "$FAKE/ip-route-default" ;;
*) : ;;
esac''',
    'nmcli': LOG + '''case "$*" in
"-t -f NAME connection show") cat "$FAKE/conns" 2>/dev/null ;;
"connection add"*) while [ $# -gt 1 ] && [ "$1" != con-name ]; do shift; done; [ "$1" != con-name ] || echo "$2" >> "$FAKE/conns" ;;
"connection delete hfsnfs") sed -i /^hfsnfs$/d "$FAKE/conns" ;;
esac''',
    'nft': LOG + '''case "$*" in
"list table inet hfsnfs7") test -f "$FAKE/table" ;;
"-c -f -") cat >/dev/null; test ! -f "$FAKE/nft-refuses" ;;
"-f "*) test -f "$FAKE/nft-fails" && exit 1; touch "$FAKE/table" ;;
"delete table inet hfsnfs7") rm -f "$FAKE/table" ;;
"-a list chains") cat "$FAKE/chains" 2>/dev/null || true ;;
"list chain inet hfsnfs7 out") sed "s/@DROPS@/$(cat "$FAKE/drops")/" "$FAKE/nft-out" ;;
esac''',
    'ping': LOG + 'exit 0',
    'socat': LOG + 'cp "$FAKE/drops-probed" "$FAKE/drops"; exit 1',
    # --foreground is the tools' own ps (review vk5, A2): that one has its real limit.
    'timeout': 'case $1 in --foreground | -k) exec /usr/bin/timeout "$@" ;; esac; shift; exec "$@"',
    'findmnt': 'exit 0',
}
NIC_IF = fx.NIC_IF
BRIDGE = 'vm-hfsnfs'  # nfs7-net.sh's BRIDGE; the fake vm names the bridge's file if-<bridge>


def rocky_host(rig, phase='C'):
    """The fake Rocky's answers in a phase state (prep-net runs in C: the new
    NIC is there), from nfs7_fixtures (W0's recording and NOT_RECORDED)."""
    nr, c = fx.NOT_RECORDED, '' if phase == 'A' else ' (C)'
    files = {'ip-link': nr['ip -o link show' + c], 'ip-route-get': nr['ip route get f3 (C)'],
             'ip-route-default': fx.lan()['route_default'] + '\n', 'conns': nr['nmcli connection names'],
             'rpm-installed': nr['rpm -q nfs-utils (installed)'], 'dnf-list': fx.dnf_listing_r2(),
             'dnf-history': nr['dnf history'], 'chains': fx.nft_chains(), 'nft-out': nr['nft out chain (C)'],
             'rpm-missing': fx.section(fx.rocky_a(), 'rpm')[0] + '\n'}
    for name, text in files.items():
        (rig.fake / name).write_text(text)


MOUNTINFO_PIN = fx.mountinfo_pin('/var/tmp/hfs-nfs7-%s/mnt-a' % RUN)
MOUNTINFO_ROOT = fx.NOT_RECORDED['mountinfo /']


class Rocky(unittest.TestCase):
    def setUp(self):
        self.r = Rig(self, 'nfs7-rocky.sh', ROCKY_FAKES)
        rocky_host(self.r)
        self.proc(1, MOUNTINFO_ROOT)
        self.keep = self.r.root / 'var/tmp/hfs-nfs7-keep' / RUN
        self.marker = self.r.root / 'var/tmp/hfs-nfs7-PINNED'
        self.marker.parent.mkdir(parents=True, exist_ok=True)

    def proc(self, pid, mountinfo):
        d = self.r.path('proc/%d/mountinfo' % pid)
        d.write_text(mountinfo)

    def rk(self, *args):
        return self.r.run(args[0], '--run', RUN, *args[1:])

    def test_pin_check(self):
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn('RESULT NOT PINNED', p.stdout)
        # A mount from f3 in any process's namespace (not only the holder's).
        self.proc(4711, MOUNTINFO_ROOT + MOUNTINFO_PIN)
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 3)
        self.assertIn('PIN ? 4711 /var/tmp/hfs-nfs7-%s/mnt-a 172.31.254.1:/' % RUN, p.stdout)
        self.assertFalse(self.marker.exists(), 'a dry pin-check writes no marker')
        p = self.rk('pin-check', '--apply')
        self.assertEqual(p.returncode, 3)
        self.assertTrue(self.marker.read_text().startswith('PINNED run %s ' % RUN))
        (self.r.root / 'proc/4711/mountinfo').unlink()
        p = self.rk('pin-check', '--apply')
        self.assertEqual(p.returncode, 0)
        self.assertFalse(self.marker.exists())

    def test_pin_check_fails_closed(self):
        shutil.rmtree(self.r.root / 'proc')
        self.assertEqual(self.rk('pin-check').returncode, 2)

    def test_other_nfs_is_not_a_pin(self):
        self.proc(5, MOUNTINFO_ROOT + fx.mountinfo_pin('/var/tmp/hfs-nfs7-%s/mnt-a' % RUN, fx.F3_WG_IP))
        self.assertEqual(self.rk('pin-check').returncode, 0)

    def test_rollback_refused_while_pinned(self):
        with (self.r.fake / 'conns').open('a') as f:
            f.write(fx.FAULT_ANSWERS['nmcli connection names (hfsnfs)'])
        (self.r.fake / 'table').touch()
        self.proc(4711, MOUNTINFO_PIN)
        p = self.rk('rollback', '--apply')
        self.assertEqual(p.returncode, 3)
        self.assertIn('REFUSED rollback', p.stdout)
        self.assertFalse([c for c in p.calls if 'delete' in c])

    def test_prep_packages_refuses_forbidden_transactions(self):
        for name, listing, msg in (
                ('kernel', fx.FAULT_ANSWERS['dnf listing (kernel-core)'], 'forbidden package %s' % 'kernel-core'),
                ('systemd', fx.FAULT_ANSWERS['dnf listing (systemd-libs)'], 'forbidden package %s' % 'systemd-libs'),
                ('repo', fx.FAULT_ANSWERS['dnf listing (epel)'], 'repository epel'),
                ('upgrade', fx.FAULT_ANSWERS['dnf listing (Upgrading:)'], 'section Upgrading:')):
            with self.subTest(name):
                (self.r.fake / 'dnf-list').write_text(listing)
                p = self.rk('prep-packages', '--apply')
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertIn(msg, p.stderr)
                self.assertFalse([c for c in p.calls if '-y install' in c])

    def test_prep_packages_journals_its_transaction_and_dry_run_installs_nothing(self):
        p = self.rk('prep-packages')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse([c for c in p.calls if '-y install' in c])
        p = self.rk('prep-packages', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        journal = (self.keep / 'rocky.journal').read_text()
        self.assertIn('intent prep-packages before_id=41', journal)
        self.assertIn('result prep-packages rc=0 dnf_id=42', journal)
        p = self.rk('rollback', '--apply', '--packages')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('dnf -y history undo 42', p.calls)

    def test_prep_packages_disables_the_rpcbind_it_installs(self):
        """R1: r2's recorded transaction installs rpcbind (Rocky's preset
        enables it): W1 disables and stops it at once, then nothing may
        listen on port 111; the rollback names what happens to it."""
        self.assertIn(' rpcbind ', fx.dnf_listing_r2())
        off = 'systemctl disable --now rpcbind.socket rpcbind.service'
        p = self.rk('prep-packages')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('+ ' + off, p.stdout)
        self.assertNotIn(off, p.calls)
        p = self.rk('prep-packages', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn(off, p.calls)
        self.assertLess(p.calls.index([c for c in p.calls if '-y install' in c][0]), p.calls.index(off))
        journal = (self.keep / 'rocky.journal').read_text()
        self.assertIn('intent rpcbind-off', journal)
        self.assertIn('result rpcbind-off rc=0', journal)
        p = self.rk('rollback', '--apply')
        self.assertIn('stay disabled', p.stdout)
        p = self.rk('rollback', '--apply', '--packages')
        self.assertIn('undone by removing rpcbind', p.stdout)

    def test_prep_packages_leaves_an_rpcbind_it_did_not_install(self):
        listing = ''.join(l + '\n' for l in fx.dnf_listing_r2().splitlines() if not l.startswith(' rpcbind '))
        (self.r.fake / 'dnf-list').write_text(listing)
        p = self.rk('prep-packages', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse([c for c in p.calls if 'disable' in c])
        self.assertIn('left as it is', p.stdout)

    def test_prep_packages_fails_if_port_111_listens(self):
        (self.r.fake / 'ss-111').write_text(fx.NOT_RECORDED['ss port 111 (listening)'])
        p = self.rk('prep-packages', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('port 111', p.stderr)

    def test_prep_net_applies_and_checks(self):
        p = self.rk('prep-net', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('PASS prep-net (%s, drops 0 -> 1)' % NIC_IF, p.stdout)
        self.assertIn('ipv4.never-default yes', '\n'.join(p.calls))
        self.assertIn('connection.autoconnect no', '\n'.join(p.calls))
        nft = (self.keep / 'hfsnfs7.nft').read_text()
        self.assertIn('priority -300', nft)
        self.assertIn('oifname "%s" ip daddr 172.31.254.1 tcp sport 1-1023 tcp dport 32049 accept' % NIC_IF, nft)

    def test_prep_net_parses_the_table_first(self):
        """A table nft refuses stops the dry run too, before the journal."""
        (self.r.fake / 'nft-refuses').touch()
        for extra in ([], ['--apply']):
            p = self.rk('prep-net', *extra)
            self.assertEqual(p.returncode, 1, p.stdout)
            self.assertIn('nft does not accept the table', p.stderr)
        self.assertFalse((self.r.fake / 'table').exists())
        self.assertNotIn('prep-net-nft', (self.keep / 'rocky.journal').read_text())

    def test_prep_net_records_a_failed_load(self):
        """An intent without a result would stop the next W0 (KEEP_PY)."""
        (self.r.fake / 'nft-fails').touch()
        p = self.rk('prep-net', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('result prep-net-nft rc=1', (self.keep / 'rocky.journal').read_text())

    def test_prep_net_refuses_lower_priority_chains(self):
        (self.r.fake / 'chains').write_text(fx.FAULT_ANSWERS['nft chains (raw - 10)'])
        p = self.rk('prep-net', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('below priority -300', p.stderr)
        self.assertFalse((self.r.fake / 'table').exists())

    def test_prep_net_refuses_unknown_priorities(self):
        """An unknown symbolic priority cannot be ordered: fail closed. A
        type line without a priority does not reuse the last chain's."""
        for name, chains in (
                ('unknown name', fx.FAULT_ANSWERS['nft chains (unknown name)']),
                ('no priority', fx.nft_chains(drop_priority=True))):
            with self.subTest(name):
                (self.r.fake / 'chains').write_text(chains)
                p = self.rk('prep-net', '--apply')
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertFalse((self.r.fake / 'table').exists())
                if name == 'no priority':
                    self.assertIn('firewalld filter_FORWARD forward ?', p.stderr)

    def test_pin_check_fails_closed_on_unreadable_mountinfo(self):
        d = self.r.root / 'proc/77/mountinfo'
        d.mkdir(parents=True)
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 2, p.stdout)
        # Task pc5: the message names the process and why.
        self.assertIn('PIN-CHECK FAILED: cannot read the mount table of 77: not a regular file', p.stdout)

    # Task pc5: a zombie's /proc/PID/mountinfo exists and passes -r, but its
    # read gives EINVAL (measured: Linux 7.3 and 6.18). In the fakes a
    # directory stands in for a mountinfo that cannot be read.
    def task(self, pid, tid, state, mountinfo=None):
        """/proc/PID (and /proc/PID/task/TID) with STATE; MOUNTINFO None:
        one that cannot be read (a directory)."""
        for d in {self.r.root / ('proc/%d' % pid), self.r.root / ('proc/%d/task/%d' % (pid, tid))}:
            d.mkdir(parents=True, exist_ok=True)
        t = self.r.root / ('proc/%d/task/%d' % (pid, tid))
        (t / 'status').write_text('Name:\tx\nState:\t%s\n' % state)
        if mountinfo is None:
            (t / 'mountinfo').mkdir(exist_ok=True)
        else:
            (t / 'mountinfo').write_text(mountinfo)
        return t

    def zombie(self, pid, *live):
        """PID's main thread a zombie; LIVE: (tid, state, mountinfo) of its
        other threads."""
        self.task(pid, pid, 'Z (zombie)')
        d = self.r.root / ('proc/%d' % pid)
        (d / 'status').write_text('Name:\tx\nState:\tZ (zombie)\n')
        (d / 'mountinfo').mkdir(exist_ok=True)
        for tid, state, mi in live:
            self.task(pid, tid, state, mi)

    def test_pin_check_a_zombie_holds_no_mount_namespace(self):
        self.zombie(88)
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn('RESULT NOT PINNED', p.stdout)
        (self.r.root / 'proc/88/status').write_text('State:\tX (dead)\n')
        self.assertEqual(self.rk('pin-check').returncode, 0)

    def test_pin_check_reads_the_live_threads_of_a_zombie(self):
        """The main thread ended, another thread lives: its table counts."""
        self.zombie(89, (90, 'S (sleeping)', MOUNTINFO_ROOT + MOUNTINFO_PIN), (91, 'Z (zombie)', None))
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 3, p.stdout)
        self.assertIn('PIN ? 89/90 /var/tmp/hfs-nfs7-%s/mnt-a 172.31.254.1:/' % RUN, p.stdout)
        # A live thread whose table cannot be read: fail closed, by name.
        self.zombie(92, (93, 'R (running)', None))
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 2, p.stdout)
        self.assertIn('cannot read the mount table of 92/93: not a regular file (state R)', p.stdout)

    # Batch review 8, N6: two guards of pc5 without a test.
    def test_pin_check_a_zombie_whose_threads_cannot_be_read(self):
        self.zombie(98)
        shutil.rmtree(self.r.root / 'proc/98/task')
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 2, p.stdout)
        self.assertIn('cannot read the mount table of 98: its main thread ended', p.stdout)

    def test_pin_check_a_process_that_hangs_on_the_mount_has_not_ended(self):
        """State D: it waits for the server, so its mount counts most."""
        for kind in ('process', 'thread'):
            with self.subTest(kind):
                if kind == 'process':
                    self.task(99, 99, 'D (disk sleep)', MOUNTINFO_ROOT + MOUNTINFO_PIN)
                    d = self.r.root / 'proc/99'
                    (d / 'status').write_text('State:\tD (disk sleep)\n')
                    (d / 'mountinfo').write_text(MOUNTINFO_ROOT + MOUNTINFO_PIN)
                else:
                    shutil.rmtree(self.r.root / 'proc/99')
                    self.zombie(99, (100, 'D (disk sleep)', MOUNTINFO_ROOT + MOUNTINFO_PIN))
                p = self.rk('pin-check')
                self.assertEqual(p.returncode, 3, p.stdout)
                self.assertIn('RESULT PINNED', p.stdout)

    def test_pin_check_names_every_process_it_cannot_read(self):
        for pid in (77, 78):
            (self.r.root / ('proc/%d/mountinfo' % pid)).mkdir(parents=True)
        (self.r.root / 'proc/78/status').write_text('State:\tS (sleeping)\n')
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 2, p.stdout)
        self.assertIn('of 77: not a regular file (state unknown)', p.stdout)
        self.assertIn('of 78: not a regular file (state S)', p.stdout)

    def fifo_status(self, d, first, then):
        """d/status answers FIRST to the first read and THEN to every later
        one (a process or thread that changes between two reads): a FIFO
        whose path, once the first reader has it open, becomes a regular file
        with THEN before FIRST is written (no second writer on the FIFO, so
        no answer goes into the wrong read)."""
        d.mkdir(parents=True, exist_ok=True)
        path = d / 'status'
        os.mkfifo(path)

        def feed():
            with open(path, 'w') as f:
                path.unlink()
                path.write_text('State:\t%s\n' % then)
                f.write('State:\t%s\n' % first)

        t = threading.Thread(target=feed, daemon=True)
        t.start()

        def release():
            if t.is_alive():  # never read: open the FIFO here
                fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK)
                t.join(5)
                os.close(fd)
        self.addCleanup(release)
        return t

    def test_pin_check_race_a_process_becomes_a_zombie_between_reads(self):
        d = self.r.root / 'proc/94'
        (d / 'mountinfo').mkdir(parents=True)
        (d / 'task/94').mkdir(parents=True)
        (d / 'task/94/status').write_text('State:\tZ (zombie)\n')
        feed = self.fifo_status(d, 'R (running)', 'Z (zombie)')
        p = self.rk('pin-check')
        # R alone leaves a table that cannot be read (rc 2): 0 needs the second read.
        self.assertEqual(p.returncode, 0, p.stdout)
        feed.join(5)
        self.assertFalse(feed.is_alive(), 'the state was never read')

    def test_pin_check_race_a_thread_ends_between_reads(self):
        self.zombie(95)
        t = self.r.root / 'proc/95/task/96'
        (t / 'mountinfo').mkdir(parents=True)
        feed = self.fifo_status(t, 'S (sleeping)', 'Z (zombie)')
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 0, p.stdout)
        feed.join(5)
        self.assertFalse(feed.is_alive(), "the thread's state was never read")

    def test_pin_check_race_a_process_ends_after_its_state_was_read(self):
        """It ends (its directory goes) while its state is read: skipped.
        The directory goes before the read sees its end of file."""
        d = self.r.root / 'proc/97'
        (d / 'mountinfo').mkdir(parents=True)
        path = d / 'status'
        os.mkfifo(path)

        def feed():
            with open(path, 'w') as f:
                f.write('State:\tR (running)\n')
                f.flush()
                shutil.rmtree(d)

        t = threading.Thread(target=feed, daemon=True)
        t.start()

        def release():
            if t.is_alive():  # never read (the tool before pc5): open it here
                fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK)
                t.join(5)
                os.close(fd)
        self.addCleanup(release)
        p = self.rk('pin-check')
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertFalse(d.exists())

    def test_rollback_resumes_cut_short_prep_net(self):
        """prep-net cut short after the connection: rollback removes what
        exists, and refuses what this run did not make."""
        self.keep.mkdir(parents=True)
        (self.keep / 'rocky.journal').write_text('t intent prep-net-conn ifname=%s\n' % NIC_IF)
        with (self.r.fake / 'conns').open('a') as f:
            f.write(fx.FAULT_ANSWERS['nmcli connection names (hfsnfs)'])
        p = self.rk('rollback', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('nmcli connection delete hfsnfs', p.calls)
        (self.r.fake / 'table').touch()
        p = self.rk('rollback', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('was not made by this run', p.stderr)

    def test_prep_net_refuses_foreign_connection(self):
        with (self.r.fake / 'conns').open('a') as f:
            f.write(fx.FAULT_ANSWERS['nmcli connection names (hfsnfs)'])
        p = self.rk('prep-net', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('this run did not make it', p.stderr)


# A process whose main thread ends while another thread lives, in a mount
# namespace of its own with a private tmpfs whose source is F3's export (task
# pc5). Prints "PID TID DIR", then the main thread calls pthread_exit.
MAIN_ENDS = r'''
import ctypes, os, sys, tempfile, threading, time
libc = ctypes.CDLL(None, use_errno=True)
MS_REC, MS_PRIVATE = 16384, 1 << 18
d = tempfile.mkdtemp(dir=sys.argv[1])
os.unshare(os.CLONE_NEWNS)
if libc.mount(None, b'/', None, MS_REC | MS_PRIVATE, None):
    sys.exit('make-rprivate: %s' % os.strerror(ctypes.get_errno()))
if libc.mount(b'172.31.254.1:/', d.encode(), b'tmpfs', 0, b'size=1m'):
    sys.exit('mount: %s' % os.strerror(ctypes.get_errno()))
t = threading.Thread(target=time.sleep, args=(60,))
t.start()
print(os.getpid(), t.native_id, d, flush=True)
libc.pthread_exit(None)
'''


def proc_state(pid):
    try:
        for line in Path('/proc/%d/status' % pid).read_text().splitlines():
            if line.startswith('State:'):
                return line.split()[1]
    except OSError:
        return None


def read_error(path):
    """The errno of reading PATH (None: it reads)."""
    try:
        Path(path).read_bytes()
    except OSError as e:
        return e.errno


class RockyRealProc(unittest.TestCase):
    """Task pc5 on this machine's own /proc (Linux), not a fake: the window's
    rehearsal failed in cleanup-pinned because a zombie's mountinfo exists,
    passes -r and gives EINVAL on read, so pin-check answered 2 (treat as
    pinned) and would block cleanup and rollback on Rocky for good."""

    def setUp(self):
        if not Path('/proc/self/mountinfo').exists():
            self.skipTest('no Linux /proc here')
        # Every process of this machine counts, so the mounts that one of these tests holds would
        # be a pin for another one beside it: one at a time, over all test processes.
        alone = os.open(__file__, os.O_RDONLY)
        self.addCleanup(os.close, alone)
        fcntl.flock(alone, fcntl.LOCK_EX)
        self.r = Rig(self, 'nfs7-rocky.sh', ROCKY_FAKES)
        rocky_host(self.r)
        self.r.text = self.r.text.replace('\nPROC=$ROOT/proc\n', '\nPROC=/proc\n', 1)
        assert '\nPROC=/proc\n' in self.r.text

    def wait_state(self, pid, want='Z'):
        deadline = time.time() + 10
        while proc_state(pid) != want and time.time() < deadline:
            time.sleep(0.02)
        self.assertEqual(proc_state(pid), want)

    def test_a_real_zombie_is_not_a_pin(self):
        z = subprocess.Popen(['true'])
        self.addCleanup(z.wait)
        self.wait_state(z.pid)
        self.assertEqual(read_error('/proc/%d/mountinfo' % z.pid), 22, 'a zombie mountinfo gives EINVAL')
        self.assertTrue(os.access('/proc/%d/mountinfo' % z.pid, os.R_OK))
        p = self.r.run('pin-check', '--run', RUN)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('RESULT NOT PINNED', p.stdout)
        self.assertEqual(proc_state(z.pid), 'Z', 'the zombie lived through the check')

    def test_a_live_thread_of_a_process_whose_main_thread_ended_counts(self):
        helper = self.r.tmp / 'main_ends.py'
        helper.write_text(MAIN_ENDS)
        h = subprocess.Popen([sys.executable, '-I', str(helper), str(self.r.tmp)],
                             stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        self.addCleanup(h.communicate)
        self.addCleanup(lambda: h.poll() is None and h.kill())
        line = h.stdout.readline().split()
        if len(line) != 3:
            h.kill()
            self.skipTest('no mount namespace here: %s' % h.stderr.read()[-300:])
        pid, tid, d = int(line[0]), int(line[1]), line[2]
        self.wait_state(pid)
        self.assertEqual(read_error('/proc/%d/mountinfo' % pid), 22)
        self.assertIsNone(read_error('/proc/%d/task/%d/mountinfo' % (pid, tid)))
        # tmpfs stands in for NFS: the same source, F3's export.
        self.r.text = self.r.text.replace('/^nfs4?$/', '/^(nfs4?|tmpfs)$/', 1)
        p = self.r.run('pin-check', '--run', RUN)
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        self.assertRegex(p.stdout, r'(?m)^PIN mnt:\[\d+\] %d/%d %s 172\.31\.254\.1:/$' % (pid, tid, re.escape(d)))
        self.assertIn('RESULT PINNED', p.stdout)

    def test_a_mount_that_only_one_thread_of_a_live_process_holds(self):
        """Batch review 8, N5 (was guestgate-pins.sh of 5d5): its main thread lives."""
        helper = self.r.tmp / 'thread_holds.py'
        helper.write_text(THREAD_HOLDS)
        h = subprocess.Popen([sys.executable, '-I', str(helper), str(self.r.tmp)], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        self.addCleanup(h.communicate)
        self.addCleanup(h.kill)
        line = h.stdout.readline().split()
        if len(line) != 3:
            h.kill()
            self.skipTest('no mount namespace here: %s' % h.stderr.read()[-300:])
        pid, tid, d = line
        self.assertNotIn(d, Path('/proc/%s/mountinfo' % pid).read_text())
        self.assertIn(d, Path('/proc/%s/task/%s/mountinfo' % (pid, tid)).read_text())
        self.r.text = self.r.text.replace('/^nfs4?$/', '/^(nfs4?|tmpfs)$/', 1)
        p = self.r.run('pin-check', '--run', RUN)
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        self.assertRegex(p.stdout, r'(?m)^PIN mnt:\[\d+\] %s/%s %s 172\.31\.254\.1:/$' % (pid, tid, re.escape(d)))
        self.assertIn('RESULT PINNED', p.stdout)


# The second thread of a live process, in a mount namespace of its own, with a tmpfs
# whose source is f3's export. Prints "PID TID DIR".
THREAD_HOLDS = r'''
import ctypes, os, sys, tempfile, threading, time
libc = ctypes.CDLL(None, use_errno=True)
d = tempfile.mkdtemp(dir=sys.argv[1])
def hold():
    os.unshare(os.CLONE_NEWNS)
    bad = libc.mount(None, b'/', None, 16384 | 1 << 18, None) or libc.mount(b'172.31.254.1:/', d.encode(), b'tmpfs', 0, b'size=1m')
    print(*(['no'] if bad else [os.getpid(), threading.get_native_id(), d]), flush=True)
    time.sleep(60)
threading.Thread(target=hold).start()
'''


class RockyThreads(unittest.TestCase):
    """The threads of a live process, on a made-up /proc (batch review 8, N5)."""

    def setUp(self):
        self.r = Rig(self, 'nfs7-rocky.sh', ROCKY_FAKES)
        rocky_host(self.r)
        for p in (self.r.root / 'proc').glob('[0-9]*'):  # the rig's own have no threads
            (p / 'task').mkdir(exist_ok=True)

    def thread(self, tid, ns, mountinfo):
        t = self.r.root / 'proc/70' if tid == 70 else self.r.root / ('proc/70/task/%d' % tid)
        (t / 'ns').mkdir(parents=True)
        target = self.r.root / ('ns-%d' % ns)
        target.touch()
        (t / 'ns/mnt').symlink_to(target)
        (t / 'status').write_text('State:\tS (sleeping)\n')
        if mountinfo is None:
            (t / 'mountinfo').mkdir()
        else:
            (t / 'mountinfo').write_text(mountinfo)
        return t

    def test_only_a_thread_with_another_namespace_is_read(self):
        self.thread(70, 1, MOUNTINFO_ROOT)
        self.thread(71, 1, None)  # as the process: its table is not needed
        p = self.r.run('pin-check', '--run', RUN)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.thread(72, 2, None)
        p = self.r.run('pin-check', '--run', RUN)
        self.assertEqual(p.returncode, 2, p.stdout)
        self.assertIn('cannot read the mount table of 70/72', p.stdout)

    def test_a_thread_with_another_namespace_pins(self):
        self.thread(70, 1, MOUNTINFO_ROOT)
        self.thread(71, 2, MOUNTINFO_ROOT + MOUNTINFO_PIN)
        p = self.r.run('pin-check', '--run', RUN)
        self.assertEqual(p.returncode, 3, p.stdout + p.stderr)
        self.assertRegex(p.stdout, r'(?m)^PIN \S+ 70/71 ')

    def test_a_namespace_that_cannot_be_compared_is_read(self):
        self.thread(70, 1, MOUNTINFO_ROOT)
        t = self.thread(71, 1, MOUNTINFO_ROOT + MOUNTINFO_PIN)
        (t / 'ns/mnt').unlink()
        self.assertEqual(self.r.run('pin-check', '--run', RUN).returncode, 3)

    def test_the_threads_of_a_live_process_cannot_be_read(self):
        t = self.thread(70, 1, MOUNTINFO_ROOT)
        self.assertEqual(self.r.run('pin-check', '--run', RUN).returncode, 0, 'no task: no other thread')
        (t / 'task').write_text('')  # there, but no folder: fail closed
        p = self.r.run('pin-check', '--run', RUN)
        self.assertEqual(p.returncode, 2, p.stdout)
        self.assertIn('cannot read the mount table of 70:', p.stdout)


# --- nfs7-serve.sh ----------------------------------------------------------------------

HOMELABFS = '''#!/usr/bin/env python3
import json, os, signal, sys, time
fake = os.environ['FAKE']
a = sys.argv[1:]
def log(m):
    open(fake + '/homelabfs.log', 'a').write(m + '\\n')
if a[0] == 'node-init':
    os.makedirs(os.environ.get('JAILROOT', '') + a[2], exist_ok=True); print(json.dumps({"node_id": "n1"})); sys.exit(0)
if a[0] == 'volume-init':
    sys.exit(0)
if a[0] == 'nfs-status':
    if os.path.exists(fake + '/status-mute'): sys.exit(1)
    print(open(fake + '/status.json').read() if os.path.exists(fake + '/status.json') else '{"calls":1,"jukebox_replies":0,"dropped_replies":0,"refused_connections":%d}'
          % (int(open(fake + '/refused').read()) if os.path.exists(fake + '/refused') else 0)); sys.exit(0)
refuse = '--refuse-all' in a
open(fake + '/port', 'w').write(str(os.getpid()))
def bye(code):
    try: os.unlink(fake + '/port')
    except OSError: pass
    sys.exit(code)
signal.signal(signal.SIGUSR1, lambda *_: log('USR1 %d' % os.getpid()))
signal.signal(signal.SIGUSR2, lambda *_: log('USR2 %d' % os.getpid()))
signal.signal(signal.SIGTERM, lambda *_: (log('TERM %d' % os.getpid()), bye(1 if os.path.exists(fake + '/term-exit-1') else 0)))
signal.signal(signal.SIGQUIT, lambda *_: (log('QUIT %d' % os.getpid()), None if os.path.exists(fake + '/ignore-quit') else bye(2)))
ready = {"profile": "disposable-validation", "listen": "172.31.254.1:32049", "client": "172.31.254.2",
         "fail_for_good": not os.path.exists(fake + '/no-f4g'), "drill_hold": not os.path.exists(fake + '/no-hold'), "refuse_all": refuse}
print(json.dumps(ready, separators=(',', ':')), flush=True)
log('serve %d %s' % (os.getpid(), 'refuse-all' if refuse else 'run'))
while True:
    time.sleep(0.05)
'''
# daemon(8): detach COMMAND; -p gets the child's PID (-P too, for the tests).
DAEMON = '''#!/usr/bin/env python3
import os, subprocess, sys, time
a = sys.argv[1:]
pidfiles, out = [], None
while a and a[0].startswith('-'):
    f = a.pop(0)
    if f in ('-p', '-P'): pidfiles.append(a.pop(0))
    elif f == '-o': out = a.pop(0)
o = open(out, 'a') if out else subprocess.DEVNULL
p = subprocess.Popen(a, stdin=subprocess.DEVNULL, stdout=o, stderr=o, start_new_session=True)
open(os.environ['FAKE'] + '/spawned', 'a').write('%d\\n' % p.pid)
for f in pidfiles:
    open(f, 'w').write('%d\\n' % p.pid)
if os.path.exists(os.environ['FAKE'] + '/daemon-slow'):  # a loaded host: the child runs first
    time.sleep(1)
'''
SWAPINFO = ('test -f "$FAKE/swapinfo-fails" && exit 1; '
            'sed "s/@USED@/$(cat "$FAKE/swap-used")/" "$FAKE/swapinfo"')


# cat(1), which holds a dead-man tick at its decision point (task n65): with
# FAKE/hold-tick-NAME (heartbeat, g8-deadline.start), the first read of the
# volume's NAME after FAKE/held is cleared takes the value, marks FAKE/held and
# waits for FAKE/go before it answers.
CAT = '''for a; do f=$a; done
if [ -e "$FAKE/hold-tick-${f##*/}" ] && mkdir "$FAKE/held" 2>/dev/null; then
	v=$(/bin/cat "$@") || exit 1
	while [ ! -e "$FAKE/go" ]; do /bin/sleep 0.02; done
	: >"$FAKE/passed"
	printf '%s\\n' "$v"
	exit 0
fi
exec /bin/cat "$@"'''
# rm(1), which holds the first removal of a volume lock (task 4b5): with
# FAKE/hold-rm it marks FAKE/rm-held and waits for FAKE/rm-go, then removes.
RM = '''for a; do f=$a; done
case ${f-} in */lock)
	if [ -e "$FAKE/hold-rm" ] && mkdir "$FAKE/rm-held" 2>/dev/null; then
		while [ ! -e "$FAKE/rm-go" ]; do /bin/sleep 0.02; done
	fi ;;
esac
exec /bin/rm "$@"'''
SERVE_FAKES = {**F3_JAIL_FAKES, 'daemon': DAEMON, 'cat': CAT, 'rm': RM, 'swapinfo': SWAPINFO,
               'uuidgen': 'python3 -c "import uuid; print(str(uuid.uuid4()).upper())"'}  # any new UUID


# nfs7-serve.sh's LOCK_S line, which tests replace with a short limit (bc5
# review round 2, N5: empty, the limit is derived by lock_s when needed).
LOCK_LINE = '\nLOCK_S=\n'


def serve_host(rig):
    (rig.fake / 'swapinfo').write_text(fx.NOT_RECORDED['swapinfo'])
    (rig.fake / 'bridge-hfsnfs').write_text(fx.NOT_RECORDED['ifconfig vm-hfsnfs'])


class Serve(unittest.TestCase):
    def setUp(self):
        self.r = Rig(self, 'nfs7-serve.sh', SERVE_FAKES)
        serve_host(self.r)
        # DEADMAN_S keeps its real 120 s (task n65): the dead-man tests set the
        # heartbeat to 0, and a short one let each test's own dead-man fail its
        # daemon on a slow step (heartbeat in whole seconds).
        self.r.text = self.r.text.replace('\nG8_S=30\n', '\nG8_S=2\n') \
            .replace('\nGRACE_S=10\n', '\nGRACE_S=1\n').replace('\nPOLL_S=5\n', '\nPOLL_S=0.2\n').replace('\nREADY_S=15\n', '\nREADY_S=5\n')
        self.rundir = self.r.root / ('var/tmp/hfs-nfs7-%s' % RUN)
        (self.rundir / 'bin').mkdir(parents=True)
        self.binary = self.rundir / 'bin/homelabfs'
        self.binary.write_text(HOMELABFS)
        self.binary.chmod(0o700)
        (self.rundir / 'bin/nfs7-serve.sh').write_text(self.r.text)
        self.vol = self.rundir / 'w6'
        model.ready_jail(self.r.fake, self.rundir)
        self.addCleanup(self.reap)

    def reap(self):
        (self.vol / 'deadman.stop').parent.mkdir(parents=True, exist_ok=True)
        (self.vol / 'deadman.stop').write_text('test end\n')
        spawned = self.r.fake / 'spawned'
        pids = spawned.read_text().split() if spawned.exists() else []
        pids += [p.read_text().strip() for p in self.vol.glob('life-*/server.pid')]
        for pid in pids:
            try:
                os.kill(int(pid), 15)
            except ProcessLookupError:
                pass
        time.sleep(0.3)

    def deadman_runs(self):
        """The dead-man drops deadman.pid when it ends (task n65)."""
        try:
            return alive(int((self.vol / 'deadman.pid').read_text()))
        except (FileNotFoundError, ValueError):
            return False

    def arm_tick(self, name='heartbeat'):
        """The next read of the volume's file NAME is held (CAT)."""
        for f in ('held', 'go', 'passed'):
            shutil.rmtree(self.r.fake / f, True) if f == 'held' else (self.r.fake / f).unlink(missing_ok=True)
        (self.r.fake / ('hold-tick-' + name)).touch()

    def disarm_tick(self):
        for f in self.r.fake.glob('hold-tick-*'):
            f.unlink(missing_ok=True)

    def hold_tick(self, name='heartbeat'):
        """Hold the dead-man's next tick once it has read NAME (it holds the
        volume lock then); False if the dead-man ended."""
        self.arm_tick(name)
        deadline = time.time() + 20
        while not (self.r.fake / 'held').exists():
            if not self.deadman_runs() or time.time() > deadline:
                return False
            time.sleep(0.02)
        return True

    def let_go(self):
        (self.r.fake / 'go').touch()
        deadline = time.time() + 10
        while not (self.r.fake / 'passed').exists() and time.time() < deadline:
            time.sleep(0.02)
        self.disarm_tick()

    def during_held_tick(self, *args, need_tick=True):
        """ARGS (an --apply action) while a dead-man tick is held after its
        heartbeat read: the tick goes on once the action has ended (no lock)
        or waits for the lock; then two more holds prove that this tick and
        the first full one after the action have ended.
        need_tick=False: with no dead-man left to hold, ARGS runs alone."""
        held = self.hold_tick()
        self.assertTrue(held or not need_tick, 'no dead-man tick to hold')
        out = self.r.tmp / 'during.out'
        p = self.r.spawn(out, args[0], '--run', RUN, '--name', 'w6', *args[1:])
        deadline = time.time() + 30
        while p.poll() is None and 'waiting for the lock' not in out.read_text() and time.time() < deadline:
            time.sleep(0.02)
        self.let_go()
        self.assertEqual(p.wait(timeout=60), 0, out.read_text())
        # Twice: the first hold proves only that the held tick ended. The next
        # tick is the first that reads what ARGS left behind (a stale heartbeat
        # after --restart, say), and it has ended once a third can be held.
        for _ in range(2):
            if self.hold_tick():
                self.let_go()
        return out.read_text()

    def sv(self, *args, **kw):
        return self.r.run(args[0], '--run', RUN, '--name', 'w6', *args[1:], **kw)

    def log(self):
        p = self.r.fake / 'homelabfs.log'
        return p.read_text() if p.exists() else ''

    def init(self):
        p = self.sv('volume-init', '--apply', '--bin-sha', sha(self.binary))
        self.assertEqual(p.returncode, 0, p.stderr)

    def start(self, *extra):
        p = self.sv('start', '--apply', *extra)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        return p

    def test_volume_init(self):
        self.assertEqual(self.sv('volume-init', '--apply').returncode, 2)
        p = self.sv('volume-init', '--apply', '--bin-sha', '0' * 64)
        self.assertEqual(p.returncode, 1)
        self.assertIn('does not match --bin-sha', p.stderr)
        p = self.sv('volume-init', '--bin-sha', sha(self.binary))
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse(self.vol.exists(), 'dry run made the volume')
        self.init()
        config = json.loads((self.vol / 'config.json').read_text())
        self.assertEqual((config['nfs_listen'], config['nfs_client'], config['nfs_logical_bytes']), ('172.31.254.1:32049', '172.31.254.2', 67108864))
        self.assertEqual(oct((self.vol / 'config.json').stat().st_mode & 0o777), '0o600')
        self.assertEqual(oct(self.vol.stat().st_mode & 0o777), '0o700')
        p = self.sv('volume-init', '--apply', '--bin-sha', sha(self.binary))
        self.assertEqual(p.returncode, 1)
        self.assertIn('exists (W4 STOP)', p.stderr)

    def test_dry_runs_check_an_existing_staged_binary(self):
        """Only checks on what --apply itself makes may be skipped (REVIEW-a55b
        round 6): a staged binary that exists is checked in a dry run too."""
        good = sha(self.binary)
        (self.rundir / 'bin.sha256').write_text(good + '\n')
        with self.binary.open('a') as f:
            f.write('# changed after W4\n')
        p = self.sv('volume-init', '--bin-sha', good)
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('bin/homelabfs does not match --bin-sha', p.stderr)
        p = self.sv('start')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('bin/homelabfs does not match the reviewed SHA-256', p.stderr)
        self.assertFalse(self.vol.exists())
        self.binary.unlink()
        for args in (('volume-init', '--bin-sha', good), ('start',)):
            p = self.sv(*args)
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
            self.assertIn('(made with --apply; checked then)', p.stdout)

    def test_a_dry_start_before_the_first_volume(self):
        """vc5's later list: guestgate's `run --gate all` without --apply failed before
        the first volume, since only the first volume-init --apply writes bin.sha256.
        The staged binary is there; what it is compared with is not yet."""
        self.assertTrue(self.binary.exists())
        self.assertFalse((self.rundir / 'bin.sha256').exists())
        p = self.sv('start')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('bin.sha256 (the first volume-init --apply writes it)', p.stdout)
        self.assertFalse(self.vol.exists())

    def test_fail_and_hold_need_the_declaration(self):
        self.init()
        (self.r.fake / 'no-f4g').touch()
        (self.r.fake / 'no-hold').touch()
        p = self.sv('start', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('did not declare fail_for_good', p.stderr)
        p = self.sv('fail', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('did not declare "fail_for_good":true', p.stderr)
        p = self.sv('hold', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertNotIn('USR', self.log())

    def test_fail_hold_and_status(self):
        self.init()
        self.start()
        self.assertEqual(self.sv('fail').returncode, 0)
        self.assertNotIn('USR1', self.log(), 'dry run signalled')
        self.assertEqual(self.sv('hold', '--apply').returncode, 0)
        self.assertEqual(self.sv('fail', '--apply').returncode, 0)
        time.sleep(0.3)
        self.assertRegex(self.log(), r'USR2 \d+\n(.*\n)*USR1 \d+')
        status = self.sv('status').stdout
        self.assertIn('ALIVE yes', status)
        self.assertIn('NFSSTATUS {"calls"', status)
        self.assertIn('SIGUSR1 to nfs-serve', (self.rundir / 'watchdog.log').read_text())
        journal = (self.rundir / 'serve.journal').read_text()
        self.assertIn('intent USR1', journal)
        self.assertIn('result USR1 rc=0', journal)

    def proof_broken(self, how):
        """A started lifetime whose daemon, or what is written down of it, is no longer what the proof wants."""
        life = self.vol / 'life-1'
        if how == 'on the host':
            (self.r.fake / 'ps-jid').write_text(fx.ASSUMED['ps jid (the host)'])
        elif how == 'another jail':
            (self.r.fake / 'ps-jid').write_text(fx.ASSUMED['ps jid (another jail)'])
        elif how == 'begun at another time':
            (life / 'server.since').write_text('%d\n' % (int((life / 'server.since').read_text()) + 5))
        elif how == 'no start written down':
            (life / 'server.since').unlink()
            (life / 'launched.since').unlink()
        elif how == 'no start read, and launched at another time':
            (life / 'server.since').unlink()
            (life / 'launched.since').write_text('%d\n' % (int((life / 'launched.since').read_text()) - 60))
        elif how == 'a start that is no number':
            (life / 'server.since').write_text('soon\n')
        elif how == 'the boot time cannot be read':
            (self.r.fake / 'boottime').unlink()
        elif how == 'a process of the host with the same words':
            # `alive` takes it for the daemon: its command line has "nfs-serve --config" and the config. It is in
            # no jail, did not begin when the daemon did, and no homelabfs of this run is its program.
            p = subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)', 'nfs-serve', '--config',
                                  '/var/tmp/hfs-nfs7-%s/w6/config.json' % RUN], start_new_session=True)
            self.addCleanup(p.wait)
            self.addCleanup(p.kill)
            (life / 'server.pid').write_text('%d\n' % p.pid)
            return p
        return None

    def test_no_signal_without_the_proof(self):
        """Review vk5, X1 (the operator's requirement of 2026-12-25): f3 runs a production VM. Before SIGUSR1, SIGUSR2, SIGQUIT and SIGTERM
        one ps call must show the PID begun when it was written down, in the run's jail, of this user, with this
        run's command line. Whatever differs or cannot be read: REFUSED, and nothing is sent."""
        for how in ('on the host', 'another jail', 'begun at another time', 'no start written down', 'a start that is no number',
                    'no start read, and launched at another time',
                    'the boot time cannot be read', 'a process of the host with the same words'):
            with self.subTest(how=how):
                self.reap()
                shutil.rmtree(self.vol, True)
                for f in ('ps-jid', 'homelabfs.log'):
                    (self.r.fake / f).unlink(missing_ok=True)
                start(self.r.fake)
                self.init()
                self.start()
                (self.vol / 'deadman.stop').write_text('the test signals alone\n')
                daemon = int((self.vol / 'life-1/server.pid').read_text())
                self.addCleanup(lambda pid=daemon: alive(pid) and os.kill(pid, 15))
                other = self.proof_broken(how)
                for args in (('fail',), ('hold',), ('hung',), ('stop', '--pin', 'clear')):
                    p = self.sv(*args, '--apply')
                    self.assertEqual(p.returncode, 2, (args, p.stdout + p.stderr))
                    self.assertIn('is not proved to be this run\'s own process at this moment', p.stderr)
                time.sleep(0.3)
                self.assertEqual(self.log().count('USR') + self.log().count('TERM') + self.log().count('QUIT'), 0, self.log())
                self.assertTrue(alive(daemon))
                if other:
                    self.assertIsNone(other.poll(), 'the process of the host got a signal')

    def test_the_proof_holds_for_the_run_s_own_daemons(self):
        """The four signals reach the run's own daemon, and SIGTERM the supervisor of a refuse-all lifetime."""
        self.init()
        self.start()
        self.assertRegex((self.vol / 'life-1/server.since').read_text(), r'^\d+\n$')
        for args in (('hold',), ('fail',)):
            self.assertEqual(self.sv(*args, '--apply').returncode, 0)
        p = self.sv('stop', '--apply', '--pin', 'held', '--then-refuse-all')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertRegex((self.vol / 'life-2/supervisor.since').read_text(), r'^\d+\n$')
        (self.r.fake / 'ps-jid').write_text(fx.ASSUMED['ps jid (the host)'])
        p = self.sv('stop', '--apply', '--pin', 'clear')
        self.assertEqual((p.returncode, 'is not proved' in p.stderr), (2, True), p.stdout + p.stderr)
        (self.r.fake / 'ps-jid').unlink()
        # In this rig the supervisor and its daemon are one PID. A ps that prints a row for each time a PID is
        # named would show it twice, which is no proof: the tool names no PID twice.
        (self.r.fake / 'ps-names-twice').touch()
        p = self.sv('stop', '--apply', '--pin', 'clear')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertRegex(self.log(), r'USR2 \d+\n(.*\n)*USR1 \d+\n(.*\n)*TERM \d+\n(.*\n)*TERM \d+')

    def test_a_restart_that_fails_never_launches_over_a_living_daemon(self):
        """Review vk5, Y3: the new daemon runs and did not pass. It is stopped, with its proof, before refuse-all; if
        it cannot be proved it stays `current`, and nothing is launched over it."""
        self.init()
        self.start()
        (self.r.fake / 'no-f4g').touch()
        p = self.sv('stop', '--apply', '--pin', 'held', '--restart')
        self.assertEqual((p.returncode, (self.vol / 'current').read_text()), (1, '3\n'), p.stdout + p.stderr)
        self.assertEqual((self.vol / 'life-3/mode').read_text(), 'refuse-all\n')
        self.assertFalse(alive(int((self.vol / 'life-2/server.pid').read_text())))
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'clear').returncode, 0)
        (self.r.fake / 'no-f4g').unlink()
        self.start()
        (self.r.fake / 'no-f4g').touch()
        (self.r.fake / 'ps-jid').write_text(fx.ASSUMED['ps jid (the host)'])
        p = self.sv('stop', '--apply', '--pin', 'held', '--restart')
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)  # the first SIGTERM has no proof: nothing is stopped or started
        self.assertEqual((self.vol / 'current').read_text(), '4\n')

    def test_what_the_daemon_wrote_is_read_with_a_bound(self):
        """f3 has little memory and Rocky beside it: a first line without an end in the daemon's output is not held
        whole. The ready line is looked for in the first 64 KiB of a regular file only."""
        self.init()
        self.start()
        life = self.vol / 'life-1'
        ready = (life / 'server.out').read_text()
        self.assertIn('\nREADY {"profile"', self.sv('status').stdout)
        (life / 'server.out').write_text('x' * 70000 + '\n' + ready)
        self.assertIn('\nREADY \n', self.sv('status').stdout)
        (life / 'server.out').write_text('x' * 60000 + '\n' + ready)
        self.assertIn('\nREADY {"profile"', self.sv('status').stdout)
        (life / 'server.out').unlink()
        os.symlink('/dev/zero', life / 'server.out')
        t0 = time.time()
        self.assertIn('\nREADY \n', self.sv('status').stdout)
        self.assertLess(time.time() - t0, 20)
        (life / 'server.out').unlink()
        (life / 'server.out').write_text(ready)
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'clear').returncode, 0)

    def test_no_reading_is_not_no_daemon(self):
        """Review vk5, Z1: `alive` has three answers. While ps gives no answer, status says so, every action refuses,
        and nothing is signalled, started or called done. The same for a mode that cannot be read."""
        self.init()
        self.start()
        (self.vol / 'deadman.stop').write_text('the test acts alone\n')
        life = self.vol / 'life-1'
        daemon = int((life / 'server.pid').read_text())
        self.addCleanup(lambda: alive(daemon) and os.kill(daemon, 15))
        ps = self.r.bin / 'ps'
        ps.write_text(ps.read_text().replace('#!/bin/sh\n', '#!/bin/sh\n[ ! -e "$FAKE/ps-down" ] || exit 1\n', 1))
        (self.r.fake / 'ps-down').touch()
        self.assertIn('\nALIVE unknown (no reading)\n', self.sv('status').stdout)
        for args in (('fail',), ('hold',), ('hung',), ('stop', '--pin', 'clear'), ('stop', '--pin', 'held', '--restart'), ('start',)):
            with self.subTest(args=args):
                p = self.sv(*args, '--apply')
                self.assertEqual((p.returncode, 'is not known at this moment' in p.stderr), (2, True), p.stdout + p.stderr)
        (self.r.fake / 'ps-down').unlink()
        self.assertIn('\nALIVE yes PID %d\n' % daemon, self.sv('status').stdout)
        (life / 'mode').rename(life / 'mode.kept')
        (life / 'mode').mkdir()
        for args in (('fail',), ('hung',), ('stop', '--pin', 'clear')):
            p = self.sv(*args, '--apply')
            self.assertEqual((p.returncode, 'the mode of life-1 cannot be read' in p.stderr), (2, True), p.stdout + p.stderr)
        (life / 'mode').rmdir()
        (life / 'mode.kept').rename(life / 'mode')
        time.sleep(0.3)
        self.assertEqual(self.log().count('USR') + self.log().count('TERM') + self.log().count('QUIT'), 0, self.log())
        self.assertEqual(((self.vol / 'current').read_text(), alive(daemon)), ('1\n', True))
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'clear').returncode, 0)
        self.assertIn('\nALIVE no\n', self.sv('status').stdout)

    def test_a_start_that_could_not_be_read_goes_by_the_launch(self):
        """Review vk5, Y3: the launch's time since boot is written before anything is started. A daemon whose own start
        could not be read is proved by having begun between that and the end of its time to get ready; jail, user and
        command line as ever."""
        self.init()
        self.start()
        life = self.vol / 'life-1'
        self.assertRegex((life / 'launched.since').read_text(), r'^\d+\n$')
        (life / 'server.since').unlink()
        self.assertEqual(self.sv('fail', '--apply').returncode, 0)
        self.assertIn('USR1', self.log())
        (self.r.fake / 'ps-jid').write_text(fx.ASSUMED['ps jid (the host)'])
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'clear').returncode, 2)
        self.assertNotIn('TERM', self.log())

    def test_stop_refused_while_pinned(self):
        self.init()
        self.start()
        self.assertEqual(self.sv('stop', '--apply').returncode, 2)
        p = self.sv('stop', '--apply', '--pin', 'held')
        self.assertEqual(p.returncode, 2)
        self.assertIn('pin holds', p.stderr)
        self.r.path('var/tmp/hfs-nfs7-PINNED').write_text('PINNED run x since y\n')
        p = self.sv('stop', '--apply', '--pin', 'clear')
        self.assertEqual(p.returncode, 2)
        self.assertNotIn('TERM', self.log())

    def test_stop_clean(self):
        self.init()
        self.start()
        p = self.sv('stop', '--apply', '--pin', 'clear')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('exit status 0', p.stdout)
        self.assertFalse((self.r.fake / 'port').exists())
        self.assertTrue((self.vol / 'deadman.stop').exists())

    def test_a_gone_jail_is_refused_and_told_once(self):
        """Fill r8: without the jail nothing starts, the port check does not
        pass for a failed read, and the dead-man says it once and keeps
        looking; with the jail back it starts refuse-all."""
        self.init()
        self.start()
        state = (self.r.fake / 'jailmodel.json').read_text()
        (self.r.fake / 'fault-netstat-j').touch()
        self.assertIn('or netstat failed', self.sv('stop', '--apply', '--pin', 'clear').stdout)
        self.assertIn('or netstat failed', self.sv('start', '--apply').stderr)
        (self.r.fake / 'fault-netstat-j').unlink()
        self.start()
        (self.r.fake / 'jailmodel.json').unlink()  # the jail and its processes are gone
        os.kill(int((self.r.fake / 'port').read_text()), 15)
        time.sleep(1.5)
        log = (self.rundir / 'watchdog.log').read_text()
        self.assertEqual(log.count('jail hfsnfs7 is gone'), 1, log)
        self.assertNotIn('refuse-all', self.log())
        # launch itself refuses (review of r8, N8), before a lifetime is made.
        lives = sorted(self.vol.glob('life-*'))
        p = self.sv('hung', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('is absent: no server can start', p.stderr)
        self.assertEqual(sorted(self.vol.glob('life-*')), lives)
        (self.r.fake / 'jailmodel.json').write_text(state)
        (self.vol / 'heartbeat').write_text('0\n')
        deadline = time.time() + 15
        while 'refuse-all' not in self.log() and time.time() < deadline:
            time.sleep(0.2)
        self.assertIn('refuse-all', self.log(), (self.rundir / 'watchdog.log').read_text())

    def test_the_config_names_the_jails_paths(self):
        """homelabfs takes no link in the config's directories, so they are
        named from the jail's root; --config itself is the run's path."""
        self.init()
        c = json.loads((self.vol / 'config.json').read_text())
        self.assertEqual((c['control_dir'], c['volume_dir'], c['mountpoint']), ('/w6/control', '/w6/volume', '/w6/fuse-unused'))
        self.assertTrue((self.vol / 'control').is_dir(), 'node-init ran with the jail root')
        self.start()
        pid = (self.vol / 'life-1/server.pid').read_text().strip()
        line = subprocess.run(['/bin/ps', '-ww', '-p', pid, '-o', 'command='], text=True, capture_output=True).stdout
        self.assertIn('nfs-serve --config /var/tmp/hfs-nfs7-%s/w6/config.json' % RUN, line)

    def freeze_deadman(self):
        """SIGSTOP the dead-man while it does not hold the volume lock."""
        pid = int((self.vol / 'deadman.pid').read_text())
        self.addCleanup(lambda: alive(pid) and os.kill(pid, signal.SIGCONT))
        deadline = time.time() + 20
        while time.time() < deadline:
            os.kill(pid, signal.SIGSTOP)
            time.sleep(0.05)
            if not (self.vol / 'lock').exists():
                return pid
            os.kill(pid, signal.SIGCONT)
            time.sleep(0.03)
        self.fail('the dead-man always held the lock')

    def test_cleanup_waits_for_the_dead_man(self):
        """W1a removes its volume seconds after the stop: a dead-man still in
        its poll would find its directory gone and loop on."""
        self.init()
        self.start()
        pid = self.freeze_deadman()  # between two ticks: it cannot end by itself
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'clear').returncode, 0)
        self.sv('mark', '--apply', '--passed')
        out = self.r.tmp / 'cleanup.out'
        p = self.r.spawn(out, 'cleanup', '--run', RUN, '--name', 'w6', '--apply', '--pin', 'clear')
        time.sleep(1.5)
        self.assertIsNone(p.poll(), 'cleanup did not wait: ' + out.read_text())
        self.assertTrue(self.vol.exists())
        os.kill(pid, signal.SIGCONT)
        self.assertEqual(p.wait(timeout=60), 0, out.read_text())
        self.assertFalse(self.vol.exists())
        deadline = time.time() + 5  # it drops its PID file, then exits
        while not ended(pid):
            self.assertLess(time.time(), deadline, 'the dead-man lives on without its volume')
            time.sleep(0.05)

    def test_stop_pinned_then_refuse_all_keeps_the_port_answered(self):
        self.init()
        self.start()
        p = self.sv('stop', '--apply', '--pin', 'held', '--then-refuse-all')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('"refuse_all":true', p.stdout)
        self.assertIn('refuse-all', self.log())
        p = self.sv('stop', '--apply', '--pin', 'held', '--then-refuse-all')
        self.assertEqual(p.returncode, 2)
        self.assertIn('last answer', p.stderr)

    def test_restart_falls_back_to_refuse_all(self):
        self.init()
        self.start()
        p = self.sv('stop', '--apply', '--pin', 'held', '--restart')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual((self.vol / 'current').read_text().strip(), '2')
        (self.r.fake / 'no-f4g').touch()
        p = self.sv('stop', '--apply', '--pin', 'held', '--restart')
        self.assertEqual(p.returncode, 1)
        self.assertIn('restart failed: refuse-all at once', p.stdout)

    def test_hung_quit_then_refuse_all_and_no_sigkill(self):
        self.init()
        self.start()
        p = self.sv('hung', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertRegex(self.log(), r'QUIT \d+\n(.*\n)*serve \d+ refuse-all')
        self.sv('stop', '--apply', '--pin', 'clear')
        self.start()
        (self.r.fake / 'ignore-quit').touch()
        p = self.sv('hung', '--apply')
        self.assertEqual(p.returncode, 3)
        self.assertIn('no SIGKILL', p.stdout)
        self.assertIn('ALIVE yes', self.sv('status').stdout)

    def test_hung_without_daemon_starts_refuse_all_at_once(self):
        self.init()
        p = self.sv('hung', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('refuse-all at once', p.stdout)
        self.assertNotIn('QUIT', self.log())

    def test_deadman_fails_on_missing_heartbeat(self):
        self.init()
        self.start()
        (self.vol / 'heartbeat').write_text('0\n')
        deadline = time.time() + 10
        while 'USR1' not in self.log() and time.time() < deadline:
            time.sleep(0.2)
        self.assertIn('USR1', self.log())
        self.assertNotIn('TERM', self.log(), 'the dead-man must fail, never stop')
        self.assertIn('dead-man: no heartbeat', (self.rundir / 'watchdog.log').read_text())

    def test_deadman_quiet_while_the_heartbeat_is_fresh(self):
        """Task n65: a slow step (a loaded host) must not let a test's own
        dead-man fail its daemon. start writes the heartbeat in whole seconds,
        so a 2 s DEADMAN_S fired after 1-2 s: USR1 in a dry run's log, or a
        USR1 during the fake's exit after TERM (exit status 138)."""
        self.init()
        self.start()
        time.sleep(2.5)
        self.assertNotIn('USR1', self.log(), 'the dead-man failed a daemon with a fresh heartbeat')
        p = self.sv('stop', '--apply', '--pin', 'clear')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('exit status 0', p.stdout)

    def test_deadman_first_tick_sees_the_new_heartbeat(self):
        """Task n65: start wrote the heartbeat only after daemon(8) had
        started the dead-man. A dead-man whose first tick ran before that
        write read a missing heartbeat as 0 (or an earlier lifetime's as
        stale) and failed the daemon start had just made ready."""
        self.init()
        (self.r.fake / 'daemon-slow').touch()
        self.start()
        time.sleep(0.5)
        self.assertNotIn('USR1', self.log(), 'the dead-man failed a daemon start had just made ready')
        self.assertFalse((self.rundir / 'watchdog.log').exists() and
                         'dead-man' in (self.rundir / 'watchdog.log').read_text())

    def stale_failed_lifetime(self):
        """A run lifetime the dead-man failed once already (deadman.fired)
        and a heartbeat older than DEADMAN_S: ticks look and do nothing."""
        self.init()
        self.start()
        (self.vol / 'life-1/deadman.fired').touch()
        (self.vol / 'heartbeat').write_text('0\n')

    def test_start_under_a_running_deadman_with_a_stale_heartbeat(self):
        """Task n65: a dead-man that still runs (a G8 window, no release)
        and a heartbeat older than DEADMAN_S. A tick that read it before
        start's write failed the new lifetime (USR1), or started refuse-all
        once start had cleared the window. Ticks and start share the lock."""
        self.r.text = self.r.text.replace('\nG8_S=2\n', '\nG8_S=600\n')  # the window does not end in this test
        (self.rundir / 'bin/nfs7-serve.sh').write_text(self.r.text)
        self.init()
        self.start()
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'held', '--g8').returncode, 0)
        (self.vol / 'heartbeat').write_text('0\n')
        self.during_held_tick('start', '--apply')
        self.assertNotIn('USR1', self.log(), 'the running dead-man failed the new lifetime')
        self.assertNotIn('refuse-all', self.log(), 'the running dead-man started refuse-all during start')
        self.assertEqual(sorted(p.name for p in self.vol.glob('life-*')), ['life-1', 'life-2'])

    def test_stop_clean_under_a_tick_with_a_stale_heartbeat(self):
        """Task n65 (on main before it): stop --pin clear writes deadman.stop
        after the daemon has exited. A tick that read an old heartbeat saw
        no daemon and started refuse-all on a cleanly stopped volume."""
        self.stale_failed_lifetime()
        self.during_held_tick('stop', '--apply', '--pin', 'clear')
        self.assertNotIn('refuse-all', self.log(), 'the dead-man started refuse-all after a clean stop')
        self.assertEqual(sorted(p.name for p in self.vol.glob('life-*')), ['life-1'])

    def test_restart_under_a_tick_with_a_stale_heartbeat(self):
        """Task n65: W7/W8's stop --restart launches the new lifetime while
        the dead-man runs. A tick that read an old heartbeat (W6.5 to W7 can
        take longer than DEADMAN_S) failed the new lifetime at once."""
        self.stale_failed_lifetime()
        self.during_held_tick('stop', '--apply', '--pin', 'held', '--restart')
        self.assertNotIn('USR1', self.log(), 'the dead-man failed the restarted lifetime')
        self.assertEqual((self.vol / 'current').read_text().strip(), '2')

    def test_lock_stale_is_removed_held_fails_closed(self):
        """Task n65's stale rule: a lock whose PID no longer runs is
        removed; a lock whose PID runs is kept and the action fails after
        LOCK_S, with nothing started and the lock left for inspection."""
        self.assertIn(LOCK_LINE, self.r.text)
        self.r.text = self.r.text.replace(LOCK_LINE, '\nLOCK_S=1\n')
        self.init()
        gone = subprocess.Popen(['true'])
        gone.wait()
        (self.vol / 'lock').mkdir()
        (self.vol / 'lock/pid').write_text('%d\n' % gone.pid)
        p = self.start()
        self.assertIn('stale lock of PID %d removed' % gone.pid, p.stdout)
        try:  # only the dead-man start began may hold it now, for a tick
            holder = (self.vol / 'lock/pid').read_text().strip()
        except FileNotFoundError:
            holder = None
        self.assertIn(holder, (None, '', (self.vol / 'deadman.pid').read_text().strip()), 'start left its lock')
        (self.vol / 'deadman.stop').write_text('test\n')  # no tick takes the lock below
        deadline = time.time() + 10
        while (self.deadman_runs() or (self.vol / 'lock').exists()) and time.time() < deadline:
            time.sleep(0.05)
        (self.vol / 'lock').mkdir()
        (self.vol / 'lock/pid').write_text('%d\n' % os.getpid())
        p = self.sv('stop', '--apply', '--pin', 'clear')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('not removed: inspect it', p.stderr)
        self.assertEqual((self.vol / 'lock/pid').read_text().strip(), str(os.getpid()))
        self.assertNotIn('TERM', self.log())

    def retool(self, *edits):
        """Change constants of the tool, in the staged copy too."""
        for old, new in edits:
            self.assertIn(old, self.r.text)
            self.r.text = self.r.text.replace(old, new)
        (self.rundir / 'bin/nfs7-serve.sh').write_text(self.r.text)

    def wait_for(self, cond, seconds, why):
        """WHY: the failure message, or a function that gives it then."""
        deadline = time.time() + seconds
        while not cond():
            if time.time() >= deadline:
                self.fail(why() if callable(why) else why)
            time.sleep(0.02)

    def lock_report(self, out=None):
        """What a lock wait that ended can be explained by (batch review 6,
        N6): the action's output, the lock's PID and whether it runs (a
        reused PID is a live holder: the action waits LOCK_S), lock.break, the
        dead-man and the hold markers."""
        def ps(pid):
            p = subprocess.run(['/bin/ps', '-ww', '-o', 'stat=,command=', '-p', pid], text=True, capture_output=True)
            return p.stdout.strip() or 'not running'
        try:
            pid = (self.vol / 'lock/pid').read_text().strip()
        except FileNotFoundError:
            pid = None
        try:
            dm = (self.vol / 'deadman.pid').read_text().strip()
        except FileNotFoundError:
            dm = None
        lines = ['lock: %s' % ('absent' if not (self.vol / 'lock').exists() else 'PID %r: %s' % (pid, ps(pid) if pid else 'no PID')),
                 'lock.break: %s' % (self.vol / 'lock.break').exists(),
                 'dead-man: %s' % ('PID %s: %s' % (dm, ps(dm)) if dm else 'no deadman.pid'),
                 'markers: %s' % sorted(p.name for p in self.r.fake.iterdir() if p.name in ('hold-rm', 'rm-held', 'rm-go', 'held', 'go'))]
        if out is not None:
            lines.append('output:\n%s' % (out.read_text() if out.exists() else '(none)'))
        return '\n'.join(lines)

    def wd_log(self):
        p = self.rundir / 'watchdog.log'
        return p.read_text() if p.exists() else ''

    def stale_lock(self):
        """The lock of an action that died without its EXIT trap, put there
        while no tick holds the lock. Returns its PID, which is gone."""
        gone = subprocess.Popen(['true'])
        gone.wait()
        lock = self.vol / 'lock'
        self.wait_for(lambda: self.try_mkdir(lock), 20, 'the dead-man always held the lock')
        (lock / 'pid').write_text('%d\n' % gone.pid)
        return gone.pid

    def try_mkdir(self, d):
        try:
            d.mkdir()
        except FileExistsError:
            return False
        return True

    def test_two_contenders_on_one_stale_lock_never_both_hold_it(self):
        """Task 4b5 (n65 review, non-blocking 1): stop and a dead-man tick find
        the same dead PID. stop is held right before it removes the lock. If
        the tick can remove it too, it takes its own lock, which stop then
        removes: both act at once. The tick must not get the lock meanwhile."""
        self.init()
        self.start()
        self.wait_for(self.deadman_runs, 10, 'no dead-man')
        pid = self.freeze_deadman()  # stop meets the stale lock first
        gone = self.stale_lock()
        (self.r.fake / 'hold-rm').touch()
        self.arm_tick()
        # Batch review 6, N6: this wait once ended (20 s, a loaded host). stop
        # reaches the held rm unless the stale PID runs again (reused: a live
        # holder, stop waits LOCK_S), lock.break exists, or the host is that
        # slow; the dead-man is stopped with no lock. The report says which.
        self.assertFalse(alive(gone), 'the stale PID %d runs again (reused) before stop: %s' % (gone, self.lock_report()))
        out = self.r.tmp / 'stop.out'
        p = self.r.spawn(out, 'stop', '--run', RUN, '--name', 'w6', '--apply', '--pin', 'clear')
        self.wait_for((self.r.fake / 'rm-held').exists, 20,
                      lambda: 'stop did not remove the stale lock of PID %d\n%s' % (gone, self.lock_report(out)))
        os.kill(pid, signal.SIGCONT)
        deadline = time.time() + 2  # ten polls of the dead-man
        while not (self.r.fake / 'held').exists() and time.time() < deadline:
            time.sleep(0.02)
        ticked = (self.r.fake / 'held').exists()
        if not ticked:
            self.disarm_tick()
        (self.r.fake / 'rm-go').touch()
        if ticked:  # the tick is inside its look now: stop must not act
            self.wait_for(lambda: p.poll() is not None or 'waiting for the lock' in out.read_text(), 30, out.read_text())
            both = p.poll() is not None
            self.let_go()
            self.assertFalse(both, 'stop ran while a tick held the lock: two holders')
        self.assertEqual(p.wait(timeout=60), 0, out.read_text())
        self.assertFalse(ticked, 'the tick removed the lock that stop was removing')
        self.assertEqual(out.read_text().count('stale lock of PID %d removed' % gone), 1, out.read_text())
        self.wait_for(lambda: not self.deadman_runs(), 20, 'the dead-man did not end')
        self.assertFalse((self.vol / 'lock.break').exists(), 'the removal left its own lock')

    def test_the_lock_report_names_a_live_holder(self):
        """Batch review 6, N6: a lock wait that ends says why: a running
        (reused) PID with its command line, lock.break, the action's output."""
        self.init()
        (self.vol / 'lock').mkdir()
        (self.vol / 'lock/pid').write_text('%d\n' % os.getpid())
        (self.vol / 'lock.break').mkdir()
        out = self.r.tmp / 'action.out'
        out.write_text('waiting for the lock\n')
        report = self.lock_report(out)
        self.assertRegex(report, r"lock: PID '%d': \S+ .*python" % os.getpid())
        self.assertIn('lock.break: True', report)
        self.assertIn('dead-man: no deadman.pid', report)
        self.assertIn('output:\nwaiting for the lock', report)
        with self.assertRaises(AssertionError) as e:
            self.wait_for(lambda: False, 0.05, lambda: 'ended\n' + self.lock_report())
        self.assertIn('lock.break: True', str(e.exception))

    def test_a_lock_taken_since_the_look_is_not_removed(self):
        """Task 4b5: the PID is read again inside the removal, so a contender
        that lost the race does not remove the winner's lock."""
        self.init()
        gone = self.stale_lock()
        (self.vol / 'lock/pid').write_text('%d\n' % os.getpid())
        self.r.text = self.r.text.replace('\nmain "$@"\n', '''
parse "$@"
lock_break "$LIVE" || echo live-kept
lock_break "$GONE" || echo other-kept
cat "$VOL/lock/pid"
echo "$GONE" >"$VOL/lock/pid"
lock_break "$GONE" && [ ! -e "$VOL/lock" ] && echo removed
''')
        p = self.sv('stop', '--apply', env={'GONE': str(gone), 'LIVE': str(os.getpid())})
        self.assertEqual(p.stdout, 'live-kept\nother-kept\n%d\nremoved\n' % os.getpid(), p.stderr)
        self.assertFalse((self.vol / 'lock.break').exists())

    def lock_values(self, **override):
        """nfs7-serve.sh's constants (f3's, or OVERRIDE), evaluated by sh:
        LOCK_S, STOP_S, EXIT_S (5 before it had a name), READY_S, GRACE_S."""
        text = (HERE / 'nfs7-serve.sh').read_text()
        start, lock = text.index('\nDEADMAN_S='), text.index('\nheld_s() {')
        block = text[start:lock + 1]
        for k, v in override.items():
            block, n = re.subn(r'\n%s=\S+\n' % k, '\n%s=%s\n' % (k, v), block)
            self.assertEqual(n, 1, k)
        p = subprocess.run(['sh', '-c', block + 'echo $(lock_s) $STOP_S ${EXIT_S:-5} $READY_S $GRACE_S'],
                           text=True, capture_output=True, check=True)
        return [int(x) for x in p.stdout.split()]

    def test_a_later_ready_s_gets_its_own_lock_limit(self):
        """bc5 review round 2, N5: guestgate-f3.sh sets READY_S=100 after
        nfs7-serve.sh's constants; the limit is derived when the lock is taken,
        so it covers that caller's stop --restart (15 + 5 + 2 x 100 s)."""
        text = (HERE / 'nfs7-serve.sh').read_text()
        block = text[text.index('\nDEADMAN_S='):text.index('\nheld_s() {') + 1]
        p = subprocess.run(['sh', '-c', block + 'READY_S=100; lock_s'], text=True, capture_output=True, check=True)
        self.assertGreater(int(p.stdout), 15 + 5 + 2 * 100)

    def test_a_waiter_and_the_dead_man_use_the_holders_limit(self):
        """bc5 review round 2, N5: the holder writes its limit into the lock
        (the gate's is longer than the plain tool's); an action that waits and
        the dead-man's line both use it, not their own."""
        self.init()
        holder = subprocess.Popen(['sleep', '30'])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.kill)
        (self.vol / 'lock').mkdir()
        (self.vol / 'lock/pid').write_text('%d\n' % holder.pid)
        (self.vol / 'lock/limit').write_text('1\n')
        t0 = time.time()
        p = self.sv('start', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('held over 1 s (PID %d)' % holder.pid, p.stderr)
        self.assertLess(time.time() - t0, 20, 'the waiter used its own limit, not the holder\'s')
        self.r.text = self.r.text.replace('\nmain "$@"\n', '\nparse "$@"\nlock_skipped\nt0=$(now); while [ "$(now)" = "$t0" ]; do :; done\nlock_skipped\n')
        p = self.sv('deadman', '--apply')
        self.assertIn('dead-man: lock held over 1 s (PID %d)' % holder.pid, p.stdout, p.stderr)
        # The real holder writes its limit, derived from its own values.
        holder.kill()
        holder.wait()
        shutil.rmtree(self.vol / 'lock')
        self.r.text = self.r.text.replace('\nlock_skipped\nt0=$(now); while [ "$(now)" = "$t0" ]; do :; done\nlock_skipped\n','\nREADY_S=100\nlock_try\ncat "$VOL/lock/limit"\nunlock\n')
        p = self.sv('deadman', '--apply')
        self.assertEqual(p.stdout.split()[-1], str(max(15 + 5 + 200, 2 * 10 + 100) + 10), p.stdout + p.stderr)

    def test_the_lock_outlasts_the_longest_action(self):
        """Batch review 6, N5: an action waits LOCK_S for the lock, and the
        dead-man warns after it. stop --restart whose new lifetime fails holds
        it for STOP_S, the exit status wait, a failed launch and refuse-all
        (about 50 s on f3); a tick's fail path for 2 x GRACE_S + READY_S.
        LOCK_S was 45 s: a waiting action failed although nothing was stuck."""
        for override in ({}, {'READY_S': 30}, {'GRACE_S': 40}, {'STOP_S': 90}):
            with self.subTest(**override):
                lock, stop, exit_s, ready, grace = self.lock_values(**override)
                self.assertGreater(lock, stop + exit_s + 2 * ready, 'stop --restart')
                self.assertGreater(lock, 2 * grace + ready, "a tick's fail path")
        text = (HERE / 'nfs7-serve.sh').read_text()
        self.assertIn('[ "$i" -lt $((EXIT_S * 10)) ]', text, 'the exit status wait is EXIT_S')

    def test_the_dead_man_names_a_left_removal(self):
        """Batch review 6, N5 (smaller): the dead-man's line names
        $VOL/lock.break when a removal that died left it, as the action does."""
        self.init()
        self.r.text = self.r.text.replace('\nmain "$@"\n', '''
parse "$@"
LOCK_S=0
mkdir -p "$VOL/lock" "$VOL/lock.break"
echo 1 >"$VOL/lock/pid"
lock_skipped
lock_skipped
''')
        p = self.sv('deadman', '--apply')
        self.assertIn('lock held over 0 s (PID 1)', p.stdout, p.stderr)
        self.assertIn('lock.break, left by a removal that died', p.stdout)

    def test_a_dead_removal_fails_closed(self):
        """Task 4b5: a removal killed half way leaves lock.break. Nobody
        removes the stale lock then; the action fails and says why."""
        self.retool((LOCK_LINE, '\nLOCK_S=1\n'))
        self.init()
        self.stale_lock()
        (self.vol / 'lock.break').mkdir()
        p = self.sv('start', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('not removed: inspect it', p.stderr)
        self.assertIn('lock.break', p.stderr)
        self.assertTrue((self.vol / 'lock').exists() and (self.vol / 'lock.break').exists())
        self.assertNotIn('serve', self.log())

    def test_a_stuck_lock_is_reported_once_by_the_dead_man(self):
        """Task 4b5 (non-blocking 2): a lock with no PID, or with a reused
        one, makes every tick skip its look. The dead-man says so once per
        holder after LOCK_S, never for a short hold, and acts again as soon as
        the lock is free."""
        self.retool((LOCK_LINE, '\nLOCK_S=2\n'))
        self.init()
        self.start()
        self.wait_for(self.deadman_runs, 10, 'no dead-man')
        self.wait_for(lambda: self.try_mkdir(self.vol / 'lock'), 20, 'the dead-man always held the lock')  # killed before its PID
        (self.vol / 'heartbeat').write_text('0\n')
        time.sleep(0.8)
        self.assertNotIn('dead-man', self.wd_log(), 'a short hold is no stuck lock')
        self.wait_for(lambda: 'lock held' in self.wd_log(), 10, 'no WATCHDOG line for a lock with no PID')
        self.assertIn('(PID none)', self.wd_log())
        time.sleep(2.5)
        self.assertEqual(self.wd_log().count('lock held'), 1, self.wd_log())
        self.assertNotIn('USR1', self.log(), 'the tick acted without the lock')
        (self.vol / 'lock/pid').write_text('%d\n' % os.getpid())  # another holder: said again
        self.wait_for(lambda: '(PID %d)' % os.getpid() in self.wd_log(), 10, 'no WATCHDOG line for a reused PID')
        self.assertEqual(self.wd_log().count('lock held'), 2, self.wd_log())
        shutil.rmtree(self.vol / 'lock')
        self.wait_for(lambda: 'USR1' in self.log(), 10, 'the dead-man did not act once the lock was free')

    def test_every_action_waits_for_the_lock_and_fails_closed(self):
        """Task 4b5 (non-blocking 3 and 5): fail, hold, hung, release and
        cleanup take the volume lock too. Held by a live PID, each fails
        after LOCK_S with nothing signalled, started, released or removed."""
        self.retool((LOCK_LINE, '\nLOCK_S=1\n'))
        self.init()
        self.start()
        (self.vol / 'deadman.stop').write_text('test\n')  # no tick takes the lock below
        self.wait_for(lambda: not self.deadman_runs() and not (self.vol / 'lock').exists(), 10, 'the dead-man did not end')
        os.kill(int((self.vol / 'life-1/server.pid').read_text()), signal.SIGTERM)  # cleanup's own rule: no lifetime
        self.wait_for((self.vol / 'life-1/server.exit').exists, 10, 'the daemon did not end')
        self.assertEqual(self.sv('mark', '--apply', '--passed').returncode, 0)
        before = self.log()
        (self.vol / 'lock').mkdir()
        (self.vol / 'lock/pid').write_text('%d\n' % os.getpid())
        for args in (('fail',), ('hold',), ('hung',), ('release',), ('cleanup', '--pin', 'clear')):
            with self.subTest(args[0]):
                p = self.sv(*args, '--apply')
                self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
                self.assertIn('not removed: inspect it', p.stderr)
        self.assertEqual(self.log(), before)
        self.assertFalse((self.vol / 'released').exists())
        self.assertEqual([d.name for d in self.vol.glob('life-*')], ['life-1'])

    def test_release_against_a_tick_at_the_end_of_the_g8_window(self):
        """Task 4b5 (non-blocking 3): the tick has seen that no release came
        and is about to start refuse-all when release arrives. release waits
        for it: whatever the tick starts is there when release returns, and
        nothing starts after that."""
        self.init()
        self.start()
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'held', '--g8').returncode, 0)
        self.assertTrue(self.hold_tick('g8-deadline.start'), 'no tick in the G8 window')
        time.sleep(2.1)  # the window (2 s here) is over; the held tick took its time before
        self.let_go()
        self.assertTrue(self.hold_tick('g8-deadline.start'), 'no tick at the end of the window')
        out = self.r.tmp / 'release.out'
        p = self.r.spawn(out, 'release', '--run', RUN, '--name', 'w6', '--apply')
        self.wait_for(lambda: p.poll() is not None or 'waiting for the lock' in out.read_text(), 30, 'release hangs')
        early = p.poll() is not None
        self.let_go()
        self.assertEqual(p.wait(timeout=60), 0, out.read_text())
        lives = sorted(d.name for d in self.vol.glob('life-*'))
        self.wait_for(lambda: not self.deadman_runs(), 20, 'the dead-man did not end')
        self.assertFalse(early, 'release did not wait for the tick')
        self.assertEqual(sorted(d.name for d in self.vol.glob('life-*')), lives, 'a lifetime started after the release')

    def test_a_dead_man_without_its_volume_ends(self):
        """Task 4b5 (non-blocking 5): with its volume gone no tick can take
        the lock or see deadman.stop, so the dead-man looped for good."""
        self.init()
        self.start()
        self.wait_for(self.deadman_runs, 10, 'no dead-man')
        pid = self.freeze_deadman()
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'clear').returncode, 0)
        self.vol.rename(self.r.tmp / 'gone')
        os.kill(pid, signal.SIGCONT)
        self.wait_for(lambda: ended(pid), 5, 'the dead-man lives on without its volume')
        self.assertIn('dead-man: no volume', self.wd_log())

    def test_start_right_after_a_clean_stop_keeps_a_dead_man(self):
        """W6's stop_clean then life: whether the told-to-end dead-man has
        ended or not, the new lifetime has one that ticks."""
        self.init()
        self.start()
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'clear').returncode, 0)
        self.start()
        self.assertTrue(self.hold_tick(), 'no dead-man after start')
        self.let_go()

    def test_deadman_g8_window_starts_refuse_all_without_release(self):
        self.init()
        self.start()
        p = self.sv('stop', '--apply', '--pin', 'held', '--g8')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        deadline = time.time() + 10
        while 'refuse-all' not in self.log() and time.time() < deadline:
            self.sv('heartbeat', '--apply')
            time.sleep(0.3)
        self.assertIn('refuse-all', self.log())

    def test_cleanup_only_passed_and_unpinned(self):
        self.init()
        p = self.sv('cleanup', '--apply', '--pin', 'held')
        self.assertEqual(p.returncode, 3)
        p = self.sv('cleanup', '--apply', '--pin', 'clear')
        self.assertEqual(p.returncode, 2)
        self.assertIn('not a passed volume', p.stderr)
        self.sv('mark', '--apply', '--failed')
        self.sv('mark', '--apply', '--passed')
        self.assertEqual(self.sv('cleanup', '--apply', '--pin', 'clear').returncode, 2)
        (self.vol / 'FAILED').unlink()
        p = self.sv('cleanup', '--apply', '--pin', 'clear')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertFalse(self.vol.exists())

    def test_a_plain_stop_of_a_removed_volume_has_nothing_to_stop(self):
        """bc5 review round 3, N1: a W9 after a W9 that removed the volumes
        could never pass: stop failed writing deadman.stop into the removed
        volume. A plain stop finds nothing to stop; a stop that would start
        a server after it (--restart and the others) still fails."""
        self.init()
        self.sv('mark', '--apply', '--passed')
        self.assertEqual(self.sv('cleanup', '--apply', '--pin', 'clear').returncode, 0)
        self.assertFalse(self.vol.exists())
        p = self.sv('stop', '--apply', '--pin', 'clear')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('no %s: nothing to stop' % self.vol, p.stdout)
        self.assertFalse(self.vol.exists(), 'stop made the volume again')
        self.assertNotEqual(self.sv('stop', '--apply', '--pin', 'held', '--restart').returncode, 0)

    def test_status_reports_rss_and_swap(self):
        """Plan section 2, phase C: status gives the daemon's RSS (KiB) and
        f3's swap in use (KiB); '-' when it cannot be read."""
        self.init()
        self.start()
        out = self.sv('status').stdout
        self.assertRegex(out, r'\nRSS [1-9][0-9]*\n')
        self.assertIn('\nSWAP 0\n', out)
        (self.r.fake / 'swap-used').write_text(fx.FAULT_ANSWERS['swapinfo used (2048 KiB)'])
        self.assertIn('\nSWAP 2048\n', self.sv('status').stdout)
        (self.r.fake / 'swapinfo-fails').touch()
        self.assertIn('\nSWAP -\n', self.sv('status').stdout)
        self.sv('stop', '--apply', '--pin', 'clear')
        self.assertIn('\nRSS -\n', self.sv('status').stdout)

    def test_g8_needs_the_dead_man(self):
        self.init()
        self.start()
        (self.vol / 'deadman.stop').write_text('x\n')
        deadline = time.time() + 5
        while self.deadman_runs() and time.time() < deadline:
            time.sleep(0.1)
        p = self.sv('stop', '--apply', '--pin', 'held', '--g8')
        self.assertEqual(p.returncode, 2, p.stdout)
        self.assertIn('dead-man', p.stderr)
        self.assertNotIn('TERM', self.log())

    def test_start_clears_an_old_g8_window_and_release(self):
        """W6.5's release must not leave a later G8 stop without refuse-all."""
        self.init()
        self.start()
        self.assertEqual(self.sv('stop', '--apply', '--pin', 'held', '--g8').returncode, 0)
        self.assertEqual(self.sv('release', '--apply').returncode, 0)
        self.start()
        self.assertFalse((self.vol / 'released').exists())
        self.assertFalse((self.vol / 'g8-deadline.start').exists())
        self.assertFalse((self.vol / 'deadman.stop').exists())

    def test_deadman_fail_then_hung_without_answer(self):
        """The dead-man's fail takes the same path as the watchdog's: no
        nfs-status answer within the grace after SIGUSR1 means hung."""
        self.init()
        self.start()
        (self.r.fake / 'status-mute').touch()
        (self.vol / 'heartbeat').write_text('0\n')
        deadline = time.time() + 15
        while 'refuse-all' not in self.log() and time.time() < deadline:
            time.sleep(0.2)
        self.assertRegex(self.log(), r'USR1 \d+\n(.*\n)*QUIT \d+\n(.*\n)*serve \d+ refuse-all')
        self.assertIn('dead-man: no nfs-status answer', (self.rundir / 'watchdog.log').read_text())

    def test_pin_marker(self):
        p = self.r.run('pin', '--run', RUN, '--set', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        marker = self.r.root / 'var/tmp/hfs-nfs7-PINNED'
        self.assertTrue(marker.read_text().startswith('PINNED run %s' % RUN))
        p = self.r.run('pin', '--run', 'nfs7-20261218-r2', '--clear', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertEqual(self.r.run('pin', '--run', RUN, '--clear', '--apply').returncode, 0)
        self.assertFalse(marker.exists())


# --- nfs7-client.sh ----------------------------------------------------------------------

CLIENT_FAKES = {
    'nft': LOG + 'test -f "$FAKE/table" || exit 1; sed "s/@DROPS@/$(cat "$FAKE/drops")/" "$FAKE/nft-out"',
    'nsenter': LOG + 'while [ "$1" != -- ]; do shift; done; shift; exec "$@"',
    # --foreground is the tools' own ps (review vk5, A2): that one has its real limit.
    'timeout': 'case $1 in --foreground | -k) exec /usr/bin/timeout "$@" ;; esac; shift; exec "$@"',
    'mount': LOG + 'for a; do last=$a; done; sed "s#@MNT@#$last#" "$FAKE/mountinfo-pin" >> "$FAKE/holder-mountinfo"',
    'umount': LOG + 'test -f "$FAKE/umount-fails" && exit 32; sed -i "\\# $1 #d" "$FAKE/holder-mountinfo"',
    'python3': LOG,
}


class Client(unittest.TestCase):
    def setUp(self):
        self.r = Rig(self, 'nfs7-client.sh', CLIENT_FAKES, base='/var/tmp')
        (self.r.fake / 'mountinfo-pin').write_text(fx.NOT_RECORDED['mountinfo pin'])
        (self.r.fake / 'nft-out').write_text(fx.NOT_RECORDED['nft out chain (C)'])
        (self.r.fake / 'table').touch()  # W5c loaded it
        self.rundir = self.r.root / ('var/tmp/hfs-nfs7-%s' % RUN)
        (self.rundir / 'bin').mkdir(parents=True)
        self.rundir.chmod(0o700)
        (self.rundir / 'bin/nfs7-client.py').write_text((HERE / 'nfs7-client.py').read_text())
        # A holder like the real one: its own session, parent gone (reaped by init).
        spawn = subprocess.run([sys.executable, '-c', 'import os, sys, time\nif os.fork(): sys.exit(0)\nos.setsid()\n'
                                'print(os.getpid(), flush=True)\nos.close(1)\nos.close(2)\ntime.sleep(300)'], capture_output=True, text=True, timeout=10)
        self.holder_pid = int(spawn.stdout)
        self.addCleanup(self.kill_holder)
        proc = self.r.root / 'proc'
        (proc / 'self/ns').mkdir(parents=True)
        os.symlink('mnt:[1]', proc / 'self/ns/mnt')
        hp = proc / str(self.holder_pid)
        (hp / 'ns').mkdir(parents=True)
        os.symlink('mnt:[2]', hp / 'ns/mnt')
        (hp / 'cmdline').write_bytes(b'systemd-inhibit\0--who=hfs-nfs7\0sleep\0infinity\0')
        (self.r.fake / 'holder-mountinfo').write_text(MOUNTINFO_ROOT)
        os.symlink(self.r.fake / 'holder-mountinfo', hp / 'mountinfo')
        (self.rundir / 'holder.pid').write_text('%d\n' % self.holder_pid)

    def kill_holder(self):
        if alive(self.holder_pid):
            os.kill(self.holder_pid, 15)

    def cl(self, *args):
        return self.r.run(args[0], '--run', RUN, *args[1:])

    def test_mount_options_per_profile(self):
        for mnt, profile, want in (('a', 'p1', 'hard,timeo=600,retrans=2 '), ('b', 'p2', 'retrans=2,actimeo=1,lookupcache=positive,nosharecache '),
                                   ('a', 'p3', 'retrans=2,noac ')):
            with self.subTest(mnt=mnt, profile=profile):
                p = self.cl('mount', '--mnt', mnt, '--profile', profile, '--apply')
                self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
                self.assertIn(want, [c for c in p.calls if c.startswith('mount ')][0] + ' ')
                self.assertEqual(self.cl('umount', '--mnt', mnt, '--apply').returncode, 0)

    def test_dry_run_mounts_nothing(self):
        p = self.cl('mount', '--mnt', 'a')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('+ in_ns timeout 60 mount -t nfs -o vers=3', p.stdout)
        self.assertFalse([c for c in p.calls if c.startswith('mount ')])

    def test_failed_umount_is_kept_pinned_and_ns_down_refused(self):
        self.assertEqual(self.cl('mount', '--mnt', 'a', '--apply').returncode, 0)
        (self.r.fake / 'umount-fails').touch()
        p = self.cl('umount', '--mnt', 'a', '--apply')
        self.assertEqual(p.returncode, 3)
        self.assertIn('never forced or lazy', p.stderr)
        self.assertEqual([c for c in p.calls if c.startswith('umount')], ['umount %s/mnt-a' % self.rundir])
        p = self.cl('ns-down', '--apply')
        self.assertEqual(p.returncode, 3)
        self.assertIn('PINNED', p.stderr)
        self.assertTrue(alive(self.holder_pid), 'the holder must stay')

    def test_ns_down_after_normal_umount(self):
        self.cl('mount', '--mnt', 'a', '--apply')
        self.assertEqual(self.cl('umount', '--mnt', 'a', '--apply').returncode, 0)
        p = self.cl('ns-down', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertFalse(alive(self.holder_pid))
        self.assertFalse((self.rundir / 'holder.pid').exists())

    def test_ns_up_checks_the_staged_script(self):
        p = self.cl('ns-up', '--apply')
        self.assertEqual(p.returncode, 2)
        p = self.cl('ns-up', '--apply', '--py-sha', '0' * 64)
        self.assertEqual(p.returncode, 1)
        self.assertIn('does not match --py-sha', p.stderr)
        p = self.cl('ns-up', '--apply', '--py-sha', sha(self.rundir / 'bin/nfs7-client.py'))
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('already holds the namespace', p.stdout)

    def test_refusal_probe_must_fail(self):
        p = self.cl('refusal-probe', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('must be refused', p.stderr)
        self.assertIn('noresvport', '\n'.join(p.calls))

    def refused_probe(self, counted):
        """The probe with a mount that fails; COUNTED: W5c's out chain counts it."""
        count = 'cp "$FAKE/drops-probed" "$FAKE/drops"; ' if counted else ''
        (self.r.bin / 'mount').write_text('#!/bin/sh\n' + LOG + count + 'exit 32\n')
        return self.cl('refusal-probe', '--apply')

    def test_refusal_probe_needs_a_counted_drop(self):
        """r7 review B2: W5c's table drops the probe on Rocky, so the proof
        is Rocky's own counter; a mount that fails otherwise proves nothing."""
        p = self.refused_probe(counted=True)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('PASS refusal-probe (mount refused, out drops 0 -> 1)', p.stdout)
        p = self.refused_probe(counted=False)
        self.assertEqual(p.returncode, 1)
        self.assertIn('did not rise (1 -> 1)', p.stderr)

    def test_refusal_probe_needs_the_table(self):
        (self.r.fake / 'table').unlink()
        p = self.refused_probe(counted=True)
        self.assertEqual(p.returncode, 1)
        self.assertIn("W5c's table is not loaded", p.stderr)
        self.assertFalse([c for c in p.calls if c.startswith('mount ')])

    def test_workload_runs_in_the_namespace(self):
        p = self.cl('workload', '--mnt', 'a', '--other', 'b', '--apply', '--', 'put', '--size', '4096')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('nsenter --target %d --mount -- python3 %s/bin/nfs7-client.py put --dir %s/mnt-a --other %s/mnt-b --size 4096'
                      % (self.holder_pid, self.rundir, self.rundir, self.rundir), p.calls)

    def test_refusal_probe_dry_run_claims_nothing(self):
        p = self.cl('refusal-probe')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertNotIn('PASS', p.stdout)
        self.assertFalse([c for c in p.calls if c.startswith('mount ')])

    def test_holder_in_this_shells_namespace_is_refused(self):
        """Section 5.1: a holder that shares this shell's mount namespace
        would put the hard mount in Rocky's main namespace."""
        ns = self.r.root / 'proc' / str(self.holder_pid) / 'ns/mnt'
        ns.unlink()
        os.symlink('mnt:[1]', ns)
        p = self.cl('mount', '--mnt', 'a', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertFalse([c for c in p.calls if c.startswith('mount ')])

    def test_second_mount_on_the_same_point_is_refused(self):
        self.assertEqual(self.cl('mount', '--mnt', 'a', '--apply').returncode, 0)
        p = self.cl('mount', '--mnt', 'a', '--apply')
        self.assertEqual(p.returncode, 2)
        self.assertIn('already mounted', p.stderr)
        self.assertEqual(len([c for c in p.calls if c.startswith('mount ')]), 0)

    def test_no_holder_refuses(self):
        (self.rundir / 'holder.pid').write_text('999999\n')
        self.assertEqual(self.cl('mount', '--mnt', 'a', '--apply').returncode, 1)


# --- every dry run on every journal state ------------------------------------------
#
# Plan section 4: without --apply a tool prints its changes and runs only
# read-only checks. For each tool the real apply sequence runs first, and the
# world (the root tree and the fakes' state) is kept after each action; the
# journal it wrote is cut after every line (an apply cut short leaves such a
# prefix). On every (world, journal prefix) every action then runs without
# --apply: the tree must not change, no signal or daemon may start, the
# holder must live on, and every faked command it called must be a read.

READ_ONLY_CALLS = [
    r'vm list', r'vm switch list', r'ifconfig \S+', r'sysrc -f \S+ (-n \S+|-a)', r'sha256 -q \S+',
    r'sysctl( -n)? [a-z_.]+', r'pfctl( -a \S+)? -s \S+', r'rpm -q .*', r'dnf .*--assumeno.*',
    r'dnf history (info|list).*', r'needs-restarting -r', r'systemctl (is-active|is-enabled|show|status) .*',
    r'ss -Hlntu .*', r'jls( -j \S+)? (path|jid|name)', r'netstat -j \S+ -an -p tcp', r'jexec \S+ \S+/bin/homelabfs nfs-status --config \S+',
    r'ip (-o link show|-o -4 addr show dev \S+|-br .*|route get \S+|route show default)', r'nmcli -t( -f [A-Z,]+)? connection show',
    r'nft (list table inet hfsnfs7|-a list chains|list chain inet hfsnfs7 out|-c -f -)',
    # alive's two questions (review vk5, Z1): it asks ps without asking `kill -0` first.
    r'ps -ww -p \d+ -o command=', r'ps -ww -o pid= -o command= -p \d+(,\d+)+', r'timeout --foreground \d+ /bin/sh -c .* ps \S+ .*', r'timeout -k 2 \d+ ps .*',
]


def tree(*dirs):
    out = {}
    for d in dirs:
        for p in sorted(d.rglob('*')):
            if p.name == 'calls' and p.parent.name == 'fake':
                continue
            if p.is_symlink():
                out[str(p)] = ('l', os.readlink(p))
            elif p.is_dir():
                out[str(p)] = ('d', p.lstat().st_mode)
            else:
                out[str(p)] = ('f', p.lstat().st_mode, p.read_bytes())
    return out


# Task bc5: actions that only read (no --apply form) keep their own last line.
READ_ONLY_ACTIONS = ('status', 'mountstats', 'pin-check', 'lan-check', 'boot-check', 'undo-check', 'verify')


def dry_end(args, p):
    """What is wrong with the end of a dry run P of ARGS (task bc5): one that
    passed ends with its own line, never with the PASS line of an apply; one
    that failed ends with neither. nfs7-rocky.sh too since task pc5 (bc5
    deferred it to keep r5's recorded pin-check, which pc5 drops anyway)."""
    if '--apply' in args or args[0] in READ_ONLY_ACTIONS:
        return []
    lines = p.stdout.rstrip('\n').splitlines() or ['']
    want = W.DRY_END % args[0]
    if p.returncode == 0 and lines[-1] != want:
        return ['passed, but its last line is %r, not %r' % (lines[-1], want)]
    if p.returncode != 0 and (lines[-1].startswith('PASS ') or want in lines):
        return ['failed (rc %d), but ends %r' % (p.returncode, lines[-1])]
    return []


class DryRunSweep(unittest.TestCase):
    def sweep(self, fixture, journal, applies, actions, check=None):
        """fixture: a set-up test case whose .r is the tool's Rig; journal:
        the journal's path in the root; applies: (hook, args) pairs run with
        --apply in order; actions: the argument lists run without it."""
        r = fixture.r
        stash = Path(tempfile.mkdtemp(prefix='nfs7-stash-', dir=r.tmp))
        jpath = r.root / journal

        def save(n):
            for d in ('root', 'fake'):
                shutil.copytree(r.tmp / d, stash / str(n) / d, symlinks=True)

        def load(n):
            for d in ('root', 'fake'):
                shutil.rmtree(r.tmp / d)
                shutil.copytree(stash / str(n) / d, r.tmp / d, symlinks=True)

        lines = lambda: jpath.read_text().splitlines() if jpath.exists() else []
        save(0)
        states, seen = [(0, None)], []
        for n, (hook, args) in enumerate(applies, 1):
            before = lines()
            if hook:
                hook()
            r.run(*(list(args) + ['--apply']))
            after = lines()
            save(n)
            states += [(n, after[:m]) for m in range(len(before) + 1, len(after) + 1)] or [(n, after)]
            seen += after[len(before):]
        self.assertTrue(seen, 'the apply sequence journaled nothing')
        bad = []
        for n, journal_lines in states:
            load(n)
            if journal_lines is not None:
                jpath.write_text(''.join(l + '\n' for l in journal_lines))
            for args in actions:
                t0 = tree(r.root, r.fake)
                p = r.run(*args)
                where = '%s [world %d, %d journal lines]' % (' '.join(args), n, len(journal_lines or []))
                if tree(r.root, r.fake) != t0:
                    bad.append('%s: changed %s' % (where, sorted(set(tree(r.root, r.fake).items()) ^ set(t0.items()))[:2]))
                for c in p.calls:
                    if not any(re.fullmatch(x, c) for x in READ_ONLY_CALLS):
                        bad.append('%s: called %s' % (where, c))
                if check:
                    bad += ['%s: %s' % (where, m) for m in check()]
                bad += ['%s: %s' % (where, m) for m in dry_end(args, p)]
        self.assertEqual(bad, [])

    def fixture(self, cls):
        f = cls('run')
        f.run = lambda: None
        f.setUp()
        self.addCleanup(f.doCleanups)
        return f

    def test_the_checks_see_an_apply(self):
        f = self.fixture(Net)
        t0 = tree(f.r.root, f.r.fake)
        p = f.r.run('switch-apply', '--run', RUN, '--apply')
        self.assertNotEqual(tree(f.r.root, f.r.fake), t0)
        self.assertTrue([c for c in p.calls if not any(re.fullmatch(x, c) for x in READ_ONLY_CALLS)])

    def test_net(self):
        f = self.fixture(Net)
        conf = sha(f.conf)
        self.sweep(f, 'var/tmp/hfs-nfs7-keep/%s/net.journal' % RUN,
                   [(None, ('switch-apply', '--run', RUN)), (None, ('nic-apply', '--run', RUN, '--conf-sha', conf)),
                    (None, ('rollback', '--run', RUN, '--pin-clear'))],
                   [[a, '--run', RUN] + x for a, x in (
                       ('dry-run', ['--expect-slot', '5:1']), ('switch-apply', []), ('nic-apply', ['--conf-sha', conf]),
                       # bc5 review round 1, N3: the rollback with --conf-sha
                       # too (its refusals: Net.test_a_refused_rollback_...).
                       ('rollback', ['--pin-clear']), ('rollback', ['--pin-clear', '--conf-sha', conf]),
                       ('rollback', []), ('status', []),
                       ('undo-check', ['--pin-clear', '--expect-slot', '5:1', '--conf-sha', conf]))])

    def test_rocky(self):
        f = self.fixture(Rocky)
        pin = lambda: f.proc(4711, MOUNTINFO_ROOT + MOUNTINFO_PIN)
        unpin = lambda: (f.r.root / 'proc/4711/mountinfo').unlink()
        self.sweep(f, 'var/tmp/hfs-nfs7-keep/%s/rocky.journal' % RUN,
                   [(None, ('prep-packages', '--run', RUN)), (None, ('prep-net', '--run', RUN)),
                    (pin, ('pin-check', '--run', RUN)), (unpin, ('pin-check', '--run', RUN)),
                    (None, ('rollback', '--run', RUN, '--packages'))],
                   [[a, '--run', RUN] + x for a, x in (
                       ('dry-run', []), ('prep-packages', []), ('prep-net', []), ('rollback', []),
                       ('rollback', ['--packages']), ('status', []), ('pin-check', []))])

    def test_rocky_dry_run_end(self):
        """Task pc5 (bc5 deferred it): nfs7-rocky.sh ended a dry run with its
        apply's PASS line; now with its own dry-run line."""
        f = self.fixture(Rocky)
        bad = []
        for args in (['dry-run'], ['prep-packages'], ['prep-net'], ['rollback'], ['rollback', '--packages']):
            p = f.r.run(args[0], '--run', RUN, *args[1:])
            bad += ['%s: %s' % (args, m) for m in dry_end(args, p)]
        self.assertEqual(bad, [])

    def test_serve(self):
        f = self.fixture(Serve)
        f.r.text = f.r.text.replace('\nDEADMAN_S=120\n', '\nDEADMAN_S=600\n').replace('\nG8_S=2\n', '\nG8_S=600\n')
        (f.rundir / 'bin/nfs7-serve.sh').write_text('exec sleep 300\n')  # a dead-man that only lives
        b = sha(f.binary)
        sv = lambda *a: (None, (a[0], '--run', RUN, '--name', 'w6') + a[1:])
        actions = [['volume-init', '--bin-sha', b], ['start'], ['start', '--refuse-all'], ['fail'], ['hold'], ['hung'],
                   ['stop', '--pin', 'clear'], ['stop', '--pin', 'held'], ['stop', '--pin', 'held', '--then-refuse-all'],
                   ['stop', '--pin', 'held', '--restart'], ['stop', '--pin', 'held', '--g8'], ['release'], ['heartbeat'],
                   ['status'], ['mark', '--passed'], ['mark', '--failed'], ['cleanup', '--pin', 'clear'], ['deadman']]
        self.sweep(f, 'var/tmp/hfs-nfs7-%s/serve.journal' % RUN,
                   [sv('volume-init', '--bin-sha', b), sv('start'), sv('hold'), sv('fail'),
                    sv('stop', '--pin', 'held', '--restart'), sv('stop', '--pin', 'held', '--g8'), sv('release'),
                    sv('start'), sv('hung'), sv('stop', '--pin', 'clear'), sv('mark', '--passed'),
                    (None, ('pin', '--run', RUN, '--set')), (None, ('pin', '--run', RUN, '--clear')),
                    sv('cleanup', '--pin', 'clear')],
                   [[a[0], '--run', RUN, '--name', 'w6'] + a[1:] for a in actions] +
                   [['pin', '--run', RUN, '--set'], ['pin', '--run', RUN, '--clear']])

    def test_client(self):
        f = self.fixture(Client)
        py = sha(f.rundir / 'bin/nfs7-client.py')
        cl = lambda *a: (None, (a[0], '--run', RUN) + a[1:])
        holder = lambda: [] if alive(f.holder_pid) == self.holder_was else ['the holder changed']

        actions = [['ns-up', '--py-sha', py], ['mount', '--mnt', 'a', '--profile', 'p1'], ['mount', '--mnt', 'b', '--profile', 'p2'],
                   ['refusal-probe'], ['workload', '--mnt', 'a', '--', 'put', '--size', '1'], ['umount', '--mnt', 'a'],
                   ['mountstats'], ['ns-down'], ['status']]
        self.holder_was = True
        orig = f.r.run

        def run(*a, **kw):
            self.holder_was = alive(f.holder_pid)
            return orig(*a, **kw)
        f.r.run = run
        self.sweep(f, 'var/tmp/hfs-nfs7-%s/client.journal' % RUN,
                   [cl('ns-up', '--py-sha', py), cl('mount', '--mnt', 'a'), cl('mount', '--mnt', 'b', '--profile', 'p2'),
                    cl('workload', '--mnt', 'a', '--', 'put', '--size', '1'), cl('umount', '--mnt', 'a'),
                    cl('umount', '--mnt', 'b'), cl('ns-down')],
                   [[a[0], '--run', RUN] + a[1:] for a in actions], check=holder)


if __name__ == '__main__':
    unittest.main()
