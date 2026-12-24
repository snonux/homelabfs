"""Tests of canary-client.py (task sk5, CN4): the real workload on a local
directory, then attacks on the volume and on the log outside it. No NFS, no host.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_client.py' -v
"""
from pathlib import Path
import errno
import importlib.util
import io
import json
import os
import shutil
import signal
import tempfile
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('canary_client', HERE / 'canary-client.py')
cc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cc)

SEED = 'hfs-canary-1'


class Cut(BaseException):
    """The process dies here: nothing after it runs, not even an error path."""


class Local(unittest.TestCase):
    def setUp(self):
        self.top = Path(tempfile.mkdtemp(prefix='canary-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.top, True)
        self.vol, self.log = self.top / 'volume', self.top / 'acks.log'
        self.vol.mkdir()
        p = mock.patch.object(cc.base, 'REQUIRE_MOUNT', None)
        p.start()
        self.addCleanup(p.stop)
        self.addCleanup(signal.signal, signal.SIGTERM, signal.getsignal(signal.SIGTERM))

    def call(self, workload, *args):
        out = io.StringIO()
        code = cc.main([workload, '--dir', str(self.vol), '--log', str(self.log), '--interval', '0', *args], out)
        lines = out.getvalue().splitlines()
        self.assertEqual(sum(line.startswith('RESULT ') for line in lines), 1, lines)
        return code, json.loads(lines[-1][len('RESULT '):]), lines

    def paced(self, rounds, *args):
        return self.call('paced', '--rounds', str(rounds), *args)

    def check(self):
        code, result, _ = self.call('check')
        self.assertEqual(code, cc.EXIT[result['verdict']])
        self.assertEqual(result['ok'], result['verdict'] == 'pass')
        return result

    def good(self, rounds=12):
        code, result, _ = self.paced(rounds)
        self.assertEqual((code, result['verdict'], result['complete'], result['cut']), (0, 'pass', rounds, []), result)

    def ident(self):
        return cc.ident_of(self.log.read_text())

    def log_lines(self):
        return self.log.read_text().splitlines(keepends=True)

    def ledger_lines(self):
        return (self.vol / 'ledger').read_bytes().splitlines(keepends=True)

    def lines_of_round(self, n):
        fields = [cc.unseal(line.rstrip('\n')).split() for line in self.log_lines()]
        return [i for i, f in enumerate(fields) if f[0] in ('INTENT', 'ACK', 'READ', 'END') and f[1] == str(n)]

    def assertFails(self, part):
        result = self.check()
        self.assertEqual(result['verdict'], 'fail', result)
        self.assertTrue(any(part in f for f in result['failures']), result['failures'])

    def cut_at(self, what, before, nth=1):
        """A lifetime that dies in its first round at the nth step named what:
        before the step reached the volume, or after it did and before the log knew."""
        real, seen = cc.base.Run.op, []

        def dying(run, name, fn, *args, **kw):
            seen.append(name)
            if 'open-ledger' not in seen or seen[seen.index('open-ledger'):].count(what) != nth or name != what:
                return real(run, name, fn, *args, **kw)
            if not before:
                real(run, name, fn, *args, **kw)
            raise Cut()
        with mock.patch.object(cc.base.Run, 'op', dying), self.assertRaises(Cut):
            self.paced(1)


class Workload(Local):
    def test_rounds_keep_eight_files_and_pass(self):
        self.good(12)
        self.assertEqual(sorted(os.listdir(self.vol)), ['f-%06d' % n for n in range(5, 13)] + ['ledger'])
        self.assertEqual(len(self.ledger_lines()), 12)
        self.assertEqual((self.vol / 'f-000012').read_bytes(), cc.content(SEED, 12))
        self.assertEqual(self.check()['verdict'], 'pass')

    def test_every_round_reads_an_older_file(self):
        code, _, lines = self.paced(5)
        self.assertEqual(sum(' read-direct ' in line for line in lines if line.startswith('PROGRESS')) >= 4, True)
        self.assertEqual(sum('READ ' in line for line in self.log_lines()), 4)  # round 1 has no older file

    def test_a_second_lifetime_goes_on(self):
        self.good(3)
        code, result, _ = self.paced(4)
        self.assertEqual((code, result['complete'], result['lifetime_rounds']), (0, 7, 4))
        self.assertEqual([int(line.split()[0]) for line in self.ledger_lines()], list(range(1, 8)))

    def test_buffered_reads_say_so(self):
        code, result, _ = self.paced(2, '--buffered')
        self.assertEqual((code, result['direct']), (0, False))

    def test_sigterm_ends_after_the_round(self):
        real = os.rename

        def rename(*args, **kw):
            os.kill(os.getpid(), signal.SIGTERM)
            return real(*args, **kw)
        with mock.patch.object(os, 'rename', rename):
            code, result, _ = self.paced(5)
        self.assertEqual((code, result['ended_by'], result['complete'], result['cut']), (0, 'SIGTERM', 1, []))

    def test_max_seconds_ends_it(self):
        code, result, _ = self.paced(5, '--max-seconds', '0')
        self.assertEqual((code, result['ended_by'], result['rounds']), (3, 'max-seconds', 0))
        self.assertEqual((result['verdict'], result['unknown']), ('unknown', ['no round was completed']))

    def test_read_only_flag_writes_nothing(self):
        self.good(3)
        before = (self.vol / 'ledger').read_bytes(), sorted(os.listdir(self.vol))
        flag = self.top / 'read-only'
        flag.touch()
        code, result, lines = self.paced(2, '--read-only-flag', str(flag))
        self.assertEqual((code, result['mutations'], result['complete']), (0, 0, 3))
        self.assertEqual(((self.vol / 'ledger').read_bytes(), sorted(os.listdir(self.vol))), before)
        self.assertEqual(sum('READONLY ' in line for line in self.log_lines()), 2)

    def test_no_writes_past_the_volume_limit(self):
        with mock.patch.object(cc, 'MAX_ROUNDS', 3):
            code, result, _ = self.paced(3)
            self.assertEqual((code, result['complete']), (0, 3))
            code, result, _ = self.paced(2)
        self.assertEqual((code, result['complete'], result['mutations']), (0, 3, 0))

    def test_five_mutations_a_round(self):
        code, result, _ = self.paced(10)
        self.assertEqual(result['mutations'], 10 * 4 + 2)  # append, create, write, rename; a remove from round 9 on


class Refusals(Local):
    def test_log_inside_the_volume(self):
        out = io.StringIO()
        code = cc.main(['paced', '--dir', str(self.vol), '--log', str(self.vol / 'acks.log')], out)
        self.assertEqual(code, 2)
        self.assertIn('outside the volume', out.getvalue())
        self.assertEqual(os.listdir(self.vol), [])

    def test_volume_with_files_and_no_log(self):
        (self.vol / 'ledger').write_text('x\n')
        code, result, _ = self.paced(1)
        self.assertEqual(code, 2)
        self.assertFalse(self.log.exists())

    def test_not_an_nfs_mount(self):
        with mock.patch.object(cc.base, 'REQUIRE_MOUNT', True):
            code, result, _ = self.paced(1)
        self.assertEqual((code, os.listdir(self.vol)), (2, []))

    def test_too_many_rounds(self):
        self.assertEqual(self.paced(301)[0], 2)

    def test_no_round_after_a_wrong_entry(self):
        self.good(3)
        lines = self.ledger_lines()
        (self.vol / 'ledger').write_bytes(b''.join(lines[:2]))
        log = self.log.read_bytes()
        code, result, _ = self.paced(2)
        self.assertEqual((code, result['verdict']), (1, 'fail'))
        self.assertEqual((self.log.read_bytes(), len(self.ledger_lines())), (log, 2))


class VolumeAttacks(Local):
    """An entry or a file that is missing only from the volume, changed or swapped."""

    def setUp(self):
        super().setUp()
        self.good(12)

    def write_ledger(self, lines):
        (self.vol / 'ledger').write_bytes(b''.join(lines))

    def test_entry_removed_in_the_middle(self):
        lines = self.ledger_lines()
        self.write_ledger(lines[:5] + lines[6:])
        self.assertFails('ledger entry 6 was acknowledged and is missing')
        self.assertFails('does not follow')

    def test_last_entry_removed(self):
        self.write_ledger(self.ledger_lines()[:-1])
        self.assertFails('ledger entry 12 was acknowledged and is missing')

    def test_first_entry_removed(self):
        self.write_ledger(self.ledger_lines()[1:])
        self.assertFails('ledger entry 1 was acknowledged and is missing')

    def test_ledger_removed(self):
        (self.vol / 'ledger').unlink()
        self.assertFails('ledger entry 1 was acknowledged and is missing')

    def test_entry_changed(self):
        lines = self.ledger_lines()
        for at in (0, 10, 80, len(lines[3]) - 2):  # the number, the name, a hash, the chain
            changed = bytearray(lines[3])
            changed[at] = changed[at] ^ 1
            self.write_ledger(lines[:3] + [bytes(changed)] + lines[4:])
            self.assertFails('ledger')

    def test_entry_replaced_by_a_whole_other_one(self):
        """A line that is right in itself, with another round's content."""
        lines, prev = self.ledger_lines(), self.ledger_lines()[2].split()[4].decode()
        e = dict(cc.entry(SEED, 4, prev), sha=cc.sha(cc.content(SEED, 99)))
        e['chain'] = cc.chain_of(prev, 4, e['sha'])
        self.write_ledger(lines[:3] + [cc.ledger_line(e).encode()] + lines[4:])
        self.assertFails('ledger entry 4 is not the one that was written')

    def test_two_entries_swapped(self):
        lines = self.ledger_lines()
        lines[4], lines[7] = lines[7], lines[4]
        self.write_ledger(lines)
        self.assertFails('does not follow')

    def test_neighbours_swapped(self):
        lines = self.ledger_lines()
        lines[10], lines[11] = lines[11], lines[10]
        self.write_ledger(lines)
        self.assertFails('does not follow')

    def test_entry_twice(self):
        lines = self.ledger_lines()
        self.write_ledger(lines + lines[-1:])
        self.assertFails('does not follow')

    def test_entry_too_many(self):
        last = self.ledger_lines()[-1].split()[4].decode()
        self.write_ledger(self.ledger_lines() + [cc.ledger_line(cc.entry(SEED, 13, last)).encode()])
        self.assertFails('ledger entry 13 is on the volume and not in the outside log')

    def test_last_line_cut(self):
        lines = self.ledger_lines()
        self.write_ledger(lines[:-1] + [lines[-1][:40]])
        self.assertFails('ledger entry 12 was acknowledged and is missing')
        self.assertFails('cut line that no cut round explains')

    def test_file_removed(self):
        (self.vol / 'f-000007').unlink()
        self.assertFails('f-000007 was acknowledged and is missing')

    def test_file_changed(self):
        for data in (b'', cc.content(SEED, 7)[:-1], cc.content(SEED, 7) + b'x', b'\0' + cc.content(SEED, 7)[1:]):
            (self.vol / 'f-000007').write_bytes(data)
            self.assertFails('f-000007 is not what was written')

    def test_two_files_swapped(self):
        a, b, t = self.vol / 'f-000006', self.vol / 'f-000009', self.vol / 't'
        a.rename(t), b.rename(a), t.rename(b)
        self.assertFails('f-000006 is not what was written')
        self.assertFails('f-000009 is not what was written')

    def test_removed_file_is_back(self):
        (self.vol / 'f-000002').write_bytes(cc.content(SEED, 2))
        self.assertFails('f-000002 is on the volume and belongs to no round')

    def test_foreign_and_left_over_names(self):
        for name in ('tmp-000012', 'other'):
            (self.vol / name).write_bytes(b'x')
            self.assertFails(name + ' is on the volume and belongs to no round')
            (self.vol / name).unlink()

    def test_read_back_of_other_bytes_ends_the_workload(self):
        (self.vol / 'f-000009').write_bytes(b'y' * 4096)
        real = cc.judge
        with mock.patch.object(cc, 'judge', lambda *a: dict(real(*a), failures=[], unknown=[], verdict='pass')):
            code, result, _ = self.paced(8, '--check-every', '0')  # the start's check is blind here
        self.assertEqual((code, result['verdict'], result['bad']), (1, 'fail', 'f-000009'))
        self.assertLess(result['lifetime_rounds'], 8)
        (self.vol / 'f-000009').write_bytes(cc.content(SEED, 9))
        self.assertFails('f-000009 was read back with other bytes')  # the log keeps it

    def test_periodic_check_ends_the_workload(self):
        real, calls = cc.full_check, []

        def spoil(run, a):
            calls.append(1)
            if len(calls) == 1:
                os.unlink(self.vol / 'f-000010')
            return real(run, a)
        with mock.patch.object(cc, 'full_check', spoil):
            code, result, _ = self.paced(9, '--check-every', '3')
        self.assertEqual((code, result['verdict'], result['lifetime_rounds']), (1, 'fail', 3))


class LogAttacks(Local):
    """An entry that is missing only from the outside log, changed or swapped."""

    def setUp(self):
        super().setUp()
        self.good(12)

    def write_log(self, lines):
        self.log.write_text(''.join(lines))

    def without(self, drop):
        self.write_log([line for i, line in enumerate(self.log_lines()) if i not in drop])

    def test_each_single_line_of_a_round_removed(self):
        whole = self.log_lines()
        for i in self.lines_of_round(10):
            self.write_log(whole)
            self.without({i})
            text = cc.unseal(whole[i].rstrip('\n'))
            if text.startswith('READ '):  # says nothing about a write
                self.assertEqual(self.check()['verdict'], 'pass', text)
            else:
                self.assertEqual(self.check()['verdict'], 'fail', text)

    def test_whole_round_removed_in_the_middle(self):
        self.without(set(self.lines_of_round(6)))
        self.assertFails('round 7 follows round 5')
        self.assertFails('ledger entry 6 is on the volume and not in the outside log')

    def test_last_round_removed(self):
        self.without(set(self.lines_of_round(12)))
        self.assertFails('ledger entry 12 is on the volume and not in the outside log')
        self.assertFails('f-000012 is on the volume and belongs to no round')

    def test_first_line_removed_or_of_another_run(self):
        self.without({0})
        self.assertFails('does not begin with this run')
        self.write_log([cc.seal(cc.header('other', self.ident()))] + self.log_lines())
        self.assertFails('does not begin with this run')

    def test_line_changed(self):
        whole = self.log_lines()
        i = self.lines_of_round(4)[1]
        self.write_log(whole[:i] + [whole[i].replace('ACK 4', 'ACK 5')] + whole[i + 1:])
        self.assertFails('line %d is damaged' % (i + 1))

    def test_line_changed_with_a_new_checksum(self):
        whole = self.log_lines()
        i = self.lines_of_round(4)[0]
        fields = cc.unseal(whole[i].rstrip('\n')).split()
        fields[2] = cc.genesis(SEED, self.ident())  # another place in the ledger
        self.write_log(whole[:i] + [cc.seal(' '.join(fields))] + whole[i + 1:])
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_two_rounds_swapped(self):
        whole, a, b = self.log_lines(), self.lines_of_round(3), self.lines_of_round(5)
        lines = whole[:a[0]] + whole[b[0]:b[-1] + 1] + whole[a[-1] + 1:b[0]] + whole[a[0]:a[-1] + 1] + whole[b[-1] + 1:]
        self.assertEqual(sorted(lines), sorted(whole))
        self.write_log(lines)
        self.assertFails('round 5 follows round 2')

    def test_two_acknowledgements_swapped(self):
        whole, at = self.log_lines(), self.lines_of_round(8)
        whole[at[1]], whole[at[2]] = whole[at[2]], whole[at[1]]
        self.write_log(whole)
        self.assertFails('round 8: acknowledgement file out of place')

    def test_acknowledgement_moved_to_another_round(self):
        whole, at = self.log_lines(), self.lines_of_round(8)
        self.write_log(whole[:at[1]] + [cc.seal('ACK 9 ledger')] + whole[at[1] + 1:])
        self.assertFails('a line ACK outside its round')

    def test_log_missing_is_unknown(self):
        self.log.unlink()
        result = self.check()
        self.assertEqual((result['verdict'], result['ok']), ('unknown', False))
        self.assertIn('ENOENT', result['unknown'][0])

    def test_log_emptied_is_fail(self):
        self.log.write_text('')
        self.assertFails('does not begin with this run')


class CutRounds(Local):
    """A round that was cut off in the middle is said so, never passed."""

    def assertCut(self, n, acks):
        result = self.check()
        self.assertEqual((result['verdict'], result['ok'], result['cut'], result['failures']), ('unknown', False, [n], []), result)
        self.assertIn('round %d was cut off after %s' % (n, acks), result['unknown'][0])
        self.assertEqual(result['complete'], n - 1)
        return result

    def test_every_place_a_round_can_die(self):
        """Before each step reached the volume, and after it did and before the log said so."""
        places = [('open-ledger', 1, 'no step'), ('append', 1, 'no step'), ('fsync', 1, 'no step'), ('create', 1, 'ledger'),
                  ('write', 1, 'ledger'), ('fsync', 2, 'ledger'), ('rename', 1, 'ledger'), ('remove', 1, 'ledger, file'),
                  ('read-direct', 1, 'ledger, file, remove')]
        for what, nth, acks in places:
            for before in (True, False):
                with self.subTest(what=what, nth=nth, before=before):
                    shutil.rmtree(self.vol)
                    self.vol.mkdir()
                    self.log.unlink(missing_ok=True)
                    Path(str(self.log) + '.run').unlink(missing_ok=True)  # a new run each time
                    self.good(8)  # round 9 is the first that removes a file
                    self.cut_at(what, before, nth)
                    self.assertCut(9, acks)
                    code, result, _ = self.paced(3)  # the next lifetime goes on and the cut stays told
                    self.assertEqual((code, result['verdict'], result['cut'], result['failures']), (3, 'unknown', [9], []), result)
                    self.assertEqual((result['complete'], result['rounds']), (8 + 3, 12))

    def test_log_cut_after_each_line_of_the_last_round(self):
        """The volume has all of the round, the log only a part: never a pass. The log is on the
        disk before the next step, and a round removes the old file only after `ACK file`: a log
        that ends before it, with the old file gone, is a lost file (review, C1). From there on
        the round is cut, and what it did not acknowledge is unknown."""
        self.good(10)
        whole, at = self.log_lines(), self.lines_of_round(10)
        texts = [cc.unseal(whole[i].rstrip('\n')) for i in at]
        self.assertEqual([t.split()[0] for t in texts], ['INTENT', 'ACK', 'ACK', 'ACK', 'READ', 'END'])
        for i, text in zip(at, texts):
            self.log.write_text(''.join(whole[:i + 1]))
            if text.startswith('END'):
                self.assertEqual(self.check()['verdict'], 'pass')
            elif text.startswith(('INTENT', 'ACK 10 ledger')):
                self.assertFails('f-000002 was acknowledged and is missing')
            else:
                self.assertCut(10, '')
        self.log.write_text(''.join(whole[:at[-1]]) + whole[at[-1]][:5])  # END cut inside the line
        self.assertCut(10, 'ledger, file, remove')
        self.log.write_text(''.join(whole[:at[0]]))  # not even the intent
        self.assertEqual(self.check()['verdict'], 'fail')

    def test_cut_round_in_the_middle_of_a_lifetime_is_a_gap(self):
        self.good(6)
        end = self.lines_of_round(3)[-1]
        self.log.write_text(''.join(line for i, line in enumerate(self.log_lines()) if i != end))
        result = self.check()
        self.assertEqual(result['verdict'], 'fail')
        self.assertIn('outside log: round 3 has no END before the next', result['failures'])

    def test_a_lost_acknowledged_entry_in_a_cut_round_is_fail(self):
        self.good(2)
        self.cut_at('rename', True)  # round 3: the ledger entry was acknowledged
        self.assertCut(3, 'ledger')
        (self.vol / 'ledger').write_bytes(b''.join(self.ledger_lines()[:-1]))
        self.assertFails('ledger entry 3 was acknowledged and is missing')

    def test_a_cut_round_hides_no_older_loss(self):
        self.good(4)
        self.cut_at('open-ledger', False)
        (self.vol / 'f-000002').unlink()
        self.assertFails('f-000002 was acknowledged and is missing')

    def test_wrong_bytes_of_a_cut_round_are_fail(self):
        self.good(2)
        self.cut_at('rename', False)  # f-000003 is there, not acknowledged
        self.assertCut(3, 'ledger')
        (self.vol / 'f-000003').write_bytes(b'z' * 4096)
        self.assertFails('f-000003 is not what was written')

    def test_cut_ledger_line_stops_the_next_lifetime(self):
        self.good(2)
        self.cut_at('open-ledger', True)
        with open(self.vol / 'ledger', 'ab') as f:
            f.write(cc.ledger_line(cc.entry(SEED, 3, self.ledger_lines()[-1].split()[4].decode())).encode()[:30])
        result = self.check()
        self.assertEqual((result['verdict'], result['failures']), ('unknown', []))
        self.assertIn('the ledger ends in a cut line', result['unknown'])
        size = (self.vol / 'ledger').stat().st_size
        self.assertEqual((self.paced(2)[0], (self.vol / 'ledger').stat().st_size), (3, size))

    def test_an_error_is_unknown_and_stops(self):
        self.good(2)
        with mock.patch.object(os, 'rename', side_effect=OSError(errno.EIO, 'refused')):
            code, result, lines = self.paced(4)
        self.assertEqual((code, result['ok'], result['verdict'], result['error'], result['lifetime_rounds']), (3, False, 'unknown', 'EIO', 0))
        self.assertTrue(any(line.startswith('ERROR paced') and ' rename EIO ' in line for line in lines), lines)
        self.assertCut(3, 'ledger')


class Judge(unittest.TestCase):
    """What cannot be read is unknown; a failure outweighs it."""

    def setUp(self):
        self.log = cc.seal(cc.header(SEED, 'id-1'))
        self.first = cc.genesis(SEED, 'id-1')

    def test_a_run_without_a_round_is_unknown(self):
        """Review, C2: nothing was written, so nothing is shown."""
        v = cc.judge(SEED, self.log, b'', {})
        self.assertEqual((v['verdict'], v['unknown'], v['unreadable']), ('unknown', ['no round was completed'], False))

    def test_unreadable_parts(self):
        for args in ((SEED, '!EIO', b'', {}), (SEED, self.log, 'EIO', {}), (SEED, None, b'', {}), (SEED, self.log, 'ENOENT', {})):
            v = cc.judge(*args)
            self.assertEqual((v['verdict'], v['failures'], v['unreadable']), ('unknown', [], True), args)

    def one_round(self):
        e = cc.entry(SEED, 1, self.first)
        log = self.log + ''.join(cc.seal(t) for t in ('START 0', 'INTENT 1 %s - 0' % e['prev'], 'ACK 1 ledger', 'ACK 1 file', 'END 1 0'))
        return log, cc.ledger_line(e).encode()

    def test_unreadable_file_is_unknown_and_a_failure_outweighs_it(self):
        log, ledger = self.one_round()
        self.assertEqual(cc.judge(SEED, log, ledger, {'f-000001': cc.content(SEED, 1)})['verdict'], 'pass')
        v = cc.judge(SEED, log, ledger, {'f-000001': 'EIO'})
        self.assertEqual((v['verdict'], v['unknown']), ('unknown', ['f-000001 cannot be read: EIO']))
        self.assertEqual(cc.judge(SEED, log, b'', {'f-000001': 'EIO'})['verdict'], 'fail')

    def test_the_directory_gone_after_an_acknowledgement_is_fail(self):
        """Review, C4. Any other error of the directory stays unknown."""
        log, _ = self.one_round()
        self.assertEqual(cc.judge(SEED, log, 'ENOENT', {})['verdict'], 'fail')
        self.assertEqual(cc.judge(SEED, log, 'EIO', {})['verdict'], 'unknown')
        self.assertEqual(cc.judge(SEED, log, 'ESTALE', {})['verdict'], 'unknown')

    def test_another_seed_is_another_run(self):
        e = cc.entry('other', 1, cc.genesis('other', 'id-1'))
        v = cc.judge(SEED, self.log, cc.ledger_line(e).encode(), {})
        self.assertEqual(v['verdict'], 'fail')

    def test_the_same_seed_in_another_run_is_another_ledger(self):
        """Review, C2: the chain starts from the run's own identity."""
        log, ledger = self.one_round()
        other = log.replace(self.log, cc.seal(cc.header(SEED, 'id-2')))
        self.assertEqual(cc.judge(SEED, other, ledger, {'f-000001': cc.content(SEED, 1)})['verdict'], 'fail')

    def test_exit_status_of_unknown_is_not_zero(self):
        self.assertEqual(sorted(cc.EXIT.items()), [('fail', 1), ('pass', 0), ('unknown', 3)])


if __name__ == '__main__':
    unittest.main()
