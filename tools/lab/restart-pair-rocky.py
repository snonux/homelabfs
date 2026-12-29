#!/usr/bin/env python3
"""restart-pair-rocky.py (tasks mc5, 8m5): the Rocky side of the steps M1 to M8 and K2 on a local pair of VMs.

docs/lab/Restart-pair.md binds. Runs as root on Rocky, on stdin, called by restart-pair-drive.py:

    ssh ... 'exec python3 -I - ACTION RUN [ARGS]' < tools/lab/restart-pair-rocky.py

  facts RUN              read-only: what the run needs; exit 1 on any BAD
  setup RUN              the run's folder
  ready RUN SHA          check the uploaded hfs-lab and the client's files
  stage RUN V            ask the daemon of volume V (a or b) for the guest's stage
  unstage RUN V          give it back; refused while the volume is mounted
  unstage-booted RUN V   the same for a stage of the boot before this one
  mount RUN V            the hard mount of the NFS6 profile, and one file with fsync
  umount RUN V           one normal umount, with its time; never forced or lazy
  begin RUN NAME V       a writer in the background, until finish. NAME is STEP-KIND; see KINDS
  finish RUN NAME V      ask it to stop, wait until it has ended, and say what it did. It first makes a few
                         calls more, so that a call that waited for the server is not its last; may be asked again
  verify RUN NAME V      read back what it wrote, with O_DIRECT where it wrote bytes
  stock RUN N V          K2: the folders and files that the writers of burst N find: before the first; later the burst before makes them
  burst RUN N V          K2: writers of all kinds in INSIDE, without a pause, until the connection breaks and each has
                         gone on after it; what they saw. It must have begun before the kill, and ends by itself
  audit RUN V            K2: the volume against the logs of all bursts
  io RUN V               one new call must get EIO
  works RUN V            a file is made, synced, read and removed
  clock RUN              what time it is here, the load, and the CPU time that was stolen from this VM
  leave RUN              M8: a normal reboot, asked for with systemctl
  back RUN               M8: after it: when this VM had ended

The writers' data comes from the run's name, so verify needs no copy of it. A writer notes each
record in DIR/NAME-V.log on Rocky's own disk once its call has returned. This side does not
judge: it says "READ name value" and "RESULT OK ..." or "RESULT STOP ...".
Every action refuses a machine that is no VM, that has a name of the lab, or that is a k3s node.
A mount that cannot be taken away stays, the run stops, and a person looks.
Exit: 0 done, 1 a check failed or STOP, 2 refused.
"""
import contextlib
import errno
import hashlib
import itertools
import json
import mmap
import os
import re
import shutil
import subprocess
import sys
import time

ROOT = ''  # the tests' own
SERVER, PORTS = '10.99.0.1', {'a': 32049, 'b': 32149}
CLIENT = '10.99.0.2'
OPTIONS = ('vers=3,proto=tcp,port=%d,mountport=%d,mountproto=tcp,nolock,hard,timeo=600,retrans=2,'
           'actimeo=1,lookupcache=positive')
# KIND: (bytes of a record, fsync after each, seconds between two, records in the file, most records)
# With fewer records in the file than are written it is written over, again and again. The rates are
# low on purpose: a start reads the whole journal, and has to be over before the 120 s are.
KINDS = {
    'pulse': (4096, True, 1.0, 1 << 20, 1 << 20),    # M1, M7, M8: a call at least each second
    'sync': (4096, True, 0.05, 1 << 20, 1 << 20),    # M2, M6: success of fsync means durable
    'sync2': (4096, True, 0.05, 1 << 20, 1 << 20),   # M6, second round: the same once more
    'plain': (8192, False, 0.04, 1 << 20, 1 << 20),  # M2: nobody syncs, only close does
    'flood': (32768, False, 0.1, 512, 1 << 20),      # M6, M8: a backlog of dirty pages, 16 MiB
    'names': (0, False, 0.02, 0, 100000),            # M3: O_EXCL, O_CREAT and mkdir in turn
}
INSIDE = {'sync': 2, 'excl': 2, 'mkdir': 2, 'rm': 3, 'mv': 3}  # K2: so many writers of each kind at every kill
SIZE = 512    # K2: a record of "sync"
STOCK = 4     # K2: so many files a writer of rm finds: else it mostly waits in its own CREATE
OPS = 400     # K2: a writer that sees no kill ends after so many: each start reads all that was ever done
FINISH_S, CALL_S = 300, 120
AFTER = 3  # so many calls a writer begins after it was asked to stop
PIECE = 1 << 20


