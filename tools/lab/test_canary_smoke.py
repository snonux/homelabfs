"""Tests of canary_smoke.py (task sk5, CN4): the fixed list, its command lines
with the real workloads on a local directory, and the verdict. No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_smoke.py' -v
"""
from pathlib import Path
import importlib.util
import io
import json
import shutil
import sys
import tempfile
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import canary_smoke as cs  # noqa: E402

spec = importlib.util.spec_from_file_location('guestgate_client', HERE / 'guestgate-client.py')
gc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gc)

SYNTHETIC = ('rename', 'locks', 'ids')  # need a second mount or other users: their RESULT lines are written here


def line(workload, ok=True, **more):
    return 'PROGRESS %s 1 x ok 0.1\nRESULT %s\n' % (workload, json.dumps(dict(more, workload=workload, ok=ok)))


class List(unittest.TestCase):
    def test_the_list_is_the_plan_s(self):
        """Step 2: basic, rename, locks, mmap; ids, sqlite-paced; after the restart all data and sqlite-check."""
        before = [(e['tool'], e['args'][0]) for e in cs.entries() if e['phase'] == 'before']
        self.assertEqual(before, [(cs.NFS7, 'basic'), (cs.NFS7, 'rename'), (cs.NFS7, 'locks'), (cs.NFS7, 'mmap'),
                                  (cs.GATE, 'ids'), (cs.GATE, 'sqlite-paced')])
        after = [e for e in cs.entries() if e['phase'] == 'after']
        self.assertEqual([e['name'] for e in after], ['verify-basic', 'verify-mmap', 'sqlite-check'])
        for e in after[:2]:
            self.assertIn('--direct', e['args'])
        self.assertEqual([e['phase'] for e in cs.entries()], ['before'] * 6 + ['after'] * 3)

    def test_it_fits_the_time_and_the_budget(self):
        self.assertLessEqual(sum(e['seconds'] for e in cs.entries()), cs.SECONDS)
        self.assertLessEqual(sum(e['estimate'] for e in cs.entries()), cs.OPERATIONS)
        self.assertEqual((cs.SECONDS, cs.OPERATIONS), (900, 2000))

    def test_every_workload_exists_in_its_tool(self):
        for e in cs.entries():
            known = gc.WORKLOADS if e['tool'] == cs.GATE else gc.base.WORKLOADS
            self.assertIn(e['args'][0], known)
            self.assertTrue((HERE / e['tool']).is_file())

    def test_list_command_is_the_same_twice(self):
        a, b = io.StringIO(), io.StringIO()
        self.assertEqual((cs.main(['list'], a), cs.main(['list'], b)), (0, 0))
        self.assertEqual(a.getvalue(), b.getvalue())
        self.assertEqual(len(json.loads(a.getvalue())['workloads']), 9)

    def test_commands_after_the_restart_wait_for_the_hash(self):
        rows = {name: argv for name, _, _, argv in cs.commands('/d', '/o', {})}
        self.assertIsNone(rows['verify-basic'])
        self.assertEqual(rows['rename'], [cs.NFS7, 'rename', '--dir', '/d', '--other', '/o'])
        self.assertEqual(rows['verify-mmap'][-1], cs.mmap_sha())
        rows = {name: argv for name, _, _, argv in cs.commands('/d', '/o', {'basic': line('basic', False, sha256='ab')})}
        self.assertIsNone(rows['verify-basic'])  # a failed write gives no hash to look for


