"""Independent review of evidence_scrub.py, the look at 29b7ea80. Every value here is made up; none is from a run.

    python3 -B -m unittest discover -s tools/lab -p 'test_evidence_scrub_review4.py' -v

A test marked expectedFailure is a gap: neither found nor named, by the tool or by its head (H4: a refusal). Its
number (H1 to H4) is the condition's in REVIEW-evidence-scrub.md, part 4.
"""
from pathlib import Path
import re
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import evidence_scrub as scrub  # noqa: E402
from test_evidence_scrub_review2 import MAC, SERIAL, UUID, scanned  # noqa: E402

gap = unittest.expectedFailure
RED, OFF = '\x1b[31m', '\x1b[0m'


def coloured(text, a, b):
    return text[:a] + RED + text[a:b] + OFF + text[b:]


class Colours(unittest.TestCase):
    @gap
    def test_a_name_that_goes_on_behind_a_dot_and_a_colour(self):
        """H1: the path ends before the dot, so the colour is not seen directly behind it, and the shorter reading wins."""
        got, looks = scanned('/home/anna.%ssmith%s/x' % (RED, OFF))[0]
        self.assertTrue('smith' not in got or looks, got)

    @gap
    def test_a_name_that_goes_on_with_a_letter_that_is_not_ascii(self):
        """H1."""
        got, looks = scanned('/home/an%s\xf1a%s/x' % (RED, OFF))[0]
        self.assertTrue('\xf1a' not in got or looks, got)

    @gap
    def test_an_address_with_a_colour_inside_is_known_elsewhere(self):
        """H2: grep --color marks a part of it. It has one reading only, but is not learned any more."""
        for text in (MAC.replace(':', ''), 'x ' + MAC.replace(':', '') + ' y'):
            got, looks = scanned(coloured(MAC, 6, 11), text)[1]
            self.assertTrue('MAC-1' in got or looks, got)

    @gap
    def test_grep_for_part_in_names_of_disks(self):
        """H4: what is left after the cleaning looks like a value once more, so the tool refuses the whole folder."""
        text = 'by-id/ata-Make_Disk_%s-%spart%s1' % (SERIAL, RED, OFF)
        s = scrub.Scrubber()
        e = scrub.Entry('f', '', text)
        scrub.examine([e], s)
        self.assertEqual(s.find(s.replace(text, e.spans)), [])

    def test_what_has_two_readings_is_named(self):
        for text in ('10.1.1.1%s5' % OFF, '1%s10.1.1.1' % OFF, '/home/anna%ssmith' % OFF, '/home/anna-%ssmith' % RED, '/home/anna%s.smith' % RED):
            with self.subTest(text):
                (got, looks), = scanned(text)
                self.assertTrue(looks, got)
                self.assertIsNone(re.search('anna|smith|1[.]1', got))

    def test_a_colour_at_every_place(self):
        """Nothing of a value may stay without a word, wherever one colour begins and ends."""
        for text, piece in ((MAC, '5e|0a|0b'), (UUID, '3333|4444|8555|1111|7777'), ('10.77.66.55', '77|66|55'), ('Serial Number: ' + SERIAL, 'MAD|DEU|UP7|X00')):
            for a in range(len(text)):
                for b in range(a + 1, len(text) + 1):
                    if '\n' in text or text.startswith('Serial') and a < 15:
                        continue
                    (got, looks), = scanned(coloured(text, a, b))
                    if not looks:
                        self.assertIsNone(re.search(piece, re.sub(r'\x1b\[\d+m', '', got)), (text, a, b))

    def test_two_values_side_by_side(self):
        for a, b, want in ((MAC, MAC, 'MAC-1%sMAC-1'), (UUID, UUID, 'UUID-1%sUUID-1'), ('10.77.66.5', '10.77.66.6', 'ADDR-1%sADDR-2')):
            self.assertEqual(scanned(a + OFF + b)[0][0], want % OFF)


class Serials(unittest.TestCase):
    @gap
    def test_one_more_character_behind_a_short_label(self):
        """H3: a second word of one capital letter or digit; the head names words with small letters only."""
        for text, rest in (('serial: MADE7 X', ' X'), ('sn: MADE7X12 7', ' 7')):
            with self.subTest(text):
                got, looks = scanned(text)[0]
                self.assertTrue(not got.endswith(rest) or looks, got)

    @gap
    def test_an_escaped_quote_behind_a_short_label(self):
        """H3."""
        got, looks = scanned('"serial": "AB\\"CD12"')[0]
        self.assertTrue('CD12' not in got or looks, got)

    def test_several_words(self):
        for text, want, looks in (
                ('"serial": "MADE UP7", "size": 5', '"serial": "SERIAL-1", "size": 5', ['SERIAL']), ("ser='AB CD7',x=1", "ser='SERIAL-1',x=1", ['SERIAL']),
                ('"serial": "AB\\u0020CD7"', '"serial": "SERIAL-1"', ['SERIAL']), ('serial: <AB CD7>', 'serial: <SERIAL-1>', ['SERIAL']),
                ('{"m":"ada0: Serial Number AB CD7\\nnext"}', '{"m":"ada0: Serial Number SERIAL-1\\nnext"}', ['SERIAL']),
                ('serial console 5 on', 'serial console 5 on', []), ('"serial": "%s"' % SERIAL, '"serial": "SERIAL-1"', []),
                ('  ident: (null)\n  rotationrate: 5400', '  ident: (null)\n  rotationrate: 5400', [])):
            with self.subTest(text):
                self.assertEqual(scanned(text)[0], (want, looks))

    def test_lunname(self):
        text = '  lunname: ATA     Make SSD 1TB     %s\n  ident: %s\n' % (SERIAL, SERIAL)
        got, looks = scanned(text)[0]
        self.assertRegex(got, r'\A  lunname: SERIAL-\d\n  ident: SERIAL-\d\n\Z')
        self.assertEqual(looks, ['SERIAL'])


if __name__ == '__main__':
    unittest.main()
