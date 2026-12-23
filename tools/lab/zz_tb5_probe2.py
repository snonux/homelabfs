"""Probes of review tb5, round 2. For the review branch only, not to be merged.
Each prints what it saw.

Needs tcsh, ausearch and Go. Probe G overwrites /var/log/audit/audit.log: run it
only in a throwaway container, never on a real host.
"""
import json
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402
import test_guestgate_runner as tr  # noqa: E402

EVAL = [sys.executable, '-B', str(HERE / 'guestgate_eval.py')]


def show(tag, p, n=6):
    print('%s: rc %d\n    %s' % (tag, p.returncode, '\n    '.join((p.stdout + p.stderr).strip().splitlines()[-n:])), flush=True)


class P(tr.Driver):
    def test_a_b1_tcsh(self):
        self.plan()
        for a in (('check',), ('prepare', '--apply')):
            show('A/B1 ' + a[0], self.do(*a), 2)

    def test_b_b2_marker(self):
        self.prepared()
        self.tell('busy', '1')
        show('B/B2 run', self.do('run', '--gate', 'G1', '--apply'), 1)
        print('B/B2 marker is there:', self.marker.exists())
        show('B/B2 cleanup, still mounted', self.do('cleanup', '--apply'), 1)
        (self.t / 'busy').unlink()
        self.tell('mounts', '')
        show('B/B2 cleanup, not mounted', self.do('cleanup', '--apply'), 1)

    def test_f_b6_overlap(self):
        self.prepared()
        self.smoke()
        for n in (1, 2):
            fx.attempt(self.e, 'G8', 'open', n)
        self.tell('faults', 'status 1 hang')
        p = self.do('run', '--gate', 'G8', '--apply', GUESTGATE_LOOK_S='14')
        print('F/B6', [x[:330] for x in p.stdout.splitlines() if 'open-03' in x], flush=True)

    def test_n1_dry_runs(self):
        self.plan()
        show('N1 prepare without --apply', self.do('prepare'), 2)
        self.assertEqual(self.do('prepare', '--apply').returncode, 0)
        for a in (('run', '--gate', 'G1'), ('run', '--gate', 'all'), ('cleanup',)):
            show('N1 %s without --apply' % ' '.join(a), self.do(*a), 3)

    def test_n4_cleanup_without_the_journal(self):
        self.prepared()
        other = self.t / 'other'
        other.mkdir()
        for n in ('plan.json', 'plan.sha256', 'homelabfs.bin', 'guestgate-mount.bin'):
            shutil.copy(self.e / n, other / n)
        self.e = other
        show('N4 cleanup --apply from another evidence directory', self.do('cleanup', '--apply'), 2)
        print('N4 rollbacks that were sent:', [c for c in self.calls() if 'rollback' in c], flush=True)


class Stage(tr.Driver):
    RIG = True

    def test_c_b4_no_stage(self):
        self.prepared()
        self.smoke()
        for case, runs in (('open', 3), ('clean', 20), ('killed', 19)):
            for n in range(1, runs + 1):
                fx.attempt(self.e, 'G8', case, n)
        self.tell('faults', 'nm 1 fail')
        p = self.do('run', '--gate', 'G8', '--apply')
        print('C/B4 rc', p.returncode, [x[:160] for x in p.stdout.splitlines() if 'VERDICT' in x or 'RESULT' in x], 'marker', self.marker.exists(), flush=True)


