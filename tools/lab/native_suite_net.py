"""A real network of three guests on one Linux machine, for the rehearsal of the
native suite (task 205). Each guest is a network namespace on one bridge with the
lab's own address, so a blackhole route here is a real one, of Linux. It says
nothing about FreeBSD's routes. No `ip` command is needed: this speaks netlink.

    python3 native_suite_net.py lab PID0 PID1 PID2     (in the outer namespace)
    python3 native_suite_net.py up ADDRESS             (in a guest: its interface)
    python3 native_suite_net.py alias|unalias ADDRESS  (in a guest)
    python3 native_suite_net.py blackhole|open ADDRESS (in a guest)

All of it runs below `unshare -Urn` or as root in a new network namespace; `lab`
refuses in a namespace that has any interface but lo.
"""
import ctypes
import fcntl
import os
import socket
import struct
import sys

NEWLINK, NEWADDR, DELADDR, NEWROUTE, DELROUTE = 16, 20, 21, 24, 25
REQUEST_ACK, CREATE_EXCL = 0x5, 0x600
IFNAME, MASTER, LINKINFO, NET_NS_PID = 3, 10, 18, 19
INFO_KIND, INFO_DATA, VETH_PEER = 1, 2, 1
BLACKHOLE = 6
GUEST_IF = 'vtnet0'


def attr(kind, data):
    if isinstance(data, str):
        data = data.encode() + b'\0'
    raw = struct.pack('=HH', 4 + len(data), kind) + data
    return raw + b'\0' * (-len(raw) % 4)


def ask(kind, flags, body):
    """Send one request; an error of the kernel is an OSError."""
    with socket.socket(socket.AF_NETLINK, socket.SOCK_RAW, 0) as s:
        s.bind((0, 0))
        s.send(struct.pack('=IHHII', 16 + len(body), kind, REQUEST_ACK | flags, 1, 0) + body)
        code = -struct.unpack_from('=i', s.recv(65536), 16)[0]
        if code:
            raise OSError(code, os.strerror(code))


def link(index=0, up=False):
    return struct.pack('=BxHiII', 0, 0, index, int(up), int(up))


def set_up(name):
    ask(NEWLINK, 0, link(socket.if_nametoindex(name), True))


def address(kind, name, addr, bits):
    a = socket.inet_aton(addr)
    ask(kind, CREATE_EXCL if kind == NEWADDR else 0,
        struct.pack('=BBBBi', socket.AF_INET, bits, 0, 0, socket.if_nametoindex(name)) + attr(2, a) + attr(1, a))


def route(kind, addr):
    ask(kind, CREATE_EXCL if kind == NEWROUTE else 0,
        struct.pack('=BBBBBBBBI', socket.AF_INET, 32, 0, 0, 254, 4 if kind == NEWROUTE else 0, 0, BLACKHOLE, 0) + attr(1, socket.inet_aton(addr)))


def lab(pids):
    if [n for _, n in socket.if_nameindex() if n != 'lo']:
        sys.exit('REFUSED this namespace is not new: it has interfaces')
    ask(NEWLINK, CREATE_EXCL, link() + attr(IFNAME, 'hfslab') + attr(LINKINFO, attr(INFO_KIND, 'bridge')))
    for n, pid in enumerate(pids):
        peer = link() + attr(IFNAME, GUEST_IF) + attr(NET_NS_PID, struct.pack('=I', int(pid)))
        ask(NEWLINK, CREATE_EXCL, link() + attr(IFNAME, 'tap%d' % n) + attr(LINKINFO, attr(INFO_KIND, 'veth') + attr(INFO_DATA, attr(VETH_PEER, peer))))
        ask(NEWLINK, 0, link(socket.if_nametoindex('tap%d' % n)) + attr(MASTER, struct.pack('=I', socket.if_nametoindex('hfslab'))))
        set_up('tap%d' % n)
    set_up('hfslab')
    address(NEWADDR, 'hfslab', '172.31.253.1', 24)


def main(action, *args):
    if action == 'lab':
        lab(args)
    elif action == 'up':
        set_up('lo')
        set_up(GUEST_IF)
        address(NEWADDR, GUEST_IF, args[0], 24)
    elif action in ('alias', 'unalias'):
        address(NEWADDR if action == 'alias' else DELADDR, GUEST_IF, args[0], 32)
    elif action in ('blackhole', 'open'):
        route(NEWROUTE if action == 'blackhole' else DELROUTE, args[0])
    else:
        sys.exit('REFUSED action ' + action)


if __name__ == '__main__':
    main(*sys.argv[1:])
