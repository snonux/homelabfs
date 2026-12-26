#!/usr/bin/env python3
"""canary_rehearse.py (task yk5; the rehearsal is xk5, CN9): what canary-rehearse.sh
puts between the real driver and two local VMs. docs/lab/Canary-rehearsal.md.

  canary_rehearse.py hosts            is the hosts file good, and is every host on the loopback?
  canary_rehearse.py look             are the two VMs what the rehearsal needs? (reads only)
  canary_rehearse.py ssh ARGS...      stands on PATH as `ssh`: f3 and rocky.lan become the VMs
  canary_rehearse.py power            plays vm-bhyve: switches the Rocky VM off and on when it is asked
  canary_rehearse.py plant CHECKOUT BIN RUN   the planted suite record, gate and values
  canary_rehearse.py tty RUN CMD...   runs CMD on a terminal and types the run's name
  canary_rehearse.py played           the list of what is played, as the page has it

Environment: REHEARSE_HOSTS (the hosts file), REHEARSE_WORK (the work directory).

The hosts file is KEY=VALUE, outside every checkout of the repository:

  F3_SSH=ssh -p 2201 root@127.0.0.1           the FreeBSD VM (doas there, as on f3); the host is the last word
  ROCKY_SSH=ssh -p 2202 root@127.0.0.1        the Rocky VM; the next three must be of this very VM
  ROCKY_STATE=CMD    prints a line with `running`, or with `stopped`, `shut off` or `off`
  ROCKY_START=CMD    starts the Rocky VM and returns
  ROCKY_STOP=CMD     asks it to go down cleanly; `guest` for `systemctl poweroff` in it
  IMAGES=DIRECTORY   where the VMs' disks lie; its free space is looked at

Exit status: 0, 1 a VM is not as needed, 2 refused; `ssh`: that of the call.
"""
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import pty
import re
import shlex
import shutil
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent
KEYS = ('F3_SSH', 'ROCKY_SSH', 'ROCKY_STATE', 'ROCKY_START', 'ROCKY_STOP', 'IMAGES')
# The lab's names, as a whole word of a command or as the host behind a user name.
LAB = re.compile(r'(?:^|[@/\s=:,])(?:f[0-3]|rocky|r[0-3]|hfs-test[0-2])(?:\.lan|\.wg\S*)?(?=$|[\s:/,])|\.lan\b', re.I)
LAB_POWER = re.compile(r'(?:^|[@/\s=:,])f[0-3](?:\.\S*)?(?=$|[\s:/,])|\.lan\b|\bssh\b', re.I)  # the VM itself may be named rocky
FORCED = re.compile(r'\b(destroy|kill|pkill|killall|reset|poweroff\s+-f|quit|system_reset)\b|(?:^|\s)-9\b')
REMOTE = re.compile(r'://[^/\s]|\+(?:tcp|tls|ssh|libssh2?)\b')  # a hypervisor on another host
MACHINE = re.compile(r'\b(?:login1|systemd1)\b|\bPowerOff\b|\b(?:systemctl|loginctl)\b[^;&|]*\b(?:poweroff|halt|reboot|soft-reboot|kexec|suspend|hibernate|hybrid-sleep|sleep|exit|rescue|emergency|isolate|default)\b')
POWER_WORDS = {'shutdown', 'poweroff', 'halt', 'reboot', 'init', 'telinit'}  # this machine's own, but behind one of
MANAGERS = {'virsh', 'qm', 'xl', 'vm', 'prlctl', 'VBoxManage', 'vboxmanage'}  # these, which speak of a VM
RUNS = re.compile(r'\s*(?:LocalCommand|PermitLocalCommand|RemoteCommand|KnownHostsCommand|ProxyCommand|ProxyJump|Include)\b', re.I)
SLOW_S = float(os.environ.get('PAIR_SLOW_S', 2))  # a call to a VM that takes longer says nothing of its clock
OPTIONS = ['-o', 'BatchMode=yes', '-o', 'PermitLocalCommand=no', '-o', 'RemoteCommand=none', '-o', 'ConnectTimeout=10', '-o', 'ServerAliveInterval=10', '-o', 'ServerAliveCountMax=3',
           '-o', 'ControlPath=none', '-o', 'ProxyJump=none', '-o', 'ClearAllForwardings=yes']
