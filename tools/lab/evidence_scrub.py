#!/usr/bin/env python3
"""Clean the evidence of a lab run before it is committed to the public repository.

    evidence_scrub.py DIRECTORY [--check] [--keep-from FILE]...

It replaces, in every text file below DIRECTORY:

  MAC-n     hardware addresses, also inside an IPv6 address made from one
  UUID-n    UUIDs. --keep-from FILE keeps those that FILE lists, one on each line
            (empty lines and lines with # are allowed, anything else is refused):
            the volumes that a run made itself
  SERIAL-n  serial numbers, asset tags and disk identifiers, where smbios (kenv),
            camcontrol, geom, diskinfo, usbconfig and dmidecode print them
  HOME-n    home paths: /home/NAME, /usr/home/NAME, /Users/NAME and the like
  ADDR-n    private IPv4 addresses that are not the lab's own (LAB below)

The same value always gets the same number within one call, in all files, so what was
equal stays equal. The numbers of two calls have nothing to do with each other.

--check changes nothing. It prints file, line and kind, never a value.

Not seen: names of hosts and users, keys, public and other IPv6 addresses, a serial number
that stands alone and nowhere behind its label. Read the evidence all the same.

What cannot be cleaned is named and left alone: BINARY (NUL bytes or compressed), NAME (the
file's name holds a value), LINK (the target of a symbolic link does), SPECIAL (a pipe, a
socket, a device). No link is followed. All new files are written beside the old ones
first and renamed only when every one of them is there.

Work on a copy, after the run has ended, and keep the raw evidence until the result is
read. If the tool is cut off, or fails while it renames, some files are cleaned and others
are not, and a second run would give the same value another number. The new files that it
leaves (.HEX.scrub-PID) show this, and a folder with such a file is refused: throw that
copy away and start again from a new copy of the raw evidence.

Exit 0: clean, or cleaned. 1: --check found something, or something cannot be cleaned.
2: refused or failed.
"""
import argparse
import contextlib
import ipaddress
import os
import re
import stat
import sys
from urllib.parse import unquote

KINDS = ('MAC', 'UUID', 'SERIAL', 'HOME', 'ADDR')
WORD = re.compile(r'\b(%s)-(\d{1,9})\b' % '|'.join(KINDS))
DONE = re.compile(r'(%s)(-\d+)?' % '|'.join(KINDS))
COMPRESSED = (b'\x1f\x8b', b'\x28\xb5\x2f\xfd', b'\xfd7zXZ', b'BZh', b'PK\x03\x04', b'\x04\x22\x4d\x18')

