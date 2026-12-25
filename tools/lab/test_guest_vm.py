"""Offline tests of guest-vm-window.sh, -host.sh and -rocky.sh (task qc5).

f3, Rocky and hfs-test0 are the fakes of test_fence_window.py; hfs-test1 is one
more `sleep`. The three test binaries are one fake that keeps the canary's
records in a file; what the real ones do is tested in Go
(TestGuestVMLabRehearsal, TestWatch*). Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_guest_vm.py' -v

What the fakes assume of f3, and the step of the window that sees it first:

  chroot -G -g -u with numbers gives that uid and only that group   facts
  pf's table has Rocky, and the rule for vm-public exists           facts
  daemon -f -o and timeout -k detach a process and end it           install
  ps -o uid= -o args= shows the binary's path as the first word     install (fails without a pid)
  a user outside wheel sees VMs, bridge and taps                    install (the proof for Rocky)
  Rocky reaches f3's vm-public address on the two ports             install (the first answer)
  kill as uid 8750 reaches the canary                               before Rocky's stop, else CANCELLED
  ifconfig IF inet ADDRESS/32 alias answers ARP at once             duplicate only
  Locked (HOST) after a crash of f3 names hostname                  only after a crash; else it is not down
"""
from pathlib import Path
import os
import re
import signal
import subprocess
import sys
import time
import unittest

import test_fence_window as fence

HERE = fence.HERE
REPO = fence.REPO
WINDOW = HERE / 'guest-vm-window.sh'
HOST = HERE / 'guest-vm-host.sh'
ROCKY = HERE / 'guest-vm-rocky.sh'
RUN = 'guest-vm-20270105-r1'
CASES = ('guest-end', 'two-guests', 'duplicate', 'end-reboot', 'end-shutdown', 'end-stop')
write = fence.write

GUESTS = r'''*172.31.253.1[12]*)
	case "$*" in *root@172.31.253.11*) v=hfs-test0 ;; *) v=hfs-test1 ;; esac
	p=$(cat "$T/pid-$v" 2>/dev/null) && [ -d "/proc/$p" ] || exit 255
	case "$*" in
	*'shutdown -r'*) kill "$p"; sleep 0.5
		grep -Fqx 'on_restart="shutdown"' "$T/root/zroot/bhyve/homelabfs-lab/$v/$v.conf" || f3 "$T/f3/spawn" "$v" ;;
	*shutdown*) [ -e "$T/deaf-$v" ] || kill "$p" ;;
	*'/bin/sh -s -- 90') cat >/dev/null; touch "$T/alias" ;;
	*'/bin/sh -s') cat >/dev/null; rm -f "$T/alias" ;;
	*' true') ;;
	*) echo "unexpected guest call $*" >&2; exit 99 ;;
	esac ;;
'''

# Rocky runs our script and takes our files; the rest is as before.
ROCKY_SSH = r'''*root@rocky.lan*guest-vm-*)
	p=$(cat "$T/pid-rocky"); case $(sed 's/.*) //' "/proc/$p/stat" 2>/dev/null) in ''|Z*) exit 255 ;; esac
	mkdir -p "$T/rocky/var/tmp"
	a="$*"
	case "$a" in
	*' cat >'*) cat > "$T/rocky${a##*cat >}" ;;
	*' tar '*) tar -x -f - -C "$T/rocky${a##* -C }" ;;
	*) cat > "$T/rstdin.$$"; sed -i "s#^P=\$#P=$T/rocky#" "$T/rstdin.$$"
		env -i T="$T" BOOT="b$p" PATH=/usr/bin:/bin bash -s -- ${a##* -s -- } < "$T/rstdin.$$" ;;
	esac ;;
'''