STATE = '/var/run/hfs-rehearse'
FIRST_PID = 90001  # of the played bhyve; FreeBSD's PIDs end at 99999
STOP_S = 110       # vms.sh waits about 120 s for a clean stop

# (where, what, how): everything that is played. The page has the same list.
PLAYED = (
    ('f3', '`vm list`, `vm switch list`, `vm stop rocky`, `vm start rocky`', 'a request in a file; the workstation switches the Rocky VM off and on'),
    ('f3', '`/dev/vmm`', 'one entry `rocky` while that VM runs'),
    ('f3', '`swapinfo -k` in the driver\'s reads', 'no swap in use; the watcher reads the real one'),
    ('f3', '`sysctl` of the memory in the driver\'s first read and in `vms.sh`; not the cache\'s limit', '16 GiB; 6 GiB available, 14 GiB with Rocky stopped'),
    ('f3', 'the line of Rocky\'s bhyve in `ps`', '8 GiB held; its age is that of the last start'),
    ('f3', '`zrepl status --mode dump`', 'idle'),
    ('Rocky', '`nfs7-rocky.sh lan-check`', 'passes'),
    ('Rocky', '`nfs7-rocky.sh boot-check`', 'passes'),
    ('Rocky', '`rocky-iormesh-check.sh`', 'clean'),
)

# In front of each text that goes to `sh -s` on the FreeBSD VM.
PRELUDE = r'''# canary_rehearse.py: played commands of f3
hfs_state() { cat "${HFS_REHEARSE_ROOT-}@STATE@/state" 2>/dev/null || { echo "no power agent of the rehearsal" >&2; return 1; }; }
hfs_runs() { hfs_s=$(hfs_state) || return 1; case $hfs_s in Running*) set -- $hfs_s; HFS_PID=$2 HFS_SINCE=$3 ;; *) return 1 ;; esac; }
hfs_ask() { echo "$1" >"${HFS_REHEARSE_ROOT-}@STATE@/request.new" && mv "${HFS_REHEARSE_ROOT-}@STATE@/request.new" "${HFS_REHEARSE_ROOT-}@STATE@/request"; }
vm() {
	case "$*" in
	list)
		hfs_s=$(hfs_state) || return 1
		case $hfs_s in Running*) set -- $hfs_s; hfs_s="Running ($2)" ;; esac
		printf '%s\n' 'NAME DATASTORE LOADER CPU MEMORY VNC AUTO STATE' 'freebsd default bhyveload 1 256M - No Stopped' \
			'hfs-test0 homelabfs-lab uefi 1 2G - No Stopped' 'hfs-test1 homelabfs-lab uefi 1 2G - No Stopped' \
			'hfs-test2 homelabfs-lab uefi 1 2G - No Stopped' "rocky default uefi 4 12G - Yes $hfs_s" ;;
	'switch list')
		echo 'NAME TYPE IFACE ADDRESS PRIVATE MTU VLAN PORTS'
		if ifconfig vm-hfsnfs >/dev/null 2>&1; then echo 'hfsnfs standard vm-hfsnfs - no - - -'; fi ;;
	'stop rocky') hfs_ask stop && echo 'Sending ACPI shutdown to rocky (played)' ;;
	'start rocky')
		hfs_ask start || return 1
		hfs_i=0
		until hfs_runs; do hfs_i=$((hfs_i + 1)); [ "$hfs_i" -le 90 ] || return 1; sleep 1; done
		echo 'Starting rocky (played)' ;;
	*) echo "canary-rehearse: vm $* is not played" >&2; return 1 ;;
	esac
}
zrepl() { echo 'idle (played: there is no zrepl on the VM)'; }
swapinfo() { printf '%s\n' 'Device 1K-blocks Used Avail Capacity' '/dev/played 2097152 0 2097152 0%'; }
sysctl() {
	hfs_f=3670016; if hfs_runs; then hfs_f=1572864; fi
	case "$*" in
	'-n hw.pagesize') echo 4096 ;;
	'-n vm.stats.vm.v_free_count') echo "$hfs_f" ;;
	'-n vm.stats.vm.v_inactive_count') echo 0 ;;
	'-n kstat.zfs.misc.arcstats.size' | '-n kstat.zfs.misc.arcstats.c_min') echo 536870912 ;;
	'hw.physmem hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count kstat.zfs.misc.arcstats.size kstat.zfs.misc.arcstats.c_min vfs.zfs.arc.max net.inet.ip.forwarding')
		printf '%s\n' 'hw.physmem: 17179869184' 'hw.pagesize: 4096' "vm.stats.vm.v_free_count: $hfs_f" 'vm.stats.vm.v_inactive_count: 0' \
			'kstat.zfs.misc.arcstats.size: 536870912' 'kstat.zfs.misc.arcstats.c_min: 536870912'
		command sysctl vfs.zfs.arc.max net.inet.ip.forwarding ;;
	*) command sysctl "$@" ;;
	esac
}
ps() {
	command ps "$@" || return
	case "$*" in
	'-ax -ww -o pid= -o rss= -o args=') if hfs_runs; then echo "$HFS_PID 8388608 bhyve: rocky (bhyve)"; fi ;;
	'-ax -o pid= -o etimes= -o comm=') if hfs_runs; then echo "$HFS_PID $(($(date +%s) - HFS_SINCE)) bhyve"; fi ;;
	esac
}
ls() { case "$*" in /dev/vmm) if hfs_runs; then echo rocky; fi ;; *) command ls "$@" ;; esac; }
# canary_rehearse.py: the end of the played commands
'''.replace('@STATE@', STATE)
MARK = '# canary_rehearse.py: the end of the played commands\n'

