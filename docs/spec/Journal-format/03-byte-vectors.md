# Journal records and segments, part 3 of 3: Reproducible byte vectors and verification

> **What:** part 3 of 3 of
> [Journal records and segments](../Journal-format.md), lines 624-927 of the
> old single file, moved unchanged except rebased links (task v55). **When:**
> for the literal byte vectors and how they are verified. **Sections:**
> Reproducible byte vectors and verification. This summary is not normative;
> the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## Reproducible byte vectors and verification

The following pure Python snippet is a local format-generation check, not a daemon
codec, filesystem exercise, lab approval or protocol test. It has no file/network
I/O. It generates the exact complete 184-byte OPEN and 228-byte SEAL examples below
and WRITE argument/full candidate plus original-request vectors. The WRITE
candidate is an alternative to SEAL at sequence 2; do not concatenate both into
one history. It is an isolated schema fixture requiring a verified prior catalog
with its expected object/revisions; it is not a committed/recoverable history by
itself. UUID byte fixtures
are nonzero recognizable test values, not actual node/volume identities.

```python
import hashlib
import struct

def crc32c(data):
    crc = 0xffffffff
    for byte in data:
        crc ^= byte
        for _ in range(8):
            crc = (crc >> 1) ^ (0x82f63b78 if crc & 1 else 0)
    return crc ^ 0xffffffff

def frame(kind, seq, payload):
    header = struct.pack(
        '>8sHHHHIIII16s16s16sQQ16s16sqII',
        b'HFSJREC\0', 1, 0, 144, kind, 0, 148 + len(payload),
        len(payload), 0, b'\x11' * 16, b'\x22' * 16, b'\x33' * 16,
        7, seq, b'\x44' * 16, b'\x55' * 16, -1, 123456789, 0)
    assert len(header) == 144
    body = header + payload
    return body + struct.pack('>I', crc32c(body))

assert crc32c(b'123456789') == 0xe3069283
# OPEN: segment UUID, owner kind, absent reporter/incarnation, first=1,
# absent previous seal, 256 MiB maximum.
opened = frame(67, 1, b'\x66' * 16 + b'\x01\x00\x00'
               + struct.pack('>Q', 1) + b'\x00'
               + struct.pack('>Q', 268435456))
seal_payload = (b'\x66' * 16 + struct.pack('>QQQQ', 1, 1, 1, len(opened))
                + hashlib.sha256(opened).digest())
sealed = frame(68, 2, seal_payload)
# WRITE arguments: ObjectID(home=11..., allocation UUIDv4=77..47..87..), offset=2,
# blob length=3, exact bytes 00 ff 41.
allocation = bytes.fromhex('77777777777747778777777777777777')
write = b'\x11' * 16 + allocation + struct.pack('>QI', 2, 3) + b'\x00\xffA'
# Alternative uncommitted WRITE candidate in the same fixture identities.
# Existing regular object revision 3 -> 4; uid/gid1000, mode0644, size5,
# nlink1; all three metadata times exactly (-1,123456789).
object_id = b'\x11' * 16 + allocation
metadata = (struct.pack('>QBIIHQQ', 4, 1, 1000, 1000, 0o644, 5, 1)
            + struct.pack('>qI', -1, 123456789) * 3 + struct.pack('>I', 0))
selected = struct.pack('>I', 1) + object_id + struct.pack('>Q', 3) + metadata
redo = selected + struct.pack('>III', 0, 0, 0)
authorization = (object_id + struct.pack('>Q', 3) + b'\x88' * 16
                 + struct.pack('>QIIII', 1, 1000, 1000, 1, 1000))
dependency = b'\x11' * 16 + b'\x22' * 16 + b'\x33' * 16 + struct.pack('>QQ', 7, 1)
write_payload = (struct.pack('>H', 8) + write + selected + redo + struct.pack('>I', 1)
                 + authorization + struct.pack('>I', 1) + dependency)
write_frame = frame(2, 2, write_payload)
# Canonical LINK request; principal realm 11..., subject b'u'; anchor 22...,
# nonce 33..., number 1. Source volume/view 44.../55..., name b'a\xff';
# destination volume/view 66.../77..., name b'b'; NoReplace; no expectations.
def blob(value):
    return struct.pack('>I', len(value)) + value

original = (struct.pack('>H', 1) + b'\x11' * 16 + blob(b'u')
            + b'\x22' * 16 + b'\x33' * 16 + struct.pack('>Q', 1) + b'\x02'
            + b'\x44' * 16 + b'\x55' * 16 + struct.pack('>I', 1) + blob(b'a\xff')
            + b'\x66' * 16 + b'\x77' * 16 + struct.pack('>I', 1) + blob(b'b')
            + b'\x02' + b'\x00' * 5)
# Internal claim vectors intentionally reuse one RequestID. Different canonical
# requests at that ID must conflict, never adopt the other request's Redo.
request_id = (b'\x11' * 16 + blob(b'u') + b'\x22' * 16 + b'\x33' * 16
              + struct.pack('>Q', 1))
internal_prefix = struct.pack('>H', 1) + request_id + b'\x44' * 16 + b'\x55' * 16
parent_id = b'\x11' * 16 + bytes.fromhex('aaaaaaaaaaaa4aaa8aaaaaaaaaaaaaaa')

def meta(revision, kind, uid, mode, size, nlink):
    return (struct.pack('>QBIIHQQ', revision, kind, uid, 1000, mode, size, nlink)
            + struct.pack('>qI', -1, 123456789) * 3 + struct.pack('>I', 0))

def edit(object_value, expected, after):
    return object_value + struct.pack('>Q', expected) + after

def create_intent(mode):
    # umask0022, inherited uid/gid1000; exact selected parent/new metadata.
    args = parent_id + blob(b'new') + object_id + struct.pack('>BHH', 1, mode, 0o022)
    chosen = (struct.pack('>I', 2)
              + edit(object_id, 0, meta(1, 1, 1000, mode & ~0o022, 0, 1))
              + edit(parent_id, 2, meta(3, 2, 1000, 0o755, 0, 2)))
    return struct.pack('>H', 1) + args + chosen

def setattr_intent(uid):
    args = object_id + struct.pack('>HI', 2, uid)  # bit1 UID, explicit value
    chosen = struct.pack('>I', 1) + edit(object_id, 3, meta(4, 1, uid, 0o644, 5, 1))
    return struct.pack('>H', 10) + args + chosen

create_0600 = internal_prefix + create_intent(0o600)
create_0644 = internal_prefix + create_intent(0o644)
setattr_1000 = internal_prefix + setattr_intent(1000)
setattr_1001 = internal_prefix + setattr_intent(1001)
internal_domain = b'HOMELABFS-INTERNAL\0'
assert create_0600 != create_0644 and setattr_1000 != setattr_1001
assert hashlib.sha256(internal_domain + create_0600).digest() != hashlib.sha256(
    internal_domain + create_0644).digest()
assert hashlib.sha256(internal_domain + setattr_1000).digest() != hashlib.sha256(
    internal_domain + setattr_1001).digest()
# Even two requested modes producing the same 0644 after-image remain distinct.
assert create_intent(0o644) != create_intent(0o666)
# Negative Redo vectors: equal-length alternate metadata is not an allowed replay
# of the claim/binding. Compare the exact selected ObjectEdit subset, not only ID.
assert len(meta(1, 1, 1000, 0o600, 0, 1)) == 75
selected_create_0600 = create_intent(0o600)[-234:]
selected_create_0644 = create_intent(0o644)[-234:]
selected_setattr_1000 = setattr_intent(1000)[-119:]
selected_setattr_1001 = setattr_intent(1001)[-119:]
def metadata_agrees(selected_objects, local_redo_objects):
    # These fixtures have one home; the production rule selects that home's
    # ObjectEdit subset before this exact-byte comparison.
    return selected_objects == local_redo_objects

assert metadata_agrees(selected_create_0600, selected_create_0600)
assert not metadata_agrees(selected_create_0600, selected_create_0644)
assert metadata_agrees(selected_setattr_1000, selected_setattr_1000)
assert not metadata_agrees(selected_setattr_1000, selected_setattr_1001)
assert len(opened) == 184 and len(sealed) == 228 and len(write) == 47
for name, value in [('open', opened), ('seal', sealed), ('write_args', write),
                    ('write_candidate', write_frame), ('original_link', original),
                    ('internal_create_0600', create_0600),
                    ('internal_create_0644', create_0644),
                    ('internal_setattr_uid1000', setattr_1000),
                    ('internal_setattr_uid1001', setattr_1001)]:
    hashed = internal_domain + value if name.startswith('internal_') else value
    print(name, value.hex(), hashlib.sha256(hashed).hexdigest())
```

