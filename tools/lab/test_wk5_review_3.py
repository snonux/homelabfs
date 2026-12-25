"""The third look at wk5 (wk5-vms at 586a4177), vms.sh: REVIEW-wk5.md, part 3. No host.

A test of a finding asserts what is WANTED and is marked open_finding (expectedFailure) while it is open; HFS_SHOW=1 shows why.
Everything runs under each sh there is, and with each awk there is: `original-awk` is the one-true-awk that FreeBSD has.

    python3 -B -m unittest discover -s tools/lab -p 'test_wk5_review_3.py' -v
"""
import re
import shutil
import subprocess
import unittest

import test_vms_sh as tv
import test_wk5_review_2 as w2
from test_canary_review_seam import open_finding
from test_canary_steps import HERE

STARTS = w2.STARTS
AWKS = [a for a in ('original-awk', 'mawk', 'gawk') if shutil.which(a)] or ['awk']
R2_NO = 'r2 default uefi 4 12G - No '
REAL = (HERE / 'testdata/canary-check-real.txt').read_text()  # f3 on 2026-12-25, Rocky up
# What else runs on such a host for days. No line is a VM.
AROUND = '''    0 [kernel]
    1 /sbin/init
   21 [vmdaemon]
  811 /usr/local/bin/zrepl --config /usr/local/etc/zrepl/zrepl.yml daemon
  812 zfs send -w -I @zrepl_1 zroot/bhyve/r2@zrepl_2
  813 zfs: zroot/bhyve/rocky (zfs)
  820 daemon: /usr/local/bin/garage[821] (daemon)
  821 /usr/local/bin/garage -c /usr/local/etc/garage.toml server
  900 sshd: /usr/sbin/sshd [listener] 0 of 10-100 startups (sshd)
  910 tmux: server (/tmp/tmux-0/default) (tmux)
  911 tmux new -s vm
  912 tmux attach -t bhyve
  913 vi /zroot/bhyve/rocky/rocky.conf
  914 vim /root/start vm
  915 less /zroot/bhyve/r2/vm-bhyve.log
  916 tail -F /zroot/bhyve/r2/vm-bhyve.log /zroot/bhyve/vm-bhyve.log
  917 cu -l /dev/nmdm-r2.1B
  918 man vm
  919 man bhyve
  920 /bin/sh /usr/local/sbin/vm console r2
  921 grep -r bhyve /usr/local/lib/vm-bhyve
  922 vm list
  923 sh -c doas -n /bin/sh -s -- 'ACTION'
  924 doas -n /bin/sh -s -- ACTION
  925 /bin/sh -s -- ACTION
'''


