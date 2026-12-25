#!/usr/bin/env python3
"""Clean the evidence of a lab run before it is committed to the public repository.

    evidence_scrub.py DIRECTORY [--check] [--keep-from FILE]...

It replaces, in every text file below DIRECTORY (evidence_forms.py has each form and label):

  MAC-n     hardware addresses, also inside an IPv6 address made from one
  UUID-n    UUIDs and the machine ID. --keep-from FILE keeps those that FILE lists, one on
            each line (empty lines and lines with # are allowed, anything else is refused):
            the volumes that a run made itself
  SERIAL-n  serial numbers, asset tags and identifiers of disks, where it knows the label:
            those of smbios, camcontrol, geom, diskinfo, usbconfig, dmidecode, smartctl,
            nvme, lsblk, udevadm and bhyve; then also where the same one stands alone
  HOME-n    home paths: /home/NAME, /usr/home/NAME, /Users/NAME and the like
  ADDR-n    private IPv4 addresses that are not the lab's own (LAB in evidence_forms.py)

The same value always gets the same number within one call, in all files, so what was
equal stays equal. The numbers of two calls have nothing to do with each other.

--check changes nothing. It prints file, line and kind, never a value.

"look at this" is a line where a value can only be guessed at. It is not replaced, or it is
and the line may hold more of it than was seen, or something else than a value. A person
decides; a file's name shows ? in its place.

A value with a colour inside is replaced and is such a line. If an address or a path could
end at the colour as well as behind it, all of it gets a word that no other value has.

%s

"clean" means nothing more than that: read the evidence all the same.

Checksums that the evidence holds of its own files are of the raw evidence: they no longer
fit a file that was changed, and stay as they are. The output names each list with such
checksums and says how many; it is no damage. It knows MD5, SHA-1 and SHA-2 of a whole file
in hexadecimal digits, and only in the run that changes the file (or in --check before it).

What cannot be cleaned is named and left alone: BINARY (NUL bytes or compressed), NAME (the
file's name holds a value), LINK (the target of a symbolic link does), SPECIAL (a pipe, a
socket, a device). No link is followed. All new files are written beside the old ones
first and renamed only when every one of them is there.

Work on a copy, after the run has ended, and keep the raw evidence until the result is
read. If the tool is cut off, or fails while it renames, some files are cleaned and others
are not, and a second run would give the same value another number. The new files that it
leaves (.HEX.scrub-PID) show this, and a folder with such a file is refused: throw that
copy away and start again from a new copy of the raw evidence.

Exit 0: nothing found, or all of it replaced. 1: --check found something, or something is
left that a person must look at. 2: refused or failed, whatever the error was, also one
that nobody expected: the last line says whether files were changed.
"""
import argparse
import bisect
import contextlib
import hashlib
import os
import re
import stat
import sys
import types

try:
    import evidence_forms as forms
    from evidence_forms import KINDS
except Exception as broken:  # Python itself would end with 1, which means "look at this" here
    print('REFUSED %s in evidence_forms.py; nothing was changed' % type(broken).__name__)
    sys.exit(2)

NOT_SEEN = """Not seen, and not named either:
- names of hosts and users; keys and passwords; public IPv4 and other IPv6 addresses; the
  lab's own addresses; identifiers of other kinds, such as GUIDs of pools and vdevs, disk
  signatures and names of volumes or accounts;
- a value in another dress. Known are octets with : - or _ between them, or blanks, or four
  digits and a dot; UUIDs with - or _; IPv4 in four plain numbers; and in all of them
  \\uXXXX, \\xXX, %2D, %2F, %3A and a backslash before " / : . _ or -. Not known are, for
  example, base64, a hex dump, an address with blanks that has no letter or stands behind a
  tab, the hexadecimal form of /proc/net, IPv4 with leading zeros or dashes, and
  C:\\Users\\NAME;
- a part of a value: less than five octets, less than three groups of a UUID (four, if they
  have no letter), a home path without home/, a value on three lines or in two rows of a
  table; the rest of a serial number on another line, if it does not look like one;
- a hardware address without separators, or a serial number, that stands nowhere in full
  form or behind a known label; a serial number away from its label if it has no digit, less
  than four characters, a blank in it, or a letter or digit stuck to it; behind "serial",
  "ser" or "sn" one of several words that has small letters and no quotes."""
