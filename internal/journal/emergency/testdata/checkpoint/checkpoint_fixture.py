# EM06 fixture generator: object kinds 10-20 (checkpoint, archive, snapshot,
# retrieval, retention, final cut, exit prepare, exit committed, replacement,
# publication, migration) and the major-2 data/journal format.json markers.
#
# Neither generator in docs/spec/Emergency-format.md emits these objects, so
# this script extends them. u16/u32/u64/uid/array/crc32c/obj/nref are copied
# from the generators; payloads follow the exact field order of the kind rows
# (Emergency-format.md, "Checkpoint, coverage, archive, final exit and
# migration objects"), the shared encodings above that table, and the 2.1
# changes of D4/D7/D8. The 2.1 history, tag-3 authority ref and encoding-3
# record ref are the EM01 2.1 generator's own bytes. Fixed synthetic bytes
# only; hashes and refs name no real object.
#
# Run: python3 -I checkpoint_fixture.py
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


def nref(kind, payload):
    return u16(kind) + u32(28 + len(payload)) + hashlib.sha256(payload).digest()


def time(seconds, nanoseconds):
    return i64(seconds) + u32(nanoseconds)


def ref(kind, length, fill):
    # Synthetic ObjectRef: kind, complete object length, SHA-256 fill byte.
    return u16(kind) + u32(length) + bytes([fill]) * 32


def pos(volume, generation, configuration, epoch, sequence):
    return uid(volume) + uid(generation) + uid(configuration) + u64(epoch) + u64(sequence)


def e_pos(sequence):
    # Emergency stream of volume 11: generation 23, configuration 34, epoch 8.
    return pos(0x11, 0x23, 0x34, 8, sequence)


def eref(sequence, fill, protection=2):
    # Owner-stream E2 RecordRef (encoding 2) with a synthetic frame hash.
    return b'\x02' + bytes([protection]) + b'\x01\x00\x00' + e_pos(sequence) + bytes([fill]) * 32


def launch(node, incarnation, launch_id):
    return uid(node) + uid(incarnation) + uid(launch_id)


def file(role, home, ident, length, fill):
    return bytes([role]) + uid(home) + uid(ident) + u64(length) + bytes([fill]) * 32


# Shared values as in the EM04 fixtures: cluster1, run2, registry0a,
# emergency generation23, members 44/55/66, closure99 version1 {11}.
registry, cluster, run = uid(0x0a), uid(1), uid(2)
generation = uid(0x23)
members = array([uid(0x44), uid(0x55), uid(0x66)])
closure = uid(0x99) + u64(1) + array([uid(0x11)])
scope = array([closure]) + array([])
budget = (u64(1000) + array([uid(0x11) + u64(500) + u64(400) + u64(50)])
          + u64(10) + u64(10) + u64(10) + u64(10) + u64(10) + time(1700000900, 0))
coordination = uid(0x0c) + array([uid(0x0b)]) + bytes([0xcf]) * 32 + array([])
segment = file(3, 0x11, 0x5f, 4096, 0xd1)
plan_ref = ref(2, 1800, 0xa2)
control_ref = ref(4, 600, 0xc4)
checkpoint_ref = ref(10, 700, 0xca)
publication_ref = ref(19, 500, 0x19)
emergency_authority = b'\x02' + uid(0x11) + ref(1, 637, 0xe1)
visibility = uid(0x99) + u64(1) + bytes([0xcc]) * 32 + u64(1)
namespace = registry + u64(1)

# 2.0 history of volume 11 (EM04 fixture) and the EM01 2.1 history3,
# tag-3 authority ref and encoding-3 record ref.
legacy_ref = b'\x01\x01\x01\x00\x00' + pos(0x11, 0x22, 0x33, 7, 2) + bytes([0xaa]) * 32
history = uid(0x11) + array([]) + pos(0x11, 0x22, 0x33, 7, 1) + array([legacy_ref]) + none()
volume = uid(0x11) + uid(0x23) + uid(0x35) + u64(9) + array([uid(0x44), uid(0x55), uid(0x66)])
authority = (uid(1) + uid(0x0a) + u64(5) + uid(0x23) + uid(0x99) + u64(1)
             + bytes([0xcc]) * 32 + array([uid(0x44), uid(0x55), uid(0x66)])
             + array([volume]) + uid(0x44) + uid(0x79) + uid(0x55) + uid(0x89)
             + array([bytes([0xfd]) * 32]))
