#!/usr/bin/env python3
"""old-workspaces-pair-rocky.py (task fl5, D6): the Rocky side of the window on a local pair of VMs.

docs/lab/Old-workspaces-pair.md binds. Runs as root on Rocky, on stdin, called by
old-workspaces-pair-drive.py:

    ssh ... 'exec python3 -I - ACTION RUN [ARGS]' < tools/lab/old-workspaces-pair-rocky.py

  facts RUN          read-only: what the run needs; exit 1 on any BAD
  load RUN           read-only: the VM's load now, and the CPU time that its host took from it since boot
  setup RUN          the run's folder
  ready RUN SHA      check the uploaded hfs-lab and the client's files
  stage RUN          ask the daemon for the guest's stage, with this boot's own ID
  fill RUN           mount, write files until the smallest gets ENOSPC, unmount
  check RUN          mount, read every acknowledged file, unmount
  write RUN          mount, write small files and over older bytes until the server ends it, unmount
  reread RUN         mount, read each place that write went to, unmount
  unstage RUN        give the stage back; refused while something is mounted

A file counts as acknowledged once its fsync and its close have returned. Then its name,
size and SHA-256 go into DIR/acknowledged.txt, on Rocky's own disk. The lines of fill and check:

  FILE name size sha256    acknowledged, or as read back
  REFUSED name size ENOSPC never acknowledged; what is there of it stays
  UNREAD name why          it could not be read, or has another length
  EXTRA name               a name that neither fill nor write made

Those of write and reread, for N bytes at an offset of a file:
  WROTE n name offset size sha256       write n was acknowledged, in that order
  CUT n name offset size sha256 error   the one after the last: it was not. Nobody knows what is there of it
  BACK name offset size sha256          as read back, also where the one that failed went. In place of the hash
                                        unread:ERROR, or unread:length=N for a new file of N bytes
  READ first SECONDS                    when write 0 was acknowledged
  READ cut SECONDS                      when that error came

The first lines are "READ run RUN" and "READ clock SECONDS". Every action refuses a machine that is
no VM guest or does not say so, and all but facts one that has not the wire's address. The last line is
"RESULT OK ..." or "RESULT STOP ...". This side does not compare: the judge does.
The mount is hard, as in the NFS6 profile, and is there only during fill, check, write and reread. If it cannot
be taken away it stays, the run stops, and a person looks.
Exit: 0 done, 1 a check failed or STOP, 2 refused.
"""
import errno
import hashlib
import os
import re
import shutil
import subprocess
import sys
import time

ROOT = ''  # the tests' own
SERVER, CLIENT, PORT = '10.99.0.1', '10.99.0.2', 32049
OPTIONS = ('vers=3,proto=tcp,port=%d,mountport=%d,mountproto=tcp,nolock,hard,timeo=600,retrans=2,'
           'actimeo=1,lookupcache=positive' % (PORT, PORT))
# In turn, until one gets ENOSPC: then only smaller ones follow. About 240 KiB for each file.
SIZES = (1048576, 16384, 131072, 4096, 4096, 300001)
MOST = 4000  # files; far more than fit, so a volume that never gets full ends the run
PIECE = 65536
# write: in place, over one file of 64 blocks, and each fourth write a new file. At first with a pause, so that
# the volume does not grow much until the index has some of it, and then without one, so that the kill, some 80 s
# after the first write, comes in the middle of one.
BLOCK, BLOCKS, NEW_SIZE = 4096, 64, 16384
SLOW_S, PAUSE_S = 70, 0.2
WRITE_S, WRITE_MOST = 300, 20000  # nothing ended the writes: the run stops


class Stop(Exception):
    pass


class Pair:
    def __init__(self, run):
        self.run, self.dir = run, ROOT + '/var/tmp/hfs-' + run
        self.mnt, self.kept, self.wrote = self.dir + '/mnt', self.dir + '/acknowledged.txt', self.dir + '/written.txt'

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


def mounted(point):
    """Whether something is mounted at point, from the kernel's own table: no call that a dead server holds up."""
    with open('/proc/self/mountinfo') as f:
        return any(line.split()[4] == point for line in f)


