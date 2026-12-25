"""The second look at the canary's planned failures (wk5-cures at 29818bdd): REVIEW-wk5.md, part 2. No host.

Most of it attacks the text that vms.sh sends to f3, which now protects r2, a production VM there. A test of a finding
asserts what is WANTED and is marked open_finding (expectedFailure) while the finding is open; HFS_SHOW=1 shows why it fails.

    python3 -B -m unittest discover -s tools/lab -p 'test_wk5_review_2.py' -v
"""
import json
import re
import subprocess
import time
import unittest

import test_canary_failsteps as fs
import test_vms_sh as tv
import test_wk5_review_1 as w1
from test_canary_review_seam import open_finding
from test_canary_steps import HERE, RUN

STARTS = ('start-rocky', 'start-guest0', 'start-lab')
R2 = 'r2 default uefi 4 12G - Yes [1] '
# vm(8) whose list changes: the N-th call of `list` prints vm-list.N if it is there, vm-list.N-fails: it fails with no line.
# A changing call is noted, and vm-list.after replaces the inventory then.
VM = r'''case "$1" in
    list) n=$(($(cat "$FAKE/n" 2>/dev/null || echo 0) + 1)); echo "$n" >"$FAKE/n"
        test ! -e "$FAKE/vm-list.$n-fails" || exit 1
        test ! -e "$FAKE/vm-list.$n" || cp "$FAKE/vm-list.$n" "$FAKE/vm-list"
        cat "$FAKE/vm-list" ;;
    *) echo "vm $*" >>"$FAKE/calls"; test ! -e "$FAKE/vm-list.after" || cp "$FAKE/vm-list.after" "$FAKE/vm-list" ;;
esac'''


def setUpModule():
    w1.setUpModule()


