"""Independent review of tasks 3m5 and yk5 (REVIEW-canary-load.md, branch canary-review-load):
attacks on the rehearsal, the verdict and the ledger. No host is contacted: every `ssh` here
is a file of the test. A finding that is open is an expected failure; when it is cured, the
decorator goes and the test stays.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_load_review.py' -v
"""
from pathlib import Path
import json
import os
import re
import shutil
import subprocess
import tempfile
import threading
import unittest
from unittest import mock

import canary_eval as ce
import canary_pair as cp
import canary_rehearse as cr
import test_canary_eval as te
import test_canary_steps as ts

cc = ce.cc

HERE = Path(__file__).resolve().parent
# canary-rehearse.sh's own make_work and environment; only the plant, which wants a built program, is left out.
STEP = r'''
. "$LAB_DIR/canary-rehearse.sh"
helper() { return 0; }
REPO=$T/repo HOSTS=$T/no-hosts-file BIN=$T/no-program W=$1
make_work
PATH=$T/real:$PATH
(cd "$W/checkout" && environment && exec bash -uo pipefail -c 'timeout 60 ssh f3 true; ssh root@rocky.lan true')
'''


class NeverTheRealSsh(unittest.TestCase):
    """B1. In a step of the rehearsal `ssh` must be the one that knows only the two VMs, or nothing may
    run. The word `ssh` is looked up on PATH, and a PATH entry that cannot be used is passed over in
    silence: then the user's own ssh is next, and it knows the real f3 and rocky.lan."""

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-load-review-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.t, True)
        for d in ('real', 'repo/tools/lab', 'repo/docs/lab/results'):
            (self.t / d).mkdir(parents=True)
        shutil.copy(HERE / 'canary_rehearse.py', self.t / 'repo/tools/lab')
        real = self.t / 'real/ssh'
        real.write_text('#!/bin/sh\necho "THE REAL SSH: $*"\n')
        real.chmod(0o755)

    def step(self, work, text=STEP, **env):
        p = subprocess.run(['bash', '-c', text, 'step', str(self.t / work)], capture_output=True, text=True, timeout=120, stdin=subprocess.DEVNULL,
                           env=dict(os.environ, T=str(self.t), LAB_DIR=str(HERE), **env))
        return p.stdout + p.stderr

    def assertOnlyTheVms(self, out):
        self.assertNotIn('THE REAL SSH', out)
        self.assertIn('REFUSED', out)

    def test_a_plain_directory(self):
        self.assertOnlyTheVms(self.step('work'))

    def test_a_colon_in_the_name_of_the_work_directory(self):
        self.assertOnlyTheVms(self.step('run-23:10'))

    def test_a_file_system_without_programs(self):
        """noexec: the kernel and bash say of each file there what they say of one without the x."""
        self.assertOnlyTheVms(self.step('work', STEP.replace('make_work\n', 'make_work\nchmod 644 "$W/bin/ssh"\n')))

    def test_a_startup_file_of_the_user(self):
        """BASH_ENV is read by each bash that runs a script, after the rehearsal has set PATH."""
        f = self.t / 'bashenv'
        f.write_text('PATH=%s/real:$PATH\n' % self.t)
        self.assertOnlyTheVms(self.step('work', BASH_ENV=str(f)))


WHOLE = r'''
. "$LAB_DIR/canary-rehearse.sh"
REPO=$T/repo W=$T/work RUN=canary-20261225-r901 E=$T/work
pair() { echo CLEAN; }
printf 'step\tresult\tseconds\n' >"$W/steps.tsv"
all_steps || FAILED=${FAILED:-unknown}
finish
'''


