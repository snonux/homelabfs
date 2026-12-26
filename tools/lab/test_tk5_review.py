"""Attacks of the review of tk5-canary-driver at 70dcfcf3 (REVIEW-tk5.md), on the rig of
test_canary_window.py. No host. Class Holds: attacks that fail, as they must. Class Asked:
red at 70dcfcf3 on purpose, each holds one thing the review asks for. Nothing assumes the
order of a directory's list (btrfs). Run with:

    python3 -B -m unittest discover -s tools/lab -p test_tk5_review.py -v
"""
import json
import re
import shutil
import subprocess
import unittest

import test_canary_window as cw

RUN, RESULTS, GOOD = cw.RUN, cw.RESULTS, cw.GOOD
NOTED = '2026-12-24T10:00:00Z intent dataset\n2026-12-24T10:00:05Z result dataset rc=0\n'

# Every command of the sent texts that could change a host, or that asks one: recorded with its words.
# The last three lines give what the texts need to get to their end.
RECORD = r'''#!/bin/sh
printf '%s\n' "${0##*/} $*" >>"$T/ran"
case "${0##*/} $*" in
'vm switch list') printf 'NAME TYPE IFACE\nhfsnfs standard vm-hfsnfs\n' ;; 'vm list') sed -n '/^NAME/,/^== vmm/p' "$T/answers/f3" | grep -v '^==' ;;
'sysctl -n net.inet.ip.forwarding') echo 0 ;; 'ifconfig -l') echo re0 lo0 ;; 'rpm -q nfs-utils') echo nfs-utils-2.5.4-45.el9.x86_64 ;;
'nmcli -t -f NAME connection show') echo enp0s5 ;; 'nft list tables') echo 'table inet firewalld' ;; 'swapinfo -k') echo 'Device 1K-blocks Used' ;;
esac
'''
CHANGERS = ('mkdir rm rmdir mv cp ln install chmod chown touch truncate tee dd kill pkill mount umount zfs zpool jail jexec kldload pfctl vm '
            'ifconfig sysctl service sockstat swapinfo jls sha256 nmcli nft rpm dnf systemctl systemd-run modprobe ip findmnt udevadm lsinitrd bpftool').split()
READS_ONLY = re.compile(
    r'^(vm (list|switch list)|swapinfo -k|sysctl (-n )?[a-z0-9_. ]+|sockstat -4l -p 32049|jls (name|path)|ifconfig (-l|vm-hfsnfs)|pfctl -s info|sha256 -q \S+'
    r'|rpm -q nfs-utils|nmcli (-t |-g \S+ )?(-f \S+ )?(connection|device) show.*|nft list (table.*|tables)|ip (-br addr|-o .*addr.*|netns list|-o link.*)'
    r'|findmnt .*|udevadm info .*|lsinitrd ?|bpftool prog list|rm -rf /\S*/tmp\.\w+)$')


class Rig(cw.Rig):
    def folder(self, name, journal=NOTED, plan=None):
        d = self.results / name
        d.mkdir()
        (d / 'journal').write_text(journal)
        if plan is not None:
            (d / 'plan.json').write_text(plan)
        return d

    def during(self, key, python):
        """PYTHON runs in the played ssh when the read KEY comes."""
        f = self.t / 'bin/ssh'
        f.write_text(cw.SSH.replace("if key == 'unknown':", 'if key == %r:\n    %s\nif key == \'unknown\':' % (key, python), 1))