class Stop(Exception):
    pass


class Pair:
    def __init__(self, run):
        self.run, self.dir = run, ROOT + '/var/tmp/hfs-' + run

    def mnt(self, v):
        return '%s/mnt-%s' % (self.dir, v)

    def file(self, name, v, what):
        return '%s/%s-%s.%s' % (self.dir, name, v, what)

    def ours(self):
        try:
            with open(self.dir + '/run') as f:
                if not os.path.islink(self.dir) and f.read(200).strip() == self.run:
                    return
        except OSError:
            pass
        refuse("%s is not this run's" % self.dir)


def refuse(why):
    print('REFUSED ' + why, file=sys.stderr)
    sys.exit(2)


def say(*words):
    print(*words, flush=True)


def name_of(e):
    return errno.errorcode.get(e.errno, str(e.errno))


def mounted(point):
    """Whether something is mounted at point, from the kernel's own table: no call that a dead server holds up."""
    with open('/proc/self/mountinfo') as f:
        return any(line.split()[4] == point for line in f)


def boot_id():
    with open('/proc/sys/kernel/random/boot_id') as f:
        return f.read().strip()


# --- the mount ---------------------------------------------------------------------------------

def mount(p, v):
    if mounted(p.mnt(v)):
        raise Stop('%s is mounted already' % p.mnt(v))
    done = subprocess.run(['timeout', '120', 'mount', '-t', 'nfs', '-o', OPTIONS % (PORTS[v], PORTS[v]), SERVER + ':/', p.mnt(v)],
                          capture_output=True, text=True)
    if done.returncode or not mounted(p.mnt(v)):
        raise Stop('mount ended with %d: %s' % (done.returncode, done.stderr.strip()[-300:]))
    works(p, v)


def umount(p, v):
    begun = time.monotonic()
    done = subprocess.run(['timeout', '120', 'umount', p.mnt(v)], capture_output=True, text=True)
    say('READ umount %.2f' % (time.monotonic() - begun))
    if done.returncode or mounted(p.mnt(v)):
        raise Stop('A MOUNT IS LEFT at %s: umount ended with %d: %s' % (p.mnt(v), done.returncode, done.stderr.strip()[-300:]))


def in_child(what, limit):
    """What a call says, made by a child: with a hard mount it may never return, and this one must."""
    r, w = os.pipe()
    pid = os.fork()
    if pid == 0:
        said = 'done'
        try:
            what()
        except OSError as e:
            said = name_of(e)
        except BaseException as e:
            said = repr(e)
        os.write(w, said.encode())
        os._exit(0)
    os.close(w)
    end = time.monotonic() + limit
    while time.monotonic() < end:
        if os.waitpid(pid, os.WNOHANG)[0]:
            with os.fdopen(r, 'rb') as f:
                return f.read(500).decode()
        time.sleep(0.05)
    os.close(r)
    raise Stop('a call has not returned after %d s; process %d is left' % (limit, pid))


def one_file(p, v):
    path = p.mnt(v) + '/works'
    data = hashlib.shake_128(p.run.encode()).digest(8192)
    fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_EXCL, 0o600)
    try:
        os.write(fd, data)
        os.fsync(fd)
        if os.pread(fd, len(data) + 1, 0) != data:
            raise ValueError('other bytes came back')
    finally:
        os.close(fd)
    os.unlink(path)


def works(p, v):
    begun = time.monotonic()
    said = in_child(lambda: one_file(p, v), CALL_S)
    say('READ works %s %.2f' % (said, time.monotonic() - begun))
    if said != 'done':
        raise Stop('the mount does not work: ' + said)


def io(p, v):
    begun = time.monotonic()
    said = in_child(lambda: os.close(os.open('%s/io-%d' % (p.mnt(v), time.time_ns()), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)), CALL_S)
    say('READ io %s %.2f' % (said, time.monotonic() - begun))


# --- the writers ----------------------------------------------------------------------------------

def kind_of(name):
    return KINDS[name.split('-')[1]]


def record(p, name, v, i):
    return hashlib.shake_128(('%s %s %s %d' % (p.run, name, v, i)).encode()).digest(kind_of(name)[0])