__doc__ = (__doc__ or '%s') % NOT_SEEN  # python3 -OO leaves the head out

COMPRESSED = (b'\x1f\x8b', b'\x28\xb5\x2f\xfd', b'\xfd7zXZ', b'BZh', b'PK\x03\x04', b'\x04\x22\x4d\x18')

WORDS = re.compile(r'[0-9A-Za-z]+')
BEHIND = re.compile(r'(?=[ps]\d|[^0-9A-Za-z]|\Z)')
HEXES = forms.forms(r'<<H{12}(?:H{4}(?:H{16})?)?>>')
SUMS = forms.forms(r'<<H{32,128}>>')


def first_word(text):
    return re.match(r'[0-9A-Za-z]*', text).group().lower()


LEFT = re.compile(r'\.[0-9a-f]{16}\.scrub-\d+')  # what write_new calls a new file
AGAIN = 'throw this copy away and start again from a new copy of the raw evidence'


class Refused(Exception):
    pass


def two_ends(text, across, blank):
    """Values with a colour inside. If one of blank, which ends at the colour, stands there too and is another
    value, nobody can tell which is meant: all of it gets a word of its own. A serial number is only named."""
    ends = sorted((x[0], x[1], x[2][2], x[2][3]) for x in blank if x[2][3] and x[2][2] != 'SERIAL')
    for x, y, f, plain in across:
        a, b, kind, key, _, _ = f
        i = max(0, bisect.bisect_left(ends, (x,)) - 1)
        others = []
        while key is not None and i < len(ends) and ends[i][0] < y:
            if ends[i][1] > x and ends[i][2] == kind and ends[i][3] != key:
                others.append(ends[i])
            i += 1
        if not others:
            yield x, y, f, plain
        elif kind != 'HOME' or others[0][0] > x or forms.MORE_NAME.match(text, others[0][1]):
            own = '\x1b'.join([key] + [o[3] for o in others])
            yield min(x, others[0][0]), max(y, others[-1][1]), (a, b, kind, own, True, ''), plain
        # else a path and then "# ls" or the like, which is no part of it


