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
    def test_each_list_has_an_open_of_its_own(self):
        """A list read from the directory held open may lack what was made since (btrfs)."""
        fresh, stale, op, lst = set(), [], os.open, os.listdir

        def opened(path, flags, *args, **kw):
            fd = op(path, flags, *args, **kw)
            (fresh.add if path == '.' else fresh.discard)(fd)
            return fd

        def listing(where='.'):
            if isinstance(where, int) and where not in fresh:
                stale.append(where)
            fresh.discard(where)
            return lst(where)
        with mock.patch.object(os, 'open', opened), mock.patch.object(os, 'listdir', listing):
            self.good(3)
        self.assertEqual(stale, [])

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
            if text.startswith('READ '):  # says nothing about a write, but its CHECK has no result now: what was read?
                self.assertEqual(self.check()['verdict'], 'unknown', text)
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


class Starts(Local):
    """Review, C2: a run that should go on never starts anew, and a failure is not forgotten."""

    def test_resume_without_the_log_writes_nothing(self):
        code, result, _ = self.paced(2, '--resume')
        self.assertEqual((code, result['verdict'], os.listdir(self.vol), sorted(os.listdir(self.top))), (3, 'unknown', [], ['acks.log.lock', 'volume']), result)

    def test_the_log_lost_and_the_identity_left(self):
        self.good(3)
        ledger = (self.vol / 'ledger').read_bytes()
        self.log.unlink()
        code, result, _ = self.paced(2)
        self.assertEqual((code, result['verdict'], (self.vol / 'ledger').read_bytes(), self.log.exists()), (3, 'unknown', ledger, False))
        self.assertIn('not the run\'s first start', result['unknown'][0])

    def test_first_where_a_log_is_and_both_flags(self):
        self.assertEqual(self.paced(2, '--first')[0], 0)
        log = self.log.read_bytes()
        self.assertEqual((self.paced(2, '--first')[0], self.paced(2, '--first', '--resume')[0], self.log.read_bytes()), (2, 2, log))
        self.assertEqual(self.paced(2, '--resume')[1]['complete'], 4)

    def test_two_runs_with_one_seed_have_other_ledgers_and_the_same_files(self):
        self.good(3)
        first = self.ident(), (self.vol / 'ledger').read_bytes(), (self.vol / 'f-000002').read_bytes()
        shutil.rmtree(self.top)
        self.top.mkdir()
        self.vol.mkdir()
        self.good(3)
        self.assertNotEqual(self.ident(), first[0])
        self.assertNotEqual((self.vol / 'ledger').read_bytes(), first[1])
        self.assertEqual((self.vol / 'f-000002').read_bytes(), first[2])
        self.assertEqual(Path(str(self.log) + '.run').read_text(), self.ident() + '\n')

    def test_a_failed_periodic_check_is_in_the_log_for_good(self):
        real, calls = cc.full_check, []

        def spoil(run, a):
            calls.append(1)
            if len(calls) == 1:
                os.rename(self.vol / 'f-000002', self.top / 'away')
            return real(run, a)
        with mock.patch.object(cc, 'full_check', spoil):
            code, result, _ = self.paced(9, '--check-every', '3')
        self.assertEqual((code, result['lifetime_rounds']), (1, 3))
        os.rename(self.top / 'away', self.vol / 'f-000002')  # it is back, as if nothing had been
        failed = [line for line in self.log_lines() if cc.unseal(line.rstrip('\n')).startswith('FAILED ')]
        self.assertEqual(len(failed), 2, failed)  # the periodic check and the last one
        self.assertFails('an earlier check failed: f-000002 was acknowledged and is missing')
        ledger = (self.vol / 'ledger').read_bytes()
        self.assertEqual((self.paced(2)[0], (self.vol / 'ledger').read_bytes()), (1, ledger))  # and no round after it

    def test_the_log_cannot_be_trusted_while_a_workload_writes(self):
        self.good(3)
        real = cc.read_volume

        def read(run, a):
            with open(self.log, 'a') as f:
                f.write(cc.seal('STOP 0'))
            return real(run, a)
        with mock.patch.object(cc, 'read_volume', read), mock.patch.object(cc.time, 'sleep', lambda s: None):
            result = self.check()
        self.assertEqual((result['verdict'], result['failures']), ('unknown', []))
        self.assertIn('a workload wrote to the log', result['unknown'][0])


