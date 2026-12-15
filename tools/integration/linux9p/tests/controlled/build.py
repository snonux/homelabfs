#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-only
"""Build actual guest issuance/transport and owned backend for real-host IPC.

Kernel scheduling/credential/resource/native fd observations are primitives.
No provider, native enrollment, source verification or runtime is certified.
"""
import argparse
import copy
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys

p =argparse.ArgumentParser(description=__doc__)
p.add_argument('--source', type=Path, required=True)
p.add_argument('--output', type=Path, required=True)
p.add_argument('--sanitize', action='store_true')
# hh4: build against the exporter as it was before ABANDON (its _command
# branch removed), for the old-host refusal case (HFS_CONTROLLED_ABANDON=old).
p.add_argument('--old-exporter', action='store_true')
a = p.parse_args()
here = Path(__file__).resolve().parent
# bv4: pin through harness_cpus. Started by run.py this inherits its two
# CPUs and keeps them without a sample; run alone it picks the least busy.
# No harness-cpus.json here: the output directory is the build product.
sys.dont_write_bytecode = True
sys.path.insert(0, str(here.parent / 'common'))
from harness_cpus import pin_harness  # noqa: E402
pin_harness()
repo = here.parents[4]
src = a.source.resolve(strict=True)
out = a.output.absolute()
out.mkdir(mode=0o700, exist_ok=False)
header = (src/'fs/9p/hfs.h').read_text()
session = (src/'fs/9p/hfs_session.c').read_text()
def structure(name):
    start = header.index('struct '+name+' {')
    return header[start:header.index('\n};',start)+3]
# hfs_terminal_ack sizes the session's terminal_cells array (1h4/terminal).
# et4: hfs_cleanup_unit, which hfs_call's prepaid cleanup path moves.
parts = [structure(n) for n in ['hfs_enrollment','hfs_provider','hfs_cap','hfs_cred',
                               'hfs_cell','hfs_candidate','hfs_request','hfs_allocation_waiter',
                               'hfs_terminal_ack','hfs_cleanup_unit','hfs_session']]

for filename, name in [('hfs_view.h', 'hfs_cache_page'), ('hfs_view.h', 'hfs_dirty'), ('hfs_lease.h', 'hfs_lease')]:
    raw=(src/'fs/9p'/filename).read_text()
    start=raw.index('struct '+name+' {')
    parts.append(raw[start:raw.index('\n};',start)+3])
# hh4: hfs_session_abandon's batch and payload bounds, from hfs.h.
# et4: hfs_call's internal window refusal. z25: its internal "view in a
# recall" code.
for macro in ('HFS_ABANDON_MAX', 'HFS_ABANDON_PAYLOAD', 'HFS_EWINDOW', 'HFS_EVIEW'):
    parts.append(re.search(r'^#define ' + macro + ' .*$', header, re.M).group(0))
# z25: the eagain-exit line's macro, with its continuation lines.
parts.append(re.search(r'^#define hfs_eagain_note\((?:.*\\\n)*.*$', header, re.M).group(0))
# et4: the unit charge and put are called before their definitions.
for name in ('int hfs_cleanup_reserve_new(', 'void hfs_cleanup_reserve_put('):
    start = header.index(name)
    parts.append(header[start:header.index(';', start) + 1])
(out/'types.inc').write_text('\n'.join(parts)+'\n')
if a.old_exporter:
    exporter = (repo/'tools/integration/lib9p/src/hfs9p.c').read_text()
    first = exporter.index('   } else if (minor >= 2 && hfs9p_json_equal(&j, v[2], "ABANDON")) {\n')
    last = exporter.index('   } else if (hfs9p_json_equal(&j, v[2], "SESSION_RETIRE")) {\n', first)
    if exporter.count('"ABANDON"') != 1:
        raise SystemExit('refuse: expected exactly one ABANDON classifier branch')
    exporter = exporter[:first] + exporter[last:]
    # The copy's quoted includes must still find lib9p's own headers.
    exporter = exporter.replace('#include "', '#include "tools/integration/lib9p/src/')
    (out/'old_hfs9p.c').write_text(exporter)
spans = [('static int hfs_field_u64(', '\nvoid hfs_cred_write('),
         ('void hfs_cred_write(', '\nvoid hfs_cred_free('),
         ('static int hfs_reply_scope(', '\nstatic int hfs_copy_token('),
         ('static int hfs_copy_token(', '\nstatic int hfs_result_validate('),
         ('static void hfs_request_result_put(', '\nint hfs_request_cancel_earmark('),
         # x84: hfs_call with its admission/wait helpers. hfs_call_control_bytes
         # was already outside the old 'int hfs_call(' span (s54 harness rot).
         ('static bool hfs_cleanup_opcode(', '\nint hfs_args_init(')]
parts=[]
for first,last in spans:
    start=session.index(first)
    parts.append(session[start:session.index(last,start)])
