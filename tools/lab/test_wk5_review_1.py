"""The first review of the canary's planned failures (task wk5, CN8): REVIEW-wk5.md. No host.

The rigs are the author's (test_canary_failsteps, test_guestgate_runner); what is attacked is the shipped text.
A test of a finding asserts what is WANTED. All of them were open at 85ea4fe8 and are cured on wk5-cures.

    python3 -B -m unittest discover -s tools/lab -p 'test_wk5_review_1.py' -v
"""
import json
import os
import re
import shutil
import subprocess
import tempfile
import threading
import time
import unittest
from pathlib import Path

import test_canary_failsteps as fs
import test_guestgate_runner as gr
from test_canary_steps import HERE, RUN

OUT = fs.OUT
SH = ('sh',)


def setUpModule():
    fs.setUpModule()
    if hasattr(gr, 'setUpModule'):
        gr.setUpModule()


def until(true, seconds=60):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if true():
            return True
        time.sleep(0.05)
    return False


class Kill(gr.Kill):
    """F1's kill as kill_timed sends it: the shipped line of the time before the real, joined tools, and a real process."""

    @property
    def env(self):
        return {'PATH': '%s:/usr/bin:/bin:/usr/sbin:/sbin' % self.r.bin, 'FAKE': str(self.r.fake), 'LC_ALL': 'C'}

    def sent(self, latest):
        """What kill_timed puts on ssh's stdin; its own text, with the joined tool of the rig."""
        code = (HERE / 'canary-failsteps.sh').read_text()
        body = re.search(r'(?ms)^kill_timed\(\) \{\n.*?^\}\n', code).group(0)
        out, tool = self.r.fake / 'sent', self.r.fake / 'joined'
        tool.write_text(self.joined)
        play = body + '''
safe_args() { echo "$*"; }
joined() { TEXT=$(cat "$TOOL" && echo .) && TEXT=${TEXT%.}; }
RUN=x CVOL=w6 NOT_AFTER=$1 F3=(sh -c 'cat >"$SENT"')
kill_timed
'''
        subprocess.run(['bash', '-c', play, 'play', str(latest)], check=True, env=dict(os.environ, TOOL=str(tool), SENT=str(out)), timeout=60)
        text = out.read_text()
        self.assertIn('REFUSED too late', text.splitlines()[0])
        self.assertTrue(text.endswith('gate_main "$@"\n'))
        return text

    def live(self):
        self.init()
        self.start()
        return int((self.vol / 'life-1/server.pid').read_text())

    def kill(self, latest, between):
        """The call; BETWEEN runs after the first part of the text went out. Its output."""
        text = self.sent(latest)
        p = subprocess.Popen([*SH, '-s', '--', 'kill9', '--run', gr.nfs7.RUN, '--name', 'w6', '--apply'], env=self.env,
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        cut = text.rindex('\n', 0, 20000) + 1
        p.stdin.write(text[:cut])
        p.stdin.flush()
        between[0]()
        try:
            p.stdin.write(text[cut:])
            p.stdin.close()
        except BrokenPipeError:
            pass
        for f in between[1:]:
            f()
        out = p.stdout.read()
        p.wait(timeout=60)
        p.stdout.close()
        return out

    @staticmethod
    def taken(lock):
        try:
            lock.mkdir()
        except FileExistsError:
            return False
        return True

    @staticmethod
    def past(latest):
        while time.time() <= latest + 2:
            time.sleep(0.1)

    def test_it_kills_in_time_and_refuses_a_late_call(self):
        pid = self.live()
        out = self.kill(int(time.time()) - 5, [lambda: None])
        self.assertTrue(gr.nfs7.alive(pid), out)
        self.assertIn('REFUSED too late', out)
        out = self.kill(int(time.time()) + 600, [lambda: None])
        self.assertFalse(gr.nfs7.alive(pid), out)
        self.assertRegex(out, r'(?m)^KILLED pid=%d life=1 status=137$' % pid)

    def test_the_rest_of_the_text_comes_late(self):
        """W1: sh runs the first line when it is there. The line of the time is true; then ssh stalls, and the kill comes when the rest does."""
        pid = self.live()
        latest = int(time.time()) + 4
        out = self.kill(latest, [lambda: self.past(latest)])
        self.assertTrue(gr.nfs7.alive(pid), 'killed after its last moment: ' + out)

    def test_the_volumes_lock_is_held_meanwhile(self):
        """W1: the time is read before the wait for the volume's lock, which is up to 230 s; the limit is 15 s before the round."""
        pid = self.live()
        holder = subprocess.Popen(['sleep', '600'])
        self.addCleanup(holder.wait)
        self.addCleanup(holder.kill)
        lock = self.vol / 'lock'
        self.assertTrue(until(lambda: self.taken(lock)))  # the dead-man takes it now and then
        (lock / 'pid').write_text('%d\n' % holder.pid)
        (lock / 'limit').write_text('60\n')
        latest = int(time.time()) + 4

        def free():
            self.past(latest)
            for f in list(lock.iterdir()):
                f.unlink()
            lock.rmdir()
        out = self.kill(latest, [lambda: None, free])
        self.assertIn('waiting for the lock', out)
        self.assertTrue(gr.nfs7.alive(pid), 'killed after its last moment: ' + out)

    def test_half_a_text_kills_nothing(self):
        """ssh dies in the middle of the text: whatever part came, no process is signalled."""
        pid = self.live()
        text = self.sent(int(time.time()) + 600)
        for cut in (len(text) // 4, len(text) // 2, text.rindex('kill9() {') + 900, len(text) - len('gate_main "$@"\n'), len(text) - 6, len(text) - 5):
            subprocess.run([*SH, '-s', '--', 'kill9', '--run', gr.nfs7.RUN, '--name', 'w6', '--apply'], env=self.env, input=text[:cut],
                           capture_output=True, text=True, timeout=120)
            self.assertTrue(gr.nfs7.alive(pid), cut)


for name in dir(gr.Kill):
    if name.startswith('test'):
        setattr(Kill, name, None) if name not in vars(Kill) else None


class Rig(fs.Rig):
    CONSTANTS = ()  # (NAME, old, new) of canary-failsteps.sh, set before the plan is made

    def plan(self):
        f = self.repo / 'tools/lab/canary-failsteps.sh'
        text = f.read_text()
        for name, old, new in self.CONSTANTS:
            text = text.replace('\n%s=%s ' % (name, old), '\n%s=%s ' % (name, new))
        f.write_text(text)
        return super().plan()

    def played(self, *changes):
        text = fs.HOSTS
        for a, b in changes:
            self.assertEqual(text.count(a), 1, a)
            text = text.replace(a, b)
        (self.t / 'bin/ssh').write_text(text)

    def quick_sleep(self):
        """The 30 s between two looks at the replication are 1 s."""
        self.command('bin/sleep', '#!/bin/sh\n[ "$1" != 30 ] || set -- 1\nexec /bin/sleep "$@"\n')

    def zrepl(self, when, then):
        """The replication is busy once, when WHEN is true on the played hosts; THEN happens while it is."""
        self.quick_sleep()
        self.played(("key, play = 'zrepl', lambda: print('idle')", "key, play = 'zrepl', zrepl"),
                   ('\ndef own_text():', '''
def zrepl():
    f3 = open(T + '/answers/f3').read()
    alive = os.path.exists('%%s/f3root/var/tmp/hfs-nfs7-%%s/canary/alive' %% (T, open(T + '/run').read()))
    if (%s) and not os.path.exists(T + '/was-busy'):
        open(T + '/was-busy', 'w').close()
        %s
        return print('replicating')
    print('idle')

def own_text():''' % (when, then)))
        (self.t / 'run').write_text(RUN)

    def was_busy(self):
        self.assertTrue((self.t / 'was-busy').exists())


class Rocky(Rig):
    """F3: what is read before a wait is not true after it."""

    def test_control_a_busy_replication_alone_stops_nothing(self):
        self.as_passed('F1', 'F2')
        self.zrepl("'127.0.0.1:5900  Yes [1]  Stopped' in f3", 'pass')
        self.passed('F3')
        self.was_busy()

    def test_f3_has_no_room_any_more_when_the_replication_ended(self):
        """W2: admitted() reads the memory, then waits up to 600 s for the replication, then starts Rocky by the old reading."""
        self.as_passed('F1', 'F2')
        self.zrepl("'127.0.0.1:5900  Yes [1]  Stopped' in f3", "open(T + '/answers/f3', 'w').write(re.sub(r'v_free_count: \\d+', 'v_free_count: 700000', f3))")
        p = self.act('fail', 'F3', '--apply')
        self.was_busy()
        self.assertNotIn('start-rocky', p.changing, p.stdout)

    def test_another_vm_runs_when_the_replication_ended(self):
        """W2: the same with a VM that vms.sh start-rocky does not look at (it asks for hfs-test0 to 2 only)."""
        self.as_passed('F1', 'F2')
        self.assertRegex((self.t / 'answers/f3').read_text(), r'(?m)^freebsd .*Stopped$')
        self.zrepl("'127.0.0.1:5900  Yes [1]  Stopped' in f3",
                   "open(T + '/answers/f3', 'w').write(re.sub(r'(?m)^(freebsd .*)Stopped$', r'\\1Running (77)', f3))")
        p = self.act('fail', 'F3', '--apply')
        self.was_busy()
        self.assertNotIn('start-rocky', p.changing, p.stdout)

    OTHER = 'other1     default    uefi       2    2G      -               Yes [2]  '

    def other_vm(self, state):
        """A VM that is not the lab's on f3, in this state; a running one has its vmm context."""
        f = self.t / 'answers/f3'
        text = re.sub(r'(?m)^other1 .*\n', '', f.read_text()).replace('other1\n', '')
        text = re.sub(r'(?m)^(rocky      default .*\n)', lambda m: m[1] + self.OTHER + state + '\n', text)
        f.write_text(text.replace('== vmm\n', '== vmm\nother1\n') if state != 'Stopped' else text)

    def test_a_vm_of_others_runs_before_f3(self):
        """Refused before anything is touched."""
        self.as_passed('F1', 'F2')
        self.other_vm('Running (77)')
        self.refused('F3', 'NOT TRUE only Rocky runs on f3')
        self.assertEqual((self.serving(), self.model()['mounted']), ((True, True), True))

    def test_a_vm_of_others_is_there_before_f3(self):
        """D80: stopped is enough. Started while Rocky is down it would leave Rocky no way back."""
        self.as_passed('F1', 'F2')
        self.other_vm('Stopped')
        self.refused('F3', "NOT TRUE no VM that is not the lab's is on f3: other1")
        self.assertEqual((self.serving(), self.model()['mounted']), ((True, True), True))

    def test_a_vm_of_others_starts_while_the_replication_is_awaited(self):
        """W2: a VM that somebody made meanwhile. Rocky was started beside it."""
        self.as_passed('F1', 'F2')
        self.zrepl("'127.0.0.1:5900  Yes [1]  Stopped' in f3",
                   "open(T + '/answers/f3', 'w').write(re.sub(r'(?m)^(rocky      default .*\\n)', r'\\1%sRunning (77)\\n', f3).replace('== vmm\\n', '== vmm\\nother1\\n'))" % self.OTHER)
        p = self.act('fail', 'F3', '--apply')
        self.was_busy()
        self.assertNotIn('start-rocky', p.changing, p.stdout)

    def test_a_vm_of_others_starts_while_rocky_is_down(self):
        """Not admitted: Rocky stays down, and the way back does not start it either until that VM is stopped. Nothing touches that VM."""
        self.as_passed('F1', 'F2')
        self.played(("        return print('rocky stopped')", "        t = re.sub(r'(?m)^(rocky      default .*\\n)', r'\\1" + self.OTHER + "Running (77)\\n', t).replace('== vmm\\n', '== vmm\\nother1\\n')\n"
                     "        open(f, 'w').write(t)\n        return print('rocky stopped')"))
        p = self.act('fail', 'F3', '--apply')
        self.assertEqual((p.returncode, 'stop-rocky' in p.changing, 'start-rocky' in p.changing), (1, True, False), p.stdout)
        p = self.act('fail', 'F3', '--apply')
        self.assertEqual((p.returncode, p.changing), (1, []), p.stdout)
        self.assertRegex((self.t / 'answers/f3').read_text(), r'(?m)^other1 .*Running \(77\)$')
        self.other_vm('Stopped')
        p = self.act('fail', 'F3', '--apply')
        self.assertEqual((p.returncode, p.changing), (1, ['start-rocky']), p.stdout)

    def test_somebody_logs_in_while_the_replication_is_awaited(self):
        """W2: rocky_may_stop reads who is on Rocky, then waits for the replication, then Rocky is stopped."""
        self.as_passed('F1', 'F2')
        self.zrepl("'Running (38514)' in f3 and not alive", "open(HS + 'rocky/who', 'w').write('someone pts/0\\n')")
        p = self.act('fail', 'F3', '--apply')
        self.was_busy()
        self.assertNotIn('stop-rocky', p.changing, p.stdout)

    def test_a_lost_read_is_no_failure_of_the_volume(self):
        """W4: ssh loses the read of Rocky's superblocks. Not known, so no record (D79); the driver writes ok: false."""
        self.as_passed('F1', 'F2')
        self.played(('if k != key or', "if key == 'c-superblock':\n    sys.exit(255)\nif k != key or"))
        p = self.act('fail', 'F3', '--apply')
        self.assertNotIn('stop-rocky', p.changing)
        self.assertFalse(self.f3(OUT + '/F3.json').exists(), p.stdout)


class Vms(unittest.TestCase):
    """The text that vms.sh sends to f3, on a played vm(8): the last thing before Rocky's stop and start."""

    def on_f3(self, action, rocky):
        t = Path(tempfile.mkdtemp(prefix='wk5-vms-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, t, True)
        host = (HERE / 'vms.sh').read_text().split("<<'HOST'\n", 1)[1].rsplit('\nHOST', 1)[0]
        (t / 'list').write_text('NAME STATE\nrocky x %s\nother1 x Running (77)\nfreebsd x Stopped\nhfs-test0 x Stopped\nhfs-test1 x Stopped\nhfs-test2 x Stopped\n' % rocky)
        (t / 'stopped').write_text((t / 'list').read_text().replace('rocky x ' + rocky, 'rocky x Stopped'))
        (t / 'calls').write_text('')
        for name, text in (('ps', 'echo "1 init"'), ('vm', 'cd %s || exit 1\nif [ "$1" = list ]; then cat list; else echo "$*" >>calls; [ "$1" != stop ] || cp stopped list; fi' % t)):
            (t / name).write_text('#!/bin/sh\n%s\n' % text)
            (t / name).chmod(0o755)
        subprocess.run(['sh', '-s', '--', action], input=host, text=True, capture_output=True, env={'PATH': '%s:/usr/bin:/bin' % t}, timeout=60)
        return (t / 'calls').read_text().splitlines()

    def test_no_start_of_rocky_beside_a_vm_of_others(self):
        """W2: it asks for hfs-test0 to 2 only. The driver's admission is older by a call at least; a late call by minutes."""
        self.assertEqual(self.on_f3('start-rocky', 'Stopped'), [])

    def test_no_stop_of_rocky_beside_a_vm_of_others(self):
        """W2: Rocky could not be started again beside it, so it is not stopped."""
        self.assertEqual(self.on_f3('stop-rocky', 'Running (5)'), [])


class LongWait(Rig):
    CONSTANTS = (('LONG_S', '1800', '12'),)

    def test_a_long_wait_for_memory_is_no_failure_of_the_volume(self):
        """W4: f3 needs long for its 13 GiB, less than ADMIT_S. All survived; F3 took more than LONG_S by the host's wait: ok: false."""
        self.as_passed('F1', 'F2')
        free, f3 = self.t / 'hoststate/f3/free-after', self.t / 'answers/f3'
        free.write_text('700000')

        def room():
            if until(lambda: 'v_free_count: 700000' in f3.read_text(), 120):
                time.sleep(13)
                f3.write_text(f3.read_text().replace('v_free_count: 700000', 'v_free_count: 1600000'))
        t = threading.Thread(target=room)
        t.start()
        p = self.act('fail', 'F3', '--apply', CANARY_ADMIT_S='120', HFS_NFS7_MEM_RETRY='1')
        t.join()
        self.assertIn('start-rocky', p.changing, p.stdout)
        self.assertIn('every acknowledged entry is there', p.stdout)
        f = self.f3(OUT + '/F3.json')
        self.assertFalse(f.exists() and not json.loads(f.read_text())['ok'], p.stdout)


class Records(Rig):
    """What the record says, and what it leaves out."""

    def test_a_known_failure_is_not_lost_by_a_later_unknown(self):
        """W3: the daemon did not end by the SIGKILL's 137: FAILED_BY is set. Then the check stays unknown: 4, no record, INCONCLUSIVE."""
        (self.t / 'hoststate/f3/kill-status').write_text('0')
        self.model(check=['unknown'])
        p = self.act('fail', 'F1', '--apply')
        self.assertIn('ended with 0, not 137', p.stdout)
        self.assertTrue(self.f3(OUT + '/F1.json').exists(), p.stdout)
        self.record('F1', ok=False)

    def test_f1_wants_a_round_that_began_after_the_kill(self):
        """W1: a kill that comes late meets a round that ended before it. No round ends after it ever again: RESULT PASS all the same."""
        self.played(("    vol = rundir + '/canary'\n    if not os.path.exists(vol + '/alive'):\n        sys.exit(print('REFUSED no live nfs-serve to kill')",
                    "    vol = rundir + '/canary'\n    now = int(time.time())\n    rocky_model(n=rocky_model()['n'] + 1, intent_at=now, ended_at=now, stuck=True)\n"
                    "    if not os.path.exists(vol + '/alive'):\n        sys.exit(print('REFUSED no live nfs-serve to kill')"))
        p = self.act('fail', 'F1', '--apply')
        self.assertTrue(self.model()['hurt'] and self.model()['stuck'])  # no round since the kill
        self.assertEqual((p.returncode, self.f3(OUT + '/F1.json').exists()), (4, False), p.stdout)
        self.assertRegex(p.stdout, r'not known: which round is the first after the kill \(round \d+ began')

    def test_f2_wants_that_the_cut_cut_something(self):
        """W5: a round is acknowledged while the link is down: the traffic does not use it. 'writes_resumed_seconds': 0 and PASS."""
        self.as_passed('F1')
        (self.t / 'hoststate/f3/cut-s').write_text('5')  # clearly longer than UP_NOTED_S, also on a slow machine
        self.played(("    if words[0] == 'cut' and p.returncode == 0:\n        rocky_model(hurt=True)",
                    "    if words[0] == 'cut' and p.returncode == 0:\n        now = int(time.time())\n"
                    "        rocky_model(n=rocky_model()['n'] + 1, intent_at=now, ended_at=now)"))
        p = self.act('fail', 'F2', '--apply')
        self.assertIn('fail-cut', p.changing)
        self.assertEqual((p.returncode, self.f3(OUT + '/F2.json').exists()), (4, False), p.stdout)


class Clock(Rig):
    CONSTANTS = (('RESUMED_S', '120', '4'),)

    def test_f3s_clock_steps_back_during_the_failure(self):
        """W6: writes go on after more than the limit; f3's clock went back meanwhile, so the record says less. Clocks are compared before only."""
        f = self.f3(OUT + '/F1.began')
        self.command('failbin/date', '#!/bin/sh\nif [ "$*" = +%%s ] && [ -e "$T/stepped" ]; then echo $(($(cat %s) + 2)); else exec /usr/bin/date "$@"; fi\n' % f)
        self.model(stuck=True)
        slow = []

        def late():
            if until(lambda: f.exists() and not self.f3(fs.VOL + '/alive').exists(), 120) and until(lambda: self.f3(fs.VOL + '/alive').exists(), 120):
                time.sleep(max(0, int(f.read_text()) + 6 - time.time()))
                (self.t / 'stepped').touch()
                m = self.model(stuck=False)
                slow.append(m)
        t = threading.Thread(target=late)
        t.start()
        p = self.act('fail', 'F1', '--apply')
        t.join()
        self.assertTrue(slow)
        self.assertIn('was acknowledged', p.stdout)
        self.assertIn("NOT TRUE f3's clock is within", p.stdout)
        self.assertEqual((p.returncode, self.f3(OUT + '/F1.json').exists()), (4, False), p.stdout)


class Link(Rig):
    """F2: the way back, without its driver and without its guard."""

    def tool(self, *args):
        """canary-fail.sh as the played f3 runs it, without a driver."""
        text = (HERE / 'canary-fail.sh').read_text().replace('\nROOT=\n', '\nROOT=%s/f3root\n' % self.t, 1)
        p = subprocess.Popen(['sh', '-s', '--', args[0], '--run', RUN, *args[1:]], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                             env={'PATH': '%s/failbin:/usr/bin:/bin' % self.t, 'T': str(self.t), 'LC_ALL': 'C', 'RUN': RUN})
        p.stdin.write(text)
        p.stdin.close()
        return p

    def done(self, p):
        out = p.stdout.read()
        p.stdout.close()
        return p.wait(timeout=60), out

    def armed(self):
        sha = subprocess.run(['sha256sum', str(HERE / 'canary-fail.sh')], capture_output=True, text=True, check=True).stdout.split()[0]
        rc, out = self.done(self.tool('arm', '--sha', sha, '--apply'))
        self.assertEqual(rc, 0, out)

    def test_a_cut_that_is_held_up_longer_than_the_guard_looks(self):
        """W7: `ifconfig down` is held up for longer than CUT_S + SETTLE_S (90 s). The guard does it itself, so its way back comes after it."""
        f = self.t / 'failbin/ifconfig'
        f.write_text(f.read_text().replace("    if a[1] == 'up' and", "    while a[1] == 'down' and not os.path.exists(T + '/go'):\n        __import__('time').sleep(0.05)\n    if a[1] == 'up' and", 1))
        self.assertIn("T + '/go'", f.read_text())
        self.armed()
        p = self.tool('cut', '--not-after', str(int(time.time()) + 600), '--apply')
        self.assertTrue(until(lambda: self.f3(OUT + '/link/turn').is_dir()))
        time.sleep(self.CUT_S + 4 + 2 + 2)  # longer than all the guard's times together
        self.assertEqual((self.link(), len(self.guards())), ('UP', 1))
        (self.t / 'go').touch()
        out = self.done(p)
        self.assertEqual((out[0], out[1].splitlines()[-1]), (0, 'PASS cut'))
        self.guard_ends()
        self.assertEqual((self.t / 'hoststate/f3/link.log').read_text(), 'down\nup\n')
        self.assertEqual((self.link(), self.guards()), ('UP', []), out)

    def test_two_cuts_at_once_and_a_late_one(self):
        """One takes the turn; a cut after the guard's end is refused; the link is up at the end."""
        self.armed()
        late = str(int(time.time()) + 600)
        cuts = [self.done(p) for p in [self.tool('cut', '--not-after', late, '--apply') for _ in range(4)]]
        self.assertEqual(sorted(rc for rc, _ in cuts), [0, 2, 2, 2], cuts)
        self.guard_ends()
        self.assertEqual(self.link(), 'UP')
        rc, out = self.done(self.tool('cut', '--not-after', late, '--apply'))
        self.assertEqual((rc, self.link(), (self.t / 'hoststate/f3/link.log').read_text()), (2, 'UP', 'down\nup\n'), out)

    def test_a_second_arm_beside_a_live_guard(self):
        """A call of arm that comes a second time, late: no second guard, and the first keeps its directory."""
        self.armed()
        first = self.guards()
        sha = subprocess.run(['sha256sum', str(HERE / 'canary-fail.sh')], capture_output=True, text=True, check=True).stdout.split()[0]
        rc, out = self.done(self.tool('arm', '--sha', sha, '--apply'))
        self.assertEqual((rc, self.guards()), (2, first), out)
        self.guard_ends()

    def test_the_guard_is_killed_after_the_cut_and_the_driver_too(self):
        """Nobody sets the link up then: it is down until cleanup, which does."""
        self.as_passed('F1')
        p = self.act('fail', 'F2', '--apply', kill='fail-cut 1 after')
        self.assertNotEqual(p.returncode, 0)
        self.no_guard()
        self.guard_ends()
        self.assertEqual(self.link(), 'DOWN')
        self.over('F2')
        self.assertEqual(self.link(), 'UP')

    def test_the_guard_is_killed_after_the_cut(self):
        """The driver sets the link up itself. That says nothing about the volume: no record (W4)."""
        self.as_passed('F1')
        self.played(("    if words[0] == 'cut' and p.returncode == 0:\n", "    if words[0] == 'cut' and p.returncode == 0:\n"
                    "        os.kill(int(open(rundir + '/failures/link/guard.pid').read()), 9)\n"))
        p = self.act('fail', 'F2', '--apply')
        self.assertEqual((p.returncode, 'fail-up' in p.changing, self.link()), (1, True, 'UP'), p.stdout)
        self.assertFalse(self.f3(OUT + '/F2.json').exists())
        self.over('F2')


class Cleanup(Rig):
    def test_a_call_that_still_runs_is_asked_for_before_the_unmount(self):
        """W8: a lost `mount` or `start` of this run still runs on Rocky. cleanup stops, unmounts and ends the namespace beside it, and only then looks;
        its last line says that nothing was changed."""
        self.as_passed('F1')
        (self.t / 'hoststate/rocky/ps').write_text('4190077 bash -s -- mount --run %s --mnt a --profile p2 --apply\n' % RUN)
        p = self.act('cleanup', '--apply')
        self.assertIn('still runs on rocky', p.stdout)
        self.assertEqual((p.returncode, p.changing), (1, []), p.stdout)
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT STOP cleanup: nothing was changed')
        (self.t / 'hoststate/rocky/ps').write_text('4190078 python3 -B /var/tmp/hfs-nfs7-%s/bin/canary-client.py paced --first --log x\n' % RUN)
        p = self.act('cleanup', '--apply')
        self.assertIn('load-stop', p.changing)  # the workload itself is no such call; still there after its stop, it is one
        self.assertIn('still runs on rocky', p.stdout)

    def test_an_unmount_that_hangs_ends_at_the_drivers_limit(self):
        """Never for ever, and nothing after it: the holder, the daemon and the run directory stay."""
        self.as_passed('F1')
        p = self.act('cleanup', '--apply', kill='c-umount 1 hang-before', CANARY_CALL_S='15')
        self.assertEqual((p.returncode, p.changing, self.model()['mounted'], self.model()['holder']), (4, ['load-stop', 'c-umount'], True, True), p.stdout)
        self.assertEqual(self.serving(), (True, True))
        self.assertTrue((self.t / 'rockyroot' / fs.RUNDIR / 'mnt-a').is_dir())
        self.ended()

    def test_a_mount_whose_holder_died_keeps_everything(self):
        """`client status` shows no holder and so no mount; pin-check does: nothing is removed."""
        self.as_passed('F1')
        self.played(("'\\nMOUNT /mnt-a' if m['mounted'] else ''", "''"),
                   ("    if m['mounted']:\n        sys.exit(print('REFUSED mounted') or 2)\n", "    if m['mounted']:\n        return print('no live holder')\n"))
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:21]), (3, 'RESULT PINNED cleanup'), p.stdout)
        self.assertTrue((self.t / 'rockyroot' / fs.RUNDIR / 'mnt-a').is_dir())
        self.assertEqual(self.serving(), (True, True))


if __name__ == '__main__':
    unittest.main()
