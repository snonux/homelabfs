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
does not name. Answers the recording does not hold (the guest) are
listed in NOT_RECORDED. W0's second fill (r2, REC_R2) adds what r1 lacked:
Rocky's `who` over the tools' ssh (empty) and the nmdm device line.
"""
from pathlib import Path
import atexit
import json
import os
import pwd
import re
import shutil
import tempfile


def _remove_home(home, owner, created):
    """Only the creating process removes its own fixture directory."""
    if os.getpid() != owner:
        return
    try:
        current = os.lstat(home)
    except FileNotFoundError:
        return
    if not os.path.samestat(created, current):
        return
    # Go leaves read-only directories under $HOME/go/pkg/mod. Unlinking
    # their contents requires write access on the directories, not files.
    for _, _, _, fd in os.fwalk(home, follow_symlinks=False):
        if not os.fstat(fd).st_mode & 0o200:
            os.fchmod(fd, 0o700)
    shutil.rmtree(home)


# The drivers take the lock of fence-owed.sh in $HOME (task vc5): no test uses
# the user's, and two test processes never share one.
_home = tempfile.mkdtemp(prefix='nfs7-home-')
atexit.register(_remove_home, _home, os.getpid(), os.lstat(_home))
os.environ['HOME'] = _home

HERE = Path(__file__).resolve().parent


def run_base_place(path):
    """True where the drivers allow a run base: the real path is /var/tmp,
    /run or below one (safe_run_base in nfs-guard.sh)."""
    return (os.path.realpath(path) + '/').startswith(('/var/tmp/', '/run/'))


def outside_run_base(test, prefix, places=None):
    """A new, empty directory that is surely no place for a run base (task
    hl5), removed when the test ends. Neither TMPDIR nor HOME says where: this
    module's HOME is a temporary directory, and both may lie under /var/tmp
    or /run, where a base is allowed. The first of the user's real home, /tmp,
    /dev/shm and this checkout that resolves elsewhere and takes a directory
    is used; without one the test is skipped and says so."""
    if places is None:
        places = [pwd.getpwuid(os.getuid()).pw_dir, '/tmp', '/dev/shm', str(HERE)]
    for place in places:
        real = os.path.realpath(place)
        if run_base_place(real) or not os.path.isdir(real):
            continue
        try:
            made = tempfile.mkdtemp(prefix=prefix, dir=real)
        except OSError:
            continue
        test.addCleanup(shutil.rmtree, made, True)
        return made
    test.skipTest('no writable directory outside /var/tmp and /run among %s' % ', '.join(places))
REC = HERE.parent.parent / 'docs/lab/results/20261218-nfs7/W0-preflight'
REC_R2 = HERE.parent.parent / 'docs/lab/results/20261218-nfs7-r2/W0-preflight'
REC_R3 = HERE.parent.parent / 'docs/lab/results/20261218-nfs7-r3'
GIB = 1 << 30

# f3_snapshot's sections, in its order (nfs7-window.sh).
SNAP_SECTIONS = ('vm list', 'vmm', 'swap', 'sysctl', 'daemons', 'sockstat')
LAN_MAC = '58:9c:fc:4c:38:84'   # rocky.conf network0_mac, recorded
NIC_MAC = '58:9c:fc:0a:55:02'   # plan.json mac, recorded
NIC_IF = 'enp0s5f1'            # network1's name after W5b (C5): net_id's name for 0:5:1, derived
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
    'C2': ('C', 'switch list', "an hfsnfs row (W1a switch-apply), in hfslab's format, no address: '-', as the "
           "recorded row prints an unset PORTS (fill r8)"),
    'C3': ('C', 'rocky.conf', 'network1_mac, network1_switch, network1_type (W3 nic-apply), sorted as sysrc -a sorts'),
    'C4': ('C', 'vm-bhyve.log', "a copy of the last recorded 'bhyve devices:' line with network1 "
           "inserted after network0 at network0's slot, function 1 (vm-bhyve 1.7.5, B1)"),
    'C5': ('C', 'addr', 'the new NIC, enp0s5f1 DOWN, no address (before W5c); enp0s5 keeps its name (W1 pin)'),
    'C6': ('C', 'ip -br link', 'not recorded: made from the addr section names and the recorded MACs'),
    'A4': ('A', 'keep', "new f3 preflight section (B5): empty, as r1's run dirs section (no hfs-nfs7-* on f3)"),
    'A5': ('A', 'run dirs', "new Rocky preflight section (B5): empty; r1 recorded no hfs-nfs7-* on Rocky"),
    'A6': ('A', 'keep', 'new Rocky preflight section (B5): empty (from A5)'),
    'A7': ('A', 'run dir entries', 'new preflight section on f3 and Rocky (B6): empty, as their run dirs (A4, A5)'),
    'A8': ('A', 'links', "new Rocky section (B6): NOT_RECORDED 'B6 reads (r1)', from the addr names and recorded MACs"),
    'A9': ('A', 'units', "new Rocky section (B6): NOT_RECORDED 'B6 reads (r1)': a boot without the private card"),
    'A10': ('A', 'nm config', "new Rocky section (B6): NOT_RECORDED 'B6 reads (r1)'"),
    'A11': ('A', 'nft tables', "new Rocky section (B6): the table line of the recorded nft ruleset"),
    'A12': ('A', 'firewalld zone', "new Rocky section (B6): NOT_RECORDED 'B6 reads (r1)', the zone the recorded ruleset falls back to"),
    'A13': ('A', 'mount helper', "new Rocky section (B6): NOT_RECORDED 'B6 reads (r1)': no mount.nfs (nfs-utils not installed), the kernel's nfs module"),
    'A14': ('A', 'hosts 172.31.254', "new Rocky section (B6): NOT_RECORDED 'B6 reads (r1)'"),
    'A15': ('A', 'port 111', 'new Rocky section (B6): empty (r2 recorded nothing on port 111)'),
    'A16': ('A', 'tools', "new f3 and Rocky section (B6 round 2): 'ok' for each of the driver's ROCKY_TOOLS / F3_TOOLS"),
    'A17': ('A', 'python modules', "new Rocky section (B6 round 2): 'ok', the import of PY_MODULES"),
    'A19': ('A', 'nft table', "new Rocky section (r7 review B1): 'ok', nft -c on W5c's table"),
    'A20': ('A', 'jail facts', "new f3 section (fill r8, B3): NOT_RECORDED 'jail facts (f3)': the facts the task record "
            "of a55 states as read on f3, in f3_preflight's form, with f3.txt's own interface names"),
    'A18': ('A', 'var tmp', "new f3 and Rocky section (B6 round 2): realpath /var/tmp, then df; Rocky's df row from "
            "20261216-zq3-r39 rocky-disk (recorded), f3's built from r35's zfs list in the recorded df -k form"),
}

NOT_RECORDED = {}    # filled at the end of this file (_not_recorded), from recorded values
RECORDED_FORMS = {}  # likewise: answers in another command's form, each line a recorded excerpt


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


def render_section(secs, name):
    """Section NAME of SECS alone, rendered (one section of a read)."""
    return render([[name, section(secs, name)]])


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
    _put(secs, 'keep', [])                                                           # A4
    _put(secs, 'run dir entries', [])                                                # A7
    _f3_tools(secs)                                                                  # A16, A18
    return secs


def rocky_a():
    """A: rocky-alias.txt (W0's Rocky read with the same pinned key), A3."""
    secs = parse(recorded('rocky-alias.txt'))
    free = section(secs, 'free')
    if free and free[-1] == 'rc=0':
        free.pop()                                                                   # A3
    _put(secs, 'run dirs', [])                                                       # A5
    _put(secs, 'keep', [])                                                           # A6
    _put(secs, 'run dir entries', [])                                                # A7
    for name, body in parse(NOT_RECORDED['B6 reads (r1)']):                          # A8-A15
        _put(secs, name, body)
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


# A NIC on a `bhyve devices:` line: slot, tap, MAC.
DEVICE_NIC = re.compile(r'-s (0:\d+:\d+),virtio-net,(tap\d),mac=(\S+?)[ \]]')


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
              .replace('172.31.253.1/24', '-'.ljust(len('172.31.253.1/24'))))       # C2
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


# --- Answers W0 did not record ------------------------------------------------------------
#
# The tool tests need host answers W0 never read (other forms of a command,
# states after a change, the guest, the rehearsal workstation). Each entry
# below is built from recorded values (rocky-alias.txt, rocky-extra.txt,
# f3.txt, plan.json) wherever one exists; what has no recorded source says
# so in its comment. A test takes these from here, never from its own text.
# Templates hold @NAME@ placeholders a fake fills at run time.

