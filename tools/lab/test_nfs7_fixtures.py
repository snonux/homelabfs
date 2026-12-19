"""The NFS7 fake-host fixtures against W0's real recording (task a55).

nfs7_fixtures.py builds the fake f3 and Rocky of the window tests from
docs/lab/results/20261218-nfs7/W0-preflight/ in the plan's phase states A
(Rocky runs), B (Rocky stopped, hfs-test0 only) and C (Rocky restarted
with network1 at 0:5:1, enp0s5 pinned). Covered:

- Consistency: every fixture section that no listed edit names equals the
  recorded one; an edited section keeps what its edit does not name; the
  facts W0's README states (M0, kernel, MACs, slot model, GUIDs) hold; a
  fixture the recording contradicts (as the old hand-made ones did) fails.
- The whole window as a dry run, W0 to W9, each step in the phase state
  the plan has it in: every step passes and only read-only calls reach a
  host.
- No hand-written host state is left in the window tests.

Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_nfs7_*.py' -v
"""
from pathlib import Path
import ast
import ipaddress
import json
import re
import tempfile
import unittest

import nfs7_fixtures as fx
import test_nfs7_window as W

HERE = Path(__file__).resolve().parent
README = fx.REC.parent / 'README.md'
PLAN = json.loads((fx.REC.parent / 'plan.json').read_text())

# Which phases each edit's phase name reaches.
REACH = {'A': ('A', 'B', 'B guest', 'C'), 'B': ('B', 'B guest'), 'B guest': ('B guest',), 'C': ('C',)}


def edited(phase, sect):
    return [k for k, (p, s, _) in fx.EDITS.items() if s == sect and phase in REACH[p]]


def vm_rows(secs):
    return {r.split()[0]: r for r in fx.section(secs, 'vm list')[1:]}


def problems(phase, f3, rocky):
    """What the recording contradicts in a phase's fixture (empty: none)."""
    out = []
    rec_f3 = fx.parse(fx.recorded('f3.txt'))
    rec_r = fx.parse(fx.recorded('rocky-alias.txt'))
    rec_zrepl = fx.section(fx.parse(fx.recorded('zrepl-full-0737.txt')), 'zrepl')
    for secs, rec in ((f3, rec_f3), (rocky, rec_r)):
        for name, body in secs:
            names = [n for n, _ in rec]
            if not edited(phase, name):
                if name not in names or fx.section(rec, name) != body:
                    out.append('%s: section %s differs from the recording, and no edit names it' % (phase, name))
    # vm list: rows of VMs no edit names are recorded; vmm lists exactly the running VMs.
    rec_rows, rows = vm_rows(rec_f3), vm_rows(f3)
    if set(rows) != set(rec_rows) or fx.section(f3, 'vm list')[0] != fx.section(rec_f3, 'vm list')[0]:
        out.append('%s: vm list has other VMs or another header than recorded' % phase)
    named = {m for k in edited(phase, 'vm list') for m in re.findall(r'\b(rocky|hfs-test0)\b', fx.EDITS[k][2])}
    for vm, row in rows.items():
        if vm not in named and row != rec_rows.get(vm):
            out.append('%s: vm list row %s changed, no edit names it' % (phase, vm))
        if row.split()[:5] != rec_rows.get(vm, '').split()[:5]:
            out.append('%s: vm list %s: name, datastore, loader, CPU or memory differ' % (phase, vm))
    running = sorted(vm for vm, row in rows.items() if not row.endswith('Stopped'))
    if sorted(fx.section(f3, 'vmm')) != running:
        out.append('%s: vmm %s, running VMs %s' % (phase, fx.section(f3, 'vmm'), running))
    # sysctl: only v_free_count moves, by the memory of the VMs that changed.
    s, rs = (dict(l.split(': ') for l in fx.section(x, 'sysctl')) for x in (f3, rec_f3))
    for k in rs:
        if k != 'vm.stats.vm.v_free_count' and s[k] != rs[k]:
            out.append('%s: sysctl %s changed' % (phase, k))
    gib = {vm: int(rows[vm].split()[4].rstrip('G')) for vm in rows}
    want = int(rs['vm.stats.vm.v_free_count']) + sum(
        (1 if rec_rows[vm].endswith(')') else -1) * gib[vm] * fx.GIB // int(rs['hw.pagesize'])
        for vm in rows if rec_rows[vm].endswith('Stopped') != rows[vm].endswith('Stopped'))
    if phase != 'C' and int(s['vm.stats.vm.v_free_count']) != want:
        out.append('%s: free pages %s, expected %d from the VMs that changed' % (phase, s['vm.stats.vm.v_free_count'], want))
    # Prefix sections: the recorded lines stay, in order, before any added one.
    for name, src, rec in (('switch list', f3, rec_f3), ('vm-bhyve.log', f3, rec_f3), ('addr', rocky, rec_r)):
        if fx.section(src, name)[:len(fx.section(rec, name))] != fx.section(rec, name):
            out.append('%s: %s lost or changed recorded lines' % (phase, name))
    if not set(fx.section(rec_f3, 'rocky.conf')) <= set(fx.section(f3, 'rocky.conf')):
        out.append('%s: rocky.conf lost recorded keys' % phase)
    if fx.section(f3, 'zrepl') != rec_zrepl:
        out.append('%s: zrepl is not the 07:37 recording' % phase)
    for l in fx.section(f3, 'console'):
        if l not in fx.recorded('f3.txt').splitlines() and not (
                l == 'vnc 127.0.0.1:5900' and any('127.0.0.1:5900' in x for x in fx.section(f3, 'listen'))):
            out.append('%s: console line %r is neither recorded nor derived from listen' % (phase, l))
    # The slot model: network1 at network0's slot, function 1 (README B1).
    devices = [l for l in fx.section(f3, 'vm-bhyve.log') if 'bhyve devices:' in l]
    nics = fx.DEVICE_NIC.findall(devices[-1])
    if phase == 'C' and nics != [('0:5:0', 'tap0', fx.LAN_MAC), ('0:5:1', 'tap1', PLAN['mac'])]:
        out.append('C: devices line NICs %s' % nics)
    if phase != 'C' and nics != [('0:5:0', 'tap0', fx.LAN_MAC)]:
        out.append('%s: devices line NICs %s' % (phase, nics))
    return out


