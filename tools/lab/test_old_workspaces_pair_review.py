"""The reviewer's attacks on the window on a local pair of VMs (task fl5, D6; docs/reviews/20261226-fl5-pair.md).

Planted evidence, stops at each step and wrong variables. The review found 19 gaps and marked them
expectedFailure; all are mended, and the tests now hold them shut (FOUND and the tests after it). The review of
the evidence of 2026-12-26 found four more, which are mended too (task 7m5). Run with:

    python3 -B -m unittest discover -s tools/lab -p 'test_old_workspaces_pair_review.py' -v
"""
from pathlib import Path
import concurrent.futures
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

import old_workspaces_judge as verdict
import old_workspaces_play as play
import test_old_workspaces_pair as author

HERE = Path(__file__).resolve().parent
DEAD = '00000000-0000-4004-8000-000000000000'  # the workspace that the played kill leaves


def sub(name, pattern, new):
    """An edit of one evidence file that must change it."""
    def edit(d):
        text = (d / name).read_text()
        changed = re.sub(pattern, new, text, flags=re.M)
        assert text != changed, (name, pattern)
        (d / name).write_text(changed)
    return edit


def gone(*names):
    return lambda d: [(d / name).unlink() for name in names]


def each(names, pattern, new):
    return lambda d: [sub(name, pattern, new)(d) for name in names]


def forgotten(d):
    """The last acknowledged file is in no list any more; only fill's own count still has it."""
    name = re.findall(r'^FILE (\S+)', (d / 'rocky-fill.txt').read_text(), re.M)[-1]
    each(['rocky-fill.txt'] + ['rocky-check-%s.txt' % s for s in verdict.CHECKS], r'^FILE %s .*\n' % name, '')(d)


def later(name, seconds):
    def edit(d):
        text = (d / name).read_text()
        (d / name).write_text(re.sub(r'^(READ (?:asked|launched|served|looked) )(\d+)', lambda m: m[1] + str(int(m[2]) + seconds), text, flags=re.M))
    return edit


def said(name, line):
    return sub(name, r'^RESULT', 'LOG 2026/12/26 00:00:00 %s\nRESULT' % line)


# What the judge sees: (name, edit).
SEEN = (
    ('a step of another run, by its PIDs', each(['clean-2.txt'], r'^READ (old_pid|pid) 4', r'READ \1 5')),
    ('a check of another run, by its hashes', sub('rocky-check-kill.txt', r'[0-9a-f]{4}$', 'abcd')),
    ('fill cut in its files', sub('rocky-fill.txt', r'^FILE f00003.*\n(.*\n)*', '')),
    ('a step cut before its end', sub('clean-3.txt', r'^RESULT.*\n', '')),
    ('two readings of one name', sub('clean-3.txt', r'^(READ served .*\n)', r'\1\1')),
    ('the start after the kill took the evidence', sub('kill.txt', r'^AFTER %s.*\n' % DEAD, '')),
    ('the evidence of the kill lost a file', sub('kill.txt', r'^(AFTER %s .* files) \d+' % DEAD, r'\1 61')),
    ('the daemon hangs at the end of a step', sub('kill.txt', r'^LOG ', 'STATE {"supervisor":"hung","pid":4100007}\nLOG ')),
    ('a workspace too many before a clean stop', sub('clean-3.txt', r'^BEFORE', 'BEFORE x marker STOPPED progress yes files 1 bytes 1\nBEFORE')),
    ('ENOSPC only for the large files', sub('rocky-fill.txt', r'^REFUSED (\S+) 4096', r'REFUSED \1 16384')),
    ('no answer to a number', sub('full.txt', r'"reserve_bytes":\d+', '"reserve_bytes":null')),
    ('a status that is no object', sub('clean-1.txt', r'^STATUS .*', 'STATUS []')),
    ('a day between two clocks', sub('clean-1.txt', r'^READ boot \d+', 'READ boot 1767086400')),
)