class Writer:
    """One background writer. It goes on after an error, so that the evidence shows how long there were some."""

    def __init__(self, p, name, v):
        self.p, self.name, self.v = p, name, v
        self.size, self.sync, self.pause, self.around, self.most = kind_of(name)
        self.log = open(p.file(name, v, 'log'), 'x', buffering=1)
        self.stop = p.file(name, v, 'stop')
        self.done, self.errors, self.exists = 0, 0, 0
        self.after, self.end = AFTER, None

    def note(self, i, begun, said):
        """A line for each record: its number, when its call began, how long it took, what came."""
        took = time.time() - begun
        self.log.write('%d %.3f %.3f %s\n' % (i, begun, took, said))
        self.done += said == 'ok'
        self.exists += said == 'mkdir-EEXIST'
        self.errors += said not in ('ok', 'mkdir-EEXIST')

    def more(self, i):
        """Whether record i is to be written. When "stop" is seen, the call before may have waited for
        the server until now; only the ones that begin from here on show that it answers again."""
        if self.end is None and os.path.exists(self.stop):
            self.end = i + self.after
        return i < self.most and (self.end is None or i < self.end)

    def data(self):
        fd = os.open('%s/%s' % (self.p.mnt(self.v), self.name), os.O_WRONLY | os.O_CREAT, 0o600)
        i = 0
        while self.more(i):
            begun, said = time.time(), 'ok'
            try:
                if os.pwrite(fd, record(self.p, self.name, self.v, i), i % self.around * self.size) != self.size:
                    said = 'short'
                if self.sync:
                    os.fsync(fd)
            except OSError as e:
                said = name_of(e)
            self.note(i, begun, said)
            i += 1
            time.sleep(self.pause)
        begun, said = time.time(), 'ok'
        try:
            os.close(fd)  # here a file that nobody synced becomes durable, or says that it is not
        except OSError as e:
            self.errors += 1  # summary says it too: for a writer without fsync it is the only word
            said = name_of(e)
        self.log.write('close %.3f %.3f %s\n' % (begun, time.time() - begun, said))

    def names(self):
        os.mkdir('%s/%s' % (self.p.mnt(self.v), self.name))
        i = 0
        while self.more(i):
            path = '%s/%s/%06d' % (self.p.mnt(self.v), self.name, i)
            begun, said = time.time(), 'ok'
            try:
                if i % 3 == 2:
                    os.mkdir(path)
                else:
                    os.close(os.open(path, os.O_WRONLY | os.O_CREAT | (os.O_EXCL if i % 3 == 0 else 0), 0o600))
            except OSError as e:
                said = ('mkdir-' if i % 3 == 2 else '') + name_of(e)
            self.note(i, begun, said)
            i += 1
            time.sleep(self.pause)

    def run(self):
        ended = 'no'
        try:
            self.data() if self.size else self.names()
            ended = 'yes'
        except BaseException as e:
            ended = repr(e)[:200]
        with open(self.p.file(self.name, self.v, 'part'), 'w') as f:
            json.dump({'done': self.done, 'errors': self.errors, 'exists': self.exists, 'ended': ended}, f)
        os.rename(self.p.file(self.name, self.v, 'part'), self.p.file(self.name, self.v, 'done'))


def begin(p, name, v):
    if not mounted(p.mnt(v)):
        raise Stop('nothing is mounted at %s' % p.mnt(v))
    w = Writer(p, name, v)
    sys.stdout.flush()
    pid = os.fork()
    if pid == 0:
        os.setsid()
        null = os.open('/dev/null', os.O_RDWR)
        for fd in (0, 1, 2):
            os.dup2(null, fd)
        w.run()
        os._exit(0)
    end = time.monotonic() + 60
    while time.monotonic() < end:
        if len(noted(p, name, v)) >= 3:
            say('READ writer', pid)
            return
        time.sleep(0.1)
    raise Stop('%s writes nothing' % name)


def noted(p, name, v):
    """[(number, begun, took, said)] of a writer's log; a line that is cut short is none."""
    with open(p.file(name, v, 'log')) as f:
        lines = [line.split() for line in f.read().split('\n')[:-1]]
    return [(int(x[0]), float(x[1]), float(x[2]), x[3]) for x in lines if x[0] != 'close']


def closed(p, name, v):
    """[(when, how long it took, what came)] of the close of the file; "names" has none."""
    with open(p.file(name, v, 'log')) as f:
        return [(float(x[1]), float(x[2]), x[3]) for x in map(str.split, f) if x[0] == 'close' and len(x) == 4]


