#!/usr/bin/env python3
"""canary_c6.py (task yk5): C6 of the review of sk5, measured on a real NFS client.

docs/design/Canary-plan/02-workload.md, "CN9 measures on Rocky's kernel client".
Only canary-rehearse.sh --c6 runs it, under the watcher and in the place of the
workload. The canary is mounted at mnt-a then; this works in mnt-a/c6 and mnt-a/c6-lists, never in the
workload's own directory, and with a log of its own.

  canary_c6.py run RUN OUTDIR     on the workstation: everything, about 17 minutes
  canary_c6.py decode PCAP        the NFS calls of a capture, one JSON line each

`run` starts one real `canary-client.py paced` on the client: three rounds, 305 s
apart, the third with a full check. Before and after round 2 and round 3, and
335 s later, it reads:
  1. the calls by procedure, retransmissions and waiting time (/proc/PID/mountstats)
  2. every call on the private wire (its own capture, no tcpdump)
  3. the use of `operations` in the history, from the watcher's metrics
  4. the mount options as the kernel has them
  5. lists: a file made while the directory is held open; a file that another
     process removes while it is open (.nfsXXXX?), and what the check says then

The last line is "RESULT {json}". Exit status: 0 measured and within the budget
(25 operations for a plain round, 40 with the check), 1 over the budget or a
wrong mount option: the pace must be lower, 3 something was not measured.
"""
import json
import os
import re
import socket
import struct
import subprocess
import sys
import time

PORT = 32049
AT = '/run/hfs-c6'  # on the client
PROCS = ('NULL GETATTR SETATTR LOOKUP ACCESS READLINK READ WRITE CREATE MKDIR SYMLINK MKNOD REMOVE RMDIR RENAME LINK READDIR '
         'READDIRPLUS FSSTAT FSINFO PATHCONF COMMIT').split()
PLAIN, CHECKED = 25, 40


def seconds(name, default):
    return float(os.environ.get(name, default))


# --- the wire -------------------------------------------------------------------------------


class Xdr:
    def __init__(self, data):
        self.d, self.at = data, 0

    def u32(self):
        self.at += 4
        return struct.unpack('>I', self.d[self.at - 4:self.at])[0]

    def u64(self):
        return self.u32() << 32 | self.u32()

    def opaque(self):
        n = self.u32()
        data = self.d[self.at:self.at + n]
        self.at += (n + 3) // 4 * 4
        return data

    def sattr(self):
        out = [name for name in ('mode', 'uid', 'gid') if self.u32() and (self.u32(), True)[1]]
        if self.u32():
            out.append('size=%d' % self.u64())
        for name in ('atime', 'mtime'):
            how = self.u32()
            if how:
                out.append(name + (':client' if how == 2 else ':server'))
            if how == 2:
                self.u64()
        return out


def call_of(data):
    """(xid, {proc, ...}) of an NFSv3 call; (xid, None) of a reply; None for anything else."""
    x = Xdr(data)
    xid, kind = x.u32(), x.u32()
    if kind == 1:
        return xid, None
    if kind != 0 or (x.u32(), x.u32(), x.u32()) != (2, 100003, 3):
        return None
    proc = x.u32()
    for _ in range(2):  # credential, verifier
        x.u32()
        x.opaque()
    out = {'proc': PROCS[proc] if proc < len(PROCS) else str(proc)}
    if out['proc'] == 'WRITE':
        out.update(fh=x.opaque().hex(), offset=x.u64(), count=x.u32(), stable=('UNSTABLE', 'DATA_SYNC', 'FILE_SYNC')[x.u32()])
    elif out['proc'] == 'READ':
        out.update(fh=x.opaque().hex(), offset=x.u64(), count=x.u32())
    elif out['proc'] == 'SETATTR':
        out.update(fh=x.opaque().hex(), sets=x.sattr())
    elif out['proc'] == 'CREATE':
        x.opaque()
        name, how = x.opaque().decode('ascii', 'replace'), x.u32()
        out.update(name=name, how=('UNCHECKED', 'GUARDED', 'EXCLUSIVE')[how], sets=x.sattr() if how < 2 else [])
    return xid, out


