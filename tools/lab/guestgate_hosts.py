#!/usr/bin/env python3
"""f3 and Rocky for the tests of guestgate.sh (task tb5). Test code only: it is
the `ssh` that test_guestgate_runner.py puts on PATH; no host is reached.

What the review of tb5 found was hidden by fakes that answered in place of the
faulty part. So as much as possible is real here:

- f3's command lines go through its real login shell, tcsh (F3_SHELL). Without a
  tcsh only `doas -n /bin/sh -s|-c ...` is accepted: words that both shells
  read alike.
- The marker of a pin, `pin --set|--clear`, a `stop` of a volume that is gone:
  the script that the driver sent runs, below $T/f3.
- `pin-check`, `nm`, `nm-record`, `left`, the audit actions and `pods-rm`: the same,
  below $T/rocky. `nm` starts internal/nodemount's real Manager on its own test
  rig (TestGuestgateTool); audit, podman, nmcli and nft have small stand-ins.

Daemon, workloads and mounts a and b are played from guestgate_fixtures.py. The
state is one file per value in $T; a test writes them as well:
faults ("WORD COUNT fail|hang|no"; no is an answer: the tool says FAIL; start-again is the start after a kill), busy, nm-busy, lost, slow, silent, rss, mounts, unread,
alive, pod-busy, f3.txt, exit (the daemon's status at a clean stop), jail-stays,
df (KiB free on f3), no-switch, image.json (podman's inspect; absent: no image). up
set to 0 is a daemon that ended by itself: meant is the last lifetime that a tool ended.
"""
import hashlib
import json
import os
import re
import subprocess
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402

T = Path(os.environ.get('T', '/nonexistent'))
F3, ROCKY = T / 'f3', T / 'rocky'
RUNDIR = 'var/tmp/hfs-nfs7-' + fx.RUN

AUSEARCH = r'''#!/usr/bin/env python3
# As ausearch 3.1.2: without --input-logs, and with a stdin that is no terminal, it
# reads events from stdin and not the log.
import os, re, sys, time
a = sys.argv[1:]
kind, i = a[a.index('-m') + 1], a.index('-ts')
since = time.mktime(time.strptime(a[i + 1] + ' ' + a[i + 2], '%m/%d/%y %H:%M:%S'))
if '--input-logs' in a:
    text = open(os.environ['T'] + '/audit.log').read()
else:
    text = '' if os.isatty(0) else sys.stdin.read()
hits = [l for l in text.splitlines() if l.startswith('type=%s ' % kind) and float(re.search(r'audit\((\d+)', l)[1]) >= since]
if not hits:
    sys.exit(print('<no matches>', file=sys.stderr) or 1)
print('\n'.join('----\n' + l for l in hits))
'''
AUDITCTL = r'''#!/bin/sh
[ "$1" = -m ] || exit 1
[ ! -e "$T/no-audit" ] || exit 0 # the record is lost
echo "type=USER msg=audit($(date +%s).123:7): pid=1 uid=0 auid=0 ses=1 msg='$2 exe=\"/usr/sbin/auditctl\" hostname=? addr=? terminal=? res=success'" >>"$T/audit.log"
'''
PODMAN = r'''#!/bin/sh
echo "podman $*" >>"$T/podman.log"
for name; do :; done # the last argument
case "$1 $2" in
'image exists') [ -e "$T/image.json" ] ;;
'image inspect') cat "$T/image.json" ;;
'pod exists') grep -q "^$name " "$T/pods" 2>/dev/null ;;
'pod inspect') sed -n "s/^$name //p" "$T/pods" ;;
'pod rm')
	[ ! -e "$T/pod-busy" ] || { echo "Error: pod $name has containers that are running" >&2; exit 125; }
	grep -v "^$name " "$T/pods" >"$T/pods.new"
	mv "$T/pods.new" "$T/pods"
	;;
*) exit 125 ;;
esac
'''

