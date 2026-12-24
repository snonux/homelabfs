"""Offline tests of power-cut-window.sh, -host.sh and -guest.sh (task o55).

f3, Rocky and the VMs are the fakes of test_fence_window.py. The guest is a
folder with fake zfs, zpool and iostat; the writer in it is the real
hfs-powercut, and "power off" kills it and takes bytes from its unsynced file.
What only measures (fill, j0, bench) is a stub. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_power_cut.py' -v
"""
from pathlib import Path
import hashlib
import json
import os
import re
import shutil
import signal
import subprocess
import tempfile
import time
import unittest

import test_fence_window as fence

HERE = fence.HERE
REPO = fence.REPO
WINDOW = HERE / 'power-cut-window.sh'
HOST = HERE / 'power-cut-host.sh'
GUEST = HERE / 'power-cut-guest.sh'
RUN = 'power-cut-20270102-r1'
LOCK = 'pid 1, %s window since 2027-01-02T10:00:00Z, log %s/driver.log\n'
write = fence.write

# What the fake ssh does for the guest: a guest without power gives no answer.
GUEST_SSH = r'''*172.31.253.11*)
	p=$(cat "$T/pid-hfs-test0" 2>/dev/null) && kill -0 "$p" 2>/dev/null || exit 255
	last=
	for last; do :; done
	g() { env -i T="$T" PATH="$T/guest:/usr/bin:/bin" "$@"; }
	case "$last" in
	*shutdown*) kill "$p" ;;
	true) ;;
	'cat >'*) f=${last#cat >}; f=$T/groot${f%% *}; sed "s#\"/pc-#\"$T/groot/pc-#" > "$f" ;;
	'/bin/sh -s -- '* | 'timeout '*' /bin/sh -s -- '*)
		cat > "$T/gstdin.$$"
		# $T/too-slow: the actions that the guest's own timeout ends, or "ACTION LASTARGUMENT".
		a=${last#*/bin/sh -s -- }; a=${a%% *}; b=${last% }; b=${b##* }
		! grep -qx -e "$a" -e "$a $b" "$T/too-slow" 2>/dev/null || { echo "$last" >> "$T/cut-short"; exit 124; }
		sed -i -e "s#^P=\$#P=$T/groot#" -e 's#^PATH=/sbin.*#:#' "$T/gstdin.$$"
		sed -i "s#^\(.*\)\"\$ROOT/bin/storagecrash.test\"#\1$T/storagecrash#" "$T/gstdin.$$"
		case "$last" in *'-- tool '* | *'-- extra '*) ;; *) sed -i "s#^	TOOL=.*#	TOOL=$T/tool#" "$T/gstdin.$$" ;; esac
		eval "g sh -s -- ${last#*/bin/sh -s -- }" < "$T/gstdin.$$" ;;
	*'hfs-powercut write '*) echo $$ > "$T/writer"; exec "$T/tool" write -round "$T/groot${last##* }" ;;
	*'hfs-powercut appends '*) echo "$last" >> "$T/appends"; if [ -e "$T/appends-as" ]; then . "$T/appends-as"; else echo 200; fi ;;
	*) echo "unexpected guest call $last" >&2; exit 99 ;;
	esac ;;
'''

CONF = '''loader="bhyveload"
cpu="2"
memory="2G"
disk0_type="nvme"
disk0_name="disk0.img"
disk1_type="%s"
disk1_name="disk1.img"
uuid="11111111-2222-3333-4444-555555555555"
'''

# sysrc FILE KEY=VALUE as FreeBSD's: it replaces the line in place.
SYSRC = r'''#!/bin/sh
case "$*" in *=*) ;; *) exec "$T/f3real/sysrc" "$@" ;; esac
echo "sysrc $*" >> "$T/sysrc"
sed -i "s#^${3%%=*}=.*#${3%%=*}=\"${3#*=}\"#" "$2"
'''

TOOL = r'''#!/bin/sh
case $1 in
fill-init | bench-init) mkdir -p "$3/workspaces" ;;
fill | fill-verify)
	# -dir DIR -run RUN -seed K: every attempt has its own name and filler.
	r=null
	[ "$1" = fill ] || r=$(tr '\n' ' ' <"$T/result")
	sed -e "s#\"name\": \"v\"#\"name\": \"$5-full-$7\"#" -e "s#\"filler\": 1,#\"filler\": $7,#" -e "s#\"result\": null#\"result\": $r#" "$T/attempt" ;;
j0 | bench) echo '{}' ;;
*) exec "$T/real-tool" "$@" ;;
esac
'''

# One attempt of `full` with every field that judge asks for.
END = {'file': 's', 'size': 5000, 'frame': 5000}
ATTEMPT = {'name': 'v', 'filler': 1, 'acked': 300, 'failed': 'IO', 'full': True, 'stop': '', 'file': 's', 'size_at_failure': 9000,
           'frame_at': 5000, 'undo_stages': ['before-undo'], 'write_error': 'write: full', 'undo_error': 'truncate: full',
           'start_error': '', 'refused': '', 'no_room': False, 'unmeasured': '', 'after': END, 'earlier': None, 'result': None}
RESULT = {'job': 'v', 'outcome': 'ok', 'error': '', 'logged': 300, 'at': 300, 'reused': False, 'fallback': '', 'block': None,
          'unverified': 0, 'tail': None, 'zeros': None, 'journal': END, 'unmeasured': '', 'streams': None}

# FreeBSD's ifconfig, as far as the guest script asks: $T/addresses has "INTERFACE ADDRESS" lines.
IFCONFIG = r'''#!/bin/sh
echo "ifconfig $*" >> "$T/ifconfig-calls"
touch "$T/addresses"
case "$*" in
'-a inet') printf 'vtnet0: flags=8863<UP> metric 0\n\tinet 172.31.253.11 netmask 0xffffff00\nlo0: flags=8049<UP>\n\tinet 127.0.0.1 netmask 0xff000000\n'
	while read -r i a; do printf '%s: flags=1\n\tinet %s netmask 0xffffffff\n' "$i" "$a"; done < "$T/addresses" ;;
'lo0 inet '*'/32 alias') echo "lo0 ${3%/32}" >> "$T/addresses" ;;
*) exit 9 ;;
esac
'''

STORAGECRASH = r'''#!/bin/sh
echo "$TMPDIR $*" >> "$T/bound-calls"
case $2 in *Repeated*) echo '    x_test.go:1: k=5: frames redone' ;; *) echo '    x_test.go:2: N=  4000: L0 3 entries' ;; esac
! grep -q "$2" "$T/bound-fails" 2>/dev/null || { echo '--- FAIL'; exit 1; }
'''

GUEST_SYSCTL = r'''#!/bin/sh
case $2 in
kern.disks) echo nda0 vtbd0 ;;
kern.geom.disk.nda0.flags) echo '34<CANDELETE,UNMAPPEDBIO,DIRECTCOMPLETION>' ;;
kern.geom.disk.vtbd0.flags) echo '3c<CANDELETE,CANFLUSHCACHE,UNMAPPEDBIO,DIRECTCOMPLETION>' ;;
esac
'''

ZFS = r'''#!/bin/sh
# $T/zfs: "NAME MOUNTPOINT" lines, $T/snaps: names of snapshots, $T/origins: "NAME ORIGIN".
echo "zfs $*" >> "$T/zfs-calls"
for last; do :; done
touch "$T/zfs" "$T/snaps" "$T/origins"
below() { awk -v s="$1" '$1 == s || index($1, s "/") == 1 || index($1, s "@") == 1 {print $1}'; }
case $1 in
list)
	case "$*" in
	*name,origin*) { echo "hfsdata0 /"; cat "$T/zfs"; } | while read -r n m; do printf '%s\t%s\n' "$n" "$(awk -v n="$n" '$1 == n {print $2; f = 1} END {if (!f) print "-"}' "$T/origins")"; done ;;
	'list -r hfsdata0') echo hfsdata0; cat "$T/zfs" ;;
	*'-d 1 '*) awk '$1 !~ /\/.*\// {print $1 "\t" 3000000000}' "$T/zfs" ;;
	*'-t all '*)
		[ ! -e "$T/no-list" ] || exit 1
		[ "$last" = hfsdata0 ] || grep -q "^$last " "$T/zfs" || exit 1
		cat "$T/zfs" "$T/snaps" | below "$last"
		[ "$last" = hfsdata0 ] || cat "$T/strange" 2>/dev/null || : ;;
	*name,mounted*) awk -v s="$last" 'index($1, s) == 1 {print $1 "\t" (seen[$1]++ ? "" : "yes")}' "$T/zfs" | sed "s#^\($(cat "$T/unmounted" 2>/dev/null || echo none)\)	yes#\1	no#" ;;
	*) grep -q "^$last " "$T/zfs" 2>/dev/null && echo "$last" ;;
	esac ;;
create)
	m=$(printf '%s\n' "$@" | sed -n 's/^mountpoint=//p')
	[ -n "$m" ] || m=$(awk -v p="${last%/*}" '$1 == p {print $2}' "$T/zfs")/${last##*/}
	mkdir -p "$m"; echo "$last $m" >> "$T/zfs" ;;
destroy)
	[ ! -e "$T/slow-destroy" ] || { touch "$T/destroying"; sleep 3; }
	# Part of it goes, the snapshots, before it fails.
	[ ! -s "$T/no-destroy" ] || { : > "$T/snaps"; cat "$T/no-destroy" >&2; exit 1; }
	# As ZFS: a dataset of the set with another one of it mounted inside, not below it
	# by name, is busy (fullws/aN inside full/aN).
	busy=$(awk -v s="$last" '$1 == s || index($1, s "/") == 1 {n[++k] = $1; m[k] = $2}
		END {for (i = 1; i <= k; i++) for (j = 1; j <= k; j++) if (i != j && index(m[j], m[i] "/") == 1 && index(n[j], n[i] "/") != 1) {print m[i]; exit}}' "$T/zfs")
	[ -z "$busy" ] || { echo "cannot unmount '$busy': pool or dataset is busy" >&2; exit 1; }
	m=$(awk -v s="$last" '$1 == s {print $2}' "$T/zfs")
	cat "$T/zfs" "$T/snaps" | below "$last" > "$T/gone"
	for f in zfs snaps; do grep -vwFf "$T/gone" "$T/$f" > "$T/kept"; cp "$T/kept" "$T/$f"; done
	rm -r "$m"; mkdir "$m" # ZFS leaves the mount point on the disk below
	[ ! -e "$T/free-then" ] || cp "$T/free-then" "$T/guest-free" ;;
get) case "$*" in *available*) cat "$T/guest-free" 2>/dev/null || echo 16000000000 ;; esac ;;
esac
'''


