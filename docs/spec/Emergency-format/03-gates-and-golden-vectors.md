# Emergency-capable format 2.0, part 3 of 6: Reader gates, golden vectors and EM02

> **What:** part 3 of 6 of
> [Emergency-capable format 2.0](../Emergency-format.md), lines 809-1337 of
> the old single file, moved unchanged except rebased links (task v55).
> **When:** for reader, transport and boot gates, the pinned 2.0 golden vector
> table (read by golden_test.go) and the EM02 primitive decisions.
> **Sections:** Reader, transport, boot and whole-unit migration gates; Golden
> vectors and negative conformance; EM02 primitive decisions. This summary is
> not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Reader, transport, boot and whole-unit migration gates

Protocol 2.0 begins with `Hello = ASCII HFSWIRE2 || major:u16 (=2) || minor:u16
(=0) || features:u64 (=1) || cluster:uuid || run:uuid || node:NodeLaunch ||
control:ObjectRef(4) || grant:optional<ObjectRef(6)> || mode:u8 ||
maximum_message:u32` (1..8,388,608). Negotiate exact version/feature intersection
under existing authenticated transport, then authorize current control/grant,
lineage and mode. A v1 peer cannot receive/protect a v2 recovery unit even if
some copied frames are v1. Recovery-only sessions cannot become normal sessions
in place. All messages are `length:u32 || kind:u16 || reserved:u16 (=0) ||
body`, length counts kind/reserved/body and is capped by Hello and 8 MiB;
kind 1 transfers `blob<complete frame>`, 2 transfers `blob<complete Object>`,
3 requests `array<RecordRef> || array<ObjectRef>`, 4 reports
`received:Vector || durable:Vector || protected:Vector || applied:Vector ||
missing:array<RecordRef> || missing_objects:array<ObjectRef>`, and 5 returns
`code:u16 || request:optional<RequestID2> || result:optional<T(TerminalResult)>
|| historical:u8 || excluded:u8 || control:ObjectRef(4)`.
Status code 0 terminal (result required), 1 pending, 2 indeterminate,
3 retired ID, 4 ID conflict, 5 unsupported version, 6 unsupported identity
namespace, 7 unavailable authority, 8 resource limit; other codes invalid.
Nonterminal codes omit result. Historical/excluded are explicit booleans;
excluded implies historical; an old surviving result stays the original value.
Transport transfer/report is not a workload Execute API or proof of protection.
No compression/fragmentation/default mode/fallback decoder is defined. A larger
artifact uses bounded private-file transfer under its typed manifest and admitted
budget; it never becomes a journal ACK without independent full validation.

Every cold start loads enrolled identity/private roots, independent current
control/guard/audit frontier, highest promises/mode, namespace bars, storage
markers, migration vector and complete selected dependency graph **before**
network acceptance, client APIs or mount publication. Only status/diagnostics
under the admin socket may precede readiness; no workload access does. Missing/
unknown/corrupt/outdated control, contradictory higher witness, old schema,
partial migration or rollback of NORMAL_REQUIRED blocks serving/acceptance.
Non-designated/barred nodes remain barred despite old transport keys, etcd grants
or copied normal configurations. RecoveryReady is explicitly role-limited;
ServingReady requires full mode-specific graph, actual current launch, publication
and cache predicates. New incarnation reconciles the full lineage and fresh
launch grants; it cannot inherit volatile proof or cached view rights.

Migration is an explicit whole-recovery-unit operation behind closed gates:

1. Discover/freeze the full dependency closure and transitive predecessor,
   anchor/coordinator/home/handle/pin graph, including partial joins. Inventory
   every serving/receiving, archive/snapshot/restore, admin/client bridge and
   boot/control reader. Reject uncertainty; do not upgrade a convenient subset.
2. Install/verify `emergency-2` support on every reader that can touch the new
   unit. Offline readers stay durably barred and cannot admit/rejoin until this
   check passes. Actual installation and any disruptive window require their
   concrete approvals. Reader codec capability alone supplies no runtime fence.
3. Preserve the old available recovery unit and all original bytes/pins in a
   separate private destination/archive with verified independent retrieval.
   If history was already missing, document the missing old history in the
   separately approved loss plan; preservation cannot claim to repair it.
   Create the v2 unit in a **new private destination**, with exact original v1
   histories imported as immutable NORMAL refs and verified selection/loss
   objects. No in-place normal-frame rewrite or creator-incarnation edit.