class Scrubber:
    def __init__(self, keep=()):
        self.keep = set(keep)
        self.known = {}      # the hex digits of a MAC, a UUID or a WWN -> (kind, key)
        self.serials = {}    # the first word of a serial number, in small letters -> the numbers that begin so
        self.labelled = set()  # serial numbers that a label gave, not a disk's name
        self.homes = {}      # NAME -> the first path that it had
        self.words = {}      # (kind, key) -> word
        self.next = dict.fromkeys(KINDS, 1)

    def learn(self, text):
        """First pass, over all files: values that may stand elsewhere without a label."""
        for m in forms.WORD.finditer(text):
            self.next[m[1]] = max(self.next[m[1]], int(m[2]) + 1)
        for plain in forms.Plain.views(text):
            v = plain.view
            for find in (forms.uuids, forms.macs, forms.homes):  # with a colour inside it can be two things
                self.remember(f for f in find(v) if not plain.coloured(*plain.real(f[0], f[1])))
            found = list(forms.serials(v))
            self.labelled.update(key for _, _, kind, key, _, _ in found if key and kind == 'SERIAL')
            self.remember(found)

    def learn_disks(self, text):
        """Second pass: which part of a disk's name is the number depends on the first."""
        for plain in forms.Plain.views(text):
            self.remember(forms.disk_names(plain.view, self.is_known))

    def remember(self, found):
        for _, _, kind, key, _, _ in found:
            if not key:
                continue
            if kind in ('MAC', 'UUID') or kind == 'SERIAL' and forms.wwn_key(key) == key:
                self.known[key] = (kind, key)
            elif kind == 'HOME':
                self.homes.setdefault(key.rsplit('/', 1)[1], key)
            elif kind == 'SERIAL' and re.fullmatch(r'[0-9A-Za-z][\w.-]{3,}', key, re.A) and re.search(r'\d', key):
                same = self.serials.setdefault(first_word(key), [])
                if key not in same:
                    same.append(key)

    def is_known(self, text):
        return (forms.wwn_key(text) or text) in self.labelled

    def alone(self, v):
        """Known values where neither their form nor a label shows them."""
        for m in HEXES.finditer(v):
            digits = m.group().lower()
            if digits in self.known:
                kind, key = self.known[digits]
                yield *m.span(), kind, None if digits.isdigit() and kind != 'UUID' else key, False, ''  # it can be a counter
        for m in WORDS.finditer(v) if self.serials else ():
            part = forms.PARTITION.fullmatch(m.group())
            for word in (m.group(), part[1] if part else ''):
                got = self.serial_at(v, m.start(), self.serials.get(word.lower(), ()))
                if got:
                    yield got
                    break

    def serial_at(self, v, a, numbers):
        fits = [n for n in numbers if v[a:a + len(n)].lower() == n.lower() and BEHIND.match(v, a + len(n))]
        if not fits:
            return None
        longest = max(map(len, fits))
        fits, text = [n for n in fits if len(n) == longest], v[a:a + longest]
        # In another case than each of two known numbers it is a value of its own.
        key = text if text in fits or len(fits) > 1 else fits[0]
        # A number of digits only, a short one, and what could be a commit prove nothing.
        guess = key.isdigit() or len(key) < 6 or re.fullmatch('[0-9a-f]{7,12}', key)
        return a, a + longest, 'SERIAL', None if guess else key, False, ''

    def found(self, v):
        """All that the finders say, the surest first."""
        yield from forms.serials(v)
        yield from forms.uuids(v)
        yield from forms.macs(v, self.known)
        yield from forms.homes(v, self.homes)
        yield from forms.addresses(v)
        yield from forms.disk_names(v, self.is_known)
        yield from self.alone(v)
        yield from forms.cut(v)
        yield from forms.near_macs(v)
        yield from forms.near_uuids(v)
        yield from forms.near_serials(v)

    def readings(self, text):
        """What found says, with the place in the text and the Plain. With colours in the text it is read
        without them and with blanks for them: a colour can stand inside a value or at its end."""
        read = [[(*plain.real(f[0], f[1]), f, plain) for f in self.found(plain.view)] for plain in forms.Plain.views(text)]
        if len(read) == 1:
            return read[0]
        across = [x for x in read[0] if x[3].coloured(x[0], x[1])]
        rest = [x for x in read[0] if not x[3].coloured(x[0], x[1])]
        return list(two_ends(text, across, read[1])) + read[1] + rest

    def scan(self, text):
        """(what to replace, what to look at) as (start, end, kind, key, quote), in the order of the text.
        Where two overlap, the first finder wins. A guess counts only where nothing else was found."""
        taken, sure, looks, guesses = bytearray(len(text)), [], [], []
        for x, y, (a, b, kind, key, doubt, quote), plain in self.readings(text):
            free = taken.count(0, x, y)
            if key is None:
                if not (kind == 'UUID' and self.keep and self.kept(plain.view[a:b])):
                    guesses.append((x, y, kind, None, ''))
                continue
            if free < y - x:
                if free and key:
                    looks.append((x, y, kind, key, ''))
                continue
            taken[x:y] = b'\1' * (y - x)
            if not key or kind == 'UUID' and key in self.keep:
                continue
            if quote:  # as the label has it: it may be escaped
                at = plain.view.rindex(quote, 0, a)
                quote = text[slice(*plain.real(at, at + 1))]
            sure.append((x, y, kind, key, quote))
            if doubt or plain.coloured(x, y) or kind == 'SERIAL' and self.other_quote(plain, text, a, b):
                looks.append((x, y, kind, key, ''))
        looks += [x for x in guesses if not any(taken[x[0]:x[1]])]
        return sorted(sure), sorted(looks, key=lambda x: x[:3])

    def kept(self, text):
        """Whether it is a part of a UUID that --keep-from keeps."""
        part = forms.uuid_key(text)
        return any(key.startswith(part) or key.endswith(part) for key in self.keep)

    @staticmethod
    def other_quote(plain, text, a, b):
        """Whether the quote behind a value is written in another way than the one before it: \\" inside "..."."""
        v = plain.view
        if not a or v[a - 1] not in '"\'' or v[b:b + 1] != v[a - 1]:
            return False
        return text[slice(*plain.real(a - 1, a))] != text[slice(*plain.real(b, b + 1))]

    def find(self, text):
        return self.scan(text)[0]

    def word(self, kind, key):
        if (kind, key) not in self.words:
            self.words[kind, key] = '%s-%d' % (kind, self.next[kind])
            self.next[kind] += 1
        return self.words[kind, key]

    def replace(self, text, spans):
        out, at = [], 0
        for a, b, kind, key, quote in spans:
            out += [text[at:a], quote, self.word(kind, key), quote]
            at = b
        return ''.join(out) + text[at:]

    def masked(self, path):
        """A path that can be printed: words for values, ? for a guess and for a whole name that may hold more."""
        sure, looks = self.scan(path)
        spans = [(a, b, self.word(kind, key)) for a, b, kind, key, _ in sure]
        for a, b, _, key, _ in looks:
            if key:
                a, b = path.rfind('/', 0, a) + 1, path.find('/', b) % (len(path) + 1)
            spans.append((a, b, '?'))
        out, at = [], 0
        for a, b, word in sorted(spans, key=lambda x: (x[0], -x[1])):
            if b > at:
                out += [path[at:max(at, a)], word]
                at = b
        return (''.join(out) + path[at:]).encode('unicode_escape', 'backslashreplace').decode()