PLAN = json.loads((REC.parent / 'plan.json').read_text())
F3_IP = PLAN['f3'].split('/')[0]
ROCKY_IP = PLAN['rocky'].split('/')[0]
RUNNING = None  # set below: Rocky's recorded "Running (pid)" state


def lan():
    """Rocky's LAN facts, all recorded: interface, address, MAC, the NM
    connection (name, UUID) and its binding (interface name, no MAC)."""
    r, extra = rocky_a(), parse(recorded('rocky-extra.txt'))
    name, state, addr = section(r, 'addr')[1].split()[:3]
    conn = next(l.split(':') for l in section(r, 'nmcli') if l.split(':')[3:4] == [name])
    bind = section(extra, 'nm enp0s5 binding')
    return {'if': name, 'state': state, 'addr': addr, 'ip': addr.split('/')[0], 'mac': LAN_MAC,
            'conn': conn[0], 'uuid': conn[1], 'bind_if': bind[1], 'bind_mac': bind[2],
            'route_default': section(r, 'route')[0].rstrip()}


def udev_lan(link_file=None):
    """`udevadm info -q property` of the LAN NIC: recorded (rocky-extra.txt);
    LINK_FILE replaces ID_NET_LINK_FILE (the state after W1's pin and reboot)."""
    lines = section(parse(recorded('rocky-extra.txt')), 'udev naming')
    if link_file:
        lines = [('ID_NET_LINK_FILE=' + link_file) if l.startswith('ID_NET_LINK_FILE=') else l for l in lines]
    return ''.join(l + '\n' for l in lines)


def rocky_conf_file():
    """rocky.conf as the file holds it (key="value"), from the recorded `sysrc -a`."""
    return ''.join('%s="%s"\n' % tuple(l.split(': ', 1)) for l in section(f3_a(), 'rocky.conf'))


def rocky_conf_file_c():
    """rocky.conf in file form after W3's nic-apply (phase C, edit C3)."""
    return ''.join('%s="%s"\n' % tuple(l.split(': ', 1)) for l in section(f3_c(), 'rocky.conf'))


def vm_bhyve_log():
    return ''.join(l + '\n' for l in section(f3_a(), 'vm-bhyve.log'))


def vm_list(phase):
    return ''.join(l + '\n' for l in section(PHASES[phase](), 'vm list'))


def nft_chains(priority=None, drop_priority=False):
    """`nft -a list chains` on Rocky: the table, chain and type lines of the
    recorded ruleset (firewalld only). PRIORITY replaces filter_FORWARD's
    priority, DROP_PRIORITY removes it: the refusal variations."""
    out, chain = [], None
    for l in section(rocky_a(), 'nft'):
        t = l.strip()
        if t.startswith('chain '):
            chain = t.split()[1]
        if t.startswith(('table ', 'chain ', 'type ')) or t == '}':
            if t.startswith('type ') and chain == 'filter_FORWARD':
                if priority:
                    l = re.sub(r'priority [^;]+;', 'priority %s;' % priority, l)
                if drop_priority:
                    l = re.sub(r' priority [^;]+;', ';', l)
            out.append(l)
    return '\n'.join(out) + '\n'


def dnf_listing(dep='gssproxy', repo='baseos', section_name='Installing dependencies:'):
    """`dnf --assumeno install nfs-utils`: not recorded. nfs-utils' version
    and repository are the recorded `dnf -C list available` ones; one
    dependency line (gssproxy, which el9's nfs-utils requires) for the
    refusal variations (DEP, REPO, SECTION_NAME). The dependency's version
    is not recorded: it carries nfs-utils' recorded one (the tool reads
    names, repositories and sections, not versions)."""
    ver = next(l.split()[1] for l in recorded('rocky-extra.txt').splitlines() if l.startswith('nfs-utils.'))
    return (' Package        Architecture  Version            Repository   Size\n' + '=' * 64 + '\n'
            'Installing:\n nfs-utils      x86_64        %s     baseos       431 k\n%s\n'
            ' %-14s x86_64        %s     %-12s 108 k\n\nTransaction Summary\n'
            % (ver, section_name, dep, ver, repo))


def who():
    """Rocky's `who` over the driver's ssh (no tty), recorded in r2's
    b4-who.txt as an od dump: a lone '0000000' means it printed nothing."""
    lines = (REC_R2 / 'b4-who.txt').read_text().splitlines()
    i = next(n for n, l in enumerate(lines) if l.startswith("## who over the driver's ROCKY ssh"))
    assert lines[i + 1] == '0000000' and lines[i + 2].startswith('(od of the output above'), lines[i:i + 3]
    return ''


def nmdm():
    """`ls -l /dev/nmdm-rocky.1B` from r2's f3.txt console section."""
    return next(l for l in (REC_R2 / 'f3.txt').read_text().splitlines() if l.endswith(' /dev/nmdm-rocky.1B')) + '\n'


def conf_copy_r3():
    """W3's byte copy of rocky.conf (f3's keep directory), as r3 recorded it
    (W3/rocky.conf.before; its SHA-256 is W0's conf_sha)."""
    return (REC_R3 / 'W3/rocky.conf.before').read_text()


REC_R8 = HERE.parent.parent / 'docs/lab/results/20261223-nfs7-r8'


def mountstats_w7(name):
    """W7/NAME.mountstats of window r8: `put`, and `read` through the page
    cache (READ 0; the read-back proved nothing, task 4b5)."""
    return (REC_R8 / 'W7' / (name + '.mountstats')).read_text()


def mountstats_w7_direct():
    """r8's W7 read.mountstats as an O_DIRECT read-back leaves it: its READ
    line is the one r8 recorded for W8 P1 a's O_DIRECT read-back (mnt-b)."""
    is_read = re.compile(r'(?m)^\s*READ: .*$')
    return is_read.sub(is_read.findall((REC_R8 / 'W8/p1/a/read.mountstats').read_text())[-1], mountstats_w7('read'))


def mountstats_w7_no_read():
    """A fault: r8's W7 read.mountstats cut before its READ line."""
    return mountstats_w7('read').split('READ:')[0]


def conf_after_w3():
    """rocky.conf after W3's nic-apply, in file form: the byte copy (r3's
    recording) plus the three keys sysrc appends, in nic-apply's argument
    order (type, switch, mac), with phase C's values. Its SHA-256 is the one
    the r6-undo dry run read on f3 (b0ed1e08..., B7)."""
    keys = {l.split('=')[0]: l for l in rocky_conf_file_c().splitlines() if l.startswith('network1_')}
    return conf_copy_r3() + ''.join(keys['network1_' + k] + '\n' for k in ('type', 'switch', 'mac'))


def _network1_arg(line):
    return re.findall(r'-s \S+,virtio-net,\S+?(?= -s |\])', line)[-1]


def devices_line_third():
    """Phase C's devices line with a third virtio-net after network1 (a B7
    fault, not recorded): network1's argument again at the next function,
    its tap and MAC's last octet counted up by one."""
    line = devices_line('C')
    n1 = _network1_arg(line)
    m = re.fullmatch(r'-s (\d+):(\d+):(\d+),virtio-net,tap(\d+),mac=(\S+):([0-9a-f]{2})', n1)
    n2 = '-s %s:%s:%d,virtio-net,tap%d,mac=%s:%02x' % (m.group(1), m.group(2), int(m.group(3)) + 1,
                                                    int(m.group(4)) + 1, m.group(5), int(m.group(6), 16) + 1)
    return line.replace(n1, n1 + ' ' + n2, 1)


def devices_line_moved(slot):
    """Phase C's devices line with network1 at SLOT (bus:slot:function), a
    B7 fault, not recorded."""
    line = devices_line('C')
    n1 = _network1_arg(line)
    return line.replace(n1, re.sub(r'^-s \S+?,', '-s %s,' % slot, n1), 1)


def low_memory(snap):
    """An f3 snapshot with section 2's available memory cut down (a B7
    fault, not recorded): 100000 free pages, no inactive page, the ARC at
    c_min."""
    cmin = re.search(r'arcstats\.c_min: (\d+)', snap).group(1)
    snap = re.sub(r'v_free_count: \d+', 'v_free_count: 100000', snap)
    snap = re.sub(r'v_inactive_count: \d+', 'v_inactive_count: 0', snap)
    return re.sub(r'arcstats\.size: \d+', 'arcstats.size: ' + cmin, snap)