class F3(tv.HostRig):
    """The shipped text for f3 under each sh there is, on played commands."""

    def setUp(self):
        super().setUp()
        (self.tmp / 'bin/vm').write_text('#!/bin/sh\n' + VM + '\n')
        self.whole = (self.tmp / 'vm-list').read_text()

    def run_each(self, action):
        """(shell, exit status, the changing calls, stderr) of a fresh run under each shell."""
        first = (self.tmp / 'vm-list').read_text()
        for shell in tv.posix_shells():
            (self.tmp / 'vm-list').write_text(first)
            for name in ('n', 'calls'):
                (self.tmp / name).unlink(missing_ok=True)
            p = subprocess.run(shell + ['-s', '--', action], input=self.script, text=True, capture_output=True, timeout=60,
                               env={'PATH': self.path, 'FAKE': str(self.tmp), 'LC_ALL': 'C'})
            calls = (self.tmp / 'calls').read_text().splitlines() if (self.tmp / 'calls').exists() else []
            yield shell[0], p.returncode, [c for c in calls if c.startswith(('vm ', 'guard '))], p.stderr

    def nothing_starts(self, action):
        for shell, rc, calls, err in self.run_each(action):
            self.assertEqual((calls, rc != 0), ([], True), '%s under %s: %s' % (action, shell, err))

    def test_control_everything_starts_alone(self):
        for action, calls in (('start-rocky', ['vm start rocky']), ('start-guest0', ['vm start hfs-test0']), ('start-lab', ['vm start hfs-test%d' % i for i in range(3)])):
            for shell, rc, got, err in self.run_each(action):
                self.assertEqual((rc, got), (0, calls), err)

    def test_every_word_that_is_not_stopped(self):
        """Every state, an unknown word, a row that is cut short at any place, two hosts, a name like ours: nothing starts."""
        words = ['Running (77)', 'Bootloader (77)', 'Locked (f3)', 'Locked (f2)', 'Locked (Stopped)', 'Suspended', 'stopped', 'STOPPED', 'Stopped?', 'Stoppe', '', '-', 'Stopped (77)',
                 'Running (Stopped )']
        rows = [R2 + w for w in words] + [R2.rstrip()[:n] for n in range(2, len(R2.rstrip()), 3)]
        rows += ['%s other uefi 4 12G - No Running (77)' % n for n in ('Rocky', 'rocky2', 'rocky.old', 'my-rocky', 'hfs-test', 'hfs-test3', 'hfs-test00', 'hfs-test0.old', 'freebsd2', 'NAME', '-', '*', '%s', '\\n')]
        for row in rows:
            (self.tmp / 'vm-list').write_text(self.whole + row + '\n')
            for action in STARTS:
                with self.subTest(row=row, action=action):
                    self.nothing_starts(action)

    def test_two_rows_of_rocky(self):
        (self.tmp / 'vm-list').write_text(self.whole + 'rocky other uefi 4 12G - No Running (77)\n')
        self.nothing_starts('start-rocky')

    def fails_at_each(self, action):
        """Each reading of vm list in turn fails: the readings that ACTION did not mind."""
        bad = set()
        for n in range(1, 13):
            f = self.tmp / ('vm-list.%d-fails' % n)
            f.touch()
            for shell, rc, calls, err in self.run_each(action):
                if calls and int((self.tmp / 'n').read_text()) > n:
                    bad.add(n)
            f.unlink()
        return bad

    def test_an_inventory_that_fails_at_any_call(self):
        self.assertEqual(self.fails_at_each('start-rocky'), set())

    @open_finding
    def test_start_guest0_when_its_look_for_others_fails(self):
        """X4: as start-lab below."""
        self.assertEqual(self.fails_at_each('start-guest0'), set())

    @open_finding
    def test_start_lab_when_its_look_for_others_fails(self):
        """X4: `vm list | awk ... || ...`: a vm list that fails at that call prints no row, awk ends with 0, and that is taken for `no other VM`."""
        (self.tmp / 'vm-list').write_text(self.whole + R2 + 'Running (77)\n')
        (self.tmp / 'vm-list.3-fails').touch()
        self.nothing_starts('start-lab')

    def test_r2_starts_between_the_first_look_and_the_last(self):
        """start-rocky looks once more after the memory: a start that vm list shows by then is seen."""
        late = self.whole + R2 + 'Locked (f3)\n'
        (self.tmp / 'vm-list').write_text(self.whole + R2 + 'Stopped\n')
        seen = 0
        for shell, rc, calls, err in self.run_each('start-rocky'):
            self.assertEqual(calls, ['vm start rocky'])
            seen = int((self.tmp / 'n').read_text()) - 1  # the last list is the one it prints at its end
        for n in range(1, seen + 1):
            (self.tmp / ('vm-list.%d' % n)).write_text(late)
            self.nothing_starts('start-rocky')
            (self.tmp / ('vm-list.%d' % n)).unlink()

    @open_finding
    def test_a_vm_that_is_starting_reads_as_stopped(self):
        """X1: after `vm start` vm list says Stopped until the loader runs (docs/spec/Fence-store.md, step 3); only the process shows it."""
        (self.tmp / 'vm-list').write_text(self.whole + R2 + 'Stopped\n')
        self.processes('    1 /sbin/init', ' 4711 /bin/sh /usr/local/sbin/vm _run r2')
        for action in STARTS:
            with self.subTest(action):
                self.nothing_starts(action)

    @open_finding
    def test_a_vm_that_starts_by_itself_is_stopped_for_now(self):
        """X1: f3 has just booted, or r2's owner has stopped it for a moment: Stopped, all memory free, AUTO Yes. Rocky takes the 12 GiB, then r2 starts."""
        (self.tmp / 'vm-list').write_text(self.whole + R2 + 'Stopped\n')
        self.nothing_starts('start-rocky')

    @open_finding
    def test_a_vm_that_the_inventory_does_not_have(self):
        """X2: a bhyve without a row (another datastore, started by hand, its configuration moved): the kernel's context shows it."""
        self.context('r2')
        self.processes('    1 /sbin/init', ' 4711 bhyve: r2 (bhyve)')
        for action in ('start-rocky', 'start-lab'):
            with self.subTest(action):
                self.nothing_starts(action)

    def test_start_guest0_asks_for_the_contexts(self):
        self.context('r2')
        self.nothing_starts('start-guest0')

    @open_finding
    def test_a_list_without_its_header(self):
        """X4: the first line is skipped unread. Without the header it is a VM."""
        (self.tmp / 'vm-list').write_text(R2 + 'Running (77)\n' + self.whole.split('\n', 1)[1])
        for action in STARTS:
            with self.subTest(action):
                self.nothing_starts(action)

    @open_finding
    def test_r2_starts_after_the_first_lab_guest(self):
        """X4: start-lab looks once, then starts three guests."""
        (self.tmp / 'vm-list').write_text(self.whole + R2 + 'Stopped\n')
        (self.tmp / 'vm-list.after').write_text(self.whole.replace('hfs-test0 default uefi 2 2G - No Stopped', 'hfs-test0 default uefi 2 2G - No Running (5)') + R2 + 'Running (77)\n')
        for shell, rc, calls, err in self.run_each('start-lab'):
            self.assertEqual(calls, ['vm start hfs-test0'], shell)

    @open_finding
    def test_a_locked_rocky_is_not_passed_over_in_silence(self):
        """X5: f3 crashed with Rocky up: `Locked (f3)`. Nothing is started, nothing is said, and the exit status is 0."""
        (self.tmp / 'vm-list').write_text(self.whole.replace('rocky default uefi 2 2G - No Stopped', 'rocky default uefi 2 2G - No Locked (f3)'))
        self.nothing_starts('start-rocky')

    def test_no_action_names_a_vm_that_is_not_the_labs(self):
        """Beside r2, running or stopped, whatever the action does: no changing call names anything but Rocky and the lab's guests."""
        for state in ('Running (77)', 'Stopped'):
            for ours in ('Stopped', 'Running (5)'):
                (self.tmp / 'vm-list').write_text(self.whole.replace(' Stopped', ' ' + ours) + R2 + state + '\n')
                for action in STARTS + ('stop-rocky', 'stop-lab'):
                    for shell, rc, calls, err in self.run_each(action):
                        for c in calls:
                            self.assertRegex(c, r'^vm (start|stop) (rocky|hfs-test[012])$')

    def test_the_memory_at_its_edges(self):
        """Whatever sysctl says that is no number, too little by one page, an ARC under its floor: no start."""
        for name, texts in (('free', ('', 'x', '-1', '3407871', '1e9', '3500000 3500000')), ('arc', ('', '-5', 'x'))):
            for text in texts:
                (self.tmp / name).write_text(text + '\n')
                with self.subTest(name, text=text):
                    self.nothing_starts('start-rocky')
                (self.tmp / name).unlink()

    def test_half_a_text_does_nothing(self):
        """ssh dies in the middle of the text: whatever part of it came, no VM is touched."""
        lines = self.script.splitlines(True)
        end = max(i for i, l in enumerate(lines) if l == 'esac\n')
        whole = self.script
        for n in range(5, end + 1, 7):
            self.script = ''.join(lines[:n])
            for action in ('start-rocky', 'start-lab'):
                for shell, rc, calls, err in self.run_each(action):
                    self.assertEqual(calls, [], (n, shell))
        self.script = whole


