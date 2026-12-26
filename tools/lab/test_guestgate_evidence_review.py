"""Independent review of 13aabebc: G4 window selection and canary B2.

The author's tests already cover r9's full evaluate, the five-operation
boundaries, missing or mismatched artifacts, partial identity mixed with
fixture values, and the four-operation rehearsal counts. These cases attack
the remaining selection rules. Stored r9 is read only.

    python3 -B -m unittest discover -s tools/lab -p 'test_guestgate_evidence_review.py' -v
"""
from pathlib import Path
import contextlib
import hashlib
import io
import json
import subprocess
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402
import quickset  # noqa: E402

REPO = HERE.parent.parent
STORED = REPO / 'docs/lab/results/20261223-guest-gate-r9'
OLD = {'HOMELABFS_COMMIT': ev.OLD_CREATE_COMMIT, 'HOMELABFS_SHA256': ev.OLD_CREATE_BINARY}
NEW = {'HOMELABFS_COMMIT': fx.VALUES['HOMELABFS_COMMIT'], 'HOMELABFS_SHA256': fx.VALUES['HOMELABFS_SHA256']}


def digest(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def write_plan(root, identity, artifacts=True, artifact=None, run=fx.RUN, extra=None):
    values = dict(fx.VALUES, **identity)
    entries = [{'name': k, 'value': v, 'from': 'review'} for k, v in values.items()]
    plan = {'run': run, 'placeholders': entries}
    if artifacts:
        arts = {'homelabfs': values['HOMELABFS_SHA256'] if artifact is None else artifact}
        if extra:
            arts.update(extra)
        plan['artifacts'] = arts
    text = json.dumps(plan)
    (Path(root) / 'plan.json').write_text(text)
    (Path(root) / 'plan.sha256').write_text(fx.sha(text) + '\n')
    return values


def objects_attempt(root, made, setattr=None):
    d = fx.attempt(root, 'G4', 'objects', 1)
    kept = made - 1
    texts = {
        'fill.out': fx.log('fill', made + 1, kind='objects', made=made, error='ENOSPC', remove_ok=True),
        'fill.mountstats': fx.mountstats(CREATE=made + 1, SETATTR=made if setattr is None else setattr, REMOVE=1),
        'check.mountstats': fx.mountstats(99, 99 << 20, READDIRPLUS=9),
        'check.out': fx.log('fill-check', 3, kind='objects', found=kept, data_ok=True, gone_ok=True, remove_ok=True),
    }
    for name, text in texts.items():
        (d / name).write_text(text)
    fx.seal(d)
    return d


def payload_attempt(root):
    return fx.attempt(root, 'G4', 'payload', 1)


class Review(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix='guestgate-review-')
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)

    def attempt(self, gate, name):
        out = io.StringIO()
        rc = ev.main(['attempt', str(self.root), gate, name], out)
        return rc, out.getvalue()

    def test_folder_name_and_count_do_not_select_the_window(self):
        named = self.root / '20261223-guest-gate-r9'
        named.mkdir()
        write_plan(named, NEW)
        objects_attempt(named, 2867)
        self.root = named
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 1, text)
        self.assertIn('2867', text)
        other = Path(self.tmp.name) / 'not-r9'
        other.mkdir()
        write_plan(other, OLD)
        objects_attempt(other, 2867)
        self.root = other
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 0, text)
        body = json.loads(text)
        self.assertEqual(body['facts']['file_operations'], 5)
        self.assertEqual(body['verdict'], ev.PASS)

    def test_each_identity_keeps_its_own_window(self):
        old = self.root / 'old-build'
        new = self.root / 'new-build'
        old.mkdir()
        new.mkdir()
        write_plan(old, OLD)
        objects_attempt(old, 3584)
        self.root = old
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 1, text)
        write_plan(new, NEW)
        objects_attempt(new, 3584)
        self.root = new
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 0, text)
        self.assertEqual(json.loads(text)['facts']['file_operations'], 4)

    def test_conflict_and_uppercase_are_inconclusive(self):
        write_plan(self.root, {'HOMELABFS_COMMIT': OLD['HOMELABFS_COMMIT'], 'HOMELABFS_SHA256': NEW['HOMELABFS_SHA256']})
        objects_attempt(self.root, 2867)
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 3, text)
        self.assertIn('disagree', text)
        write_plan(self.root, {'HOMELABFS_COMMIT': OLD['HOMELABFS_COMMIT'].upper(),
                               'HOMELABFS_SHA256': OLD['HOMELABFS_SHA256']})
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 3, text)

    def test_artifact_must_match_and_extra_names_are_kept(self):
        write_plan(self.root, NEW, extra={'guestgate.sh': '11' * 32})
        objects_attempt(self.root, 3584)
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 0, text)
        write_plan(self.root, NEW, artifact=OLD['HOMELABFS_SHA256'])
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 3, text)
        self.assertIn('homelabfs', text)
        write_plan(self.root, NEW, artifacts=False)
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 3, text)

    def test_g1_and_payload_do_not_take_the_objects_window(self):
        write_plan(self.root, OLD, artifacts=False)
        fx.attempt(self.root, 'G1', 'mount', 1)
        rc, text = self.attempt('G1', 'mount-01')
        self.assertEqual(rc, 0, text)
        write_plan(self.root, OLD)
        payload_attempt(self.root)
        rc, text = self.attempt('G4', 'payload-01')
        self.assertEqual(rc, 0, text)
        self.assertNotIn('file_operations', json.loads(text)['facts'])

    def test_next_g4_without_artifact_and_a_broken_seal(self):
        write_plan(self.root, NEW, artifacts=False)
        out = io.StringIO()
        self.assertEqual(ev.main(['next', str(self.root), 'G4'], out), 3, out.getvalue())
        write_plan(self.root, NEW)
        objects_attempt(self.root, 3584)
        plan = json.loads((self.root / 'plan.json').read_text())
        plan['artifacts']['homelabfs'] = OLD['HOMELABFS_SHA256']
        (self.root / 'plan.json').write_text(json.dumps(plan))
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 3, text)
        self.assertIn('plan.sha256', text)

    def test_setattr_twice_is_not_the_historical_window(self):
        write_plan(self.root, OLD)
        objects_attempt(self.root, 2867, setattr=5734)
        rc, text = self.attempt('G4', 'objects-01')
        self.assertEqual(rc, 3, text)
        self.assertIn('SETATTR', text)

    def test_windows_and_stored_r9_objects_use_five(self):
        self.assertEqual(ev.fill_windows(5)['objects'], (2839, 2895))
        self.assertEqual(ev.fill_windows(4)['objects'], (3549, 3619))
        self.assertEqual(ev.fill_windows(5)['payload'], ev.fill_windows(4)['payload'])
        before = {p: digest(p) for p in (STORED / 'plan.json', STORED / 'plan.sha256',
                                         STORED / 'G4/objects-01/fill.out')}
        run, limits = ev.load_plan(STORED, 'G4')
        judged = ev.judge(STORED, 'G4', 'objects-01', limits, run)
        self.assertEqual(judged.verdict(), ev.PASS, judged.as_dict())
        self.assertEqual(judged.facts.get('file_operations'), 5)
        self.assertEqual(judged.facts.get('made'), 2867)
        self.assertEqual(before, {p: digest(p) for p in before})

    def test_quickset_b2_command_judges_stored_r9(self):
        # partests runs in tools/lab. quickset.main plans from the repository root.
        with contextlib.chdir(REPO):
            checks, _, _ = quickset.steps('origin/main')
        commands = [command for name, command, _ in checks if name == 'canary B2 guest gate']
        self.assertEqual(commands, [['python3', '-B', 'tools/lab/guestgate_eval.py', 'evaluate',
                                     'docs/lab/results/20261223-guest-gate-r9']])
        done = subprocess.run(commands[0], cwd=REPO, capture_output=True, text=True)
        (self.root / 'evaluate.txt').write_text(done.stdout + done.stderr)
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn('G4 PASS', done.stdout)
