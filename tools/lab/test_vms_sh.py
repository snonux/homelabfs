"""Offline checks of the vms.sh HOST script: no SSH, doas, VM or host contact.

The test extracts the POSIX sh heredoc that vms.sh pipes to `doas sh` on f3 and
runs it locally under each available POSIX shell. `vm`, `ps`, `sysctl`,
`swapinfo`, `sysrc` and `sleep` are PATH stubs that read canned output and log
calls; the fixed `/dev/vmm` path is rewritten to a temporary directory because
it cannot be stubbed through PATH. Run with:

    python3 -B -m unittest discover -s tools/lab -p test_vms_sh.py -v
"""
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / 'vms.sh'
HEADER = 'NAME DATASTORE LOADER CPU MEMORY VNC AUTO STATE'
GUESTS = ('rocky', 'freebsd', 'hfs-test0', 'hfs-test1', 'hfs-test2')
# Stubs read $FAKE (set only by this test) and append every call to calls.
STUBS = {
    'vm': '''case "$1" in
    list) cat "$FAKE/vm-list" ;;
    *) echo "vm $*" >> "$FAKE/calls" ;;
esac''',
    'ps': '''echo "ps $*" >> "$FAKE/calls"
test ! -e "$FAKE/ps-fails" || exit 1
cat "$FAKE/ps"''',
    'sysctl': '''case "$2" in
    hw.physmem) echo 17179869184 ;;
    hw.pagesize) echo 4096 ;;
    vm.stats.vm.v_free_count) cat "$FAKE/free" 2>/dev/null || echo 3500000 ;; # 13.35 GiB
    vm.stats.vm.v_inactive_count) echo 0 ;;
    kstat.zfs.misc.arcstats.size) cat "$FAKE/arc" 2>/dev/null || echo 0 ;;
    kstat.zfs.misc.arcstats.c_min) echo 1073741824 ;;
    *) exit 1 ;;
esac''',
    'swapinfo': "test ! -e \"$FAKE/swapinfo-fails\" || exit 1; printf 'Device 1K-blocks Used Avail Capacity\\n/dev/sw 100 %s 100 0%%\\n' \"$(cat \"$FAKE/swap\" 2>/dev/null || echo 0)\"",
    'sysrc': 'cat "$FAKE/mem" 2>/dev/null || echo 2G',
    'sleep': ':',
    # hfs-fence launch, reached only with the launch guard on. It starts the guest.
    'guard': 'echo "guard $*" >> "$FAKE/calls"\n! grep -Fqx -- "$7" "$FAKE/refuse" 2>/dev/null || exit 1\nexec vm start "$7"',
}
TOOL = '/var/db/homelabfs-fence/bin/hfs-fence'


def host_script():
    """The exact heredoc body vms.sh sends as `doas -n /bin/sh -s`."""
    lines = SCRIPT.read_text().splitlines()
    start = next(i for i, line in enumerate(lines) if line.endswith("<<'HOST'"))
    end = lines.index('HOST', start + 1)
    return '\n'.join(lines[start + 1:end]) + '\n'


def posix_shells():
    """dash/busybox when present; otherwise bash in POSIX mode."""
    shells = []
    for name, argv in (('dash', ['dash']), ('busybox', ['busybox', 'sh']),
                       ('bash', ['bash', '--posix'])):
        if shutil.which(name):
            shells.append(argv)
    return shells


