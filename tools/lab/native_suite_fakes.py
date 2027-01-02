"""The fake lab of the native suite (task 205), for its tests and its rehearsal.

f3, Rocky and the VMs are the fakes of test_fence_window.py, here with all three
guests. A guest is a folder with fake zfs, zpool, ifconfig, route, ping and
sockstat. Fast: hfs-native is a stub in the guests, and the judge says what a file
tells it. Real (HFS_NATIVE_REAL): the guests are network namespaces with the lab's
addresses, and homelabfs, etcd and hfs-native are real processes in them.

    unshare -Urn python3 -B native_suite_fakes.py BINARIES [--parts A,B]

runs `plan`, `facts`, `window --apply` and `finish` of the real driver that way and
prints the parts of what they say. BINARIES holds homelabfs and hfs-native for this
machine. --keep DIR, last, puts the evidence and the whole output into DIR, a new
folder. TMPDIR must be short: a daemon's socket has at most 107 bytes for its path.
"""
from pathlib import Path
import os
import signal
import shutil
import subprocess
import sys
import time

import test_fence_window as fence

HERE = fence.HERE
WINDOW = HERE / 'native-suite-window.sh'
RUN = 'native-suite-20270102-r1'
NET = HERE / 'native_suite_net.py'
write = fence.write

# What the fake ssh does for a guest: one without power gives no answer.
GUEST_SSH = r'''*root@172.31.253.1[123]*)
	a=${all##*root@172.31.253.1}; n=$((${a%% *} - 1))
	p=$(cat "$T/pid-hfs-test$n" 2>/dev/null) && [ -d "/proc/$p" ] && ! grep -q '^State:.Z' "/proc/$p/status" || exit 255
	[ ! -e "$T/silent-$n" ] || exit 255
	last=
	for last; do :; done
	in_ns=
	[ ! -e "$T/ns-$n" ] || in_ns="nsenter -t $(cat "$T/ns-$n") -n"
	g() { env -i T="$T" GUEST_N="$n" PATH="$T/guest:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin" $in_ns "$@" 8>&- 9>&-; }
	case "$last" in
	*'shutdown -p now') kill "$p" ;;
	true) ;;
	'cat >'*) cat > "$T/g$n${last#cat >}" ;;
	'tar -xof - -C '*) tar -xof - -C "$T/g$n${last#tar -xof - -C }" ;;
	'/bin/sh -s -- '*)
		cat > "$T/gstdin.$$"
		echo "$n ${last#/bin/sh -s -- }" >> "$T/guest-calls"
		sed -i -e "s#^P=\$#P=$T/g$n#" -e 's#^PATH=/sbin.*#:#' "$T/gstdin.$$"
		eval "g sh -s -- ${last#/bin/sh -s -- }" < "$T/gstdin.$$" ;;
	*) echo "unexpected guest call $last" >&2; exit 99 ;;
	esac ;;
'''

ZFS = r'''#!/bin/sh
echo "$GUEST_N zfs $*" >> "$T/zfs-calls"
for last; do :; done
case $1 in
list) grep -q "^$last\$" "$T/g$GUEST_N/zfs" 2>/dev/null && echo "$last" ;;
set) echo "$GUEST_N zfs $*" >> "$T/row-calls" ;;
create) m=$(printf '%s\n' "$@" | sed -n 's/^mountpoint=//p'); mkdir -p "$m"; echo "$last" >> "$T/g$GUEST_N/zfs" ;;
get) cat "$T/guest-free" 2>/dev/null || echo 16000000000 ;;
snapshot) echo "$last" >> "$T/g$GUEST_N/zfs" ;;
*) exit 9 ;;
esac
'''

IFCONFIG = r'''#!/bin/sh
f=$T/g$GUEST_N/addresses
net() { [ ! -e "$T/ns-$GUEST_N" ] || python3 -B "$T/net.py" "$@"; }
case "$*" in
-a) echo 'lo0: flags=8049<UP> metric 0 mtu 16384'; printf '\tinet 127.0.0.1 netmask 0xff000000\n'
	echo 'vtnet0: flags=8843<UP> metric 0 mtu 1500'; sed 's/.*/\tinet & netmask 0xffffff00/' "$f" ;;
'vtnet0 inet '*'/32 alias') a=${3%/32}; echo "$a" >> "$f"; net alias "$a" ;;
'vtnet0 inet '*' -alias') sed -i "/^$3\$/d" "$f"; net unalias "$3" ;;
*) exit 9 ;;
esac
'''