# Keep the mount HELLO lane expression tied to maintained production source.
hello = session.index('err = hfs_control(session, "HELLO", &payload,')
hello_lane = session[hello:session.index('&reply);', hello)].split('&payload,', 1)[1].rstrip(' ,\n\t')
parts.append('static bool production_hello_reserved(struct hfs_session *session) { (void)session; return '+hello_lane+'; }')
(out/'production.inc').write_text('\n'.join(parts))
lease=(src/'fs/9p/hfs_lease.c').read_text()
start=session.index('void hfs_request_earmark_admitted(')
decoder=[session[start:session.index('\nvoid hfs_request_unhold(',start)]]
start=lease.index('int hfs_json_hash_fields(')
decoder.append(lease[start:lease.index('\nstatic int hfs_normal_target(',start)])
start=lease.index('\tbody = hfs_json_field(reply, 0, "reservation");',lease.index('int hfs_dirty_reserve('))
end=lease.index('\nint hfs_dirty_resume_reserve(',start)
decoder.append('static int production_dirty_decoder(struct hfs_session *session, struct hfs_dirty *dirty, struct hfs_cache_page *entry, struct hfs_cap *description, u64 offset, struct hfs_json *reply) {\n u8 expected[32], actual[32];uuid_t provenance;u64 number;int err=0,body;\n'+lease[start:end])
(out/'decoder.inc').write_text('\n'.join(decoder))
views=json.loads((repo/'docs/spec/retained9p-fixtures/views.json').read_text())
original=next(v['body'] for v in views['responses'] if v['command']=='reserve')
def canonical(v):return json.dumps(v,sort_keys=True,separators=(',',':'))
def drain_args(value):
    if isinstance(value, dict):
        if value.get('opcode') == 'DRAIN_WRITE': return value['args']
        for child in value.values():
            found = drain_args(child)
            if found is not None: return found
    elif isinstance(value, list):
        for child in value:
            found = drain_args(child)
            if found is not None: return found
    return None
fixtures=['static const char dirty_original[] = '+json.dumps(canonical(original))+';',
          'static const char legacy_drain_args[] = '+json.dumps(canonical(drain_args(views)))+';']
changed=[]
for field in ['claim_number','credentials','scope','description','lease_id','id','provenance','offset']:
    value=copy.deepcopy(original)
    reservation=value['reservation']
    if field=='claim_number':reservation[field]['number']+=1
    elif field=='credentials':reservation[field]['groups'][0]+=1
    elif field=='scope':reservation[field]['guest_boot']='00000000-0000-0000-0000-000000000099'
    elif field=='description':reservation[field]['token']='f'*64
    elif field in ['lease_id','id']:reservation[field]='f'*64
    elif field=='provenance':reservation[field]='00000000-0000-0000-0000-000000000000'
    else:reservation[field]+=4096
    changed.append(canonical(value))
fixtures.append('static const char *dirty_bad[] = {'+','.join(json.dumps(v) for v in changed)+'};')
(out/'dirty-fixture.inc').write_text('\n'.join(fixtures)+'\n')

compat=(here.parent/'codec/compat.h').read_text().replace('typedef uint64_t u64;', 'typedef unsigned long long u64;')
compat += '\n#include <sys/stat.h>\n#define MAX_NON_LFS 2147483647UL\nstatic inline void sort(void *b,size_t n,size_t s,int (*cmp)(const void *,const void *),void (*swap)(void *,void *,int)) { (void)swap;qsort(b,n,s,cmp); }\n'
(out/'hfs_codec_compat.h').write_text(compat)
command=['cc','-std=gnu11','-O1','-g','-Wall','-Wextra','-Werror','-Wno-sign-compare','-Wno-unused-function',
         '-D_GNU_SOURCE','-D_DEFAULT_SOURCE','-D_POSIX_C_SOURCE=200809L','-DHFS_CODEC_USERSPACE',
         '-include',str(out/'hfs_codec_compat.h'),'-include',str(here.parent/'common/kernel_format.h'),'-I',str(src/'fs/9p'),'-I',str(out),
         '-I',str(here.parent/'common'),'-I',str(repo),str(here/'consumer.c'),
         str(src/'fs/9p/hfs_protocol.c'),str(src/'fs/9p/hfs_policy.c'),
         str(here.parent/'common/kernel_format.c'),
         str(repo/'tools/integration/lib9p/src/hfs9p_json.c'),str(repo/'tools/integration/lib9p/src/hfs9p_ledger.c'),str(repo/'tools/integration/lib9p/src/hfs9p_supervisor.c'),'-pthread','-lcrypto',
         '-o',str(out/'consumer')]
if a.sanitize:
    command[1:1]=['-fsanitize=address,undefined','-fno-omit-frame-pointer','-fno-pie','-no-pie']
if a.old_exporter:
    command[1:1]=['-DHFS_CONTROLLED_OLD_EXPORTER']
with (out/'build.log').open('w') as log:
    subprocess.run(command,stdout=log,stderr=subprocess.STDOUT,check=True,timeout=60)
(out/'bindings.json').write_text(json.dumps({'source':str(src), 'session_sha256':hashlib.sha256(session.encode()).hexdigest(),
 'header_sha256':hashlib.sha256(header.encode()).hexdigest(), 'lease_sha256':hashlib.sha256(lease.encode()).hexdigest(), 'argv':command,
 'scope':'production guest call/allocation/control/framing -> production owned lib9p -> real host IPC; native/kernel/provider observations remain primitives; no deployment'},indent=2)+'\n')
print(out/'consumer')