4. Data/journal `format.json` retain the exact v1 ordered field schema from
   Backing-store (`magic,major,minor,role,volume_uuid,root_object_id`) with
   major=2/minor=0. Encode compact UTF-8 JSON in that order with no insignificant
   whitespace and exactly one final LF; root_object_id uses ordered home_uuid,
   allocation_uuid. UUID strings are canonical lowercase. Catalog schema and
   deterministic ordering are unchanged from Storage-implementation except
   major=2/minor=0; semantic state is the typed kind10/18 graph, never opaque
   dependencies. A v1 store reader rejects major 2 before interpreting payloads.
   Store layout (task p55): 1.0 stores are refused and the v1 checkpoint code is
   removed, so "v1" above names only the field schema, which store 3.0 kept.
   The private tree of an E2 unit is that of store 3.0 in
   [Backing-store](../Backing-store.md) (identity files, payloads, block-tree
   payload digests); `data/index.db` is a derived cache there and no part of the
   unit. Its checkpoint files are those of item 5. The store reader of today
   takes exactly major 3 and refuses major 2 as well.
5. New checkpoint `manifest.hfs` is the exact kind10 Object; old manifest.json
   is absent. New CURRENT is `ASCII HFS2PTR then NUL || target:ObjectRef(19) ||
   crc32c:u32`, CRC over the prefix and ref (50 bytes total). The target is the
   later verified publication record; its acceptance links the earlier kind10
   manifest. To avoid a publication cycle, kind19 asserts the prepared exact
   CURRENT target/pair; actual pointer/parent durability is checked separately
   before it counts as published. No manifest includes its CURRENT or kind19.
   The control pointer uses the same 50-byte form with target kind4. Snapshot/
   archive tools require the same kind20 migration/reader requirements rather
   than decoding an old JSON manifest by guessing.
6. Persist kind20 Migration and exact new marker/checkpoint/control publication
   vector in independent control evidence (kind20 now permitted there). Every
   volume's data/journal marker agrees, all semantic suffixes/pins and predecessor
   evidence validate, every necessary reader is upgraded or barred. Revalidate
   the whole vector and mode-specific activation before any gate opens. Crash
   or partial pointer fan-out preserves both units and remains gated.

There is no downgrade after v2 writes or emergency selection: even normal exit
references emergency history and namespace bars. v1-only daemon/receiver,
manifest/archive/snapshot reader, control boot or recovery tool must report
UNSUPPORTED_VERSION without rewriting, formatting, skipping or deleting state.
Mixed v1/v2 rolling installation is allowed while operating an untouched v1
unit with emergency capability unpublished; a v2 unit never becomes executable
until the whole affected unit satisfies migration gates. Old peers may be copied
to isolated quarantine by an upgraded tool, but receive no serving or ACK role.

## Golden vectors and negative conformance

The following self-contained Python generator has no file/network I/O and uses
only fixed synthetic bytes. It is a representation check, not a codec/runtime/
lab test. Its printed bytes and SHA-256 values are normative vectors; it also
pins malformed/unknown/mixed tags and the namespace registration boundary.
The larger authority/control graph above must be validated separately by `rw3`;
these isolated fixtures deliberately contain unresolved synthetic references
and cannot authorize protection or serving by themselves. The abort candidate
is an alternative fixture, not a continuation of the commit/protect fixture.

