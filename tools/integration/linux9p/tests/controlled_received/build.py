#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Build the actual C6 component consumer at declared OS boundaries."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess


def function(source, name):
    """Copy a complete production definition, without rewriting its body."""
    match = re.search(r'^([^\n;{}]+\b' + re.escape(name) + r'\([^;{}]*\)\n\{)',
                      source, re.M)
    if not match:
        raise ValueError('production function absent: ' + name)
    start = match.start()
    depth = 0
    # Production C has braces in strings/comments. Lex those before counting.
    token = re.compile(r'/\*.*?\*/|//[^\n]*|"(?:\\.|[^"\\])*"|\'(?:\\.|[^\'\\])*\'|[{}]', re.S)
    for item in token.finditer(source, source.index('{', match.start())):
        if item.group() == '{':
            depth += 1
        elif item.group() == '}':
            depth -= 1
            if not depth:
                return source[start:item.end()] + '\n'
    raise ValueError('unbalanced definition: ' + name)


def rewrite(text, old, new):
    """Replace one exact anchor in a copied source; refuse if it is not there
    exactly once, so a changed production file cannot drop the test hook."""
    if text.count(old) != 1:
        raise ValueError('rewrite anchor not found exactly once: ' + old.splitlines()[0])
    return text.replace(old, new)


def release_miss_hook(text):
    """8r4 review 2: test-only. Report a release that finds no matching credit.

    Every credit leaves the provider ledger through hfs_controlled_unreserve
    (the only list_del on hfs_controlled_credits);
    hfs_controlled_received_release clears its Received mark and calls it.
    The other kfree() calls free records that were never on the ledger or
    are not credits (reserve and completion-reserve undo, cookies, Received
    links), and their credits go through unreserve. A stale second release
    of a credit already off the ledger therefore changes no counter: only
    this hook (primitive_release_miss in consumer.c) can see it. In the
    kernel the address may already belong to a new credit, which the stale
    release would then free. NULL is ignored: the fault paths release NULL.
    """
    text = rewrite(text, 'static LIST_HEAD(hfs_controlled_credits);',
                   'void primitive_release_miss(void *credit);\n'
                   'static LIST_HEAD(hfs_controlled_credits);')
    text = rewrite(text, '\tmutex_unlock(&hfs_controlled_lock);\n\tkfree(release);\n}',
                   '\tmutex_unlock(&hfs_controlled_lock);\n'
                   '\tif (!release && reservation)\n\t\tprimitive_release_miss(reservation);\n'
                   '\tkfree(release);\n}')
    return rewrite(text, '\tif (found)\n\t\thfs_controlled_unreserve(session, credit);\n}',
                   '\tif (found)\n\t\thfs_controlled_unreserve(session, credit);\n'
                   '\telse if (credit)\n\t\tprimitive_release_miss(credit);\n}')


def only_caller(text, callee, caller):
    """Refuse unless every call of callee in text lies in caller's body.
    zx4: a call may have white space before its parenthesis."""
    body = function(text, caller)
    call = r'\b' + callee + r'\s*\('
    calls = len(re.findall(call, text)) - 1  # its definition
    if calls < 1 or len(re.findall(call, body)) != calls:
        raise ValueError(f'P-G: {callee} must be called only by {caller}' + RETIRE_HELP)
    return body


# zx4 review 1: appended to every refusal. Some harmless edits trip this
# text check too, so the message says where the pinned cases are.
RETIRE_HELP = (' (text check of the production source; for what it refuses and which '
               'harmless edits trip it, see tools/integration/linux9p/'
               'test_retire_precondition.py and the README section "The P-G text check '
               'has a test (zx4)")')


def code_only(text):
    """C text without comments, both /* */ and // (zx4 review 1: a commented
    out mutex_lock must not count as the lock). String and character
    literals are kept whole, so a // inside one is not taken for a comment."""
    token = r'/\*.*?\*/|//[^\n]*|"(?:\\.|[^"\\])*"|\'(?:\\.|[^\'\\])*\''
    return re.sub(token, lambda item: '' if item.group().startswith('/') else item.group(),
                  text, flags=re.S)


