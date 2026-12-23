"""Offline tests of power-cut-window.sh, -host.sh and -guest.sh (task o55).

f3, Rocky and the VMs are the fakes of test_fence_window.py. The guest is a
folder with fake zfs, zpool and iostat; the writer in it is the real
hfs-powercut, and "power off" kills it and takes bytes from its unsynced file.
What only measures (fill, j0, bench) is a stub. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_power_cut.py' -v
"""
from pathlib import Path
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
	'/bin/sh -s -- '*)
		cat > "$T/gstdin.$$"
		sed -i -e "s#^P=\$#P=$T/groot#" -e 's#^PATH=/sbin.*#:#' "$T/gstdin.$$"
		case "$last" in *'-- tool '*) ;; *) sed -i "s#^	TOOL=.*#	TOOL=$T/tool#" "$T/gstdin.$$" ;; esac
		eval "g sh -s -- ${last#/bin/sh -s -- }" < "$T/gstdin.$$" ;;
	*'hfs-powercut write '*) echo $$ > "$T/writer"; exec "$T/tool" write -round "$T/groot${last##* }" ;;
	*'hfs-powercut appends '*) echo 200 ;;
	*) echo "unexpected guest call $last" >&2; exit 99 ;;
	esac ;;
'''

TOOL = r'''#!/bin/sh
case $1 in
fill-init | bench-init) mkdir -p "$3/workspaces" ;;
fill) echo '{"name": "v", "acked": 300, "failed": "IO", "full": true, "size_at_failure": 9000, "frame_at": 5000}' ;;
fill-verify) echo '{"name": "v", "acked": 300, "failed": "IO", "full": true, "size_at_failure": 9000, "frame_at": 5000,
 "result": {"job": "v", "outcome": "ok", "logged": 300, "at": 300, "reused": false}}' ;;
j0 | bench) echo '{}' ;;
*) exec "$T/real-tool" "$@" ;;
esac
'''

ZFS = r'''#!/bin/sh
# $T/zfs: "NAME MOUNTPOINT" lines.
echo "zfs $*" >> "$T/zfs-calls"
for last; do :; done
case $1 in
list)
	case "$*" in
	*name,mounted*) awk -v s="$last" 'index($1, s) == 1 {print $1 "\t" (seen[$1]++ ? "" : "yes")}' "$T/zfs" | sed "s#^\($(cat "$T/unmounted" 2>/dev/null || echo none)\)	yes#\1	no#" ;;
	*) grep -q "^$last " "$T/zfs" 2>/dev/null && echo "$last" ;;
	esac ;;
