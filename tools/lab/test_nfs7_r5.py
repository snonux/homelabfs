"""Window r5's STOP after W5b (B6) and fill r6's start.

Window r5 (docs/lab/results/20261218-nfs7-r5/) passed W1-W5, then stopped
after W5b: NetworkManager made its DHCP default profile "Wired connection 1"
on the new private card enp0s5f1, NetworkManager-wait-online failed after
60 s and wg0 came up about 62 s late. The card, the switch, volume w6, f3's
run directory and the keep entries are still there. Covered, on fake hosts
built from r5's recorded end state (nfs7_fixtures: f3_r5_end, rocky_r5_end;
r6_start after undo-w3):

- nfs7-rocky.sh nm-private: the drop-in names the private card's MAC only
  (never no-auto-default=*), NM's default profile on the card is removed as a
  journaled step with a dry run first, the LAN profile is untouched, and the
  rollback keeps the drop-in while lan-unpin removes it once the card is gone.
- nfs7-rocky.sh boot-check (W5b): r5's boot fails it on all three counts.
- W0 on r5's end state stops (card, switch, network1, r5's unfinished W3,
  NM profile, wait-online); `undo-w3 --from r5` is the plan's way out: its
  dry run is read-only, its apply calls only r5's tools; then W0 accepts r5's
  run directory (volume w6) and keep entries; anything else stops, and each
  W5b-W9 assumption W0 checks stops on its fault.
- W3's tool refuses on r5's end state; every step's dry run from r6's start.
"""
from pathlib import Path
import json
import re
import shutil
import subprocess
import unittest

import nfs7_fixtures as fx
import test_nfs7_keep as K
import test_nfs7_stepdry as SD
import test_nfs7_tools as T
import test_nfs7_window as W

R5, R3, R6 = fx.R5, fx.R3, 'nfs7-20261218-r6'
REPO = W.HERE.parent.parent
NMCONF = 'etc/NetworkManager/conf.d/90-hfs-nfs7-private.conf'
NR = fx.NOT_RECORDED
# The r5 STOP and the r6 start, as W0 judges them.
R5_STOPS = [
    'rocky.conf has network1 keys',
    '172.31.254.0/24 already in f3 switch list',
    'f3 keep: %s: net.journal unfinished: nic-apply not undone' % R5,
    'Rocky: the private card (MAC %s) is present as %s' % (fx.NIC_MAC, fx.NIC_IF),
    'run nfs7-window.sh undo-w3 --from that run first',
    'Rocky: NetworkManager connection(s) on the private card: Wired connection 1',
    'Rocky: NetworkManager-wait-online.service is failed (result exit-code)',
]

ROCKY_B6_FAKES = dict(T.ROCKY_FAKES)
ROCKY_B6_FAKES['nmcli'] = T.LOG + '''case "$*" in
"-t -f NAME connection show") cut -d: -f4- "$FAKE/conns-full" ;;
"-t -f UUID,DEVICE,FILENAME,NAME connection show") cat "$FAKE/conns-full" ;;
"connection delete "*) grep -v "^$3:" "$FAKE/conns-full" > "$FAKE/left"; mv "$FAKE/left" "$FAKE/conns-full" ;;
esac'''
# The card's IPv4 addresses (boot-check, review round 1 item 2): none unless a test writes one.
ROCKY_B6_FAKES['ip'] = T.ROCKY_FAKES['ip'].replace('*) : ;;', '"-o -4 addr show dev "*) cat "$FAKE/ip-addr4" 2>/dev/null ;;\n*) : ;;', 1)
assert ROCKY_B6_FAKES['ip'] != T.ROCKY_FAKES['ip']
ROCKY_B6_FAKES['systemctl'] = T.LOG + '''case "$1" in
show) if [ -f "$FAKE/units-first" ]; then cat "$FAKE/units-first"; rm "$FAKE/units-first"; else cat "$FAKE/units"; fi ;;
*) cat "$FAKE/systemctl" ;;
esac'''


def card_rows(text):
    """The profiles a `UUID,DEVICE,FILENAME,NAME` listing has on the card."""
    return [l for l in text.splitlines() if l.split(':')[1:2] == [fx.NIC_IF]]


def lan_rows(text):
    return [l for l in text.splitlines() if l.split(':')[0] == fx.lan()['uuid']]