def snapshot_after_stop(snap):
    """ASSUMED, not recorded: f3_snapshot's output right after `vms.sh
    --approved-action stop-rocky`, built from SNAP, a snapshot recorded with
    Rocky running (r6-undo's pin-snapshot.txt). Every `Running (pid)` row
    of the vm list reads Stopped and rocky leaves the vmm list (as f3_b's B1
    and B2); memory, swap and daemons stay as SNAP had them. No run recorded
    f3's snapshot in this state after r5's end. Every call a fake answers
    from it comes after an apply, so it is never RECORDED: it is in
    tools/lab/testdata/nfs7-unrecorded.txt, which may only shrink
    (test_nfs7_chain)."""
    secs = parse(snap)
    for row in list(section(secs, 'vm list')):
        if re.search(r'Running \(\d+\)\s*$', row):
            _vm(secs, row.split()[0], 'Stopped')
    _put(secs, 'vmm', [l for l in section(secs, 'vmm') if l != 'rocky'])
    return render(secs)


# Named helpers whose output is ASSUMED (no recording holds it).
ASSUMED_HELPERS = ('snapshot_after_stop',)


REC_R4 = HERE.parent.parent / 'docs/lab/results/20261218-nfs7-r4'
REC_R5 = HERE.parent.parent / 'docs/lab/results/20261218-nfs7-r5'
KEEP = '/var/tmp/hfs-nfs7-keep'


def _r4_rechecks(host):
    """The `## host` part of r4's read-only rechecks (r4-rechecks.txt)."""
    part, out = None, []
    for line in (REC_R4 / 'W0-preflight/r4-rechecks.txt').read_text().splitlines():
        if line.startswith('## '):
            part = line.split()[1].rstrip(':')
        elif part == host:
            out.append(line)
    return out


def _keep_from_ls(lines):
    """`ls -la KEEP KEEP/RUN` (r4) in the preflight's keep form: D and F lines."""
    out, cur = [], None
    for l in lines:
        if l.startswith(KEEP) and l.endswith(':'):
            cur = l[:-1]
        elif cur and len(l.split()) >= 9 and l.split()[-1] not in ('.', '..'):
            name = (cur[len(KEEP) + 1:] + '/' if cur != KEEP else '') + l.split()[-1]
            out.append(('D ' if l.startswith('d') else 'F ') + name)
    return out


def keep_r4(host):
    """r4's keep directory on HOST in the preflight's form (B5): recorded
    entries; f3's net.journal from r4's recheck, Rocky's rocky.journal from
    r5's W0 read (the first real read of it; the files are r3's)."""
    lines = _r4_rechecks(host)
    ls = [i for i, l in enumerate(lines) if l.startswith('+ ') and 'ls -la ' + KEEP in l][0]
    end = next(i for i in range(ls + 1, len(lines)) if lines[i].startswith(('+ ', '/var/tmp/hfs-nfs7-keep')) and not lines[i].endswith(':'))
    out = _keep_from_ls(lines[ls + 1:end])
    run = next(l.split()[1] for l in out if l.startswith('D '))
    if host == 'f3':
        cat = [i for i, l in enumerate(lines) if l.startswith('+ ') and l.endswith('/net.journal')][0]
        body = [l for l in lines[cat + 1:] if not l.startswith('+ ')]
        body = body[:next((i for i, l in enumerate(lines[cat + 1:]) if l.startswith('+ ')), len(body))]
        out += ['J %s/net.journal %s' % (run, l) for l in body]
    else:
        out += [l for l in section(parse((REC_R5 / 'W0-preflight/rocky.txt').read_text()), 'keep')
                if l.startswith('J %s/rocky.journal ' % run)]
    return out


def f3_r4():
    """r4's real W0 read of f3 (f3.txt, old tools: run dirs shows the keep
    directory) with the new keep section from r4's recheck (B5)."""
    secs = parse((REC_R4 / 'W0-preflight/f3.txt').read_text())
    _put(secs, 'keep', keep_r4('f3'))
    _put(secs, 'run dir entries', [])  # B6: r4's ls -d found the keep directory only
    _f3_tools(secs)
    return secs


def rocky_r4():
    """r4's real W0 read of Rocky with the new run dirs and keep sections
    from r4's recheck (`ls -d` found only the keep directory)."""
    secs = parse((REC_R4 / 'W0-preflight/rocky.txt').read_text())
    _put(secs, 'run dirs', [l for l in _r4_rechecks('Rocky') if l == KEEP])
    _put(secs, 'keep', keep_r4('Rocky'))
    _put(secs, 'run dir entries', [])
    for name, body in parse(NOT_RECORDED['B6 reads (r5 W0)']):  # B6: r4's Rocky as r5's W0 found it
        _put(secs, name, body)
    return secs


def dnf_listing_r2():
    """`dnf --assumeno install nfs-utils` as r2's W1 dry run recorded it
    (dryrun/W1.log): nfs-utils and 9 hard dependencies, rpcbind among them."""
    lines = (REC_R2.parent / 'dryrun/W1.log').read_text().splitlines()
    a = lines.index('Dependencies resolved.')
    return '\n'.join(lines[a:lines.index('Operation aborted.') + 1]) + '\n'


def _not_recorded():
    global RUNNING
    RUNNING = re.search(r'Running \(\d+\)', next(r for r in section(f3_a(), 'vm list') if r.startswith('rocky '))).group(0)
    L = lan()
    ver = next(l.split()[1] for l in recorded('rocky-extra.txt').splitlines() if l.startswith('nfs-utils.'))
    hfslab_if = section(f3_a(), 'ifconfig')
    start = next(i for i, l in enumerate(hfslab_if) if l.startswith('vm-hfslab:'))
    end = next(i for i in range(start + 1, len(hfslab_if)) if not hfslab_if[i].startswith('\t'))
    bridge = [l.replace('vm-hfslab', 'vm-hfsnfs').replace('172.31.253.', F3_IP.rsplit('.', 1)[0] + '.')
              for l in hfslab_if[start:end] if not l.startswith('\tinet ')]
    member = next(l for l in hfslab_if if l.strip().startswith('member: tap0 '))
    route = next(l for l in section(f3_a(), 'routes') if l.startswith('172.31.253.0/24'))
    RECORDED_FORMS.update({  # another command's answer whose text is a recorded excerpt
        'ifconfig member': member.strip() + '\n',
    })
    NOT_RECORDED.update({
        # Other forms of recorded values: the LAN connection's UUID alone; the
        # initramfs listing (not read) naming the recorded default .link file.
        'nmcli GENERAL.CON-UUID': L['uuid'] + '\n',
        'lsinitrd': next(l for l in section(parse(recorded('rocky-extra.txt')), 'udev naming')
                         if l.startswith('ID_NET_LINK_FILE=')).split('=', 1)[1].lstrip('/') + '\n',
        # Guest, f3 and console answers W0 did not read.
        # B4's refusal cases (r2 recorded `who` empty): a root login on a
        # tty from the LAN gateway, and another user on the VNC console's tty1.
        'who (root on a tty)': 'root     pts/0        2026-12-18 12:03 (%s)\n' % L['route_default'].split()[2],
        'who (another user)': 'user1    tty1         2026-12-18 12:03\n',
        'uname -a@hfs-test0': 'FreeBSD hfs-test0\n',  # the guest was not read in W0
        # Rocky's LAN in the forms nfs7-rocky.sh reads (recorded values).
        'ip -o -4 addr show': '2: %s    inet %s scope global %s\n' % (L['if'], L['addr'], L['if']),
        'ip -o -4 addr show (C)': '2: %s    inet %s scope global %s\n5: %s    inet %s scope global %s\n'
                                  % (L['if'], L['addr'], L['if'], NIC_IF, PLAN['rocky'], NIC_IF),
        'ip -o link show': '2: %s: <%s> link/ether %s\n' % (L['if'], L['state'], L['mac']),
        'ip -o link show (C)': '2: %s: <%s> link/ether %s\n5: %s: <DOWN> link/ether %s\n'
                               % (L['if'], L['state'], L['mac'], NIC_IF, NIC_MAC),
        'ip route get f3 (C)': '%s dev %s src %s\n' % (F3_IP, NIC_IF, ROCKY_IP),
        'nmcli connection names': ''.join(l.split(':')[0] + '\n' for l in section(rocky_a(), 'nmcli')),
        'udevadm (pinned)': udev_lan('/etc/systemd/network/10-hfs-lan.link'),
        # W5b (r3 W1b.log): slot 5 has two functions, so the path name gains
        # f0 (the initramfs's name); the real root's udev renames by the .link.
        'udevadm (W5b)': udev_lan('/etc/systemd/network/10-hfs-lan.link').replace(
            'ID_NET_NAME_PATH=%s\n' % L['if'], 'ID_NET_NAME_PATH=%sf0\n' % L['if']),
        # W5b fail case: the LAN NIC kept the initramfs's name.
        'ip -o -4 addr show (C, f0)': '2: %sf0    inet %s scope global %sf0\n5: %s    inet %s scope global %s\n'
                                      % (L['if'], L['addr'], L['if'], NIC_IF, PLAN['rocky'], NIC_IF),
        'ip -o link show (C, f0)': '2: %sf0: <%s> link/ether %s\n5: %s: <DOWN> link/ether %s\n'
                                   % (L['if'], L['state'], L['mac'], NIC_IF, NIC_MAC),
        # R1's refusal case: rpcbind still listening (r2: nothing listened, rpcbind not installed).
        'ss port 111 (listening)': 'tcp   LISTEN 0      4096         *:111             *:*\n',
        # Packages (versions from the recorded dnf cache).
        'rpm -q nfs-utils (installed)': 'nfs-utils-%s.x86_64\n' % ver.split(':', 1)[1],
        'dnf listing': dnf_listing(),
        'dnf history': 'Transaction ID : @ID@\n',  # the id is the fake's; no history recorded
        # nft after prep-net: the tool's own out chain on network1.
        'nft out chain (C)': 'oifname %s counter packets @DROPS@ bytes 0 drop\n' % NIC_IF,
        # Rocky mounts (no NFS mount was recorded; / is Rocky 9's default LVM root, not recorded).
        'mountinfo /': '22 1 253:0 / / rw,relatime shared:1 - xfs /dev/mapper/rl-root rw\n',
        'mountinfo pin': '36 35 0:52 / @MNT@ rw,relatime shared:1 - nfs %s:/ rw,vers=3\n' % F3_IP,
        # f3 after W1a: the bridge from the recorded vm-hfslab block, no address (fill r8).
        'ifconfig vm-hfsnfs': ''.join(l + '\n' for l in bridge),
        'route hfsnfs': route.replace('172.31.253.', F3_IP.rsplit('.', 1)[0] + '.').replace('vm-hfslab', 'vm-hfsnfs') + '\n',
        # f3 sockstat with a daemon on the plan's port on f3 itself (W0's fault; format of the recorded listen lines).
        'sockstat daemon': 'root    homelabfs  @PID@  3 tcp4  %s:%d      *:*\n' % (F3_IP, PLAN['port']),
        # f3 swapinfo: the recorded swap section, its Used column a placeholder.
        'swapinfo': ''.join(l + '\n' for l in section(f3_a(), 'swap')[:1]) + re.sub(
            r'^(\S+\s+\d+\s+)0(\s)', r'\1@USED@\2', section(f3_a(), 'swap')[1]) + '\n',
        # The off-lab rehearsal's workstation namespace (nfs7-rehearse.sh), not f3 or Rocky.
        'rehearsal addr in use': '2: eth0    inet %s/30 scope global eth0\n' % F3_IP,
        'rehearsal mountinfo': '40 30 0:50 / @MNT@ rw,relatime - nfs %s:/ rw,vers=3\n' % F3_IP,
    })