Internal vectors display the domain-prefixed request digest; other vectors
display SHA-256 of their exact bytes. For each internal pair, admitting the first
at this shared RequestID makes the second an ID_CONFLICT before effects. An
identical retry remains identical. A claimed 0600/UID1000 Intent with the alternate
0644/UID1001 Redo is rejected even if the enclosing CRC is recomputed; metadata
agreement assertions above represent these negative conformance pairs.

Golden output is printed below after the generation check. A future codec must
produce these exact bytes; no Go memory layout or JSON re-encoding is involved.

`open` (184 bytes), SHA-256 `34086338f38533b6d9ccf1fb9a63d3a5e8ae58f6e7975e9eb66db356ee71af54`:

```text
4846534a52454300000100000090004300000000000000b80000002400000000
1111111111111111111111111111111122222222222222222222222222222222
3333333333333333333333333333333300000000000000070000000000000001
4444444444444444444444444444444455555555555555555555555555555555
ffffffffffffffff075bcd150000000066666666666666666666666666666666
0100000000000000000001000000000010000000a767cf05
```

`seal` (228 bytes), SHA-256 `d36d3b3c12a92db25ac5aa726cf02ef48fdb95e1c2ce75044e86ff6bdbb8dfc5`:

```text
4846534a52454300000100000090004400000000000000e40000005000000000
1111111111111111111111111111111122222222222222222222222222222222
3333333333333333333333333333333300000000000000070000000000000002
4444444444444444444444444444444455555555555555555555555555555555
ffffffffffffffff075bcd150000000066666666666666666666666666666666
00000000000000010000000000000001000000000000000100000000000000b8
34086338f38533b6d9ccf1fb9a63d3a5e8ae58f6e7975e9eb66db356ee71af54
4a934d8e
```

