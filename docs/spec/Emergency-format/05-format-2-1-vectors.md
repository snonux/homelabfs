# Emergency-capable format 2.0, part 5 of 6: Format 2.1: transport, golden vectors, open questions

> **What:** part 5 of 6 of
> [Emergency-capable format 2.0](../Emergency-format.md), lines 1868-2114 of
> the old single file, moved unchanged except rebased links (task v55).
> **When:** for 2.1 transport and objects, the pinned 2.1 vector table (read
> by golden21_test.go) and the open questions. **Sections:** Transport and
> objects in 2.1; 2.1 golden vectors and negative cases; Open questions (not
> decided here). This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### Transport and objects in 2.1

Hello 2.1 has major 2, minor 1 and features 3; message kinds are unchanged.
Message 1 may carry a complete `HFSNREC` normal3 frame and message 2 a complete
`HFSNOBJ` object (authority or closure checkpoint), dispatched by exact magic,
so a recovery-only peer can receive the retained normal3 sources and
authorities. This is not a fallback decoder; an unknown magic is rejected.
Because `ObjectRef` and `NormalObjectRef` kind numbers overlap, 2.1 appends one
field to two messages: message 3 is `array<RecordRef> || array<ObjectRef> ||
array<NormalObjectRef>` and message 4 ends with `missing_normal_objects:
array<NormalObjectRef>`. Normal3 frames are requested and reported as
encoding-3 `RecordRef`s. How
one Endpoint chooses among the 1.0 greeting, the normal3 HELLO and `HFSWIRE2`
is G7 (task EM07).

Summary of the 2.1 object changes (field order is unchanged except where noted):

| Object kind | 2.1 change |
|---|---|
| 1 EmergencyAuthority | predecessors tag 2/3; D3 closure and members rules |
| 2 Plan | full field list in D9 (`origins`, `observed`, D4 types, features 3) |
| 3 Selection | `histories` are `History3`; `normal_proofs` use encoding 3; `affinity` and `prepares` empty (no normal3 transactions); `anchors` encoding 2 only |
| 4 Control | `normal_required` names 2.1 MODE_INSTALL frames; `deny_v1` per D10 |
| 7 LossIdentity | `excluded` is `array<Exclusion>`; `deny_v1` per D10 |
| 8 LaunchEvidence | `coverage_form` 2 only; descriptors are those of emergency successors (tag 2); an exit publishes none (D7, EM16), so tag-3 descriptors never occur |
| 10 Checkpoint | tag-2 authorities only; D8 |
| 11 Archive, 14 Retention (Obligation) | `History3` |
| 15 FinalCut | tag-2 authorities; `cut` names emergency streams |
| 16 ExitPrepare | tag-3 `successors`; `barred:array<uuid>` inserted after `unavailable` |
| 17 ExitCommitted | `normal_protection` uses encoding 3 |
| 19 Publication | acceptance tag 2 only |
| 20 Migration, Reader | minor 1, features 3 |
| 5, 6, 9, 12, 13, 18, 21 | minor 1 only |

### 2.1 golden vectors and negative cases

This second generator is independent of the first and pins only the new 2.1
forms. Its normal3 bytes were cross-checked against the Go normal3 codec
(`DecodeNormalAuthority`/`EncodeNormalAuthority`, `NormalAuthorityHash`, and the
`NormalRef` and `SelectedRef` field encoding). The isolated fixtures contain
synthetic hashes and prove no graph, sync or authority.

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


def nobj(kind, payload):
    head = (b'HFSNOBJ\0' + u16(3) + u16(0) + u16(kind) + u16(0)
            + u32(28 + len(payload)) + u32(len(payload)))
    return head + payload + u32(crc32c(head + payload))


def nref(kind, payload):
    # NormalObjectRef: kind, complete object length, SHA-256 of the payload.
    return u16(kind) + u32(28 + len(payload)) + hashlib.sha256(payload).digest()


