"""Attacks of the fourth look at tk5 (tk5-second dd22ca71, REVIEW-tk5-2.md, "Fourth look"): the cures of
E1 to E5, the dry cleanup without a journal, and what the first prepare --apply, followed at once by
cleanup --apply, could leave. No host. Class Holds: attacks that fail, as they must. Class Asked: red at
dd22ca71 on purpose. Nothing assumes the order of a directory's list (btrfs) or root's rights:

    python3 -B -m unittest discover -s tools/lab -p test_tk5_review_4.py -v
"""
import json
import re
import subprocess
import unittest

import test_canary_steps as cs
import test_tk5_review_3 as r3
from test_canary_steps import HERE, RUN
from test_tk5_review_2 import DS, KEEP, RUNDIR
from test_tk5_review_3 import OTHER

PARENT = 'zroot/hfs-canary'
SNAP_ALL = 'jobs:\n- name: s\n  type: snap\n  filesystems:\n    "zroot<": true\n'
GUARD_E5 = re.compile(r'\tif rolled_back; then\n.*?\n\tfi\n(?=\towned jail-apply)', re.S)


class Rig(r3.Rig):
    def datasets(self):
        return {n: d['guid'] for n, d in json.loads((self.t / 'fake/zfs.json').read_text())['ds'].items()}

    def free(self):
        return json.loads((self.t / 'fake/zfs.json').read_text())['pools']['zroot']['free']

    def room(self, n):
        self.pool(lambda s: s['pools']['zroot'].update(free=n))

    def keep_there(self):
        return (self.t / 'f3root' / KEEP / 'dataset.journal').exists()

    def zfs_that(self, case):
        """The model behind a zfs whose shell CASE lines run first."""
        z = self.t / 'modelbin/zfs'
        m = self.t / 'modelbin/zfs-model'
        self.kept_zfs = z.read_text()
        m.write_text(self.kept_zfs.replace('os.path.basename(argv[0])', "os.path.basename(argv[0]).replace('-model', '')").replace(
            'os.path.basename(sys.argv[0])', "os.path.basename(sys.argv[0]).replace('-model', '')"))
        m.chmod(0o755)
        z.write_text('#!/bin/sh\ncase "$*" in\n%s\nesac\nexec "$0-model" "$@"\n' % case)

    def zfs_again(self):
        (self.t / 'modelbin/zfs').write_text(self.kept_zfs)