class Consistency(unittest.TestCase):
    def test_every_edit_names_a_section_and_a_phase(self):
        for key, (phase, sect, why) in fx.EDITS.items():
            with self.subTest(key):
                self.assertIn(phase, REACH)
                self.assertTrue(why)

    def test_every_phase_against_the_recording(self):
        for phase in ('A', 'B', 'B guest', 'C'):
            with self.subTest(phase):
                f3 = fx.PHASES[phase]()
                rocky = fx.parse(fx.rocky_pre('C' if phase == 'C' else 'A'))
                self.assertEqual(problems(phase, f3, rocky), [])

    def test_snapshots_are_cut_from_the_preflight(self):
        for phase in ('A', 'B', 'B guest', 'C'):
            with self.subTest(phase):
                snap, pre = fx.parse(fx.snapshot(phase)), fx.PHASES[phase]()
                self.assertEqual([n for n, _ in snap], list(fx.SNAP_SECTIONS))
                for n, body in snap:
                    self.assertEqual(body, fx.section(pre, n))

    def test_a_fixture_the_recording_contradicts_fails(self):
        """The old hand-made state: Rocky running without a vmm context
        (the W1b miss), a guessed network1 slot, an invented kernel."""
        rocky = fx.parse(fx.rocky_pre('A'))
        cases = {
            'vmm': (lambda s: fx._put(s, 'vmm', []), 'vmm'),
            # network1 at "network0 + 1" (slot 6), the model W0 refuted.
            'slot': (lambda s: fx.section(s, 'vm-bhyve.log').append(
                fx._devices_c(fx.devices_line('A').strip()).replace(':5:1,', ':6:0,')), 'devices line'),
            'memory': (lambda s: s.__setitem__(slice(None), fx.parse(fx.vary(fx.render(s), sysctl={
                'vm.stats.vm.v_free_count': int(fx.section(s, 'sysctl')[2].split()[1]) + 1}))), 'free pages'),
            'swap': (lambda s: s.__setitem__(slice(None), fx.parse(fx.vary(fx.render(s), swap=10))), 'swap'),
        }
        for name, (mutate, msg) in cases.items():
            with self.subTest(name):
                secs = fx._copy(fx.f3_b() if name == 'memory' else fx.f3_a())
                mutate(secs)
                found = problems('B' if name == 'memory' else 'A', secs, rocky)
                self.assertTrue([p for p in found if msg in p], found)
        bad_kernel = fx.parse(fx.vary(fx.rocky_pre('A'), sections={'uname': ['5.14.0-741.33.1.el9_9.x86_64']}))
        self.assertTrue(problems('A', fx.f3_a(), bad_kernel))

    def test_readme_facts(self):
        text = README.read_text()
        self.assertEqual(fx.mem_available(fx.snapshot('A')), 14252776896)
        self.assertIn('14252776896 B = 13.27 GiB', text)
        self.assertIn(fx.kernel().rsplit('.', 1)[0], text)
        self.assertEqual(fx.section(fx.parse(fx.rocky_pre('A')), 'grubby'), ['/boot/vmlinuz-' + fx.kernel()])
        self.assertIn('network0_mac: ' + fx.LAN_MAC, fx.section(fx.f3_a(), 'rocky.conf'))
        self.assertEqual(PLAN['mac'], fx.NIC_MAC)
        self.assertIn('**0:5:1**', text)
        self.assertEqual(len(fx.guids()), len(PLAN['repl']))
        for pair in PLAN['repl']:
            self.assertIn(pair.split('=')[0].split('zroot/bhyve/', 1)[1], fx.guids())

    def test_unrecorded_answers_are_listed(self):
        """NOT_RECORDED holds what the recording cannot give: each entry has
        a line no recording holds. RECORDED_FORMS holds answers whose every
        line is a recorded line."""
        lines = {l.strip() for f in fx.REC.iterdir() for l in fx.recorded(f.name).splitlines()}
        for name, text in fx.NOT_RECORDED.items():
            with self.subTest(name):
                self.assertTrue([l for l in text.splitlines() if l.strip() not in lines], text)
        for name, text in fx.RECORDED_FORMS.items():
            with self.subTest(name):
                self.assertEqual([l for l in text.splitlines() if l.strip() not in lines], [])


