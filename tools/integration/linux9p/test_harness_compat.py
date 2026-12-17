# SPDX-License-Identifier: GPL-2.0-only
"""Hermetic drift checks between the harnesses and the code they compile.

j45: f45 added Hfs9pVerifier.protect_timing_cb and the guest's recall timing
records (ktime_get_ns, ktime_get_real_ns and the hfs_mmap_timing_* helpers
of hfs_mmap.c), but updated only tests/view and tests/pressure. The
`controlled` and `controlled_received` harnesses then stopped compiling
(-Wextra -Werror), and nothing noticed until a candidate's suites ran: no
routine test compiles a harness (see the linux9p README, Harness sweep).

These checks need no kernel tree and no compiler; they read the patch
series text (as test_retire_precondition.py does) and the harness sources:

- every positional Hfs9pVerifier initializer under tools/integration has
  one value per field of the struct in lib9p/src/hfs9p.h;
- every kernel clock name hfs_mmap.c and hfs_view.c use is defined by
  controlled_received/compat.h;
- every hfs_mmap_timing_* helper the event executor calls lies in the
  block controlled_received/build.py copies into control.inc.

They catch these two drifts only. The harness sweep (sweep.py) over a
prepared tree stays the check that the harnesses build and pass.
"""
from pathlib import Path
import re
import unittest

from test_retire_precondition import series_files

HERE = Path(__file__).resolve().parent
INTEGRATION = HERE.parent
RECEIVED = HERE / 'tests/controlled_received'

# The anchors controlled_received/build.py cuts the timing block at.
TIMING_FIRST = '/* f45: every committed recall phase record'
TIMING_LAST = 'static void hfs_timing_show_histogram('


def verifier_fields():
    """Member count of the Hfs9pVerifier typedef (one ';' per member)."""
    text = (INTEGRATION / 'lib9p/src/hfs9p.h').read_text()
    end = text.index('} Hfs9pVerifier;')
    start = text.rindex('typedef struct {', 0, end)
    body = re.sub(r'/\*.*?\*/', '', text[start + len('typedef struct {'):end], flags=re.S)
    return body.count(';')


def top_level_values(text, open_brace):
    """Number of comma-separated values in the brace list opening at
    open_brace, counting only top-level commas."""
    depth, count, index = 0, 1, open_brace
    while True:
        c = text[index]
        if c in '({[':
            depth += 1
        elif c in ')}]':
            depth -= 1
            if depth == 0:
                return count
        elif c == ',' and depth == 1:
            count += 1
        index += 1


def verifier_initializers():
    """(path, line, values) of each positional Hfs9pVerifier initializer."""
    found = []
    pattern = re.compile(r'Hfs9pVerifier\s+\w+\s*=\s*\{|\(Hfs9pVerifier\)\s*\{')
    for path in sorted(INTEGRATION.rglob('*.c')):
        text = path.read_text(errors='replace')
        for match in pattern.finditer(text):
            brace = match.end() - 1
            if text[brace + 1:].lstrip().startswith('.'):
                continue  # designated: missing fields are zero, no warning
            found.append((path.relative_to(INTEGRATION), text.count('\n', 0, brace) + 1,
                          top_level_values(text, brace)))
    return found


def guest(name):
    return series_files('fs/9p/')['fs/9p/' + name]


class VerifierInitializerTests(unittest.TestCase):
    def test_every_initializer_names_every_field(self):
        fields = verifier_fields()
        initializers = verifier_initializers()
        # The three consumers f45 missed must be among those checked.
        checked = {str(path) for path, _, _ in initializers}
        for consumer in ('controlled', 'controlled_received', 'mapped'):
            self.assertIn('linux9p/tests/%s/consumer.c' % consumer, checked)
        for path, line, values in initializers:
            with self.subTest(path=str(path), line=line):
                self.assertEqual(values, fields, 'positional Hfs9pVerifier initializer '
                                 'misses fields (-Wmissing-field-initializers)')


class ControlledReceivedClockTests(unittest.TestCase):
    def test_compat_defines_every_clock_name_the_guest_uses(self):
        compat = (RECEIVED / 'compat.h').read_text()
        names = set()
        for source in ('hfs_mmap.c', 'hfs_view.c'):
            names |= set(re.findall(r'\b(ktime_get\w*|div_u64|NSEC_PER_\w+)\b', guest(source)))
        self.assertIn('ktime_get_ns', names)
        for name in sorted(names):
            with self.subTest(name=name):
                self.assertTrue(re.search(r'#define %s\b' % name, compat),
                                'controlled_received/compat.h does not define ' + name)

    def test_timing_helpers_lie_in_the_copied_block(self):
        mmap = guest('hfs_mmap.c')
        build = (RECEIVED / 'build.py').read_text()
        self.assertIn(repr(TIMING_FIRST), build)
        self.assertIn(repr(TIMING_LAST), build)
        # The slice between the anchors must reach control.inc, not only the
        # anchors exist (j45 review note 2, mutant M6).
        opener = "(out/'control.inc').write_text("
        write = build.index(opener) + len(opener)
        end = build.find('write_text(', write)
        self.assertIn('mmap[timing_first:timing_last]',
                      build[write:end if end > 0 else len(build)],
                      'build.py no longer copies the timing block into control.inc')
        first = mmap.index(TIMING_FIRST)
        last = mmap.index(TIMING_LAST, first)
        defined = re.findall(r'^static [^(;=\n]*?\b(hfs_mmap_timing_\w+)\(', mmap, re.M)
        self.assertTrue(defined)
        # hfs_mmap_timing_show (the kernfs printer, not static) is not
        # needed by the harness and is not matched here.
        for name in defined:
            with self.subTest(name=name):
                where = re.search(r'^static [^(;=\n]*?\b%s\(' % name, mmap, re.M).start()
                self.assertTrue(first <= where < last, name + ' is outside the copied block')


if __name__ == '__main__':
    unittest.main()