class Place(Local):
    """Review, C3: nothing is written beside the mount, and no link is followed."""

    def test_dir_that_is_a_link_or_a_mount_point(self):
        link = self.top / 'link'
        link.symlink_to(self.vol)
        out = io.StringIO()
        with mock.patch.object(cc, 'mount_point', lambda path: path):
            self.assertEqual(self.paced(1)[0], 2)
        self.assertEqual(cc.main(['paced', '--dir', str(link), '--log', str(self.log), '--rounds', '1', '--interval', '0'], out), 0)
        self.assertEqual(sorted(os.listdir(self.vol)), ['f-000001', 'ledger'])  # the directory itself, opened once

    def planted(self, plant):
        """A lifetime of one round, with plant() run after the start's look and before the round."""
        real = cc.still_there

        def first(a):
            plant()
            return real(a)
        with mock.patch.object(cc, 'still_there', first):
            return self.paced(1)

    def test_names_that_are_links_are_not_written_through(self):
        self.good(2)
        outside = self.top / 'outside'
        code, result, _ = self.planted(lambda: (self.vol / 'tmp-000003').symlink_to(outside))
        self.assertEqual((code, result['error'], outside.exists()), (3, 'EEXIST', False))
        self.assertEqual(self.paced(1)[0], 3)  # round 3 stays cut; its tmp name is left alone
        self.assertTrue((self.vol / 'tmp-000003').is_symlink())
        self.assertFalse(outside.exists())

    def test_a_ledger_that_became_a_link_is_not_appended_to(self):
        self.good(2)
        copy = self.top / 'copy'

        def plant():
            os.rename(self.vol / 'ledger', copy)
            (self.vol / 'ledger').symlink_to(copy)
        before = (self.vol / 'ledger').read_bytes()
        code, result, _ = self.planted(plant)
        self.assertEqual((code, result['error'], copy.read_bytes()), (3, 'ELOOP', before))
        self.assertEqual(self.check()['verdict'], 'unknown')

    def test_a_file_that_became_a_link_is_not_read_through(self):
        self.good(3)
        copy = self.top / 'copy'
        os.rename(self.vol / 'f-000002', copy)
        (self.vol / 'f-000002').symlink_to(copy)
        result = self.check()
        self.assertEqual((result['verdict'], result['unknown']), ('unknown', ['f-000002 cannot be read: ELOOP']))

    def test_the_directory_swapped_between_two_rounds(self):
        real = cc.still_there

        def swap(a):
            if len(cc.list_names(a.dirfd)) == 3:  # after round 2
                os.rename(self.vol, self.top / 'unmounted')
                self.vol.mkdir()
            return real(a)
        with mock.patch.object(cc, 'still_there', swap):
            code, result, _ = self.paced(4)
        self.assertEqual((code, result['verdict'], result['lifetime_rounds'], os.listdir(self.vol)), (3, 'unknown', 2, []))
        self.assertIn('no longer the directory that was opened', result['moved'])
        os.rmdir(self.vol)
        os.rename(self.top / 'unmounted', self.vol)
        self.assertEqual(self.check()['verdict'], 'pass')  # nothing was cut: the round had not begun

    def test_another_mount_root_is_seen(self):
        real, n = os.stat, []

        def other(path, **kw):
            st = real(path, **kw)
            if n and path == n[0]:
                return mock.Mock(st_dev=st.st_dev, st_ino=st.st_ino + 1)
            return st
        real_round = cc.one_round

        def one(run, a, log, st):
            if st['n'] == 2:
                n.append(a.point)
            return real_round(run, a, log, st)
        with mock.patch.object(cc.os, 'stat', other), mock.patch.object(cc, 'one_round', one):
            code, result, _ = self.paced(3)
        self.assertEqual((code, result['lifetime_rounds'], sorted(os.listdir(self.vol))), (3, 1, ['f-000001', 'ledger']))

    def test_of_two_mounts_on_one_point_the_last_counts(self):
        info = self.top / 'mountinfo'
        line = '%d 1 0:%d / %s rw - %s %s rw\n'
        info.write_text(line % (1, 1, '/', 'xfs', '/dev/x') + line % (2, 2, '/mnt/a', 'nfs', 'h:/') + line % (3, 3, '/mnt/a', 'tmpfs', 'none')
                        + line % (4, 4, '/mnt/a\\040b', 'nfs', 'h:/'))
        self.assertEqual(cc.mount_point('/mnt/a/canary', str(info)), '/mnt/a')
        self.assertEqual(cc.mount_point('/mnt/a b/canary', str(info)), '/mnt/a b')
        self.assertEqual(cc.mount_point('/mnt/ab', str(info)), '/')
        self.assertEqual(cc.base.mount_of('/mnt/a/canary', str(info)), ('tmpfs', 'none'))

    def test_buffered_reads_are_refused_on_a_mount(self):
        with mock.patch.object(cc.base, 'REQUIRE_MOUNT', True), mock.patch.object(cc.base, 'require_nfs', lambda d: None):
            self.assertEqual(self.paced(1, '--buffered')[0], 2)
        self.assertEqual(os.listdir(self.vol), [])


