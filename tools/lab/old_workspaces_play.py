#!/usr/bin/env python3
"""old_workspaces_play.py: the two VMs of test_old_workspaces_pair.py (task fl5, D6), played.

    old_workspaces_play.py T freebsd|rocky COMMAND   the prefix that the driver gets
    main([T, 'tool', NAME, ARGS...])                 a command of FreeBSD, called by a file in T/fbin

It runs the real scripts in this machine's sh and python3, below T. Everything of FreeBSD that
they call is played: zfs, jail, ps, daemon and so on, and the supervisor with its daemon. No
process, dataset, mount or port is real, and root is not needed. T/world.json is all that the
played machine knows.

Time is played too. Only sleep moves the clock, and never past the next thing that happens, so
no result depends on how fast this machine is. Rocky and the laptop have that same clock. In the step
"writes" both VMs run at once: each command changes the world under a lock, FreeBSD's sleep waits until Rocky has
written enough, and Rocky then writes once for each step of the clock. The commands that the script calls most only print
a file of T/now, which the world writes each time it is saved. PIDs are over 99999, as on machines that are long up.

world["fault"] is what goes wrong; see FAULTS. The states, log lines and nfs-status have the
form that the real programs gave on 2026-12-25 (Linux, tmpfs). What only the real FreeBSD
can show is in docs/lab/Old-workspaces-pair.md, "What only the run can show".
"""
import fcntl
import hashlib
import json
import os
import shutil
import subprocess
import sys
import time
import uuid
from pathlib import Path

FAULTS = {
    'slow-start': 'the start of clean-2 takes longer than the limit',
    'slow-stop': 'the stop of clean-2 takes longer than the limit',
    'no-start': 'the daemon of clean-2 does not come up: the supervisor refuses',
    'silent': 'the daemon of clean-2 never says that it serves',
    'lost': 'after the kill an acknowledged file is gone',
    'changed': 'after the kill an acknowledged file has other bytes',
    'keeps-old': 'clean-1 removes nothing',
    'drops-evidence': 'the start after the kill removes the killed workspace',
    'foreign-pid': 'the PID that the supervisor names is no child of it',
    'no-stage': 'the guest gets no stage',
    'umount': "Rocky's umount fails",
    'never-full': 'the volume never gets full',
    'serves-under-snapshot': 'the second start under the snapshot serves',
    'late-look': 'the VM stalls while the daemon of clean-2 starts: the script sees the launch late',
    'no-return': 'the space of what clean-2 removed does not come back before the next step',
    'slow-second-kill': 'the start after two kills takes longer than the limit: measured, no FAIL',
    'minute-second-kill': 'the start after two kills takes more than a minute, and the supervisor says so',
    'cut-removal': 'after two kills the removal is cut by its time, gives room all the same, and ends beside the daemon',
    'late-space': 'the space of the older evidence comes too late, so the start after two kills is refused, and the next one serves',
    'lost-write': 'a write that was acknowledged before the kill under writes is gone',
    'stray-write': 'after the kill under writes there is a file with a name like those of the writes, which none of them made',
    'writes-stop':'Rocky writes nothing any more, long before the kill',
    'marker-refused': 'the daemon of clean-3 warns that its marker could not be written',
}
RESERVE, QUOTA, CAPACITY = 115355231, 268435456, 14 << 20
VOLUME = 'a60f48c1-eb22-4461-a0b9-b2b9865c29e6'
WHO = {'listen': '10.99.0.1:32049', 'client': '10.99.0.2', 'volume_id': VOLUME}
FIRST = 150  # writes of Rocky before the clock goes on
# What the script on Rocky sees instead of a full volume. ENOSPC comes at the volume's CAPACITY, EIO once nothing serves.
ROCKY = '''import errno, glob, json, os, time
_real, _slept, _world, _alone = time.sleep, [0], %r, [0]
def _said(text): return any(text in open(p).read() for p in glob.glob(_world + '/freebsd/var/tmp/*/evidence/writes.txt'))
def _over():
    """FreeBSD's step has ended without a kill, or a test says that it is lost: nothing moves the clock then but a sleep of Rocky's."""
    return os.path.exists(_world + '/lost-step') or _said('\\nRESULT ')
def _stopped():
    """The writes that stop (a fault) do so once FreeBSD has seen some: a fast machine has made the first ones before FreeBSD looks."""
    return %r and _said('\\nREAD writes_seen ')
def _tick(): return open(_world + '/now/clock').read()
def _serving(): return json.load(open(_world + '/world.json'))['serving']
def _sleep(_):
    _slept[0] += 1
    was = _tick()
    if _over(): _alone[0] += 100
    while _slept[0] > %d and (_stopped() or _tick() == was) and _serving() and not _over():
        _real(0.005)
time.played = _sleep  # not time.sleep itself, with which subprocess waits
time.time = lambda: float(open(%r).read()) + %d + _alone[0]
_write, _left = os.write, [%d - sum(e.stat().st_size for e in os.scandir(%r))]
def _full(fd, data):
    if %r in os.readlink('/proc/self/fd/%%d' %% fd):
        if not _serving(): raise OSError(errno.EIO, 'played')
        if len(data) > _left[0]: raise OSError(errno.ENOSPC, 'played')
        _left[0] -= len(data)
    return _write(fd, data)
os.write = _full
'''


