"""restart_pair_wire.py (task 8m5): which NFS calls a kill left without an answer, from a capture in the server's VM.

docs/lab/Restart-pair.md, "K2", has the rules. The driver reads each capture of tcpdump with read() and keeps what
told() makes of it: the capture itself has the machines' hardware addresses and names, so it stays in the VM.

A call is told by its XID. The Linux client gives a call that it sends again after a lost connection the same XID,
and the same bytes. Only calls that were there as a whole before the kill count, and only whole connections are
read: a stream of which a part is missing is counted as unread, and the judge then takes nothing from the capture.

told() gives these lines; times are seconds before or after the kill:

  CAPTURE packets N connections N unread N
  KILL at TIME closed SECONDS|never        the time of the kill, and when the server's side of the connection ended
  CALLS KIND before N after N later N      all calls of a kind, answered or not; one that is sent again is no second one.
                                           later: to so many the server said JUKEBOX, so the client made a new one
  AGAIN KIND PROC NAME XID SECONDS answered|unanswered STATUS DONE    a call from before the kill that came again:
                                           what the server answered then, and whether it had been carried out before
  LOST KIND PROC NAME XID SECONDS          one that got no answer, and never came again
"""
import re
import struct

NFS, VERSION, JUKEBOX = 100003, 3, 10008
WRITE, CREATE, MKDIR, REMOVE, RENAME, COMMIT = 7, 8, 9, 12, 14, 21
NAMES = {WRITE: 'WRITE', CREATE: 'CREATE', MKDIR: 'MKDIR', REMOVE: 'REMOVE', RENAME: 'RENAME', COMMIT: 'COMMIT'}
KINDS = ('fsync', 'excl', 'mkdir', 'rm', 'mv')
KIND_OF = {WRITE: 'fsync', COMMIT: 'fsync', MKDIR: 'mkdir', REMOVE: 'rm', RENAME: 'mv'}
EXCLUSIVE = 2
CARRIED_OUT = {'mkdir': 17, 'rm': 2, 'mv': 2}  # the answer to a repeated call that says that the first one had worked
RECORD = re.compile(rb'([a-z]+-\d-\d{6}) ')     # how each record of the writer with fsync begins
CTIME = 76                                     # where it is in an fattr3
MOST = 1 << 26                                 # no record is as large: a length above it is no RPC


class Unreadable(ValueError):
    """The file is no capture that this can read."""


# --- packets ---------------------------------------------------------------------------------------------

def packets(data):
    """(time, frame) of each packet of a pcap file. One that is cut off, or was not kept whole, is an error."""
    forms = {b'\xd4\xc3\xb2\xa1': ('<', 1e6), b'\xa1\xb2\xc3\xd4': ('>', 1e6), b'\x4d\x3c\xb2\xa1': ('<', 1e9), b'\xa1\xb2\x3c\x4d': ('>', 1e9)}
    if data[:4] not in forms or len(data) < 24:
        raise Unreadable('no pcap file')
    order, unit = forms[data[:4]]
    if struct.unpack(order + 'I', data[20:24])[0] & 0xffff != 1:
        raise Unreadable('not from an Ethernet interface')
    at = 24
    while at < len(data):
        if at + 16 > len(data):
            raise Unreadable('the capture ends inside a packet')
        seconds, part, kept, size = struct.unpack(order + '4I', data[at:at + 16])
        if kept != size or at + 16 + kept > len(data):
            raise Unreadable('a packet is not there as a whole')
        yield seconds + part / unit, data[at + 16:at + 16 + kept]
        at += 16 + kept


def segment(frame, port):
    """(from the client?, the client's port, flags, sequence number, data) of a TCP segment of this server, or None."""
    if len(frame) < 34 or frame[12:14] != b'\x08\x00' or frame[14] >> 4 != 4 or frame[23] != 6:
        return None
    ip = 14 + (frame[14] & 15) * 4
    size = struct.unpack('>H', frame[16:18])[0] or len(frame) - 14  # 0: the card cuts a large one into packets
    if struct.unpack('>H', frame[20:22])[0] & 0x3fff:
        raise Unreadable('a packet came in fragments')
    source, target, seq = struct.unpack('>HHI', frame[ip:ip + 8])
    if port not in (source, target):
        return None
    begin = ip + (frame[ip + 12] >> 4) * 4
    return target == port, source if target == port else target, frame[ip + 13], seq, frame[begin:14 + size]


