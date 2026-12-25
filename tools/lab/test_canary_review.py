"""Attacks of the independent review of task sk5 (CN4) on canary-client.py and
canary_smoke.py. No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_review.py' -v

The numbers N1 to N8 are the findings' in REVIEW-sk5.md of the branch
sk5-review-1. 18 of these tests were marked as expected failures until the
findings were cured (conditions C1 to C5 and the notes on the pace and the smoke).
"""
from pathlib import Path
from unittest import mock
import errno
import importlib.util
import io
import json
import os
import random
import shutil
import signal
import sys
import tempfile
import time
import unittest

HERE = Path(__file__).resolve().parent


def load(name, file):
    spec = importlib.util.spec_from_file_location(name, HERE / file)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


cc = load('canary_client_review', 'canary-client.py')
smoke = load('canary_smoke_review', 'canary_smoke.py')
SEED = 'hfs-canary-1'


class Cut(BaseException):
    """The process dies here."""


class Rig(unittest.TestCase):
    def setUp(self):
        self.top = Path(tempfile.mkdtemp(prefix='canary-review-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.top, True)
        self.vol, self.log = self.top / 'volume', self.top / 'acks.log'
        self.vol.mkdir()
        p = mock.patch.object(cc.base, 'REQUIRE_MOUNT', None)
        p.start()
        self.addCleanup(p.stop)
        self.addCleanup(signal.signal, signal.SIGTERM, signal.getsignal(signal.SIGTERM))

    def call(self, workload, *args, vol=None, log=None):
        out = io.StringIO()
        code = cc.main([workload, '--dir', str(vol or self.vol), '--log', str(log or self.log), '--interval', '0', *args], out)
        return code, json.loads(out.getvalue().splitlines()[-1][len('RESULT '):])

    def paced(self, rounds, *args, **kw):
        return self.call('paced', '--rounds', str(rounds), *args, **kw)

    def check(self, **kw):
        return self.call('check', **kw)[1]

    def good(self, rounds, **kw):
        code, result = self.paced(rounds, **kw)
        self.assertEqual((code, result['verdict']), (0, 'pass'), result)

    def cut_after(self, text, rounds=1):
        """A lifetime that dies when the outside log has got the line that begins with text."""
        real = cc.Log.add

        def add(log, line):
            real(log, line)
            if line.startswith(text):
                raise Cut()
        with mock.patch.object(cc.Log, 'add', add), self.assertRaises(Cut):
            self.paced(rounds)

    def damage(self, n):
        path = self.vol / cc.name_of(n)
        path.write_bytes(b'\0' + path.read_bytes()[1:])


class BehindACut(Rig):
    """N1: the log itself proves more than the check takes from it."""

    def test_the_file_a_cut_round_never_got_to_remove(self):
        """Round 9 dies before its first call. f-000001 was acknowledged, and nobody removed it."""
        self.good(8)
        self.cut_after('INTENT 9')
        (self.vol / 'f-000001').unlink()
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_the_same_after_a_resume(self):
        """The next lifetime never removes that file, and its loss stays open to the end."""
        self.good(8)
        self.cut_after('INTENT 9')
        self.paced(3)
        self.assertTrue((self.vol / 'f-000001').exists())
        (self.vol / 'f-000001').unlink()
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_a_cut_file_that_was_read_back_later(self):
        """Round 4's rename was not acknowledged, but READ lines say that f-000004 was there."""
        self.good(3)
        self.cut_after('ACK 4 ledger')
        (self.vol / 'f-000004').write_bytes(cc.content(SEED, 4))
        for _ in range(7):
            self.paced(1)
            if any((cc.unseal(line) or '').startswith('READ ') and cc.unseal(line).endswith(' 4') for line in self.log.read_text().splitlines()):
                break
        else:
            self.fail('fixture: never read back')
        (self.vol / 'f-000004').unlink()
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_a_changed_file_behind_a_cut_is_seen(self):
        self.good(8)
        self.cut_after('INTENT 9')
        self.damage(1)
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_no_random_damage_ever_passes(self):
        """Lifetimes with cuts at random places, then one damage to something acknowledged. The
        verdict is never pass; without a cut it is always fail."""
        rng, masked = random.Random(5), 0
        steps = ('INTENT %d', 'ACK %d ledger', 'ACK %d file', 'ACK %d remove', 'READ %d', 'END %d')
        for case in range(150):
            shutil.rmtree(self.vol)
            self.vol.mkdir()
            self.log.unlink(missing_ok=True)
            Path(str(self.log) + '.run').unlink(missing_ok=True)  # a new run, not one that lost its log
            n = rng.randint(2, 10)
            self.good(n)
            cuts = rng.randint(0, 2)
            for _ in range(cuts):
                n += 1
                self.cut_after(rng.choice(steps[:3] if n <= cc.KEEP else steps) % n)
                more = rng.randint(0, 4)
                if more:
                    self.paced(more)
                    n += more
            rounds, bad = cc.parse_log(self.log.read_text(), SEED)
            self.assertEqual(bad, [])
            acked = [r['n'] for r in rounds if 'ledger' in r['acks']]
            gone = {int(r['remove']) for r in rounds if 'remove' in r['acks']}
            files = [r['n'] for r in rounds if 'file' in r['acks'] and r['n'] not in gone and (self.vol / cc.name_of(r['n'])).exists()]
            kind, ledger = rng.choice(('lose', 'change', 'swap', 'double', 'file-lost', 'file-changed', 'file-swapped')), self.vol / 'ledger'
            lines = ledger.read_bytes().splitlines(keepends=True)
            at = [i for i, line in enumerate(lines) if int(line.split()[0]) in acked]
            i, j = rng.choice(at), rng.choice(at)
            if kind == 'lose':
                del lines[i]
            elif kind == 'change':
                where = rng.randrange(len(lines[i]) - 1)
                lines[i] = lines[i][:where] + bytes([lines[i][where] ^ 1]) + lines[i][where + 1:]
            elif kind == 'swap':
                if i == j:
                    continue
                lines[i], lines[j] = lines[j], lines[i]
            elif kind == 'double':
                lines.insert(j + 1, lines[i])
            elif kind == 'file-lost':
                (self.vol / cc.name_of(rng.choice(files))).unlink()
            elif kind == 'file-changed':
                self.damage(rng.choice(files))
            else:
                a, b = (self.vol / cc.name_of(x) for x in rng.sample(files, 2))
                a.rename(self.top / 'x')
                b.rename(a)
                (self.top / 'x').rename(b)
            ledger.write_bytes(b''.join(lines))
            verdict = self.check()['verdict']
            with self.subTest(case=case, kind=kind, cuts=cuts):
                self.assertNotEqual(verdict, 'pass')
                if not cuts or kind != 'file-lost':
                    self.assertEqual(verdict, 'fail')
            masked += verdict != 'fail'
        sys.stderr.write('\n%d of 150 damages were told as unknown only\n' % masked)


class Forgotten(Rig):
    """N2, N3: what was seen once and is not in the log."""

    def test_a_failed_check_stays_failed(self):
        """An acknowledged file is missing at the periodic check and back a moment later."""
        real, looks = cc.read_volume, []

        def read(run, a):
            ledger, files = real(run, a)
            looks.append(1)
            if len(looks) == 2:  # the first is the look at the start
                files.pop('f-000002')
            return ledger, files
        with mock.patch.object(cc, 'read_volume', read):
            code, _ = self.paced(4, '--check-every', '3')
        self.assertEqual(code, 1)
        self.assertNotEqual(self.check()['verdict'], 'pass')

    def test_a_new_start_where_a_run_should_go_on(self):
        """The host lost the log, and the volume came back empty: nothing says that 5 rounds are gone."""
        self.good(5)
        self.log.unlink()
        shutil.rmtree(self.vol)
        self.vol.mkdir()
        self.assertNotEqual(self.paced(1)[1]['verdict'], 'pass')

    def test_nothing_written_is_no_pass(self):
        self.paced(3, '--max-seconds', '0')
        self.assertNotEqual(self.check()['verdict'], 'pass')


class AnotherVolume(Rig):
    def test_the_volume_of_another_run(self):
        """N2: two runs with the seed that is the default. Their entries are the same, byte for byte."""
        other = self.top / 'other'
        other.mkdir()
        self.good(9)
        self.good(9, vol=other, log=self.top / 'other.log')
        self.assertNotEqual(self.check(vol=other)['verdict'], 'pass')

    def test_the_volume_of_a_run_with_its_own_seed(self):
        other = self.top / 'other'
        other.mkdir()
        self.good(9)
        code, _ = self.paced(9, '--seed', 'run-2', vol=other, log=self.top / 'other.log')
        self.assertEqual((code, self.check(vol=other)['verdict']), (0, 'fail'))

    def test_an_older_state_of_the_volume(self):
        self.good(5)
        shutil.copytree(self.vol, self.top / 'old')
        self.paced(1)
        self.assertEqual(self.check(vol=self.top / 'old')['verdict'], 'fail')

    def test_the_directory_is_gone(self):
        """N4: everything acknowledged is lost. The mount is there and answers ENOENT."""
        self.good(5)
        shutil.rmtree(self.vol)
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_the_mount_goes_away_in_a_lifetime(self):
        """N5: the mount is looked at once, at the start; under the mount point is a local directory."""
        real = cc.one_round

        def one(run, a, log, st):
            if st['n'] == 3:
                self.vol.rename(self.top / 'unmounted')
                self.vol.mkdir()  # what was under it
            return real(run, a, log, st)
        with mock.patch.object(cc, 'one_round', one):
            self.paced(3)
        self.assertEqual(os.listdir(self.vol), [])

    def test_another_mount_over_the_mount_point(self):
        """N5: of two mounts on one point the first is taken, and the calls go to the second."""
        info = self.top / 'mountinfo'
        line = '%d 1 0:1 / %s rw - %s %s rw\n'
        info.write_text(line % (2, self.vol, 'nfs', cc.base.SOURCE + '/') + line % (3, self.vol, 'tmpfs', 'none'))
        self.assertEqual(cc.base.mount_of(str(self.vol), str(info))[0], 'tmpfs')

    def test_a_ledger_that_is_a_link(self):
        """N5: a name on the volume sends the append to a file outside it."""
        outside = self.top / 'outside'
        (self.vol / 'ledger').symlink_to(outside)
        self.paced(1)
        self.assertFalse(outside.exists())


class FalseAlarms(Rig):
    """N6: fail means "no second try on this volume", so it must not come from the tool itself."""

    def test_a_torn_last_line_of_the_log(self):
        self.good(3)
        self.cut_after('ACK 4 ledger')
        self.log.write_text(self.log.read_text()[:-6])
        self.assertEqual(self.check()['verdict'], 'unknown')
        self.assertEqual(self.paced(1)[1]['verdict'], 'unknown')

    def test_an_error_while_only_reading(self):
        self.good(3)
        flag = self.top / 'read-only'
        flag.touch()
        with mock.patch.object(cc.base, 'read_direct', self.failing_after(5)):  # 1 ledger, 3 files, then the round
            code, result = self.paced(1, '--read-only-flag', str(flag))
        self.assertEqual((code, result['error']), (3, 'EIO'))
        self.assertNotEqual(self.check()['verdict'], 'fail')

    @staticmethod
    def failing_after(nth):
        real, seen = cc.base.read_direct, []

        def read(path):
            seen.append(path)
            if len(seen) == nth:
                raise OSError(errno.EIO, 'attack')
            return real(path)
        return read

    def test_a_check_beside_the_workload(self):
        """The check reads the volume first and the log after it; a round in between is a loss to it."""
        self.good(3)
        real, once = cc.read_volume, []

        def read(run, a):
            seen = real(run, a)
            if not once:
                once.append(1)
                self.paced(1)
            return seen
        with mock.patch.object(cc, 'read_volume', read):
            self.assertNotEqual(self.check()['verdict'], 'fail')

    def test_a_second_workload_is_refused(self):
        """Another start with the same log, between two rounds of the first one."""
        real, codes = cc.one_round, []

        def one(run, a, log, st):
            ok = real(run, a, log, st)
            if st['n'] == 2 and not codes:
                codes.append(None)
                codes[0] = self.paced(1)[0]
            return ok
        with mock.patch.object(cc, 'one_round', one):
            _, result = self.paced(4)
        # Before the lock the second one ruined the first one's log, so the first never passed. Now it is not touched.
        self.assertEqual((result['verdict'], result['complete']), ('pass', 4))
        self.assertEqual((codes[0], self.check()['verdict']), (2, 'pass'))


class Clock(Rig):
    def test_wall_clock_jumps(self):
        """The date goes back and forth by years: nothing of the verdict or the pace hangs on it."""
        rng = random.Random(1)
        with mock.patch.object(cc.time, 'time', lambda: rng.uniform(-1e9, 1e10)):
            self.good(5)
        self.assertEqual(self.check()['verdict'], 'pass')

    def test_no_burst_after_a_long_wait(self):
        """N7: one operation that waits for an hour, then twelve rounds without a pause."""
        now, starts, real = [0.0], [], cc.one_round

        def one(run, a, log, st):
            starts.append(now[0])
            if st['n'] == 2:
                now[0] += 3600
            return real(run, a, log, st)

        def sleep(seconds):
            now[0] += seconds
        clock = mock.Mock(wraps=time, monotonic=lambda: now[0], sleep=sleep)
        with mock.patch.object(cc, 'time', clock), mock.patch.object(cc, 'one_round', one):
            self.paced(16, '--interval', '300')
        self.assertGreaterEqual(min(b - a for a, b in zip(starts, starts[1:])), 299)

    def test_read_only_rounds_read_another_file_each(self):
        """N7: "another one each round" does not hold while the workload only reads."""
        self.good(8)
        flag = self.top / 'read-only'
        flag.touch()
        self.paced(5, '--read-only-flag', str(flag))
        lines = [cc.unseal(line).split() for line in self.log.read_text().splitlines()]
        self.assertGreater(len({f[2] for f in lines if f[0] == 'READONLY'}), 1)


class Smoke(unittest.TestCase):
    def outputs(self):
        out = {}
        for e in smoke.entries():
            r = {'workload': e['workload'], 'ok': True, 'sha256': 'a' * 64}
            if e['name'] == 'verify-mmap':
                r['sha256'] = smoke.mmap_sha()
            out[e['name']] = 'RESULT %s\n' % json.dumps(r)
        return out

    def test_every_cut_of_every_output_is_no_pass(self):
        whole = self.outputs()
        self.assertEqual(smoke.evaluate(whole, 0, 10)['verdict'], 'pass')
        for name, text in whole.items():
            for at in range(len(text)):
                self.assertNotEqual(smoke.evaluate(dict(whole, **{name: text[:at]}), 0, 10)['verdict'], 'pass', (name, at))
            self.assertNotEqual(smoke.evaluate(dict(whole, **{name: text + text}), 0, 10)['verdict'], 'pass')

    def test_a_workload_over_its_time(self):
        """N8: the list has a limit for each, the verdict does not know how long it took."""
        out = self.outputs()
        out['locks'] = 'PROGRESS locks 1 flock-take ok 3600000.0\n' + out['locks']
        self.assertNotEqual(smoke.evaluate(out, 0, 10)['verdict'], 'pass')


if __name__ == '__main__':
    unittest.main()
