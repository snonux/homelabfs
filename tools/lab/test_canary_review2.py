"""The review's second look at task sk5, at 82a4f2ae: attacks on the cures.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_review2.py' -v

A test marked expectedFailure states what should hold and does not yet; its
letter is the finding's in REVIEW-sk5.md. The tests of RealMounts need root and
their own mount namespace; without them they are skipped.
"""
from pathlib import Path
from unittest import mock
import errno
import importlib.util
import os
import random
import signal
import subprocess
import sys
import time
import unittest

HERE = Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location('canary_review', HERE / 'test_canary_review.py')
first = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(first)
cc, Cut = first.cc, first.Cut
gap = unittest.expectedFailure


class Rig(first.Rig):
    def failed_check(self, *args):
        """A lifetime whose periodic check misses f-000002, which is back at the next look."""
        real, looks = cc.read_volume, []

        def read(run, a):
            ledger, files = real(run, a)
            looks.append(1)
            if len(looks) == 2:
                files.pop('f-000002')
            return ledger, files
        with mock.patch.object(cc, 'read_volume', read):
            return self.paced(4, '--check-every', '3', *args)


class TheLog(Rig):
    @gap
    def test_a_torn_failure_is_forgotten(self):
        """A: the log's disk is full just when the failure should be kept."""
        real = cc.Log.add

        def add(log, text):
            if text.startswith(('FAILED', 'STOP', 'ERR', 'RERR')):
                if text.startswith('FAILED'):
                    os.write(log.fd, b'FAILED the led')
                raise OSError(errno.ENOSPC, 'attack')
            real(log, text)
        with mock.patch.object(cc.Log, 'add', add):
            code, _ = self.failed_check()
        self.assertNotEqual(code, 0)
        self.paced(1)
        self.assertNotEqual(self.check()['verdict'], 'pass')

    @gap
    def test_a_damaged_line_between_rounds(self):
        """A: any line before a START may be damaged, also when no round was open, and it passes."""
        self.failed_check()  # its log ends in FAILED, STOP
        lines = self.log.read_text().splitlines(keepends=True)
        self.assertTrue(lines[-2].startswith('FAILED') and lines[-1].startswith('STOP'))
        self.log.write_text(''.join(lines[:-2]) + 'X' + lines[-2][1:] + cc.seal('START 1.000') + cc.seal('STOP 2.000'))
        self.assertNotEqual(self.check()['verdict'], 'pass')

    def test_the_log_of_another_run(self):
        other = self.top / 'other'
        other.mkdir()
        self.good(5)
        self.good(5, vol=other, log=self.top / 'other.log')
        self.log.write_bytes((self.top / 'other.log').read_bytes())
        self.assertEqual(self.check()['verdict'], 'fail')

    @gap
    def test_log_and_volume_of_another_run(self):
        """B: LOG.run says which run this is, and nobody asks it."""
        other = self.top / 'other'
        other.mkdir()
        self.good(5)
        self.good(2, vol=other, log=self.top / 'other.log')
        self.log.write_bytes((self.top / 'other.log').read_bytes())
        self.assertNotEqual(self.check(vol=other)['verdict'], 'pass')

    def test_an_earlier_copy_of_the_log(self):
        self.good(5)
        old = self.log.read_bytes()
        self.paced(1)
        self.log.write_bytes(old)
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_the_log_cut_at_every_byte(self):
        """Never a pass once a round's line is gone; a cut in the last STOP says nothing of the volume."""
        self.good(9)
        whole = self.log.read_text()
        end = whole.index('\n', whole.index('END 9 ')) + 1
        for at in range(end):
            self.log.write_text(whole[:at])
            self.assertNotEqual(self.check()['verdict'], 'pass', at)

    @gap
    def test_an_error_after_the_round_was_complete(self):
        """C: END is in the log, its fsync fails, and ERR follows: a failure for good, of the tool's own."""
        self.good(2)
        real, state = os.fsync, {}

        def fsync(fd):
            if self.log.read_text().splitlines()[-1].startswith('END 3') and not state:
                state['done'] = True
                raise OSError(errno.EIO, 'attack')
            return real(fd)
        with mock.patch.object(cc.os, 'fsync', fsync):
            self.paced(1)
        self.assertTrue(state)
        self.assertNotEqual(self.check()['verdict'], 'fail')

    @gap
    def test_a_name_that_is_no_text(self):
        """D: a damaged directory has a name that is not UTF-8. The failure must reach the log and the RESULT."""
        real = cc.one_round

        def one(run, a, log, st):
            ok = real(run, a, log, st)
            if st['n'] == 3:
                fd = os.open(os.fsencode(self.vol) + b'/\xff', os.O_CREAT | os.O_WRONLY)
                os.close(fd)
            return ok
        with mock.patch.object(cc, 'one_round', one):
            code, result = self.paced(4, '--check-every', '3')
        self.assertEqual((code, result['verdict']), (1, 'fail'))
        self.assertIn('FAILED', self.log.read_text())