```python
import hashlib
import struct


def u16(n):
    return struct.pack('>H', n)


def u32(n):
    return struct.pack('>I', n)


def u64(n):
    return struct.pack('>Q', n)


def uid(n):
    return bytes([n]) * 16


def array(items):
    return u32(len(items)) + b''.join(items)


def crc32c(data):
    crc = 0xffffffff
    for byte in data:
        crc ^= byte
        for _ in range(8):
            crc = (crc >> 1) ^ (0x82f63b78 if crc & 1 else 0)
    return crc ^ 0xffffffff


def obj(kind, payload):
    prefix = b'HFS2OBJ\0' + u16(2) + u16(0) + u16(kind) + u16(0) + u32(len(payload))
    body = prefix + payload
    return body + u32(crc32c(body))


def ref(kind, value):
    return u16(kind) + u32(len(value)) + hashlib.sha256(value).digest()


# Complete original normal authority, volume 11/gen22/config33, epoch7.
# owner44/inc77, real partner55/inc88, members44/55/66, coordinator term9.
normal = (uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + uid(0x44)
          + uid(0x55) + array([uid(0x44), uid(0x55), uid(0x66)])
          + u64(9) + uid(0x77) + uid(0x88))
normal_authority = b'\x01' + normal
# Synthetic typed ObjectRefs do not assert the referenced object exists.
launch = u16(8) + u32(24) + bytes([0xa8]) * 32
control = u16(4) + u32(24) + bytes([0xa4]) * 32
plan = u16(2) + u32(24) + bytes([0xa2]) * 32
position = uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + u64(1)
closure = uid(0x99) + u64(1) + array([uid(0x11)])
e_position = uid(0x11) + uid(0x23) + uid(0x34) + u64(8) + u64(1)
descriptor = (b'\x02' + uid(0x11) + uid(1) + uid(2) + uid(0x23) + uid(3)
              + uid(0x44) + uid(0x77) + uid(0x78) + closure + array([e_position])
              + array([uid(0x44), uid(0x55), uid(0x66)])
              + array([uid(0x11) + normal_authority]))
prospective_ref = u16(0) + hashlib.sha256(descriptor).digest()
authority_payload = (uid(1) + uid(2) + uid(0x23) + uid(3) + uid(0x44)
                     + uid(0x77) + launch + closure + array([e_position])
                     + array([uid(0x44), uid(0x55), uid(0x66)])
                     + array([uid(0x11) + normal_authority]) + control + plan
                     + array([prospective_ref]))
emergency_object = obj(1, authority_payload)
emergency_authority = b'\x02' + uid(0x11) + ref(1, emergency_object)
# Complete owner FrameRefV1, unchanged old bytes; hash is fixture value aa*32.
frame_ref = b'\x01\x00\x00' + position + bytes([0xaa]) * 32
normal_ref = b'\x01\x01' + frame_ref
normal_v2_ref = b'\x02\x01' + frame_ref
emergency_ref = b'\x02\x02\x01\x00\x00' + e_position + bytes([0xaa]) * 32
principal = uid(1) + u32(1) + b'u'
legacy_id = principal + uid(0x11) + uid(0x33) + u64(1)
old_id = b'\x01' + legacy_id
new_id = b'\x02' + uid(1) + uid(0x70) + u64(2) + legacy_id
later_id = b'\x02' + uid(1) + uid(0x70) + u64(3) + legacy_id
assert len(normal) == 180 and len(frame_ref) == 99
assert old_id != new_id and new_id != later_id
assert normal_ref != emergency_ref


def validate_ref(value):
    if len(value) != 101:
        return 'INVALID_LENGTH'
    if value[0] not in (1, 2) or value[1] not in (1, 2):
        return 'UNSUPPORTED_TAG'
    if value[:2] == b'\x01\x02':
        return 'MODE_CONFUSION'
    return 'DECODED_REQUIRES_GRAPH'


assert validate_ref(normal_ref) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref(normal_v2_ref) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref(emergency_ref) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref(b'\x01\x02' + frame_ref) == 'MODE_CONFUSION'
assert validate_ref(b'\x03\x01' + frame_ref) == 'UNSUPPORTED_TAG'
assert validate_ref(normal_ref + b'\0') == 'INVALID_LENGTH'
# Control lost prior unknown-ID history; all legacy IDs are still nonexecutable.
# No pathname is accepted by this pre-routing registration predicate.

def may_register(tag, registry, serial, frontier, bars, continuity, history):
    return (tag == 2 and registry == uid(0x70) and continuity and history
            and serial == frontier and serial not in bars)


assert not may_register(1, uid(0x70), 0, 3, {1, 2}, True, True)
assert not may_register(2, uid(0x70), 2, 3, {1, 2}, True, True)
assert not may_register(2, uid(0x71), 3, 3, {1, 2}, True, True)
assert not may_register(2, uid(0x70), 3, 3, {1, 2}, False, True)
assert not may_register(2, uid(0x70), 3, 3, {1, 2}, True, False)
assert may_register(2, uid(0x70), 3, 3, {1, 2}, True, True)
assert crc32c(b'123456789') == 0xe3069283


def frame(kind, sequence, body):
    payload = b'\x02' + emergency_authority + body
    header = struct.pack('>8sHHHHIIII16s16s16sQQ16s16sqII',
                         b'HFSJREC\0', 2, 0, 144, kind, 0, 148 + len(payload),
                         len(payload), 0, uid(0x11), uid(0x23), uid(0x34),
                         8, sequence, uid(3), uid(0x77), -1, 123456789, 0)
    return header + payload + u32(crc32c(header + payload))


selection_ref = u16(3) + u32(24) + bytes([0xa3]) * 32
commit = frame(128, 3, emergency_ref + array([e_position]) + selection_ref)
commit_position = e_position[:-8] + u64(3)
commit_ref = (b'\x02\x02\x01\x00\x00' + commit_position
              + hashlib.sha256(commit).digest())
protect = frame(130, 4, commit_ref + array([commit_position])
                + array([emergency_ref])
                + array([ref(1, emergency_object), plan, selection_ref, control])
                + b'\x00')
# Alternative isolated abort candidate with provisional result, not a terminal
# reply or proof of absence of an old normal COMMIT.
decision_id = uid(0x11) + uid(0x23) + uid(0x34) + u64(8) + new_id + u64(9)
provisional_abort = b'\x02' + u16(15) + b'\x00' * 3 + array([]) + b'\x00' + array([])
decision = frame(129, 5, decision_id + bytes([0xbb]) * 32 + emergency_ref
                 + b'\x02' + array([]) + provisional_abort + selection_ref)
# Legacy comparison views: only specified wrapper bytes are added/removed.
object_id = uid(0x11) + bytes.fromhex('77777777777747778777777777777777')
parent_id = uid(0x11) + bytes.fromhex('aaaaaaaaaaaa4aaa8aaaaaaaaaaaaaaa')
intent = u16(4) + object_id + parent_id + u32(1) + b'd' + array([])
legacy_internal = u16(1) + legacy_id + uid(0x11) + uid(0x55) + intent
legacy_digest = hashlib.sha256(b'HOMELABFS-INTERNAL\0' + legacy_internal).digest()
inner_document = b'\x02' + legacy_internal
class3_document = b'\x03' + u32(len(inner_document)) + inner_document
assert class3_document[0] == 3
assert struct.unpack('>I', class3_document[1:5])[0] == len(class3_document[5:])
assert class3_document[5] == 2 and class3_document[6:8] == u16(1)
assert hashlib.sha256(b'HOMELABFS-INTERNAL\0' + class3_document[6:]).digest() == legacy_digest
assert hashlib.sha256(class3_document).digest() != legacy_digest
assert hashlib.sha256(b'HOMELABFS-INTERNAL-2\0' + class3_document[6:]).digest() != legacy_digest
legacy_affinity = uid(0x99) + u64(1) + bytes([0xcc]) * 32
middle = legacy_digest + legacy_affinity + uid(0x11) + intent + array([uid(0x11)])
legacy_binding = legacy_id + middle + array([normal]) + array([position])
lifted_binding = old_id + middle + array([normal_authority]) + array([position])
authority_offset = len(old_id) + len(middle)
assert lifted_binding[0] == 1
assert lifted_binding[authority_offset:authority_offset + 5] == u32(1) + b'\x01'
unlifted_binding = (lifted_binding[1:authority_offset] + u32(1)
                    + lifted_binding[authority_offset + 5:])
assert unlifted_binding == legacy_binding
legacy_decision_prefix = uid(0x11) + uid(0x22) + uid(0x33) + u64(7)
legacy_decision_ref = legacy_decision_prefix + legacy_id + u64(9) + frame_ref
lifted_decision_ref = legacy_decision_prefix + old_id + u64(9) + normal_ref
assert lifted_decision_ref[56] == 1
ref_offset = 56 + len(old_id) + 8
assert lifted_decision_ref[ref_offset:ref_offset + 2] == b'\x01\x01'
assert (lifted_decision_ref[:56] + lifted_decision_ref[57:ref_offset]
        + lifted_decision_ref[ref_offset + 2:]) == legacy_decision_ref
result_prefix = b'\x01' + u16(0) + b'\x01' + object_id + b'\x00\x01'
result_suffix = array([position]) + b'\x01' + legacy_affinity + u64(1) + array([])
legacy_result = result_prefix + legacy_decision_ref + result_suffix
lifted_result = result_prefix + lifted_decision_ref + result_suffix
assert legacy_result[:len(result_prefix)] == lifted_result[:len(result_prefix)]
assert legacy_result[-len(result_suffix):] == lifted_result[-len(result_suffix):]
# Includes implicit native request/signature coverage, not just stored refs.
# These edge fixtures test construction order; they are not full wire objects.
dag_order = [
    ('old_authority', []), ('old_fence', ['old_authority']), ('old_control', []),
    ('descriptor', ['old_authority']),
    ('plan', ['old_control', 'descriptor', 'old_fence']), ('approval', ['plan']),
    ('intent', ['old_control', 'plan', 'approval']),
    ('native_request', ['intent', 'plan', 'descriptor', 'approval']),
    ('attestation', ['native_request', 'plan', 'descriptor', 'old_fence']),
    ('launch_evidence', ['attestation', 'plan', 'descriptor', 'old_fence']),
    ('authority', ['launch_evidence', 'intent', 'plan', 'old_authority', 'descriptor']),
    ('new_e_fence', ['authority', 'launch_evidence']),
    ('selection', ['plan', 'intent', 'launch_evidence', 'new_e_fence']),
    ('local_durable', ['intent', 'authority', 'selection']),
    ('activating', ['local_durable', 'authority', 'selection']),
    ('active', ['activating', 'authority', 'selection'])]


def construct_graph(order):
    hashes = {}
    for name, deps in order:
        if name in hashes or any(dep not in hashes for dep in deps):
            return None  # includes missing, self, forward and cyclic references
        payload = descriptor if name == 'descriptor' else name.encode('ascii')
        hashes[name] = hashlib.sha256(payload + b''.join(hashes[d] for d in deps)).digest()
    return hashes


assert construct_graph(dag_order) is not None
assert prospective_ref[2:] == hashlib.sha256(descriptor).digest()
bad_forward = [(n, d + ['new_e_fence'] if n == 'launch_evidence' else d)
               for n, d in dag_order]
bad_cycle = [(n, d + ['authority'] if n == 'attestation' else d)
             for n, d in dag_order]
assert construct_graph(bad_forward) is None
assert construct_graph(bad_cycle) is None
assert construct_graph([('self', ['self'])]) is None
assert construct_graph([('missing', ['absent'])]) is None
# Isolated canonical checkpoint-acceptance sum fixtures; referenced objects
# remain synthetic. Metadata below stands for independently resolved facts.
checkpoint_ref = u16(10) + u32(24) + bytes([0xca]) * 32
checkpoint_id = uid(0xc1)
checkpoint = frame(132, 6, checkpoint_ref + array([commit_ref]) + b'\x00')
checkpoint_position = e_position[:-8] + u64(6)
e_checkpoint_ref = (b'\x02\x02\x01\x00\x00' + checkpoint_position
                    + hashlib.sha256(checkpoint).digest())
checkpoint_protect = frame(130, 7, e_checkpoint_ref + array([checkpoint_position])
                           + array([commit_ref]) + array([checkpoint_ref]) + b'\x00')
proof_position = e_position[:-8] + u64(7)
checkpoint_proof_ref = (b'\x02\x02\x01\x00\x00' + proof_position
                        + hashlib.sha256(checkpoint_protect).digest())
acceptance_common = uid(0x11) + checkpoint_id + checkpoint_ref
normal_checkpoint_acceptance = b'\x01' + acceptance_common + normal_v2_ref
emergency_checkpoint_acceptance = (b'\x02' + acceptance_common + e_checkpoint_ref
                                  + checkpoint_proof_ref)
identity = (uid(0x11), checkpoint_id, checkpoint_ref, closure, e_position, e_position)
metadata = {
    normal_v2_ref: (64, 2, 1, identity, True),
    e_checkpoint_ref: (132, 2, 2, identity, True),
    checkpoint_proof_ref: (130, 2, 2, e_checkpoint_ref, True)}


def acceptance_ok(value, meta, expected):
    tag = value[0] if value else 0
    if tag not in (1, 2) or len(value) != (172 if tag == 1 else 273):
        return False
    if value[1:71] != expected[0] + expected[1] + expected[2]:
        return False
    source = meta.get(value[71:172])
    if source is None or source != ((64, 2, 1, expected, True) if tag == 1
                                    else (132, 2, 2, expected, True)):
        return False
    return tag == 1 or meta.get(value[172:]) == (130, 2, 2, value[71:172], True)


assert acceptance_ok(normal_checkpoint_acceptance, metadata, identity)
assert acceptance_ok(emergency_checkpoint_acceptance, metadata, identity)
assert not acceptance_ok(b'\x01' + emergency_checkpoint_acceptance[1:172], metadata, identity)
assert not acceptance_ok(emergency_checkpoint_acceptance[:-101], metadata, identity)
wrong_mode = dict(metadata)
wrong_mode[e_checkpoint_ref] = (132, 2, 1, identity, True)
assert not acceptance_ok(emergency_checkpoint_acceptance, wrong_mode, identity)
wrong_target = dict(metadata)
wrong_target[checkpoint_proof_ref] = (130, 2, 2, normal_v2_ref, True)
assert not acceptance_ok(emergency_checkpoint_acceptance, wrong_target, identity)
wrong_cut = identity[:-1] + (position,)
assert not acceptance_ok(emergency_checkpoint_acceptance, metadata, wrong_cut)
wrong_kind = dict(metadata)
wrong_kind[normal_v2_ref] = (49, 2, 1, identity, True)
assert not acceptance_ok(normal_checkpoint_acceptance, wrong_kind, identity)
wrong_e_kind = dict(metadata)
wrong_e_kind[e_checkpoint_ref] = (64, 2, 2, identity, True)
assert not acceptance_ok(emergency_checkpoint_acceptance, wrong_e_kind, identity)
wrong_n_mode = dict(metadata)
wrong_n_mode[normal_v2_ref] = (64, 2, 2, identity, True)
assert not acceptance_ok(normal_checkpoint_acceptance, wrong_n_mode, identity)
# Historic E coverage remains tag 2 after exit; current normal retention still
# needs its normal pair and complete durable obligations/publication.


def can_retain(mode, acceptance, pair, obligations, published):
    return (mode in (1, 2) and acceptance_ok(acceptance, metadata, identity)
            and (mode == 2 or pair) and obligations and published)


assert can_retain(1, emergency_checkpoint_acceptance, True, True, True)
assert can_retain(2, emergency_checkpoint_acceptance, False, True, True)
assert not can_retain(1, emergency_checkpoint_acceptance, False, True, True)
assert not can_retain(1, emergency_checkpoint_acceptance, True, False, True)
assert not can_retain(1, emergency_checkpoint_acceptance, True, True, False)
for name, value in [('normal_authority', normal_authority),
                    ('emergency_object', emergency_object),
                    ('emergency_authority', emergency_authority),
                    ('normal_ref', normal_ref), ('normal_v2_ref', normal_v2_ref),
                    ('emergency_ref', emergency_ref),
                    ('old_id', old_id), ('new_id', new_id), ('later_id', later_id),
                    ('e_commit', commit), ('e_protect', protect),
                    ('e_abort_candidate', decision), ('class3_document', class3_document),
                    ('legacy_binding', legacy_binding), ('lifted_binding', lifted_binding),
                    ('legacy_decision_ref', legacy_decision_ref),
                    ('lifted_decision_ref', lifted_decision_ref),
                    ('legacy_result', legacy_result), ('lifted_result', lifted_result),
                    ('successor_descriptor', descriptor), ('prospective_ref', prospective_ref),
                    ('e_checkpoint', checkpoint), ('e_checkpoint_protect', checkpoint_protect),
                    ('normal_checkpoint_acceptance', normal_checkpoint_acceptance),
                    ('emergency_checkpoint_acceptance', emergency_checkpoint_acceptance)]:
    print(name, len(value), value.hex(), hashlib.sha256(value).hexdigest())
```

