"""Attacks of the review of qk5-canary-dataset (REVIEW-qk5-canary-dataset.md), with the
rig and the model of test_canary_dataset.py. Class Holds: attacks that fail, as they
must. Class Asked: red at b4ca99fa on purpose, each holds one thing the review asks
for. Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_review_canary_dataset.py' -v
"""
import unittest

import test_canary_dataset as cd

RUN, DS, PARENT, GIB, P = cd.RUN, cd.DS, cd.PARENT, cd.GIB, cd.P
R2 = 'canary-20261224-r2'
DESTROY = ('destroy', '--dataset', DS, '--apply')
OUTSIDE = ('zroot', 'zroot/bhyve', 'zroot/bhyve/rocky', 'zroot/hfs-canary-old', 'zroot/data/hfs-canary',
           'zroot/data/hfs-canary/' + RUN)


class Attack(cd.Rig):
    def instead(self, name, text):
        """NAME on PATH is this shell text; "real" in it runs the model's own."""
        (self.bin / 'real').mkdir(exist_ok=True)
        real = self.bin / 'real' / name
        if not real.exists() and (self.bin / name).exists():
            (self.bin / name).rename(real)
        (self.bin / name).write_text('#!/bin/sh\nreal() { exec %s "$@"; }\n%s\n' % (real, text))
        (self.bin / name).chmod(0o755)

    def zrepl(self, text):
        f = self.root / 'usr/local/etc/zrepl/zrepl.yml'
        f.parent.mkdir(parents=True, exist_ok=True)
        f.write_text(text)

    def journal_of(self, run):
        d = self.keep.parent / run
        d.mkdir(parents=True, exist_ok=True)
        return d / 'dataset.journal'


class Holds(Attack):
    def test_no_journal_reaches_another_dataset(self):
        """The journal is rewritten for each production name, and that dataset carries every mark: the
        name on the command line still decides, and it is fixed by the run and the pool."""
        self.made()
        text, mark = self.journal(), self.state()['ds'][DS]['props'][P + '-mark']
        mine = {P + '-mark': mark, P + '-run': RUN}
        for name in OUTSIDE:
            self.edit(lambda s: s['ds'].__setitem__(name, dict(self.plain(**mine), guid='1002')))
        before = self.state()['ds']
        for name in OUTSIDE:
            with self.subTest(name=name):
                self.journal_of(RUN).write_text(text.replace('dataset=' + DS, 'dataset=' + name))
                for target in (name, DS):
                    p = self.run_tool('destroy', '--dataset', target, '--apply')
                    self.assertEqual((p.returncode, p.calls), (2, []), p.stdout + p.stderr)
        self.assertEqual(self.state()['ds'], before)

    def test_a_copied_journal_does_not_give_another_runs_dataset(self):
        self.made()
        text = self.journal()
        self.assertEqual(self.run_tool('create', '--apply', run=R2).returncode, 0)
        other = PARENT + '/' + R2
        for copy in (text, text.replace(DS, other)):
            self.journal_of(R2).write_text(copy)
            p = self.run_tool('destroy', '--dataset', other, '--apply', run=R2)
            self.assertEqual((p.returncode, p.calls), (2, []), p.stderr)
        self.journal_of(R2).write_text(text.replace(DS, other))
        p = self.run_tool('destroy', '--dataset', PARENT, '--apply', run=R2)
        self.assertEqual((p.returncode, p.calls), (2, []), p.stderr)

    def test_an_empty_answer_of_zfs_never_destroys(self):
        self.made()
        self.instead('zfs', 'case $1 in destroy) real "$@" ;; esac')
        for target in (DS, PARENT):
            p = self.run_tool('destroy', '--dataset', target, '--apply')
            self.assertEqual((p.returncode, p.calls), (2, []), p.stdout + p.stderr)

    def test_another_pool_of_the_same_name_between_the_checks(self):
        self.made()
        (self.fake / 'on-date').write_text("""sed -i 's/"guid": "1002"/"guid": "555"/' "$FAKE/zfs.json"\n""")
        p = self.run_tool(*DESTROY)
        self.assertEqual((p.returncode, p.calls), (2, []), p.stdout + p.stderr)
        self.assertIn('another guid', p.stderr)