class OwnFaults(Local):
    """Review, C5 and the pace: what the tool itself may do wrong is no failure of the volume."""

    def test_short_writes_to_the_log_are_finished(self):
        real = os.write

        def short(fd, data):
            return real(fd, data[:7])
        with mock.patch.object(cc.os, 'write', short):
            self.good(2)
        self.assertEqual(self.check()['verdict'], 'pass')
        self.assertEqual((self.vol / 'f-000002').read_bytes(), cc.content(SEED, 2))

    def test_only_a_line_before_a_start_may_be_torn(self):
        self.good(2)
        self.cut_at('rename', True)
        torn = self.log.read_text()[:-4]
        self.log.write_text(torn)
        self.assertEqual(self.paced(2)[1]['verdict'], 'unknown')  # it goes on, and round 3 stays cut
        lines = self.log_lines()
        at = next(i for i, line in enumerate(lines) if cc.unseal(line.rstrip('\n')) is None)
        self.assertTrue(cc.unseal(lines[at + 1].rstrip('\n')).startswith('START '))
        result = self.check()
        self.assertEqual((result['verdict'], result['cut'], result['complete'], result['failures']), ('unknown', [3], 4, []))
        self.log.write_text(''.join(lines[:at + 1] + lines[at + 2:]))  # the same line, with no START after it
        self.assertFails('line %d is damaged' % (at + 1))

    def test_the_lock_is_let_go_when_the_workload_dies(self):
        self.good(1)
        self.cut_at('append', False)
        self.assertEqual(self.paced(1)[0], 3)  # not 2: it runs, and the cut round stays unknown

    def test_missed_rounds_are_skipped_and_counted(self):
        now, starts, real = [0.0], [], cc.one_round

        def one(run, a, log, st):
            starts.append(now[0])
            now[0] += 750 if st['n'] == 2 else 2  # round 2 waits over two slots
            return real(run, a, log, st)

        def sleep(seconds):
            now[0] += seconds
        clock = mock.Mock(wraps=cc.time, monotonic=lambda: now[0], sleep=sleep)
        with mock.patch.object(cc, 'time', clock), mock.patch.object(cc, 'one_round', one):
            code, result, _ = self.call('paced', '--rounds', '8', '--interval', '300')
        # round 2 began at 300 and ended at 1050: the slots at 600 and 900 are gone, the next is 1200
        self.assertEqual(starts, [0.0, 300.0, 1200.0, 1500.0, 1800.0, 2100.0])
        self.assertEqual((code, result['lifetime_rounds'], result['skipped_rounds'], result['complete']), (0, 6, 2, 6))
        self.assertEqual([cc.unseal(line.rstrip('\n')) for line in self.log_lines() if 'SKIP' in line], ['SKIP 2'])

    def test_call_uses_interval_zero_once(self):
        """The helper's own --interval comes first; a later one wins."""
        code, result, _ = self.call('paced', '--rounds', '2', '--interval', '0')
        self.assertEqual((code, result['skipped_rounds']), (0, 0))


