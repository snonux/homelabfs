"""Offline tests of fence-host.sh and fence-window.sh (task 7b5).

f3, Rocky and the guest are fakes; hfs-fence is a fake too. The VMs are real
`sleep` processes, so signals behave as signals: a stopped process keeps a
SIGTERM pending until SIGCONT. The scripts under test are the real ones, and
so are vms.sh and nfs7-window.sh; only absolute paths and PATH are redirected.
f3's snapshots and `vm list` rows come from W0's recording (nfs7_fixtures.py),
its memory from the a55 r8 window, before and after Rocky's stop.
What each fake assumes, and the lab step that checks it before anything
disruptive, is listed in docs/lab/Fence-exercise-sheet.md ("Fakes"). Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_fence_*.py' -v
"""
from pathlib import Path
import base64
import hashlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest

import left_running
import nfs7_fixtures as fx

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
HOST = HERE / 'fence-host.sh'
WINDOW = HERE / 'fence-window.sh'
HELPER = REPO / 'internal/fencebroker/sshexec/hfs-fence-host.sh'
RUN = 'fence-20261224-r1'
KEY = 'AAAAC3NzaC1lZDI1NTE5' + base64.b64encode(b'k' * 36).decode()

# One program under many names: every FreeBSD command the scripts use whose
# Linux namesake differs. State: files in $T.
F3 = r'''#!%s -B
import hashlib, json, os, re, signal, subprocess, sys, tempfile, time
sys.path.insert(0, %r)
T = os.environ['T']
# The lockf fake replaces this process with flock, skipping Python's exit
# handlers. Lab.end also removes any private homes left by these commands.
tempfile.tempdir = T
import nfs7_fixtures as fx
me, a = os.path.basename(sys.argv[0]), sys.argv[1:]
def rd(n, d=''):
    try: return open(T + '/' + n).read().strip()
    except OSError: return d
def alive(pid):
    try: return open('/proc/%%s/stat' %% pid).read().rsplit(')', 1)[1].split()[0] != 'Z'
    except OSError: return False
def pid_of(vm):
    p = rd('pid-' + vm)
    return p if p and alive(p) else ''
def log(x): open(T + '/calls', 'a').write(x + '\n')
# r8 measured this on f3: free pages, inactive pages, ARC bytes, with Rocky
# running (W1b-admission-projected.txt) and after its stop (W1b-after.txt). It
# did not record the RSS of Rocky's bhyve: the fake gives what became free.
R8 = {True: (3183975, 396941, 739191024), False: (3687153, 27217, 752743320)}
RSS = 4 * (3687153 - 3183975)
def memory(s):
    up = bool(pid_of('rocky'))
    free, inactive, arc = R8[up]
    if rd('mem-up' if up else 'mem-down'): free, inactive = map(int, rd('mem-up' if up else 'mem-down').split())
    if pid_of('hfs-test0'): free -= 524288
    new = {'vm.stats.vm.v_free_count': free, 'vm.stats.vm.v_inactive_count': inactive,
           'kstat.zfs.misc.arcstats.size': arc, 'kstat.zfs.misc.arcstats.c_min': 527494912}
    rows = [l.split(': ', 1) for l in fx.section(s, 'sysctl')]
    fx._put(s, 'sysctl', ['%%s: %%s' %% (k, new.get(k, v)) for k, v in rows if k != rd('sysctl-unread')])
def secs():
    s = fx.f3_a() if pid_of('rocky') else fx.f3_b(guest=bool(pid_of('hfs-test0')))
    for vm in ('rocky', 'hfs-test0'):
        fx._vm(s, vm, 'Running (%%s)' %% pid_of(vm) if pid_of(vm) else 'Stopped')
        # vm-bhyve 1.7.5 after a crash of the host: run.lock names the host.
        if rd('locked-' + vm) and not pid_of(vm): fx._vm(s, vm, 'Locked (%%s)' %% os.uname().nodename)
    for vm in ('hfs-test1', 'iom1'):
        if rd('other-' + vm): fx._vm(s, vm, 'Running (99)')
    if rd('swap'): fx._put(s, 'swap', [] if rd('swap') == 'unread' else ['Device 1K-blocks Used Avail Capacity', '/dev/ada0p3 2097152 %%s 0 0%%%%' %% rd('swap')])
    memory(s)
    return s
def spawn(vm):
    p = subprocess.Popen(['/usr/bin/sleep', '900'], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
    open(T + '/pid-' + vm, 'w').write(str(p.pid)); open(T + '/all-pids', 'a').write('%%d\n' %% p.pid)
    os.makedirs(T + '/root/dev/vmm', exist_ok=True); open(T + '/root/dev/vmm/' + vm, 'w')
def contexts():
    for vm in ('rocky', 'hfs-test0'):
        c = T + '/root/dev/vmm/' + vm
        if not pid_of(vm) and os.path.exists(c): os.unlink(c)
contexts()
if me == 'snapshot':
    s = secs(); ex = rd('zrepl')
    if ex: fx._put(s, 'zrepl', ex.splitlines())
    print(fx.render(s), end='')
elif me == 'vm':
    if a == ['list']:
        time.sleep(float(rd('slow', '0')))
        print('\n'.join(fx.section(secs(), 'vm list')))
    elif a[0] == 'start': log('start ' + a[1]); spawn(a[1])
    elif a[0] == 'stop':
        log('stop ' + a[1])
        if rd('other-' + a[1]): os.unlink(T + '/other-' + a[1])
        if a[1] == 'rocky' and rd('rocky-hangs'): open(T + '/rocky-stopping', 'w')
        elif pid_of(a[1]): os.kill(int(pid_of(a[1])), signal.SIGTERM)
        time.sleep(0.2)
elif me == 'ps':
    vms = {pid_of(v): v for v in ('rocky', 'hfs-test0') if pid_of(v)}
    def args(p):
        if p in vms: return rd('title') or 'bhyve: %%s (bhyve)' %% vms[p]
        w = open('/proc/%%s/cmdline' %% p).read().split('\0')[:-1]
        while w and (w[0].startswith('/') and 'python' in w[0] or w[0] == '-B'): w.pop(0)
        return ' '.join([os.path.basename(w[0])] + w[1:])
    cols = [a[i + 1] for i, x in enumerate(a) if x == '-o']
    if '-ax' in a:
        for p in vms: print(p, args(p)); print(int(p) + 1, '/bin/sh /usr/local/sbin/vm _run %%s ' %% vms[p])
        print(rd('extra-ps')) if rd('extra-ps') else None
        if rd('ps-late'):  # f3 shows what else runs in the same pipe by then
            time.sleep(0.3)
            for d in os.listdir('/proc'):
                try:
                    if d.isdigit() and os.getpgid(int(d)) == os.getpgrp() and int(d) not in (os.getpid(), os.getppid()):
                        w = open('/proc/' + d + '/cmdline').read().split('\0')
                        if w[0] == 'grep': print(d, ' '.join(w))
                except OSError: pass
    else:
        p = a[a.index('-p') + 1]
        if cols == ['args=']: time.sleep(float(rd('args-slow', '0')))
        if not alive(p): sys.exit(1)
        st = open('/proc/%%s/stat' %% p).read().rsplit(')', 1)[1].split()[0]
        print({'args=': lambda: args(p), 'lstart=': lambda: 'Thu Dec 24 10:00:%%02d 2026' %% (int(p) %% 60), 'wchan=': lambda: 'kqread',
               'state=': lambda: st, 'pid=': lambda: p, 'rss=': lambda: rd('rss', ' %%d' %% RSS).replace('unread', '')}[cols[0]]())
elif me == 'procstat' and a[0] == '-v':
    # f3, 2026-12-23: the guest's memory is one object in two mappings.
    n = rd('guest-pages', str(RSS // 4))
    print('  PID START END PRT  RES PRES REF SHD FLAG  TP PATH')
    for res, pres, tp in ((537150, n, 'sw'), (82685, n, 'sw'), (8192, 8192, 'sw'), (682, 9999999, 'vn /lib/libcrypto.so.35')):
        if n != 'unread': print(a[1], '0x1000 0x2000 rw-', res, pres, '9 0 --S--', tp)
elif me == 'procstat': print('  PID COMM OSREL PATH\n%%s bhyve 1501000 %%s' %% (a[1], rd('binary') or '/usr/sbin/bhyve'))
elif me == 'pwait':
    while alive(a[1]): time.sleep(0.05)
    print('%%s: exited with status 1.' %% a[1])
elif me == 'pgrep': sys.exit(0 if rd('waiter') and a[1] == 'pwait -v ' + rd('waiter') and not print(1) else 1)
elif me == 'pkill': log('pkill ' + a[-1]); os.unlink(T + '/waiter')
elif me == 'stat':
    p = a[2]; st = os.lstat(p); kind = 'Directory' if os.path.isdir(p) else 'Regular File'
    print(a[1].replace('%%HT', 'Symbolic Link' if os.path.islink(p) else kind).replace('%%Su', 'paul').replace('%%u', '0'))
elif me == 'sysctl':
    if a[0] == '-b': sys.stdout.write('0123456789abcdef')
    else: print(next(l.split()[1] for l in fx.section(secs(), 'sysctl') if l.startswith(a[-1] + ':')))
elif me == 'sysrc': print({'memory': '2G', 'uuid': '11111111-2222-3333-4444-555555555555'}[a[-1]])
elif me == 'swapinfo': print('\n'.join(fx.section(secs(), 'swap')))
elif me == 'sha256': print(hashlib.sha256(open(a[-1], 'rb').read()).hexdigest())
elif me == 'zfs': print('standard' if a[0] == 'get' else 'zroot/var')
elif me == 'getent': print('paul:*:1001:1001::/home/paul:/bin/tcsh')
elif me == 'time':
    t = time.time(); subprocess.run(a[1:]); print('real %%.2f' %% (time.time() - t), file=sys.stderr)
elif me == 'lockf': os.execvp('flock', ['flock', '-o', '-w', a[2], a[3]] + a[4:])
elif me == 'daemon': subprocess.Popen(a[1:], start_new_session=True)
elif me == 'zrepl': print('idle')
elif me == 'id': print(0)  # doas: root on f3, whoever runs the tests
''' % (sys.executable, str(HERE))
F3_NAMES = ('snapshot vm ps procstat pwait pgrep pkill stat sysctl sysrc swapinfo sha256 zfs getent time lockf daemon '
            'zrepl chown id').split()