def finish(p, name, v):
    seen = len(noted(p, name, v))
    with open(p.file(name, v, 'stop'), 'a'):
        pass
    end = time.monotonic() + FINISH_S
    while not os.path.exists(p.file(name, v, 'done')):
        if time.monotonic() > end:
            raise Stop('%s has not ended after %d s' % (name, FINISH_S))
        time.sleep(0.1)
    summary(p, name, v, seen)


def summary(p, name, v, seen):
    with open(p.file(name, v, 'done')) as f:
        d = json.load(f)
    all_ = noted(p, name, v)
    for key in ('done', 'errors', 'exists', 'ended'):
        say('READ %s %s' % (key, d[key]))
    say('READ before_stop', seen)
    say('READ first %.3f' % all_[0][1])
    say('READ last %.3f' % all_[-1][1])
    slow = sorted(all_, key=lambda x: -x[2])[:15]
    for i, begun, took, said in sorted(slow):
        say('SLOW %d %.3f %.3f %s' % (i, begun, took, said))
    say_errors(all_)
    for begun, took, said in closed(p, name, v):
        say('READ close %.3f' % took)
        if said != 'ok':
            say('ERROR close-%s 1 from %.3f to %.3f' % (said, begun, begun))


def say_errors(all_):
    for said in sorted({x[3] for x in all_} - {'ok'}):
        with_it = [x for x in all_ if x[3] == said]
        say('ERROR %s %d from %.3f to %.3f' % (said, len(with_it), with_it[0][1], with_it[-1][1]))


# --- what is there --------------------------------------------------------------------------------

def read_direct(path):
    """The file's bytes as the server has them, in pieces: O_DIRECT passes this client's cache."""
    fd = os.open(path, os.O_RDONLY | os.O_DIRECT)
    try:
        with contextlib.closing(mmap.mmap(-1, PIECE)) as buffer:
            at = 0
            while True:
                n = os.preadv(fd, [buffer], at)
                yield buffer[:n]
                at += n
                if n < PIECE:
                    return
    finally:
        os.close(fd)


def wanted(p, name, v):
    """{place in the file: number of its last record}, of the records whose call succeeded."""
    around, last = kind_of(name)[3], {}
    for i, _, _, said in noted(p, name, v):
        if said == 'ok':
            last[i % around] = i
        else:
            last.pop(i % around, None)  # it may be there or not
    return last


def say_log(all_):
    """What the log itself is worth: its errors, when the first of them came, and how many numbers are not in it."""
    wrong = [x for x in all_ if x[3] not in ('ok', 'mkdir-EEXIST')]
    say('READ errors', len(wrong))
    if wrong:
        say('READ first_error %.3f' % min(begun + took for _, begun, took, _ in wrong))
    say_errors(all_)
    say('READ holes', max(x[0] for x in all_) + 1 - len({x[0] for x in all_}))


def verify(p, name, v):
    say_log(noted(p, name, v))
    size = kind_of(name)[0]
    if not size:
        return verify_names(p, name, v)
    last = wanted(p, name, v)
    at, bad, rest = 0, 0, b''
    seen = set()
    for piece in read_direct('%s/%s' % (p.mnt(v), name)):
        rest += piece
        while len(rest) >= size:
            if at in last:
                seen.add(at)
                bad += rest[:size] != record(p, name, v, last[at])
            rest, at = rest[size:], at + 1
    all_ = noted(p, name, v)
    say('READ first %.3f' % all_[0][1])
    say('READ last %.3f' % all_[-1][1])
    say('READ records', len(last))
    say('READ bytes', len(last) * size)
    say('READ wrong', bad)
    say('READ missing', len(last) - len(seen))


def verify_names(p, name, v):
    there = os.listdir('%s/%s' % (p.mnt(v), name))
    want = {'%06d' % i for i, _, _, said in noted(p, name, v) if said in ('ok', 'mkdir-EEXIST')}
    say('READ records', len(want))
    say('READ missing', len(want - set(there)))
    say('READ twice', len(there) - len(set(there)))
    say('READ wrong', len(set(there) - want))


# --- K2: writers for one kill ------------------------------------------------------------------------

def connected(v):
    """Whether a connection to the server's port stands, from the kernel's table."""
    there = '%s:%04X' % (bytes(map(int, reversed(SERVER.split('.')))).hex().upper(), PORTS[v])
    with open('/proc/net/tcp') as f:
        return any(line.split()[2:4] == [there, '01'] for line in f)