def packets(path):
    """(time, flow, sequence number, payload) of each TCP segment of a capture with Ethernet frames."""
    with open(path, 'rb') as f:
        if f.read(24)[:4] != struct.pack('<I', 0xa1b2c3d4):
            raise ValueError('%s is no capture of this tool' % path)
        while len(head := f.read(16)) == 16:
            sec, usec, n, _ = struct.unpack('<IIII', head)
            frame = f.read(n)
            if len(frame) < 54 or frame[12:14] != b'\x08\0' or frame[23] != 6:
                continue
            ip = frame[14:]
            size = struct.unpack('>H', ip[2:4])[0] or len(ip)  # 0: a segment that the card would cut
            tcp = ip[(ip[0] & 15) * 4:size]
            source, dest, seq = struct.unpack('>HHI', tcp[:8])
            data = tcp[(tcp[12] >> 4) * 4:]
            if data:
                yield sec + usec / 1e6, (ip[12:16], source, ip[16:20], dest), seq, data


def records(parts):
    """(time, record) of one direction: the segments in order, each byte once; a gap ends it."""
    first = parts[0][1]
    parts = sorted(((seq - first) & 0xffffffff, t, data) for t, seq, data in parts)
    stream, times = bytearray(), []
    for at, t, data in parts:
        if at > 1 << 31:
            continue  # from before the first segment of the capture
        if at > len(stream):
            break
        new = data[len(stream) - at:]
        if new:
            times.append((len(stream), t))
            stream += new
    at, record, began = 0, b'', None
    while at + 4 <= len(stream):
        mark = struct.unpack('>I', stream[at:at + 4])[0]
        n = mark & 0x7fffffff
        if at + 4 + n > len(stream):
            break
        began = began if began is not None else at
        record += bytes(stream[at + 4:at + 4 + n])
        at += 4 + n
        if mark >> 31:
            yield max(t for where, t in times if where <= began), record
            record, began = b'', None


def decode(path):
    """The NFS calls of a capture in the order of their time, each with how long its answer took."""
    flows, calls, answers = {}, [], {}
    for t, flow, seq, data in packets(path):
        flows.setdefault(flow, []).append((t, seq, data))
    for flow, parts in flows.items():
        for t, record in records(parts):
            got = call_of(record) if len(record) >= 24 else None
            if got and got[1] is None:
                answers.setdefault((flow[2:] + flow[:2], got[0]), t)
            elif got:
                calls.append((t, (flow, got[0]), got[1]))
    ends, out = {}, []
    for t, key, call in sorted(calls, key=lambda c: c[0]):
        call.update(at=round(t, 6), wait_ms=round((answers[key] - t) * 1000, 3) if key in answers else None)
        if call['proc'] == 'WRITE':  # does it write again what the server has already?
            call['over_old_data'] = call['offset'] < ends.get(call['fh'], 0)
            ends[call['fh']] = max(ends.get(call['fh'], 0), call['offset'] + call['count'])
        out.append(call)
    return out


def capture(interface, path):
    """Every frame with the server's port, until this process is ended."""
    s = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3))
    s.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 1 << 24)
    s.bind((interface, 0))
    with open(path, 'wb', buffering=0) as f:
        f.write(struct.pack('<IHHiIII', 0xa1b2c3d4, 2, 4, 0, 0, 262144, 1))
        while True:
            frame = s.recv(262144)
            if len(frame) < 54 or frame[12:14] != b'\x08\0' or frame[23] != 6:
                continue
            at = 14 + (frame[14] & 15) * 4
            if PORT in struct.unpack('>HH', frame[at:at + 4]):
                now = time.time()
                f.write(struct.pack('<IIII', int(now), int(now % 1 * 1e6), len(frame), len(frame)) + frame)


# --- on the client ---------------------------------------------------------------------------


def mountstats(text, mount):
    """{procedure: [calls, sent again, time-outs, ms of all calls together]} of one mount."""
    keep, out = False, {}
    for line in text.splitlines():
        if line.startswith('device '):
            keep = ' mounted on %s with ' % mount in line
        m = re.match(r'\s+([A-Z]+): ((?:\d+ ?)+)$', line)
        if keep and m:
            n = [int(v) for v in m[2].split()]
            if len(n) >= 8 and n[0]:
                out[m[1]] = [n[0], n[1] - n[0], n[2], n[7]]
    return out


