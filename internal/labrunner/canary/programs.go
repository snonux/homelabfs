package canary

// Programs for the client, which is Linux and has Python. Each exits with 0 only if all it says is so.

// acrossProgram writes at each of two mounts and reads at the other one. Given again it does the same with other contents.
const acrossProgram = `import os, sys, time
a, c = sys.argv[1:3]
for here, there, name in ((a, c, "through-a"), (c, a, "through-c")):
    text = ("%s %d\n" % (name, time.time_ns())).encode()
    fd = os.open(here + "/" + name, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o644)
    assert os.write(fd, text) == len(text)
    os.fsync(fd)
    os.close(fd)
    got = open(there + "/" + name, "rb").read()
    assert got == text, (name, text, got)
print("both ways")
`

// writerProgram changes names and files in one directory without an end, until the file of its second argument is there. Each change is one that
// fails, or shows, if it is done twice or told as not done. A round counts once its line is written.
const writerProgram = `import os, sys, time
d, stop = sys.argv[1:3]
os.mkdir(d)
def put(path, flags, data):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | flags, 0o644)
    assert os.write(fd, data) == len(data)
    os.fsync(fd)
    os.close(fd)
n = 0
while not os.path.exists(stop):
    os.mkdir(d + "/dir")
    put(d + "/new", os.O_EXCL, (b"round %d " % n) * 100)
    os.rename(d + "/new", d + "/saved")
    put(d + "/log", os.O_APPEND, b"%d\n" % n)
    os.rmdir(d + "/dir")
    print("ROUND %d %.3f" % (n, time.time()), flush=True)
    n += 1
    time.sleep(1)
print("ALL", n, flush=True)
`

// writerCheck compares the directory of the writer, which has ended, with what it said.
const writerCheck = `import os, sys
d, said = sys.argv[1], open(sys.argv[2]).read().split("\n")
assert said[-1] == "" and said[-2].startswith("ALL "), said[-2:]
n = int(said[-2][4:])
assert n > 0 and [l.split()[:2] for l in said[:-2]] == [["ROUND", str(i)] for i in range(n)]
assert sorted(os.listdir(d)) == ["log", "saved"], os.listdir(d)
assert open(d + "/log").read() == "".join("%d\n" % i for i in range(n))
assert open(d + "/saved", "rb").read() == (b"round %d " % (n - 1)) * 100
print("WHOLE", n)
`

// holderProgram is the client of a node that is fenced: it has a file open and locked, another one mapped, and never opens them again. Each second
// it writes a number into both, and says so once the node confirmed it. It reads the open file past its own cache. What fails it says and goes on.
const holderProgram = `import errno, fcntl, mmap, os, signal, sys, time
d = sys.argv[1]
os.mkdir(d)
def say(*a):
    print(*a, "%.3f" % time.time(), flush=True)
def new(name):
    fd = os.open(d + "/" + name, os.O_RDWR | os.O_CREAT | os.O_EXCL, 0o644)
    os.write(fd, b"%015d\n" % 0 + b"." * 4080)
    os.fsync(fd)
    return fd
fd, other = new("open"), new("mapped")
fcntl.flock(fd, fcntl.LOCK_EX)
page = mmap.mmap(other, 4096)
where = os.open(d, os.O_RDONLY)
os.fsync(where)
say("HOLDS", 0)
def write(n):
    assert os.pwrite(fd, b"%015d\n" % n, 0) == 16
    os.fsync(fd)
def store(n):
    page[:16] = b"%015d\n" % n
    page.flush()
def read(n):
    os.posix_fadvise(fd, 0, 0, os.POSIX_FADV_DONTNEED)
    return int(os.pread(fd, 16, 0))
# One process for each: a hard mount holds the one whose call gets no answer, and not the two others.
for what, f in (("WRITE", write), ("STORE", store), ("READ", read)):
    if os.fork() == 0:
        n = 1
        while True:
            say("SENT" + what, n)
            try:
                got = f(n)
                say(what, n, *([] if got is None else [got]))
            except OSError as e:
                say("FAIL" + what, n, errno.errorcode.get(e.errno, e.errno))
            n += 1
            time.sleep(1)
for _ in range(3):
    if os.WTERMSIG(os.wait()[1]) == signal.SIGBUS: # so a mapped page says that its node did not take it
        say("FAILSTORE", 0, "SIGBUS")
`

