#!/usr/bin/env python3
"""Independent golden generator for the E2 Hello, the HFST 2.x greeting body
and E2 protocol messages kinds 1-5 (EM08).

Layouts: Emergency-format.md "Reader, transport, boot and whole-unit migration
gates" (Hello and messages), "Transport and objects in 2.1" (2.1 additions),
Journal-format.md "Shared schemas" (Position, FrameRef, RequestID, Vector,
TerminalResult), Versioning.md rule 2 (greeting carrier) and the EM08
decisions in Versioning.md. Run from this directory:

    python3 -I gen.py > emergency.golden
"""
import struct

u8 = lambda v: struct.pack('>B', v)
u16 = lambda v: struct.pack('>H', v)
u32 = lambda v: struct.pack('>I', v)
u64 = lambda v: struct.pack('>Q', v)
uuid = lambda n: bytes([n]) * 16
h = lambda n: bytes([n]) * 32
opt = lambda v: u8(0) if v is None else u8(1) + v
arr = lambda items: u32(len(items)) + b''.join(items)
blob = lambda b: u32(len(b)) + b


def objref(kind, length, n):
    return u16(kind) + u32(length) + h(n)


def launch(a, b, c):
    return uuid(a) + uuid(b) + uuid(c)


def hello(minor, features, grant, mode, maximum):
    return (b'HFSWIRE2' + u16(2) + u16(minor) + u64(features) + uuid(1) +
            uuid(2) + launch(3, 4, 5) + objref(4, 100, 6) +
            opt(None if grant is None else objref(6, 200, 7)) + u8(mode) +
            u32(maximum))


def greeting(minor, h_bytes, message):
    # 48-byte layout: journal major/minor, revision, limits, cluster.
    return (u16(2) + u16(minor) + u64(9) + u32(message) + u32(8) +
            u64(16 << 20) + u32(16) + uuid(1) + h_bytes)


def position(vol, seq):
    return uuid(vol) + uuid(0x20) + uuid(0x21) + u64(1) + u64(seq)


def frameref(kind, vol, seq, hn):
    if kind == 1:
        return u8(1) + u8(0) + u8(0) + position(vol, seq) + h(hn)
    return u8(2) + u8(1) + uuid(0x30) + u8(1) + uuid(0x31) + position(vol, seq) + h(hn)


def recref(enc, prot, body):
    return u8(enc) + u8(prot) + body


def normalref(seq):
    # OriginStream (cluster, volume, generation, configuration, epoch, origin,
    # journal) || sequence || Launch (node, incarnation) || kind || sha256.
    stream = uuid(1) + uuid(0x40) + uuid(0x41) + uuid(0x42) + u64(1) + uuid(0x43) + uuid(0x44)
    return stream + u64(seq) + uuid(0x43) + uuid(0x45) + u16(4) + h(0x46)


def nobjref(kind, length, n):
    return u16(kind) + u32(length) + h(n)


def message(kind, body):
    return u32(4 + len(body)) + u16(kind) + u16(0) + body


def request_v1(number):
    return uuid(0x50) + blob(b'alice') + uuid(0x51) + uuid(0x52) + u64(number)


def request2(tag, number):
    if tag == 1:
        return u8(1) + request_v1(number)
    if tag == 2:
        return u8(2) + uuid(1) + uuid(0x53) + u64(1) + request_v1(number)
    return u8(3) + uuid(1) + uuid(0x53) + uuid(0x54) + u64(2) + request_v1(number)


def terminal():
    decision = (uuid(0x60) + uuid(0x20) + uuid(0x21) + u64(1) + request2(2, 7) +
                u64(1) + recref(2, 2, frameref(1, 0x60, 5, 0x61)))
    visibility = uuid(0x62) + u64(1) + h(0x63) + u64(1)
    return (u8(1) + u16(0) + opt(uuid(0x64) + uuid(0x65)) + opt(None) +
            opt(decision) + arr([position(0x10, 4)]) + opt(visibility) +
            arr([uuid(0x66), uuid(0x67)]))


def status(code, req, result, historical, excluded):
    return (u16(code) + opt(req) + opt(result) + u8(historical) +
            u8(excluded) + objref(4, 100, 6))


def frame(magic, major, minor):
    return magic + u16(major) + u16(minor) + b'\xee' * 4


vectors = [
    ('hello-2.0', hello(0, 1, None, 2, 8388608)),
    ('hello-2.1-grant', hello(1, 3, True, 2, 4096)),
    ('greeting-2.1', greeting(1, hello(1, 3, True, 2, 4096), 8388756)),
    ('msg-frame-v1', message(1, blob(frame(b'HFSJREC\x00', 1, 0)))),
    ('msg-frame-normal3', message(1, blob(frame(b'HFSNREC\x00', 3, 1)))),
    ('msg-object-2.0', message(2, blob(frame(b'HFS2OBJ\x00', 2, 0)))),
    ('msg-request-2.0', message(3,
        arr([recref(1, 1, frameref(1, 0x10, 3, 0x70)),
             recref(2, 2, frameref(1, 0x10, 4, 0x71)),
             recref(2, 1, frameref(2, 0x10, 4, 0x72))]) +
        arr([objref(2, 300, 0x73), objref(4, 100, 6)]))),
    ('msg-request-2.1', message(3,
        arr([recref(2, 2, frameref(1, 0x10, 4, 0x71)), recref(3, 1, normalref(9))]) +
        arr([objref(10, 400, 0x74)]) +
        arr([nobjref(1, 500, 0x75), nobjref(2, 600, 0x76)]))),
    ('msg-report-2.0', message(4,
        arr([position(0x10, 4), position(0x11, 2)]) + arr([position(0x10, 4)]) +
        arr([position(0x10, 3)]) + arr([position(0x10, 0)]) +
        arr([recref(2, 2, frameref(1, 0x10, 5, 0x77))]) + arr([objref(10, 400, 0x74)]))),
    ('msg-report-2.1', message(4,
        arr([]) + arr([]) + arr([]) + arr([]) + arr([]) + arr([]) +
        arr([nobjref(2, 600, 0x76)]))),
    ('msg-status-terminal', message(5, status(0, request2(2, 7), terminal(), 1, 1))),
    ('msg-status-pending', message(5, status(1, request2(1, 3), None, 0, 0))),
    ('msg-status-unsupported', message(5, status(5, None, None, 0, 0))),
    ('msg-status-2.1-tag3', message(5, status(2, request2(3, 4), None, 1, 0))),
]

for name, data in vectors:
    print(name, data.hex())