class Holds(Rig):
    def test_what_is_sent_only_reads(self):
        """The texts as sent run in sh and bash, f3's command line through tcsh, on recorders of every command
        that could change a host. Only a temporary folder on Rocky is made and removed (mktemp -d)."""
        self.plan()
        rec = self.t / 'rec'
        rec.mkdir()
        for name in CHANGERS:
            (rec / name).write_text(RECORD)
            (rec / name).chmod(0o755)
        (rec / 'doas').write_text('#!/bin/sh\nshift\nexec "$@"\n')
        (rec / 'doas').chmod(0o755)
        shell = shutil.which('tcsh') or 'sh'
        self.during('any', 'pass')
        f = self.t / 'bin/ssh'
        f.write_text(f.read_text().replace("if key == 'unknown':", (
            "if key not in ('unknown', 'f3-dataset'):\n"
            "    subprocess.run([%r if host == 'f3' else 'bash', '-c', cmd], input=text, text=True, capture_output=True,\n"
            "                   env={'PATH': T + '/rec:/usr/bin:/bin', 'T': T, 'HOME': T})\n"
            "if key == 'unknown':") % shell, 1))
        self.passes()
        self.assertEqual(self.do('status').returncode, 0)
        ran = (self.t / 'ran').read_text().splitlines()
        self.assertGreater(len(ran), 25, ran)
        for must in ('vm list', 'vm switch list', 'jls name', 'ifconfig -l', 'rpm -q nfs-utils', 'nft list tables', 'bpftool prog list'):
            self.assertIn(must, ran)
        self.assertEqual([r for r in ran if not READS_ONLY.match(r)], [])

    def test_the_real_answers_of_r8(self):
        """What f3 and Rocky printed in r8's evidence, in place of the played text."""
        self.plan()
        w0 = RESULTS / '20261223-nfs7-r8/W0-preflight'
        self.answer('rocky-iormesh', (w0 / 'rocky-iormesh.txt').read_text())
        self.answer('f3-net', (w0 / 'f3-net.txt').read_text().replace('switch hfsnfs: absent', 'switch hfsnfs: present'))
        self.answer('rocky-lan', 'initramfs: usr/lib/modules/x/virtio_net.ko.xz\nnetwork1: enp0s5f1 (MAC 58:9c:fc:0a:55:02)\nPASS lan-check: 10.20.0.123 on enp0s5\n')
        self.answer('rocky-pins', 'RESULT NOT PINNED\n')
        self.answer('rocky-status', GOOD['rocky-status'] + 'RESULT NOT PINNED\njournal: x\n')
        self.answer('f3', (w0 / 'f3.txt').read_text().replace(cw.FWD, cw.ARC + cw.FWD) + '== daemons\n== bhyve\n6387 5960860 bhyve: rocky (bhyve)\n== sockstat\n== age\n6387 60\n== end\n')  # tk5-second: the end mark of C1, the line of C5 and the age of B10; ARC: the cache's limit, read since CN5
        self.passes()
        self.answer('rocky-status', 'Das Paket nfs-utils ist nicht installiert\n')
        self.refuted('B12', 'nfs-utils is not installed')

    def test_two_answers_where_one_is_expected(self):
        self.plan()
        for key, old, new, point in (
                ('f3', '== vmm\nrocky\n', '== vmm\nrocky\nrocky\n', 'B9'),
                ('f3', 'hfs-test1  hfslab     bhyveload  2    2G      -               No       Stopped\n',
                 'hfs-test1  hfslab     bhyveload  2    2G      -               No       Stopped\nhfs-test1  x  bhyveload  2  2G  -  No  Running (7)\n', 'B9'),
                ('f3', 'hw.pagesize: 4096\n', 'hw.pagesize: 4096\nhw.pagesize: 4096\n', 'B10'),
                ('rocky-left', 'LEFT END\n', 'LEFT END\nLEFT table inet hfsnfs7\nLEFT END\n', 'B13'),
                ('f3-more', '== zfs calls\n', '== zfs calls\n77 zfs destroy zroot/x\n', 'B13')):
            with self.subTest(new):
                self.change(key, old, new)
                self.assertEqual(self.check().bad, {point})
                self.good(key)

    def test_folder_and_plan_that_disagree(self):
        self.plan()
        for name, plan in (('20261224-canary-r1', '{"run": "canary-20261224-r2"}'), ('20261224-canary-r3', '{"run": "nfs7-20261224-r3"}'),
                           ('20261224-canary-r4', '{"run": 7}'), ('20261224-canary-r5', '{'), ('kept-by-hand', '{"run": "canary-20261224-r6"}')):
            with self.subTest(name):
                d = self.folder(name, plan=plan)
                self.refuted('B8', 'owes its cleanup')
                d.rename(self.t / name)

    def test_the_judge_s_words_over_r4_and_r5(self):
        """Both verdicts are of one build, and each names its own run: the union is of the same thing."""
        for r in ('r4', 'r5'):
            text = (RESULTS / ('20261224-power-cut-' + r) / 'verdict.txt').read_text()
            self.assertRegex(text, r'\A.*\n  power-cut-20261224-%s: rounds 1 to \d+, FreeBSD binary 2e96abfa87ce\n' % r)


