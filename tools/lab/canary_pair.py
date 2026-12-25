#!/usr/bin/env python3
"""canary_pair.py (task yk5): was the pair of local VMs let run? For canary-rehearse.sh.
docs/design/Canary-plan/09-laptop-pair.md: a run whose laptop slept, stood still, was
restarted or had its clock moved is INTERRUPTED: no PASS, and no FAIL of HomelabFS.

  canary_pair.py before             power, memory, disk and the sleep inhibitor (reads only)
  canary_pair.py watch JOURNAL      the clocks of the host and of both VMs, until pair/stop is there
  canary_pair.py judge [FAILED_AT]  one line: CLEAN, INTERRUPTED why, or BEFORE why (the step had
                                    failed, at FAILED_AT seconds since boot, before the interruption)
  canary_pair.py after              the same for a work directory whose script is gone
  canary_pair.py keep RUN           copies the watcher's and the workload's files from the VMs

Environment: REHEARSE_HOSTS, REHEARSE_WORK. Files, below REHEARSE_WORK/pair: host.jsonl (every
5 s), guests.jsonl (every minute), interrupted (the first interruption), notes.

How it is told. The kernel has a clock that stands still in a sleep (monotonic), one that does
not (boottime), and the wall clock. In a guest: the time since its boot and its wall clock.
  boottime gained on monotonic           the laptop slept
  no sample for a minute                 the laptop stood still
  the wall clock moved against boottime  its clock was set
  a guest's time since boot moved against the host's   that VM was stopped or restarted
  a guest's wall clock moved against the host's        its clock was set
Rocky's restart in F3 is planned: each `intent rocky-started` in the journal explains one.
"""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import threading
import time

import canary_rehearse as cr

EVERY_S = float(os.environ.get('PAIR_EVERY_S', 5))
GUESTS_S = float(os.environ.get('PAIR_GUESTS_S', 60))
SLEPT, STILL, MOVED = 2, 60, 5  # seconds; 5 is what the evaluator lets two clocks differ
MEMORY = 5 << 30                # both VMs at their full 2 GiB, and 1 GiB for the rest
IMAGES, WORK = 10 << 30, 2 << 30
READS = {'f3': ('F3_SSH', 'echo "$(date +%s) $(($(date +%s) - $(sysctl -n kern.boottime | sed "s/^{ sec = //; s/,.*//")))"'),
         'rocky': ('ROCKY_SSH', 'echo "$(date +%s) $(cut -d" " -f1 /proc/uptime)"')}


def work():
    return Path(os.environ['REHEARSE_WORK']) / 'pair'


# --- before the start -----------------------------------------------------------------------


def power(root='/sys/class/power_supply'):
    """'mains', 'battery', or 'none' for a machine that has no battery."""
    kinds = {}
    for d in sorted(Path(root).glob('*')) if Path(root).is_dir() else []:
        try:
            kind, scope = (d / 'type').read_text().strip(), (d / 'scope').read_text().strip() if (d / 'scope').exists() else 'System'
            if kind == 'Battery' and scope != 'Device':  # not a mouse's
                kinds['battery'] = True
            elif kind != 'Battery' and (d / 'online').read_text().strip() != '0':
                kinds['mains'] = True
        except OSError:
            continue
    return 'mains' if 'mains' in kinds else 'battery' if kinds else 'none'


def inhibited():
    """Is this below a systemd-inhibit?"""
    pid = os.getpid()
    while pid > 1:
        stat = Path('/proc/%d/stat' % pid).read_text()
        if stat[stat.index('(') + 1:stat.rindex(')')] == 'systemd-inhibit':
            return True
        pid = int(stat[stat.rindex(')') + 2:].split()[1])
    return False


def available():
    return int(re.search(r'(?m)^MemAvailable:\s+(\d+) kB', Path(os.environ.get('PAIR_MEMINFO', '/proc/meminfo')).read_text())[1]) * 1024


def before():
    images = cr.read_hosts()['IMAGES'][0]
    wrong = [text for ok, text in (
        (inhibited(), 'no sleep inhibitor holds (systemd-inhibit)'),
        (power(os.environ.get('PAIR_POWER', '/sys/class/power_supply')) != 'battery', 'the laptop runs on its battery: connect the power'),
        (available() >= MEMORY, 'less than %d GiB of memory are available' % (MEMORY >> 30)),
        (shutil.disk_usage(images).free >= IMAGES, 'less than %d GiB are free at the VMs\' images (IMAGES)' % (IMAGES >> 30)),
        (shutil.disk_usage(os.environ['REHEARSE_WORK']).free >= WORK, 'less than %d GiB are free at the work directory' % (WORK >> 30))) if not ok]
    for text in wrong:
        print('NOT READY ' + text)
    return 1 if wrong else 0