# A route that the guest's kernel takes, and `route get` as FreeBSD prints it.
ROUTE = r'''#!/bin/sh
f=$T/g$GUEST_N/routes; touch "$f"
net() { [ ! -e "$T/ns-$GUEST_N" ] || python3 -B "$T/net.py" "$@"; }
echo "$GUEST_N route $*" >> "$T/route-calls"
case "$*" in
'-n get -host '*) if grep -q "^$4\$" "$f"; then echo '      flags: <UP,GATEWAY,HOST,DONE,STATIC,BLACKHOLE>'; else echo '      flags: <UP,DONE,PINNED>'; fi ;;
'-n add -host '*' 127.0.0.1 -blackhole') echo "$4" >> "$f"; net blackhole "$4" ;;
'-n delete -host '*) sed -i "/^$4\$/d" "$f"; net open "$4" ;;
*) exit 9 ;;
esac
'''

# The listening sockets of the guest's own network.
SOCKSTAT = r'''#!/bin/sh
echo 'USER COMMAND PID FD PROTO LOCAL ADDRESS FOREIGN ADDRESS'
[ -e "$T/ns-$GUEST_N" ] || exit 0
awk -v p="$(printf ':%04X' "$3")" '$4 == "0A" && substr($2, 9) == p {print "root", "?", "?", "?", "tcp4", $2}' /proc/self/net/tcp
'''

# What the parts row-* need: a pool that is a file, and a log of each call that changes something.
ROWS = {
    'zpool': r'''#!/bin/sh
p=$T/g$GUEST_N/rowpool
case "$*" in
'list -H -o name hfsrow') exec test -e "$p" ;;
'list -H -o health '*) echo ONLINE; exit ;;
esac
echo "$GUEST_N zpool $*" >> "$T/row-calls"
case $1 in create) : > "$p"; mkdir -p "$T/g$GUEST_N/hfsrow" ;; export) [ ! -e "$T/busy-$GUEST_N" ] && rm -r "$p" "$T/g$GUEST_N/hfsrow" ;; esac
''',
    'gnop': r'''#!/bin/sh
p=$T/g$GUEST_N/rownop
[ "$1" != list ] || exec test -e "$p"
echo "$GUEST_N gnop $*" >> "$T/row-calls"
case $1 in create) : > "$p" ;; destroy) rm "$p" ;; esac
''',
    'mdconfig': r'''#!/bin/sh
p=$T/g$GUEST_N/rowmd
case $* in
'-l -v '*) [ -e "$p" ] && echo "md77 vnode 4096M $(cat "$p")"; exit ;;
-l*) exec test -e "$p" ;;
esac
echo "$GUEST_N mdconfig $*" >> "$T/row-calls"
case $1 in -a) echo "$5" > "$p" ;; -d) rm "$p" ;; esac
''',
    'fsync': '#!/bin/sh\n', 'kldload': '#!/bin/sh\n', 'kldstat': '#!/bin/sh\ntest -e "$T/ipfw-$GUEST_N"\n', 'mount': '#!/bin/sh\n',
    'ipfw': '#!/bin/sh\n[ "$1" != list ] || cat "$T/ipfw-$GUEST_N"\n', 'jot': '#!/bin/sh\n', 'nc': '#!/bin/sh\n', 'pwait': '#!/bin/sh\n', 'umount': '#!/bin/sh\n',
}

# The test of a part row-*: it starts a "daemon" on the pool of guest 0 by the way that it is given, and says what
# go test says. $T/row-says: FAIL, or hang.
ROW_TEST = r'''#!/bin/bash
if [ "$1" = -test.list ]; then
	printf 'TestLabRow%sThreeVMs\n' AllRestart EtcdAndLinks SlowReplica FullDisk BrokenDisk SlowPair
	exit
fi
echo "    from $HOME/somewhere"
for name; do :; done
name=${name#^} name=${name%$}
echo "=== RUN   $name"
env | grep ^HFS_ | sort > "$T/row-env"
for g in $HFS_M1_VMS; do "$HFS_ROWS_WAY" address "$g" && "$HFS_ROWS_WAY" ssh "$g" true || exit 9; done > "$T/row-addresses"
mkdir -p "$T/g0/hfsrow/m1-1"; cp /usr/bin/sleep "$T/g0/hfsrow/m1-1/daemon-with-client"
setsid "$T/g0/hfsrow/m1-1/daemon-with-client" 600 >/dev/null 2>&1 &
says=$(cat "$T/row-says" 2>/dev/null || echo PASS)
if [ "$says" = hang ]; then : > "$T/row-hangs"; /usr/bin/sleep 600; fi
echo "    rows_test.go:1: as it was told"
echo "--- $says: $name (1.00s)"
echo "$says"
[ "$says" = PASS ]
'''