class HostRig(unittest.TestCase):
    """Stubs, the extracted HOST script and helpers; no tests of its own."""

    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix='vms-sh-test-'))
        self.addCleanup(shutil.rmtree, self.tmp)
        self.vmm = self.tmp / 'vmm'
        stubs = self.tmp / 'bin'
        stubs.mkdir()
        for name, body in STUBS.items():
            path = stubs / name
            path.write_text('#!/bin/sh\n' + body + '\n')
            path.chmod(0o755)
        self.path = '%s:/usr/bin:/bin' % stubs
        source = host_script()
        self.assertIn('test -e /dev/vmm', source)
        self.assertIn('ls /dev/vmm', source)
        self.assertEqual(source.count(TOOL), 1)
        self.script = source.replace('/dev/vmm', str(self.vmm)).replace(TOOL, 'guard')
        self.inventory()
        self.processes('    1 /sbin/init', '  900 /usr/sbin/sshd', ' 1200 tail -f /zroot/bhyve')

    def inventory(self, running=()):
        rows = [HEADER]
        for name in GUESTS:
            state = 'Running (1234)' if name in running else 'Stopped'
            rows.append('%s default uefi 2 2G - No %s' % (name, state))
        (self.tmp / 'vm-list').write_text('\n'.join(rows) + '\n')

    def processes(self, *lines):
        (self.tmp / 'ps').write_text('\n'.join(lines) + '\n')

    def context(self, name):
        self.vmm.mkdir(exist_ok=True)
        (self.vmm / name).touch()

    def run_action(self, action):
        results = []
        for shell in posix_shells():
            calls = self.tmp / 'calls'
            calls.unlink(missing_ok=True)
            proc = subprocess.run(
                shell + ['-s', '--', action], input=self.script, text=True,
                capture_output=True, timeout=30,
                env={'PATH': self.path, 'FAKE': str(self.tmp), 'LC_ALL': 'C'})
            log = calls.read_text().splitlines() if calls.exists() else []
            results.append((shell, proc, log))
        self.assertTrue(results, 'no POSIX shell available')
        return results

    def assert_refused(self, action, *needles):
        for shell, proc, log in self.run_action(action):
            with self.subTest(shell=shell):
                self.assertEqual(proc.returncode, 1, proc.stderr)
                self.assertIn('Refusing %s' % action, proc.stderr)
                self.assertIn('Nothing was stopped or killed', proc.stderr)
                for needle in needles:
                    self.assertIn(needle, proc.stderr)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def assert_started(self, action, expected):
        for shell, proc, log in self.run_action(action):
            with self.subTest(shell=shell):
                self.assertEqual(proc.returncode, 0, proc.stderr)
                self.assertIn('ps -ax -ww -o pid= -o args=', log)
                self.assertEqual([c for c in log if c.startswith('vm ')], expected)

