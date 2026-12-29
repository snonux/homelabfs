#!/usr/bin/env python3
"""cl5_cuts.py: journal-repair-tail behind power cuts on FreeBSD's ZFS (task cl5).

One run of the program in a test VM (tools/cloud/vm.sh) is recorded with all its writes and
flushes; then any number of power cuts is taken from that record (disk_log.py), and each
disk is imported, checked, repaired and started again in a VM. The two halves of the test
are in internal/daemoncli/cl5_cut_disk_test.go, which says what must hold.

  cl5_cuts.py prepare VM [VM...]   give each VM the two extra disks and start it
  cl5_cuts.py record VM --run RUN [--storm]
                                   build the test, run its first half on the recorded disk (once
                                   for each prepare) and keep the record as RUN.
                                   --storm: the pool is synced without a pause meanwhile, so that
                                   transaction groups end within writes and leave half frames
  cl5_cuts.py look VM [VM...] --run RUN [--cuts N] [--seed S] [--steps A,B] [--peek]
                                   N cuts, shared among the VMs; exit 1 if one is red. --steps:
                                   only within these steps of the test. --peek: no repair and no
                                   start, a few seconds for each cut
  cl5_cuts.py one VM ENTRY MODE --run RUN
                                   one cut again, kept or dropped, with all that the test says

It touches no lab. Files: HFS_CL5_CUTS (default ~/hfs-cl5-cuts). The disk of a red cut stays there.
"""
import argparse
import collections
import concurrent.futures
import fcntl
import json
import os
import pathlib
import random
import shutil
import subprocess
import sys
import threading
import time

from disk_log import Disks, DiskLog

ROOT = pathlib.Path(__file__).resolve().parents[2]
VM = ROOT / "tools/cloud/vm.sh"
HERE = pathlib.Path(os.environ.get("HFS_CL5_CUTS", pathlib.Path.home() / "hfs-cl5-cuts"))
SIZE = 4 << 30
# In the guest: the recorded disk and the one of the cuts, behind the system's and hfsdata0's.
RECORDED, CUT, POOL = "vtbd2", "vtbd3", "hfscut"
TEST = "/root/daemoncli.test -test.run '^TestCl5CutDisk$' -test.v -test.timeout 20m"
ADDRESSES = "for a in 127.0.0.2 127.0.1.20 127.0.1.21 127.0.1.22; do ifconfig lo0 alias $a/32; done"
LOCK = threading.Lock()  # of the counts
LOCKS = []  # of the VMs, held until the end
# Where most of what can go wrong is: within a write, a repair, a start and a stop.
WEIGHTS = {"writing": 5, "starting": 4, "fixing": 5, "stopping": 3, "stopped": 2, "torn": 1, "fixed": 1, "written": 1, "started": 1,
           "noting": 4, "noted": 2}


def vm(*args, **kw):
    return subprocess.run([str(VM), *args], text=True, capture_output=True, **kw)


def on(name, command, stdin=None, check=True, timeout=1500):
    done = vm("ssh", name, command, input=stdin, timeout=timeout)
    if check and done.returncode:
        raise SystemExit(f"{name}: {command}\n{done.stdout[-3000:]}{done.stderr[-3000:]}")
    return done


def disk(name):
    return HERE / f"{name}.cut.img"


def prepare(names):
    if up := set(names) & {line.split()[0] for line in vm("list").stdout.splitlines() if "running" in line}:
        raise SystemExit(f"stop first (vm.sh stop), their disks are in use: {', '.join(sorted(up))}")
    for name in names:
        for f in (HERE / f"{name}.rec.img", disk(name)):
            with open(f, "wb") as out:
                out.truncate(SIZE)
        log = HERE / f"{name}.log"
        log.write_bytes(b"")
        extra = (f"-blockdev driver=blklogwrites,node-name=rec,file.driver=file,file.filename={HERE}/{name}.rec.img,"
                 f"log.driver=file,log.filename={log},log-sector-size=512 -device virtio-blk-pci,drive=rec,addr=0x1c "
                 f"-blockdev driver=file,node-name=cut,filename={disk(name)} -device virtio-blk-pci,drive=cut,addr=0x1d")
        started = vm("start", name, env={**os.environ, "HFS_VM_ARGS": extra})
        if started.returncode:
            raise SystemExit(started.stdout + started.stderr)
        on(name, ADDRESSES)
        print(f"{name} is up")


