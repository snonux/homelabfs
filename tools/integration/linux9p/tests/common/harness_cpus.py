# SPDX-License-Identifier: GPL-2.0-only
"""Choose the CPUs a guest harness pins its host test process to (du4).

controlled_received/run.py used to pin itself (and so go test -race and the
consumer) to the first two allowed CPUs, which are 0-1 from a normal shell.
cr4 showed that any other load there (another harness pinned the same way,
the GNOME indexer, other sessions) starves the -race provider stage, so
lib9p's 1 s WAIT window is missed. The harness now samples /proc/stat for a
short time and takes the least busy allowed, online CPUs on distinct
physical cores, counting a busy SMT sibling against its core because it
slows the CPU without showing in that CPU's own busy time.

HFS_HARNESS_CPUS (a kernel CPU list such as "0-1") overrides the choice;
"0-1" restores the old pinning on a normal shell.

choose_cpus is pure; the readers take their /proc and /sys roots and
pick_cpus takes its sleep, so the tests use fake trees.

bv4: every runner under tests/ that pins calls pin_harness, which chooses,
pins, writes harness-cpus.json and prints the log line. No runner sets the
affinity itself any more (harness_cpus_test.py scans for that).
"""
import json
import os
from pathlib import Path
import time

OVERRIDE = "HFS_HARNESS_CPUS"
RULE = "least busy CPUs on distinct cores"
NO_CHOICE = "every allowed CPU"  # no more candidates than CPUs wanted
RECORD = "harness-cpus.json"  # the choice, in the runner's output directory
UNKNOWN_BUSY = 1.0  # a CPU without a load figure is treated as saturated


def cpu_list(text):
    """Parse a kernel CPU list such as "0-1,4" strictly; ValueError if bad."""
    cpus = []
    for part in text.strip().split(","):
        low, dash, high = part.partition("-")
        if not low.isdecimal() or (dash and not high.isdecimal()):
            raise ValueError(f"bad CPU list {text!r}")
        first, last = int(low), int(high if dash else low)
        if last < first:
            raise ValueError(f"bad CPU list {text!r}")
        cpus.extend(range(first, last + 1))
    return cpus


def format_cpu_list(cpus):
    """Format CPU numbers as a kernel CPU list ("0-2,5")."""
    ranges, cpus = [], sorted(set(cpus))
    for cpu in cpus:
        if ranges and ranges[-1][1] == cpu - 1:
            ranges[-1][1] = cpu
        else:
            ranges.append([cpu, cpu])
    return ",".join(str(a) if a == b else f"{a}-{b}" for a, b in ranges)


def choose_cpus(allowed, cores, busy, override=None, count=2):
    """Return the sorted CPUs to pin to.

    allowed: candidate CPUs (affinity and online). cores: {cpu: CPUs of its
    physical core}; a CPU missing there is its own core. busy: {cpu: busy
    fraction over the sample}; a missing CPU counts as saturated. override:
    an explicit CPU list, used as given if every CPU in it is allowed.

    Without an override, CPUs are ranked by their core's mean busy fraction
    (siblings included, allowed or not), then their own, then their number,
    and taken greedily one per core. Only if there are fewer cores than count
    are further CPUs of already used cores added in the same order.
    """
    allowed = set(allowed)
    if not allowed:
        raise ValueError("no allowed CPU to pin to")
    if override is not None:
        chosen = set(cpu_list(override))
        if not chosen <= allowed:
            raise ValueError(f"{OVERRIDE}={override.strip()} names CPUs outside "
                             f"the allowed {format_cpu_list(allowed)}")
        return sorted(chosen)

    def core(cpu):
        return tuple(sorted(cores.get(cpu, (cpu,))))

    def core_busy(cpu):
        members = core(cpu)
        return sum(busy.get(m, UNKNOWN_BUSY) for m in members) / len(members)

    ranked = sorted(allowed, key=lambda cpu: (core_busy(cpu), busy.get(cpu, UNKNOWN_BUSY), cpu))
    chosen, used = [], set()
    for cpu in ranked:
        if len(chosen) < count and core(cpu) not in used:
            chosen.append(cpu)
            used.add(core(cpu))
    for cpu in ranked:
        if len(chosen) < count and cpu not in chosen:
            chosen.append(cpu)
    return sorted(chosen)


def read_online(sys_root):
    """Online CPUs from <sys>/devices/system/cpu/online."""
    return set(cpu_list((Path(sys_root) / "devices/system/cpu/online").read_text()))


def read_cores(sys_root, cpus):
    """{cpu: CPUs of its core} from topology core_cpus_list (older kernels:
    thread_siblings_list); CPUs without either file are left out."""
    cores = {}
    for cpu in cpus:
        topology = Path(sys_root) / f"devices/system/cpu/cpu{cpu}/topology"
        for name in ("core_cpus_list", "thread_siblings_list"):
            try:
                cores[cpu] = tuple(cpu_list((topology / name).read_text()))
                break
            except (OSError, ValueError):
                continue
    return cores