class BehindACut(Rig):
    def test_every_damage_is_a_failure_now(self):
        """The random attack of the first look, with every cut before and after each step reached the volume,
        and also with damage to a file that a cut round meant to remove."""
        rng, told = random.Random(82), []
        for case in range(120):
            vol, log = self.top / ('v%d' % case), self.top / ('l%d' % case)
            vol.mkdir()
            n = rng.randint(2, 11)
            self.good(n, vol=vol, log=log)
            for _ in range(rng.randint(1, 3)):
                self.die(rng, vol, log)
                self.paced(rng.randint(1, 4), vol=vol, log=log)
            before = self.check(vol=vol, log=log)
            self.assertEqual(before['failures'], [], case)  # no wrong fail, whatever was cut
            rounds, _ = cc.parse_log(log.read_text(), first.SEED)
            present, _ = cc.expected_files(rounds)
            self.assertTrue(present)
            (vol / cc.name_of(rng.choice(sorted(present)))).unlink()
            told.append(self.check(vol=vol, log=log)['verdict'])
        self.assertEqual(set(told), {'fail'})

    def die(self, rng, vol, log):
        real, left = cc.base.Run.op, [rng.randint(1, 9)]
        before = rng.random() < 0.5

        def op(run, what, fn, *args, **kw):
            if what == 'open-ledger':
                run.in_round = True
            if not getattr(run, 'in_round', False):
                return real(run, what, fn, *args, **kw)
            left[0] -= 1
            if left[0] == 0:
                if not before:
                    real(run, what, fn, *args, **kw)
                raise Cut()
            return real(run, what, fn, *args, **kw)
        with mock.patch.object(cc.base.Run, 'op', op):
            try:
                self.paced(1, vol=vol, log=log)
            except Cut:
                pass