# What the judge did not see at cd3404e4, and a real run could leave behind.
FOUND = {
    'the_daemon_reports_a_journal_without_its_end': said('clean-2.txt', 'ERROR the journal has lost its end: a workspace of an earlier start knows more'),
    'the_daemon_panics': said('clean-2.txt', 'panic: runtime error: index out of range'),
    'a_marker_that_the_disk_refused': said('clean-3.txt', 'WARN the workspace goes on without its marker, which the disk refused'),
    'the_whole_logs_are_missing': gone('state.log', 'supervise.log', 'etcd.log'),
    'the_facts_are_missing': gone('freebsd-facts.txt', 'rocky-facts.txt'),
    'the_facts_are_of_another_release': sub('freebsd-facts.txt', '15.1-RELEASE', '14.4-RELEASE'),
    'a_check_that_is_cut_behind_its_files': sub('rocky-check-kill.txt', r'^RESULT.*\n', ''),
    'a_check_that_says_stop': sub('rocky-check-kill.txt', '^RESULT OK', 'RESULT STOP'),
    'fill_counts_a_file_that_no_list_has': forgotten,
    'the_plan_is_of_another_run': sub('plan.txt', '^run .*', 'run old-pair-20270101-r9'),
    'the_snapshot_is_of_another_dataset': sub('snapshot.txt', r'\S+@pair', 'other/data@pair'),
    'the_quota_is_not_the_planned_one': sub('full.txt', r'^READ quota \d+', 'READ quota 999999999999'),
    'a_step_from_the_day_before': later('clean-2.txt', -86400),
    'the_workspace_that_serves_is_empty': sub('clean-1.txt', r'^(AFTER .* files) \d+ bytes \d+', r'\1 0 bytes 0'),
    # Of the review of the evidence, at ff4b0542.
    'the_space_of_the_old_workspace_does_not_come_back': lambda d: sub('clean-1.txt', r'^READ free_settled .*', 'READ free_settled ' + re.search(
        r'^READ free_served (\d+)', (d / 'clean-1.txt').read_text(), re.M)[1])(d),
    'a_removal_had_begun_in_the_refused_start': sub('held.txt', r'^(AFTER .* progress) yes', r'\1 no'),
    'the_refused_start_took_files_away': sub('held.txt', r'^(AFTER .* files) \d+', r'\1 3'),
    'LAST_names_another_workspace_before_a_start': sub('clean-3.txt', r'^READ last_BEFORE .*', 'READ last_BEFORE 99999999-0000-4004-8000-000000000000'),
}


