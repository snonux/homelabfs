#!/usr/bin/env python3
"""restart-pair-drive.py (tasks mc5, 8m5): the driver of M1 to M8 and K2 on a local pair of VMs.

docs/lab/Restart-pair.md binds; read it first. It runs on the laptop:

    restart-pair-drive.py --run restart-pair-YYYYMMDD-rN --bin DIR --pool POOL
        --freebsd PREFIX --rocky PREFIX [--steps m1,m2,...] [--evidence DIR] [--facts]
    restart-pair-drive.py --run restart-pair-YYYYMMDD-rN --freebsd PREFIX --read-again OLD --evidence NEW

Each PREFIX is a command that runs one more argument as root in that VM, with stdin, such as
'ssh -o BatchMode=yes root@VM'. DIR has homelabfs.freebsd, hfs-lab.freebsd and hfs-lab.linux.
Without --steps all of them run; M8 reboots Rocky and is the last.

The turns are those of the plan in restart_pair_judge.py, one after the other: the VMs share
nothing. Before each step and at the end the driver compares their clocks, because the rules use
the times of both, and writes down the load of this machine and of both VMs. The first command that fails ends the run. Then nothing is repeated, repaired or
removed. The scripts go to the VMs on stdin; the client's keys go from one VM to the other
through this program's memory and into no file here. A prefix that names a lab host or a jump host is refused.
Beyond the two prefixes nothing here needs a network: this machine may have the loopback only. What ssh says on its standard error is shown
and not kept, since it can name hosts. --facts looks at both VMs and changes nothing. --read-again judges a run of K2
once more with the rules of this checkout: it copies the evidence OLD to NEW and reads the captures again that the FreeBSD VM
still has. It changes nothing there, and nothing in OLD.

Exit: 0 every step PASS (M7 is always INCONCLUSIVE) or facts without a BAD, 1 STOP or FAIL,
2 refused before anything was changed, 3 no FAIL and no PASS: M7 alone, or a kind of call of K2 is NOT SHOWN.
"""
import argparse
import concurrent.futures
import getopt
import hashlib
import math
import os
import re
import shlex
import shutil
import subprocess
import sys
import time
from pathlib import Path

import restart_pair_inside as inside
import restart_pair_judge as verdict
import restart_pair_wire as wire

LAB = Path(__file__).resolve().parent
REPO = LAB.parent.parent
SCRIPTS = {'freebsd': LAB / 'restart-pair.sh', 'rocky': LAB / 'restart-pair-rocky.py'}
SHELLS = {'freebsd': 'exec /bin/sh -s -- ', 'rocky': 'exec python3 -I - '}
BINARIES = ('homelabfs.freebsd', 'hfs-lab.freebsd', 'hfs-lab.linux')
TOOLS = (*SCRIPTS.values(), LAB / 'restart-pair-drive.py', LAB / 'restart_pair_judge.py',
         LAB / 'restart_pair_inside.py', LAB / 'restart_pair_wire.py')
PORT = 32049           # of volume a, which K2 uses
CALL_S = 900           # one turn; the longest is a gap of 300 s with its start
# Hosts that no prefix may name, also not as a jump or a user@host; f3 carries production.
LAB_HOST = re.compile(r'(?:f[0-3]|r[0-2]|hfs-test[0-9]+)(?:\..*)?|rocky\.lan.*', re.I)
SSH_OPTIONS = '46AaCfGgKkMNnqsTtVvXxYyB:b:c:D:E:e:F:I:i:J:L:l:m:O:o:P:p:Q:R:S:W:w:'  # as ssh(1) reads them
BACK_S, ASK_S = 1800, 60  # M8: until Rocky is back, and one question meanwhile