def options(text, mount):
    """The options of the kernel for a mount, from mountinfo's text."""
    for line in text.splitlines():
        f = line.split()
        if len(f) > 9 and f[4] == mount and '-' in f:
            return sorted(set(f[5].split(',') + f[-1].split(',')))
    return []


def lists(d):
    """What a list shows of a file that was made, and of one that was removed, while it is held open."""
    os.mkdir(d)
    fd = os.open(d, os.O_RDONLY)
    out = {'held_before': sorted(os.listdir(fd))}
    with open(d + '/new', 'w') as f:
        f.write('x')
    out['new_seen_in_the_held_directory'] = 'new' in os.listdir(fd)
    out['new_seen_by_its_name'] = 'new' in os.listdir(d)
    held = open(d + '/new')
    subprocess.run(['unlink', d + '/new'], check=True)
    now = os.listdir(d)
    out['removed_and_open_is_listed_as'] = sorted(n for n in now)
    out['nfs_name'] = any(n.startswith('.nfs') for n in now)
    held.close()
    os.close(fd)
    out['after_the_close'] = sorted(os.listdir(d))
    os.rmdir(d)
    return out


def odd_check(d, log, client):
    """The workload's check while a removed file is held open in its directory, and after it."""
    args = [sys.executable, '-B', client, 'check', '--dir', d, '--log', log, '--seed', 'c6']
    with open(d + '/extra', 'w') as f:
        f.write('x')
    out = {}
    with open(d + '/extra'):
        subprocess.run(['unlink', d + '/extra'], check=True)
        out['listed'] = sorted(n for n in os.listdir(d) if n.startswith('.nfs'))
        out['verdict_with_it'] = verdict(args)
    out['verdict_after_it'] = verdict(args)
    return out


def verdict(args):
    said = [l for l in subprocess.run(args, capture_output=True, text=True).stdout.splitlines() if l.startswith('RESULT ')]
    return json.loads(said[-1][7:]).get('verdict', 'none') if said else 'no result'


def log_facts(path):
    text = open(path).read() if os.path.exists(path) else ''
    at = {k + m[0]: float(m[1]) for k, rx in (('INTENT', r'(?m)^INTENT (\d+) \S+ \S+ ([0-9.]+) '), ('END', r'(?m)^END (\d+) ([0-9.]+) ')) for m in re.findall(rx, text)}
    return dict(at, checked=len(re.findall(r'(?m)^CHECKED ', text)), errors=len(re.findall(r'(?m)^(?:ERR|RERR|BAD|FAILED) ', text)), now=time.time())


def begin(r, card, interval):
    """The capture and the three rounds, each as a unit of its own; needs the holder's namespace."""
    d = r + '/mnt-a/c6'
    pid = open(r + '/holder.pid').read().strip()
    subprocess.run(['nsenter', '--target', pid, '--mount', '--', 'mkdir', '-m', '0700', d], check=True)
    unit = ['systemd-run', '--collect', '--quiet']
    subprocess.run(unit + ['--unit=hfs-c6-dump', sys.executable, '-B', AT + '/canary_c6.py', 'capture', card, AT + '/wire.pcap'], check=True)
    time.sleep(1)
    subprocess.run(unit + ['--unit=hfs-c6-load', '/bin/sh', '-c', 'out=$1; shift; exec "$@" >"$out" 2>&1', 'sh', AT + '/paced.out', 'nsenter', '--target', pid,
                           '--mount', '--', sys.executable, '-B', r + '/bin/canary-client.py', 'paced', '--first', '--dir', d, '--log', AT + '/acks.log',
                           '--seed', 'c6', '--rounds', '3', '--interval', interval, '--check-every', '3'], check=True)
    return {'begun': True}


