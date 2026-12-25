"""Independent review of evidence_scrub.py, last look (3707f522). Every value here is made up; none is from a run.

    python3 -B -m unittest discover -s tools/lab -p 'test_evidence_scrub_review3.py' -v

What the head names as not seen need not be found. A test marked expectedFailure is a gap by
that measure; its number (G1 to G4) is the condition's in REVIEW-evidence-scrub.md, part 3.
"""
from pathlib import Path
from unittest import mock
import contextlib
import hashlib
import io
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import evidence_scrub as scrub  # noqa: E402
from test_evidence_scrub_review2 import MAC, SERIAL, UUID, scanned  # noqa: E402

gap = unittest.expectedFailure
TOOL = Path(scrub.__file__).resolve()
OFF = '\x1b[0m'


class Text(unittest.TestCase):
    @gap
    def test_a_short_label_and_a_quoted_value_with_a_blank(self):
        """G1: "serial" and "ser" take one word only, also inside quotes; the rest, or all of it, stays without a word."""
        for text, rest in (('"serial": "MADE7 X12"', 'X12'), ('"serial": "MADE 7X"', '7X'), ('SERIAL="AB CD 7"', 'CD 7'), ('"serial":"AB,12"', 'AB,12'),
                           ('ada0: Serial Number MADE 7X1', '7X1')):
            with self.subTest(text):
                got, looks = scanned(text)[0]
                self.assertTrue(rest not in got or looks, got)

    @gap
    def test_columns_behind_ident(self):
        """G2: F4 without its cure in one place, for geom's ident goes to the end of the line."""
        for rest in ('5400 RPM', '  512'):
            got, looks = scanned('  ident: %s %s' % (SERIAL, rest))[0]
            self.assertTrue(rest in got or looks, got)

    @gap
    def test_a_colour_behind_an_address_or_a_path(self):
        """G3: what follows the colour is read as a part of the value, is lost, and only a serial number is named for it."""
        for text, rest in (('10.1.1.1' + OFF + '5 ok', '5 ok'), ('\x1b[34m/home/anna' + OFF + '# ls', '# ls')):
            with self.subTest(text):
                got, looks = scanned(text)[0]
                self.assertTrue(rest in got or looks, got)

    @gap
    def test_two_addresses_get_two_words(self):
        """G3."""
        a, b = scanned('10.1.1.1' + OFF + '5', '10.1.1.15')
        self.assertNotEqual(a[0].replace(OFF, '')[:6], b[0][:6])

    @gap
    def test_an_address_with_underscores_that_could_be_a_date(self):
        """G4: with dashes it is named, with underscores not."""
        self.assertTrue(scanned('arp_02-10-20-10-11-12')[0][1])
        self.assertTrue(scanned('arp_02_10_20_10_11_12')[0][1])

    def test_the_three_decisions(self):
        for text, want, looks in (
                ('vlan_5:02:00:5e:10:0a:11', 'vlan_MAC-1', ['MAC']), (MAC + ':22', 'MAC-1', ['MAC']), ('%s %s:22' % (MAC, MAC), 'MAC-1 MAC-1:22', []),
                ('  40:\t02 00 5e 10 0a 0b\tmov', '  40:\t02 00 5e 10 0a 0b\tmov', []), ('ether 02 00 5e 10 0a 0b', 'ether MAC-1', []),
                ('%s\n  40:\t02 00 5e 10 0a 0b\n' % MAC, 'MAC-1\n  40:\t02 00 5e 10 0a 0b\n', [])):
            with self.subTest(text):
                self.assertEqual(scanned(text)[0], (want, looks))

    def test_colours_around_values(self):
        for text, want in (('\x1b[32m%s%s5' % (MAC, OFF), '\x1b[32mMAC-1%s5' % OFF), ('a%s%s%sb' % (OFF, UUID, OFF), 'a%sUUID-1%sb' % (OFF, OFF)),
                           ('3\x1b[32m10.1.1.1' + OFF, '3\x1b[32mADDR-1' + OFF)):
            with self.subTest(text):
                self.assertEqual(scanned(text)[0], (want, []))


class Status(unittest.TestCase):
    def setUp(self):
        self.d = Path(tempfile.mkdtemp(prefix='scrub-'))
        self.addCleanup(shutil.rmtree, self.d)

    def put(self, text=MAC):
        for n in 'abc':
            (self.d / n).write_text(text)

    def test_an_output_that_nobody_takes(self):
        for out in ('/dev/full', None):
            for args in ((), ('--check',)):
                with self.subTest(out=out, args=args):
                    self.put()
                    if out:
                        with open(out, 'w') as f:
                            p = subprocess.run([sys.executable, '-B', str(TOOL), str(self.d), *args], stdout=f, stderr=subprocess.PIPE, text=True)
                    else:
                        r, w = os.pipe()
                        os.close(r)
                        p = subprocess.run([sys.executable, '-B', str(TOOL), str(self.d), *args], stdout=w, stderr=subprocess.PIPE, text=True)
                        os.close(w)
                    self.assertEqual((p.returncode, p.stderr), (2, ''))

    def test_a_stop_among_the_renames(self):
        self.put()
        real = os.rename

        def stop(new, name, **kw):
            if name == 'b':
                raise KeyboardInterrupt(MAC)
            return real(new, name, **kw)
        with mock.patch.object(scrub.os, 'rename', stop), contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(scrub.main([str(self.d)]), 2)
        self.assertIn('1 of 3 files are cleaned already', out.getvalue())
        self.assertNotIn(MAC, out.getvalue())
        with contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(scrub.main([str(self.d)]), 2)
        self.assertIn('start again from a new copy', out.getvalue())

    def test_arguments(self):
        for args in ((), (MAC, MAC), ('--check=' + MAC, 'x'), ('--' + MAC,), ('--keep-from',), ('--keep-from', MAC, str(self.d))):
            with self.subTest(args):
                p = subprocess.run([sys.executable, '-B', str(TOOL), *args], capture_output=True, text=True)
                self.assertEqual((p.returncode, MAC in p.stdout + p.stderr), (2, False), p.stderr)

    def test_lists_of_checksums_do_not_change_the_status(self):
        self.put()
        lines = ['%s  a' % hashlib.sha256(MAC.encode()).hexdigest(), 'SHA1 (b) = %s' % hashlib.sha1(MAC.encode()).hexdigest().upper(), '%s  other' % ('ab' * 32)]
        (self.d / 'sums').write_text('\n'.join(lines))
        with contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(scrub.main([str(self.d)]), 0)
        self.assertIn('sums:-: 2 checksums', out.getvalue())
        self.assertEqual((self.d / 'sums').read_text(), '\n'.join(lines))

    def test_a_list_of_md5_is_named_as_a_guess_too(self):
        """32 digits can be a UUID without dashes: exit 1, also for a checksum that the tool itself has recognised."""
        self.put()
        (self.d / 'sums').write_text('MD5 (b) = %s\n' % hashlib.md5(MAC.encode()).hexdigest())
        with contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(scrub.main([str(self.d)]), 1)
        self.assertIn('sums:-: 1 checksum of', out.getvalue())
        self.assertIn('sums:1: look at this: UUID', out.getvalue())

    @gap
    def test_python_without_its_docstrings(self):
        """G4: with PYTHONOPTIMIZE=2 the head is not there to be filled in: a traceback and exit 1."""
        self.put()
        self.assertNotEqual(subprocess.run([sys.executable, '-OO', '-B', str(TOOL), str(self.d)], capture_output=True).returncode, 1)


if __name__ == '__main__':
    unittest.main()
