"""Two runs in the results folder (task 7b5, review round 4, U1 and V1 to V5).

A run that left Rocky down must stay visible, whatever run the operator names
next. Same fakes as test_fence_window.py; the runs' folders are siblings in $T.
"""
import re
import shutil
import subprocess
import unittest

import test_fence_dry_run as dr
import test_fence_endings as fe
import test_fence_window as fw

OLD, NEW = 'fence-20261224-r7', 'fence-20261224-r8'
OWES = re.compile(r'(?m)^OWES FINISH (\S+) \(.*?\): (cd .*)$')


class TwoRuns(dr.Round3):
    def other(self, run, name, *args):
        return subprocess.run([str(fw.WINDOW), *args, '--run', run, '--evidence', str(self.t / name)], env=self.env,
                              text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)

    def plan(self, run, name, state=''):
        self.ok(self.other(run, name, 'plan', '--bin', str(self.t / 'hfs-fence')))
        if state:
            fw.write(self.t / name / 'state', state)

    def bash(self, text, cwd='/'):
        return subprocess.run(['bash', '-c', text], cwd=cwd, env=self.env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=120)

    def look(self, rc=1):
        """5.1's first block, on this test's folder: {run: command}."""
        block = dr.look_first().strip()
        self.assertEqual(block, 'tools/lab/fence-window.sh owed')
        return dict(OWES.findall(self.ok(self.bash('%s --evidence %s' % (block, self.t / 'e'), fw.REPO), rc)))

    def two(self):
        """The reviewer's state: r1 died with Rocky down, r7 was cancelled and finished."""
        self.owed()
        self.plan(OLD, 'old', '1 window started\n2 window failed\n3 finish passed\n')


class Slip(TwoRuns):  # U1
    def slip(self, r, rc=2):
        out = self.ok(r, rc)
        named = dict(OWES.findall(out))
        self.assertEqual(list(named), [fw.RUN], out)
        self.assertEqual(self.look(), named)
        self.assertNotIn('start rocky', self.calls())
        return named[fw.RUN]

    def test_a_finished_run(self):
        self.two()
        lock = self.read('.hfs-fence.lock')
        self.assertIn(fw.RUN, lock)
        command = self.slip(self.other(OLD, 'old', 'finish', '--apply'))
        self.assertEqual(self.read('.hfs-fence.lock'), lock)
        self.assertFalse((self.t / 'old/driver.log').exists())
        self.assertIn(' finish --run %s ' % fw.RUN, command)
        self.assertIn('--apply', command)
        self.assertIn(fe.HEALTHY, self.ok(self.bash(command)))  # copied as it is, from /
        self.assertEqual(self.look(0), {})

    def test_a_run_that_does_not_exist(self):
        self.two()
        self.slip(self.other('fence-20261225-r1', 'none', 'finish', '--apply'))

    def test_a_folder_name_instead_of_a_run(self):
        self.two()
        self.slip(self.other('20261224-fence-r1', 'e', 'finish', '--apply'))

    def test_facts_of_a_new_run(self):
        self.two()
        self.plan(NEW, 'new')
        self.slip(self.other(NEW, 'new', 'facts'), 1)

    def test_a_dry_finish_of_the_other_run(self):
        self.two()
        self.slip(self.other(OLD, 'old', 'finish'), 3)

    def test_finish_of_another_run_that_owes(self):
        self.two()
        fw.write(self.t / 'old/state', '1 window started\n')
        out = self.ok(self.other(OLD, 'old', 'finish', '--apply'), 1)
        self.assertIn('did not stop it', out)
        self.assertEqual([r for r, _ in OWES.findall(out)], [fw.RUN])
        self.assertEqual(sorted(self.look()), [fw.RUN, OLD])

    def test_no_new_window_while_a_run_owes(self):
        self.two()
        self.vm('start', 'rocky')
        before = self.calls()
        self.plan(NEW, 'new')
        self.slip_window(self.other(NEW, 'new', 'window'))
        now = int(self.ok(self.bash('date +%s')))
        fw.write(self.t / 'new/state', '%d facts passed\n%d install passed\n' % (now, now))
        self.slip_window(self.other(NEW, 'new', 'window', '--apply'))
        self.assertEqual(self.calls(), before)
        self.assertNotIn('window', self.read('new/state'))

    def slip_window(self, r):
        out = self.ok(r, 2)
        self.assertIn('no new window', out)
        self.assertEqual([r for r, _ in OWES.findall(out)], [fw.RUN])

    def test_another_checkout_named_by_the_lock(self):
        self.owed()
        away = self.t / 'away/docs/lab/results/20261224-fence-r1'
        away.parent.mkdir(parents=True)
        shutil.copytree(self.t / 'e', away)
        fw.write(self.t / 'e/state', '1 window started\n2 finish passed\n')
        fw.write(self.t / '.hfs-fence.lock', 'pid 1, %s window since x, log %s/driver.log\n' % (fw.RUN, away))
        want = {fw.RUN: 'cd ~/away && tools/lab/fence-window.sh finish --run %s --apply' % fw.RUN}
        self.assertEqual(self.look(), want)
        # Another run's step in this checkout takes the first line, not the debt.
        self.plan(NEW, 'new')
        self.ok(self.other(NEW, 'new', 'facts'), 1)
        self.assertIn(NEW, self.read('.hfs-fence.lock').splitlines()[0])
        self.assertEqual(self.look(), want)

    def test_a_living_driver_is_said(self):
        self.owed()
        self.assertNotIn('A DRIVER LIVES', self.bash('tools/lab/fence-window.sh owed --evidence %s' % (self.t / 'e'), fw.REPO).stdout)
        self.fault('start-rocky', 'hang')
        self.env['HFS_FENCE_VMS_CALL'] = '15'
        p = self.bg('finish', '--apply')
        self.until(lambda: "'start-rocky'" in self.read('ssh'), p)
        out = self.ok(self.bash('tools/lab/fence-window.sh owed --evidence %s' % (self.t / 'e'), fw.REPO), 1)
        self.assertIn('A DRIVER LIVES', out)
        self.assertIn('tail -F ~/e/driver.log\n', out)

    def test_no_run_is_not_all_well(self):
        # In a checkout of its own: this one has committed runs in docs/lab/results.
        there = self.t / 'checkout'
        shutil.copytree(fw.REPO / 'tools/lab', there / 'tools/lab', ignore=shutil.ignore_patterns('test_*', '__pycache__'))
        subprocess.run(['git', 'init', '-q', there], check=True, env=self.env)
        self.assertIn('NO RUN', self.ok(self.bash('tools/lab/fence-window.sh owed --evidence %s' % (self.t / 'root/x'), there), 1))