class Real(unittest.TestCase):
    """The list's own command lines, run on a local directory."""

    def setUp(self):
        self.top = Path(tempfile.mkdtemp(prefix='canary-smoke-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.top, True)
        self.vol, self.outs = self.top / 'volume', self.top / 'out'
        self.vol.mkdir()
        self.outs.mkdir()
        size = mock.Mock(f_blocks=16384, f_frsize=4096)  # the local disk is no volume of 64 MiB
        for p in (mock.patch.object(gc.base, 'REQUIRE_MOUNT', None), mock.patch.object(gc.base.os, 'statvfs', lambda path: size)):
            p.start()
            self.addCleanup(p.stop)

    def run_phase(self, phase):
        for name, ph, _, argv in cs.commands(str(self.vol), str(self.vol), cs.read_outputs(self.outs)):
            if ph != phase or name in SYNTHETIC:
                continue
            self.assertIsNotNone(argv, name)
            out = io.StringIO()
            code = (gc if argv[0] == cs.GATE else gc.base).main(argv[1:], out)
            self.assertEqual(code, 0, out.getvalue()[-400:])
            (self.outs / (name + '.out')).write_text(out.getvalue())

    def smoke(self):
        self.run_phase('before')
        for name in SYNTHETIC:
            (self.outs / (name + '.out')).write_text(line(name))
        self.run_phase('after')

    def evaluate(self, *args):
        out = io.StringIO()
        code = cs.main(['evaluate', str(self.outs), *args], out)
        v = json.loads(out.getvalue()[len('RESULT '):])
        self.assertEqual(code, cs.EXIT[v['verdict']])
        return v

    def test_a_good_smoke_passes(self):
        self.smoke()
        v = self.evaluate('--use-before', '0', '--use-after', '2000')
        self.assertEqual((v['verdict'], v['ok']), ('pass', True), v)
        self.assertEqual(v['workloads']['operations']['why'], '2000 of 2000 operations')

    def test_changed_data_after_the_restart_fails(self):
        self.run_phase('before')
        with open(self.vol / 'basic.bin', 'r+b') as f:
            f.write(b'\xff')
        out = io.StringIO()
        argv = dict((n, a) for n, _, _, a in cs.commands(str(self.vol), str(self.vol), cs.read_outputs(self.outs)))['verify-basic']
        self.assertEqual(gc.base.main(argv[1:], out), 1)
        (self.outs / 'verify-basic.out').write_text(out.getvalue())
        v = self.evaluate('--use-before', '0', '--use-after', '10')
        self.assertEqual((v['verdict'], v['workloads']['verify-basic']['verdict']), ('fail', 'fail'))

    def test_a_check_against_another_hash_does_not_pass(self):
        """verify says ok for the hash it was given: the verdict compares it with what was written."""
        self.smoke()
        text = (self.outs / 'verify-basic.out').read_text().splitlines()[-1]
        r = dict(json.loads(text[len('RESULT '):]), sha256='0' * 64)
        (self.outs / 'verify-basic.out').write_text('RESULT %s\n' % json.dumps(r))
        self.assertEqual(self.evaluate('--use-before', '0', '--use-after', '10')['verdict'], 'fail')

    def test_unknown_is_never_pass(self):
        self.smoke()
        good = {p.name: p.read_text() for p in self.outs.iterdir()}
        self.assertEqual(self.evaluate()['verdict'], 'unknown')  # the use was not given
        self.assertEqual(self.evaluate('--use-before', '5')['verdict'], 'unknown')
        self.assertEqual(self.evaluate('--use-before', '5', '--use-after', '4')['verdict'], 'unknown')
        use = ('--use-before', '0', '--use-after', '10')
        for name, text in sorted(good.items()):
            result = text.splitlines()[-1] + '\n'
            for what, bad in (('missing', None), ('empty', ''), ('no RESULT', text.replace(result, '')), ('cut', text[:-9]),
                              ('cut at the line end', text[:-1]), ('two results', text + result),
                              ('RESULT not last', text + 'PROGRESS x 2 y ok 0.1\n'), ('other workload', line('other')),
                              ('ok is no boolean', 'RESULT {"ok": "yes", "workload": "basic"}\n')):
                with self.subTest(name=name, what=what):
                    path = self.outs / name
                    path.unlink() if bad is None else path.write_text(bad)
                    v = self.evaluate(*use)
                    self.assertEqual((v['verdict'], v['ok']), ('unknown', False), v['workloads'])
                    path.write_text(text)
        self.assertEqual(self.evaluate(*use)['verdict'], 'pass')

    def test_a_failure_outweighs_unknown_and_the_budget_is_held(self):
        self.smoke()
        self.assertEqual(self.evaluate('--use-before', '100', '--use-after', '2101')['verdict'], 'fail')
        (self.outs / 'locks.out').write_text(line('locks', False))
        (self.outs / 'ids.out').unlink()
        v = self.evaluate()
        self.assertEqual((v['verdict'], v['workloads']['ids']['verdict'], v['workloads']['locks']['verdict']), ('fail', 'unknown', 'fail'))

    def test_a_refused_workload_fails(self):
        self.smoke()
        with mock.patch.object(gc.base, 'REQUIRE_MOUNT', True):
            out = io.StringIO()
            self.assertEqual(gc.base.main(['basic', '--dir', str(self.vol)], out), 2)
        (self.outs / 'basic.out').write_text(out.getvalue())
        v = self.evaluate('--use-before', '0', '--use-after', '10')
        self.assertEqual(v['workloads']['basic']['verdict'], 'fail')
        self.assertEqual(v['workloads']['verify-basic']['verdict'], 'unknown')


if __name__ == '__main__':
    unittest.main()
