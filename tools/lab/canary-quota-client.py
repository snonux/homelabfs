#!/usr/bin/env python3
"""canary-quota-client.py (task qk5): a minimal NFSv3 client for the quota
test of canary-dataset-vm.sh. It speaks MOUNT and NFS version 3 over one TCP
connection from a reserved port (RFC 1813, RFC 5531), with no kernel mount:
nothing can hang on the machine, and the server's status is seen as a number.

  fill  --name N   make file N in the export's root and write 64 KiB pieces
                   with FILE_SYNC until the server refuses one. Passes when
                   the refusal is NFS3ERR_NOSPC (28) and bytes were written
  check --name N --bytes B --sha256 H
                   read B bytes of N back; they have the hash that fill printed

Both take --server ADDRESS --port PORT --source ADDRESS and need root (the
reserved port). One RESULT line each; exit status 0 pass, 1 fail, 2 usage.
The data is generated from the file's name: synthetic, the same every time.
"""
import argparse
import hashlib
import socket
import struct
import sys

MOUNT, NFS, PIECE = 100005, 100003, 65536
STATUS = {0: 'NFS3_OK', 5: 'NFS3ERR_IO', 13: 'NFS3ERR_ACCES', 28: 'NFS3ERR_NOSPC', 30: 'NFS3ERR_ROFS',
          69: 'NFS3ERR_DQUOT', 70: 'NFS3ERR_STALE', 10008: 'NFS3ERR_JUKEBOX'}


class Failed(Exception):
    pass


def opaque(b):
    return struct.pack('>I', len(b)) + b + b'\0' * (-len(b) % 4)


class Reply:
    def __init__(self, data):
        self.data, self.at = data, 0

    def u32(self):
        if self.at + 4 > len(self.data):
            raise Failed('a reply was cut short')
        self.at += 4
        return struct.unpack('>I', self.data[self.at - 4:self.at])[0]

    def opaque(self):
        n = self.u32()
        b = self.data[self.at:self.at + n]
        self.at += n + (-n % 4)
        return b

    def skip_attr(self, size):
        """An optional attribute block: post_op_attr 84 bytes, pre_op_attr 24."""
        if self.u32():
            self.at += size


class Client:
    def __init__(self, a):
        self.sock, self.xid = socket.socket(socket.AF_INET, socket.SOCK_STREAM), 0
        self.sock.settimeout(60)
        for port in range(1023, 599, -1):
            try:
                self.sock.bind((a.source, port))
                break
            except OSError:
                continue
        else:
            raise Failed('no reserved port on %s could be bound (root is needed)' % a.source)
        self.sock.connect((a.server, a.port))

    def read(self, n):
        b = b''
        while len(b) < n:
            part = self.sock.recv(n - len(b))
            if not part:
                raise Failed('the server closed the connection')
            b += part
        return b

    def call(self, prog, proc, args):
        self.xid += 1
        cred = opaque(struct.pack('>I', 0) + opaque(b'canary') + struct.pack('>III', 0, 0, 0))
        msg = struct.pack('>IIIIII', self.xid, 0, 2, prog, 3, proc) + struct.pack('>I', 1) + cred + struct.pack('>II', 0, 0) + args
        self.sock.sendall(struct.pack('>I', 0x80000000 | len(msg)) + msg)
        data, last = b'', False
        while not last:
            head = struct.unpack('>I', self.read(4))[0]
            last, data = bool(head & 0x80000000), data + self.read(head & 0x7fffffff)
        r = Reply(data)
        if (r.u32(), r.u32(), r.u32()) != (self.xid, 1, 0):
            raise Failed('the call was not accepted (program %d procedure %d)' % (prog, proc))
        r.u32()
        r.opaque()
        if r.u32() != 0:
            raise Failed('the server did not run program %d procedure %d' % (prog, proc))
        return r

    def root(self):
        r = self.call(MOUNT, 1, opaque(b'/'))
        status = r.u32()
        if status:
            raise Failed('MOUNT of / was refused with status %d' % status)
        return r.opaque()


def name_of(status):
    return '%d (%s)' % (status, STATUS.get(status, 'another status'))


def piece(name, i):
    """64 KiB that depend on the file's name and the piece's number."""
    seed = hashlib.sha256(('%s %d' % (name, i)).encode()).digest()
    return (seed * (PIECE // len(seed) + 1))[:PIECE]


def fill(c, a):
    sattr = struct.pack('>IIIIIII', 1, 0o600, 0, 0, 0, 0, 0)
    r = c.call(NFS, 8, opaque(c.root()) + opaque(a.name.encode()) + struct.pack('>I', 0) + sattr)
    status = r.u32()
    if status or not r.u32():
        raise Failed('CREATE of %s gave status %s and no handle' % (a.name, name_of(status)))
    fh, done, digest, i = r.opaque(), 0, hashlib.sha256(), 0
    while True:
        data = piece(a.name, i)
        r = c.call(NFS, 7, opaque(fh) + struct.pack('>QII', done, len(data), 2) + opaque(data))
        status = r.u32()
        if status:
            break
        r.skip_attr(24)
        r.skip_attr(84)
        if r.u32() != len(data) or r.u32() != 2:
            raise Failed('a WRITE was acknowledged in part or not as FILE_SYNC at offset %d' % done)
        done, i = done + len(data), i + 1
        digest.update(data)
    print('RESULT fill bytes=%d status=%s sha256=%s' % (done, name_of(status), digest.hexdigest()))
    return 0 if status == 28 and done else 1


def check(c, a):
    r = c.call(NFS, 3, opaque(c.root()) + opaque(a.name.encode()))
    status = r.u32()
    if status:
        raise Failed('LOOKUP of %s gave status %s' % (a.name, name_of(status)))
    fh, done, digest = r.opaque(), 0, hashlib.sha256()
    while done < a.bytes:
        r = c.call(NFS, 6, opaque(fh) + struct.pack('>QI', done, min(PIECE, a.bytes - done)))
        status = r.u32()
        if status:
            raise Failed('READ at offset %d gave status %s' % (done, name_of(status)))
        r.skip_attr(84)
        r.u32()
        r.u32()
        data = r.opaque()
        if not data:
            break
        done += len(data)
        digest.update(data)
    same = done == a.bytes and digest.hexdigest() == a.sha256
    print('RESULT check bytes=%d of %d sha256 %s' % (done, a.bytes, 'same' if same else 'DIFFERENT'))
    return 0 if same else 1


def main(argv):
    p = argparse.ArgumentParser()
    p.add_argument('action', choices=('fill', 'check'))
    for name in ('--server', '--source', '--name'):
        p.add_argument(name, required=True)
    p.add_argument('--port', type=int, required=True)
    p.add_argument('--bytes', type=int, default=0)
    p.add_argument('--sha256', default='')
    a = p.parse_args(argv)
    try:
        return {'fill': fill, 'check': check}[a.action](Client(a), a)
    except (Failed, OSError) as e:
        print('RESULT %s FAILED: %s' % (a.action, e))
        return 1


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