PRIVATE = [ipaddress.ip_network(n) for n in ('10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '100.64.0.0/10')]
# The lab's own, as the repository documents them already.
LAB = [ipaddress.ip_network(n) for n in (
    '172.31.253.0/24',                                       # the switch of the guests hfs-test0 to 2 (Lab-replication.md)
    '172.31.254.0/24',                                       # the link of the NFS7 jail (NFS7-window-plan.md)
    '192.168.251.0/30',                                      # the veth pair of nfs5-daemon.sh and nfs6-profile.sh
    '10.254.254.1/32', '10.254.254.2/32',                    # power-cut-guest.sh
    '10.20.0.123/32', '10.20.0.133/32',                      # Rocky and f3 on vm-public (Guest-vm-window.md) ...
    '10.20.0.0/32', '10.20.0.255/32')]                       # ... and that net itself, but none of its other hosts

HEX = '[0-9A-Fa-f]'
START = r'(?:(?<![0-9A-Za-z])|(?<=\\[nrt]))'  # of a word, also behind the \n of a JSON string
OCTETS = re.compile(START + r'%s{1,2}(?:(?::%s{1,2})+|(?:-%s{2})+)(?![0-9A-Za-z])' % (HEX, HEX, HEX))
CISCO = re.compile(r'(?<![0-9A-Za-z.])%s{4}\.%s{4}\.%s{4}(?!\.?[0-9A-Za-z])' % (HEX, HEX, HEX))
ENX = re.compile(r'(?<=enx)%s{12}(?![0-9A-Za-z])' % HEX)
EUI64 = re.compile(r'(?:(?<=:)(%s{1,4}):|(?<=::))(%s{0,2})[Ff]{2}:[Ff][Ee](%s{2}):(%s{1,4})(?![0-9A-Za-z:])' % (HEX, HEX, HEX, HEX))
UUIDS = re.compile(START + r'%s{8}-%s{4}-%s{4}-%s{4}-%s{12}(?![0-9A-Za-z])' % ((HEX,) * 5))
MACHINE = re.compile(r'(?i)(?:machine|boot)[ _-]?id["\']?\s*[:=]?\s*["\']?([0-9a-f]{32})(?![0-9a-z])')
HOMES = re.compile(r'(?:(?<![\w.-])|(?<=\\[nrt]))(?:/(?:usr/|var/|export/|zroot/)?home|/Users|zroot/home)'
                   r'/[^\s/"\'\\:;,()<>|&*?\[\]{}$`]+')
IPV4 = re.compile(r'(?<!\d)(?<!\d\.)\d{1,3}(?:\.\d{1,3}){3}(?!\d)')

# Group 1 is the value. A label without a colon counts only in the shape of a table or of
# a kernel message, for "the serial number of the disk" is no value. "ident: vm-..." is a
# switch of vm-bhyve.
VALUE = r'(?:\\?"([^"\n\\]*)\\?"|([^\s"<\\][^\n\r"\\]*))'
SERIALS = [re.compile(p, re.M | re.I) for p in (
    r'\bsmbios\.[a-z0-9.]*\.(?:serial|tag)[ \t]*[=:][ \t]*' + VALUE,
    r'(?:\b|(?<=\\[nrt]))(?:serial[ _-]?(?:number|no\.?)|asset[ _-]?tag|wwn(?: device id)?)\\?"?[ \t]*[:=][ \t]*' + VALUE,
    r'(?:\b|(?<=\\[nrt]))(?:serial number|wwn)(?:[ \t]{2,}|\t)([^\s:=][^\n\r"\\]*)',
    r'\b[a-z]+\d+: serial number ([^\s"\\]+)',
    r'\biSerialNumber[ \t]*=[ \t]*0x[0-9a-f]+[ \t]*<([^>\n]*)>',
    r'^[ \t]*(?:ident|lunid|lunname):[ \t]*(?!vm-)(\S[^\n\r]*)',
    r'^[ \t]*(\S[^\n\r]*?)[ \t]+# Disk ident\.',
    r'(?<![\w-])(?-i:DISK-)([^\s/"\'\\,;:)]+?)(?=(?:[ps]\d+[a-h]?)?(?:[\s/"\'\\,;:)]|$))')]
NO_SERIAL = re.compile(r'(?i)(?:\(null\)|<?no string>?|none|null|n/?a|unknown|empty|default string|not (?:specified|provided|available|present|applicable)'
                       r'|no asset (?:tag|information)|to be filled by o\.?e\.?m\.?|system serial number|chassis serial number|base board serial number|(.)\1*)')


LEFT = re.compile(r'\.[0-9a-f]{16}\.scrub-\d+')  # what write_new calls a new file
AGAIN = 'throw this copy away and start again from a new copy of the raw evidence'


class Refused(Exception):
    pass


def octets(text):
    """The digits of the hardware address in text, or ''."""
    parts = [p.zfill(2).lower() for p in re.split('[:-]', text)]
    n = len(parts)
    # The DHCP client identifier 01:MAC, and the two kinds of DUID that end in a MAC.
    if n == 7 and parts[0] == '01' or n in (10, 14) and parts[:2] in (['00', '01'], ['00', '03']):
        parts = parts[-6:]
    elif n not in (6, 7, 8):  # 7: something was put before or behind it. 16 is an MD5 fingerprint
        return ''
    return ''.join(parts)


def mac_key(digits):
    """The 12 digits of the address; the eight-octet form of it counts as the same."""
    if len(digits) == 16 and digits[6:10] == 'fffe':
        digits = digits[:6] + digits[10:]
    return '' if set(digits) <= {'0'} or set(digits) == {'f'} else digits


def macs(text):
    for m in OCTETS.finditer(text):
        yield m.span(), mac_key(octets(m.group()))
    for m in CISCO.finditer(text):
        yield m.span(), mac_key(m.group().replace('.', '').lower())
    for m in ENX.finditer(text):
        yield m.span(), mac_key(m.group().lower())
    for m in EUI64.finditer(text):
        a, b, c, d = (g.lower() for g in m.groups('0'))
        digits = a.zfill(4) + b.zfill(2) + c + d.zfill(4)
        yield m.span(), '%02x' % (int(digits[:2], 16) ^ 2) + digits[2:]  # RFC 4291 turns this bit round


def uuid_key(text):
    key = text.replace('-', '').lower()
    return '' if set(key) in ({'0'}, {'f'}) else key


def uuids(text):
    for m in UUIDS.finditer(text):
        yield m.span(), uuid_key(m.group())
    for m in MACHINE.finditer(text):
        yield m.span(1), uuid_key(m.group(1))


def serials(text):
    """(span, kind, key): a UUID or an address behind such a label is still that."""
    for pattern in SERIALS:
        for m in pattern.finditer(text):
            g = next((i for i in range(1, pattern.groups + 1) if m.group(i) is not None), 0)
            value = m.group(g).rstrip()
            if not g or not value or NO_SERIAL.fullmatch(value) or DONE.fullmatch(value):
                continue
            span = (m.start(g), m.start(g) + len(value))
            if UUIDS.fullmatch(value):
                yield span, 'UUID', uuid_key(value)
            elif OCTETS.fullmatch(value) and octets(value):
                yield span, 'MAC', mac_key(octets(value))
            else:
                yield span, 'SERIAL', unquote(value)


def homes(text):
    for m in HOMES.finditer(text):
        value = m.group().rstrip('.')
        if not value.endswith('/'):
            yield (m.start(), m.start() + len(value)), value


def addresses(text):
    for m in IPV4.finditer(text):
        try:
            a = ipaddress.ip_address(m.group())
        except ValueError:
            continue
        if any(a in n for n in PRIVATE) and not any(a in n for n in LAB):
            yield m.span(), str(a)


def labelled(text):
    """Every value that its own form or its label shows, the surest first."""
    yield from serials(text)
    for kind, find in (('UUID', uuids), ('MAC', macs), ('HOME', homes), ('ADDR', addresses)):
        for span, key in find(text):
            yield span, kind, key


class Scrubber:
    def __init__(self, keep=()):
        self.keep = set(keep)
        self.known = {}      # what a value looks like without its form or label -> (kind, key)
        self.words = {}      # (kind, key) -> word
        self.next = dict.fromkeys(KINDS, 1)
        self.bare = None

    def learn(self, text):
        """First pass, over all files: values that may stand elsewhere without a label."""
        for m in WORD.finditer(text):
            self.next[m.group(1)] = max(self.next[m.group(1)], int(m.group(2)) + 1)
        for _, kind, key in labelled(text):
            if kind in ('MAC', 'UUID') and key and key not in self.keep:
                self.known[key] = (kind, key)
            elif kind == 'SERIAL' and re.fullmatch(r'[\w.-]+', key) and re.search(r'\d', key) \
                    and (len(key) >= 8 or len(key) >= 6 and re.search('[A-Za-z]', key)):
                self.known[key.lower()] = (kind, key)
        self.bare = None

    def bare_values(self, text):
        if self.bare is None:
            longest = sorted(self.known, key=len, reverse=True)
            self.bare = re.compile(r'(?<![0-9A-Za-z])(?:%s)(?=[ps]\d|[^0-9A-Za-z]|$)' % ('|'.join(map(re.escape, longest)) or '(?!)'), re.I)
        for m in self.bare.finditer(text):
            yield (m.span(), *self.known[m.group().lower()])

    def find(self, text):
        """The values to replace, in the order of the text; where two overlap, the first found."""
        spans, taken = [], bytearray(len(text))
        for source in (labelled(text), self.bare_values(text)):
            for (a, b), kind, key in source:
                if key and not any(taken[a:b]):
                    taken[a:b] = b'\1' * (b - a)
                    if not (kind == 'UUID' and key in self.keep):
                        spans.append((a, b, kind, key))
        return sorted(spans)

    def word(self, kind, key):
        if (kind, key) not in self.words:
            self.words[kind, key] = '%s-%d' % (kind, self.next[kind])
            self.next[kind] += 1
        return self.words[kind, key]

    def replace(self, text, spans):
        out, at = [], 0
        for a, b, kind, key in spans:
            out += [text[at:a], self.word(kind, key)]
            at = b
        return ''.join(out) + text[at:]

    def masked(self, text):
        return self.replace(text, self.find(text)).encode('unicode_escape', 'backslashreplace').decode()


class Entry:
    """One name below DIRECTORY. trouble says why it cannot be cleaned."""
    def __init__(self, path, trouble='', text='', info=None):
        self.path, self.trouble, self.text, self.info = path, trouble, text, info
        self.spans = []


def same(a, b):
    return (a.st_ino, a.st_dev, a.st_size, a.st_mtime_ns) == (b.st_ino, b.st_dev, b.st_size, b.st_mtime_ns)


def read_entry(fd, name, path):
    info = os.stat(name, dir_fd=fd, follow_symlinks=False)
    if stat.S_ISLNK(info.st_mode):
        return Entry(path, 'LINK', os.readlink(name, dir_fd=fd))
    if not stat.S_ISREG(info.st_mode):
        return Entry(path, 'SPECIAL')
    with open(os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=fd), 'rb') as f:
        info = os.fstat(f.fileno())
        data = f.read()
    if b'\0' in data or data.startswith(COMPRESSED):
        return Entry(path, 'BINARY')
    return Entry(path, '', data.decode('latin-1'), info)  # latin-1 gives every byte back as it was


def stop(error):
    raise error


def read_tree(top):
    entries = []
    for root, dirs, files, fd in os.fwalk('.', dir_fd=top, follow_symlinks=False, onerror=stop):
        dirs.sort()
        if '.git' in dirs + files:
            raise Refused('DIRECTORY holds a .git: give the folder of one run')
        if any(LEFT.fullmatch(name) for name in files):
            raise Refused('DIRECTORY holds what a run that was cut off has left: ' + AGAIN)
        for name in sorted(dirs + files):
            path = os.path.normpath(os.path.join(root, name))
            if name in files or stat.S_ISLNK(os.stat(name, dir_fd=fd, follow_symlinks=False).st_mode):
                entries.append(read_entry(fd, name, path))
            else:
                entries.append(Entry(path, 'DIRECTORY'))
    return sorted(entries, key=lambda e: e.path)


def read_keep(paths):
    keep = set()
    for n, path in enumerate(paths, 1):
        found = set()
        with open(path, encoding='latin-1') as f:
            for i, line in enumerate(f, 1):
                line = line.strip()
                if line and not line.startswith('#'):
                    if not UUIDS.fullmatch(line):
                        raise Refused('--keep-from number %d, line %d is not one UUID and nothing else' % (n, i))
                    found.add(uuid_key(line))
        if not found:
            raise Refused('--keep-from number %d names no UUID' % n)
        keep |= found
    return keep


def write_new(fd, name, data, info):
    """The new file beside the old one, with its mode and time. Returns its name."""
    new = '.%s.scrub-%s' % (os.urandom(8).hex(), os.getpid())
    out = os.open(new, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=fd)
    try:
        with open(out, 'wb') as f:
            f.write(data)
            f.flush()
            os.fchmod(f.fileno(), stat.S_IMODE(info.st_mode))
            os.utime(f.fileno(), ns=(info.st_atime_ns, info.st_mtime_ns))
            os.fsync(f.fileno())
    except BaseException:
        os.unlink(new, dir_fd=fd)
        raise
    return new


@contextlib.contextmanager
def folder(top, path):
    """The folder of path, opened without a link on the way, and the name in it."""
    *parts, name = path.split('/')
    fd = os.dup(top)
    try:
        for part in parts:
            below = os.open(part, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=fd)
            os.close(fd)
            fd = below
        yield fd, name
    finally:
        os.close(fd)


def unchanged(fd, name, e, show):
    if not same(os.stat(name, dir_fd=fd, follow_symlinks=False), e.info):
        raise Refused('%s changed meanwhile' % show(e.path))


def rewrite(top, changed, texts, show):
    """All new files first, then the names. Nothing has changed if this fails before the first name.
    After that the new files that are left stay, so that the next run refuses the folder."""
    ready, renamed = [], 0
    try:
        for e, text in zip(changed, texts):
            with folder(top, e.path) as (fd, name):
                ready.append((e, write_new(fd, name, text.encode('latin-1'), e.info)))
        for e, _ in ready:
            with folder(top, e.path) as (fd, name):
                unchanged(fd, name, e, show)
        for e, new in ready:
            with folder(top, e.path) as (fd, name):
                unchanged(fd, name, e, show)  # once more: a line written since then would be lost
                os.rename(new, name, src_dir_fd=fd, dst_dir_fd=fd)
            renamed += 1
    except (OSError, Refused) as error:
        why = str(error) if isinstance(error, Refused) else error.strerror
        raise Refused('%s; %s' % (why, 'nothing was changed' if not renamed else
                                  '%d of %d files are cleaned already: %s' % (renamed, len(ready), AGAIN))) from None
    finally:
        for e, new in ready if not renamed else ():
            with folder(top, e.path) as (fd, _):
                os.unlink(new, dir_fd=fd)


def examine(entries, scrubber):
    """Fills in the spans of each file. Returns (path, trouble) of what cannot be cleaned."""
    trouble = []
    for e in entries:
        for text in (e.path, e.text):
            scrubber.learn(text)
    for e in entries:
        spans = scrubber.find(e.text)
        if e.trouble in ('BINARY', 'SPECIAL') or e.trouble == 'LINK' and spans:
            trouble.append((e.path, e.trouble))
        elif not e.trouble:
            e.spans = spans
        if scrubber.find(os.path.basename(e.path)):
            trouble.append((e.path, 'NAME'))
    return trouble


def counts(entries, values):
    parts = []
    for kind in KINDS:
        keys = [key for e in entries for _, _, k, key in e.spans if k == kind]
        n = len(set(keys))
        parts.append('%s %d%s' % (kind, len(keys), ' (%d value%s)' % (n, 's' * (n != 1)) if values and n else ''))
    return ', '.join(parts)


def lines(text, spans):
    """(line, kind) of each span, once. The spans are in the order of the text, which is read once."""
    found, line, at = {}, 1, 0
    for a, _, kind, *_ in spans:
        line, at = line + text.count('\n', at, a), a
        found[line, kind] = None
    return sorted(found)


def check(entries, trouble, scrubber):
    seen = 0
    for e in entries:
        name = scrubber.masked(e.path) if e.spans else ''
        for line, kind in lines(e.text, e.spans):
            print('%s:%d: %s' % (name, line, kind))
            seen += 1
    files = sum(not e.trouble for e in entries)
    if not seen and not trouble:
        print('clean: %d files' % files)
        return 0
    print('found: %s; %d files' % (counts(entries, False), files))
    return 1


def clean(top, entries, trouble, scrubber):
    changed = [e for e in entries if e.spans]
    texts = [scrubber.replace(e.text, e.spans) for e in changed]
    for e, text in zip(changed, texts):
        if scrubber.find(text):
            raise Refused('%s still holds a value after it was cleaned; nothing was changed' % scrubber.masked(e.path))
    rewrite(top, changed, texts, scrubber.masked)
    print('replaced: %s; %d of %d files written' % (counts(entries, True), len(changed), sum(not e.trouble for e in entries)))
    return 1 if trouble else 0


def run(args):
    scrubber = Scrubber(read_keep(args.keep_from))
    top = os.open(args.directory.rstrip('/') or '/', os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        entries = read_tree(top)
        trouble = examine(entries, scrubber)
        for path, kind in trouble:
            print('%s:-: %s' % (scrubber.masked(path), kind))
        if args.check:
            return check(entries, trouble, scrubber)
        return clean(top, entries, trouble, scrubber)
    finally:
        os.close(top)


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument('directory', metavar='DIRECTORY')
    p.add_argument('--check', action='store_true', help='change nothing; print file, line and kind')
    p.add_argument('--keep-from', action='append', default=[], metavar='FILE', help='keep the UUIDs that FILE lists')
    args = p.parse_args(argv)
    try:
        return run(args)
    except Refused as error:
        print('REFUSED %s' % error)
    except OSError as error:  # without its file name, which can hold a value
        print('REFUSED %s; nothing was changed' % error.strerror)
    return 2


if __name__ == '__main__':
    sys.exit(main())
