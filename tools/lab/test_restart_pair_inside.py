"""Offline tests of K2, kills that land inside a call (task 8m5; docs/lab/Restart-pair.md, "K2").

The captures are built here packet by packet, the evidence is written by the real driver over a played pair, and
Rocky's writers are the real ones on a folder of this machine. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_restart_pair_inside.py' -v
"""
from pathlib import Path
from unittest import mock
import contextlib
import io
import mmap
import os
import re
import shutil
import struct
import tempfile
import threading
import unittest

import evidence_scrub
import restart_pair_inside as inside
import restart_pair_judge as verdict
import restart_pair_wire as wire
import test_restart_pair as base  # not its classes by name: unittest would run them here once more
from test_restart_pair import RUN, Run, World, rocky

KILLED = 1000.0
PORT = 32049
PROCS = {'fsync': wire.WRITE, 'excl': wire.CREATE, 'mkdir': wire.MKDIR, 'rm': wire.REMOVE, 'mv': wire.RENAME}


def number(*values):
    return struct.pack('>%dI' % len(values), *values)


def opaque(data):
    return number(len(data)) + data + bytes(-len(data) % 4)


def arguments(kind, name, mode=wire.EXCLUSIVE):
    handle, name = opaque(b'h' * 30), name.encode()
    if kind == 'fsync':
        return handle + bytes(8) + number(9, 2) + opaque(name + b' data')
    if kind == 'commit':
        return handle + bytes(12)
    more = {'excl': number(mode) + b'verifier', 'mkdir': bytes(24), 'rm': b'', 'mv': handle + opaque(name + b'x')}
    return handle + opaque(name) + more[kind]


class Net:
    """A pcap file of one client and one server."""

    def __init__(self, client=901):
        self.out, self.client, self.at = [b'\xd4\xc3\xb2\xa1' + struct.pack('<HHiIII', 2, 4, 0, 0, 262144, 1)], client, {}

    def packet(self, t, from_client, flags, data=b'', seq=None, keep=True):
        ports = (self.client, PORT) if from_client else (PORT, self.client)
        here = self.at.get(from_client, 0) if seq is None else seq
        tcp = struct.pack('>HHIIBBHHH', *ports, here & 0xffffffff, 0, 0x50, flags, 9000, 0, 0) + data
        ip = struct.pack('>BBHHHBBH4s4s', 0x45, 0, 20 + len(tcp), 0, 0, 64, 6, 0, b'\x0a\x63\x00\x02', b'\x0a\x63\x00\x01')
        frame = b'm' * 12 + b'\x08\x00' + ip + tcp
        frame += bytes(max(0, 60 - len(frame)))  # as Ethernet fills up a short one
        self.out.append(struct.pack('<IIII', int(t), round(t % 1 * 1e6), len(frame), len(frame)) + frame if keep else b'')
        if seq is None:
            self.at[from_client] = here + len(data) + bool(flags & 3)

    def connect(self, t, first=(0xfffffff0, 7)):
        """The sequence numbers of the client run over their end soon."""
        self.at = {True: first[0], False: first[1]}
        self.packet(t, True, 2)
        self.packet(t, False, 18)

    def record(self, data):
        return number(1 << 31 | len(data)) + data

    def call(self, t, xid, kind, name, **more):
        proc = wire.COMMIT if kind == 'commit' else PROCS[kind]
        args = arguments(kind, name, **more)
        self.packet(t, True, 24, self.record(number(xid, 0, 2, wire.NFS, 3, proc, 1) + opaque(b'who' * 9) + number(0, 0) + args))

    def answer(self, t, xid, status, ctime=None):
        more = b'' if ctime is None else number(1) + opaque(b'handle') + number(1) + bytes(wire.CTIME) + number(int(ctime), 0)
        self.packet(t, False, 24, self.record(number(xid, 1, 0, 0, 0, 0, status) + more))

    def bytes(self):
        return b''.join(self.out)

    def told(self):
        return wire.told(self.bytes(), PORT, KILLED).splitlines()