def remote(argv):
    """One action on the client; its answer is one JSON line."""
    what, args = argv[0], argv[1:]
    if what == 'capture':
        return capture(*args)
    if what == 'begin':
        out = begin(*args)
    elif what == 'stats':
        out = mountstats(open('/proc/self/mountstats').read(), args[0])
    elif what == 'options':
        out = options(open('/proc/self/mountinfo').read(), args[0])
    elif what == 'lists':
        out = lists(args[0])
    elif what == 'odd-check':
        out = odd_check(*args)
    elif what == 'log':
        out = log_facts(args[0])
    else:
        raise ValueError(what)
    print(json.dumps(out))
    return 0


# --- on the workstation ------------------------------------------------------------------------


class Client:
    """The calls of `run`, by the same ssh as the driver's."""

    def __init__(self, run, out):
        self.r, self.out, self.mount = '/var/tmp/hfs-nfs7-' + run, out, '/var/tmp/hfs-nfs7-%s/mnt-a' % run

    def call(self, host, cmd, data=b'', limit=300):
        p = subprocess.run(['ssh', '-o', 'BatchMode=yes', {'rocky': 'root@rocky.lan'}.get(host, host), cmd], input=data, capture_output=True, timeout=limit)
        if p.returncode:
            raise RuntimeError('%s: status %d: %s' % (cmd[:80], p.returncode, p.stderr.decode('utf-8', 'replace').strip()[-300:]))
        return p.stdout

    def ask(self, *args, inside=False):
        ns = 'nsenter --target $(cat %s/holder.pid) --mount -- ' % self.r if inside else ''
        said = self.call('rocky', ns + 'python3 -B %s/canary_c6.py ' % AT + ' '.join(args))
        return json.loads(said.splitlines()[-1])

    def use(self):
        for _ in range(8):  # the watcher removes the file before it writes the new one
            try:
                text = self.call('f3', "doas -n /bin/sh -c 'cat %s/watcher/metrics/*.prom'" % self.r).decode()
            except RuntimeError:
                text = ''
            m = re.search(r'(?m)^homelabfs_history_use\{[^}]*limit="operations"[^}]*\} (\d+)$', text)
            if m:
                return int(m[1])
            time.sleep(2)
        raise RuntimeError('the use of the history was not read')

    def sample(self, name):
        got = {'at': time.time(), 'operations': self.use(), 'calls': self.ask('stats', self.mount, inside=True)}
        with open('%s/%s.json' % (self.out, name), 'w') as f:
            json.dump(got, f, indent=1)
        print('SAMPLE %s: operations %d' % (name, got['operations']), flush=True)
        return got

    def until(self, what, limit):
        t0 = time.monotonic()
        while time.monotonic() - t0 < limit:
            log = self.ask('log', AT + '/acks.log')
            if log['errors']:
                raise RuntimeError('a round had an error')
            if what(log):
                return log
            time.sleep(seconds('C6_POLL_S', 3))
        raise RuntimeError('the rounds did not come so far within %d s' % limit)


def between(a, b):
    """What the samples a and b differ by."""
    calls = {}
    for proc, n in b['calls'].items():
        d = [x - y for x, y in zip(n, a['calls'].get(proc, [0] * 4))]
        if d[0]:
            calls[proc] = d[0]
    again = sum(n[1] for n in b['calls'].values()) - sum(n[1] for n in a['calls'].values())
    return {'operations': b['operations'] - a['operations'], 'calls': calls, 'retrans': again}


def wire(calls, log, n):
    """Round n on the wire: every call with what C6 asks for."""
    mine = [c for c in calls if log['INTENT%d' % n] - 0.05 <= c['at'] <= log['END%d' % n] + 0.05]
    waits = [c['wait_ms'] for c in mine if c['wait_ms'] is not None]
    return {'calls': [{k: v for k, v in c.items() if k not in ('fh', 'at')} for c in mine], 'longest_wait_ms': max(waits, default=None),
            'without_answer': len(mine) - len(waits)}


