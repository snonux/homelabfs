#!/usr/bin/env python3
"""old_workspaces_play.py: the two VMs of test_old_workspaces_pair.py (task fl5, D6), played.

    old_workspaces_play.py T freebsd|rocky COMMAND   the prefix that the driver gets
    main([T, 'tool', NAME, ARGS...])                 a command of FreeBSD, called by a file in T/fbin

It runs the real scripts in this machine's sh and python3, below T. Everything of FreeBSD that
they call is played: zfs, jail, ps, daemon and so on, and the supervisor with its daemon. No
process, dataset, mount or port is real, and root is not needed. T/world.json is all that the
played machine knows.

Time is played too. Only sleep moves the clock, and always to the next thing that happens, so
no result depends on how fast this machine is. The commands that the script calls most only print
a file of T/now, which the world writes each time it is saved. PIDs are over 99999, as on machines that are long up.

world["fault"] is what goes wrong; see FAULTS. The states, log lines and nfs-status have the
form that the real programs gave on 2026-12-25 (Linux, tmpfs). What only the real FreeBSD
can show is in docs/lab/Old-workspaces-pair.md, "What only the run can show".
"""
import hashlib
import json
import os
import shutil
import subprocess
import sys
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
}
RESERVE, QUOTA, CAPACITY = 115355231, 268435456, 14 << 20
VOLUME = 'a60f48c1-eb22-4461-a0b9-b2b9865c29e6'
WHO = {'listen': '10.99.0.1:32049', 'client': '10.99.0.2', 'volume_id': VOLUME}
# What the script on Rocky sees instead of a full volume. ENOSPC comes at the volume's CAPACITY.
ROCKY = '''import errno, os
_write, _left = os.write, [%d - sum(e.stat().st_size for e in os.scandir(%r))]
def _full(fd, data):
    if %r in os.readlink('/proc/self/fd/%%d' %% fd):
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
        (self.t / 'world.json').write_text(json.dumps(self.w))
        full = any((self.t / 'volume').iterdir())
        now = {'clock': int(self.w['clock']), 'available': RESERVE + 287137 if full else QUOTA, 'used': 150 << 20, 'quota': QUOTA,
               'usedbysnapshots': (70 << 20) * bool(self.w['snapshot']), 'jid': 7 if self.w['jail'] else '', 'dataset': self.w['dataset'],
               'kern.vm_guest': self.w['vm_guest'], 'kern.boottime': '{ sec = 1767000000, usec = 5 } Thu Dec 25 09:20:00 2026'}
        for name, value in now.items():
            (self.t / 'now' / name).write_text('%s\n' % value)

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
        with open(self.w['log'], 'a') as f:
            f.write(line + '\n')

    def pid(self, args, parent):
        self.w['pids'] += 1
        self.w['procs'][str(self.w['pids'])] = {'args': args, 'parent': parent}
        return self.w['pids']

    def on_launch(self):
        """Start n: 1 is begin, 2 to 4 the clean ones, 5 after the kill, 6 clean-4, 7 the snapshot."""
        self.w['starts'] += 1
        parent = 1 if self.fault('foreign-pid', 3) else self.w['supervisor']
        self.w['daemon'] = self.pid('/bin/homelabfs nfs-serve --config /lab/config.json --disposable-validation', parent)
        self.state('starting', pid=self.w['daemon'])
        name = str(uuid.UUID(int=self.w['starts'] << 64 | 0x4000 << 64 | 0x8000 << 48))
        ws = self.spaces() / name
        (ws / 'progress').mkdir(parents=True)
        (ws / 'STARTING').write_text('x')
        for f in (self.t / 'volume').iterdir():
            (ws / f.name).write_text('x')
        self.w['own'] = name
        if self.fault('no-start', 3):
            self.later(2, 'refuse', 'the daemon exited: exit status 1')
        elif not self.fault('silent', 3):
            self.later(16 if self.fault('slow-start', 3) else 5, 'serve')

    def on_refuse(self, why):
        self.w['procs'].pop(str(self.w['daemon']), None)
        self.w['serving'] = False
        self.state('refusing', reason=why)

    def on_serve(self):
        ws = self.spaces() / self.w['own']
        (ws / 'STARTING').rename(ws / 'WORKSPACE')
        (self.spaces() / 'LAST').write_text(json.dumps({'workspace_id': self.w['own']}, separators=(',', ':')))
        self.w.update(serving=True, looked=False)
        self.state('serving', pid=self.w['daemon'])
        self.later(1, 'look')

    def on_look(self):
        """The rule of old workspaces, as far as this window needs it."""
        removed = kept = 0
        for ws in sorted(p for p in self.spaces().iterdir() if p.is_dir() and p.name != self.w['own']):
            stopped = (ws / 'STOPPED').exists()
            if self.fault('keeps-old', 2):
                kept += 1
            elif stopped or self.w['last_stop'] == 'clean' or self.fault('drops-evidence'):
                self.log('2026/12/25 22:48:46 INFO removed a workspace of an earlier start volume=%s workspace=%s marker=%s files=%d bytes=%d' % (
                    VOLUME, ws.name, 'STOPPED' if stopped else 'WORKSPACE', len(list(ws.iterdir())), 100))
                shutil.rmtree(ws)
                removed += 1
            else:
                self.log('2026/12/25 22:48:46 INFO a workspace of an earlier start stays volume=%s workspace=%s reason="it did not stop cleanly: '
                         'evidence until a later start has stopped cleanly or was killed too, or has no room"' % (VOLUME, ws.name))
                kept += 1
        self.w.update(looked=True, removed=removed, kept=kept)

    def on_ended(self):
        """A clean end of the daemon."""
        ws = self.spaces() / self.w['own']
        (ws / 'WORKSPACE').rename(ws / 'STOPPED')
        del self.w['procs'][str(self.w['daemon'])]
        self.w['last_stop'] = 'clean'

    def on_gone(self):
        self.log('{"level":"INFO","msg":"export supervisor stopped; no stage is recorded"}')
        del self.w['procs'][str(self.w['supervisor'])]

    def spaces(self):
        return self.dir / 'root/vol/volume/workspaces'

    def killed(self):
        self.w['last_stop'] = 'killed'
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
        if (role, sig) == ('supervisor', '-HUP'):
            if self.w['serving']:
                self.state('ending')
                self.w['serving'] = False
                stop = 17 if self.fault('slow-stop', 2) else 2
                self.later(stop, 'ended')
                self.state('starting')
                self.later(stop + 0.1, 'launch')
            else:
                self.later(0.1, 'launch')
        elif (role, sig) == ('supervisor', '-TERM'):
            if self.w['stage']:
                self.log('{"level":"WARN","msg":"stop refused: a stage is recorded"}')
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
    elif a[0] == 'snapshot' and a[1] == ds + '@pair':
        w.w['snapshot'] = a[1]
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
    if p:
        print(a[-1], p['parent'], 7, 0, p['args'])
    return int(not p)


def sha256(w, a):
    print(hashlib.sha256(Path(a[1]).read_bytes()).hexdigest())
    return 0


TOOLS = {
    'zfs': zfs, 'jail': jail, 'daemon': daemon, 'jexec': jexec, 'ps': ps, 'sha256': sha256,
    'sleep': lambda w, a: w.sleep(float(a[0])) or 0,
    'play-kill': lambda w, a: w.kill(*a),
}
# Those that need no Python: a line of sh, run in T/now.
LINES = {
    'date': 'cat clock', 'sysctl': 'cat "$2"', 'jls': '[ -n "$(cat jid)" ] && cat jid', 'uname': '[ "$1" = -s ] && echo FreeBSD || echo 15.1-RELEASE',
    'id': 'echo 0', 'kldstat': 'exit 1', 'ifconfig': 'echo "    inet 10.99.0.1 netmask 0xffffff00"', 'sockstat': 'echo USER COMMAND PID',
    'mount': ':', 'umount': ':', 'zpool': ':',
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
        room = 1 << 40 if World(t).fault('never-full') else CAPACITY
        text = text.replace(b"\nROOT = ''", b'\nROOT = %a' % (t + '/rocky')).replace(b"'/proc/self/mountinfo'", b'%a' % (t + '/rocky/mountinfo'))
        if World(t).fault('never-full'):
            text = text.replace(b'\nMOST = 4000', b'\nMOST = 70')
        text = (ROCKY % (room, volume, volume)).encode() + text
    return subprocess.run(['/bin/sh', '-c', command], input=text, env=env, check=False).returncode


def make(t, python):
    """The commands of both VMs, as files. python runs main() with what follows it."""
    for name in list(TOOLS) + list(LINES):
        first = LINES.get(name) or (ZFS_GET if name == 'zfs' else ':')
        rest = '' if name in LINES else '%s tool %s "$@"' % (python, name)
        program(t / 'fbin' / name, 'cd %s/now || exit 99' % t, first, rest)
    for name in ('mount', 'umount', 'mount.nfs'):
        program(t / 'rbin' / name, '%s rocky-tool %s "$@"' % (python, name))
    program(t / 'bin/hfs-lab.linux', '%s rocky-tool hfs-lab "$@"' % python)


def program(path, *lines):
    path.write_text('#!/bin/sh\n' + '\n'.join(filter(None, lines)) + '\n')
    path.chmod(0o755)


def main(argv):
    t, kind, *rest = argv
    if kind != 'tool' and kind != 'rocky-tool':
        return prefix(t, kind, rest[0])
    world = World(t)
    status = (TOOLS if kind == 'tool' else ROCKY_TOOLS)[rest[0]](world, rest[1:])
    world.save()
    return status


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
