"""Attacks of the review of 8m5 (K2, kills that land inside a call) on ff6c6e8e.

A test with expectedFailure shows an open finding of docs/reviews/20261227-8m5-kill-inside.md; its name begins with
the finding. Once that is cured it is an "unexpected success": then the decorator goes. The others are attacks that failed.

    python3 -B -m unittest discover -s tools/lab -p 'test_review_8m5.py' -v
"""
from unittest import expectedFailure, mock
import contextlib
import io
import os
import shutil
import unittest

import restart_pair_inside as inside
import restart_pair_judge as verdict
import restart_pair_wire as wire
import test_restart_pair_inside as author  # not its classes by name: unittest would run them here once more
from test_restart_pair import RUN, rocky
from test_restart_pair_inside import Net


def told_of(net):
    return inside.Wire('k2-004-wire', '\n'.join(net.told()))


def queue(*kinds):
    """All these calls came before the kill, in this order on one connection, and none was answered. The server reads
    the calls of a connection one after the other (nfsfront/server.go, serveConn), so it had begun the first only."""
    net = Net()
    net.connect(990)
    for i, kind in enumerate(kinds):
        net.call(999.9 + i / 1000, 100 + i, kind, '%s-1-00000%d' % (kind, i))
    net.packet(1000.01, False, 4)
    net.connect(1003, (55, 66))
    for i, kind in enumerate(kinds):
        net.call(1003.1, 100 + i, kind, '%s-1-00000%d' % (kind, i))
        net.answer(1003.2, 100 + i, 17 if kind == 'mkdir' and not i else 0)
    return net


class Counting(unittest.TestCase):
    @expectedFailure
    def test_c1_fsync_passes_although_the_server_never_began_one(self):
        """At every kill the server worked on a mkdir; the WRITEs behind it waited in the socket, unread."""
        wires = [told_of(queue('mkdir', 'fsync', 'fsync'))] * inside.KILLS
        self.assertEqual(inside.verdict_of('mkdir', wires, [])[0], 'PASS')
        self.assertEqual(inside.verdict_of('fsync', wires, [])[0], 'NOT SHOWN')

    def test_the_other_kinds_need_one_that_was_carried_out(self):
        wires = [told_of(queue('mkdir', 'rm', 'mv'))] * inside.KILLS
        for kind in ('rm', 'mv'):
            self.assertEqual(inside.verdict_of(kind, wires, [])[0], 'NOT SHOWN')

    @expectedFailure
    def test_c3_a_connection_that_was_lost_before_the_kill(self):
        """The call was sent again and answered before the kill: it is no call of this kill."""
        net = Net()
        net.connect(990)
        net.call(994, 0xabc, 'mkdir', 'mkdir-1-000004')
        net.packet(995, False, 4)
        net.connect(996, (55, 66))
        net.call(996.1, 0xabc, 'mkdir', 'mkdir-1-000004')
        net.answer(996.2, 0xabc, 17)
        net.packet(1000.01, False, 4)
        self.assertEqual(told_of(net).inside('mkdir'), [])

    @expectedFailure
    def test_c3_the_last_answer_is_missing_in_the_capture(self):
        """The FIN's sequence number says that the server had sent more than is there; no stream is called unread."""
        net = Net()
        net.connect(990)
        net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        size = len(net.out)
        net.answer(999.6, 0xabc, 0)
        del net.out[size:]
        net.packet(1000.01, False, 17)
        self.assertEqual(int(told_of(net).read['unread']), 1)

    @expectedFailure
    def test_c3_folders_are_no_kill_under_mkdir(self):
        """Every burst makes its 13 folders first, so "kills under it" is all kills, also if no writer had begun."""
        net = Net()
        net.connect(990)
        for i, name in enumerate(['k2-01', *rocky.inside_writers()]):
            net.call(999, i, 'mkdir', name)
            net.answer(999.1, i, 0)
        net.packet(1000.01, False, 4)
        self.assertIn('0 kills under it', inside.verdict_of('mkdir', [told_of(net)], [])[2][0])

    def test_an_answer_between_the_reading_and_the_kill(self):
        net = queue('mkdir')
        first = Net()
        first.connect(990)
        first.call(999.999, 100, 'mkdir', 'mkdir-1-000000')
        first.answer(1000.002, 100, 0)
        first.out += net.out[4:]  # its RST, the new connection, and the same call once more
        self.assertEqual(told_of(first).inside('mkdir'), [])

    def test_a_connection_from_the_same_port_and_refused_ones_between(self):
        """Linux takes its old port again, and while nobody listens each SYN gets a RST."""
        net = Net()
        net.connect(990)
        net.call(999.5, 0xabc, 'mkdir', 'mkdir-1-000004')
        net.packet(1000.01, False, 4)
        for t in (1001, 1002):
            net.at = {True: t, False: 0}
            net.packet(t, True, 2)
            net.packet(t, False, 20)
        net.connect(1003, (55, 66))
        net.call(1003.1, 0xabc, 'mkdir', 'mkdir-1-000004')
        net.answer(1003.2, 0xabc, 17)
        found = told_of(net)
        self.assertEqual(([a['done'] for a in found.inside('mkdir')], found.read['unread'], found.lost), (['yes'], '0', []))

    def test_no_byte_of_a_capture_is_in_what_is_told(self):
        """Machine names and hardware addresses: only names of files that look like one, and numbers."""
        net = queue('mkdir')
        net.call(1004, 7, 'mkdir', 'a name\nAGAIN mkdir x')
        text = '\n'.join(net.told())
        for secret in ('whowho', 'mmmm', 'a name', '6d:6d', '10.99'):
            self.assertNotIn(secret, text)


