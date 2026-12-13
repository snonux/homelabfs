# EM04 control-object fixture generator (object kinds 2-4, 6-9, 21 and the
# 50-byte HFS2PTR pointer).
#
# Neither generator in docs/spec/Emergency-format.md emits these objects, so
# this script extends them. u16/u32/u64/uid/array/crc32c/obj/nref are copied
# from the generators; payloads follow the exact field order of the kind rows
# (Emergency-format.md l.396-403, l.664), the shared types (l.338-362), the
# 2.1 Plan of D9 and the D4 Cut/History3 types. The 2.1 history, cut,
# authority ref and observation bytes are the EM01 2.1 generator's own
# vectors. Fixed synthetic bytes only; hashes and refs name no real object and
# the frontier signature is a fixed value that no key verifies.
#
# Run: python3 -I control_fixture.py
import hashlib
import struct


def u16(n):
    return struct.pack('>H', n)


def u32(n):
    return struct.pack('>I', n)


def u64(n):
    return struct.pack('>Q', n)


def i64(n):
    return struct.pack('>q', n)


def uid(n):
    return bytes([n]) * 16


def array(items):
    return u32(len(items)) + b''.join(items)


def none():
    return b'\x00'


def some(value):
    return b'\x01' + value


def crc32c(data):
    crc = 0xffffffff
    for byte in data:
        crc ^= byte
        for _ in range(8):
            crc = (crc >> 1) ^ (0x82f63b78 if crc & 1 else 0)
    return crc ^ 0xffffffff


def obj(kind, payload, minor=0):
    prefix = b'HFS2OBJ\0' + u16(2) + u16(minor) + u16(kind) + u16(0) + u32(len(payload))
    body = prefix + payload
    return body + u32(crc32c(body))


def nobj(kind, payload):
    head = (b'HFSNOBJ\0' + u16(3) + u16(0) + u16(kind) + u16(0)
            + u32(28 + len(payload)) + u32(len(payload)))
    return head + payload + u32(crc32c(head + payload))


def nref(kind, payload):
    return u16(kind) + u32(28 + len(payload)) + hashlib.sha256(payload).digest()


def time(seconds, nanoseconds):
    return i64(seconds) + u32(nanoseconds)


def ref(kind, length, fill):
    # Synthetic ObjectRef: kind, complete object length, SHA-256 fill byte.
    return u16(kind) + u32(length) + bytes([fill]) * 32


def pos(volume, generation, configuration, epoch, sequence):
    return uid(volume) + uid(generation) + uid(configuration) + u64(epoch) + u64(sequence)


def launch(node, incarnation, launch_id):
    return uid(node) + uid(incarnation) + uid(launch_id)


# Shared values: cluster1, run2, transition3, registry0a, emergency
# generation23, designated44, members 44/55/66, closure99 version1 {11}.
registry, cluster, run, transition = uid(0x0a), uid(1), uid(2), uid(3)
generation, designated = uid(0x23), uid(0x44)
members = array([uid(0x44), uid(0x55), uid(0x66)])
closure = uid(0x99) + u64(1) + array([uid(0x11)])
scope = array([closure]) + array([])
budget = (u64(1000) + array([uid(0x11) + u64(500) + u64(400) + u64(50)])
          + u64(10) + u64(10) + u64(10) + u64(10) + u64(10) + time(1700000900, 0))
coordination = uid(0x0c) + array([uid(0x0b)]) + bytes([0xcf]) * 32 + array([])
segment = b'\x03' + uid(0x11) + uid(0x5f) + u64(4096) + bytes([0xd1]) * 32
plan_ref = ref(2, 1800, 0xa2)
control_ref = ref(4, 600, 0xc4)
previous_ref = ref(4, 580, 0xc3)
approval_ref = ref(5, 344, 0xa5)
old_launch = launch(0x55, 0x88, 0x89)
new_launch = launch(0x44, 0x79, 0x7a)
peer = launch(0x66, 0x68, 0x69)

# 2.0 history of volume 11: selected owner position 7/1, one v1 NORMAL
# suffix frame at 7/2, no baseline.
legacy_ref = b'\x01\x01\x01\x00\x00' + pos(0x11, 0x22, 0x33, 7, 2) + bytes([0xaa]) * 32
history = uid(0x11) + array([]) + pos(0x11, 0x22, 0x33, 7, 1) + array([legacy_ref]) + none()

# Flat v1 normal predecessor authority (AuthorityRef tag 1): owner 44/inc77,
# partner 55/inc88, members 44/55/66, coordinator term 9.
normal_v1 = (uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + uid(0x44) + uid(0x55)
             + members + u64(9) + uid(0x77) + uid(0x88))
fence_pred = uid(0x11) + b'\x01' + normal_v1
successor = (b'\x02' + uid(0x11) + cluster + run + generation + transition + designated
             + uid(0x79) + uid(0x7a) + closure + array([pos(0x11, 0x23, 0x34, 8, 0)])
             + members + array([fence_pred]))
domain = old_launch + array([uid(0x22)]) + array([uid(0x5e)])
hashes = bytes([0xb1]) * 32 + bytes([0xb2]) * 32 + bytes([0xb3]) * 32


def plan_head(action):
    return cluster + run + transition + bytes([action]) + control_ref + generation + designated + scope


plan20 = (plan_head(1) + array([history]) + members + array([old_launch]) + array([domain])
          + hashes + array([new_launch]) + array([fence_pred]) + array([successor])
          + array([pos(0x11, 0x22, 0x33, 7, 1)]) + b'\x00' + array([]) + b'\x00' + some(peer)
          + coordination + budget + array([segment]) + u64(1))