class Unread(TwoRuns):  # U1: a state that cannot be read counts as owing
    def one(self, spoil, owes=True):
        self.two()
        old = self.t / 'old'
        (old / 'state').unlink()
        spoil(old)
        self.assertEqual(OLD in self.look(), owes)

    def test_a_directory(self): self.one(lambda d: (d / 'state').mkdir())
    def test_a_dangling_link(self): self.one(lambda d: (d / 'state').symlink_to('nothing'))
    def test_empty(self): self.one(lambda d: (d / 'state').write_text(''))
    def test_garbage(self): self.one(lambda d: (d / 'state').write_bytes(b'1 facts passed\n\0\0\0\0'))
    def test_gone_beside_a_journal(self): self.one(lambda d: (d / 'journal').write_text('x intent rocky-stopped\n'))
    def test_only_planned_owes_nothing(self): self.one(lambda d: (d / 'state').write_text('1 plan passed\n'), owes=False)

    def test_finish_works_without_the_state(self):
        self.owed()
        (self.t / 'e/state').unlink()
        self.assertEqual(list(self.look()), [fw.RUN])
        for action in ('facts', 'install', 'uninstall', 'window'):
            self.ok(self.drive(action, '--apply'), 2)
        self.assertIn(fe.HEALTHY, self.ok(self.drive('finish', '--apply')))
        self.assertEqual(self.look(0), {})

    def test_finish_ends_the_debt_of_a_torn_state(self):
        self.owed()
        (self.t / 'e/state').write_bytes(b'1 facts passed\n\0\0\0\0')
        self.assertEqual(list(self.look()), [fw.RUN])
        self.assertIn(fe.HEALTHY, self.ok(self.drive('finish', '--apply')))
        self.assertEqual(self.look(0), {})