# The test binaries. $T/canary.json is what the daemon has on its disk.
TOOL = r'''#!%s -B
import json, os, signal, sys, time
T, role = os.environ['T'], os.environ.get('HOMELABFS_LAB_ROLE')
def rd(n):
    try: return open(T + '/' + n).read().strip()
    except OSError: return ''
def pid(vm):
    p = rd('pid-' + vm)
    try: return p if p and open('/proc/%%s/stat' %% p).read().rsplit(')', 1)[1].split()[0] != 'Z' else ''
    except OSError: return ''
def load():
    return json.loads(rd('canary.json') or '{"state": "", "stage": 0, "last": 0, "unproven": 0}')
def save(c):
    open(T + '/canary.new', 'w').write(json.dumps(c)); os.rename(T + '/canary.new', T + '/canary.json')
def up(r):
    # ps shows the uid and the binary; this is the role's own file.
    p = rd('up-' + r)
    try: return bool(p) and 'hfs-lab' in open('/proc/%%s/cmdline' %% p).read()
    except OSError: return False
def say(**k): print('LAB ' + json.dumps(dict(role=role, **k)), flush=True)
def fail(m): print(m); sys.exit(1)
test = next(a for a in sys.argv if a.startswith('-test.run=^'))[11:-1]
if test == 'TestRealTable':
    if rd('hidden'): print('--- SKIP: TestRealTable'); sys.exit()
    print('--- PASS: TestRealTable'); sys.exit()
vm, address = os.environ.get('HOMELABFS_GUEST_VM'), os.environ.get('HOMELABFS_GUEST_CLIENT')
if test == 'TestRealClient':
    owner = {'172.31.253.11': 'hfs-test1' if os.path.exists(T + '/alias') else 'hfs-test0', '172.31.253.12': 'hfs-test1', '10.20.0.123': 'rocky'}[address]
    if rd('blind'): owner = vm # a proof that proves everything
    proved, wrong = owner == vm, bool(os.environ.get('HOMELABFS_GUEST_WRONG'))
    if rd('no-entry'):
        print('says: the VM is not proved to be the NFS client: no ARP entry'); proved = False
        print('--- PASS: TestRealClient' if wrong else '--- FAIL: TestRealClient'); sys.exit(not wrong)
    print('launch: bhyve/1 %%s 8a6c2f10-2222-4333-8444-555555555555 01020304050607080910111213141516 1 2 3' %% vm)
    print('says:', None if proved else 'the VM is not proved to be the NFS client: %%s is behind tap1, which PID %%s opened; %%s is PID %%s; 58:9c:fc:00:00:01' %% (address, pid(owner), vm, pid(vm)))
    print('--- FAIL: TestRealClient' if proved == wrong else '--- PASS: TestRealClient')
    sys.exit(proved == wrong)
if test == 'TestRealEnd':
    first, end = pid(vm), time.time() + 8
    print('    ended=false runs=the first run', flush=True)
    while time.time() < end:
        now = pid(vm)
        if now != first and bool(now) == (os.environ['HOMELABFS_GUEST_END'] == 'again'):
            print('    ended=true runs=%%s' %% (now or 'none'))
            if rd('holds-tap'): fail('    WRONG: tap0 is opened by %%s' %% first)
            sys.exit()
        time.sleep(0.05)
    fail('    watch_test.go:1: the end was not complete in time')
d = os.environ['HOMELABFS_LAB_DIR']
if role == 'prepare':
    os.makedirs(d + '/guest'); open(d + '/guest/guest.json', 'w').write('{}'); save(load()); say(); sys.exit()
if role in ('etcd', 'serve'):
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    open(T + '/up-' + role, 'w').write(str(os.getpid()))
    if rd('no-' + role): fail('it does not start')
    say()
    while True:
        c = load()
        if role == 'serve' and c['state'] == 'staged' and pid('rocky') != c['vm']: c['state'] = 'releasing'; save(c)
        if role == 'serve' and c['state'] == 'releasing' and up('etcd') and not rd('stuck'): c.update(state='', stage=0, unproven=c['unproven'] + 1); save(c)
        time.sleep(0.05)
c = load()
if role == 'claim': say(); sys.exit(not up('etcd'))
if role == 'records':
    k = {}
    if c['state']: k = dict(state=c['state'], end='rebooted' if c['state'] == 'releasing' else '', boot=c['boot'], stage=c['stage'])
    if up('etcd'): k['claim'] = dict(worker='r0', stage=c['stage'], unproven=c['unproven'])
    say(**k); sys.exit()
if not up('serve'): fail('connection refused')
if role == 'probe': say(nfs=0 if c['state'] == 'staged' and c['boot'] == os.environ['BOOT'] else 5); sys.exit()
if role == 'stage':
    c.update(state='staged', stage=c['last'] + 1, last=c['last'] + 1, boot=os.environ['BOOT'], vm=pid('rocky')); save(c)
    say(boot=c['boot'], stage=c['stage']); sys.exit()
fail('unknown ' + str(role))
''' % sys.executable

PS = r'''#!/bin/sh
# The canary's processes run as the tester here; f3 shows the daemon's uid.
case "$*" in
'-ww -p '*' -o uid= -o args=')
	[ -d "/proc/$3" ] || exit 1
	echo "8750 $(tr '\0' ' ' < "/proc/$3/cmdline" | sed 's/^[^ ]*python[^ ]* -B //')" ;;
'-ax -o uid= -o pid=') echo '0 1' ;;
*) exec "$T/f3real/ps" "$@" ;;
esac
'''