def declarations_only(head):
    """Whether head (the text before the assertion) only declares variables.

    zx4 review 1: a statement before the assertion could be the send itself
    or a helper that sends, so none is allowed. A declaration here is a
    statement without a parenthesis (so without a call, also in its
    initializer) whose text before any = names a type and a variable and
    is no control-flow statement or member access. `int a = 0;` and
    `struct hfs_buf b = { 0 };` pass. `err = 0;`, `f(x);`, `int a = f(x);`
    and `*reply = NULL;` do not, and neither does a declaration that needs
    a parenthesis (sizeof, __attribute__, a function pointer).

    zx4 review 2: no preprocessor line either. `#ifdef X` followed by a
    declaration read as one declaration, so the assertion could be compiled
    out behind it; any # before the assertion is refused.
    """
    if not head:
        return True
    if '#' in head or not head.endswith(';') or head.count('{') != head.count('}'):
        return False
    for statement in head[:-1].split(';'):
        left = statement.split('=', 1)[0]
        if '(' in statement or len(re.findall(r'[A-Za-z_]\w*', left)) < 2 or \
                re.search(r'->|\.|\b(?:if|else|for|while|do|switch|return|goto)\b', left):
            return False
    return True


def squeeze(text):
    """C text without white space, so a check does not depend on spacing."""
    return re.sub(r'\s+', '', text)


# A use of the session's retirement mutex (not retirement_cut and the like).
RETIREMENT = r'->\s*retirement\b'


def retire_sender(sources, send):
    """P-G point 1: one sender of VIEW_RETIRE, which asserts the mutex.

    zx4: the assertion must be the first statement of hfs_view_retire_send:
    only declarations without a call may precede it (declarations_only), so
    it cannot sit under a condition (an if, or a preprocessor conditional
    opened before it), after the send or after a helper call.
    It is the function's only use of the mutex, and no source redefines
    lockdep_assert_held.
    """
    named = (r'\b(?:hfs_control|hfs_control_flagged|hfs_control_request|hfs_view_exchange)'
             r'\s*\([^;]*"VIEW_RETIRE"')
    asserted = re.search(r'lockdep_assert_held\s*\(\s*&\s*session\s*' + RETIREMENT + r'\s*\)\s*;',
                         send)
    head = send[send.index('{') + 1:asserted.start()].strip() if asserted else '{'
    if sum(len(re.findall(named, text)) for text in sources.values()) != 1 or \
            len(re.findall(named, send)) != 1 or \
            not declarations_only(head) or len(re.findall(RETIREMENT, send)) != 1 or \
            any(re.search(r'#\s*(?:define|undef)\s+lockdep_assert_held\b', text)
                for text in sources.values()):
        raise ValueError('P-G: VIEW_RETIRE must be sent only by hfs_view_retire_send, '
                         'which asserts session->retirement first' + RETIRE_HELP)


def retire_holder(lease):
    """P-G point 2: the round holds the mutex across every family it offers.

    zx4: spacing does not matter; every hfs_view_retire_family call of the
    round (not only the first) lies between the lock and the one release;
    the round's only uses of the mutex are its mutex_lock and mutex_trylock;
    and hfs_view_retire_family itself does not touch the mutex.
    """
    family = only_caller(lease, 'hfs_view_retire_send', 'hfs_view_retire_family')
    mode = squeeze(only_caller(lease, 'hfs_view_retire_family', 'hfs_view_retire_mode'))
    lock, trylock = (mode.find('mutex_lock(&session->retirement);'),
                     mode.find('mutex_trylock(&session->retirement)'))
    calls = [call.start() for call in re.finditer(r'hfs_view_retire_family\(', mode)]
    unlock = mode.find('hfs_retirement_unlock(session);')
    if not 0 <= lock < trylock < calls[0] <= calls[-1] < unlock or \
            mode.count('hfs_retirement_unlock(') != 1 or \
            len(re.findall(RETIREMENT, mode)) != 2 or \
            re.search(RETIREMENT + r'|\bhfs_retirement_unlock\b', family):
        raise ValueError('P-G: hfs_view_retire_mode must hold session->retirement across '
                         'every hfs_view_retire_family call' + RETIRE_HELP)


