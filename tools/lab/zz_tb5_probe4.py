"""Probes of review tb5, commit ac5f098c. For the review branch only, not to be
merged. Each prints what it saw. Offline, on the author's own fixtures.
"""
import errno
import io
import shutil
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402
import test_guestgate_client as tc  # noqa: E402


class G4(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='tb5-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.e = self.t / 'e'
        fx.plan(self.e)

    def write(self, case, n, made, error='ENOSPC', stats=None, found=None, **over):
        d = fx.attempt(self.e, 'G4', case, n)
        kept = made if case == 'journal' else made - 1
        full = {'remove_ok': over.pop('remove_ok', True)} if error in (None, 'ENOSPC') else {}
        check = dict(kind=case, found=kept if found is None else found, data_ok=True, gone_ok=bool(full), remove_ok=True)
        check.update(over)
        ok = check['found'] == kept and check['data_ok'] and check['gone_ok'] and check['remove_ok']
        for name, text in {'fill.out': fx.log('fill', made + 1, ok=error in (None, 'ENOSPC') and all(full.values()), kind=case, made=made, error=error, **full),
                           'fill.mountstats': stats or fx.filled(case, made), 'check.mountstats': fx.mountstats(9999, 99 << 20, READDIRPLUS=9),
                           'check.out': fx.log('fill-check', 3, ok=ok, **check)}.items():
            (d / name).write_text(text)
        fx.seal(d)
        return d

    def say(self, tag, case, made, **kw):
        shutil.rmtree(self.e / 'G4', True)
        self.write(case, 1, made, **kw)
        a = ev.judge(self.e, 'G4', case + '-01', fx.VALUES, fx.RUN)
        print('%s: %s\n    violations %s\n    gaps %s' % (tag, a.verdict(), a.fails, a.gaps), flush=True)

    def test_other_error(self):
        for case, made in (('objects', 1500), ('payload', 30), ('journal', 20)):
            for error in ('EIO', 'ESTALE', 'EDQUOT'):
                self.say('W %s stops with %s after %d' % (case, error, made), case, made, error=error)

    def test_other_error_then_good(self):
        shutil.rmtree(self.e / 'G4', True)
        self.write('objects', 1, 1500, error='EIO', gone_ok=True)
        self.write('objects', 2, 2867)
        for case, n in (('names', 2), ('payload', 1), ('journal', 1)):
            for i in range(1, n + 1):
                fx.attempt(self.e, 'G4', case, i)
        out = io.StringIO()
        print('X EIO after 1500 files, then a good repeat: exit', ev.main(['evaluate', str(self.e), '--gate', 'G4'], out))
        print(out.getvalue(), flush=True)

    def test_driver_ended_after_fill(self):
        """Something else ended the attempt after fill: no restart, no check."""
        for tag, error in (('stops early', 'ENOSPC'), ('stops with EIO', 'EIO')):
            shutil.rmtree(self.e / 'G4', True)
            d = self.write('objects', 1, 1500, error=error)
            for name in ('restart.txt', 'check.out', 'check.mountstats'):
                (d / name).unlink()
            fx.seal(d)
            a = ev.judge(self.e, 'G4', 'objects-01', fx.VALUES, fx.RUN)
            print('E objects %s, attempt ended after fill: %s %s\n    gaps %s' % (tag, a.verdict(), a.fails, a.gaps), flush=True)

    def test_never_refuses(self):
        for case, made in (('objects', 4200), ('payload', 80), ('journal', 80)):
            stats = fx.mountstats(CREATE=made, SETATTR=made) if case == 'objects' else None
            self.say('N %s, no ENOSPC at all' % case, case, made, error=None, stats=stats)

    def test_faults(self):
        for case, made in (('objects', 2867), ('payload', 64), ('journal', 52)):
            self.say('F %s, remove refused in the full volume' % case, case, made, remove_ok=False)
            self.say('F %s, one lost' % case, case, made, found=made - 2)
            self.say('F %s, stops early' % case, case, made // 2)

    def test_healthy_on_another_client(self):
        stats = fx.mountstats
        self.say('H no SETATTR for an exclusive create', 'objects', 3584, stats=stats(CREATE=3585, SETATTR=0))
        self.say('H two SETATTR', 'objects', 2389, stats=stats(CREATE=2390, SETATTR=4778))
        self.say('H one SETATTR less', 'objects', 2867, stats=stats(CREATE=2868, SETATTR=2866))
        self.say('H wsize 32 KiB', 'journal', 54, stats=stats(WRITE=55 * 32, CREATE=2, sent=55 << 20))
        self.say('H wsize 4 KiB', 'payload', 50, stats=stats(WRITE=51 * 256, CREATE=51, sent=51 << 20))
        self.say('H 16 WRITE more (split by writeback)', 'journal', 52, stats=stats(WRITE=54 * 16, CREATE=2, sent=53 << 20))


class Real(tc.Local):
    """The real fill and fill-check on a local directory; the volume stops with
    ERROR after LIMIT."""

    def test_real(self):
        gc, real = tc.gc, tc.gc.fill_one
        for kind in ('objects', 'payload', 'journal'):
            for limit in (0, 1, 2, 30):
                for error in (errno.EIO, errno.ENOSPC):
                    shutil.rmtree(self.vol)
                    self.vol.mkdir()

                    def one(a, k, n):
                        if n == limit:
                            raise OSError(error, 'stop')
                        real(a, k, n)
                    with mock.patch.object(gc, 'fill_one', one):
                        _, fill = self.run_gate('fill', '--kind', kind)
                    _, check = self.run_gate('fill-check', '--kind', kind, '--made', str(limit))
                    shutil.rmtree(self.root / 'G4', True)
                    d = fx.attempt(self.root, 'G4', kind, 1)
                    (d / 'fill.mountstats').write_text(fx.filled(kind, limit))
                    for name, text in (('fill', fill), ('check', check)):
                        (d / (name + '.out')).write_text(text)
                    fx.seal(d)
                    a = ev.judge(self.root, 'G4', d.name, fx.VALUES, fx.RUN)
                    print('R %s, %s after %d: %s %s' % (kind, errno.errorcode[error], limit, a.verdict(), a.fails or a.gaps), flush=True)


if __name__ == '__main__':
    unittest.main(verbosity=0)