# --- B6 (window r5): the private card, NetworkManager and r5's end state --------------
#
# Window r5 (REC_R5) stopped after W5b: NetworkManager made its DHCP default
# profile "Wired connection 1" on the new card, wait-online failed after
# 60 s and wg0 came up about 62 s late. The fixtures below give the new W0
# reads (links, units, NM config, firewalld zone, mount helper, /etc/hosts,
# port 111) and r5's real end state (f3 and Rocky as final/ recorded them),
# plus the state after `undo-w3` (fill r6's start). EDITS_R5 lists every
# change against r5's W0 reads; answers no recording holds are NOT_RECORDED.

R5 = 'nfs7-20261218-r5'
R3 = 'nfs7-20261218-r3'
NM_RUN = '/run/NetworkManager/system-connections/'


def r5(name):
    return (REC_R5 / name).read_text()


def _r5_cmd(name, command):
    """The output of COMMAND ('+ ...' lines) in r5's recording NAME."""
    lines, out, on = r5(name).splitlines(), [], False
    for l in lines:
        if l.startswith('+ ') or l.startswith('# '):
            on = l == '+ ' + command
            continue
        if on:
            out.append(l)
    return out


def _links(rows):
    """`ip -o link show` from (name, flags, mtu, kind, mac) rows; brd and qdisc
    details are left out (the tools read names, MTU and MACs only)."""
    return ['%d: %s: <%s> mtu %d state %s\\    link/%s %s' % (i, n, f, m, 'UP' if 'LOWER_UP' in f and n != 'lo' else 'UNKNOWN', k, a)
            for i, (n, f, m, k, a) in enumerate(rows, 1)]


def _flags(name):
    """Interface flags as r5's `ip -br link` recorded them (W5b-links.txt)."""
    return next(l.split()[3].strip('<>') for l in r5('W5b-links.txt').splitlines() if l.split()[0] == name)


def _units(wait, wg, times=None):
    """`systemctl show -p Id -p ActiveState -p Result [...]` blocks. WAIT:
    wait-online's (ActiveState, Result); WG: wg0's ActiveState; TIMES:
    (start, exit, wg0 active) in microseconds after boot, or None for W0's
    form (no timestamps)."""
    rows = [('NetworkManager-wait-online.service', wait[0], wait[1]), ('wg-quick@wg0.service', wg, 'success'),
            ('firewalld.service', 'active', 'success'), ('rpc-statd.service', 'inactive', 'success'),
            ('rpcbind.socket', 'inactive', 'success'), ('rpcbind.service', 'inactive', 'success'),
            ('nfs-server.service', 'inactive', 'success')]
    out = []
    for i, (n, a, r) in enumerate(rows[:2] if times else rows):
        out += [''] if i else []
        out += ['Id=%s' % n, 'ActiveState=%s' % a, 'Result=%s' % r]
        if times and i == 0:
            out += ['ExecMainStartTimestampMonotonic=%d' % times[0], 'ExecMainExitTimestampMonotonic=%d' % times[1],
                    'ActiveEnterTimestampMonotonic=%d' % (times[1] if a == 'active' else 0)]
        elif times:
            out += ['ExecMainStartTimestampMonotonic=%d' % times[2], 'ExecMainExitTimestampMonotonic=%d' % times[2],
                    'ActiveEnterTimestampMonotonic=%d' % times[2]]
    return out


def _b6_reads(kernel, links, nfs_installed, wait=('active', 'success')):
    """The B6 sections of W0's Rocky read (rocky_preflight)."""
    helper = (['-rwsr-xr-x. 1 root root 0 Dec 18 15:48 /usr/sbin/mount.nfs'] if nfs_installed else
              ["ls: cannot access '/usr/sbin/mount.nfs': No such file or directory"])
    return [['links', links], ['units', _units(wait, 'active')],
            ['nm config', ['# NetworkManager configuration: /etc/NetworkManager/NetworkManager.conf', '', '[main]']],
            ['nft tables', [l.split(' {')[0] for l in section(rocky_a_base(), 'nft') if l.startswith('table ')]],
            ['firewalld zone', ['public']],
            ['mount helper', helper + ['/lib/modules/%s/kernel/fs/nfs/nfs.ko.xz' % kernel]],
            ['hosts 172.31.254', ['0']], ['port 111', []]] + _tool_reads('rocky')


# Condition (e) of B6 review round 2: what W0 reads of the tools, Python
# modules and /var/tmp the later steps need. The lists are the driver's own.
_WINDOW = (HERE / 'nfs7-window.sh').read_text()
ROCKY_DISK = HERE.parent.parent / 'docs/lab/results/20261216-zq3-r39-filled-plan/facts/rocky-disk-20261216T124117Z.txt'
F3_DISK_FORM = HERE.parent.parent / 'docs/lab/results/20261030-n10-preparation/before-inspection-guard.json'
F3_ZFS = HERE.parent.parent / 'docs/lab/results/20261214-zq3-r35-filled-plan/facts/f3-phase1-20261215T053244Z.txt'


def tool_list(name):
    """ROCKY_TOOLS, F3_TOOLS or PY_MODULES as nfs7-window.sh sets it."""
    return re.search(r"(?m)^%s='([^']*)'$" % name, _WINDOW).group(1).split()


def _rocky_df():
    """`df -B1 -T` of / on Rocky (/var/tmp is on the root file system), as
    recorded on 2026-12-16: the header and the first row for /."""
    lines = ROCKY_DISK.read_text().splitlines()
    return [next(l for l in lines if l.startswith('Filesystem')), next(l for l in lines if l.endswith('% /'))]