# Exit successor authority: cluster1, registry0a rev5, emergency generation23,
# closure99, members/R and S 44/55/66, volume11 gen23 config35 epoch9,
# sequencer A=(44,79), partner B=(55,89), one fence-lineage hash fd*32.
volume = uid(0x11) + uid(0x23) + uid(0x35) + u64(9) + array([uid(0x44), uid(0x55), uid(0x66)])
authority = (uid(1) + uid(0x0a) + u64(5) + uid(0x23) + uid(0x99) + u64(1)
             + bytes([0xcc]) * 32 + array([uid(0x44), uid(0x55), uid(0x66)])
             + array([volume]) + uid(0x44) + uid(0x79) + uid(0x55) + uid(0x89)
             + array([bytes([0xfd]) * 32]))
authority_object = nobj(1, authority)
authority_hash = hashlib.sha256(authority).digest()
authority_ref = b'\x03' + uid(0x11) + nref(1, authority)
successor3 = authority_ref  # SuccessorDescriptor tag 3 has the same body
prospective3 = u16(0) + hashlib.sha256(successor3).digest()
# Pre-emergency normal3 COMMIT choice (kind 4) of origin 66 in its own stream.
stream = uid(1) + uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + uid(0x66) + uid(0x67)
normal_ref = stream + u64(4) + uid(0x66) + uid(0x68) + u16(4) + bytes([0xab]) * 32
record_ref3 = b'\x03\x01' + normal_ref
emergency_ref = (b'\x02\x02\x01\x00\x00' + uid(0x11) + uid(0x23) + uid(0x34)
                 + u64(8) + u64(1) + bytes([0xaa]) * 32)
legacy_ref = b'\x01\x01\x01\x00\x00' + uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + u64(1) + bytes([0xaa]) * 32
assert len(normal_ref) == 178 and len(record_ref3) == 180 and len(authority_ref) == 55
# Selected cut of the predecessor normal3 history (slot serial 3).
certificate = stream[:-32] + uid(0x44) + uid(0x45) + u64(9) + uid(0x44) + uid(0x46) + u16(6) + bytes([0xac]) * 32
slot = bytes([0xa1]) * 32 + uid(0x44) + uid(0x46) + u64(3)
cut3 = b'\x03' + slot + certificate
cut2 = b'\x02' + uid(0x11) + uid(0x23) + uid(0x34) + u64(8) + u64(1)
source_cut = stream + u64(1) + u64(4) + b'\x01' + normal_ref
history3 = (uid(0x11) + array([]) + cut3 + array([source_cut]) + array([record_ref3])
            + b'\x00')
loss_hold = uid(0x98) + uid(0x97)
observation = u64(5) + u64(41) + bytes([0xbe]) * 32 + b'\x01' + b'\x01' + array([loss_hold])
principal = uid(1) + u32(1) + b'u'
legacy_id = principal + uid(0x11) + uid(0x33) + u64(1)
request_id3 = b'\x03' + uid(1) + uid(0x0a) + uid(0x24) + u64(1) + legacy_id


def validate_ref21(value):
    if not value or value[0] not in (2, 3) or len(value) < 2 or value[1] not in (1, 2):
        return 'UNSUPPORTED_TAG'
    if value[0] == 3 and value[1] != 1:
        return 'MODE_CONFUSION'
    if value[0] == 2 and value[1] != 2:
        return 'NO_V2_NORMAL'
    if len(value) != (101 if value[0] == 2 else 180):
        return 'INVALID_LENGTH'
    return 'DECODED_REQUIRES_GRAPH'


assert validate_ref21(record_ref3) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref21(emergency_ref) == 'DECODED_REQUIRES_GRAPH'
assert validate_ref21(legacy_ref) == 'UNSUPPORTED_TAG'
assert validate_ref21(b'\x03\x02' + normal_ref) == 'MODE_CONFUSION'
assert validate_ref21(b'\x02\x01' + emergency_ref[2:]) == 'NO_V2_NORMAL'
assert validate_ref21(record_ref3 + b'\0') == 'INVALID_LENGTH'
assert validate_ref21(b'\x04\x01' + normal_ref) == 'UNSUPPORTED_TAG'