# --- the clocks ------------------------------------------------------------------------------


def clocks():
    return {'real': time.time(), 'mono': time.monotonic(), 'boot': time.clock_gettime(time.CLOCK_BOOTTIME)}


def host_moved(first, last, now):
    """Why the laptop itself did not run through, or ''."""
    slept = (now['boot'] - first['boot']) - (now['mono'] - first['mono'])
    if slept > SLEPT:
        return 'the laptop slept for %d s' % slept
    if now['mono'] - last['mono'] > STILL + EVERY_S:
        return 'the laptop stood still for %d s' % (now['mono'] - last['mono'])
    moved = (now['real'] - first['real']) - (now['boot'] - first['boot'])
    return 'the laptop\'s clock was moved by %d s' % moved if abs(moved) > MOVED else ''


def span(t0, t1, value):
    """The host's time less the guest's: between these two. The guest gives whole seconds."""
    return [t0 - value - 1, t1 - value]


def apart(a, b):
    """How far b lies from a at least."""
    return b[0] - a[1] if b[0] > a[1] else b[1] - a[0] if b[1] < a[0] else 0


def guest_moved(name, last, now, planned):
    """(why a VM did not run through or '', was it the planned restart)."""
    up = apart(last['up'], now['up'])
    if abs(up) > MOVED and not planned:
        return 'the VM %s was stopped or restarted (%d s of its time since boot are gone)' % (name, up), False
    real = apart(last['real'], now['real'])
    return 'the clock of the VM %s was moved by %d s' % (name, -real) if abs(real) > MOVED else '', abs(up) > MOVED


def read_guest(hosts, name):
    key, text = READS[name]
    a = clocks()
    try:
        p = subprocess.run(cr.command(hosts, key) + ["/bin/sh -c '%s'" % text], capture_output=True, text=True, timeout=30, stdin=subprocess.DEVNULL)
        real, up = map(float, p.stdout.split())
    except (ValueError, OSError, subprocess.SubprocessError):
        return None
    b = clocks()
    return {'at': b['real'], 'boot': b['boot'], 'real': span(a['real'], b['real'], real), 'up': span(a['boot'], b['boot'], up)}


class Watch:
    def __init__(self, journal):
        self.d, self.journal, self.lock, self.restarts = work(), Path(journal), threading.Lock(), 0
        self.hosts, self.parent = cr.hosts_ok(), os.getppid()

    def line(self, name, value):
        with self.lock, open(self.d / name, 'a') as f:
            f.write((value if isinstance(value, str) else json.dumps(value)) + '\n')

    def interrupted(self, why, last):
        """Only the first one counts: what comes after it may be its consequence."""
        text = json.dumps({'why': why, 'good_until': last['boot'], 'at': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())}) + '\n'
        with self.lock:
            if not (self.d / 'interrupted').exists():
                (self.d / 'interrupted.new').write_text(text)
                (self.d / 'interrupted.new').rename(self.d / 'interrupted')
        self.line('notes', why)

    def planned(self):
        """One restart of Rocky for each start that the driver began."""
        try:
            n = len(re.findall(r'(?m)^\S+ intent rocky-started$', self.journal.read_text()))
        except OSError:
            n = 0
        return n > self.restarts

    def guests(self):
        last, silent, drift = {}, {}, set()
        while not self.done():
            for name in READS:
                now = read_guest(self.hosts, name)
                self.line('guests.jsonl', dict(now or {'unread': True, 'at': time.time()}, vm=name))
                if not now:
                    silent[name] = silent.get(name, 0) + 1
                    if silent[name] == 5:
                        self.line('notes', '%s: the VM %s has not answered five times' % (time.strftime('%H:%M:%SZ', time.gmtime()), name))
                    continue
                silent[name] = 0
                why, restart = guest_moved(name, last[name], now, name == 'rocky' and self.planned()) if name in last else ('', False)
                if why:
                    self.interrupted(why, last[name])
                self.restarts += restart and not why
                last[name] = now
                if abs(apart([0, 0], now['real'])) > MOVED and name not in drift:
                    drift.add(name)
                    self.line('notes', 'the clock of the VM %s is more than %d s off: the evaluator allows %d' % (name, MOVED, MOVED))
            self.pause(GUESTS_S)

    def done(self):
        return (self.d / 'stop').exists()

    def pause(self, seconds):
        t0 = time.monotonic()
        while time.monotonic() - t0 < seconds and not self.done():
            time.sleep(min(0.5, seconds))

    def run(self):
        boot = Path('/proc/sys/kernel/random/boot_id').read_text().strip()
        first = last = clocks()
        self.line('host.jsonl', dict(first, boot_id=boot))
        t = threading.Thread(target=self.guests, daemon=True)
        t.start()
        print('PAIR watched', flush=True)
        plugged = True
        while not self.done():
            if os.getppid() != self.parent:
                return 1  # the script is gone: no end line
            time.sleep(EVERY_S)
            now = clocks()
            self.line('host.jsonl', now)
            why = host_moved(first, last, now)
            if why:
                self.interrupted(why, last)
                first = now
            last = now
            on = power(os.environ.get('PAIR_POWER', '/sys/class/power_supply')) != 'battery'
            if plugged and not on:
                self.line('notes', '%s: the laptop runs on its battery' % time.strftime('%H:%M:%SZ', time.gmtime()))
            plugged = on
        t.join(60)
        self.line('host.jsonl', {'end': True})
        return 0


