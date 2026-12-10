"""Offline checks of guest-tick-rate.sh: no guest, VM, SSH or host contact.

The tool samples a tick counter twice against CLOCK_MONOTONIC inside the zq3
test guest (task fv4). Here it reads both samples from fixture trees written
to a temporary directory (`-r ROOT -R ROOT2 -i 0`: /proc/timer_list,
/proc/stat, /proc/interrupts, /proc/uptime, /boot/config-RELEASE or
/proc/config.gz, the clocksource files and `clock_ticks`, a saved
"MONOTONIC_NS TIMES_TICKS" pair), under each available POSIX shell. The
periodic fixture has the shape of the candidate kernel's /proc/timer_list
(CONFIG_HZ_PERIODIC, no CONFIG_TICK_ONESHOT): no "jiffies:" line. One smoke
test measures this machine for 2 s; it proves nothing about bhyve. Run with:

    python3 -B -m unittest discover -s tools/lab -p test_guest_tick_rate.py -v
"""
from pathlib import Path
import gzip
import os
import re
import shutil
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / 'guest-tick-rate.sh'
RELEASE = os.uname().release   # the tool looks for /boot/config-$(uname -r)
SHELLS = [s for s in ('sh', 'dash', 'bash', 'busybox') if shutil.which(s)]
CONFIG_PERIODIC = '''CONFIG_HZ_PERIODIC=y
# CONFIG_NO_HZ_IDLE is not set
# CONFIG_NO_HZ is not set
# CONFIG_HIGH_RES_TIMERS is not set
CONFIG_HZ_250=y
CONFIG_HZ=250
CONFIG_HZ_FOO=1
'''
TICK_DEVICE = '''Tick Device: mode:     {mode}
{who}
Clock Event Device: {device}
 max_delta_ns:   42949672951
 min_delta_ns:   5000
 mult:           2147484
 shift:          32
 mode:           2
 next_event:     9223372036854775807 nsecs
 set_next_event: lapic_next_event
 shutdown:       lapic_timer_shutdown
 periodic:       lapic_timer_set_periodic
 event_handler:  {handler}

 retries:        0
'''


def timer_list(now_ns, jiffies=None, cpus=2):
    """A /proc/timer_list; `jiffies` adds the CONFIG_TICK_ONESHOT lines."""
    text = 'Timer List Version: v0.9\nHRTIMER_MAX_CLOCK_BASES: 8\nnow at %d nsecs\n\n' % now_ns
    for cpu in range(cpus):
        text += 'cpu: %d\n clock 0:\n  .base:       ffff88813bc1c940\n  .index:      0\n' % cpu
        text += '  .resolution: 4000000 nsecs\n  .get_time:   ktime_get\nactive timers:\n'
        if jiffies is not None:
            text += '  .hres_active    : 1\n  .nohz_mode      : 2\n  .last_jiffies   : %d\n' % (jiffies - 1)
            text += 'jiffies: %d\n' % jiffies
        text += '\n'
    handler = 'tick_handle_periodic' if jiffies is None else 'hrtimer_interrupt'
    text += TICK_DEVICE.format(mode=0, who='Broadcast device', device='hpet', handler='tick_handle_periodic_broadcast')
    text += 'tick_broadcast_mask: 0\n\n'
    for cpu in range(cpus):
        text += TICK_DEVICE.format(mode=0 if jiffies is None else 1, who='Per CPU device: %d' % cpu,
                                   device='lapic', handler=handler)
        text += 'Wakeup Device: <NULL>\n\n'
    return text