LOOK_F3 = r'''echo "OS $(uname -s) $(uname -r)"
echo "GUEST $(sysctl -n kern.vm_guest 2>/dev/null || echo unread)"
if [ -e /dev/vmm ] || [ -e /zroot/bhyve ]; then echo "VMM yes"; else echo "VMM no"; fi
echo "UID $(id -u)"
echo "POOL $(zpool list -H -o name,health zroot 2>/dev/null | tr '\t' ' ')"
if b=$(ifconfig vm-hfsnfs 2>/dev/null); then echo "BRIDGE yes $(printf '%s\n' "$b" | awk '$1 == "member:" {m++} $1 == "inet" {a++} END {print m + 0, a + 0}')"; else echo "BRIDGE no"; fi
if pfctl -sr >/dev/null 2>&1; then echo "PF yes"; else echo "PF no"; fi
if grep -q zrepl /etc/rc.conf 2>/dev/null || pgrep -x zrepl >/dev/null 2>&1; then echo "ZREPL yes"; else echo "ZREPL no"; fi
echo "LEFT $( (@RUNS@; zfs list -H -o name -r zroot/hfs-canary 2>/dev/null | sed 1d; jls name 2>/dev/null | grep hfsnfs7) | tr '\n' ' ')"
echo "MEM $(sysctl -n hw.physmem)"
echo "ARC $(sysctl -n vfs.zfs.arc.max)"
echo "SWAP $(swapinfo -k | awk 'NR > 1 && $1 != "Total" {all += $2; used += $3} END {print all + 0, used + 0}')"
echo "NOW $(date +%s)"
echo "END"
'''
LOOK_ROCKY = r'''echo "OS $(. /etc/os-release && echo "$ID $VERSION_ID")"
echo "GUEST $(systemd-detect-virt 2>/dev/null || true)"
echo "UID $(id -u)"
echo "LAN $(ip -o -4 addr show | grep -c ' @LAN_IP@/')"
echo "CARD $(ip -o link show | grep -ic ' @MAC@ ')"
echo "SELINUX $(getenforce 2>/dev/null)"
echo "UTILS $(rpm -q nfs-utils 2>/dev/null | grep -c '^nfs-utils-[0-9]')"
echo "MISSING $(for c in socat nft nmcli python3; do command -v "$c" >/dev/null 2>&1 || printf '%s ' "$c"; done)"
echo "WHO $(who | wc -l | tr -d ' ')"
echo "LEFT $( (@RUNS@; ls -d /run/hfs-c6 2>/dev/null) | tr '\n' ' ')"
echo "NOW $(date +%s)"
echo "END"
'''


# What runs have left. The tools make the parent hfs-nfs7-keep and nobody removes it: empty it is nothing.
RUNS_LEFT = r'''for d in /var/tmp/hfs-nfs7-*; do
if [ ! -e "$d" ] && [ ! -L "$d" ]; then continue; fi
if [ "$d" = /var/tmp/hfs-nfs7-keep ] && [ -d "$d" ] && [ ! -L "$d" ] && k=$(ls -A "$d") && [ -z "$k" ]; then continue; fi
echo "$d"; done'''
LOOK_F3, LOOK_ROCKY = (text.replace('@RUNS@', RUNS_LEFT) for text in (LOOK_F3, LOOK_ROCKY))