def content(p, n, v, name):
    head = (name + ' ').encode()
    return head + hashlib.shake_128(('%s %d %s %s' % (p.run, n, v, name)).encode()).digest(SIZE - len(head))


class Inside:
    """One writer of kill n, in a directory of its own. Each call has a name of its own, which is on the wire too, and
    a line in the log on Rocky's own disk: KIND NAME, when it began, how long it took, what came, the inode. The first
    file of a writer with fsync has no name of its own; its line begins with "first", and it is no call of the writer."""

    def __init__(self, p, n, v, writer, broken):
        self.p, self.n, self.v, self.writer, self.broken = p, n, v, writer, broken
        self.dir = '%s/k2-%02d/%s' % (p.mnt(v), n, writer)
        path, self.fd = p.file('k2-%02d-%s' % (n, writer), v, 'log'), None
        there = os.path.exists(path)
        self.stock = len(lines_of(p, n, v, writer)) if there else 0  # what stock() has made of it already
        self.log = open(path, 'a' if there else 'x', buffering=1)

    def name(self, i):
        return '%s-%06d' % (self.writer, i)

    def note(self, kind, name, call, path=None):
        after, begun, said, inode = self.broken[0], time.time(), 'ok', '-'
        try:
            call()
        except OSError as e:
            said = name_of(e)
        took = time.time() - begun
        if path:
            try:
                inode = os.stat(path).st_ino
            except OSError as e:
                inode = name_of(e)
        self.log.write('%s %s %.6f %.6f %s %s %d\n' % (kind, name, begun, took, said, inode, after))

    def first(self):
        self.fd = os.open(self.dir + '/data', os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)

    def make(self, i):
        path = self.dir + '/' + self.name(i)
        self.note('excl', self.name(i), lambda: os.close(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)), path)

    def one(self, kind, i):
        path, name = self.dir + '/' + self.name(i), self.name(i)
        if kind == 'sync':
            self.note('fsync', name, lambda: self.write(name, i))
        elif kind == 'mkdir':
            self.note('mkdir', name, lambda: os.mkdir(path), path)
        elif kind == 'mv':
            self.note('mv', name, lambda: os.rename(path, self.dir + '/' + self.name(i + 1)), self.dir + '/' + self.name(i + 1))
        else:
            if i >= self.stock:
                self.make(i)
            if kind == 'rm':
                self.note('rm', name, lambda: os.unlink(path))

    def write(self, name, i):
        if os.pwrite(self.fd, content(self.p, self.n, self.v, name), i * SIZE) != SIZE:
            raise OSError(errno.ENOSPC, 'short')
        os.fsync(self.fd)

    def run(self):
        """Until the connection broke, and once more after that."""
        with self.log:
            self.rounds()

    def rounds(self):
        kind = self.writer.split('-')[0]
        if kind == 'sync' and self.stock:
            self.fd = os.open(self.dir + '/data', os.O_WRONLY)
        elif kind == 'sync':
            self.note('first', 'data', self.first)
            if self.fd is None:  # "exists": it is this writer's own all the same. What that means is for the judge
                self.again = open(self.dir + '/data', 'wb', buffering=0)
                self.fd = self.again.fileno()
        if kind == 'mv' and not self.stock:
            self.make(0)
        for i in range(OPS):
            last = self.broken[0]
            self.one(kind, i)
            if last:
                return


def entries(p, n, v, writer):
    """[(kind, name, what came, inode, whether it began after the kill)] of a writer's log, without its first file."""
    return [x for x in lines_of(p, n, v, writer) if x[0] != 'first']


def lines_of(p, n, v, writer):
    with open(p.file('k2-%02d-%s' % (n, writer), v, 'log')) as f:
        return [(x[0], x[1], x[4], x[5], x[6] == '1') for x in map(str.split, f)]


def inside_writers():
    return ['%s-%d' % (kind, k) for kind, many in INSIDE.items() for k in range(1, many + 1)]


def start_writers(p, n, v, broken):
    pids = []
    sys.stdout.flush()
    for writer in inside_writers():
        pid = os.fork()
        if pid == 0:
            status = 1
            try:
                Inside(p, n, v, writer, broken).run()
                status = 0
            finally:
                os._exit(status)
        pids.append(pid)
    return pids


def folders(p, n, v, writers):
    """How many it made: of kill n, those that are not there yet."""
    want = ['%s/k2-%02d' % (p.mnt(v), n), *('%s/k2-%02d/%s' % (p.mnt(v), n, w) for w in writers)]
    new = [path for path in want if not os.path.isdir(path)]
    for path in new:
        os.mkdir(path)
    return len(new)