def raw_section(name, header):
    """Section HEADER of recorded file NAME, read straight from its text
    (lines between '== HEADER' and the next '== '), not through fx."""
    out, inside = [], False
    for l in (fx.REC / name).read_text().splitlines():
        if l.startswith('== '):
            if inside:
                break
            inside = l[3:] == header
        elif inside:
            out.append(l)
    return out


# Every NFS7 recording (r1-r5): B6's fixtures take r5's (fx.REC_R5).
RECORDINGS = sorted(fx.REC.parent.parent.glob('20261218-nfs7*'))
RECORDING = ''.join(p.read_text() for d in RECORDINGS for p in d.rglob('*') if p.is_file())
# The plan's own addresses also cover its networks' network and broadcast
# addresses (the hfsnfs bridge's broadcast).
PLAN_NETS = {str(a) for k in ('f3', 'rocky') for n in [ipaddress.ip_interface(PLAN[k]).network]
             for a in (n.network_address, n.broadcast_address)}
# The reviewer's kind of plant, one per value kind: each must fail.
PROBE_PLANTS = {'uuid': fx.lan()['uuid'].replace('7e54', '0123'), 'mac': '58:9c:fc:00:00:01',
                'version': 'nfs-utils-2.5.4-46.el9', 'address': '172.31.254.9'}
VALUES = {  # value kinds a NOT_RECORDED entry may only hold if recorded
    'address': re.compile(r'(?<![\d.])\d{1,3}(?:\.\d{1,3}){3}(?![\d.])'),
    'MAC': re.compile(r'(?i)(?<![0-9a-f:])(?:[0-9a-f]{2}:){5}[0-9a-f]{2}(?![0-9a-f:])'),
    'UUID': re.compile(r'(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}'),
    'version': re.compile(r'\d+(?:\.\d+)+-[\w.]*?\.el\d\w*'),
}