class Entry:
    """One name below DIRECTORY. trouble says why it cannot be cleaned."""
    def __init__(self, path, trouble='', text='', info=None):
        self.path, self.trouble, self.text, self.info = path, trouble, text, info
        self.spans, self.looks = [], []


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
                    if not forms.UUIDS.fullmatch(line):
                        raise Refused('--keep-from number %d, line %d is not one UUID and nothing else' % (n, i))
                    found.add(forms.uuid_key(line))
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


def rewrite(top, changed, texts, show, done):
    """All new files first, then the names; done counts those. Nothing has changed if this fails before the first name.
    After that the new files that are left stay, so that the next run refuses the folder."""
    ready, done.of = [], len(changed)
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
                done.cleaned += 1
    finally:
        for e, new in ready if not done.cleaned else ():
            with folder(top, e.path) as (fd, _):
                os.unlink(new, dir_fd=fd)


def examine(entries, scrubber):
    """Fills in what each file holds. Returns (path, trouble) of what cannot be cleaned."""
    trouble = []
    for learn in (scrubber.learn, scrubber.learn_disks):
        for e in entries:
            learn(e.path)
            learn(e.text)
    for e in entries:
        spans, looks = scrubber.scan(e.text)
        if e.trouble in ('BINARY', 'SPECIAL') or e.trouble == 'LINK' and spans + looks:
            trouble.append((e.path, e.trouble))
        elif not e.trouble:
            e.spans, e.looks = spans, looks
        spans, looks = ([x for x in found if x[1] > e.path.rfind('/')] for found in scrubber.scan(e.path))
        if spans or looks:
            trouble.append((e.path, 'NAME' if spans else 'NAME, look at this'))
    return trouble


def print_sums(entries, scrubber, when):
    """Names the files that hold a checksum of a file that is changed: of its raw bytes, so no name in the list is needed."""
    raw = [e.text.encode('latin-1') for e in entries if e.spans]
    sums = {hashlib.new(kind, data, usedforsecurity=False).hexdigest() for data in raw for kind in ('md5', 'sha1', 'sha224', 'sha256', 'sha384', 'sha512')}
    for e in entries if sums else ():
        n = sum(m.group().lower() in sums for m in SUMS.finditer(e.text))
        if n:
            print('%s:-: %d checksum%s of files here %s, for the files are changed' % (scrubber.masked(e.path), n, 's' * (n != 1), when))


