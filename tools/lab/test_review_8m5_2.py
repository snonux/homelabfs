"""Attacks of the second look at 8m5 (K2, kills that land inside a call, and its total over several runs) on 589e9fa8.

A test whose name begins with d1 to d3 or small showed that finding of docs/reviews/20261227-8m5-second-look.md; all are
cured, so it passes now. "Cures" attacks those cures, on b4a1a5140; its tests e1 showed the finding of the
report's section "The cures", which is cured too. The one with expectedFailure, f1, shows what is open there on 2c1f9430b.
The others are attacks that failed.

    python3 -B -m unittest discover -s tools/lab -p 'test_review_8m5_2.py' -v
"""
from pathlib import Path
from unittest import expectedFailure, mock
import contextlib
import io
import os
import re
import shutil
import subprocess
import tempfile
import unittest

import evidence_scrub
import restart_pair_inside as inside
import restart_pair_total as total
import restart_pair_wire as wire
import test_restart_pair_inside as author  # not its classes by name: unittest would run them here once more
from test_restart_pair import RUN
from test_restart_pair_inside import Net


def told_of(net):
    return inside.Wire('k2-004-wire', '\n'.join(net.told()))


def two_waiting(first, second):
    """Two calls on one connection at the kill, the older one first, each (kind, what the server answers to it afterwards)."""
    net = Net()
    net.connect(990)
    for i, (kind, _) in enumerate((first, second)):
        net.call(999.5 + i / 100, 100 + i, kind, '%s-1-00000%d' % (kind, i))
    net.packet(1000.01, False, 4)
    net.connect(1003, (55, 66))
    for i, (kind, status) in enumerate((first, second)):
        net.call(1003.1, 100 + i, kind, '%s-1-00000%d' % (kind, i))
        net.answer(1003.2, 100 + i, status)
    return told_of(net)


def ask(*directories):
    out = io.StringIO()
    with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
        status = total.main(list(map(str, directories)))
    return status, out.getvalue()


class Order(unittest.TestCase):
    """The server reads the calls of a connection one after the other, so one behind was not carried out before the one ahead."""

    def test_d1_carried_out_behind_one_that_was_not(self):
        """"No such file" for the rm behind a mkdir that was not carried out: the server never had the rm, so its file was lost."""
        self.assertEqual(two_waiting(('mkdir', 0), ('rm', 2)).inside('rm'), [])

    def test_d1_a_run_of_it_and_the_total_say_pass(self):
        """At each of 40 kills an acknowledged file is lost before its rm; the evidence shows it, and rm is a PASS with 40 of 20."""
        run = author.run_of(type(self), hit=('mkdir', 'rm'), carried=('rm',), queue=True)
        run.go()
        self.assertNotRegex(ask(run.evidence)[1], r'\| rm \| PASS \|')

    def test_carried_out_behind_one_that_was_too(self):
        """With rm in the second place this test asked for too much: see e1."""
        self.assertEqual(len(two_waiting(('mkdir', 17), ('mkdir', 17)).inside('mkdir')), 2)

    def test_not_carried_out_behind_another(self):
        for ahead in (0, 17):
            self.assertEqual(two_waiting(('mkdir', ahead), ('fsync', 0)).inside('fsync'), [])

    def test_two_connections_each_have_an_oldest(self):
        """A call on a connection that is idle at the kill is no reason to take one from the other's queue."""
        net, other = Net(), Net(client=777)
        net.connect(990)
        other.connect(990.5)
        net.call(999.5, 1, 'mkdir', 'mkdir-1-000001')
        net.call(999.6, 2, 'fsync', 'sync-1-000001')
        other.call(999.7, 3, 'rm', 'rm-1-000001')
        other.answer(999.8, 3, 0)
        net.out += other.out[1:]
        net.packet(1000.01, False, 4)
        net.connect(1003, (55, 66))
        for xid, kind, name in ((1, 'mkdir', 'mkdir-1-000001'), (2, 'fsync', 'sync-1-000001')):
            net.call(1003.1, xid, kind, name)
            net.answer(1003.2, xid, 0)
        found = told_of(net)
        self.assertEqual([len(found.inside(k)) for k in ('mkdir', 'fsync', 'rm')], [1, 0, 0])

    def test_lost_before_and_never_again_until_after_the_kill(self):
        """Sent on a connection that ended before the kill, and again only after it: no call of this kill."""
        net = Net()
        net.connect(990)
        net.call(994, 0xabc, 'fsync', 'sync-1-000004')
        net.packet(995, False, 4)
        net.connect(996, (55, 66))
        net.packet(1000.01, False, 4)
        net.connect(1003, (77, 88))
        net.call(1003.1, 0xabc, 'fsync', 'sync-1-000004')
        net.answer(1003.2, 0xabc, 0)
        self.assertEqual(told_of(net).inside('fsync'), [])

    def test_small_the_first_file_of_mv_is_a_kill_under_excl(self):
        """The sheet: "the folders and first files that each writer makes do not count". This one has a name like a round's."""
        net = Net()
        net.connect(990)
        net.call(999, 1, 'excl', 'mv-1-000000')
        net.answer(999.1, 1, 0, 999)
        net.packet(1000.01, False, 4)
        self.assertEqual(told_of(net).calls['excl'], 0)


