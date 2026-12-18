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
import json
import re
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
        out.append('%s: v_free_count %s, expected %d from the VMs that changed' % (phase, s['vm.stats.vm.v_free_count'], want))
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
    nics = re.findall(r'-s (0:\d+:\d+),virtio-net,(tap\d),mac=(\S+?)[ \]]', devices[-1])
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
            'slot': (lambda s: fx.section(s, 'vm-bhyve.log').append(
                fx.devices_line('A').strip().replace('-s 0:6:0', '-s 0:6:0,virtio-net,tap1,mac=%s -s 0:7:0' % PLAN['mac'])),
                'devices line'),
            'memory': (lambda s: fx.vary(fx.render(s)) and fx.section(s, 'sysctl').__setitem__(
                2, 'vm.stats.vm.v_free_count: 3670016'), 'v_free_count'),
            'swap': (lambda s: fx._put(s, 'swap', ['Device 1K-blocks Used Avail Capacity', '/dev/ada0p3 4194304 0 4194304 0%']),
                     'swap'),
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
        """What the recording cannot give (the guest, `who`, the nmdm line)
        is named in NOT_RECORDED, and nothing there is in the recording."""
        rec = ''.join(fx.recorded(f.name) for f in fx.REC.iterdir())
        for name, text in fx.NOT_RECORDED.items():
            with self.subTest(name):
                self.assertNotIn(text.strip(), rec)


class NoHandWrittenHosts(unittest.TestCase):
    def test_window_tests_take_host_state_from_the_fixtures(self):
        """No vm list, sysctl, devices line, zrepl status or Rocky read is
        written in the window tests: a string literal holding such a marker
        must be a verbatim excerpt of the recording (or the driver's own
        text, a command it sends); variations go through fx.vary."""
        rec = ''.join(fx.recorded(f.name) for f in fx.REC.iterdir())
        driver = (HERE / 'nfs7-window.sh').read_text()
        markers = ('== vm list', '== vmm', '== sysctl', '== zrepl', '== uname', '== console', 'bhyve devices:',
                   'Status: done', 'v_free_count:', '741.33.1')
        literal = re.compile(r"'(?:[^'\\\n]|\\.)*'" + r'|"(?:[^"\\\n]|\\.)*"')
        for name in ('test_nfs7_window.py', 'test_nfs7_blockers.py'):
            with self.subTest(name):
                bad = []
                for m in literal.finditer((HERE / name).read_text()):
                    try:
                        value = ast.literal_eval(m.group(0))
                    except (SyntaxError, ValueError):
                        continue
                    own = re.sub(r'\\(.)', r'\1', value.replace('heredoc:', '', 1))  # a kind or a call regex
                    if any(k in value for k in markers) and value not in rec and own not in driver:
                        bad.append(value)
                self.assertEqual(bad, [])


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
