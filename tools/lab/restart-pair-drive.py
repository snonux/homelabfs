#!/usr/bin/env python3
"""restart-pair-drive.py (task mc5): the driver of M1 to M8 on a local pair of VMs.

docs/lab/Restart-pair.md binds; read it first. It runs on the laptop:

    restart-pair-drive.py --run restart-pair-YYYYMMDD-rN --bin DIR --pool POOL
        --freebsd PREFIX --rocky PREFIX [--steps m1,m2,...] [--evidence DIR] [--facts]

Each PREFIX is a command that runs one more argument as root in that VM, with stdin, such as
'ssh -o BatchMode=yes root@VM'. DIR has homelabfs.freebsd, hfs-lab.freebsd and hfs-lab.linux.
Without --steps all of them run; M8 reboots Rocky and is the last.

The turns are those of the plan in restart_pair_judge.py, one after the other: the VMs share
nothing. Before each step and at the end the driver compares their clocks, because the rules use
the times of both. The first command that fails ends the run. Then nothing is repeated, repaired or
removed. The scripts go to the VMs on stdin; the client's keys go from one VM to the other
through this program's memory and into no file here. A prefix that names a lab host is refused.
Beyond the two prefixes nothing here needs a network: this machine may have the loopback only. What ssh says on its standard error is shown
and not kept, since it can name hosts. --facts looks at both VMs and changes nothing.

Exit: 0 every step PASS (M7 is always INCONCLUSIVE) or facts without a BAD, 1 STOP or FAIL,
2 refused before anything was changed.
"""
import argparse
import hashlib
import os
import re
import shlex
import subprocess
import sys
import time
from pathlib import Path

import restart_pair_judge as verdict

LAB = Path(__file__).resolve().parent
REPO = LAB.parent.parent
SCRIPTS = {'freebsd': LAB / 'restart-pair.sh', 'rocky': LAB / 'restart-pair-rocky.py'}
SHELLS = {'freebsd': 'exec /bin/sh -s -- ', 'rocky': 'exec python3 -I - '}
BINARIES = ('homelabfs.freebsd', 'hfs-lab.freebsd', 'hfs-lab.linux')
TOOLS = (*SCRIPTS.values(), LAB / 'restart-pair-drive.py', LAB / 'restart_pair_judge.py')
CALL_S = 900           # one turn; the longest is a gap of 300 s with its start
# Hosts that no prefix may name, also not as a jump or a user@host; f3 carries production.
LAB_HOST = re.compile(r'(?:f[0-3]|r[0-2]|hfs-test[0-9]+)(?:\..*)?|rocky\.lan.*', re.I)
BACK_S, ASK_S = 1800, 60  # M8: until Rocky is back, and one question meanwhile