class TheLock(Rig):
    HOLD = ('import importlib.util, sys\n'
            's = importlib.util.spec_from_file_location("c", sys.argv[1]); c = importlib.util.module_from_spec(s); s.loader.exec_module(c)\n'
            'c.base.REQUIRE_MOUNT = None\n'
            'sys.exit(c.main(["paced", "--dir", sys.argv[2], "--log", sys.argv[3], "--interval", "60", "--rounds", "5"]))\n')

    def holder(self):
        p = subprocess.Popen([sys.executable, '-B', '-c', self.HOLD, str(HERE / 'canary-client.py'), str(self.vol), str(self.log)],
                             stdout=subprocess.DEVNULL)
        self.addCleanup(p.wait)
        self.addCleanup(p.kill)
        for _ in range(500):
            if self.log.exists() and 'END 1 ' in self.log.read_text():
                return p
            time.sleep(0.02)
        self.fail('fixture: no round')

    def test_a_killed_holder(self):
        """Refused while it lives, also stopped; free at once when it was killed."""
        p = self.holder()
        self.assertEqual(self.paced(1)[0], 2)
        p.send_signal(signal.SIGSTOP)
        self.assertEqual(self.paced(1)[0], 2)
        p.kill()
        p.wait()
        code, result = self.paced(1)
        self.assertEqual((code, result['verdict'], result['complete']), (0, 'pass', 2))

    @gap
    def test_the_same_log_by_another_name(self):
        """E: the lock belongs to the name as it was given, not to the log."""
        self.holder()
        alias = self.top / 'alias.log'
        alias.symlink_to(self.log)
        self.assertEqual(self.paced(1, log=alias)[0], 2)

    @gap
    def test_the_lock_file_was_removed(self):
        """E: somebody tidies up *.lock while the holder runs."""
        self.holder()
        Path(str(self.log) + '.lock').unlink()
        self.assertEqual(self.paced(1)[0], 2)

    @gap
    def test_a_log_that_is_a_link_to_the_nfs_mount(self):
        """E: the directory of the name is looked at, not where the file is."""
        (self.top / 'nfs').mkdir()
        self.log.symlink_to(self.top / 'nfs' / 'acks.log')
        a = mock.Mock(dir=str(self.vol), log=str(self.log), held=[])
        self.addCleanup(lambda: [os.close(fd) for fd in a.held])

        def mount_of(path):
            return ('nfs', cc.base.SOURCE + '/') if os.path.realpath(path).startswith(str(self.top / 'nfs')) else ('xfs', 'disk')
        with mock.patch.object(cc.base, 'REQUIRE_MOUNT', True), mock.patch.object(cc.base, 'mount_of', mount_of), \
                self.assertRaises(cc.base.Refused):
            cc.take_lock(a)


class BlindLook(Rig):
    def test_calls_go_to_the_held_directory(self):
        """If another volume had the same device and inode numbers, still_there could not see it. Then the
        held directory still gets every call, and the other volume none."""
        real = cc.one_round

        def one(run, a, log, st):
            if st['n'] == 3:
                self.vol.rename(self.top / 'held')
                self.vol.mkdir()
            return real(run, a, log, st)
        with mock.patch.object(cc, 'one_round', one), mock.patch.object(cc, 'same', lambda a, b: True):
            self.paced(4)
        self.assertEqual(os.listdir(self.vol), [])
        self.assertEqual(self.check(vol=self.top / 'held')['verdict'], 'pass')


def isolated():
    """A process in its own mount namespace, or None."""
    probe = subprocess.run(['unshare', '-m', 'true'], capture_output=True)
    return probe.returncode == 0