class Captures(unittest.TestCase):
    """What is counted, and what is not."""

    def setUp(self):
        self.net = Net()
        self.net.connect(990)

    def again(self, *answers, kind='mkdir', name='mkdir-1-000004', **more):
        """The kill, a new connection, and the same call once more."""
        self.net.packet(1000.01, False, 4)
        self.net.connect(1003, (55, 66))
        self.net.call(1003.1, 0xabc, kind, name, **more)
        for t, status, *ctime in answers:
            self.net.answer(t, 0xabc, status, *ctime)

    def line(self, start):
        found = [x for x in self.net.told() if x.startswith(start)]
        return found[0] if len(found) == 1 else found

    def test_a_call_inside(self):
        self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.again((1003.2, 17))
        self.assertEqual(self.net.told(), ['CAPTURE packets 8 connections 2 unread 0', 'KILL at 1000.000 closed 0.010000', 'CALLS fsync before 0 after 0 later 0 own 0',
                                           'CALLS excl before 0 after 0 later 0 own 0', 'CALLS mkdir before 1 after 0 later 0 own 1', 'CALLS rm before 0 after 0 later 0 own 0', 'CALLS mv before 0 after 0 later 0 own 0',
                                           'AGAIN mkdir MKDIR mkdir-1-000004 00000abc -0.500000 begun 17 yes -'])

    def test_what_had_been_carried_out(self):
        for kind, name, answer, want in (('mkdir', 'mkdir-1-000004', (0,), 'begun 0 no'), ('rm', 'rm-1-000004', (2,), 'begun 2 yes'),
                                         ('mv', 'mv-1-000004', (2,), 'begun 2 yes'), ('mv', 'mv-1-000004', (0,), 'begun 0 no'),
                                         ('excl', 'excl-1-000004', (0, 999), 'begun 0 yes'), ('excl', 'excl-1-000004', (0, 1003), 'begun 0 no'),
                                         ('excl', 'excl-1-000004', (17,), 'begun 17 half'), ('fsync', 'sync-1-000004', (0,), 'begun 0 unknown'),
                                         ('mkdir', 'mkdir-1-000004', (13,), 'begun 13 unknown')):
            with self.subTest(kind=kind, answer=answer):
                self.setUp()
                self.net.call(999.5, 0xabc, kind, name)
                self.again((1003.2, *answer), kind=kind, name=name)
                line = self.line('AGAIN')
                self.assertIn(' %s ' % name, line)
                self.assertTrue(line.startswith('AGAIN %s ' % kind) and line.endswith(want + ' -'), line)

    def test_what_is_no_call_inside(self):
        self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.net.answer(999.6, 0xabc, 0)
        self.again((1003.2, 17))
        self.assertIn(' answered 17 yes -', self.line('AGAIN'), 'the answer had left the server')
        for t, xid, name in ((1000.0, 0xabc, 'mkdir-1-000004'), (999.5, 0xabd, 'mkdir-1-000004'), (999.5, 0xabc, 'mkdir-1-000005')):
            with self.subTest(t=t, xid=xid, name=name):
                self.setUp()
                self.net.call(t, xid, 'mkdir', name)
                self.again((1003.2, 0))
                self.assertEqual(self.line('AGAIN'), [])
                self.assertEqual(bool(self.line('LOST')), t < KILLED)

    def test_a_create_that_is_not_exclusive_does_not_count(self):
        self.net.call(999.5, 0xabc, 'excl', 'excl-1-000004', mode=0)
        self.again((1003.2, 0), kind='excl', name='excl-1-000004', mode=0)
        self.assertEqual(self.line('AGAIN'), [])
        self.assertEqual(self.line('CALLS excl'), 'CALLS excl before 0 after 0 later 0 own 0')

    def test_a_server_that_says_later(self):
        """JUKEBOX: the client sends the call with a new XID, and that one's answer is the answer."""
        self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.again((1003.2, wire.JUKEBOX))
        self.assertTrue(self.line('AGAIN').endswith('begun none unknown later'))
        self.net.call(1008, 0xfff, 'mkdir', 'mkdir-1-000004')
        self.net.answer(1008.1, 0xfff, 17)
        self.assertTrue(self.line('AGAIN').endswith('begun 17 unknown later'), 'made after the kill, or before')
        self.assertEqual(self.line('CALLS mkdir'), 'CALLS mkdir before 1 after 1 later 1 own 1')

    def test_a_commit_is_part_of_fsync(self):
        self.net.call(999.5, 0xabc, 'commit', '-')
        self.again((1003.2, 0), kind='commit', name='-')
        self.assertTrue(self.line('AGAIN').startswith('AGAIN fsync COMMIT - 00000abc'))

    def test_segments_in_any_order(self):
        """A record in pieces, one of them twice, one too early, and one that overlaps."""
        whole = Net()
        whole.connect(990)
        whole.call(999, 0xabc, 'mkdir', 'mkdir-1-000004')
        data = whole.out[-1][16 + 54:]
        first = 0xfffffff1
        for t, a, b in ((999.1, 0, 20), (999.2, 60, 90), (999.3, 0, 20), (999.4, 10, 70), (999.5, 90, len(data))):
            self.net.packet(t, True, 24, data[a:b], seq=first + a)
        self.net.packet(999.6, True, 16, b'x', seq=first - 1)  # is the connection still there?
        self.net.at[True] = first + len(data)
        self.again((1003.2, 17))
        self.assertIn(' -0.500000 begun', self.line('AGAIN'), 'it was there as a whole with its last piece')

    def test_what_cannot_be_read_is_told(self):
        self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.net.at[True] += 5  # a segment is missing
        self.net.call(999.6, 0xabd, 'mkdir', 'mkdir-1-000005')
        self.again((1003.2, 0))
        self.assertTrue(self.line('CAPTURE').endswith('unread 1'))
        late = Net()
        late.at = {True: 5, False: 6}
        late.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.assertTrue(late.told()[0].endswith('connections 0 unread 1'))
        good = self.net.bytes()
        for bad in (b'', b'x' * 40, good[:-1], good[:20] + b'\x71' + good[21:]):
            with self.assertRaises(wire.Unreadable):
                wire.told(bad, PORT, KILLED)
        self.net.packet(1004, True, 24, number(1 << 31 | 1 << 27) + b'x')
        with self.assertRaises(wire.Unreadable):
            self.net.told()

    def was(self):
        return [x.split()[3:7:3] for x in self.net.told() if x.startswith('AGAIN')]

    def test_only_the_oldest_had_been_begun(self):
        """Whatever it was: here a GETATTR, which is none of the five kinds, and a call of another program."""
        self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.net.call(999.6, 0xabd, 'rm', 'rm-1-000004')
        self.net.packet(1000.01, False, 4)
        self.net.connect(1003, (55, 66))
        self.net.call(1003.1, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.net.call(1003.1, 0xabd, 'rm', 'rm-1-000004')
        self.assertEqual(self.was(), [['mkdir-1-000004', 'begun'], ['rm-1-000004', 'behind']])
        for program, proc in ((wire.NFS, 1), (100005, 0)):
            self.setUp()
            self.net.packet(999.4, True, 24, self.net.record(number(5, 0, 2, program, 3, proc, 0, 0, 0, 0)))
            self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
            self.again((1003.2, 0))
            self.assertEqual(self.was(), [['mkdir-1-000004', 'behind']])
            found = inside.Wire('x', '\n'.join(self.net.told()))
            self.assertEqual((found.inside('mkdir'), found.waited('mkdir')), ([], 1))

    def test_behind_and_carried_out(self):
        """Its answer was written and never sent, so the server had begun it."""
        self.net.call(999.4, 5, 'mkdir', 'mkdir-1-000001')
        self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.again((1003.2, 17))
        found = inside.Wire('x', '\n'.join(x for x in self.net.told() if not x.startswith('LOST')))
        self.assertEqual(([a['was'] for a in found.inside('mkdir')], found.waited('mkdir')), (['behind'], 0))

    def test_the_answer_before_it_came_after_the_reading(self):
        """Then nobody can tell whether the server got to the next one before SIGKILL."""
        self.net.call(999.4, 5, 'mkdir', 'mkdir-1-000001')
        self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.net.answer(1000.001, 5, 0)
        self.again((1003.2, 0))
        self.assertEqual(self.was(), [['mkdir-1-000004', 'behind']])

    def test_lost_twice(self):
        """With an earlier connection and with this one: it is one call, and this kill's."""
        self.net.call(994, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.net.packet(995, False, 4)
        self.net.connect(996, (155, 66))
        self.net.call(996.1, 0xabc, 'mkdir', 'mkdir-1-000004')
        self.again((1003.2, 17))
        self.assertEqual(self.was(), [['mkdir-1-000004', 'begun']])

    def test_the_end_that_is_told_and_what_is_there(self):
        """A FIN or RST after the last byte is right, one before it is a RST for what had arrived; one behind it shows a gap."""
        for more, unread in ((0, 0), (-3, 0), (1, 1), (100, 1)):
            for flags in (17, 4):
                self.setUp()
                self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
                self.net.answer(999.6, 0xabc, 0)
                self.net.packet(1000.01, False, flags, seq=self.net.at[False] + more)
                self.assertTrue(self.line('CAPTURE').endswith('unread %d' % unread), (more, flags))

    def test_other_traffic_is_passed_over(self):
        self.net.out.append(struct.pack('<IIII', 999, 0, 60, 60) + b'm' * 12 + b'\x08\x06' + bytes(46))
        self.net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        data = self.net.out.pop().replace(number(wire.NFS, 3), number(100227, 3))
        self.net.out.append(data)
        self.assertEqual(self.line('CALLS mkdir'), 'CALLS mkdir before 0 after 0 later 0 own 0')


class Played(World):
    """The pair, with one call of each kind inside each kill; "carried" says which had been carried out."""

    MADE = {'fsync': 8, 'excl': 19, 'mkdir': 21, 'rm': 6, 'mv': 9}  # by twelve writers with four calls each

    def __init__(self, fault=None, hit=inside.KINDS, carried=('excl', 'mkdir', 'rm', 'mv'), says=True, starts=lambda n: 3, order=inside.KINDS, queue=False):
        super().__init__(fault)
        self.queue = queue
        self.order = order  # in which the calls wait: one that was not carried out must be behind those that were
        self.hit, self.carried, self.wrote, self.lock = hit, carried, threading.Event(), threading.Lock()
        self.odd, self.n, self.says, self.starts, self.arms = [], 0, says, starts, 0

    def answer(self, who, command, stdin, limit=0):
        if ' strike ' in command:
            assert self.wrote.wait(60), 'the writers do not come'
            self.wrote.clear()
        if ' capture ' in command:
            return 0, self.net().bytes()
        with self.lock:
            out = super().answer(who, command, stdin, limit)
        if ' burst ' in command:
            self.wrote.set()
        return out

    def freebsd(self, action, args):
        if action == 'arm':
            self.arms += 1
            return ['READ asked ' + self.after(1), *super().freebsd('hup', args), 'READ settled ' + self.after(self.starts(self.arms))]
        if action == 'dropped':
            return ['0']
        if action == 'strike':
            return self.kill()
        if action == 'wire':
            return ['READ dropped 0', *super().freebsd('look', args)]
        return super().freebsd(action, args)

    def rocky(self, action, args):
        if action == 'burst':
            self.n = int(args[0])
            return self.burst()
        if action == 'audit':
            return ['AUDIT %d %s 4 0 0 0' % (n, w) for n in range(1, self.n + 1) for w in rocky.inside_writers()]
        return super().rocky(action, args)

    def burst(self):
        self.odd = [(k, '%s-1-000001' % k, s) for k, s in (('mkdir', 'EEXIST'), ('rm', 'ENOENT'), ('mv', 'ENOENT')) if k in self.hit and k in self.carried]
        odd = {name[:-7] for _, name, _ in self.odd}
        made = ['MADE ' + ' '.join('%s %d' % (k, 0 if k == 'fsync' else n) for k, n in self.MADE.items())] if self.says else []
        return ['READ broken %.3f' % (self.now + 10), 'READ ended yes', *made, *('WROTE %s 4 %d 1' % (w, 4 - (w in odd)) for w in rocky.inside_writers()), *(' '.join(['ODD', *o]) for o in self.odd)]

    def net(self):
        """Every call that waits is the oldest of a connection, so that one kill is enough for each kind; with queue they wait
        behind each other on the one that Rocky really has."""
        net, killed = Net(), self.gaps[-1][0]
        net.connect(killed - 9)
        waits = {kind: net if self.queue else Net(902 + i) for i, kind in enumerate(self.order) if kind in self.hit}
        for other in waits.values():
            if other is not net:
                other.out = net.out
                other.connect(killed - 8)
        for i, kind in enumerate(self.order):
            name = ('sync' if kind == 'fsync' else kind) + '-1-000001'
            for n in range(self.MADE[kind] - (kind in self.hit)):
                net.call(killed - 1, 1000 * i + n, kind, '%s-9-%06d' % (kind, n))
                net.answer(killed - 0.9, 1000 * i + n, 0, *([killed - 1] if kind == 'excl' else []))
            if kind in self.hit:
                waits[kind].call(killed - 0.5, 90000 + i, kind, name)
        for one in {id(x): x for x in (net, *waits.values())}.values():
            one.packet(killed + 0.01, False, 4)
        net.connect(killed + 3, (9, 9))
        for i, kind in enumerate(self.order):
            if kind in self.hit:
                name = ('sync' if kind == 'fsync' else kind) + '-1-000001'
                done = kind in self.carried
                net.call(killed + 3.1, 90000 + i, kind, name)
                net.answer(killed + 3.2, 90000 + i, wire.CARRIED_OUT.get(kind, 0) if done else 0, *([killed - 1 if done else killed + 3] if kind == 'excl' else []))
        return net


def run_of(test, **more):
    run = Run(test, steps=('k2',))
    run.world = Played(**more)
    return run


class Judged(unittest.TestCase):
    """One good run, and what the judge says when one thing in its evidence is another."""

    @classmethod
    def setUpClass(cls):
        cls.run_ = run_of(cls)
        cls.status = cls.run_.go()

    def test_the_run_passes(self):
        self.assertEqual(self.status, 0, self.run_.said)
        found = verdict.judge(self.run_.evidence)
        self.assertEqual({k: v for k, (v, _, _) in found.items()}, dict.fromkeys(['k2', *('k2 ' + k for k in inside.KINDS)], 'PASS'))
        self.assertIn('40 kills under it, 40 inside a call; 40 calls that the server had begun, without an answer, sent again with the same XID; 40 of them had been carried out; EEXIST for its own directory 40 times',
                      '; '.join(found['k2 mkdir'][2]))
        self.assertIn('| K2 mkdir | PASS |', (self.run_.evidence / 'README.md').read_text())

    def test_no_capture_in_the_evidence(self):
        for path in self.run_.evidence.iterdir():
            self.assertNotIn(b'\xd4\xc3\xb2\xa1', path.read_bytes())

    def test_the_scrubbed_evidence_has_the_same_verdict(self):
        to = self.copy()
        with contextlib.redirect_stdout(io.StringIO()):
            evidence_scrub.main([str(to)])
        self.assertEqual(verdict.judge(to), verdict.judge(self.run_.evidence))

    def copy(self):
        to = Path(tempfile.mkdtemp(prefix='hfs-restart-inside-')) / 'e'
        self.addCleanup(shutil.rmtree, to.parent)
        shutil.copytree(self.run_.evidence, to)
        return to

    def test_each_rule_sees_its_fault(self):
        to = self.copy()
        labels = {a: [t.label for t in verdict.plan(['k2']) if t.action == a] for a in ('arm', 'strike', 'burst', 'wire', 'audit', 'hup')}
        for action, end, pattern, new, kind, wrong in FAULTS:
            with self.subTest(action=action, pattern=pattern, new=new):
                path = to / (labels[action][0 if action in ('audit', 'hup') else 7] + end)
                text = path.read_text()
                changed = re.sub(pattern, new, text, count=1, flags=re.M)
                self.assertNotEqual(text, changed, 'the mutation changes nothing')
                path.write_text(changed)
                got = verdict.judge(to)
                path.write_text(text)
                self.assertRegex(' '.join(got['k2 ' + kind if kind else 'k2'][1]), wrong)
                self.assertEqual('1 by half: the file was there' in str(got.get('k2 excl')), ' half' in str(new))
                bad = {k for k, (v, _, _) in got.items() if v == 'FAIL'}
                self.assertTrue('k2 ' + kind in bad and 'k2' not in bad if kind else bad == set(got), got)

    def test_a_kind_that_no_kill_hit_is_not_shown(self):
        """Never PASS, whatever else was right; and too few kills under a kind are not enough either."""
        run = run_of(type(self), hit=('fsync', 'excl', 'rm', 'mv'), carried=('excl', 'mv'), order=('fsync', 'excl', 'mv', 'mkdir', 'rm'))
        self.assertEqual(run.go(), 3, run.said)
        self.assertIn('RESULT NOT SHOWN %s: K2 mkdir, K2 rm; no FAIL' % RUN, run.said)
        found = verdict.judge(run.evidence)
        self.assertEqual({k: v for k, (v, _, _) in found.items()}, {'k2': 'PASS', 'k2 fsync': 'PASS', 'k2 excl': 'PASS', 'k2 mkdir': 'NOT SHOWN', 'k2 rm': 'NOT SHOWN', 'k2 mv': 'PASS'})
        self.assertIn('0 of them had been carried out: WHAT A REPEATED ONE GETS IS NOT SHOWN', found['k2 rm'][2])
        self.assertFalse(verdict.passed(found))
        to = self.copy()
        for path in sorted(to.glob('*.calls'))[:21]:
            path.write_text(re.sub('(CALLS mv .* own) .*', r'\1 0', path.read_text()))
        self.assertEqual(verdict.judge(to)['k2 mv'][0], 'NOT SHOWN')

    def test_the_starts_take_too_long(self):
        """The 25th SIGHUP takes a minute: its kill is the last, all is read back, and the verdict is of 25 kills."""
        run = run_of(type(self), starts=lambda n: 61 if n == 25 else 3)
        self.assertEqual(run.go(), 0, run.said)
        self.assertIn('no more kills, and the run ends by plan', run.said)
        found = verdict.judge(run.evidence)
        self.assertIn('25 kills, longest gap', found['k2'][2][0])
        self.assertIn('25 kills under it', found['k2 rm'][2][0])
        self.assertIn('ended by plan', ' '.join(found['k2'][2]))
        path = run.evidence / ([t.label for t in verdict.plan(['k2']) if t.action == 'arm'][24] + '.txt')
        text = path.read_text()
        asked = re.search(r'READ asked (\S+)', text)[1]
        path.write_text(re.sub(r'READ settled \S+', 'READ settled %.3f' % (float(asked) + 5), text))
        self.assertIn('only 25 kills, and the last start was not slow', verdict.judge(run.evidence)['k2'][1])

    def test_too_few_kills_before_it(self):
        run = run_of(type(self), starts=lambda n: 61 if n == 19 else 3)
        self.assertEqual(run.go(), 3, run.said)
        self.assertEqual({v for k, (v, _, _) in verdict.judge(run.evidence).items() if k != 'k2'}, {'NOT SHOWN'})

    def test_more_kills_after_a_slow_start(self):
        to = self.copy()
        path = to / ([t.label for t in verdict.plan(['k2']) if t.action == 'arm'][9] + '.txt')
        path.write_text(re.sub(r'READ asked \S+', 'READ asked 5', path.read_text()))
        self.assertIn('a slow start, and more kills came after it', ' '.join(verdict.judge(to)['k2'][1]))

    def test_what_a_run_that_stopped_says_of_the_kills_before(self):
        """No PASS, because nobody read the volume back; what is wrong is told all the same."""
        label = [t.label for t in verdict.plan(['k2']) if t.action == 'arm'][30]
        run = run_of(type(self), fault={label: lambda lines: (1, [*lines, 'RESULT STOP %s: x' % label])})
        self.assertEqual(run.go(), 1)
        found = verdict.judge(run.evidence)
        self.assertEqual({k: v for k, (v, _, _) in found.items()}, {'k2': 'FAIL', **{'k2 ' + k: 'NOT SHOWN' for k in inside.KINDS}})
        self.assertIn('30 kills under it, 30 inside a call', found['k2 mv'][2][0])
        path = run.evidence / ([t.label for t in verdict.plan(['k2']) if t.action == 'wire'][3] + '.calls')
        path.write_text(re.sub(r'(?m)^(AGAIN excl .*) 0 yes', r'\1 17 half', path.read_text()))
        self.assertEqual({k: v for k, (v, _, _) in verdict.judge(run.evidence).items() if v == 'FAIL'}, {'k2': 'FAIL', 'k2 excl': 'FAIL'})

    def test_evidence_of_before_the_count_of_all_calls(self):
        """r3: Rocky did not say what it had made in all, and each file that was removed was made just before."""
        run = run_of(type(self), says=False)
        self.assertEqual(run.go(), 0, run.said)

    def test_read_again(self):
        """The old evidence has the lines of the first reader, and one turn without a count of dropped packets."""
        old, new = self.copy(), self.run_.t / 'again'
        waits = sorted(old.glob('*-wire.txt'))
        waits[-1].write_text(waits[-1].read_text().replace('READ dropped 0', 'READ dropped '))
        for path in old.glob('*.calls'):
            path.write_text(re.sub(r'(?m) own \d+$| -$', '', path.read_text().replace(' begun ', ' unanswered ').replace(' behind ', ' unanswered ')))
        self.assertIn('Read the captures again', ' '.join(verdict.judge(old)['k2'][1]))
        nets = {}
        for arm, strike, calls in zip(sorted(old.glob('*-arm.txt')), sorted(old.glob('*-strike.txt')), sorted(self.run_.evidence.glob('*.calls'))):
            nets[arm.stem] = (float(re.search(r'READ killed (\S+)', strike.read_text())[1]), calls.read_bytes())
        before = {p.name: p.read_bytes() for p in old.iterdir()}
        again = drive_again(self, old, new, nets)
        self.assertEqual(again, 0)
        self.assertEqual({p.name: p.read_bytes() for p in old.iterdir()}, before)
        self.assertEqual({k: v for k, (v, _, _) in verdict.judge(new).items()}, {k: v for k, (v, _, _) in verdict.judge(self.run_.evidence).items()})
        self.assertEqual([p.name for p in new.glob('*.dropped')], [waits[-1].name.replace('.txt', '.dropped')])
        self.assertEqual(drive_again(self, old, new, nets), 2, 'the new folder is there')

    def test_a_run_that_stops(self):
        run = run_of(type(self), fault={'k2-018-strike': lambda lines: (1, lines)})
        self.assertEqual(run.go(), 1)
        self.assertIn('k2-018-strike', run.said)
        self.assertEqual(verdict.judge(run.evidence)['k2'][0], 'FAIL')
        self.assertTrue((run.evidence / 'k2-019-burst.txt').exists(), 'what the writers said is kept too')


def drive_again(test, old, new, nets):
    """--read-again over a VM that has the captures; the reader's own words are those of the first run."""
    def answer(_, who, command, stdin, limit=0):
        action, run, label = command.split(' -- ')[1].split()
        test.assertEqual((who, run), ('freebsd', RUN))
        return 0, b'0\n' if action == 'dropped' else label.encode()

    def told(data, port, killed):
        when, words = nets[data.decode()]
        test.assertEqual((port, killed), (PORT, when))
        return words.decode()
    with mock.patch.object(base.drive.Drive, 'send', answer), mock.patch.object(base.drive.wire, 'told', told), \
            contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
        return base.drive.main(['--run', RUN, '--freebsd', 'x', '--read-again', str(old), '--evidence', str(new)])


# (action, which file, what in it, what instead, the kind that fails or None for all, what the judge says)
FAULTS = (
    ('wire', '.calls', r'17 yes', '0 no', 'mkdir', 'got EEXIST, and the wire does not say why'),
    ('wire', '.calls', r'^AGAIN rm .*\n', '', 'rm', 'got ENOENT, and the wire does not say why'),
    ('wire', '.calls', r'^(AGAIN mv .*) 2 yes', r'\1 13 unknown', 'mv', 'was answered with 13'),
    ('wire', '.calls', r'^(AGAIN excl .*) 0 yes', r'\1 17 half', 'excl', 'got "exists" for its own O_EXCL file'),
    ('wire', '.calls', r'^(AGAIN excl .*) 0 yes', r'\1 13 unknown', 'excl', 'was answered with 13'),
    ('wire', '.calls', r'^(AGAIN fsync .*) 0 unknown', r'\1 5 unknown', 'fsync', 'was answered with 5'),
    ('burst', '.txt', r'^ODD mkdir', 'ODD excl', 'excl', 'got EEXIST'),
    ('burst', '.txt', r'^ODD mkdir', 'ODD excl', 'mkdir', 'the program did not see it'),
    ('burst', '.txt', r'EEXIST', 'EIO', 'mkdir', 'got EIO'),
    ('audit', '.txt', r'^(AUDIT 8 sync-1 4) 0', r'\1 1', 'fsync', '1 ACKNOWLEDGED CALLS ARE LOST'),
    ('audit', '.txt', r'^(AUDIT 8 mv-2 4 0) 0', r'\1 1', 'mv', '1 names are there that should not be'),
    ('audit', '.txt', r'^(AUDIT 8 excl-2 4 0 0) 0', r'\1 1', 'excl', '1 were done twice'),
    ('audit', '.txt', r'^AUDIT 8 mv-2 .*\n', '', None, 'did not look at all'),
    ('audit', '.txt', r'^AUDIT 8 mv-2 4', 'AUDIT 8 mv-2 3', None, 'did not look at all'),
    ('audit', '.txt', r'^AUDIT 8 mv-2', 'AUDIT 8 mv-1', None, 'is there twice'),
    ('burst', '.txt', r'^WROTE mv-2 .*\n', '', None, 'not all writers ran'),
    ('burst', '.txt', r'^WROTE mv-2 4 4 1', 'WROTE mv-2 4 3 1', None, 'not accounted for'),
    ('burst', '.txt', r'^WROTE mv-2 4 4 1', 'WROTE mv-2 4 4 0', None, 'did not write after the kill'),
    ('burst', '.txt', r'^WROTE mv-2 4 4 1', 'WROTE mv-2 4 4 5', None, 'did not write after the kill'),
    ('burst', '.txt', r'^(WROTE mv-2 .*\n)', r'\1\1', None, 'is there twice'),
    ('burst', '.txt', r'^(MADE .* mv) 9', r'\1 10', None, '9 calls mv on the wire, and the writers made 10'),
    ('burst', '.txt', r'^(MADE .*) mv 9', r'\1', None, '9 calls mv on the wire, and the writers made None'),
    ('burst', '.txt', r'^READ ended yes', 'READ ended yes\nFIRST data EEXIST', 'excl', 'excl of data got EEXIST, and the wire does not say why'),
    ('burst', '.txt', r'^READ broken \S+', 'READ broken 5', None, 'at another time than that of the kill'),
    ('wire', '.calls', r'^(CALLS rm before) 6', r'\1 7', None, '7 calls rm on the wire'),
    ('wire', '.calls', r'^(AGAIN fsync .*\n)', r'\1\1', None, 'a call is there twice'),
    ('wire', '.calls', r'^(CALLS mv .*\n)', r'\1\1', None, 'mv is there twice'),
    ('burst', '.txt', r'^READ ended yes', 'READ ended no', None, 'not all writers ran'),
    ('wire', '.txt', r'^READ dropped 0', 'READ dropped 3', None, 'capture is not whole'),
    ('wire', '.txt', r'^READ dropped 0', 'READ dropped', None, 'no reading dropped'),
    ('wire', '.txt', r'daemons 1', 'daemons 2', None, '2 daemons'),
    ('wire', '.txt', r'spent 1', 'spent 0', None, 'alarm'),
    ('wire', '.calls', r'unread 0', 'unread 1', None, 'capture is not whole'),
    ('wire', '.calls', r'closed \S+', 'closed never', None, 'did not end with the kill'),
    ('wire', '.calls', r'closed \S+', 'closed 2.5', None, 'did not end with the kill'),
    ('wire', '.calls', r'^KILL at \S+', 'KILL at 5.000', None, 'read for another kill'),
    ('wire', '.calls', r'^AGAIN (mv \S+ \S+ \S+ \S+) .*', r'LOST \1', None, 'never sent again'),
    ('wire', '.calls', r'^CALLS mv .*\n', '', None, 'not read as a whole'),
    ('wire', '.calls', r'^AGAIN mv', 'AGAIN mv mv', None, 'argument'),
    ('strike', '.txt', r'^LOG .*\n', '', None, 'not one start'),
    ('strike', '.txt', r'^READ old_pid \d+', 'READ old_pid 1', None, 'did not kill the daemon'),
    ('arm', '.txt', r'^READ spent 0', 'READ spent 1', None, 'alarm'),
    ('hup', '.txt', r'^KILLED none', 'KILLED {"verdict":"restarted","reason":""}', None, 'killed.json is not'),
)


class Folder(rocky.Pair):
    """A volume that is a folder of this machine."""

    def __init__(self, test):
        self.run, self.dir = RUN, tempfile.mkdtemp(prefix='hfs-restart-writers-')
        test.addCleanup(shutil.rmtree, self.dir)
        os.mkdir(self.mnt('a'))


class Writers(unittest.TestCase):
    def setUp(self):
        self.p = Folder(self)
        stack = contextlib.ExitStack()
        self.addCleanup(stack.close)
        stack.enter_context(mock.patch.object(rocky, 'read_direct', lambda path: [Path(path).read_bytes()]))

    def path(self, n, writer, name=''):
        return Path(self.p.mnt('a'), 'k2-%02d' % n, writer, name)

    def write(self, writer, calls=5, broken=None):
        """One writer in this process; the connection breaks before its last round."""
        flag = broken or Breaks(calls)
        self.path(1, writer).mkdir(parents=True)
        one = rocky.Inside(self.p, 1, 'a', writer, flag)
        self.addCleanup(lambda: [os.close(fd) for fd in [getattr(one, 'fd', None)] if fd])
        one.run()
        return rocky.entries(self.p, 1, 'a', writer)

    def audit(self, writer):
        return rocky.audit_one(self.p, 1, 'a', writer)[1:]

    def test_a_good_volume(self):
        for writer in rocky.inside_writers():
            with self.subTest(writer=writer):
                all_ = self.write(writer)
                self.assertGreater(len(all_), 3)
                self.assertEqual({x[2] for x in all_}, {'ok'})
                self.assertEqual(self.audit(writer), (0, 0, 0))
        self.assertEqual([p.name for p in self.path(1, 'mv-1').iterdir()], ['mv-1-000005'])
        self.assertEqual(list(self.path(1, 'rm-1').iterdir()), [])

    def test_the_record_of_fsync_names_itself(self):
        self.assertEqual(wire.RECORD.match(rocky.content(self.p, 1, 'a', 'sync-1-000004'))[1], b'sync-1-000004')
        self.assertEqual(len(rocky.content(self.p, 1, 'a', 'sync-1-000004')), rocky.SIZE)

    def test_what_is_lost(self):
        for writer, spoil in (('sync-1', lambda d: os.truncate(d / 'data', 3 * rocky.SIZE)), ('excl-1', lambda d: (d / 'excl-1-000002').unlink()),
                              ('mkdir-1', lambda d: (d / 'mkdir-1-000002').rmdir()), ('mv-1', lambda d: (d / 'mv-1-000005').unlink())):
            with self.subTest(writer=writer):
                self.write(writer)
                spoil(self.path(1, writer))
                self.assertGreater(self.audit(writer)[0], 0)

    def test_what_should_not_be_there(self):
        for writer, name in (('rm-1', 'rm-1-000002'), ('mv-1', 'mv-1-000004'), ('excl-1', 'excl-1-000099')):
            with self.subTest(writer=writer):
                self.write(writer)
                self.path(1, writer, name).touch()
                self.assertEqual(self.audit(writer), (0, 1, 0))
        self.write('sync-1')
        with open(self.path(1, 'sync-1', 'data'), 'ab') as f:
            f.write(b'x')
        self.assertEqual(self.audit('sync-1'), (0, 1, 0))

    def test_what_was_done_twice(self):
        """Another file under the name: the one that the program was told of is not there any more."""
        self.write('excl-1')
        path = self.path(1, 'excl-1', 'excl-1-000002')
        path.with_name('new').touch()
        path.with_name('new').rename(path)
        self.assertEqual(self.audit('excl-1'), (0, 0, 1))

    def test_exists_for_its_own_directory(self):
        real = os.mkdir

        def twice(path, *more):
            real(path, *more)
            if str(path).endswith('mkdir-1-000002'):
                real(path, *more)
        with mock.patch.object(rocky.os, 'mkdir', twice):
            all_ = self.write('mkdir-1')
        self.assertEqual([x[:3] for x in all_ if x[2] != 'ok'], [('mkdir', 'mkdir-1-000002', 'EEXIST')])
        self.assertEqual(self.audit('mkdir-1'), (0, 0, 0))

    def test_a_writer_without_a_kill_ends(self):
        with mock.patch.object(rocky, 'OPS', 7):
            self.assertEqual(len(self.write('mkdir-1', broken=mmap.mmap(-1, 1))), 7)

    def test_burst(self):
        """The real processes. The connection breaks when each writer has written, and stands again."""
        looks = []

        def connected(_):
            logs = [Path(self.p.file('k2-03-' + w, 'a', 'log')) for w in rocky.inside_writers()]
            looks.append(all(p.exists() and p.read_text().count('\n') > 2 for p in logs))
            return not looks[-1]
        with mock.patch.object(rocky, 'connected', connected), mock.patch.object(rocky, 'OPS', 10 ** 9), contextlib.redirect_stdout(io.StringIO()) as out:
            rocky.burst(self.p, '3', 'a')
        part = verdict.Part(verdict.Turn('k2-004-burst', 'rocky', 'burst', (3, 'a')), out.getvalue())
        self.assertEqual(list(inside.writers_ran(inside.Burst(part))), [])
        self.assertEqual(rocky.INSIDE, inside.WRITERS)
        with contextlib.redirect_stdout(io.StringIO()) as out, mock.patch.object(rocky.itertools, 'count', lambda _: iter((3, 4))):
            rocky.audit(self.p, 'a')
        self.assertEqual({x.split(maxsplit=4)[4] for x in out.getvalue().splitlines()}, {'0 0 0'})

    def two_bursts(self, *patches):
        """What they said; between them the files are there that the second one removes."""
        parts = []
        for n in (1, 2):
            logs = [Path(self.p.file('k2-%02d-%s' % (n, w), 'a', 'log')) for w in rocky.inside_writers()]
            had = 1 + (n > 1) * rocky.STOCK  # more lines than any writer finds

            def connected(_, logs=logs, had=had):
                return not all(p.exists() and p.read_text().count('\n') > had for p in logs)
            with contextlib.ExitStack() as stack, contextlib.redirect_stdout(io.StringIO()) as out:
                for patch in (mock.patch.object(rocky, 'connected', connected), mock.patch.object(rocky, 'OPS', 10 ** 9), *patches):
                    stack.enter_context(patch)
                rocky.burst(self.p, str(n), 'a')
            parts.append(inside.Burst(verdict.Part(verdict.Turn('k2-b%d' % n, 'rocky', 'burst', (n, 'a')), out.getvalue())))
        return parts

    def test_what_a_burst_made(self):
        """Counted here once more from the logs: folders, first files, the files for the next kill, and each call."""
        first, second = self.two_bursts()
        stock, firsts = rocky.INSIDE['rm'] * rocky.STOCK + rocky.INSIDE['mv'], rocky.INSIDE['sync']  # firsts have a line of another kind
        for n, burst, folders, had in ((1, first, 13 + 13, -firsts), (2, second, 13, stock)):
            said = [x for w in rocky.inside_writers() for x in rocky.lines_of(self.p, n, 'a', w)]
            want = {k: sum(x[0] == k for x in said) for k in inside.KINDS}
            want['excl'] += firsts + stock - had
            want['mkdir'] += folders
            self.assertEqual(burst.made, want)
            self.assertEqual(list(inside.writers_ran(burst)), [])
        for name in ('rm-1', 'rm-2', 'rm-3'):
            all_ = rocky.entries(self.p, 2, 'a', name)
            self.assertEqual([x[0] for x in all_[:rocky.STOCK + 1]], ['excl'] * rocky.STOCK + ['rm'])
            self.assertEqual({x[2] for x in all_}, {'ok'})
            self.assertEqual(rocky.audit_one(self.p, 2, 'a', name)[1:], (0, 0, 0))

    def test_with_a_stock_each_first_call_is_of_the_writers_kind(self):
        """And the audit asks nothing of the stock for a kill that never came."""
        rocky.stock(self.p, 1, 'a')
        before = {w: len(rocky.lines_of(self.p, 1, 'a', w)) for w in rocky.inside_writers() if os.path.exists(self.p.file('k2-01-' + w, 'a', 'log'))}
        self.assertEqual(before, {'sync-1': 1, 'sync-2': 1, 'rm-1': 4, 'rm-2': 4, 'rm-3': 4, 'mv-1': 1, 'mv-2': 1, 'mv-3': 1})
        burst, _ = self.two_bursts()
        self.assertEqual((list(inside.writers_ran(burst)), burst.odd, burst.first), ([], [], []))
        for writer in rocky.inside_writers():
            kind = rocky.lines_of(self.p, 1, 'a', writer)[before.get(writer, 0)][0]
            self.assertEqual(kind, 'fsync' if writer.startswith('sync') else writer[:-2])
        with contextlib.redirect_stdout(io.StringIO()) as out:
            rocky.audit(self.p, 'a')
        self.assertEqual({x.split()[1] for x in out.getvalue().splitlines()}, {'1', '2'})
        self.assertEqual({x.split(maxsplit=4)[4] for x in out.getvalue().splitlines()}, {'0 0 0'})

    def test_the_writer_whose_first_file_exists(self):
        """It says so, goes on, and is read back; the wire's "half" explains it, and only O_EXCL is a FAIL for it."""
        real = os.open

        def by_half(path, flags, *more, **words):
            fd = real(path, flags, *more, **words)
            if str(path).endswith('k2-01/sync-1/data') and flags & os.O_EXCL:
                os.close(fd)
                raise FileExistsError(17, 'File exists')
            return fd
        burst, _ = self.two_bursts(mock.patch.object(rocky.os, 'open', by_half))
        self.assertEqual((list(inside.writers_ran(burst)), burst.first), ([], [('excl', 'data', 'EEXIST')]))
        self.assertEqual(rocky.audit_one(self.p, 1, 'a', 'sync-1')[1:], (0, 0, 0))
        net = Net()
        net.connect(990)
        net.call(999.5, 1, 'excl', 'data')
        net.packet(1000.01, False, 4)
        net.connect(1003, (55, 66))
        net.call(1003.1, 1, 'excl', 'data')
        net.answer(1003.2, 1, 17)
        said = list(inside.as_the_spec_says('excl', burst, inside.Wire('x', '\n'.join(net.told()))))
        self.assertEqual(len(said), 1, said)
        self.assertIn('not as the one of this call', said[0])

    def test_burst_without_a_kill_stops(self):
        with mock.patch.object(rocky, 'connected', lambda _: True), mock.patch.object(rocky, 'OPS', 3), self.assertRaisesRegex(rocky.Stop, 'no kill came'):
            rocky.burst(self.p, '1', 'a')
        with mock.patch.object(rocky, 'connected', lambda _: False), self.assertRaisesRegex(rocky.Stop, 'no connection'):
            rocky.burst(self.p, '2', 'a')

    def test_connected(self):
        lines = 'sl local rem st\n 0: 0200630A:0385 0100630A:7D31 %s 0\n'
        for state, port, want in (('01', 'a', True), ('08', 'a', False), ('01', 'b', False)):
            with mock.patch('builtins.open', lambda *_, s=state: io.StringIO(lines % s)):
                self.assertEqual(rocky.connected(port), want)


class Breaks:
    """The shared byte: 1 from the last round on. A round of rm has two calls."""

    def __init__(self, rounds):
        self.rounds, self.asked = rounds, 0

    def __getitem__(self, _):
        self.asked += 1
        return int(self.asked > self.rounds * 2 - 2)


class Capturing(unittest.TestCase):
    """arm, strike and wire in the script of the FreeBSD side: whose tcpdump is ended, and when the kill comes."""

    setUp, script, made = base.FreeBSD.setUp, base.FreeBSD.script, base.FreeBSD.made

    def armed(self, dump='tcpdump -i em1 -n -s 0 -U --immediate-mode -w %s/log/k2-004-arm.pcap tcp port 32049'):
        """A supervisor, a daemon and a capture are there; the signals that are sent end nothing but the capture."""
        d = self.made()
        for folder in ('log', 'root/metrics', 'root/lab-a/csi'):
            (d / folder).mkdir(parents=True)
        for name, text in (('evidence/begin.txt', 'RESULT OK begin\n'), ('log/state-a.log', '{"supervisor":"serving","x":1,"pid":4100002}\n'), ('log/supervise-a.log', ''),
                           ('supervise-a.pid', '4100001\n'), ('dump.pid', '4100009\n'), ('dump', 'k2-004-arm\n'), ('log/k2-004-arm.dump', '812 packets captured\n3 packets dropped by kernel\n'),
                           ('root/lab-a/config.json', '"volume_id": "abc-1"\n'), ('root/metrics/x-abc-1.prom', 'homelabfs_supervisor_restart_spent{volume="abc-1"} 0\n')):
            (d / name).write_text(text)
        self.sent = self.t / 'signals'
        ours = '1 7 0 /bin/homelabfs nfs-supervise --config /lab-a/config.json'
        daemon = '4100001 7 0 /bin/homelabfs nfs-serve --config /lab-a/config.json'
        self.plays.update(jls='case "$*" in *path) echo %s ;; *) echo 7 ;; esac' % (d / 'root'), sleep=':', pgrep='echo 4100002',
                          ps='case "$*" in *4100001) echo 4100001 %s ;; *4100009) grep -q INT %s 2>/dev/null || echo "%s" ;; *) echo 4100002 %s ;; esac' % (
                              ours, self.sent, dump.replace('%s', str(d)), daemon))
        self.preamble = 'kill() { echo "$@" >>%s; [ "$1" != -KILL ] || echo \'{"supervisor":"serving","x":2,"pid":4100002}\' >>%s; }\n' % (self.sent, d / 'log/state-a.log')
        return d

    def signals(self):
        return self.sent.read_text().splitlines() if self.sent.exists() else []

    def test_the_kill_waits_for_the_calls(self):
        """Not for a time: the size of the capture decides, and with one byte less nothing is killed."""
        self.armed()
        looks = self.t / 'looks'
        stat = 'echo x >>%s; [ $(wc -l <%s) -ge 4 ] && echo 30000 || echo 29999' % (looks, looks)
        self.assertEqual(self.script('do', RUN, 'k2-005-strike', 'strike', 'a', '30000', stat=stat), 0, self.said)
        self.assertEqual((self.signals(), len(looks.read_text().split())), (['-KILL 4100002'], 4))

    def test_a_strike_that_stops_leaves_no_capture(self):
        self.armed()
        clock = self.t / 'clock'
        self.assertEqual(self.script('do', RUN, 'k2-005-strike', 'strike', 'a', '30000', stat='echo 29999', date='echo x >>%s; echo $((1000 + 60 * $(wc -l <%s)))' % (clock, clock)), 1, self.said)
        self.assertIn('RESULT STOP k2-005-strike: Rocky sends nothing', self.said)
        self.assertEqual(self.signals(), ['-INT 4100009'])

    def test_wire_ends_it_and_says_what_was_dropped(self):
        d = self.armed()
        (d / 'killed-a').write_text('0 0\n')
        self.assertEqual(self.script('do', RUN, 'k2-007-wire', 'wire', 'a'), 0, self.said)
        self.assertIn('READ dropped 3\n', self.said)
        self.assertEqual(self.signals(), ['-INT 4100009'])

    def test_the_count_comes_later_than_the_end_of_tcpdump(self):
        """r3: daemon(8) wrote tcpdump's last words after tcpdump was gone, and the turn had no number."""
        d = self.armed()
        (d / 'killed-a').write_text('0 0\n')
        dump = d / 'log/k2-004-arm.dump'
        dump.write_text('tcpdump: listening on em1\n')
        sleep = 'grep -q INT %s 2>/dev/null && echo "7 packets dropped by kernel" >>%s; :' % (self.sent, dump)
        self.assertEqual(self.script('do', RUN, 'k2-007-wire', 'wire', 'a', sleep=sleep), 0, self.said)
        self.assertIn('READ dropped 7\n', self.said)
        self.assertEqual(self.script('dropped', RUN, 'k2-004-arm'), 0, self.said)
        self.assertEqual(self.said, '7\n')

    def test_tcpdump_that_never_says_what_was_dropped(self):
        d, clock = self.armed(), self.t / 'clock'
        (d / 'log/k2-004-arm.dump').write_text('tcpdump: listening on em1\n')
        date = 'echo x >>%s; echo $((1000 + 20 * $(wc -l <%s)))' % (clock, clock)
        self.assertEqual(self.script('do', RUN, 'k2-007-wire', 'wire', 'a', date=date), 1, self.said)
        self.assertIn('RESULT STOP k2-007-wire: tcpdump does not say what was dropped', self.said)

    def test_down_wants_a_daemon_or_a_refusal(self):
        """The state before the last does not count, and one that is starting is neither."""
        for last in ('{"supervisor":"starting","x":1,"pid":4100003}', '{"supervisor":"unanswered","reason":"x"}'):
            shutil.rmtree(self.t / 'var/tmp', ignore_errors=True)
            d = self.armed()
            (d / 'log/state-a.log').write_text('{"supervisor":"refusing","reason":"x"}\n%s\n' % last)
            self.assertEqual(self.script('do', RUN, 'x-down', 'down', 'a'), 1, self.said)
            self.assertIn('the daemon is not there', self.said)
            self.assertEqual(self.signals(), ['-INT 4100009'], 'only the capture ends with a turn that stops')

    def test_only_its_own_tcpdump(self):
        for line in ('tcpdump -i em1 -n -s 0 -U --immediate-mode -w /var/tmp/other/log/k2-004-arm.pcap', '/usr/sbin/sshd'):
            with self.subTest(line=line):
                shutil.rmtree(self.t / 'var/tmp', ignore_errors=True)
                self.armed(line)
                for label, what, more in (('x-wire', 'wire', ()), ('k2-005-strike', 'strike', ('30000',))):
                    self.assertEqual(self.script('do', RUN, label, what, 'a', *more), 1, self.said)
                    self.assertIn('nothing captures', self.said)
                self.assertEqual(self.signals(), [])

    def test_arguments(self):
        self.armed()
        for args in (('do', RUN, 'x', 'strike', 'a'), ('do', RUN, 'x', 'arm', 'a', '5'), ('do', RUN, 'x', 'strike', 'c', '30000'), ('capture', RUN, '../run'), ('capture', RUN, 'k2-007-wire')):
            with self.subTest(args=args):
                self.assertEqual(self.script(*args), 2, self.said)
        self.assertEqual(self.signals(), [])