# --- the mount ---------------------------------------------------------------------------------

def mount(p):
    if mounted(p.mnt):
        raise Stop('%s is mounted already' % p.mnt)
    done = subprocess.run(['timeout', '60', 'mount', '-t', 'nfs', '-o', OPTIONS, SERVER + ':/', p.mnt], capture_output=True, text=True)
    if done.returncode or not mounted(p.mnt):
        raise Stop('mount ended with %d: %s' % (done.returncode, done.stderr.strip()[-300:]))


def unmount(p):
    """One normal umount; never forced or lazy."""
    done = subprocess.run(['timeout', '120', 'umount', p.mnt], capture_output=True, text=True)
    if done.returncode or mounted(p.mnt):
        raise Stop('A MOUNT IS LEFT at %s: umount ended with %d: %s' % (p.mnt, done.returncode, done.stderr.strip()[-300:]))


# --- fill -----------------------------------------------------------------------------------------

def write(path, data, offset=0, how=os.O_EXCL):
    """0 once all of data is durable at the server, or the error's number."""
    try:
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | how, 0o600)
    except OSError as e:
        return e.errno
    failed = 0
    try:
        at = 0
        os.lseek(fd, offset, os.SEEK_SET)
        while at < len(data):
            at += os.write(fd, data[at:at + PIECE])
        os.fsync(fd)
    except OSError as e:
        failed = e.errno
    try:
        os.close(fd)
    except OSError as e:
        failed = failed or e.errno
    return failed


def fill(p):
    """Writes until a file of the smallest size gets ENOSPC."""
    sizes, i, count, total = list(SIZES), 0, 0, 0
    with open(p.kept, 'x') as kept:
        while sizes:
            if i == MOST:
                raise Stop('the volume is not full after %d files' % i)
            size = sizes[i % len(sizes)]
            name = 'f%05d-%d' % (i, size)
            data = hashlib.shake_128(('%s %s' % (p.run, name)).encode()).digest(size)
            failed = write(p.mnt + '/' + name, data)
            i += 1
            if failed == errno.ENOSPC:
                say('REFUSED', name, size, 'ENOSPC')
                sizes = [s for s in sizes if s < size]
                continue
            if failed:
                raise Stop('writing %s: %s' % (name, errno.errorcode.get(failed, failed)))
            line = '%s %d %s' % (name, size, hashlib.sha256(data).hexdigest())
            kept.write(line + '\n')
            kept.flush()
            os.fsync(kept.fileno())
            count, total = count + 1, total + size
            say('FILE', line)
    return '%d files, %d bytes acknowledged' % (count, total)


# --- write, until the server ends it ------------------------------------------------------------------

def place(n):
    """(name, offset, size) of write n."""
    if n < BLOCKS or n % 4:
        return 'wblocks', (n if n < BLOCKS else n * 7 % BLOCKS) * BLOCK, BLOCK
    return 'w%05d' % n, 0, NEW_SIZE


def write_on(p):
    began, n = time.time(), 0
    with open(p.wrote, 'x') as kept:
        while True:
            if n == WRITE_MOST or time.time() - began > WRITE_S:
                raise Stop('nothing ended the writes: %d in %d s' % (n, time.time() - began))
            name, offset, size = place(n)
            data = hashlib.shake_128(('%s %s %d' % (p.run, name, n)).encode()).digest(size)
            line = '%d %s %d %d %s' % (n, name, offset, size, hashlib.sha256(data).hexdigest())
            failed = write(p.mnt + '/' + name, data, offset, 0 if name == 'wblocks' else os.O_EXCL)
            if failed:
                say('CUT', line, errno.errorcode.get(failed, failed))
                say('READ cut', int(time.time()))
                return '%d writes acknowledged' % n
            kept.write(line + '\n')
            kept.flush()
            os.fsync(kept.fileno())
            say('WROTE', line)
            if n == 0:
                say('READ first', int(time.time()))
            n += 1
            time.sleep(PAUSE_S if time.time() - began < SLOW_S else 0)


