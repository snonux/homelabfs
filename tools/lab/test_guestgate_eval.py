"""Tests of guestgate_eval.py (task tb5): the verdicts of the NFS guest gate
over good, bad, damaged and missing evidence. Offline, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_guestgate_eval.py' -v
"""
from pathlib import Path
import io
import json
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402

REPO = HERE.parent.parent
ALL_CASES = [(g, c) for g, cases in ev.TABLE.items() for c, _, _ in cases]


class Case(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp(prefix='guestgate-'))
        self.addCleanup(shutil.rmtree, self.root, True)
        fx.plan(self.root)

    def judge(self, d, limits=fx.VALUES):
        return ev.judge(self.root, d.parent.name, d.name, limits, fx.RUN)

    def edit(self, gate, case, name, change, n=1):
        """One good attempt with one file changed, sealed again: the runner
        saw exactly this."""
        shutil.rmtree(self.root / gate / ('%s-%02d' % (case, n)), True)
        d = fx.attempt(self.root, gate, case, n)
        p = d / name
        if change is None:
            p.unlink()
        else:
            p.write_text(change(p.read_text()) if callable(change) else change)
        fx.seal(d)
        return self.judge(d)

    def json_edit(self, gate, case, name, /, **fields):
        def change(text):
            j = json.loads(text)
            j.update(fields)
            return json.dumps(j)
        return self.edit(gate, case, name, change)

    def result_edit(self, gate, case, name, /, **fields):
        def change(text):
            head, tail = text.rsplit('RESULT ', 1)
            j = json.loads(tail)
            for k, v in fields.items():
                j.pop(k, None) if v is KeyError else j.update({k: v})
            return head + 'RESULT ' + json.dumps(j) + '\n'
        return self.edit(gate, case, name, change)

    def wait_edit(self, case, **fields):
        return self.edit('G8', case, 'record.json', json.dumps(fx.record(case, **fields)))

    def moved(self, gate, case, **planned):
        """The same attempt with the planned action at another time."""
        return self.json_edit(gate, case, 'attempt.json', planned=dict(fx.planned(gate, case), **planned))

    def memory_stop(self, gate, case, name, **fields):
        """The driver stopped the daemon for its memory while NAME ran."""
        self.result_edit(gate, case, name + '.out', ok=False, **fields)
        d = self.root / gate / (case + '-01')
        j = json.loads((d / 'attempt.json').read_text())
        j.update(acted={'fill': 'none', name: 'phase-c'}, rc=1)
        (d / 'attempt.json').write_text(json.dumps(j))
        fx.seal(d)
        return self.judge(d)

    def assertVerdict(self, a, want, text=''):
        self.assertEqual(a.verdict(), want, a.as_dict())
        self.assertRegex(' | '.join(a.fails if want == ev.FAIL else a.gaps), text or '^')


class Good(Case):
    def test_a_whole_good_run_passes(self):
        fx.whole_run(self.root)
        out = io.StringIO()
        self.assertEqual(ev.main(['evaluate', str(self.root)], out), 0, out.getvalue())
        self.assertEqual(len(re.findall(r'^G\d+ PASS$', out.getvalue(), re.M)), 10)

    def test_evaluation_changes_nothing_and_repeats(self):
        fx.whole_run(self.root)
        before = {p: p.read_bytes() for p in self.root.rglob('*') if p.is_file()}
        texts = []
        for _ in range(2):
            out = io.StringIO()
            ev.main(['evaluate', str(self.root), '--json'], out)
            texts.append(out.getvalue())
        self.assertEqual(texts[0], texts[1])
        self.assertEqual(before, {p: p.read_bytes() for p in self.root.rglob('*') if p.is_file()})