authority_ref3 = b'\x03' + uid(0x11) + nref(1, authority)
stream = uid(1) + uid(0x11) + uid(0x22) + uid(0x33) + u64(7) + uid(0x66) + uid(0x67)
normal_ref = stream + u64(4) + uid(0x66) + uid(0x68) + u16(4) + bytes([0xab]) * 32
record_ref3 = b'\x03\x01' + normal_ref
certificate = stream[:-32] + uid(0x44) + uid(0x45) + u64(9) + uid(0x44) + uid(0x46) + u16(6) + bytes([0xac]) * 32
slot = bytes([0xa1]) * 32 + uid(0x44) + uid(0x46) + u64(3)
cut3 = b'\x03' + slot + certificate
source_cut = stream + u64(1) + u64(4) + b'\x01' + normal_ref
history3 = (uid(0x11) + array([]) + cut3 + array([source_cut]) + array([record_ref3])
            + b'\x00')


def checkpoint(required_suffix):
    return (uid(0xc1) + cluster + generation + closure + array([emergency_authority])
            + array([uid(0x11) + uid(0x77)]) + array([e_pos(5)]) + array([e_pos(5)])
            + visibility + none() + array([file(1, 0x11, 0xc1, 2048, 0xd2)])
            + array([file(2, 0x11, 0x77, 100, 0xd3)]) + array([eref(3, 0xaa)])
            + array([ref(18, 300, 0x18)]) + array([]) + array(required_suffix)
            + control_ref + array([namespace]) + b'\x00')


def archive(source_history):
    return (uid(0xa1) + plan_ref + none() + array([segment]) + array([]) + array([])
            + array([]) + array([source_history]) + uid(0xde) + bytes([0xdb]) * 32
            + array([uid(0x48)]) + array([uid(0x4b)]) + ref(13, 400, 0x13)
            + array([uid(0x55)]) + u64(4096))


snapshot = (uid(0x5a) + plan_ref + checkpoint_ref
            + array([uid(0x11) + b'\x01' + u64(101) + u64(201) + uid(0x48),
                     uid(0x11) + b'\x02' + u64(102) + u64(202) + uid(0x48)])
            + control_ref + coordination + array([]) + array([uid(0x48)]))

retrieval = (uid(0x13) + plan_ref + uid(0xde) + bytes([0xdb]) * 32 + array([segment])
             + array([uid(0x48)]) + array([uid(0x4b)]) + u64(4096)
             + launch(0x44, 0x79, 0x7a) + time(1700001000, 0))

# Tag-2 acceptance of the kind-10 checkpoint: E_CHECKPOINT at 8/6 and its
# E_PROTECT at 8/7 (synthetic frame hashes).
acceptance = b'\x02' + uid(0x11) + uid(0xc1) + checkpoint_ref + eref(6, 0xab) + eref(7, 0xac)
coverage = (uid(0x55) + some(uid(0x88)) + b'\x01' + array([e_pos(5)]) + checkpoint_ref
            + array([]) + array([]))


def obligation(h):
    return uid(0x55) + array([h]) + b'\x00' + array([coverage]) + array([])


def retention(h):
    return (uid(0xe4) + none() + plan_ref + checkpoint_ref + array([acceptance])
            + array([publication_ref]) + array([e_pos(4)]) + array([obligation(h)])
            + array([]) + array([]) + control_ref + array([]) + budget)


def receipt(node):
    return (node + array([e_pos(9)]) + array([eref(9, 0xa9)]) + array([])
            + array([segment]) + checkpoint_ref)


receipts = array([receipt(launch(0x44, 0x79, 0x7a)), receipt(launch(0x55, 0x89, 0x8a))])

final_cut = (uid(0xf1) + plan_ref + control_ref + array([e_pos(9)]) + array([closure])
             + array([emergency_authority]) + receipts + array([obligation(history)])
             + array([ref(8, 900, 0xe8)]) + coordination)

