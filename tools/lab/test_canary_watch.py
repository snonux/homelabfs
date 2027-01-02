#!/usr/bin/env python3
"""Tests of canary-watch.sh (task vk5, CN7 of docs/design/Canary-plan.md).

Nothing here reaches a lab host. Two rigs:

* Played: the watcher's `run` in the foreground under dash, with every
  command it calls a fake. `date` and `sysctl kern.boottime` read a clock
  file, `sleep` moves it and runs the test's events, `timeout` plays an
  answer that does not come. nfs7-serve.sh is a fake that notes the
  heartbeats and the fail calls. A day of looks takes seconds.
* Real: the real nfs7-serve.sh with its dead-man (the rig and fakes of
  test_nfs7_tools.py), short times, the real clock: a watcher that is
  killed or stopped, a daemon that does not answer and the end time each
  end in SIGUSR1 to the fake daemon.

Run it with  python3 -B -m unittest test_canary_watch  in tools/lab.
"""
from pathlib import Path
import concurrent.futures
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import canary_eval as ce  # noqa: E402
import nfs7_jailmodel as model  # noqa: E402
import test_canary_eval as te  # noqa: E402
import test_nfs7_tools as nt  # noqa: E402

RUN = 'canary-20261224-r1'
NAME = 'w6'
TOOL = HERE / 'canary-watch.sh'
START = te.T0 + 1810
BOOT = START - 5000
# The played daemon's and dead-man's PIDs. The fake ps answers for them from its own files and never asks the
# machine, so a real process that has one of these numbers (a Linux with a large kernel.pid_max) changes nothing.
PID = 54242
DEADMAN_PID = 54300


def small_sh():
    """The shell the tools run under here: dash; where it is missing another small POSIX sh; else none, and the
    tests that need one skip (f3's own is FreeBSD's sh; bash is not asked, it takes forms that sh does not)."""
    for argv in (['dash'], ['busybox', 'sh'], ['ash'], ['mksh'], ['yash']):
        if shutil.which(argv[0]) and sh_fits(argv):
            return argv
    return None


def sh_fits(argv):
    """ARGV runs the tools as f3's sh does (review vk5, A6): it counts past 32 bits (mksh does not: 3 GiB was less
    than the limit), and it takes `ps` and `sleep` from PATH (a busybox runs its own applets, past the fakes)."""
    tmp = Path(tempfile.mkdtemp(prefix='canary-sh-', dir='/var/tmp'))
    try:
        for name in ('ps', 'sleep'):
            (tmp / name).write_text('#!/bin/sh\necho fake-%s\n' % name)
            (tmp / name).chmod(0o755)
        p = subprocess.run([*argv, '-c', 'echo $((3221225472 > 1073741824)); ps; sleep 0'], capture_output=True, text=True, timeout=20,
                           env={'PATH': '%s:/usr/bin:/bin' % tmp})
        return (p.returncode, p.stdout) == (0, '1\nfake-ps\nfake-sleep\n')
    except (OSError, subprocess.SubprocessError):
        return False
    finally:
        shutil.rmtree(tmp, True)


SH = small_sh()
PS_S = int(re.search(r'^PS_S=(\d+)', TOOL.read_text(), re.M)[1])  # how long the watcher waits for an answer of ps
NO_SH = 'no dash and no other small sh that runs the tools as f3 does (busybox, ash, mksh, yash) on this machine'


def need_sh(test):
    if SH is None:
        test.skipTest(NO_SH)


def pid_limit():
    """The largest PID the fake FreeBSD ps takes. FreeBSD's is 99999; the tests' own processes are real ones of
    this machine, whose PIDs go to kernel.pid_max (4194304 on a Fedora), so the fake takes those too."""
    try:
        return max(99999, int(Path('/proc/sys/kernel/pid_max').read_text()))
    except (OSError, ValueError):
        return 4194304


TOO_LARGE = 99999999  # over FreeBSD's limit and over any Linux's (at most 4194304)
SINCE = 5000 - 610  # when the fake daemon began, in seconds since the played boot
BEGAN = 'Thu Dec 24 00:20:00 2026'
# The daemon's command line as f3's ps shows it: jexec keeps the PID, the paths are the jail's.
COMMAND = '/var/tmp/hfs-nfs7-%s/bin/homelabfs nfs-serve --config /var/tmp/hfs-nfs7-%s/%s/config.json --disposable-validation\n' % (RUN, RUN, NAME)
MIB = 1 << 20
GIB = 1 << 30
BASE = '/var/tmp'  # where the other canary tests work; btrfs on the test machines

# Every fake counts itself, one byte appended to FAKE/n (the commands of a pipe run at
# the same time). The first that sees FAKE/kill-at reached kills the watcher before it runs.
# It does not run then, with one exception: the mv that hands over the answer of a ps. That is
# done by a process of its own (PS_ONE), which a kill of the watcher does not reach. Left out, the
# answer would never come and the loop beside it would say for good that the ps is under way:
# no kill of a watcher can bring that about, and no later start would be let in.
COUNT = '''printf x >>"$FAKE/n"
if [ -e "$FAKE/kill-at" ] && [ "$(/usr/bin/wc -c <"$FAKE/n")" -ge "$(/bin/cat "$FAKE/kill-at")" ] && /bin/mkdir "$FAKE/killed" 2>/dev/null; then
	echo "${0##*/}" >"$FAKE/killed/before"
	kill -9 "$(/bin/cat "$FAKE/pid")"
	case "$0 $*" in *"/mv "*"/hfs-ps."*".new "*) ;; *) exit 137 ;; esac
fi
'''
DATE = '''c=$(/bin/cat "$FAKE/clock")
case "$*" in
"+%s") echo "$c" ;;
"-u -r "*) exec /bin/date -u -d "@$3" "$4" ;;
"-u "*) exec /bin/date -u -d "@$c" "$2" ;;
*) exit 64 ;;
esac'''
SLEEP = '''s=${1%.*}
c=$(($(/bin/cat "$FAKE/clock") + ${s:-0} + $(/bin/cat "$FAKE/oversleep" 2>/dev/null || echo 0)))
/bin/rm -f "$FAKE/oversleep"
echo "$c" >"$FAKE/clock"
[ ! -x "$FAKE/events" ] || "$FAKE/events" "$c"'''
SYSCTL = '''case "$*" in
"-n kern.boottime")
	[ ! -e "$FAKE/boot-fails" ] || exit 1
	echo "{ sec = $(/bin/cat "$FAKE/boot"), usec = 0 } Thu Dec 24 00:00:00 2026" ;;
"-n vm.stats.vm.v_swappgsout vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count vm.stats.vm.v_laundry_count hw.pagesize")
	[ ! -e "$FAKE/vm-fails" ] || exit 1
	date +%s >>"$FAKE/vm-reads"
	/bin/cat "$FAKE/vm" ;;
*) echo "sysctl $*" >>"$FAKE/forbidden"; exit 64 ;;
esac'''
SWAPINFO = '''[ "$*" = "-k" ] || { echo "swapinfo $*" >>"$FAKE/forbidden"; exit 64; }
[ ! -e "$FAKE/swapinfo-fails" ] || exit 1
/bin/cat "$FAKE/swapinfo"'''
TIMEOUT = '''case $1 in -k) exec /usr/bin/timeout "$@" ;; esac  # the tools' own ps (review vk5, A2): a real limit
fg=''
if [ "$1" = --foreground ]; then
	case "$3 $4" in '/bin/sh -c') exec /usr/bin/timeout "$@" ;; esac  # the small shells of the tools' own ps
	fg=1; shift
fi
n=$1; shift
for a; do case $a in status | metrics | zfs | swapinfo | fail) what=$a; break ;; esac; done
# FreeBSD's timeout without --foreground is the reaper of all its descendants and ends when none is left. A ps that no
# signal ends, left behind by status or fail, is played by a file: such a timeout then never comes back (review vk5, C5).
case $fg$what in status | fail) [ ! -e "$FAKE/a-ps-that-cannot-end" ] || exec /bin/sleep 100000 ;; esac
if [ -e "$FAKE/hang-$what" ]; then
	echo "$(($(/bin/cat "$FAKE/clock") + n))" >"$FAKE/clock"
	exit 124
fi
exec "$@"'''
# ps as the watcher asks it. A PID with a file FAKE/lstart-PID began then, by the played clock; etimes is
# the clock less that, as FreeBSD's ps computes it (so a step that moves the clock, the boot time and
# lstart together leaves it). A real PID began 4000 + PID % 1000 seconds after the played boot.
# The proof before a signal asks pid, ppid, etimes, jid, uid and command in one call: the fake daemon is in
# jail 1 (FAKE/jid-PID says another), of this user (FAKE/uid-PID), with the run's command line (FAKE/command-PID).
# FreeBSD's ps refuses the whole call for a PID over kern.pid_max, 99999 ("process id too large"; seen on the operator's
# FreeBSD 15.1): so does this one, above pid_limit(): the tests' own shells are real processes of this machine.
PS = '''case "$*" in
"-o pid= -o state= -o etimes= -o lstart= -p "* | "-ww -o pid= -o state= -o command= -p "*) ;;
"-ww -o pid= -o ppid= -o etimes= -o jid= -o uid= -o command= -p "*) ;;
*) echo "ps $*" >>"$FAKE/forbidden"; exit 64 ;;
esac
[ ! -e "$FAKE/ps-fails" ] || exit 1
for last; do :; done
for p in $(echo "$last" | /usr/bin/tr , " "); do
	[ "$p" -le PID_LIMIT ] || { echo "ps: $p: process id too large" >&2; exit 1; }
done
if [ "$5" = ppid= ]; then
	echo "$*" >>"$FAKE/proofs"
	[ ! -e "$FAKE/proof-fails" ] || exit 1
	c=$(/bin/cat "$FAKE/clock") b=$(/bin/cat "$FAKE/boot") u=$(/usr/bin/id -u)
	for p in $(echo "$last" | /usr/bin/tr , " "); do
		if [ -f "$FAKE/lstart-$p" ]; then
			l=$(/bin/cat "$FAKE/lstart-$p")
			[ -n "$l" ] || continue
			echo "$p 1 $((c - $(/bin/date -u -d "$l" +%s))) $(/bin/cat "$FAKE/jid-$p" 2>/dev/null || echo 1) $(/bin/cat "$FAKE/uid-$p" 2>/dev/null || echo "$u") $(/bin/cat "$FAKE/command-$p" 2>/dev/null || /bin/cat "$FAKE/command")"
		elif [ -n "$(/bin/ps -o pid= -p "$p" 2>/dev/null)" ]; then
			echo "$p 1 $((c - b - 4000 - p % 1000)) 0 $u $(/bin/ps -o command= -p "$p")"
		fi
	done
	exit 0
fi
case "$*" in *command=*) ;; *) [ ! -e "$FAKE/ps-slow" ] || echo "$(($(/bin/cat "$FAKE/clock") + $(/bin/cat "$FAKE/ps-slow")))" >"$FAKE/clock" ;; esac
c=$(/bin/cat "$FAKE/clock") b=$(/bin/cat "$FAKE/boot")
for last; do :; done
for p in $(echo "$last" | /usr/bin/tr , " "); do
	real=$(/bin/ps -o state= -p "$p" 2>/dev/null | /usr/bin/tr -d " ")
	if [ "$7" = command= ]; then
		if [ -f "$FAKE/command-$p" ]; then echo "$p S $(/bin/cat "$FAKE/command-$p")"; elif [ -n "$real" ]; then echo "$p $real $(/bin/ps -o command= -p "$p")"; fi
	elif [ -f "$FAKE/lstart-$p" ]; then
		l=$(/bin/cat "$FAKE/lstart-$p")
		[ -z "$l" ] || echo "$p S $((c - $(/bin/date -u -d "$l" +%s))) $l"
	elif [ -n "$real" ]; then
		echo "$p $real $((c - b - 4000 - p % 1000)) Thu Dec 24 00:00:00 2026"
	fi
done'''
KILL = '''echo "$* $(/bin/cat "$FAKE/clock")" >>"$FAKE/kills"
[ ! -e "$FAKE/kill-fails" ]'''
JEXEC = '''[ "$1 $3" = "hfsnfs7 metrics" ] || exit 64
# The jail's root is the run's directory, and /var/tmp/hfs-nfs7-RUN is a link there: the program refuses it.
case $7 in /var/tmp/hfs-nfs7-*) echo "path component is not a real directory: ${7%%/watcher*}" >&2; exit 1 ;; esac
[ ! -e "$FAKE/metrics-fails" ] || { /bin/cat "$FAKE/metrics-fails" >&2; exit 1; }
/bin/cp "$FAKE/prom" "$ROOTDIR/var/tmp/hfs-nfs7-%s$7/node.prom"'''
JEXEC = JEXEC.replace('%s$7', RUN + '$7')
ZFS = '''[ "$1 $2 $3 $4 $5" = "get -Hp -o value used" ] || { echo "zfs $*" >>"$FAKE/forbidden"; exit 64; }
[ ! -e "$FAKE/zfs-fails" ] || exit 1
/bin/cat "$FAKE/used"'''
DAEMON = 'echo "daemon $*" >>"$FAKE/daemons"'
JLS = '''[ ! -e "$FAKE/jls-fails" ] || exit 1
case "$*" in
"-j hfsnfs7 jid") /bin/cat "$FAKE/jail-jid" ;;
"-j hfsnfs7 path") /bin/cat "$FAKE/jail-path" ;;
*) echo "jls $*" >>"$FAKE/forbidden"; exit 64 ;;
esac'''
SERVE = '''#!/bin/sh
V=$(dirname "$0")/../%s
case $1 in
status)
	[ ! -e "$FAKE/status-fails" ] || exit 1
	if [ -e "$FAKE/status-once" ]; then /bin/mv "$FAKE/status-once" "$FAKE/status-fails"; fi  # this answer, then none
	/bin/cat "$FAKE/status" ;;
heartbeat) date +%%s >>"$FAKE/beats"; [ ! -e "$FAKE/heartbeat-fails" ] || exit 1; date +%%s >"$V/heartbeat" ;;
fail) date +%%s >>"$FAKE/fails"; echo "fake fail $*"; [ ! -e "$FAKE/fail-refused" ] || exit 2 ;;
*) echo "serve $*" >>"$FAKE/forbidden" ;;
esac
''' % NAME
WRAPPED = ('cat', 'mv', 'mkdir', 'rmdir', 'rm', 'sed', 'tr', 'cut', 'head', 'tail', 'grep', 'wc')
NFSSTATUS = ('{"enabled":true,"listen":"172.31.254.1:32049","client":"172.31.254.2","max_connections":4,"logical_bytes":67108864,'
             '"epoch":1,"serving":%s,"domain_closed":%s,"open_connections":1,"calls":37}')
PROM = ('# TYPE homelabfs_history_use gauge\nhomelabfs_history_use{limit="bytes",volume="v"} 4096\n'
        'homelabfs_history_use{limit="operations",volume="v"} %d\nhomelabfs_history_limit{limit="operations",volume="v"} 16384\n')


def flag(value):
    return 'true' if value else 'false'


def no_proof(code, kill):
    """The lines of shell CODE that send a signal (the form KILL) and do not come right after the proof."""
    lines = code.splitlines()
    after_if = lambda i: lines[i - 1].strip() == 'fi' and any(re.match(r'\s*if ! proved "\$2" "\$3" "\$\{4-\}"; then$', l) for l in lines[i - 5:i - 1])
    return [l for i, l in enumerate(lines) if re.search(kill, l) and not after_if(i) and not re.match(r'\s*proved "\$[A-Za-z0-9]+" .*\|\|', lines[i - 1])
            and not (lines[i - 1].lstrip().startswith('{ note "no signal') and re.match(r'\s*proved "\$[A-Za-z0-9]+" .*\|\|$', lines[i - 2]))]