# --- afterwards ---------------------------------------------------------------------------------


def judge(failed_at=None):
    f = work() / 'interrupted'
    if not f.exists():
        lines = (work() / 'host.jsonl').read_text().splitlines() if (work() / 'host.jsonl').exists() else []
        ended = bool(lines) and '"end"' in lines[-1]
        return 'CLEAN' if ended else 'INTERRUPTED the clocks were not watched to the end: nothing says that the laptop ran through'
    got = json.loads(f.read_text())
    if failed_at is not None and failed_at < got['good_until']:
        return 'BEFORE ' + got['why']
    return 'INTERRUPTED %s (%s)' % (got['why'], got['at'])


def after():
    """A work directory whose script has no last line: why?"""
    d = work()
    done = d.parent / 'summary.json'
    if done.exists():
        return 'ENDED ' + json.loads(done.read_text())['result']
    if (d / 'interrupted').exists():
        return judge()
    try:
        first = json.loads((d / 'host.jsonl').read_text().splitlines()[0])
    except (OSError, ValueError, IndexError):
        return 'INTERRUPTED before the clocks were watched'
    if first.get('boot_id') != Path('/proc/sys/kernel/random/boot_id').read_text().strip():
        return 'INTERRUPTED the laptop was restarted or lost its power'
    return 'INTERRUPTED the script ended without its last line, or still runs; the laptop was not restarted'


def keep(run):
    """Both VMs' own files of the run, read only, before anybody takes the VMs back to their snapshots."""
    hosts, missing = cr.hosts_ok(), []
    for name, key, sub, root in (('f3', 'F3_SSH', 'watcher', 'doas -n '), ('rocky', 'ROCKY_SSH', 'workload', '')):
        n = 1
        while (work() / ('%s-%d.tar' % (name, n))).exists():
            n += 1
        out = work() / ('%s-%d.tar' % (name, n))
        with open(out, 'wb') as f:
            try:
                rc = subprocess.run(cr.command(hosts, key) + ['%star -cf - -C /var/tmp/hfs-nfs7-%s %s' % (root, run, sub)],
                                    stdout=f, stderr=subprocess.DEVNULL, stdin=subprocess.DEVNULL, timeout=120).returncode
            except (OSError, subprocess.SubprocessError):
                rc = 1
        print('%s %s' % ('KEPT' if rc == 0 else 'NOT TAKEN (the VM is off, or there is nothing yet)', out))
        missing += [name] if rc else []
    return 1 if missing else 0


def main(argv):
    what, args = (argv or [''])[0], argv[1:]
    try:
        if what == 'before' and not args:
            return before()
        if what == 'watch' and len(args) == 1:
            return Watch(args[0]).run()
        if what == 'judge' and len(args) < 2:
            print(judge(float(args[0]) if args else None))
            return 0
        if what == 'after' and not args:
            print(after())
            return 0
        if what == 'keep' and len(args) == 1 and re.fullmatch(r'canary-\d{8}-r\d{1,3}', args[0]):
            return keep(args[0])
    except (cr.Refused, OSError, ValueError, KeyError, subprocess.SubprocessError) as e:
        print('REFUSED canary-pair: %s' % e, file=sys.stderr)
        return 2
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