# ssh: which host, then what the remote side would do. Its own process name
# must stay "ssh" (the lost-connection case kills by name), hence /bin/sh.
SSH = r'''#!/bin/sh
echo "ssh $*" >> "$T/ssh"
f3() { env -i T="$T" PATH="$T/f3:/usr/bin:/bin:/usr/sbin:/sbin" "$@"; }
# $T/fault-CALL holds "MODE COUNT": the next COUNT such calls fail (nothing
# reaches f3), lose (done, but the reply is lost) or hang (never return).
k=none
# ${*##...} is one string only in dash; bash as sh cuts each argument by itself.
all=$*
case "$*" in
*"-- resume "*) k=resume ;;
*"-- drop-waiter "*) k=drop-waiter ;;
*"-- key-off "*) k=key-off ;;
*"-- 'st"*) k=${all##*-- \'}; k=${k%\'} ;;
*' f3 doas -n /bin/sh -s') k=snapshot ;;
esac
m=
if [ -s "$T/fault-$k" ]; then
	read m n < "$T/fault-$k"
	if [ "$n" -gt 1 ]; then echo "$m $((n - 1))" > "$T/fault-$k"; else rm "$T/fault-$k"; fi
	case $m in
	fail) echo 'Connection timed out during banner exchange' >&2; exit 255 ;;
	hang) exec /usr/bin/sleep 3600 ;;
	esac
fi
remote() {
case "$*" in
*root@rocky.lan*)
	p=$(cat "$T/pid-rocky"); case $(sed 's/.*) //' "/proc/$p/stat" 2>/dev/null) in ''|Z*) exit 255 ;; esac
	case "$*" in
	*' who') cat "$T/who" 2>/dev/null || : ;;
	*' bash -s -- '*) cat >/dev/null; ! [ -e "$T/lan-bad" ] ;;
	*' bash -s') cat > "$T/stdin.$$"; if grep -q iormesh "$T/stdin.$$"; then echo clean; exit 0; fi
		echo "boot b$p"; if [ -e "$T/rocky-stopping" ]; then sed 's/^state .*/state stopping/' "$T/rocky-look"; else cat "$T/rocky-look"; fi; echo end ;;
	*is-system-running) if [ -e "$T/rocky-stopping" ]; then echo stopping; else echo running; fi ;;
	esac ;;
*172.31.253.11*) case "$*" in *shutdown*) kill "$(cat "$T/pid-hfs-test0")" ;; esac ;;
*' f3 doas -n /bin/sh -s -- '*)
	args=${all##* -s -- }
	cat > "$T/stdin.$$"
	# Once the launch guard is on, the scripts call it; the fake starts the guest.
	sed -i 's#/var/db/homelabfs-fence/bin/hfs-fence launch #guard launch #' "$T/stdin.$$"
	if grep -q '^P=$' "$T/stdin.$$"; then sed -i -e "s#^P=\$#P=$T/root#" -e 's#^PATH=/sbin.*#:#' "$T/stdin.$$"
	else sed -i -e "s#/dev/vmm#$T/root/dev/vmm#g" -e "s#/zroot/#$T/root/zroot/#g" "$T/stdin.$$"; fi
	eval "f3 sh -s -- $args" < "$T/stdin.$$" ;;
*' f3 doas -n /bin/sh -s') cat >/dev/null; f3 snapshot ;;
*' f3 doas -n tee '*) cat > "$T/root${all##* tee }" ;;
*' f3 doas -n zrepl '*) echo idle ;;
*' f3 test -e /var/tmp/hfs-nfs7-PINNED') exit "$(cat "$T/pinned" 2>/dev/null || echo 1)" ;;
observe) sleep 0.3 ;;
*) echo "unexpected ssh $*" >&2; exit 99 ;;
esac
}
if [ "$m" = lose ]; then (remote "$@"); exit 255; fi
remote "$@"
'''

