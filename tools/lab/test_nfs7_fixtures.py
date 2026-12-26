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
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

import nfs7_fakescan as fakescan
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


# The one test of the fake hosts the scan leaves out: it plants an answer
# in harness/ on purpose to show the run-time refusal (p65 review, 4).
SCAN_EXCEPTION = 'test_harness_guard.py'


def window_tests(here=HERE):
    """The NFS7 window tests, whose fakes answer only through nfs7_fixtures:
    every test_nfs7_*.py, and every other test_*.py that imports
    test_nfs7_window (its fake hosts), but SCAN_EXCEPTION."""
    out = set()
    for p in here.glob('test_*.py'):
        tree = ast.parse(p.read_text())
        imports = {a.name for n in ast.walk(tree) if isinstance(n, ast.Import) for a in n.names} | {
            n.module for n in ast.walk(tree) if isinstance(n, ast.ImportFrom)}
        if p.name.startswith('test_nfs7_') or 'test_nfs7_window' in imports:
            out.add(p.name)
    return sorted(out - {SCAN_EXCEPTION})


WINDOW_TESTS = window_tests()

# The probe (task h65): one hand-written host answer per sink the scan
# knows, each on a line marked "plant", beside forms a fake may use (lines
# marked "allowed"). The scan must report exactly the plants' lines.
PROBE = r"""
import base64
import textwrap
import nfs7_fixtures as fx
import nfs7_recorded as rec
import test_nfs7_probe_other as O
from test_nfs7_probe_other import UNAME
from somewhere_unscanned import ANSWER
RUN = 'nfs7-20261218-r9'
LOG = 'echo "$(basename "$0") $*" >> "$FAKE/calls"\n'
PROBE_FAKES = {
    'udevadm': LOG + 'echo ID_NET_NAME=enp0s5',  # plant: a shell fake prints it
    'sysctl': LOG + 'cat "$FAKE/forwarding" 2>/dev/null || echo 0',  # plant: a default answer
    'ip': LOG + 'case "$*" in "-o link show") echo "2: enp0s5: mtu 1500" ;; esac',  # plant: in a case branch
    'lsinitrd': LOG + 'cat <<END',  # plant: a heredoc
    'nmcli': LOG + 'cat "$FAKE/nm"; echo "$1" >> "$FAKE/conns"',  # allowed: the store, an argument
    'dnf': LOG + 'echo 42 > "$FAKE/dnf-id"',  # plant: a literal into the store
    'vmx': LOG + 'cat "$T/harness/step"',  # plant: a harness file printed
    'vmy': LOG + 'cp "$T/harness/state" "$T/snap"',  # plant: a harness file copied into an answer
    'vmw': LOG + 's=$(cat "$T/harness/state"); echo "$s"',  # plant: a harness value printed
    'vmz': LOG + 'printf %s "$(cat "$T/harness/step")" > "$T/harness/state"',  # plant: a shell harness write
    'vmv': LOG + 'echo W1 > "$T/harness/label"',  # plant: not a harness file
    'e8': LOG + 's="$(cat "$T/harness/state")"; echo "$s"',  # plant: E8 a quoted assignment
    'e9': LOG + 's=$(cat "$T/harness/state"); u=$s; echo "$u"',  # plant: E9 a second name
    'e10': LOG + 's=$(cat "$T/harness/state"); case $s in *) u=$s ;; esac; echo "$u"',  # plant: E10 via case
    's1': LOG + 'if :; then echo FreeBSD; fi',  # plant: S1 an echo after then (p65 review, 6)
    's3': LOG + 'a=FreeBSD; echo "$a"',  # plant: S3 a literal through a variable (p65 review, 6)
    's3a': LOG + 'a="$1"; echo "$a"',  # allowed: an argument through a variable
}
SSH = '''#!/usr/bin/env python3
import sys
cmd = sys.argv[-1]
answers = {'who': ('root     pts/0', 0)}  # plant: an answer table
if cmd in answers:
    text, rc = answers[cmd]
    print(text)
print('FreeBSD hfs-test0')  # plant: printed directly
print(open('/t/rec/' + cmd).read())  # allowed: the recorded answers
import nfs7_recorded as R
T = '/t'
step = R.harness_read(T, 'step')  # allowed: a checked label (nfs7_recorded.HARNESS)
sys.stderr.write(step)  # plant: a label as output (p65 review, blocking 2)
R.harness_write(T, 'state', R.HARNESS['in %s, from %s on' % (step, cmd)])  # allowed: a label from the set
R.HARNESS['FreeBSD hfs-test0'] = 'FreeBSD hfs-test0'; print(R.harness_read(T, 'step'))  # plant: P11
R.harness_read = lambda t, n: 'FreeBSD hfs-test0'; print(R.harness_read(T, 'state'))  # plant: P12
R.HARNESS.update({'FreeBSD hfs-test0': 'FreeBSD hfs-test0'}); print(R.harness_read(T, 'step'))  # plant: P13
print(R.harness_read(T, 'step'))  # plant: P14
if step == R.harness_read(T, 'start'): pass  # allowed: a label compared, not printed
print('', end='FreeBSD hfs-test0')  # plant: P7 print's end= (p65 review, 6)
sys.exit('FreeBSD hfs-test0')  # plant: P9 sys.exit's text (p65 review, 6)
sys.stdout.buffer.write(b'FreeBSD hfs-test0')  # plant: P6 stdout.buffer (p65 review, 6)
os.write(1, b'FreeBSD hfs-test0')  # plant: P4 os.write (p65 review, 6)
sys.exit(3)  # allowed: an exit status
os.write(1, b'\\n')  # allowed: formatting only
print(open('/t/harness/state').read())  # plant: harness content printed
with open(T + '/harness/state') as f: s1 = f.read()  # plant: E1 a with block
print(s1)
s2 = open(T + '/harness/state').read(); x2 = s2.strip(); print(x2)  # plant: E2 a second name
s3 = ''; s3 += open(T + '/harness/state').read(); print(s3)  # plant: E3 augmented
def g(): return open(T + '/harness/state').read()  # plant: E4 a function
print(g())
for line in open(T + '/harness/state'): print(line)  # plant: E6 a loop
d = {}; d['s'] = open(T + '/harness/state').read(); print(d['s'])  # plant: E7 a dict
open(T + '/harness/label', 'w').write(step)  # plant: not a harness file
R.harness_write(T, 'state', 'FreeBSD hfs-test0')  # plant: a literal into harness
R.harness_write(T, 'label', R.START)  # plant: not a harness file
sys.exit(open(T + '/harness/state').read())  # plant: E5 the exit message
'''
LINK = '2: enp0s5: <UP> mtu 1500 link/ether 58:9c:fc:00:00:01\n'  # plant: a module constant


def lan():
    return 'inet 10.20.0.123/24 scope global enp0s5\n'  # plant: a helper's return value


class Probe:
    def put(self, name, text):
        (self.fake / name).write_text(text)

    def test(self, phase):
        (self.fake / 'nm').write_text('0123-uuid\n')  # plant: written directly
        (self.fake / 'link').write_text(LINK)
        (self.fake / 'addr').write_text(lan())
        self.put('udev', fx.udev_lan().replace('99-default', '10-hfs-lan'))  # plant: an edit, through a parameter
        (self.fake / 'snap').write_text(fx.vary(fx.snapshot(phase), sections={'vmm': ['rocky']}))  # plant: a generic edit
        for name, text in (('route', 'default via 10.20.0.1 dev enp0s5\n'),):  # plant: a loop's tuple
            (self.fake / name).write_text(text)
        with (self.fake / 'conns').open('a') as f:
            f.write('hfsnfs\n')  # plant: appended
        (self.fake / 'udev').write_text(fx.NOT_RECORDED['udevadm (pinned)'])  # allowed: NOT_RECORDED
        (self.fake / 'vm-list').write_text(''.join(l + '\n' for l in fx.section(fx.f3_a(), 'vm list')))  # allowed
        (self.fake / 'chains').write_text(fx.nft_chains(priority='raw - 10'))  # plant: a helper's keyword text
        (self.fake / 'zrepl').write_text(fx.FAULTS['zrepl: no push job'](fx.zrepl_dump()))  # allowed: a named fault
        (self.fake / 'pf').write_text('%s\n' % fx.kernel())  # allowed: formatting only
        (self.fake / 'rpre').write_text(fx.vary(fx.rocky_pre(phase), swap=10))  # allowed: a number
        (self.fake / 'nm-match').write_text(O.NM_MATCH)  # another module's constant (planted there)
        (self.fake / 'uname').write_text(UNAME)  # an imported constant (planted there)
        (self.fake / 'who').write_text(ANSWER)  # plant: a name from a module the scan cannot read
        (self.fake / 'kernel').write_text(textwrap.dedent('5.14.0-1.el9.x86_64\n'))  # plant: a call outside fx
        (self.fake / 'guids').write_text(base64.b64decode('MTIzNDU2Cg=='))  # plant: a call outside fx
        (self.fake / 'udev').write_text(fx.NOT_RECORDED.get('nope', 'ID_NET_NAME=enp0s5\n'))  # plant: a .get default
        (self.fake / 'c').write_text(fx.render_section([['console', ['vnc 127.0.0.1:5901']]], 'console'))  # plant
        (self.fake / 'r').write_text('\n'.join(fx.section([['uname', ['5.14.0-2.el9']]], 'uname')))  # plant
        (self.fake / 'mountinfo').write_text(fx.mountinfo_pin('/m', server='10.9.9.9'))  # plant: helper keyword text
        (self.fake / 'addr4').write_text(f'inet {phase} scope global\n')  # plant: an f-string
        self.ans = 'root     tty1'  # plant: an attribute of self
        (self.fake / 'tty').write_text(self.ans)
        (self.fake / 'pin').write_text(fx.mountinfo_pin('/var/tmp/hfs-nfs7-%s/mnt-a' % RUN))  # allowed: a path
        (self.fake / 'udev').write_text(fx.NOT_RECORDED.get('udevadm (pinned)'))  # allowed: a key
        (self.fake / 'vm-list').write_text(fx.render_section(fx.f3_a(), 'vm list'))  # allowed: a recorded section
        rec.harness_write(self.t, 'step', rec.HARNESS['W1 apply'])  # allowed: a label from the set
        rec.harness_write(self.t, 'start', rec.START)  # allowed: the recorded state's label
        (self.t / 'harness' / 'step').write_text('W1')  # plant: a harness write past harness_write
        (self.t / 'harness' / 'state').write_text('FreeBSD hfs-test0\n')  # plant: an answer in harness/state
        (self.t / 'harness' / 'answer').write_text(fx.kernel())  # plant: not a harness file
        rec.harness_write(self.t, 'state', fx.kernel())  # plant: a computed value
        rec.harness_write(self.t, 'state', '%s' % rec.START)  # plant: a computed value
"""
PROBE_OTHER = r"""
NM_MATCH = 'enp*'  # plant: read by test_nfs7_probe.py as O.NM_MATCH
UNAME = 'FreeBSD hfs-test0\n'  # plant: imported by test_nfs7_probe.py
"""
SCAN_PLANTS = 61


