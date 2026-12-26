#!/usr/bin/env python3
"""old-workspaces-pair-drive.py (task fl5, D6): the driver of the window on a local pair of VMs.

docs/lab/Old-workspaces-pair.md binds; read it first. It runs on the laptop:

    old-workspaces-pair-drive.py --run old-pair-YYYYMMDD-rN --bin DIR --pool POOL
        --freebsd PREFIX --rocky PREFIX [--quota BYTES] [--evidence DIR] [--facts]

Each PREFIX is a command that runs one more argument as root in that VM, with stdin, such as
'ssh -o BatchMode=yes root@VM'. DIR has homelabfs.freebsd, hfs-lab.freebsd and hfs-lab.linux.

The VMs take turns because this program waits for each command to end before it sends the next
one: they share nothing. Only in the step writes both run at once: Rocky writes until FreeBSD has killed the daemon. The first command that fails ends the run. Then nothing is repeated,
repaired or removed. The scripts go to the VMs on stdin; the client's key goes from one VM to
the other through this program's memory and into no file here. What ssh says on its standard
error is shown and not kept, since it can name hosts. --facts looks at both VMs and changes nothing.
The run looks at the same facts first, and refuses if one is BAD: then the run name is still free.
Before each step, and after the last, one line in load.txt has the load of this machine and of both VMs, and the
CPU time that was taken from them. It decides nothing; a number that cannot be had is not in the line.

Exit: 0 PASS (or facts without a BAD), 1 STOP or FAIL, 2 refused before anything was changed.
"""
import argparse
import concurrent.futures
import hashlib
import os
import re
import shlex
import subprocess
import sys
import time
from pathlib import Path

import old_workspaces_judge as verdict

LAB = Path(__file__).resolve().parent
REPO = LAB.parent.parent
FREEBSD, ROCKY = LAB / 'old-workspaces-pair.sh', LAB / 'old-workspaces-pair-rocky.py'
BINARIES = ('homelabfs.freebsd', 'hfs-lab.freebsd', 'hfs-lab.linux')
TOOLS = (FREEBSD, ROCKY, LAB / 'old-workspaces-pair-drive.py', LAB / 'old_workspaces_judge.py', LAB / 'old_workspaces_log.py')
QUOTA = 256 << 20
CALL_S, FILL_S, LOAD_S = 900, 5400, 30  # one step; Rocky's fill, each file with an fsync; a look at the load

README = """# Old workspaces on a local pair of VMs ({run})

**Local pair, not f3.** {day}, task fl5, condition D6 of
[old workspaces](../../../spec/Durability/06-old-workspaces.md#not-done). The rules and the steps are those of the
[run sheet](../../Old-workspaces-pair.md). FreeBSD with ZFS and Rocky ran as two VMs on one laptop: `nfs-serve` in a jail under
`nfs-supervise`, a dataset with a quota of {quota} MiB, `"remove_old_workspaces": true`. Program: commit `{commit}`.

**Verdict of `old_workspaces_judge.py`: {verdict}** {files} files with {bytes} bytes were acknowledged before the volume got `ENOSPC`.
{findings}
{table}

Times count one second more than was read, since the clock has whole seconds. The limits are {stop} s for a stop and {start} s for a start.
CPU is the daemon's own time by `ps` when it began to serve; disk is what `zpool iostat` counted as waiting on the disk in that time. {speed}

What else ran, at the start and the end of each step. The VMs' own load does not show what the laptop did beside them; the CPU time that was taken from them does:

{load}

`held` is the second start after a snapshot. It is refused, as the spec says: the snapshot holds the space of what was removed. Without the
snapshot the next one, `freed`, serves. **So with the key on, a dataset that a snapshot job covers needs room for what the snapshots hold.**

`second-kill` is the slowest start there is: two killed workspaces, no room, and nothing free to go. The start waits 7 s before it takes the older one.
Its time is measured and makes no FAIL, as the sheet says; for the key it counts all the same. If the verdict says REFUSED, the export did not come back by itself.

`writes` is a kill while Rocky writes, on a larger quota, since a full volume takes no write: {writes} writes were acknowledged before it, and the next one was not.
`clean-5` removed the workspace of that daemon, after the question whether the journal has all that it knows.

**What it does not show:**

- **f3's disk speed**, and its pool that others use too. The times above are of a laptop's disk;
- **a removal at the dataset's own quota**: "full" here means that no command that grows the volume gets in. The reserve was still there when
  each removal began, so the way without a free block (`progress` instead of the rename) never ran. `TestZFSFullDatasets` has that way;
- a start after a kill **and** a snapshot, which the spec says is refused; bhyve, `pf` and a VNET jail; a power cut; a full history; other sizes of volume.

The key stays off by default. Whether this pair counts as D6's window is for the independent review to say.
"""