# hfs-fence: the messages and files of internal/fencebroker/sshexec
# (test_fake_messages_are_the_real_ones holds them to the Go source).
# A Go program dies of SIGQUIT even if its parent ignores that signal.
FENCE = r'''#!%s -B
import json, os, signal, subprocess, sys, time
signal.signal(signal.SIGQUIT, signal.SIG_DFL)
T, a = os.environ['T'], sys.argv[1:]
def rd(n):
    try: return open(T + '/' + n).read().strip()
    except OSError: return ''
def alive(p):
    try: return open('/proc/%%s/stat' %% p).read().rsplit(')', 1)[1].split()[0]
    except OSError: return 'Z'
def fail(m): print(m, file=sys.stderr); sys.exit(1)
o = {a[i][1:]: a[i + 1] for i in range(1, len(a) - 1) if a[i].startswith('-')}
if a[0] == 'helper-sha256': print(rd('helper-sha')); sys.exit()
start = lambda p: 'Thu_Dec_24_10:00:%%02d_2026' %% (int(p) %% 60)
cfg = json.load(open(o['config']))
rocky, guest = rd('pid-rocky'), rd('pid-hfs-test0')
if a[0] == 'preflight':
    if cfg['guests'][0]['name'] == 'rocky': fail('sshexec: target refused: "rocky"')
    if alive(rocky) != 'Z': fail('sshexec: enrolment refused: hfs-test0: rocky is "%%s", need "Stopped"' %% rocky)
    json.dump({'guests': [{'name': 'hfs-test0', 'pid': guest, 'start': start(guest)}]}, open(o['out'], 'x')); sys.exit()
g = json.load(open(o['enrolment']))['guests'][0]
if o['target'] != 'hfs-test0': fail('sshexec: target refused: "%%s" is not enrolled' %% o['target'])
changed = 'sshexec: enrolment refused: hfs-test0 changed since enrolment'
if '-apply' not in a:
    if g['pid'] != guest: fail(changed)
    print('dry run: hfs-test0 matches its enrolment'); sys.exit()
os.mkdir(o['evidence'])
j = open(o['evidence'] + '/journal.jsonl', 'a')
def note(**k): j.write(json.dumps(k, separators=(',', ':')) + '\n'); j.flush()
if g['pid'] != guest and rd('defect') == 'arms-changed': note(step='arm')
if g['pid'] != guest: note(step='refused', error=changed); fail(changed)
note(step='arm'); open(T + '/waiter', 'w').write(guest); note(step='running'); note(step='stop', attempt=1)
subprocess.run([T + '/f3/vm', 'stop', 'hfs-test0'])
end, outcome, cut = time.time() + float(rd('budget') or 6), 'UNKNOWN', 0
while time.time() < end:
    r = subprocess.run([T + '/bin/ssh', 'observe']).returncode
    if r: note(step='observe', error='ssh: signal: killed'); time.sleep(0.1); continue
    note(step='observe', observation={})
    if o['run'].endswith('lost-connection') and not cut: cut = 1; time.sleep(0.3); continue
    if alive(g['pid']) == 'Z' and (os.path.exists(T + '/waiter') or rd('defect') == 'false-stopped'): outcome = 'STOPPED'; break
    time.sleep(0.1)
json.dump({'outcome': outcome, 'attempts': 1, 'fence_proof': False, 'target': 'hfs-test0'}, open(o['evidence'] + '/result.json', 'w'), indent=2)
sys.exit(outcome != 'STOPPED')
''' % sys.executable

