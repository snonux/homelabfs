"""Attacks of the second look at qk5-canary-dataset (29a0d6d9, REVIEW-qk5-canary-dataset.md, "Second look").
Class Holds: attacks that fail, as they must. Class Asked: red at 29a0d6d9 on purpose. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_review2_canary_dataset.py' -v
"""
import itertools
import subprocess
import time
import unittest

import test_review_canary_dataset as first

RUN, DS, PARENT, DESTROY = first.RUN, first.DS, first.PARENT, first.DESTROY
ALL, OUT = '"zroot<": true', '"zroot/hfs-canary<": false'


def snap(*entries, name='a', kind='snap'):
    """A job as f3 has one, its snapshotting and pruning included."""
    return ('  - name: %s\n    type: %s\n    filesystems:\n' % (name, kind) + ''.join('      %s\n' % e for e in entries)
            + '    snapshotting:\n      type: periodic\n      prefix: zrepl_\n      interval: 10m\n'
              '    pruning:\n      keep:\n        - type: grid\n          grid: 1x1h(keep=all) | 24x1h\n          regex: "^zrepl_"\n')


class Rig(first.Attack):
    def limit(self, seconds):
        text = self.text.replace('\nLIMIT=60 ', '\nLIMIT=%d ' % seconds)
        self.assertNotEqual(text, self.text)
        self.text = text

    def reads(self, *jobs):
        """What the tool's own reader prints for a file of these jobs."""
        self.zrepl('jobs:\n' + ''.join(jobs))
        lib = self.text.rsplit('main "$@"', 1)[0]
        p = subprocess.run(['sh', '-c', lib + '\nDS=%s\nzrepl_covers\n' % DS], text=True, capture_output=True,
                           env={'PATH': '%s:/usr/bin:/bin' % self.bin, 'FAKE': str(self.fake)})
        self.assertEqual((p.returncode, p.stderr), (0, ''))
        return p.stdout.strip()


def zrepl_says(entries):
    """zrepl's rule: an exact pattern wins, else the longest subtree by path components."""
    best, value = -1, False
    for pat, v in entries.items():
        base = pat.rstrip('<')
        parts = base.split('/') if base else []
        if not pat.endswith('<'):
            if base == DS:
                return v
        elif DS.split('/')[:len(parts)] == parts and len(parts) > best:
            best, value = len(parts), v
    return value