class Create(Rig):
    """E1."""
    def refused_then_not(self, n, when, refuse, allow):
        """create is killed at its changing command N; cleanup's create is refused until ALLOW. While it is refused no
        dataset is ever there without its journal; afterwards everything goes."""
        self.back('planned')
        before = self.datasets()
        self.tool_cut(n, when)
        self.act('prepare', '--apply')
        self.assertTrue(self.was_cut())
        refuse()
        for _ in range(2):
            p = self.cleanup()
            left = set(self.datasets()) - set(before)
            if p.returncode == 0:
                break
            self.assertEqual(p.returncode, 1, p.stdout)
            self.assertTrue(left and self.keep_there(), p.stdout)
        allow()
        if self.journal()[-1] != 'undone':
            self.ends_clean('%d %s' % (n, when))
        self.clean()
        self.assertEqual(self.datasets(), before)
        return bool(left)

    def no_room(self, n, when):
        free = self.free()
        self.refused_then_not(n, when, self.small, lambda: self.room(free))

    def covered(self, n, when):
        f = self.t / 'f3root/usr/local/etc/zrepl/zrepl.yml'
        self.assertFalse(f.exists())

        def refuse():
            f.parent.mkdir(parents=True, exist_ok=True)
            f.write_text(SNAP_ALL)
        self.refused_then_not(n, when, refuse, f.unlink)

    def create_fails(self, n, when):
        self.refused_then_not(n, when, lambda: self.zfs_that('create*) echo "cannot create: I/O error" >&2; exit 1 ;;'), self.zfs_again)

    def killed_after_a_refusal(self, mode):
        for key, nth in (('ds-create', 1), ('remove-f3', 1), ('ds-destroy', 1), ('remove-f3', 2)):
            with self.subTest('%s %d %s' % (key, nth, mode)):
                self.back('planned')
                free = self.free()
                self.tool_cut(1, 'before')
                self.act('prepare', '--apply')
                self.assertTrue(self.was_cut())
                self.small()
                p = self.act('cleanup', '--apply', kill='%s %d %s' % (key, nth, mode))
                if mode == 'lost':
                    self.assertEqual(p.returncode, 4, p.stdout)
                self.room(free)
                self.ends_clean(key)

    def test_a_cleanup_killed_before_each_call(self):
        self.killed_after_a_refusal('before')

    def test_a_cleanup_killed_after_each_call(self):
        self.killed_after_a_refusal('after')

    def test_a_cleanup_that_loses_each_call(self):
        self.killed_after_a_refusal('lost')

    def test_a_parent_and_a_child_of_others_stay(self):
        """There before prepare, or made while it ran; create refused or not: neither they nor their guids change."""
        def others(s):
            for n, name in enumerate((PARENT, PARENT + '/canary-20261201-r1')):
                s['ds'][name] = {'props': {'quota': '1073741824', 'mountpoint': 'none', 'canmount': 'off'}, 'type': 'filesystem', 'guid': '77%d' % n, 'mounted': False}
        for early in (True, False):
            for refused in (True, False):
                with self.subTest('%s %s' % (early, refused)):
                    self.back('planned')
                    free = self.free()
                    if early:
                        self.pool(others)
                    self.tool_cut(1, 'before')
                    self.act('prepare', '--apply')
                    self.assertTrue(self.was_cut())
                    if not early:
                        self.pool(others)
                    if refused:
                        self.small()
                    p = self.cleanup()
                    now = self.datasets()
                    self.assertEqual((now[PARENT], now[PARENT + '/canary-20261201-r1']), ('770', '771'), p.stdout)
                    self.assertNotIn(DS, now)
                    self.assertEqual(p.returncode, 0 if early else 1, p.stdout)
                    self.assertEqual(self.keep_there(), not early)
                    self.room(free)

    def test_other_ends_of_create_stop(self):
        """Only the tool's own 1 and 2 go on: 3, 126, 127 and an answer without its last line stop before any destroy."""
        f = self.t / 'bin/ssh'
        text = f.read_text()
        self.assertIn("key, play = 'ds-' + words[0], check_s", text)
        for rc in (3, 126, 127, 0):
            with self.subTest(rc):
                self.back('planned')
                self.tool_cut(2, 'after')
                self.act('prepare', '--apply')
                f.write_text(text.replace("key, play = 'ds-' + words[0], check_s", "key, play = 'ds-' + words[0], (lambda: sys.exit(print('odd') or %d)) if words[0] == 'create' else check_s" % rc, 1))
                p = self.cleanup()
                f.write_text(text)
                self.assertEqual((p.returncode, p.changing), (1, ['remove-rocky', 'ds-create']), p.stdout)
                self.assertIn(DS, self.datasets())
                self.ends_clean('')

    def test_a_list_of_datasets_that_fails(self):
        """The one read before the keep directory goes: failed or empty of its end, the keep directory stays."""
        self.prepared()
        z = self.t / 'hostbin/zfs'
        text = z.read_text()
        z.write_text(text.replace("if name == 'zfs':", "if name == 'zfs' and not os.path.exists(T + '/f3root/%s/bin'):\n    sys.exit(1)\nif name == 'zfs':" % RUNDIR, 1))
        p = self.cleanup()
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertTrue(self.keep_there())
        self.assertNotIn(DS, self.datasets())
        z.write_text(text)
        self.ends_clean('')


def case(what, n, when):
    return lambda self: getattr(self, what)(n, when)


for _what in ('no_room', 'covered', 'create_fails'):
    for _n, _when in ((1, 'before'), (1, 'after'), (2, 'before'), (2, 'after')):
        setattr(Create, 'test_%s_after_a_cut_%s_change_%d' % (_what, _when, _n), case(_what, _n, _when))


