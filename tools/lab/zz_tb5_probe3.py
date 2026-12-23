"""Probes of review tb5, round 3. For the review branch only, not to be merged.
Each prints what it saw. Everything is offline, on the author's own stand-ins.
"""
import json
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402
import test_guestgate_runner as tr  # noqa: E402

LATE = 'FAIL lifetime 1 did not exit within 15 s after SIGTERM (not killed)\n'


def show(tag, p, n=6):
    print('%s: rc %d\n    %s' % (tag, p.returncode, '\n    '.join((p.stdout + p.stderr).strip().splitlines()[-n:])), flush=True)


class Stops(unittest.TestCase):
    """The clean-stop rule against what the tools print when the gate itself
    ended the daemon."""

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='tb5-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.e = self.t / 'e'
        fx.plan(self.e)

    def case(self, tag, gate, case, frame=None, **files):
        shutil.rmtree(self.e / gate, True)
        d = fx.attempt(self.e, gate, case, 1)
        j =json.loads((d / 'attempt.json').read_text())
        j.update(frame or {})
        (d / 'attempt.json').write_text(json.dumps(j))
        for name, text in files.items():
            (d / name.replace('_', '.')).write_text(text)
        fx.seal(d)
        a = ev.judge(self.e, gate, case + '-01', fx.VALUES, fx.RUN)
        print('S %s: %s\n    violations %s\n    gaps %s' % (tag, a.verdict(), a.fails, a.gaps), flush=True)

    def test_stops(self):
        mem = {'rc': 1, 'acted': {'acks': 'phase-c'}}
        lost = {'rc': 1, 'acted': {'acks': 'lost'}}
        self.case('G10 stopped, exit 0, then refuse-all is stopped', 'G10', 'stopped', dead_txt='exit status 0\n\n')
        self.case('G10 revoked, no lifetime left', 'G10', 'revoked', dead_txt='no live lifetime\n')
        self.case('G3 kill, last stop of the new daemon', 'G3', 'kill')
        self.case('memory stop, hung, refuse-all stopped last', 'G3', 'kill', mem, stop_txt='\n')
        self.case('memory stop, the daemon ends late', 'G3', 'kill', mem, stop_txt=LATE)
        self.case('memory stop, the restart ends late', 'G8', 'open', mem, restart_txt=LATE)
        self.case('lost answer, the daemon ends late', 'G3', 'kill', lost, stop_txt=LATE)


class Loss(Stops):
    """8af1580d: a stop for memory, a late end and lost or changed data at once."""
    test_stops = None

    def test_loss(self):
        def bad(**over):
            good = dict(integrity='ok', rows=500, direct_integrity='ok', direct_rows=500)
            return fx.log('sqlite-check', 5, **dict(good, **over))
        fill = dict(kind='payload', found=62, data_ok=True, remove_ok=True)
        loss = [('G3', 'kill', fx.have(59)), ('G8', 'open', fx.have(19)), ('G8', 'clean', fx.have(19)), ('G8', 'killed', fx.have(19)),
                ('G4', 'payload', fx.log('fill-check', 3, **dict(fill, found=61))), ('G4', 'payload', fx.log('fill-check', 3, **dict(fill, data_ok=False))),
                ('G9', 'between', bad(rows=490)), ('G9', 'during', bad(integrity='malformed')), ('G9', 'killed', bad(direct_rows=490)),
                ('G10', 'revoked', fx.have(11)), ('G10', 'stopped', fx.have(11))]
        for gate, case, check in loss:
            names = ['stop.txt'] + (['restart.txt'] if (gate, case) in (('G8', 'open'), ('G8', 'clean'), ('G9', 'between'), ('G9', 'during'), ('G4', 'payload')) else [])
            names += ['dead.txt'] if gate == 'G10' else []
            for name in names:
                self.case('LOSS %s %s, late in %s' % (gate, case, name), gate, case, {'rc': 1, 'acted': {'check': 'phase-c'}},
                          check_out=check, **{name.replace('.', '_'): LATE})


class Three(tr.Driver):
    """Exit status 3 without --apply."""

    def test_dry_cleanup_with_a_mount(self):
        self.prepared()
        show('T dry cleanup, nothing mounted', self.do('cleanup'), 2)
        self.tell('mounts', 'a')
        show('T dry cleanup, a mount is left', self.do('cleanup'), 5)
        print('T marker:', self.marker.exists(), 'PINNED.md:', (self.e / 'PINNED.md').exists())
        show('T cleanup --apply, a mount is left', self.do('cleanup', '--apply'), 2)
        show('T dry run --gate G1, a mount is left', self.do('run', '--gate', 'G1'), 2)


class Skips(unittest.TestCase):
    def test_end(self):
        body = '''. "$1"; E=$2; RUN=nfs7-20000101-r1; RDIR=$2; STARTED=1; r_deadline_check() { :; }
r_step() { say "PASS $1"; r_record "$1" PASS 1; }; no_audit() { echo "auditd does not run"; }
r_steps; STAGE=finished; r_cleanup'''
        t = tempfile.mkdtemp(prefix='tb5-')
        self.addCleanup(shutil.rmtree, t, True)
        p = subprocess.run(['bash', '-c', body, 'x', str(HERE / 'guestgate-rehearse.sh'), t], capture_output=True, text=True, stdin=subprocess.DEVNULL)
        show('R rehearsal with skips', p, 3)
        f = Path(t) / 'summary.json'
        j = json.loads(f.read_text()) if f.exists() else {}
        print('R summary:', j.get('tool'), '|', j.get('result'), '|', [s['step'] for s in j.get('steps', []) if s['result'] == 'SKIP'], flush=True)
        show('R rehearsal --dry-run', subprocess.run(['bash', str(HERE / 'guestgate-rehearse.sh'), '--dry-run'], capture_output=True, text=True), 1)


if __name__ == '__main__':
    unittest.main(verbosity=0)