Legacy vectors additionally pin exact wrapper reversibility and unchanged
original result positions/visibility. The class-3 fixture checks its semantic
digest using the original internal domain; the table lists SHA-256 of its exact
wrapper bytes, which is deliberately **not** that semantic request digest.

The construction check includes every native request/attestation coverage edge
between pre-Plan history, Plan/Approval/INTENT, launch evidence, authority, new
FENCE, Selection and activation. It hashes nodes in construction order and
rejects the former downstream-authority cycle and a new-FENCE forward dependency.
Those edge fixtures are not complete native wire artifacts/signatures. Separate
checkpoint fragments check the closed sum, exact target/mode/kind/identity/cut,
missing protection and preservation of historical E coverage in normal mode;
actual sync/normal protection and complete replica coverage remain runtime gates.

The independently pinned output lengths/digests below supplement the exact byte
recipe; changing a schema requires changing its version rather than regenerating
accepted old bytes.

| Vector | Bytes | SHA-256 of exact bytes |
|---|---:|---|
| `normal_authority` | 181 | `cb1292eca51ee82e3f5caccdb2b188d56f7c78dcb0d03c9ba170b74cf641c5b8` |
| `emergency_object` | 637 | `d3e0c5b50af57b0713658c1bd2a1aaee8ac432c54c17c00398318aac4fb1b672` |
| `emergency_authority` | 55 | `dfe495631759228330ebd2439b03cfc2c45fc13ba33988fd52a70621560376fe` |
| `normal_ref` | 101 | `9f59fb90ca9e1f100615f9f4dc1f35641c6da8cd4cd88ca704ee2c1abd37f5d4` |
| `normal_v2_ref` | 101 | `913316a8bcdd1071b5a05da120b95cc893c26a3ab6bf44c0fa1393ee28c7a1e1` |
| `emergency_ref` | 101 | `da6f1851596e045afd3314ca2169fed291e02839e4d028f6af43b69db265e394` |
| `old_id` | 62 | `c62ce780e0499fa5d56bbe50703a191b830bfa59120edecebb198966e49dedbc` |
| `new_id` | 102 | `d3713103c4ed5841a2ddeaab15613d8cdcea5473349bc4e035425bf9af36832a` |
| `later_id` | 102 | `1e364413c376b631f60e890e5087d645d0a4707af7415f373d180ae49d615d91` |
| `e_commit` | 411 | `7af638a5a3a07616f7f9c49f9a05f5338a14b6b687a1ffe01b227e5e679a85d0` |
| `e_protect` | 635 | `adf7b57f8d28e0a3a8c946cbddaaec8dbde2c7695f4dfbb56bf228ccf48d25e8` |
| `e_abort_candidate` | 561 | `150ed05ef7350225854c89fe44f1dac7bf0fafbb5f2992dd8c5aabdb0167180d` |
| `class3_document` | 176 | `68cf3aeff77031cd74ebd376534ae9da94239e06548fbe78ad7ed49ecb408ec4` |
| `legacy_binding` | 512 | `0a34c2e480ffad1aee6d2170b21c4ea14fb8ec120885bc006d8b99af9ec048b9` |
| `lifted_binding` | 514 | `6b439a026577ec2da31e1e13a1fb211cb37430de5e7ea4d21c348174f11504f1` |
| `legacy_decision_ref` | 224 | `974d8fe9f5865e68d52278fe97497b2636c860cd888d238a779b115a4a935ef5` |
| `lifted_decision_ref` | 227 | `79fab74d6d1402cf40bdd3c1d12d7272705a4279db5d33a05254b6e065e1161c` |
| `legacy_result` | 399 | `173a160b153ae50492cfdf557166fedb521269d02772046b27a8b49dbee76284` |
| `lifted_result` | 402 | `44ee4d37cdc35d25d5d830d1e22400a8d05ef3e72ee372115719b110074e2637` |
| `successor_descriptor` | 494 | `757776e2bf8d7746520808a8687caba07f38cad6ec70c7bc1bab3cbfb754489f` |
| `prospective_ref` | 34 | `99d2b812e2eb2d636ac72592a48dcb8e734e9b63da400736f5d560784315007f` |
| `e_checkpoint` | 348 | `faf84ec24759a67715d269f867751b5191ec2fd339b66fad7cd11013ef6eeb66` |
| `e_checkpoint_protect` | 521 | `56e9bcedb0b83f86b886351d913fc148f81fda4af3319af41c7ce7ba0c521966` |
| `normal_checkpoint_acceptance` | 172 | `cda5985996d79a0091fc85522a35ae8eea98cff9379b04a553fa3a3ddf28a865` |
| `emergency_checkpoint_acceptance` | 273 | `e648bb4cfe7ed3bfda9f10fb08cac5cd05cd3cd2761fdaa5484eaa8e62579675` |