class First(Rig):
    """What the first prepare --apply and the cleanup right after it could leave."""
    def test_a_dataset_that_was_made_and_not_mounted(self):
        """zfs create made it and could not mount it (exit 1). Nothing foreign is touched and nothing goes by guess:
        cleanup stops, its journal stays; once a person has mounted it, cleanup takes all."""
        self.zfs_that('create*%s) "$0-model" "$@"; echo "filesystem successfully created, but not mounted" >&2; exit 1 ;;' % RUN)
        wrap = (self.t / 'modelbin/zfs').read_text()
        self.act('prepare', '--apply')
        self.pool(lambda s: s['ds'][DS].update(mounted=False))
        self.assertIn('exec', wrap)
        self.zfs_again()
        for _ in range(2):
            p = self.cleanup()
            self.assertEqual(p.returncode, 1, p.stdout)
            self.assertIn(DS, self.datasets())
            self.assertTrue(self.keep_there())
        self.pool(lambda s: s['ds'][DS].update(mounted=True))
        self.ends_clean('mounted by a person')

    def test_a_snapshot_that_a_job_took(self):
        """The running zrepl did not read its line: prepare stops at its last verify; cleanup never destroys a snapshot,
        keeps journal and dataset, and goes on once a person has removed it."""
        self.prepared()
        self.pool(lambda s: s['snaps'].append(DS + '@zrepl_1'))
        for _ in range(2):
            p = self.cleanup()
            self.assertEqual(p.returncode, 1, p.stdout)
            self.assertTrue(self.keep_there() and DS in self.datasets())
        self.assertEqual(json.loads((self.t / 'fake/zfs.json').read_text())['snaps'], [DS + '@zrepl_1'])
        self.assertNotIn('hfsnfs7', (self.t / 'hoststate/f3/jls').read_text())
        self.pool(lambda s: s['snaps'].clear())
        self.ends_clean('')

    def test_a_foreign_jail_or_epair_before_the_apply(self):
        """nfs7-jail.sh: another's jail, or another's epair, is there when this run's apply comes. Refused or not, apply and
        rollback leave it as it is."""
        for cut in (None, 5):
            with self.subTest(cut):
                j = r3.Holds.jail_case(self)
                if cut:
                    (j.r.fake / 'cut').write_text('%d\n' % cut)
                j.as_run(OTHER, 'apply', '--apply')
                there = j.world()
                self.assertTrue(there[1])
                for args in (('apply', '--apply'), ('rollback', '--pin-clear', '--apply'), ('rollback', '--pin-clear')):
                    p = j.as_run(RUN, *args)
                    self.assertEqual((p.returncode, j.world()), (2, there), p.stdout + p.stderr)
                self.assertEqual(j.as_run(OTHER, 'rollback', '--pin-clear', '--apply').returncode, 0)
                self.assertEqual(j.world(), ([], [], []))
                self.assertEqual(j.as_run(RUN, 'rollback', '--pin-clear', '--apply').returncode, 0)


def killed(key, mode):
    def test(self):
        before = self.datasets()
        self.act('prepare', '--apply', kill='%s 1 %s' % (key, mode))
        self.ends_clean('')
        self.assertEqual(self.datasets(), before)
    return test


for _key in cs.PREPARE:
    for _mode in ('before', 'after'):
        setattr(First, 'test_prepare_killed_%s_%s' % (_mode, re.sub(r'\W', '_', _key)), killed(_key, _mode))