def read_stat(proc_root):
    """{cpu: (busy ticks, total ticks)} from <proc>/stat. Busy excludes idle
    and iowait, as in host_test.go.txt's cpuTicks."""
    ticks = {}
    for line in (Path(proc_root) / "stat").read_text().splitlines():
        fields = line.split()
        name = fields[0][3:] if fields and fields[0].startswith("cpu") else ""
        if not name.isdecimal() or len(fields) < 9:
            continue
        values = [int(v) for v in fields[1:9]]  # user nice system idle iowait irq softirq steal
        ticks[int(name)] = (sum(values) - values[3] - values[4], sum(values))
    return ticks


def busy_between(before, after):
    """{cpu: busy fraction} between two read_stat samples. A CPU missing in
    either sample or whose counters did not advance is left out (unknown)."""
    busy = {}
    for cpu, (busy_after, total_after) in after.items():
        if cpu not in before:
            continue
        busy_delta, total_delta = busy_after - before[cpu][0], total_after - before[cpu][1]
        if total_delta > 0 and 0 <= busy_delta <= total_delta:
            busy[cpu] = busy_delta / total_delta
    return busy


def pick_cpus(affinity, env=os.environ, proc_root="/proc", sys_root="/sys",
              sample=1.0, sleep=time.sleep, count=2):
    """Choose CPUs from affinity and return the choice as a JSON-able dict
    (cpus, rule, candidates, sample_seconds, busy and core busy percent)."""
    try:
        candidates = set(affinity) & read_online(sys_root)
    except (OSError, ValueError):
        candidates = set(affinity)
    cores = read_cores(sys_root, candidates)
    override = env.get(OVERRIDE)
    busy, seconds, rule = {}, 0.0, RULE
    if override is not None:
        rule = f"{OVERRIDE}={override.strip()}"
    elif len(candidates) <= count:
        # Nothing to choose (bv4): a build.py started by an already pinned
        # run.py inherits its CPUs, and a sample would only cost time.
        rule = NO_CHOICE
    else:
        before = read_stat(proc_root)
        sleep(sample)
        busy, seconds = busy_between(before, read_stat(proc_root)), sample
    cpus = choose_cpus(candidates, cores, busy, override, count)

    def percent(value):
        return round(100 * value, 1)

    def core_mean(cpu):
        members = cores.get(cpu, (cpu,))
        return sum(busy.get(m, UNKNOWN_BUSY) for m in members) / len(members)

    return dict(
        cpus=cpus, rule=rule, candidates=format_cpu_list(candidates), sample_seconds=seconds,
        busy_percent={str(c): percent(busy[c]) for c in cpus if c in busy},
        core_busy_percent={str(c): percent(core_mean(c)) for c in cpus} if busy else {})


def pin_harness(output=None, getaffinity=None, setaffinity=None, log=None, **pick):
    """Pin this process to the chosen CPUs and record the choice (bv4).

    The one call every runner under tests/ pins through, so none of them
    carries its own rule: harness_cpus_test.py fails if a script there
    touches the affinity itself. Children inherit the affinity.

    output: an existing directory that gets harness-cpus.json; None writes
    no file (the build.py helpers, whose output directory is a build
    product). The describe() line goes to log, by default stdout. pick is
    passed to pick_cpus (env, proc_root, sys_root, sample, sleep, count);
    getaffinity and setaffinity default to os.sched_*affinity and exist for
    the tests. A bad HFS_HARNESS_CPUS raises ValueError before anything is
    pinned. Returns the choice dict.
    """
    choice = pick_cpus((getaffinity or os.sched_getaffinity)(0), **pick)
    (setaffinity or os.sched_setaffinity)(0, choice["cpus"])
    if output is not None:
        (Path(output) / RECORD).write_text(json.dumps(choice, indent=2) + "\n")
    if log is None:
        print(describe(choice), flush=True)
    else:
        log(describe(choice))
    return choice


def describe(choice):
    """The one log line that records the choice and its load.

    Under the override no sample is taken and nothing is said about load. A
    sample in which no CPU's counters advanced gives no load figure at all,
    so the choice fell back to the lowest CPU numbers; the line says so
    (bv4), otherwise it would read like a choice made on measured load.
    """
    line = (f"harness cpus: pinned to {format_cpu_list(choice['cpus'])} ({choice['rule']}, "
            f"from {choice['candidates']}")
    if choice["sample_seconds"]:
        line += f" over {choice['sample_seconds']} s"
    line += ")"
    if choice["core_busy_percent"]:
        line += "; busy % " + ", ".join(
            f"cpu{c} {choice['busy_percent'].get(str(c), 'unknown')} "
            f"(core {choice['core_busy_percent'][str(c)]})" for c in choice["cpus"])
    elif choice["sample_seconds"]:  # sampled, but no counter advanced
        line += "; load unknown: no CPU counters advanced"
    return line