def lan_problems(lan):
    """lan() against rocky-alias.txt (nmcli row, addr) and rocky-extra.txt
    (nm enp0s5 binding), f3.txt's rocky.conf for the MAC."""
    bad = []
    up = [l.split() for l in raw_section('rocky-alias.txt', 'addr') if l.split()[1:2] == ['UP']]
    row = [l.split(':') for l in raw_section('rocky-alias.txt', 'nmcli') if l.split(':')[3:4] == [up[0][0]]]
    bind = raw_section('rocky-extra.txt', 'nm enp0s5 binding')
    conf = dict(l.split(': ', 1) for l in raw_section('f3.txt', 'rocky.conf') if ': ' in l)
    want = {'if': up[0][0], 'state': up[0][1], 'addr': up[0][2], 'ip': up[0][2].split('/')[0],
            'conn': row[0][0], 'uuid': row[0][1], 'bind_if': bind[1], 'bind_mac': bind[2],
            'mac': conf['network0_mac'], 'route_default': raw_section('rocky-alias.txt', 'route')[0].rstrip()}
    # Every field lan() returns is held against the recording (review a55b
    # round 4: route_default and ip had no check).
    for k in sorted(set(lan) - set(want)):
        bad.append('lan()[%r] has no recorded check' % k)
    for k, v in want.items():
        if lan.get(k) != v:
            bad.append('lan()[%r] = %r, recorded %r' % (k, lan.get(k), v))
    if row[0][3] != lan.get('if'):
        bad.append('NM connection %s is bound to %s, not %s' % (row[0][0], row[0][3], lan.get('if')))
    return bad


def conf_problems(text):
    """rocky_conf_file(), parsed back, against f3.txt's rocky.conf section."""
    parsed = [tuple(re.fullmatch(r'(\w+)="(.*)"', l).groups()) if re.fullmatch(r'(\w+)="(.*)"', l) else ('?', l)
              for l in text.splitlines()]
    rec = [tuple(l.split(': ', 1)) for l in raw_section('f3.txt', 'rocky.conf')]
    return [] if parsed == rec else ['rocky.conf differs: %s' % sorted(set(parsed) ^ set(rec))]


def nft_problems(text):
    """nft_chains(): exactly the table, chain, type and closing lines of the
    recorded nft section, in order."""
    want = [l for l in raw_section('rocky-alias.txt', 'nft')
            if l.strip().startswith(('table ', 'chain ', 'type ')) or l.strip() == '}']
    return [] if text.splitlines() == want else ['nft_chains() is not the recorded chain listing']


def value_problems(entries):
    """Each address, MAC, UUID and version in ENTRIES appears in the
    recording or plan.json (addresses: or is a plan network's network or
    broadcast address)."""
    return ['%s: %s %s is not recorded' % (name, kind, v)
            for name, text in entries.items() for kind, rx in VALUES.items()
            for v in rx.findall(text) if v not in RECORDING and v not in PLAN_NETS]


class HelperConsistency(unittest.TestCase):
    """Each fixture helper against the recording (review round 3)."""

    def test_lan(self):
        self.assertEqual(lan_problems(fx.lan()), [])

    def test_udev_lan(self):
        self.assertEqual(fx.udev_lan().splitlines(), raw_section('rocky-extra.txt', 'udev naming'))

    def test_rocky_conf_file(self):
        self.assertEqual(conf_problems(fx.rocky_conf_file()), [])

    def test_nft_chains(self):
        self.assertEqual(nft_problems(fx.nft_chains()), [])

    def test_not_recorded_values(self):
        self.assertEqual(value_problems(fx.NOT_RECORDED), [])
        self.assertEqual(value_problems(fx.RECORDED_FORMS), [])

    def test_the_reviewers_plants_fail(self):
        """uuid '0123-uuid' in lan(), memory 16G in rocky_conf_file(), and
        the same values reaching NOT_RECORDED."""
        lan = dict(fx.lan(), uuid='0123-uuid')
        self.assertTrue([p for p in lan_problems(lan) if "'uuid'" in p], lan_problems(lan))
        conf = re.sub(r'(?m)^memory=".*"$', 'memory="16G"', fx.rocky_conf_file())
        self.assertNotEqual(conf, fx.rocky_conf_file())
        self.assertTrue(conf_problems(conf))
        self.assertEqual(len(value_problems(PROBE_PLANTS)), 4, value_problems(PROBE_PLANTS))
        self.assertTrue(nft_problems(fx.nft_chains(priority='raw - 10')))
        self.assertNotEqual(fx.udev_lan('/etc/x.link').splitlines(), raw_section('rocky-extra.txt', 'udev naming'))


