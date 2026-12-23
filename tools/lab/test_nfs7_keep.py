"""W0 and the keep directory (B5, fill r4).

Fill r4 (docs/lab/results/20261218-nfs7-r4/) stopped W0 with "W0: an
hfs-nfs7-* directory exists that no record explains": the run-dirs read
found /var/tmp/hfs-nfs7-keep, which window r3 made and plan section 9
keeps. W0 now leaves the keep directory out of that check and lists it on
f3 and Rocky; it passes only if every entry is a finished earlier run with
a committed evidence folder. The hosts here are r4's real W0 reads plus the
keep sections built from r4's recorded recheck (nfs7_fixtures.f3_r4,
rocky_r4); the refusal cases change one recorded line each. The listing
itself (KEEP_LS) runs on a real tree, and the tools' applies and rollbacks
must leave an older run's keep directory as it is.
"""
from pathlib import Path
import os
import re
import shutil
import subprocess
import tempfile
import unittest

import nfs7_fixtures as fx
import test_nfs7_tools as T
import test_nfs7_window as W

RUN_R4 = 'nfs7-20261218-r4'
R3 = 'nfs7-20261218-r3'
R4_STOP = 'W0: an hfs-nfs7-* directory exists that no record explains'
# The non-root run (setpriv nobody) reads a checkout it does not own: git
# refuses it and W0 fails closed ("git ls-files failed"). Only this test's
# git calls trust the checkout; the driver is unchanged.
GIT_ENV = dict(os.environ, GIT_CONFIG_COUNT='1', GIT_CONFIG_KEY_0='safe.directory',
               GIT_CONFIG_VALUE_0=str(W.HERE.parent.parent))


def keep_hosts(f3=None, rocky=None):
    """r4's reads; F3 or ROCKY: a function that edits that read's sections."""
    hosts = {'f3': fx.f3_r4(), 'rocky': fx.rocky_r4()}
    for name, edit in (('f3', f3), ('rocky', rocky)):
        if edit:
            edit(hosts[name])
    return {n: fx.render(s) for n, s in hosts.items()}


def keep_lines(secs, edit):
    fx._put(secs, 'keep', edit(list(fx.section(secs, 'keep'))))