create)
	m=$(printf '%s\n' "$@" | sed -n 's/^mountpoint=//p')
	[ -n "$m" ] || m=$(awk -v p="${last%/*}" '$1 == p {print $2}' "$T/zfs")/${last##*/}
	mkdir -p "$m"; echo "$last $m" >> "$T/zfs" ;;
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
        for name in ('vm', 'procstat', 'zfs'):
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
        write(t / 'f3/ktrace', '#!/bin/sh\necho "ktrace $*" >> "$T/ktrace"\n[ "$3" != -f ] || : > "$4"\n')
        write(t / 'f3/kdump', '''#!/bin/sh
echo ' 1 vcpu CALL  ioctl(0x3,0xc0,0x11)'
n=$(grep -c -- '-f' "$T/ktrace"); [ "$n" = 1 ] && n=205 || n=2
seq "$n" | sed 's/.*/ 1 blk CALL  fsync(0x11)/'
''')
        for name, text in (('zfs', ZFS), ('zpool', '#!/bin/sh\n[ "$1" != list ] || echo ONLINE\n'), ('sysctl', '#!/bin/sh\n'),
                           ('sha256', '#!/bin/sh\nsha256sum "$2" | cut -d" " -f1\n'),
                           ('iostat', '#!/bin/sh\necho x >> "$T/io"; echo "device r/i w/i kr/i kw/i"; echo "nda1 1 1 1 $(wc -l < "$T/io")"\n')):
            write(t / 'guest' / name, text)
        (t / 'groot').mkdir()
        (t / 'root/var/tmp').mkdir()
        write(t / 'tool', TOOL)
        (t / 'real-tool').symlink_to(BUILT / 'tool')
        write(t / 'freebsd', '\x7fELF\x02\x01\x01\x09 fake')
        self.env['HFS_NFS7_MEM_WAIT'] = '5'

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
        self.assertEqual((self.pid('hfs-test0'), self.calls()[-1]), ('', 'poweroff -f hfs-test0'))
        self.assertTrue(self.pid('rocky'))

    def test_syncs_ends_its_trace(self):
        self.vm('start', 'hfs-test0')
        pid = self.pid('hfs-test0')
        out = self.ok(self.host('syncs', pid, self.birth('hfs-test0'), '1'))
        self.assertIn('FD 17', out)
        self.assertEqual(out.count('fsync(0x11)'), 205)
        self.assertIn('CALLS 206', out)
        self.assertIn('ktrace -c -p ' + pid, self.read('ktrace'))

    def test_host_facts(self):
        self.assertIn('sync standard', self.ok(self.host('facts')))
        write(self.t / 'f3-free', '1000')
        self.assertIn('BAD 1000 bytes free', self.ok(self.host('facts'), 1))

    def test_guest_uses_only_its_own_new_dataset(self):
        self.vm('start', 'hfs-test0')
        self.ok(self.guest('setup', RUN))
        self.assertIn('is never reused', self.ok(self.guest('setup', RUN), 2))
        for line in self.read('zfs').splitlines():
            self.assertTrue(line.startswith('hfsdata0/pc-' + RUN), line)
        write(self.t / 'guest-free', '1000')
        self.assertIn('bytes free', self.ok(self.guest('setup', RUN[:-1] + '2'), 2))
        for args in (('setup', 'x'), ('round', RUN, '1'), ('fill', RUN, '1', '8K'), ('bench', RUN, '16K', 'x', '1'), ('destroy', RUN), ()):
            self.assertIn('REFUSED', self.ok(self.guest(*args), 2))

    def test_an_unmounted_dataset_is_no_verify(self):
        self.vm('start', 'hfs-test0')
        self.ok(self.guest('setup', RUN))
        write(self.t / 'unmounted', 'hfsdata0/pc-%s/vol' % RUN)
        self.assertIn('not mounted', self.ok(self.guest('verify', RUN, '01'), 2))

    def test_no_script_destroys(self):
        for script in (WINDOW, HOST, GUEST):
            code = '\n'.join(l for l in script.read_text().splitlines() if not l.lstrip().startswith('#'))
            self.assertNotRegex(code, r'(zfs|vm) destroy|bhyvectl|zpool (create|destroy|export|labelclear)|rm -r[f ](?!"\$dir")')
            for line in code.splitlines():
                if 'poweroff' in line:
                    self.assertIn('$GUEST', line)
        self.assertNotRegex(GUEST.read_text().replace('hfsdata0/data, journal', ''), r'\$POOL/(data|journal|control)')


class Window(Lab):
    def test_whole_run(self):
        self.to_window()
        rocky = self.pid('rocky')
        out = self.ok(self.drive('window', '--last', '2', '--apply'))
        for case in ('flush', 'cut-01', 'cut-02', 'full', 'j0', 'bench'):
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
        self.assertNotIn('"trim"', json.dumps(jobs))
        self.assertNotRegex(self.read('ssh'), r' f2( |$)')
        r = subprocess.run([str(WINDOW), 'judge', str(self.t / 'e')], env=dict(os.environ), text=True, stdout=subprocess.PIPE)
        self.assertEqual((r.returncode, r.stdout), (4, verdict))
        self.assertIn('ran already', self.ok(self.drive('window', '--apply'), 2))

    def test_dry_runs_change_nothing(self):
        self.to_window()
        rocky = self.pid('rocky')
        for action in ('window', 'finish'):
            out = self.ok(self.drive(action), 3)
            self.assertIn('RESULT DRY RUN', out)
        self.assertEqual((self.calls(), self.pid('rocky'), (self.t / '.hfs-power-cut-owes').exists()), ([], rocky, False))

    def test_a_guest_that_does_not_come_back_is_a_stop(self):
        self.to_window()
        # After the first cut the fake guest gives no ssh.
        text = (self.t / 'f3/vm').read_text()
        write(self.t / 'f3/vm', text + 'touch "$T/no-guest"\n')
        ssh = (self.t / 'bin/ssh').read_text().replace('*172.31.253.11*)\n', '*172.31.253.11*)\n\t[ ! -e "$T/no-guest" ] || case "$*" in *shutdown*) ;; *) exit 255 ;; esac\n')
        write(self.t / 'bin/ssh', ssh)
        out = self.ok(self.drive('window', '--only-cuts', '--apply'), 1)
        self.assertIn('does not come back after the cut', out)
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

    def test_every_refusal_names_what_owes_a_finish(self):
        """A mistyped run number must not hide the run that left Rocky down."""
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        write(self.t / '.hfs-power-cut-owes', '%s\n' % (self.t / 'e'))
        owes = 'OWES FINISH %s (%s)' % (RUN, self.t / 'e')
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
        self.ok(self.plan())
        self.assertIn('is used', self.ok(self.plan(), 2))
        self.assertIn('needs install passed', self.ok(self.drive('window', '--apply'), 2))


if __name__ == '__main__':
    unittest.main()