# 2.1 Plan (D9): the EM01 2.1 generator's history3, cut3, tag-3 authority ref
# and policy observation (hold on closure98, not a scope closure).
volume = uid(0x11) + uid(0x23) + uid(0x35) + u64(9) + array([uid(0x44), uid(0x55), uid(0x66)])
authority = (uid(1) + uid(0x0a) + u64(5) + uid(0x23) + uid(0x99) + u64(1)
             + bytes([0xcc]) * 32 + array([uid(0x44), uid(0x55), uid(0x66)])
             + array([volume]) + uid(0x44) + uid(0x79) + uid(0x55) + uid(0x89)
             + array([bytes([0xfd]) * 32]))
authority_ref = b'\x03' + uid(0x11) + nref(1, authority)
stream = uid(1) + uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + uid(0x66) + uid(0x67)
normal_ref = stream + u64(4) + uid(0x66) + uid(0x68) + u16(4) + bytes([0xab]) * 32
record_ref3 = b'\x03\x01' + normal_ref
certificate = stream[:-32] + uid(0x44) + uid(0x45) + u64(9) + uid(0x44) + uid(0x46) + u16(6) + bytes([0xac]) * 32
slot = bytes([0xa1]) * 32 + uid(0x44) + uid(0x46) + u64(3)
cut3 = b'\x03' + slot + certificate
source_cut = stream + u64(1) + u64(4) + b'\x01' + normal_ref
history3 = (uid(0x11) + array([]) + cut3 + array([source_cut]) + array([record_ref3])
            + b'\x00')
loss_hold = uid(0x98) + uid(0x97)
observation = u64(5) + u64(41) + bytes([0xbe]) * 32 + b'\x01' + b'\x01' + array([loss_hold])
fence_pred3 = uid(0x11) + authority_ref
successor3 = (b'\x02' + uid(0x11) + cluster + run + generation + transition + designated
              + uid(0x79) + uid(0x7a) + closure + array([pos(0x11, 0x23, 0x34, 8, 0)])
              + members + array([fence_pred3]))
origins = array([uid(0x44), uid(0x55), uid(0x66), uid(0x77)])
plan21 = (plan_head(1) + array([history3]) + members + origins + array([old_launch])
          + array([domain]) + hashes + array([new_launch]) + array([fence_pred3])
          + array([successor3]) + array([cut3]) + b'\x00' + array([]) + b'\x00'
          + some(peer) + coordination + observation + budget + array([segment]) + u64(3))

selection = (plan_ref + control_ref + closure + array([history]) + array([]) + array([])
             + array([]) + array([]) + array([uid(0x11)]) + array([ref(8, 900, 0xe8)])
             + none() + array([]))

# INTENT (phase 1), revision 2, namespace serial 1 with no bars.
control = (registry + cluster + run + u64(2) + some(previous_ref) + transition + generation
           + designated + none() + b'\x01' + some(plan_ref) + some(approval_ref) + u64(1)
           + array([]) + b'\x00' + array([]) + array([]) + scope + array([]) + coordination
           + array([]) + none() + budget)

grant = (registry + cluster + generation + uid(0x60) + control_ref + plan_ref + approval_ref
         + b'\x02' + peer + scope + uid(0x44) + u64(3) + u64(1) + uid(0x61) + array([])
         + budget)

# Second loss: namespace (0a,2) bars (0a,1); one excluded owner stream at 7/3.
loss_identity = (registry + cluster + transition + previous_ref + plan_ref + approval_ref
                 + registry + u64(2) + b'\x01' + array([registry + u64(1)])
                 + array([ref(10, 700, 0xca)]) + array([pos(0x11, 0x22, 0x33, 7, 3)])
                 + b'\x01' + array([segment]))

# Form 2: one prospective ref selecting Plan successor 0 by its exact bytes.
prospective = u16(0) + hashlib.sha256(successor).digest()
attestation = u16(5) + uid(0x62) + u64(512) + bytes([0x5a]) * 32
launch_evidence = (registry + cluster + transition + plan_ref + bytes([0xb1]) * 32 + new_launch
                   + array([old_launch]) + array([uid(0x22)]) + array([uid(0x5e)]) + u64(4)
                   + bytes([0x9a]) * 32 + array([]) + uid(0x31) + u16(2) + u16(0) + b'\x02'
                   + array([prospective]) + u16(2) + attestation)

revocation = (registry + cluster + generation + ref(6, 400, 0x6a) + control_ref + plan_ref
              + approval_ref + u64(2) + b'\x01' + peer + ref(8, 900, 0xe8))

frontier = (registry + cluster + run + u64(1) + none() + control_ref + u64(2) + u64(1)
            + array([]) + b'\x00' + u64(4) + bytes([0x9a]) * 32 + uid(0x63) + uid(0x5e)
            + bytes([0x5f]) * 64)
frontier_object = obj(21, frontier)
frontier_signing = b'HFS-FRONTIER-2\0' + frontier_object[:20] + frontier[:-64]

pointer_body = b'HFS2PTR\0' + control_ref
pointer = pointer_body + u32(crc32c(pointer_body))
assert len(pointer) == 50

for name, value in [('plan_object', obj(2, plan20)),
                    ('plan21_object', obj(2, plan21, 1)),
                    ('selection_object', obj(3, selection)),
                    ('control_object', obj(4, control)),
                    ('grant_object', obj(6, grant)),
                    ('loss_identity_object', obj(7, loss_identity)),
                    ('launch_evidence_object', obj(8, launch_evidence)),
                    ('revocation_object', obj(9, revocation)),
                    ('frontier_object', frontier_object),
                    ('frontier_signing_input', frontier_signing),
                    ('control_pointer', pointer)]:
    print(name, len(value), value.hex(), hashlib.sha256(value).hexdigest())