@unittest.skipUnless(os.geteuid() == 0 and isolated(), 'needs root and a mount namespace')
class RealMounts(Rig):
    """tmpfs with the lab's source name stands for the NFS mount: every tmpfs root has the same inode number."""

    SETUP = r'''
import importlib.util, io, json, os, subprocess, sys
top, tool = sys.argv[1], sys.argv[2]
s = importlib.util.spec_from_file_location("c", tool); c = importlib.util.module_from_spec(s); s.loader.exec_module(c)
def sh(*args): subprocess.run(args, check=True)
def mount(where, name="172.31.254.1:/"): sh("mount", "-t", "tmpfs", name, where)
sh("mount", "--make-rprivate", "/")
real_of = c.base.mount_of
def mount_of(path, *info):
    kind, source = real_of(path, *info)
    return ("nfs" if (source or "").startswith("172.31.254.1:") else kind), source
c.base.mount_of = mount_of
c.base.read_direct = c.base.slurp  # tmpfs may have no O_DIRECT
parent = top + "/p"; m = parent + "/m"; d = m + "/canary"
os.makedirs(m); mount(m); os.mkdir(d)
real_round = c.one_round
def at(n, what):
    def one(run, a, log, st):
        if st["n"] == n: what()
        return real_round(run, a, log, st)
    c.one_round = one
def go(workload, *more):
    out = io.StringIO()
    code = c.main([workload, "--dir", d, "--log", top + "/log", "--interval", "0", *more], out)
    return code, json.loads(out.getvalue().splitlines()[-1][7:])
def source(path):
    """Asked of the kernel: the mount that a descriptor of path is on."""
    fd = os.open(path, os.O_RDONLY)
    ident = [x.split()[1] for x in open("/proc/self/fdinfo/%d" % fd) if x.startswith("mnt_id:")][0]
    return [x.split(" - ")[1].split()[1] for x in open("/proc/self/mountinfo") if x.split()[0] == ident][0]
def show(**kw): print(json.dumps(kw))
'''

    def inside(self, script):
        p = subprocess.run(['unshare', '-m', sys.executable, '-B', '-c', self.SETUP + script, str(self.top), str(HERE / 'canary-client.py')],
                           capture_output=True, text=True)
        self.assertEqual(p.returncode, 0, p.stderr)
        return first.json.loads(p.stdout.splitlines()[-1])

    def test_lazy_unmount(self):
        r = self.inside('''
at(3, lambda: (sh("umount", "-l", m), os.mkdir(d)))
code, v = go("paced", "--rounds", "5")
show(code=code, v=v, local=os.listdir(d))
''')
        self.assertEqual((r['code'], r['v']['verdict'], r['v']['complete'] if 'complete' in r['v'] else 2, r['local']), (3, 'unknown', 2, []))

    def test_lazy_unmount_and_another_volume(self):
        r = self.inside('''
before = os.stat(m)
def swap():
    sh("umount", "-l", m); mount(m); os.mkdir(d)
at(3, swap)
code, v = go("paced", "--rounds", "5")
now = os.stat(m)
show(code=code, v=v, there=os.listdir(d), inode=before.st_ino == now.st_ino, device=before.st_dev == now.st_dev, check=go("check"))
''')
        self.assertTrue(r['inode'])  # the same root inode: only the device tells them apart
        self.assertFalse(r['device'])
        self.assertEqual((r['code'], r['v']['verdict'], r['there'], r['check'][1]['verdict']), (3, 'unknown', [], 'fail'))

    def test_the_same_volume_mounted_again(self):
        """Lazily unmounted and mounted again: the same volume, so going on is right."""
        r = self.inside('''
os.mkdir(top + "/keep"); sh("mount", "--bind", m, top + "/keep")
def again():
    sh("umount", "-l", m); sh("mount", "--bind", top + "/keep", m)
at(3, again)
show(r=go("paced", "--rounds", "5"), check=go("check"))
''')
        self.assertEqual((r['r'][1]['verdict'], r['r'][1]['complete'], r['check'][1]['verdict']), ('pass', 5, 'pass'))

    def test_mounted_over(self):
        r = self.inside('''
def over(): mount(m, "other"); os.mkdir(d)
at(3, over)
code, v = go("paced", "--rounds", "5")
show(code=code, v=v, there=os.listdir(d))
''')
        self.assertEqual((r['code'], r['v']['verdict'], r['there']), (3, 'unknown', []))

    @gap
    def test_a_mount_over_the_parent(self):
        """F: the longest mount point is hidden below another mount, and mount_of still names it."""
        r = self.inside('''
mount(parent, "other"); os.makedirs(d)
code, v = go("paced", "--rounds", "2")
show(code=code, v=v, there=sorted(os.listdir(d)), really=source(d))
''')
        self.assertEqual(r['really'], 'other')
        self.assertEqual((r['code'], r['there']), (2, []))

    @gap
    def test_a_mount_moved_over_the_point(self):
        """F: the mount on top is the older one, so it does not come last in mountinfo."""
        r = self.inside('''
sh("umount", m)
os.mkdir(top + "/old"); mount(top + "/old", "other"); mount(m)
sh("mount", "--move", top + "/old", m); os.mkdir(d)
code, v = go("paced", "--rounds", "2")
show(code=code, v=v, there=sorted(os.listdir(d)), really=source(d))
''')
        self.assertEqual(r['really'], 'other')
        self.assertEqual((r['code'], r['there']), (2, []))


if __name__ == '__main__':
    unittest.main()
