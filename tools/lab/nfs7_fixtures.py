"""Fake-host fixtures for the NFS7 window tests, built from W0's recording.

The fake f3 and Rocky answer with what W0 really read on 2026-12-18 (run
nfs7-20261218-r1, docs/lab/results/20261218-nfs7/W0-preflight/; nothing
secret in it), not with hand-written strings. Three phase states of the
window plan (docs/lab/NFS7-window-plan.md section 1):

- A: Rocky runs (W0, W1, W1b; Rocky as W0 found it).
- B: Rocky stopped, hfs-test0 the only lab VM that may run (W2-W5); with
  guest=True hfs-test0 runs (W5's guest test).
- C: Rocky after W5b's restart: network1 at 0:5:1, enp0s5 pinned (W5b-W9).

A is the recording with the edits A1-A3; B and C are derived from A by
the edits below. Every edit is listed in EDITS and applied only by the
functions in this file, so the consistency test (test_nfs7_fixtures.py)
can hold each fixture against the recording: a section no edit names must
equal the recorded one, and an edited section must keep what the edit
does not name. Answers the recording does not hold (the guest, `who`) are
listed in NOT_RECORDED.
"""
from pathlib import Path
import re

HERE = Path(__file__).resolve().parent
REC = HERE.parent.parent / 'docs/lab/results/20261218-nfs7/W0-preflight'
GIB = 1 << 30

# f3_snapshot's sections, in its order (nfs7-window.sh).
SNAP_SECTIONS = ('vm list', 'vmm', 'swap', 'sysctl', 'daemons', 'sockstat')
LAN_MAC = '58:9c:fc:4c:38:84'   # rocky.conf network0_mac, recorded
NIC_MAC = '58:9c:fc:0a:55:02'   # plan.json mac, recorded
ROCKY_PID_C = '61234'           # Rocky's bhyve pid after W5b's start: unknown, any number
GUEST_PID = '62345'             # hfs-test0's bhyve pid in W5: unknown, any number

EDITS = {
    'A1': ('A', 'zrepl', "f3.txt's 07:29 dump caught f2's outage; W0's re-read at 07:37 "
           "(zrepl-full-0737.txt, Status: done) replaces it"),
    'A2': ('A', 'console', "new preflight section, made the way f3_preflight makes it from the recorded "
           "f3.txt: the last 'bhyve console:' line of vm-bhyve.log, `vnc 127.0.0.1:5900` if the listen "
           "section has it; the `ls -l /dev/nmdm-rocky.1B` line was not recorded and is left out"),
    'A3': ('A', 'free', "rocky-alias.txt's last line `rc=0` is the operator's note, not tool output: dropped"),
    'B1': ('B', 'vm list', 'rocky Running (53521) -> Stopped, its VNC column 127.0.0.1:5900 -> - '
           '(vm list shows VNC only for a running VM)'),
    'B2': ('B', 'vmm', 'rocky dropped (no context left)'),
    'B3': ('B', 'sysctl', "v_free_count + Rocky's 12G (vm list MEMORY) in pages: its memory returns"),
    'B4': ('B', 'listen', "bhyve's 127.0.0.1:5900 line dropped (Rocky's VNC ends with it)"),
    'B5': ('B', 'console', 'the vnc line dropped (from B4)'),
    'B6': ('B guest', 'vm list', 'hfs-test0 Stopped -> Running (GUEST_PID)'),
    'B7': ('B guest', 'vmm', 'hfs-test0 added'),
    'B8': ('B guest', 'sysctl', "v_free_count - hfs-test0's 2G (vm list MEMORY) in pages"),
    'C1': ('C', 'vm list', 'rocky Running (53521) -> Running (ROCKY_PID_C)'),
    'C2': ('C', 'switch list', 'an hfsnfs row (W3 switch-apply), in hfslab\'s format, 172.31.254.1/24'),
    'C3': ('C', 'rocky.conf', 'network1_mac, network1_switch, network1_type (W3 nic-apply), sorted as sysrc -a sorts'),
    'C4': ('C', 'vm-bhyve.log', "a copy of the last recorded 'bhyve devices:' line with network1 "
           "inserted after network0 at network0's slot, function 1 (vm-bhyve 1.7.5, B1)"),
    'C5': ('C', 'addr', 'the new NIC, enp0s5f1 DOWN, no address (before W5c); enp0s5 keeps its name (W1 pin)'),
    'C6': ('C', 'ip -br link', 'not recorded: made from the addr section names and the recorded MACs'),
}