# What cleanup must take away: one state file each.
JLS = r'''#!/bin/sh
case $1 in
name) [ ! -e "$T/jail" ] || echo hfsnfs7 ;;
-j) [ -e "$T/jail" ] || { echo "jls: jail not found" >&2; exit 1; } ;;
*) exit 64 ;;
esac
'''
NMCLI = r'''#!/bin/sh
echo enp0s5
[ ! -e "$T/net" ] || echo hfsnfs
'''
NFT = r'''#!/bin/sh
[ "$1 $2" = 'list tables' ] || exit 1
echo "table inet firewalld"
[ ! -e "$T/net" ] || echo "table inet hfsnfs7"
'''


def install(t, rig=None):
    """The commands and directories of both hosts below T. RIG is nodemount's
    compiled test binary, or None if the test needs no G8."""
    t = Path(t)
    me = 'exec python3 -B "%s" "$0" "$@"\n' % Path(__file__).resolve()
    files = {'bin/ssh': '#!/bin/sh\n' + me, 'bin/sleep': '#!/bin/sh\nexec /bin/sleep 0.05\n', 'f3bin/doas': '#!/bin/sh\n' + me,
             'f3bin/ifconfig': '#!/bin/sh\n[ ! -e "$T/no-switch" ]\n', 'f3bin/jls': JLS, 'rockybin/nmcli': NMCLI, 'rockybin/nft': NFT,
             'f3bin/df': '#!/bin/sh\necho "Filesystem 1K-blocks Used Avail Capacity Mounted"\necho "zroot/tmp 99999999 1 $(cat "$T/df" 2>/dev/null || echo 99999998) 0% /var/tmp"\n',
             'rockybin/ausearch': AUSEARCH, 'rockybin/auditctl': AUDITCTL, 'rockybin/podman': PODMAN,
             'rocky/%s/bin/guestgate-mount' % RUNDIR: '#!/bin/sh\nexport NODEMOUNT_GUESTGATE="$T/guest.json"\n[ ! -e "$T/nm-busy" ] || export NODEMOUNT_GUESTGATE_BUSY=1\n'
             'exec "%s" -test.run "^TestGuestgateTool\\$" -- "$@"\n' % (rig or 'false')}
    for name, text in files.items():
        p = t / name
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)
        p.chmod(0o755)
    (t / 'f3/var/tmp').mkdir(parents=True)
    (t / 'rocky/proc/1/task').mkdir(parents=True)
    (t / 'audit.log').write_text('')
    (t / 'pods').write_text('')
    # As podman writes it: a field without a value is left out.
    (t / 'image.json').write_text(json.dumps([{'Id': fx.VALUES['G7_IMAGE'], 'Architecture': 'amd64', 'Os': 'linux', 'User': '', 'Config': {'Cmd': ['/bin/bash']}}]))


def get(name, default=''):
    p = T / name
    return p.read_text() if p.exists() else default


def put(name, value):
    (T / name).write_text(str(value))


def out(text, rc=0):
    sys.stdout.write(text if text.endswith('\n') or not text else text + '\n')
    sys.stdout.flush()
    sys.exit(rc)


def login_shell(command):
    """sshd on f3: the command line is read by the user's tcsh."""
    env = dict(os.environ, PATH='%s:%s' % (T / 'f3bin', os.environ['PATH']))
    tcsh = os.environ.get('F3_SHELL')
    if tcsh:
        os.execve(tcsh, [tcsh, '-f', '-c', command], env)
    if not re.match(r'doas -n /bin/sh -[sc]( |$)', command):
        sys.exit(print('f3 has tcsh, not sh: %s' % command, file=sys.stderr) or 1)
    os.execve('/bin/sh', ['sh', '-c', command], env)


def real(shell, text, words, root, bin_dir):
    """The script as it was sent, with its ROOT below T."""
    if words:
        text = text.replace('\nROOT=\n', '\nROOT=%s\n' % root, 1)
        assert 'ROOT=%s' % root in text
    else:
        text = text.replace('/var/tmp', '%s/var/tmp' % root)
    p = subprocess.run([shell, '-s', '--', *words], input=text, text=True, capture_output=True,
                       env=dict(os.environ, PATH='%s:%s' % (T / bin_dir, os.environ['PATH'])))
    sys.stderr.write(p.stderr)
    out(p.stdout, p.returncode)


