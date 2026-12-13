# EM02 Approval (object kind 5) fixture generator.
#
# Emergency-format.md l.899-1203 contains no Approval vector, so this script
# extends that generator: u16/u32/u64/uid/crc32c/obj are copied verbatim from
# it and the payload follows the kind-5 row (Emergency-format.md l.399) in
# exact field order. Shared Time/Principal encodings are Journal-format.md
# l.173-174. Fixed synthetic bytes only; no file or network I/O. The
# signature is a fixed fixture value and is not verified by any key.
#
# Run: python3 -I approval_fixture.py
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


def time(seconds, nanoseconds):
    return i64(seconds) + u32(nanoseconds)


plan = u16(2) + u32(24) + bytes([0xa2]) * 32
principal = uid(1) + u32(1) + b'u'
approval_payload = (uid(0x70) + uid(1) + uid(3) + plan + b'\x01' + principal
                    + uid(0x5a) + uid(0x5b) + u32(1000) + uid(0x5c)
                    + bytes([0xb1]) * 32 + uid(0x5d)
                    + time(1700000000, 0) + time(1700000600, 500000000)
                    + u64(1) + uid(0x5e) + bytes([0x5f]) * 64)
approval_object = obj(5, approval_payload)
assert len(approval_payload) == 320
for name, value in [('approval_payload', approval_payload),
                    ('approval_object', approval_object)]:
    print(name, len(value), value.hex(), hashlib.sha256(value).hexdigest())