def build():
    """The real tool, built once for all tests."""
    d = Path(tempfile.mkdtemp(prefix='power-cut-'))
    subprocess.run(['go', 'build', '-o', str(d / 'tool'), './cmd/hfs-powercut'], cwd=REPO, check=True)
    return d


def setUpModule():
    global BUILT
    BUILT = build()


def tearDownModule():
    shutil.rmtree(BUILT)


class Lab(fence.Lab):
    def setUp(self):
        super().setUp()
        t = self.t
        ssh = fence.SSH.replace('''*172.31.253.11*) case "$*" in *shutdown*) kill "$(cat "$T/pid-hfs-test0")" ;; esac ;;\n''', GUEST_SSH)
        self.assertIn('gstdin', ssh)
        write(t / 'bin/ssh', ssh)
        self.conf = t / 'root/zroot/bhyve/homelabfs-lab/hfs-test0/hfs-test0.conf'
        write(self.conf, CONF % 'virtio-blk', 0o644)
        for name in ('vm', 'procstat', 'zfs', 'sysrc'):
            (t / 'f3real').mkdir(exist_ok=True)
            (t / 'f3real' / name).symlink_to('../f3/.f3')
            (t / 'f3' / name).unlink()
        write(t / 'f3/vm', '''#!/bin/sh
[ "$1" = poweroff ] || exec "$T/f3real/vm" "$@"
echo "$*" >> "$T/calls"
kill -KILL "$(cat "$T/pid-$3")" "$(cat "$T/writer")"
for f in "$T"/groot/pc-*/frames/r*-control/stream-0; do truncate -s 40960 "$f"; done
''')
        write(t / 'f3/procstat', '''#!/bin/sh
[ "$1" = -f ] || exec "$T/f3real/procstat" "$@"
echo " $2 bhyve 17 v r rw------- 1 0 - /zroot/bhyve/homelabfs-lab/hfs-test0/disk1.img"
''')
        write(t / 'f3/zfs', '#!/bin/sh\ncase "$*" in *available*) cat "$T/f3-free" 2>/dev/null || echo 99999999999 ;; *sync*) echo standard ;; *) echo zroot/x ;; esac\n')
        write(t / 'f3/sysrc', SYSRC)
        write(t / 'f3/bhyve', '#!/bin/sh\n[ "$*" = "-s help" ] || exit 4\nprintf "%s\\n" ahci-hd nvme virtio-blk virtio-net\n')
        write(t / 'f3/ktrace', '#!/bin/sh\necho "ktrace $*" >> "$T/ktrace"\n[ "$3" != -f ] || : > "$4"\n')
        write(t / 'f3/kdump', '''#!/bin/sh
echo ' 1 vcpu CALL  ioctl(0x3,0xc0,0x11)'
n=$(grep -c -- '-f' "$T/ktrace"); [ "$n" = 1 ] && n=205 || n=2
seq "$n" | sed 's/.*/ 1 blk CALL  fsync(0x11)/'
''')
        for name, text in (('zfs', ZFS), ('ifconfig', IFCONFIG), ('zpool', '#!/bin/sh\n[ "$1" != list ] || echo ONLINE\n'), ('sysctl', GUEST_SYSCTL),
                           ('gpart', '#!/bin/sh\n[ "$2" != "$(cat "$T/data-disk" 2>/dev/null || echo vtbd0)" ] || echo "   label: hfs-data0"\n'),
                           ('sha256', '#!/bin/sh\nsha256sum "$2" | cut -d" " -f1\n'),
                           ('iostat', '#!/bin/sh\necho x >> "$T/io"; echo "device r/i w/i kr/i kw/i"; echo "nda1 1 1 1 $(wc -l < "$T/io")"\n')):
            write(t / 'guest' / name, text)
        (t / 'groot').mkdir()
        (t / 'root/var/tmp').mkdir()
        write(t / 'tool', TOOL)
        write(t / 'storagecrash', STORAGECRASH)
        write(t / 'attempt', json.dumps(ATTEMPT))
        write(t / 'result', json.dumps(RESULT))
        (t / 'real-tool').symlink_to(BUILT / 'tool')
        write(t / 'freebsd', '\x7fELF\x02\x01\x01\x09 fake')
        self.env['HFS_NFS7_MEM_WAIT'] = '5'
        self.env['HFS_POWERCUT_TRACE'] = '6'

    def drive(self, action, *args, run=RUN, evidence='e'):
        return subprocess.run([str(WINDOW), action, '--run', run, '--evidence', str(self.t / evidence), *args],
                              env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=300)

    def host(self, *args):
        return subprocess.run([str(self.t / 'bin/ssh'), '-q', 'f3', 'doas -n /bin/sh -s -- ' + ' '.join(args)], input=HOST.read_text(),
                              env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=60)

    def guest(self, *args):
        return subprocess.run([str(self.t / 'bin/ssh'), 'root@172.31.253.11', '/bin/sh -s -- ' + ' '.join(args)], input=GUEST.read_text(),
                              env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=60)

    def plan(self, **kw):
        return self.drive('plan', '--bin', str(self.t / 'real-tool'), '--guest-bin', str(self.t / 'freebsd'), **kw)

    def plan_all(self):
        """With the two binaries of the later window."""
        for name in ('daemon', 'bound'):
            write(self.t / name, '\x7fELF\x02\x01\x01\x09 fake ' + name)
        self.ok(self.drive('plan', '--bin', str(self.t / 'real-tool'), '--guest-bin', str(self.t / 'freebsd'),
                           '--daemon-bin', str(self.t / 'daemon'), '--bound-bin', str(self.t / 'bound')))

    def to_window(self):
        self.ok(self.plan())
        self.ok(self.drive('facts'))

    def birth(self, vm):
        return 'Thu_Dec_24_10:00:%02d_2026' % (int(self.pid(vm)) % 60)


