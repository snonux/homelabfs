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
PID = 5004242  # above any pid_max: no real process of the test machine has it
BEGAN = 'Thu Dec 24 00:20:00 2026'
MIB = 1 << 20
GIB = 1 << 30
BASE = '/var/tmp'  # where the other canary tests work; btrfs on the test machines

# Every fake counts itself, one byte appended to FAKE/n (the commands of a pipe run at
# the same time). The first that sees FAKE/kill-at reached kills the watcher before it runs.
COUNT = '''printf x >>"$FAKE/n"
if [ -e "$FAKE/kill-at" ] && [ "$(/usr/bin/wc -c <"$FAKE/n")" -ge "$(/bin/cat "$FAKE/kill-at")" ] && /bin/mkdir "$FAKE/killed" 2>/dev/null; then
	kill -9 "$(/bin/cat "$FAKE/pid")"
	exit 137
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
TIMEOUT = '''n=$1; shift
for a; do case $a in status | metrics | zfs | swapinfo) what=$a; break ;; esac; done
if [ -e "$FAKE/hang-$what" ]; then
	echo "$(($(/bin/cat "$FAKE/clock") + n))" >"$FAKE/clock"
	exit 124
fi
exec "$@"'''
PS = '''case "$*" in "-o state= -o lstart= -p "*) if [ -f "$FAKE/lstart-$6" ]; then /bin/sed "s/^./S &/" "$FAKE/lstart-$6"; exit 0; fi ;; esac
exec /bin/ps "$@"'''
JEXEC = '''[ "$1 $3" = "hfsnfs7 metrics" ] || exit 64
[ ! -e "$FAKE/metrics-fails" ] || exit 1
/bin/cp "$FAKE/prom" "$ROOTDIR$7/node.prom"'''
ZFS = '''[ "$1 $2 $3 $4 $5" = "get -Hp -o value used" ] || { echo "zfs $*" >>"$FAKE/forbidden"; exit 64; }
[ ! -e "$FAKE/zfs-fails" ] || exit 1
/bin/cat "$FAKE/used"'''
DAEMON = 'echo "daemon $*" >>"$FAKE/daemons"'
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


class Played(unittest.TestCase):
    """The watcher's looks under a played clock."""

    tick = None  # TICK_S, if a test wants longer steps

    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix='canary-watch-', dir=BASE))
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.root, self.fake, self.bin = self.tmp / 'root', self.tmp / 'fake', self.tmp / 'bin'
        self.rundir = self.root / 'var/tmp' / ('hfs-nfs7-' + RUN)
        self.vol, self.w = self.rundir / NAME, self.rundir / 'watcher'
        for d in (self.fake, self.bin, self.rundir / 'bin', self.vol, self.w / 'metrics'):
            d.mkdir(parents=True)
        fakes = {'date': DATE, 'sleep': SLEEP, 'sysctl': SYSCTL, 'timeout': TIMEOUT, 'ps': PS, 'jexec': JEXEC, 'zfs': ZFS, 'daemon': DAEMON,
                 'swapinfo': SWAPINFO, 'awk': 'exec /usr/bin/awk "$@"'}
        fakes.update({n: 'exec %s "$@"' % shutil.which(n, path='/usr/bin:/bin') for n in WRAPPED})
        for name, body in fakes.items():
            self.program(self.bin / name, '#!/bin/sh\n' + COUNT + body + '\n')
        text = TOOL.read_text().replace('\nROOT=\n', '\nROOT=%s\n' % self.root, 1)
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
        cmd = ['dash', str(self.script), 'run', '--run', RUN, '--name', NAME, '--apply', *args]
        if pid:
            cmd = ['dash', '-c', 'echo $$ >"$FAKE/pid"; exec "$@"', 'x'] + cmd
        return subprocess.run(cmd, env=self.env, capture_output=True, text=True, timeout=120)

    def act(self, action, *args):
        return subprocess.run(['dash', str(self.script), action, '--run', RUN, '--name', NAME, *args],
                              env=self.env, capture_output=True, text=True, timeout=60)

    def times(self, name):
        f = self.fake / name
        return [int(x) - START for x in f.read_text().split()] if f.exists() else []

    def beats(self):
        return self.times('beats')

    def fails(self):
        return self.times('fails')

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
                                     inactive_bytes=GIB, laundry_bytes=0, daemon_pid=PID, daemon_started=BEGAN))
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
        self.assertEqual((self.w / 'daemon.seen').read_text(), 'life-2|4300|Thu Dec 24 01:00:00 2026\n')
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
        """Read once a minute, at 60 s unreadable; asked again at every look, at 110 s readable again."""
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
                # A hanging swapinfo takes its 30 s at the looks of 60 and 100 s: the next good look is at 140 s.
                self.assertEqual(beats, [0, 10, 20, 30, 40, 50] + ([140, 150] if 'hangs' in what else [110, 120, 130, 140, 150]))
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
        """Paul, 2026-12-25: the plan's "swap 0" is replaced; f3 swaps with Rocky's VM up."""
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

    def test_a_refused_fail_is_left_to_the_dead_man(self):
        (self.fake / 'fail-refused').touch()
        self.status(rss=600 * 1024)
        p = self.watch()
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual((self.beats(), self.fails()), ([], [0]))
        self.assertIn('the dead-man acts', self.log())

    def test_no_signal_after_the_dead_man_has_fired(self):
        (self.vol / 'current').write_text('1\n')
        (self.vol / 'life-1').mkdir()
        (self.vol / 'life-1/deadman.fired').touch()
        self.status(rss=600 * 1024)
        self.watch()
        self.assertEqual(self.fails(), [])
        self.assertIn('the dead-man has failed the volume already', self.log())


class Identity(Played):
    """The one signal goes only to the process that was seen first in the lifetime."""

    def test_a_pid_used_again_gets_no_heartbeat_and_no_signal(self):
        self.at(30, 'echo "Thu Dec 24 09:09:09 2026" >"$FAKE/lstart-%d"' % PID)
        p = self.watch()
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.beats(), [0, 10, 20])
        self.assertEqual(self.fails(), [], 'a signal for a process that is not the daemon seen first')
        self.assertIn('is not the daemon that was seen first', self.log())
        self.assertIn('no signal', self.log())
        self.assertIn('no heartbeat for 120 s', self.ended())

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
        self.assertEqual((self.w / 'daemon.seen').read_text(), 'life-1|%d|%s\n' % (PID, BEGAN))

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

    def test_the_script_sends_no_signal_itself(self):
        text = TOOL.read_text()
        code = '\n'.join(l.split(' # ')[0] for l in text.splitlines() if not l.lstrip().startswith('#'))
        for word in ('kill', 'pkill', 'pgrep', 'killall', 'pfctl', 'zfs set', 'zfs destroy', 'zfs inherit', 'vm ', 'bhyve', 'ssh', 'service '):
            self.assertNotRegex(code, r'(^|[\s;|&(])%s' % re.escape(word), word)
        self.assertEqual(re.findall(r'\bzfs [a-z]+', code), ['zfs get'])
        self.assertEqual(sorted(set(re.findall(r'\bserve ([a-z]+)', code))), ['fail', 'heartbeat'])


class Clock(Played):
    def jump(self, at, by, boot=True):
        self.at(at, 'echo $(($1 + %d)) >"$FAKE/clock"' % by + ('; echo $(($(/bin/cat "$FAKE/boot") + %d)) >"$FAKE/boot"' % by if boot else ''))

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

    def test_no_time_since_boot_is_no_heartbeat(self):
        (self.fake / 'boot-fails').touch()
        self.watch(40)
        self.assertEqual((self.beats(), self.fails()), ([], []))
        self.assertTrue(all(not r['heartbeat'] for r in self.rows()))
        self.assertIn('the time since boot cannot be read', self.log())


class FullDisk(Played):
    """The watcher's own files on a disk that takes nothing (/dev/full behind the name)."""

    def full(self, name):
        (self.w / name).parent.mkdir(exist_ok=True)
        (self.w / name).symlink_to('/dev/full')

    def test_minutes_that_cannot_be_written(self):
        self.full('minutes.jsonl')
        p = self.watch()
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
        again = self.act('start', '--apply', '--dataset', 'zroot/hfs-canary/' + RUN)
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

    def began(self, pid):
        return ' '.join(subprocess.run(['/bin/ps', '-o', 'lstart=', '-p', str(pid)], capture_output=True, text=True).stdout.split())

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
        self.owner(os.getpid(), 'Thu Jan  1 00:00:00 1970')
        p = self.act('start', '--apply', '--dataset', 'zroot/x')
        self.assertEqual(p.returncode, 1, p.stderr)
        self.assertFalse((self.w / 'lock').exists())
        self.assertIn('WATCHER no', self.act('status').stdout)

    def test_a_lock_without_an_owner_is_never_removed(self):
        (self.w / 'lock').mkdir()
        p = self.act('start', '--apply', '--dataset', 'zroot/x')
        self.assertEqual(p.returncode, 2)
        self.assertIn('has no owner', p.stderr)
        self.assertTrue((self.w / 'lock').is_dir())

    def test_two_starts_do_not_both_clear(self):
        self.owner(1, 'x')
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
            p = subprocess.run(['dash', str(self.script), 'start', '--run', run, '--name', name, '--dataset', dataset, '--end', str(START + 60), '--apply'],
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


class Static(unittest.TestCase):
    def test_freebsd_sh_only(self):
        """No bash, no python: dash reads it, and nothing in it is a bash form."""
        text = TOOL.read_text()
        self.assertTrue(text.startswith('#!/bin/sh\n'))
        self.assertEqual(subprocess.run(['dash', '-n', str(TOOL)], capture_output=True, text=True).stderr, '')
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
    open(os.environ.get('JAILROOT', '') + a[a.index('--textfile') + 1] + '/node.prom', 'w').write(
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
    with open('/proc/%d/stat' % pid) as f:
        return f.read().rsplit(')', 1)[1].split()[0] != 'Z'


class Real(unittest.TestCase):
    """The watcher beside the real dead-man: what ends the volume, and how soon."""

    def setUp(self):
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
            .replace('\nLATE_S=120 ', '\nLATE_S=%d ' % DEADMAN, 1).replace('\nASK_S=30 ', '\nASK_S=2 ', 1)
        for part in ('ROOT=%s\n' % self.r.root, '\nTICK_S=1 ', '\nLATE_S=%d ' % DEADMAN, '\nASK_S=2 '):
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
        return subprocess.run(['dash', str(self.script), action, '--run', RUN, '--name', NAME, '--apply', *more, *args],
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
        (self.r.fake / 'used').write_text('%d\n' % (3 << 30))
        took = self.failed_within(3)
        self.assertIsNotNone(took, 'no SIGUSR1 for a dataset over its limit')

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
    'jls': 'exit "$(cat "$FAKE/jls")"',
    'date': 'case "$*" in "-u -r "*) e=$3; shift 3; exec /bin/date -u -d "@$e" "$@" ;; esac; exec /bin/date "$@"',
    'sysctl': '''case "$*" in