class Played(unittest.TestCase):
    """The watcher's looks under a played clock."""

    tick = None  # TICK_S, if a test wants longer steps

    def setUp(self):
        need_sh(self)
        self.tmp = Path(tempfile.mkdtemp(prefix='canary-watch-', dir=BASE))
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.root, self.fake, self.bin = self.tmp / 'root', self.tmp / 'fake', self.tmp / 'bin'
        self.rundir = self.root / 'var/tmp' / ('hfs-nfs7-' + RUN)
        self.vol, self.w = self.rundir / NAME, self.rundir / 'watcher'
        for d in (self.fake, self.bin, self.rundir / 'bin', self.vol, self.w / 'metrics'):
            d.mkdir(parents=True)
        fakes = {'date': DATE, 'sleep': SLEEP, 'sysctl': SYSCTL, 'timeout': TIMEOUT, 'ps': PS.replace('PID_LIMIT', str(pid_limit())), 'jexec': JEXEC, 'zfs': ZFS, 'daemon': DAEMON,
                 'swapinfo': SWAPINFO, 'awk': 'exec /usr/bin/awk "$@"', 'kill': KILL, 'jls': JLS}
        fakes.update({n: 'exec %s "$@"' % shutil.which(n, path='/usr/bin:/bin') for n in WRAPPED})
        for name, body in fakes.items():
            self.program(self.bin / name, '#!/bin/sh\n' + COUNT + body + '\n')
        text = TOOL.read_text().replace('\nROOT=\n', '\nROOT=%s\n' % self.root, 1).replace('\nKILL=/bin/kill\n', '\nKILL=%s/kill\n' % self.bin, 1)
        self.assertIn('\nKILL=%s/kill\n' % self.bin, text)
        if self.tick:
            text = text.replace('\nTICK_S=10 ', '\nTICK_S=%d ' % self.tick, 1)
        self.assertIn('ROOT=%s\n' % self.root, text)
        self.script = self.rundir / 'bin/canary-watch.sh'
        self.script.write_text(text)
        self.program(self.rundir / 'bin/nfs7-serve.sh', SERVE.replace('#!/bin/sh\n', '#!/bin/sh\n' + COUNT, 1))
        self.env = {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % self.bin, 'FAKE': str(self.fake), 'LC_ALL': 'C',
                    'ROOTDIR': str(self.root), 'W': str(self.w)}
        self.events = []
        self.clock(START)
        (self.fake / 'boot').write_text('%d\n' % BOOT)
        (self.fake / ('lstart-%d' % PID)).write_text(BEGAN + '\n')
        (self.vol / 'deadman.pid').write_text('%d\n' % DEADMAN_PID)
        (self.fake / ('command-%d' % DEADMAN_PID)).write_text('/bin/sh %s/bin/nfs7-serve.sh deadman --run %s --name %s --apply\n' % (self.rundir, RUN, NAME))
        (self.fake / 'jail-jid').write_text('1\n')
        (self.fake / 'jail-path').write_text('%s\n' % self.rundir)
        (self.fake / 'command').write_text(COMMAND)
        (self.fake / 'used').write_text('%d\n' % (1 << 30))
        self.history(2500)
        self.swap(0)
        self.vm()
        self.status()
        (self.w / 'end').write_text('%d\n' % (START + 86400))
        (self.w / 'dataset').write_text('zroot/hfs-canary/%s\n' % RUN)

    @staticmethod
    def program(path, text):
        path.write_text(text)
        path.chmod(0o755)

    def clock(self, at):
        (self.fake / 'clock').write_text('%d\n' % at)

    def swap(self, used_kib, total_kib=2 * 1024 * 1024, devices=1, name='swapinfo'):
        """swapinfo -k as FreeBSD prints it; with two devices a Total line follows."""
        rows = ['Device          1K-blocks     Used    Avail Capacity']
        rows += ['/dev/ada%dp3 %d %d %d %d%%' % (i, total_kib // devices, used_kib // devices, (total_kib - used_kib) // devices, 0) for i in range(devices)]
        if devices > 1:
            rows.append('Total %d %d %d 0%%' % (total_kib, used_kib, total_kib - used_kib))
        (self.fake / name).write_text(''.join(r + '\n' for r in rows))

    def vm(self, out=1000, free=3 * GIB // 4096, inactive=GIB // 4096, laundry=0, page=4096, name='vm'):
        (self.fake / name).write_text(''.join('%d\n' % v for v in (out, free, inactive, laundry, page)))

    def history(self, operations):
        (self.fake / 'prom').write_text(PROM % operations)

    def status_text(self, alive=True, pid=PID, life='life-1', mode='run', rss=100 * 1024, swap='-', serving=True, closed=False, nfs=True):
        lines = ['VOLUME x', 'JAIL up', 'LIFETIME %s MODE %s' % (life, mode)]
        lines += ['ALIVE yes PID %s' % pid, 'RSS %s' % rss] if alive else ['ALIVE no', 'RSS -']
        lines += ['SWAP %s' % swap, 'READY {"profile":"disposable-validation","fail_for_good":true}']
        if alive and mode == 'run':
            lines.append('NFSSTATUS ' + (NFSSTATUS % (flag(serving), flag(closed)) if nfs else ''))
        return ''.join(l + '\n' for l in lines + ['HEARTBEAT age 3 s'])

    def status(self, **kw):
        (self.fake / 'status').write_text(self.status_text(**kw))

    def at(self, offset, command):
        """COMMAND (sh) in the first sleep that reaches START + offset, before the look there."""
        self.events.append((offset, command))

    def status_at(self, offset, **kw):
        name = 'status-%d' % len(self.events)
        (self.fake / name).write_text(self.status_text(**kw))
        self.at(offset, '/bin/cp "$FAKE/%s" "$FAKE/status"' % name)

    def arm(self, seconds=None):
        """Write what the played clock does at its times; SECONDS: watcher/stop is made then."""
        if seconds is not None:
            self.at(seconds, ': >"$W/stop"')
        body = ''.join('[ "$1" -lt %d ] || [ -e "$FAKE/did-%d" ] || { : >"$FAKE/did-%d"; %s; }\n' % (START + t, i, i, c)
                       for i, (t, c) in enumerate(self.events))
        self.program(self.fake / 'events', '#!/bin/sh\n' + body)

    def watch(self, seconds=None, *args, pid=False, armed=False):
        """The watcher's run; SECONDS: watcher/stop is made then."""
        if not armed:
            self.arm(seconds)
        cmd = [*SH, str(self.script), 'run', '--run', RUN, '--name', NAME, '--apply', *args]
        if pid:
            cmd = [*SH, '-c', 'echo $$ >"$FAKE/pid"; exec "$@"', 'x'] + cmd
        return subprocess.run(cmd, env=self.env, capture_output=True, text=True, timeout=120)

    def act(self, action, *args):
        return subprocess.run([*SH, str(self.script), action, '--run', RUN, '--name', NAME, *args],
                              env=self.env, capture_output=True, text=True, timeout=60)

    def times(self, name):
        f = self.fake / name
        return [int(x) - START for x in f.read_text().split()] if f.exists() else []

    def beats(self):
        return self.times('beats')

    def fails(self):
        return self.times('fails')

    def kills(self):
        """The watcher's own signals: (arguments, seconds after START)."""
        f = self.fake / 'kills'
        return [(l.rsplit(' ', 1)[0], int(l.rsplit(' ', 1)[1]) - START) for l in f.read_text().splitlines()] if f.exists() else []

    def rows(self):
        f = self.w / 'minutes.jsonl'
        return [json.loads(l) for l in f.read_text().splitlines()] if f.exists() else []

    def log(self):
        f = self.w / 'watcher.log'
        return f.read_text() if f.exists() else ''

    def ended(self):
        f = self.w / 'ended'
        return f.read_text() if f.exists() else ''

    def assertHarmless(self):
        self.assertFalse((self.fake / 'forbidden').exists(), 'a call that only reads was expected')


class Good(Played):
    def test_a_good_run_gives_a_heartbeat_at_every_look(self):
        p = self.watch(300)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.beats(), list(range(0, 301, 10)))
        self.assertEqual(self.fails(), [])
        self.assertFalse(self.ended())
        self.assertFalse((self.w / 'lock').exists(), 'the lock is left after a normal end')
        self.assertHarmless()

    def test_a_line_every_minute_in_the_form_of_the_evidence(self):
        self.watch(600)
        rows = self.rows()
        self.assertEqual([te.T0 + 1810 + 60 * i for i in range(11)], [ce.seconds(r['at'], 'x') for r in rows])
        for r in rows:
            self.assertEqual(sorted(r), list(ce.MINUTE_KEYS))
            self.assertEqual(r, dict(r, rss_bytes=100 * MIB, swap_bytes=0, history_operations=2500, dataset_used_bytes=1 << 30,
                                     serving=True, heartbeat=True, swap_total_bytes=2 * GIB, swap_out_pages=0, free_bytes=3 * GIB,
                                     inactive_bytes=GIB, laundry_bytes=0, boot_at=BOOT, daemon_pid=PID, daemon_started=BEGAN))
        self.assertEqual(self.times('vm-reads'), list(range(0, 601, 60)), 'the host is read once a minute')

    def test_the_heartbeat_is_the_serve_tools_file(self):
        self.watch(20)
        self.assertEqual(int((self.vol / 'heartbeat').read_text()), START + 20)

    def test_the_workstation_is_not_needed(self):
        """An hour with nobody but the watcher: nothing ends."""
        self.watch(3600)
        self.assertEqual((len(self.beats()), self.fails(), self.ended()), (3600 // (self.tick or 10) + 1, [], ''))
        self.assertEqual(len(self.rows()), 61)

    def test_a_new_lifetime_of_the_daemon_is_seen_new(self):
        """F1: the driver starts the daemon again; another PID in another lifetime."""
        (self.fake / 'lstart-4300').write_text('Thu Dec 24 01:00:00 2026\n')
        self.status_at(30, alive=False)
        self.status_at(50, life='life-2', pid=4300)
        self.watch(100)
        self.assertEqual(self.beats(), [0, 10, 20, 50, 60, 70, 80, 90, 100])
        self.assertEqual((self.w / 'daemon.seen').read_text(), 'life-2|4300|%d|Thu Dec 24 01:00:00 2026\n' % (5000 + 1790))
        self.assertEqual(self.fails(), [])
        # Review uk5, E14: every line says which daemon it saw.
        self.assertEqual([(r['daemon_pid'], r['daemon_started']) for r in self.rows()],
                         [(PID, BEGAN), (None, None), (4300, 'Thu Dec 24 01:00:00 2026'), (4300, 'Thu Dec 24 01:00:00 2026')])

    def test_a_start_time_that_is_no_plain_text_is_not_written(self):
        (self.fake / ('lstart-%d' % PID)).write_text('Thu "Dec" 24 \\ 2026\n')
        self.watch(60)
        self.assertEqual([(r['daemon_pid'], r['daemon_started']) for r in self.rows()], [(PID, None), (PID, None)])

    def test_the_whole_evidence_passes_with_the_watchers_file(self):
        """The watcher's own lines in a whole good run: PASS."""
        top = self.tmp / 'run'
        top.mkdir()
        ev = te.build(top)
        self.watch(12590 - 1810)
        p = self.act('finish', '--apply')
        self.assertEqual(p.returncode, 0, p.stderr)
        shutil.copy(self.w / 'minutes.jsonl', ev / 'watcher/minutes.jsonl')
        ce.write_sums(ev)
        v = ce.evaluate(ev)
        self.assertEqual((v['verdict'], v['parts']['watcher']['verdict']), ('PASS', 'PASS'), v)


class WholeRun(Good):
    tick = 60  # fewer looks: the form of the lines is what counts

    def test_a_good_run_gives_a_heartbeat_at_every_look(self):
        self.skipTest('in Good')

    test_a_line_every_minute_in_the_form_of_the_evidence = test_the_heartbeat_is_the_serve_tools_file = \
        test_a_new_lifetime_of_the_daemon_is_seen_new = test_a_good_run_gives_a_heartbeat_at_every_look


Good.test_the_whole_evidence_passes_with_the_watchers_file = lambda self: self.skipTest('in WholeRun')
Good.test_the_workstation_is_not_needed = lambda self: self.skipTest('in WholeRun, a look a minute: an hour of looks every 10 s takes half a minute')


class MetricsSaid(Played):
    """Why the history's use is not known stands in the watcher's log: once for each reason, not at every look."""

    def test_the_reason_is_kept(self):
        self.at(20, 'echo "** a first line" >"$FAKE/metrics-fails"; echo "path component is not a real directory: /x" >>"$FAKE/metrics-fails"')
        self.at(50, 'echo "metrics of volume v: no answer" >"$FAKE/metrics-fails"')
        self.at(80, '/bin/rm "$FAKE/metrics-fails"')
        self.at(100, 'touch "$FAKE/hang-metrics"')
        self.at(160, '/bin/rm "$FAKE/hang-metrics"')
        self.at(230, 'echo "metrics of volume v: no answer" >"$FAKE/metrics-fails"')
        self.watch(250)
        said = [l.split(' ', 1)[1] for l in self.log().splitlines() if 'homelabfs metrics' in l]
        self.assertEqual(said, ["the history's use is not known: homelabfs metrics, status %s" % s for s in (
            '1: ** a first line path component is not a real directory: /x', '1: metrics of volume v: no answer', '124: no word', '1: metrics of volume v: no answer')])
        self.assertIsNone(self.rows()[-1]['history_operations'])

    def test_a_long_reason_is_cut(self):
        (self.fake / 'metrics-fails').write_text('x' * 100000 + '\n')
        self.watch(30)
        said = [l for l in self.log().splitlines() if 'homelabfs metrics' in l]
        self.assertEqual(len(said), 1)
        self.assertLess(len(said[0]), 500)


class NotKnown(Played):
    """A value that cannot be read: no heartbeat, null in the line, no end by the watcher."""

    CASES = {
        'status hangs': ('touch "$FAKE/hang-status"', '/bin/rm "$FAKE/hang-status"', ('daemon_pid', 'daemon_started', 'rss_bytes', 'serving')),
        'status fails': ('touch "$FAKE/status-fails"', '/bin/rm "$FAKE/status-fails"', ('daemon_pid', 'daemon_started', 'rss_bytes', 'serving')),
        'metrics hang': ('touch "$FAKE/hang-metrics"', '/bin/rm "$FAKE/hang-metrics"', ('history_operations',)),
        'metrics fail': ('touch "$FAKE/metrics-fails"', '/bin/rm "$FAKE/metrics-fails"', ('history_operations',)),
        'no such series': ('/bin/cp "$FAKE/prom" "$FAKE/prom.was"; echo "homelabfs_up 1" >"$FAKE/prom"', '/bin/cp "$FAKE/prom.was" "$FAKE/prom"',
                           ('history_operations',)),
        'two series': ('/bin/cp "$FAKE/prom" "$FAKE/prom.was"; /bin/cat "$FAKE/prom.was" "$FAKE/prom.was" >"$FAKE/prom"',
                       '/bin/cp "$FAKE/prom.was" "$FAKE/prom"', ('history_operations',)),
        'a value that is no whole number': ('/bin/cp "$FAKE/prom" "$FAKE/prom.was"; /bin/sed "s/ 2500$/ 2.5e+03/" "$FAKE/prom.was" >"$FAKE/prom"',
                                            '/bin/cp "$FAKE/prom.was" "$FAKE/prom"', ('history_operations',)),
        'zfs hangs': ('touch "$FAKE/hang-zfs"', '/bin/rm "$FAKE/hang-zfs"', ('dataset_used_bytes',)),
        'zfs fails': ('touch "$FAKE/zfs-fails"', '/bin/rm "$FAKE/zfs-fails"', ('dataset_used_bytes',)),
        'zfs says a word': ('echo - >"$FAKE/used"', 'echo 1073741824 >"$FAKE/used"', ('dataset_used_bytes',)),
    }

    def test_each_unreadable_value_withholds_the_heartbeat_and_comes_back(self):
        for what, (breaks, cures, nulls) in self.CASES.items():
            with self.subTest(what):
                self.setUp()
                self.at(20, breaks)
                self.at(60, cures)
                self.watch(100)
                beats = self.beats()
                self.assertEqual([b for b in beats if b < 20], [0, 10], beats)
                self.assertEqual([b for b in beats if 20 <= b < 60], [], beats)
                self.assertGreaterEqual(len([b for b in beats if b >= 60]), 2, beats)
                bad = [r for r in self.rows() if not r['heartbeat']]
                self.assertTrue(bad, self.rows())
                self.assertEqual(sorted(k for k, v in bad[0].items() if v is None), sorted(nulls))
                self.assertEqual((self.fails(), self.ended()), ([], ''))
                self.assertIn('no heartbeat:', self.log())
                self.assertHarmless()

    def test_the_hosts_memory_that_cannot_be_read(self):
        """The swap is read at every look, the pages once a minute and, when unreadable, again at every look.
        Unreadable from 50 s (the pages: seen at 60 s), readable again at 110 s."""
        host = ('free_bytes', 'inactive_bytes', 'laundry_bytes', 'swap_out_pages')
        for what, breaks, cures, nulls in (
                ('swapinfo fails', 'touch "$FAKE/swapinfo-fails"', '/bin/rm "$FAKE/swapinfo-fails"', ('swap_bytes', 'swap_total_bytes')),
                ('swapinfo hangs', 'touch "$FAKE/hang-swapinfo"', '/bin/rm "$FAKE/hang-swapinfo"', ('swap_bytes', 'swap_total_bytes')),
                ('swapinfo says a word', '/bin/cp "$FAKE/swapinfo" "$FAKE/sw"; echo "x y z" >"$FAKE/swapinfo"; echo "d a b c" >>"$FAKE/swapinfo"',
                 '/bin/cp "$FAKE/sw" "$FAKE/swapinfo"', ('swap_bytes', 'swap_total_bytes')),
                ('sysctl fails', 'touch "$FAKE/vm-fails"', '/bin/rm "$FAKE/vm-fails"', host),
                ('four values', '/bin/cp "$FAKE/vm" "$FAKE/vm.was"; /bin/sed 1d "$FAKE/vm.was" >"$FAKE/vm"', '/bin/cp "$FAKE/vm.was" "$FAKE/vm"', host),
                ('a word', '/bin/cp "$FAKE/vm" "$FAKE/vm.was"; /bin/sed "2s/.*/many/" "$FAKE/vm.was" >"$FAKE/vm"', '/bin/cp "$FAKE/vm.was" "$FAKE/vm"', host)):
            with self.subTest(what):
                self.setUp()
                self.at(50, breaks)
                self.at(110, cures)
                self.watch(150)
                beats = self.beats()
                # A hanging swapinfo takes its 30 s at the looks of 50 and 90 s: the next good look is at 130 s.
                first = [0, 10, 20, 30, 40] + ([] if 'swapinfo' in what else [50])
                self.assertEqual(beats, first + ([130, 140, 150] if 'hangs' in what else [110, 120, 130, 140, 150]))
                bad = [r for r in self.rows() if not r['heartbeat']]
                self.assertEqual(sorted(k for k, v in bad[0].items() if v is None), sorted(nulls))
                self.assertEqual((self.fails(), self.ended()), ([], ''))
                self.assertHarmless()

    def test_memory_that_status_could_not_read(self):
        for kw, key in (({'rss': '-'}, 'rss_bytes'), ({'rss': '12x'}, 'rss_bytes')):
            with self.subTest(key=key, kw=kw):
                self.setUp()
                self.status(**kw)
                self.watch(30)
                self.assertEqual((self.beats(), self.fails()), ([], []))
                self.assertIsNone(self.rows()[0][key])
                self.assertFalse(self.rows()[0]['heartbeat'])

    def test_not_known_for_120_s_ends_the_run(self):
        """The safe number: the dead-man's own. No heartbeat for 120 s, and the watcher ends the volume itself."""
        self.at(20, 'touch "$FAKE/zfs-fails"')
        p = self.watch()
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.beats(), [0, 10])
        self.assertEqual(self.fails(), [130])
        self.assertIn('no heartbeat for 120 s', self.ended())

    def test_not_known_for_110_s_does_not(self):
        self.at(20, 'touch "$FAKE/zfs-fails"')
        self.at(120, '/bin/rm "$FAKE/zfs-fails"')
        self.watch(200)
        self.assertEqual((self.fails(), self.ended()), ([], ''))
        self.assertEqual(self.beats(), [0, 10] + list(range(120, 201, 10)))

    def test_a_daemon_that_does_not_answer_gets_no_heartbeat(self):
        """nfs-status without an answer: nfs7-serve.sh status has no NFSSTATUS value."""
        self.status_at(20, nfs=False)
        self.watch(60)
        self.assertEqual(self.beats(), [0, 10])
        self.assertIsNone(self.rows()[-1]['serving'])

    def test_not_serving_is_no_heartbeat_and_no_signal(self):
        for kw in ({'serving': False}, {'closed': True}, {'mode': 'refuse-all'}, {'alive': False}):
            with self.subTest(kw=kw):
                self.setUp()
                self.status(**kw)
                self.watch(30)
                self.assertEqual((self.beats(), self.fails()), ([], []))
                self.assertIs(self.rows()[0]['serving'], False)

    def test_a_heartbeat_that_the_serve_tool_refuses_does_not_count(self):
        (self.fake / 'heartbeat-fails').touch()
        self.watch()
        self.assertEqual(self.fails(), [120])
        self.assertFalse((self.vol / 'heartbeat').exists())


class Limits(Played):
    def ends(self, at=20, why=None, **change):
        if 'swap' in change:
            self.swap(*change['swap'], name='swapinfo.next')
            self.at(at, '/bin/cp "$FAKE/swapinfo.next" "$FAKE/swapinfo"')
        elif 'history' in change:
            self.at(at, '/bin/sed "s/ 2500$/ %d/" "$FAKE/prom" >"$FAKE/prom.new"; /bin/mv "$FAKE/prom.new" "$FAKE/prom"' % change['history'])
        elif 'used' in change:
            self.at(at, 'echo %d >"$FAKE/used"' % change['used'])
        else:
            self.status_at(at, **change)
        p = self.watch(60)
        self.assertEqual(p.returncode, 0, p.stderr)
        if why is None:
            self.assertEqual((self.fails(), self.ended()), ([], ''))
            self.assertEqual(self.beats(), list(range(0, 61, 10)))
        else:
            self.assertEqual(self.fails(), [at])
            self.assertEqual(self.beats(), list(range(0, at, 10)), 'a heartbeat at or after the end')
            self.assertIn(why, self.ended())
            self.assertFalse(self.rows()[-1]['heartbeat'])
            self.assertFalse((self.w / 'lock').exists())
        self.assertHarmless()

    def test_memory_at_the_limit(self):
        self.ends(rss=512 * 1024, why='memory 536870912 bytes')

    def test_memory_one_step_below(self):
        self.ends(rss=512 * 1024 - 1)

    def test_swap_in_use_alone_ends_nothing(self):
        """The operator, 2026-12-25: the plan's "swap 0" is replaced; f3 swaps with Rocky's VM up."""
        self.ends(at=60, swap=(1024 * 1024 - 1,))
        self.assertFalse((self.w / 'swap-warning').exists())

    def test_half_of_the_swap_is_a_warning(self):
        self.ends(at=60, swap=(1024 * 1024,))
        self.assertIn('swap 1073741824 of 2147483648 bytes', (self.w / 'swap-warning').read_text())
        self.assertIn('host: swap 1073741824 of 2147483648 bytes in use, 50% or more', self.log())

    def test_three_quarters_of_the_swap_end_the_canary(self):
        self.ends(at=60, swap=(1536 * 1024,), why='host: swap 1610612736 of 2147483648 bytes in use, 75% or more')
        self.setUp()
        self.ends(at=60, swap=(1536 * 1024 - 1,))

    def test_swap_on_two_devices(self):
        self.swap(1536 * 1024, devices=2)
        self.watch()
        self.assertEqual(self.fails(), [0])
        self.assertEqual(self.rows()[0]['swap_total_bytes'], 2 * GIB)

    def test_a_host_without_swap(self):
        self.swap(0, 0)
        self.watch(60)
        self.assertEqual((self.fails(), self.rows()[0]['swap_total_bytes']), ([], 0))

    def paging(self, minutes, free=GIB // 4096 - 1, quiet=None):
        """The counter of pages swapped out goes on by 7 in every minute but the quiet one."""
        out = 1000
        for i in range(1, minutes + 1):
            out += 0 if i == quiet else 7
            self.vm(out=out, free=free, name='vm-%d' % i)
            self.at(60 * i, '/bin/cp "$FAKE/vm-%d" "$FAKE/vm"' % i)

    def test_pages_going_out_for_five_minutes_with_little_free(self):
        self.paging(8)
        self.watch(600)
        self.assertEqual(self.fails(), [300])
        self.assertIn('host: pages went out to swap in each of the last 5 minutes with under 1073741824 bytes free', self.ended())
        self.assertEqual([r['swap_out_pages'] for r in self.rows()[:6]], [0, 7, 7, 7, 7, 7])

    def test_pages_going_out_with_enough_free(self):
        self.paging(8, free=GIB // 4096)
        self.watch(600)
        self.assertEqual((self.fails(), self.ended()), ([], ''))

    def test_a_minute_without_pages_going_out_begins_anew(self):
        self.paging(8, quiet=4)
        self.watch(600)
        self.assertEqual(self.fails(), [], [r['swap_out_pages'] for r in self.rows()])

    def test_a_homelabfs_limit_is_said_before_the_hosts(self):
        self.swap(2 * 1024 * 1024)
        self.status(rss=600 * 1024)
        self.watch()
        self.assertIn('memory 629145600 bytes', self.ended())
        self.assertNotIn('host:', self.ended())

    def test_the_dataset_over_its_limit(self):
        self.ends(used=2684354561, why='dataset 2684354561 bytes')

    def test_the_dataset_at_its_limit(self):
        self.ends(used=2684354560)

    def test_the_history_at_90_percent(self):
        self.ends(history=14745, why='history 14745 operations')

    def test_the_history_below_90_percent_goes_on_and_says_read_only(self):
        self.ends(history=14744)
        self.assertIn('history 14744 of 16384', (self.w / 'read-only').read_text())

    def test_read_only_from_80_percent(self):
        for operations, said in ((13106, False), (13107, True)):
            with self.subTest(operations=operations):
                self.setUp()
                self.ends(history=operations)
                self.assertEqual((self.w / 'read-only').exists(), said)

    def test_a_limit_counts_although_another_value_is_not_known(self):
        (self.fake / 'zfs-fails').touch()
        self.status(rss=600 * 1024)
        self.watch()
        self.assertEqual(self.fails(), [0])

    def test_the_end_time(self):
        (self.w / 'end').write_text('%d\n' % (START + 45))
        self.watch()
        self.assertEqual((self.beats(), self.fails()), ([0, 10, 20, 30, 40], [50]))
        self.assertIn('the end time %d is over' % (START + 45), self.ended())

    def test_no_second_try_after_the_end(self):
        (self.w / 'end').write_text('%d\n' % (START + 5))
        self.watch()
        (self.w / 'end').write_text('%d\n' % (START + 86400))
        again = self.watch()
        self.assertEqual(again.returncode, 2)
        self.assertIn('no second try', again.stderr)
        self.assertEqual((self.beats(), self.fails()), ([0], [10]))
        p = self.act('start', '--apply', '--dataset', 'zroot/x')
        self.assertEqual(p.returncode, 2)
        self.assertIn('no second try', p.stderr)

    def test_a_refused_fail_is_followed_by_the_watchers_own_signal(self):
        (self.fake / 'fail-refused').touch()
        self.status(rss=600 * 1024)
        p = self.watch()
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual((self.beats(), self.fails(), self.kills()), ([], [0], [('-USR1 %d' % PID, 0)]))
        self.assertIn('SIGUSR1 to PID %d (life-1, begun %s) by the watcher itself' % (PID, BEGAN), self.log())
        self.assertFalse((self.w / 'not-ended').exists())

    def test_a_signal_of_its_own_that_fails_is_tried_again_and_said(self):
        (self.fake / 'fail-refused').touch()
        (self.fake / 'kill-fails').touch()
        self.status(rss=600 * 1024)
        p = self.watch()
        self.assertEqual((p.returncode, len(self.fails()), len(self.kills())), (1, 12, 12), self.log())
        self.assertIn('the volume could not be ended', (self.w / 'not-ended').read_text())

    def test_no_heartbeat_on_an_answer_that_is_old(self):
        """Review vk5, W4: the daemon is asked last, and a heartbeat needs its answer of the last 30 s."""
        self.at(20, 'echo 35 >"$FAKE/ps-slow"')  # the look at the process after the daemon's answer takes 35 s
        self.at(100, '/bin/rm "$FAKE/ps-slow"')
        self.watch(200)
        self.assertEqual((self.fails(), self.ended()), ([], ''), self.log())
        self.assertRegex(self.log(), r"no heartbeat: the daemon's answer is (3[1-9]|[4-9]\d) s old")
        self.assertEqual([b for b in self.beats() if 20 <= b < 100], [])
        self.assertGreaterEqual(len([b for b in self.beats() if b >= 100]), 5)
        text = TOOL.read_text()
        tick = text[text.index('\ntick() {'):]
        self.assertLess(max(tick.index(x) for x in ('look_history\n', 'look_dataset\n', 'look_host ', 'look_deadman\n', 'look_lock ')), tick.index('look_daemon\n'))

    def test_the_drivers_heartbeat_counts_and_a_missing_file_does_not(self):
        """Review vk5, W5: late is a watcher that gave no heartbeat for 120 s while nobody else did either."""
        for beat, fails in ((True, []), (False, [130])):
            with self.subTest(beat=beat):
                self.setUp()
                self.status_at(5, alive=False)
                if beat:
                    self.at(60, '/bin/cat "$FAKE/clock" >"%s"' % (self.vol / 'heartbeat'))
                self.status_at(125, life='life-2', pid=PID)
                self.watch(200)
                self.assertEqual(self.fails(), [], self.log())  # no daemon was alive at the end: nothing to signal
                self.assertEqual('no heartbeat for' in self.ended(), not beat, self.log())

    def test_a_dead_man_that_is_gone_ends_the_canary(self):
        """Review vk5, W7: not seen in three looks in a row. One look without it ends nothing."""
        self.at(20, '/bin/mv "$FAKE/command-%d" "$FAKE/away"' % DEADMAN_PID)
        self.at(30, '/bin/mv "$FAKE/away" "$FAKE/command-%d"' % DEADMAN_PID)
        self.at(100, '/bin/rm "%s"' % (self.vol / 'deadman.pid'))
        self.watch(300)
        self.assertEqual(self.beats(), [0, 10, 30, 40, 50, 60, 70, 80, 90])
        self.assertEqual(self.fails(), [120])
        self.assertIn('the dead-man of the volume is gone (not seen in 3 looks)', self.ended())
        for text, name in (('/bin/sh x/nfs7-serve.sh deadman --run canary-20261224-r2 --name w6 --apply\n', 'another run'), ('sleep 600\n', 'another command')):
            with self.subTest(name=name):
                self.setUp()
                (self.fake / ('command-%d' % DEADMAN_PID)).write_text(text)
                self.watch(300)
                self.assertEqual((self.beats(), self.fails()), ([], [20]))

    def test_a_ps_that_fails_is_not_a_dead_man_that_is_gone(self):
        self.at(20, 'touch "$FAKE/ps-fails"')
        self.at(100, '/bin/rm "$FAKE/ps-fails"')
        self.watch(200)
        self.assertEqual((self.fails(), self.ended()), ([], ''), self.log())
        self.assertEqual(self.beats()[:4], [0, 10, 100, 110])

    def test_the_volumes_lock_held_for_good_ends_the_canary(self):
        """Review vk5, W8: while one holder has the lock the dead-man looks at nothing. 300 s of that end the
        run, by the watcher's own signal, since the tool cannot take the lock either."""
        (self.fake / 'fail-refused').touch()
        self.at(20, '/bin/mkdir "%s"; echo 77 >"%s"' % (self.vol / 'lock', self.vol / 'lock/pid'))
        self.watch(600)
        self.assertEqual(self.fails(), [320])
        self.assertEqual(self.kills(), [('-USR1 %d' % PID, 320)])
        self.assertIn("the volume's lock is held for 300 s (PID 77): the dead-man cannot look", self.ended())

    def test_a_lock_that_changes_hands_ends_nothing_and_the_dead_mans_own_counts(self):
        """One hold is one holder and one time of taking it. The dead-man takes the lock anew for every look
        (lock/since changes): nothing. Its lock that stays is a dead-man that hangs (review vk5, X3): the end."""
        (self.vol / 'lock').mkdir()
        for at in range(0, 600, 250):
            self.at(at, 'echo %d >"%s"' % (at, self.vol / 'lock/pid'))
        self.at(600, 'echo %d >"%s"' % (DEADMAN_PID, self.vol / 'lock/pid'))
        for at in range(600, 1400, 100):
            self.at(at, '/bin/cat "$FAKE/clock" >"%s"' % (self.vol / 'lock/since'))
        self.watch(1700)
        self.assertEqual(self.fails(), [1600], self.log())
        self.assertIn("the volume's lock is held for 300 s (PID %d): the dead-man cannot look" % DEADMAN_PID, self.ended())

    def test_no_signal_after_the_dead_man_has_fired(self):
        (self.vol / 'current').write_text('1\n')
        (self.vol / 'life-1').mkdir()
        (self.vol / 'life-1/deadman.fired').touch()
        self.status(rss=600 * 1024)
        self.watch()
        self.assertEqual(self.fails(), [])
        self.assertIn('the dead-man has failed the volume already', self.log())

    def test_a_refuse_all_server_is_the_end_already(self):
        """The dead-man found no daemon and put a refuse-all server in its place while the watcher came to its own end:
        nothing is left to signal, at the first look. Any other word for the mode, or none, is no such answer; nor is
        one that did not read whether the server lives (the look before saw the daemon)."""
        for mode, over in (('refuse-all', True), ('refuse-all x', False), ('unknown', False), ('', False)):
            with self.subTest(mode=mode):
                self.setUp()
                (self.fake / 'fail-refused').touch()
                self.status_at(5, alive=False)
                self.status_at(105, life='life-2', mode=mode)
                p = self.watch(400)
                self.assertIn('no heartbeat for', self.ended())
                self.assertEqual((p.returncode, self.kills(), (self.w / 'not-ended').exists()), (0 if over else 1, [], not over), self.log())
                self.assertEqual((len(self.fails()), 'is a refuse-all server' in self.log()), (0, True) if over else (12, False))
        for cut in ('ALIVE unknown (no reading)', ''):
            with self.subTest(cut=cut):
                self.setUp()
                self.status(rss=600 * 1024)
                (self.fake / 'next').write_text(self.status_text(life='life-2', mode='refuse-all').replace('ALIVE yes PID %d' % PID, cut))
                tool = self.rundir / 'bin/nfs7-serve.sh'
                text = tool.read_text()
                self.assertIn('/bin/cat "$FAKE/status" ;;', text)
                tool.write_text(text.replace('/bin/cat "$FAKE/status" ;;', '/bin/cat "$FAKE/status"; [ ! -e "$FAKE/next" ] || /bin/mv "$FAKE/next" "$FAKE/status" ;;'))
                self.watch(300)
                self.assertNotIn('is a refuse-all server', self.log())


class Identity(Played):
    """The one signal goes only to the process that was seen first in the lifetime."""

    def test_a_pid_used_again_gets_no_heartbeat_and_no_signal(self):
        self.at(30, 'echo "Thu Dec 24 09:09:09 2026" >"$FAKE/lstart-%d"' % PID)
        p = self.watch()
        self.assertEqual(p.returncode, 1, p.stderr)
        self.assertEqual(self.beats(), [0, 10, 20])
        self.assertEqual((self.fails(), self.kills()), ([], []), 'a signal for a process that is not the daemon seen first')
        self.assertIn('is not the daemon that was seen first', self.log())
        self.assertIn('no signal', self.log())
        self.assertIn('no heartbeat for 120 s', self.ended())
        # It tried at twelve looks, and says loudly that nothing was ended (review vk5, W1: it always says why).
        self.assertIn('NOT ENDED after 12 looks', self.log())
        self.assertIn('could not be ended', (self.w / 'not-ended').read_text())
        self.assertRegex(self.act('status').stdout, r'\nNOTENDED 2026-12-24T00:3\d:\d\dZ the volume could not be ended')

    def test_the_time_is_over_and_the_pid_is_another_process(self):
        (self.w / 'end').write_text('%d\n' % (START + 25))
        self.at(30, 'echo "Thu Dec 24 09:09:09 2026" >"$FAKE/lstart-%d"' % PID)
        self.watch()
        self.assertEqual((self.beats(), self.fails()), ([0, 10, 20], []))

    def test_a_pid_without_a_process_gets_none(self):
        (self.fake / ('lstart-%d' % PID)).write_text('')
        self.status(rss=600 * 1024)
        self.watch()
        self.assertEqual((self.beats(), self.fails()), ([], []))

    def test_the_identity_is_read_again_right_before_the_signal(self):
        """The look saw the daemon; when the limit is found it is another lifetime's: seen new, and that one is signalled by the tool."""
        self.status(rss=600 * 1024)
        (self.fake / 'daemon.other').write_text('life-0|1|x\n')
        self.watch()
        self.assertEqual(self.fails(), [0])
        self.assertEqual((self.w / 'daemon.seen').read_text(), 'life-1|%d|%d|%s\n' % (PID, SINCE, BEGAN))

    def test_no_answer_right_before_the_signal_uses_the_last_look(self):
        (self.w / 'end').write_text('%d\n' % (START + 15))
        self.at(20, 'touch "$FAKE/status-once"')
        self.watch()
        self.assertEqual(self.fails(), [20])
        self.assertTrue((self.fake / 'status-fails').exists())

    def test_no_answer_at_all_is_left_to_the_dead_man(self):
        (self.w / 'end').write_text('%d\n' % (START + 15))
        self.at(20, 'touch "$FAKE/status-fails"')
        self.watch()
        self.assertEqual(self.fails(), [])
        self.assertIn('no signal', self.log())

    def test_the_script_sends_one_signal_to_one_pid(self):
        """The only signal of its own is SIGUSR1 to $PID in own_signal, right after `proved` there (review vk5, X1)."""
        text = TOOL.read_text()
        code = '\n'.join(l.split(' # ')[0] for l in text.splitlines() if not l.lstrip().startswith('#'))
        for word in ('kill', 'pkill', 'pgrep', 'killall', 'pfctl', 'zfs set', 'zfs destroy', 'zfs inherit', 'vm ', 'bhyve', 'ssh', 'service '):
            self.assertNotRegex(code, r'(^|[\s;|&(])%s' % re.escape(word), word)
        self.assertEqual(re.findall(r'\bzfs [a-z]+', code), ['zfs get'])
        self.assertEqual(sorted(set(re.findall(r'\bserve ([a-z]+)', code)) | set(re.findall(r'"\$SERVE" ([a-z]+)', code))), ['fail', 'heartbeat', 'status'])
        self.assertEqual(re.findall(r'.*\$KILL.*', code), ['\t"$KILL" -USR1 "$PID" 2>>"$W/watcher.log" || { note "SIGUSR1 to PID $PID failed"; return 1; }'])
        own = code[code.index('\nown_signal() {'):]
        own = own[:own.index('\n}\n')]
        self.assertIn('\nKILL=/bin/kill\n', code)
        self.assertEqual(no_proof(code, r'"\$KILL" '), [])
        self.assertEqual(no_proof(code.replace('proved "$PID" "${since%%|*}" ||', 'true ||'), r'"\$KILL" '), [own.splitlines()[-2]])

    def test_every_signal_of_nfs7_serve_follows_its_proof(self):
        """The same rule for the tool that the watcher calls (the operator's requirement of 2026-12-25): `kill -0` asks only; every other
        kill is the one in `send`, right after `proved`; and nothing else can signal."""
        code = '\n'.join(l.split(' # ')[0] for l in (HERE / 'nfs7-serve.sh').read_text().splitlines() if not l.lstrip().startswith('#'))
        for word in ('pkill', 'killall', 'kill -9', 'kill -KILL', 'service ', 'jail -r', 'jexec "$JAIL" kill'):
            self.assertNotIn(word, code)
        kills = [l.strip() for l in re.findall(r'.*\bkill\b.*', code) if not re.search(r'\bkill -0 "\$', l) and 'no SIGKILL' not in l]
        self.assertEqual(kills, ['cmd kill "-$1" "$2"'])
        self.assertEqual(no_proof(code, r'cmd kill '), [])
        self.assertEqual(no_proof(code.replace('if ! proved "$2" "$3" "${4-}"; then', 'if false; then'), r'cmd kill '), ['\tcmd kill "-$1" "$2"'])
        self.assertEqual(sorted(set(re.findall(r'\bsend ([A-Z"$1]+) ', code))), ['"$1"', 'QUIT', 'TERM'])
        for text, form in ((code, r'pid= -o ppid= -o etimes= -o jid= -o uid= -o command= -p "\$1\$\{pv_k:\+,\$pv_k\},\$\$"'),
                           (TOOL.read_text(), r'pid= -o ppid= -o etimes= -o jid= -o uid= -o command= -p "\$1,\$\$"')):
            self.assertEqual(len(re.findall(r'ps -ww -o ' + form, text)), 1)
        send = code[code.index('\nsend() {'):]
        self.assertRegex(send[:send.index('\n}\n')], r'(?s)if ! proved .*\n\t\texit "\$\{UNPROVED:-2\}"\n\tfi\n\tcmd kill')

    def test_a_slow_ps_does_not_loosen_which_process_it_is(self):
        """Review vk5, Y5: the start must fit between the readings of before and after ps (5 s here), with the 2 s. A PID
        that began outside that, on the host or of another user gets no signal; and a ps of over 30 s is no reading."""
        for what, sh, seconds, sent in (
                ('all of it', ':', 5, True),
                ('begun 3 s before what ps can mean', '/bin/sed -i "s/|%d|/|%d|/" "$W/daemon.seen"' % (SINCE, SINCE + 3), 5, False),
                ('begun 8 s after', '/bin/sed -i "s/|%d|/|%d|/" "$W/daemon.seen"' % (SINCE, SINCE - 8), 5, False),
                ('on the host', 'echo 0 >"$FAKE/jid-%d"' % PID, 5, False),
                ('another user', 'echo 12345 >"$FAKE/uid-%d"' % PID, 5, False),
                ('a bhyve', 'echo "bhyve: rocky (bhyve)" >"$FAKE/command-%d"' % PID, 5, False),
                ('ps takes 40 s', ':', 40, False)):
            with self.subTest(what):
                self.setUp()
                ps = (self.bin / 'ps').read_text()
                slow = 'case "$*" in *jid=*) echo $(($(/bin/cat "$FAKE/clock") + %d)) >"$FAKE/clock" ;; esac\n' % seconds
                self.program(self.bin / 'ps', ps.replace('#!/bin/sh\n', '#!/bin/sh\n' + slow, 1))
                (self.fake / 'fail-refused').touch()
                (self.fake / 'used').write_text('%d\n' % (3 << 30))
                serve = self.rundir / 'bin/nfs7-serve.sh'
                self.program(serve, serve.read_text().replace('\nfail) ', '\nfail) %s; ' % sh, 1))
                self.watch(60)
                self.assertEqual(sorted({k for k, _ in self.kills()}), ['-USR1 %d' % PID] if sent else [], self.log())

    def test_every_signal_of_guestgate_f3_follows_the_same_proof(self):
        """Review vk5, Y1: guestgate-f3.sh runs on f3 on top of nfs7-serve.sh. Its SIGKILL goes through `send` there,
        and it has no kill of its own."""
        code = '\n'.join(l.split(' # ')[0] for l in (HERE / 'guestgate-f3.sh').read_text().splitlines()
                         if not l.lstrip().startswith(('#', 'say "+ ')))  # `say "+ kill -KILL its PID..."` is the dry run's text
        for word in ('pkill', 'killall', 'cmd kill', 'kill -', 'service ', 'jail -r'):
            self.assertNotIn(word, code)
        self.assertEqual([l.strip() for l in code.splitlines() if re.search(r'\bsend\b|\bkill\b', l) and not re.search(r'\b(refuse|fail) "[^"]*\bkill\b', l)],
                         ['send KILL "$pid" "$L/server.since"'])

    def test_the_watchers_own_signal_needs_every_part_of_the_proof(self):
        """Review vk5, X1: the start since boot, the jail, the user and the command line with the run's own paths,
        in one ps call right before the signal. Whatever differs or cannot be read: no signal, ever."""
        good = COMMAND.strip()
        for what, sh, sent in (
                ('all of it', ':', True),
                ('a bhyve', 'echo "bhyve: rocky (bhyve)" >"$FAKE/command-%d"' % PID, False),
                ('another run', 'echo "%s" >"$FAKE/command-%d"' % (good.replace(RUN, 'canary-20261224-r2'), PID), False),
                ('another volume', 'echo "%s" >"$FAKE/command-%d"' % (good.replace('/%s/config.json' % NAME, '/w7/config.json'), PID), False),
                ('refuse-all is this run\'s too', 'echo "%s --refuse-all" >"$FAKE/command-%d"' % (good, PID), True),
                ('no nfs-serve', 'echo "%s" >"$FAKE/command-%d"' % (good.replace('nfs-serve', 'nfs-status'), PID), False),
                ('the words in another order', 'echo "sh -c echo nfs-serve --config x %s" >"$FAKE/command-%d"' % (good.split()[0], PID), False),
                ('on the host', 'echo 0 >"$FAKE/jid-%d"' % PID, False),
                ('another jail', 'echo 2 >"$FAKE/jid-%d"' % PID, False),
                ('another user', 'echo 12345 >"$FAKE/uid-%d"' % PID, False),
                ('the jail is gone', ': >"$FAKE/jls-fails"', False),
                ('the jail of another run', 'echo /var/tmp/hfs-nfs7-other >"$FAKE/jail-path"', False),
                ('a jail without a number', 'echo x >"$FAKE/jail-jid"', False),
                ('ps fails', ': >"$FAKE/proof-fails"', False),
                ('begun 3 s later', '/bin/sed -i "s/|%d|/|%d|/" "$W/daemon.seen"' % (SINCE, SINCE - 3), False),
                ('begun 2 s later', '/bin/sed -i "s/|%d|/|%d|/" "$W/daemon.seen"' % (SINCE, SINCE - 2), True),
                ('no start written down', '/bin/sed -i "s/|%d|/||/" "$W/daemon.seen"' % SINCE, False)):
            with self.subTest(what):
                self.setUp()
                (self.fake / 'fail-refused').touch()
                (self.fake / 'used').write_text('%d\n' % (3 << 30))
                serve = self.rundir / 'bin/nfs7-serve.sh'
                self.program(serve, serve.read_text().replace('\nfail) ', '\nfail) %s; ' % sh, 1))
                self.watch(40)
                self.assertEqual(sorted({k for k, _ in self.kills()}), ['-USR1 %d' % PID] if sent else [], self.log())
                self.assertEqual((self.w / 'not-ended').exists(), not sent)
                if not sent:
                    self.assertIn('no signal: PID %d is not' % PID, self.log())
                self.assertHarmless()

    def test_one_ps_call_right_before_each_signal(self):
        (self.fake / 'fail-refused').touch()
        (self.fake / 'kill-fails').touch()
        (self.fake / 'used').write_text('%d\n' % (3 << 30))
        self.watch()
        self.assertEqual(len((self.fake / 'proofs').read_text().splitlines()), len(self.kills()))
        self.assertEqual(len(self.kills()), 12)

    def test_ps_refuses_a_pid_over_freebsds_limit(self):
        """Seen on FreeBSD 15.1: one PID over kern.pid_max (99999) and ps answers nothing for the whole call. The
        watcher reads that as "not known", never as "gone"."""
        (self.vol / 'deadman.pid').write_text('%d\n' % TOO_LARGE)
        self.watch(60)
        self.assertIn('the dead-man of the volume was not seen', self.log())
        self.assertEqual((self.beats(), self.fails(), self.ended()), ([], [], ''))

    def test_a_tool_that_cannot_fail_the_volume_and_the_watchers_own_signal(self):
        """Review vk5, W8: the volume's lock is held, so nfs7-serve.sh fail gives up. The watcher's own signal goes
        to the proven PID; not to a lifetime without fail_for_good, not to another process, not in refuse-all."""
        for kw, kills in (({}, [('-USR1 %d' % PID, 0)]), ({'mode': 'refuse-all'}, []), ({'pid': PID + 1}, [])):
            with self.subTest(kw=kw):
                self.setUp()
                (self.fake / 'fail-refused').touch()
                self.status(rss=600 * 1024, **kw)
                self.watch()
                self.assertEqual(self.kills(), kills, self.log())
        self.setUp()
        (self.fake / 'fail-refused').touch()
        (self.fake / 'status').write_text(self.status_text(rss=600 * 1024).replace('"fail_for_good":true', '"fail_for_good":false'))
        p = self.watch()
        self.assertEqual((self.kills(), p.returncode), ([], 1), self.log())
        self.assertIn('has no fail_for_good', self.log())
        self.assertTrue((self.w / 'not-ended').exists())


class Clock(Played):
    def jump(self, at, by, boot=True):
        """A step of the clock as FreeBSD has it: the boot time and every process's lstart move with it
        (review vk5, W1). boot=False: the clock alone, as on a system that keeps the boot time."""
        step = ('; echo $(($(/bin/cat "$FAKE/boot") + %d)) >"$FAKE/boot"; l=$(/bin/cat "$FAKE/lstart-%d"); '
                '/bin/date -u -d "@$(($(/bin/date -u -d "$l" +%%s) + %d))" "+%%a %%b %%e %%T %%Y" >"$FAKE/lstart-%d"' % (by, PID, by, PID))
        self.at(at, 'echo $(($1 + %d)) >"$FAKE/clock"' % by + (step if boot else ''))

    def test_a_jump_forward_is_said_and_nothing_ends(self):
        self.jump(30, 300)
        self.watch(360)
        self.assertEqual((self.fails(), self.ended()), ([], ''))
        self.assertIn('the clock jumped by 300 s', self.log())
        self.assertEqual(len(self.beats()), 7)

    def test_a_jump_past_the_end_time_ends(self):
        (self.w / 'end').write_text('%d\n' % (START + 3600))
        self.jump(30, 4000)
        self.watch()
        self.assertEqual(len(self.fails()), 1)
        self.assertIn('the end time', self.ended())

    def test_a_clock_set_back_ends_the_run(self):
        """The heartbeat on the disk is then a time to come: the dead-man would wait an hour longer."""
        self.jump(30, -3600)
        self.watch()
        self.assertEqual(self.beats(), [0, 10, 20])
        self.assertEqual(len(self.fails()), 1)
        self.assertIn('the clock was set back by 3600 s', self.ended())

    def test_set_back_by_less_than_5_s_goes_on(self):
        self.jump(30, -3)
        self.watch(60)
        self.assertEqual((self.fails(), self.ended()), ([], ''))

    def test_a_clock_that_loses_time_gives_no_more_time(self):
        """Set back 4 s at every look: the wall clock never reaches the end; the time since boot does."""
        (self.w / 'end').write_text('%d\n' % (START + 100))
        for at in range(6, 400, 6):
            self.jump(at, -4)
        self.watch()
        self.assertEqual(len(self.fails()), 1)
        self.assertIn('by the time since boot', self.ended())
        self.assertLessEqual(len(self.beats()), 11)

    def test_a_sleep_that_oversleeps_the_dead_mans_time(self):
        self.at(20, 'echo 150 >"$FAKE/oversleep"')
        self.watch()
        self.assertEqual(self.beats(), [0, 10, 20])
        self.assertEqual(self.fails(), [180])
        self.assertIn('no heartbeat for 160 s', self.ended())

    def test_a_sleep_that_oversleeps_a_little(self):
        self.at(20, 'echo 50 >"$FAKE/oversleep"')
        self.watch(200)
        self.assertEqual((self.fails(), self.ended()), ([], ''))
        self.assertEqual(self.beats()[:4], [0, 10, 20, 80])

    def test_a_look_that_takes_long(self):
        """Three answers that do not come: 90 s for one look. Nothing is given in it, and the lines go on."""
        self.at(20, 'touch "$FAKE/hang-status" "$FAKE/hang-metrics" "$FAKE/hang-zfs"')
        self.at(110, '/bin/rm "$FAKE/hang-status" "$FAKE/hang-metrics" "$FAKE/hang-zfs"')
        self.watch(200)
        self.assertEqual(self.beats()[:3], [0, 10, 120])
        self.assertEqual(self.fails(), [])

    def test_a_ps_that_cannot_end_below_status_and_fail_does_not_hold_the_watcher(self):
        """C5: played by the fake timeout, which without --foreground waits for ever while the file is there, as
        FreeBSD's does for a descendant that cannot end. The watcher's looks go on, and its `fail` comes back."""
        (self.fake / 'a-ps-that-cannot-end').touch()
        (self.w / 'end').write_text('%d\n' % (START + 45))
        p = self.watch(120)
        self.assertEqual(self.beats()[:4], [0, 10, 20, 30], p.stderr)
        self.assertEqual(len(self.fails()), 1, self.log())
        text = TOOL.read_text()
        self.assertEqual(re.findall(r'timeout (?!--foreground)\S+ /bin/sh "\$SERVE"', text), [])

    def test_no_time_since_boot_at_the_start_is_no_watcher(self):
        """When it began itself cannot be read in five tries: it does not run, and says so."""
        (self.fake / 'boot-fails').touch()
        p = self.watch(40)
        self.assertEqual((p.returncode, self.beats(), self.fails()), (2, [], []))
        self.assertIn('when this watcher began cannot be read', p.stderr)
        self.assertFalse((self.w / 'lock').exists())

    def test_no_time_since_boot_is_no_heartbeat_and_no_end(self):
        """Review vk5, W3: not 0 and not an end. No heartbeat while it cannot be read, and on when it can."""
        self.at(20, 'touch "$FAKE/boot-fails"')
        self.at(100, '/bin/rm "$FAKE/boot-fails"')
        self.watch(200)
        self.assertEqual((self.fails(), self.ended()), ([], ''), self.log())
        self.assertEqual(self.beats()[:5], [0, 10, 100, 110, 120])
        self.assertIn('not known: ps or the time since boot gave no answer', self.log())

    def test_one_reading_of_the_time_since_boot_that_fails(self):
        """W3, at each of the first readings of a run."""
        for nth in range(1, 9):
            with self.subTest(nth=nth):
                self.setUp()
                text = (self.bin / 'sysctl').read_text()
                self.program(self.bin / 'sysctl', text.replace('[ ! -e "$FAKE/boot-fails" ] || exit 1', 'printf x >>"$FAKE/nth"; [ "$(/usr/bin/wc -c <"$FAKE/nth")" -ne %d ] || exit 1' % nth, 1))
                self.watch(60)
                self.assertEqual((self.fails(), self.ended()), ([], ''), self.log())
                self.assertGreaterEqual(len(self.beats()), 5)

    def test_the_end_in_time_since_boot_is_fixed_once(self):
        """Review vk5, W2: written by the first watcher of a run; a second one reads it, also after the clock
        was set forward or back in between; a file that is no number is written anew."""
        (self.w / 'end').write_text('%d\n' % (START + 600))
        self.watch(50)
        self.assertEqual((self.w / 'end.since-boot').read_text(), '%d\n' % (5000 + 600))
        (self.w / 'stop').unlink()
        self.events = []
        for name in ('clock', 'boot'):
            (self.fake / name).write_text('%d\n' % (int((self.fake / name).read_text()) + 300))
        self.watch()
        self.assertEqual((self.w / 'end.since-boot').read_text(), '%d\n' % (5000 + 600))
        self.assertIn('the end time %d is over' % (START + 600), self.ended())  # the clock says so first, 300 s early
        self.setUp()
        (self.w / 'end.since-boot').write_text('soon\n')
        self.watch(20)
        self.assertEqual((self.w / 'end.since-boot').read_text(), '%d\n' % (5000 + 86400))

    def test_a_step_keeps_the_daemons_start_in_the_lines(self):
        """The lines name the daemon by what ps said at the first look: a step makes no new daemon of it."""
        self.jump(30, 7)
        self.watch(200)
        self.assertEqual({(r['daemon_pid'], r['daemon_started']) for r in self.rows()}, {(PID, BEGAN)})
        self.assertEqual((self.fails(), self.ended()), ([], ''))


class FullDisk(Played):
    """The watcher's own files on a disk that takes nothing (/dev/full behind the name)."""

    def full(self, name):
        (self.w / name).parent.mkdir(exist_ok=True)
        (self.w / name).symlink_to('/dev/full')

    def test_minutes_that_cannot_be_written(self):
        """And that are not read either: /dev/full gives zeros without an end, and a tail on it took 62 GB
        in 25 s on 2026-12-25. This tail reads no device, it says that it was asked to."""
        self.program(self.bin / 'tail', '#!/bin/sh\nfor f; do :; done\n[ ! -c "$f" ] || { echo "$f" >>"$FAKE/tail-of-a-device"; exit 1; }\n'
                     'exec %s "$@"\n' % shutil.which('tail', path='/usr/bin:/bin'))
        self.full('minutes.jsonl')
        p = self.watch()
        self.assertFalse((self.fake / 'tail-of-a-device').exists(), 'the watcher reads a device without an end')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.beats(), [], 'a heartbeat for a look whose line was not written')
        self.assertEqual(self.fails(), [120])

    def test_the_state_that_cannot_be_written(self):
        self.full('state.new')
        self.watch()
        self.assertEqual((self.beats(), self.fails()), ([], [120]))

    def test_the_daemon_seen_that_cannot_be_written(self):
        self.full('daemon.seen.new')
        self.watch()
        self.assertEqual((self.beats(), self.fails()), ([], []), 'a signal to a daemon whose identity was never written down')

    def test_the_disk_fills_during_the_run(self):
        self.at(60, '/bin/mv "$W/minutes.jsonl" "$W/minutes.was"; /bin/ln -s /dev/full "$W/minutes.jsonl"')
        self.watch()
        self.assertEqual(self.beats(), [0, 10, 20, 30, 40, 50])
        self.assertEqual(self.fails(), [170])

    def test_a_log_that_cannot_be_written_stops_nothing(self):
        self.full('watcher.log')
        self.status_at(30, rss=600 * 1024)
        self.watch()
        self.assertEqual((self.beats(), self.fails()), ([0, 10, 20], [30]))

    def test_the_end_mark_that_cannot_be_written(self):
        self.full('ended.new')
        self.status(rss=600 * 1024)
        self.watch()
        self.assertEqual(self.fails(), [0])

    def test_the_lock_that_cannot_be_signed(self):
        self.full('lock.owner')
        (self.w / 'lock').mkdir()
        p = self.watch(20)
        self.assertEqual(p.returncode, 2)
        self.assertEqual(self.beats(), [])

    def test_read_only_that_cannot_be_written(self):
        self.full('read-only.new')
        self.history(13200)
        self.watch()
        self.assertEqual((self.beats(), self.fails()), ([], [120]))


class Killed(Played):
    """The watcher killed before each command of two looks."""

    rested = []  # the steps after which a new start had to wait for a question of ps; of all rigs of a test

    def steps(self):
        self.watch(10, pid=True)
        return (self.fake / 'n').stat().st_size

    def killed_at(self, k):
        """Run the armed watcher that is killed at step K; what a new start then returns."""
        p = self.watch(pid=True, armed=True)
        self.assertEqual(p.returncode, -9, (k, p.stderr))
        (self.fake / 'kill-at').unlink()
        beats = self.beats()
        self.assertEqual(self.fails(), [], k)
        self.assertFalse(self.ended(), k)
        for line in (self.w / 'minutes.jsonl').read_text().splitlines() if (self.w / 'minutes.jsonl').exists() else []:
            self.assertEqual(sorted(json.loads(line)), list(ce.MINUTE_KEYS), k)
        status = self.act('status').stdout.splitlines()[0]
        self.assertIn(status, ('WATCHER died (its lock is left)', 'WATCHER no'), k)
        if (self.w / 'minutes.jsonl').exists():
            fin = self.act('finish')
            self.assertEqual((fin.returncode, 'a watcher died' in fin.stderr), (2, True), (k, fin.stderr))
        # A new start: it clears the dead watcher's lock, or names what a person must look at.
        start = ('start', '--apply', '--dataset', 'zroot/hfs-canary/' + RUN)
        again = self.act(*start)
        if 'no dead-man of' in again.stderr:
            # Killed while it asked for the dead-man: a ps that was ended rests for twice PS_S (ps_free), and this
            # clock stands still. No start before that time is over, and one after it.
            self.assertEqual((again.returncode, (self.w / 'lock').exists()), (2, True), k)
            self.assertIn((self.fake / 'killed/before').read_text().strip(), ('timeout', 'ps'), k)
            self.assertIn('ps gave no answer: start again in a minute', again.stderr, k)
            self.clock(int((self.fake / 'clock').read_text()) + 2 * PS_S + 1)
            self.rested.append(k)
            again = self.act(*start)
        if again.returncode == 2:
            self.assertRegex(again.stderr, r'lock has no owner|lock\.break exists', k)
        else:
            self.assertEqual(again.returncode, 1, (k, again.stderr))  # the fake daemon(8) starts nothing
            self.assertFalse((self.w / 'lock').exists(), k)
            self.assertTrue((self.fake / 'daemons').exists(), k)
        self.assertEqual(self.beats(), beats, k)  # a start alone gives no heartbeat
        return again.returncode

    def test_killed_at_each_step(self):
        """A rig for each step, all written first: no program file is written while a watcher is started."""
        n = self.steps()
        self.assertGreater(n, 100)
        self.rested.clear()
        cases = []
        for k in range(1, n + 1):
            case = Killed('killed_at')
            case.setUp()
            self.addCleanup(case.doCleanups)
            (case.fake / 'kill-at').write_text('%d\n' % k)
            case.arm(10)
            cases.append(case)
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            codes = list(pool.map(lambda kc: kc[1].killed_at(kc[0]), enumerate(cases, 1)))
        seen = {c: codes.count(c) for c in set(codes)}
        self.assertGreater(seen.get(1, 0), n * 3 // 4, seen)
        # Each of the two looks asks once for the dead-man, and its ps can be cut off at two commands: the timeout
        # and the ps. Whether a cut there leaves a rest is the timeout's and the machine's.
        self.assertLessEqual(len(self.rested), 2 * 2, self.rested)

    def test_killed_while_it_ends_the_volume(self):
        """At each command of a look that finds a limit: at most one fail call, never a heartbeat."""
        self.status(rss=600 * 1024)
        self.watch(pid=True)
        n = (self.fake / 'n').stat().st_size
        for k in range(1, n + 1):
            self.setUp()
            self.status(rss=600 * 1024)
            (self.fake / 'kill-at').write_text('%d\n' % k)
            self.watch(pid=True)
            (self.fake / 'kill-at').unlink()
            self.assertEqual(self.beats(), [], k)
            self.assertLessEqual(len(self.fails()), 1, k)


class Lock(Played):
    def owner(self, pid, began):
        (self.w / 'lock').mkdir()
        (self.w / 'lock/owner').write_text('%d|%s\n' % (pid, began))
        (self.w / 'minutes.jsonl').touch()

    def began(self, pid):
        """When a real PID began, in seconds since the played boot, as the played ps has it."""
        return 4000 + pid % 1000

    def test_a_second_watcher_is_refused(self):
        self.owner(os.getpid(), self.began(os.getpid()))
        p = self.watch(20)
        self.assertEqual(p.returncode, 2)
        self.assertIn('holds', p.stderr)
        self.assertEqual(self.beats(), [])
        p = self.act('start', '--apply', '--dataset', 'zroot/x')
        self.assertEqual(p.returncode, 2)
        self.assertIn('a watcher of %s runs (PID %d)' % (RUN, os.getpid()), p.stderr)
        self.assertFalse((self.fake / 'daemons').exists())

    def test_the_lock_of_a_pid_that_is_used_again_is_cleared(self):
        """The PID runs, but it began at another time: not the watcher."""
        self.owner(os.getpid(), self.began(os.getpid()) + 3)
        p = self.act('start', '--apply', '--dataset', 'zroot/x')
        self.assertEqual(p.returncode, 1, p.stderr)
        self.assertFalse((self.w / 'lock').exists())
        self.assertIn('WATCHER no', self.act('status').stdout)

    def test_a_start_two_seconds_off_is_the_same_process(self):
        """ps and the time since boot are two readings: up to 2 s between them are the same start."""
        self.owner(os.getpid(), self.began(os.getpid()) - 2)
        p = self.act('start', '--apply', '--dataset', 'zroot/x')
        self.assertEqual((p.returncode, 'runs (PID %d)' % os.getpid() in p.stderr), (2, True), p.stderr)

    def test_a_lock_whose_owner_cannot_be_judged_stays(self):
        """Review vk5, W1: a second watcher never takes the lock of one that may live: an owner in another
        form, a ps that fails, a time since boot that cannot be read."""
        for owner, fails in (('%d|Thu Dec 24 00:30:00 2026' % os.getpid(), None), ('%d|%d' % (os.getpid(), self.began(os.getpid())), 'ps-fails'),
                             ('%d|%d' % (os.getpid(), self.began(os.getpid())), 'boot-fails'), ('x|1', None)):
            with self.subTest(owner=owner, fails=fails):
                self.setUp()
                (self.w / 'lock').mkdir()
                (self.w / 'lock/owner').write_text(owner + '\n')
                if fails:
                    (self.fake / fails).touch()
                p = self.act('start', '--apply', '--dataset', 'zroot/x')
                self.assertEqual(p.returncode, 2, p.stderr)
                self.assertRegex(p.stderr, 'is not known: its lock stays|no dead-man of .* is seen')
                self.assertTrue((self.w / 'lock/owner').exists())
                self.assertFalse((self.fake / 'daemons').exists())
                self.assertIn('WATCHER not known (its lock is there)', self.act('status').stdout)
                fin = self.act('finish')
                self.assertEqual(fin.returncode, 2)

    def test_a_lock_without_an_owner_is_never_removed(self):
        (self.w / 'lock').mkdir()
        p = self.act('start', '--apply', '--dataset', 'zroot/x')
        self.assertEqual(p.returncode, 2)
        self.assertIn('has no owner', p.stderr)
        self.assertTrue((self.w / 'lock').is_dir())

    def test_two_starts_do_not_both_clear(self):
        self.owner(1, 1)
        (self.w / 'lock.break').mkdir()
        p = self.act('start', '--apply', '--dataset', 'zroot/x')
        self.assertEqual(p.returncode, 2)
        self.assertIn('lock.break exists', p.stderr)
        self.assertTrue((self.w / 'lock/owner').exists())


class Driver(Played):
    """start, stop, finish, status as the driver calls them."""

    def setUp(self):
        super().setUp()
        (self.w / 'end').unlink()
        (self.w / 'dataset').unlink()

    def start(self, *args):
        return self.act('start', '--dataset', 'zroot/hfs-canary/' + RUN, *args)

    def tree(self):
        return sorted(str(p.relative_to(self.root)) for p in self.root.rglob('*'))

    def test_a_dry_run_changes_nothing(self):
        before = self.tree()
        for p in (self.start('--end', str(START + 3600)), self.act('stop'), self.act('status')):
            self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.tree(), before)
        self.assertFalse((self.fake / 'daemons').exists())

    def test_start_fixes_the_end_time_and_calls_daemon(self):
        p = self.start('--end', str(START + 3600), '--apply')
        self.assertEqual(p.returncode, 1, p.stderr)  # the fake daemon(8) starts nothing
        self.assertEqual((self.w / 'end').read_text(), '%d\n' % (START + 3600))
        self.assertEqual((self.fake / 'daemons').read_text(),
                         'daemon -f -p %s/daemon.pid -o %s/watcher.out /bin/sh %s run --run %s --name %s --apply\n' % (self.w, self.w, self.script, RUN, NAME))
        self.assertEqual(self.start('--end', str(START + 7200), '--apply').returncode, 2, 'a later end time for the same run')
        self.assertEqual(self.start('--apply').returncode, 1, 'no end time: the fixed one')
        self.assertEqual((self.w / 'end').read_text(), '%d\n' % (START + 3600))

    def test_start_refuses_on_a_host_whose_swap_is_full_already_and_after_the_end_line(self):
        """Review vk5, W6 and W14."""
        self.swap(int(2 * 1024 * 1024 * 0.76))
        p = self.start('--end', str(START + 3600), '--apply')
        self.assertEqual((p.returncode, 'no canary begins on this host now' in p.stderr), (2, True), p.stderr)
        self.assertFalse((self.w / 'end').exists())
        self.swap(0)
        (self.w / 'minutes.jsonl').write_text('{"end":"%s","minutes":0,"run":"%s"}\n' % (te.iso(1810), RUN))
        for p in (self.start('--end', str(START + 3600), '--apply'), self.start('--end', str(START + 3600))):
            self.assertEqual((p.returncode, 'has its end line' in p.stderr), (2, True), p.stderr)
        (self.w / 'end').write_text('%d\n' % (START + 3600))
        (self.w / 'dataset').write_text('zroot/x\n')
        p = self.watch(20)
        self.assertEqual((p.returncode, 'has its end line' in p.stderr, self.beats()), (2, True, []))

    def test_start_refuses(self):
        for args, why in ((('--end', str(START - 1)), 'is over'), (('--end', str(START + 93601)), 'away'),
                          (('--end', 'soon'), 'Usage'), ((), 'Usage')):
            with self.subTest(args=args):
                p = self.start(*args, '--apply')
                self.assertEqual(p.returncode, 2)
                self.assertIn(why, p.stderr)
                self.assertFalse((self.w / 'end').exists())

    def test_names_are_checked(self):
        for run, name, dataset in (('nfs7-20261224-r1', NAME, 'zroot/x'), (RUN + '\nx', NAME, 'zroot/x'), (RUN, '../w6', 'zroot/x'),
                                   (RUN, NAME, 'zroot/x;id'), (RUN, NAME, '-o')):
            p = subprocess.run([*SH, str(self.script), 'start', '--run', run, '--name', name, '--dataset', dataset, '--end', str(START + 60), '--apply'],
                               env=self.env, capture_output=True, text=True)
            self.assertEqual((p.returncode, p.stderr[:6]), (2, 'Usage:'), (run, name, dataset))

    def test_finish_writes_the_end_line_once(self):
        (self.w / 'end').write_text('%d\n' % (START + 86400))
        (self.w / 'dataset').write_text('zroot/x\n')
        self.watch(120)
        self.assertEqual(self.act('finish').returncode, 0)
        self.assertEqual(len(self.rows()), 3, 'a dry run wrote')
        self.assertEqual(self.act('finish', '--apply').returncode, 0)
        self.assertEqual(self.rows()[-1], {'end': te.iso(1810 + 120), 'minutes': 3, 'run': RUN})
        again = self.act('finish', '--apply')
        self.assertEqual((again.returncode, 'has its end line' in again.stderr), (2, True))
        self.assertEqual(len(self.rows()), 4)

    def test_finish_leaves_a_cut_line(self):
        (self.w / 'minutes.jsonl').write_text('{"at":"2026-12-24T00:30:10Z","dataset_used_bytes":1,"heart')
        p = self.act('finish', '--apply')
        self.assertEqual((p.returncode, 'cut line' in p.stderr), (2, True))
        self.assertEqual((self.w / 'minutes.jsonl').read_text()[-7:], ',"heart')

    def test_status_says_who_guards(self):
        """Review vk5, X4: a person sees from `status` whether anybody would end the volume: the dead-man, the
        volume's lock, the heartbeat's age, and one line GUARD. It reads only."""
        (self.vol / 'heartbeat').write_text('%d\n' % (START - 200))
        dead_watcher = lambda: ((self.w / 'lock').mkdir(), (self.w / 'lock/owner').write_text('%d|5|Thu Dec 24 00:00:00 2026\n' % (PID + 9)))
        for what, make, lines in (
                ('nothing runs but the dead-man', lambda: None,
                 ['DEADMAN runs PID %d' % DEADMAN_PID, 'LOCK free', "HEARTBEAT 200 s old; the dead-man's time is 120 s", 'GUARD the dead-man only: the watcher does not run']),
                # Review vk5, Y6: twice its time without a mark that it fired is a dead-man that does not guard.
                ('a dead-man that lets the heartbeat pass', lambda: (self.vol / 'heartbeat').write_text('%d\n' % (START - 300)),
                 ["HEARTBEAT 300 s old; the dead-man's time is 120 s",
                  'GUARD nobody: the watcher does not run, and the dead-man has let a heartbeat of 300 s pass without firing: end the canary by hand']),
                ('a dead-man that fired', lambda: ((self.vol / 'heartbeat').write_text('%d\n' % (START - 300)), (self.vol / 'life-1').mkdir(exist_ok=True), (self.vol / 'life-1/deadman.fired').touch()),
                 ['GUARD the dead-man only: the watcher does not run']),
                ('the dead-man holds the lock for its look', lambda: ((self.vol / 'lock').mkdir(), (self.vol / 'lock/pid').write_text('%d\n' % DEADMAN_PID)),
                 ["LOCK the volume's lock is held by PID %d" % DEADMAN_PID, 'GUARD the dead-man only: the watcher does not run']),
                ('a dead watcher and a lock that is held', lambda: (dead_watcher(), (self.vol / 'lock').mkdir(), (self.vol / 'lock/pid').write_text('1\n')),
                 ['WATCHER died (its lock is left)', "LOCK the volume's lock is held by PID 1",
                  "GUARD nobody if this stays: the watcher does not run, and while the volume's lock is held by PID 1 the dead-man cannot look"]),
                ('a lock without a PID', lambda: (self.vol / 'lock').mkdir(), ["LOCK the volume's lock is held by PID none", 'GUARD nobody if this stays']),
                ('no dead-man', lambda: (self.vol / 'deadman.pid').unlink(),
                 ['DEADMAN not seen (deadman.pid: none)', 'GUARD nobody: the watcher does not run and no dead-man is seen: end the canary by hand']),
                # Review 5 of tk5, F6: not read and not there apart; a ps without an answer proves nobody missing.
                ('ps fails', lambda: (self.fake / 'ps-fails').touch(), ['DEADMAN not read (ps gave no answer; deadman.pid: %d)' % DEADMAN_PID,
                                                                        'GUARD not known: ps gave no answer about the watcher or the dead-man: look again']),
                ('no heartbeat file', lambda: (self.vol / 'heartbeat').unlink(), ['HEARTBEAT not readable']),
                ('the volume was ended', lambda: (self.w / 'ended').write_text('x y\n'), ['GUARD none needed: the watcher ended the volume'])):
            with self.subTest(what):
                self.setUp()
                (self.vol / 'heartbeat').write_text('%d\n' % (START - 200))
                make()
                before = self.tree()
                p = self.act('status')
                for line in lines:
                    self.assertRegex(p.stdout, '(?m)^%s' % re.escape(line))
                self.assertEqual((p.returncode, self.tree()), (0, before))
                self.assertHarmless()
        self.setUp()
        (self.w / 'end').write_text('%d\n' % (START + 86400))
        (self.w / 'dataset').write_text('zroot/x\n')
        self.at(20, '%s "%%s" status --run %%s --name %%s >"$FAKE/status.out"; /bin/rm "%%s"' % ' '.join(SH) % (self.script, RUN, NAME, self.vol / 'deadman.pid'))
        self.at(30, '%s "%%s" status --run %%s --name %%s >"$FAKE/status2.out"' % ' '.join(SH) % (self.script, RUN, NAME))
        self.watch(40)
        self.assertIn('\nGUARD the watcher\n', (self.fake / 'status.out').read_text())
        self.assertIn('\nGUARD the watcher; NO dead-man behind it\n', (self.fake / 'status2.out').read_text())

    def test_a_reading_of_its_own_that_failed_is_null_in_the_line(self):
        """Review vk5, X5: the time since boot, the process behind the PID and the dead-man have no value in the
        line, but for `boot_at` (D99). `guard` is true when all three were read and null when one was not: so the evaluator counts the
        line as "not read", and a healthy run with one failed reading is no FAIL."""
        for what, sh in (('the time since boot', ': >"$FAKE/boot-fails"'), ('ps', ': >"$FAKE/ps-fails"'), ('the dead-man', '/bin/mv "$V/deadman.pid" "$FAKE/dm"')):
            with self.subTest(what):
                self.setUp()
                (self.w / 'end').write_text('%d\n' % (START + 86400))
                (self.w / 'dataset').write_text('zroot/x\n')
                self.at(60, 'V="%s"; %s' % (self.vol, sh))
                self.at(70, '/bin/rm -f "$FAKE/boot-fails" "$FAKE/ps-fails"; [ ! -e "$FAKE/dm" ] || /bin/mv "$FAKE/dm" "%s"' % (self.vol / 'deadman.pid'))
                self.watch(130)
                rows = self.rows()
                bad = [r for r in rows if not r['heartbeat']]
                self.assertEqual([(r['guard'], sorted(k for k, v in r.items() if v is None and k != 'guard')) for r in bad][:1],
                                 [(None, {'the dead-man': [], 'ps': ['daemon_started']}.get(what, ['boot_at', 'daemon_started']))], rows)
                self.assertEqual([r['guard'] for r in rows if r['heartbeat']], [True] * (len(rows) - len(bad)))
                self.assertEqual(sorted(rows[0]), sorted(te.ce.MINUTE_KEYS))
                self.assertEqual((self.fails(), self.ended()), ([], ''))

    def test_status_reads_only(self):
        (self.w / 'end').write_text('%d\n' % (START + 86400))
        (self.w / 'dataset').write_text('zroot/x\n')
        self.status_at(20, rss=600 * 1024)
        self.watch()
        before = self.tree()
        out = self.act('status').stdout
        self.assertIn('WATCHER no\nEND %d NOW %d\n' % (START + 86400, START + 20), out)
        self.assertRegex(out, r'ENDED 2026-12-24T00:30:30Z memory 629145600 bytes')
        self.assertIn('LAST {"at":"2026-12-24T00:30:30Z"', out)
        self.assertEqual(self.tree(), before)


class AliveVm(unittest.TestCase):
    """canary-alive-vm.sh, here behind a uname that says FreeBSD: the checks that ask the tools' own functions hold
    on this machine too; what is FreeBSD's own (a zombie's name, the kernel's copy of the arguments) is red here,
    and only that."""

    ONLY_FREEBSD = ['a-zombie-is-defunct', 'the-kernel-keeps-the-daemons-arguments']

    def run_it(self, fake_uname):
        need_sh(self)
        tmp = Path(tempfile.mkdtemp(prefix='canary-alive-vm-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, tmp, True)
        tmp.chmod(0o755)
        (tmp / 'tmp').mkdir()
        (tmp / 'tmp').chmod(0o1777)
        if fake_uname:
            (tmp / 'uname').write_text('#!/bin/sh\ncase "$*" in -s) echo FreeBSD ;; -r) echo fake ;; *) exec /usr/bin/uname "$@" ;; esac\n')
            (tmp / 'uname').chmod(0o755)
        return subprocess.run([*SH, str(HERE / 'canary-alive-vm.sh')], capture_output=True, text=True, timeout=500,
                              env={'PATH': '%s:/usr/sbin:/usr/bin:/sbin:/bin' % tmp, 'TMPDIR': str(tmp / 'tmp'), 'SHELL': '/bin/sh'})  # SHELL: this system's `su -m` asks it

    def test_it_refuses_another_system(self):
        p = self.run_it(False)
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1][:14]), (2, 'RESULT REFUSED'), p.stdout + p.stderr)

    def test_its_checks_of_the_tools_hold_here(self):
        p = self.run_it(True)
        lines = p.stdout.splitlines()
        bad = [l.split()[2].rstrip(':') for l in lines if l.startswith('not ok ')]
        self.assertEqual(sorted(bad), sorted(self.ONLY_FREEBSD), p.stdout + p.stderr)
        self.assertGreaterEqual(sum(l.startswith('ok ') for l in lines), 35 if os.geteuid() == 0 else 30, p.stdout)
        self.assertIn('ok alive-says-unknown-for-a-name-in-brackets\n', p.stdout)
        self.assertRegex(lines[-1], r'^RESULT FAIL %d of \d+: ' % len(bad))
        self.assertEqual('LEFT OUT: what ps shows to the user nobody (not root)' in lines[-1], os.geteuid() != 0, lines[-1])
        for name in ('a-fifo-that-is-held-opens-at-once', 'a-fifo-that-nobody-holds-makes-the-open-wait', 'a-link-in-place-of-the-directory-is-not-followed',
                     'alive-says-unknown-for-a-kernel-thread', 'a-ps-that-answers-after-7-s-is-taken', 'two-askers-start-one-ps',
                     'the-ps-that-hangs-is-ended-by-its-own-timeout'):
            self.assertIn('ok %s\n' % name, p.stdout)
        left = re.search(r'files in (/var/tmp/canary-alive-vm\.\w+) ', lines[0])
        self.assertIsNotNone(left, lines[0])
        shutil.rmtree(left.group(1), True)  # the script leaves it for a person; here nobody looks


class SmallSh(unittest.TestCase):
    """A6: a shell is taken for the tests only if it runs the tools as f3's sh does."""

    def shell(self, body):
        tmp = Path(tempfile.mkdtemp(prefix='canary-sh-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, tmp, True)
        (tmp / 'sh').write_text('#!/bin/sh\n' + body)
        (tmp / 'sh').chmod(0o755)
        return [str(tmp / 'sh')]

    def test_a_shell_that_goes_past_the_fakes_or_counts_short_is_not_taken(self):
        self.assertTrue(sh_fits(self.shell('exec /bin/sh "$@"\n')))
        self.assertFalse(sh_fits(self.shell('PATH=/usr/bin:/bin exec /bin/sh "$@"\n')))  # its own ps and sleep, as busybox
        self.assertFalse(sh_fits(self.shell('echo 0; exec /bin/sh -c "ps; sleep 0"\n')))  # 3 GiB is not more than 1 GiB, as mksh
        self.assertFalse(sh_fits(['/bin/false']))
        self.assertFalse(sh_fits(['/var/tmp/no-such-shell']))
        if SH:
            self.assertTrue(sh_fits(SH))


class Static(unittest.TestCase):
    def test_freebsd_sh_only(self):
        """No bash, no python: dash reads it, and nothing in it is a bash form."""
        need_sh(self)
        text = TOOL.read_text()
        self.assertTrue(text.startswith('#!/bin/sh\n'))
        self.assertEqual(subprocess.run([*SH, '-n', str(TOOL)], capture_output=True, text=True).stderr, '')
        code = '\n'.join(l.split(' # ')[0] for l in text.splitlines() if not l.lstrip().startswith('#'))
        for form in (r'\[\[', r'\blocal\b', r'\bfunction\b', r"(^|[\s(=;])\$'", r'\bdeclare\b', r'<<<', r'\bpython', r'\bbash\b', r'&>', r'\$\{[A-Za-z_]+(:[0-9]|/|\^|,)',
                     r'\bseq\b', r'\bflock\b', r'\bsetsid\b', r'\bnohup\b', r'\[ [^\]\n]*==', r'\bsource\b', r'\$RANDOM', r'\bjq\b'):
            self.assertNotRegex(code, form)

    def test_no_function_of_50_lines(self):
        lines = TOOL.read_text().splitlines()
        starts = [i for i, l in enumerate(lines) if re.match(r'^[a-z_]+\(\) \{', l)]
        for i in starts:
            end = next(j for j in range(i, len(lines)) if lines[j] == '}' or (j == i and lines[j].endswith('}')))
            self.assertLess(end - i + 1, 50, lines[i])

    def test_nothing_of_a_host_in_the_text(self):
        for f in (TOOL, HERE / 'canary-watch-vm.sh'):
            text = f.read_text() if f.exists() else ''
            self.assertNotRegex(text, r'/home/[a-z]|/Users/|ssh-(rsa|ed25519) |\b\d+\.\d+\.\d+\.\d+\b|([0-9a-f]{2}:){5}[0-9a-f]{2}')

    def test_the_limits_are_the_evaluators(self):
        text = TOOL.read_text()
        for name, value in (('RSS_MAX', ce.RSS_LIMIT), ('DATASET_MAX', ce.DATASET_LIMIT), ('OPERATIONS', ce.OPERATIONS)):
            self.assertRegex(text, r'\n%s=%d\s' % (name, value))
        serve = (HERE / 'nfs7-serve.sh').read_text()
        self.assertIn('\nDEADMAN_S=120\n', serve)
        self.assertRegex(text, r'\nLATE_S=120\s')
        self.assertRegex(text, r'\nASK_S=30\s')


# --- with the real nfs7-serve.sh and its dead-man, in real time --------------------------

HOMELABFS = nt.HOMELABFS.replace("refuse = '--refuse-all' in a\n", '''if a[0] == 'metrics':
    if os.path.exists(fake + '/status-mute'): sys.exit(1)
    at = os.environ.get('JAILROOT', '')
    for part in a[a.index('--textfile') + 1].strip('/').split('/'):
        at += '/' + part
        if os.path.islink(at) or not os.path.isdir(at): sys.exit('path component is not a real directory: ' + at[len(os.environ.get('JAILROOT', '')):])
    open(at + '/node.prom', 'w').write(
        'homelabfs_history_use{limit="operations",volume="v"} %d\\n' % int(open(fake + '/history').read()))
    sys.exit(0)
refuse = '--refuse-all' in a
''', 1)
assert "a[0] == 'metrics'" in HOMELABFS
DEADMAN = 6  # the dead-man's time in these tests, for its 120 s
SWAPINFO_REAL = 'echo "Device 1K-blocks Used Avail Capacity"; echo "/dev/ada0p3 2097152 $(cat "$FAKE/swap-kib") 0 0%"'
ZFS_REAL = '[ "$1 $2 $3 $4 $5" = "get -Hp -o value used" ] || exit 64\ncat "$FAKE/used"'
SYSCTL_REAL = '''case "$*" in
"-n kern.boottime") echo "{ sec = $(cat "$FAKE/boot"), usec = 0 } x" ;;
"-n vm.stats.vm."*) printf '%s\\n' 1000 786432 262144 0 4096 ;;
*) cat "$FAKE/forwarding" ;;
esac'''


def alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    try:
        with open('/proc/%d/stat' % pid) as f:
            return f.read().rsplit(')', 1)[1].split()[0] != 'Z'
    except (FileNotFoundError, ProcessLookupError):  # it ended between the two questions
        return False


class Real(unittest.TestCase):
    """The watcher beside the real dead-man: what ends the volume, and how soon."""

    def setUp(self):
        need_sh(self)
        self.r = nt.Rig(self, 'nfs7-serve.sh', dict(nt.SERVE_FAKES, zfs=ZFS_REAL, sysctl=SYSCTL_REAL, swapinfo=SWAPINFO_REAL), base=BASE)
        nt.serve_host(self.r)
        self.r.text = self.r.text.replace('\nGRACE_S=10\n', '\nGRACE_S=1\n').replace('\nPOLL_S=5\n', '\nPOLL_S=0.2\n') \
            .replace('\nREADY_S=15\n', '\nREADY_S=5\n').replace('\nDEADMAN_S=120\n', '\nDEADMAN_S=%d\n' % DEADMAN)
        self.assertIn('\nDEADMAN_S=%d\n' % DEADMAN, self.r.text)
        self.rundir = self.r.root / ('var/tmp/hfs-nfs7-%s' % RUN)
        (self.rundir / 'bin').mkdir(parents=True)
        binary = self.rundir / 'bin/homelabfs'
        binary.write_text(HOMELABFS)
        binary.chmod(0o700)
        (self.rundir / 'bin/nfs7-serve.sh').write_text(self.r.text)
        text = TOOL.read_text().replace('\nROOT=\n', '\nROOT=%s\n' % self.r.root, 1).replace('\nTICK_S=10 ', '\nTICK_S=1 ', 1) \
            .replace('\nLATE_S=120 ', '\nLATE_S=%d ' % DEADMAN, 1).replace('\nASK_S=30 ', '\nASK_S=2 ', 1).replace('\nFAIL_S=60 ', '\nFAIL_S=3 ', 1)
        for part in ('ROOT=%s\n' % self.r.root, '\nTICK_S=1 ', '\nLATE_S=%d ' % DEADMAN, '\nASK_S=2 ', '\nFAIL_S=3 '):
            self.assertIn(part, text)
        self.script = self.rundir / 'bin/canary-watch.sh'
        self.script.write_text(text)
        self.vol, self.w = self.rundir / NAME, self.rundir / 'watcher'
        model.ready_jail(self.r.fake, self.rundir)
        for name, value in (('used', 1 << 30), ('history', 2500), ('boot', int(time.time()) - 5000), ('swap-kib', 0)):
            (self.r.fake / name).write_text('%d\n' % value)
        (self.r.fake / 'status.json').write_text(NFSSTATUS % ('true', 'false'))
        self.env = {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % self.r.bin, 'FAKE': str(self.r.fake), 'LC_ALL': 'C'}
        self.addCleanup(self.reap)
        sha = subprocess.run(['sha256sum', str(binary)], capture_output=True, text=True).stdout.split()[0]
        for args in (('volume-init', '--bin-sha', sha), ('start',)):
            p = self.r.run(args[0], '--run', RUN, '--name', NAME, '--apply', *args[1:])
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)

    def reap(self):
        (self.vol / 'deadman.stop').write_text('test end\n')
        if self.w.is_dir():
            (self.w / 'stop').touch()
        pids = (self.r.fake / 'spawned').read_text().split() if (self.r.fake / 'spawned').exists() else []
        pids += [p.read_text().strip() for p in self.vol.glob('life-*/server.pid')]
        for pid in pids:
            for sig in (signal.SIGCONT, signal.SIGTERM):
                try:
                    os.kill(int(pid), sig)
                except (ProcessLookupError, ValueError):
                    pass
        time.sleep(0.3)

    def watcher(self, *args, action='start', end=3600):
        """END: seconds from now, for the first start; None for a later one, which keeps the run's."""
        more = ('--dataset', 'zroot/hfs-canary/' + RUN) + (('--end', str(int(time.time()) + end)) if end else ()) if action == 'start' else ()
        return subprocess.run([*SH, str(self.script), action, '--run', RUN, '--name', NAME, '--apply', *more, *args],
                              env=self.env, capture_output=True, text=True, timeout=60)

    def pid(self):
        return int((self.w / 'lock/owner').read_text().split('|')[0])

    def log(self):
        f = self.r.fake / 'homelabfs.log'
        return f.read_text() if f.exists() else ''

    def why(self):
        """The fake daemon's log and what the watcher wrote: for the message of a failed test."""
        files = [self.r.fake / 'homelabfs.log'] + sorted(f for f in self.w.glob('*') if f.is_file() and f.name != 'minutes.jsonl')
        return ''.join('--- %s\n%s\n' % (f.name, f.read_text()) for f in files if f.exists())

    def failed_within(self, seconds):
        """Seconds until SIGUSR1 reached the fake daemon, or None."""
        began = time.time()
        while time.time() - began < seconds:
            if 'USR1' in self.log():
                return time.time() - began
            time.sleep(0.05)
        return None

    def started(self, end=3600):
        """As the driver does it: a heartbeat of its own right before, so the dead-man waits for the watcher's first."""
        self.assertEqual(self.r.run('heartbeat', '--run', RUN, '--name', NAME, '--apply').returncode, 0)
        p = self.watcher(end=end)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertIn('PASS watcher %d of %s runs' % (self.pid(), RUN), p.stdout)
        return self.pid()

    def hang_ps(self):
        ps = self.r.bin / 'ps'
        ps.write_text(ps.read_text().replace('#!/bin/sh\n', '#!/bin/sh\nwhile [ -e "$FAKE/ps-hangs" ]; do /bin/sleep 0.1; done\n', 1))
        self.addCleanup(lambda: (self.r.fake / 'ps-hangs').unlink(missing_ok=True))
        (self.r.fake / 'ps-hangs').touch()

    def test_a_ps_that_hangs_holds_no_action_and_is_no_reading(self):
        """A2: each ps has 30 s, and of one question only one is under way: status ends after them and says "unknown";
        fail, hung and stop then refuse at once; nothing is signalled or started."""
        (self.vol / 'deadman.stop').write_text('the test acts alone\n')
        time.sleep(1.5)
        self.hang_ps()
        t0 = time.time()
        p = self.r.run('status', '--run', RUN, '--name', NAME)
        self.assertIn('\nALIVE unknown (no reading)\n', p.stdout)
        for args in (('fail',), ('hung',), ('stop', '--pin', 'clear'), ('stop', '--pin', 'held', '--then-refuse-all')):
            with self.subTest(args=args):
                q = self.r.run(args[0], '--run', RUN, '--name', NAME, '--apply', *args[1:])
                self.assertNotEqual(q.returncode, 0)
                self.assertIn('not known', q.stdout + q.stderr)
        self.assertLess(time.time() - t0, 50)
        self.assertNotRegex(self.log(), 'USR|QUIT|TERM')
        self.assertEqual((self.vol / 'current').read_text(), '1\n')

    def test_a_ps_that_was_killed_with_its_tool_blinds_nobody(self):
        """B2's other side: of one question one ps at a time, by a file. A status that is killed with its ps leaves
        that file; the next asker waits the PS_GONE_S of a ps without a sign of life, not for ever, and reads."""
        (self.vol / 'deadman.stop').write_text('the test acts alone\n')
        time.sleep(1.5)
        self.hang_ps()
        e = {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % self.r.bin, 'FAKE': str(self.r.fake), 'LC_ALL': 'C'}
        p = subprocess.Popen(self.r.shell() + ['status', '--run', RUN, '--name', NAME], stdin=subprocess.PIPE, text=True, env=e,
                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
        p.stdin.write(self.r.text)
        p.stdin.close()
        time.sleep(3)
        os.killpg(p.pid, signal.SIGKILL)
        p.wait()
        (self.r.fake / 'ps-hangs').unlink()
        t0 = time.time()
        q = self.r.run('status', '--run', RUN, '--name', NAME)
        self.assertIn('\nALIVE yes PID ', q.stdout)
        self.assertLess(time.time() - t0, 45)
        q = self.r.run('status', '--run', RUN, '--name', NAME)
        self.assertIn('\nALIVE yes PID ', q.stdout)

    def test_the_dead_man_says_that_ps_gives_no_answer(self):
        """A2: the last guard waits, says so after 5 s and once a minute at most, and sends nothing."""
        self.hang_ps()
        (self.vol / 'heartbeat').write_text('0\n')
        until = time.time() + 30
        log = self.rundir / 'watchdog.log'
        while time.time() < until and 'ps has given no answer for 5 s' not in (log.read_text() if log.is_file() else ''):
            time.sleep(0.2)
        time.sleep(8)
        self.assertEqual(log.read_text().count('ps has given no answer for 5 s'), 1, log.read_text())
        self.assertNotRegex(self.log(), 'USR|QUIT|TERM')
        (self.r.fake / 'ps-hangs').unlink()
        self.assertIsNotNone(self.failed_within(DEADMAN + 12), 'with ps back the dead-man did not fire')

    def test_the_last_guard_outlives_a_journal_that_takes_no_line(self):
        """A3, the journal's side: its intent line comes before the signal. In the dead-man it decides nothing.
        This held before A3 too (the signal runs in a subshell whose status is asked); the test keeps it so."""
        self.assertEqual(self.r.run('heartbeat', '--run', RUN, '--name', NAME, '--apply').returncode, 0)
        journal = self.rundir / 'serve.journal'
        journal.rename(self.rundir / 'serve.journal.kept')
        journal.mkdir()
        q = self.r.run('fail', '--run', RUN, '--name', NAME, '--apply')  # every other action still fails on it, before its signal
        self.assertNotEqual(q.returncode, 0)
        self.assertNotIn('USR1', self.log())
        self.assertIsNotNone(self.failed_within(DEADMAN + 4), 'no signal')

    def test_the_watcher_alone_keeps_the_volume(self):
        """Three times the dead-man's time with no driver: no signal, and the heartbeat is fresh."""
        pid = self.started()
        self.assertIsNone(self.failed_within(3 * DEADMAN), self.why())
        self.assertTrue(alive(pid))
        self.assertLessEqual(time.time() - int((self.vol / 'heartbeat').read_text()), 2)
        self.assertNotEqual(os.getsid(pid), os.getsid(0), 'the watcher is in the session that started it')
        self.assertEqual(self.watcher(action='stop').returncode, 0)
        self.assertFalse(alive(pid))
        self.assertFalse((self.w / 'lock').exists())

    def test_a_killed_watcher(self):
        pid = self.started()
        time.sleep(1.5)
        os.kill(pid, signal.SIGKILL)
        took = self.failed_within(DEADMAN + 3)
        self.assertIsNotNone(took, 'no SIGUSR1 after the watcher was killed')
        self.assertGreater(took, DEADMAN - 2.5, 'failed before the dead-man\'s time')

    def test_a_stopped_watcher_and_its_return(self):
        pid = self.started()
        time.sleep(1.5)
        os.kill(pid, signal.SIGSTOP)
        self.assertIsNotNone(self.failed_within(DEADMAN + 3), 'no SIGUSR1 after the watcher was stopped: ' + self.why())
        beat = (self.vol / 'heartbeat').read_text()
        os.kill(pid, signal.SIGCONT)
        deadline = time.time() + 30  # it ends at its first look that is late; on a slow disk a look takes seconds
        while alive(pid) and time.time() < deadline:
            time.sleep(0.05)
        self.assertFalse(alive(pid), 'the watcher went on after the dead-man had acted: %s\n%s' % (
            (self.w / 'watcher.log').read_text(), subprocess.run(['ps', '-ef', '--forest'], capture_output=True, text=True).stdout[-3000:]))
        self.assertEqual((self.vol / 'heartbeat').read_text(), beat, 'a heartbeat after the volume was failed')
        self.assertTrue((self.w / 'ended').exists())

    def test_a_daemon_that_does_not_answer(self):
        self.started()
        time.sleep(1.5)
        (self.r.fake / 'status-mute').touch()
        self.assertIsNotNone(self.failed_within(DEADMAN + 4), 'no SIGUSR1 for a daemon without an answer')

    def test_the_end_time(self):
        end = int(time.time()) + 4
        p = self.watcher('--end', str(end), end=None)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        pid = self.pid()
        took = self.failed_within(end - time.time() + 4)
        self.assertIsNotNone(took, 'no SIGUSR1 at the end time')
        self.assertGreaterEqual(time.time(), end, 'failed before the end time: ' + self.why())
        deadline = time.time() + 5
        while alive(pid) and time.time() < deadline:
            time.sleep(0.05)
        self.assertFalse(alive(pid))
        self.assertIn('WATCHDOG SIGUSR1 to nfs-serve PID', (self.w / 'watcher.log').read_text())
        again = self.watcher()
        self.assertEqual((again.returncode, 'no second try' in again.stderr), (2, True), again.stderr)

    def test_a_limit_ends_at_once(self):
        self.started()
        time.sleep(1)
        # Until the signal the watcher rests once (1 s) and asks nfs7-serve.sh three times: 3 s, or more where one question takes long.
        began = time.time()
        self.assertEqual(self.r.run('status', '--run', RUN, '--name', NAME).returncode, 0)
        ask = time.time() - began
        (self.r.fake / 'used').write_text('%d\n' % (3 << 30))
        took = self.failed_within(max(3, 1 + 10 * ask))
        self.assertIsNotNone(took, 'no SIGUSR1 for a dataset over its limit; one question took %.1f s: %s' % (ask, self.why()))
        self.assertRegex((self.w / 'watcher.log').read_text(), r'(?s)END dataset .*WATCHDOG SIGUSR1 to nfs-serve PID', 'the watcher was not the one that sent it')

    def test_two_watchers(self):
        pid = self.started()
        for p in (self.watcher(end=None), self.watcher(action='run')):
            self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertEqual(self.pid(), pid)
        self.assertTrue(alive(pid))
        self.assertIsNone(self.failed_within(2))

    def test_the_heartbeat_is_never_seen_half_written(self):
        """Found by these tests on btrfs: nfs7-serve.sh wrote the heartbeat in place, so it was empty
        between the truncation and date's write; the dead-man read that as 0 and failed a volume
        whose watcher gave a heartbeat every second. Now it is renamed into place."""
        stop, seen = threading.Event(), []

        def read():
            while not stop.is_set():
                try:
                    seen.append((self.vol / 'heartbeat').read_text())
                except FileNotFoundError:
                    seen.append(None)
        self.assertEqual(self.r.run('heartbeat', '--run', RUN, '--name', NAME, '--apply').returncode, 0)
        reader = threading.Thread(target=read)
        reader.start()
        try:
            for _ in range(60):
                self.assertEqual(self.r.run('heartbeat', '--run', RUN, '--name', NAME, '--apply').returncode, 0)
        finally:
            stop.set()
            reader.join()
        self.assertGreater(len(seen), 1000)
        self.assertEqual({s for s in seen if s is None or not re.fullmatch(r'[0-9]{10}\n', s)}, set())

    def test_every_writer_of_the_heartbeat_renames_it(self):
        text = (HERE / 'nfs7-serve.sh').read_text()
        self.assertEqual(re.findall(r'>\s*"\$VOL/heartbeat"', text), [])
        self.assertEqual(text.count('now >"$VOL/heartbeat.new.$$" && mv "$VOL/heartbeat.new.$$" "$VOL/heartbeat"'), 1)
        self.assertEqual(re.findall(r'heartbeat\.new(?!\.\$\$)', text), [], 'a temporary file that two writers share (review vk5, W9)')

    def test_a_killed_watcher_can_be_started_again_in_time(self):
        pid = self.started()
        time.sleep(1)
        os.kill(pid, signal.SIGKILL)
        new = self.started(end=None)
        self.assertNotEqual(new, pid)
        self.assertIsNone(self.failed_within(2 * DEADMAN), self.why())



VM_FAKES = {
    'uname': '[ "$*" = "-s" ] && cat "$FAKE/uname" || echo 14.2-RELEASE',
    # The lab's jail is there or not (FAKE/jls); a jail that the script made itself (the fake `jail`) is number 5 at /.
    'jls': '''[ "$1" = -j ] || exit 64
if [ "$2" = hfsnfs7 ]; then exit "$(cat "$FAKE/jls")"; fi
[ -e "$FAKE/jail-$2" ] || exit 1
case "${3-}" in jid) echo 5 ;; path) echo / ;; esac''',
    'jail': '''case "$1" in
-c) case "$*" in
	"-c $2 path=/ persist") ;;
	"-c $2 path=/"*" vnet persist") echo "${3#path=}" >"$FAKE/path-${2#name=}" ;;
	*) exit 64 ;;
	esac
	: >"$FAKE/jail-${2#name=}" ;;
-r) [ -e "$FAKE/jail-$2" ] || exit 1
	for p in $(cat "$FAKE/jail-$2"); do kill "$p" 2>/dev/null; done
	rm "$FAKE/jail-$2" ;;
*) exit 64 ;;
esac''',
    'jexec': '''[ -e "$FAKE/jail-$1" ] || exit 1
echo $$ >>"$FAKE/jail-$1"
# A jail with a root of its own: the program there by its path below that root.
if [ -e "$FAKE/path-$1" ]; then JAILROOT=$(cat "$FAKE/path-$1"); export JAILROOT; fi
shift
JAILJID=5
export JAILJID
[ -z "${JAILROOT-}" ] || { p=$JAILROOT$1; shift; set -- "$p" "$@"; }
exec "$@"''',
    'ifconfig': '[ "$1 $3 $4 $5" = "-j lo0 inet 10.99.0.1/32" ] && [ -e "$FAKE/path-$2" ]',
    'uuidgen': 'echo 0F0E0D0C-0B0A-4908-8706-050403020100',
    'su': '[ "$1 $2 $3" = "-m nobody -c" ] || exit 64\nexec /bin/sh -c "$4"',
    # FreeBSD's ps: `-o jid=` (a process that the fake jexec started is in jail 5, any other on the host), and no
    # answer at all when one PID is over kern.pid_max, 99999 (seen on the operator's FreeBSD 15.1).
    'ps': 'exec python3 -S "$FAKE/ps.py" "$@"',
    # The clock is the machine's and FAKE/offset: a date that sets it writes that file and never the machine's clock.
    'date': '''off=$(cat "$FAKE/offset" 2>/dev/null || echo 0)
now=$(($(/bin/date +%s) + off))
case "$*" in
"+%s") echo "$now" ;;
"-u -r "*) exec /bin/date -u -d "@$3" "$4" ;;
"-r "*) exec /bin/date -d "@$2" "$3" ;;
"-u +"*) exec /bin/date -u -d "@$now" "$2" ;;
[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9].[0-9][0-9])
	[ ! -e "$FAKE/date-set-fails" ] || exit 1
	new=$(/bin/date -d "$(echo "$1" | sed 's/^\\(....\\)\\(..\\)\\(..\\)\\(..\\)\\(..\\)\\.\\(..\\)$/\\1-\\2-\\3 \\4:\\5:\\6/')" +%s) || exit 1
	echo "$((new - now))" >>"$FAKE/date-set"
	echo "$((new - $(/bin/date +%s)))" >"$FAKE/offset" ;;
*) echo "date $*" >>"$FAKE/forbidden"; exit 64 ;;
esac''',
    'id': '[ "$*" = "-u" ] && cat "$FAKE/uid"',
    'sysctl': '''case "$*" in
"-n kern.boottime") echo "{ sec = $(($(awk '$1 == "btime" {print $2}' /proc/stat) + $(cat "$FAKE/offset" 2>/dev/null || echo 0))), usec = 0 } Thu Dec 24 00:00:00 2026" ;;
"-n vm.stats.vm."*) cat "$FAKE/vm" ;;
*) exit 64 ;;
esac''',
    'swapinfo': 'cat "$FAKE/swapinfo"',
    # daemon(8): a session of its own, the PID in the file, the output in the other.
    'daemon': '''[ "$1 $2 $4" = "-f -p -o" ] || exit 64
pidfile=$3 out=$5
shift 5
setsid /bin/sh -c 'echo $$ >"$0"; exec "$@"' "$pidfile" "$@" >"$out" 2>&1 </dev/null &''',
}


VM_PS = '''import os, subprocess, sys
a = sys.argv[1:]
pids = a[a.index('-p') + 1].split(',') if '-p' in a else []
for p in pids:
    if p.isdigit() and int(p) > PID_LIMIT:
        sys.exit('ps: %s: process id too large' % p)
if 'jid=' not in a:
    os.execv('/bin/ps', ['ps'] + a)
at = [i for i, x in enumerate(a) if x.endswith('=')].index(a.index('jid='))
real = [x for i, x in enumerate(a) if x != 'jid=' and not (x == '-o' and a[i + 1] == 'jid=')]
for line in subprocess.run(['/bin/ps'] + real, capture_output=True, text=True).stdout.splitlines():
    f = line.split(None, at)
    try:
        env = open('/proc/%s/environ' % f[0], 'rb').read().split(b'\\0')
    except OSError:
        env = []
    f = f[:at] + ['5' if b'JAILJID=5' in env else '0'] + ' '.join(f[at:]).split(None, 1)
    if 'uid=' in a:
        f[at + 1] = open(os.environ['FAKE'] + '/uid').read().strip()  # the user that the fake `id` names
    print(' '.join(f))
'''


class VmScript(unittest.TestCase):
    """canary-watch-vm.sh, the script for the operator's FreeBSD VM, here under dash with FreeBSD's commands
    as fakes over Linux's: that it ends in a RESULT line, PASS when all is as assumed and FAIL with
    the names when not. What the real FreeBSD answers, only the VM can show."""

    def rig(self, **files):
        need_sh(self)
        tmp = Path(tempfile.mkdtemp(prefix='canary-watch-vm-', dir=BASE))
        self.addCleanup(shutil.rmtree, tmp, True)
        (tmp / 'bin').mkdir()
        for name, body in VM_FAKES.items():
            Played.program(tmp / 'bin' / name, '#!/bin/sh\n' + body + '\n')
        values = {'uname': 'FreeBSD\n', 'jls': '1\n', 'uid': '1001\n', 'ps.py': VM_PS.replace('PID_LIMIT', str(pid_limit())), 'vm': '1000\n786432\n262144\n0\n4096\n',
                  'swapinfo': 'Device          1K-blocks     Used    Avail Capacity\n/dev/ada0p3 2097152 0 2097152 0%\n'}
        values.update(files)
        for name, text in values.items():
            (tmp / name).write_text(text)
        return {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % (tmp / 'bin'), 'FAKE': str(tmp), 'LC_ALL': 'C'}

    def call(self, env, *args):
        p = subprocess.run([*SH, str(HERE / 'canary-watch-vm.sh'), *args], env=env, capture_output=True, text=True, timeout=180)
        for d in re.findall(r'files in (\S+)', p.stdout):
            self.addCleanup(shutil.rmtree, d, True)
        self.assertFalse(Path(env['FAKE'], 'forbidden').exists(), 'a call of date that the fake does not know')
        return p

    def test_the_step_of_the_clock(self):
        """--step-clock, with a date that sets a played offset only: 7 s forward, 7 s back, each once, and the
        watcher's part in between. Not as another user, and not without the option."""
        env, failing = self.rig(uid='0\n'), self.rig(uid='0\n', **{'date-set-fails': ''})
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            p, q = pool.map(lambda e: self.call(e, '--step-clock'), (env, failing))
        # The clock that could not be set is said, and nothing is stepped back.
        self.assertEqual(q.returncode, 1, q.stdout)
        self.assertIn(' step-forward-is-set', q.stdout.splitlines()[-1])
        self.assertFalse(Path(failing['FAKE'], 'date-set').exists())
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, 'RESULT PASS 39 checks'), p.stdout + p.stderr)
        self.assertEqual(Path(env['FAKE'], 'date-set').read_text().split(), ['7', '-7'])
        self.assertEqual(Path(env['FAKE'], 'offset').read_text(), '0\n')
        self.assertRegex(p.stdout, "note ps -o lstart of a living process: '.*' before the step forward, '.*' after: it did not move")
        env = self.rig()
        p = self.call(env, '--step-clock')
        self.assertEqual((p.returncode, p.stdout), (2, 'RESULT REFUSED --step-clock sets the clock: as root only\n'))
        self.assertFalse(Path(env['FAKE'], 'date-set').exists())

    def test_a_jail_of_its_own(self):
        """--jail, with fakes of jail, jexec, jls and su: a process in the script's own jail is shown with that jail
        by ps, to nobody too, and the watcher's `proved` takes it and nothing beside it. The jail is removed, also
        when the script is ended. Not as another user."""
        env = self.rig(uid='0\n')
        p = self.call(env, '--jail')
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, 'RESULT PASS 38 checks'), p.stdout + p.stderr)
        for name in ('ps-proof-row-as-this-user', 'proved-refuses-what-is-not-the-daemon', 'no-signal-to-a-process-outside-the-jail',
                     'ps-jid-of-a-jailed-process', 'ps-jid-of-a-jailed-process-as-nobody', 'proved-takes-the-jailed-daemon',
                     'proved-refuses-the-same-command-on-the-host', 'proved-refuses-another-start', 'proved-refuses-another-volume', 'jail-removed'):
            self.assertIn('\nok %s\n' % name, p.stdout)
        self.assertIn("note ps for PID 99999999: 'unknown' ('ps: 99999999: process id too large')", p.stdout)
        self.assertEqual(sorted(Path(env['FAKE']).glob('jail-*')), [])
        env = self.rig()
        p = self.call(env, '--jail')
        self.assertEqual((p.returncode, p.stdout), (2, 'RESULT REFUSED --jail makes a jail: as root only\n'))
        env = self.rig(uid='0\n')
        with open(Path(env['FAKE'], 'out'), 'w') as f:
            q = subprocess.Popen([*SH, str(HERE / 'canary-watch-vm.sh'), '--jail'], env=env, stdout=f, stderr=subprocess.DEVNULL)
        deadline = time.time() + 120
        while not list(Path(env['FAKE']).glob('jail-*')) and time.time() < deadline:
            time.sleep(0.1)
        time.sleep(1)
        q.terminate()
        self.assertEqual(q.wait(timeout=60), 1)
        for d in re.findall(r'files in (\S+)', Path(env['FAKE'], 'out').read_text()):
            self.addCleanup(shutil.rmtree, d, True)
        self.assertEqual(sorted(Path(env['FAKE']).glob('jail-*')), [], 'the jail was left')

    def test_the_real_daemon_s_part(self):
        """--daemon, with a played program that refuses a link as the real one does: the smoke's own text and the
        watcher read the use. With the path of before (D98) both are found. Not as another user, not without a file."""
        env, old = self.rig(uid='0\n', history='2500\n'), self.rig(uid='0\n', history='2500\n')
        for e in (env, old):
            Played.program(Path(e['FAKE'], 'homelabfs'), HOMELABFS)
        before = Path(old['FAKE'], 'canary-watch.sh')
        text = TOOL.read_text()
        self.assertEqual(text.count('--textfile /watcher/metrics'), 1)
        before.write_text(text.replace('--textfile /watcher/metrics', '--textfile "$JRUN/watcher/metrics"'))
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            p, q = pool.map(lambda a: self.call(*a), ((env, '--daemon', env['FAKE'] + '/homelabfs'), (old, '--daemon', old['FAKE'] + '/homelabfs', str(before))))
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, 'RESULT PASS 36 checks'), p.stdout + p.stderr)
        self.assertEqual((q.returncode, q.stdout.splitlines()[-1]), (1, 'RESULT FAIL 3 of 36: heartbeats-in-8-s minutes-without-null real-use-in-every-line-of-the-watcher'), q.stdout + q.stderr)
        self.assertRegex(q.stdout, r'(?s)not ok real-use-in-.*"history_operations":null,.*; .*path component is not a real directory')
        self.assertEqual(sorted(Path(env['FAKE']).glob('jail-*')), [])
        p = self.call(self.rig(), '--daemon', env['FAKE'] + '/homelabfs')
        self.assertEqual((p.returncode, p.stdout), (2, 'RESULT REFUSED --daemon makes a jail: as root only\n'))
        p = self.call(self.rig(uid='0\n'), '--daemon', env['FAKE'] + '/none')
        self.assertEqual((p.returncode, p.stdout.count('\n')), (2, 1))

    def test_a_step_that_is_cut_off(self):
        """A script that is ended after the step forward steps back before it leaves, and leaves nothing running."""
        env = self.rig(uid='0\n')
        with open(Path(env['FAKE'], 'out'), 'w') as f:
            q = subprocess.Popen([*SH, str(HERE / 'canary-watch-vm.sh'), '--step-clock'], env=env, stdout=f, stderr=subprocess.DEVNULL)
        deadline = time.time() + 120
        while not Path(env['FAKE'], 'date-set').exists() and time.time() < deadline:
            time.sleep(0.2)
        q.terminate()
        self.assertEqual(q.wait(timeout=60), 1)
        out = Path(env['FAKE'], 'out').read_text()
        for d in re.findall(r'files in (\S+)', out):
            self.addCleanup(shutil.rmtree, d, True)
        self.assertEqual(Path(env['FAKE'], 'date-set').read_text().split(), ['7', '-7'], out)
        # The watcher's next look sees its stop. One look may wait 30 s for a ps (PS_S); at a load of 10 the end came after 14.6 s.
        deadline = time.time() + 60
        while time.time() < deadline:
            left = subprocess.run(['pgrep', '-af', re.findall(r'files in (\S+)', out)[0]], capture_output=True, text=True).stdout
            if not left:
                break
            time.sleep(0.5)
        self.assertEqual(left, '', 'something of the script runs on after it was ended')

    def test_pass_and_fail_end_in_a_result_line(self):
        good = self.rig()
        bad = self.rig(swapinfo='Device 512-blocks Used Avail Capacity\n/dev/ada0p3 4194304 0 4194304 0%\n', vm='1000\n786432\nmany\n0\n4096\n')
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            p, q = pool.map(self.call, (good, bad))
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, 'RESULT PASS 30 checks'), p.stdout + p.stderr)
        self.assertNotIn('not ok', p.stdout)
        self.assertFalse(Path(good['FAKE'], 'date-set').exists(), 'the clock was set without --step-clock')
        last = q.stdout.splitlines()[-1]
        self.assertEqual((q.returncode, last.split(':')[0]), (1, 'RESULT FAIL 5 of 30'), q.stdout + q.stderr)
        for name in ('sysctl-vm-five-numbers', 'swapinfo-header', 'swapinfo-numbers', 'heartbeats-in-8-s', 'minutes-without-null'):
            self.assertIn(' ' + name, last)

    def test_it_refuses_another_system_and_the_lab_host(self):
        for files, why in (({'uname': 'Linux\n'}, 'here is Linux'), ({'jls': '0\n'}, 'never f3')):
            env = self.rig(**files)
            # Seen by its own mktemp: other tests make and remove such directories in BASE at the same time.
            Played.program(Path(env['FAKE'], 'bin', 'mktemp'), '#!/bin/sh\n: >"$FAKE/made"\nexec /usr/bin/mktemp "$@"\n')
            p = self.call(env)
            self.assertEqual((p.returncode, p.stdout.count('\n')), (2, 1), p.stdout)
            self.assertRegex(p.stdout, r'^RESULT REFUSED .*%s' % why)
            self.assertFalse(Path(env['FAKE'], 'made').exists(), 'a refused script made a directory')

    def test_it_holds_what_the_watcher_holds(self):
        """The lines it copied from the watcher are the watcher's; the reading of ps and of the time since boot
        are the watcher's own functions, taken from its text when it runs."""
        need_sh(self)
        tool, vm = TOOL.read_text(), (HERE / 'canary-watch-vm.sh').read_text()
        p = subprocess.run([*SH, '-c', '%s\nTOOL=%s\nown_functions' % (vm[vm.index('own_functions() {'):vm.index('\nask_ps() {')], TOOL)], capture_output=True, text=True)
        self.assertEqual(re.findall(r'^([a-z_]+)\(\) \{', p.stdout, re.M), ['now', 'number', 'mono', 'near', 'shows', 'proc', 'proved'], p.stderr)
        self.assertEqual(p.stdout.count('\n'), sum(tool[tool.index('\n%s() {' % f) + 1:].index('}\n') > 0 and
                                                    tool[tool.index('\n%s() {' % f) + 1:].split('\n}\n')[0].count('\n') + 2 if not
                                                    tool[tool.index('\n%s() {' % f) + 1:].split('\n')[0].endswith('}') else 1
                                                    for f in ('now', 'number', 'mono', 'near', 'shows', 'proc', 'proved')))
        for piece in ('NR > 1 && $1 != "Total" {if ($2 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/) bad = 1; t += $2; u += $3}',
                      'sysctl -n vm.stats.vm.v_swappgsout vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count vm.stats.vm.v_laundry_count hw.pagesize',
                      "sed -n 's/^{ sec = \\([0-9]*\\),.*/\\1/p'"):
            self.assertIn(piece, tool)
            self.assertIn(piece, vm)
        self.assertEqual(subprocess.run([*SH, '-n', str(HERE / 'canary-watch-vm.sh')]).returncode, 0)


if __name__ == '__main__':
    unittest.main()
