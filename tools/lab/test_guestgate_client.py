"""Tests of guestgate-client.py (task tb5): the real workloads, and the ones of
nfs7-client.py that the gate uses, run on a local directory; the evaluator then
judges what they wrote. So the evaluator reads what the clients really print,
not what a fixture imagines. No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_guestgate_client.py' -v
"""
from pathlib import Path
import errno
import importlib.util
import io
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402

spec = importlib.util.spec_from_file_location('guestgate_client', HERE / 'guestgate-client.py')
gc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gc)


class Local(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp(prefix='guestgate-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.dir, True)
        self.root = self.dir / 'evidence'
        self.vol = self.dir / 'volume'
        self.vol.mkdir()
        fx.plan(self.root)
        p = mock.patch.object(gc.base, 'REQUIRE_MOUNT', None)
        p.start()
        self.addCleanup(p.stop)

    def run_gate(self, name, *args):
        out = io.StringIO()
        return gc.main([name, '--dir', str(self.vol), *args], out), out.getvalue()

    def run_nfs7(self, name, *args):
        out = io.StringIO()
        return gc.base.main([name, '--dir', str(self.vol), *args], out), out.getvalue()

    def judged(self, gate, case, **files):
        """A good attempt with these real logs in place of the fixtures."""
        d = fx.attempt(self.root, gate, case, 1)
        for name, text in files.items():
            (d / (name + '.out')).write_text(text)
            times = [(float(b), float(e)) for b, e in re.findall(r'^AT \d+ (\S+) (\S+)$', text, re.M)]
            if times and ev.PLANNED.get((gate, case)):
                # The planned action in the middle of the real log, or after it.
                first, last = (times[-1][1], times[-1][1] + 0.001) if gate == 'G10' else (times[len(times) // 2 - 1][1], times[len(times) // 2][0])
                frame = json.loads((d / 'attempt.json').read_text())
                frame['planned'].update({'from': first, 'to': last})
                (d / 'attempt.json').write_text(json.dumps(frame))
        fx.seal(d)
        return ev.judge(self.root, gate, d.name, fx.VALUES, fx.RUN)

    def assertPass(self, a):
        self.assertEqual(a.verdict(), ev.PASS, a.as_dict())


class Acks(Local):
    def test_written_and_read_back(self):
        rc, acks = self.run_gate('acks', '--count', '20')
        rc2, have = self.run_gate('acks-check')
        self.assertEqual((rc, rc2), (0, 0), acks + have)
        for case in ('open', 'clean'):
            shutil.rmtree(self.root / 'G8', True)
            self.assertPass(self.judged('G8', case, acks=acks, check=have))
        self.assertPass(self.judged('G3', 'kill', acks=acks, check=have))

    def test_a_lost_record_is_seen(self):
        _, acks = self.run_gate('acks', '--count', '6')
        with open(self.vol / 'acks-sync.bin', 'r+b') as f:
            f.write(b'\0' * gc.RECORD)
        _, have = self.run_gate('acks-check')
        a = self.judged('G3', 'kill', acks=acks, check=have)
        self.assertEqual(a.verdict(), ev.FAIL)

    def test_attempts_on_one_volume_stay_apart(self):
        for tag in ('-01', '-02'):
            _, acks = self.run_gate('acks', '--count', '4', '--tag', tag)
            _, have = self.run_gate('acks-check', '--tag', tag)
            self.assertPass(self.judged('G8', 'open', acks=acks, check=have))
            shutil.rmtree(self.root / 'G8')

    def dying(self, after):
        """os calls of the volume fail with EIO after `after` record writes."""
        real, seen = {n: getattr(os, n) for n in ('pwrite', 'open', 'listdir')}, [0]

        def call(name):
            def fn(*a, **k):
                if name == 'pwrite':
                    seen[0] += 1
                if seen[0] > after:
                    raise OSError(errno.EIO, 'gone')
                return real[name](*a, **k)
            return fn
        return mock.patch.multiple(gc.os, **{n: call(n) for n in real})

    def test_g10_the_writer_and_the_probes_on_a_dead_mount(self):
        with self.dying(8), mock.patch.object(gc.time, 'sleep', lambda s: None):
            rc, acks = self.run_gate('acks', '--count', '400', '--until-error')
        self.assertEqual(rc, 0, acks)
        _, have = self.run_gate('acks-check')
        self.assertPass(self.judged('G10', 'revoked', acks=acks, check=have))

    def test_a_wal_database_maps_a_file_of_the_mount(self):
        """Batch review 8, B1: so a page that the server does not give is a SIGBUS, and
        what the driver then sees of the workload is status 135."""
        import sqlite3
        db = sqlite3.connect(str(self.dir / 'wal.db'))
        self.addCleanup(db.close)
        db.execute('PRAGMA journal_mode=WAL')
        db.execute('CREATE TABLE t (i INTEGER)')
        self.assertIn(str(self.dir / 'wal.db-shm'), Path('/proc/self/maps').read_text())
        child = 'import os, signal; signal.signal(signal.SIGBUS, signal.SIG_DFL); os.kill(os.getpid(), signal.SIGBUS)'
        p = subprocess.run(['bash', '-c', 'set -o pipefail; "$0" -c "$1" | tee /dev/null', sys.executable, child], stderr=subprocess.DEVNULL)
        self.assertEqual(p.returncode, ev.SIGBUS_STATUS)

    def test_g9_the_guests_own_disk_is_full(self):
        """The copy for the direct check is on the guest's /var/tmp: its ENOSPC is not
        the server's, and the database is still checked in place."""
        self.run_gate('sqlite-paced')
        full = OSError(errno.ENOSPC, 'No space left on device')
        for target in ('tempfile.TemporaryDirectory', 'Path.write_bytes'):
            with self.subTest(target), mock.patch.object(gc.tempfile if 'temp' in target else gc.Path, target.split('.')[1], side_effect=full):
                rc, out = self.run_gate('sqlite-check')
                r = json.loads(out.splitlines()[-1][7:])
                self.assertEqual((rc, r['local'], r['direct_integrity'], r['integrity'], r['rows']), (1, 'ENOSPC', None, 'ok', 500), out)
        with mock.patch.object(gc.base, 'read_direct', side_effect=full):  # the server's own
            r = json.loads(self.run_gate('sqlite-check')[1].splitlines()[-1][7:])
            self.assertEqual((r.get('error'), r.get('local')), ('ENOSPC', None))

    def test_g10_a_mount_that_still_works_after_the_error_fails(self):
        real, n = os.pwrite, [0]

        def once(*a):
            n[0] += 1
            if n[0] == 5:
                raise OSError(errno.EIO, 'once')
            return real(*a)
        (self.vol / 'BELOW-MARKER').write_text('x')
        with mock.patch.object(gc.os, 'pwrite', once), mock.patch.object(gc.time, 'sleep', lambda s: None):
            _, acks = self.run_gate('acks', '--count', '400', '--until-error')
        _, have = self.run_gate('acks-check')
        a = self.judged('G10', 'revoked', acks=acks, check=have)
        self.assertEqual(a.verdict(), ev.FAIL)
        self.assertRegex(' '.join(a.fails), 'worked 3 times.*files of the probes')

    def test_an_error_ends_a_normal_writer_as_failed(self):
        with self.dying(4):
            rc, acks = self.run_gate('acks', '--count', '20')
        self.assertEqual(rc, 1)
        _, have = self.run_gate('acks-check')
        self.assertEqual(self.judged('G3', 'kill', acks=acks, check=have).verdict(), ev.FAIL)


class NamesAndFill(Local):
    def test_names(self):
        rc, names = self.run_gate('names')
        rc2, fresh = self.run_gate('names-check')
        self.assertEqual((rc, rc2), (0, 0), names[-600:] + fresh)
        self.assertPass(self.judged('G4', 'names', names=names, fresh=fresh))

    def test_a_short_listing(self):
        _, names = self.run_gate('names')
        real = os.listdir
        with mock.patch.object(gc.os, 'listdir', lambda p: real(p)[:-1]):
            rc, fresh = self.run_gate('names-check')
        self.assertEqual(rc, 1)
        a = self.judged('G4', 'names', names=names, fresh=fresh)
        self.assertRegex(' '.join(a.fails), '1 of 1300 names missing')

    def test_a_volume_that_breaks(self):
        """Any error but ENOSPC, although all that was made is there."""
        real = gc.fill_one
        for kind in ('objects', 'payload', 'journal'):
            with self.subTest(kind=kind):
                def one(a, k, n):
                    if n == 5:
                        raise OSError(errno.EIO, 'broken')
                    real(a, k, n)
                shutil.rmtree(self.vol)
                self.vol.mkdir()
                with mock.patch.object(gc, 'fill_one', one):
                    rc, fill = self.run_gate('fill', '--kind', kind)
                self.assertEqual(rc, 1, fill)
                shutil.rmtree(self.root / 'G4', True)
                a = self.judged('G4', kind, fill=fill, check='')
                self.assertRegex(' '.join(a.fails), 'fill ended with EIO')

    def full(self, kind, limit):
        real, made = gc.fill_one, [0]

        def one(a, k, n):
            if made[0] == limit:
                raise OSError(errno.ENOSPC, 'full')
            made[0] += 1
            real(a, k, n)
        with mock.patch.object(gc, 'fill_one', one):
            return self.run_gate('fill', '--kind', kind)

    def test_exhausted_budgets(self):
        for kind, limit in (('objects', 2867), ('payload', 64), ('journal', 52)):
            with self.subTest(kind=kind):
                shutil.rmtree(self.vol)
                self.vol.mkdir()
                rc, fill = self.full(kind, limit)
                self.assertEqual(rc, 0, fill[-300:])
                rc, check = self.run_gate('fill-check', '--kind', kind, '--made', str(limit))
                self.assertEqual(rc, 0, check[-300:])
                self.assertPass(self.judged('G4', kind, fill=fill, check=check))

    def test_a_full_volume_that_refuses_the_remove(self):
        def refuse(*a):
            raise OSError(errno.ENOSPC, 'full')
        for kind in ('payload', 'journal'):
            with self.subTest(kind=kind):
                shutil.rmtree(self.vol)
                self.vol.mkdir()
                with mock.patch.object(gc.os, 'unlink', refuse):
                    rc, fill = self.full(kind, 3)
                self.assertEqual(rc, 1, fill)
                self.assertIn('"remove_ok": false', fill)

    def test_a_removed_file_that_is_back(self):
        for kind, name in (('payload', 'fill-00001'), ('journal', 'fill-gone')):
            with self.subTest(kind=kind):
                shutil.rmtree(self.vol)
                self.vol.mkdir()
                self.full(kind, 3)
                self.assertFalse((self.vol / name).exists())
                (self.vol / name).write_text('')
                rc, check = self.run_gate('fill-check', '--kind', kind, '--made', '3')
                self.assertEqual(rc, 1, check)
                self.assertIn('"gone_ok": false', check)

    def test_a_budget_that_never_ends_tested_nothing(self):
        with mock.patch.dict(gc.FILL_MAX, journal=3):
            _, fill = self.run_gate('fill', '--kind', 'journal')
        _, check = self.run_gate('fill-check', '--kind', 'journal', '--made', '3')
        self.assertEqual(self.judged('G4', 'journal', fill=fill, check=check).verdict(), ev.INCONCLUSIVE)

    def test_lost_and_changed_files(self):
        _, fill = self.full('payload', 64)
        os.unlink(self.vol / 'fill-00005')
        with open(self.vol / 'fill-00006', 'r+b') as f:
            f.write(b'other')
        rc, check = self.run_gate('fill-check', '--kind', 'payload', '--made', '64')
        self.assertEqual(rc, 1)
        a = self.judged('G4', 'payload', fill=fill, check=check)
        self.assertEqual(a.verdict(), ev.FAIL)


class Locks(Local):
    def test_the_first_process_cannot_unlock(self):
        """It is a fork: its error is a second RESULT in the same log. (If it cannot
        lock, the second one waits for it until the watchdog acts: a FAIL.)"""
        code = ('import importlib.util, os, sys\n'
                's = importlib.util.spec_from_file_location("c", sys.argv[1]); c = importlib.util.module_from_spec(s); s.loader.exec_module(c)\n'
                'c.REQUIRE_MOUNT, me, real = None, os.getpid(), c.fcntl.flock\n'
                'def flock(fd, how):\n'
                '    if how == c.fcntl.LOCK_UN and os.getpid() != me: raise OSError(5, "broken")\n'
                '    return real(fd, how)\n'
                'c.fcntl.flock = flock\n'
                'sys.exit(c.main(["locks", "--dir", sys.argv[2]]))\n')
        p = subprocess.run([sys.executable, '-B', '-c', code, str(HERE / 'nfs7-client.py'), str(self.vol)], text=True, capture_output=True, timeout=60)
        self.assertEqual(p.stdout.count('RESULT'), 2, p.stdout + p.stderr)
        a = self.judged('G6', 'locks', locks=p.stdout)
        self.assertRegex(' '.join(a.fails), 'locks failed: EIO')


class Sqlite(Local):
    def test_paced_then_checked(self):
        rc, wrote = self.run_gate('sqlite-paced')
        rc2, check = self.run_gate('sqlite-check')
        self.assertEqual((rc, rc2), (0, 0), wrote[-300:] + check)
        self.assertPass(self.judged('G9', 'between', sqlite=wrote, check=check, fresh=check))
        self.assertPass(self.judged('G9', 'during', sqlite=wrote, check=check, fresh=check))  # with the times

    def test_the_pause_is_between_transactions(self):
        with mock.patch.object(gc.time, 'sleep') as sleep:
            self.run_gate('sqlite-paced', '--interval', '0.4')
        self.assertEqual([c.args for c in sleep.call_args_list], [(0.4,)] * 50)

    def test_the_servers_bytes_decide_not_the_cache(self):
        """The page cache would still show 500 rows: read_direct is what the
        server has."""
        self.run_gate('sqlite-paced')
        good = (self.vol / 'wal.db').read_bytes()
        with mock.patch.object(gc.base, 'read_direct', lambda p: good[:4096] + bytes(len(good) - 4096)):
            rc, check = self.run_gate('sqlite-check')
        self.assertEqual(rc, 1)
        self.assertEqual(self.judged('G9', 'between', check=check).verdict(), ev.FAIL)

    def test_a_failed_transaction_is_a_failure_not_a_gap(self):
        real, n = gc.base.sqlite_tx, [0]

        def tx(db, i):
            n[0] += 1
            if n[0] == 9:
                raise gc.sqlite3.OperationalError('disk I/O error')
            real(db, i)
        with mock.patch.object(gc.base, 'sqlite_tx', tx):
            rc, wrote = self.run_gate('sqlite-paced')
        self.assertEqual(rc, 1)
        a = self.judged('G9', 'during', sqlite=wrote)
        self.assertRegex(' '.join(a.fails), 'disk I/O error')


class Owners(unittest.TestCase):
    def test_the_two_programs_have_one_rule(self):
        self.assertEqual({k: (v['uid'], v['gid'], v['mode']) for k, v in gc.OWNERS.items()}, ev.OWNERS)


@unittest.skipUnless(os.geteuid() == 0, 'needs root: other users are made with setuid')
class Ids(Local):
    def setUp(self):
        super().setUp()
        # As on Rocky: the run directory is closed, the volume's root is open.
        self.vol.chmod(0o755)

    def parents_group(self):
        """Linux gives a new object its creator's gid unless the parent has
        setgid. The service always gives the parent's: done here afterwards."""
        real = gc.create_as

        def create(at, name, *args):
            answer = real(at, name, *args)
            if answer == 'ok':
                os.chown(name, -1, os.stat(os.path.dirname(name), dir_fd=at).st_gid, dir_fd=at)
            return answer
        return mock.patch.object(gc, 'create_as', create)

    def test_ids(self):
        with self.parents_group():
            rc, ids = self.run_gate('ids')
        self.assertEqual(rc, 0, ids)
        self.assertPass(self.judged('G2', 'ids', ids=ids))

    def test_the_creators_group_is_wrong_without_setgid(self):
        """The rule of this local Linux directory, which is not the service's."""
        rc, ids = self.run_gate('ids')
        self.assertEqual(rc, 1)
        a = self.judged('G2', 'ids', ids=ids)
        text = ' '.join(a.fails)
        self.assertIn('created-owner: is 20001:30001 0644, not 20001:0 0644', text)
        self.assertIn('created-group: is 20001:30001 0644, not 20001:30002 0644', text)
        self.assertNotIn('created-setgid', text)

    def test_a_server_that_checks_nothing(self):
        with mock.patch.object(gc, 'as_user', lambda uid, gid, groups, fn: gc.outcome(fn)):
            rc, ids = self.run_gate('ids')
        self.assertEqual(rc, 1)
        a = self.judged('G2', 'ids', ids=ids)
        self.assertRegex(' '.join(a.fails), 'other-read-denied.*sticky-unlink-denied')


class Existing(Local):
    """The workloads of nfs7-client.py, unchanged, against the same rules."""

    def test_basic_and_locks(self):
        total = os.statvfs(self.vol)
        rc, basic = self.run_nfs7('basic', '--total', str(total.f_blocks * total.f_frsize))
        self.assertEqual(rc, 0, basic)
        a = self.judged('G1', 'mount', basic=basic)
        self.assertTrue(all('statfs total' in f for f in a.fails) and not a.gaps, a.as_dict())
        rc, locks = self.run_nfs7('locks')
        self.assertPass(self.judged('G6', 'locks', locks=locks))

    def test_mmap(self):
        rc, out = self.run_nfs7('mmap', '--other', str(self.vol))
        self.assertEqual(rc, 0, out[-400:])
        self.assertPass(self.judged('G5', 'mmap', mmap=out))


class Refusals(Local):
    def test_no_nfs_mount_no_workload(self):
        with mock.patch.object(gc.base, 'REQUIRE_MOUNT', '172.31.254.1:/'):
            for name in sorted(gc.WORKLOADS):
                rc, out = self.run_gate(name)
                self.assertEqual(rc, 2, out)
        self.assertEqual(list(self.vol.iterdir()), [])

    def test_root_id(self):
        rc, out = self.run_gate('root-id')
        self.assertEqual((rc, json.loads(out.split('RESULT ')[1])['inode']), (0, self.vol.stat().st_ino))


if __name__ == '__main__':
    unittest.main()