class Everywhere(unittest.TestCase):
    """The places in tools/lab that start, stop or cut a VM on f3."""
    CALL = re.compile(r'(?:^|[;&|(]|\bthen|\bdo|\bcmd|\btimeout \d+|\) )\s*(?:doas (?:-n )?)?vm (?:start|stop|poweroff|restart|reset|destroy|startall|stopall)\b[^;|&)]*')

    def test_all_of_them(self):
        found = {}
        for f in sorted(HERE.rglob('*.sh')) + sorted(p for p in HERE.rglob('*.py') if not p.name.startswith('test_') and p.name != 'nfs7_fixtures.py'):
            for l in f.read_text().splitlines():
                l = re.sub(r"(echo|say) '\+ .*", '', l)  # what a dry run says
                if not l.lstrip().startswith(('#', 'say ', 'echo ', "'", '"')):
                    for m in self.CALL.finditer(l):
                        found.setdefault(f.name, []).append(re.search(r'vm (start|stop|poweroff).*', m[0])[0].strip())
        self.assertEqual({k: sorted(v) for k, v in found.items()}, {
            'guest-vm-host.sh': ['vm start "$1"', 'vm stop "$(name_of "$1"'], 'power-cut-host.sh': ['vm poweroff -f "$GUEST"'],
            'vms.sh': ['vm poweroff -f "$target"', 'vm start "$1"', 'vm start rocky', 'vm stop "$1"', 'vm stop "$target"']})