def _f3_df():
    """f3's `df -k /var/tmp`: the recorded FreeBSD df -k header; the row
    built from r35's `zfs list` of zroot/var/tmp (used 7.42G, avail 326G)."""
    header = json.loads(F3_DISK_FORM.read_text())['disk'].splitlines()[0]
    used, avail = (next(l for l in F3_ZFS.read_text().splitlines() if l.startswith('zroot/var/tmp\t')).split('\t')[1:3])
    kib = [round(float(v.rstrip('G')) * 1024 * 1024) for v in (used, avail)]
    return [header, 'zroot/var/tmp             %d %d %d     %d%%    /var/tmp'
            % (kib[0] + kib[1], kib[0], kib[1], round(100 * kib[0] / (kib[0] + kib[1])))]


def _tool_reads(host):
    tools = [['tools', ['ok ' + c for c in tool_list('ROCKY_TOOLS' if host == 'rocky' else 'F3_TOOLS')]]]
    if host == 'rocky':
        return tools + [['python modules', ['ok']], ['nft table', ['ok']], ['var tmp', ['/var/tmp'] + _rocky_df()]]
    return tools + [['var tmp', ['/var/tmp'] + _f3_df()]]


def _jail_facts():
    """W0's jail facts (fill r8, B3). The sysctl values, the module and the
    empty jail list were read on f3 on 2026-12-22 (task a55's record; no
    recording file); interface names from f3.txt. ASSUMED: that
    `freebsd-version -k` prints what `uname -r` does when the running kernel is
    the installed one (bin/freebsd-version/freebsd-version.sh.in,
    kernel_version(), releng/15.1); the value is f3.txt's uname."""
    names = [l.split(':')[0] for l in section(parse(recorded('f3.txt')), 'ifconfig') if l[:1].strip()]
    release = section(parse(recorded('f3.txt')), 'uname')[0].split()[2]
    return ['kern.features.vimage: 1', 'net.link.bridge.pfil_member: 0', 'net.link.bridge.pfil_bridge: 0',
            'net.link.bridge.ipfw: 0', 'if_epair: present', 'jails:', 'interfaces: ' + ' '.join(names),
            'pf ether rules:', 'ifconfig_DEFAULT:', 'installed kernel: ' + release, 'running kernel: ' + release]


def _f3_tools(secs):
    for name in ('tools reads (f3)', 'jail facts (f3)'):
        for sect, body in parse(NOT_RECORDED[name]):
            _put(secs, sect, body)


def rocky_a_base():
    return parse(recorded('rocky-alias.txt'))


def _lan_rows():
    return [('lo', _flags('lo'), 65536, 'loopback', '00:00:00:00:00:00'), ('enp0s5', _flags('enp0s5'), 1500, 'ether', LAN_MAC)]


WG_ROW = ('wg0', 'POINTOPOINT,NOARP,UP,LOWER_UP', 1420, 'none', '')
CARD_ROW = (NIC_IF, None, 1500, 'ether', NIC_MAC)

EDITS_R5 = {  # against r5's W0 reads (W0-preflight/f3.txt, rocky.txt)
    'E1': ('f3 end', 'vm list, vmm, swap, switch list', 'final/f3.txt (19:53:57Z)'),
    'E2': ('f3 end', 'ifconfig', "vm-hfsnfs: the recorded vm-hfslab block renamed, its inet line W3/state.txt's; members not recorded, left out"),
    'E3': ('f3 end', 'routes', "172.31.254.0/24 on vm-hfsnfs in the recorded hfslab route's form (not recorded)"),
    'E4': ('f3 end', 'rocky.conf', "W0's keys plus final/f3.txt's network1 keys, sorted as sysrc -a"),
    'E5': ('f3 end', 'rocky.conf sha256', 'final/f3.txt'),
    'E6': ('f3 end', 'vm-bhyve.log', "final/f3.txt's last bhyve devices line appended"),
    'E7': ('f3 end, r6', 'run dirs, run dir entries', "final/f3.txt's run dirs and its ls -la of the r5 run directory"),
    'E8': ('f3 end, r6', 'keep', "W0's keep (r3, real) plus r5: names from W3.log, net.journal NOT_RECORDED (r6: plus undo-w3's rollback lines)"),
    'E9': ('rocky end', 'addr, route', 'final/rocky.txt'),
    'E10': ('rocky end', 'nmcli', 'W5b-rocky-after.txt (19:51:30Z, before wg0 came up)'),
    'E11': ('rocky end, r6', 'keep', "W0's keep (r3, real) plus r5: rocky.journal (final/rocky.txt), its line NOT_RECORDED"),
    'E12': ('rocky end', 'links, units, nm config, ...', "NOT_RECORDED 'B6 reads (r5 end)'; nft tables from final/rocky.txt"),
    'E13': ('rocky r6', 'links, units, nm config, ...', "NOT_RECORDED 'B6 reads (r5 W0)': Rocky after undo-w3 as at r5's W0"),
    'E14': ('f3 end, r6', 'tools, var tmp, jail facts', "NOT_RECORDED 'tools reads (f3)', 'jail facts (f3)', as A16, A18, A20"),
}


def _w0_r5(host):
    return parse(r5('W0-preflight/%s.txt' % host))


def _final(host):
    return parse(r5('final/%s.txt' % host))


def _keep_r5(host, undone=False):
    base = section(_w0_r5(host), 'keep')
    if host == 'f3':
        names = ['net.journal', 'rocky.conf.before', 'rocky.conf.before.sha256']
        journal = NOT_RECORDED['net.journal r5'] + (NOT_RECORDED['net.journal r5 undo-w3'] if undone else '')
        jname = 'net.journal'
    else:
        ls = section(_final('rocky'), 'keep')
        at = ls.index('%s/%s:' % (KEEP, R5))
        names = [l for l in ls[at + 1:] if l and not l.startswith('/')]
        journal, jname = NOT_RECORDED['rocky.journal r5'], 'rocky.journal'
    out = base + ['D ' + R5] + ['F %s/%s' % (R5, n) for n in names]
    return out + ['J %s/%s %s' % (R5, jname, l) for l in journal.splitlines()]


def _rundir_r5():
    """f3's run dirs and run dir entries after r5 (final/f3.txt)."""
    dirs = [l for l in section(_final('f3'), 'run dirs') if l != KEEP]
    ls = section(_final('f3'), 'run dir')
    at = ls.index(dirs[0] + ':')
    entries = ['D ' + dirs[0][len('/var/tmp/'):]]
    for l in ls[at + 1:]:
        if not l.strip():
            break
        f = l.split()
        if len(f) >= 9 and f[-1] not in ('.', '..'):
            entries.append(('D ' if l.startswith('d') else 'F ') + dirs[0][len('/var/tmp/'):] + '/' + f[-1])
    return dirs, entries


def f3_r5_end():
    """f3 as window r5 left it (final/f3.txt), in W0's preflight form."""
    secs, fin = _w0_r5('f3'), _final('f3')
    for name in ('vm list', 'vmm', 'swap', 'switch list'):                         # E1
        _put(secs, name, section(fin, name))
    ifc = section(secs, 'ifconfig')
    a = next(i for i, l in enumerate(ifc) if l.startswith('vm-hfslab:'))
    b = next(i for i in range(a + 1, len(ifc)) if not ifc[i].startswith('\t'))
    inet = next(l for l in section(parse(r5('W3/state.txt')), 'ifconfig vm-hfsnfs') if 'inet ' in l)
    block = [inet if l.startswith('\tinet ') else l.replace('vm-hfslab', 'vm-hfsnfs') for l in ifc[a:b] if 'member:' not in l]
    ifc += block                                                                     # E2
    rt = next(l for l in section(secs, 'routes') if l.startswith('172.31.253.0/24'))
    section(secs, 'routes').append(rt.replace('172.31.253.', '172.31.254.').replace('vm-hfslab', 'vm-hfsnfs'))  # E3
    conf = section(secs, 'rocky.conf')
    conf += [l for l in section(fin, 'rocky.conf') if l.startswith('network1_')]
    conf.sort()                                                                      # E4
    _put(secs, 'rocky.conf sha256', section(fin, 'rocky.conf')[:1])                 # E5
    section(secs, 'vm-bhyve.log').append(section(fin, 'last bhyve devices')[-1])    # E6
    dirs, entries = _rundir_r5()
    _put(secs, 'run dirs', dirs)                                                     # E7
    _put(secs, 'run dir entries', entries)
    _put(secs, 'keep', _keep_r5('f3'))                                               # E8
    _f3_tools(secs)                                                                  # E14
    return secs


