# SPDX-License-Identifier: GPL-2.0-only
"""retire_precondition (tests/controlled_received/build.py) on the real text.

zx4: the check pins precondition P-G of the host's family retirement by
reading the guest's production C. This test feeds it that text as the patch
series holds it (no kernel tree, no compiler): the fs/9p/hfs* files are new
files in the series, so their text is their one hunk, and it is compared
with source.json's digest before use. The unchanged text must pass, each
mutant that breaks P-G must be refused with the message of its point, and
edits that leave P-G alone must still pass.

It is a text check. What it cannot see is listed in the linux9p README
(zx4 section); this file pins only what it does refuse.
"""
import hashlib
import importlib.util
import json
from pathlib import Path
import unittest

HERE = Path(__file__).resolve().parent


def load_check():
    """The controlled_received builder, under a name that cannot collide
    with linux9p/build.py (test_build.py imports that one as `build`)."""
    spec = importlib.util.spec_from_file_location(
        'controlled_received_build', HERE / 'tests/controlled_received/build.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def series_files(prefix):
    """Text of every file under prefix that the series creates.

    Each maintained file is in exactly one patch. A created file is a single
    hunk of added lines; a file the series only modifies is not returned.
    """
    files, name, lines = {}, None, None
    for patch in (HERE / 'patches/series').read_text().split():
        for line in (HERE / 'patches' / patch).read_text().splitlines():
            if line.startswith('diff --git '):
                name, lines = line.split(' b/', 1)[1], None
            elif line.startswith('--- '):
                if line == '--- /dev/null' and name.startswith(prefix):
                    lines = files.setdefault(name, [])
            elif lines is not None and line.startswith('+') and not line.startswith('+++ '):
                lines.append(line[1:])
    return {name: '\n'.join(lines) + '\n' for name, lines in files.items()}


def production():
    """The sources build.py's main() hands to retire_precondition: the
    fs/9p/hfs* .h, .inc and .c files, by file name, digests checked."""
    expected = json.loads((HERE / 'source.json').read_text())['patched_file_sha256']
    sources = {}
    for name, text in series_files('fs/9p/hfs').items():
        path = Path(name)
        if path.parent != Path('fs/9p') or path.suffix not in ('.h', '.inc', '.c'):
            continue
        if hashlib.sha256(text.encode()).hexdigest() != expected[name]:
            raise AssertionError('series text differs from source.json: ' + name)
        sources[path.name] = text
    return sources


def edit(sources, name, old, new):
    """A copy of sources with old replaced by new in one file. old must be
    there exactly once, so a changed production text fails here and not as a
    mutant that silently changes nothing."""
    if sources[name].count(old) != 1:
        raise AssertionError('mutation anchor not found exactly once: ' + old)
    return {**sources, name: sources[name].replace(old, new)}


# Anchors in the production text. Each is unique in its file.
ASSERT = '\tlockdep_assert_held(&session->retirement);\n'
LOOP = ('\tfor (index = 0; index < nr_families && !err; index++)\n'
        '\t\terr = hfs_view_retire_family(&round, view->retiring[index]);\n')
ROUND_END = '\thfs_retirement_unlock(session);\n\thfs_view_put(view);\n\treturn err ?:'
SENT = '\thfs_control_owner_done(session, owner, &counted); /* hh4 */\n'
FAULT = ('fault:\n\thfs_control_owner_done(session, owner, &counted); '
         '/* hh4: no-op after transport */\n')
BLOCK = '\telse\n\t\thfs_session_block(session, "uncertain control result", operation, err);\n'
WRAPPER = 'int hfs_view_retire(struct hfs_session *session)\n{\n'
SECOND_SENDER = ('static int zx4_other(struct hfs_session *session, const struct hfs_buf *payload,\n'
                 '\t\t     struct hfs_json **reply)\n{\n\treturn %s;\n}\n')

ONE_SENDER = 'P-G: VIEW_RETIRE must be sent only by hfs_view_retire_send'
ONLY_CALLER = 'P-G: hfs_view_retire_send must be called only by hfs_view_retire_family'
HELD = 'P-G: hfs_view_retire_mode must hold session->retirement'
BLOCKS = 'P-G: a VIEW_RETIRE that was sent and not answered must block'

# (name, message, file, old, new): every one breaks P-G and must be refused.
# The first ten are rx4's (README, mutant table); the rest are zx4's, which
# the rx4 check accepted.
MUTANTS = (
    ('second hfs_control names VIEW_RETIRE', ONE_SENDER, 'hfs_lease.c', WRAPPER,
     SECOND_SENDER % 'hfs_control(session, "VIEW_RETIRE", payload, true, reply)' + WRAPPER),
    ('hfs_view_exchange names VIEW_RETIRE', ONE_SENDER, 'hfs_mmap.c',
     'struct hfs_mmap_control {', 'static int zx4_other(struct hfs_view_ticket *ticket)\n'
     '{\n\treturn hfs_view_exchange(ticket, "VIEW_RETIRE", NULL, NULL);\n}\n'
     'struct hfs_mmap_control {'),
    ('assertion removed', ONE_SENDER, 'hfs_lease.c', ASSERT, ''),
    ('unlock added before the family loop', HELD, 'hfs_lease.c', LOOP,
     '\thfs_retirement_unlock(session);\n' + LOOP),
    ('unlock moved before the family loop', HELD, 'hfs_lease.c', LOOP + '\t/* re4:',
     '\thfs_retirement_unlock(session);\n' + LOOP + '\tmutex_lock(&session->lock);\n\t/* re4:'),
    ('plain mutex_unlock in the round', HELD, 'hfs_lease.c', LOOP,
     LOOP + '\tmutex_unlock(&session->retirement);\n'),
    ('second caller of hfs_view_retire_send', ONLY_CALLER, 'hfs_lease.c', WRAPPER,
     SECOND_SENDER % 'hfs_view_retire_send(session, NULL, payload, reply)' + WRAPPER),
    ('fault path does not block', BLOCKS, 'hfs_session.c', BLOCK, ''),
    ('return after hfs_transport', BLOCKS, 'hfs_session.c', SENT,
     SENT + '\tif (err == -ETIMEDOUT)\n\t\treturn err;\n'),
    ('goto unlock after hfs_transport', BLOCKS, 'hfs_session.c', SENT,
     SENT + '\tif (err == -ETIMEDOUT)\n\t\tgoto unlock;\n'),
    # zx4 (a): a family offered after the round released the mutex.
    ('family call after the unlock', HELD, 'hfs_lease.c', ROUND_END,
     '\thfs_retirement_unlock(session);\n'
     '\tif (nr_families)\n\t\thfs_view_retire_family(&round, view->retiring[0]);\n'
     '\thfs_view_put(view);\n\treturn err ?:'),
    # zx4 (b): the mutex dropped around the call, spelled with spaces.
    ('spaced unlock and relock around the call', HELD, 'hfs_lease.c', LOOP,
     '\tfor (index = 0; index < nr_families && !err; index++) {\n'
     '\t\tmutex_unlock( &session->retirement );\n'
     '\t\terr = hfs_view_retire_family(&round, view->retiring[index]);\n'
     '\t\tmutex_lock( &session->retirement );\n\t}\n'),
    # zx4 (c): the assertion is there, and never runs.
    ('assertion under if (0)', ONE_SENDER, 'hfs_lease.c', ASSERT,
     '\tif (0)\n\t' + ASSERT),
    # zx4 (d): exactly the timeout exception undone; the blocking text stays.
    ('timeout leaves the fault path before it blocks', BLOCKS, 'hfs_session.c', FAULT,
     FAULT + '\tif (err == -ETIMEDOUT)\n\t\tgoto unlock;\n'),
    # zx4: the same shapes in other spellings.
    ('assertion after the send', ONE_SENDER, 'hfs_lease.c',
     ASSERT + '\tif (cut && cut->response) {\n\t\t*reply = cut->response;\n\t\treturn 0;\n\t}\n',
     '\tif (cut && cut->response) {\n\t\t*reply = cut->response;\n\t\treturn 0;\n\t}\n'
     '\terr = 0;\n' + ASSERT),
    ('second caller of hfs_view_retire_send, spaced', ONLY_CALLER, 'hfs_lease.c', WRAPPER,
     SECOND_SENDER % 'hfs_view_retire_send (session, NULL, payload, reply)' + WRAPPER),
    ('the blocking skipped by a condition', BLOCKS, 'hfs_session.c',
     '\tif (allocate)\n\t\tWRITE_ONCE(session->allocation_uncertain, true);\n' + BLOCK,
     '\tif (err == -ETIMEDOUT)\n\t\t;\n\telse if (allocate)\n'
     '\t\tWRITE_ONCE(session->allocation_uncertain, true);\n' + BLOCK),
    ('the blocking compiled out', BLOCKS, 'hfs_session.c',
     '\tif (allocate)\n\t\tWRITE_ONCE(session->allocation_uncertain, true);\n' + BLOCK,
     '#if 0\n\tif (allocate)\n\t\tWRITE_ONCE(session->allocation_uncertain, true);\n'
     + BLOCK + '#endif\n'),
)

# (name, file, old, new): P-G is untouched, so the build must not be refused
# (the rx4 review confirmed the first three for the rx4 check).
HARMLESS = (
    ('a comment that names everything', 'hfs_lease.c', LOOP,
     '\t/* hfs_control(session, "VIEW_RETIRE") and hfs_view_retire_send(), then\n'
     '\t * hfs_view_retire_family() and mutex_unlock(&session->retirement).\n\t */\n' + LOOP),
    ('an unrelated function', 'hfs_lease.c', WRAPPER,
     'static int zx4_other(struct hfs_session *session)\n{\n'
     '\tmutex_lock(&session->lock);\n\tmutex_unlock(&session->lock);\n\treturn 0;\n}\n' + WRAPPER),
    ('a header naming the string', 'hfs_lease.h', '#endif',
     '#define ZX4_RETIRE_NAME "VIEW_RETIRE"\n#endif'),
    ('a comment in the fault path', 'hfs_session.c', FAULT,
     FAULT + '\t/* if (err == -ETIMEDOUT) goto unlock; would undo P-G */\n'),
    ('a statement before the blocking', 'hfs_session.c', FAULT,
     FAULT + '\tpr_debug("hfs: control fault %d\\n", err);\n'),
    ('another lock taken in the round', 'hfs_lease.c', LOOP,
     LOOP + '\tmutex_lock(&session->lock);\n\tmutex_unlock(&session->lock);\n'),
    ('a declaration before the assertion', 'hfs_lease.c', ASSERT,
     '\tu32 unused = 0;\n\n' + ASSERT + '\t(void)unused;\n'),
)


class RetirePreconditionTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.check = staticmethod(load_check().retire_precondition)
        cls.sources = production()

    def test_production_text_passes(self):
        self.assertIn('hfs_lease.c', self.sources)
        self.assertIn('hfs_session.c', self.sources)
        self.check(self.sources)

    def test_mutants_are_refused(self):
        for name, message, file, old, new in MUTANTS:
            with self.subTest(mutant=name):
                mutant = edit(self.sources, file, old, new)
                with self.assertRaises(ValueError) as caught:
                    self.check(mutant)
                self.assertTrue(str(caught.exception).startswith(message), caught.exception)

    def test_harmless_edits_pass(self):
        for name, file, old, new in HARMLESS:
            with self.subTest(edit=name):
                self.check(edit(self.sources, file, old, new))

    def test_mutants_and_edits_have_distinct_names(self):
        names = [m[0] for m in MUTANTS] + [h[0] for h in HARMLESS]
        self.assertEqual(len(names), len(set(names)))


if __name__ == '__main__':
    unittest.main()