class Stop(Exception):
    """The run ends; what is there stays."""


class Refused(Exception):
    """Nothing was changed yet."""


def sha256(path):
    h = hashlib.sha256()
    with open(path, 'rb') as f:
        for data in iter(lambda: f.read(1 << 20), b''):
            h.update(data)
    return h.hexdigest()


def git(*args):
    return subprocess.run(['git', '-C', str(REPO), *args], check=True, capture_output=True, text=True).stdout.strip()


def vms_waited():
    """How many seconds all threads of the VMs on this machine could have run and got no CPU: what KVM tells a guest
    as stolen time. FreeBSD does not count that itself. None if no QEMU is seen here."""
    waited, found = 0, False
    for comm in Path('/proc').glob('[0-9]*/comm'):
        try:
            if not re.match('qemu|kvm', comm.read_text()):
                continue
            for task in (comm.parent / 'task').iterdir():
                waited, found = waited + int((task / 'schedstat').read_text().split()[1]), True
        except (OSError, IndexError, ValueError):
            continue  # it has ended meanwhile
    return waited / 1e9 if found else None


class Drive:
    def __init__(self, a):
        self.a, self.turns, self.changed = a, [], False
        self.prefix = {'freebsd': shlex.split(a.freebsd), 'rocky': shlex.split(a.rocky)}
        self.evidence = Path(a.evidence) if a.evidence else REPO / 'docs/lab/results' / ('%s-old-workspaces-pair-%s' % tuple(a.run.split('-')[2:]))

    # --- one command in one VM --------------------------------------------------------------------

    def send(self, who, command, stdin, limit=CALL_S):
        """(exit status, stdout). A time that is over is an exit status of its own."""
        try:
            done = subprocess.run(self.prefix[who] + [command], input=stdin, stdout=subprocess.PIPE, timeout=limit)
            return done.returncode, done.stdout
        except subprocess.TimeoutExpired as e:
            return 124, (e.stdout or b'') + b'\nRESULT STOP the driver waited %d s\n' % limit
        except OSError as e:
            why = "%s's prefix does not run: %s" % (who, e)
            raise (Stop if self.changed else Refused)(why) from None

    def script(self, who, action, *args, limit=CALL_S):
        shell = {'freebsd': 'exec /bin/sh -s -- ', 'rocky': 'exec python3 -I - '}[who]
        words = [action, self.a.run, *map(str, args)]
        return self.send(who, shell + ' '.join(map(shlex.quote, words)), {'freebsd': FREEBSD, 'rocky': ROCKY}[who].read_bytes(), limit)

    def ask(self, who, action, *args, limit=CALL_S):
        """One turn: (exit status, its output), and a line for turns.txt with the laptop's seconds before and after."""
        print('== %s %s' % (who, action), flush=True)
        status, out, began, ended = self.timed(who, action, *args, limit=limit)
        self.turned(who, action, status, began, ended)
        return status, out

    def timed(self, who, action, *args, limit=CALL_S):
        began = int(time.time())
        status, out = self.script(who, action, *args, limit=limit)
        return status, out, began, int(time.time())

    def turned(self, who, action, status, began, ended):
        self.turns.append('%d %s %s %d %d %d\n' % (len(self.turns) + 1, who, action, status, began, ended))

    def take(self, who, action, *args, keep, limit=CALL_S):
        """A turn whose output goes into the evidence. Only a good end lets the run go on."""
        status, out = self.ask(who, action, *args, limit=limit)
        self.keep(who, action, status, out, keep)

    def keep(self, who, action, status, out, keep):
        self.write(keep, out)
        with open(self.evidence / 'turns.txt', 'a') as f:
            f.write(self.turns[-1])
        print('\n'.join(x for x in out.decode(errors='replace').splitlines() if x.startswith(('BAD', 'RESULT', 'UNREAD', 'EXTRA'))), flush=True)
        if status:
            raise Stop('%s %s ended with %d: %s' % (who, action, status, self.evidence / keep))

    def note_load(self, name):
        """One line of load.txt: what this machine and both VMs did until now. Nothing here ends the run."""
        found = {}
        if os.path.exists('/proc/loadavg'):
            found['laptop.load'] = float(Path('/proc/loadavg').read_text().split()[0])
        waited = vms_waited()
        if waited is not None:
            found['laptop.vms_waited'] = waited
        for who in ('freebsd', 'rocky'):
            try:
                status, out = self.script(who, 'load', limit=LOAD_S)
            except (Stop, OSError):
                continue
            for key, value in re.findall(rb'^READ (load|stolen) ([0-9.]{1,20})$', out if status == 0 else b'', re.M):
                found['%s.%s' % (who, key.decode())] = float(value)
        with open(self.evidence / 'load.txt', 'a') as f:
            f.write(' '.join([name] + ['%s=%.2f' % x for x in found.items()]) + '\n')

    def writes(self):
        """Rocky writes, and beside it FreeBSD kills the daemon. Rocky's turn began first, and is written down as the
        second. Its end is waited for whatever FreeBSD says: it unmounts, or says that a mount is left."""
        self.note_load('writes')
        print('== rocky write, beside the next one', flush=True)
        with concurrent.futures.ThreadPoolExecutor(1) as pool:
            rocky, stopped = pool.submit(self.timed, 'rocky', 'write'), None
            try:
                self.take('freebsd', 'writes', keep='writes.txt')
            except Stop as e:
                stopped = e
            status, out, began, ended = rocky.result()
        self.turned('rocky', 'write', status, began, ended)
        try:
            self.keep('rocky', 'write', status, out, 'rocky-write.txt')
        except Stop as e:
            stopped = stopped or e
        if stopped:
            raise stopped

    def step(self, name):
        self.note_load(name)
        self.take('freebsd', name, keep=name + '.txt')

    def write(self, name, data):
        with open(self.evidence / name, 'xb') as f:
            f.write(data)

    def fetch(self, who, action, *args):
        status, out = self.script(who, action, *args)
        if status:
            raise Stop('%s %s ended with %d' % (who, action, status))
        return out

    def upload(self, who, name, to):
        with open(Path(self.a.bin) / name, 'rb') as f:
            status, _ = self.send(who, 'umask 077; exec cat >' + shlex.quote(to), f.read())
        if status:
            raise Stop('the upload of %s ended with %d' % (name, status))

    # --- before the run -----------------------------------------------------------------------------

    def plan(self):
        """What runs: the commit, and the hashes of programs and tools. It refuses what does not fit."""
        commit = git('rev-parse', 'HEAD')
        if git('status', '--porcelain', '--untracked-files=no'):
            raise Refused('the checkout is not clean')
        lines = ['steps ' + verdict.FORM, 'run ' + self.a.run, 'commit ' + commit, 'quota %d' % self.a.quota, 'dataset %s/hfs-%s' % (self.a.pool, self.a.run)]
        for name in BINARIES:
            path = Path(self.a.bin) / name
            if not path.is_file():
                raise Refused('%s has no %s' % (self.a.bin, name))
            lines.append('%s %s' % (name, sha256(path)))
        built = subprocess.run(['go', 'version', '-m', str(Path(self.a.bin) / BINARIES[0])], check=True, capture_output=True, text=True).stdout
        if 'vcs.revision=%s\n' % commit not in built or 'vcs.modified=false' not in built:
            raise Refused('homelabfs.freebsd is not a clean build of %s' % commit)
        lines += ['%s %s' % (t.name, sha256(t)) for t in TOOLS]
        return '\n'.join(lines) + '\n'

    def facts(self):
        """Both VMs' facts and their clocks: ({who: output}, whether all is well). It changes nothing."""
        outs, good = {}, True
        for who, args in (('freebsd', (self.a.pool,)), ('rocky', ())):
            status, outs[who] = self.ask(who, 'facts', *args)
            print(outs[who].decode(errors='replace').rstrip(), flush=True)
            good = good and status == 0
        apart = verdict.clocks_apart(self.turns, {who: out.decode(errors='replace') for who, out in outs.items()})
        if apart is None or apart > verdict.CLOCK_S:
            print('BAD the clocks of the two VMs are %s s apart, at most %d: set them, and look at the time zone of the VM' % (apart, verdict.CLOCK_S))
            good = False
        else:
            print('OK the clocks of the two VMs are %d s apart, at most %d' % (apart, verdict.CLOCK_S))
        return outs, good

    # --- the run ----------------------------------------------------------------------------------

    def install(self):
        plan = self.plan()
        if self.evidence.exists():
            raise Refused('%s exists: a run name is never used twice' % self.evidence)
        outs, good = self.facts()
        if not good:
            raise Refused('a fact is BAD or missing; nothing was changed, and the run name is still free')
        try:
            self.evidence.mkdir(parents=True)
        except FileExistsError:
            raise Refused('%s exists: a run name is never used twice' % self.evidence) from None
        self.changed = True
        self.write('plan.txt', plan.encode())
        for who, out in outs.items():
            self.write(who + '-facts.txt', out)
        self.write('turns.txt', ''.join(self.turns).encode())
        hashes = dict(line.split(' ', 1) for line in plan.splitlines())
        there = '/var/tmp/hfs-' + self.a.run
        self.take('freebsd', 'setup', self.a.pool, self.a.quota, keep='freebsd-setup.txt')
        self.upload('freebsd', 'homelabfs.freebsd', there + '/root/bin/homelabfs')
        self.upload('freebsd', 'hfs-lab.freebsd', there + '/root/bin/hfs-lab')
        self.take('freebsd', 'install', hashes['homelabfs.freebsd'], hashes['hfs-lab.freebsd'], keep='freebsd-install.txt')
        self.step('begin')
        self.write('config.json', self.fetch('freebsd', 'config'))
        self.take('rocky', 'setup', keep='rocky-setup.txt')
        self.upload('rocky', 'hfs-lab.linux', there + '/hfs-lab')
        status, _ = self.send('rocky', 'umask 077; exec tar -x -f - -C ' + shlex.quote(there), self.fetch('freebsd', 'guest-files'))
        if status:
            raise Stop("the client's files did not reach Rocky")
        self.take('rocky', 'ready', hashes['hfs-lab.linux'], keep='rocky-ready.txt')
        self.take('rocky', 'stage', keep='rocky-stage.txt')

    def steps(self):
        self.take('rocky', 'fill', keep='rocky-fill.txt', limit=FILL_S)
        self.step('full')
        self.take('rocky', 'check', keep='rocky-check-full.txt')
        for step in verdict.ORDER:
            if step == 'writes':
                self.writes()
                continue
            self.step(step)
            if step in verdict.CHECKS:
                self.take('rocky', 'check', keep='rocky-check-%s.txt' % step)
            if step in verdict.REREADS:
                self.take('rocky', 'reread', keep='rocky-reread-%s.txt' % step)
        self.take('rocky', 'unstage', keep='rocky-unstage.txt')
        self.step('end')
        self.note_load('over')

    def logs(self):
        """Whole logs, also of a run that stopped. What does not come is named; the judge wants all three."""
        for name in ('state', 'supervise', 'etcd'):
            try:
                self.write(name + '.log', self.fetch('freebsd', 'log', name))
            except (Stop, OSError) as e:
                print('MISSING %s.log: %s' % (name, e))

    def judged(self):
        wrong, e = verdict.judge(self.evidence)
        found = ['WRONG ' + w for w in wrong] + (verdict.reads_as(e) + verdict.parts_of(wrong, e) if e else [])
        load = verdict.loads_as(e) if e else []
        print('\n'.join(found + load))
        table = ''
        try:
            table = verdict.table(e) if e else ''
        except (verdict.Missing, KeyError, TypeError, ValueError) as err:
            table = 'No table: %s' % err
        self.write('verdict.txt', '\n'.join(found + load + [table, '']).encode())
        if e:
            self.write('README.md', README.format(
                run=self.a.run, day=time.strftime('%Y-%m-%d', time.gmtime()), quota=self.a.quota >> 20, commit=e.plan.get('commit'), files=len(e.acked),
                bytes=sum(size for size, _ in e.acked.values()), table=table, stop=verdict.STOP_S, start=verdict.READY_S,
                speed=verdict.speed(e), writes=len(e.wrote[0]), load='\n'.join('- ' + x for x in load), verdict='FAIL.' if wrong else 'PASS%s.' % verdict.but(e),
                findings=('' if wrong else 'All of them had their SHA-256 after each start.\n') + '\n' + '\n'.join('- ' + f for f in found) + '\n').encode())
        if wrong:
            print('RESULT FAIL %s: %s' % (self.a.run, self.evidence))
            return 1
        print('RESULT PASS %s, a local pair, not f3%s: %s' % (self.a.run, verdict.but(e), self.evidence))
        return 0

    def run(self):
        if self.a.facts:
            return 0 if self.facts()[1] else 1
        try:
            self.install()
            self.steps()
        except (Stop, OSError) as e:
            if not self.changed:
                raise
            self.note_load('stop')
            self.logs()
            print('RESULT STOP %s: %s\nNothing was removed. Read "If it stops" in docs/lab/Old-workspaces-pair.md.' % (self.a.run, e))
            return 1
        self.logs()
        return self.judged()


def main(argv):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    for name in ('--run', '--bin', '--pool', '--freebsd', '--rocky'):
        p.add_argument(name, required=True)
    p.add_argument('--quota', type=int, default=QUOTA)
    p.add_argument('--evidence')
    p.add_argument('--facts', action='store_true')
    a = p.parse_args(argv)
    try:
        if not re.fullmatch(r'old-pair-[0-9]{8}-r[0-9]{1,2}', a.run):
            raise Refused('--run is old-pair-YYYYMMDD-rN')
        return Drive(a).run()
    except (Refused, OSError, subprocess.CalledProcessError) as e:  # the last two: git, go or a file, before the run
        print('REFUSED %s' % e, file=sys.stderr)
        return 2


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