class Scripts(Lab):
    def test_cut_hits_the_exact_guest_only(self):
        self.vm('start', 'hfs-test0')
        write(self.t / 'writer', '999999999')
        pid, start = self.pid('hfs-test0'), self.birth('hfs-test0')
        for args in ((pid, 'Thu_Dec_24_09:00:00_2026'), (self.pid('rocky'), self.birth('rocky')), ('1', start), (pid,), (pid, start, 'aply')):
            self.assertIn('REFUSED', self.ok(self.host('cut', *args), 2))
        self.assertIn('+ vm poweroff', self.ok(self.host('cut', pid, start)))
        self.assertEqual((self.pid('hfs-test0'), self.calls()), (pid, ['start hfs-test0']))
        self.host('cut', pid, start, 'apply')
        # The call returns before the killed process has ended; the window waits for that too (guests_gone).
        end = time.monotonic() + 60
        while self.pid('hfs-test0') and time.monotonic() < end:
            time.sleep(0.05)
        self.assertEqual((self.pid('hfs-test0'), self.calls()[-1]), ('', 'poweroff -f hfs-test0'))
        self.assertTrue(self.pid('rocky'))

    def test_syncs_ends_its_trace(self):
        self.vm('start', 'hfs-test0')
        pid = self.pid('hfs-test0')
        out = self.ok(self.host('syncs', pid, self.birth('hfs-test0'), '1'))
        self.assertIn('FD 17', out)
        self.assertEqual(out.count('fsync(0x11)'), 205)
        self.assertIn('CALLS 206', out)
        self.assertEqual(sorted(l for l in out.splitlines() if l.startswith('COUNT')), ['COUNT fsync 205', 'COUNT ioctl 1'])
        self.assertIn('ktrace -c -p ' + pid, self.read('ktrace'))

    def test_host_facts(self):
        self.assertIn('sync standard', self.ok(self.host('facts')))
        write(self.t / 'f3-free', '1000')
        self.assertIn('BAD 1000 bytes free, want 35 GiB', self.ok(self.host('facts'), 1))
        write(self.t / 'f3-free', str(20 << 30))
        self.assertIn('want 35 GiB', self.ok(self.host('facts'), 1))
        self.ok(self.host('space', '15'))
        self.assertIn('BAD', self.ok(self.host('space', '21'), 1))
        self.assertIn('REFUSED', self.ok(self.host('space', '0'), 2))
        self.ok(self.host('facts', '20'))
        self.assertIn('want 21 GiB', self.ok(self.host('facts', '21'), 1))
        self.assertIn('REFUSED', self.ok(self.host('facts', '0'), 2))

    def test_facts_want_a_disk_that_takes_flushes(self):
        self.assertIn('OK disk1_type virtio-blk', self.ok(self.host('facts')))
        for kind in ('nvme', 'virtio-scsi', ''):
            write(self.conf, CONF % kind, 0o644)
            self.assertIn("BAD disk1_type '%s': bhyve announces no write cache" % kind, self.ok(self.host('facts'), 1))

    def test_disktype_changes_one_line_and_back(self):
        others = [self.t / 'root/zroot/bhyve' / p for p in ('rocky/rocky.conf', 'homelabfs-lab/hfs-test1/hfs-test1.conf')]
        for p in others:
            write(p, CONF % 'nvme')
        write(self.conf, CONF % 'nvme', 0o644)
        out = self.ok(self.host('disktype', 'nvme', 'virtio-blk'))
        self.assertIn('hfs-test0.conf disk1_type=virtio-blk', out)
        self.assertEqual((self.conf.read_text(), self.read('sysrc')), (CONF % 'nvme', ''))
        out = self.ok(self.host('disktype', 'nvme', 'virtio-blk', 'apply'))
        self.assertIn('every other line is as before', out)
        self.assertEqual(self.conf.read_text(), CONF % 'virtio-blk')
        self.assertIn('nothing to do', self.ok(self.host('disktype', 'nvme', 'virtio-blk', 'apply')))
        self.ok(self.host('disktype', 'virtio-blk', 'nvme', 'apply'))
        self.assertEqual(self.conf.read_text(), CONF % 'nvme')
        self.assertEqual({p.read_text() for p in others}, {CONF % 'nvme'})
        self.assertEqual(list((self.t / 'root/var/tmp').iterdir()), [])
        self.assertEqual((self.calls(), self.read('sysrc').count('sysrc')), ([], 2))

    def test_disktype_refuses(self):
        def refused(text, *args):
            before = self.conf.read_text()
            self.assertIn(text, self.ok(self.host('disktype', *args), 2))
            self.assertEqual((self.conf.read_text(), self.read('sysrc')), (before, ''))
        there = ('nvme', 'virtio-blk', 'apply')
        for args in (('nvme', 'virtio-blk', 'aply'), ('nvme', 'nvme', 'apply'), ('nvme', 'ahci-hd', 'apply'), ('nvme',), ('hfs-test1', 'nvme', 'apply')):
            refused('REFUSED', *args)
        for text in (CONF % 'ahci-hd', CONF % 'nvme' + 'disk1_type="nvme"\n', (CONF % 'nvme').replace('="nvme"', '="nvme" # x'), (CONF % 'nvme').replace('disk1.img', 'x.img')):
            write(self.conf, text, 0o644)
            refused('REFUSED', *there)
        write(self.conf, CONF % 'nvme', 0o644)
        write(self.t / 'f3/bhyve', '#!/bin/sh\necho nvme\n')
        refused('no device virtio-blk', *there)
        write(self.t / 'extra-ps', "77 sh -s -- 'start-guest0'")
        refused("start-guest0'", *there)
        (self.t / 'extra-ps').unlink()
        self.vm('start', 'hfs-test0')
        refused('not Stopped', *there)
        self.vm('stop', 'hfs-test0')
        real = self.conf.with_name('elsewhere')
        self.conf.rename(real)
        self.conf.symlink_to(real)
        refused('no file of root', *there)

    def test_disktype_puts_back_what_changed_too_much(self):
        write(self.conf, CONF % 'nvme', 0o644)
        for more in ('sed -i "s/cpu=.*/cpu=4/" "$2"\n', 'echo >> "$2"\n', 'exit 1\n'):
            write(self.t / 'f3/sysrc', SYSRC + more)
            self.assertIn('the old content is back', self.ok(self.host('disktype', 'nvme', 'virtio-blk', 'apply'), 1))
            self.assertEqual(self.conf.read_text(), CONF % 'nvme')

    def test_the_guest_says_whether_its_disk_takes_flushes(self):
        self.vm('start', 'hfs-test0')
        for i, (disk, want) in enumerate((('vtbd0', 'vtbd0, takes flushes'), ('nda0', 'nda0, takes NO flushes'), ('none', 'is unknown'))):
            write(self.t / 'data-disk', disk)
            self.assertIn(want, self.ok(self.guest('setup', RUN[:-1] + str(i + 1))))

    def test_guest_uses_only_its_own_new_dataset(self):
        self.vm('start', 'hfs-test0')
        self.ok(self.guest('setup', RUN))
        self.assertIn('is never reused', self.ok(self.guest('setup', RUN), 2))
        for line in self.read('zfs').splitlines():
            self.assertTrue(line.startswith('hfsdata0/pc-' + RUN), line)
        write(self.t / 'guest-free', '1000')
        self.assertIn('bytes free', self.ok(self.guest('setup', RUN[:-1] + '2'), 2))
        for args in (('setup', 'x'), ('round', RUN, '1'), ('left', RUN, '1'), ('fill', RUN, '1', '8K'), ('bench', RUN, '16K', 'x', '1'), ('bound', RUN, 'all'), ('extra', RUN, 'sh', '0' * 64), ('destroy', RUN), ()):
            self.assertIn('REFUSED', self.ok(self.guest(*args), 2))

    def test_an_unmounted_dataset_is_no_verify(self):
        self.vm('start', 'hfs-test0')
        self.ok(self.guest('setup', RUN))
        write(self.t / 'unmounted', 'hfsdata0/pc-%s/vol' % RUN)
        self.assertIn('not mounted', self.ok(self.guest('verify', RUN, '01'), 2))

    def test_an_undo_volume_gets_its_own_small_quota(self):
        self.vm('start', 'hfs-test0')
        self.ok(self.guest('setup', RUN))
        root = '/pc-' + RUN
        jobs = [{'name': 'undo', 'case': 'undo', 'kind': 'volume', 'dir': str(self.t) + '/groot' + root + '/undo/r01/undo', 'seed': 1, 'fill': True}]
        write(self.t / ('groot%s/r01.json' % root), json.dumps({'run': RUN, 'number': 1, 'jobs': jobs}))
        self.ok(self.guest('round', RUN, '01'))
        calls = self.read('zfs-calls')
        self.assertIn('zfs create -o quota=96M -o recordsize=16K hfsdata0/pc-%s/undo/r01' % RUN, calls)
        self.assertRegex(calls, r'zfs create -o recordsize=16K -o mountpoint=\S+/undo/r01/undo/workspaces hfsdata0/pc-%s/undows/r01' % RUN)
        write(self.t / ('groot%s/acks-01.json' % root), json.dumps({'count': {}, 'held_ms': {}, 'cut_asked': True, 'ended': 'silence'}))
        self.assertIn('"job": "undo"', self.ok(self.guest('verify', RUN, '01')))
        # Room first: a snapshot of a full dataset may fail.
        self.assertRegex(self.read('zfs-calls'), r'(?s)set quota=256M \S+/undo/r01\n.*snapshot \S+/undo/r01@r01')

    def test_the_daemons_addresses_stay_on_lo0(self):
        """Added once per boot, only for a run that has the daemon, and never over another interface."""
        go = (REPO / 'internal/powercut/daemon.go').read_text()
        want = [re.search(r'listen: "([0-9.]+):', go)[1], re.search(r'client: "([0-9.]+)"', go)[1]]
        self.assertIn("SERVED='%s'" % ' '.join(want), GUEST.read_text())
        self.vm('start', 'hfs-test0')
        self.ok(self.guest('setup', RUN))
        root = self.t / 'groot' / ('pc-' + RUN)
        write(root / 'r01.json', json.dumps({'run': RUN, 'number': 1, 'jobs': []}))
        self.guest('round', RUN, '01')
        self.assertEqual(self.read('ifconfig-calls'), '')
        write(root / 'bin/homelabfs', 'x')
        for _ in range(2):
            self.guest('round', RUN, '01')
        self.assertEqual(self.read('addresses').splitlines(), ['lo0 ' + a for a in want])
        write(self.t / 'addresses', 'vtnet1 %s\n' % want[1])
        self.assertIn('is in use on vtnet1:', self.ok(self.guest('round', RUN, '01'), 2))
        self.assertIn('is in use on vtnet1:', self.ok(self.guest('verify', RUN, '01'), 2))

    def test_an_extra_binary_is_checked(self):
        self.vm('start', 'hfs-test0')
        self.ok(self.guest('setup', RUN))
        new = self.t / 'groot' / ('pc-' + RUN) / 'bin/homelabfs.new'
        write(new, 'x')
        self.assertIn('the uploaded homelabfs differs', self.ok(self.guest('extra', RUN, 'homelabfs', '0' * 64), 2))
        self.ok(self.guest('extra', RUN, 'homelabfs', hashlib.sha256(b'x').hexdigest()))
        self.assertEqual((new.exists(), new.with_suffix('').read_text()), (False, 'x'))

    def test_no_script_destroys(self):
        """Except for the two lines of `clean` (its workspaces, then the run): one
        dataset by its full name, no -R, no -f."""
        for script in (WINDOW, HOST, GUEST, HERE / 'power-cut-vm.sh'):
            code = '\n'.join(l for l in script.read_text().splitlines() if not l.lstrip().startswith('#'))
            the_one = '\t\terr=$(zfs destroy -r "$OLD" 2>&1) || undestroyed\n'
            workspaces = '\t\t\t\terr=$(zfs destroy -r "$OLD/$ws" 2>&1) || undestroyed\n'  # fullws, undows first
            for line in (the_one, workspaces):
                self.assertEqual(code.count(line), 1 if script == GUEST else 0)
                code = code.replace(line, '')
            self.assertNotRegex(code, r'(zfs|vm) destroy|bhyvectl|zpool (create|destroy|export|labelclear)|rm -r[f ](?!"\$dir")')
            for line in code.splitlines():
                if 'poweroff' in line:
                    self.assertIn('$GUEST', line)
        self.assertNotRegex(GUEST.read_text().replace('hfsdata0/data, journal', ''), r'\$POOL/(data|journal|control)')