def rocky_r5_end():
    """Rocky as window r5 left it: the second card up with NM's default
    profile, wait-online failed, wg0 late (final/rocky.txt, W5b-rocky-*)."""
    secs, fin = _w0_r5('rocky'), _final('rocky')
    for name in ('addr', 'route'):                                                   # E9
        _put(secs, name, section(fin, name))
    _put(secs, 'nmcli', _r5_cmd('W5b-rocky-after.txt', 'nmcli -t -f NAME,UUID,TYPE,DEVICE connection show'))  # E10
    _put(secs, 'keep', _keep_r5('rocky'))                                            # E11
    _put(secs, 'run dir entries', [])
    for name, body in parse(NOT_RECORDED['B6 reads (r5 end)']):                     # E12
        _put(secs, name, body)
    _put(secs, 'nft tables', section(fin, 'nft tables'))
    return secs


def f3_r6_start():
    """f3 after `undo-w3 --from r5` (fill r6's start): r5's W0 read with
    r5's run directory and its keep entry, now rolled back (E7, E8)."""
    secs = _w0_r5('f3')
    dirs, entries = _rundir_r5()
    _put(secs, 'run dirs', dirs)
    _put(secs, 'run dir entries', entries)
    _put(secs, 'keep', _keep_r5('f3', undone=True))
    _f3_tools(secs)                                                                  # E14
    return secs


def rocky_r6_start():
    secs = _w0_r5('rocky')
    _put(secs, 'keep', _keep_r5('rocky'))                                            # E11
    _put(secs, 'run dir entries', [])
    for name, body in parse(NOT_RECORDED['B6 reads (r5 W0)']):                      # E13
        _put(secs, name, body)
    return secs


def conf_file(secs):
    """rocky.conf in file form (key="value") from a read's `sysrc -a` section."""
    return ''.join('%s="%s"\n' % tuple(l.split(': ', 1)) for l in section(secs, 'rocky.conf'))


def nm_connections(state):
    """`nmcli -t -f UUID,DEVICE,FILENAME,NAME connection show` on Rocky.
    'r5 end': the recorded profiles of W5b-rocky-after.txt, FILENAME from
    the recorded system-connections listing (W5b-rocky-followup.txt); 'W0':
    r5's W0 nmcli section in this form. NOT_RECORDED: this field order."""
    return NOT_RECORDED['nmcli full (%s)' % state]


def _not_recorded_b6():
    kernel = section(_w0_r5('rocky'), 'uname')[0]
    lan = _lan_rows()
    wg = ('wg0', 'POINTOPOINT,NOARP,UP,LOWER_UP', 1420, 'none', '')
    card = (NIC_IF, _flags(NIC_IF), 1500, 'ether', NIC_MAC)
    # Times of r5's boot (W5b-rocky-followup.txt, EET): NetworkManager started
    # wait-online with the card at 21:51:14, it failed at 21:52:15, wg-quick
    # started at 21:52:16. The kernel's start is not recorded: taken as
    # 21:51:05, between bhyve's start (21:51:01, vm-bhyve.log) and the first
    # kernel line (21:51:10). A boot without NM's profile is not recorded: any
    # times well under the checks' limits (30 s, 45 s).
    r5_times, ok_times = (9000000, 70000000, 71000000), (9000000, 11000000, 12000000)
    where, d = {}, None
    for l in _r5_cmd('W5b-rocky-followup.txt', 'ls /etc/NetworkManager/system-connections/ /run/NetworkManager/system-connections/'):
        if l.endswith(':'):
            d = l[:-1]
        elif l:
            where[l] = d
    after = [l.split(':') for l in _r5_cmd('W5b-rocky-after.txt', 'nmcli -t -f NAME,UUID,TYPE,DEVICE connection show')]
    w0 = [l.split(':') for l in section(_w0_r5('rocky'), 'nmcli')]

    def full(rows):
        out = []
        for name, uuid, _, dev in rows:  # a profile in neither listing (wg0, external) has no file
            f = name + '.nmconnection'
            out.append('%s:%s:%s:%s' % (uuid, dev, where[f] + f if f in where else '', name))
        return ''.join(l + '\n' for l in out)
    NOT_RECORDED.update({
        'B6 reads (r1)': render(_b6_reads(section(rocky_a_base(), 'uname')[0], _links(lan + [wg]), False)),
        'B6 reads (r5 W0)': render(_b6_reads(kernel, _links(lan + [wg]), True)),
        'B6 reads (r5 end)': render(_b6_reads(kernel, _links(lan + [card, wg]), True, ('failed', 'exit-code'))),
        'systemctl show boot (r5 end)': ''.join(l + '\n' for l in _units(('failed', 'exit-code'), 'active', r5_times)),
        'systemctl show boot (ok)': ''.join(l + '\n' for l in _units(('active', 'success'), 'active', ok_times)),
        'systemctl show boot (activating)': ''.join(l + '\n' for l in _units(('activating', 'success'), 'inactive', (9000000, 0, 0))),
        'ip -o link show (r5 end)': ''.join(l + '\n' for l in _links(lan + [card, wg])),
        'ip -o link show (W0)': ''.join(l + '\n' for l in _links(lan + [wg])),
        'nmcli full (r5 end)': full(after),
        'nmcli full (W0)': full(w0),
        # r5's f3 net.journal: not recorded (final/ lists the names only). W3's
        # apply (W3.log) ran 19:49:49Z-19:49:51Z: switch-apply, the byte copy
        # with W0's SHA-256, nic-apply, in nfs7-net.sh's journal form.
        'net.journal r5': ''.join(l + '\n' for l in (
            '2026-12-18T19:49:49Z intent switch-apply', '2026-12-18T19:49:50Z result switch-apply rc=0',
            '2026-12-18T19:49:50Z intent nic-copy',
            '2026-12-18T19:49:50Z result nic-copy rc=0 sha256=%s' % r5('W3/rocky.conf.before.sha256').split()[0],
            '2026-12-18T19:49:50Z intent nic-apply', '2026-12-18T19:49:51Z result nic-apply rc=0')),
        # undo-w3's rollback (fill r6, not run yet): any time after r5.
        'net.journal r5 undo-w3': ''.join(l + '\n' for l in (
            '2026-12-19T09:00:00Z intent rollback-conf', '2026-12-19T09:00:00Z result rollback-conf rc=0',
            '2026-12-19T09:00:01Z intent rollback-switch', '2026-12-19T09:00:01Z result rollback-switch rc=0')),
        # r5's Rocky rocky.journal: not recorded (final/rocky.txt lists it). W1's
        # apply (W1.log, 19:48:31Z-19:48:33Z) found nfs-utils installed, which
        # prep-packages journals as one line; lan-pin found its pin in place.
        'rocky.journal r5': '2026-12-18T19:48:32Z result prep-packages rc=0 installed-before\n',
        # Condition (e): f3's tools and /var/tmp (realpath and df not recorded).
        'tools reads (f3)': render(_tool_reads('f3')),
        'jail facts (f3)': render([['jail facts', _jail_facts()]]),
    })


def _sub(name, old, new):
    """A fault: in section NAME, OLD replaced by NEW (each line)."""
    return lambda secs: _put(secs, name, [l.replace(old, new) for l in section(secs, name)])


def _add(name, *lines):
    return lambda secs: _put(secs, name, section(secs, name) + list(lines))


def _drop(name):
    return lambda secs: secs.remove([name, section(secs, name)])


# B6's host faults, one per W5b-W9 assumption W0 checks (test variations,
# the only hand edits of a Rocky read outside EDITS and EDITS_R5).
B6_FAULTS = {
    'wait-online failed': _sub('units', 'ActiveState=active\nResult=success', ''),
    'wg0 inactive': None, 'firewalld inactive': None, 'rpc-statd active': None, 'rpcbind.socket active': None,
    'global no-auto-default': _add('nm config', 'no-auto-default=*'),
    'NM default MTU': _add('nm config', '[connection]', 'ethernet.mtu=9000'),
    'another nft table': _add('nft tables', 'table ip filter'),
    'firewalld zone': _sub('firewalld zone', 'public', 'trusted'),
    'no mount.nfs': lambda secs: _put(secs, 'mount helper', [l for l in section(secs, 'mount helper') if 'mount.nfs' not in l]),
    'no nfs module': lambda secs: _put(secs, 'mount helper', [l for l in section(secs, 'mount helper') if 'nfs.ko' not in l]
                                       + ['modinfo: ERROR: Module nfs not found.']),
    'hosts entry': _sub('hosts 172.31.254', '0', '1'),
    'port 111': lambda secs: _put(secs, 'port 111', NOT_RECORDED['ss port 111 (listening)'].splitlines()),
    'default route': _sub('route', 'default via 10.20.0.1 dev enp0s5', 'default via 10.20.0.1 dev wg0'),
    'ip_forward': _sub('forward', ' = 0', ' = 1'),
    'LAN MTU': _sub('links', 'enp0s5: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500', 'enp0s5: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 9000'),
    'no units section': _drop('units'),
}


