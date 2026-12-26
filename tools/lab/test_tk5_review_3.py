"""Attacks of the third look at tk5 (tk5-second efdbb22a, REVIEW-tk5-2.md, "Third look"): the cures of
D1 to D4 and D6, the closed-kept line, finding 9, and the read-only actions of D5 call by call. No host.
Class Holds: attacks that fail, as they must. Class Asked: red at efdbb22a on purpose, each holds one
thing the look asks for. Nothing assumes the order of a directory's list (btrfs) or root's rights:

    python3 -B -m unittest discover -s tools/lab -p test_tk5_review_3.py -v
"""
import json
import re
import shutil
import subprocess
import unittest

import test_canary_steps as cs
import test_nfs7_jail as tj
import test_tk5_review as r1
import test_tk5_review_2 as r2
from test_canary_steps import HERE, RUN, sha
from test_tk5_review_2 import DS, KEEP, RUNDIR

OTHER = 'nfs7-20261223-r8'
GUARD = re.compile(r'\t# The jail\'s name is every run\'s.*?\n\tfi\n', re.S)
STAGED = (('stage-homelabfs', 'f3', 'homelabfs'), ('stage-nfs7-serve.sh', 'f3', 'nfs7-serve.sh'), ('stage-nfs7-client.py', 'rocky', 'nfs7-client.py'))
# One system call that changes a file, its name or its rights (strace), outside of /dev and of nfs7-rocky.sh's own mktemp -d.
WRITES = 'openat,open,creat,unlink,unlinkat,mkdir,mkdirat,rename,renameat,renameat2,rmdir,chmod,fchmodat,chown,fchownat,truncate,symlink,symlinkat,link,linkat,mount,umount2,mknodat,utimensat'
OWN_TMP = re.compile(r'"(/dev/|/\S*/tmp\.\w+)')


class Rig(r2.Rig):
    def ends_clean(self, why):
        p = self.cleanup()
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), '%s\n%s%s' % (why, p.stdout, p.stderr))
        self.clean()

    def tool_cut(self, nth, when):
        """The dataset tool's own shell is killed at its NTH changing command from now on."""
        f = self.t / 'fake/changes'
        now = int(f.read_text()) if f.exists() else 0
        (self.t / 'fake/cut').write_text('%d %s\n' % (now + nth, when))

    def was_cut(self):
        f = self.t / 'fake/cut'
        done = not f.exists()
        f.unlink(missing_ok=True)
        return done

    def journal_of_create(self, *drop):
        """What a create leaves that was killed before it wrote DROP."""
        j = self.t / 'f3root' / KEEP / 'dataset.journal'
        j.write_text(''.join(l for l in j.read_text().splitlines(True) if not any(d in l for d in drop)))

    def small(self):
        self.pool(lambda s: s['pools']['zroot'].update(free=5 * cs.base.GIB))


class Jail(tj.Jail):
    """nfs7-jail.sh itself on the model of the jail tests. Only a base here: its own tests are not run again."""

    def runTest(self):
        pass

    def as_run(self, run, *args, text=None):
        kept, self.r.text = self.r.text, text or self.r.text
        try:
            return self.r.run(args[0], '--run', run, *args[1:])
        finally:
            self.r.text = kept