README = """# The automatic restart on a local pair of VMs ({run})

**Local pair, not f3.** {day}, task mc5, steps {steps} of the [run sheet](../../Restart-pair.md), which has the rules, and says what
only the lab can show. FreeBSD with ZFS and Rocky ran as two VMs on one laptop: `nfs-supervise` with
`"nfs_restart_after_kill": true` and `nfs-serve` in a jail, Rocky's kernel as client. Program: commit `{commit}`.

Verdicts of `restart_pair_judge.py`:

{table}

M7 needs a kubelet, so its verdict is always INCONCLUSIVE; what is measured is the mount's half. The key stays off by
default. Whether this counts for mc5 is for the independent review to say.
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


class Drive:
    def __init__(self, a):
        self.a = a
        self.prefix = {'freebsd': shlex.split(a.freebsd), 'rocky': shlex.split(a.rocky)}
        for word in re.split(r'[\s@=,:/]+', ' '.join(self.prefix['freebsd'] + self.prefix['rocky'])):
            if LAB_HOST.fullmatch(word):
                raise Refused('%s is a lab host: this is for two disposable VMs only' % word)
        self.evidence = Path(a.evidence) if a.evidence else REPO / 'docs/lab/results' / ('%s-restart-pair-%s' % tuple(a.run.split('-')[2:]))

    # --- one command in one VM --------------------------------------------------------------------

    def send(self, who, command, stdin, limit=CALL_S):
        """(exit status, stdout). A time that is over is an exit status of its own."""
        try:
            done = subprocess.run(self.prefix[who] + [command], input=stdin, stdout=subprocess.PIPE, timeout=limit)
            return done.returncode, done.stdout
        except subprocess.TimeoutExpired as e:
            return 124, (e.stdout or b'') + b'\nRESULT STOP the driver waited %d s\n' % limit
        except OSError as e:
            raise Refused("%s's prefix does not run: %s" % (who, e)) from None

    def script(self, who, action, *args, limit=CALL_S):
        words = [action, self.a.run, *map(str, args)]
        return self.send(who, SHELLS[who] + ' '.join(map(shlex.quote, words)), SCRIPTS[who].read_bytes(), limit)

    def keep(self, label, who, status, out):
        """The output of one turn goes into the evidence, and only a good end lets the run go on."""
        self.write(label + '.txt', out)
        with open(self.evidence / 'turns.txt', 'a') as f:
            f.write('%s %s %d\n' % (label, who, status))
        for line in out.decode(errors='replace').splitlines():
            if line.startswith(('BAD', 'RESULT STOP', 'READ io', 'READ umount')):
                print('   ' + line, flush=True)
        if status:
            raise Stop('%s ended with %d: %s' % (label, status, self.evidence / (label + '.txt')))

    def take(self, label, who, action, *args):
        print('== %s %s' % (time.strftime('%H:%M:%S'), label), flush=True)
        self.keep(label, who, *self.script(who, action, *args))

    def write(self, name, data):
        with open(self.evidence / name, 'xb') as f:
            f.write(data)

    def fetch(self, who, action, *args):
        status, out = self.script(who, action, *args)
        if status:
            raise Stop('%s %s ended with %d' % (who, action, status))
        return out

    def upload(self, who, data, command):
        status, _ = self.send(who, 'umask 077; exec ' + command, data)
        if status:
            raise Stop('an upload to %s ended with %d' % (who, status))

    # --- before the run -----------------------------------------------------------------------------

    def plan(self):
        """What runs: the commit, and the hashes of programs and tools. It refuses what does not fit."""
        commit = git('rev-parse', 'HEAD')
        if git('status', '--porcelain', '--untracked-files=no'):
            raise Refused('the checkout is not clean')
        lines = ['run ' + self.a.run, 'commit ' + commit, 'steps ' + ' '.join(self.a.steps)]
        for name in BINARIES:
            path = Path(self.a.bin) / name
            if not path.is_file():
                raise Refused('%s has no %s' % (self.a.bin, name))
            lines.append('%s %s' % (name, sha256(path)))
        # In / and with the go that is here: else go may look for another one, over the network.
        built = subprocess.run(['go', 'version', '-m', str((Path(self.a.bin) / BINARIES[0]).resolve())], check=True, capture_output=True, text=True,
                               cwd='/', env=dict(os.environ, GOTOOLCHAIN='local')).stdout
        if 'vcs.revision=%s\n' % commit not in built or 'vcs.modified=false' not in built:
            raise Refused('homelabfs.freebsd is not a clean build of %s' % commit)
        lines += ['%s %s' % (t.name, sha256(t)) for t in TOOLS]
        return '\n'.join(lines) + '\n'

    def apart(self):
        """By how many seconds the clocks of the VMs differ. The best of three looks counts: a slow ssh blurs one."""
        return min(abs(self.ahead('freebsd') - self.ahead('rocky')) for _ in range(3))

    def ahead(self, who):
        """The time is the last thing that the action says, so the end of the call is the moment to compare
        it with: before it come ssh and the start of a shell or of python, which may take seconds."""
        _, out = self.script(who, 'clock', limit=ASK_S)
        clock = re.search(rb'^CLOCK ([0-9.]+)$', out, re.M)
        if not clock:
            return float('inf') if who == 'freebsd' else 0.0
        return float(clock[1]) - time.time()

    def clocks(self, name):
        apart = self.apart()
        with open(self.evidence / 'clocks.txt', 'a') as f:
            f.write('%s %.2f\n' % (name, apart))
        if not apart <= verdict.CLOCK_S:
            raise Stop('before %s the clocks of the VMs are %.1f s apart' % (name, apart))

    def look(self):
        """(whether something is BAD, {who: output}) of both VMs. It changes nothing."""
        bad, outs = False, {}
        for who, args in (('freebsd', (self.a.pool,)), ('rocky', ())):
            status, out = self.script(who, 'facts', *args)
            print('== %s facts\n%s' % (who, out.decode(errors='replace').rstrip()), flush=True)
            bad, outs[who] = bad or status != 0, out
        apart = self.apart()
        print('%s the clocks of the VMs are %.1f s apart' % ('OK' if apart <= verdict.CLOCK_S else 'BAD', apart), flush=True)
        return bad or apart > verdict.CLOCK_S, outs

    # --- the run ----------------------------------------------------------------------------------

    def install(self):
        plan = self.plan()
        if self.evidence.exists():
            raise Refused('%s exists: a run name is never used twice' % self.evidence)
        bad, outs = self.look()
        if bad:
            raise Refused('a fact is BAD')
        self.evidence.mkdir(parents=True)
        self.write('plan.txt', plan.encode())
        for who, out in outs.items():
            self.write('facts-%s.txt' % who, out)
        hashes = dict(line.split(' ', 1) for line in plan.splitlines())
        files = {name: (Path(self.a.bin) / name).read_bytes() for name in BINARIES}
        there = '/var/tmp/hfs-' + self.a.run
        self.take('setup-freebsd', 'freebsd', 'setup', self.a.pool)
        self.upload('freebsd', files['homelabfs.freebsd'], 'cat >%s/root/bin/homelabfs' % there)
        self.upload('freebsd', files['hfs-lab.freebsd'], 'cat >%s/root/bin/hfs-lab' % there)
        self.take('install-freebsd', 'freebsd', 'install', hashes['homelabfs.freebsd'], hashes['hfs-lab.freebsd'])
        self.take('begin-freebsd', 'freebsd', 'begin')
        self.take('setup-rocky', 'rocky', 'setup')
        self.upload('rocky', files['hfs-lab.linux'], 'cat >%s/hfs-lab' % there)
        for v in 'ab':
            self.write('config-%s.json' % v, self.fetch('freebsd', 'config', v))
            self.upload('rocky', self.fetch('freebsd', 'guest-files', v), 'tar -x -f - -C %s/lab-%s' % (there, v))
        self.take('ready-rocky', 'rocky', 'ready', hashes['hfs-lab.linux'])

    def turn(self, t):
        if t.who == 'driver':
            time.sleep(t.args[0])
        elif t.action == 'back':
            self.wait_for_rocky(t)
        elif t.who == 'freebsd':
            self.take(t.label, 'freebsd', 'do', t.label, t.action, *t.args)
        else:
            self.take(t.label, 'rocky', t.action, *t.args)

    def wait_for_rocky(self, t):
        """M8. Nobody forces Rocky: if it does not come back, the run stops and a person looks."""
        print('== %s %s: until Rocky has booted again, at most %d s' % (time.strftime('%H:%M:%S'), t.label, BACK_S), flush=True)
        end = time.monotonic() + BACK_S
        while True:
            status, out = self.script('rocky', 'back', limit=ASK_S)
            if status == 0 or time.monotonic() > end:
                return self.keep(t.label, 'rocky', status, out)
            time.sleep(5)

    def logs(self):
        """Whole logs, also of a run that stopped. A log that is not there is no fault of its own."""
        for name in [kind + '-' + v for v in 'ab' for kind in ('state', 'supervise', 'alone')]:
            status, out = self.script('freebsd', 'log', name)
            if status == 0 and out:
                self.write(name + '.log', out)

    def judged(self):
        found = verdict.judge(self.evidence)
        self.write('verdict.txt', verdict.table(found).encode() + b'\n')
        print(verdict.table(found))
        return found

    def run(self):
        if self.a.facts:
            return int(self.look()[0])
        try:
            self.install()
            for name in self.a.steps:
                self.clocks(name)
                for t in verdict.plan([name]):
                    self.turn(t)
            self.clocks('end')
            self.take('end-freebsd', 'freebsd', 'do', 'end', 'end', '-')
        except (Stop, KeyboardInterrupt) as e:
            self.logs()
            self.judged()
            print('RESULT STOP %s: %s\nNothing was removed. Read "If it stops" in docs/lab/Restart-pair.md.' % (self.a.run, e or 'interrupted'))
            return 1
        self.logs()
        found = self.judged()
        if verdict.failed(found):
            print('RESULT FAIL %s: %s' % (self.a.run, self.evidence))
            return 1
        commit = re.search(r'(?m)^commit (\S+)$', (self.evidence / 'plan.txt').read_text())[1]
        self.write('README.md', README.format(run=self.a.run, day=time.strftime('%Y-%m-%d', time.gmtime()), commit=commit,
                                              steps=', '.join(s.replace('m', 'M', 1) for s in self.a.steps), table=verdict.table(found)).encode())
        print('RESULT PASS %s, a local pair, not f3: %s' % (self.a.run, self.evidence))
        return 0


def main(argv):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    for name in ('--run', '--bin', '--pool', '--freebsd', '--rocky'):
        p.add_argument(name, required=True)
    p.add_argument('--steps', default=','.join(verdict.STEPS))
    p.add_argument('--evidence')
    p.add_argument('--facts', action='store_true')
    a = p.parse_args(argv)
    try:
        if not re.fullmatch(r'restart-pair-[0-9]{8}-r[0-9]{1,2}', a.run):
            raise Refused('--run is restart-pair-YYYYMMDD-rN')
        asked = a.steps.lower().split(',')
        if set(asked) - set(verdict.STEPS):
            raise Refused('--steps has some of ' + ','.join(verdict.STEPS))
        a.steps = [s for s in verdict.STEPS if s in asked]
        return Drive(a).run()
    except (Refused, FileNotFoundError, subprocess.CalledProcessError) as e:  # the last two: git or go, before the run
        print('REFUSED %s' % e, file=sys.stderr)
        return 2


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
