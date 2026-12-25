"""Attacks of the second review of tk5 (tk5-second 29760521, REVIEW-tk5-2.md) on prepare, cleanup and
kept, on the played hosts of test_canary_steps.py. No host. Class Holds: attacks that fail, as they
must. Class Asked: red at 29760521 on purpose, each holds one thing the review asks for. Nothing
assumes the order of a directory's list (btrfs) or root's rights. Run with:

    python3 -B -m unittest discover -s tools/lab -p test_tk5_review_2.py -v
"""
import json
import os
import re
import shlex
import shutil
import subprocess
import unittest

import test_canary_steps as cs
from test_canary_steps import HERE, RUN, sha

DS = 'zroot/hfs-canary/' + RUN
RUNDIR, KEEP = 'var/tmp/hfs-nfs7-' + RUN, 'var/tmp/hfs-nfs7-keep/' + RUN


class Rig(cs.Steps):
    typed = cs.Kept.typed

    def pool(self, change):
        f = self.t / 'fake/zfs.json'
        s = json.loads(f.read_text())
        change(s)
        f.write_text(json.dumps(s))

    def cleanup(self, *args, **kw):
        return self.act('cleanup', '--apply', *args, **kw)

    def closed(self):
        """A canary that keeps its volume, closed by a person."""
        self.prepared()
        (self.t / 'f3root' / RUNDIR / 'canary/life-1').mkdir()
        self.assertIn('RESULT KEPT cleanup', self.cleanup().last)
        self.assertEqual(self.typed(RUN, '--apply').returncode, 0)
        self.assertEqual(self.journal()[-1], 'undone')

    def lib(self, code, root):
        """CODE with the functions of canary-steps.sh; what goes to a host runs in ROOT."""
        text = ('. %s\nRUN=%s\nf3_text() { sed "s|^ROOT=\\$|ROOT=%s|" <<<"$1" | sh -s; }\n%s\n'
                % (shlex.quote(str(self.repo / 'tools/lab/canary-window.sh')), RUN, root, code))
        return subprocess.run(['bash', '-c', text], capture_output=True, text=True, env=self.env, stdin=subprocess.DEVNULL)