class Stream:
    """One direction of a connection: its bytes in order, however the segments came, cut into RPC records."""

    def __init__(self, first):
        self.first, self.next, self.later, self.rest, self.record = first, 0, {}, b'', b''

    def take(self, seq, data):
        """The records that are whole with this segment."""
        at = (seq - self.first) & 0xffffffff
        if at >= 1 << 31:  # from before the first byte: a probe that keeps the connection alive
            data, at = data[(1 << 32) - at:], 0
        if data:
            self.later[at] = max(self.later.get(at, b''), data, key=len)
        for at in sorted(self.later):
            if at > self.next:
                break
            new = self.later.pop(at)[self.next - at:]
            self.rest += new
            self.next += len(new)
        return list(self.records())

    def records(self):
        while len(self.rest) >= 4:
            head = struct.unpack('>I', self.rest[:4])[0]
            size = head & 0x7fffffff
            if size > MOST:
                raise Unreadable('a stream that is no RPC')
            if len(self.rest) < 4 + size:
                return
            self.record, self.rest = self.record + self.rest[4:4 + size], self.rest[4 + size:]
            if head >> 31:
                whole, self.record = self.record, b''
                yield whole


# --- calls -----------------------------------------------------------------------------------------------

class Xdr:
    def __init__(self, data):
        self.data, self.at = data, 0

    def raw(self, size):
        if self.at + size > len(self.data):
            raise Unreadable('an RPC record is too short')
        self.at += size
        return self.data[self.at - size:self.at]

    def number(self):
        return struct.unpack('>I', self.raw(4))[0]

    def opaque(self):
        size = self.number()
        return self.raw(size + -size % 4)[:size]


class Call:
    def __init__(self, xid, proc, args, connection, at):
        self.xid, self.proc, self.args, self.connection, self.at = xid, proc, args, connection, at
        self.answered = self.status = self.ctime = None
        self.kind, self.name = KIND_OF.get(proc), '-'
        x = Xdr(args)
        if proc in NAMES:
            x.opaque()  # the directory or the file
        if proc in (CREATE, MKDIR, REMOVE, RENAME):
            self.name = x.opaque().decode('ascii', 'replace')
        if proc == CREATE and x.number() == EXCLUSIVE:
            self.kind = 'excl'
        if proc == WRITE:
            x.raw(16)
            found = RECORD.match(x.opaque())
            self.name = found[1].decode() if found else '-'
        if not re.fullmatch(r'[A-Za-z0-9._-]{1,60}', self.name):
            self.name = '?'

    def answer(self, x, at):
        self.answered, self.status = at, x.number()
        if self.kind == 'excl' and self.status == 0:
            if x.number():
                x.opaque()
            if x.number():
                seconds, part = struct.unpack('>II', x.raw(84)[CTIME:])
                self.ctime = seconds + part / 1e9