def retire_blocks(session):
    """P-G point 3, the timeout exception: a sent VIEW_RETIRE blocks.

    zx4: the blocking statement must also be reached. Between the fault
    label and it there is no goto or return, no label, no open brace or
    unfinished statement (an if or else that would make it conditional),
    and no preprocessor conditional left open or switched by #else/#elif.
    Data flow is not followed: `allocate = true;` there would pass.
    """
    refusal = ValueError('P-G: a VIEW_RETIRE that was sent and not answered must block '
                         'the session before hfs_control_request returns' + RETIRE_HELP)
    request = function(session, 'hfs_control_request')
    sent = request.find('err = hfs_transport(')
    # zx4 review 1: a label may be followed by blanks (a stripped comment).
    label, end = (re.search(r'^fault:[ \t]*$', request, re.M),
                  re.search(r'^unlock:[ \t]*$', request, re.M))
    if sent < 0 or not label or not end or not sent < label.start() < end.start():
        raise refusal
    fault, path = label.start(), request[label.end():end.start()]
    blocks = ('\tif (allocate)\n\t\tWRITE_ONCE(session->allocation_uncertain, true);\n'
              '\telse\n\t\thfs_session_block(session, "uncertain control result", operation, err);\n')
    before = path[:max(path.find(blocks), 0)]
    directives = re.findall(r'^[ \t]*#[ \t]*(\w+)', before, re.M)
    code = re.sub(r'^[ \t]*#.*$', '', before, flags=re.M).strip()
    if re.findall(r'\breturn\b[^;]*;', request[sent:fault]) != ['return 0;'] or \
            re.search(r'\bgoto\s+(?!\s*fault\s*;)', request[sent:fault]) or \
            blocks not in path or \
            re.search(r'\b(?:goto|return)\b|^\w+:', code, re.M) or \
            code.count('{') != code.count('}') or (code and code[-1] not in ';}') or \
            {'else', 'elif'} & set(directives) or \
            sum(name in ('if', 'ifdef', 'ifndef') for name in directives) != directives.count('endif'):
        raise refusal


def retire_precondition(sources):
    """rx4 (vv4 S4): pin precondition P-G of the host's family retirement.

    docs/design/vv4-family-retirement.md 3.5: every VIEW_RETIRE of a session
    is sent by a holder of session->retirement, one at a time, and the
    holder waits for its answer or blocks the session before it releases
    the mutex. This reads the production text for that shape and refuses
    the build when one of the changes below was made; the comment at
    hfs_view_retire_send has the reasoning, and the lockdep_assert_held
    there (compat.h) checks the holder at run time. sources maps file names
    to their text.
      1. Exactly one call of hfs_control, hfs_control_flagged,
         hfs_control_request or hfs_view_exchange names
         "VIEW_RETIRE", and it is in hfs_view_retire_send, which asserts
         the mutex first (retire_sender). (Their other callers pass other
         literals or, in hfs_lease.c, VIEW_QUERY/VIEW_CANCEL and the
         exchange's own op.)
      2. hfs_view_retire_send is called only by hfs_view_retire_family and
         that only by hfs_view_retire_mode, between its lock and its one
         release, hfs_retirement_unlock (retire_holder).
      3. The timeout exception: once hfs_control_request called
         hfs_transport, its only exits are the success return and the
         fault path, which blocks the session for every operation but
         ALLOCATE before it returns (retire_blocks).

    zx4: it is a text check of these three shapes, not a proof. It does not
    follow calls (a helper that releases the mutex, or sends through a
    function pointer), data flow (a changed `allocate` in the fault path),
    macros that hide a name, or an operation name built at run time. Text
    inside a string literal counts as code. test_retire_precondition.py
    (linux9p) runs it on the series' text and pins what it refuses and what
    it still accepts.
    """
    # Comments name these functions too; only code counts.
    sources = {name: code_only(text) for name, text in sources.items()}
    lease = sources['hfs_lease.c']
    retire_sender(sources, function(lease, 'hfs_view_retire_send'))
    retire_holder(lease)
    retire_blocks(sources['hfs_session.c'])