# hfs-native in a guest, for the tests of the driver alone. fail-COMMAND makes it
# fail; the marks that it gets are its record.
STUB = r'''#!/bin/sh
c=$1; root=$3; shift 3
part=services name=
while [ $# -gt 0 ]; do case $1 in -part) part=$2 ;; -name) name=$2 ;; esac; shift; done
mkdir -p "$root/parts/$part" "$root/parts/services"
echo "{\"what\": \"$c\", \"name\": \"$name\"}" >> "$root/parts/$part/events.jsonl"
if [ -e "$T/fail-$c" ]; then echo "stub: $c fails" >&2; exit 1; fi
if [ -e "$T/silence-$c" ]; then : > "$T/silent-0"; exit 255; fi
case $c in
incarnation) echo 00000000-0000-4000-8000-000000000001 ;;
etcd-check) echo '{"leader": 1}' ;;
esac
'''

# hfs-native on the workstation: the judge says what $T/verdict-PART holds.
JUDGE = r'''#!/bin/sh
[ "$1" = judge ] || exec "$T/real/hfs-native" "$@"
p=all; [ "$2" != -part ] || p=$3
w=$(cat "$T/verdict-$p" 2>/dev/null || echo HELD)
echo "PART $p $w (a part, not the row)"
case $w in HELD) ;; FAILED) exit 1 ;; *) exit 4 ;; esac
'''