class Refused(Exception):
    pass


def constant(name):
    return re.search(r'(?m)^%s=(\S+)$' % name, (HERE / 'nfs7-rocky.sh').read_text())[1]


def one_host(key, words):
    """ssh, its options and the host: a word behind the host would stand before every command there."""
    if words[0] not in ('ssh', '/usr/bin/ssh') or len(words) < 2:
        raise Refused('%s is not "ssh [options] host"' % key)
    i = 1
    while i < len(words) and words[i].startswith('-'):
        value = words[i + 1] if i + 1 < len(words) else ''
        if words[i] == '-o' and RUNS.match(value):
            raise Refused('%s: -o %s would run a command or go another way' % (key, value))
        if not (words[i] in ('-p', '-l', '-i', '-F', '-o') and value) and not re.fullmatch(r'-p\d+|-4|-6', words[i]):
            raise Refused('%s: the option %s; known are -p, -l, -i, -F, -o NAME=VALUE, -4 and -6' % (key, words[i]))
        i += 2 if words[i] in ('-p', '-l', '-i', '-F', '-o') else 1
    if len(words) != i + 1:
        raise Refused('%s: the host must be its last word, and nothing behind it' % key)


def own_power(value):
    """Does VALUE have a power word of this machine, whatever stands before it (timeout 9, nohup, env A=1)?"""
    for part in re.split(r'[;&|()`\n]', re.sub(r'[\'"]', ' ', value)):
        words = [w.rsplit('/', 1)[-1] for w in part.split()]
        if any(w in POWER_WORDS and not MANAGERS & set(words[:i]) for i, w in enumerate(words)):
            return True
    return False


def power_command(key, value):
    if FORCED.search(value):
        raise Refused('%s would end the VM by force' % key)
    if REMOTE.search(value):
        raise Refused('%s asks a hypervisor on another host' % key)
    if MACHINE.search(value) or own_power(value):
        raise Refused('%s would switch this machine off, not a VM' % key)


def read_hosts():
    """The hosts file, or a refusal: not in a checkout, exactly the keys, no name of the lab, nothing forced."""
    path = Path(os.environ.get('REHEARSE_HOSTS', '')).resolve()
    if not path.is_file():
        raise Refused('the hosts file %s is not there' % path)
    if any((d / 'tools/lab/canary-window.sh').exists() for d in path.parents):
        raise Refused('the hosts file must be outside the repository')
    out = {}
    for line in path.read_text().splitlines():
        if not line.strip() or line.lstrip().startswith('#'):
            continue
        key, eq, value = line.partition('=')
        if not eq or key not in KEYS or key in out or not value.strip():
            raise Refused('the hosts file: a line that is not one of %s=..., once' % ', '.join(KEYS))
        if key == 'IMAGES':
            if not Path(value.strip()).is_dir():
                raise Refused('IMAGES is no directory')
            out[key] = [value.strip()]
            continue
        power = key.startswith('ROCKY_ST')
        if (LAB_POWER if power else LAB).search(value):
            raise Refused('%s names a host of the lab' % key)
        if power:
            power_command(key, value)
        out[key] = shlex.split(value)
    if sorted(out) != sorted(KEYS):
        raise Refused('the hosts file has not all of %s' % ', '.join(KEYS))
    for key in ('F3_SSH', 'ROCKY_SSH'):
        one_host(key, out[key])
    if out['F3_SSH'] == out['ROCKY_SSH']:
        raise Refused('F3_SSH and ROCKY_SSH are the same host')
    return out


def real_ssh():
    """The ssh behind this one on PATH."""
    own = os.path.realpath(os.path.join(os.environ.get('REHEARSE_WORK', '/nonexistent'), 'bin'))
    path = os.pathsep.join(p for p in os.environ['PATH'].split(os.pathsep) if os.path.realpath(p or '.') != own)
    found = shutil.which('ssh', path=path)
    if not found:
        raise Refused('no ssh on PATH')
    return found


def command(hosts, key, *extra):
    return [real_ssh(), *extra, *OPTIONS, *hosts[key][1:]]