`write_args` (47 bytes), SHA-256 `4a65d955f43e0e28259fe9754dda8cdbaba378b63a168c9d38d9d8092da9052a`:

```text
1111111111111111111111111111111177777777777747778777777777777777
00000000000000020000000300ff41
```

`write_candidate` (599 bytes), SHA-256 `ad305048c619b7bb8323e0b5fb2dbaca281532dbbe3adf92687ed0bb255d3204`:

```text
4846534a5245430000010000009000020000000000000257000001c300000000
1111111111111111111111111111111122222222222222222222222222222222
3333333333333333333333333333333300000000000000070000000000000002
4444444444444444444444444444444455555555555555555555555555555555
ffffffffffffffff075bcd150000000000081111111111111111111111111111
11117777777777774777877777777777777700000000000000020000000300ff
4100000001111111111111111111111111111111117777777777774777877777
77777777770000000000000003000000000000000401000003e8000003e801a4
00000000000000050000000000000001ffffffffffffffff075bcd15ffffffff
ffffffff075bcd15ffffffffffffffff075bcd15000000000000000111111111
1111111111111111111111117777777777774777877777777777777700000000
00000003000000000000000401000003e8000003e801a4000000000000000500
00000000000001ffffffffffffffff075bcd15ffffffffffffffff075bcd15ff
ffffffffffffff075bcd15000000000000000000000000000000000000000111
1111111111111111111111111111117777777777774777877777777777777700
0000000000000388888888888888888888888888888888000000000000000100
0003e8000003e800000001000003e80000000111111111111111111111111111
1111112222222222222222222222222222222233333333333333333333333333
333333000000000000000700000000000000017b043c9d
```