def portable(text):
    return '\n'.join(line for line in text.splitlines()
                     if not line.startswith(('#include <linux/', '#include <net/')))+'\n'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--operator-key', required=True)
    args = parser.parse_args()
    if not re.fullmatch('[0-9a-f]{64}', args.operator_key):
        parser.error('operator key must be32-byte lowercase hex')
    source = args.source.resolve(strict=True)
    out = args.output.absolute()
    out.mkdir(mode=0o700, exist_ok=False)
    here = Path(__file__).resolve().parent
    repo = here.parents[4]
    binding = {}
    def read(name):
        data = (source/name).read_bytes()
        binding[name] = hashlib.sha256(data).hexdigest()
        return data.decode()
    # rx4: the guest side of the host's family retirement, read before
    # anything is compiled.
    retire_precondition({path.name: path.read_text()
                         for path in sorted((source/'fs/9p').glob('hfs*'))
                         if path.is_file() and path.suffix in ('.h', '.inc', '.c')})
    for path in sorted((source/'fs/9p').glob('hfs*')):
        if path.is_file() and path.suffix in ('.h', '.inc', '.c'):
            text = portable(read(str(path.relative_to(source))))
            if path.name == 'hfs_controlled.c':
                text = release_miss_hook(text)
            (out/path.name).write_text(text)
    codec = (here.parent/'codec/compat.h').read_text().replace(
        'typedef uint64_t u64;', 'typedef unsigned long long u64;')
    codec = codec.replace('static inline bool hfs_test_allocation_fail(void)', 'extern bool primitive_allocation_size_failure(size_t);\nstatic inline bool hfs_test_allocation_fail(void)').replace('return ++hfs_test_alloc_call == hfs_test_alloc_fail;', 'return ++hfs_test_alloc_call == hfs_test_alloc_fail || primitive_allocation_size_failure(hfs_test_last_allocation_size);')
    codec = codec.replace('#define kfree free', 'extern void primitive_free(void *);\n#define kfree primitive_free').replace('#define kvfree free', '#define kvfree primitive_free')
    (out/'hfs_codec_compat.h').write_text(codec)
    for name in ('kernel_format.c', 'kernel_format.h'):
        (out/name).write_bytes((here.parent/'common'/name).read_bytes())
    (out/'runtime_compat.h').write_bytes((here/'compat.h').read_bytes())
    # Reuse the independently reviewed sysfs/identity primitive declarations.
    admin = (here.parent/'controlled_provider/compat.h').read_text()
    admin = admin.replace('#include "enrollment_struct.inc"', '')
    admin = admin.replace('#include "session_struct.inc"', '')
    admin = admin.replace('struct mutex { pthread_mutex_t native; };', '')
    admin = re.sub(r'^static inline void sort\([^}]+}\n', '', admin, flags=re.S|re.M)
    admin = re.sub(r'^static inline int hfs_uuid.*\n', '', admin, flags=re.M)
    admin = admin.replace('typedef atomic_int atomic_t;', '')
    admin = admin.replace('static inline void uuid_gen(uuid_t *out) { *out=primitive_nonce; }',
                          'void primitive_uuid_gen(uuid_t *);\n#define uuid_gen primitive_uuid_gen')
    admin = re.sub(r'^#define DEFINE_MUTEX.*\n', '', admin, flags=re.M)
    admin = re.sub(r'^static inline void mutex_(lock|unlock).*\n', '', admin, flags=re.M)
    (out/'controlled_compat.h').write_text(admin)
    session = read('fs/9p/hfs_session.c')
    z25 = 'static int hfs_call_view_wait(' in session
    # z25 round 2: the busy-cells line, one expansion per site (absent in
    # the round-1 patches, which z25_site_limits' red-first run uses).
    z25_cells = ['hfs_cells_busy_note'] if 'static void hfs_cells_busy_note(' in session else []
    # z25 round 3: sites go by whom the step serves
    # (hfs_request_eagain_note; Z25_ORIGIN 0 for the round-2 patches,
    # 931f2292, the red-first target of the DIRTY_FREEZE case). Round 3's
    # patches (8af9a6d5, the red-first target of the close(2) case) also had
    # hfs_opcode_internal, defined after hfs_cleanup_opcode and declared
    # before its first use, so the declaration is written here; round 4
    # dropped the function.
    z25_round3 = 'static void hfs_request_eagain_note(' in session
    z25_request = ['hfs_request_eagain_note'] if z25_round3 else []
    z25_origin = ['hfs_opcode_internal'] if 'static bool hfs_opcode_internal(' in session else []
    z25_names = ['hfs_call_eagain_note', 'hfs_call_view_wait', 'hfs_call_again'] if z25 else []
    selected = ['hfs_field_u64', 'hfs_uuid', 'hfs_cred_write', 'hfs_cred_free',
                # rx4: a record's view family places and the end of an
                # answered PROCESS_EXIT, split out of hfs_process_exit_work.
                'hfs_process_free', 'hfs_process_places_return', 'hfs_process_exit_answered',
                'hfs_process_exit_work', 'hfs_session_abandon_queue',
                'hfs_session_stop_wake', 'hfs_session_mark_blocked',
                'hfs_session_block', 'hfs_session_fence', 'hfs_cred_equal', 'hfs_process_find',
                'hfs_capture_owned', 'hfs_capture', 'hfs_capture_terminal',
                'hfs_reply_scope', 'hfs_transport_failed', 'hfs_transport_note', 'hfs_session_poll_halt', 'hfs_transport_stop',
                'hfs_transport_send', 'hfs_transport_fetch', 'hfs_transport_chunk',
                'hfs_transport_collect', 'hfs_transport',
                'hfs_result_needs_adoption',
                'hfs_operation', 'hfs_allocation_candidate', 'hfs_terminal_controlled_mismatch', 'hfs_terminal_candidate', 'hfs_candidate_parse_put', 'hfs_control_owner_done', *z25_cells, 'hfs_control_request', 'hfs_control_flagged', 'hfs_control',
                'hfs_copy_token', 'hfs_result_code', 'hfs_result_validate',
                'hfs_args_init', 'hfs_cap_write', 'hfs_args_object',
                'hfs_cap_free', 'hfs_cap_parse', 'hfs_reply_cap',
                'hfs_request_unhold', 'hfs_request_result_put', 'hfs_request_payload',
                'hfs_allocation_changed_locked', 'hfs_allocation_wake',
                'hfs_request_allocate', 'hfs_request_resolve_gap',
                # hh4: the abandon pass and its worker.
                'hfs_abandon_eligible', 'hfs_abandon_collect_locked', 'hfs_abandon_outcome',
                'hfs_abandon_check', 'hfs_abandon_exchange', 'hfs_abandon_apply',
                'hfs_session_abandon', 'hfs_session_abandon_work',
                # et4: hfs_request_run's closed-result check (D8).
                'hfs_request_result_borrow', 'hfs_result_closed', *z25_request, 'hfs_request_run',
                # et4: the claim window (G11), before its first user.
                'hfs_cleanup_prepaid_session', 'hfs_window_room_locked', 'hfs_window_full',
                'hfs_request_earmark', 'hfs_request_cancel_earmark', 'hfs_request_earmark_admitted',
                'hfs_request_bind_drain', 'hfs_request_drain', 'hfs_cleanup_opcode', *z25_origin, 'hfs_call_control_bytes',
                'hfs_call_admit_locked', 'hfs_call_dequeue', 'hfs_call_woken', 'hfs_call_sleep',
                'hfs_call_admit', 'hfs_call_request_free', 'hfs_charge', 'hfs_call_reserve',
                # et4: unit charge and put, and the cleanup call.
                'hfs_cleanup_window_take', 'hfs_cleanup_window_drop',
                'hfs_cleanup_reserve_new', 'hfs_cleanup_reserve_put',
                'hfs_call_prepare', 'hfs_call_number_locked', 'hfs_call_once',
                # z25: hfs_call's line for an -EAGAIN it returns, its wait
                # for a view in a recall and the two start-overs; each is
                # extracted by name, so a new helper of hfs_call_unit must
                # be added here. Absent before z25: z25_test.inc's red-first
                # run is against that code (Z25_VIEW_WAIT 0).
                *z25_names, 'hfs_call_unit', 'hfs_call',
                'hfs_call_cleanup', 'hfs_retirement_cut_new', 'hfs_retirement_cut_free', 'hfs_retire',
                # km4: hfs_retire_shared's counted retire and its log line;
                # 9n4: the retirement generation its callers read.
                # gn4: its advance (also from hfs_view_retire), the lane
                # text both lines share and the failed-retry line.
                'hfs_retire_counted', 'hfs_lane_text', 'hfs_retire_shared_note',
                'hfs_retire_shared_failed', 'hfs_retire_generation',
                'hfs_retire_generation_advance', 'hfs_retire_shared', 'hfs_result_adopt',
                'hfs_readdir_cleanup', 'hfs_readdir_forget', 'hfs_session_free', 'hfs_session_destroy', 'hfs_enrollment_validate', 'hfs_enrollment_lanes', 'v9fs_hfs_register_provider']
    definitions = ['#define Z25_VIEW_WAIT %d\n#define Z25_ORIGIN %d\n' % (z25, z25_round3)]
    if z25_origin:
        definitions.append('static bool hfs_opcode_internal(const char *opcode);\n')
    for name in selected:
        definitions.append(function(session, name))
        if name == 'hfs_transport':
            definitions.append('#include "hfs_received.inc"\n')
    for name in ('hfs_description_discard', 'hfs_description_prepare', 'hfs_flush', 'hfs_release'):
        definitions.append(function(read('fs/9p/hfs_file.c'), name))
    definitions.append(function(read('fs/9p/hfs_inode.c'), 'hfs_forget_work'))
    (out/'session.inc').write_text('\n'.join(definitions))
    # et4 (kt4): the actual LOOKUP grant path and inode lifetime, for the
    # put sites P1 to P5 and hfs_free_inode's RCU rule (M34). The VFS
    # primitives they call (iget5_locked, hfs_begin, hfs_attr_install, ...)
    # are fixtures in et4_test.inc, which includes this file.
    inode = read('fs/9p/hfs_inode.c')
    seed_start = inode.index('struct hfs_inode_seed {')
    # at4: a PATH token other than its inode's own grant is forgotten when
    # the dentry that carries it dies (hfs_d_iput). Before at4 there is no
    # d_iput operation, so the VFS calls plain iput, and at4_test.inc then
    # does the same (AT4_D_IPUT 0): its red-first run is against that code.
    at4 = 'static void hfs_d_iput(' in inode
    # at4 round 2: a dentry grant's in-flight copies (hfs_grant_*); absent
    # in the first at4 commit, whose alias race is the red-first run.
    grant_lock = 'static DEFINE_SPINLOCK(hfs_grant_lock);\n'
    grants = grant_lock in inode
    at4_names = ['hfs_forget_queue', 'hfs_inode_unlink_forget',
                 *(['hfs_grant_put', 'hfs_grant_retire', 'hfs_grant_detach'] if grants else []),
                 'hfs_dentry_forget'] if at4 else []
    # z25: a new inode's registration waits out a recall
    # (hfs_inode_view_register; absent before z25, whose hfs_inode_get
    # registers directly: the red-first run of et4_inode_sites' z25 step).
    z25_inode = ['hfs_inode_view_register'] if 'static int hfs_inode_view_register(' in inode else []
    inode_names = ['hfs_object_ino', 'hfs_test_inode', 'hfs_set_inode', 'hfs_inode_link_forget',
                   'hfs_inode_get_fail', *z25_inode, 'hfs_inode_get', 'hfs_free_inode', *at4_names,
                   'hfs_evict_inode', 'hfs_lookup_once']
    (out/'inode.inc').write_text(inode[seed_start:inode.index('\n};', seed_start) + 4] +
                                 (grant_lock if grants else '') +
                                 '\n'.join(function(inode, name) for name in inode_names))
    # hfs_d_iput calls iput, which at4_test.inc redefines around this file
    # to run its "lookup inside d_iput" interleaving. The rest is the actual
    # dentry side of a grant: d_release, the operations, hfs_dentry_attach,
    # hfs_lookup (its directory-alias branch runs on at4_test.inc's
    # d_splice_alias) and hfs_dcap_write, renamed at4_dcap_write because
    # et4_test.inc's fixture of that name writes the parents' grants.
    # bt4: hfs_d_delete (the d_delete operation: an unused dentry is not
    # kept cached). It is absent before bt4; hfs_dops then has no d_delete
    # and bt4_test.inc's dput keeps the dentry, as the VFS does: its
    # red-first run is against that code. A new dentry operation must be
    # added to dentry_names here (hfs_dops names it).
    dops = inode.index('static const struct dentry_operations hfs_dops')
    bt4 = 'static int hfs_d_delete(' in inode
    dentry_names = ['hfs_d_revalidate', *(['hfs_d_delete'] if bt4 else []),
                    *(['hfs_d_iput'] if at4 else []), 'hfs_d_release']
    (out/'dentry.inc').write_text(
        '#define AT4_D_IPUT %d\n#define AT4_GRANTS %d\n' % (at4, grants) +
        ''.join(function(inode, name) for name in dentry_names) +
        inode[dops:inode.index('\n};', dops) + 4] +
        function(inode, 'hfs_dentry_attach') + function(inode, 'hfs_lookup') +
        rewrite(function(inode, 'hfs_dcap_write'), 'void hfs_dcap_write(',
                'static void at4_dcap_write('))
    # bt4: the actual mkdir, rmdir and unlink (hfs_namespace and its two
    # helpers), which bt4_test.inc runs between its modelled walks and
    # dputs; d_instantiate is its fixture.
    namespace_names = ['hfs_namespace_args', 'hfs_namespace_install', 'hfs_namespace',
                       'hfs_mkdir', 'hfs_unlink', 'hfs_rmdir']
    (out/'namespace.inc').write_text(''.join(function(inode, name) for name in namespace_names))
    # w54: the actual fill_super/kill_sb pair for the failed-bind regression.
    (out/'super.inc').write_text(function(session, 'hfs_fill_super') +
                                 function(session, 'v9fs_hfs_kill_super'))
    # g64 moved the mount failure tail into its own production function.
    (out/'mount_fail.inc').write_text(function(session, 'hfs_mount_fail') +
                                      '#define fixture_actual_mount_fail hfs_mount_fail\n')
    lease = read('fs/9p/hfs_lease.c')
    (out/'lease.inc').write_text(portable(lease))
    # z25 (review round 3): who marks a view ticket as a syscall's. The
    # eagain-exit sites of a view round go by ticket->syscall, and
    # z25_origin_limits sets the flag by hand, so pin the one place that
    # sets it in production: hfs_lease_acquire_ex, from its blocked
    # argument, which only the syscall observation (hfs_mmap_attempt)
    # passes. A real acquisition cannot be driven to this exit here (it
    # does not return with every cell in flight in this fixture).
    if 'static void hfs_view_round_note(' in lease:
        marks = re.findall(r'^.*->syscall\s*=[^=].*$', lease, re.M)
        acquire = function(lease, 'hfs_lease_acquire_ex')
        wrapper = function(lease, 'hfs_lease_acquire')
        mmap_calls = re.findall(r'hfs_lease_acquire_ex\(', read('fs/9p/hfs_mmap.c'))
        if (len(marks) != 1 or 'ticket->syscall = blocked != NULL;' not in marks[0] or
                marks[0] not in acquire or
                not re.search(r'hfs_lease_acquire_ex\([^;]*,\s*NULL\);', wrapper) or
                len(mmap_calls) != 1):
            raise SystemExit('refuse: z25 ticket->syscall must be set once, in '
                             'hfs_lease_acquire_ex from blocked, with hfs_lease_acquire '
                             'passing NULL and one hfs_mmap.c caller of the _ex form')
    exchange = function(lease, 'hfs_view_exchange')
    # 2f4: the prefix declares the grant-settle state too (voided below).
    # 5f4: that state is struct hfs_view_round; the prefix (validation and
    # hfs_view_exchange_bind) ends before the first round.
    bound = exchange.index('\n\tif (ticket->admitted)\n')
    (out/'release_prepare.inc').write_text(exchange[:bound].replace('int hfs_view_exchange(', 'static int fixture_prepare_exchange(') + '\n\t(void)reply;(void)round;(void)invalid;return 0;\n}\n')
    mmap = read('fs/9p/hfs_mmap.c')
    first = mmap.index('static int hfs_mmap_invalidate_stopped(')
    last = mmap.index('/* Independent poll,', first)
    (out/'physical.inc').write_text(mmap[first:last])
    control_start = mmap.index('struct hfs_mmap_control {')
    control_end = mmap.index('\n};', control_start) + 4
    # 1a4: hfs_mmap_fail's location record is a struct, not a function.
    where_start = mmap.index('struct hfs_mmap_where {')
    where_end = mmap.index('\n};', where_start) + 4
    (out/'control_struct.inc').write_text(mmap[control_start:control_end] +
                                          mmap[where_start:where_end])
    control_names = ['hfs_mmap_control_release', 'hfs_mmap_control_get',
                     'hfs_mmap_control_put',
                     # re4: the BLOCKED VIEW_RETIRE re-send that
                     # hfs_mmap_process and hfs_mmap_start reference.
                     'hfs_mmap_retire_work', 'hfs_mmap_retire_kick',
                     'hfs_mmap_hash32', 'hfs_mmap_token',
                     'hfs_mmap_event_check', 'hfs_mmap_word', 'hfs_mmap_ack',
                     'hfs_mmap_or_dash', 'hfs_mmap_fail', 'hfs_mmap_fail_event',
                     'hfs_mmap_note_event',
                     'hfs_mmap_drains', 'hfs_mmap_process', 'hfs_mmap_drained',
                     'hfs_mmap_events',
                     # bu4: the poll worker's retry of a VIEW_WAIT refused
                     # before sending, and the parts hfs_mmap_poll was
                     # split into; each is extracted by name, so a new
                     # helper of hfs_mmap_poll must be added here.
                     'hfs_mmap_poll_busy', 'hfs_mmap_poll_send',
                     'hfs_mmap_poll_take', 'hfs_mmap_poll_failed',
                     'hfs_mmap_poll', 'hfs_mmap_pressure',
                     'hfs_mmap_pressure_work', 'hfs_mmap_start',
                     'hfs_mmap_quiesce_control', 'hfs_mmap_prepare_retire',
                     'hfs_mmap_terminal_prepare', 'hfs_mmap_stop',
                     'hfs_view_settled', 'hfs_mmap_settle']
    # f45: the recall phase timing helpers that the event executor and the
    # drained work call (hfs_mmap_timing_start/_attempt/_done). Their state
    # (ring, histograms, lock) is file-static, so the block from its comment
    # up to the kernfs printer is taken whole; the printer itself
    # (hfs_mmap_timing_show) is controlled-provider kernfs only and is not
    # needed here.
    timing_first = mmap.index('/* f45: every committed recall phase record')
    timing_last = mmap.index('static void hfs_timing_show_histogram(', timing_first)
    (out/'control.inc').write_text('static void hfs_mmap_drained(struct work_struct *);\n' +
                                 mmap[timing_first:timing_last] +
                                 '\n'.join(function(mmap, name) for name in control_names))
    (out/'virtio_identity.inc').write_text(function(read('net/9p/trans_virtio.c'), 'p9_client_hfs_virtio_identity'))
    client = read('net/9p/client.c')
    (out/'client_exchange.inc').write_text(function(client, 'p9_client_is_hfs') + function(client, 'p9_client_hfs_exchange'))
    crypto = source/'fs/9p/hfs_crypto'
    common = ['cc', '-std=gnu11', '-O1', '-g', '-Wall', '-Wextra', '-Werror',
              '-Wno-unused-parameter', '-Wno-sign-compare', '-Wno-unused-function',
              '-Wno-misleading-indentation', '-fsanitize=address,undefined',
              '-fno-omit-frame-pointer', '-fno-pie', '-ffunction-sections', '-fdata-sections']
    commands = []
    for unit in ('hfs_crypto_core', 'hfs_crypto_ed25519'):
        command = common + ['-fwhole-program', '-I'+str(source/'fs/9p'),
                            '-I'+str(crypto/'vendor/src'), '-c',
                            str(source/('fs/9p/'+unit+'.c')), '-o', str(out/(unit+'.o'))]
        commands.append(command)
        (out/'commands.json').write_text(json.dumps(commands, indent=2)+'\n')
        subprocess.run(command, check=True, timeout=90)
    command = common + ['-D_GNU_SOURCE', '-D_DEFAULT_SOURCE',
        '-DHFS_CODEC_USERSPACE', '-DHFS_PROVIDER_USERSPACE',
        '-DCONFIG_9P_FS_HOMELABFS=1', '-DCONFIG_9P_FS_HOMELABFS_CONTROLLED=1',
        '-DCONFIG_9P_FS_HOMELABFS_OPERATOR_KEY="'+args.operator_key+'"',
        '-include', str(out/'runtime_compat.h'), '-I'+str(out), '-I'+str(repo),
        str(here/'consumer.c'), str(out/'hfs_protocol.c'), str(out/'hfs_policy.c'),
        str(out/'hfs_enrollment.c'), str(out/'hfs_cursor.c'), str(out/'kernel_format.c'),
        str(out/'hfs_crypto_core.o'), str(out/'hfs_crypto_ed25519.o'),
        str(repo/'tools/integration/lib9p/src/hfs9p_json.c'),
        str(repo/'tools/integration/lib9p/src/hfs9p_ledger.c'),
        str(repo/'tools/integration/lib9p/src/hfs9p_supervisor.c'),
        '-pthread', '-lcrypto', '-Wl,--gc-sections', '-no-pie', '-o', str(out/'consumer')]
    commands.append(command)
    (out/'commands.json').write_text(json.dumps(commands, indent=2)+'\n')
    (out/'source-binding.json').write_text(json.dumps(binding, indent=2)+'\n')
    subprocess.run(command, check=True, timeout=120)


if __name__ == '__main__':
    main()