class Looks(Rig):
    """E2, E3, E4, the dry cleanup."""
    def filtered(self, lines):
        """T_CALLS as it is sent, on a ps that prints LINES."""
        ps = self.t / 'psbin'
        ps.mkdir(exist_ok=True)
        (self.t / 'pslines').write_text(''.join(' 900 %s\n' % l for l in lines))
        (ps / 'ps').write_text('#!/bin/sh\ncat %s\n' % (self.t / 'pslines'))
        (ps / 'ps').chmod(0o755)
        root = self.t / 'lookroot'
        (root / 'var/tmp').mkdir(parents=True, exist_ok=True)
        text = '. %s\nRUN=%s\ntext_of calls "$T_CALLS"\n' % (self.repo / 'tools/lab/canary-window.sh', RUN)
        p = subprocess.run(['bash', '-c', text], capture_output=True, text=True, env=self.env, stdin=subprocess.DEVNULL)
        self.assertIn('== calls', p.stdout, p.stderr)
        q = subprocess.run(['sh', '-s'], input=p.stdout.replace('\nROOT=\n', '\nROOT=%s\n' % root, 1), capture_output=True, text=True,
                           env={'PATH': '%s:/usr/bin:/bin' % ps})
        out = q.stdout.splitlines()
        self.assertEqual((out[0], out[-1]), ('== calls', '== end'), q.stderr)
        return [l[5:] for l in out[1:-1]]

    def test_which_calls_are_counted(self):
        d = '/var/tmp/hfs-nfs7-' + RUN
        life = ("/bin/sh -c cd \"$1\" || exit 1\\njexec \"$4\" \"$2\" nfs-serve --config \"$3\" --disposable-validation >server.out 2>>server.err &\\n"
                "echo $! >server.pid; wait $!; echo $? >server.exit nfs7-life %s/canary/life-1 %s/bin/homelabfs %s/canary/config.json hfsnfs7" % (d, d, d))
        ours = [d + '/bin/homelabfs nfs-serve --config %s/canary/config.json --disposable-validation' % d, life,
                '/bin/sh %s/bin/nfs7-serve.sh deadman --run %s --name canary --apply' % (d, RUN)]
        self.assertEqual(self.filtered(ours), [])
        for l in (['/bin/sh -s -- %s --run %s --name canary --apply' % (a, RUN) for a in ('start', 'stop', 'volume-init', 'mark', 'cleanup')] +
                  ['/bin/sh -s -- %s --run %s --apply' % (a, RUN) for a in ('apply', 'rollback', 'prep-net', 'create')] +
                  ["doas -n /bin/sh -c umask 077; mkdir -p %s/bin && cat >%s/bin/homelabfs.part" % (d, d), '/bin/sh -s -- text remove --run ' + RUN,
                   d + '/bin/homelabfs volume-init --config %s/canary/config.json' % d, '/bin/sh %s/bin/nfs7-serve.sh start --run %s --name canary --apply' % (d, RUN),
                   'zfs destroy ' + DS, 'timeout 60 zfs create -o canmount=off zroot/hfs-canary', 'zfs destroy zroot/hfs-canary/canary-20261201-r1',
                   'tail -f %s/canary/life-1/server.err' % d]):
            with self.subTest(l):
                self.assertEqual(self.filtered(ours + [l]), [l])

    def test_a_running_daemon_does_not_hide_a_running_call(self):
        self.prepared()
        d = '/var/tmp/hfs-nfs7-' + RUN
        (self.t / 'hoststate/f3/ps').write_text('  910 %s/bin/homelabfs nfs-serve --config %s/canary/config.json\n  911 zfs destroy %s\n' % (d, d, DS))
        p = self.cleanup()
        self.assertEqual((p.returncode, p.changing), (1, []), p.stdout)

    def test_a_state_folder_with_one_host(self):
        """Cut at the first or at the second host, twice in a row, and no whole folder at all."""
        for host in ('f3', 'rocky'):
            with self.subTest(host):
                self.back('planned')
                name = {'f3': 'pfctl', 'rocky': 'nft'}[host]
                f = self.t / 'hoststate' / host / name
                f.write_text('FAILED %s\n' % name)
                self.act('state')
                f.write_text(cs.STATE[host][name])
                self.assertIn('RESULT FIRST state', self.act('state').last)
                f.write_text('FAILED %s\n' % name)
                self.act('state')
                self.act('state')
                f.write_text(cs.STATE[host][name] + 'more\n')
                p = self.act('state')
                self.assertNotIn('SAME', p.last)
                self.assertIn('more', p.stdout)

    def test_each_destroy_cut_inside(self):
        """Killed before and after each of the four changes of the two destroys: one cleanup more, never two."""
        for n in (1, 2, 3):
            for when in ('before', 'after'):
                with self.subTest('%d %s' % (n, when)):
                    self.back('planned')
                    self.prepared()
                    self.tool_cut(n, when)
                    p = self.cleanup()
                    self.assertTrue(self.was_cut(), p.stdout)
                    self.ends_clean('%d %s' % (n, when))

    def test_the_dry_cleanup_changes_nothing(self):
        """Before any prepare, after one, and after a closed run: the dry cleanup makes no changing call."""
        p = self.act('cleanup')
        self.assertEqual((p.returncode, p.changing, self.journal()), (3, [], []), p.stdout)
        self.prepared()
        now, j = self.hosts_now(), self.journal()
        p = self.act('cleanup')
        self.assertEqual((p.returncode, p.changing, self.hosts_now(), self.journal()), (3, [], now, j), p.stdout)
        self.assertIn('would undo', p.stdout)
        self.cleaned()
        self.assertEqual(self.act('cleanup').returncode, 2)