class Holds(Rig):
    def tree(self, name):
        root = self.t / name
        (root / 'var/tmp/a/bin').mkdir(parents=True)
        (root / 'var/tmp/other').mkdir()
        (root / 'var/tmp/other/f').write_text('same')
        return root, root / 'var/tmp/a', sha(root / 'var/tmp/other/f')

    def test_removal_and_links(self):
        """A file, or a directory, that is a link: nothing behind it goes."""
        root, a, h = self.tree('r1')
        (a / 'f').symlink_to(root / 'var/tmp/other/f')
        p = self.lib('remove f3 "only a bin,f" "unlink a/f %s"' % h, root)
        self.assertIn('STOP a/f is not the file', p.stdout)
        shutil.rmtree(a / 'bin')
        (a / 'bin').symlink_to(root / 'var/tmp/other')
        p = self.lib('remove f3 "only a/bin f" "unlink a/bin/f %s" "rmdir a/bin"' % h, root)
        self.assertIn('STOP a/bin is no directory', p.stdout)
        self.assertEqual((root / 'var/tmp/other/f').read_text(), 'same')

    def test_a_link_put_in_between_check_and_removal(self):
        """The file becomes a link after the first check: only the link goes, never what it names."""
        root, a, h = self.tree('r2')
        (a / 'f').write_text('same')
        body = 'T_REMOVE=${T_REMOVE/"removed <<EOF"/"rm a/f; ln -s ../other/f a/f; removed <<EOF"}\n'
        p = self.lib(body + 'remove f3 "unlink a/f %s"' % h, root)
        self.assertEqual(p.stdout.splitlines()[-1:], ['REMOVED ok'], p.stdout + p.stderr)
        self.assertFalse((a / 'f').is_symlink())
        self.assertEqual((root / 'var/tmp/other/f').read_text(), 'same')

    def test_a_directory_in_place_of_a_listed_file(self):
        root, a, h = self.tree('r3')
        (a / 'f').mkdir()
        (a / 'f/x').write_text('x')
        p = self.lib('remove f3 "only a bin,f" "unlink a/f %s"' % h, root)
        self.assertIn('STOP a/f is not the file', p.stdout)
        self.assertTrue((a / 'f/x').exists())

    def test_blanks_wildcards_and_empty_names_in_a_line(self):
        root, a, h = self.tree('r4')
        (a / 'f').write_text('same')
        for line in ('unlink a/f x %s' % h, 'rmdir a/*', 'rmdir ', 'unlink  %s' % h, 'rmdir $HOME', 'rmdir a\nrmdir other', 'only a f;ls'):
            with self.subTest(line):
                p = self.lib('remove f3 %s' % shlex.quote(line), root)
                self.assertIn('STOP unsafe line', p.stdout)
        self.assertTrue((a / 'f').exists())

    def test_a_foreign_name_with_a_blank_survives(self):
        self.prepared()
        f = self.t / 'f3root' / RUNDIR / 'bin serve.journal'
        f.write_text('mine')
        p = self.cleanup()
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertEqual(f.read_text(), 'mine')
        self.assertIn(DS, self.hosts_now()[0])
        f.unlink()
        self.cleaned()

    def test_a_snapshot_or_child_stops_destroy_and_goes_on_after_a_person(self):
        self.prepared()
        for kind, add, drop in (
                ('snapshot', lambda s: s['snaps'].append(DS + '@zrepl_1'), lambda s: s['snaps'].clear()),):
            self.pool(add)
            p = self.cleanup()
            self.assertEqual(p.returncode, 1, p.stdout)
            self.assertIn(DS, self.hosts_now()[0])
            self.assertIn(DS + '@zrepl_1', (self.t / 'fake/zfs.json').read_text(), kind)
            self.pool(drop)
        self.cleaned()

    def test_every_destroy_names_one_dataset_of_the_run(self):
        """No -r, -R, -f, no rollback, in what cleanup sends; the tool takes two names and no other."""
        for name in ('zroot', 'zroot/hfs-canary/' + RUN + '@s', 'zroot/hfs-canary/canary-20261225-r2', 'zroot/bhyve', DS + '/x', ''):
            p = subprocess.run(['sh', '-s', '--', 'destroy', '--run', RUN, '--dataset', name, '--apply'], capture_output=True, text=True,
                               input=(HERE / 'canary-dataset.sh').read_text().replace('\nROOT=\n', '\nROOT=%s\n' % (self.t / 'empty'), 1))
            self.assertEqual(p.returncode, 2, name + p.stdout + p.stderr)
        calls = re.findall(r'(?m)^\s*cmd zfs (?:destroy|rollback).*', (HERE / 'canary-dataset.sh').read_text())
        self.assertEqual(len(calls), 1)
        self.assertTrue(calls[0].strip().startswith('cmd zfs destroy "$TARGET" ||'))

    def test_a_volume_init_that_was_killed_inside(self):
        self.act('prepare', '--apply', kill='volume-init 1 after')
        (self.t / 'f3root' / RUNDIR / 'bin.sha256').unlink()  # killed right after its mkdir
        self.cleaned()

    def test_a_closed_kept_line_without_its_undone(self):
        """Cut between its two lines, or forged alone: the run is still owed and nothing passes over it."""
        d = self.results / '20261224-canary-r1'
        d.mkdir()
        for h in ('f3root', 'rockyroot'):
            (self.t / h / 'var/tmp/hfs-nfs7-keep/canary-20261224-r1').mkdir()
        for text in ('2026-12-24T10:00:00Z intent dataset\n2026-12-24T11:00:00Z closed-kept by-hand KEPT.md=0\n',
                     '2026-12-24T10:00:00Z intent dataset\n2026-12-24T11:00:00Z closed-ke'):
            with self.subTest(text[-20:]):
                (d / 'journal').write_text(text)
                self.assertIn('B8', self.check().bad)

    def test_two_operators(self):
        self.prepared()
        (self.t / 'steps').write_text('')
        (self.t / 'kill').write_text('net-rollback 1 hang-after')
        first = subprocess.Popen(['bash', str(self.repo / 'tools/lab/canary-window.sh'), 'cleanup', '--run', RUN, '--evidence', str(self.e), '--apply'],
                                 stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, env=dict(self.env, CANARY_CALL_S='20'))
        for _ in range(600):
            if 'net-rollback' in (self.t / 'steps').read_text():
                break
            cs.time.sleep(0.05)
        for args in (('cleanup', '--apply'), ('prepare', '--apply')):
            journal = self.journal()
            p = self.do(*args)
            self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
            self.assertEqual(self.journal(), journal)
        out = first.communicate(timeout=100)[0]
        self.assertEqual(first.returncode, 4, out)
        self.lock_free()
        self.cleaned()

    @unittest.skipUnless(shutil.which('tcsh'), 'no tcsh')
    def test_f3_s_login_shell(self):
        """Every command line for f3, given to tcsh -c: doas gets the words that were meant."""
        ssh = self.t / 'bin/ssh'
        ssh.write_text(ssh.read_text().replace("data = sys.stdin.buffer.read()", "open(T + '/lines', 'a').write(host + '\\t' + cmd + '\\n')\ndata = sys.stdin.buffer.read()", 1))
        self.prepared()
        self.cleaned()
        rec = self.t / 'rec'
        rec.mkdir()
        (rec / 'doas').write_text('#!/bin/sh\nfor a; do printf "[%s]" "$a"; done\n')
        (rec / 'doas').chmod(0o755)
        lines = {l.split('\t', 1)[1] for l in (self.t / 'lines').read_text().splitlines() if l.startswith('f3\t')}
        self.assertGreater(len(lines), 10)
        for line in lines:
            p = subprocess.run(['tcsh', '-f', '-c', line], capture_output=True, text=True, env={'PATH': '%s:/usr/bin:/bin' % rec, 'HOME': str(self.t)})
            self.assertEqual((p.stdout, p.stderr), (''.join('[%s]' % a for a in shlex.split(line)[1:]), ''))