class Looks(Local):
    """The second and third look of the review (D1 to D7 in REVIEW-sk5.md), from the tool's side."""

    def failing_add(self, *kinds):
        real = cc.Log.add

        def add(log, text):
            if text.startswith(kinds):
                raise OSError(errno.ENOSPC, 'the log\'s disk is full')
            real(log, text)
        return mock.patch.object(cc.Log, 'add', add)

    def test_a_failed_check_stays_fail_when_the_log_cannot_take_it(self):
        """D1: the file is back at the lifetime's last look, and the log has no FAILED."""
        real, looks = cc.read_volume, []

        def read(run, a):
            ledger, files = real(run, a)
            looks.append(1)
            if len(looks) == 2:
                files.pop('f-000002')
            return ledger, files
        self.good(1)
        with mock.patch.object(cc, 'read_volume', read), self.failing_add('FAILED', 'STOP'):
            code, result, _ = self.paced(4, '--check-every', '3')
        self.assertEqual((code, result['verdict']), (1, 'fail'), result)
        self.assertIn('an earlier check in this lifetime failed: f-000002', result['failures'][0])
        self.assertEqual(len(result['unknown']), 2)  # the periodic check's CHECK has no result, and why
        self.assertIn('a check (full) began and its result is not in the log', result['unknown'][0])
        self.assertEqual(result['unknown'][1], 'the log could not take a line: ENOSPC')
        self.assertNotIn('FAILED', self.log.read_text())
        self.assertNotEqual(self.paced(1)[0], 2)  # the lock on the log was let go

    def test_a_line_torn_between_two_rounds_is_unknown_for_good(self):
        self.good(3)
        with open(self.log, 'a') as f:
            f.write('FAILED f-0000')
        self.assertEqual(self.check()['unknown'], ['outside log: line %d was torn between two rounds: what it said is not known' % len(self.log_lines())])
        code, result, _ = self.paced(2)
        self.assertEqual((code, result['verdict'], result['complete']), (3, 'unknown', 5))
        self.assertEqual(self.check()['verdict'], 'unknown')

    def test_a_line_torn_in_a_round_is_the_cut_round_only(self):
        self.good(3)
        self.cut_at('create', True)
        with open(self.log, 'a') as f:
            f.write('ACK 4 fi')
        result = self.check()
        self.assertEqual((result['verdict'], result['cut'], len(result['unknown'])), ('unknown', [4], 1))

    def test_names_that_are_no_text(self):
        self.assertEqual([cc.shown(n) for n in ('f-000001', '.other', 'a b', 'a\nFAILED x', os.fsdecode(b'\xff'))],
                         ['f-000001', '.other', "'a b'", "'a\\nFAILED x'", "'\\udcff'"])
        self.good(2)
        for name in (b'\xff', b'a\nb'):
            os.close(os.open(os.fsencode(self.vol) + b'/' + name, os.O_CREAT | os.O_WRONLY))
        code, result, lines = self.paced(1)
        self.assertEqual((code, result['verdict'], len(result['failures'])), (1, 'fail', 2))
        log = cc.Log(str(self.top / 'other.log'), 'LOG')
        self.addCleanup(log.close)
        log.add('FAILED %s\nEND 1' % os.fsdecode(b'\xff'))
        self.assertEqual(cc.unseal((self.top / 'other.log').read_text().splitlines()[-1]), 'FAILED \\udcff\\nEND 1')

    def test_an_error_line_after_the_round_s_end(self):
        """D4: only the ERR of the round that just ended is the log's own disk."""
        self.good(2)
        text = self.log.read_text()
        self.assertEqual(cc.read_rounds(text + cc.seal('ERR 2 9 EIO'), SEED)[1:], ([], []))
        self.assertEqual(cc.read_rounds(text + cc.seal('ERR 1 9 EIO'), SEED)[1], ['outside log: a line ERR outside its round'])
        self.assertEqual(cc.read_rounds(text + cc.seal('ERR x'), SEED)[1], ['outside log: a line ERR outside its round'])

    def test_the_log_itself_is_locked(self):
        """D3: also without LOG.lock, and by whatever name."""
        self.good(1)
        first = cc.Log(str(self.log), 'x')
        self.addCleanup(first.close)
        with self.assertRaises(cc.base.Refused):
            cc.Log(str(self.log), 'x')
        alias = self.top / 'alias'
        alias.symlink_to(self.log)
        for log in (self.log, alias):
            out = io.StringIO()
            self.assertEqual(cc.main(['paced', '--dir', str(self.vol), '--log', str(log), '--rounds', '1', '--interval', '0'], out), 2)
            self.assertIn('another workload holds %s\n' % self.log, out.getvalue())
        first.close()
        self.assertEqual(self.paced(1)[0], 0)
        self.assertFalse((self.top / 'alias.lock').exists())  # one name for the log and what is beside it

    def test_the_kernel_is_asked_for_the_mount(self):
        """D2: the mount that the names point to must be the one the open directory is on."""
        fd = os.open(self.vol, os.O_RDONLY)
        self.addCleanup(os.close, fd)
        self.assertTrue(cc.mount_id(fd).isdigit())
        self.assertTrue(cc.on_top(fd, os.path.realpath(self.vol)))
        info = self.top / 'mountinfo'
        info.write_text('21 1 0:1 / / rw - xfs disk rw\n35 21 0:2 / /mnt/a rw - nfs s:/ rw\n36 21 0:3 / /mnt/a rw - tmpfs none rw\n')
        self.assertEqual((cc.picked('/mnt/a/canary', str(info)), cc.picked('/mnt/b', str(info))), (('/mnt/a', '36'), ('/', '21')))
        real = cc.picked
        with mock.patch.object(cc, 'picked', lambda path, *info: (real(path, *info)[0], '0')):  # the names point to another mount
            code, result, _ = self.paced(1)
        self.assertEqual((code, os.listdir(self.vol), self.log.exists()), (2, [], False))
        self.assertIn('another mount hides that one', result['refused'])
        with mock.patch.object(cc, 'mount_id', lambda fd: None):  # a kernel that does not say: no guess
            self.assertEqual(self.paced(1)[0], 2)

    def test_a_mount_that_hides_the_place_later(self):
        real, state = cc.one_round, {}

        def one(run, a, log, st):
            if st['n'] == 2:
                state['patch'] = mock.patch.object(cc, 'reached', lambda path: False)
                state['patch'].start()
                self.addCleanup(state['patch'].stop)
            return real(run, a, log, st)
        with mock.patch.object(cc, 'one_round', one):
            code, result, _ = self.paced(3)
        self.assertEqual((code, result['verdict'], sorted(os.listdir(self.vol))), (3, 'unknown', ['f-000001', 'ledger']))
        self.assertIn('moved', result)

    def test_the_identity_beside_the_log(self):
        """D5: a log that is not shown to be this run's never passes, and nothing is written for it."""
        self.good(3)
        beside, text = Path(str(self.log) + '.run'), self.log.read_text()
        for change, why in ((lambda: beside.write_text('0' * 32 + '\n'), 'the log is of another run than the identity beside it'),
                            (beside.unlink, 'the run\'s identity beside the log cannot be read: ENOENT')):
            change()
            self.assertEqual((self.check()['verdict'], self.check()['unknown']), ('unknown', [why]))
            for args in ((), ('--resume',)):
                code, result, _ = self.paced(1, *args)
                self.assertEqual((code, result['verdict'], self.log.read_text()), (3, 'unknown', text))
        (self.vol / 'f-000003').unlink()
        self.assertEqual(self.check()['verdict'], 'fail')  # a loss is still told

    def hide(self, *hidden, times=10**6):
        real, left = cc.list_names, [times]

        def names(fd):
            left[0] -= 1
            return [n for n in real(fd) if n not in hidden] if left[0] >= 0 else real(fd)
        return mock.patch.object(cc, 'list_names', names), left

    def test_a_list_alone_never_says_missing(self):
        """D6: by its name too; if the two differ, again, and then it is not known."""
        self.good(4)
        text = self.log.read_text()
        patch, left = self.hide('f-000003')
        with patch, mock.patch.object(cc.time, 'sleep') as sleep:
            result = self.check()
        self.assertEqual((result['verdict'], 10**6 - left[0], sleep.call_count), ('unknown', cc.LOOKS, cc.LOOKS - 1))
        self.assertEqual(result['unknown'], ['f-000003: the list of the directory does not show it, an open by its name finds it'])
        patch, left = self.hide('ledger')
        with patch, mock.patch.object(cc.time, 'sleep'):
            self.assertEqual((self.check()['verdict'], self.check()['unreadable']), ('unknown', True))
            self.assertEqual((self.paced(1)[0], self.log.read_text()), (3, text))  # no write on a volume that cannot be read
        patch, left = self.hide('ledger', 'f-000002', times=cc.LOOKS - 1)
        with patch, mock.patch.object(cc.time, 'sleep'):
            self.assertEqual(self.check()['verdict'], 'pass')
        (self.vol / 'f-000002').unlink()
        patch, left = self.hide('f-000002', 'f-000003', times=1)
        with patch, mock.patch.object(cc.time, 'sleep'):
            result = self.check()
        self.assertEqual(result['failures'], ['f-000002 was acknowledged and is missing from the volume'])

    def test_no_look_by_name_when_the_list_is_whole(self):
        """The cost of a check stays what was measured: one read for each name."""
        self.good(4)
        code, result, lines = self.call('check')
        self.assertEqual(sum(' read-direct ' in line for line in lines), 5, lines)
        self.assertEqual(sum(' list ' in line for line in lines), 1)

    def test_the_client_s_own_names(self):
        """D7: .nfsXXXX is no foreign file: unknown while it is there, never FAILED."""
        self.good(2)
        own = self.vol / '.nfs000000000000002a00000001'
        own.write_bytes(cc.content(SEED, 1))
        self.assertEqual(self.check()['unknown'], ['%s is the client\'s own name of a removed file that is still open' % own.name])
        code, result, _ = self.paced(2, '--check-every', '1')
        self.assertEqual((code, result['verdict'], result['lifetime_rounds']), (3, 'unknown', 1))
        self.assertNotIn('FAILED', self.log.read_text())
        own.unlink()
        self.assertEqual(self.check()['verdict'], 'pass')
        for name in ('.nfs', '.nfs0000', '.nfsXYZ0000000000', 'x.nfs000000000000002a00000001', '.nfs000000000000002a00000001x'):
            (self.vol / name).write_bytes(b'x')
            self.assertEqual(self.check()['failures'], ['%s is on the volume and belongs to no round' % name])
            (self.vol / name).unlink()