`original_link` (153 bytes), SHA-256 `93d01dd563af238c52b3a3aadfd52d3611ad939505f5fc6b275a7389f1832cc7`:

```text
0001111111111111111111111111111111110000000175222222222222222222
2222222222222233333333333333333333333333333333000000000000000102
4444444444444444444444444444444455555555555555555555555555555555
000000010000000261ff66666666666666666666666666666666777777777777
77777777777777777777000000010000000162020000000000
```

`internal_create_0600` (407 bytes), domain-prefixed request digest `151e3b8a14be12c37043564e35ec04e86f5ba4934cb29a2767882be62ad95985`:

```text
0001111111111111111111111111111111110000000175222222222222222222
2222222222222233333333333333333333333333333333000000000000000144
4444444444444444444444444444445555555555555555555555555555555500
0111111111111111111111111111111111aaaaaaaaaaaa4aaa8aaaaaaaaaaaaa
aa000000036e6577111111111111111111111111111111117777777777774777
8777777777777777010180001200000002111111111111111111111111111111
1177777777777747778777777777777777000000000000000000000000000000
0101000003e8000003e8018000000000000000000000000000000001ffffffff
ffffffff075bcd15ffffffffffffffff075bcd15ffffffffffffffff075bcd15
0000000011111111111111111111111111111111aaaaaaaaaaaa4aaa8aaaaaaa
aaaaaaaa0000000000000002000000000000000302000003e8000003e801ed00
000000000000000000000000000002ffffffffffffffff075bcd15ffffffffff
ffffff075bcd15ffffffffffffffff075bcd1500000000
```

`internal_create_0644` (407 bytes), domain-prefixed request digest `90ef217b2a173aae2703a1c2b24248ea56a7f5cdb242642e623b7c2db571d69e`:

```text
0001111111111111111111111111111111110000000175222222222222222222
2222222222222233333333333333333333333333333333000000000000000144
4444444444444444444444444444445555555555555555555555555555555500
0111111111111111111111111111111111aaaaaaaaaaaa4aaa8aaaaaaaaaaaaa
aa000000036e6577111111111111111111111111111111117777777777774777
87777777777777770101a4001200000002111111111111111111111111111111
1177777777777747778777777777777777000000000000000000000000000000
0101000003e8000003e801a400000000000000000000000000000001ffffffff
ffffffff075bcd15ffffffffffffffff075bcd15ffffffffffffffff075bcd15
0000000011111111111111111111111111111111aaaaaaaaaaaa4aaa8aaaaaaa
aaaaaaaa0000000000000002000000000000000302000003e8000003e801ed00
000000000000000000000000000002ffffffffffffffff075bcd15ffffffffff
ffffff075bcd15ffffffffffffffff075bcd1500000000
```

`internal_setattr_uid1000` (254 bytes), domain-prefixed request digest `0d201801c11837a3e9f7c2cfaf3d5806cef5715a2c90b5354a972e88cf7ee8f1`:

```text
0001111111111111111111111111111111110000000175222222222222222222
2222222222222233333333333333333333333333333333000000000000000144
4444444444444444444444444444445555555555555555555555555555555500
0a11111111111111111111111111111111777777777777477787777777777777
770002000003e800000001111111111111111111111111111111117777777777
77477787777777777777770000000000000003000000000000000401000003e8
000003e801a400000000000000050000000000000001ffffffffffffffff075b
cd15ffffffffffffffff075bcd15ffffffffffffffff075bcd1500000000
```