def loopback(hosts, key):
    """What ssh itself makes of the command must be the loopback, with nothing between."""
    p = subprocess.run(command(hosts, key, '-G'), capture_output=True, text=True, timeout=60, stdin=subprocess.DEVNULL)
    conf = dict((l.split(' ', 1) + [''])[:2] for l in p.stdout.splitlines() if l)
    host = conf.get('hostname', '')
    try:
        good = host == 'localhost' or ipaddress.ip_address(host.strip('[]')).is_loopback
    except ValueError:
        good = False
    if p.returncode or not good:
        raise Refused('%s does not go to the loopback (ssh -G: hostname %s)' % (key, host or 'not read'))
    for name in ('proxycommand', 'proxyjump', 'knownhostscommand'):
        if conf.get(name, 'none') not in ('none', ''):
            raise Refused('%s goes through another host or runs a command (%s)' % (key, name))


def hosts_ok():
    hosts = read_hosts()
    for key in ('F3_SSH', 'ROCKY_SSH'):
        loopback(hosts, key)
    return hosts


def ask(hosts, key, text):
    """A text that only reads, straight to a VM, as {KEY: words}."""
    shell = 'doas -n /bin/sh -s' if key == 'F3_SSH' else 'bash -s'
    t0 = time.time()
    p = subprocess.run(command(hosts, key) + [shell], input=text, capture_output=True, text=True, timeout=120)
    got = dict((l.split(' ', 1) + [''])[:2] for l in p.stdout.splitlines() if l)
    if p.returncode or 'END' not in got:
        raise Refused('%s: the VM was not read (status %d): %s' % (key, p.returncode, p.stderr.strip()[-200:]))
    got['OFF'] = max(0, t0 - 1 - int(got['NOW']), int(got['NOW']) - time.time())
    return got


def call_s(hosts, key):
    """The seconds of a call that does nothing: the better of two."""
    took = []
    for _ in range(2):
        t0 = time.monotonic()
        subprocess.run(command(hosts, key) + ['true'], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=120)
        took.append(time.monotonic() - t0)
    return min(took)


def slow_calls(hosts):
    """A VM's sshd that looks up the caller's name waits 30 s where there is no DNS."""
    return ['%s: a call takes %d s, not under %g: "10.0.2.2 pair-host" into its /etc/hosts' % (name, s, SLOW_S)
            for name, s in (('f3', call_s(hosts, 'F3_SSH')), ('Rocky', call_s(hosts, 'ROCKY_SSH'))) if s > SLOW_S]