class HostScript(HostRig):
    def test_start_rocky_without_zq3(self):
        self.assert_started('start-rocky', ['vm start rocky'])

    def test_start_rocky_refuses_vmm_context(self):
        self.context('hfs-zq3-r1')
        self.assert_refused('start-rocky', 'vmm contexts: hfs-zq3-r1')

    def test_start_rocky_refuses_bhyve_title(self):
        self.processes('  900 /usr/sbin/sshd', ' 4242 bhyve: hfs-zq3-r1 (bhyve)')
        self.assert_refused('start-rocky', '4242 bhyve: hfs-zq3-r1')

    def test_start_rocky_refuses_fd_exec_title(self):
        self.processes(' 4243 4: hfs-zq3-r2')
        self.assert_refused('start-rocky', '4243 4: hfs-zq3-r2')

    def test_start_rocky_refuses_argv_token(self):
        self.processes(' 4244 /usr/sbin/bhyve -c 2 -m 6G hfs-zq3-r3')
        self.assert_refused('start-rocky', 'hfs-zq3-r3')

    def test_near_miss_tokens_do_not_refuse(self):
        self.processes(' 10 tail -f /var/tmp/hfs-zq3-r1/log', ' 11 vi hfs-zq3x')
        self.assert_started('start-rocky', ['vm start rocky'])
        # A context or a bhyve of another name is no zq3, but it is another VM (X2).
        self.processes(' 12 bhyve: hfs-test0')
        self.context('hfs-zq3')
        for shell, proc, log in self.run_action('start-rocky'):
            self.assertEqual(proc.returncode, 1)
            self.assertIn('not stopped: hfs-zq3 (vmm context) hfs-test0 (process 12)', proc.stderr)
            self.assertNotIn('direct-launch', proc.stderr)
            self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def test_failing_ps_fails_closed(self):
        (self.tmp / 'ps-fails').touch()
        for shell, proc, log in self.run_action('start-rocky'):
            with self.subTest(shell=shell):
                self.assertNotEqual(proc.returncode, 0)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def test_start_rocky_keeps_lab_refusal(self):
        self.inventory(running=('hfs-test1',))
        for shell, proc, log in self.run_action('start-rocky'):
            with self.subTest(shell=shell):
                self.assertNotEqual(proc.returncode, 0)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def beside(self, action, needle, *rows):
        """action with these rows beside the lab's: refused with a reason, and no VM is touched."""
        self.inventory()
        with (self.tmp / 'vm-list').open('a') as f:
            f.write(''.join(row + '\n' for row in rows))
        for shell, proc, log in self.run_action(action):
            with self.subTest(action=action, rows=rows, shell=shell):
                self.assertEqual(proc.returncode, 1, proc.stderr)
                self.assertIn(needle, proc.stderr)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def test_nothing_starts_beside_a_vm_that_is_not_the_labs(self):
        """Since 2026-12-25 f3 carries r2, a production k3s node: Rocky (12 GiB) or a lab guest
        beside it takes memory that it needs. Every state but Stopped counts."""
        for state in ('Running (4711)', 'Locked (f3.lan)', 'Bootloader (4711)'):
            row = 'r2 default uefi 4 12G - Yes [1] ' + state
            self.beside('start-rocky', 'not stopped: r2', row)
            self.beside('start-lab', 'Another VM runs', row)
            self.beside('start-guest0', 'another VM runs', row)

    def test_a_vm_that_is_stopped_hinders_nothing(self):
        with (self.tmp / 'vm-list').open('a') as f:
            f.write('other default uefi 4 12G - No Stopped\n')
        self.assert_started('start-rocky', ['vm start rocky'])

    def test_a_vm_that_starts_by_itself_is_never_only_stopped(self):
        """X1: r2 has Yes under AUTO: stopped for a moment, it comes back and meets Rocky."""
        for action in ('start-rocky', 'start-lab', 'start-guest0'):
            self.beside(action, 'r2 (starts by itself)', 'r2 default uefi 4 12G - Yes [1] Stopped')

    def test_a_vm_that_is_starting_counts(self):
        """X1: `vm list` says Stopped until the loader runs; the processes know better."""
        for line in ('/bin/sh /usr/local/sbin/vm start r2', '/bin/sh /usr/local/sbin/vm start rocky r2',
                     '/bin/sh /usr/local/sbin/vm _run r2', 'sh vm restart r2', '/usr/sbin/bhyveload -m 12G -d /dev/zvol/x r2',
                     '/usr/sbin/bhyve -c 4 -m 12G -H r2', 'bhyve: r2 (bhyve)', 'timeout 9 /usr/sbin/bhyve -c 4 r2',
                     '/var/db/homelabfs-fence/bin/hfs-fence launch -store /s -copy /c -name r2'):
            self.processes('    1 /sbin/init', ' 4711 ' + line)
            for action in ('start-rocky', 'start-lab', 'start-guest0'):
                self.beside(action, 'r2 (process 4711)')
        self.processes(' 4711 /bin/sh /usr/local/sbin/vm startall')
        self.beside('start-rocky', 'startall (process 4711)')

    def test_other_words_are_no_vm(self):
        self.processes(' 7 /bin/sh /usr/local/sbin/vm list', ' 8 tail -f /zroot/bhyve', ' 9 less /zroot/bhyve/r2/vm-bhyve.log',
                       ' 10 /bin/sh -s -- start-rocky')
        self.assert_started('start-rocky', ['vm start rocky'])

    def test_stop_rocky_stay_down_asks_for_nothing(self):
        """X7: beside r2 or with f3 swapping, Rocky's clean stop is the help: one `vm stop`, no other
        verb, and it says that Rocky stays down. A stopped Rocky is left alone."""
        (self.tmp / 'swap').write_text('4096\n')
        self.inventory(running=('rocky',))
        with (self.tmp / 'vm-list').open('a') as f:
            f.write('r2 default uefi 4 12G - Yes [1] Running (77)\n')
        for shell, proc, log in self.run_action('stop-rocky-stay-down'):
            self.assertEqual([c for c in log if c.startswith('vm ')], ['vm stop rocky'])
            self.assertIn('nothing starts it after that', proc.stdout)
            self.assertEqual(proc.returncode, 1)  # this list never says Stopped
            self.assertIn('Timed out stopping rocky', proc.stderr)
        self.inventory()
        self.assert_started_nothing('stop-rocky-stay-down')

    def test_no_tool_uses_the_stop_without_a_start(self):
        users = [p.name for p in HERE.iterdir() if p.suffix in ('.sh', '.py') and not p.name.startswith('test_')
                 and any('stop-rocky-stay-down' in line.split('#')[0] for line in p.read_text().splitlines())]
        self.assertEqual(users, ['vms.sh'])

    def test_no_rocky_without_a_whole_inventory(self):
        for rows in ('', HEADER + '\n', HEADER + '\nfreebsd default uefi 2 2G - No Stopped\n'):
            (self.tmp / 'vm-list').write_text(rows)
            for shell, proc, log in self.run_action('start-rocky'):
                with self.subTest(rows=rows, shell=shell):
                    self.assertEqual(proc.returncode, 1)
                    self.assertIn('vm list has no row of rocky', proc.stderr)
                    self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def refuses(self, action, *needles):
        """Refused with a reason and with what the person does next; no VM is touched."""
        for shell, proc, log in self.run_action(action):
            with self.subTest(action=action, needles=needles, shell=shell):
                self.assertEqual(proc.returncode, 1, proc.stdout + proc.stderr)
                for needle in ('Refusing ' + action, 'give the same command again', *needles):
                    self.assertIn(needle, proc.stderr)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def test_the_memory_rule_of_rocky(self):
        """W2 of the review of wk5: judged on f3 right before the start. Free and inactive pages and
        the ARC above its floor: 13 GiB; one page less is too little. The same command starts it later."""
        pages = (13 << 30) // 4096
        (self.tmp / 'free').write_text('%d\n' % (pages - 1))
        self.refuses('start-rocky', 'available 13958639616 bytes < 13 GiB', 'Rocky stays stopped')
        (self.tmp / 'free').write_text('%d\n' % pages)
        self.assert_started('start-rocky', ['vm start rocky'])
        (self.tmp / 'free').write_text('%d\n' % (pages - (4 << 30) // 4096))
        self.refuses('start-rocky', '< 13 GiB')
        (self.tmp / 'arc').write_text('%d\n' % (5 << 30))  # 1 GiB is its floor
        self.assert_started('start-rocky', ['vm start rocky'])

    def test_swap_in_use(self):
        """No start, and no stop that no start could follow. What cannot be read is no zero."""
        (self.tmp / 'swap').write_text('12\n')
        self.refuses('start-rocky', '12 KiB of swap in use', 'swapoff and swapon', 'Rocky stays stopped')
        self.inventory(running=('rocky',))
        self.refuses('stop-rocky', '12 KiB of swap in use', 'Rocky is left as it is')
        self.assert_started_nothing('start-rocky')  # it runs: nothing to start, so nothing to refuse
        (self.tmp / 'swap').write_text('0\n')
        (self.tmp / 'swapinfo-fails').touch()
        for running, action in (((), 'start-rocky'), (('rocky',), 'stop-rocky')):
            self.inventory(running=running)
            for shell, proc, log in self.run_action(action):
                self.assertNotEqual(proc.returncode, 0)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def assert_started_nothing(self, action):
        for shell, proc, log in self.run_action(action):
            self.assertEqual((proc.returncode, [c for c in log if c.startswith('vm ')]), (0, []), proc.stderr)

    def test_no_memory_evidence_starts_nothing(self):
        (self.tmp / 'free').write_text('\n')
        for shell, proc, log in self.run_action('start-rocky'):
            self.assertEqual(proc.returncode, 1)
            self.assertIn('Unavailable current memory evidence', proc.stderr)
            self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def test_stop_rocky_not_beside_another_vm(self):
        """Rocky could not be started again beside it. One that is stopped already is left alone, whatever runs."""
        self.inventory(running=('rocky', 'freebsd'))
        self.refuses('stop-rocky', 'not stopped: freebsd', 'Rocky is left as it is')
        self.inventory(running=('freebsd',))
        self.assert_started_nothing('stop-rocky')

    def test_stop_rocky_alone(self):
        self.inventory(running=('rocky',))
        text = (self.tmp / 'vm-list').read_text()
        stub = self.tmp / 'bin/vm'
        stub.write_text(stub.read_text().replace('*) echo', 'stop) echo "vm $*" >> "$FAKE/calls"; cp "$FAKE/later" "$FAKE/vm-list" ;;\n    *) echo'))
        (self.tmp / 'later').write_text(text.replace('Running (1234)', 'Stopped'))
        shells = posix_shells()
        for shell in shells:
            (self.tmp / 'vm-list').write_text(text)
            (self.tmp / 'calls').unlink(missing_ok=True)
            proc = subprocess.run(shell + ['-s', '--', 'stop-rocky'], input=self.script, text=True, capture_output=True, timeout=30,
                                  env={'PATH': self.path, 'FAKE': str(self.tmp), 'LC_ALL': 'C'})
            calls = [c for c in (self.tmp / 'calls').read_text().splitlines() if not c.startswith('ps ')]
            self.assertEqual((proc.returncode, calls), (0, ['vm stop rocky']), proc.stderr)

    def test_start_lab_without_zq3(self):
        self.assert_started('start-lab', ['vm start hfs-test%d' % i for i in range(3)])

    def test_start_lab_refuses_zq3(self):
        self.context('hfs-zq3-r1')
        self.processes(' 4242 bhyve: hfs-zq3-r1')
        self.assert_refused('start-lab', 'hfs-zq3-r1', '4242 bhyve: hfs-zq3-r1')

    def test_start_lab_keeps_rocky_refusal(self):
        self.inventory(running=('rocky',))
        for shell, proc, log in self.run_action('start-lab'):
            with self.subTest(shell=shell):
                self.assertEqual(proc.returncode, 1)
                self.assertIn('Stop Rocky in an approved window first.', proc.stderr)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def test_stop_actions_do_not_inspect_zq3(self):
        self.context('hfs-zq3-r1')
        for shell, proc, log in self.run_action('stop-rocky'):
            with self.subTest(shell=shell):
                self.assertEqual(proc.returncode, 0, proc.stderr)
                self.assertEqual(log, [])


class Guest0(HostRig):
    """NFS7 phase B (task a55): hfs-test0 alone, after section 2's checks."""

    def assert_guest0_refused(self, needle):
        for shell, proc, log in self.run_action('start-guest0'):
            with self.subTest(shell=shell):
                self.assertEqual(proc.returncode, 1, proc.stderr)
                self.assertIn(needle, proc.stderr)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def test_start_guest0_alone(self):
        self.assert_started('start-guest0', ['vm start hfs-test0'])

    def test_check_guest0_starts_nothing(self):
        for shell, proc, log in self.run_action('check-guest0'):
            with self.subTest(shell=shell):
                self.assertEqual(proc.returncode, 0, proc.stderr)
                self.assertIn('would run: vm start hfs-test0', proc.stdout)
                self.assertEqual([c for c in log if c.startswith('vm ')], [])

    def test_refused_while_another_vm_runs(self):
        for name in ('rocky', 'freebsd', 'hfs-test1', 'hfs-test2'):
            with self.subTest(vm=name):
                self.inventory(running=(name,))
                self.assert_guest0_refused('%s is not stopped' % name)

    def test_refused_with_another_vmm_context(self):
        self.context('rocky')
        self.assert_guest0_refused('another VM runs or starts: rocky (vmm context)')

    def test_refused_with_zq3(self):
        self.context('hfs-zq3-r1')
        self.assert_refused('start-guest0', 'hfs-zq3-r1')

    def test_refused_with_swap(self):
        (self.tmp / 'swap').write_text('12\n')
        self.assert_guest0_refused('swap is in use')

    def test_refused_with_wrong_memory(self):
        (self.tmp / 'mem').write_text('4G\n')
        self.assert_guest0_refused('memory is not 2G')

    def test_memory_rule_counts_arc_above_c_min(self):
        # 1 GiB free: refused; ARC 6 GiB over a 1 GiB floor adds 5 GiB: admitted.
        (self.tmp / 'free').write_text('262144\n')
        self.assert_guest0_refused('< 6 GiB')
        (self.tmp / 'arc').write_text('%d\n' % (6 << 30))
        self.assert_started('start-guest0', ['vm start hfs-test0'])

    def test_running_guest0_is_not_started_twice(self):
        self.inventory(running=('hfs-test0',))
        self.context('hfs-test0')
        self.assert_started('start-guest0', [])


class LaunchGuard(HostRig):
    """The launch guard of the guests, on and off, whatever is committed: paths_test.go
    in internal/fencebroker/launchguard holds the committed value."""

    def switch(self, value):
        self.script, n = re.subn(r'(?m)^launch_guard=.*$', 'launch_guard=' + value, self.script)
        self.assertEqual(n, 1)

    @staticmethod
    def call(name):
        return 'guard launch -store /var/db/homelabfs-fence -copy /var/db/homelabfs-fence-copy -name ' + name

    def started(self, log):
        return [c for c in log if c.startswith(('vm ', 'guard '))]

    def by_guard(self, *names):
        return [c for n in names for c in (self.call(n), 'vm start ' + n)]

    def test_off_starts_guests_as_before(self):
        self.switch('off')
        for shell, proc, log in self.run_action('start-lab'):
            with self.subTest(shell=shell):
                self.assertEqual(proc.returncode, 0, proc.stderr)
                self.assertEqual(self.started(log), ['vm start hfs-test%d' % i for i in range(3)])

    def test_on_starts_guests_through_the_guard_only(self):
        self.switch('on')
        for action, names in (('start-guest0', ['hfs-test0']), ('start-lab', ['hfs-test0', 'hfs-test1', 'hfs-test2'])):
            for shell, proc, log in self.run_action(action):
                with self.subTest(shell=shell, action=action):
                    self.assertEqual(proc.returncode, 0, proc.stderr)
                    self.assertEqual(self.started(log), self.by_guard(*names))

    def test_a_refusal_ends_the_action(self):
        self.switch('on')
        (self.tmp / 'refuse').write_text('hfs-test1\n')
        for shell, proc, log in self.run_action('start-lab'):
            with self.subTest(shell=shell):
                self.assertNotEqual(proc.returncode, 0)
                self.assertEqual(self.started(log), self.by_guard('hfs-test0') + [self.call('hfs-test1')])

    def test_any_other_value_starts_nothing(self):
        for value in ('', 'ON', 'yes'):
            self.switch(value)
            for shell, proc, log in self.run_action('start-guest0'):
                with self.subTest(shell=shell, value=value):
                    self.assertNotEqual(proc.returncode, 0)
                    self.assertEqual(self.started(log), [])

    def test_rocky_is_no_guest_of_the_guard(self):
        self.switch('on')
        self.assert_started('start-rocky', ['vm start rocky'])


class Lint(unittest.TestCase):
    @unittest.skipUnless(shutil.which('shellcheck'), 'shellcheck not installed')
    def test_shellcheck(self):
        subprocess.run(['shellcheck', str(SCRIPT)], check=True)
        subprocess.run(['shellcheck', '-s', 'sh', '-'], input=host_script(),
                       text=True, check=True)


if __name__ == '__main__':
    unittest.main()