`internal_setattr_uid1001` (254 bytes), domain-prefixed request digest `59965fac92dc63ed8370df4d92b85ac11082af0d84fd477688f75945722ab282`:

```text
0001111111111111111111111111111111110000000175222222222222222222
2222222222222233333333333333333333333333333333000000000000000144
4444444444444444444444444444445555555555555555555555555555555500
0a11111111111111111111111111111111777777777777477787777777777777
770002000003e900000001111111111111111111111111111111117777777777
77477787777777777777770000000000000003000000000000000401000003e9
000003e801a400000000000000050000000000000001ffffffffffffffff075b
cd15ffffffffffffffff075bcd15ffffffffffffffff075bcd1500000000
```

A format validator must reject these negative cases before replay. These are
specified conformance cases, not claims that an implementation has passed them:

| Input/interleaving | Required check/result |
|---|---|
| Flip any one bit in covered header/payload or checksum | CRC mismatch (or bounded prefix rejection before allocation); do not replay. |
| Total 147, total >8 MiB, payload mismatch, count/blob limit+1, arithmetic overflow | Reject before allocation, including when attacker recomputes CRC. |
| Major/minor/kind/header length/flags/reserved unknown; trailing payload byte | Explicit unsupported/corrupt format, preserve bytes, no skipping. |
| Nanos = 1e9, mode outside 07777, size/offset sum >2^63-1, invalid name or bool | Reject valid-CRC semantic corruption. |
| Same internal ID changes CREATE mode/umask, SETATTR value/time source, or selected metadata; Redo disagrees with immutable metadata selection | Exact canonical retry comparison returns ID_CONFLICT; disagreeing Redo is semantic corruption even with a valid CRC. Never invent omitted values after claim/binding. |
| SESSION_CLOSE while any claim is unresolved or any claimed receipt is unretired | Reject closure; every claim must be terminal AND every receipt covered by the protected retirement floor. |
| Duplicate entry/object/group key, unsorted set, unequal duplicate position | Reject; identical network retransmission is the only duplicate-position exception. |
| Sequence 2 before 1; overlapping ranges, seal wrong hash/count, bytes after seal | Hold gap or quarantine corruption, no contiguous ACK/serving. |
| Cut final open frame at every byte; same truncation in a closed/interior frame | Preserve incomplete open tail for reconciliation; closed/interior case blocks recovery. |
| Missing prepare/home/claim/fence graph; graph cycle or evidence recursion | Block closure recovery/protection; never acknowledge only a digest. |
| Decision wrong digest/participant vector, stale term/incarnation, two outcomes | Quarantine/reject authority; never choose by timestamp. |
| Duplicate write/rename/ledger/install from C; old name now names another ID | Exact-ID ordered replay produces one result; revision conflict blocks, no path re-resolution. |
| Retire floor past pending claim; retry after retirement/checkpoint/source removal | Reject unsafe retirement; floor/tombstone/original result wins before paths. |
| CHECKPOINT_ACCEPT without published matching CURRENT/closure peer/dependency | Preserve predecessor and gate; RETENTION must not advance. |

Local review should check every mutation and every Transactions required record
against these tables and run the pure generation snippet. The bounded local
[journal codec tests](../../../internal/journal/record/README.md) now cover parsing,
fuzzing, corruption and allocation limits. These representation checks do not
establish the distributed protocol: future implementation must model delayed
proposals racing promises, majority acceptance/tail loss, closure visibility,
partial checkpoint publication and GC. Native kernel/FUSE, crash, storage sync
and guest-cache tests follow the current approval boundaries in
[AGENTS.md](../../../AGENTS.md) and [Test automation](../../Test-automation.md).
