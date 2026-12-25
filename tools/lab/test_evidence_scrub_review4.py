"""Independent review of evidence_scrub.py, the look at 29b7ea80. Every value here is made up; none is from a run.

    python3 -B -m unittest discover -s tools/lab -p 'test_evidence_scrub_review4.py' -v

A test marked expectedFailure is a gap: neither found nor named, by the tool or by its head. Its
number (H1 to H4) is the condition's in REVIEW-evidence-scrub.md, part 4.
"""
from pathlib import Path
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
    """H1, H2 and H4 came from reading a text with colours. By a later decision such a file is refused, so they cannot happen."""
    def refused(self, *texts):
        s = scrub.Scrubber()
        entries = [scrub.Entry('f%d' % i, '', t) for i, t in enumerate(texts)]
        with self.subTest(texts), self.assertRaises(scrub.Refused) as said:
            scrub.examine(entries, s)
        self.assertIn(' in f0: ', str(said.exception))
        self.assertNotRegex(str(said.exception), 'anna|smith|' + MAC)

    def test_a_name_that_goes_on_behind_a_colour(self):
        """H1."""
        self.refused('/home/anna.%ssmith%s/x' % (RED, OFF))
        self.refused('/home/an%s\xf1a%s/x' % (RED, OFF))

    def test_an_address_with_a_colour_inside_is_known_elsewhere(self):
        """H2: grep --color marks a part of it."""
        self.refused(coloured(MAC, 6, 11), MAC.replace(':', ''))

    def test_grep_for_part_in_names_of_disks(self):
        """H4."""
        self.refused('by-id/ata-Make_Disk_%s-%spart%s1' % (SERIAL, RED, OFF))

    def test_what_has_two_readings(self):
        for text in ('10.1.1.1%s5' % OFF, '1%s10.1.1.1' % OFF, '/home/anna%ssmith' % OFF, '/home/anna-%ssmith' % RED, '/home/anna%s.smith' % RED):
            self.refused(text)

    def test_a_colour_at_every_place(self):
        for text in (MAC, UUID, '10.77.66.55', 'Serial Number: ' + SERIAL):
            for a in range(len(text)):
                self.refused(coloured(text, a, len(text)))

    def test_two_values_side_by_side(self):
        for value in (MAC, UUID, '10.77.66.5'):
            self.refused(value + OFF + value)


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