def plan_admissible(source, mode, holds, scope, unavailable, closure_of,
                    acknowledged, survey_clean):
    # D9 preview for actions 1 and 2. source 1 linearizable read, 2 local
    # serializable read, 3 unavailable; mode 1 normal, 2 emergency policy.
    if source not in (1, 2) or mode != 1:
        return False
    if any(volume not in closure_of for volume in unavailable):
        return False  # an unknown closure counts as held
    covered = set(scope) | {closure_of[volume] for volume in unavailable}
    if any(closure in covered for closure, _ in holds):
        return False
    return source == 1 or (acknowledged and survey_clean)


member = {uid(0x99)}
other_hold = [(uid(0x98), uid(0x97))]
known = {uid(0x12): uid(0x98)}
assert plan_admissible(1, 1, other_hold, member, [], {}, False, False)
assert not plan_admissible(1, 1, [(uid(0x99), uid(0x97))], member, [], {}, False, False)
assert not plan_admissible(1, 2, [], member, [], {}, False, False)
assert not plan_admissible(1, 1, other_hold, member, [uid(0x12)], known, False, False)
assert not plan_admissible(1, 1, [], member, [uid(0x13)], known, False, False)
assert plan_admissible(1, 1, [], member, [uid(0x12)], known, False, False)
assert not plan_admissible(2, 1, [], member, [], {}, False, True)
assert not plan_admissible(2, 1, [], member, [], {}, True, False)
assert plan_admissible(2, 1, [], member, [], {}, True, True)
assert not plan_admissible(3, 1, [], member, [], {}, True, True)
for name, value in [('normal3_authority_object', authority_object),
                    ('normal3_authority_ref', authority_ref),
                    ('normal3_prospective_ref', prospective3),
                    ('normal3_record_ref', record_ref3),
                    ('normal3_cut', cut3), ('emergency_cut', cut2),
                    ('history3', history3), ('policy_observation', observation),
                    ('request_id_tag3', request_id3)]:
    print(name, len(value), value.hex(), hashlib.sha256(value).hexdigest())