class Asked(Attack):
    COVER = '"zroot<": true'

    def test_a_filter_in_another_valid_yaml_form_is_not_passed_over(self):
        """Each is YAML that selects the whole pool. "Not covered" is the answer to none of them."""
        head = 'jobs:\n  - name: x\n    type: snap\n'
        for name, text in {
                'a quoted key': head + '    "filesystems":\n      %s\n' % self.COVER,
                'a blank before the colon': head + '    filesystems :\n      %s\n' % self.COVER,
                'more blanks after the dash': 'jobs:\n  -   filesystems:\n        %s\n      type: snap\n' % self.COVER,
                'a job in one line': 'jobs:\n  - {name: x, type: snap, filesystems: {%s}}\n' % self.COVER,
                'a line with only a tab': head + '    filesystems:\n      "zroot/x": false\n\t\n      %s\n' % self.COVER,
                'a filter of a newer zrepl': head + '    datasets:\n      - pattern: "zroot"\n        recursive: true\n',
                'a job file elsewhere': 'include_jobs: "jobs.d/*.yml"\n',
        }.items():
            with self.subTest(name=name):
                self.zrepl(text)
                p = self.run_tool('create')
                self.assertEqual(p.returncode, 2, 'not covered, says the tool')

    def test_a_reader_that_fails_is_not_read_as_not_covered(self):
        self.zrepl('jobs:\n  - name: x\n    type: snap\n    filesystems:\n      %s\n' % self.COVER)
        (self.bin / 'awk').write_text('#!/bin/sh\nfor f; do :; done\ncase $f in *zrepl.yml) echo "awk: i/o error" >&2; exit 2 ;; esac\nexec /usr/bin/awk "$@"\n')
        (self.bin / 'awk').chmod(0o755)
        self.assertEqual(self.run_tool('create').returncode, 2)

    def test_properties_that_cannot_be_read_are_not_none(self):
        self.set('zroot', 'org.znapzend:src_plan', '1d=>1h')
        self.instead('zfs', 'case "$*" in "get -H -o property all "*) echo "I/O error" >&2; exit 1 ;; esac\nreal "$@"')
        self.assertEqual(self.run_tool('create').returncode, 2)

    def test_a_sanoid_section_with_blanks(self):
        f = self.root / 'usr/local/etc/sanoid/sanoid.conf'
        f.parent.mkdir(parents=True)
        f.write_text(' [ zroot ]\nrecursive = yes\n')
        self.assertEqual(self.run_tool('create').returncode, 2)

    def test_zfs_that_fails_does_not_mean_absent(self):
        """The dataset is there and zfs cannot say so: destroy ends with 0 and "is absent"."""
        self.made()
        self.instead('zfs', 'case $1 in list) echo "cannot open: I/O error" >&2; exit 1 ;; esac\nreal "$@"')
        p = self.run_tool(*DESTROY)
        self.assertIn(DS, self.state()['ds'])
        self.assertNotEqual(p.returncode, 0, p.stdout)

    def test_the_directory_that_is_looked_into_is_the_dataset(self):
        """The dataset holds 3 GiB and is mounted elsewhere, or something is mounted over it. The tool looks
        into an empty directory. mount and df say it, and so does the dataset's size."""
        for name, table in (('elsewhere', '%s on /mnt (zfs, local, nfsv4acls)\n' % DS),
                            ('covered', '%s on %s (zfs, local, nfsv4acls)\ntmpfs on %s (tmpfs, local)\n' % (DS, self.mnt, self.mnt))):
            with self.subTest(name=name):
                self.setUp()
                self.made()
                self.edit(lambda s: s['ds'][DS].__setitem__('used', 3 * GIB))
                self.instead('mount', "cat <<'E'\n%sE" % table.replace('%', ''))
                self.instead('df', 'echo "Filesystem 1024-blocks Used Avail Capacity Mounted on"\necho "tmpfs 1 1 1 1%% %s"' % self.mnt)
                p = self.run_tool(*DESTROY)
                self.assertIn(DS, self.state()['ds'], 'destroyed with 3 GiB in it')
                self.assertEqual(p.returncode, 2)

    def test_a_dataset_without_a_noted_guid_is_not_destroyed(self):
        self.made()
        f = self.journal_of(RUN)
        f.write_text(self.journal().replace('made dataset guid=1002', 'made dataset guid='))
        self.edit(lambda s: s['ds'][DS].__setitem__('guid', '555'))
        p = self.run_tool(*DESTROY)
        self.assertEqual((p.returncode, p.calls), (2, []))

    def test_a_torn_journal(self):
        """The first line was cut by a full disk or a power cut, and create runs again. It takes nothing
        foreign, but the dataset that it makes then is nobody's, and a person has to remove it."""
        self.made()
        first = self.journal().split('\n')[0]
        for left in (first[:27], first[:-10]):
            with self.subTest(left=left):
                self.setUp()
                self.journal_of(RUN).write_text(left)
                if self.run_tool('create', '--apply').returncode == 0:
                    self.gone()
                self.assertEqual(sorted(self.state()['ds']), ['zroot'])

    def test_fstat_that_prints_nothing_is_no_answer(self):
        self.made()
        self.instead('fstat', 'exit 0')
        p = self.run_tool(*DESTROY)
        self.assertEqual((p.returncode, p.calls), (2, []))

    def test_a_run_name_of_two_lines(self):
        """grep looks at each line by itself, so the first line can be anything."""
        p = self.run_tool('create', '--apply', run='../../../outside\n' + RUN)
        self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
        self.assertEqual(sorted(f.name for f in self.root.iterdir()), ['var'], 'a folder outside of the keep directory')

    def test_a_pool_name_of_two_lines(self):
        p = self.run_tool('create', '--pool', 'zroot/bhyve\nhfsctx1')
        self.assertIn('Usage', p.stderr)

    def test_the_mode_of_a_links_target_stays(self):
        self.made()
        victim = self.root / 'victim'
        victim.mkdir()
        victim.chmod(0o755)
        self.edit(lambda s: s['ds'][DS].__setitem__('mounted', False))
        self.mnt.rmdir()
        self.mnt.symlink_to(victim)
        self.run_tool('create', '--apply')
        self.assertEqual(victim.stat().st_mode & 0o777, 0o755)

    def test_a_journal_that_is_a_link_is_not_written(self):
        """/var/tmp is open to every user: who makes hfs-nfs7-keep first chooses the file root appends to."""
        victim = self.root / 'victim'
        victim.write_text('')
        self.journal_of(RUN).symlink_to(victim)
        self.run_tool('create', '--apply')
        self.assertEqual(victim.read_text(), '')


def load_tests(loader, _tests, _pattern):
    suite = unittest.TestSuite()
    for c in (Holds, Asked):
        suite.addTests(c(n) for n in sorted(vars(c)) if n.startswith('test'))
    return suite


if __name__ == '__main__':
    unittest.main()