class RockyB6(unittest.TestCase):
    """nfs7-rocky.sh on Rocky as window r5 left it."""

    def setUp(self):
        self.r = T.Rig(self, 'nfs7-rocky.sh', ROCKY_B6_FAKES)
        T.rocky_host(self.r)
        T.Rocky.proc(self, 1, T.MOUNTINFO_ROOT)
        self.state('r5 end')
        self.keep = self.r.root / 'var/tmp/hfs-nfs7-keep' / R6

    def state(self, which, units=None):
        f = self.r.fake
        (f / 'ip-link').write_text(NR['ip -o link show (%s)' % which])
        (f / 'conns-full').write_text(fx.nm_connections(which))
        (f / 'units').write_text(units or NR['systemctl show boot (r5 end)'])

    def rk(self, *args):
        return self.r.run(args[0], '--run', R6, *args[1:])

    def conns(self):
        return (self.r.fake / 'conns-full').read_text()

    def changes(self, p):
        return [c for c in p.calls if not any(re.fullmatch(x, c) for x in T.READ_ONLY_CALLS)]

    def test_dry_run_prints_both_and_changes_nothing(self):
        t0 = T.tree(self.r.root, self.r.fake)
        p = self.rk('nm-private')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        uuid = card_rows(self.conns())[0].split(':')[0]
        self.assertIn('+ install -m 0644 /%s' % NMCONF, p.stdout.replace(str(self.r.root), ''))
        self.assertIn('no-auto-default+=mac:%s' % fx.NIC_MAC, p.stdout)
        self.assertIn(' '.join(['+', 'nmcli', 'connection', 'delete', uuid]), p.stdout)
        self.assertEqual(self.changes(p), [])
        self.assertEqual(T.tree(self.r.root, self.r.fake), t0)

    def test_apply_writes_the_card_only_drop_in_and_removes_the_default_profile(self):
        lan = lan_rows(self.conns())
        uuid = card_rows(self.conns())[0].split(':')[0]
        p = self.rk('nm-private', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        text = (self.r.root / NMCONF).read_text().splitlines()
        settings = [l for l in text if not l.startswith('#')]
        self.assertEqual(settings, ['[main]', 'no-auto-default+=mac:%s' % fx.NIC_MAC])
        self.assertFalse([l for l in text if '*' in l], 'never a global no-auto-default=*')
        self.assertEqual(oct((self.r.root / NMCONF).stat().st_mode & 0o777), '0o644')
        self.assertEqual(card_rows(self.conns()), [])
        self.assertEqual(lan_rows(self.conns()), lan, "Rocky's LAN profile must stay as it is")
        self.assertEqual(self.changes(p), [' '.join(['nmcli', 'connection', 'delete', uuid])])
        self.assertFalse([c for c in p.calls if fx.lan()['uuid'] in c or 'modify' in c])
        journal = [l.split(' ', 1)[1] for l in (self.keep / 'rocky.journal').read_text().splitlines()]
        self.assertEqual(journal, ['intent nm-conf', 'result nm-conf rc=0', 'intent nm-auto-del uuid=' + uuid,
                                   'result nm-auto-del rc=0'])
        self.assertEqual((self.keep / '90-hfs-nfs7-private.conf').read_text(), (self.r.root / NMCONF).read_text())
        again = self.rk('nm-private', '--apply')
        self.assertEqual(again.returncode, 0, again.stdout)
        self.assertIn('already in place', again.stdout)
        self.assertEqual(self.changes(again), [])

    def test_refuses_a_profile_on_the_card_it_did_not_find_in_run(self):
        """A profile on the card stored in /etc (made by someone) is not NM's default."""
        (self.r.fake / 'conns-full').write_text(fx.FAULTS['nm: the card profile stored in /etc'](self.conns()))
        p = self.rk('nm-private', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn("is not NetworkManager's default profile; left as it is", p.stderr)
        self.assertFalse([c for c in p.calls if 'delete' in c])

    def test_refuses_a_foreign_drop_in(self):
        self.r.path(NMCONF).write_text('[main]\n')
        p = self.rk('nm-private', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('exists with other content', p.stderr)
        self.assertFalse([c for c in p.calls if 'delete' in c])

    def test_without_the_card_only_the_drop_in(self):
        self.state('W0')
        p = self.rk('nm-private', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn('no NetworkManager profile to remove', p.stdout)
        self.assertTrue((self.r.root / NMCONF).exists())
        self.assertEqual(self.changes(p), [])

    def test_rollback_keeps_the_drop_in_and_lan_unpin_removes_it_once_the_card_is_gone(self):
        self.assertEqual(self.rk('nm-private', '--apply').returncode, 0)
        p = self.rk('rollback', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('stays with the NIC (plan section 9)', p.stdout)
        self.assertIn('nm-auto-del: no undo', p.stdout)
        self.assertTrue((self.r.root / NMCONF).exists())
        p = self.rk('lan-unpin', '--apply')
        self.assertEqual(p.returncode, 2, 'refused while the card is there')
        self.assertTrue((self.r.root / NMCONF).exists())
        self.state('W0')
        p = self.rk('lan-unpin', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertFalse((self.r.root / NMCONF).exists())
        self.assertIn('intent nm-unconf', (self.keep / 'rocky.journal').read_text())

    def test_boot_check_fails_on_r5s_boot(self):
        p = self.rk('boot-check')
        self.assertEqual(p.returncode, 1, p.stdout)
        out = p.stdout
        self.assertIn('NetworkManager connection on the private card %s: Wired connection 1' % fx.NIC_IF, out)
        self.assertIn('NetworkManager-wait-online.service failed, result exit-code', out)
        self.assertIn('wg-quick@wg0.service active, active since 71000000 us after boot (45 s or more is late)', out)
        self.assertEqual(self.changes(p), [])

    def test_boot_check_passes_after_nm_private_and_a_clean_boot(self):
        self.assertEqual(self.rk('nm-private', '--apply').returncode, 0)
        self.state('r5 end', NR['systemctl show boot (ok)'])
        (self.r.fake / 'conns-full').write_text(''.join(l + '\n' for l in self.conns().splitlines()
                                                        if l not in card_rows(self.conns())))
        (self.r.fake / 'units-first').write_text(NR['systemctl show boot (activating)'])
        t0 = T.tree(self.r.root)
        p = self.rk('boot-check')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('PASS boot-check: %s; wait-online 2000 ms; wg0 active 12000 ms after boot' % fx.NIC_IF, p.stdout)
        # r5's card link was UP with no profile (W5b-links.txt): B6 accepts that (section 6, W5b).
        self.assertIn('state UP', next(l for l in NR['ip -o link show (r5 end)'].splitlines() if fx.NIC_MAC in l))
        self.assertEqual(len([c for c in p.calls if c.startswith('systemctl show')]), 2, 'waited while activating')
        self.assertEqual(self.changes(p), [])
        self.assertEqual(T.tree(self.r.root), t0)

    def test_boot_check_slow_wait_online_and_card_mtu(self):
        self.state('r5 end', fx.FAULT_ANSWERS['systemctl show boot (wait-online 31 s)'])
        (self.r.fake / 'conns-full').write_text(''.join(l + '\n' for l in self.conns().splitlines()
                                                        if l not in card_rows(self.conns())))
        (self.r.fake / 'ip-link').write_text(fx.FAULTS['ip link: card MTU 9000'](NR['ip -o link show (r5 end)']))
        p = self.rk('boot-check')
        self.assertEqual(p.returncode, 1)
        self.assertIn('took 9000000..40000000 us (30 s or more, or unreadable)', p.stdout)
        self.assertIn('has no MTU 1500', p.stdout)

    def clean_boot(self, units=None):
        """nm-private applied, no profile on the card, a boot within the limits."""
        self.assertEqual(self.rk('nm-private', '--apply').returncode, 0)
        self.state('r5 end', units or NR['systemctl show boot (ok)'])
        (self.r.fake / 'conns-full').write_text(''.join(l + '\n' for l in self.conns().splitlines()
                                                        if l not in card_rows(self.conns())))

    def test_boot_check_fails_on_an_ipv4_address_on_the_card(self):
        """Section 6 W5b: no IPv4 on the private card before W5c gives it one."""
        self.clean_boot()
        (self.r.fake / 'ip-addr4').write_text(NR['ip -o -4 addr show (C)'].splitlines()[1] + '\n')
        p = self.rk('boot-check')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('boot-check: %s has an IPv4 address' % fx.NIC_IF, p.stdout)
        self.assertIn('ip -o -4 addr show dev %s' % fx.NIC_IF, p.calls)

    def test_boot_check_fails_on_the_card_mtu_alone(self):
        """Mutant M15: the MTU fault on its own fails boot-check."""
        self.clean_boot()
        (self.r.fake / 'ip-link').write_text(fx.FAULTS['ip link: card MTU 9000'](NR['ip -o link show (r5 end)']))
        p = self.rk('boot-check')
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('has no MTU 1500', p.stdout)
        self.assertNotIn('took', p.stdout)
        self.assertNotIn('45 s or more is late', p.stdout)

    def test_boot_check_waits_while_wg0_activates(self):
        """Between wait-online's exit and wg0 active, boot-check waits instead of failing W5b."""
        self.clean_boot()
        (self.r.fake / 'units-first').write_text(fx.FAULT_ANSWERS['systemctl show boot (wg0 activating)'])
        p = self.rk('boot-check')
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual(len([c for c in p.calls if c.startswith('systemctl show')]), 2, 'waited while wg0 activated')

    def test_dry_run_sweep_reads_only(self):
        """nm-private, boot-check and the rollbacks: every dry run on every
        journal prefix of nm-private's apply changes nothing (section 4)."""
        f = T.DryRunSweep('run')
        f.sweep(self, 'var/tmp/hfs-nfs7-keep/%s/rocky.journal' % R6,
                [(None, ('nm-private', '--run', R6))],
                [[a, '--run', R6] for a in ('nm-private', 'rollback', 'status')])


def w0(f3, rocky, run=R6, repo=None):
    """The driver's w0_checks on two reads (iormesh clean)."""
    import tempfile
    d = Path(tempfile.mkdtemp(prefix='nfs7-r5-'))
    try:
        (d / 'f3').write_text(fx.render(f3))
        (d / 'rocky').write_text(fx.render(rocky))
        body = 'source "$1"; RUN=$2; %sw0_checks "$3" "$4" 0' % ('REPO=$5; ' if repo else '')
        p = subprocess.run(['bash', '-c', body, 'w0', str(W.SCRIPT), run, str(d / 'f3'), str(d / 'rocky'), str(repo or '')],
                           capture_output=True, text=True, timeout=120, env=K.GIT_ENV)
        return p.returncode, p.stdout + p.stderr
    finally:
        import shutil
        shutil.rmtree(d, True)


class W0FromR5(unittest.TestCase):
    def stops(self, f3, rocky, want, run=R6):
        rc, out = w0(f3, rocky, run)
        self.assertEqual(rc, 1, out)
        for w in ([want] if isinstance(want, str) else want):
            self.assertIn(w, out)
        return out

    def test_r5_end_state_stops(self):
        self.stops(fx.f3_r5_end(), fx.rocky_r5_end(), R5_STOPS)

    def test_r5_end_state_keeps_r5s_run_directory(self):
        """Even on r5's end state the kept run directory is not a reason to stop."""
        rc, out = w0(fx.f3_r5_end(), fx.rocky_r5_end())
        self.assertNotIn('hfs-nfs7-' + R5 + ':', out)

    def test_r6_start_passes(self):
        """After undo-w3: r5's run directory (volume w6) and both keep entries pass."""
        self.assertEqual(w0(fx.f3_r6_start(), fx.rocky_r6_start()), (0, ''))

    def edit_dir(self, edit):
        s = fx.f3_r6_start()
        edit(s)
        return s

    def test_run_directory_refusals(self):
        d = 'hfs-nfs7-' + R5
        cases = {
            'stray entry': (lambda s: fx._put(s, 'run dir entries', fx.section(s, 'run dir entries') + ['F %s/notes' % d]),
                            'entries a failed window does not keep: F notes'),
            'volume the journal does not name': (
                lambda s: fx._put(s, 'run dir entries', fx.section(s, 'run dir entries') + ['D %s/w7' % d]),
                'entries a failed window does not keep: D w7'),
            'a symlink': (lambda s: fx._put(s, 'run dir entries', [l.replace('D %s' % d, 'X %s' % d, 1) if l == 'D ' + d else l
                                                                    for l in fx.section(s, 'run dir entries')]),
                          'not a plain directory'),
            'unknown run': (lambda s: [fx._put(s, n, [l.replace(R5, 'nfs7-20261218-r9') for l in fx.section(s, n)])
                                       for n in ('run dirs', 'run dir entries')],
                            'no committed docs/lab/results/*/ folder'),
            'unlisted entries': (lambda s: fx._put(s, 'run dirs', []), 'entries of a directory the run dirs read did not list'),
        }
        for name, (edit, want) in cases.items():
            with self.subTest(name):
                self.stops(self.edit_dir(edit), fx.rocky_r6_start(), want)

    def test_the_watchdogs_log_is_kept(self):
        """Review of r8, N6: nfs7-serve.sh writes watchdog.log beside
        serve.journal; a failed window keeps it."""
        s = self.edit_dir(lambda s: fx._put(s, 'run dir entries', fx.section(s, 'run dir entries') + ['F hfs-nfs7-%s/watchdog.log' % R5]))
        self.assertEqual(w0(s, fx.rocky_r6_start()), (0, ''))

    def test_current_runs_run_directory_stops(self):
        self.stops(fx.f3_r6_start(), fx.rocky_r6_start(), 'the current run already has a run directory', run=R5)

    def test_run_directory_on_rocky_stops(self):
        r = fx.rocky_r6_start()
        fx._put(r, 'run dirs', fx.section(fx.f3_r6_start(), 'run dirs'))
        fx._put(r, 'run dir entries', fx.section(fx.f3_r6_start(), 'run dir entries'))
        self.stops(fx.f3_r6_start(), r, 'a run directory on Rocky')

    def test_each_assumption_stops_on_its_fault(self):
        want = {
            'wait-online failed': 'NetworkManager-wait-online.service is failed',
            'wg0 inactive': 'wg-quick@wg0.service is inactive, not active',
            'firewalld inactive': 'firewalld.service is inactive, not active',
            'rpc-statd active': 'rpc-statd.service is active: the mounts use nolock',
            'rpcbind.socket active': 'rpcbind.socket is active',
            'global no-auto-default': 'global no-auto-default=*',
            'NM default MTU': 'NetworkManager sets a default MTU',
            'another nft table': 'W5c expects firewalld alone',
            'firewalld zone': 'firewalld default zone',
            'no mount.nfs': 'mount.nfs is not an executable file',
            'no nfs module': 'no nfs kernel module',
            'hosts entry': '/etc/hosts names 172.31.254.0/24',
            'port 111': 'something listens on port 111',
            'default route': 'the default route is not on',
            'ip_forward': 'net.ipv4.ip_forward is not 0',
            'LAN MTU': 'has no MTU 1500',
            'no units section': 'no section(s) units in the read (fail closed)',
        }
        self.assertEqual(sorted(want), sorted(fx.B6_FAULTS))
        for name, fault in fx.B6_FAULTS.items():
            with self.subTest(name):
                r = fx.rocky_r6_start()
                fault(r)
                out = self.stops(fx.f3_r6_start(), r, want[name])
                self.assertEqual([l for l in out.splitlines() if not l.startswith('W0: Rocky: ')], [], out)


class NetOnR5End(unittest.TestCase):
    """W3's tool on f3 as r5 left it: the plan's STOP, nothing changed."""

    def test_w3_and_the_slot_check_refuse(self):
        r = T.Rig(self, 'nfs7-net.sh', {'vm': T.VM, 'ifconfig': T.IFCONFIG, 'sysrc': T.SYSRC})
        end = fx.f3_r5_end()
        T.f3_host(r)
        r.path('zroot/bhyve/rocky/rocky.conf').write_text(fx.conf_file(end))
        r.path('zroot/bhyve/rocky/vm-bhyve.log').write_text(''.join(l + '\n' for l in fx.section(end, 'vm-bhyve.log')))
        (r.fake / 'vm-list').write_text(''.join(l + '\n' for l in fx.section(end, 'vm list')))
        (r.fake / 'switches').write_text(''.join(l + '\n' for l in fx.section(end, 'switch list')))
        t0 = T.tree(r.root, r.fake)
        p = r.run('dry-run', '--run', R6, '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 1)
        self.assertIn('slot check: want exactly one virtio-net (network0)', p.stderr)
        p = r.run('switch-apply', '--run', R6)
        self.assertEqual(p.returncode, 1)
        self.assertIn('switch hfsnfs exists and this run did not make it', p.stderr)
        p = r.run('nic-apply', '--run', R6, '--conf-sha', json.loads((fx.REC_R5 / 'W0-preflight/facts.json').read_text())['conf_sha'])
        self.assertEqual(p.returncode, 2)
        self.assertIn('Rocky must be stopped', p.stderr)
        self.assertEqual(T.tree(r.root, r.fake), t0)


class W0Tools(unittest.TestCase):
    """B6 review round 2, condition (e): W0 reads, read-only, every tool,
    Python module and the /var/tmp space the later steps need, on both
    hosts, and stops on each one missing (fail closed)."""

    def test_r6_start_passes_with_the_tools_read(self):
        rc, out = w0(fx.f3_r6_start(), fx.rocky_r6_start())
        self.assertEqual(rc, 0, out)

    def test_each_fault_stops_w0(self):
        for host in ('rocky', 'f3'):
            for name, (edit, want) in fx.tool_faults(host).items():
                with self.subTest(host=host, fault=name):
                    f3, rocky = fx.f3_r6_start(), fx.rocky_r6_start()
                    edit(rocky if host == 'rocky' else f3)
                    rc, out = w0(f3, rocky)
                    self.assertEqual(rc, 1, out)
                    self.assertIn(want, out)
                    other = 'W0: f3: ' if host == 'rocky' else 'W0: Rocky: '
                    self.assertEqual([l for l in out.splitlines() if l.startswith(other)], [], out)

    def test_the_reviewers_items_are_read(self):
        """Round 2's list, and the sweep of the step scripts."""
        rocky, f3, mods = fx.tool_list('ROCKY_TOOLS'), fx.tool_list('F3_TOOLS'), fx.tool_list('PY_MODULES')
        for c in ('socat', 'python3', 'unshare', 'nsenter', 'setsid', 'systemd-inhibit', 'timeout', 'ping', 'realpath', 'df',
                  'dnf', 'needs-restarting', 'lsinitrd', 'udevadm', 'nft', 'nmcli', 'sha256sum', 'mount', 'umount', 'ss'):
            self.assertIn(c, rocky)
        for c in ('daemon', 'uuidgen', 'sha256', 'sockstat', 'swapinfo', 'pfctl', 'sysrc', 'vm', 'zfs', 'zrepl', 'df', 'realpath'):
            self.assertIn(c, f3)
        client = (W.HERE / 'nfs7-client.py').read_text()
        imports = set(re.findall(r'(?m)^\s*import (\w+)$', client))
        self.assertTrue({'sqlite3', 'mmap', 'fcntl'} <= imports)
        self.assertEqual(sorted(imports - set(mods)), [], 'every module nfs7-client.py imports is read')

    def sent(self, func, var):
        p = subprocess.run(['bash', '-c', 'source "$1"; %s=(sh -c cat x); %s' % (var, func), 'x', str(W.SCRIPT)],
                           capture_output=True, text=True, timeout=60, input='')
        self.assertEqual(p.returncode, 0, p.stderr)
        return p.stdout

    def test_preflights_send_the_lists_and_sections(self):
        r = self.sent('rocky_preflight', 'ROCKY')
        self.assertIn("\nTOOLS='%s'\nPYMODS='%s'\n" % (' '.join(fx.tool_list('ROCKY_TOOLS')),
                                                                     ', '.join(fx.tool_list('PY_MODULES'))), r)
        self.assertTrue(r.startswith("echo '== uname'"), 'the first line names the read (READ_ONLY_HEREDOCS)')
        for s in ("echo '== tools'", "echo '== python modules'", "echo '== nft table'; if nft_file ", "echo '== var tmp'; realpath /var/tmp 2>&1; df -B1 -T /var/tmp"):
            self.assertIn(s, r)
        f = self.sent('f3_preflight', 'F3')
        self.assertIn("\nTOOLS='%s'\n" % ' '.join(fx.tool_list('F3_TOOLS')), f)
        self.assertTrue(f.startswith('c=/zroot/bhyve/rocky/rocky.conf\n'), 'the first line names the read')
        for s in ("echo '== tools'", "echo '== var tmp'; realpath /var/tmp 2>&1; df -k /var/tmp"):
            self.assertIn(s, f)

    def test_a_real_nft_accepts_the_table_w0_sends(self):
        """r7 review B1: no fake parses nft's language. A user and network
        namespace of its own; nft -c loads nothing."""
        ns = ['unshare', '--user', '--map-root-user', '--net']
        if not shutil.which('nft') or subprocess.run(ns + ['nft', 'list', 'ruleset'], capture_output=True).returncode:
            self.skipTest('needs nft and an unprivileged user namespace')
        sent = self.sent('rocky_preflight', 'ROCKY').splitlines()
        first = sent.index('F3=172.31.254.1')
        read = [l for l in sent if l.startswith("echo '== nft table'")]
        for edit, want in (('', 'ok'), (' | sed "s/chain forw/chain fwd/"', 'FAILED')):
            text = '\n'.join(sent[first:sent.index('}', first) + 1] + read).replace('nft_file enp0s5f1', 'nft_file enp0s5f1' + edit)
            p = subprocess.run(ns + ['bash', '-c', text], capture_output=True, text=True, timeout=60)
            self.assertEqual(p.stdout.splitlines()[-1], want, p.stdout + p.stderr)

    def test_rockys_read_lines_run_and_parse_here(self):
        """The Rocky read's own lines, run in this (Linux) container: each
        line has the form TOOLS_PY parses, and TOOLS_PY judges it."""
        sent = self.sent('rocky_preflight', 'ROCKY').splitlines()
        keep = [l for l in sent if l.startswith(('TOOLS=', 'PYMODS=', "echo '== tools'", "echo '== python modules'", "echo '== nft table'", "echo '== var tmp'"))]
        self.assertEqual(len(keep), 6)
        table = '\n'.join(sent[sent.index('F3=172.31.254.1'):sent.index('}', sent.index('F3=172.31.254.1')) + 1])
        keep.insert(0, table)
        p = subprocess.run(['bash', '-c', '\n'.join(keep)], capture_output=True, text=True, timeout=60)
        secs = dict((n, b) for n, b in fx.parse(p.stdout))
        self.assertEqual(sorted(secs), ['nft table', 'python modules', 'tools', 'var tmp'])
        self.assertIn(secs['nft table'][-1], ('ok', 'FAILED'))  # FAILED without root or nft; the parse: NftTable
        self.assertEqual([l.split()[1] for l in secs['tools']], fx.tool_list('ROCKY_TOOLS'))
        self.assertTrue(all(l.split()[0] in ('ok', 'MISSING') for l in secs['tools']))
        self.assertIn(secs['python modules'], (['ok'], ['FAILED']))
        self.assertTrue(secs['var tmp'][1].startswith('Filesystem') and '1B-blocks' in secs['var tmp'][1], secs['var tmp'])
        import tempfile
        with tempfile.NamedTemporaryFile('w', suffix='.txt') as tmp:
            tmp.write(p.stdout)
            tmp.flush()
            q = subprocess.run(['bash', '-c', 'source "$1"; host_tools "$2" Rocky', 'x', str(W.SCRIPT), tmp.name],
                               capture_output=True, text=True, timeout=60)
        missing = [l.split()[1] for l in secs['tools'] if l.startswith('MISSING')]
        for c in missing:
            self.assertIn('W0: Rocky: %s is missing (command -v)' % c, q.stdout)
        self.assertNotIn('no free space read', q.stdout)
        self.assertNotIn('no section', q.stdout)


# Only the git keys: K.GIT_ENV copies os.environ and would replace the fakes' PATH.
GIT_KEYS = {k: v for k, v in K.GIT_ENV.items() if k.startswith('GIT_CONFIG_')}

class UndoW3(unittest.TestCase):
    """The driver's undo-w3 (and W0) through fake ssh, run r6, from r5."""

    def setUp(self):
        h = self.h = W.Hosts(self.addCleanup)
        h.env.update(GIT_KEYS, REPODIR=str(REPO))
        p = self.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        (h.t / 'f3pre').write_text(fx.render(fx.f3_r5_end()))
        (h.t / 'rpre').write_text(fx.render(fx.rocky_r5_end()))
        h.log()

    def main(self, *args):
        return self.h.bash('main "$@"', *(list(args) + ['--run', R6, '--evidence', str(self.h.e)]))

    def test_w0_on_r5s_end_state_stops(self):
        p = self.main('preflight')
        self.assertEqual(p.returncode, 1, p.stdout[-3000:])
        for w in R5_STOPS:
            self.assertIn(w, p.stdout)
        self.assertIn('RESULT STOP W0', p.stdout)

    def test_dry_run_is_read_only(self):
        p = self.main('undo-w3', '--from', R5)
        out = p.stdout + p.stderr
        self.assertEqual(p.returncode, 0, out[-3000:])
        conf = json.loads((fx.REC_R5 / 'W0-preflight/facts.json').read_text())['conf_sha']
        for want in ('+ vms.sh --approved-action stop-rocky',
                     '+ nfs7-net.sh rollback --run %s --pin-clear --conf-sha %s --apply (Rocky stopped' % (R5, conf),
                     '+ vms.sh --approved-action start-rocky', 'nfs7-rocky.sh lan-check; nfs7-rocky.sh boot-check'):
            self.assertIn(want, out)
        self.assertNotIn('RESULT PASS', out)   # task bc5: a dry run says so last
        self.assertEqual(p.stdout.rstrip('\n').splitlines()[-1], W.DRY_END % 'undo-w3')
        self.assertEqual([e['cmd'] for e in self.h.log() if not W.read_only(e)], [])

    def test_apply_rolls_back_r5s_w3_with_r5s_tools_only(self):
        p = self.main('undo-w3', '--from', R5, '--apply')
        out = p.stdout + p.stderr
        self.assertEqual(p.returncode, 0, out[-3000:])
        log = self.h.log()
        changes = [c for c, e in zip(W.calls(log), log) if not W.read_only(e)]
        conf = json.loads((fx.REC_R5 / 'W0-preflight/facts.json').read_text())['conf_sha']
        self.assertEqual(changes, ['nfs7-rocky.sh pin-check --run %s --apply' % R5,
                                   'local vms.sh --approved-action stop-rocky',
                                   'nfs7-net.sh rollback --run %s --pin-clear --conf-sha %s --apply' % (R5, conf),
                                   'local vms.sh --approved-action start-rocky'])
        tools = [c for c in W.calls(log) if c.startswith('nfs7-')]
        self.assertFalse([c for c in tools if R6 in c], 'no keep or run directory of r6 before its W0')
        for want in ('nfs7-rocky.sh lan-check --run %s' % R5, 'nfs7-rocky.sh boot-check --run %s' % R5):
            self.assertIn(want, tools)
        self.assertEqual([l.split(' ', 1)[1] for l in self.h.journal()],
                         ['undo-w3-from %s' % R5, 'intent undo-w3', 'intent rocky-stopped', 'result rocky-stopped rc=0',
                          'intent undo-net', 'result undo-net rc=0', 'intent rocky-started', 'result rocky-started rc=0',
                          'result undo-w3 rc=0'])

    def test_failed_rollback_starts_rocky_again(self):
        (self.h.t / 'net-rollback-fails').touch()
        p = self.main('undo-w3', '--from', R5, '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('Rocky is started again as it was', p.stdout)
        self.assertIn('RESULT STOP undo-w3', p.stdout)
        self.assertNotIn('W3 rollback skipped', p.stdout)
        log = self.h.log()
        changes = [c for c, e in zip(W.calls(log), log) if not W.read_only(e)]
        self.assertEqual(changes[-2:], ['nfs7-net.sh rollback --run %s --pin-clear --conf-sha %s --apply' % (
            R5, json.loads((fx.REC_R5 / 'W0-preflight/facts.json').read_text())['conf_sha']),
            'local vms.sh --approved-action start-rocky'], changes)

    def test_refusals(self):
        r4 = 'nfs7-20261218-r4'  # W0 stopped: no W3 in its journal
        p = self.main('undo-w3', '--from', r4, '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn("undo-w3: %s's journal has no W3: nothing to undo" % r4, p.stdout)
        self.assertEqual([e['cmd'] for e in self.h.log() if not W.read_only(e)], [])
        p = self.main('undo-w3', '--apply')
        self.assertEqual(p.returncode, 2, 'undo-w3 needs --from')

    def test_w0_after_undo_w3_passes(self):
        (self.h.t / 'f3pre').write_text(fx.render(fx.f3_r6_start()))
        (self.h.t / 'rpre').write_text(fx.render(fx.rocky_r6_start()))
        p = self.main('preflight')
        self.assertEqual(p.returncode, 0, p.stdout[-3000:])
        self.assertIn('RESULT PASS W0', p.stdout)


class Wiring(unittest.TestCase):
    """Review round 1, item 1 (mutants M10, M11): the window itself calls
    nm-private in W1 after lan-pin, and boot-check in W5b's apply after
    lan-check, and a failed boot-check stops W5b."""

    def walk(self, until):
        h = self.h = W.Hosts(self.addCleanup)
        p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        for step in W.STEPS[:W.STEPS.index(until)]:
            p = h.main('preflight') if step == 'W0' else h.main('run', '--step', step, '--apply')
            self.assertEqual(p.returncode, 0, '%s\n%s' % (step, p.stdout[-2000:]))
        h.log()

    def rocky_calls(self, *args):
        p = self.h.main(*args)
        return p, [c for c in W.calls(self.h.log()) if c.startswith('nfs7-rocky.sh ') and 'pin-check' not in c]

    def test_w1_dry_run_and_apply_call_nm_private_after_lan_pin(self):
        self.walk('W1')
        for extra in ([], ['--apply']):
            with self.subTest(apply=bool(extra)):
                p, rk = self.rocky_calls('run', '--step', 'W1', *extra)
                self.assertEqual(p.returncode, 0, p.stdout[-2000:])
                tail = ' --apply' if extra else ''
                self.assertEqual(rk, ['nfs7-rocky.sh %s --run %s%s' % (a, W.RUN, tail)
                                      for a in ('prep-packages', 'lan-pin', 'nm-private')])

    def test_w1_stops_when_nm_private_fails(self):
        self.walk('W1')
        (self.h.t / 'rocky-fails-nm-private').touch()
        p = self.h.main('run', '--step', 'W1', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout[-2000:])
        self.assertIn('RESULT STOP W1', p.stdout)

    def test_w5b_apply_calls_boot_check_after_lan_check(self):
        self.walk('W5b')
        p, rk = self.rocky_calls('run', '--step', 'W5b', '--apply')
        self.assertEqual(p.returncode, 0, p.stdout[-2000:])
        self.assertEqual(rk[-2:], ['nfs7-rocky.sh lan-check --run %s --with-nic' % W.RUN,
                                   'nfs7-rocky.sh boot-check --run %s' % W.RUN])
        j = [l.split(' ', 1)[1] for l in self.h.journal()]
        self.assertEqual(j[j.index('intent W5b'):], ['intent W5b', 'intent rocky-started', 'result rocky-started rc=0',
                                                     'result W5b rc=0'])

    def test_w5b_stops_when_boot_check_fails(self):
        self.walk('W5b')
        (self.h.t / 'rocky-fails-boot-check').touch()
        p, rk = self.rocky_calls('run', '--step', 'W5b', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout[-2000:])
        self.assertEqual(rk[-1:], ['nfs7-rocky.sh boot-check --run %s' % W.RUN])
        self.assertIn('W5b: NetworkManager, network-online or wg0 not as planned', p.stdout)
        self.assertIn('RESULT STOP W5b', p.stdout)
        j = [l.split(' ', 1)[1] for l in self.h.journal()]
        # The STOP's rollback finds Rocky running after the cut start and notes it
        # (review round 3 of vc5-zc5, H2): owed then names W9, not the rollback.
        self.assertEqual(j[j.index('intent W5b'):], ['intent W5b', 'intent rocky-started', 'result W5b rc=1', 'rocky-seen-running'])


class StepDryRunsFromR6(SD.StepDryRuns):
    """test_nfs7_stepdry's walk (each step's dry run, then its apply, with
    the real serve and client tools) from r6's start: W0 reads r6's start,
    f3 holds r5's kept run directory, which no step may touch."""

    @classmethod
    def hosts(cls):
        h = SD.RealHosts(cls.addClassCleanup)
        h.env.update(GIT_KEYS, REPODIR=str(REPO))
        (h.t / 'f3pre').write_text(fx.render(fx.f3_r6_start()))
        (h.t / 'rpre').write_text(fx.render(fx.rocky_r6_start()))
        base = h.roots['f3'] / 'var/tmp'
        for l in fx.section(fx.f3_r6_start(), 'run dir entries'):
            kind, rel = l.split(' ', 1)
            (base / rel).mkdir(parents=True) if kind == 'D' else (base / rel).write_text('')
        cls.r5_dir = base / ('hfs-nfs7-' + R5)
        cls.r5_before = T.tree(cls.r5_dir)
        return h

    def test_r5s_run_directory_is_left_alone(self):
        self.assertEqual(T.tree(self.r5_dir), self.r5_before)

    def test_w5b_dry_run_names_the_boot_check(self):
        self.assertIn('nfs7-rocky.sh boot-check', self.check('W5b'))


if __name__ == '__main__':
    unittest.main()