class CloseByHand(TwoRuns):
    """A debt that no finish can end any more, here by Rocky's new kernel."""
    WHY = 'Rocky got kernel 6.0, checked by hand'

    def close(self, *args, why=WHY):
        return self.drive('finish', '--close-by-hand', why, *args)

    def stuck(self):
        self.owed()
        self.vm('start', 'rocky')
        fw.write(self.t / 'rocky-look', fw.LOOK.replace('5.14.0-741', '6.0.0-1'))
        self.assertIn('another kernel', self.ok(self.drive('finish', '--apply'), 1))
        self.before = (self.calls(), self.pid('rocky'), self.keys.read_bytes())

    def untouched(self):
        self.assertEqual(self.before, (self.calls(), self.pid('rocky'), self.keys.read_bytes()))

    def refused(self, want, *args, **kw):
        self.before = (self.calls(), self.pid('rocky'), self.keys.read_bytes())
        out = self.ok(self.close('--apply', *args, **kw), 2)
        self.assertIn(want, out)
        self.untouched()
        self.assertNotIn('closed', self.read('e/state'))

    def test_it_ends_the_debt_and_says_why(self):
        self.stuck()
        out = self.ok(self.close(), 3)
        self.assertEqual(out.splitlines()[-1], 'RESULT DRY RUN close-by-hand: nothing was done')
        self.assertEqual(list(self.look()), [fw.RUN])
        out = self.ok(self.close('--apply'))
        self.assertEqual(out.splitlines()[-1], 'RESULT PASS close-by-hand')
        self.assertNotIn('RESULT PASS finish', out)
        self.untouched()
        self.assertRegex(self.read('e/state'), r'(?m)^\d+ finish closed by hand: %s$' % self.WHY)
        self.assertNotIn('finish passed', self.read('e/state'))
        out = self.ok(self.bash('tools/lab/fence-window.sh owed --evidence %s' % (self.t / 'e'), fw.REPO))
        self.assertRegex(out, r'(?m)^CLOSED BY HAND %s \d{4}-\S+Z: %s$' % (fw.RUN, self.WHY))
        self.assertRegex(out, r'none of the \d+ runs')  # any number: the real evidence in docs/lab/results counts too
        # Nothing is owed: finish and a second close refuse, a new window is not barred.
        self.assertIn('closed by hand', self.ok(self.drive('finish', '--apply'), 2))
        self.assertIn('closed by hand', self.ok(self.close('--apply'), 2))
        self.plan(NEW, 'new')
        self.assertNotIn('no new window', self.other(NEW, 'new', 'window').stdout)
        self.ok(self.drive('uninstall', '--reviewed', '--apply'))
        self.assertNotIn('restrict', self.keys.read_text())

    def test_a_torn_state_can_be_closed(self):
        self.stuck()
        (self.t / 'e/state').write_bytes(b'1 facts passed\n\0\0')
        self.ok(self.close('--apply'))
        self.assertEqual(self.look(0), {})

    def test_refused_while_rocky_is_down(self):
        self.owed()
        self.refused('Rocky does not run')

    def test_refused_while_rocky_is_stopping(self):
        self.owed(down=False)
        fw.write(self.t / 'rocky-stopping', '1')
        self.refused('Rocky does not run')

    def test_refused_while_a_cut_stop_call_is_left(self):
        self.owed(down=False)
        fw.write(self.t / 'extra-ps', "88 /bin/sh -s -- 'stop-rocky'")
        self.refused('a call that starts or stops')

    def test_refused_without_an_answer(self):
        self.owed(down=False)
        self.fault('snapshot', 'fail', 9)
        self.refused('Rocky does not run')

    def test_refused_while_a_guest_runs(self):
        self.owed(down=False)
        self.vm('start', 'hfs-test0')
        self.refused('a guest is not proven down')
        self.assertTrue(self.pid('hfs-test0'))

    def test_refused_without_a_debt_or_a_reason(self):
        self.to_window()
        self.refused('no window')
        with open(self.t / 'e/state', 'a') as f:
            f.write('1 window started\n')
        for why in ('', '  ', '--apply', 'two\nlines'):
            self.refused('needs a reason', why=why)
        self.assertEqual(self.ok(self.drive('window', '--close-by-hand', 'x', '--apply'), 2).count('REFUSED'), 0)

    def test_the_sheet_names_it(self):
        part = dr.SHEET.read_text().split('### 5.1 ')[1].split('### 5.2 ')[0]
        self.assertIn("--close-by-hand 'REASON' --apply", part)
        self.assertIn('another kernel', part)
        self.assertRegex(part, r'no\s+names,\s+addresses\s+or\s+keys')