README = """# The automatic restart on a local pair of VMs ({run})

**Local pair, not f3.** {day}, tasks mc5 and 8m5, steps {steps} of the [run sheet](../../Restart-pair.md), which has the rules, and says what
only the lab can show. FreeBSD with ZFS and Rocky ran as two VMs on one laptop: `nfs-supervise` with
`"nfs_restart_after_kill": true` and `nfs-serve` in a jail, Rocky's kernel as client. Program: commit `{commit}`.

Verdicts of `restart_pair_judge.py`:

{table}

K2, if it ran: a call counts as hit only if the server had begun it before the kill, sent no answer, and got it again with the same XID. M7 needs a kubelet, so its verdict is always INCONCLUSIVE; what is measured is the mount's half. The key stays off by
default. Whether this counts is for the independent review to say.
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


def no_lab_host(prefix):
    """Refuses a lab host's name wherever it stands, also behind an option without a space: -Jf3, -W[f3]:22."""
    for word in prefix:
        ends = [word[k:] for k in range(2, len(word))] if re.match('-[^-]', word) else []
        names = re.split(r'[^\w.-]+', word) + [re.split(r'[^\w.-]+', end)[0] for end in ends]
        for name in names:
            if LAB_HOST.fullmatch(name):
                raise Refused('%s is a lab host: this is for two disposable VMs only' % name)