class F3(w2.F3):
    """The rig of part 2, with a choice of awk and an inventory that does not leak from one run into the next."""

    def setUp(self):
        super().setUp()
        self.rocky_up = self.whole.replace('rocky default uefi 2 2G - No Stopped', 'rocky default uefi 4 12G - No Running (38514)')
        self.assertNotEqual(self.rocky_up, self.whole)

    def each(self, action):
        for awk in AWKS:
            (self.tmp / 'bin/awk').write_text('#!/bin/sh\nexec %s "$@"\n' % shutil.which(awk))
            (self.tmp / 'bin/awk').chmod(0o755)
            first = (self.tmp / 'vm-list').read_text()
            for shell, rc, calls, err in self.run_each(action):
                yield '%s, %s' % (shell, awk), rc, calls, err
                (self.tmp / 'vm-list').write_text(first)

    def gives(self, action, want):
        for who, rc, calls, err in self.each(action):
            self.assertEqual((rc, calls), (0, want), '%s, %s: %s' % (action, who, err))

    def refuses(self, action):
        for who, rc, calls, err in self.each(action):
            self.assertEqual((rc != 0, calls), (True, []), '%s, %s: %s' % (action, who, err))
            self.assertNotRegex(err, r'(?i)syntax|awk:')

    def helpers(self):
        """Rocky's three processes as f3 showed them."""
        got = re.findall(r'(?m)^(\d+) +\d+ (bhyve: \S+ \(bhyve\))$', REAL)
        self.assertEqual([t for _, t in got], ['bhyve: rocky (bhyve)', 'bhyve: system.pwd (bhyve)', 'bhyve: system.grp (bhyve)'])
        return ''.join('%s %s\n' % g for g in got) + '38490 /bin/sh /usr/local/sbin/vm _run rocky \n'

    # Y1
    def stops(self, processes):
        (self.tmp / 'vm-list').write_text(self.rocky_up)
        (self.tmp / 'vm-list.after').write_text(self.whole)
        self.context('rocky')
        (self.tmp / 'ps').write_text(processes)
        self.gives('stop-rocky', ['vm stop rocky'])

    def test_control_rocky_is_stopped_without_the_helpers(self):
        self.stops('38514 bhyve: rocky (bhyve)\n38490 /bin/sh /usr/local/sbin/vm _run rocky \n')

    def test_rocky_with_its_bhyves_helpers_can_be_stopped(self):
        """Y1: bhyve's Casper helpers are titled `bhyve: system.pwd` and `bhyve: system.grp`. They count as two VMs: stop-rocky, and so F3, refuses always."""
        self.stops(self.helpers())

    def test_start_rocky_beside_its_own_helpers_has_nothing_to_do(self):
        """Y1: Rocky runs already. That is what was asked for, and it is refused."""
        (self.tmp / 'vm-list').write_text(self.rocky_up)
        self.context('rocky')
        (self.tmp / 'ps').write_text(self.helpers())
        self.gives('start-rocky', [])

    def test_r2_with_helpers_still_counts(self):
        """The cure must not lose it: helpers beside another bhyve."""
        (self.tmp / 'ps').write_text(self.helpers().replace('rocky', 'r2'))
        for action in STARTS:
            self.refuses(action)

    # The process look
    def test_what_runs_on_f3_for_days_is_no_vm(self):
        for action, want in (('start-rocky', ['vm start rocky']), ('start-guest0', ['vm start hfs-test0']), ('start-lab', ['vm start hfs-test%d' % i for i in range(3)])):
            (self.tmp / 'ps').write_text(AROUND.replace('ACTION', action))
            self.gives(action, want)

    def test_each_way_to_start_a_vm(self):
        """vm-bhyve's options before and after the name, words at the very end of a line, a line of 200 KB. Under the BSD awk too."""
        for line in ('/bin/sh /usr/local/sbin/vm _run r2', '/bin/sh /usr/local/sbin/vm _run -tf r2', '/bin/sh /usr/local/sbin/vm start -f r2', 'doas -n vm start r2',
                     'sh -c vm start r2', 'bhyve: r2', 'bhyve: r2 (bhyve)', '/usr/sbin/bhyve -c 4 r2', 'bhyve -c 4 r2', '/usr/sbin/bhyveload -m 1G r2', 'vm start 100%s%d',
                     '/x/hfs-fence launch -store /s -copy /c -name r2', 'x ' * 100000 + 'vm start r2'):
            (self.tmp / 'ps').write_text(' 77 %s\n' % line)
            with self.subTest(line=line[:60]):
                self.refuses('start-rocky')

    def test_words_that_end_a_line(self):
        """$(i+1) beyond NF is empty and makes no new field: nothing is named."""
        (self.tmp / 'ps').write_text(' 1 vm\n 2 bhyve:\n 3 vm start\n 4 hfs-fence\n 5 hfs-fence launch -name\n 6 sh -c vm\n\n 7\n')
        self.gives('start-rocky', ['vm start rocky'])

    def test_forms_that_the_look_does_not_know(self):
        """Y4: Go takes -name=N and --name N as well; `vm install` runs a VM; vm-bhyve's own options may stand before the verb."""
        missed = []
        for line in ('/x/hfs-fence launch -name=hfs-test1', '/x/hfs-fence launch --name hfs-test1', 'vm install r2 x.iso', 'vm -tf _run r2'):
            (self.tmp / 'ps').write_text(' 77 %s\n' % line)
            missed += [line for who, rc, calls, err in self.run_each('start-rocky') if calls][:1]
        self.assertEqual(missed, [])

    # The last look
    def last_reading(self, action):
        """The number of the last `vm list` before the first changing call."""
        text = (self.tmp / 'bin/vm').read_text()
        (self.tmp / 'bin/vm').write_text(text.replace('    *) echo', '    *) test -e "$FAKE/at" || cp "$FAKE/n" "$FAKE/at"; echo'))
        for who, rc, calls, err in self.run_each(action):
            self.assertTrue(calls, err)
        n = int((self.tmp / 'at').read_text())
        (self.tmp / 'bin/vm').write_text(text)
        return n

    def beside_at(self, action, n):
        """Another VM shows for the first time at reading N."""
        (self.tmp / 'vm-list').write_text(self.whole + R2_NO + 'Stopped\n')
        f = self.tmp / ('vm-list.%d' % n)
        f.write_text(self.whole + R2_NO + 'Running (77)\n')
        self.addCleanup(f.unlink)
        for who, rc, calls, err in self.each(action):
            self.assertEqual(calls, [], '%s, %s: not seen at reading %d' % (action, who, n))

    def test_every_reading_but_the_last_one(self):
        (self.tmp / 'vm-list').write_text(self.whole + R2_NO + 'Stopped\n')
        for n in range(1, self.last_reading('start-rocky')):
            self.beside_at('start-rocky', n)

    def test_the_last_reading_of_start_rocky(self):
        """Y3: after the last look `stopped rocky` runs a whole vm list more, whose answer about others is thrown away. Not milliseconds: as long as vm list takes."""
        self.beside_at('start-rocky', self.last_reading('start-rocky'))

    def test_the_last_reading_of_start_lab(self):
        self.beside_at('start-lab', self.last_reading('start-lab'))

    def test_the_last_look_of_start_guest0_comes_before_its_other_checks(self):
        """Y3: swap, configuration, memory and one more vm list lie between."""
        (self.tmp / 'vm-list').write_text(self.whole + R2_NO + 'Stopped\n')
        (self.tmp / 'late').write_text(self.whole + R2_NO + 'Running (77)\n')
        (self.tmp / 'bin/sysrc').write_text('#!/bin/sh\ncp "$FAKE/late" "$FAKE/vm-list"\necho 2G\n')
        self.refuses('start-guest0')

    # Rocky's own state
    def test_stay_down_while_rocky_is_starting(self):
        """Y5: `vm start rocky` works, vm list says Stopped still. `Rocky ... stays down`, status 0, nothing is stopped, and Rocky comes up beside r2."""
        (self.tmp / 'ps').write_text(' 4711 /bin/sh /usr/local/sbin/vm _run rocky\n')
        for who, rc, calls, err in self.each('stop-rocky-stay-down'):
            self.assertTrue(rc != 0 or calls, who)

    def test_stay_down_beside_anything(self):
        """r2 up, two hosts' locks, a list that fails or is empty, ps and swapinfo that fail: one clean stop, never another verb."""
        (self.tmp / 'ps-fails').touch()
        (self.tmp / 'swapinfo-fails').touch()
        for rows in (self.rocky_up + w2.R2 + 'Running (77)\n', 'nonsense\n', '', self.rocky_up + w2.R2 + 'Locked (f2)\n'):
            (self.tmp / 'vm-list').write_text(rows)
            (self.tmp / 'vm-list.after').write_text(self.whole)
            self.gives('stop-rocky-stay-down', ['vm stop rocky'])

    def test_rockys_words(self):
        for word, rc_ in (('Running (5)', 0), ('Bootloader (5)', 0), ('Locked (f3)', 1), ('Suspended', 1), ('', 1)):
            (self.tmp / 'vm-list').write_text(self.whole.replace('rocky default uefi 2 2G - No Stopped', 'rocky default uefi 4 12G - Yes [1] ' + word))
            for who, rc, calls, err in self.each('start-rocky'):
                self.assertEqual((rc, calls), (rc_, []), (word, who, err))