"-n kern.boottime") echo "{ sec = $(awk '$1 == "btime" {print $2}' /proc/stat), usec = 0 } Thu Dec 24 00:00:00 2026" ;;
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


class VmScript(unittest.TestCase):
    """canary-watch-vm.sh, the script for Paul's FreeBSD VM, here under dash with FreeBSD's commands
    as fakes over Linux's: that it ends in a RESULT line, PASS when all is as assumed and FAIL with
    the names when not. What the real FreeBSD answers, only the VM can show."""

    def rig(self, **files):
        tmp = Path(tempfile.mkdtemp(prefix='canary-watch-vm-', dir=BASE))
        self.addCleanup(shutil.rmtree, tmp, True)
        (tmp / 'bin').mkdir()
        for name, body in VM_FAKES.items():
            Played.program(tmp / 'bin' / name, '#!/bin/sh\n' + body + '\n')
        values = {'uname': 'FreeBSD\n', 'jls': '1\n', 'vm': '1000\n786432\n262144\n0\n4096\n',
                  'swapinfo': 'Device          1K-blocks     Used    Avail Capacity\n/dev/ada0p3 2097152 0 2097152 0%\n'}
        values.update(files)
        for name, text in values.items():
            (tmp / name).write_text(text)
        return {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % (tmp / 'bin'), 'FAKE': str(tmp), 'LC_ALL': 'C'}

    def call(self, env):
        return subprocess.run(['dash', str(HERE / 'canary-watch-vm.sh')], env=env, capture_output=True, text=True, timeout=120)

    def test_pass_and_fail_end_in_a_result_line(self):
        good = self.rig()
        bad = self.rig(swapinfo='Device 512-blocks Used Avail Capacity\n/dev/ada0p3 4194304 0 4194304 0%\n', vm='1000\n786432\nmany\n0\n4096\n')
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            p, q = pool.map(self.call, (good, bad))
        for r in (p, q):
            for d in re.findall(r'files in (\S+)', r.stdout):
                self.addCleanup(shutil.rmtree, d, True)
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, 'RESULT PASS 23 checks'), p.stdout + p.stderr)
        self.assertNotIn('not ok', p.stdout)
        last = q.stdout.splitlines()[-1]
        self.assertEqual((q.returncode, last.split(':')[0]), (1, 'RESULT FAIL 5 of 23'), q.stdout + q.stderr)
        for name in ('sysctl-vm-five-numbers', 'swapinfo-header', 'swapinfo-numbers', 'heartbeats-in-8-s', 'minutes-without-null'):
            self.assertIn(' ' + name, last)

    def test_it_refuses_another_system_and_the_lab_host(self):
        for files, why in (({'uname': 'Linux\n'}, 'here is Linux'), ({'jls': '0\n'}, 'never f3')):
            before = sorted(Path(BASE).glob('canary-watch-vm.*'))
            p = self.call(self.rig(**files))
            self.assertEqual((p.returncode, p.stdout.count('\n')), (2, 1), p.stdout)
            self.assertRegex(p.stdout, r'^RESULT REFUSED .*%s' % why)
            self.assertEqual(sorted(Path(BASE).glob('canary-watch-vm.*')), before)

    def test_it_holds_what_the_watcher_holds(self):
        """The lines it copied from the watcher are the watcher's: the reading of ps and of swapinfo."""
        tool, vm = TOOL.read_text(), (HERE / 'canary-watch-vm.sh').read_text()
        for piece in ("ps -o state= -o lstart= -p \"$1\" 2>/dev/null | tr -s ' ' | sed -n 's/^ //; s/ $//; /^Z/d; s/^[^ ]* //p'",
                      'NR > 1 && $1 != "Total" {if ($2 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/) bad = 1; t += $2; u += $3}',
                      'sysctl -n vm.stats.vm.v_swappgsout vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count vm.stats.vm.v_laundry_count hw.pagesize',
                      "sed -n 's/^{ sec = \\([0-9]*\\),.*/\\1/p'"):
            self.assertIn(piece, tool)
            self.assertIn(piece, vm)
        self.assertEqual(subprocess.run(['dash', '-n', str(HERE / 'canary-watch-vm.sh')]).returncode, 0)


if __name__ == '__main__':
    unittest.main()