# Text that marks host output (f3, Rocky, the guest, the rehearsal namespace):
# the orchestrator's markers (nmcli, udevadm, link/ether, network0_) and the
# forms the earlier fakes invented.
HOST_MARKERS = ('nmcli', 'udevadm', 'link/ether', 'network0_', 'network1_', 'bhyve devices', 'bhyve options',
                'Running (', 'v_free_count', '.el9', 'inet ', 'tcp4', '1K-blocks', 'Status: ', 'mac=', '58:9c:fc',
                'ID_NET_', 'enp0s', 'Transaction', 'nfs-utils-', ' - nfs ', ' - xfs ', 'DATASTORE', 'kernel-core',
                'GENERAL.', 'mtu ', 'scope global', 'netmask', 'member: ', 'table inet', 'standard vm-',
                'vm-hfs', 'MACAddress=')
HEADER = re.compile(r'(^|\n)== ')
COMMANDS = ('nmcli', 'udevadm', 'ip', 'nft', 'vm', 'sysrc', 'dnf', 'rpm', 'ifconfig', 'pfctl', 'doas', 'lsinitrd')
# Assignments the scan skips: command patterns (READ_ONLY*), the scan's own
# markers and its probe.
SCANNER_OWN = ('READ_ONLY', 'HOST_MARKERS', 'PROBE')
# A case pattern of a fake script: the command line the tool sends.
CASE_PATTERN = re.compile(r'(?m)^"(.*)"\*?\)')
# What a %s in an expected message stands for in the tools' text: a shell or
# awk variable.
TOOL_VAR = r'(?:" )?\$(?:\w+|\{[^}]*\})'
WINDOW_TESTS = sorted(p.name for p in HERE.glob('test_nfs7_*.py')) + ['test_nfs_scripts.py']


def host_text_problems(path):
    """String literals in PATH holding host output that is neither a recorded
    excerpt nor built by nfs7_fixtures. Allowed: a substring of the
    NFS7 recordings (docs/lab/results/20261218-nfs7*/), of a NOT_RECORDED or
    RECORDED_FORMS entry, or of the tools' own text (commands, messages,
    heredoc kinds); a command line (first word a host command) whose every
    word is in the tools' text or the recording; a NOT_RECORDED or
    RECORDED_FORMS key; an expected message whose lines are in the tools'
    text with each %s standing for a variable. In a fake script the case
    patterns (the commands it answers) are dropped first, if every literal
    word of each is in the tools; the rest is scanned. Skipped: docstrings
    and the SCANNER_OWN assignments."""
    rec = RECORDING
    tools = ''.join(p.read_text() for p in sorted(HERE.glob('nfs7-*')) + [HERE / 'vms.sh', HERE / 'rocky-iormesh-check.sh'])
    built = ''.join(fx.NOT_RECORDED.values()) + ''.join(fx.RECORDED_FORMS.values())
    keys = set(fx.NOT_RECORDED) | set(fx.RECORDED_FORMS)

    def sent(pattern):  # every literal word of a case pattern is in the tools
        return all(w in tools for w in pattern.split() if '$' not in w and '"' not in w and w != '*')

    def tool_template(v):  # each line, %s as a variable, is in the tools
        return '%s' in v and all(re.search(re.escape(l).replace('%s', TOOL_VAR), tools)
                                 for l in v.split('\n') if l)
    tree = ast.parse(path.read_text())
    skip = set()
    for n in ast.walk(tree):
        body = getattr(n, 'body', None)
        if isinstance(body, list) and body and isinstance(body[0], ast.Expr) and isinstance(body[0].value, ast.Constant):
            skip.add(id(body[0].value))
        if isinstance(n, ast.Assign) and any(k in getattr(t, 'id', '') for t in n.targets for k in SCANNER_OWN):
            skip.update(id(c) for c in ast.walk(n.value))
    bad = []
    for n in ast.walk(tree):
        if not (isinstance(n, ast.Constant) and isinstance(n.value, str)) or id(n) in skip:
            continue
        v = n.value
        if '$FAKE' in v or v.startswith('case "$*"'):
            # A fake script: drop the commands it answers (when the tools
            # send them); what is left is its own text and must be clean.
            if all(sent(c) for c in CASE_PATTERN.findall(v)):
                v = CASE_PATTERN.sub('', v)
        if not (any(m in v for m in HOST_MARKERS) or HEADER.search(v)):
            continue
        own = v[len('heredoc:'):] if v.startswith('heredoc:') else v
        words = v.split()
        command = bool(words) and words[0] in COMMANDS and all(w in tools or w in rec for w in words)
        if not (v in rec or v in built or own in tools or command or v in keys or tool_template(v)):
            bad.append('%s:%d: %r' % (path.name, n.lineno, v[:120]))
    return bad