def written(p):
    """The places of all writes, in their order: those of the acknowledged ones, and last that of the one that failed."""
    with open(p.wrote) as f:
        places = [line.split()[1:4] for line in f]
    return [(name, int(offset), int(size)) for name, offset, size in places] + [place(len(places))]


def reread(p):
    """Each place that a write went to, once."""
    places = dict.fromkeys(written(p))
    for name, offset, size in places:
        path = p.mnt + '/' + name
        try:
            if name == 'wblocks':
                with open(path, 'rb', buffering=0) as f:
                    said = hashlib.sha256(os.pread(f.fileno(), size, offset)).hexdigest()
            else:
                there = os.stat(path).st_size
                said = digest(path, size) if there == size else 'unread:length=%d' % there
        except (OSError, Stop) as e:
            said = 'unread:' + (errno.errorcode.get(e.errno, str(e.errno)) if isinstance(e, OSError) else 'length')
        say('BACK', name, offset, size, said)
    return '%d places read' % len(places)


# --- check ----------------------------------------------------------------------------------------

def digest(path, size):
    """The SHA-256 of exactly size bytes. It never reads more than one byte beyond them."""
    h, left = hashlib.sha256(), size
    with open(path, 'rb', buffering=0) as f:
        while left:
            data = f.read(min(left, PIECE))
            if not data:
                raise Stop('it ends %d bytes early' % left)
            h.update(data)
            left -= len(data)
        if f.read(1):
            raise Stop('it is longer than %d bytes' % size)
    return h.hexdigest()


def check(p):
    with open(p.kept) as f:
        files = [line.split() for line in f.read(1 << 20).splitlines()]
    unread = 0
    for name, size, _ in files:
        try:
            say('FILE', name, size, digest(p.mnt + '/' + name, int(size)))
        except (OSError, Stop) as e:
            unread += 1
            say('UNREAD', name, errno.errorcode.get(e.errno, e.errno) if isinstance(e, OSError) else str(e))
    ours = {name for name, _, _ in written(p)} if os.path.exists(p.wrote) else set()
    for name in sorted(os.listdir(p.mnt)):
        if name not in ours and not re.fullmatch(r'f[0-9]{5}-[0-9]+', name):
            say('EXTRA', ascii(name))
    if unread:
        raise Stop('%d of %d files could not be read' % (unread, len(files)))
    return '%d files read' % len(files)


def with_mount(p, work):
    mount(p)
    try:
        said = work(p)
    finally:
        unmount(p)
    return said


# --- the rest -------------------------------------------------------------------------------------

def said_by(*command):
    """What a command prints; '' if it is not there or fails."""
    try:
        done = subprocess.run(command, capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.TimeoutExpired):
        return ''
    return '' if done.returncode else done.stdout.strip()


def guard():
    kind = said_by('systemd-detect-virt', '--vm')
    if kind in ('', 'none'):
        refuse('this machine is no VM guest, or systemd-detect-virt does not say so: %r' % kind)


def here():
    return ' %s/' % CLIENT in said_by('ip', '-o', '-4', 'addr', 'show')


def wire():
    """(whether the way to the server is the wire itself and from the wire's address, what ip says)."""
    way = said_by('ip', '-o', 'route', 'get', SERVER)
    return bool(way) and ' via ' not in way and (' src %s ' % CLIENT) in way + ' ', way or 'no answer'


def release():
    try:
        with open(ROOT + '/etc/os-release') as f:
            text = f.read(1 << 16)
    except OSError:
        return 'unknown'
    return ' '.join(re.findall(r'^(?:ID|VERSION_ID)="?([\w.]+)"?$', text, re.M))