LOOK = '''kernel 5.14.0-741.35.1.el9_9.x86_64
default 5.14.0-741.35.1.el9_9.x86_64
state running
unit k3s inactive
unit sshd active
running sshd.service
'''


def write(path, text, mode=0o755):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)
    path.chmod(mode)


class Lab(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='fence-'))
        self.addCleanup(self.end)
        write(self.t / 'f3/.f3', F3)
        for n in F3_NAMES:
            (self.t / 'f3' / n).symlink_to('.f3')
        write(self.t / 'f3/guard', '#!/bin/sh\necho "$*" >> "$T/guards"\n[ "$1 $6" = "launch -name" ] || exit 99\nexec vm start "$7"\n')
        write(self.t / 'bin/ssh', SSH)
        write(self.t / 'bin/ssh-keygen', '#!/bin/sh\nfor f; do :; done\necho private > "$f"; echo "ssh-ed25519 %s c" > "$f.pub"\n' % KEY)
        write(self.t / 'hfs-fence', FENCE)
        write(self.t / 'rocky-look', LOOK)
        write(self.t / 'helper-sha', hashlib.sha256(HELPER.read_bytes()).hexdigest())
        root = self.t / 'root'
        lab = root / 'zroot/bhyve/homelabfs-lab/hfs-test0'
        for f in ('disk0.img', 'disk1.img', 'hfs-test0.conf'):
            write(lab / f, 'x')
        write(lab / 'vm-bhyve.log', '2026-12-19T10:00:00+00:00: bhyve exited with status 1\n2026-12-19T10:00:00+00:00: stopped\n')
        self.root = root / 'var/db/homelabfs-fence'
        self.root.parent.mkdir(parents=True)
        self.keys = root / 'home/paul/.ssh/authorized_keys'
        write(self.keys, 'ssh-ed25519 AAAAother paul@laptop\n', 0o600)
        write(root / 'etc/ssh/sshd_config', 'PermitRootLogin no\n')
        write(root / 'COPYRIGHT', 'c')
        self.env = {'T': str(self.t), 'HOME': str(self.t), 'PATH': '%s/bin:/usr/bin:/bin:/usr/sbin:/sbin' % self.t,
                    'HFS_FENCE_TICK': '0.2', 'HFS_FENCE_GUEST_WAIT': '5', 'HFS_FENCE_CUT': '3', 'HFS_FENCE_LATE': '3',
                    'HFS_NFS7_MEM_RETRY': '1', 'HFS_NFS7_MEM_WAIT': '2', 'HFS_NFS7_POLL': '0.2', 'HFS_NFS7_REPL_WAIT': '1',
                    'HFS_FENCE_RETRY': '4', 'HFS_FENCE_SETTLE': '1'}
        self.vm('start', 'rocky')
        (self.t / 'calls').unlink()

    def end(self):
        for p in self.read('all-pids').split():
            try:
                os.kill(int(p), signal.SIGKILL)
            except ProcessLookupError:
                pass
        # A killed driver leaves the call that had begun, in a session of its own; it must
        # not write into the directory while that goes. No error of rmtree is passed over.
        self.assertEqual(left_running.end(self.t), [], 'processes of this test that do not end')
        shutil.rmtree(self.t)

    def settled(self, seconds=30):
        """Waits for what a killed driver left running, but the fake guests; returns what still runs."""
        return left_running.wait(self.t, seconds, self.read('all-pids').split())

    def read(self, name):
        p = self.t / name
        return p.read_text() if p.exists() else ''

    def calls(self):
        return self.read('calls').splitlines()

    def vm(self, *args):
        subprocess.run([str(self.t / 'f3/vm'), *args], env=self.env, check=True)

    def host(self, *args):
        """fence-host.sh through the fake ssh, as the driver calls it."""
        return subprocess.run([str(self.t / 'bin/ssh'), '-q', 'f3', 'doas -n /bin/sh -s -- ' + ' '.join(args)], input=HOST.read_text(),
                              env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=60)

    def drive(self, action, *args):
        return subprocess.run([str(WINDOW), action, '--run', RUN, '--evidence', str(self.t / 'e'), *args],
                              env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=300)

    def ok(self, r, rc=0):
        self.assertEqual(r.returncode, rc, r.stdout)
        return r.stdout

    def pid(self, vm):
        p = self.read('pid-' + vm)
        try:
            return p if p and Path('/proc/%s/stat' % p).read_text().rsplit(')', 1)[1].split()[0] != 'Z' else ''
        except OSError:
            return ''

    def to_window(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        self.ok(self.drive('facts'))
        self.ok(self.drive('install', '--apply'))

    def journal(self, text, ago=0):
        with open(self.t / 'e/journal', 'a') as f:
            f.write('%s %s\n' % (time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime(time.time() - ago)), text))

    def owed(self, guest=False, down=True):
        """As a window leaves it that died, by default with Rocky down."""
        self.to_window()
        with open(self.t / 'e/state', 'a') as f:
            f.write('%d window started\n' % time.time())
        if down:
            self.journal('intent rocky-stopped')
            self.vm('stop', 'rocky')
            self.journal('result rocky-stopped rc=0')
        if guest:
            self.journal('intent guest-started')
            self.vm('start', 'hfs-test0')