class Public(TwoRuns):
    """The evidence is committed to a public repository: it names neither the
    local user nor the workstation, whatever step wrote it."""
    def setUp(self):
        super().setUp()
        self.home = self.t / 'ws-user'
        self.home.mkdir()
        self.env.update(HOME=str(self.home), USER='ws-user', LOGNAME='ws-user', HOSTNAME='ws-name')
        for tool, real in (('uname', 'ws-name'), ('hostname', 'ws-name'), ('id', 'ws-user'), ('whoami', 'ws-user')):
            fw.write(self.t / 'bin' / tool, '#!/bin/sh\necho %s\n' % real)

    def clean(self, name):
        files = [p for p in (self.t / name).rglob('*') if p.is_file()]
        self.assertTrue(files)
        named = ['%s: %s' % (p.relative_to(self.t), line) for p in files
                 for line in p.read_text(errors='replace').splitlines() if re.search('ws-user|ws-name', line)]
        self.assertEqual(named, [])

    def step(self, rc, *args, run=fw.RUN, name='ws-user/e'):
        return self.ok(self.other(run, name, *args), rc)

    def test_a_whole_run(self):
        self.step(0, 'plan', '--bin', str(self.t / 'hfs-fence'))
        self.assertIn('  ~/hfs-%s/hfs-fence\n' % fw.RUN, self.read('ws-user/e/plan.sha256sums'))
        self.step(0, 'facts')
        self.step(3, 'install')
        self.step(0, 'install', '--apply')
        self.step(3, 'window')
        self.assertIn('RESULT PASS window', self.step(0, 'window', '--apply'))
        self.step(3, 'uninstall')
        self.step(0, 'uninstall', '--apply')
        self.clean('ws-user/e')
        self.assertIn('"identity_file": "key"', self.read('ws-user/e/clean-stop/config.json'))
        # A changed private file is still seen.
        fw.write(self.home / ('hfs-' + fw.RUN) / 'hfs-fence', 'x')
        self.assertIn('differs from the reviewed fill', self.step(2, 'facts'))

    def test_a_login_a_debt_and_a_close(self):
        self.plan(OLD, 'ws-user/old', '1 window started\n')
        self.plan(NEW, 'ws-user/new')
        fw.write(self.t / 'who', 'root pts/0 2026-12-24 10:00 (ws-name.lan)\n')
        out = self.step(1, 'facts', run=NEW, name='ws-user/new')
        self.assertIn('someone is logged in on Rocky (who)', out)
        self.assertIn(' --evidence ~/old ', dict(OWES.findall(out))[OLD])
        self.clean('ws-user/new')
        (self.t / 'who').unlink()
        self.step(0, 'finish', '--close-by-hand', 'new kernel', '--apply', run=OLD, name='ws-user/old')
        self.clean('ws-user/old')


class Small(TwoRuns):
    def test_the_dry_run_prints_the_age(self):  # V1
        self.to_window()
        self.assertRegex(self.dry('window'), r"(?m)^PASS the look at f3's processes is \d+ s old .*limit 60")
        self.env['HFS_FENCE_CHECK_AGE'] = '2'
        self.head('case "$*" in *" who") sleep 4 ;; esac\n')
        self.assertRegex(self.dry('window', failed=True), r"(?m)^FAIL the look at f3's processes is [4-9] s old .*limit 2")

    def test_no_guest_without_its_record(self):  # V2
        self.to_window()
        fw.write(self.t / 'bin/sync', '#!/bin/sh\n! tail -n 1 "$1" | grep -q "intent guest-started" || exit 1\nexec /usr/bin/sync "$@"\n')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertEqual(self.calls(), ['stop rocky', 'start rocky'], out)
        self.assertIn(fe.HEALTHY, out)

    def test_no_stop_without_the_mark_of_the_window(self):  # V2: the write fails, not its sync
        self.to_window()
        # df is the last thing before the mark: from then on the file takes nothing.
        fw.write(self.t / 'bin/df', '#!/bin/sh\nmv "$T/e/state" "$T/e/kept"\nln -s /dev/full "$T/e/state"\nexec /usr/bin/df "$@"\n')
        fw.write(self.t / 'bin/sync', '#!/bin/sh\nexit 0\n')
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertEqual(self.calls(), [], out)
        self.assertIn('the start of the window could not be written', out)
        self.assertNotIn('restrict', self.keys.read_text())

    def test_a_changed_checkout_gets_the_exact_command(self):  # V4
        self.owed()
        plan = self.read('e/plan.sha256sums').splitlines()
        for i in (0, 4):
            plan[i] = '0' * 64 + plan[i][64:]
        fw.write(self.t / 'e/plan.sha256sums', '\n'.join(plan) + '\n')
        out = self.ok(self.drive('finish', '--apply'), 2)
        self.assertIn('git checkout %s -- tools/lab/fence-window.sh tools/lab/vms.sh\n' % self.read('e/commit').strip(), out)
        self.assertNotRegex(dr.SHEET.read_text(), r'git checkout COMMIT(?! --)')

    def test_a_stop_that_was_not_asked_for_is_not_waited_for(self):  # V5
        self.short()
        self.fault_sync()
        self.env['HFS_FENCE_SETTLE'] = '20'
        out = self.ok(self.drive('window', '--apply'), 1)
        self.assertIn('Rocky was not asked to stop', out)
        self.assertNotIn('Rocky was asked to stop', out)
        self.assertIn(fe.HEALTHY, out)

    def fault_sync(self):
        fw.write(self.t / 'bin/sync', '#!/bin/sh\ncase "$1" in *e/journal) exit 1 ;; esac\nexec /usr/bin/sync "$@"\n')


if __name__ == '__main__':
    unittest.main()