OLD = 'power-cut-20270101-r1'
OLDER = 'power-cut-20261231-r12'
STATE = '1 plan passed\n2 window started\n3 window passed\n4 finish passed\n'


class Clean(Lab):
    """--clean, the free space of the guest's pool, and the room on f3."""

    def old_run(self, run=OLD, state=STATE):
        """An older run: its evidence beside this run's, its datasets in the guest."""
        d = self.t / ('%s-power-cut-%s' % (run[10:18], run.split('-')[-1]))
        write(d / 'run', run + '\n')
        write(d / 'state', state)
        ds, root = 'hfsdata0/pc-' + run, self.t / 'groot' / ('pc-' + run)
        write(root / 'vol/a', 'x')
        with open(self.t / 'zfs', 'a') as f:
            f.write('%s %s\n%s/vol %s/vol\n' % (ds, root, ds, root))
        with open(self.t / 'snaps', 'a') as f:
            f.write('%s/vol@r01\n' % ds)
        return d

    def datasets(self):
        return [l.split()[0] for l in self.read('zfs').splitlines()]

    def window(self, *args):
        return self.drive('window', '--short', '--last', '1', *args)

    def destroys(self):
        return [l for l in self.read('zfs-calls').splitlines() if 'destroy' in l]

    def test_old_runs_go_before_setup(self):
        self.old_run()
        self.old_run(OLDER)
        other = 'hfsdata0/pc-power-cut-20270101-r10'  # begins with the same name
        with open(self.t / 'zfs', 'a') as f:
            f.write(other + ' /none\nhfsdata0/data /none\n')
        write(self.t / 'guest-free', '1000')
        write(self.t / 'free-then', '16000000000')
        self.to_window()
        out = self.ok(self.window('--clean', OLD, '--clean', OLDER, '--apply'))
        self.assertIn('OK hfsdata0/pc-%s is gone' % OLD, out)
        self.assertEqual(self.destroys(), ['zfs destroy -r hfsdata0/pc-' + r for r in (OLD, OLDER)])
        left = self.datasets()
        self.assertEqual(left[:2], [other, 'hfsdata0/data'])
        self.assertFalse([n for n in left if OLD in n and n != other or OLDER in n])
        self.assertEqual([p.name for p in (self.t / 'groot').iterdir()], ['pc-' + RUN])
        before = (self.t / 'e/clean' / (OLD + '.before')).read_text()
        self.assertIn('hfsdata0/pc-%s/vol@r01' % OLD, before)
        self.assertNotIn(OLD + '/vol', (self.t / 'e/clean' / (OLD + '.after')).read_text().split('OK the empty folder')[1])
        calls = self.read('zfs-calls')
        self.assertLess(calls.index('destroy'), calls.index('zfs create'))
        # Free space after the cleaning and at the end.
        free = (self.t / 'e/guest-free.txt').read_text()
        self.assertEqual(re.findall(r'(?m)^(\S+) available (\d+)$', free), [('after-clean', '16000000000'), ('end', '16000000000')])
        self.assertIn('end used hfsdata0/pc-%s 3000000000' % RUN, free)

    def test_clean_destroys_the_workspaces_first(self):
        """fullws/a1 is mounted inside full/a1: a destroy of the whole run first is
        busy (as measured, 6 of 6), fullws first goes through."""
        self.old_run()
        ds, root = 'hfsdata0/pc-' + OLD, self.t / 'groot' / ('pc-' + OLD)
        with open(self.t / 'zfs', 'a') as f:
            f.write('%s/full %s/full\n%s/full/a1 %s/full/a1\n' % (ds, root, ds, root))
            f.write('%s/fullws %s/fullws\n%s/fullws/a1 %s/full/a1/v/workspaces\n' % (ds, root, ds, root))
        p = subprocess.run(['sh', '-c', ZFS, 'zfs', 'destroy', '-r', ds], env=dict(os.environ, T=str(self.t)), capture_output=True, text=True)
        self.assertRegex(p.stderr, "cannot unmount '%s/full(/a1)?': pool or dataset is busy" % re.escape(str(root)))  # the fake as ZFS
        (self.t / 'zfs-calls').unlink()
        write(self.t / 'guest-free', '1000')
        write(self.t / 'free-then', '16000000000')
        self.to_window()
        out = self.ok(self.window('--clean', OLD, '--apply'))
        self.assertIn('OK hfsdata0/pc-%s is gone' % OLD, out)
        self.assertEqual(self.destroys(), ['zfs destroy -r %s/fullws' % ds, 'zfs destroy -r ' + ds])
        self.assertFalse([n for n in self.datasets() if OLD in n])

    def test_clean_says_what_the_evidence_holds(self):
        """Review T7: state, verdict, unexplained rebuilds and unread rounds, and no refusal."""
        shutil.copytree(REPO / 'docs/lab/results/20261223-power-cut-r4', self.t / '20261223-power-cut-r4')
        d = self.old_run(state=STATE.replace('window passed', 'window failed'))
        write(d / 'verdict.txt', 'FAIL write\n  lost\nFAIL all\n')
        write(d / 'cut-04/round.json', '{}')
        args = ('--clean', 'power-cut-20261223-r4', '--clean', OLD)
        wants = ('--clean power-cut-20261223-r4: window passed; its verdict.txt: PASS all', 'judged now, alone: INCONCLUSIVE all; 18 rebuilds are not explained',
                 '--clean %s: window failed; its verdict.txt: FAIL all' % OLD, 'never verified, so nobody has read these volumes: cut-04')
        plan = self.ok(self.drive('plan', *args, '--bin', str(self.t / 'real-tool'), '--guest-bin', str(self.t / 'freebsd')))
        self.ok(self.drive('facts', *args))
        dry = self.ok(self.window(*args), 3)
        for out in (plan, dry):
            for want in wants:
                self.assertIn(want, out)
        self.assertEqual((self.calls(), self.destroys()), ([], []))
        out = self.drive('window', '--short', '--last', '1', *args, '--apply').stdout
        for want in wants:
            self.assertLess(out.index(want), out.index('== Rocky stops cleanly'))

    def test_what_is_gone_already_does_not_stop(self):
        self.old_run()
        write(self.t / 'zfs', '')
        write(self.t / 'snaps', '')
        shutil.rmtree(self.t / ('groot/pc-' + OLD))
        self.to_window()
        out = self.ok(self.window('--clean', OLD, '--apply'))
        self.assertIn('OK hfsdata0/pc-%s is gone already' % OLD, out)
        self.assertEqual(self.destroys(), [])

    def test_a_folder_with_something_in_it_stays(self):
        self.old_run()
        write(self.t / 'zfs', '')
        write(self.t / 'snaps', '')
        self.to_window()
        self.assertIn('is no empty folder: it stays', self.ok(self.window('--clean', OLD, '--apply')))
        self.assertTrue((self.t / ('groot/pc-%s/vol/a' % OLD)).exists())

    def test_the_dry_run_and_the_plan_name_what_goes(self):
        self.old_run()
        self.assertIn('hfsdata0/pc-' + OLD, self.ok(self.drive('plan', '--clean', OLD, '--bin', str(self.t / 'real-tool'), '--guest-bin', str(self.t / 'freebsd'))))
        self.ok(self.drive('facts', '--clean', OLD))
        self.assertRegex(self.ok(self.window('--clean', OLD), 3), r'\+ once hfs-test0 runs, before setup: .*hfsdata0/pc-%s\b' % OLD)
        self.assertEqual((self.calls(), self.destroys()), ([], []))

    def refused(self, text, *args, actions=(('facts',), ('window',), ('window', '--apply'))):
        for action in actions:
            out = self.ok(self.drive(*action, *args), 2)
            self.assertIn('REFUSED', out)
            self.assertIn(text, out)
        self.assertEqual((self.calls(), self.read('zfs-calls')), ([], ''))
        self.assertFalse((self.t / 'e/journal').exists())

    def test_clean_refuses_every_other_name(self):
        self.to_window()
        for name in ('', 'power-cut-*', 'power-cut-20270101', 'hfsdata0/pc-' + OLD, OLD + '/vol', OLD + '@r01', 'fence-20270101-r1', 'data', OLD + ' ' + OLDER, OLD + '\nx'):
            self.refused('wants the exact name', '--clean', name, actions=(('window', '--apply'),))

    def test_clean_refuses_this_run_and_newer_ones(self):
        self.to_window()
        self.refused('that is this run', '--clean', RUN)
        self.old_run('power-cut-20270102-r2')
        self.refused('not older', '--clean', 'power-cut-20270102-r2')
        self.refused('not older', '--clean', RUN.replace('r1', 'r01'))

    def test_clean_refuses_a_run_named_twice(self):
        self.old_run()
        self.to_window()
        self.refused('named twice', '--clean', OLD, '--clean', OLD)

    def test_clean_refuses_without_the_evidence(self):
        self.to_window()
        self.refused('is not there', '--clean', OLD)
        write(self.old_run() / 'run', OLDER + '\n')
        self.refused('not the evidence of that run', '--clean', OLD)

    def test_clean_refuses_without_finish_passed(self):
        self.to_window()
        for state in ('1 plan passed\n', '1 finish passed\n2 window started\n', STATE.replace('finish passed', 'finish failed'), '', None):
            d = self.old_run(state=state or '')
            if state is None:
                (d / 'state').unlink()
            # A window without its finish is refused as a debt before that.
            self.refused('' if state != '1 plan passed\n' else "does not say 'finish passed'", '--clean', OLD)
        write(d / 'state', STATE.replace('finish passed', 'finish closed by hand: x'))
        self.refused("does not say 'finish passed'", '--clean', OLD)

    def test_the_plan_refuses_too(self):
        out = self.ok(self.drive('plan', '--clean', OLD, '--bin', str(self.t / 'real-tool'), '--guest-bin', str(self.t / 'freebsd')), 2)
        self.assertIn('is not there', out)
        self.assertFalse((self.t / 'e').exists())
        self.ok(self.drive('finish', '--clean', OLD), 2)

    def stopped(self, text):
        """Any doubt in the guest: a STOP, nothing destroyed, Rocky back."""
        self.old_run()
        self.old_run(OLDER)
        self.to_window()
        out = self.ok(self.window('--clean', OLDER, '--clean', OLD, '--apply'), 1)
        self.assertIn(text, out)
        self.assertIn('STOP: ' + OLD, out)
        self.assertIn('hfsdata0/pc-' + OLD, self.datasets())
        self.assertNotIn('zfs create', self.read('zfs-calls'))
        self.assertIn('PASS Rocky is healthy', out)
        self.assertIn('owes a finish', self.ok(self.drive('owed')))

    def test_a_foreign_clone_is_a_stop(self):
        write(self.t / 'zfs', 'hfsdata0/data /none\n')
        write(self.t / 'origins', 'hfsdata0/data hfsdata0/pc-%s/vol@r01\n' % OLD)
        self.stopped('these depend on it: hfsdata0/data')
        # Not even the first one, which had no clone.
        self.assertEqual(self.destroys(), [])

    def test_a_name_outside_is_a_stop(self):
        self.old_run()
        self.vm('start', 'hfs-test0')
        write(self.t / 'strange', 'hfsdata0/data\n')
        self.assertIn('not below it', self.ok(self.guest('clean', RUN, OLD), 2))
        (self.t / 'strange').unlink()
        write(self.t / 'no-list', '')
        self.assertIn('cannot be listed', self.ok(self.guest('clean', RUN, OLD), 2))
        for args in ((RUN,), ('hfsdata0/data',), (OLD, '-f'), (OLD + '/vol',), ()):
            self.assertIn('REFUSED', self.ok(self.guest('clean', RUN, *args), 2))
        self.assertEqual(self.destroys(), [])

    def test_a_destroy_that_fails_is_a_stop(self):
        write(self.t / 'no-destroy', 'cannot destroy: I/O error\n')
        self.old_run()
        self.to_window()
        out = self.ok(self.window('--clean', OLD, '--apply'), 1)
        self.assertIn('hfsdata0/pc-%s could not be destroyed: cannot destroy: I/O error' % OLD, out)
        self.assertNotIn('is busy', out)
        self.assertRegex((self.t / 'e/clean' / (OLD + '.after')).read_text(), r'still there:\nhfsdata0/pc-%s\n' % OLD)
        self.assertIn('is not cleaned', out)
        self.assertNotIn('zfs create', self.read('zfs-calls'))
        self.assertIn('PASS Rocky is healthy', out)

    def test_a_busy_dataset_is_named_and_the_next_call_goes_on(self):
        self.old_run()
        self.vm('start', 'hfs-test0')
        write(self.t / 'no-destroy', "cannot unmount '/pc-x': pool or dataset is busy\n")
        out = self.ok(self.guest('clean', RUN, OLD), 2)
        self.assertRegex(out.splitlines()[-1], 'REFUSED hfsdata0/pc-%s is busy: no running process may use or have mounted' % OLD)
        # The snapshots are gone, the datasets are not.
        self.assertEqual((self.read('snaps'), len(self.datasets())), ('', 2))
        (self.t / 'no-destroy').unlink()
        self.assertIn('OK hfsdata0/pc-%s is gone' % OLD, self.ok(self.guest('clean', RUN, OLD)))
        self.assertEqual(self.datasets(), [])

    def in_the_cleaning(self, sig):
        self.old_run()
        write(self.t / 'slow-destroy', '')
        self.to_window()
        # Files, no pipes: what a killed driver leaves would hold them open.
        with open(self.t / 'out', 'w') as f:
            p = subprocess.Popen([str(WINDOW), 'window', '--run', RUN, '--evidence', str(self.t / 'e'), '--short', '--clean', OLD, '--apply'],
                                 env=self.env, stdout=f, stderr=f)
            while not (self.t / 'destroying').exists():
                self.assertIsNone(p.poll())
                time.sleep(0.05)
            p.send_signal(sig)
            p.wait(timeout=120)
        self.assertNotIn('zfs create', self.read('zfs-calls'))
        return p.returncode

    def test_an_interrupt_in_the_cleaning_brings_rocky_back(self):
        self.assertEqual(self.in_the_cleaning(signal.SIGTERM), 1)
        self.assertIn('PASS Rocky is healthy', (self.t / 'e/driver.log').read_text())
        self.assertEqual((self.pid('hfs-test0'), bool(self.pid('rocky'))), ('', True))

    def test_a_kill_in_the_cleaning_is_ended_by_finish(self):
        self.assertEqual(self.in_the_cleaning(signal.SIGKILL), -signal.SIGKILL)
        self.assertEqual(self.pid('rocky'), '')
        self.assertIn('OWES FINISH ' + RUN, self.ok(self.drive('owed'), 1))
        for _ in range(50):  # the last call of the killed driver holds the lock
            r = self.drive('finish', '--apply')
            if 'another driver holds' not in r.stdout:
                break
            time.sleep(0.2)
        self.assertIn('PASS Rocky is healthy', self.ok(r))
        self.assertEqual((self.pid('hfs-test0'), bool(self.pid('rocky'))), ('', True))

    def test_facts_note_a_guest_without_room(self):
        self.ok(self.plan())
        self.assertIn('NOTE no evidence says', self.ok(self.drive('facts')))
        # r12 is newer than r2: by number, not by letters.
        write(self.old_run('power-cut-20261231-r2') / 'guest-free.txt', 'end available 99000000000\n')
        write(self.old_run(OLDER) / 'guest-free.txt', 'after-clean available 1\nafter-clean used hfsdata0/pc-%s 9000000000\n' % OLDER +
              'end available 4000000000\nend used hfsdata0/pc-%s 5000000000\nend used hfsdata0/pc-power-cut-20261231-r2 4000000000\n' % OLDER)
        self.old_run(OLD)
        note = 'NOTE setup wants 11 GiB'
        out = self.ok(self.drive('facts'))
        self.assertIn(note, out)
        self.assertIn('about 3814 MiB (20261231-power-cut-r12/guest-free.txt)', out)
        self.assertIn('about 8583 MiB after --clean ' + OLDER, self.ok(self.drive('facts', '--clean', OLDER)))
        self.assertNotIn('NOTE', self.ok(self.drive('facts', '--clean', OLDER, '--clean', 'power-cut-20261231-r2')))

    def test_a_guest_that_says_nothing_of_its_room_ends_nothing(self):
        self.to_window()
        write(self.t / 'too-slow', 'free\n')
        self.assertIn('NOTE the guest did not say', self.ok(self.window('--apply')))
        self.assertFalse((self.t / 'e/guest-free.txt').exists())

    def wanted(self, *args):
        code = 'w=$1; shift; source "$w" && fence_parse facts --run %s "$@" && room_wanted' % RUN
        return int(self.ok(subprocess.run(['bash', '-c', code, 'bash', str(WINDOW), *args], env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)))

    def test_the_room_on_f3_comes_from_the_cases(self):
        for args, gib in (((), 22), (('--last', '24'), 28), (('--short', '--last', '24'), 17), (('--only-cuts', '--last', '2'), 6),
                          (('--first', '13', '--last', '24', '--short'), 11), (('--undo', '--short'), 17),
                          (('--trim', '--short'), 17), (('--trim', '--short', '--last', '24'), 29), (('--trim', '--undo', '--short'), 23),
                          (('--trim', '--last', '24'), 40), (('--trimmed', '--daemon', '--short', '--last', '8'), 14),
                          (('--trimmed', '--daemon', '--short', '--last', '10'), 17), (('--trimmed', '--daemon', '--short', '--last', '12'), 19),
                          (('--trimmed', '--daemon', '--short', '--first', '13', '--last', '20'), 14)):
            self.assertEqual(self.wanted(*args), gib, args)
        # r4, the full run with 24 rounds: twice what its log shows, and 5 GiB.
        log = (REPO / 'docs/lab/results/20261223-power-cut-r4/driver.log').read_text()
        free = [int(n) for n in re.findall(r'(?m)^OK (\d+) bytes free$', log)]
        self.assertGreaterEqual(28, 2 * (free[0] - free[-1]) / 2**30 + 5)
        # The check before each case holds as well: 15 GiB before j0.
        self.assertGreaterEqual(28 - 2 * 24 / 4, 15)

    def used(self, run):
        """GiB that each round of a run took on f3."""
        log = (REPO / 'docs/lab/results' / run / 'driver.log').read_text()
        free = dict(re.findall(r'(?m)^== case (\S+)\nOK (\d+) bytes free$', log))
        cuts = [c for c in free if c.startswith('cut-')]
        return [(int(free[c]) - int(free[n])) / 2**30 for c, n in zip(cuts, cuts[1:] + ['left'])]

    def test_the_room_is_never_less_than_the_need_and_its_margin(self):
        # Of what f3 measured: half as much again for the whole run, and the worst round.
        for run, args in (('20261223-power-cut-r4', ()), ('20261224-power-cut-r4', ()), ('20261224-power-cut-r5', ('--trim',))):
            used = self.used(run)
            rounds = self.wanted(*args, '--short', '--last', str(len(used))) - 5
            self.assertGreaterEqual(rounds, 1.5 * sum(used), run)
            self.assertGreaterEqual(rounds, len(used) * max(used), run)
        # Of the trim window, which f3 has not seen: 0.75 GiB a round, and half as much again.
        for first, last in ((1, 1), (1, 8), (9, 16), (1, 12), (13, 20), (13, 24), (1, 24)):
            got = self.wanted('--trimmed', '--daemon', '--short', '--first', str(first), '--last', str(last))
            self.assertGreaterEqual(got, 1.5 * 0.75 * (last - first + 1) + 5)
            self.assertLess(got, 1.5 * 0.75 * (last - first + 1) + 6)

    def test_facts_ask_f3_for_that_room(self):
        self.ok(self.plan())
        write(self.t / 'f3-free', str(28 << 30))
        self.ok(self.drive('facts', '--last', '24'))
        self.assertIn('want 29 GiB', self.ok(self.drive('facts', '--trim', '--short', '--last', '24'), 1))

    def test_a_window_with_more_cases_than_facts_saw_is_refused(self):
        self.to_window()
        for args in (('--last', '24'), ('--last', '24', '--apply'), ('--trim', '--apply')):
            self.assertIn('run facts again', self.ok(self.drive('window', *args), 2))
        (self.t / 'e/facts/room-wanted').unlink()
        self.assertIn('an unknown number', self.ok(self.drive('window', '--apply'), 2))
        self.assertEqual(self.calls(), [])