# The probe: round 2's findings as they were written, plus hand-written output
# hidden inside a fake script and a template the tools never print. Each
# string below must fail the scan.
PROBE = """LAN = 'echo 0123-uuid; echo "2: enp0s5    inet 10.20.0.123/24 brd 10.20.0.255 scope global enp0s5"'
UDEV = 'echo ID_NET_NAME=enp0s5'
CONF = 'loader="uefi"\\nnetwork0_type="virtio-net"\\n'
LINK = '2: enp0s5: <UP> mtu 1500 link/ether 58:9c:fc:00:00:01'
NM = 'nmcli connection modify 0123-uuid'
FAKE_IP = 'case "$*" in\\n"-o link show") echo "2: enp0s5: mtu 1500" ;;\\nesac # $FAKE'
FAKE_NM = 'case "$*" in\\n"-g GENERAL.HWADDR device show") cat "$FAKE/x" ;;\\nesac'
TEMPLATE = 'inet %s scope global'
"""
PROBE_FINDINGS = 8


class NoHandWrittenHosts(unittest.TestCase):
    def test_window_tests_take_host_output_from_the_recording(self):
        """Every window-related test file: no host output written by hand."""
        self.assertIn('test_nfs7_tools.py', WINDOW_TESTS)
        for name in WINDOW_TESTS:
            with self.subTest(name):
                self.assertEqual(host_text_problems(HERE / name), [])

    def test_the_scan_catches_the_old_fakes(self):
        """Round 2's findings, as they were written, fail the scan."""
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        old = Path(tmp.name) / 'old_fakes_probe.py'
        old.write_text(PROBE)
        self.assertEqual(len(host_text_problems(old)), PROBE_FINDINGS, host_text_problems(old))


# Each step in the phase state the plan has it in (section 1).
WALK = [('W0', 'A'), ('W1', 'A'), ('W1b', 'A'), ('W2', 'A'), ('W3', 'B'), ('W4', 'B'), ('W5', 'B'),
        ('W5b', 'B'), ('W5c', 'C'), ('W6', 'C'), ('W7', 'C'), ('W8', 'C'), ('W9', 'C')]


class WholeWindowDryRun(unittest.TestCase):
    """W0 to W9 as dry runs on the recorded hosts, each in its phase state.
    A dry run records no outcome (W0 aside), so each step's predecessors
    are entered as passed, as the apply run would leave them."""

    def test_w0_to_w9(self):
        h = W.Hosts(self.addCleanup)
        p = h.main('plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'), '--expect-slot', '5:1')
        self.assertEqual(p.returncode, 0, p.stderr)
        snaps = {'A': 'running', 'B': 'stopped', 'C': 'C'}
        done = []
        for step, phase in WALK:
            with self.subTest(step=step, phase=phase):
                h.world(snaps[phase])
                if done:
                    (h.e / 'state.json').write_text(json.dumps({s: {'outcome': 'passed'} for s in done}))
                h.log()
                if step == 'W0':
                    p = h.main('preflight')
                elif step == 'W9':
                    p = h.main('cleanup')
                else:
                    p = h.main('run', '--step', step)
                out = p.stdout + p.stderr
                self.assertEqual(p.returncode, 0, out[-3000:])
                self.assertIn('RESULT PASS %s' % step, out)
                bad = [e['cmd'] for e in h.log() if not W.read_only(e)]
                self.assertEqual(bad, [], step)
                if step == 'W1b':
                    self.assertIn('projected', out)
                done.append(step)


if __name__ == '__main__':
    unittest.main()