def look():
    """The VMs are VMs, not the lab's hosts, and as the rehearsal needs them. Refused comes first."""
    hosts = hosts_ok()
    f3 = ask(hosts, 'F3_SSH', LOOK_F3)
    rocky = ask(hosts, 'ROCKY_SSH', LOOK_ROCKY.replace('@LAN_IP@', constant('LAN_IP').replace('.', r'\.')).replace('@MAC@', constant('MAC')))
    if not f3['OS'].startswith('FreeBSD ') or f3['GUEST'] in ('none', 'unread', '') or f3['VMM'] != 'no':
        raise Refused('F3_SSH is no FreeBSD in a VM, or it runs VMs itself: it may be a host of the lab')
    if not rocky['OS'].startswith('rocky ') or rocky['GUEST'] in ('none', 'bhyve', '') or rocky['LAN'] != '0':
        raise Refused('ROCKY_SSH is no Rocky in a local VM, or it runs under bhyve or has the address of the lab\'s Rocky')
    bridge = f3['BRIDGE'].split()
    wrong = [text for ok, text in (
        (f3['GUEST'] == rocky['GUEST'] == 'kvm', 'a VM without KVM (f3 %s, Rocky %s): the daemon starts too slowly there, F1 then ends as NOT KNOWN' % (f3['GUEST'], rocky['GUEST'])),
        (f3['POOL'] == 'zroot ONLINE', 'f3: no healthy pool zroot'),
        (f3['UID'] == '0', 'f3: doas gives no root'),
        (bridge[0] == 'yes' and bridge[1:] == ['1', '0'], 'f3: the bridge vm-hfsnfs with the private card as its one member and no address'),
        (int(f3['MEM']) >= 1800 << 20, 'f3: less than 2 GiB of memory'),
        (0 < int(f3['ARC']) <= 512 << 20, 'f3: no limit of the ZFS cache, or one over 512 MiB: sysctl vfs.zfs.arc.max=536870912, after each start'),
        (int(f3['SWAP'].split()[0]) >= 1 << 20 and f3['SWAP'].split()[1] == '0', 'f3: less than 1 GiB of swap, or swap in use'),
        (f3['PF'] == 'yes', 'f3: pf is not loaded (kldload pf)'),
        (f3['ZREPL'] == 'no', 'f3: zrepl is there; its answer is played'),
        (not f3['LEFT'].strip(), 'f3: something of an earlier rehearsal is left (%s): take the VM back to its snapshot' % f3['LEFT'].strip()),
        (rocky['OS'].startswith('rocky 9'), 'Rocky: not version 9'),
        (rocky['UID'] == '0', 'Rocky: ssh gives no root'),
        (rocky['CARD'] == '1', 'Rocky: no card, or more than one, with the private MAC of nfs7-rocky.sh (MAC=)'),
        (rocky['SELINUX'] == 'Enforcing', 'Rocky: SELinux is not Enforcing'),
        (rocky['UTILS'] == '1', 'Rocky: nfs-utils is not installed'),
        (not rocky['MISSING'].strip(), 'Rocky: not installed: %s' % rocky['MISSING'].strip()),
        (rocky['WHO'] == '0', 'Rocky: somebody is logged in; F3 refuses then'),
        (not rocky['LEFT'].strip(), 'Rocky: something of an earlier rehearsal is left (%s): take the VM back to its snapshot' % rocky['LEFT'].strip()),
        (max(f3['OFF'], rocky['OFF']) <= 2, 'a VM\'s clock is more than 2 s from this machine\'s'),
        (power_state(hosts) == 'on', 'ROCKY_STATE does not say that the Rocky VM runs'),
    ) if not ok] + slow_calls(hosts)
    for text in wrong:
        print('NOT READY ' + text)
    print('VMS f3 %s (%s), Rocky %s (%s)' % (f3['OS'], f3['GUEST'], rocky['OS'], rocky['GUEST']))
    return 1 if wrong else 0


# --- ssh -----------------------------------------------------------------------------------


def note(what):
    with open(os.path.join(os.environ['REHEARSE_WORK'], 'played.log'), 'a') as f:
        f.write('%s %s\n' % (time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()), what))


def played_call(host, cmd, text):
    """The whole answer of a call that never reaches a VM, or None."""
    words = cmd.split(' -- ', 1)[1].split() if ' -- ' in cmd else []
    if host == 'f3':
        return 'idle (played: there is no zrepl on the VM)' if cmd == 'doas -n zrepl status --mode dump' else None
    if words and words[0] == 'lan-check' and '# nfs7-rocky.sh' in text[:300]:
        return 'network1: played\nPASS lan-check: played'
    if words and words[0] == 'boot-check' and '# nfs7-rocky.sh' in text[:300]:
        return 'PASS boot-check: played'
    if cmd == 'bash -s' and text == (HERE / 'rocky-iormesh-check.sh').read_text():
        return 'iormesh-check: clean'
    return None


def ssh(argv):
    """One call of the driver or of the sheet: only its two hosts, and only on the VMs."""
    args = list(argv)
    if args == ['--who']:  # canary-rehearse.sh asks before each step; no real ssh knows the word
        print('STAND-IN ' + os.environ['REHEARSE_WORK'])
        return 0
    while args and args[0].startswith('-'):
        if args[0] != '-o' or len(args) < 2:
            raise Refused('ssh %s: only -o is known here' % args[0])
        args = args[2:]
    host = {'f3': 'f3', 'root@rocky.lan': 'rocky'}.get(args[0] if args else '')
    cmd = ' '.join(args[1:])
    if not host or not cmd:
        raise Refused('ssh to %s: not one of the two hosts, or no command' % (args[0] if args else 'nobody'))
    target = command(hosts_ok(), 'F3_SSH' if host == 'f3' else 'ROCKY_SSH') + [cmd]
    script = re.match(r'(doas -n /bin/sh -s|bash -s)( -- .*)?$', cmd, re.S)
    if cmd == 'doas -n zrepl status --mode dump' or script:
        data = sys.stdin.buffer.read() if script else b''
        answer = played_call(host, cmd, data.decode('utf-8', 'replace'))
        if answer is not None:
            note('%s PLAYED %s' % (host, cmd[:120]))
            print(answer)
            return 0
        if host == 'f3':
            data = PRELUDE.encode() + data
        return subprocess.run(target, input=data).returncode
    if host == 'f3' and re.search(r'\b(vm|zrepl|swapinfo|bhyvectl|shutdown|reboot)\b(?! *=)', re.sub(r'/\S+', '', cmd)):
        raise Refused('f3: %s: a command that is played only in a text' % cmd[:80])
    os.execv(target[0], target)