class Asked(Rig):
    def test_a_closed_run_s_cleanup_takes_the_next_run_s_jail(self):
        """A kept canary is closed; the next one has its jail (the same name). The old cleanup, typed once more, is not to take it."""
        self.closed()
        jls = self.t / 'hoststate/f3/jls'
        jls.write_text('hfsnfs7\n')
        p = self.cleanup()
        self.assertEqual((p.changing, jls.read_text()), ([], 'hfsnfs7\n'), p.last)

    def test_the_real_jail_tool_takes_the_next_run_s_jail(self):
        """The same with nfs7-jail.sh itself: its journal has this run's jail made and taken back."""
        root, rec = self.t / 'jr', self.t / 'jrec'
        (root / KEEP).mkdir(parents=True)
        (root / KEEP / 'jail.journal').write_text(''.join('2026-12-25T10:00:00Z %s\n' % l for l in (
            'intent jail-apply', 'result jail-apply rc=0', 'intent jail-rollback', 'result jail-rollback rc=0')))
        rec.mkdir()
        for name, body in (('jls', '[ "$2" = hfsnfs7 ] && [ ! -e "$T/gone" ]'), ('ifconfig', 'case "$1" in hfsnfs7h) [ ! -e "$T/gone" ] ;; *) exit 1 ;; esac'),
                           ('ps', 'echo "PID COMMAND"'), ('jail', 'echo "jail $*" >>"$T/ran"; : >"$T/gone"')):
            (rec / name).write_text('#!/bin/sh\n%s\n' % body)
            (rec / name).chmod(0o755)
        text = (HERE / 'nfs7-jail.sh').read_text()
        self.assertIn('\nROOT=\n', text)
        p = subprocess.run(['sh', '-s', '--', 'rollback', '--run', RUN, '--pin-clear', '--apply'], input=text.replace('\nROOT=\n', '\nROOT=%s\n' % root, 1),
                           capture_output=True, text=True, env={'PATH': '%s:/usr/bin:/bin' % rec, 'T': str(self.t)})
        self.assertFalse((self.t / 'ran').exists(), (self.t / 'ran').read_text() + p.stdout if (self.t / 'ran').exists() else '')

    def test_a_program_that_was_staged_in_part(self):
        """The line is lost while homelabfs is sent: cat on f3 sees the end of its input and leaves a part, with status 0."""
        part = subprocess.run(['sh', '-c', 'cat >%s/part && chmod 0700 %s/part' % (self.t, self.t)], input=(self.e / 'homelabfs.bin').read_bytes()[:-3])
        self.assertEqual(part.returncode, 0)
        p = self.act('prepare', '--apply', kill='stage-homelabfs 1 lost')
        self.assertEqual(p.returncode, 4)
        b = self.t / 'f3root' / RUNDIR / 'bin'
        b.mkdir()
        shutil.copy(self.t / 'part', b / 'homelabfs.part')  # tk5-second, D2: a part has the name NAME.part until its hash is right
        p = self.cleanup()
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.last)

    def test_a_client_tool_that_was_staged_in_part(self):
        self.act('prepare', '--apply', kill='stage-nfs7-client.py 1 lost')
        b = self.t / 'rockyroot' / RUNDIR / 'bin'
        b.mkdir(parents=True)
        (b / 'nfs7-client.py.part').write_text('#!/usr')  # tk5-second, D2: as above
        p = self.cleanup()
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.last)

    def cut_create(self, *drop):
        p = self.act('prepare', '--apply', kill='ds-create 1 after')
        self.assertEqual(p.returncode, -9)
        j = self.t / 'f3root' / KEEP / 'dataset.journal'
        lines = j.read_text().splitlines(True)
        kept = [l for l in lines if not any(d in l for d in drop)]
        self.assertLess(len(kept), len(lines))
        j.write_text(''.join(kept))

    def test_a_create_killed_before_it_noted_the_dataset(self):
        """Inside canary-dataset.sh: zfs create ended, "made dataset" was not written."""
        self.cut_create('made dataset', 'result create')
        p = self.cleanup()
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.last)

    def test_a_create_killed_before_its_chmod(self):
        self.cut_create('result create')
        (self.t / 'f3root' / RUNDIR).chmod(0o755)
        p = self.cleanup()
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.last)

    def test_a_create_killed_before_it_noted_the_parent(self):
        """The parent is this run's by its mark; without the journal, which cleanup removes, nobody may destroy it."""
        self.cut_create('made parent', 'made dataset', 'result create')
        self.pool(lambda s: s['ds'].pop(DS))
        os.rmdir(self.t / 'f3root' / RUNDIR)
        p = self.cleanup()
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.last)

    def test_calls_that_ps_shows_without_run(self):
        """A staging and a removal that still run have no "--run RUN" in their words."""
        self.act('prepare', '--apply', kill='stage-homelabfs 1 lost')
        (self.t / 'hoststate/f3/ps').write_text("  812 /bin/sh -c umask 077; mkdir -p /%s/bin && cat >/%s/bin/homelabfs\n" % (RUNDIR, RUNDIR))
        p = self.cleanup()
        self.assertEqual((p.returncode, p.changing), (1, []), p.last)

    def test_a_daemon_without_its_watcher(self):
        """Its dead-man runs as "deadman --run RUN" and ends only when the daemon was stopped: cleanup waits for it for good."""
        self.prepared()
        (self.t / 'f3root' / RUNDIR / 'canary/life-1').mkdir()
        (self.t / 'hoststate/f3/ps').write_text('  900 /bin/sh /%s/bin/nfs7-serve.sh deadman --run %s --name canary --apply\n' % (RUNDIR, RUN))
        p = self.cleanup()
        self.assertIn('stop', p.changing, p.stdout)

    def test_a_blank_in_a_name_is_seen_before_anything_goes(self):
        """"a name in a directory that the list does not have is a STOP and nothing is removed": ls is split at blanks."""
        self.prepared()
        (self.t / 'f3root' / RUNDIR / 'bin serve.journal').write_text('mine')
        p = self.cleanup()
        self.assertEqual(p.returncode, 1)
        self.assertTrue((self.t / 'f3root' / RUNDIR / 'bin/homelabfs').exists())

    def test_a_path_out_of_var_tmp_is_an_unsafe_line(self):
        root = self.t / 'r5'
        (root / 'var/tmp').mkdir(parents=True)
        (root / 'x').mkdir()
        for line in ('rmdir ../../x', 'rmdir %s/x' % root):
            with self.subTest(line):
                (root / 'x').mkdir(exist_ok=True)
                self.assertIn('STOP unsafe line', self.lib('remove f3 "%s"' % line, root).stdout)
                self.assertTrue((root / 'x').exists())

    def test_a_closed_kept_line_with_another_kept_md(self):
        """The line holds KEPT.md's SHA-256; nobody compares it."""
        d = self.results / '20261224-canary-r1'
        d.mkdir()
        (d / 'journal').write_text('2026-12-24T10:00:00Z intent dataset\n2026-12-24T11:00:00Z closed-kept by-hand KEPT.md=0\n2026-12-24T11:00:01Z undone\n')
        keep = '\n== keep\n'
        self.assertIn(keep, cs.base.GOOD['f3-more'])
        self.change('f3-more', keep, keep + 'canary-20261224-r1\n')
        self.assertIn('B13', self.check().bad)

    def test_a_journal_that_is_gone(self):
        """prepare left its folders before and prepare; "nothing to undo" is not true."""
        self.prepared()
        (self.e / 'journal').rename(self.t / 'away')
        p = self.cleanup()
        self.assertNotEqual((p.returncode, 'owes nothing' in self.lock.read_text()), (0, True), p.last)


def load_tests(loader, _tests, _pattern):
    suite = unittest.TestSuite()
    for c in (Holds, Asked):
        suite.addTests(c(n) for n in sorted(vars(c)) if n.startswith('test'))
    return suite


def setUpModule():
    cs.setUpModule()


if __name__ == '__main__':
    unittest.main()