class Total(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        """A good run whose 40 kills hit each kind; one that ended by plan after 12."""
        cls.t = Path(tempfile.mkdtemp(prefix='hfs-8m5-second-'))
        cls.addClassCleanup(shutil.rmtree, cls.t)
        cls.long = author.run_of(cls)
        cls.short = author.run_of(cls, starts=lambda n: 61 if n == 12 else 3)
        assert (cls.long.go(), cls.short.go()) == (0, 3), cls.long.said + cls.short.said

    def named(self, run, n):
        """A copy of the run's evidence as run rN."""
        to = Path(tempfile.mkdtemp(dir=self.t)) / 'e'
        shutil.copytree(run.evidence, to)
        for path in to.iterdir():
            path.write_text(path.read_text().replace(RUN, RUN.rsplit('-', 1)[0] + '-r%d' % n))
        return to

    def test_d2_a_run_that_stopped_at_its_end(self):
        """"end" finds a process in the jail that nobody knows: the driver says RESULT STOP and 1, and the total PASS and 0."""
        run = author.run_of(type(self), fault={'end': lambda lines: (1, ['LEFT 77 /bin/homelabfs nfs-serve', *lines])})
        self.assertEqual(run.go(), 1)
        self.assertIn('RESULT STOP', run.said)
        self.assertEqual(ask(run.evidence)[0], 1)

    def test_d3_the_table_says_which_runs(self):
        """r2 is left out, by mistake or because it was a FAIL: the table must let a reader see that."""
        said = ask(self.named(self.long, 1), self.named(self.short, 3))[1]
        self.assertRegex(said, r'-r1\b.*-r3\b')

    def test_small_the_same_kills_under_another_name(self):
        """12 kills, twice: the times of all kills are the same, so it is one run, and 12 are not 20."""
        self.assertNotEqual(ask(self.named(self.short, 1), self.named(self.short, 2))[0], 0)

    def test_one_run_and_what_read_again_made_of_it(self):
        copy = self.t / 'again'
        shutil.copytree(self.short.evidence, copy)
        self.assertEqual(ask(self.short.evidence, copy)[0], 2)
        self.assertEqual(ask(self.short.evidence, str(self.short.evidence) + '/')[0], 2)

    def test_scrubbed_runs(self):
        runs = [self.named(self.long, 1), self.named(self.short, 2)]
        before = ask(*runs)
        for path in runs:
            with contextlib.redirect_stdout(io.StringIO()):
                evidence_scrub.main([str(path)])
        self.assertEqual((ask(*runs), before[0]), (before, 0))

    def test_a_good_run_does_not_cover_for_a_damaged_one(self):
        """Each in the 5th kill of the second run: nothing of it is passed over in silence, and nothing ends in a PASS."""
        for end, spoil in (('-wire.calls', Path.unlink), ('-wire.calls', lambda p: p.write_text('')), ('-wire.txt', Path.unlink), ('-burst.txt', lambda p: p.write_text(p.read_text()[:-20])),
                           ('-wire.calls', lambda p: p.write_text(re.sub(r'(?m)^AGAIN .*\n', '', p.read_text()))),
                           ('-wire.calls', lambda p: p.write_text(re.sub(r'(?m)^(AGAIN .*) (?:begun|behind) (.*) -$', r'\1 unanswered \2', p.read_text())))):
            bad = self.named(self.short, 2)
            path = sorted(bad.glob('*' + end))[4]
            spoil(path)
            status, said = ask(self.named(self.long, 1), bad)
            with self.subTest(end=end):
                self.assertNotEqual(status, 0, said)

    def test_a_run_that_stopped_before_its_first_turn(self):
        bad = self.named(self.short, 2)
        turns = bad / 'turns.txt'
        turns.write_text(''.join(x for x in turns.read_text().splitlines(True) if not x.startswith('k2-')))
        self.assertEqual(ask(self.named(self.long, 1), bad)[0], 1)
        turns.unlink()
        self.assertEqual(ask(self.named(self.long, 1), bad)[0], 2)

    def test_a_shorter_run_without_a_reason(self):
        """The turns of the last kills are cut out of the evidence: 12 kills and no slow start are no run that ended by plan."""
        bad = self.named(self.short, 2)
        arm = sorted(bad.glob('*-arm.txt'))[11]
        text = arm.read_text()
        asked = float(re.search(r'READ asked (\S+)', text)[1])
        arm.write_text(re.sub(r'READ settled \S+', 'READ settled %.3f' % (asked + 3), text))
        self.assertEqual(ask(self.named(self.long, 1), bad)[0], 1)


class Cures(unittest.TestCase):
    """What b4a1a5140 made of D1 to D3."""

    @staticmethod
    def after(net, *calls):
        """The kill's RST, a new connection, and each (xid, kind, name, status, ctime...) once more with its answer."""
        net.packet(1000.01, False, 4)
        net.connect(1003, (55, 66))
        for xid, kind, name, *answer in calls:
            net.call(1003.1, xid, kind, name)
            net.answer(1003.2, xid, *answer)
        return told_of(net)

    def waiting(self, *calls):
        """The calls (kind, time, status, ctime...) wait on one connection, in this order."""
        net = Net()
        net.connect(990)
        names = ['%s-1-%06d' % (kind, i) for i, (kind, *_) in enumerate(calls)]
        for i, (kind, at, *_) in enumerate(calls):
            net.call(at, 100 + i, kind, names[i])
        return self.after(net, *((100 + i, kind, names[i], *answer) for i, (kind, _, *answer) in enumerate(calls)))

    def test_e1_no_such_file_behind_a_write(self):
        """Nobody can tell whether the WRITE ahead was carried out, so nobody can tell that the server ever had the rm."""
        self.assertEqual(self.waiting(('fsync', 999.5, 0), ('rm', 999.6, 2)).inside('rm'), [])

    def test_e1_no_such_file_behind_a_call_that_was_carried_out(self):
        """The kill can have come before the answer to the one ahead, and then the server never had the rm either."""
        self.assertEqual(self.waiting(('mkdir', 999.5, 17), ('rm', 999.6, 2)).inside('rm'), [])

    def test_e1_no_such_file_behind_a_call_of_no_kind(self):
        """A GETATTR ahead has no line at all: the judge sees only a rm that is "behind"."""
        net = Net()
        net.connect(990)
        net.packet(999.4, True, 24, net.record(author.number(5, 0, 2, wire.NFS, 3, 1, 0, 0, 0, 0)))
        net.call(999.5, 7, 'rm', 'rm-1-000001')
        self.assertEqual(self.after(net, (7, 'rm', 'rm-1-000001', 2)).inside('rm'), [])

    def test_e1_a_run_of_it_and_the_total_say_pass(self):
        """As D1, with a WRITE ahead: at each of 40 kills a file is lost before its rm, and rm is a PASS with 40 of 20."""
        run = author.run_of(type(self), hit=('fsync', 'rm'), carried=('rm',), queue=True)
        run.go()
        self.assertNotRegex(ask(run.evidence)[1], r'\| rm \| PASS \|')

    def test_the_run_says_that_nothing_explains_them(self):
        """They do not count, they are no FAIL, and the run's own table names them. A rm that was begun counts as before."""
        run = author.run_of(type(self), hit=('fsync', 'rm'), carried=('rm',), queue=True)
        self.assertEqual(run.go(), 3)
        self.assertIn('40 OF THOSE FOUND NO FILE', run.said)
        both = self.waiting(('rm', 999.5, 2), ('mv', 999.6, 2))
        self.assertEqual([(len(both.inside(k)), len(both.unproved(k)), both.waited(k)) for k in ('rm', 'mv')], [(1, 0, 0), (0, 1, 1)])

    @expectedFailure
    def test_f1_the_total_says_it_too(self):
        """The total is what is read before the key is set, and it does not have the 40 files that nothing explains."""
        run = author.run_of(type(self), hit=('fsync', 'rm'), carried=('rm',), queue=True)
        run.go()
        self.assertRegex(ask(run.evidence)[1], '(?i)found no file')

    def test_the_kill_is_at_another_moment_each_time(self):
        at = [author.inside.bytes_before(n) for n in range(1, author.inside.KILLS + 1)]
        self.assertEqual((len(set(at)), min(at) >= 70000, max(at) < 110000), (author.inside.KILLS, True, True))

    def test_exists_behind_a_write_is_proof(self):
        """No name is used twice, so only the server can have made the folder or the file: these may count."""
        self.assertEqual(len(self.waiting(('fsync', 999.5, 0), ('mkdir', 999.6, 17)).inside('mkdir')), 1)
        self.assertEqual(len(self.waiting(('fsync', 999.5, 0), ('excl', 999.6, 0, 999)).inside('excl')), 1)

    def test_calls_of_the_same_time(self):
        """Several calls in one segment have one time: then the order is that of the wire."""
        for calls, never in (((('mkdir', 0), ('rm', 2)), ['rm']), ((('rm', 2), ('mkdir', 0)), []), ((('mkdir', 17), ('mv', 0), ('rm', 2)), ['rm'])):
            found = self.waiting(*((kind, 999.5, status) for kind, status in calls))
            self.assertEqual([a['kind'] for a in found.out_of_order()], never, calls)

    def test_a_contradiction_is_a_fail_of_its_kind_only(self):
        run = author.run_of(type(self), hit=('mkdir', 'rm'), carried=('rm',), queue=True)
        self.assertEqual(run.go(), 1)
        status, said = ask(run.evidence)
        self.assertEqual((status, said.count('| FAIL |')), (1, 1), said)
        self.assertIn('| rm | FAIL | 0 | 0 |', said)

    def test_a_lost_call_ahead(self):
        """It has no AGAIN line, but no run with one is whole."""
        net = Net()
        net.connect(990)
        net.call(999.4, 5, 'mkdir', 'mkdir-1-000001')
        net.call(999.5, 7, 'rm', 'rm-1-000001')
        self.assertEqual(len(self.after(net, (7, 'rm', 'rm-1-000001', 2)).lost), 1)

    def test_a_file_made_between_the_reading_and_the_end(self):
        """By the killed server, so what is behind it is no contradiction. One of the new server is."""
        self.assertEqual(self.done(1000.005), (['yes', 'yes'], 0))
        self.assertEqual(self.done(1003.15), (['no', 'yes'], 1))

    def done(self, ctime):
        net = Net()
        net.connect(990)
        net.call(999.5, 1, 'excl', 'excl-1-000001')
        net.call(999.6, 2, 'mkdir', 'mkdir-1-000001')
        real = author.number
        with mock.patch.object(author, 'number', lambda *v: real(int(ctime), round(ctime % 1 * 1e9)) if v == (int(ctime), 0) else real(*v)):
            found = self.after(net, (1, 'excl', 'excl-1-000001', 0, ctime), (2, 'mkdir', 'mkdir-1-000001', 17))
        return [a['done'] for a in found.again], len(found.out_of_order())

    def test_small_a_run_beside_them_that_cannot_be_read(self):
        """A stopped run whose load.txt ends inside a word: it is passed over, and nobody hears of it."""
        parent, run = Path(tempfile.mkdtemp(prefix='hfs-8m5-beside-')), author.run_of(type(self))
        self.addCleanup(shutil.rmtree, parent)
        self.assertEqual(run.go(), 0)
        for n in (1, 2):
            shutil.copytree(run.evidence, parent / str(n))
        plan = parent / '2/plan.txt'
        plan.write_text(plan.read_text().replace(RUN, RUN.rsplit('-', 1)[0] + '-r2'))
        with open(parent / '2/load.txt', 'a') as f:
            f.write('stop rocky.load=')
        self.assertIn('LEFT OUT', ask(parent / '1')[1])


class Script(author.Capturing):
    """The author's played FreeBSD. Its own tests do not run again here."""

    def test_the_driver_is_gone_when_a_good_strike_ends(self):
        """Nobody reads what it says. Its evidence is whole all the same, and tcpdump does not stay."""
        d = self.armed()
        self.plays['stat'] = 'echo 30000'
        real = subprocess.run

        def gone(command, **more):
            if command[:2] != ['sh', '-s']:
                return real(command, **more)
            read, write = os.pipe()
            os.close(read)
            try:
                done = real(command, **{**more, 'capture_output': False, 'stdout': write, 'stderr': subprocess.DEVNULL})
            finally:
                os.close(write)
            done.stdout = done.stderr = ''
            return done
        with mock.patch.object(subprocess, 'run', gone):
            self.assertNotEqual(self.script('do', RUN, 'k2-005-strike', 'strike', 'a', '30000'), 0)
        self.assertEqual(self.signals(), ['-KILL 4100002', '-INT 4100009'])
        self.assertIn('RESULT OK k2-005-strike', (d / 'evidence/k2-005-strike.txt').read_text())


for _name in [n for n in dir(author.Capturing) if n.startswith('test_')]:
    setattr(Script, _name, None)

if __name__ == '__main__':
    unittest.main()