class Holds(Rig):
    def test_the_reader_agrees_with_zrepls_rule(self):
        """Every set of up to three patterns, in every order, with every value."""
        pats = ('<', 'zroot<', 'zroot', PARENT + '<', PARENT, DS + '<', DS, 'zroot/hfs<', PARENT + '/canary<')
        jobs, want = [], []
        for n in (1, 2, 3):
            for some in itertools.permutations(pats, n):
                for values in itertools.product((True, False), repeat=n):
                    e = dict(zip(some, values))
                    jobs.append(snap(*('"%s": %s' % (k, str(v).lower()) for k, v in e.items())))
                    want.append(zrepl_says(e))
        got = self.reads(*jobs)
        self.assertNotIn('UNREAD', got)
        self.assertEqual(len(got.splitlines()), sum(want))
        # one by one for the few that matter on f3
        for e, covers in (((ALL, OUT), False), ((OUT, ALL), False), ((ALL,), True), ((ALL, '"zroot/hfs-canary": false'), True)):
            self.assertEqual(bool(self.reads(snap(*e))), covers, e)

    def test_a_second_job(self):
        for jobs, covers in (((snap(ALL, OUT), snap(ALL, name='b', kind='push')), True),
                             ((snap(ALL, name='b', kind='push'), snap(ALL, OUT)), True),
                             ((snap(ALL, OUT), snap(ALL, OUT, name='b', kind='push')), False),
                             ((snap(ALL, OUT), snap('"zroot/bhyve<": true', name='b', kind='push')), False)):
            self.assertEqual(bool(self.reads(*jobs)), covers, jobs)

    def test_the_line_in_a_wrong_place(self):
        late = snap(ALL).replace('    snapshotting:', '    %s\n    snapshotting:' % OUT)
        for name, text in {'beside the filter': late, 'as a comment': snap(ALL, '# ' + OUT),
                           'in a hook': snap(ALL) + '      hooks:\n        - type: command\n          filesystems:\n            %s\n' % OUT,
                           'without a value': snap(ALL, '"zroot/hfs-canary<":'), 'with a tab': snap(ALL, '\t' + OUT)}.items():
            with self.subTest(name=name):
                self.assertTrue(self.reads(text))

    def test_a_destroy_that_ends_after_the_limit(self):
        """zfs is in the kernel and does not see TERM. The tool waits, says FAIL; the next call finishes."""
        self.made()
        self.limit(1)
        self.instead('zfs', 'case $1 in destroy) trap "" TERM; sleep 2; esac\nreal "$@"')
        p = self.run_tool(*DESTROY)
        self.assertEqual(p.returncode, 1, p.stderr)
        self.assertNotIn(DS, self.state()['ds'])
        again = self.run_tool(*DESTROY)
        self.assertEqual((again.returncode, again.calls and again.calls[0][:5]), (0, 'rmdir'), again.stderr)
        self.assertIn('result destroy dataset=%s rc=0' % DS, self.journal())
        self.assertEqual(self.run_tool('create', '--apply').returncode, 2)

    def test_a_destroy_that_goes_on_after_the_tool(self):
        """The removal outlives the tool, as when the caller gave up on a call that hangs (TERM does not end it).
        Calls in between touch nothing else."""
        self.made()
        self.limit(1)
        other = PARENT + '/canary-20261224-r2'
        self.assertEqual(self.run_tool('create', '--apply', run='canary-20261224-r2').returncode, 0)
        keep = self.state()['ds'][other]
        zfs = 'case $1 in destroy) (trap "" TERM; sleep 3; real "$@") >/dev/null 2>&1 & exec sleep 9 ;; esac\nreal "$@"'
        self.instead('zfs', zfs)
        self.assertEqual(self.run_tool(*DESTROY).returncode, 1)
        for target in (PARENT, DS):
            p = self.run_tool('destroy', '--dataset', target, '--apply')
            self.assertIn(p.returncode, (0, 1, 2), p.stderr)
        time.sleep(4)
        self.assertEqual(self.run_tool(*DESTROY).returncode, 0)
        self.assertEqual(self.state()['ds'][other], keep)
        self.assertIn(PARENT, self.state()['ds'])

    def test_lines_of_the_mount_table_that_only_look_like_it(self):
        """A foreign line can only add to the counts: the answer is a refusal."""
        self.made()
        real = '%s on %s (zfs, local)\n' % (DS, self.mnt)
        for name, table in {
                'a dataset name that goes on': real + '%s on x on /mnt (zfs, local)\n' % DS,
                'a device named like it': real + 'x on %s (y on /mnt (nullfs, local)\n' % self.mnt,
                'twice': real + real, 'below': real + 'devfs on %s/dev (devfs)\n' % self.mnt,
                'only a longer directory': '%s on %s0 (zfs, local)\n' % (DS, self.mnt),
                'only a longer dataset': '%s0 on %s (zfs, local)\n' % (DS, self.mnt), 'nothing': ''}.items():
            with self.subTest(name=name):
                self.instead('mount', "cat <<'E'\n%sE" % table)
                p = self.run_tool(*DESTROY)
                self.assertEqual((p.returncode, p.calls), (2, []), p.stdout + p.stderr)

    def test_the_edges_of_8_mib(self):
        self.made()
        for used, rc in ((8388609, 2), ('-', 2), ('', 2), (8388608, 0)):
            self.edit(lambda s: s['ds'][DS].__setitem__('used', used))
            p = self.run_tool(*DESTROY)
            self.assertEqual(p.returncode, rc, p.stdout + p.stderr)


