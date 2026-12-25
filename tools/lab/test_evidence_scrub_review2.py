"""Independent review of evidence_scrub.py, second look (864d5d70). Every value here is made up; none is from a run.

    python3 -B -m unittest discover -s tools/lab -p 'test_evidence_scrub_review2.py' -v

F1 to F6 are the numbers of the conditions in REVIEW-evidence-scrub.md, part 2. All of
them were open when these tests were written, and each test failed then.
"""
from pathlib import Path
import contextlib
import hashlib
import io
import json
import re
import shutil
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
SERIAL = 'MADEUP7X001'


def scanned(*texts):
    """(the cleaned text, the kinds to look at) of each file, without a disk."""
    s = scrub.Scrubber()
    entries = [scrub.Entry('f%d' % i, '', t) for i, t in enumerate(texts)]
    scrub.examine(entries, s)
    return [(s.replace(e.text, e.spans), [x[2] for x in e.looks]) for e in entries]


class Text(unittest.TestCase):
    def test_a_disk_s_name_that_ends_in_a_line(self):
        """F1: the program ends with a traceback and exit 1, the number that also means "cleaned, look at this". Nothing was cleaned."""
        for text in ('/dev/disk/by-id/ata-Make_', 'by-id/usb-Make_Disk__\n', 'ID_SERIAL=Make_\n', 'ata-Make_Disk_ ...'):
            with self.subTest(text):
                scanned(text)

    def test_an_address_in_other_dress(self):
        """F2: neither replaced nor named, and the head says nothing of it."""
        for name, text in (('nmcli -t', 'GENERAL.HWADDR:' + MAC.replace(':', '\\:')), ('underscores', 'arp_' + MAC.replace(':', '_') + '.txt'),
                           ('blanks', 'ether ' + MAC.replace(':', ' ')),
                           ('UUID with underscores', 'vol_' + UUID.replace('-', '_'))):
            with self.subTest(name):
                got, looks = scanned(text)[0]
                self.assertTrue(got != text or looks, got)

    def test_an_address_with_a_colour_inside(self):
        """F2, as grep --color writes it. By a later decision such a file is refused."""
        with self.assertRaises(scrub.Refused):
            scanned('02:00:\x1b[01;31m\x1b[K5e\x1b[m\x1b[K:10:0a:0b')

    def test_a_value_that_is_only_begun_or_cut_twice(self):
        """F2: ps and tables cut without a next line. The head names only the serial number."""
        for name, text in (('UUID without its end', 'uuid ' + UUID[:-4]), ('five octets', 'ether ' + MAC[:14]), ('in a table', '| %s |\n| %s |' % (UUID[:19], UUID[19:])),
                           ('three lines', '%s\n%s\n%s' % (UUID[:9], UUID[9:19], UUID[19:]))):
            with self.subTest(name):
                got, looks = scanned(text)[0]
                self.assertTrue(got != text or looks, got)

    def test_no_part_of_a_disk_s_number_stays_unsaid(self):
        """F3."""
        for text, rest in (('diskid/DISK-AB%2FCD12', 'CD12'), ('diskid/DISK-MADEUP:77', '77'), ('smbios.system.serial="AB\\"CD12"', 'CD12'), ('Serial Number: AB12<CD34>', 'CD34')):
            with self.subTest(text):
                got, looks = scanned(text)[0]
                self.assertTrue(rest not in got or looks, got)

    def test_what_is_lost_behind_a_label_is_said(self):
        """F4: columns behind the value go with it, and no "look at this" says so."""
        for text, rest in (('Serial Number: %s 5400 RPM' % SERIAL, '5400 RPM'), ('serial number  %s    512' % SERIAL, '512'),
                           ('WWN: 5002538e40abcdef 500107862016 512', '500107862016'), ('Serial Number: %s 2026-12-25T10:11:12Z OK' % SERIAL, '10:11:12')):
            with self.subTest(text):
                got, looks = scanned(text)[0]
                self.assertTrue(rest in got or looks, got)

    def test_forms_that_hold(self):
        for text, want in (
                ("{'serial_number': 1234567890123, 'x': 1}", "{'serial_number': 'SERIAL-1', 'x': 1}"),
                ('Serial Number: AB12|512|9', 'Serial Number: SERIAL-1|512|9'),
                ('%s-%s' % (MAC, MAC), 'MAC-1-MAC-1'),
                ('tap5:%s' % MAC, 'tap5:MAC-1'),
                ('%s %s:22' % (MAC, MAC), 'MAC-1 MAC-1:22'),
                ('home/anna /srv/home/anna /home/anna', 'HOME-1 /srv/HOME-1 HOME-1'),
                ('\\/home\\/anna', 'HOME-1'),
                ('DISK-MADE%2520X1p1', 'DISK-SERIAL-1p1')):
            with self.subTest(text):
                self.assertEqual(scanned(text)[0][0], want)

    def test_json_in_json_stays_json(self):
        inner = json.dumps({'serial_number': 123456789, 'wwn': 5002538840000001, 'n': 5, 'mac': MAC})
        got = json.loads(json.loads(scanned(json.dumps({'m': inner}))[0][0])['m'])
        self.assertEqual((got['n'], got['mac']), (5, 'MAC-1'))
        self.assertRegex(got['serial_number'], r'^SERIAL-\d$')

    def test_a_seventh_part_is_replaced_and_named(self):
        got, looks = scanned(MAC + ':ab')[0]
        self.assertEqual((got, looks), ('MAC-1', ['MAC']))

    def test_a_seventh_part_of_digits_can_be_the_address_s_own(self):
        """F3: vlan 5 before an address that ends in 11: the word takes the vlan, and the 11 stays. It is named, but can be left out as well."""
        self.assertNotIn('11', scanned('vlan_5:02:00:5e:10:0a:11')[0][0])

    def test_long_lines_do_not_hold_it_up(self):
        began = time.monotonic()
        scanned('x' + ' ' * 100000 + 'y', 'ab' * 200000, 'ab:' * 60000, '\\' * 100000 + 'z', 'serial number' + ' ' * 50000 + 'y', '_a' * 100000)
        self.assertLess(time.monotonic() - began, 30)