def stock(p, n, v):
    """What the writers of kill n find, made while no kill comes, in their own folders and logs: all folders, the files for rm,
    the first file of mv and of fsync. So from its first call on each writer does what it is for: without this most kills
    of an emulated pair came while folders were made, and none hit a rm, a mv or a writer's mkdir."""
    new, files = folders(p, n, v, inside_writers()), 0
    for writer in inside_writers():
        kind = writer.split('-')[0]
        many = {'rm': STOCK, 'mv': 1, 'sync': 1}.get(kind, 0)
        if many:
            one = Inside(p, n, v, writer, b'\0')
            with one.log:
                for i in range(many):
                    if kind == 'sync':
                        one.note('first', 'data', one.first)
                    else:
                        one.make(i)
            if one.fd is not None:
                os.close(one.fd)
        files += many
    return new, files


def made(p, n, v, had, new):
    """Every call of this turn, by its kind, for the comparison with the wire. had: the lines that were there before."""
    count = {'fsync': 0, 'excl': 0, 'mkdir': new, 'rm': 0, 'mv': 0}
    for writer in inside_writers():
        for kind, *_ in lines_of(p, n, v, writer)[had.get(writer, 0):]:
            count['excl' if kind == 'first' else kind] += 1
    return count


def burst(p, n, v):
    n = int(n)
    had = {w: len(lines_of(p, n, v, w)) for w in inside_writers() if os.path.exists(p.file('k2-%02d-%s' % (n, w), v, 'log'))}
    new = folders(p, n, v, inside_writers())
    if not connected(v):
        raise Stop('no connection to the server is seen')
    broken = mmap.mmap(-1, 1)  # shared with the writers: 1 once the connection was lost
    pids, bad, end = start_writers(p, n, v, broken), 0, time.monotonic() + FINISH_S
    while pids:
        if not broken[0] and not connected(v):
            broken[0] = 1
            say('READ broken %.3f' % time.time())
        pid, status = os.waitpid(-1, os.WNOHANG)
        if pid:
            pids.remove(pid)
            bad += status != 0
        elif time.monotonic() > end:
            raise Stop('%d writers have not ended after %d s; they end by themselves once the server answers' % (len(pids), FINISH_S))
        else:
            time.sleep(0.002)
    if not broken[0]:
        raise Stop('no kill came while they wrote')
    say('READ ended', 'no' if bad else 'yes')
    for writer in inside_writers():
        all_ = entries(p, n, v, writer)
        for kind, name, said, *_ in lines_of(p, n, v, writer):
            if kind == 'first' and said != 'ok':
                say('FIRST', name, said)
        say('WROTE %s %d %d %d' % (writer, len(all_), sum(x[2] == 'ok' for x in all_), sum(x[4] for x in all_)))
        for kind, name, said, _, _ in all_:
            if said != 'ok':
                say('ODD', kind, name, said)
    count = made(p, n, v, had, new)
    more, files = stock(p, n + 1, v)
    count['mkdir'], count['excl'] = count['mkdir'] + more, count['excl'] + files
    say('MADE', *('%s %d' % x for x in count.items()))


def listing(path):
    return {name: str(os.stat(path + '/' + name).st_ino) for name in os.listdir(path)}


def compare(want, there):
    """(acknowledged and not there, there and should not be, another file under the name: it was made twice)."""
    return (len(want.keys() - there.keys()), len(there.keys() - want.keys()), sum(there[k] != want[k] for k in want.keys() & there.keys()))