class Holds(Rig):
    # --- D1 ------------------------------------------------------------------------

    def jail_case(self):
        j = Jail()
        self.addCleanup(j.doCleanups)
        j.setUp()
        return j

    def test_the_jail_of_an_older_run_still_goes(self):
        """Made by the tool as it was before the comparison, for a window and for a canary: the tool of today takes it back."""
        for run in (OTHER, RUN):
            with self.subTest(run):
                j = self.jail_case()
                old = GUARD.sub('', j.r.text)
                self.assertEqual(len(j.r.text.splitlines()) - len(old.splitlines()), 6)
                self.assertEqual(j.as_run(run, 'apply', '--apply', text=old).returncode, 0)
                self.assertEqual(j.world()[0], ['hfsnfs7'])
                p = j.as_run(run, 'rollback', '--pin-clear')
                self.assertEqual((p.returncode, j.world()[0]), (0, ['hfsnfs7']), p.stderr)
                p = j.as_run(run, 'rollback', '--pin-clear', '--apply')
                self.assertEqual((p.returncode, j.world()), (0, ([], [], [])), p.stdout + p.stderr)

    def test_a_later_run_s_jail_stays(self):
        """Both ways round (window, canary), dry and applied, and when jls cannot say the path."""
        for old, new in ((OTHER, RUN), (RUN, OTHER)):
            with self.subTest(old):
                j = self.jail_case()
                self.assertEqual(j.as_run(old, 'apply', '--apply').returncode, 0)
                self.assertEqual(j.as_run(old, 'rollback', '--pin-clear', '--apply').returncode, 0)
                self.assertEqual(j.as_run(new, 'apply', '--apply').returncode, 0)
                there = j.world()
                for args in (('--pin-clear',), ('--pin-clear', '--apply')):
                    p = j.as_run(old, 'rollback', *args)
                    self.assertEqual((p.returncode, j.world()), (2, there), p.stdout)
                    self.assertIn("it is another run's; left as it is", p.stderr)
                jls = j.r.bin / 'jls'
                text = jls.read_text()
                jls.write_text(text.replace('\n', '\ncase "$*" in *" path") exit 1 ;; esac\n', 1))
                self.assertTrue(text.startswith('#!/bin/sh\n'))
                p = j.as_run(new, 'rollback', '--pin-clear', '--apply')
                self.assertEqual((p.returncode, j.world()), (2, there), p.stdout + p.stderr)
                jls.write_text(text)
                self.assertEqual(j.as_run(new, 'rollback', '--pin-clear', '--apply').returncode, 0)
                self.assertEqual(j.world(), ([], [], []))

    def test_a_closed_run_makes_no_call(self):
        """After cleanup and after kept: cleanup (dry, applied) and kept end before the lock and before any call."""
        for how in ('cleaned', 'closed'):
            with self.subTest(how):
                self.back('planned')
                if how == 'closed':
                    self.closed()
                else:
                    self.prepared()
                    self.cleaned()
                (self.t / 'hoststate/f3/jls').write_text('hfsnfs7\n')
                now, lock, calls = self.hosts_now(), self.lock.read_text(), len(self.calls())
                for args in (('cleanup',), ('cleanup', '--apply'), ('kept', '--apply'), ('prepare', '--apply')):
                    p = self.act(*args)
                    self.assertEqual((p.returncode, p.steps, self.hosts_now(), self.lock.read_text(), len(self.calls())), (2, [], now, lock, calls), p.stdout)
                (self.t / 'hoststate/f3/jls').write_text('')

    # --- D2 ------------------------------------------------------------------------

    def ends_at(self, key, host, name):
        """No byte, one, all but one, and all of them (the line is lost after the last): then cleanup, killed at its removal."""
        f = self.t / 'bin/ssh'
        text = f.read_text()
        self.assertIn('data = data[:len(data) // 2]', text)
        f.write_text(text.replace('data = data[:len(data) // 2]', "data = data[:eval(os.environ['BYTES'])]", 1))
        for size in ('0', '1', '-1', 'None'):
            with self.subTest(name + ' ' + size):
                self.back('planned')
                p = self.act('prepare', '--apply', kill=key + ' 1 cut', BYTES=size)
                self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
                d = self.t / (host + 'root') / RUNDIR / 'bin'
                self.assertEqual(((d / name).exists(), (d / (name + '.part')).exists()), (size == 'None', size != 'None'))
                self.act('cleanup', '--apply', kill='remove-%s 1 %s' % (host, 'before' if size == '0' else 'after'))
                self.ends_clean(name + ' ' + size)

    def test_the_program_s_staging_ends_at_any_byte(self):
        self.ends_at(*STAGED[0])

    def test_the_serve_tool_s_staging_ends_at_any_byte(self):
        self.ends_at(*STAGED[1])

    def test_the_client_tool_s_staging_ends_at_any_byte(self):
        self.ends_at(*STAGED[2])

    def test_a_part_that_changes_after_its_hash_was_noted(self):
        self.act('prepare', '--apply', kill='stage-homelabfs 1 cut')
        part = self.t / 'f3root' / RUNDIR / 'bin/homelabfs.part'
        self.act('cleanup', '--apply', kill='remove-f3 1 before')
        self.assertIn('part f3 hfs-nfs7-%s/bin/homelabfs.part %s' % (RUN, sha(part)), self.journal())
        part.write_text('longer now')
        self.ends_clean('its new hash is read and noted again')
        self.assertEqual(len([l for l in self.journal() if l.startswith('part f3 ')]), 2)

    # --- D3 ------------------------------------------------------------------------

    def create_cut_at(self, n, when):
        """prepare's create is killed at its changing command N, cleanup's create once more at each of its own: nothing stays."""
        seen = 0
        for m, again in ((0, ''), (1, 'before'), (1, 'after'), (2, 'before'), (2, 'after')):
            with self.subTest('then %d %s' % (m, again)):
                self.back('planned')
                self.tool_cut(n, when)
                p = self.act('prepare', '--apply')
                self.assertTrue(self.was_cut(), 'create has fewer commands')
                self.assertNotEqual(p.returncode, 0)
                if m:
                    self.tool_cut(m, again)
                    p = self.act('cleanup', '--apply')
                    if self.was_cut():
                        seen += 1
                if self.journal()[-1] != 'undone' and self.cleanup().returncode:
                    self.assertRegex(self.act('cleanup', '--apply').last, '^RESULT PASS cleanup')  # after a destroy that was cut: see Asked
                self.clean()
        self.assertGreater(seen, 1)

    def test_a_create_cut_before_the_parent(self):
        self.create_cut_at(1, 'before')

    def test_a_create_cut_after_the_parent(self):
        self.create_cut_at(1, 'after')

    def test_a_create_cut_before_the_dataset(self):
        self.create_cut_at(2, 'before')

    def test_a_create_cut_after_the_dataset(self):
        self.create_cut_at(2, 'after')

    def test_a_create_cut_before_its_chmod(self):
        self.create_cut_at(3, 'before')

    def test_a_create_cut_after_its_chmod(self):
        self.create_cut_at(3, 'after')

    def test_create_once_more_and_another_run_s_dataset(self):
        """A dataset of the run's name with another mark, or beside it: left; a parent that another made: left."""
        self.act('prepare', '--apply', kill='ds-create 1 after')
        self.journal_of_create('made', 'result create')
        self.pool(lambda s: s['ds'][DS]['props'].update({'org.homelabfs:canary-mark': 'f' * 32}))
        before = (self.t / 'fake/zfs.json').read_text()
        p = self.cleanup()
        self.assertEqual((p.returncode, (self.t / 'fake/zfs.json').read_text()), (1, before), p.stdout)
        self.back('planned')
        self.act('prepare', '--apply', kill='ds-create 1 after')
        self.journal_of_create('made', 'result create')
        other = 'zroot/hfs-canary/canary-20261224-r9'

        def foreign(s):
            s['ds'][other] = json.loads(json.dumps(s['ds'][DS]))
            s['ds'][other]['guid'] = '77'
            s['ds'][other]['mounted'] = False
            s['ds']['zroot/hfs-canary']['props'].update({'org.homelabfs:canary-mark': 'e' * 32, 'org.homelabfs:canary-run': 'canary-20261224-r9'})
        self.pool(foreign)
        p = self.cleanup()
        left = self.hosts_now()[0]
        self.assertEqual(left, ['zroot', 'zroot/hfs-canary', other], p.stdout + p.stderr)

    # --- closed-kept -----------------------------------------------------------------

    def test_forged_closed_kept_lines(self):
        """Only the line with the hash of the KEPT.md that is there counts; every other form leaves B13 not true."""
        d = self.results / '20261224-canary-r1'
        d.mkdir()
        keep = '\n== keep\n'
        self.change('f3-more', keep, keep + 'canary-20261224-r1\n')
        text = '# Kept\n'
        (d / 'KEPT.md').write_text(text)
        h = sha(d / 'KEPT.md')
        head, end = '2026-12-24T10:00:00Z intent dataset\n', '2026-12-24T11:00:01Z undone\n'
        line = '2026-12-24T11:00:00Z closed-kept by-hand KEPT.md=%s\n'
        for name, md, l in (('another hash', text, line % ('0' * 64)), ('no KEPT.md', None, line % h), ('an empty KEPT.md', '', line % h),
                            ('cut', text, line[:-1] % h[:63] + '\n'), ('more behind it', text, line[:-1] % h + ' x\n'),
                            ('a right line, then a wrong one', text, line % h + line % ('1' * 64)), ('upper case', text, line % h.upper())):
            with self.subTest(name):
                (d / 'KEPT.md').unlink(missing_ok=True)
                if md is not None:
                    (d / 'KEPT.md').write_text(md)
                (d / 'journal').write_text(head + l + end)
                self.assertIn('B13', self.check().bad)
        (d / 'KEPT.md').write_text(text)
        (d / 'journal').write_text(head + line % h + end)
        self.passes()

    # --- finding 9 ---------------------------------------------------------------------

    def test_every_removal_names_only_the_run_s_own_paths(self):
        """What cleanup sends, line by line: each path is the run's directory, its keep directory or below; so refusing / and .. is enough."""
        f = self.t / 'bin/ssh'
        f.write_text(f.read_text().replace('if own:\n', "if own and own.group(1) == 'remove':\n    open(T + '/removals', 'a').write(text)\nif own:\n", 1))
        for key in [None] + [k + ' 1 cut' for k, _, _ in STAGED]:
            self.back('planned')
            self.act('prepare', '--apply', kill=key)
            self.ends_clean(key)
        lines = re.findall(r'(?m)^(?:only|unlink|rmdir) (\S+)', (self.t / 'removals').read_text())
        self.assertGreater(len(lines), 60)
        self.assertEqual([l for l in lines if not re.match(r'hfs-nfs7-(keep/)?%s(/|$)' % RUN, l)], [])

    # --- D5 ------------------------------------------------------------------------------

    D5 = (('state',), ('state',), ('texts',), ('dry-dataset',), ('dry-net',), ('check',), ('prepare',), ('cleanup',))

    def test_d5_sends_no_apply_and_leaves_everything(self):
        """All of D5 in its order: hosts, model, lock and journal are as before; no line for a host has --apply; no lock is taken."""
        f = self.t / 'bin/ssh'
        f.write_text(f.read_text().replace('data = sys.stdin.buffer.read()', "data = sys.stdin.buffer.read()\nopen(T + '/lines', 'a').write(host + '\\t' + cmd + '\\n')", 1))
        now, model, lock = self.hosts_now(), (self.t / 'fake/zfs.json').read_text(), self.lock.read_text()
        for args in self.D5:
            p = self.act(*args)
            self.assertIn(p.returncode, (0, 1 if args == ('state',) else 0, 3 if args[0] in ('prepare', 'cleanup') else 0), p.stdout + p.stderr)
            self.assertEqual(p.changing, [], args)
            self.assertTrue(all(s[1] == 'free' for s in p.steps), args)
        self.assertEqual((self.hosts_now(), (self.t / 'fake/zfs.json').read_text(), self.lock.read_text(), self.journal()), (now, model, lock, []))
        self.assertFalse((self.t / 'fake/changes').exists())  # the model counts every changing zfs command
        lines = (self.t / 'lines').read_text().splitlines()
        self.assertGreater(len(lines), 30)
        self.assertEqual([l for l in lines if '--apply' in l or not re.fullmatch(
            r"f3\t(doas -n /bin/sh -s( -- (create|verify|dry-run|status)( [a-z0-9 -]+)?)?)|\S*rocky\S*\tbash -s( -- (status|lan-check|pin-check|left|prep-net)( [a-z0-9 -]+)?)?", l)], [])

    def test_d5_with_the_values_and_zrepl_of_today(self):
        """The values of B4 to B6 are not set and a job covers zroot: check ends with STOP for B4, B5, B6 and B11 and no other,
        prepare's dry run with status 1; state, texts, dry-net and cleanup's dry run are as good as with them."""
        self.back('planned')
        for f in ('plan.json', 'plan.sha256'):
            (self.e / f).unlink()
        shutil.rmtree(self.e / 'reviewed')
        self.values(HOMELABFS_COMMIT=None, HOMELABFS_SHA256=None, FULL_SUITE_COMMAND=None, SMOKE_GATE=None)
        self.plan()
        z = self.t / 'f3root/usr/local/etc/zrepl'
        z.mkdir(parents=True)
        (z / 'zrepl.yml').write_text('jobs:\n- name: s\n  type: snap\n  filesystems:\n    "zroot<": true\n')
        self.assertEqual(self.check().bad, {'B4', 'B5', 'B6', 'B11'})
        for args, rc, last in ((('prepare',), 1, 'RESULT DRY RUN prepare'), (('cleanup',), 3, 'RESULT DRY RUN cleanup'), (('state',), 0, 'RESULT FIRST state'),
                               (('texts',), 0, 'RESULT READ texts'), (('dry-net',), 0, 'RESULT PASS dry-net'), (('dry-dataset',), 1, 'RESULT STOP dry-dataset')):
            p = self.act(*args)
            self.assertEqual((p.returncode, p.last[:len(last)]), (rc, last), p.stdout + p.stderr)
        self.assertEqual(self.journal(), [])

    def recorded(self, wrap):
        """Runs D5; each text as sent also runs for real, unchanged, on recorders of every changing command, through WRAP."""
        rec = self.t / 'rec'
        rec.mkdir()
        for name in r1.CHANGERS + ['unlink', 'jls', 'fstat', 'daemon', 'nc', 'ping', 'socat', 'logger', 'shutdown', 'reboot', 'kldunload', 'sysrc', 'crontab', 'at']:
            (rec / name).write_text(r1.RECORD)
            (rec / name).chmod(0o755)
        (rec / 'doas').write_text('#!/bin/sh\nshift\nexec "$@"\n')
        (rec / 'doas').chmod(0o755)
        f = self.t / 'bin/ssh'
        f.write_text(f.read_text().replace('data = sys.stdin.buffer.read()', (
            "data = sys.stdin.buffer.read()\n"
            "n = len([x for x in os.listdir(T + '/rec-out')])\n"
            "q = subprocess.run([a.replace('NUMBER', str(n)) for a in %r] + [%r if host == 'f3' else 'bash', '-c', cmd], input=data, capture_output=True,\n"
            "                   env={'PATH': T + '/rec:/usr/bin:/bin:/usr/sbin:/sbin', 'T': T, 'HOME': T})\n"
            "open(T + '/rec-out/%%d-%%s' %% (n, host), 'wb').write(cmd.encode() + b'\\n' + q.stdout + q.stderr)") % (wrap, shutil.which('tcsh') or 'sh'), 1))
        (self.t / 'rec-out').mkdir()
        for args in self.D5:
            self.act(*args)

    def test_d5_as_sent_on_recorders(self):
        self.recorded([])
        ran = (self.t / 'ran').read_text().splitlines()
        for must in ('vm list', 'zfs list -H -o name,guid -t filesystem,volume', 'sockstat -46l', 'pfctl -sr', 'jls name', 'nmcli -t -f NAME,UUID,TYPE,FILENAME connection show',
                     'systemctl list-unit-files --no-legend --no-pager', 'kldstat -q -m if_epair'):
            self.assertIn(must, ran + ['kldstat -q -m if_epair'])
        reads = re.compile(r1.READS_ONLY.pattern + (
            r'|^(zfs (list|get) .*|zpool list .*|sockstat -46l|pfctl -sr|jls( -j \S+)? (jid|name|path)|ifconfig( -j \S+)? \S+( -l)?|ifconfig -g epair|ifconfig -a'
            r'|systemctl list-unit-files --no-legend --no-pager|nft (-a list chains|-c -f -|list table inet hfsnfs7)|ip .*show.*)$'))
        self.assertEqual(sorted({r for r in ran if not reads.match(r)}), [])

    @unittest.skipUnless(shutil.which('strace'), 'no strace')
    def test_d5_as_sent_writes_no_file(self):
        """The same under strace: no file is written, made, renamed or removed, but in the mktemp -d of nfs7-rocky.sh."""
        (self.t / 'trace').mkdir()
        self.recorded(['strace', '-f', '-qq', '-s', '300', '-e', 'signal=none', '-o', str(self.t / 'trace/NUMBER'), '-e', 'trace=' + WRITES])
        bad, seen = set(), 0
        for f in (self.t / 'trace').iterdir():
            for l in f.read_text(errors='replace').splitlines():
                seen += 1
                if re.search(r'\bopen(at)?\(', l) and not re.search(r'O_WRONLY|O_RDWR|O_CREAT|O_TRUNC', l) or OWN_TMP.search(l) or '"%s/ran"' % self.t in l:
                    continue
                if re.search(r'"[^"]*/\.(tcsh|csh|history|cshdirs)', l) or 'resumed>' in l:
                    continue
                bad.add(l)
        self.assertRegex(''.join(f.read_text(errors='replace') for f in (self.t / 'trace').iterdir()), r'mkdir(at)?\([^\n]*/tmp\.\w+"')  # what is made is seen
        self.assertGreater(seen, 1000)
        self.assertEqual(sorted(bad)[:20], [])