class Asked(Rig):
    def test_no_pass_while_a_destroy_may_still_run(self):
        """A destroy began and its end is not known. create and verify say PASS, then the dataset goes."""
        self.made()
        self.limit(1)
        self.instead('zfs', 'case $1 in destroy) (trap "" TERM; sleep 4; real "$@") >/dev/null 2>&1 & exec sleep 9 ;; esac\nreal "$@"')
        self.assertEqual(self.run_tool(*DESTROY).returncode, 1)
        self.assertIn(DS, self.state()['ds'])
        codes = [self.run_tool('create', '--apply').returncode, self.run_tool('verify').returncode]
        time.sleep(4)
        self.assertNotIn(DS, self.state()['ds'])
        self.assertNotIn(0, codes)

    def test_a_cut_destroy_that_had_unmounted(self):
        """zfs unmounts, then removes. Ended in between, the tool names a way on: zfs mount."""
        self.made()
        self.limit(1)
        self.instead('zfs', """case $1 in destroy) sed -i 's/"mounted": true/"mounted": false/' "$FAKE/zfs.json"; exec sleep 9 ;; esac\nreal "$@\"""")
        said = self.run_tool(*DESTROY).stderr
        self.assertFalse(self.state()['ds'][DS]['mounted'])
        for args in (DESTROY, ('create', '--apply')):
            p = self.run_tool(*args)
            self.assertEqual(p.returncode, 2, p.stderr)
            said += p.stderr
        self.assertIn('zfs mount', said)

    def test_a_cut_destroy_is_not_told_as_failed(self):
        """The dataset is gone; the tool says "failed" and notes rc=1."""
        self.made()
        self.limit(1)
        self.instead('zfs', 'case $1 in destroy) trap "" TERM; sleep 2; esac\nreal "$@"')
        p = self.run_tool(*DESTROY)
        self.assertNotIn(DS, self.state()['ds'])
        self.assertRegex(p.stderr, r'60 s|1 s|time|not known')

    def test_a_create_that_was_cut_says_so(self):
        self.limit(1)
        self.instead('zfs', 'case $1 in create) exec sleep 9 ;; esac\nreal "$@"')
        p = self.run_tool('create', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('FAIL', p.stderr)

    def test_a_list_of_snapshots_that_hangs_is_not_none(self):
        self.edit(lambda s: (s['ds'].__setitem__(PARENT, self.plain()), s['snaps'].append(PARENT + '@zrepl_1')))
        self.assertEqual(self.run_tool('create').returncode, 2)
        self.limit(1)
        self.instead('zfs', 'case "$*" in *"-t snapshot "*) exec sleep 9 ;; esac\nreal "$@"')
        self.assertEqual(self.run_tool('create').returncode, 2)

    def test_a_directory_whose_name_goes_on_with_a_bracket(self):
        """The dataset with a small file is mounted at "RUN-DIRECTORY (old)"; the run directory is empty."""
        self.made()
        self.instead('mount', "cat <<'E'\n%s on %s (old) (zfs, local, nfsv4acls)\nE" % (DS, self.mnt))
        p = self.run_tool(*DESTROY)
        self.assertEqual((p.returncode, p.calls), (2, []), p.stdout)

    def test_an_exclusion_that_is_no_valid_yaml(self):
        """One blank too many or too few: zrepl does not start with it, or keeps what it read before."""
        for bad in ('  ' + OUT, '# x\n     ' + OUT):
            with self.subTest(line=bad):
                self.assertTrue(self.reads(snap(ALL, bad)))

    def test_the_same_pattern_twice(self):
        self.assertTrue(self.reads(snap(ALL, OUT, OUT.replace('false', 'true'))))

    def test_a_pattern_with_an_escape(self):
        self.assertTrue(self.reads(snap('"\\x7aroot<": true')))


def load_tests(loader, _tests, _pattern):
    suite = unittest.TestSuite()
    for c in (Holds, Asked):
        suite.addTests(c(n) for n in sorted(vars(c)) if n.startswith('test'))
    return suite


if __name__ == '__main__':
    unittest.main()