def audit_one(p, n, v, writer):
    """What the volume must have after a writer's calls. "Exists" for its own mkdir and "no such file" for its own rm
    or mv count as done here: whether they were right is for the judge, who has the wire."""
    path, all_ = '%s/k2-%02d/%s' % (p.mnt(v), n, writer), entries(p, n, v, writer)
    kind = writer.split('-')[0]
    done = [x for x in all_ if x[2] == 'ok' or (x[0], x[2]) in (('mkdir', 'EEXIST'), ('rm', 'ENOENT'), ('mv', 'ENOENT'))]
    if kind == 'sync':
        data = b''.join(read_direct(path + '/data'))
        good = {i for i in range(len(data) // SIZE) if data[i * SIZE:(i + 1) * SIZE] == content(p, n, v, '%s-%06d' % (writer, i))}
        want = {int(x[1].split('-')[2]) for x in done}
        return len(all_), len(want - good), len(set(range(-(-len(data) // SIZE))) - {int(x[1].split('-')[2]) for x in all_}), 0
    if kind == 'mv':
        first, last = all_[0], '%s-%06d' % (writer, len([x for x in done if x[0] == 'mv']))
        return (len(all_), *compare({last: first[3]}, listing(path)))
    gone = {x[1] for x in done if x[0] == 'rm'}
    return (len(all_), *compare({x[1]: x[3] for x in done if x[0] != 'rm' and x[1] not in gone}, listing(path)))


def audit(p, v):
    for n in itertools.count(1):
        if not os.path.exists(p.file('k2-%02d-excl-1' % n, v, 'log')):  # it finds nothing made before, so it has no log without a burst
            return
        for writer in inside_writers():
            say('AUDIT %d %s %d %d %d %d' % (n, writer, *audit_one(p, n, v, writer)))


# --- M8 ---------------------------------------------------------------------------------------------

def leave(p):
    if any(mounted(p.mnt(v)) for v in 'b'):
        raise Stop('volume b is mounted')
    with open(p.dir + '/left', 'x') as f:
        json.dump({'boot': boot_id(), 'asked': time.time() + 2}, f)
        f.flush()
        os.fsync(f.fileno())
    # In two seconds, so that this answer still arrives. systemd does the rest: no force anywhere.
    done = subprocess.run(['systemd-run', '--on-active=2', '--timer-property=AccuracySec=100ms', 'systemctl', 'reboot'], capture_output=True, text=True)
    if done.returncode:
        raise Stop('systemd-run ended with %d: %s' % (done.returncode, done.stderr.strip()[-300:]))


def back(p):
    with open(p.dir + '/left') as f:
        left = json.load(f)
    if boot_id() == left['boot']:
        raise Stop('this is still the old boot')
    with open('/proc/stat') as f:
        began = int(re.search(r'^btime (\d+)$', f.read(), re.M)[1])
    say('READ asked %.3f' % left['asked'])
    say('READ next_boot', began)
    done = subprocess.run(['journalctl', '-b', '-1', '-o', 'json', '--no-pager', '--since', '@%d' % (left['asked'] - 1)], capture_output=True, text=True)
    for line in done.stdout.splitlines()[-4000:]:
        with contextlib.suppress(ValueError, KeyError, TypeError):
            j = json.loads(line)
            if re.search(r'hfs-%s|nfs|[Uu]nmount|timed out|SIGKILL|Final|Journal stopped|Reboot' % re.escape(p.run), j['MESSAGE']):
                say('JOURNAL %.3f %s: %s' % (int(j['__REALTIME_TIMESTAMP']) / 1e6, j.get('SYSLOG_IDENTIFIER', '-'), j['MESSAGE'][:200]))


# --- where this may run ----------------------------------------------------------------------------

def guards():
    """Only a disposable VM: never the lab's Rocky, a node of the cluster, or a machine of its own."""
    host = os.uname().nodename
    if re.fullmatch(r'(rocky|[fr][0-3]|hfs-test[0-9]+)(\..*)?', host):
        refuse('this machine has the name of a lab host: ' + host)
    for path in ('/etc/rancher', '/var/lib/rancher', '/usr/local/bin/k3s'):
        if os.path.lexists(ROOT + path):
            refuse('%s is here: this is a node of a cluster' % path)
    if subprocess.run(['systemd-detect-virt', '--vm', '--quiet'], check=False).returncode:
        refuse('this machine is no VM')


def clock(_):
    with open('/proc/loadavg') as f:
        say('LOAD', f.read().split()[0])
    with open('/proc/stat') as f:
        say('STOLEN %.2f' % (int(f.readline().split()[8]) / os.sysconf('SC_CLK_TCK')))
    say('CLOCK %.3f' % time.time())


# --- the rest -------------------------------------------------------------------------------------

def facts(p):
    missing = [c for c in ('mount', 'umount', 'mount.nfs', 'timeout', 'tar', 'ip', 'journalctl', 'systemctl', 'systemd-run') if not shutil.which(c)]
    disk = shutil.disk_usage(ROOT + '/var/tmp').free
    with open('/proc/self/mountinfo') as f:
        left = any(' %s:/' % SERVER in line for line in f)
    route = subprocess.run(['ip', '-o', 'route', 'get', SERVER], capture_output=True, text=True).stdout
    say('OK kernel', os.uname().release)
    clock(p)
    bad = 0
    for wrong, what in ((missing, 'commands' + ''.join(' no-' + c for c in missing)), (os.path.lexists(p.dir), 'the run name is new'),
                        (disk < 1 << 29, '512 MiB are free in /var/tmp'), (left, 'nothing is mounted from %s' % SERVER),
                        ('src %s ' % CLIENT not in route or ' via ' in route, '%s is here and reaches %s directly' % (CLIENT, SERVER))):
        say('BAD' if wrong else 'OK', what)
        bad = 1 if wrong else bad
    return bad


def ready(p, sha):
    h = hashlib.sha256()
    with open(p.dir + '/hfs-lab', 'rb') as f:
        for data in iter(lambda: f.read(1 << 20), b''):
            h.update(data)
    if h.hexdigest() != sha:
        refuse('the uploaded binary differs')
    for v in PORTS:
        if not os.path.isfile('%s/lab-%s/guest/guest.json' % (p.dir, v)):
            refuse("no client's files of volume " + v)
    os.chmod(p.dir + '/hfs-lab', 0o500)


def role(p, name, v):
    if mounted(p.mnt(v)):
        raise Stop('%s is mounted' % p.mnt(v))
    env = dict(os.environ, HOMELABFS_LAB_ROLE=name, HOMELABFS_LAB_DIR='%s/lab-%s' % (p.dir, v))
    done = subprocess.run([p.dir + '/hfs-lab', '-test.run=^TestGuestVMLab$', '-test.v', '-test.timeout=100s'],
                          env=env, cwd=p.dir, capture_output=True, text=True)
    said = [line for line in done.stdout.splitlines() if line.startswith('LAB ')]
    for line in said:
        say(line)
    if done.returncode or len(said) != 1:
        raise Stop('%s ended with %d: %s' % (name, done.returncode, (done.stdout + done.stderr).strip()[-600:]))


def setup(p):
    if os.path.lexists(p.dir):
        refuse('%s exists: a run name is never used twice' % p.dir)
    os.mkdir(p.dir)
    for v in PORTS:
        os.mkdir(p.mnt(v))
        os.mkdir('%s/lab-%s' % (p.dir, v))
    with open(p.dir + '/run', 'x') as f:
        f.write(p.run + '\n')


KIND, VOLUME, SHA = 'm[0-9a-z]{1,3}-(?:%s)' % '|'.join(KINDS), '|'.join(PORTS), '[0-9a-f]{64}'
# action: (function, a pattern for each argument)
ACTIONS = {
    'setup': (setup,), 'clock': (clock,), 'ready': (ready, SHA), 'leave': (leave,), 'back': (back,),
    'stock': (lambda p, n, v: stock(p, int(n), v), '[1-9][0-9]?', VOLUME), 'burst': (burst, '[1-9][0-9]?', VOLUME), 'audit': (audit, VOLUME),
    'mount': (mount, VOLUME), 'umount': (umount, VOLUME), 'io': (io, VOLUME), 'works': (works, VOLUME),
    'begin': (begin, KIND, VOLUME), 'finish': (finish, KIND, VOLUME), 'verify': (verify, KIND, VOLUME),
    **{name: (lambda p, v, name=name: role(p, name, v), VOLUME) for name in ('stage', 'unstage', 'unstage-booted')},
}


def main(argv):
    os.umask(0o077)
    action, run, args = argv[0] if argv else '', argv[1] if len(argv) > 1 else '', argv[2:]
    want = ACTIONS.get(action, (None,))[1:]
    if not re.fullmatch(r'restart-pair-[0-9]{8}-r[0-9]{1,2}', run) or len(args) != len(want) or not all(map(re.fullmatch, want, args)):
        refuse('action, run or arguments: %r' % argv)
    if action not in ACTIONS and action != 'facts':
        refuse('action: %r' % action)
    guards()
    p = Pair(run)
    if action == 'facts':
        return facts(p)
    if action not in ('setup', 'clock'):
        p.ours()
    if action != 'clock':
        say('READ run', run)
        say('READ at %.3f' % time.time())
    try:
        ACTIONS[action][0](p, *args)
    except Exception as e:
        say('RESULT STOP %s: %s' % (action, e if isinstance(e, (Stop, OSError)) else repr(e)))
        return 1
    say('RESULT OK %s' % ' '.join([action] + [a for a in args if len(a) < 20]))
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
