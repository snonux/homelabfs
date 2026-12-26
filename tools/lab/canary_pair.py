#!/usr/bin/env python3
"""canary_pair.py (task yk5): was the pair of local VMs let run? For canary-rehearse.sh.
docs/design/Canary-plan/09-laptop-pair.md: a run whose laptop slept, stood still, was
restarted or had its clock moved is INTERRUPTED: no PASS, and no FAIL of HomelabFS.

  canary_pair.py before             power, memory, disk and the sleep inhibitor (reads only)
  canary_pair.py watch JOURNAL      the clocks of the host and of both VMs, until pair/stop is there
  canary_pair.py judge [FAILED_AT]  one line: CLEAN, INTERRUPTED why, UNREAD why, or BEFORE why (the step had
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
A look at a guest that took over 2 s says nothing of its clock: the pause may lie in the look.
judge also says UNREAD why: nobody read a VM's clock for 10 minutes, or never, or the reading
ended. That is no CLEAN; but it excuses no failed step, for a silent VM may be HomelabFS.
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
UNREAD_S, DOWN_S = 600, 3600    # the longest silence of a VM; of Rocky while the driver has it down (F3, or a way back)
MEMORY = 5 << 30               # both VMs at their full 2 GiB, and 1 GiB for the rest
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
        self.last, self.silent, self.said = {}, {}, set()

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
        return len(re.findall(r'(?m)^\S+ intent rocky-started$', self.said_so_far())) > self.restarts

    def said_so_far(self):
        try:
            return self.journal.read_text()
        except OSError:
            return ''

    def rocky_down(self):
        """Has the driver taken Rocky down, and not said yet that it is back?"""
        ends = re.findall(r'(?m)^\S+ (intent rocky-stopped|result rocky-started rc=0|rocky-seen-running)$', self.said_so_far())
        return bool(ends) and ends[-1] == 'intent rocky-stopped'

    def note_once(self, key, text):
        if key not in self.said:
            self.said.add(key)
            self.line('notes', '%s: %s' % (time.strftime('%H:%M:%SZ', time.gmtime()), text))

    def look_at(self, name):
        """True if the VM's clock was read in time, or the driver has it down."""
        now = read_guest(self.hosts, name)
        slow = bool(now) and now['up'][1] - now['up'][0] - 1 > cr.SLOW_S
        row = dict(now or {'unread': True, 'at': time.time(), 'boot': clocks()['boot']}, vm=name)
        if slow:
            row['slow'] = True
        if (slow or not now) and name == 'rocky' and self.rocky_down():
            row['down'] = True
        self.line('guests.jsonl', row)
        self.silent[name] = 0 if now else self.silent.get(name, 0) + 1
        if self.silent[name] == 5:
            self.line('notes', '%s: the VM %s has not answered five times' % (time.strftime('%H:%M:%SZ', time.gmtime()), name))
        if slow:
            self.note_once('slow ' + name, 'a look at the VM %s took over %g s and says nothing of its clock' % (name, cr.SLOW_S))
        if slow or not now:
            return bool(row.get('down'))
        why, restart = guest_moved(name, self.last[name], now, name == 'rocky' and self.planned()) if name in self.last else ('', False)
        if why:
            self.interrupted(why, self.last[name])
        self.restarts += restart and not why
        self.last[name] = now
        if abs(apart([0, 0], now['real'])) > MOVED:
            self.note_once('drift ' + name, 'the clock of the VM %s is more than %d s off: the evaluator allows %d' % (name, MOVED, MOVED))
        return True

    def guests(self):
        while not self.done():
            for name in READS:
                self.look_at(name)
            self.pause(GUESTS_S)
        self.last_looks()
        self.line('guests.jsonl', {'end': True, 'boot': clocks()['boot']})

    def last_looks(self):
        """The run is over: each VM once more, until one look came in time or a minute is over. A
        pause in the look before could not be seen in it, and no other comes (review of 3m5, P3)."""
        for name in READS:
            t0 = time.monotonic()
            for _ in range(5):
                if self.look_at(name) or time.monotonic() - t0 > 60:
                    break
                time.sleep(2)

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
        plugged = read = True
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
            if read and not t.is_alive() and not self.done():  # say it now, not after 24 hours
                self.interrupted("the VMs' clocks are read no longer (pair/log)", last)
                read = False
            last = now
            on = power(os.environ.get('PAIR_POWER', '/sys/class/power_supply')) != 'battery'
            if plugged and not on:
                self.line('notes', '%s: the laptop runs on its battery' % time.strftime('%H:%M:%SZ', time.gmtime()))
            plugged = on
        t.join(270)  # a look of 30 s at most is on its way, then last_looks
        self.line('host.jsonl', {'end': True})
        return 0


# --- afterwards ---------------------------------------------------------------------------------


def rows_of(name):
    try:
        return [json.loads(line) for line in (work() / name).read_text().splitlines()]
    except (OSError, ValueError):  # not there, or a line that is cut
        return []


def silence(rows, start, end):
    """(did the VM ever answer in time, the longest time without that)."""
    last, longest, down, answered = start, 0, 0, False
    for r in rows:
        if not r.get('unread') and not r.get('slow'):
            answered, longest, last = True, max(longest, r['boot'] - last), r['boot']
        elif r.get('down') and down + r['boot'] - last <= DOWN_S:
            down, last = down + r['boot'] - last, r['boot']
    return answered, max(longest, end - last)


def unread():
    """Why the VMs' clocks prove nothing, or ''."""
    rows, host = rows_of('guests.jsonl'), rows_of('host.jsonl')
    if not rows or not rows[-1].get('end'):
        return "the VMs' clocks were not read to the end"
    for name in READS:
        looks = [r for r in rows if r.get('vm') == name]
        answered, longest = silence(looks, host[0]['boot'], rows[-1]['boot'])
        if not answered:
            return 'the clock of the VM %s was never read in time' % name
        if longest > UNREAD_S:
            return 'the clock of the VM %s was not read for %d minutes' % (name, longest // 60)
        if (looks[-1].get('unread') or looks[-1].get('slow')) and not looks[-1].get('down'):
            return 'the clock of the VM %s was not read in time at the end' % name
    return ''


def judge(failed_at=None):
    f = work() / 'interrupted'
    if not f.exists():
        host = rows_of('host.jsonl')
        if not host or not host[-1].get('end'):
            return 'INTERRUPTED the clocks were not watched to the end: nothing says that the laptop ran through'
        why = unread()
        return 'UNREAD ' + why if why else 'CLEAN'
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