Required additional parser/graph/compatibility cases for `rw3`:

| Invalid input/window | Required outcome |
|---|---|
| Object length 23 or >4 MiB; frame >8 MiB; list cap+1; nested graph >64 MiB/depth128; integer overflow | Reject before allocation; preserve input. |
| Valid CRC but unknown 2.1, object/record kind, tag, feature bit, nonzero reserved or trailing byte | Unsupported/corrupt, no fallback decoder or skipping. |
| ARef NORMAL with self/missing partner; mode NORMAL containing E_COMMIT; mode E containing ACCEPT/RECOVERY_SELECT | Reject; no fabricated normal evidence. |
| v1 RecordRef marked E; changed mode at same stream key; hash/creator/header/ref disagreement | Reject mode confusion/corruption, retain exact old bytes. |
| Native form-2 successor hashes downstream EmergencyAuthority, LaunchEvidence.fence names a new successor FENCE, descriptor/Plan/actual-authority mismatch or unknown coverage codec | Reject forward/cyclic evidence or unsupported form before launch/activation; retain guards and old proofs. |
| E_PROTECT before target/dependency/own sync; missing payload, prepare, home, anchor or graph cycle | No protection/ACK/apply/serving; uncertain writes stay retained. |
| Old normal candidate lacks true acceptance/selection; survivor syncs it or creates E_IMPORT | Indeterminate or explicit excluded loss lineage; never chosen by emergency predicate. |
| LegacyLift with nonlegacy request/authority/ref tags, double lift of normal v2 evidence, class-3 wrapper or v2 domain hashed as old request digest | Reject comparison/digest; exact source bytes and source-version dispatch remain authoritative. |
| Existing normal/emergency ID changes binding/coordinator/redo/digest/outcome across entry/exit | Reject ID conflict/protocol corruption; preserve immutable old result. |
| Missing old request list; reused caller nonce; old tag1 unknown registration after loss; old tag2 serial/future registry | No path resolution/claim/execution; exact historical result or excluded indeterminate only. |
| Singleton CAS races, registry snapshot rollback, frontier missing, namespace serial exhaustion | One exact successor or gated; no fresh designation/namespace. |
| Expired/wrong-action/replayed approval, valid transport principal, status-only admin, arbitrary Artifact | No action; signed typed approval/audit privilege and exact scope required. |
| Replayed old grant/new incarnation, recovery-only normal ACK, stale revoked session/third node automatic rejoin | Deny before data acceptance/publication; bars survive exit/restart. |
| Checkpoint acceptance wrong kind/mode/checkpoint/closure/vector, absent/mismatched E_PROTECT, tag2 proof relabelled NORMAL or historical E source used to bypass current normal pair | Reject publication/retention; preserve each source's actual proof and enforce complete pair/GC coverage. |
| Orphan checkpoint acceptance, partial CURRENT/migration, archive missing key/retrieval/hold, one participant trim | Preserve predecessor/local history, block retention; stop writes before reserves. |
| One final receipt, receipt for wrong B/incarnation, partial MODE_INSTALL/EXIT_COMMITTED | Keep gates closed; no fallback to E protection after NORMAL_REQUIRED. |
| Exit receipt whose durable vector stops short of F, receipt or FinalCut naming another kind-10 checkpoint, capture whose checkpoint is not at its cut (EM16) | Exit stays gated; the receipt is refused before it is stored. Receipts are matched to checkpoints by checkpoint ref, and each checkpoint needs its own receipt. |
| v1-only reader/receiver/manifest/archive/snapshot/control/bootstrap/client against v2 unit | Explicit unsupported version; no serving, normal ACK, downgrade, repair or format-on-open. |