class Evidence(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.pair = author.Pair(cls)
        assert cls.pair.drive() == 0, cls.pair.said

    def planted(self, edit):
        to = Path(tempfile.mkdtemp(prefix='hfs-pair-planted-')) / 'e'
        self.addCleanup(shutil.rmtree, to.parent)
        shutil.copytree(self.pair.evidence, to)
        edit(to)
        return to

    def test_seen(self):
        for name, edit in SEEN:
            with self.subTest(name):
                self.assertTrue(verdict.judge(self.planted(edit))[0])

    def test_one_verdict_for_one_evidence(self):
        """kill.txt and clean-4.txt name a killed workspace that clean-3 never left. Which one the judge
        then took for the new one was up to a set's order, so the same evidence got PASS or FAIL."""
        to = self.planted(each(['kill.txt', 'clean-4.txt'], DEAD, '99999999-0000-4004-8000-000000000000'))
        statuses = [subprocess.run([sys.executable, '-B', str(author.JUDGE), str(to)], env={**os.environ, 'PYTHONHASHSEED': str(seed)},
                                   capture_output=True, check=False).returncode for seed in range(12)]
        self.assertEqual(set(statuses), {1}, statuses)


def found(edit):
    def test(self):
        self.assertTrue(verdict.judge(self.planted(edit))[0])
    return test


for _name, _edit in FOUND.items():
    setattr(Evidence, 'test_' + _name, found(_edit))


class RealEvidence(unittest.TestCase):
    """The two runs of 2026-12-26 in the repository: a change of the judge must not change what they say."""

    RESULTS = HERE.parent.parent / 'docs/lab/results'

    def test_r2_passes(self):
        self.assertEqual(verdict.judge(self.RESULTS / '20261226-old-workspaces-pair-r2')[0], [])

    def test_r1_fails_by_its_time_alone(self):
        wrong, e = verdict.judge(self.RESULTS / '20261226-old-workspaces-pair-r1')
        self.assertEqual([re.sub(r'\d+ s', 'N s', w) for w in wrong], ['%s: the start took up to N s, over 15' % s for s in e.starts[1:]])
        self.assertEqual([x.split(':')[0] for x in verdict.parts_of(wrong, e)], ['DATA AND EVIDENCE right', 'TIME over'])


    def test_r1_is_told_as_half_the_disks(self):
        """F3: about 23 s of reading and 21 s of writing were called the product's own work, all of it."""
        lines = verdict.reads_as(verdict.judge(self.RESULTS / '20261226-old-workspaces-pair-r1')[1])
        self.assertEqual([bool(re.search(r"MIXED, \d+ s the product's own .* and 2\d s this VM's disk", x)) for x in lines], [True] * 7, lines)

    def test_the_load_of_both_is_unknown(self):
        for run in ('r1', 'r2'):
            lines = verdict.loads_as(verdict.judge(self.RESULTS / ('20261226-old-workspaces-pair-' + run))[1])
            self.assertEqual([x[:12] for x in lines], ['LOAD unknown'])


class Stops(unittest.TestCase):
    """The connection is lost at each step. What is left is what the sheet says, and what it does not."""

    TURNS = ('install', 'begin', 'full', 'clean-1', 'kill', 'clean-4', 'snapshot', 'held', 'freed', 'first-kill', 'second-kill', 'writes', 'written', 'end')

    def cut(self, at):
        pair = author.Pair(type(self))
        real = pair.prefix('freebsd')
        play.program(pair.t / 'lost', 'case "$1" in *" %s "*) touch %s/lost-step; exit 255 ;; esac' % (at, pair.t), 'exec %s "$1"' % real)
        pair.prefix = lambda who, was=pair.prefix: str(pair.t / 'lost') if who == 'freebsd' else was(who)
        return pair

    def test_what_is_left(self):
        pairs = [self.cut(at) for at in self.TURNS]
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            statuses = list(pool.map(author.Pair.drive, pairs))
        for at, pair, status in zip(self.TURNS, pairs, statuses):
            with self.subTest(at):
                w, begun = pair.world(), at not in ('install', 'begin')
                self.assertEqual((status, 'RESULT STOP' in pair.said), (1, True), pair.said)
                self.assertEqual((pair.t / 'rocky/mountinfo').read_text(), '', 'no mount is left on Rocky')
                self.assertTrue(w['dataset'])
                self.assertEqual((w['jail'], bool(w['procs'])), (begun, begun))
                # With a stage the supervisor refuses SIGTERM: the sheet's removal by hand needs unstage first.
                self.assertEqual(w['stage'], begun and at != 'end')

    def test_the_sheet_names_unstage(self):
        sheet = (HERE.parent.parent / 'docs/lab/Old-workspaces-pair.md').read_text()
        self.assertIn('unstage', sheet.split('## If it stops')[1].split('\n## ')[0])

    def test_refused_only_before_a_change(self):
        """The prefix itself goes away in the middle. Exit 2 says that nothing was changed in a VM."""
        pair = author.Pair(type(self))
        real = pair.prefix('freebsd')
        play.program(pair.t / 'goes', 'case "$1" in *" full "*) rm "$0" ;; esac', 'exec %s "$1"' % real)
        pair.prefix = lambda who, was=pair.prefix: str(pair.t / 'goes') if who == 'freebsd' else was(who)
        status = pair.drive()
        self.assertTrue(pair.world()['dataset'])
        self.assertEqual(status, 1, pair.said)


class Variables(unittest.TestCase):
    """The FreeBSD side, called by hand with something wrong. It must refuse before it makes anything."""

    def call(self, pair, *words):
        command = 'exec /bin/sh -s -- ' + ' '.join("'%s'" % w for w in words)
        with open(author.FREEBSD, 'rb') as script:
            done = subprocess.run(pair.prefix('freebsd').split() + [command], stdin=script, capture_output=True, text=True, check=False)
        return done.returncode, done.stdout + done.stderr

    def untouched(self, pair):
        w = pair.world()
        self.assertEqual((w['dataset'], w['jail'], w['procs'], list((pair.t / 'freebsd/var/tmp').iterdir())), ('', False, {}, []))

    def test_wrong_words(self):
        pair = author.Pair(type(self))
        run = author.RUN
        for words in ((), ('begin',), ('begin', ''), ('begin', '..'), ('begin', run + '/..'), ('end', run), ('snapshot', run), ('setup', run, '', '268435456'),
                      ('setup', run, 'tank/production', '268435456'), ('setup', run, '-r', '268435456'), ('setup', run, 'tank', ''), ('setup', run, 'tank', '999999999'),
                      ('setup', run, 'tank'), ('destroy', run), ('install', run, '', ''), ('log', run, '../../etc/passwd')):
            with self.subTest(words):
                status, out = self.call(pair, *words)
                self.assertEqual(status, 2, out)
                self.untouched(pair)

    def test_a_folder_that_is_not_the_runs(self):
        """An empty dataset, a link in place of the folder, or another run's name in it: no step begins."""
        pair = author.Pair(type(self))
        folder = pair.t / 'freebsd/var/tmp' / ('hfs-' + author.RUN)
        other = pair.t / 'other'
        other.mkdir()
        (other / 'run').write_text(author.RUN + '\n')
        (other / 'dataset').write_text('tank/other\n')
        folder.symlink_to(other)
        self.assertEqual(self.call(pair, 'snapshot', author.RUN)[0], 2)
        folder.unlink()
        folder.mkdir()
        (folder / 'run').write_text('old-pair-20270105-r2\n')
        self.assertEqual(self.call(pair, 'snapshot', author.RUN)[0], 2)
        self.assertEqual(pair.world()['snapshot'], '')

    def test_no_answer_is_no_vm(self):
        """sysctl fails, so it is not known whether this is a VM. That must be a refusal too."""
        pair = author.Pair(type(self))
        play.program(pair.t / 'fbin/sysctl', 'exit 1')
        self.assertEqual(self.call(pair, 'facts', author.RUN, 'tank')[0], 2)

    def test_rocky_refuses_what_is_no_vm(self):
        """Rocky's side refuses a machine that is no VM guest, and one without 10.99.0.2, before it makes anything."""
        for name in ('virt', 'address'):
            with self.subTest(name):
                pair = author.Pair(type(self))
                (pair.t / 'rocky' / name).write_text('none\n')
                with open(author.ROCKY, 'rb') as script:
                    done = subprocess.run(pair.prefix('rocky').split() + ['exec python3 -I - setup ' + author.RUN], stdin=script, capture_output=True, text=True, check=False)
                self.assertEqual(done.returncode, 2, done.stdout + done.stderr)
                self.assertEqual(list((pair.t / 'rocky/var/tmp').iterdir()), [])


if __name__ == '__main__':
    unittest.main()