class Asked(Rig):
    def test_a_create_that_was_refused_room_after_it_was_cut(self):
        """create noted its intent and was killed before it made anything. The pool is fuller now: create once more
        refuses, at every cleanup, although there is nothing to take back. (At 29760521 this cleanup passed.)"""
        self.tool_cut(1, 'before')
        self.act('prepare', '--apply')
        self.assertTrue(self.was_cut())
        self.assertEqual(self.hosts_now()[0], ['zroot'])
        self.small()
        self.ends_clean('nothing was made')

    def test_a_dataset_that_create_may_not_confirm(self):
        """The dataset was made and noted, "result create" was not: the tool's own verify fails for the room (or a
        job's pattern), so create ends with 1 and destroy, which asks for neither, is never called."""
        self.act('prepare', '--apply', kill='ds-create 1 after')
        self.journal_of_create('result create')
        self.small()
        self.ends_clean('destroy takes it')

    def test_create_once_more_leaves_what_was_not_there(self):
        """Nothing was made before the cut. cleanup's create makes the parent, the dataset's own zfs create fails: the
        parent, which was not there when cleanup began, now stays, at every cleanup."""
        self.tool_cut(1, 'before')
        self.act('prepare', '--apply')
        self.assertTrue(self.was_cut())
        self.assertEqual(self.hosts_now()[0], ['zroot'])
        z = self.t / 'modelbin/zfs'
        z.rename(self.t / 'modelbin/zfs-model')
        z.write_text('#!/bin/sh\ncase "$*" in create*/%s) echo "cannot create: out of space" >&2; exit 1 ;; esac\nexec "$0-model" "$@"\n' % RUN)
        z.chmod(0o755)
        model = self.t / 'modelbin/zfs-model'
        model.write_text(model.read_text().replace("os.path.basename(argv[0])", "os.path.basename(argv[0]).replace('-model', '')").replace(
            "os.path.basename(sys.argv[0])", "os.path.basename(sys.argv[0]).replace('-model', '')"))
        p = self.cleanup()
        self.assertEqual(self.hosts_now()[0], ['zroot'], p.stdout)
        self.assertEqual(p.returncode, 0, p.stdout)

    def test_a_destroy_that_was_cut_before_its_rmdir(self):
        """The tool is killed after zfs destroy. Called again it says "is absent", removes the directory and ends well, with
        "+ rmdir" as its last line: cleanup takes that for an answer without its end (90) and stops once for nothing."""
        self.prepared()
        self.tool_cut(1, 'after')
        self.assertNotEqual(self.cleanup().returncode, 0)
        self.assertTrue(self.was_cut())
        self.ends_clean('')

    def test_a_running_daemon_is_no_call_of_the_run(self):
        """The new look for the run's directory in ps (D3) matches the daemon itself, as nfs7-serve.sh starts it: cleanup
        never comes to its own stop. Leaving out only the dead-man (D7) is then without effect."""
        self.prepared()
        (self.t / 'f3root' / RUNDIR / 'canary/life-1').mkdir()
        d = '/var/tmp/hfs-nfs7-' + RUN
        text = (HERE / 'nfs7-serve.sh').read_text()
        self.assertIn('jexec "$4" "$2" nfs-serve --config "$3" --disposable-validation', text)
        self.assertIn('JRUN=/var/tmp/hfs-nfs7-$RUN\n', text)
        (self.t / 'hoststate/f3/ps').write_text(
            '  900 /bin/sh %s/bin/nfs7-serve.sh deadman --run %s --name canary --apply\n' % (d, RUN) +
            '  910 %s/bin/homelabfs nfs-serve --config %s/canary/config.json --disposable-validation\n' % (d, d))
        p = self.cleanup()
        self.assertIn('stop', p.changing, p.stdout)

    def test_an_epair_of_a_later_run(self):
        """nfs7-jail.sh itself: a later run's apply was cut before its jail was made. No jail is up, so no path is compared,
        and the rollback of an older run, whose journal ends with its own rollback, destroys the later run's epair."""
        j = Jail()
        self.addCleanup(j.doCleanups)
        j.setUp()
        j.as_run(OTHER, 'apply', '--apply')
        j.as_run(OTHER, 'rollback', '--pin-clear', '--apply')
        (j.r.fake / 'cut').write_text('5\n')
        j.as_run(RUN, 'apply', '--apply')
        self.assertEqual(j.world()[:2], ([], ['hfsnfs7h', 'hfsnfs7j']))
        j.as_run(OTHER, 'rollback', '--pin-clear', '--apply')
        self.assertEqual(j.world()[1], ['hfsnfs7h', 'hfsnfs7j'])

    def test_a_state_that_was_cut_is_no_earlier_answer(self):
        """state compares with the newest folder, also with one whose host was not read: a difference that is none."""
        self.act('state')
        (self.t / 'hoststate/f3/ps').write_text('')
        f = self.t / 'hoststate/rocky/nft'
        f.write_text('FAILED nft\n')
        self.assertIn('RESULT STOP state', self.act('state').last)
        f.write_text(cs.STATE['rocky']['nft'])
        p = self.act('state')
        self.assertIn('RESULT SAME state', p.last, p.stdout)


def load_tests(loader, _tests, _pattern):
    suite = unittest.TestSuite()
    for c in (Holds, Asked):
        suite.addTests(c(n) for n in sorted(vars(c)) if n.startswith('test'))
    return suite


def setUpModule():
    cs.setUpModule()