The local generator checks bytes and specified predicate fragments only. It does
not establish broker/launcher continuity, real sync, request service integration,
cache fencing, pair durability or any Emergency scenario. No runtime, infrastructure
or model evidence is claimed by that generator. The separate
[bounded Emergency model](../../../spec/tla/README.md#emergency-activation-and-exit-nx3)
checks abstract singleton/frontier and exit predicates; it does not verify this
byte schema or a broker implementation. Existing `native-vm-stop-v1` limits and
per-action/per-window approval requirements remain unchanged.

## EM02 primitive decisions

Decided 2026-12-13 under the owner's delegation; the owner may override.
Implemented in `internal/journal/emergency`. Each decision lists the options
considered and the reason for the choice.

1. **ClosureKey size.** A ClosureKey has 1..64 volumes. The 64 cap is the
   closure cap above; an empty closure selects nothing and is rejected.
2. **One version per closure in a Scope.** Options: (a) each closure UUID
   at most once; (b) several versions of one closure in one Scope. Chosen
   (a). A Plan acts on one membership snapshot per closure; two versions in
   one Scope leave open which membership governs admission and budget, and
   a version change is a new Plan. A volume also belongs to at most one
   closure of a Scope, and a Scope has at most 64 closures.
3. **Budget entries for unavailable volumes.** Options: (a) entries only
   for closure volumes; (b) exactly one entry for every scope volume,
   closure and unavailable alike, with a zero ceiling for an unavailable
   volume; (c) entries for unavailable volumes with any ceiling. Chosen
   (b). It follows "Budget arrays cover every scope volume" (l.388)
   literally, since Scope includes `unavailable`. A deliberately unavailable
   volume admits no writes, and "zero never means unlimited" makes the zero
   ceiling an explicit refusal rather than a missing entry. (c) would let a
   Plan budget writes to a volume it marks unavailable.
4. **What must fit total_bytes.** "All charges/reserves fit total_bytes"
   means the checked sum of every per-volume `ceiling` plus the global
   `reserve_bytes`, `queue_bytes`, `graph_bytes`, `archive_bytes` and
   `staging_bytes` is at most `total_bytes`. Each per-volume `reserve` is
   already inside its ceiling and is not added again. per_volume is
   nonempty, and `graph_bytes` is at most the 64 MiB graph cap.
5. **Volume charges.** A charge that would pass `stop_at` stops writes; a
   zero ceiling admits no bytes. The charge helper assumes a validated
   entry.
6. **ObjectRef sets.** An entry with the same `(kind,sha256)` key but a
   different length is corruption, following "unequal bytes at one key are
   corruption" (l.41-42).
7. **Approval (kind 5).** `not_before` is strictly before `not_after` (an
   empty window approves nothing) and `audit_ordinal` starts at 1, like
   the RegistryFrontier ordinal (l.653-654). The codec checks shape only;
   signature, key, approver privilege and clock checks belong to the
   approval consumer.