class World:
    def __init__(self, t):
        self.t = Path(t)
        self.w = json.loads((self.t / 'world.json').read_text())
        self.dir = next(iter(sorted((self.t / 'freebsd/var/tmp').glob('hfs-*'))), None)

    def save(self):
        whole(self.t / 'world.json', json.dumps(self.w))
        clock = int(self.w['clock'])
        ticks = 100 * (clock - 1797000000)
        now = {'clock': clock, 'available': self.available(), 'used': (150 << 20) + (self.writes() << 16), 'quota': QUOTA + self.w['more'],
               'usedbysnapshots': self.w['held'], 'jid': 7 if self.w['jail'] else '', 'dataset': self.w['dataset'],
               'kern.vm_guest': self.w['vm_guest'], 'kern.boottime': '{ sec = 1767000000, usec = 5 } Thu Dec 25 09:20:00 2026',
               'hw.ncpu': 2, 'vm.loadavg': '{ 0.51 0.60 0.70 }', 'kern.cp_time': '%d 0 %d 0 %d' % (ticks, ticks // 10, ticks // 2)}
        for name, value in now.items():
            whole(self.t / 'now' / name, '%s\n' % value)

    def writes(self):
        """How many writes Rocky has had acknowledged beside the volume's first files."""
        kept = self.t / 'rocky/var/tmp' / (self.dir.name if self.dir else '') / 'written.txt'
        return len(kept.read_text().splitlines()) if kept.is_file() else 0

    # --- the space ---------------------------------------------------------------------------------

    def size(self):
        """What one workspace takes: five times the played files, so that a second one still fits and a third does not."""
        return 5 * sum(f.stat().st_size for f in (self.t / 'volume').iterdir())

    def available(self):
        """With one workspace the dataset is as full as the volume lets it get. What was removed comes back late, or a snapshot holds it."""
        size = self.size()
        if not size:
            return QUOTA
        there = sum(p.is_dir() and not (p / 'REMOVING').exists() for p in self.spaces().iterdir())
        return RESERVE + 287137 + self.w['more'] - (there - 1) * size - self.w['late'] - self.w['held']

    def fill(self, ws):
        """The volume's files in a workspace: when a start builds it, and when Rocky has written."""
        for f in (self.t / 'volume').iterdir():
            (ws / f.name).touch()
            os.truncate(ws / f.name, 5 * f.stat().st_size)

    def on_returns(self, size):
        self.w['late'] -= size

    # --- the clock and what happens ------------------------------------------------------------

    def later(self, seconds, what, *args):
        self.w['events'].append([self.w['clock'] + seconds, what, list(args)])

    def sleep(self, seconds):
        """To the next event; with none to come, 10 s: a loop that waits for quiet or for its limit ends soon."""
        nexts = [e[0] for e in self.w['events']]
        self.w['clock'] = max(self.w['clock'] + seconds, min(nexts)) if nexts else self.w['clock'] + max(seconds, 10)
        due = sorted((e for e in self.w['events'] if e[0] <= self.w['clock']), key=lambda e: e[0])
        self.w['events'] = [e for e in self.w['events'] if e[0] > self.w['clock']]
        for _, what, args in due:
            getattr(self, 'on_' + what)(*args)

    def fault(self, name, start=None):
        return self.w['fault'] == name and start in (None, self.w['starts'])

    # --- the supervisor and its daemon -----------------------------------------------------------

    def state(self, name, **more):
        with open(self.w['states'], 'a') as f:
            f.write(json.dumps({'supervisor': name, **WHO, **more}, separators=(',', ':')) + '\n')

    def log(self, line):
        """A line of the log package."""
        self.raw(time.strftime('%Y/%m/%d %H:%M:%S ', time.gmtime(self.w['clock'])) + line)

    def raw(self, line):
        with open(self.w['log'], 'a') as f:
            f.write(line + '\n')

    def slog(self, level, message, **more):
        stamp = time.strftime('%Y-%m-%dT%H:%M:%S', time.gmtime(self.w['clock'])) + '.123456789Z'
        self.raw(json.dumps({'time': stamp, 'level': level, 'msg': message, **more}, separators=(',', ':')))

    def pid(self, args, parent):
        self.w['pids'] += 1
        self.w['procs'][str(self.w['pids'])] = {'args': args, 'parent': parent, 'since': self.w['clock']}
        return self.w['pids']

    def on_launch(self):
        """Start n: 1 is begin, 2 to 4 the clean ones, 5 after the kill, 6 clean-4, 7 the snapshot, 8 held, 9 freed, 10 and 11 the two kills, 12 after the writes, 13 clean-5."""
        self.w['starts'] += 1
        self.w['removed'] = 0
        parent = 1 if self.fault('foreign-pid', 3) else self.w['supervisor']
        self.w['daemon'] = self.pid('/bin/homelabfs nfs-serve --config /lab/config.json --disposable-validation', parent)
        if not self.fault('late-look', 3):
            self.state('starting', pid=self.w['daemon'])
        if self.fault('no-start', 3):
            self.later(2, 'refuse', 'the daemon exited: exit status 1')
        elif self.fault('late-look', 3):
            self.later(16, 'late')
        elif not self.fault('silent', 3):
            self.room()

    def room(self):
        """What a start does without room: first the free workspaces go, or after 7 s the killed ones; it waits 10 s at most."""
        if self.available() >= self.size() or self.fault('serves-under-snapshot', 8):
            return self.later(16 if self.fault('slow-start', 3) else 5, 'serve')
        others = [p for p in sorted(self.spaces().iterdir()) if p.is_dir() and p.name != self.w['own']]
        free = others if self.w['last_stop'] == 'clean' else []
        self.evict([p.name for p in free])
        self.w['removed'] = len(free)
        if free:
            return self.later(3, 'roomy', [])
        return self.later(7 if others else 10, 'roomy', [p.name for p in others])

    def evict(self, names):
        for name in names:
            ws = self.spaces() / name
            self.went(ws, 'STOPPED' if (ws / 'STOPPED').exists() else 'WORKSPACE', 6 if self.fault('late-space', 11) else 2)

    def on_roomy(self, killed):
        if killed and self.fault('cut-removal', 11):
            ws = self.spaces() / killed[0]
            (ws / 'WORKSPACE').rename(ws / 'REMOVING')
            return self.later(3, 'roomy', [])
        if killed:
            self.evict(killed)
            self.w['removed'] = len(killed)
            return self.later(2, 'roomy', [])
        if self.fault('minute-second-kill', 11):
            self.later(52, 'reminder')
            return self.later(64, 'serve')
        return self.later(14 if self.fault('slow-second-kill', 11) else 4, 'serve') if self.available() >= self.size() else self.on_no_room()

    def on_reminder(self):
        self.slog('ERROR', 'nothing may answer the export: the daemon is starting or ending', pid=self.w['daemon'], ending=False, reason='')

    def on_late(self):
        self.state('starting', pid=self.w['daemon'])
        self.later(1, 'serve')

    def on_no_room(self):
        self.raw('homelabfs: the volume was not opened: a start needs 160000000 bytes free. With remove_old_workspaces 0 workspaces of earlier starts were '
                 'removed before that, and nothing else, and the start waited 10s for space. It can still come: start again in a minute.')
        self.on_refuse('the daemon exited: exit status 1')

    def on_refuse(self, why):
        self.w['procs'].pop(str(self.w['daemon']), None)
        self.w['serving'] = False
        self.slog('WARN', 'NFS refuse-all front end ready: no volume opened, every volume call answers NFS3ERR_IO', listen=WHO['listen'])
        self.state('refusing', reason=why)
        self.slog('ERROR', 'the export is not served: every volume call answers NFS3ERR_IO until an operator repairs the cause and sends SIGHUP', reason=why)
        self.slog('INFO', 'the host API answers Status, Unpublish and Unstage while the export refuses')

    def on_serve(self):
        name = str(uuid.UUID(int=self.w['starts'] << 64 | 0x4000 << 64 | 0x8000 << 48))
        ws = self.spaces() / name
        (ws / 'progress').mkdir(parents=True)
        self.fill(ws)
        (ws / 'WORKSPACE').write_text('x')
        self.w['own'] = name
        (self.spaces() / 'LAST').write_text(json.dumps({'workspace_id': name}, separators=(',', ':')))
        self.log('fsservice: start: disk reserve %d bytes, 37040128 are free, 0 are left to grow' % RESERVE)
        if self.fault('marker-refused', 4):
            self.log('WARN the workspace goes on without its marker, which the disk refused')
        self.slog('INFO', 'disposable NFS front end ready under CSI publication', listen=WHO['listen'], volume=VOLUME, read_only=False,
                  last_stop=self.w['last_stop'] or 'killed', guest_vm='')
        self.w.update(serving=True, looked=False)
        self.slog('INFO', 'the daemon serves the export under supervision', pid=self.w['daemon'])
        self.state('serving', pid=self.w['daemon'])
        if self.w['stage']:
            self.slog('INFO', 'CSI stage readopted; the export serves', volume=VOLUME, stage=1)
        self.later(1, 'look')

    def went(self, ws, marker, late=5):
        self.log('INFO removed a workspace of an earlier start volume=%s workspace=%s marker=%s files=%d bytes=%d' % (VOLUME, ws.name, marker, len(list(ws.iterdir())), 100))
        shutil.rmtree(ws)
        if marker == 'REMOVING':
            return
        if self.w['snapshot']:
            self.w['held'] += self.size()
            return
        self.w['late'] += self.size()
        if not self.fault('no-return', 3):
            self.later(late, 'returns', self.size())

    def on_look(self):
        """The rule of old workspaces, as far as this window needs it."""
        removed, kept = self.w['removed'], 0
        for ws in sorted(p for p in self.spaces().iterdir() if p.is_dir() and p.name != self.w['own']):
            stopped = (ws / 'STOPPED').exists()
            newer = [p for p in self.spaces().iterdir() if ws.name < p.name != self.w['own'] and (p / 'WORKSPACE').exists()]
            if self.fault('keeps-old', 2):
                kept += 1
            elif (ws / 'REMOVING').exists():
                self.went(ws, 'REMOVING')
                removed += 1
            elif stopped or newer or self.w['last_stop'] == 'clean' or self.fault('drops-evidence'):
                self.went(ws, 'STOPPED' if stopped else 'WORKSPACE')
                removed += 1
            else:
                self.log('INFO a workspace of an earlier start stays volume=%s workspace=%s reason="it did not stop cleanly: '
                         'evidence until a later start has stopped cleanly or was killed too, or has no room"' % (VOLUME, ws.name))
                kept += 1
        self.w.update(looked=True, removed=removed, kept=kept)

    def on_ended(self):
        """A clean end of the daemon."""
        ws = self.spaces() / self.w['own']
        self.slog('INFO', 'stopping NFS front end', reason='context canceled')
        self.slog('INFO', 'NFS front end closed', leaked_references=0)
        (ws / 'WORKSPACE').rename(ws / 'STOPPED')
        del self.w['procs'][str(self.w['daemon'])]
        self.w.update(last_stop='clean', removed=0)

    def on_gone(self):
        self.slog('INFO', 'export supervisor stopped; no stage is recorded and nothing answers now')
        (self.dir / 'log/etcd.log').open('a').write('--- PASS: TestGuestVMLab (99.00s)\nPASS\n')
        del self.w['procs'][str(self.w['supervisor'])]

    def spaces(self):
        return self.dir / 'root/vol/volume/workspaces'

    def killed(self):
        self.fill(self.spaces() / self.w['own'])
        if self.fault('lost-write', 11):
            with open(self.t / 'volume/wblocks', 'r+b') as f:
                f.write(b'??')
        if self.fault('stray-write', 11):
            (self.t / 'volume/w00001').touch()
        self.w.update(last_stop='killed', removed=0)
        self.later(1, 'refuse', 'the daemon exited: signal: killed')
        first = sorted((self.t / 'volume').iterdir())[0]
        if self.fault('lost'):
            first.unlink()
        if self.fault('changed'):
            first.write_bytes(b'?' + first.read_bytes()[1:])

    def kill(self, sig, pid):
        role = 'supervisor' if int(pid) == self.w['supervisor'] else 'daemon' if int(pid) == self.w['daemon'] else 'etcd'
        if pid not in self.w['procs']:
            return 1
        if self.fault('no-return', 3):
            self.w['late'] = 0
        if (role, sig) == ('supervisor', '-HUP'):
            if self.w['serving']:
                self.slog('INFO', 'restarting the daemon')
                self.state('ending')
                self.w['serving'] = False
                stop = 17 if self.fault('slow-stop', 2) else 2
                self.later(stop, 'ended')
                self.state('starting')
                self.later(stop + 0.1, 'launch')
            else:
                self.slog('INFO', 'stopping NFS refuse-all front end', reason='context canceled')
                self.slog('INFO', "starting the daemon on an operator's request", refused_because='played')
                self.later(0.1, 'launch')
        elif (role, sig) == ('supervisor', '-TERM'):
            if self.w['stage']:
                self.slog('ERROR', 'stop refused: a stage is recorded, so a guest may have the export mounted; unstage it first')
            else:
                self.later(2, 'ended')
                self.later(3, 'gone')
        elif (role, sig) == ('daemon', '-KILL'):
            self.killed()
        elif (role, sig) == ('etcd', '-TERM'):
            del self.w['procs'][pid]
        else:
            raise SystemExit('kill %s %s: nothing here gets that signal' % (sig, role))
        return 0


# --- FreeBSD's commands: each gets the world and its arguments, prints, and returns its exit status ------

def zfs(w, a):
    ds = w.w['dataset']
    if a[:4] == ['list', '-H', '-o', 'name'] and '-t' in a:
        print(w.w['snapshot'])
    elif a[0] == 'list':
        return int(a[4] != ds)
    elif a[0] == 'create' and 'quota=%d' % QUOTA in a:
        w.w['dataset'] = a[-1]
    elif a[0] == 'set' and a[1].startswith('quota=') and a[2] == ds != '':
        w.w['more'] = int(a[1][6:]) - QUOTA
    elif a[0] == 'snapshot' and a[1] == ds + '@pair':
        w.w['snapshot'] = a[1]
    elif a[0] == 'destroy' and a[1] == w.w['snapshot'] != '':
        w.w.update(snapshot='', held=0)
    else:
        raise SystemExit('zfs %s' % a)
    return 0


def jail(w, a):
    if a[0] == '-r' and w.w['procs']:
        raise SystemExit('jail -r would kill %s' % w.w['procs'])
    w.w['jail'] = a[0] == '-c'
    return 0


def daemon(w, a):
    pidfile = a[a.index('-p') + 1]
    if 'jexec' in a:
        pid = w.pid('/bin/hfs-lab -test.run=^TestGuestVMLab$ -test.v', 1)
        Path(a[a.index('-o') + 1]).write_text('=== RUN   TestGuestVMLab\nLAB {"role":"etcd"}\n')
    else:
        w.w['states'], w.w['log'] = a[-2:]
        pid = w.w['supervisor'] = w.pid('/bin/homelabfs nfs-supervise --config /lab/config.json --disposable-validation', 1)
        w.state('starting')
        w.later(0.1, 'launch')
    Path(pidfile).write_text(str(pid))
    return 0


def jexec(w, a):
    root = w.dir / 'root'
    if a[1:3] == ['/bin/homelabfs', 'nfs-status']:
        if not w.w['serving']:
            return 1
        said = {'serving': w.w['stage'], 'binary_sha256': w.w['sha'], 'logical_bytes': 128 << 20, 'used_bytes': 73838097, 'reserve_bytes': RESERVE}
        if w.w['looked']:
            said.update(old_workspaces_removed=w.w['removed'], old_workspaces_kept=w.w['kept'])
        print(json.dumps(said, separators=(',', ':')))
        return 0
    role = os.environ['HOMELABFS_LAB_ROLE']
    if role == 'prepare-pair':
        (root / 'lab/guest').mkdir(parents=True)
        (root / 'lab/guest/guest.json').write_text('{"key": "PLAYED SECRET"}')
        (root / 'lab/config.json').write_text(json.dumps({'volume_dir': '/vol/volume', 'remove_old_workspaces': True}, indent=2))
        w.spaces().mkdir(parents=True)
    print('LAB ' + json.dumps({'role': role}))
    return 0


def ps(w, a):
    p = w.w['procs'].get(a[-1])
    if p and 'etimes=' in a:
        age = w.w['clock'] - p['since']
        print(int(age), '%d:%05.2f' % divmod(0.7 * age, 60), p['args'])
    elif p:
        print(a[-1], p['parent'], 7, 0, p['args'])
    return int(not p)


def sha256(w, a):
    print(hashlib.sha256(Path(a[1]).read_bytes() if a else b'').hexdigest())
    return 0


TOOLS = {
    'zfs': zfs, 'jail': jail, 'daemon': daemon, 'jexec': jexec, 'ps': ps, 'sha256': sha256,
    'sleep': lambda w, a: w.sleep(float(a[0])) or 0,
    'play-kill': lambda w, a: w.kill(*a),
}
# Those that need no Python: a line of sh, run in T/now.
LINES = {
    'date': 'cat clock', 'sysctl': 'cat "$2"', 'jls': '[ -n "$(cat jid)" ] && cat jid', 'uname': '[ "$1" = -s ] && echo FreeBSD || echo 15.1-RELEASE-p2',
    'id': 'echo 0', 'kldstat': 'exit 1', 'ifconfig': 'echo "    inet 10.99.0.1 netmask 0xffffff00"', 'sockstat': 'echo USER COMMAND PID',
    'mount': ':', 'umount': ':', 'dd': ':',
    # Three seconds of zpool iostat at the present clock, and then it ends by itself.
    'zpool': 'c=$(cat clock); for i in 1 2 3; do echo $((c + i)); printf "tank\\t1\\t2\\t3\\t100\\t0\\t9000\\t-\\t900000\\t-\\t800000\\t-\\t1\\t-\\t1\\t-\\t-\\t-\\n"; done',
}
# What stands before zfs's Python: "zfs get -Hp -o value PROPERTY DATASET".
ZFS_GET = 'if [ "$1" = get ]; then case $6 in tank) echo 50000000000 ;; "$(cat dataset)") exec cat "$5" ;; *) exit 1 ;; esac; exit; fi'


# --- Rocky's part ------------------------------------------------------------------------------------

def hfs_lab(w, _):
    """The guest's role: the uploaded hfs-lab.linux is a file that ends up here."""
    role = os.environ['HOMELABFS_LAB_ROLE']
    if w.fault('no-stage'):
        print('no stage')
        return 1
    w.w['stage'] = role == 'stage'
    print('LAB ' + json.dumps({'role': role}))
    return 0


ROCKY_LINES = {
    'systemd-detect-virt': 'cat virt',
    'ip': 'case "$*" in *route*) cat route ;; *) cat address ;; esac',
}


def nfs_mount(w, a):
    point = Path(a[-1])
    if not (w.w['serving'] and w.w['stage']):
        print('mount.nfs: Input/output error', file=sys.stderr)
        return 32
    point.rmdir()
    point.symlink_to(w.t / 'volume')
    (w.t / 'rocky/mountinfo').write_text('1 2 0:3 / %s rw - nfs 10.99.0.1:/ rw\n' % point)
    return 0


def nfs_umount(w, a):
    if w.fault('umount'):
        print('umount: target is busy', file=sys.stderr)
        return 32
    Path(a[-1]).unlink()
    Path(a[-1]).mkdir()
    if w.w['serving']:
        w.fill(w.spaces() / w.w['own'])
    (w.t / 'rocky/mountinfo').write_text('')
    return 0


ROCKY_TOOLS = {'mount': nfs_mount, 'umount': nfs_umount, 'mount.nfs': None, 'hfs-lab': hfs_lab}


def prefix(t, who, command):
    """What ssh would do: the command, in a shell of the VM, with our stdin."""
    text = sys.stdin.buffer.read()
    command = command.replace('/var/tmp/', '%s/%s/var/tmp/' % (t, who))
    env = {'PATH': '%s/%s:/usr/bin:/bin' % (t, {'freebsd': 'fbin', 'rocky': 'rbin'}[who])}
    if '/bin/sh -s' in command:
        text = text.replace(b'\nP=\n', b'\nP=%s/freebsd\nkill() { play-kill "$@"; }\n' % t.encode(), 1)
    elif 'python3 -I -' in command:
        volume = t + '/volume'
        room = 1 << 40 if World(t).fault('never-full') else CAPACITY + World(t).w['more'] // 8
        text = text.replace(b"\nROOT = ''", b'\nROOT = %a' % (t + '/rocky')).replace(b"'/proc/self/mountinfo'", b'%a' % (t + '/rocky/mountinfo'))
        text = text.replace(b'time.sleep(PAUSE_S', b'time.played(PAUSE_S')
        if World(t).fault('never-full'):
            text = text.replace(b'\nMOST = 4000', b'\nMOST = 70')
        text = (ROCKY % (t, World(t).fault('writes-stop'), FIRST, t + '/now/clock', World(t).w['rocky_ahead'], room, volume, volume)).encode() + text
    return subprocess.run(['/bin/sh', '-c', command], input=text, env=env, check=False).returncode


def make(t, python):
    """The commands of both VMs, as files. python runs main() with what follows it."""
    for name in list(TOOLS) + list(LINES):
        first = LINES.get(name) or (ZFS_GET if name == 'zfs' else ':')
        rest = '' if name in LINES else '%s tool %s "$@"' % (python, name)
        program(t / 'fbin' / name, 'cd %s/now || exit 99' % t, first, rest)
    for name in ('mount', 'umount', 'mount.nfs'):
        program(t / 'rbin' / name, '%s rocky-tool %s "$@"' % (python, name))
    for name, line in ROCKY_LINES.items():
        program(t / 'rbin' / name, 'cd %s/rocky || exit 99' % t, line)
    program(t / 'bin/hfs-lab.linux', '%s rocky-tool hfs-lab "$@"' % python)


# The laptop's driver with the played clock: python3 -c LAPTOP T DRIVER ARGS...
LAPTOP = '''import runpy, sys, time
from pathlib import Path
clock, tool = sys.argv[1] + '/now/clock', sys.argv[2]
time.time = lambda: float(open(clock).read())
sys.argv, sys.path[0] = sys.argv[2:], str(Path(tool).parent)
runpy.run_path(tool, run_name='__main__')
'''


def whole(path, text):
    """A reader sees the old text or the new one."""
    new = path.with_name(path.name + '.new')
    new.write_text(text)
    new.replace(path)


def wait_for_rocky(t):
    """In the step "writes" the clock stands still until Rocky has written, however slow this machine is."""
    world = World(t)
    if not (world.dir and (world.dir / 'evidence/writes.txt').exists() and world.w['serving']):
        return
    end = time.monotonic() + 60
    while world.writes() < FIRST and time.monotonic() < end:
        time.sleep(0.01)


def program(path, *lines):
    path.write_text('#!/bin/sh\n' + '\n'.join(filter(None, lines)) + '\n')
    path.chmod(0o755)


def main(argv):
    t, kind, *rest = argv
    if kind != 'tool' and kind != 'rocky-tool':
        return prefix(t, kind, rest[0])
    if rest[0] == 'sleep':
        wait_for_rocky(t)
    with open(t + '/lock', 'w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        world = World(t)
        status = (TOOLS if kind == 'tool' else ROCKY_TOOLS)[rest[0]](world, rest[1:])
        world.save()
    return status


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