class JailAgain(Rig):
    """E5, with nfs7-jail.sh itself."""
    def own_rollback(self, j, run):
        """The run's own rollback takes all. Only a pair made and not yet noted is left to a person, by its name (a STOP)."""
        p = j.as_run(run, 'rollback', '--pin-clear', '--apply')
        pair = re.search(r'FAIL an epair may be left from a cut-short create: (epair\d+)a \1b ; inspect', p.stdout + p.stderr)
        if pair:
            self.assertEqual((p.returncode, j.world()[:2]), (1, ([], [pair[1] + 'a', pair[1] + 'b'])))
            f = j.r.fake / 'jailmodel.json'
            s = json.loads(f.read_text())
            s['ifs'] = {}
            f.write_text(json.dumps(s))
            p = j.as_run(run, 'rollback', '--pin-clear', '--apply')
        self.assertEqual((p.returncode, j.world()), (0, ([], [], [])), p.stdout + p.stderr)
        return bool(pair)

    def rolled(self, text=None):
        j = r3.Holds.jail_case(self)
        self.assertEqual(j.as_run(OTHER, 'apply', '--apply', text=text).returncode, 0)
        self.assertEqual(j.as_run(OTHER, 'rollback', '--pin-clear', '--apply', text=text).returncode, 0)
        self.assertEqual(j.world(), ([], [], []))
        return j

    def test_an_older_run_rolled_back_by_the_older_tool(self):
        """The runs whose journals lie on f3 now: rolled back by the tool before E5. A later run's apply is cut at each of its
        changes; the older run's rollback, dry and applied, never changes a thing, and the later run's own takes all."""
        seen, person = set(), 0
        for cut in range(1, 12):
            with self.subTest(cut):
                j = r3.Holds.jail_case(self)
                old = GUARD_E5.sub('', j.r.text)
                self.assertNotEqual(old, j.r.text)
                j.as_run(OTHER, 'apply', '--apply', text=old)
                j.as_run(OTHER, 'rollback', '--pin-clear', '--apply', text=old)
                (j.r.fake / 'cut').write_text('%d\n' % cut)
                j.as_run(RUN, 'apply', '--apply')
                (j.r.fake / 'cut').unlink(missing_ok=True)
                there = j.world()
                ours = any('hfsnfs7' in n for part in there[:2] for n in part)
                seen.add(ours)
                for args in (('--pin-clear',), ('--pin-clear', '--apply')):
                    p = j.as_run(OTHER, 'rollback', *args)
                    self.assertEqual((p.returncode, j.world()), (2 if ours else 0, there), p.stdout + p.stderr)
                person += self.own_rollback(j, RUN)
        self.assertEqual((seen, person), ({True, False}, 1))

    def test_its_own_rollback_cut_anywhere_still_ends(self):
        for cut in range(1, 9):
            with self.subTest(cut):
                j = r3.Holds.jail_case(self)
                j.as_run(RUN, 'apply', '--apply')
                (j.r.fake / 'cut').write_text('%d\n' % cut)
                j.as_run(RUN, 'rollback', '--pin-clear', '--apply')
                (j.r.fake / 'cut').unlink(missing_ok=True)
                p = j.as_run(RUN, 'rollback', '--pin-clear', '--apply')
                self.assertEqual((p.returncode, j.world()), (0, ([], [], [])), p.stdout + p.stderr)
                p = j.as_run(RUN, 'rollback', '--pin-clear', '--apply')
                self.assertEqual((p.returncode, p.stdout.splitlines()[-1]), (0, "this run's rollback came to its end before; nothing is left"))

    def test_a_second_apply_of_the_same_run_goes(self):
        """apply, rollback, apply (whole, and cut at each change), rollback: the run began again, so its rollback takes it."""
        for cut in (None, 1, 2, 3, 4, 5, 6, 7, 8):
            with self.subTest(cut):
                j = self.rolled()
                if cut:
                    (j.r.fake / 'cut').write_text('%d\n' % cut)
                j.as_run(OTHER, 'apply', '--apply')
                (j.r.fake / 'cut').unlink(missing_ok=True)
                self.own_rollback(j, OTHER)

    def test_a_cleanup_that_lost_the_rollback_s_answer(self):
        """The driver takes the new last line for a good end, and nothing like it for one."""
        pat = re.search(r'cstep undo-jail "(.*?)\\\$"', (HERE / 'canary-steps.sh').read_text()).group(1) + '$'
        j = self.rolled()
        p = j.as_run(OTHER, 'rollback', '--pin-clear', '--apply')
        self.assertRegex(p.stdout.splitlines()[-1], pat)
        for l in ('PASS apply', 'this run', "x this run's rollback came to its end before; nothing is left", 'DRY RUN: nothing is changed (add --apply)'):
            self.assertIsNone(re.search(pat, l))


class Asked(Rig):
    def test_the_dry_cleanup_of_a_run_whose_journal_is_gone(self):
        """prepare ran, the journal is gone: cleanup --apply says STOP, a person brings it back. The dry run says "no
        journal yet: nothing to undo" and status 3, as before a first prepare: the opposite of what is true."""
        self.prepared()
        (self.e / 'journal').rename(self.t / 'journal-away')
        self.assertIn('RESULT STOP cleanup', self.act('cleanup', '--apply').last)
        self.assertNotIn('nothing to undo', self.act('cleanup').stdout)


def load_tests(loader, _tests, _pattern):
    suite = unittest.TestSuite()
    for c in (Create, First, Looks, JailAgain, Asked):
        suite.addTests(c(n) for n in sorted(vars(c)) if n.startswith('test'))
    return suite


def setUpModule():
    cs.setUpModule()