class EveryFile(Case):
    """Whatever file of an attempt is missing, empty, cut or changed: no pass."""

    def test_no_file_can_be_missing_empty_cut_or_garbage(self):
        damages = {'missing': None, 'empty': '', 'cut': lambda t: t[:len(t) // 2], 'garbage': '\x00\x01 not evidence\n'}
        for gate, case in ALL_CASES:
            names = sorted(p.name for p in fx.attempt(self.root, gate, case, 99).iterdir() if p.name != 'SHA256SUMS')
            for name in names:
                for i, (what, change) in enumerate(damages.items()):
                    with self.subTest(gate=gate, case=case, file=name, damage=what):
                        shutil.rmtree(self.root / gate / (case + '-01'), True)
                        self.assertVerdict(self.edit(gate, case, name, change), ev.INCONCLUSIVE, '.')

    def test_a_file_changed_after_the_end_is_damage(self):
        for gate, case in ALL_CASES:
            d = fx.attempt(self.root, gate, case, 1)
            with self.subTest(gate=gate, case=case):
                with open(d / 'kernel.log', 'a') as f:
                    f.write('KERNLOG END rc=0\n')
                self.assertVerdict(self.judge(d), ev.INCONCLUSIVE, 'kernel.log changed after')

    def test_sums_must_name_every_file(self):
        d = fx.attempt(self.root, 'G1', 'mount', 1)
        (d / 'extra.txt').write_text('x')
        self.assertVerdict(self.judge(d), ev.INCONCLUSIVE, 'differ: extra.txt')
        (d / 'extra.txt').unlink()
        (d / 'SHA256SUMS').unlink()
        self.assertVerdict(self.judge(d), ev.INCONCLUSIVE, 'SHA256SUMS is missing')

    def test_damage_never_hides_a_violation(self):
        d = fx.attempt(self.root, 'G5', 'mmap', 1)
        (d / 'kernel.log').write_text('KERNLOG BEGIN\nnfs: server 172.31.254.1 not responding, still trying\nKERNLOG END rc=0\n')
        (d / 'mmap.out').unlink()
        self.assertVerdict(self.judge(d), ev.FAIL, 'not responding')


class Frame(Case):
    def test_an_attempt_that_never_ended(self):
        a = self.json_edit('G1', 'mount', 'attempt.json', ended=None)
        self.assertVerdict(a, ev.INCONCLUSIVE, 'never ended')

    def test_evidence_of_another_run_gate_or_attempt(self):
        for key, value in (('run', 'nfs7-20270101-r91'), ('gate', 'G2'), ('attempt', 'mount-02'), ('format', 2)):
            shutil.rmtree(self.root / 'G1', True)
            self.assertVerdict(self.json_edit('G1', 'mount', 'attempt.json', **{key: value}), ev.INCONCLUSIVE, 'another run')

    def test_the_watchdog_had_to_act(self):
        for what in ('fail', 'cap', 'hung', 'nodaemon'):
            shutil.rmtree(self.root / 'G1', True)
            self.assertVerdict(self.json_edit('G1', 'mount', 'attempt.json', acted={'basic': what}), ev.FAIL, 'watchdog had to act')
        for what in ('phase-c', 'refused', 'unknown', None):
            shutil.rmtree(self.root / 'G1', True)
            self.assertVerdict(self.json_edit('G1', 'mount', 'attempt.json', acted={'basic': what}), ev.INCONCLUSIVE, 'watchdog during')

    def test_a_stop_for_memory_is_inconclusive_with_all_that_it_causes(self):
        """The table "Limits": the watchdog ended the volume, so the EIO that
        the workload then got shows nothing about the product."""
        gone = {k: k == 'owner-read' for k in ev.IDS}
        for gate, case, name, fields in (
                ('G1', 'mount', 'basic', {'error': 'EIO'}), ('G2', 'ids', 'ids', {'checks': gone, 'owners': {k: {'error': 'EIO'} for k in ev.OWNERS}}),
                ('G3', 'kill', 'acks', {'errors': ['EIO'], 'planned': 90}), ('G4', 'journal', 'fill', {'error': 'EIO'}),
                ('G6', 'locks', 'locks', {'error': 'EIO', 'conflicts': None}), ('G9', 'between', 'check', {'error': 'EIO', 'integrity': KeyError})):
            for acted, want in (('phase-c', ev.INCONCLUSIVE), ('fail', ev.FAIL)):
                with self.subTest(gate=gate, acted=acted):
                    shutil.rmtree(self.root / gate, True)
                    self.result_edit(gate, case, name + '.out', ok=False, **fields)
                    d = self.root / gate / (case + '-01')
                    j = json.loads((d / 'attempt.json').read_text())
                    j.update(acted={name: acted}, rc=1)
                    (d / 'attempt.json').write_text(json.dumps(j))
                    fx.seal(d)
                    self.assertVerdict(self.judge(d), want, 'watchdog')

    def test_a_stop_for_memory_hides_no_violation_of_another_workload(self):
        self.result_edit('G4', 'journal', 'check.out', data_ok=False)
        d = self.root / 'G4/journal-01'
        (d / 'attempt.json').write_text((d / 'attempt.json').read_text().replace('{"all": "none"}', '{"fill": "phase-c"}'))
        fx.seal(d)
        self.assertVerdict(self.judge(d), ev.FAIL, 'data differs')

    def test_a_stop_for_memory_during_a_check(self):
        """Review 2: G4's remove and G9's integrity text then only hold its EIO."""
        for case in ('objects', 'payload', 'journal'):
            self.assertVerdict(self.memory_stop('G4', case, 'check', remove_ok=False), ev.INCONCLUSIVE, 'does not allow a remove')
        for case in ('objects', 'payload', 'journal'):
            shutil.rmtree(self.root / 'G4', True)
            self.assertVerdict(self.memory_stop('G4', case, 'fill', remove_ok=False), ev.INCONCLUSIVE, 'refused a remove')
        for name in ('check', 'fresh'):
            for text in ('disk I/O error', 'unable to open database file'):
                a = self.memory_stop('G9', 'between', name, integrity=text, rows=-1)
                self.assertVerdict(a, ev.INCONCLUSIVE, text)

    def test_a_stop_for_memory_excuses_no_changed_data(self):
        self.assertVerdict(self.memory_stop('G4', 'payload', 'check', data_ok=False), ev.FAIL, 'data differs')
        self.assertVerdict(self.memory_stop('G4', 'payload', 'check', found=61), ev.FAIL, '61 of 63')
        self.assertVerdict(self.memory_stop('G9', 'between', 'check', integrity='database disk image is malformed', rows=-1), ev.FAIL, 'malformed')
        self.assertVerdict(self.memory_stop('G9', 'between', 'check', rows=490), ev.FAIL, '490 of 500')
        # The same answers without a stop for memory.
        self.assertVerdict(self.result_edit('G4', 'objects', 'check.out', remove_ok=False), ev.FAIL, 'remove')
        self.assertVerdict(self.result_edit('G9', 'during', 'check.out', integrity='disk I/O error', rows=-1), ev.FAIL, 'I/O error')

    def test_the_planned_action_must_have_happened_and_no_other(self):
        self.assertVerdict(self.json_edit('G3', 'kill', 'attempt.json', planned={}), ev.INCONCLUSIVE, 'planned action None')
        self.assertVerdict(self.json_edit('G1', 'mount', 'attempt.json', planned={'action': 'fail', 'at': 5}), ev.INCONCLUSIVE, "planned action 'fail'")
        self.assertVerdict(self.json_edit('G9', 'during', 'attempt.json', planned={'action': 'restart9', 'at': 0}), ev.INCONCLUSIVE, 'impossible')

    def test_driver_status(self):
        self.assertVerdict(self.json_edit('G1', 'mount', 'attempt.json', rc=1, why='ssh'), ev.INCONCLUSIVE, 'status 1: ssh')

    def test_rocky_rebooted_or_changed(self):
        self.assertVerdict(self.json_edit('G1', 'mount', 'facts-after.json', boot_id='other'), ev.INCONCLUSIVE, 'rebooted')
        self.assertVerdict(self.json_edit('G2', 'ids', 'facts-after.json', selinux='Permissive'), ev.INCONCLUSIVE, 'not Enforcing')
        self.assertVerdict(self.json_edit('G5', 'mmap', 'facts-before.json', kernel='5.14.0-1.el9.x86_64'), ev.INCONCLUSIVE, 'not the planned')

    def test_umount_and_superblock(self):
        self.assertVerdict(self.edit('G1', 'mount', 'umount.txt', 'FAIL umount /x: still mounted\n'), ev.FAIL, 'normal umount failed')
        self.assertVerdict(self.edit('G2', 'ids', 'nfsfs.txt', 'NFSFS ALIVE after 60 s\n'), ev.INCONCLUSIVE, 'dropped the export')

    def test_not_responding_counts_only_for_g5_and_g9(self):
        line = 'KERNLOG BEGIN\n[1] nfs: server 172.31.254.1 not responding, still trying\nKERNLOG END rc=0\n'
        for gate, case in ALL_CASES:
            with self.subTest(gate=gate, case=case):
                a = self.edit(gate, case, 'kernel.log', line)
                self.assertVerdict(a, ev.FAIL if gate in ('G5', 'G9') else ev.PASS)
                self.assertEqual(a.facts['server_not_responding'], 1)


RESTARTS = [('G4', 'objects'), ('G4', 'payload'), ('G4', 'journal'), ('G8', 'open'), ('G8', 'clean'), ('G9', 'between'), ('G9', 'during')]


class CleanStop(Case):
    """Review 2, C1: a daemon that ends badly at a clean stop broke a rule."""

    def stops(self, gate, case, name):
        status = lambda new: self.edit(gate, case, name, lambda t: t.replace('exit status 0\n', new))
        with self.subTest(gate=gate, case=case, file=name):
            for code in ('1', '2', '137'):
                self.assertVerdict(status('exit status %s\n' % code), ev.FAIL, 'exit status ' + code)
            self.assertVerdict(status('FAIL lifetime 1 did not exit within 15 s after SIGTERM (not killed)\n'), ev.FAIL, 'did not')
            # `no live lifetime` alone: its end was meant (a kill, a stop), or it never
            # began. One that ended by itself has its own line: ServerErrors.
            for gap in ('', 'exit status unknown\n', 'no live lifetime\n'):
                self.assertVerdict(status(gap), ev.INCONCLUSIVE, 'no clean stop')
            self.assertVerdict(status(ended()), ev.FAIL, 'ended by itself')
            # Good and bad in one file is bad.
            self.assertVerdict(status('exit status 0\nexit status 2\n'), ev.FAIL, 'exit status 2')

    def test_every_restart(self):
        for gate, case in RESTARTS:
            self.stops(gate, case, 'restart.txt')

    def test_the_last_stop_of_every_attempt(self):
        for gate, case in ALL_CASES:
            self.stops(gate, case, 'stop.txt')

    def test_the_stop_of_the_daemon_without_authority(self):
        for case in ('revoked', 'stopped'):
            self.stops('G10', case, 'dead.txt')

    def test_a_slow_end_after_a_stop_for_memory_is_no_finding(self):
        """Review 3: it may swap. Lost data and a bad exit status stay a FAIL."""
        late = 'FAIL lifetime 1 did not exit within 15 s after SIGTERM (not killed)\n'

        def case(gate, name, acted, text, **files):
            shutil.rmtree(self.root / gate, True)
            d = fx.attempt(self.root, gate, {'G3': 'kill', 'G8': 'open'}[gate], 1)
            j = json.loads((d / 'attempt.json').read_text())
            j.update(rc=1, acted={'acks': acted})
            (d / 'attempt.json').write_text(json.dumps(j))
            (d / name).write_text(text)
            for n, t in files.items():
                (d / n.replace('_', '.')).write_text(t)
            fx.seal(d)
            return self.judge(d)
        for gate, name in (('G3', 'stop.txt'), ('G8', 'restart.txt')):
            with self.subTest(file=name):
                self.assertVerdict(case(gate, name, 'phase-c', late), ev.INCONCLUSIVE, 'did not end at a clean stop')
                self.assertVerdict(case(gate, name, 'lost', late), ev.FAIL, 'did not end at a clean stop')
                self.assertVerdict(case(gate, name, 'phase-c', 'exit status 2\n'), ev.FAIL, 'exit status 2')
                self.assertVerdict(case(gate, name, 'phase-c', late, check_out=fx.have(19)), ev.FAIL, 'lost or changed')

    def test_a_slow_restart_after_a_stop_for_memory_hides_no_loss(self):
        """Review 3, follow-up: G4 judges check.out also after a gap in restart.txt."""
        late = 'FAIL lifetime 1 did not exit within 15 s after SIGTERM (not killed)\n'
        for case in ('objects', 'payload', 'journal'):
            for change, verdict, text in (({}, ev.INCONCLUSIVE, 'did not end at a clean stop'),
                                          ({'found': 1}, ev.FAIL, 'are there after the restart'),
                                          ({'data_ok': False}, ev.FAIL, 'data differs after the restart')):
                with self.subTest(case=case, change=change):
                    shutil.rmtree(self.root / 'G4', True)
                    d = fx.attempt(self.root, 'G4', case, 1)
                    j = json.loads((d / 'attempt.json').read_text())
                    j.update(rc=1, acted={'check': 'phase-c'})
                    (d / 'attempt.json').write_text(json.dumps(j))
                    (d / 'restart.txt').write_text(late)
                    made = json.loads((d / 'check.out').read_text().split('RESULT ')[1])
                    lines = (d / 'check.out').read_text().split('RESULT ')[0]
                    (d / 'check.out').write_text(lines + 'RESULT ' + json.dumps({**made, **change}) + '\n')
                    fx.seal(d)
                    self.assertVerdict(self.judge(d), verdict, text)

    def test_two_bad_stops_and_good_repeats_are_no_pass(self):
        """The reviewer's evidence, as the driver records it."""
        for n in range(1, 6):
            d = fx.attempt(self.root, 'G8', 'open', n)
            if n < 3:
                j = json.loads((d / 'attempt.json').read_text())
                j.update(rc=1, why='the watchdog acted during acks: refused', acted={'acks': 'refused'})
                (d / 'attempt.json').write_text(json.dumps(j))
                (d / 'restart.txt').write_text(fx.RESTARTED.replace('exit status 0', 'exit status 2'))
                fx.seal(d)
        for case in ('clean', 'killed'):
            for n in range(1, 21):
                fx.attempt(self.root, 'G8', case, n)
        out = io.StringIO()
        self.assertEqual(ev.main(['evaluate', str(self.root), '--gate', 'G8'], out), 1, out.getvalue())
        self.assertIn('open FAIL: 3 of 3 passed, 2 failed', out.getvalue())


NOT_READY = 'FAIL lifetime /var/tmp/hfs-nfs7-x/v/life-2 not ready within 100 s (see its server.err)\n'
NO_ANSWER = '\nNO ANSWER rc=%d\n'
CHECKS = ('check.out', 'check.mountstats')
STAGE_REFUSED = '{"op":"stage","ok":false,"error":"mount.nfs: Stale file handle","record":{}}\n'


def ended(life=1, status='2', ready='yes'):
    """What guestgate-f3.sh's stop prints of a lifetime that nobody ended."""
    return 'ENDED BY ITSELF life=%s status=%s ready=%s\nno live lifetime\n' % (life, status, ready)


class TwoVerdicts(Case):
    """The verdict of one bad attempt, and of its gate after good repeats."""

    def both(self, gate, case, files, gone=(), rc=1, why='', acted=None):
        """(attempt, verdict of the gate): one bad attempt, then as many good
        ones as the gate needs."""
        shutil.rmtree(self.root / gate, True)
        (self.root / 'journal').unlink(missing_ok=True)
        d = fx.attempt(self.root, gate, case, 1)
        for name, text in files.items():
            (d / name).write_text(text)
        for name in gone:
            (d / name).unlink()
        j = json.loads((d / 'attempt.json').read_text())
        j.update(rc=rc, why=why, acted=acted or j['acted'])
        (d / 'attempt.json').write_text(json.dumps(j))
        fx.seal(d)
        for c, runs, _ in ev.TABLE[gate]:
            for n in range(1, runs + 1):
                fx.attempt(self.root, gate, c, n + (c == case))
        return self.judge(d), ev.judge_gate(self.root, gate, fx.RUN, fx.VALUES)['verdict']

    def fails(self, text, *args, **kw):
        a, gate = self.both(*args, **kw)
        self.assertVerdict(a, ev.FAIL, text)
        self.assertEqual(gate, ev.FAIL)

    def gap(self, text, *args, **kw):
        a, _ = self.both(*args, **kw)
        self.assertVerdict(a, ev.INCONCLUSIVE, text)


class ServerErrors(TwoVerdicts):
    """Review of the fill, F1 and F2: an error of the server that no workload could
    report is a FAIL, and good repeats do not hide it."""

    def test_the_table_of_the_review(self):
        never = 'the daemon did not start'
        for label, text, args in (
                ('1 dead before the last stop', 'ended by itself.*status 2', ('G1', 'mount', {'stop.txt': ended()}, (), 0)),
                ('2 after a kill and a restart', 'ended by itself', ('G3', 'kill', {'stop.txt': ended(2)}, (), 0)),
                ('3 after a clean restart', 'ended by itself', ('G9', 'between', {'stop.txt': ended(2)}, (), 0)),
                ('4 does not start', 'server.txt: FAIL lifetime', ('G1', 'mount', {'server.txt': NOT_READY, 'umount.txt': 'not mounted\n', 'stop.txt': ended(ready='no')}, ['basic.out'], 1, never)),
                ('5 refuses the first mount', 'mount.txt: FAIL mount', ('G1', 'mount', {'mount.txt': 'mount.nfs: access denied by server\nFAIL mount /x\n', 'umount.txt': 'not mounted\n'}, ['basic.out'], 1, 'mount a failed')),
                ('6 ESTALE after kill -9', 'mount.txt: FAIL mount', ('G3', 'kill', {'mount.txt': fx.MOUNTED + 'mount.nfs: Stale file handle\nFAIL mount /x\n'}, CHECKS, 1, 'mount a failed')),
                ('7 the full volume', 'mount.txt: FAIL mount', ('G4', 'payload', {'mount.txt': fx.MOUNTED + 'mount.nfs: Input/output error\nFAIL mount /x\n'}, CHECKS, 1, 'mount a failed')),
                ('8 after the loss of authority', 'server.txt: FAIL lifetime', ('G10', 'revoked', {'server.txt': fx.READY + NOT_READY}, CHECKS, 1, never)),
                ('9 podman gets EIO', 'pods: .*input/output error', ('G7', 'pods', {'pods.out': 'Error: statfs /var/tmp/x/mnt-a: input/output error\n' * 2}, ['avc.txt'], 1, 'pods gave no result (rc 1)')),
                ('10 nodemount is refused', 'nodemount.*Stale file handle', ('G8', 'clean', {'nm.txt': STAGE_REFUSED}, ['acks.out', 'restart.txt', 'record.json', *CHECKS], 1, 'nodemount did not mount')),
                ('11 fileid changed', 'fileid changed', ('G4', 'names', {'kernel.log': 'KERNLOG BEGIN\nkernel: NFS: server 172.31.254.1 error: fileid changed\nKERNLOG END rc=0\n'}, (), 0)),
                ('12 a readdir loop', 'readdir loop', ('G4', 'names', {'kernel.log': 'KERNLOG BEGIN\nkernel: NFS: directory /d contains a readdir loop.Please contact your server vendor.\nKERNLOG END rc=0\n'}, (), 0)),
                ('13 control', 'exit status 2', ('G1', 'mount', {'stop.txt': 'exit status 2\n'}, (), 0))):
            with self.subTest(label):
                self.fails(text, *args)

    def test_no_answer_stays_a_gap(self):
        """124 and 137 are the time limit, 255 is ssh."""
        for rc in (124, 137, 255):
            no = NO_ANSWER % rc
            for gate, case, files, gone in (
                    ('G1', 'mount', {'server.txt': no, 'umount.txt': 'not mounted\n', 'stop.txt': 'no live lifetime\n'}, ['basic.out', 'mount.txt']),
                    ('G1', 'mount', {'mount.txt': no, 'umount.txt': 'not mounted\n'}, ['basic.out']),
                    ('G10', 'revoked', {'server.txt': fx.READY + no, 'stop.txt': 'no live lifetime\n'}, CHECKS),
                    ('G8', 'clean', {'nm.txt': no}, ['acks.out', 'restart.txt', 'record.json', *CHECKS])):
                with self.subTest(gate=gate, rc=rc, files=sorted(files)):
                    self.gap('.', gate, case, files, gone)

    def test_a_lifetime_that_ended_by_itself(self):
        for gate, case in ALL_CASES:
            for status in ('0', '2', '137', 'unknown'):
                with self.subTest(gate=gate, case=case, status=status):
                    self.fails('ended by itself.*' + status, gate, case, {'stop.txt': ended(status=status)})
        # Also if refuse-all answers since then, and wherever it was found.
        self.fails('ended by itself', 'G2', 'ids', {'stop.txt': ended().splitlines(True)[0] + '+ kill -TERM 5\n'})
        self.fails('ended by itself', 'G8', 'open', {'restart.txt': ended() + fx.READY})
        self.fails('ended by itself', 'G3', 'kill', {'kill.txt': ended().splitlines(True)[0] + 'REFUSED no live nfs-serve\n'})
        self.fails('ended by itself', 'G10', 'revoked', {'dead.txt': ended()})

    def test_the_three_exceptions(self):
        """The start was never seen to work, an answer was lost, or a stop for memory."""
        for what, args, kw in (
                ('never ready', ('G1', 'mount', {'stop.txt': ended(ready='no')}), {}),
                ('the answer to the start was lost', ('G1', 'mount', {'server.txt': NO_ANSWER % 255, 'stop.txt': ended()}), {}),
                ('to the restart', ('G9', 'between', {'restart.txt': NO_ANSWER % 124, 'stop.txt': ended(2)}), {}),
                ('to the planned action', ('G3', 'kill', {'stop.txt': ended(2)}), {'acted': {'acks': 'lost'}}),
                ('memory', ('G4', 'journal', {'stop.txt': ended()}), {'acted': {'fill': 'phase-c'}})):
            with self.subTest(what):
                self.gap('ended by itself', *args, **kw)
        # Another call without an answer is no excuse.
        self.fails('ended by itself', 'G1', 'mount', {'umount.txt': NO_ANSWER % 124, 'stop.txt': ended()})

    def test_the_driver_saw_every_start_and_every_mount(self):
        for gate, case in ALL_CASES:
            for name, text in (('server.txt', 'ready lifetimes'), ('mount.txt', 'finished mount')):
                with self.subTest(gate=gate, case=case, file=name):
                    self.gap(text, gate, case, {name: '+ something\n'})
        self.gap('nodemount', 'G8', 'killed', {'nm.txt': '+ something\n'})

    def test_g7_the_server_was_asked(self):
        self.gap('WRITE', 'G7', 'pods', {'pods.mountstats': fx.mountstats()})

    def test_the_report_names_the_attempts_that_were_stopped_for_memory(self):
        """The gate can still pass with such an attempt; whoever reads it must see it."""
        self.both('G4', 'journal', {}, acted={'fill': 'phase-c'})
        out = io.StringIO()
        ev.main(['evaluate', str(self.root), '--gate', 'G4'], out)
        self.assertIn('stopped for memory: journal-01', out.getvalue())
        out = io.StringIO()
        ev.main(['evaluate', str(self.root), '--gate', 'G4', '--json'], out)
        cases = {c['case']: c for c in json.loads(out.getvalue())['gates'][0]['cases']}
        self.assertEqual((cases['journal']['stopped_for_memory'], cases['names']['stopped_for_memory']), (['journal-01'], []))


class WhoseFault(TwoVerdicts):
    """Batch review 8, B1, N1 to N4: an error of the server is never repeated away, and
    one of the guest or of podman is not the server's."""

    def test_a_mapped_file_of_g9_gives_sigbus(self):
        """SQLite maps wal.db-shm from the mount."""
        for case in ('between', 'during', 'killed'):
            for name, kind in (('sqlite', 'sqlite'), ('check', 'sqlite-check'), ('fresh', 'sqlite-check')):
                with self.subTest(case=case, workload=name):
                    files, why = {name + '.out': 'PROGRESS %s 1 op ok 1.5\n' % kind}, name + ' gave no result (rc 135)'
                    self.fails('%s ended by SIGBUS' % name, 'G9', case, files, why=why)
                    self.gap('.', 'G9', case, files, why=why, acted={name: 'phase-c'})
                    # 124 is the time limit, and another workload has no file mapped.
                    self.gap('.', 'G9', case, files, why=why.replace('135', '124'))

    def test_a_stop_for_memory_explains_a_sigbus_of_g5(self):
        files, why = {'mmap.out': 'PROGRESS mmap 1 op ok 1.5\n'}, 'mmap gave no result (rc 135)'
        self.fails('SIGBUS', 'G5', 'mmap', files, why=why)
        self.gap('SIGBUS', 'G5', 'mmap', files, why=why, acted={'mmap': 'phase-c'})

    def test_a_pod_that_podman_did_not_start(self):
        error = 'Error: crun: executable file `sh` not found in $PATH\n'
        waits = 'POD a START\nPOD a FAIL round 1: nothing from b after 60 s\n'
        self.gap('pod b was not started', 'G7', 'pods', {'pods.out': error + waits})
        # b was there and wrote nothing, or what it wrote did not come to a.
        for line in ('POD b START\n', 'PROGRESS pods-b 1 round ok 3.1\n', 'POD b FAIL round 1: write: Input/output error\n'):
            self.fails('nothing from b', 'G7', 'pods', {'pods.out': line + waits})
        # The mount's error in podman's own words stays the server's; the image store's is not.
        self.fails('mnt-a: input', 'G7', 'pods', {'pods.out': 'Error: statfs /var/tmp/x/mnt-a: input/output error\n' + waits})
        self.gap('.', 'G7', 'pods', {'pods.out': 'Error: open /var/lib/containers/storage/x: input/output error\n' + waits})

    def test_the_guests_own_full_disk(self):
        good = {'integrity': 'ok', 'rows': 500}
        out = lambda **f: {'check.out': fx.log('sqlite-check', 5, ok=False, **dict(good, **f))}
        self.gap("the guest's own /var/tmp: ENOSPC", 'G9', 'between', out(local='ENOSPC', direct_integrity=None, direct_rows=None))
        self.gap("the guest's own /var/tmp", 'G9', 'between', out(direct_integrity='database or disk is full', direct_rows=-1))
        # What the server says of its own files counts all the same.
        self.fails('integrity_check says database', 'G9', 'between', out(local='ENOSPC', integrity='database disk image is malformed', rows=-1))
        self.fails('says database or disk is full', 'G9', 'between', out(integrity='database or disk is full', rows=-1, direct_integrity='ok', direct_rows=500))
        self.fails('ENOSPC', 'G9', 'between', {'check.out': fx.log('sqlite-check', 1, ok=False, error='ENOSPC')})
        self.gap('no space', 'G8', 'clean', {'nm.txt': STAGE_REFUSED.replace('mount.nfs: Stale file handle', 'write /var/tmp/x/nm/state/r.new: no space left on device')})

    def test_an_error_after_the_dead_man_acted_names_it(self):
        line = '2027-01-01T%s:30Z g3-kill-01 dead-man: no heartbeat for 121 s\n'
        eio = {'acks.out': fx.acks(20, 60, ok=False, errors=['EIO'])}
        for when, named in (('10:00', True), ('09:00', False)):
            a, _ = self.both('G3', 'kill', dict(eio, **{'daemon.log': '== watchdog.log\n' + line % when + 'LOGS END\n'}))
            self.assertVerdict(a, ev.FAIL, 'did not go on')
            self.assertEqual(any('EIO' in f and 'dead-man' in f and 'no heartbeat for 121 s' in f for f in a.fails), named, a.fails)
            self.assertEqual('dead_man' in a.facts, named)

    # Four rules of tb5 that no test held.
    def test_a_remove_that_was_refused_is_not_back(self):
        f = json.loads(fx.files_of('G4', 'objects')['fill.out'].splitlines()[-1][7:])
        self.assertTrue(f['remove_ok'])
        files = {'fill.out': fx.log('fill', 3585, ok=False, kind='objects', made=3584, error='ENOSPC', remove_ok=False),
                 'check.out': fx.log('fill-check', 3, ok=False, kind='objects', found=2866, data_ok=True, gone_ok=False, remove_ok=True)}
        a, _ = self.both('G4', 'objects', files)
        self.assertVerdict(a, ev.FAIL, 'refused a remove before the restart')
        self.assertNotIn('is back', ' '.join(a.fails))

    def test_the_first_error_of_g10_may_come_during_the_action(self):
        """From its begin on: the answer to the driver may come later than the EIO."""
        span = fx.planned('G10', 'revoked')
        out = fx.files_of('G10', 'revoked')['acks.out']
        at = lambda t: {'acks.out': re.sub('"error_at": [0-9.]+', '"error_at": %.3f' % t, out)}
        a, gate = self.both('G10', 'revoked', at(span['from'] + 0.1), (), 0)
        self.assertEqual((a.verdict(), gate), (ev.PASS, ev.PASS), a.fails + a.gaps)
        self.fails('before the authority was gone', 'G10', 'revoked', at(span['from'] - 0.05), (), 0)

    def test_eacces_is_no_refusal_of_g10(self):
        out = fx.files_of('G10', 'revoked')['acks.out']
        self.fails('the writer ended with EACCES', 'G10', 'revoked', {'acks.out': out.replace('"errors": ["EIO"]', '"errors": ["EACCES"]')}, (), 0)
        self.fails('list ended with', 'G10', 'revoked', {'acks.out': out.replace('"list": ["EIO", "EIO", "EIO"]', '"list": ["EIO", "EACCES", "EIO"]')}, (), 0)


class Logs(Case):
    """RESULT and PROGRESS lines of a workload."""

    def test_cut_doubled_or_mixed_logs(self):
        first = 'PROGRESS basic 1 op ok 1.5\n'
        for what, change in {
                'a line lost': lambda t: t.replace(first, ''),
                'a line twice': lambda t: first + t,
                'another workload': lambda t: t.replace('basic', 'put'),
                'two results': lambda t: t + t.splitlines()[-1] + '\n',
                'text after the result': lambda t: t + 'PROGRESS basic 8 op ok 1.5\n',
                'NaN': lambda t: t.replace('"operations": 7', '"operations": NaN'),
                'negative': lambda t: t.replace('"operations": 7', '"operations": -7'),
                'a truth value as number': lambda t: t.replace('"operations": 7', '"operations": true'),
                'a key twice': lambda t: t.replace('"ok": true', '"ok": false, "ok": true'),
                'ok is a word': lambda t: t.replace('"ok": true', '"ok": "true"')}.items():
            with self.subTest(what=what):
                shutil.rmtree(self.root / 'G1', True)
                self.assertVerdict(self.edit('G1', 'mount', 'basic.out', change), ev.INCONCLUSIVE, 'basic.out')

    def test_a_refused_workload_measured_nothing(self):
        self.assertVerdict(self.result_edit('G1', 'mount', 'basic.out', ok=False, refused='not on NFS'), ev.INCONCLUSIVE, 'refused to run')

    def test_a_failed_workload_fails(self):
        self.assertVerdict(self.result_edit('G1', 'mount', 'basic.out', ok=False, error='EIO'), ev.FAIL, 'EIO')


class G1toG7(Case):
    def test_g1(self):
        self.assertVerdict(self.result_edit('G1', 'mount', 'basic.out', read_sha256='0' * 64), ev.FAIL, 'differs')
        for n, (fields, text) in enumerate((({'kernel_vendor': 'ELRepo'}, 'not stock'), ({'foreign_modules': ['zfs']}, 'zfs'), ({'tainted': 4096}, 'taint'))):
            shutil.rmtree(self.root / 'G1', True)
            self.assertVerdict(self.json_edit('G1', 'mount', 'facts-after.json', **fields), ev.FAIL, text)
        shutil.rmtree(self.root / 'G1', True)
        self.assertVerdict(self.json_edit('G1', 'mount', 'facts-after.json', modules_loaded=0), ev.INCONCLUSIVE, 'modules_loaded')

    def test_g2(self):
        checks = {k: True for k in ev.IDS}
        self.assertVerdict(self.result_edit('G2', 'ids', 'ids.out', checks=dict(checks, **{'other-read-denied': False})), ev.FAIL, 'other-read-denied')
        checks.pop('group-read')
        shutil.rmtree(self.root / 'G2')
        self.assertVerdict(self.result_edit('G2', 'ids', 'ids.out', checks=checks), ev.INCONCLUSIVE, 'not all')

    def test_g2_owners(self):
        """The recorded owners decide, not the client's own verdict."""
        broken = (({'created_owner': (20001, 30001, '0644')}, 'created-owner: is 20001:30001 0644, not 20001:0 0644'),
                  ({'created_group': (20001, 30001, '0644')}, 'created-group: is 20001:30001'),
                  ({'created_setgid': (0, 30002, '0644')}, 'created-setgid: is 0:30002'),
                  ({'created_setgid_dir': (20001, 30002, '0755')}, 'created-setgid-dir: is 20001:30002 0755, not 20001:30002 2755'),
                  ({'chown': (20001, 30001, '0640')}, 'chown: is 20001:30001'))
        for changed, text in broken:
            with self.subTest(text):
                shutil.rmtree(self.root / 'G2', True)
                self.assertVerdict(self.result_edit('G2', 'ids', 'ids.out', owners=fx.owners(**changed)), ev.FAIL, text)
        none = fx.owners()
        none['created-group'] = {'error': 'EACCES'}
        shutil.rmtree(self.root / 'G2')
        self.assertVerdict(self.result_edit('G2', 'ids', 'ids.out', owners=none), ev.FAIL, 'created-group: not created, EACCES')

    def test_g2_an_owner_that_was_not_recorded_is_no_pass(self):
        some = fx.owners()
        some.pop('created-setgid')
        no_gid, no_mode = fx.owners(), fx.owners()
        del no_gid['created-group']['gid']
        no_mode['created-group']['mode'] = 420
        for owners, text in ((None, 'not all 5 owners'), (some, 'not all 5 owners'), (no_gid, 'gid is missing'), (no_mode, 'has no mode')):
            with self.subTest(text):
                shutil.rmtree(self.root / 'G2', True)
                self.assertVerdict(self.result_edit('G2', 'ids', 'ids.out', owners=owners), ev.INCONCLUSIVE, text)

    def test_g3_a_lost_or_changed_record(self):
        lost = 'HAVE sync 10 %s\n' % fx.sha('rec10')
        def drop(t):
            return t.replace(lost, '').replace('"records": 60', '"records": 59')
        self.assertVerdict(self.edit('G3', 'kill', 'check.out', drop), ev.FAIL, "1 of 60 acknowledged records are lost")
        shutil.rmtree(self.root / 'G3')
        self.assertVerdict(self.edit('G3', 'kill', 'check.out', lambda t: t.replace(lost, 'HAVE sync 10 %s\n' % ('0' * 64))), ev.FAIL, 'lost or changed')

    def test_g3_no_kill_no_verdict(self):
        for text in ('KILLED pid=4711 life=1 status=0\n', 'nothing\n', fx.KILLED * 2):
            shutil.rmtree(self.root / 'G3', True)
            self.assertVerdict(self.edit('G3', 'kill', 'kill.txt', text), ev.INCONCLUSIVE, 'SIGKILL')

    def test_g3_a_writer_that_got_an_error(self):
        self.assertVerdict(self.result_edit('G3', 'kill', 'acks.out', ok=False, errors=['EIO'], planned=80), ev.FAIL, 'did not go on')

    def test_g3_only_one_kind_of_write(self):
        def only_sync(t):
            return re.sub(r'ACK fsync (\d+)', lambda m: 'ACK sync %s' % m[1], t)
        self.assertVerdict(self.edit('G3', 'kill', 'acks.out', only_sync), ev.INCONCLUSIVE, 'not both')

    def test_g4_a_short_listing_is_a_failure(self):
        steps = [fx.listing('create', 1500), fx.listing('rename', 1500), fx.listing('link', 1600), fx.listing('unlink', 1300)]
        steps[1].update(listed=1498, unique=1498, missing=2)
        self.assertVerdict(self.result_edit('G4', 'names', 'names.out', ok=False, listings=steps), ev.FAIL, 'short listing')
        steps[1].update(missing=0)
        shutil.rmtree(self.root / 'G4')
        self.assertVerdict(self.result_edit('G4', 'names', 'names.out', listings=steps), ev.INCONCLUSIVE, 'contradict')
        steps[1].update(listed=1501, unique=1500)
        shutil.rmtree(self.root / 'G4')
        self.assertVerdict(self.result_edit('G4', 'names', 'names.out', listings=steps), ev.FAIL, 'listed twice')

    def test_g4_a_step_that_was_not_compared(self):
        self.assertVerdict(self.result_edit('G4', 'names', 'names.out', listings=[fx.listing('create', 1500)]), ev.INCONCLUSIVE, 'not all')

    def test_g4_budgets(self):
        self.assertVerdict(self.result_edit('G4', 'objects', 'fill.out', error=None), ev.INCONCLUSIVE, 'was not exhausted')
        # A volume that never refuses can let a file go too.
        self.assertVerdict(self.result_edit('G4', 'payload', 'fill.out', error=None, ok=False, remove_ok=False), ev.FAIL, 'refused a remove')
        self.assertVerdict(self.result_edit('G4', 'payload', 'check.out', ok=False, gone_ok=False), ev.FAIL, 'is back')
        self.assertVerdict(self.edit('G4', 'payload', 'restart.txt', 'exit status 0\nFAIL lifetime not ready within 15 s\n'), ev.FAIL, 'did not start again')
        self.assertVerdict(self.result_edit('G4', 'journal', 'check.out', found=51), ev.FAIL, '51 of 52')

    def refused_after(self, case, made, stats=None, **files):
        """A volume that refused after `made`, with all that this one kept."""
        shutil.rmtree(self.root / 'G4', True)
        d = fx.attempt(self.root, 'G4', case, 1)
        kept = made if case == 'journal' else made - 1
        texts = {'fill.out': fx.log('fill', made + 1, kind=case, made=made, error='ENOSPC', remove_ok=True), 'fill.mountstats': stats or fx.filled(case, made),
                 'check.mountstats': fx.mountstats(99, 99 << 20, READDIRPLUS=9),
                 'check.out': fx.log('fill-check', 3, kind=case, found=kept, data_ok=True, gone_ok=True, remove_ok=True),
                 **{k.replace('_', '.'): v for k, v in files.items()}}
        for name, text in texts.items():
            (d / name).write_text(text)
        fx.seal(d)
        return self.judge(d)

    def test_g4_historical_build(self):
        stored = REPO / 'docs/lab/results/20261223-guest-gate-r9'
        out = io.StringIO()
        self.assertEqual(ev.main(['evaluate', str(stored)], out), 0, out.getvalue())
        _, old = ev.load_plan(stored)
        # A different run of that build has the same narrow window.
        for made, want in ((2838, ev.FAIL), (2839, ev.PASS), (2895, ev.PASS),
                           (2896, ev.FAIL), (3584, ev.FAIL)):
            with self.subTest(made=made):
                self.refused_after('objects', made)
                a = ev.judge(self.root, 'G4', 'objects-01', old, fx.RUN)
                self.assertEqual(a.verdict(), want, a.as_dict())

    def test_g4_partial_historical_identity(self):
        stored = REPO / 'docs/lab/results/20261223-guest-gate-r9'
        _, old = ev.load_plan(stored)
        for field in ('HOMELABFS_COMMIT', 'HOMELABFS_SHA256'):
            for value in (None, '', old[field]):
                with self.subTest(field=field, value=value), self.assertRaises(ev.Gap):
                    ev.file_operations(dict(fx.VALUES, **{field: value}))

    def test_g4_program_must_be_identified(self):
        self.refused_after('objects', 3584)
        plan = json.loads((self.root / 'plan.json').read_text())
        for artifacts in (None, {}, [], {'homelabfs': 'cd' * 32}):
            with self.subTest(artifacts=artifacts):
                text = json.dumps(dict(plan, artifacts=artifacts))
                (self.root / 'plan.json').write_text(text)
                (self.root / 'plan.sha256').write_text(fx.sha(text))
                out = io.StringIO()
                self.assertEqual(ev.main(['attempt', str(self.root), 'G4', 'objects-01'], out), 3, out.getvalue())
                self.assertIn('homelabfs', out.getvalue())

    def test_g4_the_rehearsal_of_2c5(self):
        """Measured on Linux with the daemon of 1ec3769c: one CREATE more than files, refused, and a SETATTR a file. There a
        file took 5 of 14,336 operations, 2,867 files; since 8m5 it takes 4, and the old number says that something else took room."""
        self.assertEqual(self.refused_after('objects', 3584, fx.mountstats(CREATE=3585, SETATTR=3584)).verdict(), ev.PASS)
        self.assertVerdict(self.refused_after('objects', 2867, fx.mountstats(CREATE=2868, SETATTR=2867)), ev.FAIL, 'too early or too late')
        for case, made in (('payload', 64), ('journal', 52)):
            self.assertEqual(self.refused_after(case, made).verdict(), ev.PASS)

    def test_g4_a_volume_that_stops_too_early_or_too_late(self):
        for case, bad in (('objects', (1, 1500, 2895, 3548, 3620, 3800, 4095)), ('payload', (12, 62, 65, 79)), ('journal', (12, 50, 54, 79))):
            for made in bad:
                with self.subTest(case=case, made=made):
                    self.assertVerdict(self.refused_after(case, made), ev.FAIL, 'too early or too late')
        for case, good in (('objects', (3549, 3619)), ('payload', (63, 64)), ('journal', (51, 53))):
            for made in good:
                with self.subTest(case=case, made=made):
                    self.assertEqual(self.refused_after(case, made).verdict(), ev.PASS)

    def test_g4_the_refused_call_may_be_the_setattr(self):
        self.assertVerdict(self.refused_after('objects', 1500, fx.mountstats(CREATE=1501, SETATTR=1501)), ev.FAIL, 'too early or too late')

    def test_g4_a_volume_that_never_refuses(self):
        for case, made in (('objects', 4200), ('payload', 80), ('journal', 80)):
            stats = fx.mountstats(CREATE=made, SETATTR=made) if case == 'objects' else None
            a = self.refused_after(case, made, stats, fill_out=fx.log('fill', made, kind=case, made=made, error=None))
            self.assertVerdict(a, ev.FAIL, 'too early or too late')

    def test_g4_the_window_is_only_for_the_calls_and_the_volume_it_is_made_of(self):
        for stats in (fx.mountstats(CREATE=1501, SETATTR=9000), fx.mountstats(CREATE=9000, SETATTR=1500)):
            self.assertVerdict(self.refused_after('objects', 1500, stats), ev.INCONCLUSIVE, 'operations')
        self.assertVerdict(self.refused_after('payload', 30, fx.mountstats(WRITE=9000, CREATE=31, sent=31 << 20)), ev.INCONCLUSIVE, 'operations')
        self.assertVerdict(self.refused_after('payload', 30, server_txt=fx.READY.replace('67108864', '16777216')), ev.INCONCLUSIVE, 'filled volume')

    def ended_after_fill(self, case, made, error, **fields):
        """The driver or the network ended the attempt before the restart."""
        fill = fx.log('fill', made + 1, ok=error == 'ENOSPC', kind=case, made=made, error=error, **fields)
        self.refused_after(case, made, fill_out=fill)
        d = self.root / 'G4' / (case + '-01')
        for name in ('restart.txt', 'check.out', 'check.mountstats'):
            (d / name).unlink()
        frame = json.loads((d / 'attempt.json').read_text())
        (d / 'attempt.json').write_text(json.dumps(dict(frame, rc=1, why='ssh')))
        fx.seal(d)
        return self.judge(d)

    def test_g4_an_error_of_the_server_is_a_failure_also_without_a_check(self):
        """Follow-up review of ac5f098c, E1."""
        for case, made in (('objects', 1500), ('payload', 30), ('journal', 20)):
            for error in ('EIO', 'ESTALE', 'EDQUOT'):
                with self.subTest(case=case, error=error):
                    self.assertVerdict(self.ended_after_fill(case, made, error), ev.FAIL, 'ended with ' + error)
                    shutil.rmtree(self.root / 'G4', True)
                    self.assertVerdict(self.memory_stop('G4', case, 'fill', error=error, remove_ok=KeyError), ev.INCONCLUSIVE, 'ended with ' + error)

    def test_g4_too_early_is_a_failure_also_without_a_restart(self):
        for case, made in (('objects', 1500), ('payload', 30), ('journal', 20)):
            with self.subTest(case=case):
                self.assertVerdict(self.ended_after_fill(case, made, 'ENOSPC', remove_ok=True), ev.FAIL, 'too early or too late')
        for case, made in (('objects', 3584), ('payload', 64), ('journal', 52)):
            self.assertVerdict(self.ended_after_fill(case, made, 'ENOSPC', remove_ok=True), ev.INCONCLUSIVE, 'restart.txt is missing')
        self.assertVerdict(self.edit('G4', 'names', 'names.out', lambda t: t), ev.PASS)
        shutil.rmtree(self.root / 'G4', True)
        self.assertVerdict(self.edit('G4', 'objects', 'server.txt', None), ev.INCONCLUSIVE, 'server.txt is missing')

    def test_g4_the_full_volume_lets_a_file_go(self):
        for case in ('objects', 'payload', 'journal'):
            with self.subTest(case=case):
                shutil.rmtree(self.root / 'G4', True)
                self.assertVerdict(self.result_edit('G4', case, 'fill.out', ok=False, remove_ok=False), ev.FAIL, 'refused a remove before the restart')
                shutil.rmtree(self.root / 'G4', True)
                self.assertVerdict(self.result_edit('G4', case, 'fill.out', remove_ok=KeyError), ev.INCONCLUSIVE, 'fill: remove_ok')
                shutil.rmtree(self.root / 'G4', True)
                self.assertVerdict(self.result_edit('G4', case, 'check.out', ok=False, gone_ok=False), ev.FAIL, 'is back after it')

    def test_g4_the_journal_and_no_other_budget_was_exhausted(self):
        def journal(name, change):
            shutil.rmtree(self.root / 'G4', True)
            return self.edit('G4', 'journal', name, change)
        self.assertVerdict(journal('restart.txt', fx.RESTARTED), ev.INCONCLUSIVE, 'other settings')
        # 4 KiB calls use up the operations at the same time as the bytes.
        self.assertVerdict(journal('fill.mountstats', fx.mountstats(WRITE=13400, CREATE=1, sent=53 << 20)), ev.INCONCLUSIVE, 'operations')
        self.assertVerdict(journal('fill.mountstats', fx.mountstats(WRITE=848, CREATE=1, sent=20 << 20)), ev.INCONCLUSIVE, 'were sent')
        self.assertVerdict(journal('fill.mountstats', None), ev.INCONCLUSIVE, 'fill.mountstats is missing')

    def test_g4_the_small_volume_is_only_for_the_journal(self):
        self.assertVerdict(self.edit('G4', 'payload', 'restart.txt', fx.SMALL), ev.INCONCLUSIVE, 'other settings')

    def test_g4_other_settings_after_the_restart(self):
        self.assertVerdict(self.edit('G4', 'objects', 'restart.txt', lambda t: t.replace('67108864', '134217728')), ev.INCONCLUSIVE, 'other settings')

    def test_g4_refuse_all_is_no_restart(self):
        self.assertVerdict(self.edit('G4', 'objects', 'restart.txt', lambda t: t.replace('"refuse_all":false', '"refuse_all":true')), ev.INCONCLUSIVE, 'does not serve')

    def test_g5(self):
        self.assertVerdict(self.result_edit('G5', 'mmap', 'mmap.out', msync_ms=[180.0] * 7 + [3000.1]), ev.FAIL, 'limit 3000')
        # A page that the server does not give kills the workload: no RESULT.
        for rc, want in (('135', ev.FAIL), ('255', ev.INCONCLUSIVE)):
            shutil.rmtree(self.root / 'G5')
            d = fx.attempt(self.root, 'G5', 'mmap', 1)
            (d / 'mmap.out').write_text('PROGRESS mmap 1 create ok 3.1\n')
            frame = json.loads((d / 'attempt.json').read_text())
            (d / 'attempt.json').write_text(json.dumps(dict(frame, rc=1, why='mmap gave no result (rc %s)' % rc)))
            fx.seal(d)
            self.assertVerdict(self.judge(d), want, 'SIGBUS' if want == ev.FAIL else '0 RESULT')
        for bad in ([180.0] * 7, [180.0] * 7 + [0], [180.0] * 7 + [None], None):
            shutil.rmtree(self.root / 'G5')
            self.assertVerdict(self.result_edit('G5', 'mmap', 'mmap.out', msync_ms=bad), ev.INCONCLUSIVE, '.')

    def test_g6(self):
        self.assertVerdict(self.result_edit('G6', 'locks', 'locks.out', ok=False, conflicts={'flock': True, 'fcntl': False}), ev.FAIL, 'fcntl')
        shutil.rmtree(self.root / 'G6')
        self.assertVerdict(self.result_edit('G6', 'locks', 'locks.out', conflicts={'flock': True}), ev.INCONCLUSIVE, 'both kinds')

    def test_g7(self):
        self.assertVerdict(self.edit('G7', 'pods', 'avc.txt', 'AVC count=2 rc=0 control=2\n'), ev.FAIL, '2 SELinux')
        for name, change, want, text in (
                ('avc.txt', 'AVC count=0 rc=1 control=2\n', ev.INCONCLUSIVE, 'audit'),
                ('avc.txt', 'AVC count=0 rc=0\n', ev.INCONCLUSIVE, 'audit'),
                ('avc.txt', 'AVC count=0 rc=0 control=0\n', ev.INCONCLUSIVE, 'positive control'),
                ('avc.txt', 'AVC count=0 rc=0 control=1\n', ev.INCONCLUSIVE, 'positive control'),
                ('pods.out', lambda t: t.replace('container_t', 'spc_t'), ev.INCONCLUSIVE, 'not confined'),
                ('pods.out', lambda t: t.replace('c30,c39', 'c10,c19'), ev.INCONCLUSIVE, 'same SELinux label'),
                ('pods.out', lambda t: t + 'POD b FAIL round 3: Permission denied\n', ev.FAIL, 'Permission denied'),
                # The end of pod a is missing: that hides nothing of pod b.
                ('pods.out', lambda t: t.replace('POD a DONE', 'POD a GONE') + 'POD b FAIL round 3: write: Input/output error\n', ev.FAIL, 'Input/output'),
                ('pods.out', lambda t: t.replace('POD b DONE', 'POD b GONE'), ev.INCONCLUSIVE, 'pod b did not finish')):
            shutil.rmtree(self.root / 'G7')
            self.assertVerdict(self.edit('G7', 'pods', name, change), want, text)


class G8Umounts(Case):
    def fresh(self):
        shutil.rmtree(self.root / 'G8', True)

    def test_after_a_clean_stop_only_the_first_try_counts(self):
        self.assertVerdict(self.wait_edit('clean', attempts=2, done_ns=11 * 10**8, gone_ns=12 * 10**8, defect='umount-retry-after-clean-stop'), ev.FAIL, 'retry after a clean stop')
        self.fresh()
        self.assertVerdict(self.wait_edit('clean', attempts=2), ev.FAIL, 'first umount did not work')

    def test_after_a_kill_retries_inside_15_s_pass(self):
        a = self.wait_edit('killed', attempts=4, done_ns=33 * 10**8, gone_ns=34 * 10**8)
        self.assertVerdict(a, ev.PASS)
        self.assertEqual((a.facts['attempts'], a.facts['done_s']), (4, 3.3))

    def test_a_proven_overrun_fails(self):
        self.assertVerdict(self.wait_edit('killed', attempts=15, done_ns=18 * 10**9, gone_ns=19 * 10**9, overrun=True), ev.FAIL, 'more than 15 s')
        self.fresh()
        # Also if the record forgot to say so.
        self.assertVerdict(self.wait_edit('killed', attempts=15, done_ns=18 * 10**9, gone_ns=19 * 10**9), ev.FAIL, 'more than 15 s')
        self.fresh()
        self.assertVerdict(self.wait_edit('killed', attempts=15, done_ns=0, gone_ns=0, gave_up_ns=15 * 10**9, outcome='busy', overrun=True), ev.FAIL, 'gave up')

    def test_unproven_and_unconfirmed_are_inconclusive(self):
        self.assertVerdict(self.wait_edit('killed', attempts=9, done_ns=18 * 10**9, gone_ns=19 * 10**9, overrun=True, overrun_unproven=True), ev.INCONCLUSIVE, 'neither kept nor broken')
        self.fresh()
        self.assertVerdict(self.wait_edit('killed', unconfirmed_attempts=1), ev.INCONCLUSIVE, '1 unconfirmed')

    def test_a_late_page_is_no_overrun(self):
        a = self.wait_edit('killed', gone_ns=28 * 10**9)
        self.assertVerdict(a, ev.PASS)
        self.assertEqual(a.facts['gone_s'], 28.0)

    def test_waits_that_prove_nothing(self):
        for fields, text in (({'window': False}, 'new authority'), ({'server_stop': 'unknown'}, 'killed stop'), ({'attempts': 0}, 'did not end'),
                             ({'done_ns': 0}, 'did not end'), ({'outcome': 'pending'}, 'did not end'), ({'gone_ns': 0}, 'superblock'),
                             ({'gone_ns': None}, 'superblock'), ({'done_ns': -5}, 'impossible'), ({'attempts': 400}, 'impossible'),
                             ({'attempts': '1'}, 'no number'), ({'overrun': 'no'}, 'truth value')):
            with self.subTest(fields=fields):
                self.fresh()
                self.assertVerdict(self.wait_edit('killed', **fields), ev.INCONCLUSIVE, text)

    def test_a_record_of_another_attempt(self):
        for change in ({'id': {'volume': 'g8-clean', 'view': 'gate', 'stage': 1}}, {'id': {'volume': 'g8-killed', 'view': 'gate', 'stage': 2}}, {'id': None}):
            self.fresh()
            self.assertVerdict(self.json_edit('G8', 'killed', 'record.json', **change), ev.INCONCLUSIVE, 'another attempt')

    def test_no_wait_or_two(self):
        for waits in ([], fx.record('killed')['waits'] * 2, None):
            self.fresh()
            self.assertVerdict(self.json_edit('G8', 'killed', 'record.json', waits=waits), ev.INCONCLUSIVE, 'waits, not one')

    def test_the_log_alone_is_not_enough(self):
        self.fresh()
        self.assertVerdict(self.edit('G8', 'killed', 'record.json', None), ev.INCONCLUSIVE, 'record.json is missing')

    def test_the_root_that_cannot_be_read(self):
        for case in ('clean', 'killed'):
            self.fresh()
            d = fx.attempt(self.root, 'G8', case, 1)
            for name in ('acks.out', 'check.out', 'record.json', 'check.mountstats'):
                (d / name).unlink()
            (d / 'root-id.out').write_text(fx.log('root-id', 0, ok=False, error='EIO'))
            fx.seal(d)
            self.assertVerdict(self.judge(d), ev.FAIL, 'root-id failed: EIO')

    def test_data_lost_in_a_run_with_a_good_umount(self):
        self.assertVerdict(self.edit('G8', 'killed', 'check.out', lambda t: t.replace(fx.sha('rec4'), '0' * 64)), ev.FAIL, 'lost or changed')


class G9G10(Case):
    def test_g9(self):
        self.assertVerdict(self.result_edit('G9', 'during', 'fresh.out', rows=490, ok=False), ev.FAIL, '490 of 500')
        self.assertVerdict(self.result_edit('G9', 'killed', 'check.out', integrity='row 3 missing', ok=False), ev.FAIL, 'row 3')
        self.assertVerdict(self.result_edit('G9', 'between', 'check.out', integrity=KeyError), ev.INCONCLUSIVE, 'no integrity check')
        # A damaged log of the old mount hides nothing of the new one.
        d = fx.attempt(self.root, 'G9', 'between', 2)
        (d / 'check.out').write_text('PROGRESS')
        (d / 'fresh.out').write_text(fx.log('sqlite-check', 5, ok=False, integrity='ok', rows=490, direct_integrity='ok', direct_rows=490))
        fx.seal(d)
        self.assertVerdict(self.judge(d), ev.FAIL, '490 of 500')

    def test_g10_a_probe_that_worked(self):
        for probe in ev.PROBES:
            shutil.rmtree(self.root / 'G10', True)
            probes = {p: ['EIO'] * 3 for p in ev.PROBES}
            probes[probe] = ['EIO', 'ok', 'EIO']
            self.assertVerdict(self.result_edit('G10', 'stopped', 'acks.out', probes=probes), ev.FAIL, probe + ' worked 1 times')

    def test_g10_the_directory_below(self):
        a = self.edit('G10', 'stopped', 'below.txt', lambda t: t.replace('BELOW after names=BELOW-MARKER', 'BELOW after names=BELOW-MARKER,probe-new'))
        self.assertVerdict(a, ev.FAIL, 'changed')
        self.assertVerdict(self.edit('G10', 'revoked', 'below.txt', lambda t: t.split('BELOW after')[0]), ev.INCONCLUSIVE, 'before and after')

    def test_g10_no_probe_or_another_error(self):
        self.assertVerdict(self.result_edit('G10', 'revoked', 'acks.out', probes={}), ev.INCONCLUSIVE, 'not probed')
        self.assertVerdict(self.result_edit('G10', 'stopped', 'acks.out', errors=['ENOSPC']), ev.FAIL, 'ended with ENOSPC')
        self.assertVerdict(self.result_edit('G10', 'stopped', 'acks.out', errors=['ESTALE']), ev.INCONCLUSIVE, 'not EIO')
        self.assertVerdict(self.result_edit('G10', 'stopped', 'acks.out', errors=[]), ev.INCONCLUSIVE, 'not EIO')
        probes = {p: ['EIO'] * 3 for p in ev.PROBES}
        self.assertVerdict(self.result_edit('G10', 'stopped', 'acks.out', probes=dict(probes, create=['EIO', 'ESTALE', 'EIO'])), ev.PASS)
        self.assertVerdict(self.result_edit('G10', 'stopped', 'acks.out', probes=dict(probes, create=['EIO', 'ENOSPC', 'EIO'])), ev.FAIL, "create ended with")

    def test_g10_a_stop_for_memory_during_the_check(self):
        for case in ('revoked', 'stopped'):
            shutil.rmtree(self.root / 'G10', True)
            self.result_edit('G10', case, 'check.out', ok=False, error='EIO', probe_files=KeyError, records=KeyError)
            for acted, want in (('phase-c', ev.INCONCLUSIVE), ('none', ev.FAIL)):
                d = self.root / 'G10' / (case + '-01')
                frame = json.loads((d / 'attempt.json').read_text())
                (d / 'attempt.json').write_text(json.dumps(dict(frame, acted={'check': acted}, rc=1)))
                fx.seal(d)
                self.assertVerdict(self.judge(d), want, 'check failed: EIO')

    def test_g10_refuse_all_by_the_watchdog_is_planned_only_when_stopped(self):
        self.assertVerdict(self.json_edit('G10', 'stopped', 'attempt.json', acted={'acks': 'nodaemon'}), ev.PASS)
        self.assertVerdict(self.json_edit('G10', 'revoked', 'attempt.json', acted={'acks': 'nodaemon'}), ev.FAIL, 'watchdog')


class BothSides(Case):
    """B6: acknowledged operations before and after the planned action, by
    Rocky's clock."""
    RESTARTS = (('G3', 'kill', 'acks'), ('G8', 'open', 'acks'), ('G9', 'during', 'sqlite'), ('G9', 'killed', 'sqlite'))

    def test_an_action_after_or_before_the_whole_workload_tested_nothing(self):
        for gate, case, _ in self.RESTARTS:
            for first in (fx.START + 900, fx.START - 9):
                with self.subTest(gate=gate, case=case, first=first):
                    a = self.moved(gate, case, **{'from': first, 'to': first + 1})
                    self.assertVerdict(a, ev.INCONCLUSIVE, 'both are needed')

    def test_an_operation_that_only_ended_after_the_action_is_not_one_after_it(self):
        self.assertVerdict(self.moved('G8', 'open', **{'from': fx.START + 8.6, 'to': fx.START + 19.2}), ev.INCONCLUSIVE, 'both are needed')

    def test_times_that_were_not_read(self):
        for gate, case, name in self.RESTARTS + (('G10', 'revoked', 'acks'), ('G10', 'stopped', 'acks')):
            for planned in ({'from': None}, {'to': None}, {'from': fx.START + 9, 'to': fx.START + 8}, {'to': 'x'}):
                with self.subTest(gate=gate, case=case, planned=planned):
                    self.assertVerdict(self.moved(gate, case, **planned), ev.INCONCLUSIVE, 'clock')
            for change in (lambda t: t.replace(fx.at(3) + '\n', ''), lambda t: t.replace(fx.at(3), fx.at(4)), lambda t: re.sub('(?m)^AT .*\n', '', t),
                           lambda t: t.replace('AT 3 %d.000' % (fx.START + 3), 'AT 3 %d.900' % (fx.START + 3))):
                with self.subTest(gate=gate, case=case, name=name):
                    self.assertVerdict(self.edit(gate, case, name + '.out', change), ev.INCONCLUSIVE, 'times')

    def test_g10_a_write_that_began_after_the_authority_ended(self):
        for case in ('revoked', 'stopped'):
            a = self.moved('G10', case, **{'from': fx.START + 5.6, 'to': fx.START + 5.9})
            self.assertVerdict(a, ev.FAIL, '6 writes that began after')

    def test_g10_the_times_of_the_loss_and_of_the_first_error(self):
        a = self.edit('G10', 'revoked', 'attempt.json', lambda t: t)
        self.assertVerdict(a, ev.PASS)
        self.assertEqual((a.facts['last_acknowledged'], a.facts['first_error']), (fx.START + 11.5, fx.START + 13.1))
        self.assertVerdict(self.moved('G10', 'revoked', **{'from': fx.START - 5, 'to': fx.START - 4}), ev.FAIL, 'began after')
        for error_at in (KeyError, None):
            self.assertVerdict(self.result_edit('G10', 'stopped', 'acks.out', error_at=error_at), ev.INCONCLUSIVE, 'error')
        # The server failed while it still had its authority.
        for error_at in (3, 12.0):
            self.assertVerdict(self.result_edit('G10', 'stopped', 'acks.out', error_at=fx.START + error_at), ev.FAIL, 'before the authority')

    def test_g10_an_error_before_any_action(self):
        """The writer ended, so the driver never ended the authority."""
        for case in ('revoked', 'stopped'):
            never = {'at': 0, 'from': None, 'to': None}
            self.assertVerdict(self.moved('G10', case, **never), ev.FAIL, 'before the authority')
            d = self.root / 'G10' / (case + '-01')
            (d / 'acks.out').write_text(fx.log('acks', 0, ok=False, acked=0, planned=400, errors=['EIO'], error_at=fx.START + 1.0, probes={}))
            fx.seal(d)
            self.assertVerdict(self.judge(d), ev.FAIL, 'before the authority')
            frame = json.loads((d / 'attempt.json').read_text())
            (d / 'attempt.json').write_text(json.dumps(dict(frame, acted={'acks': 'phase-c'})))
            fx.seal(d)
            self.assertVerdict(self.judge(d), ev.INCONCLUSIVE, 'before the authority')


class LostAnswer(Case):
    """One call to the new lifetime is lost: the rest is the driver's doing."""

    def test_it_is_inconclusive_with_all_that_it_causes(self):
        for gate, case, name in (('G3', 'kill', 'acks'), ('G9', 'killed', 'sqlite')):
            for acted, want in (('lost', ev.INCONCLUSIVE), ('nodaemon', ev.FAIL)):
                with self.subTest(gate=gate, acted=acted):
                    self.result_edit(gate, case, name + '.out', ok=False, error='EIO', errors=['EIO'], planned=90)
                    d = self.root / gate / (case + '-01')
                    j = json.loads((d / 'attempt.json').read_text())
                    j.update(acted={name: acted}, rc=1)
                    (d / 'attempt.json').write_text(json.dumps(j))
                    (d / 'kill.txt').write_text(fx.KILLED.splitlines(True)[0])
                    fx.seal(d)
                    self.assertVerdict(self.judge(d), want, 'lost' if acted == 'lost' else 'watchdog')

    def test_a_umount_without_a_new_lifetime_is_not_judged(self):
        d = fx.attempt(self.root, 'G8', 'killed', 1)
        (d / 'kill.txt').write_text(fx.KILLED.splitlines(True)[0])
        (d / 'record.json').write_text(json.dumps(fx.record('killed', attempts=15, done_ns=0, gone_ns=0, gave_up_ns=15 * 10**9, outcome='busy', overrun=True)))
        fx.seal(d)
        self.assertVerdict(self.judge(d), ev.INCONCLUSIVE, 'ready lifetimes')


class ReadBack(Case):
    """Finding of window r8 (W7): the read after the restart came from the
    client's page cache, READ 0. A read-back counts only if READ calls went out."""
    AFTER_RESTART = [(g, c, n) for g, c in ALL_CASES for n in {'G9': ('check', 'fresh'), 'G4': ('fresh',) if c == 'names' else ('check',)}.get(g, ('check',))
                     if g in ('G3', 'G4', 'G8', 'G9', 'G10')]

    def test_an_answer_from_the_page_cache_is_no_pass(self):
        self.assertEqual(len(self.AFTER_RESTART), 1 + 4 + 3 + 6 + 2)
        for gate, case, name in self.AFTER_RESTART:
            with self.subTest(gate=gate, case=case, file=name):
                self.assertVerdict(self.edit(gate, case, name + '.mountstats', fx.mountstats(ACCESS=1)), ev.INCONCLUSIVE, 'page cache|fewer than before')

    def test_fewer_bytes_than_were_checked(self):
        for gate, case in (('G3', 'kill'), ('G4', 'payload'), ('G4', 'journal'), ('G8', 'open'), ('G10', 'revoked')):
            with self.subTest(gate=gate, case=case):
                self.assertVerdict(self.edit(gate, case, 'check.mountstats', fx.mountstats(1, 4096)), ev.INCONCLUSIVE, 'page cache')

    def test_g9_reads_of_the_old_mount_before_the_restart_do_not_count(self):
        self.assertVerdict(self.edit('G9', 'between', 'check.mountstats', fx.mountstats(3, 9000)), ev.INCONCLUSIVE, 'page cache')
        self.assertVerdict(self.edit('G9', 'between', 'check.mountstats', fx.mountstats(2, 9000)), ev.INCONCLUSIVE, 'fewer than before')

    def test_g9_the_servers_bytes_are_judged(self):
        self.assertVerdict(self.result_edit('G9', 'killed', 'check.out', direct_rows=499), ev.FAIL, '499 of 500')
        self.assertVerdict(self.result_edit('G9', 'killed', 'check.out', direct_integrity='row 3 missing'), ev.FAIL, 'row 3')
        self.assertVerdict(self.result_edit('G9', 'killed', 'check.out', direct_rows=KeyError), ev.INCONCLUSIVE, 'no integrity')

    def test_two_mounts_or_none(self):
        good = fx.mountstats(4, 60 * 4096)
        self.assertVerdict(self.edit('G3', 'kill', 'check.mountstats', good + good), ev.INCONCLUSIVE, '2 mounts')

    def test_lost_data_fails_also_without_the_counters(self):
        d = fx.attempt(self.root, 'G3', 'kill', 1)
        (d / 'check.mountstats').unlink()
        (d / 'check.out').write_text(fx.have(59))
        fx.seal(d)
        self.assertVerdict(self.judge(d), ev.FAIL, 'lost')


class Counting(Case):
    def gate(self, gate):
        return ev.judge_gate(self.root, gate, fx.RUN, fx.VALUES)

    def next(self, gate):
        return ev.next_step(self.root, gate, fx.RUN, fx.VALUES)

    def bad(self, n, change):
        d = fx.attempt(self.root, 'G1', 'mount', n)
        (d / 'basic.out').write_text(change((d / 'basic.out').read_text()))
        fx.seal(d)

    def test_nothing_was_run(self):
        self.assertEqual((self.gate('G1')['verdict'], self.next('G1')), (ev.INCONCLUSIVE, 'RUN mount 01'))

    def test_too_few_passes(self):
        fx.attempt(self.root, 'G1', 'mount', 1)
        self.assertEqual((self.gate('G1')['verdict'], self.next('G1')), (ev.INCONCLUSIVE, 'RUN mount 02'))

    def test_an_inconclusive_attempt_is_repeated_and_listed(self):
        self.bad(1, lambda t: '')
        self.assertEqual(self.next('G1'), 'RUN mount 02')
        for n in (2, 3, 4):
            fx.attempt(self.root, 'G1', 'mount', n)
        g = self.gate('G1')
        self.assertEqual((g['verdict'], g['cases'][0]['inconclusive'], g['cases'][0]['passed']), (ev.PASS, 1, 3))

    def test_repeats_are_bounded(self):
        for n in (1, 2, 3):
            self.bad(n, lambda t: '')
        self.assertEqual((self.gate('G1')['verdict'], self.next('G1')), (ev.INCONCLUSIVE, 'DONE INCONCLUSIVE'))
        for n in (4, 5, 6):  # passes after that do not help
            fx.attempt(self.root, 'G1', 'mount', n)
        self.assertEqual(self.gate('G1')['verdict'], ev.INCONCLUSIVE)

    def test_one_failure_is_final(self):
        self.bad(1, lambda t: t.replace('"ok": true', '"ok": false'))
        self.assertEqual(self.next('G1'), 'DONE FAIL')
        for n in (2, 3, 4):
            fx.attempt(self.root, 'G1', 'mount', n)
        self.assertEqual(self.gate('G1')['verdict'], ev.FAIL)

    def test_a_removed_attempt_shows(self):
        for n in (1, 3, 4):
            fx.attempt(self.root, 'G1', 'mount', n)
        self.assertEqual((self.gate('G1')['verdict'], self.next('G1')), (ev.INCONCLUSIVE, 'DONE INCONCLUSIVE'))

    # B7: the journal and the attempt directories, one to one.

    def lines(self, change):
        p = self.root / 'journal'
        p.write_text(''.join(change(p.read_text().splitlines(True))))

    def three(self):
        for n in (1, 2, 3):
            fx.attempt(self.root, 'G1', 'mount', n)
        self.assertEqual(self.gate('G1')['verdict'], ev.PASS)

    def not_one_to_one(self):
        self.assertEqual((self.gate('G1')['verdict'], self.next('G1')), (ev.INCONCLUSIVE, 'DONE INCONCLUSIVE'))
        self.assertIn('journal', json.dumps(self.gate('G1')))

    def test_an_attempt_that_was_removed_and_done_again(self):
        """The reviewer's probe: a bad attempt 01 is dropped, a new 01 made."""
        self.three()
        self.lines(lambda l: l[:2] + l)
        self.not_one_to_one()

    def test_the_last_attempt_was_removed(self):
        self.three()
        fx.journal(self.root, 'G1', 'mount-04', 1)
        self.not_one_to_one()

    def test_an_attempt_that_the_journal_does_not_have(self):
        self.three()
        self.lines(lambda l: l[2:])
        self.not_one_to_one()
        (self.root / 'journal').unlink()
        self.not_one_to_one()

    def test_the_end_of_a_passed_attempt_is_in_the_journal_once(self):
        self.three()
        good = (self.root / 'journal').read_text()
        for change in (lambda l: l[:-1], lambda l: l + l[-1:], lambda l: l[:-1] + [l[-1].replace('rc=0', 'rc=1')], lambda l: l[:-1] + [l[-1].replace(' rc=0', '')]):
            (self.root / 'journal').write_text(good)
            self.lines(change)
            self.not_one_to_one()

    def test_a_failure_stays_one_whatever_the_journal_says(self):
        self.bad(1, lambda t: t.replace('"ok": true', '"ok": false'))
        (self.root / 'journal').unlink()
        self.assertEqual(self.gate('G1')['verdict'], ev.FAIL)

    def test_a_name_that_only_looks_like_an_attempt(self):
        self.three()
        (self.root / 'G1' / 'mount-4').mkdir()
        self.assertEqual(self.gate('G1')['verdict'], ev.INCONCLUSIVE)

    def test_the_plan_that_was_reviewed(self):
        self.three()
        for change in (lambda p: p.write_text('0' * 64 + '\n'), lambda p: p.unlink()):
            change(self.root / 'plan.sha256')
            out = io.StringIO()
            self.assertEqual(ev.main(['evaluate', str(self.root)], out), 3)
            self.assertIn('plan.sha256', out.getvalue())

    def test_an_unknown_entry_shows(self):
        for n in (1, 2, 3):
            fx.attempt(self.root, 'G1', 'mount', n)
        (self.root / 'G1' / 'old').mkdir()
        self.assertEqual(self.gate('G1')['verdict'], ev.INCONCLUSIVE)

    def test_every_case_of_a_gate_counts(self):
        for n in (1, 2):
            fx.attempt(self.root, 'G10', 'revoked', n)
        self.assertEqual((self.gate('G10')['verdict'], self.next('G10')), (ev.INCONCLUSIVE, 'RUN stopped 01'))


class Placeholders(Case):
    LIST = REPO / 'docs/lab/guest-gate-placeholders.json'

    def test_the_committed_list_is_complete_and_unset(self):
        entries = json.loads(self.LIST.read_text())['placeholders']
        self.assertEqual([e['name'] for e in entries], list(ev.PLACEHOLDERS))
        self.assertTrue(all(e['from'] for e in entries))
        out = io.StringIO()
        unset = [e['name'] for e in entries if e['value'] is None]
        self.assertEqual(ev.main(['placeholders', str(self.LIST)], out), 1 if unset else 0)
        for name in unset:
            self.assertIn('PLACEHOLDER %s is not set' % name, out.getvalue())

    def test_each_one_unset_missing_or_wrong_stops(self):
        wrong = {'R8_RUN': 'r8', 'R8_W9': 'failed', 'KERNEL': '6.1.190-1.el9.elrepo.x86_64', 'PROFILE': 'p1', 'HOMELABFS_COMMIT': '9c9c9c9', 'HOMELABFS_SHA256': 'ab', 'MSYNC_LIMIT_MS': 60001,
                 'OP_SLOWEST_MS': True, 'G7_IMAGE': 'docker.io/library/x:latest'}
        good = [{'name': k, 'value': v} for k, v in fx.VALUES.items()]
        self.assertEqual(ev.check_placeholders(good), ([], fx.VALUES))
        for i, e in enumerate(good):
            for bad in (None, wrong[e['name']], ''):
                changed = good[:i] + [dict(e, value=bad)] + good[i + 1:]
                self.assertIn(e['name'], ' '.join(ev.check_placeholders(changed)[0]), bad)
            self.assertIn(e['name'], ' '.join(ev.check_placeholders(good[:i] + good[i + 1:])[0]))
            self.assertIn('repeated', ' '.join(ev.check_placeholders(good + [e])[0]))

    def test_a_plan_without_values_gives_no_verdict(self):
        for text in ('{}', 'x', json.dumps({'run': fx.RUN, 'placeholders': [{'name': 'KERNEL', 'value': None}]})):
            (self.root / 'plan.json').write_text(text)
            for args in (['evaluate', str(self.root)], ['next', str(self.root), 'G1'], ['attempt', str(self.root), 'G1', 'mount-01']):
                self.assertEqual(ev.main(args, io.StringIO()), 3)
        (self.root / 'plan.json').unlink()
        self.assertEqual(ev.main(['evaluate', str(self.root)], io.StringIO()), 3)


class CommandLine(Case):
    def run_eval(self, *args):
        return subprocess.run([sys.executable, '-B', str(HERE / 'guestgate_eval.py'), *map(str, args)], capture_output=True, text=True)

    def test_exit_status(self):
        for n in (1, 2, 3):
            fx.attempt(self.root, 'G1', 'mount', n)
        self.assertEqual(self.run_eval('evaluate', self.root, '--gate', 'G1').returncode, 0)
        self.assertEqual(self.run_eval('evaluate', self.root).returncode, 3)
        (self.root / 'G1/mount-02/umount.txt').write_text('FAIL umount\n')
        p = self.run_eval('evaluate', self.root)
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('mount-02 FAIL', p.stdout)
        self.assertEqual(self.run_eval('evaluate').returncode, 2)

    def test_the_rules_document_has_the_same_table(self):
        doc = (REPO / 'docs/lab/Guest-gate.md').read_text()
        rows = re.findall(r'^\| (G\d+) (\w+) \| (\d+) \| (\d+) \|', doc, re.M)
        self.assertEqual([' '.join(r) for r in rows], self.run_eval('table').stdout.splitlines())
        for name in ev.PLACEHOLDERS:
            self.assertIn('`%s`' % name, doc)


if __name__ == '__main__':
    unittest.main()