def _line(name, old, new):
    """A fault: in section NAME, the line OLD replaced by NEW."""
    return lambda secs: _put(secs, name, [new if l == old else l for l in section(secs, name)])


# ASSUMED: what the kernel puts into a new network stack, `ifconfig -l`'s
# order aside (sys/net/if_loop.c, sys/netpfil/pf/if_pflog.c, if_pfsync.c,
# sys/net/if_enc.c, releng/15.1). f3's own list has pflog0 (f3.txt), so with
# pflog0 is what f3 should give; without it is a host that has no pflog.
STACK_IFS_WITHOUT_PFLOG = 'lo0\n'
STACK_IFS_WRONG = ('lo0 pflog0 enc0', 'lo0 pflog0 pfsync0', 'lo0 pflog0 pflog1', 'lo0 re0', 'pflog0')


def jail_wrong_facts(good):
    """ASSUMED: nfs7_jailmodel.py's state after `nfs7-jail.sh apply` (GOOD),
    each time with one fact made wrong: {verify's line: state}."""
    def edit(name, **kw):
        return dict(good, ifs=dict(good['ifs'], **{name: dict(good['ifs'][name], **kw)}))
    other = dict(good['ifs']['hfsnfs7j'], inet=None)
    return {
        'BAD: hfsnfs7h is a member': dict(good, members=[]),
        'BAD: hfsnfs7h is up': edit('hfsnfs7h', up=False),
        'BAD: hfsnfs7h has no IPv4 address': edit('hfsnfs7h', inet=F3_IP),
        'BAD: f3 has no address in 172.31.254.0/24': edit('hfsnfs7h', inet=F3_IP),
        'BAD: hfsnfs7j has MAC': edit('hfsnfs7j', mac=NIC_MAC),
        'BAD: hfsnfs7j has 172.31.254.1/24': edit('hfsnfs7j', inet=ROCKY_IP),
        'BAD: hfsnfs7j is up': edit('hfsnfs7j', up=False),
        'BAD: hfsnfs7j has transmit checksum offload off': edit('hfsnfs7j', txcsum=True),
        'BAD: jail hfsnfs7 has path': dict(good, jails={'hfsnfs7': dict(good['jails']['hfsnfs7'], path='/')}),
        'BAD: jail hfsnfs7 has its own network stack': dict(good, ifs=dict(good['ifs'], other=other)),
    }


# W0's jail facts, each made false or unread (fill r8, B3), and what W0 says.
JAIL_FAULTS = {
    'no vimage': (_line('jail facts', 'kern.features.vimage: 1', 'kern.features.vimage: 0'), 'kern.features.vimage is not 1'),
    'pfil_member': (_line('jail facts', 'net.link.bridge.pfil_member: 0', 'net.link.bridge.pfil_member: 1'), 'pfil_member is not 0'),
    'pfil_bridge': (_line('jail facts', 'net.link.bridge.pfil_bridge: 0', 'net.link.bridge.pfil_bridge: 1'), 'pfil_bridge is not 0'),
    'ipfw': (_line('jail facts', 'net.link.bridge.ipfw: 0', 'net.link.bridge.ipfw: 1'), 'bridge.ipfw is not 0'),
    'no if_epair': (_line('jail facts', 'if_epair: present', 'if_epair: absent'), 'if_epair is not present'),
    'a jail hfsnfs7': (_line('jail facts', 'jails:', 'jails: hfsnfs7'), 'of an earlier run, or an epair of someone else: hfsnfs7'),
    'jls failed': (_line('jail facts', 'jails:', 'jails: FAILED jls'), 'a read failed: jails: FAILED jls'),
    'an old epair end': (_sub('jail facts', 'interfaces: re0', 'interfaces: hfsnfs7h re0'), 'an epair of someone else: hfsnfs7h'),
    'a foreign epair': (_sub('jail facts', 'interfaces: re0', 'interfaces: epair0a re0'), 'an epair of someone else: epair0a'),
    'pf ether rules': (_line('jail facts', 'pf ether rules:', 'pf ether rules: ether block in all'), 'pf has Ethernet rules'),
    'pf ether unread': (_line('jail facts', 'pf ether rules:', 'pf ether rules: FAILED'), 'a read failed: pf ether rules'),
    'ifconfig_DEFAULT': (_line('jail facts', 'ifconfig_DEFAULT:', 'ifconfig_DEFAULT: DHCP'), "ifconfig_DEFAULT (DHCP)"),
    'another kernel installed': (_sub('jail facts', 'installed kernel: ', 'installed kernel: 0'), 'is not the running kernel'),
    'installed kernel unread': (_sub('jail facts', 'installed kernel: ', 'installed kernel: FAILED '), 'a read failed: installed kernel'),
    'installed kernel empty': (lambda secs: _put(secs, 'jail facts', [l.split(': ')[0] + ':' if 'kernel: ' in l else l
                                                                      for l in section(secs, 'jail facts')]), 'is not the running kernel'),
    'no jail facts section': (_drop('jail facts'), "'jails' was not read (fail closed)"),
    'pf not read': (lambda secs: _put(secs, 'pf', []), "pf's state and rules were not read"),
}


def tool_faults(host):
    """Condition (e)'s faults on HOST's read ('rocky' or 'f3'): each tool
    missing, the Python import failing, /var/tmp elsewhere, too little
    space, a section missing. Name -> (edit, the message W0 must print)."""
    who = 'Rocky' if host == 'rocky' else 'f3'
    tools = tool_list('ROCKY_TOOLS' if host == 'rocky' else 'F3_TOOLS')
    out = {'no %s' % c: (_line('tools', 'ok ' + c, 'MISSING ' + c), 'W0: %s: %s is missing (command -v)' % (who, c))
           for c in tools}
    if host == 'rocky':
        out['python modules'] = (_line('python modules', 'ok', 'FAILED'), 'W0: Rocky: python3 cannot import argparse, errno')
        out['nft table'] = (_line('nft table', 'ok', 'FAILED'), "W0: Rocky: nft does not accept W5c's table: FAILED")
        out['no nft table section'] = (_drop('nft table'), 'W0: Rocky: no section(s) nft table')
        out['no python modules section'] = (_drop('python modules'), 'W0: Rocky: no section(s) python modules')
    df = _rocky_df() if host == 'rocky' else _f3_df()
    row = df[1].split()
    col = 4 if host == 'rocky' else 3
    out['/var/tmp elsewhere'] = (_line('var tmp', '/var/tmp', '/tmp'), 'W0: %s: /var/tmp resolves to /tmp' % who)
    out['/var/tmp full'] = (_line('var tmp', df[1], df[1].replace(' %s ' % row[col], ' 1 ', 1)),
                            'W0: %s: /var/tmp has 0 MiB free, below the %d MiB' % (who, 256 if host == 'rocky' else 2048))
    out['no df'] = (lambda secs: _put(secs, 'var tmp', section(secs, 'var tmp')[:1]),
                    'W0: %s: no free space read for /var/tmp (df; fail closed)' % who)
    out['no tools section'] = (_drop('tools'), 'W0: %s: no section(s) tools' % who)
    out['no var tmp section'] = (_drop('var tmp'), 'W0: %s: no section(s) var tmp' % who)
    return out


def _unit_state(unit, state):
    def edit(secs):
        body, out, cur = section(secs, 'units'), [], None
        for l in body:
            cur = l[3:] if l.startswith('Id=') else cur
            out.append('ActiveState=' + state if cur == unit and l.startswith('ActiveState=') else l)
        _put(secs, 'units', out)
    return edit


def _wait_failed(secs):
    _unit_state('NetworkManager-wait-online.service', 'failed')(secs)
    _put(secs, 'units', [l.replace('Result=success', 'Result=exit-code', 1) if i == 2 else l
                         for i, l in enumerate(section(secs, 'units'))])


B6_FAULTS.update({
    'wait-online failed': _wait_failed,
    'wg0 inactive': _unit_state('wg-quick@wg0.service', 'inactive'),
    'firewalld inactive': _unit_state('firewalld.service', 'inactive'),
    'rpc-statd active': _unit_state('rpc-statd.service', 'active'),
    'rpcbind.socket active': _unit_state('rpcbind.socket', 'active'),
})