def measure(c, card):
    interval, quiet, settle = seconds('C6_INTERVAL_S', 305), seconds('C6_LATER_S', 335), seconds('C6_SETTLE_S', 15)
    out = {'options': c.ask('options', c.mount, inside=True)}
    c.ask('begin', c.r, card, '%g' % interval)
    log = c.until(lambda l: 'END1' in l, 120)
    s = {}
    for n in (2, 3):
        early = log['INTENT1'] + (n - 1) * interval - 2 * settle - 5 - log['now']  # by the client's own clock
        time.sleep(max(0, early))
        s['before%d' % n] = c.sample('before-round-%d' % n)
        log = c.until(lambda l: 'END%d' % n in l and (n == 2 or l['checked']), interval + 120)
        time.sleep(settle)
        s['after%d' % n] = c.sample('after-round-%d' % n)
        log = c.ask('log', AT + '/acks.log')
    time.sleep(quiet)
    s['later'] = c.sample('later')
    out.update(plain_round=between(s['before2'], s['after2']), checked_round=between(s['before3'], s['after3']), later=between(s['after3'], s['later']))
    out['lists'] = c.ask('lists', c.mount + '/c6-lists', inside=True)
    out['odd_check'] = c.ask('odd-check', c.mount + '/c6', AT + '/acks.log', c.r + '/bin/canary-client.py', inside=True)
    return out, log


def finish(c, out, log):
    """The capture and the logs come home, the client's directory goes by its names."""
    c.call('rocky', 'systemctl stop hfs-c6-dump.service')
    for name in ('wire.pcap', 'acks.log', 'paced.out'):
        with open('%s/%s' % (c.out, name), 'wb') as f:
            f.write(c.call('rocky', 'cat %s/%s' % (AT, name)))
    c.call('rocky', 'cd %s && for f in wire.pcap acks.log acks.log.run acks.log.lock paced.out canary_c6.py; do [ ! -e $f ] || unlink $f || exit; done; cd / && rmdir %s' % (AT, AT))
    calls = decode(c.out + '/wire.pcap')
    out['wire_round_2'], out['wire_round_3'] = wire(calls, log, 2), wire(calls, log, 3)
    over = [text for bad, text in (
        (out['plain_round']['operations'] > PLAIN, 'a plain round used more than %d operations: lower the pace' % PLAIN),
        (out['checked_round']['operations'] > CHECKED, 'a round with a check used more than %d operations: lower the pace' % CHECKED),
        ('hard' not in out['options'], 'the mount is not hard'),
        ('nocto' in out['options'], 'the mount has nocto')) if bad]
    if not out['wire_round_2']['calls'] or not out['plain_round']['calls']:
        raise RuntimeError('no call of round 2 was seen: nothing was measured')
    return over


def run(name, outdir):
    os.makedirs(outdir)
    c = Client(name, outdir)
    try:
        here = open(os.path.realpath(__file__), 'rb').read()
        c.call('rocky', 'umask 077; mkdir %s && cat >%s/canary_c6.py' % (AT, AT), here)
        mac = re.search(r'(?m)^MAC=(\S+)$', open(os.path.join(os.path.dirname(os.path.realpath(__file__)), 'nfs7-rocky.sh')).read())[1]
        card = c.call('rocky', "ip -o link show | awk -v m=%s 'tolower($0) ~ m {sub(/[:@].*/, \"\", $2); print $2}'" % mac).decode().split()
        if len(card) != 1:
            raise RuntimeError('the private card was not found')
        out, log = measure(c, card[0])
        over = finish(c, out, log)
    except (RuntimeError, ValueError, KeyError, OSError, struct.error, subprocess.SubprocessError) as e:
        print('RESULT ' + json.dumps({'measured': False, 'why': str(e)}))
        return 3
    print('RESULT ' + json.dumps(dict(out, measured=True, over=over), sort_keys=True))
    return 1 if over else 0


def main(argv):
    if len(argv) == 3 and argv[0] == 'run' and re.fullmatch(r'canary-\d{8}-r\d{1,3}', argv[1]):
        return run(*argv[1:])
    if len(argv) == 2 and argv[0] == 'decode':
        for call in decode(argv[1]):
            print(json.dumps(call, sort_keys=True))
        return 0
    if argv and argv[0] in ('capture', 'begin', 'stats', 'options', 'lists', 'odd-check', 'log'):
        return remote(argv)
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