class Lab(fence.Lab):
    def setUp(self):
        super().setUp()
        t = self.t
        ssh = fence.SSH.replace('''*172.31.253.11*) case "$*" in *shutdown*) kill "$(cat "$T/pid-hfs-test0")" ;; esac ;;\n''', GUESTS)
        ssh = ssh.replace('*root@rocky.lan*)\n', ROCKY_SSH + '*root@rocky.lan*)\n', 1)
        self.assertTrue(GUESTS in ssh and ROCKY_SSH in ssh)
        write(t / 'bin/ssh', ssh)
        # The shared fake knows two VMs; hfs-test1 is the third.
        f3 = fence.F3.replace("('rocky', 'hfs-test0')", "('rocky', 'hfs-test0', 'hfs-test1')").replace("for vm in ('hfs-test1', 'iom1')", "for vm in ('iom1',)")
        f3 = f3.replace("if me == 'snapshot':", "if me == 'spawn': spawn(a[0]); sys.exit()\nif me == 'snapshot':", 1)
        write(t / 'f3/.f3', f3)
        (t / 'f3real').mkdir()
        (t / 'f3real/ps').symlink_to('../f3/.f3')
        (t / 'f3/spawn').symlink_to('.f3')
        (t / 'f3/ps').unlink()
        for name, text in (
                ('ps', PS), ('chroot', '#!/bin/sh\nUIDNOW=$6; export UIDNOW\nshift 7\nexec "$@"\n'),
                ('id', '#!/bin/sh\necho "${UIDNOW:-0}"\n'), ('ping', '#!/bin/sh\nexit 0\n'), ('chown', '#!/bin/sh\n'),
                ('arp', '#!/bin/sh\necho "arp $*" >> "$T/calls"\n'),
                ('ifconfig', '#!/bin/sh\necho "	inet 10.20.0.133 netmask"\n'),
                ('getent', '#!/bin/sh\n[ "$2" != 8750 ] || exit 2\necho paul:*:1001:1001::/home/paul:/bin/tcsh\n'),
                ('sockstat', '#!/bin/sh\necho USER COMMAND\ncat "$T/listeners" 2>/dev/null || :\n'),
                ('pfctl', '#!/bin/sh\n[ ! -e "$T/pf-closed" ] || exit 1\necho "pass in quick on vm-public from <trusted_lan> to (vm-public) flags S/SA keep state"\n'),
                ('timeout', '#!/bin/sh\n[ "$1" != -k ] || shift 2\nshift\nexec "$@"\n'),
                # ssh passes on no descriptor of the driver (its lock, its terminal):
                # none above 2, whatever its number (the lock's is 10 or more since vc5).
                ('daemon', '#!/bin/bash\nshift\nlog=/dev/null\nif [ "$1" = -o ]; then log=$2; shift 2; fi\n'
                           'for fd in /proc/$$/fd/*; do fd=${fd##*/}; [ "$fd" -le 2 ] || eval "exec $fd>&-" 2>/dev/null; done\n'
                           'setsid "$@" >> "$log" 2>&1 < /dev/null &\n')):
            (t / 'f3' / name).unlink(missing_ok=True)
            write(t / 'f3' / name, text)
        sysctl = "elif me == 'sysctl':\n    if a[-1] == 'security.jail.jailed': print(0); sys.exit()\n"
        arc = '    free, inactive, arc = R8[up]\n'
        self.assertIn(arc, f3)
        f3 = f3.replace(arc, arc + "    arc = int(rd('arc') or arc)\n")
        write(t / 'f3/.f3', f3.replace("elif me == 'sysctl':\n", sysctl, 1))
        write(t / 'root/zroot/bhyve/homelabfs-lab/hfs-test1/hfs-test1.conf', 'x')
        (t / 'root/var/tmp').mkdir()
        write(t / 'b/hfs-lab.linux', TOOL)
        for name in ('hfs-lab.freebsd', 'hfs-vmproc.freebsd'):
            write(t / 'b' / name, TOOL)
        # The plan wants FreeBSD binaries; the fakes are scripts.
        write(t / 'bin/head', '#!/bin/sh\ncase "$*" in *.freebsd) printf "\\177ELF\\2\\1\\1\\11" ;; *) exec /usr/bin/head "$@" ;; esac\n')
        self.env.update(HFS_GUESTVM_END='12', HFS_NFS7_MEM_WAIT='5', HFS_FENCE_RETRY='10')

    def end(self):
        for r in ('etcd', 'serve'):
            p = self.read('up-' + r)
            if p and os.path.exists('/proc/' + p):
                os.kill(int(p), signal.SIGKILL)
        super().end()

    def drive(self, action, *args, run=RUN, evidence='e'):
        return subprocess.run([str(WINDOW), action, '--run', run, '--evidence', str(self.t / evidence), *args],
                              env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=300)

    def host(self, action, *args, run=RUN):
        return subprocess.run([str(self.t / 'bin/ssh'), '-q', 'f3', 'doas -n /bin/sh -s -- ' + ' '.join((action, run, *args))],
                              input=HOST.read_text(), env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=60)

    def canary(self):
        def alive(p):
            try:
                return bool(p) and bool(Path('/proc/%s/cmdline' % p).read_text())  # a zombie has none
            except OSError:
                return False
        return [r for r in ('etcd', 'serve') if alive(self.read('up-' + r))]

    def plan(self, **kw):
        return self.drive('plan', '--bin', str(self.t / 'b'), **kw)

    def to_window(self):
        self.ok(self.plan())
        self.ok(self.drive('facts'))
        self.ok(self.drive('install', '--apply'))