def write_root(root, now_ns, *, jiffies=None, times=None, cpu0=None, loc=None, config='boot',
               timer=True, uptime=None):
    """One sample's file tree. cpu0 is cpu0's /proc/stat total in USER_HZ."""
    proc = root / 'proc'
    proc.mkdir(parents=True)
    if timer:
        (proc / 'timer_list').write_text(timer_list(now_ns, jiffies))
    if uptime is not None:
        (proc / 'uptime').write_text('%.2f %.2f\n' % (uptime, uptime * 1.9))
    if times is not None:
        (root / 'clock_ticks').write_text('%d %d\n' % times)
    if cpu0 is not None:
        idle = cpu0 - 300
        (proc / 'stat').write_text('cpu  %d 0 200 %d 0 0 0 0 0 0\ncpu0 60 10 200 %d 20 4 6 0 60 10\n'
                                   'cpu1 40 0 0 %d 0 0 0 0 0 0\nintr 12345\n' % (100 + cpu0, idle, idle, idle))
    if loc is not None:
        (proc / 'interrupts').write_text('           CPU0       CPU1\n  0:         40          0   IO-APIC   2-edge'
                                         '      timer\nLOC:  %10d %10d   Local timer interrupts\n' % (loc, loc + 7))
    if config == 'boot':
        (root / 'boot').mkdir()
        (root / 'boot' / ('config-' + RELEASE)).write_text(CONFIG_PERIODIC)
    elif config == 'proc':
        (proc / 'config.gz').write_bytes(gzip.compress(CONFIG_PERIODIC.replace('=250', '=300').encode()))
    sources = root / 'sys/devices/system/clocksource/clocksource0'
    sources.mkdir(parents=True)
    (sources / 'current_clocksource').write_text('hpet\n')
    (sources / 'available_clocksource').write_text('hpet acpi_pm \n')


def fields(line):
    words = line.split()
    return words[0], dict(word.split('=', 1) for word in words[1:])