class Lab(fence.Lab):
    """The three guests, Rocky and f3 of one test."""

    real = False

    def setUp(self):
        super().setUp()
        t = self.t
        old = "*172.31.253.11*) case \"$*\" in *shutdown*) kill \"$(cat \"$T/pid-hfs-test0\")\" ;; esac ;;\n"
        self.assertIn(old, fence.SSH)
        write(t / 'bin/ssh', fence.SSH.replace(old, GUEST_SSH))
        self.assertIn("('rocky', 'hfs-test0')", fence.F3)
        write(t / 'f3/.f3', fence.F3.replace("('rocky', 'hfs-test0')", "('rocky', 'hfs-test0', 'hfs-test1', 'hfs-test2')")
              .replace("for vm in ('hfs-test1', 'iom1')", "for vm in ('iom1',)")
              .replace("print('standard' if a[0] == 'get' else 'zroot/var')", "print((rd('f3-free') or 99999999999) if 'available' in a else 'standard' if a[0] == 'get' else 'zroot/var')"))
        lab = t / 'root/zroot/bhyve/homelabfs-lab'
        for n in range(3):
            for f in ('disk0.img', 'disk1.img', 'hfs-test%d.conf' % n):
                write(lab / ('hfs-test%d' % n) / f, 'x')
            write(t / ('g%d/addresses' % n), '172.31.253.1%d\n' % (n + 1))
        for name, text in (('zfs', ZFS), ('ifconfig', IFCONFIG), ('route', ROUTE), ('sockstat', SOCKSTAT),
                           ('sha256', '#!/bin/sh\nsha256sum "$2" | cut -d" " -f1\n'),
                           *ROWS.items(),
                           ('ping', '#!/bin/sh\nfor a; do :; done\ngrep -qx "$a" "$T"/g?/addresses\n')):
            write(t / 'guest' / name, text)
        shutil.copy(NET, t / 'net.py')
        self.env.update(HFS_NFS7_MEM_WAIT='5', HFS_FENCE_GUEST_WAIT='20')
        self.binaries()

    def binaries(self):
        """Fast: stubs in the guests."""
        t = self.t
        write(t / 'real/homelabfs', '#!/bin/sh\n[ "$1" = node-init ] && mkdir "$3" && id=$(python3 -c "import uuid; print(uuid.uuid4())") && '
              'echo "{\\"format_version\\": 1, \\"node_id\\": \\"$id\\"}" | tee "$3/node.json"\n')
        write(t / 'homelabfs.freebsd', '#!/bin/sh\n')
        write(t / 'native', JUDGE)
        write(t / 'native.freebsd', STUB)
        write(t / 'rows/rows.test', ROW_TEST)
        write(t / 'rows/daemon-with-client', '#!/bin/sh\n')
        self.no_elf()

    def no_elf(self):
        """The guests here run this machine's binaries: `od` tells the driver of a
        FreeBSD one, unless $T/not-freebsd is there."""
        write(self.t / 'bin/od', '#!/bin/sh\ncat >/dev/null\n[ -e "$T/not-freebsd" ] || echo "  127  69  76  70   2   1   1   9"\n')
        write(self.t / 'bin/sleep', '#!/bin/sh\nexec /usr/bin/sleep "$(echo "$1" | awk \'{print ($1 > 1) ? 0.1 : $1}\')"\n')

    def drive(self, action, *args, run=RUN, evidence='e'):
        return subprocess.run([str(WINDOW), action, '--run', run, '--evidence', str(self.t / evidence), *args],
                              env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=1800)

    def plan(self, *args, **kw):
        t = self.t
        return self.drive('plan', *args, '--bin', str(t / 'real/homelabfs'), '--guest-bin', str(t / 'homelabfs.freebsd'),
                          '--tool', str(t / 'native'), '--guest-tool', str(t / 'native.freebsd'), **kw)

    def to_window(self, *args):
        self.ok(self.plan(*args))
        self.ok(self.drive('facts'))

    def guest(self, n, *args):
        """native-suite-guest.sh in guest n, as the driver calls it."""
        return subprocess.run([str(self.t / 'bin/ssh'), 'root@172.31.253.1%d' % (n + 1), '/bin/sh -s -- ' + ' '.join(args)],
                              input=(HERE / 'native-suite-guest.sh').read_text(), env=self.env, text=True,
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)

    def leftovers(self):
        """The processes that carry this lab's $T: the guests' own."""
        out = []
        for p in Path('/proc').glob('[0-9]*'):
            try:
                if ('T=%s\0' % self.t).encode() in (p / 'environ').read_bytes() and int(p.name) != os.getpid():
                    out.append((int(p.name), (p / 'cmdline').read_bytes().replace(b'\0', b' ').decode()))
            except OSError:
                pass
        return out

    def end(self):
        for pid, _ in self.leftovers():
            try:
                os.kill(pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        super().end()


class RealLab(Lab):
    """Real daemons, etcd and network. Needs a new network namespace with rights."""

    real = True

    def runTest(self):
        pass

    def binaries(self):
        t, src = self.t, Path(os.environ['HFS_NATIVE_REAL'])
        (t / 'real').mkdir()
        for n in ('homelabfs', 'hfs-native'):
            (t / 'real' / n).symlink_to(src / n)
        for n, of in (('native', 'hfs-native'), ('native.freebsd', 'hfs-native'), ('homelabfs.freebsd', 'homelabfs')):
            (t / n).symlink_to(src / of)
        self.no_elf()
        (t / 'bin/sleep').unlink()
        self.holders = [subprocess.Popen(['unshare', '-n', '/usr/bin/sleep', '7200']) for _ in range(3)]
        mine = os.readlink('/proc/self/ns/net')
        for n, h in enumerate(self.holders):
            while os.readlink('/proc/%d/ns/net' % h.pid) == mine:
                time.sleep(0.02)
            write(t / ('ns-%d' % n), str(h.pid))
        subprocess.run([sys.executable, '-B', str(NET), 'lab', *[str(h.pid) for h in self.holders]], check=True)
        for n, h in enumerate(self.holders):
            subprocess.run(['nsenter', '-t', str(h.pid), '-n', sys.executable, '-B', str(NET), 'up', '172.31.253.1%d' % (n + 1)], check=True)

    def end(self):
        for h in self.holders:
            h.kill()
            h.wait()
        super().end()


def rehearse(binaries, *args):
    os.environ['HFS_NATIVE_REAL'] = str(Path(binaries).resolve())
    keep = args[args.index('--keep') + 1] if '--keep' in args else None
    args = args[:args.index('--keep')] if keep else args
    text = ''
    lab = RealLab()
    lab.setUp()
    for k in ('HOLD', 'SOON', 'FRAMES'):
        if 'HFS_NATIVE_' + k in os.environ:
            lab.env['HFS_NATIVE_' + k] = os.environ['HFS_NATIVE_' + k]
    try:
        steps = (lab.plan, lambda: lab.drive('facts'), lambda: lab.drive('window', *args, '--apply'))
        for step in steps:
            r = step()
            text += r.stdout
            if r.returncode or step == steps[-1]:
                print(r.stdout[max(r.stdout.find('== part'), 0):].split('\n== finish')[0], '\n' + r.stdout.splitlines()[-1])
            if r.returncode:
                break
        left = [c for _, c in lab.leftovers() if 'hfs-native' in c or 'homelabfs ' in c]
        print('LEFT IN THE GUESTS', left)
        print('VMS rocky=%s guests=%s' % (bool(lab.pid('rocky')), [bool(lab.pid('hfs-test%d' % n)) for n in range(3)]))
        if keep:
            shutil.copytree(lab.t / 'e', keep)
            write(Path(keep) / 'rehearsal.log', text)
        return r.returncode or bool(left)
    finally:
        lab.doCleanups()


if __name__ == '__main__':
    sys.exit(rehearse(*sys.argv[1:]))