class Capture:
    """All calls of one client to one port, in the order in which they were there as a whole."""

    def __init__(self, data, port):
        self.packets = self.unread = self.connections = 0
        self.calls, self.closed, self.open = [], [], {}
        for at, frame in packets(data):
            self.packets += 1
            found = segment(frame, port)
            if found:
                self.take(at, *found)
        for connection in self.open.values():
            self.unread += self.holes(connection)

    @staticmethod
    def holes(connection):
        return sum(bool(s.later) for s in connection['streams'].values())

    def take(self, at, client, port, flags, seq, data):
        if flags & 2 and client:
            old = self.open.get(port)
            if old and (seq + 1) & 0xffffffff == old['streams'][True].first:
                return  # the same SYN once more
            self.unread += self.holes(old) if old else 0
            self.connections += 1
            self.open[port] = {'number': self.connections, 'streams': {True: Stream((seq + 1) & 0xffffffff)}, 'waiting': {}}
            return
        connection = self.open.get(port)
        if flags & 2 and connection:
            connection['streams'].setdefault(False, Stream((seq + 1) & 0xffffffff))
            return
        if not client and flags & 5:  # FIN or RST
            self.closed.append(at)
        if not data:
            return
        if not connection or client not in connection['streams']:
            self.unread += 1
            return
        for record in connection['streams'][client].take(seq, data):
            (self.call if client else self.reply)(connection, record, at)

    def call(self, connection, record, at):
        x = Xdr(record)
        xid, kind, version, program, nfs, proc = (x.number() for _ in range(6))
        if kind != 0 or version != 2:
            raise Unreadable('the client sent something that is no RPC call')
        if (program, nfs) != (NFS, VERSION):
            return
        for _ in range(2):  # who asks, and the proof
            x.number()
            x.opaque()
        call = Call(xid, proc, record[x.at:], connection['number'], at)
        self.calls.append(call)
        connection['waiting'][xid] = call

    @staticmethod
    def reply(connection, record, at):
        x = Xdr(record)
        call = connection['waiting'].pop(x.number(), None)
        if x.number() != 1:
            raise Unreadable('the server sent something that is no RPC reply')
        if not call or call.proc not in NAMES:
            return
        if x.number() != 0:
            raise Unreadable('the server denied a call')
        x.number()
        x.opaque()
        if x.number() != 0:
            raise Unreadable('the server did not carry out a call')
        call.answer(x, at)


# --- the kill ---------------------------------------------------------------------------------------------

def second(calls, first):
    """The same call on a later connection, or None; and its first answer that was not "later" (JUKEBOX), for
    which the client sends the same arguments with a new XID."""
    after = [c for c in calls if c.connection > first.connection and (c.proc, c.args) == (first.proc, first.args)]
    again = next((c for c in after if c.xid == first.xid), None)
    if not again:
        return None, None
    return again, next((c for c in after if c.at >= again.at and c.status not in (None, JUKEBOX)), None)


def carried_out(call, answer, killed):
    if answer is None or call.kind == 'fsync':
        return 'unknown'  # a WRITE that is repeated looks like the first one
    if call.kind == 'excl':
        if answer.status == 17:
            return 'half'  # no name is used twice, so this call made the file, and the kill came before its verifier was stored
        return 'unknown' if answer.ctime is None else 'yes' if answer.ctime < killed else 'no'
    return {CARRIED_OUT[call.kind]: 'yes', 0: 'no'}.get(answer.status, 'unknown')


def told(data, port, killed):
    """The lines of the evidence; killed is the time that the server's VM read just before it sent SIGKILL."""
    c = Capture(data, port)
    lines = ['CAPTURE packets %d connections %d unread %d' % (c.packets, c.connections, c.unread)]
    closed = min((t for t in c.closed if t >= killed), default=None)
    lines.append('KILL at %.3f closed ' % killed + ('never' if closed is None else '%.6f' % (closed - killed)))
    ours = [x for x in c.calls if x.kind]
    for kind in KINDS:
        of, later = {}, {(x.xid, x.args) for x in ours if x.kind == kind and x.status == JUKEBOX}
        for x in ours:
            if x.kind == kind:
                of.setdefault((x.xid, x.args), x.at < killed)
        lines.append('CALLS %s before %d after %d later %d' % (kind, sum(of.values()), len(of) - sum(of.values()), len(later)))
    for x in ours:
        if x.at >= killed:
            continue
        again, answer = second(c.calls, x)
        words = '%s %s %s %08x %.6f' % (x.kind, NAMES[x.proc], x.name, x.xid, x.at - killed)
        if again:
            lines.append('AGAIN %s %s %s %s' % (words, 'unanswered' if x.answered is None else 'answered',
                                                'none' if answer is None else answer.status, carried_out(x, answer, killed)))
        elif x.answered is None:
            lines.append('LOST ' + words)
    return '\n'.join(lines) + '\n'