class Host(Lab):
    def test_facts(self):
        self.assertNotIn('BAD', self.ok(self.host('facts')))
        write(self.t / 'listeners', '0 nginx 1 2 tcp4 *:32050 *:*\n')
        self.assertIn('BAD port 32050', self.ok(self.host('facts'), 1))
        write(self.t / 'pf-closed', '1')
        self.assertIn('BAD pf', self.ok(self.host('facts'), 1))

    def test_bad_arguments_are_refused(self):
        for args in (('facts', 'x'), ('role', 'serve'), ('start', 'etcd', '0'), ('start', 'sshd', '1'), ('stop', 'x'), ('client', '3', '0', 'right'),
                     ('kill', 'aply'), ('watch', '0', 'x', '10'), ('poweroff',)):
            r = self.host(*args)
            self.assertNotEqual(r.returncode, 0, args)
        self.assertIn('REFUSED', self.ok(self.host('facts', run='x'), 2))

    def test_hfs_test1_starts_only_beside_hfs_test0_alone(self):
        self.assertIn('rocky is not stopped', self.ok(self.host('start-lab', 'apply'), 2))
        self.vm('stop', 'rocky')
        self.assertIn('hfs-test0 does not run', self.ok(self.host('start-lab', 'apply'), 2))
        self.vm('start', 'hfs-test0')
        # Free pages alone count: whose the inactive ones are is not known, and an RSS says
        # too little (f3, 2026-12-23).
        write(self.t / 'mem-down', '1000000 3000000')
        self.assertIn('want 6 GiB', self.ok(self.host('start-lab', 'apply'), 2))
        (self.t / 'mem-down').unlink()
        for name, text, why in (('swap', '8', 'swap is in use'), ('other-iom1', '1', 'another VM runs'),
                                ('root/dev/vmm/hfs-zq3-1', '', 'vmm contexts: ')):
            write(self.t / name, text)
            self.assertIn(why, self.ok(self.host('start-lab', 'apply'), 2))
            (self.t / name).unlink()
        self.assertIn('+ ', self.ok(self.host('start-lab')))
        self.assertEqual(self.pid('hfs-test1'), '')
        self.ok(self.host('start-lab', 'apply'))
        zero = self.pid('hfs-test0')
        self.assertTrue(self.pid('hfs-test1'))
        self.ok(self.host('stop-lab', '1', 'apply'))
        self.assertEqual((self.pid('hfs-test1'), self.pid('hfs-test0')), ('', zero))

    def test_hfs_test1_starts_beside_a_large_arc(self):
        """f3 with hfs-test0 up, 2026-12-24 (20261224-power-cut-r5/guests.txt): 625509 free pages
        and 10.6e9 bytes of ARC, which ZFS gives back. The fake takes 2 GiB off for hfs-test0."""
        write(self.t / 'mem-down', '1149797 23543')
        write(self.t / 'arc', '10601885760')
        self.vm('stop', 'rocky')
        self.vm('start', 'hfs-test0')
        self.assertIn('admitted: %d bytes' % (625509 * 4096 + 10601885760 - 527494912), self.ok(self.host('start-lab', 'apply')))
        self.assertTrue(self.pid('hfs-test1'))
        self.ok(self.host('stop-lab', '1', 'apply'))
        write(self.t / 'sysctl-unread', 'kstat.zfs.misc.arcstats.size')
        self.assertIn('REFUSED', self.ok(self.host('start-lab', 'apply'), 2))
        self.assertEqual(self.pid('hfs-test1'), '')

    def test_stop_lab_stops_the_named_guest_only(self):
        self.vm('stop', 'rocky')
        for v in ('hfs-test0', 'hfs-test1'):
            self.vm('start', v)
        one = self.pid('hfs-test1')
        self.assertIn('+ vm stop hfs-test0', self.ok(self.host('stop-lab', '0')))
        self.assertTrue(self.pid('hfs-test0'))
        self.ok(self.host('stop-lab', '0', 'apply'))
        self.assertEqual((self.pid('hfs-test0'), self.pid('hfs-test1')), ('', one))
        self.assertIn('REFUSED', self.ok(self.host('stop-lab', '2', 'apply'), 2))  # Rocky's number

    def test_the_folder_is_the_runs_own(self):
        d = self.t / ('root/var/tmp/hfs-' + RUN)
        self.ok(self.host('setup', 'apply'))
        self.assertIn('never reused', self.ok(self.host('setup', 'apply'), 2))
        for name in ('hfs-lab', 'hfs-vmproc'):
            write(d / 'bin' / name, TOOL, 0o600)
        good = fence.hashlib.sha256(TOOL.encode()).hexdigest()
        for one, two in ((good, 'f' * 64), ('f' * 64, good)):
            self.assertIn('an uploaded binary differs', self.ok(self.host('install', one, two, 'apply'), 2))
            self.assertFalse(os.access(d / 'bin/hfs-lab', os.X_OK))
        self.ok(self.host('install', good, good, 'apply'))
        write(d / 'run', 'guest-vm-20270105-r2\n', 0o600)
        self.assertIn("is not this run's", self.ok(self.host('remove', 'apply'), 2))
        self.assertTrue(d.exists())

    def test_facts_see_a_process_of_the_daemons_uid(self):
        write(self.t / 'f3/ps', PS.replace("echo '0 1'", "echo '0 1'; echo '8750 77'"))
        self.assertIn('BAD uid 8750 has processes: 77', self.ok(self.host('facts'), 1))
        self.ok(self.host('setup', 'apply'))  # then they can be this run's
        self.assertNotIn('BAD uid', self.host('facts').stdout)

    def test_a_proof_needs_its_test_and_its_reason(self):
        self.to_window()
        write(self.t / 'no-entry', '1')
        self.assertIn('want wrong', self.ok(self.host('client', '0', '1', 'wrong'), 1))
        self.assertIn('SAYS refused', self.ok(self.host('client', '0', '1', 'any')))
        # A binary without the test exits with 0.
        tool = self.t / ('root/var/tmp/hfs-%s/bin/hfs-vmproc' % RUN)
        tool.chmod(0o755)
        write(tool, '#!/bin/sh\necho "testing: warning: no tests to run"\necho PASS\n')
        self.assertIn('want right', self.ok(self.host('client', '2', '2', 'right'), 1))
        self.assertIn('no answer', self.ok(self.host('client', '2', '2', 'any'), 1))

    def test_only_the_canary_is_signalled(self):
        # The signal goes out as the daemon's user: a pid that was reused since the look
        # cannot be hit. The shell's own kill leaves no line here.
        write(self.t / 'f3/kill', '#!/bin/sh\necho "kill $1 as ${UIDNOW:-0}" >> "$T/calls"\nexec /usr/bin/kill "$@"\n')
        write(self.t / 'f3/timeout', '#!/bin/sh\necho "timeout $1 $2 $3" >> "$T/calls"\n[ "$1" != -k ] || shift 2\nshift\nexec "$@"\n')
        self.to_window()
        self.assertEqual(self.calls().count('timeout -k 10 14400'), 2)  # both end by themselves
        home = self.t / ('root/var/tmp/hfs-%s/home' % RUN)
        real = (home / 'serve.pid').read_text()
        rocky = self.pid('rocky')
        write(home / 'serve.pid', rocky)
        self.assertIn('does not run', self.ok(self.host('stop', 'serve', 'apply')))
        self.assertIn('REFUSED', self.ok(self.host('kill', 'apply'), 2))
        self.assertEqual(self.pid('rocky'), rocky)
        write(home / 'serve.pid', real)
        self.assertIn('still runs', self.ok(self.host('remove', 'apply'), 2))
        self.ok(self.host('stop', 'etcd', 'apply'))
        self.assertEqual(self.canary(), ['serve'])
        self.ok(self.host('kill', 'apply'))
        self.assertEqual(self.canary(), [])
        self.assertEqual([c for c in self.calls() if c.startswith('kill')], ['kill -TERM as 8750', 'kill -KILL as 8750'])


