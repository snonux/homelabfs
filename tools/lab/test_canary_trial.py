#!/usr/bin/env python3
"""What the first trial of the rehearsal on a real pair of VMs found in the
driver (canary-window.sh and the files it sources), on the played hosts of
test_canary_steps:

- ssh's own warnings on stderr were taken for answers. The played ssh prints
  OpenSSH 10's three lines for Rocky at every call, in every suite of the
  canary; here is what the driver does with them and with a tool's own words
  on stderr.
- a command that the driver printed could not be run as it stood;
- a host's missing tool was found only after things were made on it;
- the folder of all runs, new on a new host, was taken for something left;
- "STOP undo-dataset" for a refusal that the driver itself waits out.
"""
import re
import shlex
import subprocess
import unittest

import canary_rehearse
import test_canary_steps as cs
from test_canary_window import HERE, RUN

WARNING = '** WARNING: connection is not using a post-quantum key exchange algorithm.'
DRIVER = ('canary-window.sh', 'canary-steps.sh', 'canary-watchsteps.sh', 'canary-failsteps.sh', 'canary-loadsteps.sh', 'canary-verdictsteps.sh')


def setUpModule():
    cs.setUpModule()


class Trial(cs.Steps):
    def ssh(self, old, new):
        f = self.t / 'bin/ssh'
        text = f.read_text()
        self.assertEqual(text.count(old), 1)
        f.write_text(text.replace(old, new))

    def says(self, key, line, rc=1, once=True):
        """The call KEY says LINE on stderr and ends with RC, without its effect."""
        self.ssh('if k != key or int(n) != nth:', "if key == %r and (nth == 1 or not %r):\n    print(%r, file=sys.stderr)\n    sys.exit(%d)\nif k != key or int(n) != nth:" % (key, once, line, rc))

    # --- 1. ssh's own lines -----------------------------------------------------------

    def test_no_answer_holds_what_ssh_said(self):
        self.prepared()
        self.cleaned()
        answers = [f for f in self.e.rglob('*.txt') if 'reviewed' not in f.parts]
        self.assertGreater(len(answers), 20)
        self.assertEqual([str(f) for f in answers if '** ' in f.read_text(errors='replace')], [])
        for name, said in (('cleanup/*-calls-rocky', True), ('cleanup/*-calls-f3', False), ('check-*/rocky-pins', True), ('prepare/*-stage-rocky', True)):
            with self.subTest(name):
                beside = sorted(self.e.glob(name + '.err'))
                self.assertTrue(beside)
                self.assertEqual({WARNING in f.read_text() for f in beside}, {said})

    def test_a_failed_call_names_the_file_and_the_tool_s_own_last_word(self):
        self.says('prep-net', 'REFUSED no card')
        p = self.act('prepare', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertRegex(p.stdout, r'(?m)^STOP net \(status 1; .*/prepare/(\d+-net)\.txt; its stderr \S+/prepare/\1\.err: REFUSED no card\)$')
        self.assertNotIn('post-quantum', p.stdout + p.stderr)

    def test_a_read_that_failed_does_so_too(self):
        self.prepared()
        self.says('text-calls', 'sh: ps: no', once=False)
        p = self.act('cleanup', '--apply')
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertRegex(p.stdout, r"the read '\d+-calls-f3' failed \(status 1; \S+-calls-f3\.txt; its stderr \S+-calls-f3\.err: sh: ps: no\)")

    # --- after a restart of Rocky (trial 3) ---------------------------------------------------

    def test_a_restart_of_rocky_is_no_difference(self):
        """F3 restarts it: lo and wg0 then have new UUIDs, and the lists another order. No canary could pass its cleanup."""
        self.prepared()
        boot = self.t / 'rockyroot/proc/sys/kernel/random/boot_id'
        boot.parent.mkdir(parents=True, exist_ok=True)
        boot.write_text('boot-7\n')
        self.cleaned()
        text = (self.e / 'after/rocky.txt').read_text()
        self.assertIn('== connections\ncni%3A0 (bridge)\nlan:9-9-9\nlo (loopback)\nwg0 (wireguard)\n== tables\n', text)

    def test_other_connections_and_a_failed_read_still_count(self):
        self.prepared()
        self.save('prepared here')
        f = self.t / 'hoststate/rocky/nmcli'
        good = f.read_text()
        for text, why in ((good.replace('9-9-9', '9-9-8'), r'(?m)^rocky: > lan:9-9-8$'), (''.join(l for l in good.splitlines(True) if not l.startswith('wg0')), r'(?m)^rocky: < wg0 \(wireguard\)$'),
                          (good + 'lo2:UUID1:loopback:/run/x\n', r'(?m)^rocky: > lo2 \(loopback\)$'),
                          (good + 'wg1:8-8-8:wireguard:/etc/NetworkManager/system-connections/wg1.nmconnection\n', r'(?m)^rocky: > wg1:8-8-8$')):
            with self.subTest(why):
                self.back('prepared here')
                f.write_text(text)
                p = self.act('cleanup', '--apply')
                self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT STOP cleanup'), p.stdout + p.stderr)
                self.assertRegex(p.stdout, why)
        self.back('prepared here')
        f.write_text('FAILED\n')
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (1, 'RESULT STOP cleanup'), p.stdout + p.stderr)
        self.assertIn('the state after was not read', p.stdout)

    # --- 2. the commands that are printed -------------------------------------------------

    def run_it(self, command):
        """As a person does: pasted, in another directory. The driver itself must have begun."""
        p = subprocess.run(['/bin/bash', '-c', command], cwd='/', env=self.env, capture_output=True, text=True, stdin=subprocess.DEVNULL)
        self.assertNotIn(p.returncode, (126, 127), command + '\n' + p.stderr)
        self.assertNotRegex(p.stderr, r'(?m)Permission denied|^#')
        return p

    def test_the_printed_way_out_runs(self):
        self.says('prep-net', 'REFUSED no card')
        p = self.act('prepare', '--apply')
        command = re.search(r'The one command: (.*)$', p.last).group(1)
        self.assertFalse((self.e / 'reviewed/tools/lab/canary-window.sh').stat().st_mode & 0o111)  # so the word bash is needed
        p = self.run_it(command)
        self.assertEqual((p.returncode, p.stdout.splitlines()[-1][:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)

    def test_what_plan_and_owed_print_runs(self):
        self.prepared()
        p = subprocess.run(['bash', str(self.repo / 'tools/lab/fence-window.sh'), 'owed'], env=self.env, capture_output=True, text=True)
        command = re.search(r'(?m)^OWES CLEANUP .*\): (.*)$', p.stdout).group(1)
        p = self.run_it(command)
        self.assertEqual(p.stdout.splitlines()[-1][:19], 'RESULT PASS cleanup', p.stdout + p.stderr)

    def test_every_command_of_the_driver_runs(self):
        """Every place that prints one takes it from cmd_of or way_out, and each of these commands starts the driver."""
        made = set()
        for name in DRIVER:
            text = (HERE / name).read_text()
            for line in text.splitlines():
                if re.search(r'\b(say|die|echo|printf)\b', line) and not line.lstrip().startswith(('#', 'cmd_of()')):
                    self.assertNotRegex(line, r'\$\{?CANARY_SELF', name)
                    self.assertNotRegex(line, r'canary-window\.sh (?!cannot)[a-z]+ --run', name)
            made |= set(re.findall(r"\$\(cmd_of ('[^']*'|\w+)( --apply)?\)", text))
        self.assertGreater(len(made), 8)
        self.prepared()
        for action, apply in sorted(made):
            action = action.strip("'")
            with self.subTest(action + apply):
                p = subprocess.run(['bash', '-c', '. "$1"; RUN=$2 E=$3; cmd_of "$4" $5', 'x', str(self.e / 'reviewed/tools/lab/canary-window.sh'), RUN, str(self.e), action, apply.strip()],
                                   env=self.env, capture_output=True, text=True)
                self.assertEqual(shlex.split(p.stdout)[:3], ['bash', str(self.e / 'reviewed/tools/lab/canary-window.sh'), action.split()[0]], p.stderr)
                p = self.run_it(p.stdout)
                self.assertRegex(p.stdout + p.stderr, r'(?m)^(RESULT|REFUSED|FAIL|STOP) ')

    # --- 3. the hosts' tools ---------------------------------------------------------------

    def test_a_missing_tool_is_found_before_anything_is_made(self):
        for key, name in (('rocky-tools', 'socat'), ('f3-tools', 'netstat')):
            with self.subTest(key):
                self.good(key)
                self.change(key, 'ok %s\n' % name, 'MISSING %s\n' % name)
                now = self.hosts_now()
                p = self.act('prepare', '--apply')
                self.assertEqual((p.returncode, p.changing), (1, []), p.stdout + p.stderr)
                self.assertRegex(p.stdout, r'(?m)^B12 NOT TRUE\n  B12: .*%s' % name)
                self.assertEqual(self.hosts_now(), now)
                self.change(key, 'ok %s\n' % name, '')  # not answered: not known, so not true
                self.assertRegex(self.act('check').stdout, r'(?m)^B12 NOT TRUE\n  B12: .*%s' % name)
                self.good(key)

    def lists(self):
        text = (HERE / 'canary-window.sh').read_text()
        return {h: re.search(r"(?m)^NEEDS_%s='([^']*)'$" % h.upper(), text)[1].split() for h in ('f3', 'rocky')}

    def test_the_lists_hold_every_tool_that_a_step_uses(self):
        """Each word in what runs on a host that is a system's command. COMMANDS is the scan's own dictionary:
        a program that it does not know is not seen, so a new one is added to it with its first use."""
        for host, files in ON.items():
            have, used = set(self.lists()[host]), {}
            for name, text in [(n, (HERE / n).read_text()) for n in files] + [('the driver', driver_texts(TEXTS[host]))]:
                for w in words(text) & COMMANDS:
                    used.setdefault(w, []).append(name)
            missing = {w: f for w, f in used.items() if w not in have and w not in NOT_ASKED[host]}
            self.assertEqual(missing, {}, host)
            self.assertGreater(len(used), 20)
        self.assertIn('socat', self.lists()['rocky'])

    def test_the_question_itself(self):
        """The real text, in a shell: what is there is ok, what is not is MISSING; the rehearsal's played commands count as there."""
        text = subprocess.run(['bash', '-c', '. "$1"; T_LIST="sh no-such-tool vm zrepl"; tools_text f3 "$T_LIST"', 'x', str(HERE / 'canary-window.sh')],
                              env=self.env, capture_output=True, text=True).stdout
        for before, want in (('', 'MISSING'), (canary_rehearse.PRELUDE, 'ok')):
            p = subprocess.run(['sh', '-s'], input=before + text, capture_output=True, text=True, env={'PATH': '/usr/bin:/bin'})
            self.assertEqual(p.stdout.splitlines(), ['== tools', 'ok sh', 'MISSING no-such-tool', want + ' vm', want + ' zrepl', '== end'], p.stderr)

    # --- 4. a host that never had a run -----------------------------------------------------

    def test_a_host_without_the_folder_of_all_runs(self):
        for host in cs.STATE:
            (self.t / (host + 'root') / 'var/tmp/hfs-nfs7-keep').rmdir()
        self.prepared()
        for host in cs.STATE:
            self.assertTrue((self.t / (host + 'root') / 'var/tmp/hfs-nfs7-keep').is_dir())
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)

    def test_a_name_in_that_folder_is_still_a_difference(self):
        self.prepared()
        (self.t / 'rockyroot/var/tmp/hfs-nfs7-keep/other').mkdir()
        p = self.act('cleanup', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertIn('rocky: > hfs-nfs7-keep/other', p.stdout)

    # --- 5. the room that comes back late -----------------------------------------------------

    LATE = 'FAIL zroot/hfs-canary/x uses 8388609 bytes although /x looks empty: after files were removed ZFS follows some seconds later, else a person looks'

    def test_a_refusal_that_is_waited_out_is_no_stop(self):
        self.prepared()
        self.says('ds-destroy', self.LATE)
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)
        self.assertNotRegex(p.stdout, '(?m)^STOP')
        self.assertRegex(p.stdout, r'(?m)^WAIT undo-dataset: .*nobody has to act')

    def test_the_last_try_is_one(self):
        self.prepared()
        self.says('ds-destroy', self.LATE, once=False)
        p = self.act('cleanup', '--apply')
        self.assertEqual(p.returncode, 1)
        self.assertEqual((len(re.findall('(?m)^WAIT undo-dataset', p.stdout)), len(re.findall('(?m)^STOP undo-dataset', p.stdout))), (5, 1))
        self.assertIn('looks empty', p.stdout)


# What runs on each host: the tools, and the driver's own texts.
ON = {'f3': ('nfs7-net.sh', 'nfs7-jail.sh', 'nfs7-serve.sh', 'canary-dataset.sh', 'canary-watch.sh', 'canary-fail.sh', 'guestgate-f3.sh', 'vms.sh'),
      'rocky': ('nfs7-rocky.sh', 'nfs7-client.sh', 'canary-load.sh', 'guestgate-rocky.sh', 'rocky-iormesh-check.sh')}
BOTH = ('T_HEAD', 'T_VAR_TMP', 'T_CALLS', 'T_SUMS', 'T_VOLUME', 'T_FETCH', 'T_REMOVE', 'KEEP_READ')
TEXTS = {'f3': ('F3_FIRST', 'F3_MORE', 'T_STATE_F3', 'T_DATASETS', 'T_USE', 'T_VMCALLS') + BOTH, 'rocky': ('T_STATE_ROCKY', 'T_BOOT') + BOTH}
COMMANDS = set('''auditctl ausearch awk base64 basename bash bc bhyvectl camcontrol cat chcon chmod chown cmp comm cp crictl curl cut daemon date dd df
    diff dirname dmesg dnf doas dracut env exportfs file find findmnt flock fold fstat fuser getenforce getent grep head hostname id ifconfig install ip
    jail jexec jls join journalctl jq kldload kldstat kill killall kubectl ldd ln lockf logger losetup ls lsblk lsinitrd lsmod lsof mkdir mkfifo mknod
    mktemp modprobe mount mountpoint mv nc needs-restarting netstat nfsstat nft nl nmcli nohup nproc nsenter ntpdate od openssl paste perl pfctl pgrep
    ping pkill podman procstat ps pv python3 readlink realpath rm rmdir rpcinfo rpm rsync runuser sed seq service setfacl setsid sh sha256 sha256sum
    showmount shutdown shuf sleep socat sockstat sort split ss stat stdbuf strace strings sudo swapinfo swapoff swapon sync sysctl sysrc systemctl
    systemd-inhibit systemd-run tac tail tar tcpdump tee timeout touch tr truncate tty udevadm umount uname uniq unlink unshare uptime uuidgen vm w wc
    wg who xargs xxd zfs zpool zrepl'''.split())
# Used by an action that no canary takes, or only a word there; or its absence is that text's own business.
NOT_ASKED = {
    'f3': {'sha256sum': 'only where there is no sha256', 'diff': 'nic-apply', 'cp': 'nic-apply', 'mountpoint': 'the property', 'w': 'a variable',
           'procstat': 'the fault stop of a guest', 'stat': 'the fault stop of a guest', 'lockf': 'the fault stop of a guest', 'ssh': 'on this machine',
           'doas': 'every call begins with it', 'install': 'a word', 'sync': 'the property, a word'},
    'rocky': {'dnf': 'prep-packages', 'needs-restarting': 'prep-packages', 'install': 'lan-pin and a word of dnf', 'dracut': 'a word of lan-pin',
              'lsinitrd': 'recorded, not judged (|| true)', 'ausearch': 'the gate', 'auditctl': 'the gate', 'podman': 'the gate', 'dd': 'the gate',
              'paste': 'the gate', 'getenforce': 'the gate', 'wg': 'a variable', 'ss': 'prep-packages', 'file': 'a variable', 'w': 'a variable',
              'zfs': 'a pattern for ps', 'sha256': 'then sha256sum'},
}


def words(text):
    """Every word outside a comment and a message that could be a command."""
    text = re.sub(r'(?m)(^|\s)#.*$', '', text)
    text = re.sub(r"""(?m)^(.*?)\b(say|fail|refuse|die|not_known|want|echo|printf) ("(?:[^"\\]|\\.)*"|'[^']*')""", r'\1Q', text)
    return set(re.findall(r"""(?<![\w./=:$-])([a-z][a-z0-9-]*)(?=[\s;)|&<>"']|$)""", text))


def driver_texts(names):
    """The driver's own texts for a host: NAME='...'."""
    whole = '\n'.join((HERE / n).read_text() for n in DRIVER)
    return '\n'.join(re.search(r"(?m)^%s='([^']*)'" % n, whole)[1] for n in names)


if __name__ == '__main__':
    unittest.main()