def counts(entries, values):
    parts = []
    for kind in KINDS:
        keys = [key for e in entries for _, _, k, key, _ in e.spans if k == kind]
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


def print_looks(entries, scrubber):
    n = 0
    for e in entries:
        name = scrubber.masked(e.path) if e.looks else ''
        for line, kind in lines(e.text, e.looks):
            print('%s:%d: look at this: %s' % (name, line, kind))
            n += 1
    return n


def check(entries, trouble, scrubber):
    seen = 0
    for e in entries:
        name = scrubber.masked(e.path) if e.spans else ''
        for line, kind in lines(e.text, e.spans):
            print('%s:%d: %s' % (name, line, kind))
            seen += 1
    looks = print_looks(entries, scrubber)
    print_sums(entries, scrubber, 'will no longer fit')
    print(NOT_SEEN)
    files = sum(not e.trouble for e in entries)
    if not seen and not looks and not trouble:
        print('clean, but for what this tool does not see: %d files' % files)
        return 0
    print('found: %s; to look at: %d; %d files' % (counts(entries, False), looks, files))
    return 1


def clean(top, entries, trouble, scrubber, done):
    changed = [e for e in entries if e.spans]
    texts = [scrubber.replace(e.text, e.spans) for e in changed]
    for e, text in zip(changed, texts):
        if scrubber.find(text):
            raise Refused('%s still holds a value after it was cleaned' % scrubber.masked(e.path))
    rewrite(top, changed, texts, scrubber.masked, done)
    looks = print_looks(entries, scrubber)
    print_sums(entries, scrubber, 'no longer fit')
    print(NOT_SEEN)
    print('replaced: %s; to look at: %d; %d of %d files written' % (counts(entries, True), looks, len(changed), sum(not e.trouble for e in entries)))
    return 1 if trouble or looks else 0


def run(args, done):
    scrubber = Scrubber(read_keep(args.keep_from))
    top = os.open(args.directory.rstrip('/') or '/', os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        entries = read_tree(top)
        trouble = examine(entries, scrubber)
        for path, kind in trouble:
            print('%s:-: %s' % (scrubber.masked(path), kind))
        if args.check:
            return check(entries, trouble, scrubber)
        return clean(top, entries, trouble, scrubber, done)
    finally:
        os.close(top)


def refuse(why, done):
    """Exit status 2, also if nobody reads the output any more."""
    state = 'nothing was changed'
    if done.cleaned:
        state = '%d of %d files are cleaned already: %s' % (done.cleaned, done.of, AGAIN)
    try:
        print('REFUSED %s; %s' % (why, state), flush=True)
    except (OSError, ValueError):
        os.dup2(os.open(os.devnull, os.O_WRONLY), 1)  # or Python fails once more when it ends
    return 2


class Parser(argparse.ArgumentParser):
    def error(self, message):
        """Without the message: it names the argument, which can hold a value."""
        self.exit(2, 'REFUSED the arguments: one DIRECTORY, and no other options than --help says; nothing was changed\n')


def main(argv=None):
    p = Parser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument('directory', metavar='DIRECTORY')
    p.add_argument('--check', action='store_true', help='change nothing; print file, line and kind')
    p.add_argument('--keep-from', action='append', default=[], metavar='FILE', help='keep the UUIDs that FILE lists')
    args = p.parse_args(argv)
    done = types.SimpleNamespace(cleaned=0, of=0)
    try:
        result = run(args, done)
        sys.stdout.flush()
        return result
    except Refused as error:
        return refuse(error, done)
    except OSError as error:  # without its file name, which can hold a value
        return refuse(error.strerror, done)
    except BaseException as error:  # its text can hold a value too
        return refuse('for an error in this tool or a stop, %s' % type(error).__name__, done)


if __name__ == '__main__':
    sys.exit(main())