class Window(Lab):
    def test_whole_run(self):
        self.to_window()
        self.assertEqual(self.canary(), ['etcd', 'serve'])
        rocky = self.pid('rocky')
        out = self.ok(self.drive('window', '--apply'))
        for case in CASES:
            self.assertIn('PASS case ' + case, out)
        for text in ('PASS the next daemon finished the end', 'the wrong proof was seen', 'PASS Rocky is healthy',
                     'PASS one stage of the new boot, one unproven stage', 'RESULT PASS window'):
            self.assertIn(text, out)
        calls = [c for c in self.calls() if c.startswith('st')]
        self.assertEqual((calls[0], calls[-1]), ('stop rocky', 'start rocky'))
        self.assertEqual((calls.count('start hfs-test0'), calls.count('start hfs-test1')), (2, 1))
        self.assertNotIn(self.pid('rocky'), ('', rocky))
        self.assertEqual((self.pid('hfs-test0'), self.pid('hfs-test1'), self.canary()), ('', '', []))
        # Before rounds 2 and 3 of duplicate, so that both guests answer anew, and after it.
        self.assertGreaterEqual(self.calls().count('arp -d 172.31.253.11'), 3)
        self.assertNotRegex(self.read('ssh'), r' f2( |$)')
        self.assertIn('owes a finish', self.ok(self.drive('owed')))
        self.assert_public()
        self.ok(self.drive('uninstall', '--apply'))
        self.assertEqual((os.listdir(self.t / 'root/var/tmp'), os.listdir(self.t / 'rocky/var/tmp')), ([], []))

    def assert_public(self):
        """The evidence goes to a public repository."""
        for p in (self.t / 'e').rglob('*'):
            if p.is_file():
                self.assertNotRegex(p.read_text(errors='replace'), r'58:9c:fc:00:00:01|8a6c2f10-2222|01020304050607', p.name)
        self.assertIn('bhyve/1 hfs-test0 HOST BOOT', (self.t / 'e/two-guests/vm0-address0.txt').read_text())

    def test_dry_runs_change_nothing(self):
        self.ok(self.plan())
        out = self.ok(self.drive('facts'))
        self.assertEqual(len(re.findall('^PASS ', out, re.M)), 14, out)  # the sheet's number
        rocky = self.pid('rocky')
        for action in ('install', 'window', 'finish', 'uninstall'):
            self.assertIn('RESULT DRY RUN', self.ok(self.drive(action), 3))
        self.assertEqual((self.calls(), self.pid('rocky'), self.canary(), os.listdir(self.t / 'root/var/tmp')), ([], rocky, [], []))

    def test_facts_with_what_f3_answered(self):
        """2026-12-23 (20261223-fence-r1, -r2): the filter's own grep in ps, the keys of another
        user, and an RSS that leaves out half of Rocky's memory. All three are read by
        fence-host.sh, which this driver uses for its facts."""
        for name, text in (('ps-late', '1'), ('mem-up', '2827258 475922'), ('rss', '1193092'), ('guest-pages', '619854'),
                           ('root/etc/ssh/sshd_config', 'Match User f3sctl\n    AuthorizedKeysFile /etc/ssh/authorized_keys.d/f3sctl\n')):
            write(self.t / name, text)
        self.ok(self.plan())
        self.ok(self.drive('facts'))
        facts = (self.t / 'e/facts/f3-facts.txt').read_text()
        for text in ('OK only bhyve and vm-bhyve name rocky', 'OK other AuthorizedKeysFile', "RSS of Rocky's bhyve 1193092 KiB, its largest object 619854 pages"):
            self.assertIn(text, facts)

    def test_window_needs_the_canary(self):
        self.ok(self.plan())
        self.ok(self.drive('facts'))
        self.assertIn('needs install passed', self.ok(self.drive('window', '--apply'), 2))
        write(self.t / 'hidden', '1')
        out = self.ok(self.drive('install', '--apply'), 1)
        self.assertIn('FAIL TestRealTable', out)
        self.assertEqual(self.calls(), [])

    def test_a_canary_that_does_not_come_up_leaves_nothing_running(self):
        self.ok(self.plan())
        self.ok(self.drive('facts'))
        write(self.t / 'no-serve', '1')
        write(self.t / 'f3/sleep', '#!/bin/sh\nexec /usr/bin/sleep 0.01\n')
        self.assertIn('not ready after 60 s', self.ok(self.drive('install', '--apply'), 1))
        self.assertEqual((self.canary(), self.calls()), ([], []))

    def test_a_canary_without_a_pid_fails_the_install(self):
        """ps shows it in another form than assumed: nothing here could stop or kill it."""
        write(self.t / 'f3/ps', PS.replace('echo "8750 ', 'echo "daemon '))
        self.ok(self.plan())
        self.ok(self.drive('facts'))
        out = self.ok(self.drive('install', '--apply'), 1)
        self.assertIn('BAD etcd runs, and ps does not show its pid', out)
        self.assertIn('not signalled', out)
        self.assertNotIn('OK etcd does not run', out)
        self.assertIn('needs install passed', self.ok(self.drive('window', '--apply'), 2))
        self.assertEqual((self.calls(), self.canary()), ([], ['etcd']))

    def test_a_lost_canary_cancels_before_rocky_stops(self):
        self.to_window()
        os.kill(int(self.read('up-serve')), signal.SIGKILL)
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('CANCELLED: Rocky was not asked to stop', out)
        self.assertNotIn('stop rocky', self.calls())
        self.assertEqual(self.canary(), [])

    def test_an_end_that_is_not_finished_is_a_stop(self):
        self.to_window()
        write(self.t / 'stuck', '1')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('did not finish the end', out)
        self.assertNotIn('case two-guests', out)
        self.assertIn('PASS Rocky is healthy', out)
        self.assertEqual(self.canary(), [])
        self.assertIn('did not pass', self.ok(self.drive('uninstall', '--apply'), 1))
        self.assertTrue(os.listdir(self.t / 'root/var/tmp'))
        self.ok(self.drive('uninstall', '--reviewed', '--apply'))

    def test_a_proof_of_everything_is_a_stop(self):
        self.to_window()
        write(self.t / 'blind', '1')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('FAIL VM 0 with the address of VM 1, want wrong', out)
        self.assertIn('FAIL VM 1 with the address of VM 0, want wrong', out)
        self.assertIn('PASS Rocky is healthy', out)
        self.assertEqual((self.pid('hfs-test0'), self.pid('hfs-test1')), ('', ''))

    def test_a_held_tap_is_a_stop(self):
        self.to_window()
        write(self.t / 'holds-tap', '1')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertRegex(out, r'ended=true runs=[0-9]+\n *WRONG: tap0')  # seen in time, and refused for the tap
        self.assertIn('FAIL case end-reboot', out)
        self.assertIn('PASS Rocky is healthy', out)

    def test_a_reboot_with_the_launch_guards_configuration(self):
        """on_restart="shutdown": hfs-test0 stays down and comes back through vms.sh only."""
        conf = self.t / 'root/zroot/bhyve/homelabfs-lab/hfs-test0/hfs-test0.conf'
        self.assertEqual(self.ok(self.host('reboots')).split(), ['again'])
        write(conf, conf.read_text() + '\non_restart="shutdown"\n')
        self.assertEqual(self.ok(self.host('reboots')).split(), ['gone'])
        self.to_window()
        out = self.ok(self.drive('window', '--apply'))
        case = out.split('== case end-reboot')[1].split('PASS case end-reboot')[0]
        self.assertIn('ended=true runs=none', case)
        self.assertRegex(case, r'PASS the end of the process was seen, gone\n(.*\n)*hfs-test0 runs: pid')
        self.assertIn('RESULT PASS window', out)

    def test_rocky_never_starts_beside_hfs_test1(self):
        self.to_window()
        write(self.t / 'deaf-hfs-test1', '1')
        # vm stop does not reach it either.
        vm = self.t / 'f3/vm'
        vm.unlink()
        (self.t / 'f3real/vm').symlink_to('../f3/.f3')
        write(vm, '#!/bin/sh\n[ "$*" != "stop hfs-test1" ] || [ ! -e "$T/deaf-hfs-test1" ] || exit 0\nexec "$T/f3real/vm" "$@"\n')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('hfs-test1 does not stop; it is not forced', out)
        self.assertNotIn('start rocky', self.calls())
        self.assertIn('OWES FINISH ' + RUN, self.ok(self.drive('owed'), 1))
        (self.t / 'deaf-hfs-test1').unlink()
        self.assertIn('PASS Rocky is healthy', self.ok(self.drive('finish', '--apply')))
        self.assertEqual((self.pid('hfs-test0'), self.pid('hfs-test1')), ('', ''))

    def test_a_foreign_hfs_test1_is_left_alone(self):
        self.to_window()
        self.vm('stop', 'rocky')
        self.vm('start', 'hfs-test1')
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        self.journal('intent rocky-stopped')
        self.journal('result rocky-stopped rc=0')
        out = self.ok(self.drive('finish', '--apply'), 1)
        self.assertIn('hfs-test1 not stopped, and not this run', out)
        self.assertTrue(self.pid('hfs-test1'))
        self.assertNotIn('start rocky', self.calls())

    def test_interrupt_brings_rocky_back(self):
        self.to_window()
        p = subprocess.Popen([str(WINDOW), 'window', '--run', RUN, '--evidence', str(self.t / 'e'), '--apply'], env=self.env,
                             text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        while not (self.t / 'e/two-guests/vm1-address1.txt').exists():
            self.assertIsNone(p.poll())
            time.sleep(0.05)
        p.send_signal(signal.SIGTERM)
        out = p.communicate(timeout=120)[0]
        self.assertIn('PASS Rocky is healthy', out)
        self.assertEqual((p.returncode, self.pid('hfs-test0'), self.pid('hfs-test1')), (1, '', ''))

    def test_every_other_run_names_what_owes(self):
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        other = 'guest-vm-20270105-r2'
        self.ok(self.plan(run=other, evidence='e2'))
        out = self.ok(self.drive('window', '--apply', run=other, evidence='e2'), 2)
        self.assertIn('OWES FINISH ' + RUN, out)
        self.assertIn('tools/lab/guest-vm-window.sh finish --run ' + RUN, out)
        self.ok(self.drive('facts', run='fence-20270105-r1'), 2)


class Sources(unittest.TestCase):
    def test_the_fakes_speak_like_the_real_binaries(self):
        lab = (REPO / 'internal/daemoncli/guestvmlab_test.go').read_text()
        host = HOST.read_text()
        for text in ('labPrefix = "LAB "', 'json:"state,omitempty"', 'json:"end,omitempty"', 'json:"boot,omitempty"', 'json:"stage,omitempty"',
                     'json:"nfs,omitempty"', 'json:"claim,omitempty"', 'json:"unproven"', 'dir+"/guest/guest.json"'):
            self.assertIn(text, lab)
        for name in set(re.findall(r'HOMELABFS_LAB_[A-Z_]+', host)):
            self.assertIn('"%s"' % name, lab)
        vmproc = ''.join(p.read_text() for p in (REPO / 'internal/vmproc').glob('*.go'))
        for name in set(re.findall(r'HOMELABFS_(?:GUEST|VMPROC)_[A-Z_]+', host)):
            self.assertIn('"%s"' % name, vmproc)
        for text in ('is behind %s, which PID %d opened; ', 'vmproc: the VM is not proved to be the NFS client', 'ended=%v runs=%s', '"WRONG: "', 'bhyve/1 %s %s %s'):
            self.assertIn(text, vmproc)
        for test in ('TestRealTable', 'TestRealClient', 'TestRealEnd'):
            self.assertIn('func %s(t' % test, vmproc)
        self.assertIn('func TestGuestVMLab(t', lab)

    def test_no_script_forces_or_touches_pf(self):
        for script in (WINDOW, HOST, ROCKY):
            code = '\n'.join(l for l in script.read_text().splitlines() if not l.lstrip().startswith('#'))
            found = re.search(r'poweroff|vm destroy|bhyvectl|pfctl -[efFdD]|--force|umount|(?m:^\s*mount\b)|reboot -r', code)
            self.assertIsNone(found, script.name)
            self.assertEqual(len(re.findall(r'(?:kill -|signal )(?:9|KILL)', code)), 1 if script == HOST else 0)

    def test_three_wrong_facts_of_f3_have_no_second_place(self):
        """ps filtered in its own pipe, sshd_config and an RSS: fence-host.sh read all three wrongly
        in its first run on f3. These scripts read none; one that starts to needs its corrections."""
        for script in (WINDOW, HOST, ROCKY):
            code = '\n'.join(l for l in script.read_text().splitlines() if not l.lstrip().startswith('#'))
            self.assertNotRegex(code, r'ps -ax[^|)]*args=[^|)]*\|', script.name)
            self.assertNotRegex(code, r'(?i)sshd_config|authorizedkeysfile|rss=|procstat', script.name)

    def test_no_vm_name_is_a_remote_word(self):
        for call in re.findall(r'\bgv(?:_do)? ([a-z].*)$', WINDOW.read_text(), re.M):
            self.assertNotRegex(call.split('>')[0], r'(^| )(rocky|hfs-test[0-2])( |$)')

    def test_the_product_still_refuses(self):
        self.assertIn('const guestVMReleased = false', (REPO / 'internal/daemoncli/nfscsi.go').read_text())


if __name__ == '__main__':
    unittest.main()