NOT_RECORDED = {
    'who': 'root pts/0\n',
    'uname -a@hfs-test0': 'FreeBSD hfs-test0\n',
    'nmdm': 'crw-rw----  1 root  dialer  0x9b Dec 17 12:27 /dev/nmdm-rocky.1B\n',
}


def recorded(name):
    return (REC / name).read_text()


def parse(text):
    """[[name, [lines]]]; lines before the first `== ` header (a recording's
    own comment) are dropped."""
    secs = []
    for line in text.splitlines():
        if line.startswith('== '):
            secs.append([line[3:], []])
        elif secs:
            secs[-1][1].append(line)
    return secs


def render(secs):
    return ''.join('== %s\n' % n + ''.join(l + '\n' for l in body) for n, body in secs)


def section(secs, name):
    for n, body in secs:
        if n == name:
            return body
    raise KeyError(name)


def _put(secs, name, body):
    for s in secs:
        if s[0] == name:
            s[1] = body
            return
    secs.append([name, body])


def _vm(secs, name, state):
    rows = section(secs, 'vm list')
    for i, row in enumerate(rows):
        if row.split()[:1] == [name]:
            old = re.search(r'(Stopped|Running \(\d+\))\s*$', row).group(1)
            rows[i] = row[:len(row) - len(old)] + state if row.endswith(old) else row.replace(old, state)
            return
    raise KeyError(name)


def _memory_pages(secs, vm):
    size = next(r.split()[4] for r in section(secs, 'vm list') if r.split()[0] == vm)
    page = int(next(l.split()[1] for l in section(secs, 'sysctl') if l.startswith('hw.pagesize:')))
    return int(size.rstrip('G')) * GIB // page


def _free(secs, delta):
    rows = section(secs, 'sysctl')
    for i, l in enumerate(rows):
        if l.startswith('vm.stats.vm.v_free_count:'):
            rows[i] = 'vm.stats.vm.v_free_count: %d' % (int(l.split()[1]) + delta)


def _console(secs):
    log = [l for l in section(secs, 'vm-bhyve.log') if 'bhyve console:' in l]
    vnc = [l for l in section(secs, 'listen') if l.split()[5:6] == ['127.0.0.1:5900']]
    return log[-1:] + (['vnc 127.0.0.1:5900'] if vnc else [])


def _copy(secs):
    return [[n, list(b)] for n, b in secs]


def f3_a():
    """A: f3.txt as recorded, A1 and A2 applied."""
    secs = parse(recorded('f3.txt'))
    _put(secs, 'zrepl', section(parse(recorded('zrepl-full-0737.txt')), 'zrepl'))   # A1
    _put(secs, 'console', _console(secs))                                            # A2
    return secs


def rocky_a():
    """A: rocky-alias.txt (W0's Rocky read with the same pinned key), A3."""
    secs = parse(recorded('rocky-alias.txt'))
    free = section(secs, 'free')
    if free and free[-1] == 'rc=0':
        free.pop()                                                                   # A3
    return secs


def f3_b(guest=False):
    secs = _copy(f3_a())
    pages = _memory_pages(secs, 'rocky')
    _vm(secs, 'rocky', 'Stopped')                                                    # B1
    rows = section(secs, 'vm list')
    rows[:] = [r.replace('127.0.0.1:5900', '-'.ljust(14)) if r.startswith('rocky ') else r for r in rows]
    _put(secs, 'vmm', [l for l in section(secs, 'vmm') if l != 'rocky'])             # B2
    _free(secs, pages)                                                               # B3
    _put(secs, 'listen', [l for l in section(secs, 'listen') if '127.0.0.1:5900' not in l])  # B4
    _put(secs, 'console', _console(secs))                                            # B5
    if guest:
        _vm(secs, 'hfs-test0', 'Running (%s)' % GUEST_PID)                           # B6
        section(secs, 'vmm').append('hfs-test0')                                     # B7
        _free(secs, -_memory_pages(secs, 'hfs-test0'))                               # B8
    return secs


def _devices_c(line):
    """C4: network1 after network0, at network0's slot, function 1."""
    m = re.search(r'-s (\d+):(\d+):(\d+),virtio-net,tap0,mac=\S+', line)
    nic = '-s %s:%s:%d,virtio-net,tap1,mac=%s' % (m.group(1), m.group(2), int(m.group(3)) + 1, NIC_MAC)
    return line[:m.end()] + ' ' + nic + line[m.end():]