class CheckLine(Local):
    """The review's last look (D8 to D10 in REVIEW-sk5.md), from the tool's side."""

    def texts(self):
        return [cc.unseal(line.rstrip('\n')) for line in self.log_lines()]

    def test_a_check_line_goes_before_each_check_and_read_back(self):
        self.good(3)
        flag = self.top / 'read-only'
        flag.touch()
        self.assertEqual(self.paced(2, '--check-every', '1', '--read-only-flag', str(flag))[0], 0)
        kinds = [t.split()[0] + (' ' + t.split()[1] if t.startswith('CHECK ') else '') for t in self.texts()[1:]]
        self.assertEqual(kinds[-12:], ['START'] + ['CHECK read', 'READONLY', 'CHECK full', 'CHECKED'] * 2 + ['CHECK full', 'CHECKED', 'STOP'])
        for i, kind in enumerate(kinds):
            if kind.startswith('CHECK '):
                self.assertIn(kinds[i + 1], ('READ', 'READONLY', 'CHECKED'), i)
            if kind in ('READ', 'READONLY', 'CHECKED'):
                self.assertTrue(kinds[i - 1].startswith('CHECK '), i)
        self.assertEqual(self.texts()[-2], 'CHECKED pass')

    def test_a_check_without_its_result_is_unknown_for_good(self):
        """A kill, or a log that takes no more, between the line and the answer."""
        for line in ('CHECK full', 'CHECK read 2'):
            self.setUp()
            self.good(3)
            with open(self.log, 'a') as f:
                f.write(cc.seal(line))
            self.assertEqual(self.check()['unknown'], ['outside log: line %d: a check (%s) began and its result is not in the log' % (len(self.log_lines()), line[6:])])
            code, result, _ = self.paced(2)
            self.assertEqual((code, result['verdict'], result['complete'], len(result['unknown'])), (3, 'unknown', 5, 1))
            self.assertEqual(self.check()['verdict'], 'unknown')

    def test_no_check_runs_when_its_line_cannot_be_written(self):
        real = cc.Log.add

        def add(log, text):
            if text.startswith('CHECK full'):
                raise OSError(errno.ENOSPC, 'the log\'s disk is full')
            real(log, text)
        with mock.patch.object(cc.Log, 'add', add), mock.patch.object(cc, 'full_check', side_effect=AssertionError('a check ran')):
            code, result, _ = self.paced(4, '--check-every', '2')
        self.assertEqual((code, result['verdict'], result['lifetime_rounds']), (3, 'unknown', 2))
        self.assertEqual(result['unknown'], ['the log could not take the line before a check, so no check ran', 'the log could not take a line: ENOSPC'])
        self.assertEqual(self.check()['verdict'], 'pass')  # nothing was looked at, so nothing is owed

    def test_a_read_back_is_not_made_when_its_line_cannot_be_written(self):
        real = cc.Log.add

        def add(log, text):
            if text.startswith('CHECK read'):
                raise OSError(errno.EROFS, 'the log\'s disk is read-only')
            real(log, text)
        with mock.patch.object(cc.Log, 'add', add), mock.patch.object(cc, 'read_name', side_effect=AssertionError('a read')):
            code, result, _ = self.paced(3)
        self.assertEqual((code, result['verdict'], result['error']), (3, 'unknown', 'EROFS'))
        self.assertEqual(self.check()['cut'], [2])

    def test_a_wrong_read_back_is_in_the_result_when_the_log_takes_no_more(self):
        self.good(3)
        add, older = cc.Log.add, cc.read_older

        def full(log, text):
            if text.startswith(('BAD', 'CHECK full', 'STOP')):
                raise OSError(errno.ENOSPC, 'the log\'s disk is full')
            add(log, text)

        def read(run, a, log, st, tag):
            with mock.patch.object(cc, 'read_name', lambda a, name: b'\0' * cc.SIZE):
                return older(run, a, log, st, tag)
        with mock.patch.object(cc.Log, 'add', full), mock.patch.object(cc, 'read_older', read):
            code, result, _ = self.paced(1)
        self.assertEqual((code, result['verdict']), (1, 'fail'), result)
        self.assertEqual(result['failures'], ['%s was read back with other bytes than were written' % result['bad']])
        self.assertNotIn('BAD', self.log.read_text())
        self.assertEqual(self.check()['verdict'], 'unknown')  # the CHECK has no result: not a pass

    def test_a_check_beside_a_workload_that_is_checking(self):
        """The CHECK at the log's end is not the reader's own: it cannot know the result."""
        self.good(3)
        seen = []
        real = cc.full_check

        def full(run, a):
            v = real(run, a)
            if a.workload == 'paced':
                seen.append(self.check()['verdict'])
            return v
        with mock.patch.object(cc, 'full_check', full):
            self.assertEqual(self.paced(1)[0], 0)
        self.assertEqual((seen, self.check()['verdict']), (['unknown'], 'pass'))

    def damaged(self, text, at, count=1):
        lines = text.splitlines(keepends=True)
        return ''.join(lines[:at] + ['x' + line[1:] for line in lines[at:at + count]] + lines[at + count:])

    def test_damaged_lines_in_a_row(self):
        """D9: before a START or at the log's end they were torn; anywhere else they are damage."""
        self.good(2)
        self.paced(2)
        text, lines = self.log.read_text(), self.texts()
        start = max(i for i, t in enumerate(lines) if t.startswith('START '))
        for at, count, want in ((start - 2, 2, 'unknown'), (start - 1, 1, 'unknown'), (len(lines) - 2, 2, 'unknown'), (len(lines) - 1, 1, 'unknown'),
                                (start - 3, 2, 'fail'), (start + 1, 1, 'fail'), (start - 2, 3, 'fail'), (2, 1, 'fail'), (0, 1, 'fail')):
            self.log.write_text(self.damaged(text, at, count))
            self.assertEqual(self.check()['verdict'], want, (at, count))
        self.log.write_text(text[:5])
        self.assertEqual(self.check()['verdict'], 'fail')  # a torn first line does not explain what is on the volume

    def test_the_line_break_and_the_start_are_one_write(self):
        self.good(2)
        with open(self.log, 'a') as f:
            f.write('STO')
        writes, real = [], os.write

        def write(fd, data):
            writes.append(bytes(data))
            return real(fd, data)
        with mock.patch.object(cc.os, 'write', write):
            self.paced(1)
        first = next(w for w in writes if b'START ' in w)
        self.assertTrue(first.startswith(b' ~\nSTART '), first)
        self.assertNotIn(b'\n', writes[:writes.index(first)])

    def test_a_line_that_lacked_only_its_line_break_never_gets_whole(self):
        """Review sk5, D11: the disk was full for the last byte of an INTENT. The next lifetime ends
        that line with a mark: its seal does not fit, so it is a torn line and not a round. Torn where
        no round was open, it makes the run unknown for good, as any such line; never fail."""
        self.good(2)
        whole = cc.seal('INTENT 3 %s - 1.000' % ('0' * 64))
        with open(self.log, 'a') as f:
            f.write(cc.seal('START 1.000') + whole[:-1])
        self.paced(1)
        text = self.log.read_text()
        self.assertIn(whole[:-1] + ' ~\nSTART ', text)
        self.assertEqual(text.count('\nINTENT 3 '), 2)
        v = self.check()
        self.assertEqual((v['verdict'], v['failures']), ('unknown', []))

    def test_a_header_that_never_got_whole(self):
        """The first start's disk was full: nothing was ever written to the volume."""
        self.log.write_text('LOG 2 hfs-c')
        Path(str(self.log) + '.run').write_text('0' * 32 + '\n')
        result = self.check()
        self.assertEqual((result['verdict'], result['failures']), ('unknown', []))

    def gone(self, name, error):
        names, read = cc.list_names, cc.read_name

        def reads(a, n):
            if n == name:
                raise OSError(error, 'attack')
            return read(a, n)
        return mock.patch.multiple(cc, list_names=lambda fd: [n for n in names(fd) if n != name], read_name=reads)

    def test_gone_is_proven_by_a_directory_opened_anew(self):
        """D10: not in the list and stale by its name. A lifetime holds an old directory; `check` opens it anew."""
        self.good(4)
        with self.gone('f-000003', errno.ESTALE), mock.patch.object(cc.time, 'sleep'):
            result = self.check()
            self.assertEqual(result['failures'], ['f-000003 was acknowledged; a directory opened anew does not list it and it cannot be opened: ESTALE'])
            code, held, _ = self.paced(1, '--check-every', '1')
        self.assertEqual((code, held['verdict']), (3, 'unknown'))
        self.assertNotIn('FAILED', self.log.read_text())
        for error in (errno.EIO, errno.EACCES):
            with self.gone('f-000003', error), mock.patch.object(cc.time, 'sleep'):
                result = self.check()
            self.assertEqual((result['verdict'], result['unknown']),
                             ('unknown', ['f-000003 cannot be read: %s by its name, and the list of the directory does not show it' % errno.errorcode[error]]))
        with self.gone('ledger', errno.ESTALE), mock.patch.object(cc.time, 'sleep'):
            self.assertIn('the ledger was acknowledged; a directory opened anew does not list it', self.check()['failures'][0])

    def test_wrong_bytes_behind_a_list_that_lacks_the_name(self):
        self.good(4)
        (self.vol / 'f-000003').write_bytes(b'\0' * cc.SIZE)
        names = cc.list_names
        with mock.patch.object(cc, 'list_names', lambda fd: [n for n in names(fd) if n != 'f-000003']), mock.patch.object(cc.time, 'sleep'):
            self.assertEqual(self.check()['failures'], ['f-000003 is not what was written'])

    def test_the_client_s_own_name_holds_what_the_run_wrote(self):
        self.good(10)
        own = self.vol / '.nfs000000000000002a00000001'
        for data, want in ((cc.content(SEED, 1), 'unknown'), (cc.content(SEED, 9), 'unknown'), (b'foreign', 'fail'), (cc.content(SEED, 11), 'fail'),
                           (cc.content('other', 1), 'fail'), (b'', 'fail')):
            own.write_bytes(data)
            self.assertEqual(self.check()['verdict'], want, data[:8])
        own.unlink()
        for name in ('.nfs000000000000002a0000000', '.nfs000000000000002a000000011', '.nfs000000000000002A00000001'):
            (self.vol / name).write_bytes(cc.content(SEED, 1))
            self.assertEqual(self.check()['verdict'], 'fail', name)
            (self.vol / name).unlink()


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