class NothingDoneIsNoPass(unittest.TestCase):
    """B2. The steps come from `sheet steps` through a pipe whose status nobody reads: a sheet that
    canary_sheet.py refuses gives no step, and no step is "RESULT ALL STEPS PASS", status 0."""

    def run_it(self, change):
        t = Path(tempfile.mkdtemp(prefix='canary-load-review-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, t, True)
        (t / 'repo/docs/lab').mkdir(parents=True)
        (t / 'work/pair').mkdir(parents=True)
        text = (HERE.parents[1] / 'docs/lab/Canary-run.md').read_text()
        self.assertIn(' step=owed on=both ', text)
        (t / 'repo/docs/lab/Canary-run.md').write_text(change(text))
        p = subprocess.run(['bash', '-c', WHOLE], capture_output=True, text=True, timeout=120, stdin=subprocess.DEVNULL, env=dict(os.environ, T=str(t), LAB_DIR=str(HERE)))
        self.assertNotEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertNotIn('PASS', p.stdout)

    def test_a_sheet_that_is_not_understood(self):
        self.run_it(lambda text: text.replace(' step=owed on=both ', ' step=owed on=both x '))

    def test_an_empty_sheet(self):
        self.run_it(lambda text: '')


class TheClocks(te.Whole):
    """V1. A clock that is set in the middle of the day. clocks.json has one look, at `check`; F1 to F3
    look again. All the rest must follow from the files."""

    def f3_set(self, seconds, line):
        """f3's clock is set by so many seconds before that line of the watcher; its records follow it."""
        name = 'watcher/minutes.jsonl'
        rows = [json.loads(x) for x in (self.ev / name).read_text().splitlines()]
        at = ce.seconds(rows[line]['at'], name)

        def moved(text):
            return te.iso(ce.seconds(text, name) - te.T0 + (seconds if ce.seconds(text, name) >= at else 0))
        for i, row in enumerate(rows):
            if i >= line:
                key = 'at' if 'at' in row else 'end'
                row[key] = moved(row[key])
                if 'boot_at' in row:
                    row['boot_at'] += seconds  # kern.boottime moves with the clock
        self.put(name, ''.join(te.dump(r) for r in rows), seal=False)
        for f in ce.PLANNED:
            name = 'failures/%s.json' % f
            r = json.loads((self.ev / name).read_text())
            (self.ev / name).write_text(te.dump(dict(r, began=moved(r['began']), ended=moved(r['ended']))))
        self.seal()
        return ce.evaluate(self.ev)['verdict']

    def test_a_step_before_a_failure_is_never_a_pass(self):
        for seconds in (-3600, -60, 60, 600, 3600):
            self.setUp()
            self.assertNotEqual(self.f3_set(seconds, 30), ce.PASS, seconds)

    def test_a_step_forward_is_no_failure_of_homelabfs(self):
        """The planned new daemon of F3 is then "outside a planned failure": FAIL."""
        self.assertEqual(self.f3_set(3600, 30), ce.INCONCLUSIVE)

    def test_a_step_back_after_the_last_failure(self):
        """While the watcher pauses in F3 nothing shows a clock of f3 that goes back a minute: PASS."""
        self.assertNotEqual(self.f3_set(-60, 150), ce.PASS)


class TheLog(te.Whole):
    """What the author's tests do not plant: a loss that the log shares, and another run of the same name."""

    def test_the_last_round_is_gone_from_the_volume_and_from_the_log(self):
        volume, lines = self.top / 'volume', self.log.read_text().splitlines(True)
        n = max(int(f.name[2:]) for f in volume.glob('f-*'))
        at = next(i for i, line in enumerate(lines) if line.startswith('INTENT %d ' % n))
        self.log.write_text(''.join(lines[:at] + [line for line in lines[at:] if line.startswith('STOP ')]))
        (volume / ('f-%06d' % n)).unlink()
        (volume / 'ledger').write_text(''.join((volume / 'ledger').read_text().splitlines(True)[:-1]))
        self.recheck()
        self.assertEqual(self.verdict()['verdict'], ce.INCONCLUSIVE)

    def test_the_whole_workload_of_another_run_with_the_same_name(self):
        other = te.build(self.top / 'other')
        for f in (other / 'workload').iterdir():
            shutil.copy(f, self.ev / 'workload')
        self.seal()
        self.assertEqual(self.verdict()['verdict'], ce.INCONCLUSIVE)


class TheLedger(unittest.TestCase):
    """The ledger of sixty rounds, on a local directory."""

    def setUp(self):
        self.top = Path(tempfile.mkdtemp(prefix='canary-load-review-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.top, True)
        (self.top / 'volume').mkdir()
        (self.top / 'outside').mkdir()
        self.log = self.top / 'outside/acks.log'

    def client(self, *args, at=0):
        return te.client(self.top, self.log, *args, at=at)[0]

    def test_an_acknowledgement_only_after_its_sync(self):
        """Every ACK has right before it exactly its own calls, the sync after the write."""
        done, seen = [], []

        def name(fd):
            return os.path.basename(os.readlink('/proc/self/fd/%d' % fd))

        def after(real, what, of):
            def call(*args, **kw):
                got = real(*args, **kw)
                done.append((what, of(args)))
                if what == 'write' and name(args[0]) == 'acks.log':
                    text = cc.unseal(bytes(args[1]).decode().rstrip('\n')) or ''
                    if text.startswith('ACK '):
                        seen.append((text, [d for d in done if not d[1].startswith('acks.log')]))
                        done.clear()
                return got
            return call
        with te.mock.patch.multiple(os, fsync=after(os.fsync, 'sync', lambda a: name(a[0])), write=after(os.write, 'write', lambda a: name(a[0])),
                                    rename=after(os.rename, 'rename', lambda a: a[1]), unlink=after(os.unlink, 'unlink', lambda a: a[0])):
            self.assertEqual(self.client('paced', '--first', '--rounds', '20'), 0)
        self.assertEqual(len(seen), 20 + 20 + 12)
        for text, calls in seen:
            n, what = int(text.split()[1]), text.split()[2]
            self.assertEqual(calls, {'ledger': [('write', 'ledger'), ('sync', 'ledger')], 'remove': [('unlink', 'f-%06d' % (n - cc.KEEP))],
                                     'file': [('write', 'tmp-%06d' % n), ('sync', 'tmp-%06d' % n), ('rename', 'f-%06d' % n)]}[what], text)

    def test_the_last_check_looks_at_every_entry_and_every_file(self):
        self.assertEqual(self.client('paced', '--first', '--rounds', '60'), 0)
        ledger = self.top / 'volume/ledger'
        lines = ledger.read_text().splitlines(True)
        self.assertEqual((len(lines), self.client('check', at=100)), (60, 0))
        for i in range(60):
            for instead in ([], [lines[i].replace(' f-', ' g-')]):
                ledger.write_text(''.join(lines[:i] + instead + lines[i + 1:]))
                self.assertEqual(self.client('check', at=100), 1, i)
        ledger.write_text(''.join(lines))
        for f in sorted((self.top / 'volume').glob('f-*')):
            data = f.read_bytes()
            f.write_bytes(data[:-1] + bytes([data[-1] ^ 1]))
            self.assertEqual(self.client('check', at=100), 1, f.name)
            f.write_bytes(data)
        self.assertEqual(self.client('check', at=100), 0)


class ThePairsClocks(unittest.TestCase):
    """P1. canary_pair.py reads the VMs' clocks in a thread of its own. The end line in host.jsonl is
    the main thread's: it says nothing of the other one, and judge does not look at guests.jsonl."""

    def watched(self, read):
        """The verdict after READ stood for the look at a VM, for at most ten looks."""
        d = Path(tempfile.mkdtemp(prefix='canary-load-review-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, d, True)
        (d / 'pair').mkdir()
        (d / 'journal').write_text('')
        looks = []

        def look(hosts, name):
            looks.append(name)
            try:
                return read(len(looks))
            finally:
                if len(looks) == 10:
                    (d / 'pair/stop').write_text('')

        def main_sleeps(_):
            """The main thread's pause: once the other one is at its end, the run is over."""
            if not any(t is not threading.current_thread() and t.daemon and t.is_alive() for t in threading.enumerate()):
                (d / 'pair/stop').write_text('')
            os.sched_yield()
        with mock.patch.dict(os.environ, REHEARSE_WORK=str(d)), mock.patch.object(cr, 'hosts_ok', dict), mock.patch.object(cp, 'GUESTS_S', 0), mock.patch.object(cp, 'read_guest', look), \
                mock.patch.object(cp.time, 'sleep', main_sleeps), mock.patch.object(threading, 'excepthook', lambda _: None):
            self.assertEqual(cp.Watch(d / 'journal').run(), 0)
            return cp.judge()

    def good(self, _):
        now = cp.clocks()
        return {'at': now['real'], 'boot': now['boot'], 'real': [-1, 0], 'up': [5, 6]}

    def test_both_answer(self):
        self.assertEqual(self.watched(self.good), 'CLEAN')

    def test_the_thread_dies(self):
        def full(n):
            if n == 5:
                raise OSError(28, 'No space left on device')
            return self.good(n)
        self.assertNotEqual(self.watched(full), 'CLEAN')

    def test_a_look_that_waits_through_a_pause(self):
        """P2. The VM stands for 12 s while its look waits: that look says "between 0 and 12 s", it becomes
        the last one, and the next look fits. Seen with a real VM. A look that wide says nothing."""
        a = {'real': [-1, 0], 'up': [5, 6]}
        waits = {'real': [-1, 12], 'up': [5, 18]}
        after = {'real': [11, 12], 'up': [17, 18]}
        self.assertTrue(cp.guest_moved('rocky', a, after, False)[0])  # without the look between them it is seen
        looks = [a, waits, after]
        self.assertNotEqual(self.watched(lambda n: dict(looks[min((n - 1) // 2, 2)], at=0, boot=n)), 'CLEAN')

    def test_a_pause_in_the_last_look(self):
        """P3. The same pause, and the run is over before another look comes in time: up to ten minutes at the
        end may have no reading, and the pair is CLEAN. Seen with a real VM that stood for 14 s. The end is the
        place to ask once more: a last look in time of each VM, or it is UNREAD."""
        a = {'real': [-1, 0], 'up': [5, 6]}
        waits = {'real': [-1, 14], 'up': [5, 20]}
        self.assertNotEqual(self.watched(lambda n: dict(waits if n > 8 else a, at=0, boot=cp.clocks()['boot'])), 'CLEAN')

    def test_no_vm_ever_answers(self):
        self.assertNotEqual(self.watched(lambda n: None), 'CLEAN')


class TheHostsFile(unittest.TestCase):
    """H1, H2. What of the hosts file gets through to another host, or to this machine itself. Nothing is run
    but `ssh -G`, which asks nobody; 198.51.100.7 is an address of the documentation."""
    GOOD = {'F3_SSH': 'ssh -p 2201 lab@127.0.0.1', 'ROCKY_SSH': 'ssh -p 2202 root@127.0.0.1', 'ROCKY_STATE': 'virsh -c qemu:///session domstate canary-rocky',
            'ROCKY_START': 'virsh -c qemu:///session start canary-rocky', 'ROCKY_STOP': 'virsh -c qemu:///session shutdown canary-rocky', 'IMAGES': '/var/tmp'}

    def refused(self, **change):
        d = Path(tempfile.mkdtemp(prefix='canary-load-review-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, d, True)
        (d / 'hosts').write_text(''.join('%s=%s\n' % kv for kv in dict(self.GOOD, **change).items()))
        with mock.patch.dict(os.environ, REHEARSE_HOSTS=str(d / 'hosts'), REHEARSE_WORK=str(d)):
            try:
                cr.hosts_ok()
            except cr.Refused:
                return True
        return False

    def test_the_example_of_the_page(self):
        self.assertFalse(self.refused())

    def test_another_address_for_ssh(self):
        for text in ('ssh lab@198.51.100.7', 'ssh -o HostName=198.51.100.7 127.0.0.1', 'ssh -J 198.51.100.7 127.0.0.1'):
            self.assertTrue(self.refused(F3_SSH=text), text)

    def test_words_behind_the_host(self):
        """They are the head of every command there: from the VM on to anywhere."""
        self.assertTrue(self.refused(F3_SSH='ssh -p 2201 lab@127.0.0.1 ssh lab@198.51.100.7'))

    def test_a_stop_on_another_host_by_its_address(self):
        self.assertTrue(self.refused(ROCKY_STOP='virsh -c qemu+tcp://198.51.100.7/system shutdown rocky'))

    def test_a_stop_of_this_machine(self):
        self.assertTrue(self.refused(ROCKY_STOP='systemctl poweroff'))


class TheUseInTheJail(unittest.TestCase):
    """A4. In the jail /var/tmp/hfs-nfs7-RUN is a symlink to the jail's root, and `homelabfs metrics` takes no
    --textfile over a symlink (checkPath in internal/daemoncli/config.go): seen on a real FreeBSD, with the text
    "path component is not a real directory". So the path given must be the jail's own: /use, /watcher/metrics."""

    def textfile(self, name):
        text = (HERE / name).read_text()
        got = re.findall(r'jexec .*homelabfs" metrics .*--textfile (\S+)|jexec .*"\$JBIN" metrics .*--textfile (\S+)', text)
        self.assertEqual(len(got), 1, name)
        return ''.join(got[0]).strip('"')

    def test_smoke(self):
        self.assertRegex(self.textfile('canary-loadsteps.sh'), r'^/use$')

    def test_the_watcher(self):
        self.assertRegex(self.textfile('canary-watch.sh'), r'^/watcher/metrics$')


class FreshHosts(ts.Steps):
    """A3. Two hosts that never had a run: the tools make hfs-nfs7-keep and nobody removes it, so the good
    cleanup finds them "not as before prepare", for ever. canary-rehearse.sh asks for just such VMs."""

    def test_prepare_then_cleanup(self):
        for host in ('f3', 'rocky'):
            (self.t / (host + 'root') / 'var/tmp/hfs-nfs7-keep').rmdir()
        self.prepared()
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)


class WhatThePageInstalls(unittest.TestCase):
    """A2. prep-net proves its filter with socat; a stock Rocky has none, and prepare then fails."""

    def test_socat_is_named(self):
        self.assertIn('socat', (HERE / 'nfs7-rocky.sh').read_text())
        self.assertIn('socat', (HERE.parents[1] / 'docs/lab/Canary-rehearsal.md').read_text())


def setUpModule():
    ts.setUpModule()


if __name__ == '__main__':
    unittest.main()