def lock(names):
    """One campaign at a time for each VM: its disks are written from here."""
    held = [open(HERE / f"{name}.lock", "w") for name in names]
    for name, f in zip(names, held):
        try:
            fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise SystemExit(f"{name} is in use by another run of this script") from None
    return held


def install(names):
    binary = HERE / f"{names[0]}.daemoncli.test"
    subprocess.run(["go", "test", "-c", "-o", str(binary), "./internal/daemoncli"], cwd=ROOT, check=True,
                   env={**os.environ, "GOOS": "freebsd", "GOARCH": "amd64", "CGO_ENABLED": "0"})
    for name in names:
        with open(binary, "rb") as f:
            subprocess.run([str(VM), "ssh", name, "cat > /root/daemoncli.test && chmod 700 /root/daemoncli.test"], stdin=f, check=True)


def record(name, run, storm):
    install([name])
    load = f"(while zpool sync {POOL}; do :; done) & busy=$!;" if storm else "true & busy=$!;"
    on(name, f"set -e; gpart create -s gpt {RECORDED}; gpart add -t freebsd-zfs -a 1m -s 3g {RECORDED}; gpart add -t freebsd-swap -a 1m -s 64m {RECORDED};"
             f"zpool create -o ashift=12 -O atime=off -m /cl5 {POOL} {RECORDED}p1; chmod 700 /cl5")
    began = time.time()
    done = on(name, f"{load} HFS_CL5_CUT=work HFS_CL5_DIR=/cl5 HFS_CL5_DATASET={POOL} HFS_CL5_MARKS=/dev/{RECORDED}p2 {TEST}; rc=$?; kill $busy 2>/dev/null; wait; exit $rc", check=False)
    print(done.stdout[-6000:], done.stderr[-2000:], f"exit {done.returncode}, {time.time() - began:.0f} s")
    on(name, f"zpool export {POOL}")
    log = DiskLog(HERE / f"{name}.log")
    print(f"{len(log.entries)} entries, {len(log.flushes)} flushes, marks {collections.Counter(m['do'] for _, m in log.marks)}")
    if done.returncode or not log.marks or log.marks[-1][1]["do"] != "end":
        raise SystemExit("the recorded run is not whole")
    shutil.copy(HERE / f"{name}.log", HERE / f"{run}.log")


def choose(log, count, seed, only):
    """count cuts, spread over the steps by WEIGHTS, both kinds of disk in turn."""
    weights = {s: w for s, w in WEIGHTS.items() if not only or s in only.split(",")}
    steps = collections.defaultdict(list)
    for (i, m), (j, _) in zip(log.marks, log.marks[1:]):
        steps[m["do"]].append(range(i + 1, j + 1))
    dice, out, total = random.Random(seed), set(), sum(weights[s] for s in steps if s in weights)
    for step, weight in weights.items():
        for _ in range(round(count * weight / total) if step in steps else 0):
            cut = dice.choice(dice.choice(steps[step]))
            out.add((cut, "kept" if len(out) % 2 else "dropped"))
    return sorted(out)


def choose_before_sync(log):
    """One cut in each write of a frame, before the last write of its sync. The log of the pool does not have the
    frame yet, so what is there of it was taken along by a transaction group that ended within the write."""
    out = []
    for (i, m), (j, _) in zip(log.marks, log.marks[1:]):
        flushes = [f for f in log.flushes if i < f < j]
        if m["do"] == "writing" and flushes:
            writes = [e for e in range(i + 1, flushes[-1]) if log.entries[e].size]
            out += [(writes[-1], "kept")] if writes else []
    return out