class GuestTickRate(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix='hfs-tick-rate-'))
        self.addCleanup(shutil.rmtree, self.tmp)
        self.count = 0

    def run_tool(self, shell, *args):
        argv = ['busybox', 'sh'] if shell == 'busybox' else [shell]
        return subprocess.run(argv + [str(SCRIPT)] + [str(a) for a in args], capture_output=True, text=True,
                              timeout=30, check=False)

    def pair(self, seconds, ratio, hz=250, **extra):
        """Two candidate-shaped roots `seconds` apart with jiffies at `ratio`:
        no jiffies line, a times(2) pair, cpu0's stat ticks and LOC count."""
        self.count += 1
        a, b = self.tmp / ('a%d' % self.count), self.tmp / ('b%d' % self.count)
        t0, delta = 542_417_000_000, round(seconds * hz * ratio)
        ticks = delta * 100 // hz
        write_root(a, t0, times=(t0 + 1000, 1_717_956_918), cpu0=20_000, loc=135_604, **extra)
        write_root(b, t0 + seconds * 10**9, times=(t0 + 1000 + seconds * 10**9, 1_717_956_918 + ticks),
                   cpu0=20_000 + ticks, loc=135_604 + delta, **extra)
        return a, b

    def measure(self, shell, a, b, *args):
        done = self.run_tool(shell, '-i', 0, '-r', a, '-R', b, *args)
        self.assertEqual((done.returncode, done.stderr), (0, ''), done.stdout)
        lines = done.stdout.splitlines()
        self.assertTrue(all(line.startswith('# ') for line in lines[1:]), lines)
        version, got = fields(lines[0])
        self.assertEqual(version, 'guest-tick-rate/1')
        return got, lines[1:]

    def test_three_quarter_rate_is_slow(self):
        """zq3-r29's inferred rate: 187.5 ticks/s at HZ 250 is verdict slow."""
        for shell in SHELLS:
            with self.subTest(shell=shell):
                got, context = self.measure(shell, *self.pair(60, 0.75))
                self.assertEqual(got, {
                    'source': 'times', 'clock': 'clock_gettime', 'interval_s': '60.000', 'jiffies_delta': '11250',
                    'ticks_per_s': '187.500', 'ratio': '0.7500', 'verdict': 'slow', 'hz': '250',
                    'hz_from': 'boot-config', 'clocksource': 'hpet', 't0_ns': '542417001000',
                    't1_ns': '602417001000', 'c0': '1717956918', 'c1': '1717961418', 'unit_hz': '100',
                    'cpu0_ticks_per_s': '187.5', 'loc0_per_s': '187.5'})
                self.assertEqual(context[0], '# kernel %s config=boot-config CONFIG_HZ_PERIODIC=y CONFIG_NO_HZ_IDLE=n '
                                 'CONFIG_NO_HZ=n CONFIG_HIGH_RES_TIMERS=n CONFIG_HZ=250' % RELEASE)
                self.assertEqual(context[1], '# clocksource current=hpet available=hpet acpi_pm ')
                self.assertEqual(context[2:], [
                    '# tick-device cpu=broadcast mode=0 device=hpet handler=tick_handle_periodic_broadcast',
                    '# tick-device cpu=0 mode=0 device=lapic handler=tick_handle_periodic',
                    '# tick-device cpu=1 mode=0 device=lapic handler=tick_handle_periodic'])

    def test_verdict_bounds(self):
        """ok within +-2 % of nominal; outside it slow or fast."""
        cases = ((1.0, 'ok'), (0.9804, 'ok'), (0.9796, 'slow'), (1.0196, 'ok'), (1.0204, 'fast'), (0.5, 'slow'))
        for shell in SHELLS:
            for ratio, verdict in cases:
                with self.subTest(shell=shell, ratio=ratio):
                    got, _ = self.measure(shell, *self.pair(100, ratio))
                    self.assertEqual((got['verdict'], got['ratio']), (verdict, '%.4f' % ratio))

    def test_timer_list_jiffies_source(self):
        """A CONFIG_TICK_ONESHOT kernel prints jiffies: auto reads it, in HZ units."""
        a, b = self.tmp / 'a', self.tmp / 'b'
        write_root(a, 10**12, jiffies=4_294_917_296, times=(5, 5))
        write_root(b, 10**12 + 30 * 10**9, jiffies=4_294_917_296 + 7500, times=(6, 6))
        for shell in SHELLS:
            with self.subTest(shell=shell):
                got, context = self.measure(shell, a, b)
                self.assertEqual((got['source'], got['clock'], got['unit_hz'], got['jiffies_delta'], got['ratio'],
                                  got['verdict'], got['c0'], got['cpu0_ticks_per_s'], got['loc0_per_s']),
                                 ('timer_list', 'timer_list', '250', '7500', '1.0000', 'ok', '4294917296', '-', '-'))
                self.assertEqual(context[-1], '# tick-sched cpu0.hres_active=1 cpu0.nohz_mode=2 '
                                 'cpu1.hres_active=1 cpu1.nohz_mode=2')
                # Asked for by name, the times pair is used instead.
                got, _ = self.measure(shell, a, b, '-s', 'times')
                self.assertEqual((got['source'], got['c1']), ('times', '6'))

    def test_stat_source_and_uptime_clock(self):
        """Without jiffies and times(2), cpu0's /proc/stat ticks are counted;
        without a readable timer_list the clock is /proc/uptime."""
        a, b = self.tmp / 'a', self.tmp / 'b'
        write_root(a, 10**12, cpu0=20_000, loc=1000)
        write_root(b, 10**12 + 40 * 10**9, cpu0=23_000, loc=8500)
        c, d = self.tmp / 'c', self.tmp / 'd'
        write_root(c, 0, cpu0=20_000, timer=False, uptime=1000.25)
        write_root(d, 0, cpu0=24_000, timer=False, uptime=1040.25)
        for shell in SHELLS:
            with self.subTest(shell=shell):
                got, _ = self.measure(shell, a, b)
                self.assertEqual((got['source'], got['clock'], got['jiffies_delta'], got['ratio'], got['verdict']),
                                 ('stat', 'timer_list', '7500', '0.7500', 'slow'))
                got, context = self.measure(shell, c, d)
                self.assertEqual((got['source'], got['clock'], got['interval_s'], got['ratio'], got['verdict']),
                                 ('stat', 'uptime', '40.000', '1.0000', 'ok'))
                self.assertEqual(context[-1], '# tick-devices unreadable (needs root)')

    def test_hz_sources(self):
        """HZ: /boot/config-RELEASE, else /proc/config.gz, else -z; none refuses."""
        for shell in SHELLS:
            with self.subTest(shell=shell):
                got, _ = self.measure(shell, *self.pair(60, 1.0, hz=300, config='proc'))
                self.assertEqual((got['hz'], got['hz_from'], got['verdict']), ('300', 'proc-config', 'ok'))
                a, b = self.pair(60, 1.0, hz=100, config=None)
                got, context = self.measure(shell, a, b, '-z', 100)
                self.assertEqual((got['hz'], got['hz_from'], got['verdict']), ('100', 'argument', 'ok'))
                self.assertEqual(context[0], '# kernel %s config=none' % RELEASE)
                # The config wins over a contradicting -z.
                got, _ = self.measure(shell, *self.pair(60, 1.0), '-z', 1000)
                self.assertEqual((got['hz'], got['hz_from']), ('250', 'boot-config'))
                for args in ((), ('-z', 0), ('-z', '25o')):
                    done = self.run_tool(shell, '-i', 0, '-r', a, '-R', b, *args)
                    self.assertEqual((done.returncode, done.stdout), (1, ''))
                    self.assertIn('pass -z HZ', done.stderr)

    def test_refusals(self):
        """No sample, a counter or clock that went back, and bad usage."""
        back = self.pair(60, 1.0)
        empty = self.tmp / 'empty'
        write_root(empty, 0, timer=False)
        for shell in SHELLS:
            with self.subTest(shell=shell):
                done = self.run_tool(shell, '-i', 0, '-r', back[1], '-R', back[0])
                self.assertEqual((done.returncode, done.stdout), (1, ''))
                self.assertIn('samples give no rate', done.stderr)
                done = self.run_tool(shell, '-i', 0, '-r', back[0])   # the same sample twice: no interval
                self.assertEqual((done.returncode, done.stdout), (1, ''))
                done = self.run_tool(shell, '-i', 0, '-r', empty)
                self.assertEqual((done.returncode, done.stdout), (1, ''))
                self.assertIn('gives no sample', done.stderr)
                for args in (('-s', 'jiffies'), ('-i', 'x'), ('-i', '1.2.3'), ('-q',), ('extra',), ('-c', back[0])):
                    done = self.run_tool(shell, *args)
                    self.assertEqual((done.returncode, done.stdout), (2, ''), args)
                    self.assertIn('Usage:', done.stderr)

    def test_join_two_outputs(self):
        """-c: FIRST's first sample to LAST's second one (before T1 to after T5)."""
        for shell in SHELLS:
            with self.subTest(shell=shell):
                first, last = self.tmp / ('first-' + shell), self.tmp / ('last-' + shell)
                a, b = self.pair(60, 1.0)
                first.write_text(self.run_tool(shell, '-i', 0, '-r', a, '-R', b).stdout)
                # 600 s later the counter is 37500 clock ticks (93750 jiffies) on: 0.75 over
                # the 660 s span would be 123750 jiffies; 15000 + 93750 = 108750 is 0.659.
                c, d = self.tmp / ('c-' + shell), self.tmp / ('d-' + shell)
                write_root(c, 0, times=(1_142_417_001_000, 1_717_962_918 + 30_000))
                write_root(d, 0, times=(1_202_417_001_000, 1_717_962_918 + 37_500))
                last.write_text(self.run_tool(shell, '-i', 0, '-r', c, '-R', d).stdout)
                done = self.run_tool(shell, '-c', first, last)
                self.assertEqual((done.returncode, done.stderr), (0, ''))
                version, got = fields(done.stdout.strip())
                self.assertEqual(version, 'guest-tick-rate/1')
                self.assertEqual((got['interval_s'], got['jiffies_delta'], got['ratio'], got['verdict'],
                                  got['hz_from'], got['t0_ns'], got['c1']),
                                 ('660.000', '108750', '0.6591', 'slow', 'joined', '542417001000', '1718000418'))
                # LAST before FIRST, and outputs of different sources, refuse.
                done = self.run_tool(shell, '-c', last, first)
                self.assertEqual((done.returncode, done.stdout), (1, ''))
                other = self.tmp / ('other-' + shell)
                other.write_text(last.read_text().replace('source=times', 'source=stat'))
                done = self.run_tool(shell, '-c', first, other)
                self.assertEqual((done.returncode, done.stdout), (1, ''))
                self.assertIn('differ in source', done.stderr)

    def test_live_smoke(self):
        """This machine, 2 s: a well-formed line near nominal. Not bhyve.

        The script arrives on stdin (`sh -s -- ARGS`), as the run sheet sends
        it to the guest, so nothing has to be staged there."""
        if not shutil.which('python3'):
            self.skipTest('no python3 for the times source')
        done = subprocess.run(['sh', '-s', '--', '-i', '2', '-z', '1000'], input=SCRIPT.read_text(),
                              capture_output=True, text=True, timeout=30, check=False)
        self.assertEqual((done.returncode, done.stderr), (0, ''), done.stdout)
        version, got = fields(done.stdout.splitlines()[0])
        self.assertEqual(version, 'guest-tick-rate/1')
        self.assertTrue(re.fullmatch(r'2\.\d{3}', got['interval_s']), got)
        self.assertIn(got['source'], ('timer_list', 'times'))
        if got['hz_from'] != 'argument':   # a guessed -z says nothing about the rate
            self.assertTrue(0.9 < float(got['ratio']) < 1.1, got)


if __name__ == '__main__':
    unittest.main()