class Replication(unittest.TestCase):
    """repl_idle of nfs7-window.sh: every stop and start of Rocky by a driver waits for it."""

    def idle(self, status):
        body = re.search(r'(?ms)^repl_idle\(\) \{\n.*?^\}\n', (HERE / 'nfs7-window.sh').read_text()).group(0)
        p = subprocess.run(['bash', '-c', 'say() { echo "$*"; }; now() { date +%s; }; REPL_WAIT=0 F3=(printf "%s\\n" "$1" --)\n' + body +
                            'F3() { :; }; ssh_() { printf "%s\\n" "$S"; }; S=$1; F3=(ssh_); repl_idle', 'x', status], capture_output=True, text=True, timeout=60)
        return p.returncode == 0

    def test_control(self):
        self.assertTrue(self.idle('Job: f3_to_f2\n   Status: done'))
        self.assertFalse(self.idle('Job: f3_to_f2\n   Status: planning'))
        self.assertFalse(self.idle('Job: f3_to_f2\n   Status: fan-out-filesystems\n   replicating'))

    def test_a_target_that_is_gone_is_no_replication_under_way(self):
        """X3: f2 is out, the push job ends each try with `planning-error`. `planning` matches it, so the drivers wait 600 s and refuse, for good."""
        self.assertTrue(self.idle('Job: f3_to_f2\n   Status: planning-error'))
        self.assertTrue(self.idle('Job: f3_to_f2\n   Status: planning-error\n   Problem: planning failed: no route to host'))
        for other in ('Status: planning', '  zroot/x replicating'):  # another job, or the next try, has one
            self.assertFalse(self.idle('Job: f3_to_f2\n   Status: planning-error\nJob: other\n   ' + other), other)
        self.assertFalse(self.idle('zrepl status failed'))


class Cures(w1.Rig):
    """The cures of the other findings."""

    def test_a_clock_that_was_set_forward_is_no_failure_of_the_volume(self):
        """X6: the mirror of W6. f3's clock goes 130 s forward: `writes went on after 131 s`, FAILED_BY is set, and then the clocks are not compared: ok: false."""
        f = self.f3(fs.OUT + '/F1.began')
        self.command('failbin/date', '#!/bin/sh\nif [ "$*" = +%%s ] && [ -e "%s" ]; then echo $(($(cat %s) + 130)); else exec /usr/bin/date "$@"; fi\n' % (self.t / 'stepped', f))
        self.played(("    print('KILLED pid=419910", "    open(T + '/stepped', 'w').close()\n    print('KILLED pid=419910"))
        p = self.act('fail', 'F1', '--apply')
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('the time until writes went on is', p.stdout)
        self.assertFalse(self.f3(fs.OUT + '/F1.json').exists() and not json.loads(self.f3(fs.OUT + '/F1.json').read_text())['ok'], p.stdout)

    def test_a_workload_and_a_guard_do_not_stop_cleanup_and_a_check_does(self):
        """W8: with the command lines of canary-load.sh and of daemon(8) as they are."""
        self.as_passed('F1')
        d, ps = '/var/tmp/hfs-nfs7-' + RUN, self.t / 'hoststate/rocky/ps'
        paced = '4190077 python3 %s/bin/canary-client.py paced --first --dir %s/mnt-a/canary --log %s/workload/acks.log --seed %s\n' % (d, d, d, RUN)
        ps.write_text(paced + '4190078 python3 %s/bin/canary-client.py check --dir %s/mnt-a/canary\n' % (d, d))
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.changing), (1, []), p.stdout)
        ps.write_text(paced)
        p = self.act('cleanup', '--apply')
        self.assertIn('load-stop', p.changing, p.stdout)