for name in dir(w2.F3):  # part 2's own tests run in part 2
    if name.startswith('test') and name not in vars(F3):
        setattr(F3, name, None)


class Second(unittest.TestCase):
    """guest-vm-host.sh start-second: the one start of a lab guest that is not in vms.sh."""

    def admitted(self, rows, ps='', whole=None):
        text = (HERE / 'guest-vm-host.sh').read_text()
        body = ''.join(re.search(r'(?ms)^%s\(\) \{\n.*?^\}\n' % f, text).group(0) for f in ('vm_processes', 'beside_first', 'admit_second'))
        rig = '''set -eu
refuse() { echo "REFUSED $*"; exit 1; }
ok() { echo "$*"; }
match() { printf '%s\\n' "$1" | grep -Eqx -- "$2"; }
vm() { [ "$ROWS" != fails ] && printf '%s\\n' "$ROWS"; }
ps() { printf '%s\\n' "$PS"; }
state_of() { vm list | awk -v n="$1" '$1 == n {print $NF}'; }
stopped() { [ "$(state_of "$1")" = Stopped ]; }
ls() { echo hfs-test0; }
swapinfo() { printf 'Device\\nx 1 0 1\\n'; }
sysrc() { echo 2G; }
memory_left() { echo '9000000000 9000000000'; }
P= LAB=/lab
''' + body + 'admit_second\n'
        base = '\n'.join([tv.HEADER, 'hfs-test0 l b 2 2G - No Running (5)'] + ['%s l b 2 2G - No Stopped' % n for n in ('rocky', 'freebsd', 'hfs-test1', 'hfs-test2')])
        p = subprocess.run(['sh', '-c', rig], env={'PATH': '/usr/bin:/bin', 'ROWS': whole or base + rows, 'PS': ps}, capture_output=True, text=True, timeout=60)
        self.assertEqual(p.stderr, '')
        return p.returncode == 0

    def test_control(self):
        self.assertTrue(self.admitted(''))
        self.assertFalse(self.admitted('\n' + w2.R2 + 'Running (77)'))

    def test_beside_a_vm_that_starts_by_itself_or_is_starting(self):
        """Y2: X1 is open here: r2 is Stopped for a moment, and hfs-test1 is admitted."""
        self.assertEqual((self.admitted('\n' + w2.R2 + 'Stopped'), self.admitted('\n' + R2_NO + 'Stopped', ' 77 /bin/sh /usr/local/sbin/vm _run r2')), (False, False))

    def test_the_processes_are_read_as_in_vms_sh(self):
        both = [re.search(r'(?ms)^vm_processes\(\) \{\n.*?^\}\n', (HERE / f).read_text()).group(0) for f in ('vms.sh', 'guest-vm-host.sh')]
        self.assertEqual(*both)

    def test_a_reading_that_fails_admits_nothing(self):
        self.assertFalse(self.admitted('', whole='fails'))
        self.assertFalse(self.admitted('', whole='hfs-test0 l b 2 2G - No Running (5)\nhfs-test1 l b 2 2G - No Stopped'))
        text = (HERE / 'guest-vm-host.sh').read_text()
        self.assertRegex(text, r'beside_first [^\n]*\n\tstart_guest hfs-test1\n')


if __name__ == '__main__':
    unittest.main()