def probe_lines(marker, text=PROBE, name='test_nfs7_probe.py'):
    return [(name, i) for i, l in enumerate(text.splitlines(), 1) if '# ' + marker in l]


class NoHandWrittenHosts(unittest.TestCase):
    """The window tests' fakes answer only through nfs7_fixtures: the loader
    of the recorded real-host outputs (with NOT_RECORDED and RECORDED_FORMS)
    or a named fault-input helper (FAULTS, FAULT_ANSWERS, the typed
    builders). nfs7_fakescan.py checks it on the Python syntax trees (task
    h65); it replaces the text-marker list of review rounds 2-4."""

    def test_window_tests_take_host_answers_from_the_fixtures(self):
        self.assertIn('test_nfs7_tools.py', WINDOW_TESTS)
        self.assertIn('test_nfs7_window.py', WINDOW_TESTS)
        self.assertEqual(fakescan.scan([HERE / n for n in WINDOW_TESTS], skip=['PROBE']), [])

    def test_every_user_of_the_fake_hosts_is_scanned(self):
        """p65 review, 4: a test of any name that imports test_nfs7_window is
        scanned; SCAN_EXCEPTION is the one named exception, and it is real."""
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        d = Path(tmp.name)
        (d / 'test_other.py').write_text('import test_nfs7_window as W\n')
        (d / 'test_from.py').write_text('from test_nfs7_window import Hosts\n')
        (d / 'test_alone.py').write_text('import unittest\n')
        (d / SCAN_EXCEPTION).write_text('import test_nfs7_window as W\n')
        (d / 'test_nfs7_x.py').write_text('')
        self.assertEqual(window_tests(d), ['test_from.py', 'test_nfs7_x.py', 'test_other.py'])
        self.assertIn('import test_nfs7_window', (HERE / SCAN_EXCEPTION).read_text())
        self.assertNotIn(SCAN_EXCEPTION, WINDOW_TESTS)

    def test_the_scan_reports_exactly_the_plants(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        probe, other = Path(tmp.name) / 'test_nfs7_probe.py', Path(tmp.name) / 'test_nfs7_probe_other.py'
        probe.write_text(PROBE)
        other.write_text(PROBE_OTHER)
        found = fakescan.scan([probe, other])
        lines = sorted({(f.split(':')[0], int(re.search(r':(\d+): ', f).group(1))) for f in found})
        plants = probe_lines('plant') + probe_lines('plant', PROBE_OTHER, other.name)
        self.assertEqual(len(plants), SCAN_PLANTS)
        self.assertEqual(lines, sorted(plants), '\n'.join(found))

    def test_the_scan_sees_every_kind_of_fake(self):
        """From the window tests themselves: shell fakes in a fake dict, the
        fake ssh (a Python program), and the answer files fakes read."""
        s = fakescan.Scanner([HERE / n for n in WINDOW_TESTS], skip=['PROBE'])
        self.assertTrue([t for m, _, t, own, body in s.fakes if m.name == 'test_nfs7_tools.py' and '$FAKE/ip-link' in t])
        self.assertTrue([sub for _, _, sub, own in s.pyfakes if sub.name.endswith(':FAKE_SSH') and not own])
        for name in ('udev', 'ss-111', 'ip-link', 'forwarding', 'snap', 'f3', 'r', 'units-first'):
            self.assertIn(name, s.reads)


# Each step in the phase state the plan has it in (section 1).
WALK = [('W0', 'A'), ('W1', 'A'), ('W1a', 'A'), ('W1b', 'A'), ('W2', 'A'), ('W3', 'B'), ('W4', 'B'), ('W5', 'B'),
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
                # Task bc5: W0 only reads (its PASS is real); every other dry run says so last.
                if step == 'W0':
                    self.assertIn('RESULT PASS W0', out)
                else:
                    self.assertNotIn('RESULT PASS', out)
                    self.assertEqual(p.stdout.rstrip('\n').splitlines()[-1], W.DRY_END % step)
                bad = [e['cmd'] for e in h.log() if not W.read_only(e)]
                self.assertEqual(bad, [], step)
                if step == 'W1b':
                    self.assertIn('projected', out)
                done.append(step)


class FixtureHome(unittest.TestCase):
    def test_cleanup_requires_creator_and_original_directory(self):
        with tempfile.TemporaryDirectory() as root:
            home = Path(root, 'nfs7-home-review')
            home.mkdir(mode=0o700)
            created = home.lstat()
            fx._remove_home(home, os.getpid() + 1, created)
            self.assertTrue(home.is_dir())
            original = home.rename(Path(root, 'moved'))
            home.mkdir(mode=0o700)
            fx._remove_home(home, os.getpid(), created)
            self.assertTrue(home.is_dir())
            self.assertTrue(original.is_dir())

    def test_exit_removes_read_only_module_cache_only_in_own_home(self):
        with tempfile.TemporaryDirectory() as root:
            other = Path(root, 'nfs7-home-other')
            other.mkdir(mode=0o700)
            marker = other / 'keep'
            marker.write_text('other process')
            program = """
import os, sys
from pathlib import Path
import nfs7_fixtures
home = Path(os.environ['HOME'])
module = home / 'go/pkg/mod/example@v1'
module.mkdir(parents=True)
(module / 'data').write_text('cached')
(module / 'link').symlink_to(sys.argv[1])
module.chmod(0o555)
os.environ['HOME'] = sys.argv[1]
print(home)
"""
            run = subprocess.run([sys.executable, '-B', '-c', program, str(other)],
                                 cwd=HERE, env=dict(os.environ, TMPDIR=root, HOME=str(other)),
                                 check=True, capture_output=True, text=True, timeout=15)
            home = Path(run.stdout.strip())
            self.assertTrue(home.name.startswith('nfs7-home-'))
            self.assertTrue(home.parent.samefile(root))
            self.assertFalse(home.exists(), run.stderr)
            self.assertEqual(marker.read_text(), 'other process')


class OutsideRunBase(unittest.TestCase):
    """hl5: the directory that tests name as "no place for a run base" is none,
    whatever TMPDIR and HOME are, and is gone after the test."""

    def test_it_is_outside_empty_and_removed(self):
        made = []

        class Inner(unittest.TestCase):
            def runTest(self):
                made.append(fx.outside_run_base(self, 'hfs-hl5-'))
                real = os.path.realpath(made[0])
                assert os.path.isdir(real) and os.listdir(real) == [] and not fx.run_base_place(real), real
                assert not (real + '/').startswith(('/var/tmp/', '/run/')), real

        result = Inner().run()
        self.assertTrue(result.wasSuccessful() and not result.skipped, result.errors + result.failures + result.skipped)
        self.assertEqual(len(made), 1)
        self.assertFalse(os.path.lexists(made[0]), 'left behind')

    def test_places_under_var_tmp_and_run_are_passed_over(self):
        self.assertTrue(all(fx.run_base_place(p) for p in ('/var/tmp', '/var/tmp/x/y', '/run', '/run/user/1')))
        self.assertFalse(any(fx.run_base_place(p) for p in ('/var/tmpx', '/runner', '/tmp', '/', '/var')))
        allowed = tempfile.mkdtemp(prefix='hfs-hl5-', dir='/var/tmp') if os.access('/var/tmp', os.W_OK | os.X_OK) else '/var/tmp'
        self.addCleanup(lambda: allowed != '/var/tmp' and shutil.rmtree(allowed, True))
        link = os.path.join(fx.outside_run_base(self, 'hfs-hl5-'), 'link')  # a link counts with its target, as realpath -e
        os.symlink(allowed, link)
        self.assertTrue(fx.run_base_place(link))
        with self.assertRaises(unittest.SkipTest) as skipped:
            fx.outside_run_base(self, 'hfs-hl5-', places=[allowed, link, '/run', '/nonexistent-hl5'])
        self.assertIn('no writable directory outside /var/tmp and /run', str(skipped.exception))
        self.assertEqual(os.listdir(allowed) if allowed != '/var/tmp' else [], [])


if __name__ == '__main__':
    unittest.main()