_not_recorded_b6()  # first: rocky_a() and lan() read its B6 sections
_not_recorded()


# --- Fault inputs and the fakes' starting answers (task h65) --------------------------
#
# The window tests' fakes answer only from the loader above or from here; a
# string constant a fake returns anywhere else fails test_nfs7_fixtures
# NoHandWrittenHosts (nfs7_fakescan.py, on the tests' syntax trees).
# NOT_RECORDED (built from recorded values) and ASSUMED (the fakes' own
# values): answers a fake store starts from (the fakes read them instead of
# printing a default). FAULTS: named edits of a
# recorded (or NOT_RECORDED) answer into the one host fault a test shows.
# FAULT_ANSWERS: whole answers for a fault no recording holds.

F3_WG_IP = next(l.split()[1] for l in section(f3_a(), 'ifconfig')[
    next(i for i, l in enumerate(section(f3_a(), 'ifconfig')) if l.startswith('wg0:')):] if l.strip().startswith('inet '))


def mountinfo_pin(mnt, server=F3_IP):
    """Rocky's mountinfo line of an NFS mount of SERVER:/ at MNT."""
    return NOT_RECORDED['mountinfo pin'].replace('@MNT@', mnt).replace(F3_IP + ':/', server + ':/')


NOT_RECORDED.update({
    # sysctl -n's form of f3's recorded net.inet.ip.forwarding.
    'sysctl -n net.inet.ip.forwarding': next(l for l in recorded('f3.txt').splitlines()
                                             if l.startswith('net.inet.ip.forwarding:')).split(': ', 1)[1] + '\n',
    # swapinfo's Used column as recorded (the swapinfo entry's @USED@).
    'swapinfo used': section(f3_a(), 'swap')[1].split()[2] + '\n',
})

# The fakes' own starting values: assumed, not recorded and not built from a
# recording (review h65 round 1), so kept apart from NOT_RECORDED.
ASSUMED = {
    # The fake dnf's transaction ids (no history recorded): before and after W1's install.
    'dnf history id': '41\n',
    'dnf history id (after install)': '42\n',
    # The out chain's drop counter before and after prep-net's probe (the tool's own chain).
    'nft drops': '0\n',
    'nft drops (after the probe)': '1\n',
    # systemctl's answer to anything but show (is-enabled of the rpcbind units after W1).
    'systemctl (other)': 'disabled\n',
    # f3's boot time in sysctl -n's form (not recorded): nfs7-serve.sh counts a process's start from it,
    # for the proof before a signal (review vk5, X1).
    'sysctl -n kern.boottime': '{ sec = 1700000000, usec = 0 } Tue Nov 14 22:13:20 2023\n',
    # ps -o jid of a process that is not in the run's jail: on the host, and in another jail.
    'ps jid (the host)': '0\n',
    'ps jid (another jail)': '7\n',
}


def _replace(old, new):
    def edit(text):
        assert old in text, 'fault input: %r is not in the answer' % old
        return text.replace(old, new, 1)
    return edit


def _zrepl_third_job(text):
    local = text[text.index('Job: local_zfs_snapshots'):text.index('== end')]
    return text.replace('== end', local.replace('local_zfs_snapshots', 'third') + '== end')


def _nm_profile_in_etc(conns):
    lan_row = next(l for l in conns.splitlines() if l.split(':')[0] == lan()['uuid'])
    return conns.replace(NM_RUN + 'Wired', lan_row.split(':')[2].rsplit('/', 1)[0] + '/Wired')


def _card_mtu(mtu):
    def edit(link):
        card = next(l for l in link.splitlines() if NIC_MAC in l)
        return link.replace(card, card.replace(' mtu 1500 ', ' mtu %d ' % mtu))
    return edit


FAULTS = {
    # zrepl status dumps (W0 B3; the recorded 07:37 dump edited).
    'zrepl: push job error': _replace('     zroot/bhyve/rocky                   DONE (step 21/21',
                                      '     zroot/bhyve/rocky                   ERROR (step 20/21'),
    'zrepl: push job planning-error': _replace('   Status: done\n', '   Status: planning-error\n'),
    'zrepl: exit status 1 without its dependent-clones line': _replace(
        "      ), (@2026-08-11-00:05:56-0: zfs exited with error: exit status 1\n",
        "      ), (@2026-08-11-00:05:56-0: zfs exited with error: exit status 1\n"
        "      ), (@2026-09-01-00:00:00-0: zfs exited with error: exit status 1\n      stderr:\n"),
    'zrepl: another dataset fails': _replace(
        '   zroot/var/log                                 Completed  (destroy 1 of 21 snapshots)',
        '   zroot/var/log                                 ERROR:destroys failed: (@x: dataset is busy\n      )'),
    'zrepl: another reason on the known dataset': _replace('snapshot has dependent clones', 'dataset is busy'),
    'zrepl: a snapshotting error': _replace('   State: waiting\n',
                                            '   State: waiting\n   zroot/usr SnapErr: zfs snapshot failed\n'),
    'zrepl: no push job': _replace('Job: f3_to_f2_freebsd', 'Job: something_else'),
    'zrepl: the known error in a third job': _zrepl_third_job,
    # The bhyve devices line (W5b's slot check), from devices_line('A').
    'devices: network1 at slot 6': lambda line: line + ' -s 0:6:0,virtio-net,tap1',
    'devices: network1 twice at 0:5:1': _replace(' -s 0:6:0', ' -s 0:5:1,virtio-net,tap1 -s 0:5:1,fbuf -s 0:6:0'),
    # f3 snapshots (the memory rule's refusals).
    'snapshot: a vmm context for hfs-test0': lambda t: vary(t, sections={'vmm': ['hfs-test0']}),
    'snapshot: a zq3 launch': lambda t: vary(t, sections={'daemons': [' 77 bhyve: hfs-zq3-r1']}),
    'snapshot: a run daemon': lambda t: vary(t, sections={'daemons': [
        ' 78 homelabfs nfs-serve --config /var/tmp/hfs-nfs7-x/w6/config.json']}),
    # W0 preflight reads.
    'f3: a run directory with another name': lambda t: vary(t, add={'run dirs': ['/var/tmp/hfs-nfs7-old']}),
    'f3: a daemon on the plan port': lambda t: vary(t, sections={'sockstat': [
        NOT_RECORDED['sockstat daemon'].replace('@PID@', '1').rstrip()]}),
    'rocky: an NFS mount': lambda t: vary(t, add={'nfs mounts': ['/mnt 10.0.0.1:/x nfs']}),
    # Rocky's NetworkManager and links (B6).
    'nm: the card profile stored in /etc': _nm_profile_in_etc,
    'ip link: card MTU 9000': _card_mtu(9000),
}

FAULT_ANSWERS = {
    # nmcli -g match.interface-name of the LAN connection: matched by name, not MAC.
    'nmcli match.interface-name': 'enp*',
    # A connection named as nfs7-rocky.sh's private one that this run did not make.
    'nmcli connection names (hfsnfs)': 'hfsnfs\n',
    # f3 forwards packets (nfs7-net.sh refuses).
    'sysctl -n net.inet.ip.forwarding (on)': '1\n',
    # f3's swap in use, KiB (phase C).
    'swapinfo used (2048 KiB)': '2048\n',
    # Rocky's boot units: wait-online took 31 s (9 s .. 40 s); wg0 still activating.
    'systemctl show boot (wait-online 31 s)': ''.join(
        l + '\n' for l in _units(('active', 'success'), 'active', (9000000, 40000000, 41000000))),
    'systemctl show boot (wg0 activating)': ''.join(
        l + '\n' for l in _units(('active', 'success'), 'activating', (9000000, 11000000, 0))),
    # W1's transaction listing with a forbidden package, repository or section.
    'dnf listing (kernel-core)': dnf_listing(dep='kernel-core'),
    'dnf listing (systemd-libs)': dnf_listing(dep='systemd-libs'),
    'dnf listing (epel)': dnf_listing(repo='epel'),
    'dnf listing (Upgrading:)': dnf_listing(section_name='Upgrading:'),
    # nft chains below prep-net's priority, and with a symbolic priority nft does not know.
    'nft chains (raw - 10)': nft_chains(priority='raw - 10'),
    'nft chains (unknown name)': nft_chains(priority='weird'),
    # W5b: the LAN card's f0 name renamed by the recorded default .link, not the pin.
    'udevadm (W5b, default .link)': NOT_RECORDED['udevadm (W5b)'].replace(
        '/etc/systemd/network/10-hfs-lan.link', udev_lan().split('ID_NET_LINK_FILE=')[1].split()[0]),
}