print('authority_hash', authority_hash.hex())
```

`plan_admissible` is the D9 preview predicate for actions 1 and 2 only: it
refuses an emergency-mode policy, a hold on a scope closure or on the closure
of an `unavailable` volume, and an `unavailable` volume whose closure is
unknown. The mode rule for the other actions is G5 (EM11). `normal3_authority_ref` and the tag-3 descriptor have equal bytes by
definition; `normal3_prospective_ref` hashes that descriptor.

| Vector | Bytes | SHA-256 of exact bytes |
|---|---:|---|
| `normal3_authority_object` | 404 | `d525ee6ece0dc5f18eddb994733559bdcbb752134dadad17cfd0b445005aaf20` |
| `normal3_authority_ref` | 55 | `84ea94d9ed117d397cb8a304e47c7ef4ec1bb67290035538e10bf502f3700b5c` |
| `normal3_prospective_ref` | 34 | `b10593a33e52b5ca654d2e1803bb745e8a6def5eb2391993b917d4a5140da029` |
| `normal3_record_ref` | 180 | `96a76cf3803654559721a48541cd9db05d25454977a0a6cea6c0697f8c0e040e` |
| `normal3_cut` | 251 | `a08ce2f1745a07f313933416e7b3b8836166250b2752b0aa9385e610872d889d` |
| `emergency_cut` | 65 | `361e48b1a41ca2a4f44fc72be62ffbcab3e67cdc7a353bf55b682d499619e041` |
| `history3` | 759 | `1284e69a7db94b77857e895253cee5a18905962859e167fa8f203bc923fed523` |
| `policy_observation` | 86 | `d90d88f771d018e0399f671170ceb95c4b0232094fe7e809d1f8b88f5f44a4fd` |
| `request_id_tag3` | 118 | `bdc122a1ed2d95f3c335d61e3ecb2f126e586beb58fe653c8c2e89a8dfa6e652` |

The authority hash (`NormalAuthorityHash`) of the fixture is
`a9679eb3009a636456c10903aee5c1e90e69e98eae041c5f9b93bf1d0e8d19e5`.

Additional 2.1 negative cases for the codec tasks:

| Invalid input | Required outcome |
|---|---|
| 2.1 bytes with `RecordRef` encoding 1, encoding 2 + NORMAL, encoding 3 + EMERGENCY, `AuthorityRef`/descriptor/acceptance tag 1, payload mode 1, kind 3/36/48–51/54/64, or Artifact kind 12 | Reject; no v1 or v2-normal fallback |
| 2.1 field fixed to 3 (features) holding 1, or 2.0 bytes holding 3 | Unsupported version/feature |
| Tag-3 authority whose volume is not in its `Volumes`, hash not over the payload, wrong object kind, or one closure's volumes naming different authority objects | Reject before use |
| Emergency closure key differing from the tag-3 authority's closure, manifest version or volume set; members differing from R or not three | Activation unsupported |
| `History3` with a tag-3 cut but a missing origin stream (an outside-R origin omitted), an unsorted or duplicate `SourceCut`, `last` presence not matching `through`, or `sources` beside a tag-2 cut | Reject; closure stays gated |
| Normal3 state written as a `Position`/`Vector`, or an E2 stream named by an encoding-3 ref | Reject mode confusion |
| `E_IMPORT` of a normal3 slot out of serial order, a missing `OriginFragment`, a choice treated as DECLINE when absent, or a LegacyLift over normal3 bytes | Reject; outcome stays unknown |
| A normal3 append to a scope volume between INTENT and EXIT_COMMITTED | Reject; no protection or serving |
| Plan whose `origins` omits an S member, or holds an origin outside the enrolled fence targets | Plan invalid |
| Plan whose `observed` holds a hold on a scope closure, an unknown source or mode, a changed revision or digest at INTENT, or source 2 without the clean survey and explicit approval | No INTENT CAS; GATED |
| Successor authority with a recovery generation other than the emergency generation, A = B, a pair node outside R, a volume epoch not above every predecessor, or a barred node missing from `ExitPrepare.barred` | Exit stays gated |
| A barred node's launch in any normal3 role after exit, or a set shrunk by restart/etcd/epoch | Deny before session data |
| `MODE_INSTALL` with payload mode 1, or any mode-E frame after it in that stream | Reject; no fallback to E protection |
| The two exit `PairReceipt`s naming different kind-10 checkpoints; a successor serial-1 baseline or first closure checkpoint `Evidence` that does not match | Exit stays gated |
| `RequestID2` tag 3 after an emergency loss, or the embedded exit namespace colliding with a normal3 loss namespace | Barred identity, refused before path resolution |
| Production LaunchEvidence verification with any `verifier_version` while `lv3` is absent | Refuse |

### Open questions (not decided here)

- **O1.** Releasing E segments and pre-emergency normal3 sources after exit
  (D8 point 5) needs a versioned retention composition (`8r3`/`rr3`).
- **O2.** Converting a 2.0 unit or v1 history into 2.1 is `rr3`'s whole-unit
  import (D1).
- **O3.** Until W2, exit with tag-2 emergency requests stays gated (D10).
- **O4.** (Decided by EM11 below and in Emergency.md "Registry and
  coordination policy".) Which emergency authority wins when the host registry and the etcd
  emergency policy disagree, and the D9 mode rule for actions 3–7, are G5
  (task EM11). D9 source 1 already makes the etcd emergency-policy CAS a gate
  between INTENT and EXCLUDING; EM11 must keep that ordering or revisit D9.
- **O5.** Clearing a barred node after exit (D7) belongs to the membership
  tasks (EM18–EM21).
- **O6.** Importing normal3 transaction frames needs a later version once
  `8w3` defines them (D5).
- **O7.** A survivor whose own etcd member data is lost or corrupt cannot build
  a Plan (D9), so it cannot enter emergency under 2.1. A storage-side hold
  marker written by the loss machine would lift this; that is an owner choice.
- **Follow-up.** Takeover.md l.1517–1524 still calls the emergency-side
  `loss_hold` check open. It needs a one-line cross-reference to D9; that file
  is outside this task.