# --- the power of the Rocky VM ----------------------------------------------------------------


def power_state(hosts):
    p = subprocess.run(hosts['ROCKY_STATE'], capture_output=True, text=True, timeout=30, stdin=subprocess.DEVNULL)
    said = p.stdout.strip().lower()
    if re.search(r'\b(stopped|shut off|shutoff|off|not running)\b', said):
        return 'off'
    return 'on' if re.search(r'\brunning\b', said) else 'unknown'


def on_f3(hosts, text):
    return subprocess.run(command(hosts, 'F3_SSH') + ['doas -n /bin/sh -s'], input=text, capture_output=True, text=True, timeout=60)


def say_state(hosts, state, done=''):
    text = 'umask 022; d=%s; mkdir -p "$d" && echo "%s" >"$d/state.new" && mv "$d/state.new" "$d/state"' % (STATE, state)
    if done:
        text += ' && { [ "$(cat "$d/request")" != %s ] || unlink "$d/request"; }' % done
    for _ in range(30):
        if on_f3(hosts, text + '\n').returncode == 0:
            return
        time.sleep(2)
    raise Refused('the state of Rocky was not written on the FreeBSD VM')


def wait_power(hosts, want, seconds):
    t0 = time.monotonic()
    while time.monotonic() - t0 < seconds:
        if power_state(hosts) == want:
            return True
        time.sleep(1)
    return False


def answers(hosts):
    try:
        return subprocess.run(command(hosts, 'ROCKY_SSH') + ['true'], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=60).returncode == 0
    except subprocess.TimeoutExpired:
        return False


def power_do(hosts, what, pid):
    """One request, never by force: a VM that does not go down stays, and the driver runs into its own limit."""
    want = 'off' if what == 'stop' else 'on'
    if power_state(hosts) != want:
        if what == 'stop' and hosts['ROCKY_STOP'] == ['guest']:
            p = subprocess.run(command(hosts, 'ROCKY_SSH') + ['systemctl poweroff'], stdin=subprocess.DEVNULL, timeout=60)
        else:
            p = subprocess.run(hosts['ROCKY_STOP' if what == 'stop' else 'ROCKY_START'], stdin=subprocess.DEVNULL, timeout=120)
        note('power %s: status %d' % (what, p.returncode))
    if not wait_power(hosts, want, STOP_S):
        note('power %s: the VM is not %s after %d s; nothing is forced' % (what, want, STOP_S))
        return False
    if what == 'stop' and answers(hosts):
        note('power stop: ROCKY_STATE says off, but the VM behind ROCKY_SSH still answers: ANOTHER VM WENT DOWN. The hosts file names a wrong one')
        return False
    say_state(hosts, 'Stopped' if what == 'stop' else 'Running %d %d' % (pid, time.time()), what)
    note('power %s: the VM is %s' % (what, want))
    return True


def power():
    """Until its parent is gone or $W/power.stop is there. It lives through a kill of the driver."""
    hosts, parent, pid = hosts_ok(), os.getppid(), FIRST_PID
    stop = Path(os.environ['REHEARSE_WORK']) / 'power.stop'
    if power_state(hosts) != 'on':
        raise Refused('the Rocky VM does not run')
    say_state(hosts, 'Running %d %d' % (pid, time.time()))
    print('POWER ready', flush=True)
    while os.getppid() == parent and not stop.exists():
        try:
            what = on_f3(hosts, 'cat %s/request 2>/dev/null; exit 0\n' % STATE).stdout.strip()
        except subprocess.SubprocessError:  # one slow answer in a day
            what = ''
        if what in ('stop', 'start'):
            pid += what == 'start'
            power_do(hosts, what, pid)
        time.sleep(float(os.environ.get('REHEARSE_POWER_S', 3)))
    return 0