class Asked(Rig):
    def setUp(self):
        super().setUp()
        self.plan()

    def not_true(self, point):
        p = self.check()
        self.assertIn(point, p.bad, p.stdout.splitlines()[-1])

    def test_a_pin_check_without_an_answer(self):
        """nfs7-rocky.sh always says RESULT NOT PINNED. A script that was cut on its way runs nothing, prints nothing, ends with 0."""
        self.answer('rocky-pins', '', 0)
        self.not_true('B13')

    def test_swapinfo_that_failed(self):
        for text in ('sh: swapinfo: not found\n', 'swapinfo: kvm_open: cannot read\n'):
            with self.subTest(text):
                self.change('f3', cw.F3_TXT[cw.F3_TXT.index('Device '):cw.F3_TXT.index('== sysctl')], text)
                self.not_true('B10')

    def test_ps_that_failed(self):
        """The text that check sends, run with a ps that fails: "no zfs call runs", says the answer."""
        text = re.search(r"(?s)\nF3_MORE='(.*?)'\$KEEP_READ", (self.repo / 'tools/lab/canary-window.sh').read_text()).group(1)
        rec = self.t / 'rec'
        rec.mkdir()
        for name, body in (('ps', 'exit 1'), ('jls', ''), ('ifconfig', 'echo re0 lo0')):
            (rec / name).write_text('#!/bin/sh\n%s\n' % body)
            (rec / name).chmod(0o755)
        out = subprocess.run(['sh', '-s'], input=text, text=True, capture_output=True, env={'PATH': '%s:/usr/bin:/bin' % rec})
        self.assertEqual(out.returncode, 0)
        self.answer('f3-more', out.stdout + cw.KEEP)
        self.not_true('B13')

    def test_b7_reads_the_end_of_its_sentence(self):
        d = self.own('20261224-truncate-wait-vm')
        self.replaced(d, 'about.txt', 'Result: under 1 s in all but two of the ten commits, so B7 is not met.\n')
        self.not_true('B7')

    def test_b3_a_verdict_that_was_cut(self):
        """r5's file ends after its last PASS: nobody says what was not judged."""
        d = self.own('20261224-power-cut-r5')
        text = (RESULTS / '20261224-power-cut-r5/verdict.txt').read_text()
        self.replaced(d, 'verdict.txt', text[:text.index('PASS checkpoint')])
        self.not_true('B3')

    def test_b3_two_builds(self):
        """Cases of two builds make no whole."""
        d = self.own('20261224-power-cut-r5')
        text = (RESULTS / '20261224-power-cut-r5/verdict.txt').read_text()
        self.replaced(d, 'verdict.txt', text.replace('2e96abfa87ce', '000000000000'))
        self.not_true('B3')

    def test_b3_one_run_twice(self):
        d = self.own('20261224-power-cut-r5')
        self.replaced(d, 'verdict.txt', (RESULTS / '20261224-power-cut-r4/verdict.txt').read_text())
        self.not_true('B3')

    def test_b8_without_a_lock_file(self):
        """fence-window.sh owed says NO RECORD and fails: runs elsewhere are not known."""
        self.lock.unlink()
        self.not_true('B8')

    def test_b8_a_canary_whose_folder_was_renamed(self):
        """The plan cannot be read and the name goes on: the driver's own copy in it says what it is."""
        for name, plan in (('20261224-canary-r1-failed', '{'), ('20261224-canary-r2.old', None)):
            with self.subTest(name):
                d = self.folder(name, plan=plan)
                (d / 'reviewed/tools/lab').mkdir(parents=True)
                shutil.copy(self.repo / 'tools/lab/canary-window.sh', d / 'reviewed/tools/lab/canary-window.sh')
                self.not_true('B8')
                d.rename(self.t / name)

    def test_b8_an_unfinished_window_that_the_lock_lost(self):
        """As with a canary: an old checkout's undo drops the line."""
        self.folder('20261225-nfs7-r9', '2026-12-25T10:00:00Z intent W1a\n2026-12-25T10:00:05Z result W1a rc=0\n', '{"run": "nfs7-20261225-r9"}')
        self.not_true('B8')

    def test_b8_a_driver_that_ran_during_the_reads(self):
        """A gate begins after f3 was read and ends before the lock is: what was read is not what is there."""
        end = 'pid 7, nfs7-20261225-r8 gate-run since 2026-12-25T10:00:00Z, owes nothing, log %s/gone/guestgate.log\n' % self.t
        self.during('rocky-status', 'open(T + "/home/.hfs-fence.lock", "w").write(%r)' % end)
        self.not_true('B8')

    def test_b13_a_run_that_was_already_there(self):
        """The journal of this run ends with undone: a run name is used once."""
        (self.e / 'journal').write_text(NOTED + '2026-12-24T12:00:00Z undone\n')
        self.not_true('B13')

    def test_no_time_limit_is_refused(self):
        """timeout 0 has no limit at all."""
        p = self.do('check', CANARY_CALL_S='0')
        self.assertEqual(p.returncode, 2, p.stdout.splitlines()[-1:])


def load_tests(loader, _tests, _pattern):
    suite = unittest.TestSuite()
    for c in (Holds, Asked):
        suite.addTests(c(n) for n in sorted(vars(c)) if n.startswith('test'))
    return suite


def setUpModule():
    cw.setUpModule()


if __name__ == '__main__':
    unittest.main()