def no_jump(prefix):
    """Refuses any jump: both VMs are reached directly. First the words, and then what ssh makes of them and of
    its configuration (ssh -G), which contacts nobody."""
    at = next((i for i, word in enumerate(prefix) if os.path.basename(word) == 'ssh'), None)
    if at is None:
        return
    words = prefix[at + 1:]
    options = []
    for _ in range(2):  # before the host and after it; what follows then is a command
        try:
            some, words = getopt.getopt(words, SSH_OPTIONS)
        except getopt.GetoptError as e:
            raise Refused("ssh's options are not clear: %s" % e) from None
        options, words = options + some, words[1:]
    if any(k in ('-J', '-W') or k == '-o' and re.match(r'\s*proxy(jump|command)\b', v, re.I) for k, v in options):
        raise Refused('the prefix has a jump host: both VMs are reached directly')
    said = subprocess.run([*prefix[:at + 1], '-G', *prefix[at + 1:]], check=True, stdin=subprocess.DEVNULL, capture_output=True, text=True).stdout
    for line in said.splitlines():
        key, _, value = line.partition(' ')
        if key in ('proxyjump', 'proxycommand') and value != 'none':
            raise Refused('the ssh configuration has a jump host: both VMs are reached directly')
        if key in ('hostname', 'host') and LAB_HOST.fullmatch(value):
            raise Refused('%s is a lab host: the ssh configuration leads there' % value)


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
        self.a, self.loads = a, {}
        self.prefix = {'freebsd': shlex.split(a.freebsd), 'rocky': shlex.split(a.rocky or '')}
        for check in (no_lab_host, no_jump):
            for prefix in self.prefix.values():
                check(prefix)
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

    @staticmethod
    def say(what):
        print('== %s %s' % (time.strftime('%H:%M:%S'), getattr(what, 'label', what)), flush=True)

    def take(self, label, who, action, *args):
        self.say(label)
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
        looks = [(self.ahead('freebsd'), self.ahead('rocky')) for _ in range(3)]
        return min((abs(a - b) for a, b in looks if a is not None and b is not None), default=math.nan)

    def ahead(self, who):
        """The time is the last thing that the action says, so the end of the call is the moment to compare
        it with: before it come ssh and the start of a shell or of python, which may take seconds.
        No answer is no number."""
        _, out = self.script(who, 'clock', limit=ASK_S)
        clock = re.search(rb'^CLOCK ([0-9.]+)$', out, re.M)
        ahead = float(clock[1]) - time.time() if clock else None
        for key, value in re.findall(rb'^(LOAD|STOLEN) ([0-9.]+)$', out, re.M):
            self.loads['%s.%s' % (who, key.decode().lower())] = float(value)
        return ahead

    def load(self, name):
        """One line for load.txt: this machine now, and both VMs as they said when their clocks were asked."""
        now, self.loads = dict(self.loads), {}
        with open('/proc/loadavg') if os.path.exists('/proc/loadavg') else open(os.devnull) as f:
            for word in f.read().split()[:1]:
                now['laptop.load'] = float(word)
        waited = vms_waited()
        if waited is not None:
            now['laptop.vms_waited'] = waited
        return ' '.join([name, *('%s=%.2f' % x for x in sorted(now.items()))])

    def clocks(self, name):
        apart = self.apart()
        with open(self.evidence / 'clocks.txt', 'a') as f:
            f.write('%s %.2f\n' % (name, apart))
        self.note_load(name)
        if not apart <= verdict.CLOCK_S:
            raise Stop('before %s the clocks of the VMs are %.1f s apart' % (name, apart))

    def note_load(self, name):
        with open(self.evidence / 'load.txt', 'a') as f:
            f.write(self.load(name) + '\n')

    def stopped(self):
        """The load when the run stopped: whether a limit was broken by the product or by a busy machine."""
        for who in SCRIPTS:
            self.ahead(who)
        self.note_load('stop')

    def look(self):
        """(whether something is BAD, {who: output}) of both VMs. It changes nothing."""
        bad, outs = False, {}
        for who, args in (('freebsd', (self.a.pool,)), ('rocky', ())):
            status, out = self.script(who, 'facts', *args)
            print('== %s facts\n%s' % (who, out.decode(errors='replace').rstrip()), flush=True)
            bad, outs[who] = bad or status != 0, out
        apart = self.apart()
        agree = apart <= verdict.CLOCK_S  # nan: a VM did not say its time
        print('%s the clocks of the VMs are %.1f s apart' % ('OK' if agree else 'BAD', apart), flush=True)
        print(self.load('load'), flush=True)
        return bad or not agree, outs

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

    def step(self, name):
        """Turn after turn; only a strike waits for the writers of the turn after it, so these two run at once."""
        turns, at, kills = verdict.plan([name]), 0, 0
        while at < len(turns):
            t = turns[at]
            at += 1
            if t.action == 'strike':
                self.struck(t, turns[at])
                at, kills = at + 1, kills + 1
            else:
                self.turn(t)
            if t.action == 'wire' and kills < inside.KILLS and self.slow(turns[at - 4:at]):
                print('   a start took %d s or more: no more kills, and the run ends by plan' % inside.SLOW_S, flush=True)
                turns = verdict.plan([name], kills)

    def slow(self, turns):
        """Whether the SIGHUP or the restart of this kill came near the time after which the supervisor gives up."""
        parts = {t.action: verdict.Part(t, (self.evidence / (t.label + '.txt')).read_text(errors='replace')) for t in turns}
        return verdict.slow_at(parts['arm'], parts['strike'])

    def struck(self, strike, burst):
        self.say(strike)
        self.say(burst)
        with concurrent.futures.ThreadPoolExecutor(1) as pool:
            waits = pool.submit(self.script, 'freebsd', 'do', strike.label, strike.action, *strike.args)
            wrote = self.script('rocky', burst.action, *burst.args)
            status, out = waits.result()
        # Both are kept before either ends the run. Ctrl-C while they run keeps neither; the VMs have them.
        try:
            self.keep(strike.label, 'freebsd', status, out)
        finally:
            self.keep(burst.label, 'rocky', *wrote)
        self.killed = re.search(rb'^READ killed (\d+\.\d+)$', out, re.M)

    def read_wire(self, t):
        """The capture goes through this program's memory; only what it says of the calls is kept."""
        self.write(t.label + '.calls', self.told(t.label, self.armed, self.killed).encode())

    def told(self, label, armed, killed):
        data = self.fetch('freebsd', 'capture', armed)
        try:
            return wire.told(data, PORT, float(killed[1]))
        except (wire.Unreadable, TypeError) as e:
            raise Stop('%s: the capture cannot be read: %s' % (label, e)) from None

    def read_again(self):
        """The evidence of an earlier run of K2, with the captures read by the reader of this checkout. A turn that
        has no count of dropped packets gets it from what tcpdump said, in a file of its own."""
        old = Path(self.a.read_again)
        try:
            e = verdict.Evidence(old)
        except (verdict.Missing, ValueError) as err:
            raise Refused('%s: %s' % (old, err)) from None
        if e.plan.get('run') != self.a.run:
            raise Refused('%s is of %s' % (old, e.plan.get('run')))
        if self.evidence.exists():
            raise Refused('%s exists' % self.evidence)
        shutil.copytree(old, self.evidence, ignore=shutil.ignore_patterns('*.calls', 'verdict.txt', 'README.md', 'read-again.txt'))
        self.write('read-again.txt', ''.join('%s %s\n' % (x.name, sha256(x)) for x in TOOLS).encode())
        armed = killed = None
        for label, _, status in e.turns:
            text = e.text(label + '.txt')
            if label.endswith('-arm'):
                armed = label
            elif re.fullmatch('k2-[0-9]+-strike', label):
                killed = re.search(r'(?m)^READ killed (\d+\.\d+)$', text)
            elif re.fullmatch('k2-[0-9]+-wire', label) and status == '0':
                self.say(label)
                self.write(label + '.calls', self.told(label, armed, killed).encode())
                if re.search('(?m)^READ dropped *$', text):
                    self.write(label + '.dropped', self.fetch('freebsd', 'dropped', armed))
        found = self.judged()
        return 1 if verdict.failed(found) else 0 if verdict.passed(found) else 3

    def turn(self, t):
        if t.who == 'driver':
            time.sleep(t.args[0])
        elif t.action == 'back':
            self.wait_for_rocky(t)
        elif t.who == 'freebsd':
            self.take(t.label, 'freebsd', 'do', t.label, t.action, *t.args)
            if t.action == 'arm':
                self.armed = t.label
            elif t.action == 'wire':
                self.read_wire(t)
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
        if self.a.read_again:
            return self.read_again()
        try:
            self.install()
            for name in self.a.steps:
                self.clocks(name)
                self.step(name)
            self.clocks('end')
            self.take('end-freebsd', 'freebsd', 'do', 'end', 'end', '-')
        except (Stop, KeyboardInterrupt) as e:
            self.stopped()
            self.logs()
            self.judged()
            print('RESULT STOP %s: %s\nNothing was removed. Read "If it stops" in docs/lab/Restart-pair.md.' % (self.a.run, str(e) or 'interrupted'))
            return 1
        self.logs()
        found = self.judged()
        if verdict.failed(found):
            print('RESULT FAIL %s: %s' % (self.a.run, self.evidence))
            return 1
        commit = re.search(r'(?m)^commit (\S+)$', (self.evidence / 'plan.txt').read_text())[1]
        self.write('README.md', README.format(run=self.a.run, day=time.strftime('%Y-%m-%d', time.gmtime()), commit=commit,
                                              steps=', '.join(s.replace('m', 'M', 1) for s in self.a.steps), table=verdict.table(found)).encode())
        if verdict.unshown(found):
            print('RESULT NOT SHOWN %s: %s; no FAIL: %s' % (self.a.run, ', '.join(map(verdict.title, verdict.unshown(found))), self.evidence))
            return 3
        if not verdict.passed(found):
            print('RESULT INCONCLUSIVE %s, no step has a PASS: %s' % (self.a.run, self.evidence))
            return 3
        print('RESULT PASS %s, a local pair, not f3: %s' % (self.a.run, self.evidence))
        return 0


def main(argv):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    for name in ('--run', '--freebsd'):
        p.add_argument(name, required=True)
    for name in ('--bin', '--pool', '--rocky'):
        p.add_argument(name, help='needed for a run and for --facts')
    p.add_argument('--read-again', metavar='OLD', help='the evidence of a run of K2, to be judged once more')
    p.add_argument('--steps', default=','.join(verdict.USUAL), help='default: all but k2, which has a run of its own')
    p.add_argument('--evidence')
    p.add_argument('--facts', action='store_true')
    a = p.parse_args(argv)
    try:
        if not re.fullmatch(r'restart-pair-[0-9]{8}-r[0-9]{1,2}', a.run):
            raise Refused('--run is restart-pair-YYYYMMDD-rN')
        if a.read_again and not a.evidence or not a.read_again and not (a.bin and a.pool and a.rocky):
            raise Refused('a run needs --bin, --pool and --rocky; --read-again needs --evidence')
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