class Window(Lab):
    def assert_no_local_path(self):
        """The evidence goes to a public repository (the fakes of f3 and the
        guest live below the same folder and stand for remote paths)."""
        for p in (self.t / 'e').rglob('*'):
            if p.is_file():
                text = p.read_text(errors='replace')
                for remote in ('groot', 'root', 'f3', 'vm-', 'dev', 'pool'):
                    text = text.replace('%s/%s' % (self.t, remote), '')
                at = text.find(str(self.t))
                self.assertEqual(text[max(0, at - 80):at + 80] if at >= 0 else '', '', p.name)

    def judge(self):
        r = subprocess.run([str(BUILT / 'tool'), 'judge', str(self.t / 'e')], text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        return r.stdout

    def test_whole_run(self):
        self.to_window()
        rocky = self.pid('rocky')
        out = self.ok(self.drive('window', '--last', '2', '--apply'))
        self.assertRegex(out, r'(?m)^RESULT PASS window$')
        for case in ('flush', 'cut-01', 'cut-02', 'left', 'full', 'j0', 'bench'):
            self.assertIn('PASS case ' + case, out)
        self.assertIn('PASS Rocky is healthy', out)
        calls = self.calls()
        self.assertEqual((calls[0], calls[-1]), ('stop rocky', 'start rocky'))
        self.assertEqual(calls.count('start hfs-test0'), 3)
        self.assertEqual([c for c in calls if 'poweroff' in c], ['poweroff -f hfs-test0'] * 2)
        self.assertNotIn(self.pid('rocky'), ('', rocky))
        self.assertEqual(self.pid('hfs-test0'), '')
        verdict = (self.t / 'e/verdict.txt').read_text()
        for want in ('2 of 2 rounds count', 'PASS flush', 'PASS full', 'INCONCLUSIVE all'):
            self.assertIn(want, verdict)
        # The second round starts the volume that the first left behind.
        jobs = json.loads((self.t / 'e/cut-02/round.json').read_text())['jobs']
        self.assertEqual([j['logged'] for j in jobs if j.get('resume')],
                         [json.loads((self.t / 'e/cut-01/acks.json').read_text())['count']['left']])
        self.assertEqual([j['name'] for j in jobs if j['trim'] or j['fill'] or j['case'] in ('trim', 'undo')], [])
        # The volume that the second left behind has its own result.
        self.assertFalse((self.t / 'e/cut-01/left.json').exists())
        self.assertEqual(json.loads((self.t / 'e/cut-02/left.json').read_text())['outcome'], 'ok')
        self.assertNotIn('nobody opened', verdict)
        self.assert_no_local_path()
        self.assertNotRegex(self.read('ssh'), r' f2( |$)')
        r = subprocess.run([str(WINDOW), 'judge', str(self.t / 'e')], env=dict(os.environ), text=True, stdout=subprocess.PIPE)
        # The driver judged while its window ran, so its verdict names a window without an end.
        running = [l for l in verdict.splitlines(True) if 'and no end: it runs yet, or its driver was killed' in l]
        self.assertEqual(len(running), 2, verdict)
        self.assertEqual((r.returncode, r.stdout), (4, ''.join(l for l in verdict.splitlines(True) if l not in running)))
        self.assertIn('ran already', self.ok(self.drive('window', '--apply'), 2))

    def test_no_window_with_a_disk_that_takes_no_flush(self):
        write(self.conf, CONF % 'nvme', 0o644)
        self.ok(self.plan())
        self.assertIn("BAD disk1_type 'nvme'", self.ok(self.drive('facts'), 1))
        self.ok(self.drive('window', '--short', '--apply'), 2)
        self.assertEqual(self.calls(), [])
        # After the step the same run goes on.
        self.ok(self.host('disktype', 'nvme', 'virtio-blk', 'apply'))
        self.ok(self.drive('facts'))
        self.ok(self.drive('window', '--short'), 3)

    def test_a_zero_explains_itself(self):
        self.to_window()
        write(self.t / 'f3/kdump', '''#!/bin/sh
echo ' 1 vcpu 1 CALL  ioctl(0x4,VM_RUN,0x1)'
echo ' 1 vcpu 1 CALL  ioctl(0x4,VM_RUN,0x1)'
echo ' 1 blk-4:1-0 CALL  pwritev(0x11,0x1,0x1,0)'
echo ' 1 blk-4:1-0 CALL  getpid'
''')
        out = self.ok(self.drive('window', '--short', '--last', '1', '--apply'), 1)
        self.assertIn('FAIL the evidence so far', out)
        self.assertEqual(json.loads((self.t / 'e/flush/flush.json').read_text())['calls'], {'getpid': 1, 'ioctl': 2, 'pwritev': 1})
        self.assertRegex(self.judge(), r'FAIL flush\n.*\n  with fsync the trace saw these calls instead: ioctl 2, getpid 1, pwritev 1')
        self.assertNotIn('case cut-01', out)

    def slow_flush(self, appends):
        self.to_window()
        # No sync in the trace: a FAIL, if the guest had done its part in time.
        write(self.t / 'f3/kdump', "#!/bin/sh\necho ' 1 vcpu CALL  ioctl(0x3,0xc0,0x11)'\n")
        write(self.t / 'appends-as', appends)
        out = self.ok(self.drive('window', '--short', '--last', '1', '--apply'))
        self.assertIn('PASS case flush', out)
        self.assertIn('PASS case cut-01', out)
        self.assertIn('INCONCLUSIVE flush', self.judge())
        return out

    def test_appends_that_outlast_the_trace_are_inconclusive(self):
        self.slow_flush('sleep 6; echo 200\n')
        self.assertIn('a trace may have ended before the appends', self.judge())
        self.assertTrue(json.loads((self.t / 'e/flush/flush.json').read_text())['synced_late'])
        # The guest is asked to stop well before the end of the trace.
        self.assertRegex(self.read('appends'), r'timeout 5 .* -n 200 -within 4s')

    def test_an_append_that_hangs_is_inconclusive(self):
        self.assertIn('did not end within the trace', self.slow_flush('exit 124\n'))
        self.assertIn('the guest finished 0 and 0 of 200', self.judge())

    def test_appends_that_fail_are_a_stop(self):
        self.to_window()
        write(self.t / 'appends-as', 'echo 3; exit 2\n')
        self.assertIn('FAIL case flush', self.ok(self.drive('window', '--short', '--last', '1', '--apply'), 1))

    def test_a_slow_measurement_is_left_out(self):
        self.to_window()
        write(self.t / 'too-slow', 'j0\nbench\n')
        out = self.ok(self.drive('window', '--last', '1', '--apply'))
        self.assertRegex(out, r'(?m)^RESULT PASS window; left out for want of time: j0 64, j0 1024, bench 4K payload 1, ')
        self.assertEqual(self.read('cut-short').count('j0'), 1)
        self.assertRegex(self.read('cut-short'), r'timeout -k 10 900 /bin/sh -s -- j0')
        self.assertIn('PASS case full', out)
        self.assertIn('PASS full', self.judge())

    def test_a_slow_cut_round_is_a_stop(self):
        self.to_window()
        write(self.t / 'too-slow', 'verify\n')
        out = self.ok(self.drive('window', '--only-cuts', '--last', '1', '--apply'), 1)
        self.assertIn('FAIL case cut-01', out)
        self.assertIn('PASS Rocky is healthy', out)

    def test_the_time_runs_out(self):
        """After the limit no new case begins, but the last volume is opened, and
        the window says what it left out."""
        self.to_window()
        write(self.t / 'bin/date', '''#!/bin/sh
case "$*" in +%s) echo $(($(/usr/bin/date +%s) + $(cat "$T/shift" 2>/dev/null || echo 0))) ;; *) exec /usr/bin/date "$@" ;; esac
''')
        write(self.t / 'tool', TOOL.replace('case $1 in\n', '[ "$1" != verify ] || echo 5400 > "$T/shift"\ncase $1 in\n', 1))
        out = self.ok(self.drive('window', '--last', '3', '--apply'))
        self.assertEqual(re.findall(r'^PASS case (\S+)$', out, re.M), ['flush', 'cut-01', 'left'])
        self.assertRegex(out, r'(?m)^RESULT PASS window; left out for want of time: cut-02, cut-03, j0, bench, full$')
        self.assertFalse((self.t / 'e/cut-02').exists())
        self.assertNotIn('nobody opened', self.judge())
        self.assertIn('INCONCLUSIVE all', self.judge())

    def test_the_driver_waits_longer_than_the_recorder(self):
        go = (REPO / 'internal/powercut/record.go').read_text()
        ready, hold = map(int, re.search(r'Ready: (\d+) \* time.Minute, Hold: (\d+) \* time.Minute', go).groups())
        self.assertGreaterEqual(int(re.search(r'HFS_POWERCUT_READY:-(\d+)', WINDOW.read_text())[1]), 60 * (ready + hold) + 60)

    def test_dry_runs_change_nothing(self):
        self.to_window()
        rocky = self.pid('rocky')
        for action in ('window', 'finish'):
            out = self.ok(self.drive(action), 3)
            self.assertIn('RESULT DRY RUN', out)
        self.assertEqual((self.calls(), self.pid('rocky')), ([], rocky))

    def test_a_guest_that_does_not_come_back_is_a_stop(self):
        self.to_window()
        # After the first cut the fake guest gives no ssh.
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text + 'touch "$T/no-guest"\n')
        ssh = (self.t / 'bin/ssh').read_text().replace('*172.31.253.11*)\n', '*172.31.253.11*)\n\t[ ! -e "$T/no-guest" ] || case "$*" in *shutdown*) ;; *) exit 255 ;; esac\n')
        write(self.t / 'bin/ssh', ssh)
        out = self.ok(self.drive('window', '--only-cuts', '--apply'), 1)
        self.assertIn('does not come back after the cut', out)
        self.assertIn('nobody opened it', self.judge())
        self.assertNotIn('case cut-02', out)
        self.assertIn('PASS Rocky is healthy', out)
        self.assertTrue((self.t / 'e/cut-01/acks.json').exists())

    def test_a_loss_ends_the_window(self):
        self.to_window()
        # The power cut also takes half of what the synced streams had.
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text + 'for f in "$T"/groot/pc-*/frames/r*-tear4k/stream-0; do truncate -s 8192 "$f"; done\n')
        out = self.ok(self.drive('window', '--only-cuts', '--last', '2', '--apply'), 1)
        self.assertIn('FAIL the evidence so far', out)
        self.assertIn('tear4k.0', out)
        self.assertNotIn('case cut-02', out)
        self.assertIn('PASS Rocky is healthy', out)
        # Nothing opens a further volume over the evidence of a loss.
        self.assertFalse((self.t / 'e/cut-01/left.json').exists())

    def test_an_early_end_still_opens_the_last_left_volume(self):
        self.to_window()
        text = (self.t / 'f3/vm').read_text()
        # After the first cut f3 has room for no further round.
        write(self.t / 'f3/vm', text + 'echo 4000000000 > "$T/f3-free"\n')
        out = self.ok(self.drive('window', '--only-cuts', '--last', '2', '--apply'), 1)
        self.assertIn('PASS case cut-01', out)
        self.assertRegex(out, r'BAD 4000000000 bytes free')
        self.assertFalse((self.t / 'e/cut-02').exists())
        self.assertEqual(json.loads((self.t / 'e/cut-01/left.json').read_text())['outcome'], 'ok')
        self.assertNotIn('nobody opened', self.judge())
        self.assertIn('PASS Rocky is healthy', out)

    def lose(self, action, count):
        """The first `count` calls of an f3 action get no answer from ssh."""
        ssh = (self.t / 'bin/ssh').read_text()
        head = '''#!/bin/sh
case "$*" in *"-- %s "*)
	if [ "$(cat "$T/lost-%s" 2>/dev/null | wc -l)" -lt %d ]; then echo x >> "$T/lost-%s"; echo 'Connection timed out' >&2; exit 255; fi ;;
esac
''' % (action, action, count, action)
        write(self.t / 'bin/ssh', ssh.replace('#!/bin/sh\n', head, 1))

    def test_one_lost_call_does_not_end_the_window(self):
        self.to_window()
        self.lose('space', 1)
        self.lose('guest', 1)
        out = self.ok(self.drive('window', '--only-cuts', '--last', '1', '--apply'))
        self.assertEqual((self.read('lost-space'), self.read('lost-guest')), ('x\n', 'x\n'))
        self.assertIn('PASS case left', out)
        self.assertNotIn('no room', out)

    def test_no_answer_is_not_no_room(self):
        self.to_window()
        self.lose('space', 99)
        self.env['HFS_POWERCUT_ASK'] = '2'
        out = self.ok(self.drive('window', '--only-cuts', '--last', '1', '--apply'), 1)
        self.assertIn('no answer', out)
        self.assertNotIn('no room', out)
        self.assertGreater(self.read('lost-space').count('x'), 1)
        self.assertIn('PASS Rocky is healthy', out)

    def test_a_refused_start_without_a_cut_is_a_loss(self):
        """R1 of review round 2: the start is refused, then another job fails."""
        self.to_window()
        write(self.t / 'tool', TOOL.replace('case $1 in\n', '''case "$1 $*" in
"write "*r02.json) "$T/real-tool" "$@" | sed -u 's/^[NPB] start.*/N start index.db: checksum mismatch\\nE reuse command 80: input\\/output error/'; exit ;;
esac
case $1 in
''', 1))
        out = self.ok(self.drive('window', '--only-cuts', '--last', '3', '--apply'), 1)
        self.assertIn('never came to its cut', out)
        self.assertRegex(out, 'FAIL the evidence so far.*checksum mismatch')
        self.assertNotIn('case cut-03', out)
        # Nothing opens the volume over the evidence of the refusal.
        self.assertFalse((self.t / 'e/cut-01/left.json').exists())
        self.assertIn('FAIL all', self.judge())
        self.assertIn('PASS Rocky is healthy', out)

    def test_a_refused_start_under_a_cut_that_hits_nothing(self):
        """T1 of review round 3: the driver has to end the recorder itself."""
        self.to_window()
        write(self.t / 'tool', TOOL.replace('case $1 in\n', '''case "$1 $*" in
"write "*r02.json) "$T/real-tool" "$@" | sed -u 's/^[NPB] start.*/N start index.db: checksum mismatch/'; exit ;;
esac
case $1 in
''', 1))
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text.replace('kill -KILL', '[ ! -e "$T/once" ] || exit 1\ntouch "$T/once"\nkill -KILL', 1))
        self.env['HFS_POWERCUT_GONE'] = '3'
        out = self.ok(self.drive('window', '--only-cuts', '--last', '3', '--apply'), 1)
        self.assertIn('FAIL the guest was not cut', out)
        self.assertRegex(out, 'FAIL the evidence so far.*checksum mismatch')
        self.assertTrue(json.loads((self.t / 'e/cut-02/acks.json').read_text())['cut_asked'])
        # Nothing opens the volume over the evidence of the refusal.
        self.assertFalse((self.t / 'e/cut-01/left.json').exists())
        self.assertNotIn('case cut-03', out)
        self.assertIn('FAIL all', self.judge())
        self.assertIn('PASS Rocky is healthy', out)

    def test_a_short_window(self):
        """The first look: flush, the cuts and the last left volume."""
        self.to_window()
        self.assertIn('--only-cuts | --short', self.ok(self.drive('window', '--short', '--only-cuts'), 2))
        self.assertEqual(self.calls(), [])
        out = self.ok(self.drive('window', '--short', '--last', '1', '--apply'))
        self.assertEqual(re.findall(r'^PASS case (\S+)$', out, re.M), ['flush', 'cut-01', 'left'])
        self.assertRegex(out, r'(?m)^RESULT PASS window --short\b.*full')
        self.assertIn('RESULT PASS window --short', (self.t / 'e/driver.log').read_text())

    def test_the_trimmed_window(self):
        """The window of Power-cut-trim-window.md without its daemon, which needs root and lo:
        TestLoopCutTrimmed runs that."""
        args = ('--trimmed', '--bound', '--short', '--last', '2')
        self.plan_all()
        self.ok(self.drive('facts', *args))
        out = self.ok(self.drive('window', *args, '--apply'))
        self.assertEqual(re.findall(r'^PASS case (\S+)$', out, re.M), ['flush', 'cut-01', 'cut-02', 'left', 'bound'])
        self.assertIn('N=  4000: L0', out)
        self.assertEqual([l.split()[-2] for l in self.read('bound-calls').splitlines()], ['^TestRepeatedRedoBounded$', '^TestRestartBoundedByHistory$'])
        self.assertIn('pc-%s/bound-redo ' % RUN, self.read('bound-calls'))
        verdict = (self.t / 'e/verdict.txt').read_text()
        for want in ('2 of 2 rounds count', 'INCONCLUSIVE trimmed-start', 'INCONCLUSIVE first-trim'):
            self.assertIn(want, verdict)
        self.assertNotIn('FAIL', verdict)
        self.assertNotRegex(verdict, r'(?m)^\S+ start$')
        self.assertFalse((self.t / 'groot' / ('pc-' + RUN) / 'bin/homelabfs').exists())
        self.assert_no_local_path()

    def test_a_bound_that_does_not_hold_is_a_stop(self):
        args = ('--trimmed', '--bound', '--short', '--last', '1')
        self.plan_all()
        self.ok(self.drive('facts', *args))
        write(self.t / 'bound-fails', 'TestRestartBoundedByHistory')
        out = self.ok(self.drive('window', *args, '--apply'), 1)
        self.assertIn('FAIL case bound', out)
        self.assertIn('PASS Rocky is healthy', out)

    def test_a_bound_left_out_for_want_of_time_is_no_pass(self):
        """No failure, but the numbers of one test do not pass for both."""
        args = ('--trimmed', '--bound', '--short', '--last', '1')
        self.plan_all()
        self.ok(self.drive('facts', *args))
        write(self.t / 'too-slow', 'bound history\n')
        out = self.ok(self.drive('window', *args, '--apply'))
        self.assertIn('NOTE bound history is left out', out)
        self.assertNotIn('PASS case bound', out)
        self.assertRegex(out, r'(?m)^RESULT PASS window --short: .*; left out for want of time: bound history$')

    def test_a_daemon_that_does_not_run_brings_rocky_back(self):
        """The daemon goes into the guest and is no program there: no round, and an end as always."""
        args = ('--daemon', '--only-cuts', '--last', '1')
        self.plan_all()
        self.ok(self.drive('facts', *args))
        out = self.ok(self.drive('window', *args, '--apply'), 1)
        self.assertEqual((self.t / 'groot' / ('pc-' + RUN) / 'bin/homelabfs').read_text(), (self.t / 'daemon').read_text())
        self.assertIn('FAIL case cut-01', out)
        self.assertIn('PASS Rocky is healthy', out)

    def test_a_window_whose_binaries_were_not_planned_is_refused(self):
        self.ok(self.plan())
        self.ok(self.drive('facts', '--trimmed', '--daemon', '--bound'))
        for args, name in (('--daemon', 'homelabfs'), ('--bound', 'storagecrash.test')):
            self.assertIn('needs %s in the guest' % name, self.ok(self.drive('window', args, '--apply'), 2))
        self.assertEqual(self.calls(), [])

    def test_the_verdict_names_the_build(self):
        self.to_window()
        self.ok(self.drive('window', '--only-cuts', '--last', '1', '--apply'))
        verdict = (self.t / 'e/verdict.txt').read_text()
        self.assertIn(hashlib.sha256((self.t / 'freebsd').read_bytes()).hexdigest()[:12], verdict)
        self.assertIn(RUN, verdict)

    def test_a_lost_answer_of_the_cut_is_still_a_cut(self):
        self.to_window()
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text + 'exit 1\n')
        out = self.ok(self.drive('window', '--only-cuts', '--last', '1', '--apply'))
        self.assertIn('PASS case cut-01', out)
        self.assertIn('1 of 1 rounds count', self.judge())

    def test_no_cut_is_a_stop(self):
        self.to_window()
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text.replace('kill -KILL', 'exit 1\nkill -KILL'))
        self.env['HFS_POWERCUT_GONE'] = '3'
        out = self.ok(self.drive('window', '--only-cuts', '--last', '1', '--apply'), 1)
        self.assertIn('FAIL the guest was not cut', out)
        self.assertIn('PASS Rocky is healthy', out)

    def test_replication_busy_at_the_end(self):
        """Rocky is not started beside a transfer: STOP, and finish is repeated."""
        self.to_window()
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text + 'touch "$T/busy"\n')
        ssh = (self.t / 'bin/ssh').read_text()
        write(self.t / 'bin/ssh', ssh.replace('#!/bin/sh\n', '#!/bin/sh\ncase "$*" in *"zrepl status"*) [ ! -e "$T/busy" ] || { echo replicating; exit 0; } ;; esac\n', 1))
        out = self.ok(self.drive('window', '--only-cuts', '--last', '1', '--apply'), 1)
        self.assertIn('replication busy', out)
        self.assertIn('Rocky on f3 now: stopped', out)
        self.assertEqual(self.pid('rocky'), '')
        self.assertIn('OWES FINISH ' + RUN, self.ok(self.drive('owed'), 1))
        (self.t / 'busy').unlink()
        self.assertIn('PASS Rocky is healthy', self.ok(self.drive('finish', '--apply')))
        self.assertIn('owes a finish', self.ok(self.drive('owed')))

    def test_a_plan_the_build_cannot_hold_is_refused_before_rocky_stops(self):
        self.to_window()
        r = subprocess.run([str(BUILT / 'tool'), 'plan', '-run', 'x', '-root', '/x', '-number', '1', '-trim'], capture_output=True, text=True)
        if r.returncode == 0:
            self.skipTest('this build has every point')
        for apply in ((), ('--apply',)):
            out = self.ok(self.drive('window', '--trim', *apply), 2)
            self.assertIn('ub5', out)
        self.assertEqual(self.calls(), [])

    def test_interrupt_brings_rocky_back(self):
        self.to_window()
        p = subprocess.Popen([str(WINDOW), 'window', '--run', RUN, '--evidence', str(self.t / 'e'), '--only-cuts', '--apply'], env=self.env,
                             text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        while not (self.t / 'e/cut-01/acks.log').exists():
            self.assertIsNone(p.poll())
            time.sleep(0.05)
        p.send_signal(signal.SIGTERM)
        out = p.communicate(timeout=120)[0]
        self.assertIn('PASS Rocky is healthy', out)
        self.assertEqual((p.returncode, self.pid('hfs-test0')), (1, ''))

    def began(self):
        """The state that a driver leaves which died after Rocky's stop."""
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        write(self.t / 'e/journal', '2026-01-02T10:00:00Z intent rocky-stopped\n')
        write(self.t / '.hfs-fence.lock', LOCK % (RUN, self.t / 'e'))

    def told(self, *also):
        """Every way of asking names the run and its folder."""
        other = 'power-cut-20270102-r2'
        if not (self.t / 'e2').exists():
            self.ok(self.plan(run=other, evidence='e2'))
        for r, rc in ((self.drive('owed'), 1), (self.drive('finish', '--apply', run=other, evidence='e2'), 2),
                      (self.drive('facts', run=other, evidence='e2'), 2), (self.drive('window', run=other, evidence='e2'), 2)):
            out = self.ok(r, rc)
            for text in ('OWES FINISH ' + RUN, '~/e', *also):
                self.assertIn(text, out)

    def test_a_gone_folder_still_owes(self):
        self.began()
        (self.t / 'e').rename(self.t / 'away')
        self.told('is not there')
        # Back without its state, as after a partial restore.
        (self.t / 'e').mkdir()
        self.told()
        (self.t / 'e').rmdir()
        (self.t / 'away').rename(self.t / 'e')
        self.ok(self.drive('finish', '--apply'))
        # A finished run owes nothing, also when its folder goes later.
        (self.t / 'e').rename(self.t / 'away')
        self.assertNotIn(RUN, self.ok(self.drive('owed')))

    def test_a_torn_state_still_owes_and_can_be_finished(self):
        self.began()
        write(self.t / 'e/state', '')
        self.told()
        self.ok(self.drive('finish', '--apply'))
        self.assertNotIn('OWES', self.ok(self.drive('owed')))

    def test_a_debt_can_be_closed_by_hand(self):
        self.began()
        out = self.ok(self.drive('finish', '--close-by-hand', 'Rocky was started at its console', '--apply'))
        self.assertIn('closed by hand', out)
        self.assertIn('CLOSED BY HAND ' + RUN, self.ok(self.drive('owed')))

    def test_every_refusal_names_what_owes_a_finish(self):
        """A mistyped run number must not hide the run that left Rocky down."""
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        owes = 'OWES FINISH %s (' % RUN
        other = 'power-cut-20270102-r2'
        self.assertIn(owes, self.ok(self.drive('finish', '--apply', run=other, evidence='e2'), 2))
        self.assertIn(owes, self.ok(self.drive('window', '--sideways'), 2))
        lock = self.read('.hfs-fence.lock')
        self.assertIn(RUN, lock)
        self.ok(self.plan(run=other, evidence='e2'))
        self.assertIn(owes, self.ok(self.drive('facts', run=other, evidence='e2'), 2))
        self.assertEqual(self.read('.hfs-fence.lock'), lock)
        self.ok(self.drive('finish', '--apply'))
        self.ok(self.drive('facts', run=other, evidence='e2'))

    def test_plan_wants_the_right_binaries(self):
        r = self.drive('plan', '--bin', str(self.t / 'real-tool'), '--guest-bin', str(self.t / 'real-tool'))
        self.assertIn('no FreeBSD binary', self.ok(r, 2))
        for option in ('--daemon-bin', '--bound-bin'):
            r = self.drive('plan', '--bin', str(self.t / 'real-tool'), '--guest-bin', str(self.t / 'freebsd'), option, str(self.t / 'real-tool'))
            self.assertIn(option + ' is no FreeBSD binary', self.ok(r, 2))
        self.ok(self.plan())
        self.assertIn('is used', self.ok(self.plan(), 2))
        self.assertIn('needs install passed', self.ok(self.drive('window', '--apply'), 2))


if __name__ == '__main__':
    unittest.main()