def fault(word):
    """A fault of the test: COUNT calls of that action fail or hang."""
    faults = [l.split() for l in get('faults').splitlines()]
    for f in faults:
        if f[0] == word and int(f[1]) > 0:
            f[1] = str(int(f[1]) - 1)
            put('faults', '\n'.join(' '.join(x) for x in faults))
            if f[2] == 'hang':
                time.sleep(600)
            if f[2] == 'no':
                sys.exit(print('FAIL %s (made up)' % word, file=sys.stderr) or 1)
            sys.exit(255)


def parsed(shell, data):
    """bash -n or sh -n of everything that is sent, once."""
    seen = T / ('parsed-' + hashlib.sha256(data).hexdigest())
    if not seen.exists():
        p = subprocess.run([shell, '-n'], input=data, capture_output=True)
        if p.returncode:
            (T / 'bad-script').write_bytes(p.stderr)
        seen.touch()


def files_of(vol):
    g, _, case = vol.partition('-')
    case = re.sub(r'-\d\d$', '', case)
    return (g.upper(), case), fx.files_of(g.upper(), case) if g else {}


def option(words, name):
    return words[words.index(name) + 1] if name in words else ''


def play_f3(words, text):
    action, name, life = words[0], option(words, '--name'), int(get('life', '0'))
    vol, marker = F3 / RUNDIR / name, F3 / 'var/tmp/hfs-nfs7-PINNED'
    if name:
        put('volume', name)
    held = marker.exists() or option(words, '--pin') == 'held'
    # As guestgate-f3.sh: before every stop and hung, and once found it is said again.
    if action in ('stop', 'hung', 'kill9') and '--apply' in words and get('up') == '0' and life and get('meant') != str(life):
        put('meant', life)
        put('found', '%s ENDED BY ITSELF life=%d status=2 ready=yes' % (name, life))
    found = get('found').partition(' ')
    said = found[2] + '\n' if found[0] == name else ''
    if action == 'pin' or action == 'stop' and not vol.exists():
        real('/bin/sh', text, words, F3, 'f3bin')
    if '--apply' not in words and action not in ('status', 'logs'):
        out('+ ' + action)
    if action == 'apply':  # nfs7-jail.sh
        put('jail', '1')
    if action == 'rollback' and not get('jail-stays'):
        (T / 'jail').unlink(missing_ok=True)
    if action in ('volume-init', 'init-small'):
        vol.mkdir(parents=True)
    if action == 'mark':
        (vol / ('PASSED' if '--passed' in words else 'FAILED')).touch()
    if action == 'cleanup':
        if held:
            out('REFUSED cleanup: pin holds', 3)
        if vol.exists():
            if not (vol / 'PASSED').exists() or (vol / 'FAILED').exists() or get('up') == '1':
                out('REFUSED not a passed volume, or a lifetime runs', 2)
            for p in vol.iterdir():
                p.unlink()
            vol.rmdir()
    if action == 'status':
        up = get('up') == '1'
        out('LIFETIME life-%d MODE %s\nALIVE %s PID 7\nRSS %s\nSWAP 0\nNFSSTATUS {"calls": %d, "jukebox_replies": 0, "dropped_replies": 0}' % (
            life, get('mode', 'run'), 'yes' if up else 'no', get('rss', '300000'), int(time.time() * 10) if not get('silent') else 5))
    if action == 'start':
        if get('up') == '1':
            out('REFUSED a lifetime still runs', 2)
        put('life', life + 1)
        put('up', '1')
        put('mode', 'run')
        put('found', '')
        out(fx.READY.replace('67108864', '16777216') if name.startswith('g4-journal') else fx.READY)
    if action == 'stop':
        after = {'--restart', '--g8', '--then-refuse-all'} & set(words)
        if held and not after:
            out('REFUSED pin holds', 2)
        if get('up') != '1':
            out(said + 'no live lifetime')
        put('up', '0')
        put('meant', life)
        if get('mode') == 'refuse-all':
            out(said)  # nfs7-serve.sh gives no status for that one
        code = get('exit', '0')
        line = said + 'exit status %s\n' % code
        if '--restart' in words:  # a new lifetime starts also after a bad end
            put('life', life + 1)
            put('up', '1')
            line += fx.READY
        out(line, int(code != '0'))
    if action == 'logs':
        out('== life-1/server.err 0 bytes\n\nLOGS END')
    if action == 'kill9':
        if get('up') != '1':
            out(said + 'REFUSED no live nfs-serve', 2)
        put('up', '0')
        put('meant', life)
        out('KILLED pid=4711 life=%d status=137' % life)
    if action == 'fail':
        put('failed', '1')
    if action == 'hung':
        put('up', '1')
        put('mode', 'refuse-all')
    out('')