def facts(p):
    missing = [c for c in ('mount', 'umount', 'mount.nfs', 'timeout', 'tar', 'ip') if not shutil.which(c)]
    disk = shutil.disk_usage(ROOT + '/var/tmp').free
    with open('/proc/self/mountinfo') as f:
        left = any(' %s:/' % SERVER in line for line in f)
    say('OK kernel', os.uname().release)
    system, (straight, way) = release(), wire()
    bad = 0
    for wrong, what in ((sorted(system.split()) != ['9.9', 'rocky'], 'release %s, want rocky 9.9' % system),
                        (missing, 'commands' + ''.join(' no-' + c for c in missing)), (os.path.lexists(p.dir), 'the run name is new'),
                        (not here(), '%s is here' % CLIENT), (not straight, '%s is on the wire, from %s: %s' % (SERVER, CLIENT, way)),
                        (disk < 1 << 29, '512 MiB are free in /var/tmp'), (left, 'nothing is mounted from %s' % SERVER)):
        say('BAD, not so:' if wrong else 'OK', what)
        bad = 1 if wrong else bad
    say('RESULT STOP facts: see BAD' if bad else 'RESULT OK facts')
    return bad


def load():
    """The load, and the stolen seconds: field 8 of the cpu line. FreeBSD does not count those."""
    with open('/proc/loadavg') as f:
        say('READ load', f.read(100).split()[0])
    with open('/proc/stat') as f:
        say('READ stolen', '%.2f' % (int(f.readline().split()[8]) / os.sysconf('SC_CLK_TCK')))
    return 0


def ready(p, sha):
    h = hashlib.sha256()
    with open(p.dir + '/hfs-lab', 'rb') as f:
        for data in iter(lambda: f.read(1 << 20), b''):
            h.update(data)
    if h.hexdigest() != sha:
        refuse('the uploaded binary differs')
    if not os.path.isfile(p.dir + '/guest/guest.json'):
        refuse("no client's files")
    os.chmod(p.dir + '/hfs-lab', 0o500)
    return 'ready'


def role(p, name):
    if mounted(p.mnt):
        raise Stop('%s is mounted' % p.mnt)
    env = dict(os.environ, HOMELABFS_LAB_ROLE=name, HOMELABFS_LAB_DIR=p.dir)
    done = subprocess.run([p.dir + '/hfs-lab', '-test.run=^TestGuestVMLab$', '-test.v', '-test.timeout=100s'],
                          env=env, cwd=p.dir, capture_output=True, text=True)
    said = [line for line in done.stdout.splitlines() if line.startswith('LAB ')]
    for line in said:
        say(line)
    if done.returncode or len(said) != 1:
        raise Stop('%s ended with %d: %s' % (name, done.returncode, (done.stdout + done.stderr).strip()[-600:]))
    return name


def setup(p):
    if os.path.lexists(p.dir):
        refuse('%s exists: a run name is never used twice' % p.dir)
    os.mkdir(p.dir)
    os.mkdir(p.mnt)
    with open(p.dir + '/run', 'x') as f:
        f.write(p.run + '\n')
    return 'setup'


ACTIONS = {
    'ready': ready,
    'stage': lambda p: role(p, 'stage'),
    'unstage': lambda p: role(p, 'unstage'),
    'fill': lambda p: with_mount(p, fill),
    'check': lambda p: with_mount(p, check),
    'write': lambda p: with_mount(p, write_on),
    'reread': lambda p: with_mount(p, reread),
}


def main(argv):
    os.umask(0o077)
    action, run, args = argv[0] if argv else '', argv[1] if len(argv) > 1 else '', argv[2:]
    if not re.fullmatch(r'old-pair-[0-9]{8}-r[0-9]{1,2}', run) or len(args) != (action == 'ready'):
        refuse('action, run or arguments: %r' % argv)
    if action not in ACTIONS and action not in ('facts', 'load', 'setup'):
        refuse('action: %r' % action)
    p = Pair(run)
    guard()
    if action != 'facts' and not here():
        refuse("%s is not here: this is not the pair's Rocky VM" % CLIENT)
    say('READ run', run)
    say('READ clock', int(time.time()))
    if action == 'facts':
        return facts(p)
    if action == 'load':
        return load()
    if action != 'setup':
        p.ours()
    try:
        said = setup(p) if action == 'setup' else ACTIONS[action](p, *args)
    except (Stop, OSError) as e:
        say('RESULT STOP %s: %s' % (action, e))
        return 1
    say('RESULT OK %s: %s' % (action, said))
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