class W0Keep(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='nfs7-keep-'))
        self.addCleanup(shutil.rmtree, self.t, True)

    def w0(self, hosts, run=RUN_R4):
        """The driver's w0_checks on the two reads (iormesh clean, as r4)."""
        for n, text in hosts.items():
            (self.t / n).write_text(text)
        p = subprocess.run(['bash', '-c', 'source "$1"; RUN=$2; w0_checks "$3" "$4" 0', 'w0', str(W.SCRIPT), run,
                            str(self.t / 'f3'), str(self.t / 'rocky')], capture_output=True, text=True, timeout=60,
                           env=GIT_ENV)
        return p.returncode, p.stdout + p.stderr

    def stops(self, hosts, want, run=RUN_R4):
        rc, out = self.w0(hosts, run)
        self.assertEqual(rc, 1, out)
        self.assertIn(want, out)
        return out

    def test_r4_keep_with_r3_only_passes(self):
        """r4's real reads: keep holds r3's finished run only (B5)."""
        rc, out = self.w0(keep_hosts())
        self.assertEqual((rc, out), (0, ''))

    def test_unfinished_journal_stops(self):
        cut = lambda k: [l for l in k if 'rollback-switch' not in l]  # r3's net.journal before its last rollback
        self.stops(keep_hosts(f3=lambda s: keep_lines(s, cut)),
                   'f3 keep: %s: net.journal unfinished: switch-apply not undone' % R3)

    def test_reapplied_after_rollback_stops(self):
        """switch-apply, rollback-switch, then switch-apply again: the journal
        no longer ends undone, although it holds a rollback (round 7, item 3)."""
        again = lambda k: k + ['J %s/net.journal %s' % (R3, l) for l in
                               ('2026-12-18T16:00:00Z intent switch-apply', '2026-12-18T16:00:00Z result switch-apply rc=0')]
        self.stops(keep_hosts(f3=lambda s: keep_lines(s, again)),
                   'f3 keep: %s: net.journal unfinished: switch-apply not undone' % R3)

    def test_open_intent_stops(self):
        cut = lambda k: [l for l in k if not l.endswith('result rollback-switch rc=0')]
        self.stops(keep_hosts(f3=lambda s: keep_lines(s, cut)), 'intent rollback-switch without a result')

    def test_failed_result_stops(self):
        bad = lambda k: [l.replace('result rollback-switch rc=0', 'result rollback-switch rc=1') for l in k]
        self.stops(keep_hosts(f3=lambda s: keep_lines(s, bad)), 'result rollback-switch rc=1')

    def test_rocky_net_change_not_rolled_back_stops(self):
        """W5c's connection on Rocky with no rollback-conn after it."""
        add = lambda k: k + ['J %s/rocky.journal %s' % (R3, l) for l in
                             ('2026-12-18T15:52:06Z intent prep-net-conn', '2026-12-18T15:52:06Z result prep-net-conn rc=0')]
        self.stops(keep_hosts(rocky=lambda s: keep_lines(s, add)), 'rocky keep: %s: rocky.journal unfinished: prep-net-conn not undone' % R3)

    def test_unknown_run_name_stops(self):
        other = 'nfs7-20261218-r9'
        rename = lambda k: [l.replace(R3, other) for l in k]
        self.stops(keep_hosts(f3=lambda s: keep_lines(s, rename)), 'f3 keep: %s: no committed docs/lab/results' % other)

    def test_current_run_stops(self):
        self.stops(keep_hosts(), 'f3 keep: %s: the current run already has a keep directory' % R3, run=R3)

    def test_stray_file_stops(self):
        top = lambda k: k + ['X rocky.conf.before']                  # a file at keep's top
        self.stops(keep_hosts(f3=lambda s: keep_lines(s, top)), 'f3 keep: not a run directory: X rocky.conf.before')
        alien = lambda k: k + ['F %s/dnf-assumeno.txt' % R3]          # Rocky's file in f3's keep
        self.stops(keep_hosts(f3=lambda s: keep_lines(s, alien)), 'files the tools do not keep: dnf-assumeno.txt')

    def test_other_run_dir_stops(self):
        # Names that merely contain "keep" are other directories too: only the
        # exact /var/tmp/hfs-nfs7-keep is excluded (review round 7, item 2).
        # B6: a run directory with no listing of its own, or on Rocky, stops.
        for host in ('f3', 'rocky'):
            for name in (R3, 'keep.old', 'keep2'):
                with self.subTest(host=host, name=name):
                    add = lambda s, n=name: fx._put(s, 'run dirs', ['/var/tmp/hfs-nfs7-' + n])
                    self.stops(keep_hosts(**{host: add}), '%s keep: /var/tmp/hfs-nfs7-%s: ' % (host, name))

    def test_missing_listing_stops(self):
        """r4's f3 read as recorded (old tools): no keep section."""
        drop = lambda s: s.remove(['keep', fx.section(s, 'keep')])
        self.stops(keep_hosts(f3=drop), "the f3 read has no 'keep' section")

    def test_unreadable_evidence_fails_closed(self):
        """git ls-files failing (no checkout) stops W0."""
        hosts = keep_hosts()
        for n, text in hosts.items():
            (self.t / n).write_text(text)
        p = subprocess.run(['bash', '-c', 'source "$1"; RUN=$2; REPO=$3; w0_checks "$4" "$5" 0', 'w0', str(W.SCRIPT), RUN_R4,
                            str(self.t), str(self.t / 'f3'), str(self.t / 'rocky')], capture_output=True, text=True, timeout=60)
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('f3 keep: %s: git ls-files failed' % R3, p.stdout)

    def test_a_finished_jail_and_its_self_tests_log_pass(self):
        """Fill r8: nfs7-jail.sh's journal must end with its rollback; the log
        of a self-test that ended early may lie beside it."""
        own = ['F %s/jail.journal' % R3, 'F %s/self-test-end.log' % R3]
        lines = ['J %s/jail.journal 2026-12-22T10:0%d:00Z %s' % (R3, i, l) for i, l in enumerate(
            ('intent jail-apply', 'result jail-apply rc=0', 'intent jail-rollback', 'result jail-rollback rc=0'))]
        self.assertEqual(self.w0(keep_hosts(f3=lambda s: keep_lines(s, lambda k: k + own + lines))), (0, ''))
        self.stops(keep_hosts(f3=lambda s: keep_lines(s, lambda k: k + own + lines[:3])), 'jail.journal unfinished: no jail-rollback at its end')

    def test_missing_journal_stops(self):
        no_j = lambda k: [l for l in k if 'net.journal' not in l]
        self.stops(keep_hosts(f3=lambda s: keep_lines(s, no_j)), 'f3 keep: %s: no net.journal' % R3)


class KeepFixture(unittest.TestCase):
    """keep_r4 against r4's recheck: every name and f3 journal line recorded."""

    def test_keep_r4_is_the_recording(self):
        rec = (fx.REC_R4 / 'W0-preflight/r4-rechecks.txt').read_text().splitlines()
        for host in ('f3', 'Rocky'):
            for l in fx.keep_r4(host):
                kind, rest = l.split(' ', 1)
                with self.subTest(host=host, line=l):
                    if kind in 'DF':
                        self.assertTrue([r for r in rec if r.split()[-1:] == [rest.split('/')[-1]]])
                    elif host == 'f3':
                        self.assertIn(rest.split(' ', 1)[1], rec)
                    else:  # r3's rocky.journal as r5's W0 first read it
                        self.assertIn(l, (fx.REC_R5 / 'W0-preflight/rocky.txt').read_text().splitlines())