def clocks():
    return len(get('clocks').splitlines())


def at_now(line):
    """The time stamps of a fixture become the present."""
    now = time.time()
    line = re.sub(r'^AT (\d+) .*', lambda m: 'AT %s %.3f %.3f' % (m[1], now, now), line)
    return re.sub(r'"error_at": [0-9.]+', '"error_at": %.3f' % now, line)


def play_workload(action, words, extra, life):
    (gate, case), files = files_of(get('volume'))
    if action == 'workload-root':
        extra = extra[1:] if extra[0].startswith('g8-') else extra
    wl = 'pods' if action == 'pods' else extra[0]
    file = {'acks-check': 'check', 'names-check': 'fresh', 'fill-check': 'check', 'sqlite-paced': 'sqlite', 'sqlite-check': 'check'}.get(wl, wl)
    if wl == 'root-id':
        out('RESULT ' + json.dumps({'workload': 'root-id', 'ok': True, 'operations': 0, 'inode': 77}))
    put('workload', file)
    lines = files[file + '.out'].splitlines(True)
    if get('lost') and file == 'check':
        lines = [l for l in lines if 'HAVE sync 0 ' not in l]
        lines[-1] = lines[-1].replace('"records": 60', '"records": 59')
    planned = ev.PLANNED.get((gate, case)) and file in ('acks', 'sqlite')
    # With the authority gone nothing more is acknowledged; else half comes later.
    pause = len(lines) - (1 if gate == 'G10' else len(lines) // 3)
    for n, line in enumerate(lines):
        if planned and n == pause:
            sys.stdout.flush()
            first, acted = clocks(), 0
            for _ in range(400):
                if not acted and (get('life') != str(life) or get('failed') or get('up') == '0'):
                    acted = time.time()
                # The driver looks at Rocky's clock before and after its action.
                if clocks() >= first + 1 and acted and get('clocks').splitlines()[-1] > '%.3f' % acted or acted and time.time() - acted > 3:
                    break
                time.sleep(0.02)
        if get('slow'):
            sys.stdout.flush()
            time.sleep(0.2)
        sys.stdout.write(at_now(line))
    (T / 'failed').unlink(missing_ok=True)
    out('')


def mountinfo(mounts):
    """Rocky's /proc/1/mountinfo: mounts a and b, and what nodemount made."""
    p = ROCKY / 'proc/1/mountinfo'
    if get('unread'):
        p.unlink(missing_ok=True)
        p.mkdir(exist_ok=True)
        return
    if p.is_dir():
        p.rmdir()
    points = ['/%s/mnt-%s' % (RUNDIR, m) for m in sorted(mounts)]
    points += [e['Target'] for e in json.loads(get('guest.json', '{}')).get('Table') or []]
    p.write_text(''.join('99 1 0:52 / %s rw - nfs 172.31.254.1:/ rw,hard\n' % x for x in points))


def holder(there):
    """The holder of the private namespace, as nfs7-client.sh looks for it."""
    pid = ROCKY / RUNDIR / 'holder.pid'
    if not there:
        pid.unlink(missing_ok=True)
        return
    for who, ns in (('4242', 'mnt:[1]'), ('self', 'mnt:[2]')):
        d = ROCKY / 'proc' / who
        (d / 'ns').mkdir(parents=True)
        (d / 'task').mkdir()
        (d / 'ns/mnt').symlink_to(ns)
        (d / 'mountinfo').write_text('')
        (d / 'cmdline').write_text('systemd-inhibit\0--who=hfs-nfs7\0')
    pid.write_text('4242')


def play_rocky(words, text):
    action, extra, life = words[0], words[words.index('--') + 1:] if '--' in words else [], int(get('life', '0'))
    mounts = set(get('mounts').split())
    mnt = option(words, '--mnt')
    if action in ('pin-check', 'nm', 'nm-record', 'audit-mark', 'avc', 'pods-rm', 'left', 'image'):
        mountinfo(mounts)
        real('bash', text, words, ROCKY, 'rockybin')
    if '--apply' not in words and action not in ('mountstats', 'facts', 'kernlog'):
        out('+ ' + action)
    if action == 'prep-net':
        put('net', '1')
    if action == 'rollback':
        (T / 'net').unlink(missing_ok=True)
    if action == 'ns-up':
        holder(True)
    if action == 'ns-down':
        holder(False)
    if action in ('mount', 'mount-context'):
        put('mounts', ' '.join(mounts | {mnt}))
        out(fx.MOUNTED)
    if action == 'umount':
        if mnt not in mounts:
            out('not mounted')
        if get('busy'):
            out('FAIL umount /x: still mounted', 3)
        put('mounts', ' '.join(mounts - {mnt}))
        out('PASS umount /var/tmp/x/mnt-%s (first try)' % mnt)
    if action in ('workload', 'workload-root', 'pods'):
        play_workload(action, words, extra, life)
    if action == 'mountstats':
        out(files_of(get('volume'))[1].get(get('workload') + '.mountstats', fx.mountstats()))
    if action == 'facts':
        out(json.dumps(fx.FACTS))
    if action == 'kernlog':
        out('KERNLOG BEGIN\nKERNLOG END rc=0')
    if action == 'superblock':
        out('NFSFS ALIVE after 60 s', 3) if get('alive') else out('NFSFS GONE after 1 s')
    if action == 'below':
        out(next((l for l in files_of(get('volume'))[1]['below.txt'].splitlines() if l.startswith('BELOW ' + extra[0])), ''))
    out('')


def main():
    role, args = Path(sys.argv[1]).name, sys.argv[2:]
    if role == 'ssh' and 'root@rocky.lan' not in args:
        login_shell(args[-1])
    host = 'rocky' if role == 'ssh' else 'f3'
    command = args[-1] if role == 'ssh' else ' '.join(args[1:])
    data = sys.stdin.buffer.read() if not os.isatty(0) else b''
    m = re.search(r'(?:bash|/bin/sh) -s(?: -- (.*))?$', command)
    words = (m[1] or '').split() if m else []
    snapshot = b'== vm list' in data
    word = words[0] if words else 'SNAPSHOT' if snapshot else 'SCRIPT' if m else command.split()[0]
    with open(T / 'calls', 'a') as f:
        f.write('%s %s\n' % (host, ' '.join(words) if words else word if m else command))
    if m and data:
        parsed('bash' if host == 'rocky' else 'sh', data)
    fault(word)
    if word == 'start' and int(get('life', '0')) > 0:
        fault('start-again')  # the one after a kill
    if words:
        (play_rocky if host == 'rocky' else play_f3)(words, data.decode())
    if snapshot:
        daemon = '== daemons\n4711 homelabfs nfs-serve --config /var/tmp/hfs-nfs7-x/config.json' if get('up') == '1' else '== daemons'
        out(get('f3.txt').replace('== daemons', daemon))
    if m:  # the marker, or what `check` reads
        real('/bin/sh', data.decode(), [], F3, 'f3bin')
    if command.startswith('date'):
        text = subprocess.run(['sh', '-c', command], capture_output=True, text=True).stdout
        if '%3N' in command:
            with open(T / 'clocks', 'a') as f:
                f.write(text)
        out(text)
    out('')


if __name__ == '__main__':
    main()
