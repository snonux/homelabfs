"""Independent review of evidence_scrub.py, first look. Every value here is made up; none is from a run.

    python3 -B -m unittest discover -s tools/lab -p 'test_evidence_scrub_review1.py' -v

E1 to E10 are the numbers of the conditions in REVIEW-evidence-scrub.md. All of
them were open when these tests were written, and each test failed then.
"""
from pathlib import Path
from unittest import mock
import contextlib
import io
import json
import os
import random
import re
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import time
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import evidence_scrub as scrub  # noqa: E402

TOOL = Path(scrub.__file__).resolve()
MAC = '02:00:5e:10:0a:0b'
UUID = '11112222-3333-4444-8555-666677778888'
ID32 = '0123456789abcdef0123456789abcdef'
SERIAL = 'MADEUP7X001'


def cleaned(*texts):
    """What the tool makes of these files, without a disk."""
    s = scrub.Scrubber()
    entries = [scrub.Entry('f%d' % i, '', t) for i, t in enumerate(texts)]
    scrub.examine(entries, s)
    out = [s.replace(e.text, e.spans) for e in entries]
    return out if len(out) > 1 else out[0]


class Text(unittest.TestCase):
    def gone(self, cases):
        for name, text, value in cases:
            with self.subTest(name):
                self.assertNotIn(value, cleaned(text))

    def test_forms_that_it_sees(self):
        self.gone((
            ('arp', '? (10.1.1.1) at %s on vm0 expires in 9 seconds [ethernet]' % MAC, MAC),
            ('ip link', 'link/ether %s brd ff:ff:ff:ff:ff:ff' % MAC, MAC),
            ('vm-bhyve log', '[net0:virtio-net,tap0,mac=%s]' % MAC, MAC),
            ('vm-bhyve config', 'network0_mac="%s"' % MAC, MAC),
            ('a word before _', 'net0_%s_x' % MAC, MAC),
            ('all of an IPv6 address', 'fe80:0000:0000:0000:0000:5eff:fe10:0a0b', '5eff'),
            ('Linux bridge, when the address stands elsewhere', '%s 8000.02005e100a0b' % MAC, '02005e100a0b'),
            ('UUID in braces', '{%s}' % UUID.upper(), UUID.upper()),
            ('UUID in a unit', 'vol-%s.mount' % UUID, UUID),
            ('dmesg of a disk', 'nda0: <Make SSD 4L2Q %s>\nnda0: Serial Number %s' % (SERIAL, SERIAL), SERIAL),
            ('zdb', "path: '/dev/diskid/DISK-%sp3'\ndevid: 'ata-Make_%s-part1'" % (SERIAL, SERIAL), SERIAL),
            ('bhyve configuration', 'system.serial_number=%s\npci.0.3.0.ser=%s' % (SERIAL, SERIAL), SERIAL),
            ('smartctl', 'LU WWN Device Id: 5 002538 e40abcdef', 'e40abcdef')))

    def test_a_value_beside_a_letter(self):
        """E1: a letter or digit beside the value hides it. Go's JSON writes < as \\u003c."""
        self.gone([(name, text, value) for value in (MAC, UUID) for name, text in (
            ('Go JSON', '{"line":"\\u003c%s\\u003e"}' % value),
            ('an escaped quote', '\\u0022%s\\u0022' % value),
            ('a word before', 'tap%s up' % value))]
            + [('Go JSON of usbconfig', 'iSerialNumber = 0x0003  \\u003c%s\\u003e' % SERIAL, SERIAL),
               ('an option', 'bhyve -U%s vm' % UUID, UUID),
               ('a partition behind', '/dev/x/%sp1' % UUID, UUID)])

    def test_a_value_beside_a_colour(self):
        """E1: a colour ends in m. By a later decision such a file is refused."""
        for value in (MAC, UUID):
            for text in ('\x1b[32m%s\x1b[0m', '\\u001b[32m%s\\u001b[0m'):
                with self.subTest(text), self.assertRaises(scrub.Refused):
                    cleaned(text % value)

    def test_check_prints_a_value_beside_a_letter(self):
        """E1: what it does not see in a file's name, it prints."""
        d = Path(tempfile.mkdtemp(prefix='scrub-'))
        self.addCleanup(shutil.rmtree, d)
        (d / ('tap%s.txt' % MAC)).write_text('ether 02:00:5e:10:0a:0c\n')
        with contextlib.redirect_stdout(io.StringIO()) as out:
            scrub.main([str(d), '--check'])
        self.assertNotIn(MAC, out.getvalue())

    def test_a_serial_number_behind_other_labels(self):
        """E2."""
        wwn = '5002538e40abcdef'
        self.gone((
            ('lsblk --json, nvme list -o json', '"serial": "%s", "size": 1' % SERIAL, SERIAL),
            ('lsblk -P', 'NAME="sda" SERIAL="%s"' % SERIAL, SERIAL),
            ('geom confxml', '<config><ident>%s</ident></config>' % SERIAL, SERIAL),
            ('geom confxml, lunid', '<lunid>%s</lunid>' % wwn, wwn),
            ('geom as JSON', '"ident": "%s"' % SERIAL, SERIAL),
            ('bhyve -s', '-s 3,virtio-blk,/x,ser=%s' % SERIAL, SERIAL),
            ('sysctl of a USB device', 'dev.umass.0.%%pnpinfo: vendor=0x1 sernum="%s" release=0x1' % SERIAL, SERIAL),
            ('kernel, USB stick', 'da0: <Make Disk> SN:%s' % SERIAL, SERIAL),
            ('udevadm', 'E: ID_SERIAL_SHORT=%s' % SERIAL, SERIAL),
            ('by-id', '/dev/disk/by-id/ata-Make_Disk_%s-part3' % SERIAL, SERIAL),
            ('by-id, wwn', '/dev/disk/by-id/wwn-0x%s' % wwn, wwn),
            ('nvme id-ctrl', 'sn        : %s' % SERIAL, SERIAL)))

    def test_the_machine_id_where_the_boot_loader_and_the_journal_print_it(self):
        """E3: the first two are in the evidence of runs in this repository."""
        self.gone((
            ('grub entry', 'saved_entry=%s-5.14.0-1.el9.x86_64' % ID32, ID32),
            ('rescue kernel', '/boot/vmlinuz-0-rescue-%s' % ID32, ID32),
            ('journal files', '/var/log/journal/%s/system.journal' % ID32, ID32),
            ('journalctl', '-- Boot %s --' % ID32, ID32)))

    def test_two_disks_never_get_one_word(self):
        """E4: P123 and S123 at the end count as a partition, for the pattern does not look at the case."""
        a, b = cleaned('diskid/DISK-MADEUPS123', 'diskid/DISK-MADEUPS456')
        self.assertNotEqual(re.search(r'SERIAL-\d+', a).group(), re.search(r'SERIAL-\d+', b).group())

    def test_no_rest_of_such_a_serial_number_stays(self):
        """E4."""
        self.assertEqual(cleaned('diskid/DISK-MADEUPS123'), 'diskid/DISK-SERIAL-1')

    def test_two_serial_numbers_that_differ_in_case(self):
        """E4: where they have no label both get the word of the last."""
        _, a, b = cleaned('Serial Number: AbCdEf12\nSerial Number: aBcDeF12\n', 'x AbCdEf12 y', 'x aBcDeF12 y')
        self.assertNotEqual(a, b)

    def test_other_values_that_are_near_each_other(self):
        for a, b in ((MAC, '02:00:5e:10:0a:1b'), ('2:0:5e:1:0:ab', '2:0:5e:10:0:ab'), ('fe80::5eff:fe10:a0b', 'fe80::200:5eff:fe10:a0b'),
                     (UUID, UUID[:-1] + '9'), ('/home/anna', '/home/anna2'), ('10.1.1.1', '10.1.1.11'), ('ident: AB12', 'ident: AB123')):
            with self.subTest(a=a):
                self.assertNotEqual(*cleaned(a, b))

    def test_one_value_in_two_spellings(self):
        """E5."""
        for name, a, b in (
                ('WWN with 0x', 'WWN: 5002538e40abcdef', 'WWN: 0x5002538e40abcdef'),
                ('WWN of smartctl', 'WWN: 5002538e40abcdef', 'LU WWN Device Id: 5 002538 e40abcdef'),
                ('lunid in upper case', '  lunid: 5002538e40abcdef', '  lunid: 5002538E40ABCDEF'),
                ('address and port', MAC, MAC + ':22'),
                ('home and snapshot', '/home/anna', '/home/anna@snap')):
            with self.subTest(name):
                self.assertEqual(*[re.search(r'[A-Z]+-\d+', t).group() for t in cleaned(a, b)])

    def test_what_stands_behind_a_labelled_value_stays(self):
        """E6: without quotes the value goes to the end of the line."""
        for text, rest in (
                ('Serial Number: %s, firmware 1.2, 500107862016 bytes' % SERIAL, 'firmware 1.2, 500107862016 bytes'),
                ('serial-number=%s,size=4096' % SERIAL, 'size=4096'),
                ('smbios.system.serial=%s hw.physmem=17179869184' % SERIAL, 'hw.physmem=17179869184')):
            with self.subTest(rest):
                self.assertIn(rest, cleaned(text))

    def test_json_stays_json(self):
        """E6: a serial number that JSON writes as a number."""
        json.loads(cleaned('{"serial_number": 1234567890123, "errors": 0}'))

    def test_a_counter_that_equals_a_serial_number(self):
        """E7: a serial number of digits only, or one like a short commit, is replaced everywhere it stands."""
        got = cleaned('Serial Number: 20120501\n', 'bytes=20120501\n')[1]
        self.assertEqual(got, 'bytes=20120501\n')

    def test_a_date_with_dashes_is_no_address(self):
        """E7."""
        self.assertEqual(cleaned('run-26-12-25-10-11-12\n'), 'run-26-12-25-10-11-12\n')

    def test_what_only_looks_like_a_value(self):
        text = ('commit 0123456789abcdef0123456789abcdef01234567 sha256:%s\nmd5 %s\n2026-12-25-10-11-12 10:11:12.123456 0000:00:1f.2\n'
                '-s 0:0,hostbridge -s 31:0,lpc 9 of 02005e100a0b bytes\nguid: 12345678901234567890 txg 12345678\n' % (ID32 * 2, ID32))
        self.assertEqual(cleaned(text), text)

    def test_a_value_cut_by_a_line_end(self):
        """E8: neither replaced nor said, and the head does not name it."""
        self.gone((('address', 'ether 02:00:5e:10:\n0a:0b\n', '02:00:5e:10'), ('UUID', UUID[:19] + '\n' + UUID[19:], UUID[:19]),
                   ('serial number', 'Serial Number:\n    %s\n' % SERIAL, SERIAL), ('rest of a serial number', 'Serial Number: MADEUP\n7X0012345\n', '7X0012345')))

    def test_a_second_run_changes_nothing(self):
        """Values and labels glued at random. Where the tool would refuse, it writes nothing at all."""
        parts = [MAC, UUID, SERIAL, 'Serial Number: ', 'serial number  ', 'ident: ', 'DISK-', 'p1', ' ', '\n', '\\n', '"', '\\"', ':', '-', '.', 'x', '0', '_', '/',
                 '/home/', 'anna', '10.1.1.1', 'wwn: ', '\t# Disk ident.', '<', ',', '%20', 'MAC-1', 'SERIAL-1', 'HOME-2', 'fe80::5eff:fe10:a0b', '0200.5e10.0a0b', 'enx']
        r, refused = random.Random(3), 0
        for _ in range(20000):
            text = ''.join(r.choice(parts) for _ in range(r.randint(2, 7)))
            once = cleaned(text)
            if scrub.Scrubber().find(once):
                refused += 1
            else:
                self.assertEqual(cleaned(once), once, repr(text))
        self.assertLess(refused, 1000)