# --- what is planted, and the terminal ----------------------------------------------------------


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def built_of(binary):
    """The commit that the go tool wrote into the program: B5 compares it with `go version -m`."""
    data = Path(binary).read_bytes()
    commit = set(re.findall(rb'vcs\.revision=([0-9a-f]{40})\n', data))
    if len(commit) != 1 or b'vcs.modified=false\n' not in data:
        raise Refused('%s was not built from a clean checkout (vcs.revision, vcs.modified)' % binary)
    return commit.pop().decode()


def suite_record(commit):
    """(command, text) of the suite: the record that --suite names, as it is, or a planted one."""
    if os.environ.get('REHEARSE_SUITE'):
        text = Path(os.environ['REHEARSE_SUITE']).read_text()
        said = re.search(r'(?m)^command: (.+)$', text)
        if not said or 'commit: %s\n' % commit not in text:
            raise Refused('the record of --suite is not of the program\'s commit %s, or has no command' % commit)
        return said[1], text
    said = 'PLANTED by canary-rehearse.sh, no suite ran'
    return said, 'commit: %s\ncommand: %s\nresult: PASS\n' % (commit, said)


def times(checkout):
    """The plan's own times for the 24 hours; one hour at the plan's pace for the rehearsal."""
    if os.environ.get('REHEARSE_DAY') == '1':
        plan = json.loads((Path(checkout) / 'docs/lab/canary-values.json').read_text())
        return {k: plan[k] for k in ('watch_hours', 'pace_seconds', 'min_rounds')}
    return {'watch_hours': 1, 'pace_seconds': 300, 'min_rounds': 8}


def plant(checkout, binary, run):
    """The evidence that a run on VMs cannot have: named as planted, only in the disposable checkout."""
    commit = built_of(binary)
    results, day = Path(checkout) / 'docs/lab/results', run.split('-')[1]
    gate = results / (day + '-guest-gate-r901')
    shutil.copytree(results / '20261223-guest-gate-r9', gate)
    plan = json.loads((gate / 'plan.json').read_text())
    plan['artifacts']['homelabfs'] = sha(binary)
    (gate / 'plan.json').write_text(json.dumps(plan, indent=1, sort_keys=True))
    (gate / 'plan.sha256').write_text(sha(gate / 'plan.json') + '\n')
    with open(gate / 'journal', 'a') as f:  # a gate of today ends its journal so
        f.write('%s undone\n' % time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()))
    (gate / 'PLANTED.md').write_text('Planted by canary-rehearse.sh: r9 with the hash of the rehearsal\'s program. No gate ran with it.\n')
    work = Path(os.environ['REHEARSE_WORK'])
    said, text = suite_record(commit)
    (work / 'suite.txt').write_text(text)
    values = {'HOMELABFS_COMMIT': commit, 'HOMELABFS_SHA256': sha(binary), 'FULL_SUITE_COMMAND': said, 'SMOKE_GATE': gate.name}
    (work / 'values.json').write_text(json.dumps(dict(times(checkout), placeholders=[
        {'name': k, 'value': v, 'from': 'canary-rehearse.sh'} for k, v in values.items()]), indent=1))
    return 0


def tty(run, cmd):
    """CMD with a terminal of its own, on which the run's name is typed once, when it is asked for."""
    seen = []

    def screen(fd):
        data = os.read(fd, 1024)
        asked = b'Type the name' in b''.join(seen)
        seen.append(data)
        if not asked and b'Type the name' in b''.join(seen):
            os.write(fd, (run + '\n').encode())
        return data
    status = pty.spawn(cmd, screen, lambda fd: b'')
    return os.waitstatus_to_exitcode(status)


def main(argv):
    what, args = (argv or [''])[0], argv[1:]
    try:
        if what == 'ssh':
            return ssh(args)
        if what == 'hosts' and not args:
            return 0 if hosts_ok() else 2
        if what == 'look' and not args:
            return look()
        if what == 'power' and not args:
            return power()
        if what == 'plant' and len(args) == 3:
            return plant(*args)
        if what == 'tty' and len(args) > 1:
            return tty(args[0], args[1:])
        if what == 'played' and not args:
            print('\n'.join('| %s | %s | %s |' % row for row in PLAYED))
            return 0
    except (Refused, OSError, ValueError, subprocess.SubprocessError) as e:
        print('REFUSED canary-rehearse: %s' % e, file=sys.stderr)
        return 2
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