// holderCheck looks through another node at what the holder left. Arguments: the directory there, what the holder said, and three files with a time.
// Behind the first one A confirmed once more and was then cut off, so each kind has a later call without an answer, or with an error. Since the
// second one no write may have been confirmed to it, and since the third one no read. Between the two nobody writes anywhere, so a read
// of the old owner is not stale yet. Each file has its last confirmed number, or a later one that was sent.
const holderCheck = `import sys
d, said = sys.argv[1], [l.split() for l in open(sys.argv[2])]
cut, stopped, over = (float(open(name).read()) for name in sys.argv[3:6])
assert said[0][0] == "HOLDS" and cut < stopped < over
kinds = [a + b for a in ("", "SENT", "FAIL") for b in ("WRITE", "STORE", "READ")]
foreign = [l for l in said[1:] if l[:1] == [] or l[0] not in kinds]
assert not foreign, ("the client did not work to the end", foreign[:3])
for what in ("WRITE", "STORE", "READ"):
    last = {k: [l for l in said if l[0] == k + what][-1:] for k in ("", "SENT")}
    assert last[""] and float(last[""][0][-1]) > cut, ("nothing was confirmed right before the cut", what)
    assert float(last["SENT"][0][-1]) > cut and int(last["SENT"][0][1]) > int(last[""][0][1]), ("no call met the cut", what)
for what, mark in (("WRITE", stopped), ("STORE", stopped), ("READ", over)):
    late = [l for l in said if l[0] == what and float(l[-1]) > mark]
    assert not late, ("confirmed behind the stop", late[:3])
wrote, asked = 0, 0
for l in said:
    if l[0] == "WRITE":
        wrote = int(l[1])
    elif l[0] == "SENTREAD":
        asked = wrote
    elif l[0] == "READ":
        assert int(l[2]) >= asked, ("a read of less than was confirmed before it was sent", asked, l)
for name, what in (("open", "WRITE"), ("mapped", "STORE")):
    done = [int(l[1]) for l in said if l[0] == what]
    sent = [int(l[1]) for l in said if l[0] == "SENT" + what]
    has = open(d + "/" + name, "rb").read()
    n = int(has[:16])
    assert len(has) == 4096 and has[16:] == b"." * 4080
    assert done and n >= done[-1] and n in sent, (name, n, done[-1:], sent[-1:])
    print("HAS", name, n, "confirmed", done[-1], "sent", sent[-1])
`

// treeProgram makes what a restore has to bring back: kinds, owners, modes, times, links, names, a hole. The whole of it is under 20 KiB, as the
// volume has 64 KiB with its receipts.
const treeProgram = `import os, sys
os.chdir(sys.argv[1])
os.umask(0)
os.makedirs("deep/er", 0o750)
def write(name, data, mode, uid, gid):
    with open(name, "wb") as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())
    os.chown(name, uid, gid)
    os.chmod(name, mode)
write("tool", b"#!/bin/sh\n", 0o4755, 0, 0)
write("deep/random", bytes((i * i * 7 + i // 251) % 256 for i in range(9000)), 0o640, 1234, 5678)
write("deep/er/holes", b"\0" * 3000 + b"end", 0o600, 65534, 65534)
write("empty", b"", 0, 1234, 0)
write("two words\nand lines", b"name", 0o644, 0, 0)
os.link("deep/random", "again")
os.symlink("../../etc/passwd", "away")
os.chown("deep/er", 1234, 5678)
os.chmod("deep/er", 0o1770)
os.utime("empty", ns=(10**18, 10**18 + 5))
os.utime("deep/er", ns=(10**18, 10**18))
for d in ("deep", "deep/er", "."):
    fd = os.open(d, os.O_RDONLY)
    os.fsync(fd)
    os.close(fd)
print("made")
`

// witnessProgram writes down everything of a mount, one object of JSON, by the names from its top.
const witnessProgram = `import hashlib, json, os, stat, sys
os.chdir(sys.argv[1])
names = ["."]
for at, dirs, files in os.walk("."):
    names += [os.path.normpath(os.path.join(at, n)) for n in dirs + files]
out, first = {}, {}
for n in sorted(names):
    s = os.lstat(n)
    e = {"mode": stat.S_IMODE(s.st_mode), "uid": s.st_uid, "gid": s.st_gid, "modified": s.st_mtime_ns}
    if stat.S_ISDIR(s.st_mode):
        e["kind"] = "directory"
    elif stat.S_ISLNK(s.st_mode):
        e["kind"], e["target"] = "symlink", os.readlink(n)
    else:
        e["kind"], e["sha256"] = "file", hashlib.sha256(open(n, "rb").read()).hexdigest()
        e["same"] = first.setdefault(s.st_ino, n) if s.st_nlink > 1 else ""
    out[n] = e
print(json.dumps(out))
`

// writeProgram writes one new file and has it confirmed.
const writeProgram = `import os, sys, time
path = sys.argv[1]
start = time.time()
fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o644)
os.write(fd, b"behind the set\n")
os.fsync(fd)
os.close(fd)
print("confirmed after %.1f s" % (time.time() - start))
`