class Files(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='scrub-'))
        self.addCleanup(self.away)
        self.d = self.t / 'run'
        self.d.mkdir()

    def away(self):
        for p in self.t.rglob('*'):
            if p.is_dir() and not p.is_symlink():
                p.chmod(0o700)
        shutil.rmtree(self.t)

    def tool(self, *args, timeout=60):
        return subprocess.run([sys.executable, '-B', str(TOOL), str(self.d), *args], capture_output=True, text=True, timeout=timeout)

    def main(self):
        with contextlib.redirect_stdout(io.StringIO()) as out:
            rc = scrub.main([str(self.d)])
        return rc, out.getvalue()

    def test_a_read_only_file(self):
        (self.d / 'a').write_text(MAC)
        (self.d / 'a').chmod(0o400)
        self.assertEqual(self.tool().returncode, 0)
        self.assertEqual(((self.d / 'a').read_text(), stat.S_IMODE((self.d / 'a').stat().st_mode)), ('MAC-1', 0o400))

    @unittest.skipIf(os.geteuid() == 0, 'root may write there')
    def test_one_folder_that_is_read_only(self):
        for n in ('a', 'b'):
            (self.d / n).mkdir()
            (self.d / n / 'f').write_text(MAC)
        (self.d / 'b').chmod(0o500)
        p = self.tool()
        self.assertEqual((p.returncode, 'nothing was changed' in p.stdout), (2, True), p.stdout + p.stderr)
        self.assertEqual([[(x.name, x.read_text()) for x in (self.d / n).iterdir()] for n in ('a', 'b')], [[('f', MAC)]] * 2)

    @unittest.skipIf(os.geteuid() == 0, 'root may read it')
    def test_a_file_that_cannot_be_read_is_never_called_clean(self):
        (self.d / 'a').write_text(MAC)
        (self.d / 'a').chmod(0)
        for args in ((), ('--check',)):
            self.assertEqual(self.tool(*args).returncode, 2)

    def test_names_that_are_no_text(self):
        for n in (b'\xff\xfe\n%s', b'\xe9-02-00-5e-10-0a-0b'):
            (Path(os.fsdecode(os.path.join(os.fsencode(self.d), n)))).write_bytes(b'\xff ' + MAC.encode() + b'\r')
        p = self.tool('--check')
        self.assertEqual((p.returncode, p.stderr), (1, ''))
        self.assertNotIn('02-00', p.stdout)
        self.assertEqual(self.tool().stderr, '')
        self.assertEqual({x.read_bytes() for x in self.d.iterdir()}, {b'\xff MAC-1\r'})

    def test_two_names_of_one_file(self):
        (self.d / 'a').write_text(MAC)
        os.link(self.d / 'a', self.d / 'b')
        self.assertEqual(self.tool().returncode, 0)
        self.assertEqual([(self.d / n).read_text() for n in 'ab'], ['MAC-1'] * 2)

    def test_a_file_and_a_folder_that_become_links_while_it_runs(self):
        out = self.t / 'out'
        out.mkdir()
        (out / 'f').write_text('outside')
        for what in ('file', 'folder'):
            with self.subTest(what):
                sub = self.d / what
                sub.mkdir()
                (sub / 'f').write_text(MAC)
                real = scrub.examine

                def late(*args):
                    result = real(*args)
                    if what == 'file':
                        (sub / 'f').unlink()
                        (sub / 'f').symlink_to(out / 'f')
                    else:
                        sub.rename(self.t / 'moved')
                        sub.symlink_to(out)
                    return result
                with mock.patch.object(scrub, 'examine', late):
                    self.assertEqual(self.main()[0], 2)
                self.assertEqual([(x.name, x.read_text()) for x in out.iterdir()], [('f', 'outside')])
                shutil.rmtree(sub) if what == 'file' else sub.unlink()

    def test_a_file_that_changes_while_the_names_are_put_right(self):
        """E9: all files are compared first and renamed after that. What b gets in between is lost."""
        (self.d / 'a').write_text(MAC)
        (self.d / 'b').write_text(MAC)
        real = os.rename

        def late(new, name, **kw):
            if name == 'a':
                with open(self.d / 'b', 'a') as f:
                    f.write(' the last line of the run')
            return real(new, name, **kw)
        with mock.patch.object(scrub.os, 'rename', late):
            self.main()
        self.assertIn('the last line of the run', (self.d / 'b').read_text())

    def killed(self, call, n):
        """SIGKILL at the Nth CALL."""
        code = ('import os, sys, signal; sys.path.insert(0, %r); import evidence_scrub as s\nreal, seen = os.%s, []\n'
                'def f(*a, **k):\n    seen.append(1)\n    if len(seen) == %d: os.kill(os.getpid(), signal.SIGKILL)\n    return real(*a, **k)\n'
                'os.%s = f\nsys.exit(s.main([%r]))' % (str(TOOL.parent), call, n, call, str(self.d)))
        self.assertEqual(subprocess.run([sys.executable, '-B', '-c', code]).returncode, -signal.SIGKILL)

    def test_a_kill_leaves_each_file_whole(self):
        for call, n in (('fsync', 1), ('fsync', 3), ('fchmod', 2), ('rename', 1), ('rename', 2), ('rename', 3)):
            with self.subTest(call=call, n=n):
                shutil.rmtree(self.d)
                self.d.mkdir()
                for name in 'abc':
                    (self.d / name).write_text(name + ' ' + MAC)
                self.killed(call, n)
                for name in 'abc':
                    self.assertIn((self.d / name).read_text(), (name + ' ' + MAC, name + ' MAC-1'))

    def test_what_a_kill_leaves_behind(self):
        """E9: the new files beside the old ones stay, and the next run takes them for evidence."""
        for name in 'abc':
            (self.d / name).write_text(MAC)
        self.killed('rename', 1)
        p = self.tool()
        self.assertTrue(p.returncode == 2 or sorted(x.name for x in self.d.iterdir()) == ['a', 'b', 'c'], p.stdout)

    def test_the_run_after_a_cut(self):
        """E9: a is cleaned, b and c are not. A second run would give one address two words for good:
        it refuses, changes nothing, and says to start from a new copy, as the review's cure asks."""
        for name in 'abc':
            (self.d / name).write_text(MAC)
        self.killed('rename', 2)
        before = {x.name: x.read_text() for x in self.d.iterdir()}
        p = self.tool()
        self.assertEqual((p.returncode, 'from a new copy of the raw evidence' in p.stdout), (2, True), p.stdout)
        self.assertEqual({x.name: x.read_text() for x in self.d.iterdir()}, before)

    def test_a_failure_among_the_renames_is_noticed_by_the_next_run(self):
        for name in 'abc':
            (self.d / name).write_text(MAC)
        real = os.rename

        def broken(new, name, **kw):
            if name != 'a':
                raise OSError(5, 'Input/output error')
            return real(new, name, **kw)
        with mock.patch.object(scrub.os, 'rename', broken):
            rc, out = self.main()
        self.assertEqual((rc, '1 of 3 files are cleaned already' in out), (2, True), out)
        self.assertEqual(self.tool().returncode, 2)

    def test_a_large_file(self):
        (self.d / 'a').write_text('one line of some words and numbers 12345\n' * 100000 + MAC + '\n')
        self.assertEqual(self.tool().returncode, 0)
        self.assertTrue((self.d / 'a').read_text().endswith('12345\nMAC-1\n'))

    def test_check_of_a_large_log(self):
        """E10: for each value --check counts the lines from the start of the file: 2 MB with 40 000 addresses take over 10 s, 4 MB over a minute; cleaning is fast."""
        (self.d / 'a').write_text(('at %s on vm0 and some more words behind it\n' % MAC) * 40000)
        began = time.monotonic()
        try:
            self.tool('--check', timeout=10)
        except subprocess.TimeoutExpired:
            self.fail('not done after %d s' % (time.monotonic() - began))


if __name__ == '__main__':
    unittest.main()