class Saved(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='tb5-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.e = self.t / 'e'
        fx.plan(self.e)

    def judge(self, gate):
        return subprocess.run(EVAL + ['evaluate', str(self.e), '--gate', gate], capture_output=True, text=True)

    def change(self, d, frame=None, **files):
        j = json.loads((d / 'attempt.json').read_text())
        j.update(frame or {})
        (d / 'attempt.json').write_text(json.dumps(j))
        for name, text in files.items():
            (d / name.replace('_', '.')).write_text(text)
        fx.seal(d)

    def test_e_b7_dropped(self):
        for n in (1, 2, 3):
            fx.attempt(self.e, 'G1', 'mount', n)
        bad = self.e / 'G1/mount-03'
        self.change(bad, umount_txt='FAIL umount /x: still mounted\n')
        shutil.move(str(bad), str(self.t / 'dropped'))
        show('E/B7 dropped', self.judge('G1'))
        fx.attempt(self.e, 'G1', 'mount', 3)
        show('E/B7 dropped and repeated', self.judge('G1'))

    def test_n2_unclean_stop(self):
        """The old daemon ends with status 2 at the clean stop, twice."""
        for n in range(1, 6):
            d = fx.attempt(self.e, 'G8', 'open', n)
            if n < 3:
                self.change(d, {'rc': 1, 'why': 'the watchdog acted during acks: refused', 'acted': {'acks': 'refused'}},
                            restart_txt=fx.RESTARTED.replace('exit status 0', 'exit status 2'))
        for case, runs in (('clean', 20), ('killed', 20)):
            for n in range(1, runs + 1):
                fx.attempt(self.e, 'G8', case, n)
        show('N2 G8 with two crashes at the clean stop', self.judge('G8'), 12)

    def test_n5_memory_stop_in_the_check(self):
        d = fx.attempt(self.e, 'G4', 'payload', 1)
        self.change(d, {'rc': 1, 'acted': {'fill': 'none', 'check': 'phase-c'}},
                    check_out=fx.log('fill-check', 3, ok=False, kind='payload', found=62, data_ok=True, remove_ok=False))
        show('N5 memory stop during the check', self.judge('G4'), 8)

    def test_g_b5_ausearch(self):
        log = Path('/var/log/audit/audit.log')
        now, token = int(time.time()), 'hfs-gate-x-pods-01'
        user = "type=USER msg=audit(%d.1:%d): pid=1 uid=0 auid=0 ses=1 msg='" + token + "-%s exe=\"/usr/sbin/auditctl\" hostname=? addr=? terminal=? res=success'\n"
        avc = ('type=AVC msg=audit(%d.123:100): avc:  denied  { read } for  pid=1 comm="cat" name="x" dev="0:50" ino=5 '
               'scontext=system_u:system_r:container_t:s0:c1,c2 tcontext=system_u:object_r:nfs_t:s0 tclass=file permissive=0\n') % (now - 5)
        text = (HERE / 'nfs7-client.sh').read_text().splitlines(True)
        joined = ''.join(text[:-1]) + (HERE / 'guestgate-rocky.sh').read_text()
        for tag, body in (('denial and both records', user % (now - 9, 99, 'begin') + avc + user % (now - 1, 101, 'end')),
                          ('no denial, both records', user % (now - 9, 99, 'begin') + user % (now - 1, 101, 'end')), ('denial, no records', avc)):
            log.write_text(body)
            p = subprocess.run(['bash', '-s', '--', 'avc', '--run', fx.RUN, '--apply', '--', str(now - 60), token], input=joined, text=True, capture_output=True)
            print('G/B5 %s: %s' % (tag, p.stdout.strip().splitlines()[-1:]), flush=True)

    def test_n3_rehearsal_with_skips(self):
        """The rehearsal's own list and end, with every step that runs passing."""
        body = '''. "$1"; E=$2; RUN=nfs7-20000101-r1; r_step() { say "PASS $1"; }; no_audit() { echo "auditd does not run"; }
r_steps; STAGE=finished; r_cleanup'''
        p = subprocess.run(['bash', '-c', body, 'x', str(HERE / 'guestgate-rehearse.sh'), str(self.e)], capture_output=True, text=True, stdin=subprocess.DEVNULL)
        print('N3 skipped:', [x for x in p.stdout.splitlines() if 'SKIP' in x])
        show('N3 rehearsal', p, 2)


class Removed(tr.Kill):
    def test_d_b8(self):
        self.init()
        self.start()
        self.gate('stop', '--name', 'w6', '--pin', 'clear', '--apply')
        time.sleep(1)
        shutil.move(str(self.vol), str(self.vol) + '.moved')
        show('D/B8 stop of a removed volume', self.gate('stop', '--name', 'w6', '--pin', 'clear', '--apply'), 1)

    def test_n6_unclean_exit_as_the_tool_prints_it(self):
        self.init()
        self.start()
        life = self.vol / 'life-1'
        print('N6 files of a lifetime:', sorted(x.name for x in life.iterdir()), flush=True)


for _c in (Removed,):
    for _n in dir(tr.Kill):
        if _n.startswith('test_') and _n not in _c.__dict__:
            setattr(_c, _n, None)

if __name__ == '__main__':
    unittest.main(verbosity=0)