def look(name, log, disks, cut, mode, v):
    """One cut. Returns whether it is green, one line, and all that the test said."""
    target = os.open(disk(name), os.O_RDWR)
    try:
        lost = disks.build(cut, mode, target, v.seed)
    finally:
        os.close(target)
    marks = "".join(json.dumps(m) + "\n" for m in log.marks_before(cut))
    done = on(name, f"cat > /root/marks; true > /dev/{CUT}; zpool import -f -o cachefile=none -d /dev/{CUT}p1 {POOL} || exit 90;"
                    f"HFS_CL5_CUT={'peek' if v.peek else 'look'} HFS_CL5_DIR=/cl5 HFS_CL5_MARKS=/root/marks {TEST} 2>&1; rc=$?; zpool export -f {POOL} || exit 91; exit $rc",
              stdin=marks, check=False)
    said = done.stdout + done.stderr
    line = next((text.split("LOOK ")[1] for text in said.splitlines() if "LOOK " in text), "no answer")
    before = log.marks_before(cut)
    whole = line.startswith(f'last mark "{before[-1]["do"]}"') if before else line == "before the beginning"
    return done.returncode == 0 and whole, f"{cut} {mode}, {lost} writes lost: {line}", said


def outcome(line):
    """What a green cut has shown: not every one had a repair."""
    for text in ("before the beginning", "only a peek", 'refused "Z1"', 'refused "a start that did not note itself"'):
        if text in line:
            return text
    return "repaired" if "{" in line else "nothing to repair"


def share(name, cuts, v, found):
    log = DiskLog(HERE / f"{v.run}.log")
    disks = Disks(log, HERE / f"{name}.base.img", SIZE)
    # All VMs take from one list, in its order: a disk is built from the one before it.
    while True:
        try:
            cut, mode = cuts.popleft()
        except IndexError:
            return
        green, line, said = look(name, log, disks, cut, mode, v)
        print("ok " if green else "RED", name, line, flush=True)
        with LOCK:
            found[outcome(line) if green else "red"] += 1
        if not green:
            (HERE / f"red-{v.run}-{cut}-{mode}.txt").write_text(said)
            subprocess.run(["cp", "--sparse=always", disk(name), HERE / f"red-{v.run}-{cut}-{mode}.img"], check=True)


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("do", choices=("prepare", "record", "look", "one"))
    p.add_argument("args", nargs="+")
    p.add_argument("--cuts", type=int, default=60)
    p.add_argument("--seed", type=int, default=1)
    p.add_argument("--run", help="the name of a recorded run")
    p.add_argument("--steps", help="only these steps, with commas between them")
    p.add_argument("--first", type=int, default=0, help="only the cuts at this entry and behind it, to go on with a campaign")
    p.add_argument("--last", type=int, default=sys.maxsize, help="only the cuts at this entry and before it")
    p.add_argument("--before-sync", action="store_true", help="in place of --cuts: one cut in each write of a frame, just before it is synced")
    p.add_argument("--peek", action="store_true")
    p.add_argument("--storm", action="store_true")
    v = p.parse_args()
    if v.do != "prepare" and not v.run:
        p.error("--run is missing")
    if wrong := set(v.steps.split(",") if v.steps else ()) - set(WEIGHTS):
        p.error(f"no such steps: {', '.join(sorted(wrong))}")
    HERE.mkdir(parents=True, exist_ok=True)
    LOCKS.extend(lock(v.args if v.do in ("prepare", "look") else v.args[:1]))
    if v.do == "prepare":
        prepare(v.args)
    elif v.do == "record":
        record(v.args[0], v.run, v.storm)
    elif v.do == "one":
        name, cut, mode = v.args
        install([name])
        log = DiskLog(HERE / f"{v.run}.log")
        green, line, said = look(name, log, Disks(log, HERE / f"{name}.base.img", SIZE), int(cut), mode, v)
        print(said, line)
        return 0 if green else 1
    else:
        install(v.args)
        log = DiskLog(HERE / f"{v.run}.log")
        cuts = collections.deque(c for c in (choose_before_sync(log) if v.before_sync else choose(log, v.cuts, v.seed, v.steps)) if v.first <= c[0] <= v.last)
        if not cuts:
            p.error("no cuts to look at")
        found = collections.Counter()
        with concurrent.futures.ThreadPoolExecutor(len(v.args)) as pool:
            list(pool.map(lambda name: share(name, cuts, v, found), v.args))
        print(f"{sum(found.values())} cuts, {found['red']} red: {dict(found)}")
        return 1 if found["red"] else 0
    return 0


if __name__ == "__main__":
    sys.exit(main())