class Bursts(unittest.TestCase):
    @expectedFailure
    def test_c4_exists_for_the_file_of_the_fsync_writer(self):
        """The known gap of O_EXCL can hit this file too. The writer dies of it, and then all of K2 is a FAIL."""
        p, real = author.Folder(self), os.open

        def exists(path, *more, **words):
            if str(path).endswith('/sync-1/data'):
                raise FileExistsError(17, 'File exists')
            return real(path, *more, **words)

        def connected(_):
            logs = [p.file('k2-01-' + w, 'a', 'log') for w in rocky.inside_writers() if w != 'sync-1']
            there = [os.path.exists(x) and os.path.getsize(x) > 200 for x in logs]
            return not all(there)
        with contextlib.redirect_stdout(io.StringIO()) as out, contextlib.redirect_stderr(io.StringIO()), mock.patch.object(rocky.os, 'open', exists), \
                mock.patch.object(rocky, 'connected', connected), mock.patch.object(rocky, 'OPS', 10 ** 9):
            rocky.burst(p, '1', 'a')
        part = verdict.Part(verdict.Turn('k2-004-burst', 'rocky', 'burst', (1, 'a')), out.getvalue())
        self.assertEqual(list(inside.writers_ran(inside.Burst(part))), [])

    @expectedFailure
    def test_c2_a_start_that_takes_too_long_takes_the_verdict_of_all_kills_before(self):
        """The 31st SIGHUP finds no daemon within the limit: 30 kills were good, 20 are asked for, and no kind has a word."""
        label = [t.label for t in verdict.plan(['k2']) if t.action == 'arm'][30]
        run = author.run_of(type(self), fault={label: lambda lines: (1, [*lines, 'RESULT STOP %s: the daemon does not serve' % label])})
        self.assertEqual(run.go(), 1)
        self.assertIn('k2 mkdir', verdict.judge(run.evidence))


class Script(author.Capturing):
    """The author's played FreeBSD, with other questions. Its own tests do not run again here."""

    def end(self, **plays):
        return self.script('do', RUN, 'end', 'end', '-', **plays)

    def test_the_capture_of_another_run_or_program(self):
        """The PID file is stale and the PID is another's: nothing gets a signal, and end goes on to the jail."""
        lines = ['tcpdump -i em1 -n -s 0 -U --immediate-mode -w /var/tmp/hfs-%s/log/k2-004-arm.pcap' % (RUN + '0'),
                 'tcpdump -i em1 -n -s 0 -U --immediate-mode -w %s0/log/k2-004-arm.pcap', 'vi %s/log/k2-004-arm.pcap', 'tcpdump -i em0 -w %s/log/x.pcap']
        for line in lines:
            with self.subTest(line=line):
                shutil.rmtree(self.t / 'var/tmp', ignore_errors=True)
                self.armed(line)
                self.assertEqual(self.end(jls='exit 1'), 0, self.said)
                self.assertEqual(self.signals(), [])

    def test_a_pid_file_that_is_none(self):
        for text in ('', '0\n', '1\n', '-1\n', '4100009 1\n', '4100009\n1\n', '$(touch x)\n'):
            with self.subTest(text=text):
                shutil.rmtree(self.t / 'var/tmp', ignore_errors=True)
                (self.armed() / 'dump.pid').write_text(text)
                self.assertEqual(self.end(jls='exit 1'), 0, self.said)
                self.assertNotIn('-INT 1', self.signals())
                self.assertNotIn('-INT -1', self.signals())

    def test_end_leaves_everything_while_a_supervisor_runs(self):
        d = self.armed()
        (d / 'etcd-a.pid').write_text('4100002\n')
        self.assertEqual(self.end(), 1, self.said)
        self.assertIn('something is left in the jail', self.said)
        self.assertEqual(self.signals(), ['-INT 4100009'])

    @expectedFailure
    def test_c2_down_while_the_export_refuses(self):
        """No start fits into the limit any more: SIGHUP never helps, the supervisor lives and refuses, and "down" wants a daemon."""
        d = self.armed()
        (d / 'log/state-a.log').write_text('{"supervisor":"refusing","reason":"the daemon is not ready"}\n')
        ps = self.plays['ps'].replace('*4100001) echo', '*4100001) grep -q TERM %s 2>/dev/null || echo' % self.sent)
        self.assertEqual(self.script('do', RUN, 'x-down', 'down', 'a', ps=ps, pgrep=':'), 0, self.said)


for _name in [n for n in dir(author.Capturing) if n.startswith('test_')]:
    setattr(Script, _name, None)

if __name__ == '__main__':
    unittest.main()