class Printed(unittest.TestCase):
    def setUp(self):
        self.d = Path(tempfile.mkdtemp(prefix='scrub-'))
        self.addCleanup(shutil.rmtree, self.d)

    def check(self, *args):
        with contextlib.redirect_stdout(io.StringIO()) as out, contextlib.redirect_stderr(out):
            with contextlib.suppress(SystemExit):
                scrub.main([str(self.d), '--check', *args])
        return out.getvalue()

    def names(self, names, values):
        for n in names:
            p = self.d / n
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_text('10.1.1.1\n')
        out = self.check()
        self.assertEqual(out.count(': ADDR\n'), len(names), out)
        for v in values:
            self.assertNotIn(v, out)

    def test_names_of_files_and_folders(self):
        self.names(('tap%s.txt' % MAC, 'x%sy/f' % UUID, 'ata-Make_Disk_%s-part1.txt' % SERIAL, 'DISK-madeup12p1', 'home/anna/notes', '%s:ab' % MAC, 'a\n%s' % MAC),
                   (MAC, UUID, SERIAL, 'madeup12', 'anna'))

    def test_a_name_with_underscores(self):
        """F2: what is not seen is printed."""
        self.names(('arp_%s.txt' % MAC.replace(':', '_'),), (MAC.replace(':', '_'),))

    def test_an_argument_too_many(self):
        """F5: a shell pattern gives several names, and argparse prints those that it did not want."""
        self.assertNotIn(MAC, self.check('run-' + MAC))

    def test_a_crash_is_exit_2(self):
        """F1: with exit 1 a script goes on with evidence that was not touched."""
        (self.d / 'a').write_text('by-id/ata-Make_ \n%s\n' % MAC)
        p = subprocess.run([sys.executable, '-B', str(TOOL), str(self.d)], capture_output=True, text=True)
        self.assertNotIn(MAC, p.stdout + p.stderr)
        self.assertTrue(p.returncode == 2 or MAC not in (self.d / 'a').read_text(), p.stderr[-200:])

    def test_checksums_that_no_longer_fit_are_said(self):
        """F6: the evidence can hold a list of its own files' checksums. After the cleaning they are wrong, and nothing says so."""
        (self.d / 'a').write_text(MAC)
        (self.d / 'sums').write_text('%s  a\n' % hashlib.sha256(MAC.encode()).hexdigest())
        with contextlib.redirect_stdout(io.StringIO()) as out:
            scrub.main([str(self.d)])
        self.assertRegex(out.getvalue() + scrub.__doc__, r'(?i)checksum|sha-?256')

    def test_after_the_cleaning_it_says_the_same_and_changes_nothing(self):
        p = self.d / 'a'
        p.write_text('%s:ab\nSerial Number: %s and more\n1:2:3:4:5:6\n' % (MAC, SERIAL))
        with contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(scrub.main([str(self.d)]), 1)
        self.assertEqual(re.findall(r'a:(\d+): look', out.getvalue()), ['1', '2', '3'])
        text = p.read_text()
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(scrub.main([str(self.d)]), 1)  # what stays a guess is named again
        self.assertEqual(p.read_text(), text)


if __name__ == '__main__':
    unittest.main()