class Link(w1.Link):
    """F2 with the guard as the only one that sets the link."""
    ASKED = '2'

    def tool(self, *args):
        text = (HERE / 'canary-fail.sh').read_text()
        self.assertIn('\nASKED_S=30 ', text)
        text = text.replace('\nASKED_S=30 ', '\nASKED_S=%s ' % self.ASKED, 1).replace('\nROOT=\n', '\nROOT=%s/f3root\n' % self.t, 1)
        p = subprocess.Popen(['sh', '-s', '--', args[0], '--run', RUN, *args[1:]], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                             env={'PATH': '%s/failbin:/usr/bin:/bin' % self.t, 'T': str(self.t), 'LC_ALL': 'C', 'RUN': RUN})
        p.stdin.write(text)
        p.stdin.close()
        return p

    def test_the_guard_is_held_up_before_the_cut(self):
        """`cut` gives up and says so; the guard cuts later, and sets the link up itself."""
        f = self.t / 'failbin/ifconfig'
        f.write_text(f.read_text().replace("    if a[1] == 'up' and", "    while a[1] == 'down' and not os.path.exists(T + '/go'):\n        __import__('time').sleep(0.05)\n    if a[1] == 'up' and", 1))
        self.armed()
        rc, out = self.done(self.tool('cut', '--not-after', str(int(time.time()) + 600), '--apply'))
        self.assertEqual((rc, self.link()), (1, 'UP'), out)
        self.assertIn('the guard did not say', out)
        (self.t / 'go').touch()
        self.guard_ends()
        self.assertEqual((self.link(), (self.t / 'hoststate/f3/link.log').read_text()), ('UP', 'down\nup\n'))

    def test_the_guard_comes_too_late(self):
        """The time is over when the guard sees the turn: it cuts nothing, and `cut` says why."""
        self.armed()
        (self.t / 'failbin/date').write_text('#!/bin/sh\n[ "$*" != +%s ] || [ ! -e "$T/late" ] || { echo 99999999999; exit; }\nexec /usr/bin/date "$@"\n')
        (self.t / 'failbin/date').chmod(0o755)
        f = self.t / 'failbin/mkdir'  # the turn is taken, and only then is it late
        f.write_text('#!/bin/sh\n/usr/bin/mkdir "$@" || exit\ncase "$*" in */turn) : >"$T/late" ;; esac\n')
        f.chmod(0o755)
        rc, out = self.done(self.tool('cut', '--not-after', str(int(time.time()) + 600), '--apply'))
        self.guard_ends()
        self.assertEqual((rc, self.link(), (self.t / 'hoststate/f3/link.log').exists()), (1, 'UP', False), out)

    def test_a_turn_without_an_owner(self):
        """`cut` is killed between the directory and its line: nothing is cut, and the guard ends."""
        self.armed()
        (self.f3(fs.OUT + '/link/turn')).mkdir()
        self.guard_ends()
        self.assertEqual((self.link(), (self.t / 'hoststate/f3/link.log').exists()), ('UP', False))


for name in dir(w1.Link):
    if name.startswith('test') and name not in vars(Link):
        setattr(Link, name, None)


if __name__ == '__main__':
    unittest.main()