class KeepListing(unittest.TestCase):
    """KEEP_LS on a real tree: r3's recorded keep on f3, made under a temp
    root; the snippet's paths are pointed there."""

    def listing(self, build):
        t = Path(tempfile.mkdtemp(prefix='nfs7-keepls-'))
        self.addCleanup(shutil.rmtree, t, True)
        build(t / 'var/tmp')
        p = subprocess.run(['bash', '-c', 'source "$1"; printf "%s\\n" "$KEEP_LS"', 'k', str(W.SCRIPT)],
                           capture_output=True, text=True, check=True)
        snippet = p.stdout.replace('/var/tmp/hfs-nfs7-', '%s/var/tmp/hfs-nfs7-' % t).replace('b=/var/tmp', 'b=%s/var/tmp' % t)
        out = subprocess.run(['sh', '-s'], input=snippet, capture_output=True, text=True, check=True).stdout
        return fx.parse(out.replace(str(t), ''))

    def r3_keep(self, base):
        d = base / 'hfs-nfs7-keep' / R3
        d.mkdir(parents=True)
        journal = [l.split(' ', 2)[2] for l in fx.keep_r4('f3') if l.startswith('J ')]
        (d / 'net.journal').write_text(''.join(l + '\n' for l in journal))
        (d / 'rocky.conf.before').write_text(fx.conf_copy_r3())
        (d / 'rocky.conf.before.sha256').write_text(fx.section(fx.f3_r4(), 'rocky.conf sha256')[0] + '\n')

    def test_lists_r3_as_recorded(self):
        secs = self.listing(self.r3_keep)
        self.assertEqual(fx.section(secs, 'run dirs'), [])
        self.assertEqual(sorted(fx.section(secs, 'keep')), sorted(fx.keep_r4('f3')))

    def test_marks_what_is_not_a_run_directory(self):
        def build(base):
            self.r3_keep(base)
            (base / 'hfs-nfs7-keep/rocky.conf.before').write_text(fx.conf_copy_r3())
            os.symlink(base / 'hfs-nfs7-keep' / R3, base / 'hfs-nfs7-keep/link')
            (base / 'hfs-nfs7-keep' / R3 / 'deeper').mkdir()
            (base / ('hfs-nfs7-' + R3)).mkdir()
            (base / 'hfs-nfs7-keep.old').mkdir()   # contains "keep", is not keep
        secs = self.listing(build)
        self.assertEqual(sorted(fx.section(secs, 'run dirs')),
                         sorted(['/var/tmp/hfs-nfs7-' + R3, '/var/tmp/hfs-nfs7-keep.old']))
        keep = fx.section(secs, 'keep')
        for want in ('X rocky.conf.before', 'X link', 'X %s/deeper' % R3):
            self.assertIn(want, keep)
        self.assertEqual(sorted(fx.section(secs, 'run dir entries')), sorted(['D hfs-nfs7-' + R3, 'D hfs-nfs7-keep.old']))


class KeepIsNeverCleaned(unittest.TestCase):
    """W3's tools and W9's rollbacks keep an older run's keep directory."""

    def test_no_tool_removes_the_keep_directory(self):
        for tool in T.TOOLS:
            text = '\n'.join(l for l in (W.HERE / tool).read_text().splitlines() if not l.lstrip().startswith('#'))
            with self.subTest(tool):
                self.assertFalse(re.findall(r'rm [^\n]*(KEEP|hfs-nfs7-keep)', text))

    def older_keep(self, rig, name):
        d = rig.root / 'var/tmp/hfs-nfs7-keep' / R3
        d.mkdir(parents=True)
        (d / name).write_text(''.join(l.split(' ', 2)[2] + '\n' for l in fx.keep_r4('f3' if name == 'net.journal' else 'Rocky')
                                      if l.startswith('J ')))
        return d

    def test_net_tool_apply_and_rollback_keep_r3(self):
        f = T.DryRunSweep('run').fixture(T.Net)
        before = T.tree(self.older_keep(f.r, 'net.journal'))
        conf = T.sha(f.conf)
        for args in (('switch-apply',), ('nic-apply', '--conf-sha', conf), ('rollback', '--pin-clear')):
            p = f.r.run(args[0], '--run', T.RUN, *args[1:], '--apply')
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual(T.tree(f.r.root / 'var/tmp/hfs-nfs7-keep' / R3), before)
        self.assertTrue((f.r.root / 'var/tmp/hfs-nfs7-keep' / T.RUN / 'net.journal').exists())

    def test_rocky_tool_apply_and_rollback_keep_r3(self):
        f = T.DryRunSweep('run').fixture(T.Rocky)
        before = T.tree(self.older_keep(f.r, 'rocky.journal'))
        for args in (('prep-packages',), ('prep-net',), ('rollback', '--packages')):
            p = f.r.run(args[0], '--run', T.RUN, *args[1:], '--apply')
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertEqual(T.tree(f.r.root / 'var/tmp/hfs-nfs7-keep' / R3), before)


if __name__ == '__main__':
    unittest.main()