def f3_c():
    secs = _copy(f3_a())
    _vm(secs, 'rocky', 'Running (%s)' % ROCKY_PID_C)                                 # C1
    sw = section(secs, 'switch list')
    lab = next(r for r in sw if r.startswith('hfslab '))
    sw.append('hfsnfs' + lab[6:].replace('vm-hfslab', 'vm-hfsnfs')
              .replace('172.31.253.1/24', '172.31.254.1/24'))                       # C2
    conf = section(secs, 'rocky.conf')
    conf += ['network1_mac: %s' % NIC_MAC, 'network1_switch: hfsnfs', 'network1_type: virtio-net']
    conf.sort()                                                                      # C3
    log = section(secs, 'vm-bhyve.log')
    log.append(_devices_c([l for l in log if 'bhyve devices:' in l][-1]))           # C4
    return secs


def rocky_c():
    secs = _copy(rocky_a())
    section(secs, 'addr').append('enp0s5f1         DOWN           ')                  # C5
    return secs


def ip_link_c():
    """C6: `ip -br link` after W5b (not recorded)."""
    macs = {'lo': '00:00:00:00:00:00', 'enp0s5': LAN_MAC, 'wg0': '', 'enp0s5f1': NIC_MAC}
    rows = []
    for l in section(rocky_c(), 'addr'):
        name, state = l.split()[:2]
        rows.append('%-16s %-14s %s' % (name, state, macs[name]))
    return '\n'.join(rows) + '\n'


PHASES = {'A': f3_a, 'B': f3_b, 'B guest': lambda: f3_b(True), 'C': f3_c}


def f3_pre(phase='A'):
    """f3_preflight's output in PHASE."""
    return render(PHASES[phase]())


def rocky_pre(phase='A'):
    return render(rocky_c() if phase == 'C' else rocky_a())


def snapshot(phase):
    """f3_snapshot's output in PHASE: its sections, cut from the preflight."""
    secs = PHASES[phase]()
    return render([[n, section(secs, n)] for n in SNAP_SECTIONS])


def devices_line(phase):
    """The last `bhyve devices:` line of Rocky's vm-bhyve.log in PHASE."""
    return [l for l in section(PHASES[phase](), 'vm-bhyve.log') if 'bhyve devices:' in l][-1] + '\n'


def zrepl_dump():
    """`zrepl status --mode dump` as W0 re-read it (07:37, done)."""
    return render([['zrepl', section(f3_a(), 'zrepl')]]).split('\n', 1)[1]


def kernel():
    return section(rocky_a(), 'uname')[0]


def guids():
    """{dataset under zroot/bhyve/: guid}, f3 and f2 equal (guids-0733.txt)."""
    out = {}
    for l in recorded('guids-0733.txt').splitlines():
        m = re.match(r'^(\S+)@\S+ f3=(\d+) f2=(\d+) MATCH$', l)
        if m and m.group(2) == m.group(3):
            out[m.group(1)] = m.group(2)
    return out


def vary(text, *, vm=None, swap=None, sysctl=None, sections=None, add=None):
    """Test variations of a snapshot or preflight TEXT, the only hand edits
    outside EDITS; each test names the host fault it stands for. vm: {name:
    state}; swap: used KiB; sysctl: {key: value}; sections: {name: lines}
    replacing a section; add: {name: lines} appended to a section."""
    secs = parse(text)
    for name, state in (vm or {}).items():
        _vm(secs, name, state)
    if swap is not None:
        rows = section(secs, 'swap')
        f = rows[1].split()
        rows[1] = rows[1].replace(' %s ' % f[2], ' %s ' % swap, 1)
    for key, value in (sysctl or {}).items():
        rows = section(secs, 'sysctl')
        assert any(l.startswith(key + ':') for l in rows), key
        rows[:] = [('%s: %s' % (key, value)) if l.startswith(key + ':') else l for l in rows]
    for name, lines in (sections or {}).items():
        _put(secs, name, list(lines))
    for name, lines in (add or {}).items():
        section(secs, name).extend(lines)
    return render(secs)


def mem_available(text):
    """Section 2's available memory of a snapshot, as the driver computes it."""
    s = {l.split(':')[0]: int(l.split()[1]) for l in section(parse(text), 'sysctl')}
    above = max(0, s['kstat.zfs.misc.arcstats.size'] - s['kstat.zfs.misc.arcstats.c_min'])
    return (s['vm.stats.vm.v_free_count'] + s['vm.stats.vm.v_inactive_count']) * s['hw.pagesize'] + above