class HostScript(Lab):
    def test_facts_pass_and_change_nothing(self):
        before = sorted(str(p) for p in (self.t / 'root').rglob('*'))
        out = self.ok(self.host('facts'))
        self.assertNotIn('BAD', out)
        for want in ('OK pwait -v output', 'OK lockf: a detached child', 'OK slowest vm list', 'OK exit status of the last guest stop: 1'):
            self.assertIn(want, out)
        self.assertEqual(before, sorted(str(p) for p in (self.t / 'root').rglob('*')))
        self.assertEqual(self.calls(), [])

    def test_a_slow_ps_still_sees_pwait(self):
        """On a machine under load the probe's child was gone before ps looked at its pwait."""
        write(self.t / 'args-slow', '2.5')
        out = self.ok(self.host('facts'))
        self.assertRegex(out, r'OK pwait command line: pwait -v [0-9]+\n')
        self.assertIn('OK pwait -v output', out)

    def test_a_lost_connection_leaves_no_pwait_behind(self):
        """`remove` refuses while a pwait -v runs, so the probe's must not outlive the script by a minute (review)."""
        write(self.t / 'args-slow', '40')
        with subprocess.Popen([str(self.t / 'bin/ssh'), '-q', 'f3', 'doas -n /bin/sh -s -- facts'], stdin=subprocess.PIPE,
                              env=self.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as p:
            p.stdin.write(HOST.read_bytes())
            p.stdin.close()
            waiter = self.until(self.pwaits, 20)[0]
            script = int(Path('/proc/%d/stat' % waiter).read_text().rsplit(')', 1)[1].split()[1])
            time.sleep(1.5)  # the script is in its slow look now
            os.kill(script, signal.SIGKILL)
            self.until(lambda: not self.pwaits(), 15)

    def until(self, what, seconds):
        end = time.time() + seconds
        while not (got := what()):
            self.assertLess(time.time(), end, 'not within %d s' % seconds)
            time.sleep(0.1)
        return got

    def pwaits(self):
        """The PIDs of this test's own `pwait -v`: others run beside it."""
        found = []
        for d in Path('/proc').iterdir():
            try:
                if d.name.isdigit() and b'/pwait\0-v\0' in (d / 'cmdline').read_bytes() and str(self.t).encode() in (d / 'environ').read_bytes():
                    found.append(int(d.name))
            except OSError:
                pass
        return found

    def test_each_wrong_fact_is_bad(self):
        lab = self.t / 'root/zroot/bhyve/homelabfs-lab'

        def slow(): write(self.t / 'slow', '1.6')
        def session(): write(self.t / 'extra-ps', '77 vm console hfs-test0')
        def console(): write(self.t / 'extra-ps', '77 vm console rocky')
        def installed(): self.root.mkdir()
        def status(): write(lab / 'hfs-test0/vm-bhyve.log', 'x: bhyve exited with status 0\nx: stopped\n')
        def link(): shutil.move(lab, self.t / 'real'); lab.symlink_to(self.t / 'real')
        def keyfile(): write(self.t / 'root/etc/ssh/sshd_config', 'AuthorizedKeysFile /etc/keys\n')
        def mine(): write(self.t / 'root/etc/ssh/sshd_config', 'Match User other\nMatch User paul\n  AuthorizedKeysFile /etc/keys\n')
        def pattern(): write(self.t / 'root/etc/ssh/sshd_config', 'Match User p*\n  AuthorizedKeysFile /etc/keys\n')
        def names(): write(self.t / 'root/etc/ssh/sshd_config', 'Match User other,paul\n  AuthorizedKeysFile /etc/keys\n')
        def equals(): write(self.t / 'root/etc/ssh/sshd_config', 'Match User other\nMatch=User paul\n  AuthorizedKeysFile /etc/keys\n')
        def quoted(): write(self.t / 'root/etc/ssh/sshd_config', 'Match User other\n"Match" User paul\n  AuthorizedKeysFile /etc/keys\n')
        def second(): write(self.t / 'root/etc/ssh/sshd_config', 'AuthorizedKeysFile .ssh/authorized_keys /etc/keys\n')
        def joined(): write(self.t / 'root/etc/ssh/sshd_config', 'AuthorizedKeysFile=/etc/keys\n')
        for change, want in ((slow, 'BAD slowest vm list'), (session, 'BAD processes name hfs-test0'),
                             (console, 'BAD close these sessions, they name rocky'), (installed, 'exists: an earlier install'),
                             (status, 'BAD exit status of the last guest stop'), (keyfile, 'BAD other AuthorizedKeysFile'),
                             (mine, 'BAD other AuthorizedKeysFile'), (pattern, 'BAD other AuthorizedKeysFile'), (names, 'BAD other AuthorizedKeysFile'),
                             (equals, 'BAD other AuthorizedKeysFile'), (quoted, 'BAD other AuthorizedKeysFile'),
                             (second, 'BAD other AuthorizedKeysFile'), (joined, 'BAD other AuthorizedKeysFile'),
                             (link, 'BAD %s type and owner' % lab)):
            with self.subTest(change.__name__):
                change()
                self.assertIn(want, self.ok(self.host('facts'), 1))
            for f in ('slow', 'extra-ps'):
                (self.t / f).unlink(missing_ok=True)

    def test_keys_of_another_user_do_not_matter(self):
        write(self.t / 'root/etc/ssh/sshd_config', 'AuthorizedKeysFile\t.ssh/authorized_keys\nMatch User f3sctl\n    AuthorizedKeysFile /etc/ssh/authorized_keys.d/f3sctl\n')
        self.assertIn('OK other AuthorizedKeysFile', self.ok(self.host('facts')))

    def test_the_filter_is_no_session(self):
        """f3, 2026-12-23: ps showed the grep that filters its own output."""
        write(self.t / 'ps-late', '1')
        self.assertIn('OK only bhyve and vm-bhyve name rocky', self.ok(self.host('before-stop')))

    def test_down_needs_state_context_and_processes(self):
        self.assertIn('BAD vmm context rocky', self.ok(self.host('rocky-down'), 1))
        self.vm('stop', 'rocky')
        self.ok(self.host('rocky-down'))
        for extra in ('9 4: hfs-zq3-r40 (4)', '9 /bin/sh /usr/local/sbin/vm _run rocky '):
            write(self.t / 'extra-ps', extra)
            self.assertIn('BAD', self.ok(self.host('rocky-down'), 1))

    def test_install_and_remove_restore_f3(self):
        keys = self.keys.read_bytes()
        sha = self.read('helper-sha')
        self.assertIn('+ mkdir', self.ok(self.host('install-dirs', RUN)))
        self.assertFalse(self.root.exists())
        self.ok(self.host('install-dirs', RUN, 'apply'))
        self.assertIn('REFUSED', self.ok(self.host('install-dirs', RUN, 'apply'), 2))
        shutil.copy(HELPER, self.root / 'bin/hfs-fence-host.new')
        self.assertIn('differs', self.ok(self.host('install-finish', RUN, '0' * 64, KEY, 'apply'), 2))
        self.assertEqual(self.keys.read_bytes(), keys)
        self.ok(self.host('install-finish', RUN, sha, KEY, 'apply'))
        # The exact line of Fence-exercise.md, with this run's key.
        book = next(l.strip() for l in (REPO / 'docs/lab/Fence-exercise.md').read_text().splitlines() if 'restrict,command' in l)
        self.assertEqual(self.keys.read_text().splitlines()[1], book.replace('PUBLIC-KEY s15', '%s s15-%s' % (KEY, RUN)))
        self.assertEqual((self.root / 'bin/hfs-fence-host').stat().st_mode & 0o777, 0o500)
        self.assertEqual(self.keys.stat().st_mode & 0o777, 0o600)
        launch = self.root / 'launch' / ('a' * 32)
        for f in ('identity', 'exit', 'stop.%s.1' % ('b' * 64)):
            write(launch / f, 'x\n')
        self.assertIn('key-off first', self.ok(self.host('remove', RUN, 'apply'), 2))
        self.assertIn('byte-identical', self.ok(self.host('key-off', RUN, KEY, 'apply')))
        self.assertEqual(self.keys.read_bytes(), keys)
        self.ok(self.host('remove', RUN))
        self.assertTrue(launch.exists())
        self.ok(self.host('remove', RUN, 'apply'))
        self.assertFalse(self.root.exists())

    def test_remove_never_takes_what_it_did_not_make(self):
        self.ok(self.host('install-dirs', RUN, 'apply'))
        for name, why in (('ops', 'broker store'), ('launch/notes', 'did not make')):
            write(self.root / name / 'f', 'x')
            self.assertIn(why, self.ok(self.host('remove', RUN, 'apply'), 2))
            shutil.rmtree(self.root / name)
        self.assertIn('not installed by', self.ok(self.host('remove', 'fence-20261224-r2', 'apply'), 2))
        self.assertTrue(self.root.exists())

    def test_signals_go_to_the_exact_guest_only(self):
        self.vm('start', 'hfs-test0')
        pid, start = self.ok(self.host('guest')).split()
        for args in ((pid, 'Thu_Dec_24_09:00:00_2026'), (self.pid('rocky'), start), ('1', start)):
            self.assertIn('REFUSED', self.ok(self.host('suspend', *args, 'apply'), 2))
        self.assertIn('+ kill', self.ok(self.host('suspend', pid, start)))
        self.assertIn('OK suspended', self.ok(self.host('suspend', pid, start, 'apply')))
        self.assertIn('OK continued', self.ok(self.host('resume', pid, start, 'apply')))
        self.assertIn('0 waiters', self.ok(self.host('drop-waiter', pid, 'apply'), 2))

    def test_bad_arguments_are_refused(self):
        for args in ((), ('stop',), ('facts', 'x'), ('remove', RUN, 'aply'), ('remove', 'x'), ('install-finish', RUN, 'x', KEY, 'apply')):
            self.ok(self.host(*args), 2)


class Window(Lab):
    def test_whole_run(self):
        self.to_window()
        rocky = self.pid('rocky')
        out = self.ok(self.drive('window', '--apply'))
        for case in ('clean-stop', 'changed-launch', 'lost-supervisor', 'hung-guest', 'lost-connection'):
            self.assertIn('PASS case ' + case, out)
        self.assertIn('PASS Rocky is healthy', out)
        calls = self.calls()
        self.assertEqual((calls[0], calls[-1]), ('stop rocky', 'start rocky'))
        self.assertEqual(calls.count('start hfs-test0'), 4)
        self.assertNotIn(self.pid('rocky'), ('', rocky))
        self.assertEqual(self.pid('hfs-test0'), '')
        self.assertNotIn('restrict', self.keys.read_text())
        self.ok(self.drive('uninstall', '--apply'))
        self.assertFalse(self.root.exists())
        self.assertFalse((self.t / ('hfs-' + RUN) / 'key').exists())
        self.assertNotRegex(self.read('ssh'), r' f2( |$)')
        self.assertNotRegex(self.read('calls'), 'poweroff|destroy|reset')

    def test_dry_runs_change_nothing(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        self.ok(self.drive('facts'))
        keys, rocky = self.keys.read_bytes(), self.pid('rocky')
        for action in ('install', 'window', 'finish', 'uninstall'):
            self.assertIn('+ ', self.ok(self.drive(action), 3))
        self.assertEqual(self.calls(), [])
        self.assertEqual((self.keys.read_bytes(), self.pid('rocky'), self.root.exists()), (keys, rocky, False))

    def test_install_needs_facts_and_stops_on_a_bad_one(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        self.assertIn('needs facts', self.ok(self.drive('install', '--apply'), 2))
        write(self.t / 'who', 'paul pts/0\n')
        self.assertIn('FAIL Rocky could be stopped', self.ok(self.drive('facts'), 1))
        self.assertIn('needs facts', self.ok(self.drive('install', '--apply'), 2))

    def test_changed_tool_is_refused(self):
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        with open(self.t / ('hfs-' + RUN) / 'hfs-fence', 'a') as f:
            f.write('#')
        self.assertIn('differs from the reviewed fill', self.ok(self.drive('facts'), 2))

    def test_rocky_that_does_not_stop_cancels(self):
        self.to_window()
        write(self.t / 'rocky-hangs', '1')
        # vms.sh waits 60 times 2 s; the fake f3 waits 60 times nothing.
        write(self.t / 'f3/sleep', '#!/bin/sh\nexec /usr/bin/sleep 0.01\n')
        rocky = self.pid('rocky')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('CANCELLED', out)
        self.assertEqual(self.calls(), ['stop rocky'])
        self.assertIn('STOP: Rocky is not healthy', out)
        self.assertEqual(self.pid('rocky'), rocky)
        self.assertNotIn('restrict', self.keys.read_text())
        # It stops late: finish starts it again.
        os.kill(int(rocky), signal.SIGTERM)
        (self.t / 'rocky-stopping').unlink()
        self.assertIn('PASS Rocky is healthy', self.ok(self.drive('finish', '--apply')))
        self.assertEqual(self.calls(), ['stop rocky', 'start rocky'])

    def test_a_false_stopped_ends_the_window_with_rocky_back(self):
        self.to_window()
        write(self.t / 'defect', 'false-stopped')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('FAIL case lost-supervisor', out)
        self.assertNotIn('case hung-guest', out)
        self.assertIn('PASS Rocky is healthy', out)
        self.assertIn('did not pass', self.ok(self.drive('uninstall', '--apply'), 1))
        self.assertTrue(self.root.exists())
        self.ok(self.drive('uninstall', '--reviewed', '--apply'))

    def test_rocky_never_starts_beside_a_guest(self):
        self.owed(guest=True)
        os.kill(int(self.pid('hfs-test0')), signal.SIGSTOP)
        write(self.t / 'f3/sleep', '#!/bin/sh\nexec /usr/bin/sleep 0.01\n')
        self.assertIn('nothing is forced', self.ok(self.drive('finish', '--apply'), 1))
        self.assertNotIn('start rocky', self.calls())
        os.kill(int(self.pid('hfs-test0')), signal.SIGCONT)
        self.assertIn('PASS Rocky is healthy', self.ok(self.drive('finish', '--apply')))

    def test_finish_continues_a_suspended_guest(self):
        self.owed(guest=True)
        pid, start = self.ok(self.host('guest')).split()
        self.ok(self.host('suspend', pid, start, 'apply'))
        write(self.t / 'e/suspended', '%s %s\n' % (pid, start))
        self.ok(self.drive('finish', '--apply'))
        self.assertEqual((self.pid('hfs-test0'), (self.t / 'e/suspended').exists()), ('', False))
        self.assertTrue(self.pid('rocky'))

    def test_unhealthy_rocky_is_a_stop(self):
        self.owed(down=False)
        write(self.t / 'rocky-look', LOOK + 'failed sshd.service\n')
        self.assertIn('new failed unit sshd.service', self.ok(self.drive('finish', '--apply'), 1))
        write(self.t / 'rocky-look', LOOK)
        write(self.t / 'lan-bad', '1')
        self.ok(self.drive('finish', '--apply'), 1)

    def test_replication_error_is_a_stop(self):
        self.owed(down=False)
        write(self.t / 'zrepl', 'Job: f3_to_f2_freebsd\n  Status: Error\n')
        self.assertIn('replication is not done', self.ok(self.drive('finish', '--apply'), 1))

    NO_TARGET = ('Job: f3_to_f2_freebsd\nReplication:\n   Status: planning-error\n   Problem: connect: no route to host\n'
                 'Pruning Sender:\n   ...\nPruning Receiver:\n   ...\nSnapshotting:\n   Status: Waiting\n')

    def test_a_target_that_is_out_stops_facts_until_it_is_stated(self):
        write(self.t / 'zrepl', self.NO_TARGET)
        self.ok(self.drive('plan', '--bin', str(self.t / 'hfs-fence')))
        self.assertIn('FAIL replication done, no error', self.ok(self.drive('facts'), 1))
        for args in (['--no-target'], ['--no-target', '--run'], ['--no-target', 'REASON'], ['--no-target', 'a\nb']):
            self.ok(self.drive('facts', *args), 2)
        self.assertFalse((self.t / 'e/no-target.txt').exists())
        out = self.ok(self.drive('facts', '--no-target', 'the other host is broken'))
        self.assertIn('STATED: zrepl has no target (the other host is broken)', out)
        self.assertIn('PASS replication has no target, as stated', out)
        self.assertRegex(self.read('e/no-target.txt'), r'^\S+Z stated the other host is broken$')
        # Each facts says it anew, and no other action takes it.
        self.assertIn('belongs to facts', self.ok(self.drive('finish', '--no-target', 'x', '--apply'), 2))
        self.assertIn('FAIL replication done, no error', self.ok(self.drive('facts'), 1))
        self.assertRegex(self.read('e/no-target.txt'), r'Z withdrawn$')
        # A line that a full disk cut off does not outlive the next facts.
        write(self.t / 'e/no-target.txt', '2027-01-01T00:00:00Z stated the oth')
        self.assertIn('FAIL replication done, no error', self.ok(self.drive('facts'), 1))
        self.assertRegex(self.read('e/no-target.txt'), r'stated the oth\n\S+Z withdrawn$')
        self.assertRegex(self.read('e/state'), r'facts started\n\d+ facts failed$')

    def test_finish_goes_by_what_facts_was_told(self):
        self.owed(down=False)
        write(self.t / 'zrepl', self.NO_TARGET)
        self.assertIn('replication is not done', self.ok(self.drive('finish', '--apply'), 1))
        write(self.t / 'e/no-target.txt', '2027-01-01T00:00:00Z stated the other host is broken\n')
        self.assertIn('RESULT PASS finish', self.ok(self.drive('finish', '--apply')))
        self.assertIn('NOTE job f3_to_f2_freebsd has no target', self.read('e/finish/replication.txt'))

    def test_interrupt_during_a_case_brings_rocky_back(self):
        self.to_window()
        write(self.t / 'budget', '20')
        p = subprocess.Popen([str(WINDOW), 'window', '--run', RUN, '--evidence', str(self.t / 'e'), '--apply'], env=self.env,
                             text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        while not (self.t / 'e/suspended').exists():
            self.assertIsNone(p.poll())
        p.send_signal(signal.SIGTERM)
        out = p.communicate(timeout=120)[0]
        self.assertIn('interrupted', out)
        self.assertIn('PASS Rocky is healthy', out)
        self.assertEqual((p.returncode, self.pid('hfs-test0')), (1, ''))


class Sources(unittest.TestCase):
    def test_lockf_exec_keeps_the_home_inside_the_fixture(self):
        with tempfile.TemporaryDirectory() as root:
            fixture = Path(root, 'fixture')
            write(fixture / 'lockf', F3)
            run = subprocess.run([str(fixture / 'lockf'), '-k', '-t', '3', str(fixture / 'lock'),
                                  '/bin/sh', '-c', 'echo "$HOME"'],
                                 env=dict(os.environ, T=str(fixture), TMPDIR=root),
                                 text=True, capture_output=True, check=True, timeout=10)
            self.assertTrue(Path(run.stdout.strip()).parent.samefile(fixture))
            self.assertEqual(list(Path(root).glob('nfs7-home-*')), [])

    def test_fake_messages_are_the_real_ones(self):
        go = ''.join((REPO / 'internal/fencebroker/sshexec' / f).read_text() for f in ('cli.go', 'enrol.go', 'exercise.go', 'client.go'))
        for text in ('matches its enrolment', 'changed since enrolment', '%q is not enrolled', '"%s is %q, need %q"', 'sshexec: target refused',
                     'json:"step"', 'json:"error,omitempty"', 'Step: "observe"', 'Step: "arm"', 'json:"outcome"', 'json:"attempts"',
                     'json:"fence_proof"', '"journal.jsonl"', '"result.json"'):
            self.assertIn(text, go)

    def test_no_vm_name_is_a_remote_word(self):
        """A word `rocky` or `hfs-test0` in f3's process table would make the helper refuse or answer UNKNOWN."""
        for call in re.findall(r'^\s*(?:.*\b)?host(?:_do)? ([a-z].*)$', WINDOW.read_text(), re.M):
            self.assertNotRegex(call, r'^(\S+ )*(rocky|hfs-test0)( |$)')

    def test_nothing_forces(self):
        for script in (HOST, WINDOW):
            code = '\n'.join(l for l in script.read_text().splitlines() if not l.lstrip().startswith('#'))
            code = re.sub(r'kill -KILL "\$(TAIL|FENCE_PID)"', '', code)  # the driver's own two children
            self.assertNotRegex(code, r'poweroff|vm destroy|bhyvectl|(?<!p)kill -(9|KILL)|--force|rm -r')


if __name__ == '__main__':
    unittest.main()