# 2.0 exit successor: flat normal authority, owner 44/inc79, partner 55/inc89.
normal_v1 = (uid(0x11) + uid(0x23) + uid(0x35) + u64(9) + uid(0x44) + uid(0x55)
             + members + u64(10) + uid(0x79) + uid(0x89))


def exit_prepare(successor, barred):
    return (uid(0xf1) + plan_ref + ref(15, 2000, 0x15) + array([successor]) + coordination
            + array([visibility]) + array([]) + barred + array([ref(6, 400, 0x6a)])
            + array([ref(9, 400, 0x9a)]))


def exit_committed(mode_install, protection):
    return (uid(0xf1) + ref(16, 800, 0x16) + array([mode_install]) + receipts
            + array(protection) + array([publication_ref]) + array([]) + control_ref)


publication = (uid(0x19) + cluster + closure + uid(0x11) + checkpoint_ref + acceptance
               + uid(0xd0) + uid(0xd8) + u64(301) + u64(302) + checkpoint_ref + e_pos(5)
               + visibility)

# Synthetic embedded frame: only its magic and hash are checked here.
embedded = b'HFSJREC\0' + bytes([0x5e]) * 40
embedded_ref = b'\x02\x02\x01\x00\x00' + e_pos(6) + hashlib.sha256(embedded).digest()
replacement = (uid(0x18) + closure + array([u32(len(embedded)) + embedded])
               + array([embedded_ref]) + array([]) + array([namespace]) + b'\x00')


def reader(component, minor, features):
    return (bytes([component]) + uid(0x44) + uid(0x79) + u16(2) + u16(minor) + u64(features)
            + bytes([0x30 + component]) * 32)


def migration(minor, features, old_pins):
    return (uid(0x20) + cluster + run + array([file(5, 0x01, 0x2f, 1000, 0xe5)]) + scope
            + u16(2) + u16(minor) + u64(features)
            + array([reader(1, minor, features), reader(3, minor, features)])
            + control_ref + checkpoint_ref + array(old_pins) + b'\x01')


def marker(role, minor):
    vol = '11111111-1111-1111-1111-111111111111'
    alloc = '77777777-7777-7777-7777-777777777777'
    return ('{"magic":"HOMELABFS-STORE","major":2,"minor":%d,"role":"%s",'
            '"volume_uuid":"%s","root_object_id":{"home_uuid":"%s",'
            '"allocation_uuid":"%s"}}\n' % (minor, role, vol, vol, alloc)).encode('utf-8')


for name, value in [('checkpoint_object', obj(10, checkpoint([]))),
                    ('checkpoint21_object', obj(10, checkpoint([record_ref3]), 1)),
                    ('archive_object', obj(11, archive(history))),
                    ('archive21_object', obj(11, archive(history3), 1)),
                    ('snapshot_object', obj(12, snapshot)),
                    ('retrieval_object', obj(13, retrieval)),
                    ('retention_object', obj(14, retention(history))),
                    ('retention21_object', obj(14, retention(history3), 1)),
                    ('final_cut_object', obj(15, final_cut)),
                    ('exit_prepare_object', obj(16, exit_prepare(b'\x01' + normal_v1, b''))),
                    ('exit_prepare21_object', obj(16, exit_prepare(authority_ref3, array([uid(0x66)])), 1)),
                    ('exit_committed_object', obj(17, exit_committed(eref(10, 0xa0, 1), []))),
                    ('exit_committed21_object', obj(17, exit_committed(eref(10, 0xa0), [record_ref3]), 1)),
                    ('replacement_object', obj(18, replacement)),
                    ('publication_object', obj(19, publication)),
                    ('migration_object', obj(20, migration(0, 1, [legacy_ref]))),
                    ('migration21_object', obj(20, migration(1, 3, [record_ref3]), 1)),
                    ('data_marker', marker('data', 0)),
                    ('journal_marker', marker('journal', 0)),
                    ('data21_marker', marker('data', 1))]:
    print(name, len(value), value.hex(), hashlib.sha256(value).hexdigest())
