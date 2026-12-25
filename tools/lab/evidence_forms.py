"""What evidence_scrub.py looks for: the forms and labels of the values, one text at a time.

Every finder yields (start, end, kind, key, doubt, quote) for a text in which the escapes are
already read (Plain):

  key    what makes two spellings the same value; '' is no value (a nil UUID, "None");
         None is a guess: it is not replaced, only named
  doubt  the value is replaced, but a person has to look at the line
  quote  what a JSON string needs around a word that takes the place of a number
"""
import bisect
import ipaddress
import re
from urllib.parse import unquote

KINDS = ('MAC', 'UUID', 'SERIAL', 'HOME', 'ADDR')
WORD = re.compile(r'(?<![A-Z])(%s)-(\d{1,9})(?!\d)' % '|'.join(KINDS))
DONE = re.compile(r'(?:%s)(?:-\d+)?(?:[ps]\d+)?' % '|'.join(KINDS))

PRIVATE = [ipaddress.ip_network(n) for n in ('10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '100.64.0.0/10')]
# The lab's own, as the repository documents them already. A new entry needs such a document.
LAB = [ipaddress.ip_network(n) for n in (
    '172.31.253.0/24',                                       # the switch of the guests hfs-test0 to 2 (Lab-replication.md)
    '172.31.254.0/24',                                       # the link of the NFS7 jail (NFS7-window-plan.md)
    '192.168.251.0/30',                                      # the veth pair of nfs5-daemon.sh and nfs6-profile.sh
    '10.254.254.1/32', '10.254.254.2/32',                    # power-cut-guest.sh
    '10.20.0.123/32', '10.20.0.133/32',                      # Rocky and f3 on vm-public (Guest-vm-window.md) ...
    '10.20.0.0/32', '10.20.0.255/32')]                       # ... and that net itself, but none of its other hosts


def forms(pattern, flags=re.A):
    """H is one hex digit; << and >> say that no hex digit stands before or behind."""
    return re.compile(pattern.replace('<<', '(?<!H)').replace('>>', '(?!H)').replace('H', '[0-9A-Fa-f]'), flags)


# --- escapes -------------------------------------------------------------------------------

ESCAPES = re.compile(r'(?<!\\)\\+(?:u([0-9A-Fa-f]{4})|x([0-9A-Fa-f]{2})|([nrt"/:._-]))|%(2[DdFf]|3[Aa])', re.A)
# ESC as a byte, as \u001b, \x1b, \033, \e[, %1B or cat -v write it, and the one-byte CSI as \u009b or \x9b.
TERMINAL = re.compile(r'\x1b|\\(?:u00[19][bB]|x1[bB]|033|e\[)|%1[bB]|\^\[\[[0-9;]*[mK]|(?<!\\x[89A-Fa-f][0-9A-Fa-f])(?<!\\x[89A-Fa-f][0-9A-Fa-f]\\)\\x9[bB]')
LETTERS = re.compile(r'[\xc2-\xdf][\x80-\xbf]|[\xe0-\xef][\x80-\xbf]{2}|[\xf0-\xf4][\x80-\xbf]{3}|\x9b')  # UTF-8, read as latin-1


def terminal(text):
    """Whether it holds a terminal escape sequence. The byte 0x9b is one where it is no part of a letter in UTF-8."""
    if TERMINAL.search(text):
        return True
    for m in LETTERS.finditer(text) if '\x9b' in text else ():
        if '\x9b' in m.group() and m.group().encode('latin-1').decode('utf-8', 'replace')[0] in '\x9b\ufffd':
            return True
    return False


class Plain:
    """text as a person reads it: \\n, \\", \\:, \\u003c, \\x2d, %3A are what they stand for."""
    def __init__(self, text):
        self.view, self.starts, self.parts = text, [], []
        out, at, n = [], 0, 0
        for m in ESCAPES.finditer(text):
            code = m[1] or m[2] or m[4]
            char = chr(int(code, 16)) if code else {'n': '\n', 'r': '\r', 't': '\t'}.get(m[3], m[3])
            char = char if ' ' <= char <= '~' or char in '\n\r\t' else ' '
            for a, b, piece in ((at, m.start(), text[at:m.start()]), (m.start(), m.end(), char)):
                if piece:
                    self.starts.append(n)
                    self.parts.append((a, b, len(piece) == b - a))
                    out.append(piece)
                    n += len(piece)
            at = m.end()
        if out:
            self.starts.append(n)
            self.parts.append((at, len(text), True))
            self.view = ''.join(out) + text[at:]

    def real(self, a, b):
        """Where view[a:b] stands in the text."""
        if not self.starts:
            return a, b
        i, j = (bisect.bisect_right(self.starts, x) - 1 for x in (a, b - 1))
        (first, _, same), (start, end, plain) = self.parts[i], self.parts[j]
        return first + (a - self.starts[i]) * same, start + b - self.starts[j] if plain else end


# --- hardware addresses ----------------------------------------------------------------------

OCTETS = forms(r'<<H{1,2}(?:(?::H{1,2})+|(?:-HH)+)>>')
DOTTED = forms(r'(?<![0-9A-Fa-f.])H{4}\.H{4}\.H{4}(?!\.?H)')
EUI64 = forms(r'(?:(?<=:)(H{1,4}):|(?<=::))(H{0,2})[Ff]{2}:[Ff][Ee](HH):(H{1,4})(?![0-9A-Fa-f:])')
BARE12 = [forms(p, re.A | re.I) for p in (
    r'(?:enx|wlx|wwx)(H{12})>>',
    r'(?<![\w.])(?:8000|(?=[0-9.]*[a-f])H{4})\.(H{12})>>',  # the identifier of a Linux bridge
    r'(?<![a-z])(?:mac|hwaddr|lladdr|ether)(?:[ _-]?addr(?:ess)?)?["\']?[ \t]*[:= ][ \t]*["\']?(H{12})>>')]
UNDERSCORES = forms(r'<<HH(?:_HH){5,7}>>')
BLANKS = forms(r'<<(?<!HH )(?<!:\t)HH(?: HH){5}>>(?! HH>>)')  # not behind a colon and a tab: machine code of objdump
FIVE = forms(r'(?<![0-9A-Fa-f:])HH(?::HH){4}(?!:?H|::)|(?<![0-9A-Fa-f-])(?=[0-9-]{0,13}[A-Fa-f])HH(?:-HH){4}(?!-?H)')
COLONS = forms(r'(?<![0-9A-Fa-f:])[0-9A-Fa-f:]{17,60}(?![0-9A-Fa-f:])')


def mac_key(digits):
    """The 12 digits of the address; the eight-octet form of it counts as the same."""
    digits = digits.lower()
    if len(digits) == 16 and digits[6:10] == 'fffe':
        digits = digits[:6] + digits[10:]
    return '' if set(digits) <= {'0'} or set(digits) == {'f'} else digits


def is_date(parts):
    month, day, hour, minute, second = map(int, parts[1:])
    return 1 <= month <= 12 and 1 <= day <= 31 and hour < 24 and minute < 60 and second < 61


def octets(v, m, known):
    """The address in a run of octets: (start, end, key, doubt), or None. Without known, only what is sure."""
    a, b, text = m.start(), m.end(), m.group()
    raw = re.split('[:-]', text)
    parts, n = [p.zfill(2) for p in raw], len(raw)
    one_digit = any(len(p) == 1 for p in raw)
    if one_digit and re.search(r'[0-9A-Fa-f:]:$', v[max(0, a - 2):a]):
        return None  # the end of an IPv6 address
    if n == 7 and v[a - 1:a].isalpha():
        a, raw, parts, n = a + len(raw[0]) + 1, raw[1:], parts[1:], 6  # the end of a word: "mac:"
        one_digit = any(len(p) == 1 for p in raw)
    if n == 7 and parts[0] == '01' or n in (10, 14) and parts[:2] in (['00', '01'], ['00', '03']):
        return a, b, mac_key(''.join(parts[-6:])), False  # a DHCP client identifier, a DUID
    if n == 7:
        first, last = mac_key(''.join(parts[:6])), mac_key(''.join(parts[1:]))
        if known is None:
            return None
        if last in known and first not in known:
            return a, b, last, True
        if raw[6].isdigit() and first in known:
            return a, b - len(raw[6]) - 1, first, False  # ADDRESS:22
        return a, b, first, True
    if n not in (6, 8):  # 16 is an MD5 fingerprint
        return None
    key = mac_key(''.join(parts))
    if ''.join(raw).isdigit() and (one_digit or n == 6 and '-' in text and is_date(parts)) and key not in (known or ()):
        return a, b, None if key else '', False
    return a, b, key, False


def loose_key(v, m, known):
    """The address in octets with _ or blanks between them, None for a guess, '' for what is none."""
    parts = re.split('[_ ]', m.group())
    digits, blanks = ''.join(parts), ' ' in m.group()
    if len(parts) > 6:
        return None
    if mac_key(digits) in known or blanks and re.search(r'(?i)(?:ether|mac|addr|address)["\']?[:= ]+$', v[max(0, m.start() - 12):m.start()]):
        return mac_key(digits)
    if digits.isdigit():
        return '' if blanks else None  # with blanks: columns of numbers; with _ it can be a date
    return None if blanks else mac_key(digits)


def macs(v, known=None):
    for m in OCTETS.finditer(v):
        got = octets(v, m, known)
        if got:
            yield got[0], got[1], 'MAC', got[2], got[3], ''
    for m in DOTTED.finditer(v):
        digits = m.group().replace('.', '')
        yield *m.span(), 'MAC', None if digits.isdigit() and digits not in (known or ()) else mac_key(digits), False, ''
    for pattern in (UNDERSCORES, BLANKS):
        for m in pattern.finditer(v):
            yield *m.span(), 'MAC', loose_key(v, m, known or ()), False, ''
    for pattern in BARE12:
        for m in pattern.finditer(v):
            yield *m.span(1), 'MAC', mac_key(m[1]), False, ''
    for m in EUI64.finditer(v):
        a, b, c, d = m.groups('0')
        digits = a.zfill(4) + b.zfill(2) + c + d.zfill(4)
        yield *m.span(), 'MAC', mac_key('%02x' % (int(digits[:2], 16) ^ 2) + digits[2:]), False, ''  # RFC 4291 turns this bit round


def near_macs(v):
    """Six to eight octets of which the first or the last has something stuck to it, and five."""
    for m in COLONS.finditer(v):
        raw = m.group().strip(':').split(':')
        if 6 <= len(raw) <= 8 and all(len(p) == 2 for p in raw[1:-1]) and min(len(raw[0]), len(raw[-1])) >= 2 \
                and not ''.join(raw).isdigit():
            yield *m.span(), 'MAC', None, False, ''
    for m in FIVE.finditer(v):
        yield *m.span(), 'MAC', None, False, ''


# --- UUIDs -------------------------------------------------------------------------------------

UUID = r'H{8}-H{4}-H{4}-H{4}-H{12}'
UUIDS = forms('<<%s>>' % UUID)
UNDERSCORED = forms('<<%s>>' % UUID.replace('-', '_'))
NEAR_UUID = forms(UUID)
# Without its end, or its end alone. Three groups of digits only are a date with times.
BEGUN = forms(r'<<(?:H{8}-H{4}-H{4}-(?:H{0,4}|H{4}-H{0,11})|(?=[0-9-]{0,17}[A-Fa-f])H{8}-H{4}-H{4})(?![0-9A-Za-z-])')
END = forms(r'(?<![0-9A-Za-z-])-?(?:H{4}-){1,3}H{12}(?![0-9A-Za-z-])')
PLACES = [forms(p, re.A | re.I) for p in (  # of a UUID without dashes, the machine ID above all
    r'(?:machine|boot)[ _-]?id["\']?\s*[:=]?\s*["\']?(H{32})>>',
    r'uuid["\']?[ \t]*[:= ][ \t]*["\']?(H{32})>>',
    r'-- boot (H{32})>>',
    r'["\']boot["\'][ \t]*:[ \t]*["\'](H{32})>>',
    r'rescue-(H{32})>>',
    r'/(?:journal|entries)/(H{32})>>',
    r'saved_entry["\']?[ \t]*[:=][ \t]*["\']?(H{32})>>',
    r'<<(H{32})-\d+\.\d')]
H32 = forms(r'(?<![0-9A-Za-z])H{32}(?![0-9A-Za-z])')
SHORT_UUID = forms(r'uuid["\']?[ \t]*[:=][ \t]*["\']?(H{4,8}-H{2,4})(?![0-9A-Fa-f-])', re.A | re.I)
HOSTID = forms(r'hostid["\']?[ \t]*[:= ][ \t]*["\']?(0x[0-9a-f]{5,8}|[0-9]{5,10}|H{8})(?![0-9A-Za-z-])', re.A | re.I)


def uuid_key(text):
    key = re.sub('[-_]', '', text).lower()
    return '' if set(key) in ({'0'}, {'f'}) else key


def uuids(v):
    for pattern in (UUIDS, UNDERSCORED):
        for m in pattern.finditer(v):
            yield *m.span(), 'UUID', uuid_key(m.group()), False, ''
    for pattern in PLACES:
        for m in pattern.finditer(v):
            yield *m.span(1), 'UUID', uuid_key(m[1]), False, ''


def near_uuids(v):
    for pattern, group, kind in ((NEAR_UUID, 0, 'UUID'), (BEGUN, 0, 'UUID'), (END, 0, 'UUID'), (H32, 0, 'UUID'), (SHORT_UUID, 1, 'UUID'), (HOSTID, 1, 'HOSTID')):
        for m in pattern.finditer(v):
            if set(m[group].lower()) - set('0fx-'):
                yield *m.span(group), kind, None, False, ''


# --- serial numbers ----------------------------------------------------------------------------

LONGEST = 200  # of a value: a bound, so that one long line does not cost its length for each label
LABEL = re.compile(
    r'(?<![0-9A-Za-z])(?:(?P<name>smbios\.[\w.]{0,40}\.(?:serial|tag)|serial[ _-]?(?:number|num|no\.?|nr)|sernum|id_serial_short|asset[ _-]?tag)'
    r'|(?P<wwn>(?:lu )?wwn(?: device id)?|id_wwn(?:_with_extension|_vendor_extension)?|wwid|lunid|nguid|eui64)'
    r'|(?P<short>serial|ser|sn))(?P<q>["\'])?[ \t]*[:=][ \t]*', re.A | re.I)
TABLE = re.compile(r'(?<![0-9A-Za-z])(?P<name>serial number|(?P<wwn>wwn))(?:[ \t]{2,}|\t)(?=[^\s:=])', re.A | re.I)
KERNEL = re.compile(r'\b[a-z]+\d+: serial number (?=\S)', re.A | re.I)
GEOM = re.compile(r'(?:^[ \t]*(?P<whole>ident|lunname):|["\'](?:ident|lunname)["\'][ \t]*:)[ \t]*(?!vm-)(?=\S)', re.A | re.I | re.M)
AROUND = [re.compile(p, re.A | re.I | re.M) for p in (
    r'iSerialNumber[ \t]*=[ \t]*0x[0-9a-f]+[ \t]*<([^>\n]{0,200})>',
    r'<(?:ident|lunid|lunname|serial)>([^<\n]{1,200})<',
    r'^[ \t]*(\S[^\n\r#]{0,200}?)[ \t]+# Disk ident\.')]
NAMED = forms(r'(?<![0-9A-Za-z])(?:eui|naa)\.(H{16}(?:H{16})?)(?![0-9A-Za-z])', re.A | re.I)
DISK = re.compile(r'(?<![\w-])DISK-([^\s/"\'\\,;:)<>]{1,200})')
BY_ID = re.compile(r'(?:by-id/|ID_SERIAL["\']?[ \t]*[=:][ \t]*["\']?|(?<![\w-])(?:ata|nvme|usb|scsi)-(?=[\w.-]*_))([^\s/"\'\\,;)<>]{1,200})', re.A)
PARTITION = re.compile(r'(.+?)([ps]\d{1,3}[a-h]?)', re.S)
NO_SERIAL = re.compile(r'(?i)(?:\(null\)|<?no string>?|none|null|n/?a|unknown|empty|true|false|default string|not (?:specified|provided|available|present|applicable)'
                       r'|no asset (?:tag|information)|to be filled by o\.?e\.?m\.?|system serial number|chassis serial number|base board serial number|(.)\1*)')

UNQUOTED = re.compile(r'[^\n\r"<]{0,%d}' % LONGEST)
TOKEN = re.compile(r'[^\s,;"\'<>|{}\[\]()]{0,%d}' % LONGEST)
ANGLED = re.compile(r'<([^<>\n]{1,%d})>' % LONGEST)
# A quote with a letter, a digit, + or - right behind it is a part of the value.
QUOTED = {q: re.compile(r'(?:[^%s\n]|%s(?=[\w+-])){0,%d}' % (q, q, LONGEST), re.A) for q in '"\''}
# Where a value without quotes ends for sure, and where it only seems to.
ENDS = re.compile(r'[ \t,;]+(?=[\w.%-]+=)|[ \t]+(?=[A-Za-z][\w.-]*:(?:[ \t]|$))|[ \t]{2,}(?=[A-Za-z][\w .-]{0,40}[:=])|[ \t]*[|}\]]', re.A)
SEEMS = re.compile(r'[,;]|[ \t]+\(|[ \t]+(?=[a-z]{3,}\b|[A-Z][a-z]+(?: [A-Za-z]+){0,2}:)', re.A)
NEXT_INDENTED = re.compile(r'[ \t]*\r?\n[ \t]+([0-9A-Za-z][\w.-]{4,%d})[ \t]*(?=[\r\n]|\Z)' % LONGEST, re.A)
NEXT = re.compile(r'[ \t]*\r?\n([0-9A-Z]{5,%d})[ \t]*(?=[\r\n]|\Z)' % LONGEST)


WWN = forms(r'["\'<]?((?:0x|eui\.|naa\.)?H{16}(?:H{16})?|H H{6} H{9})(?![0-9A-Za-z])', re.A | re.I)
# More of a value may follow what ends it. A closing tag, the next NAME= and the next field in JSON do not count.
GLUED = re.compile(r'(?!</|[,;][\w.%-]+=|["\'][,:}\])]|[,:]["\'])[^\s0-9A-Za-z]{0,3}[0-9A-Za-z]', re.A)


def glued(v, a, b):
    """Whether something other than a blank follows directly behind v[a:b]."""
    if a and v[a - 1] in '"\'' and v[b:b + 1] == v[a - 1]:
        return False  # value_at has looked behind it
    return bool(GLUED.match(v, b))


def wwn_key(text):
    digits = re.sub(r'(?i)^(?:0x|eui\.|naa\.)|[ \t]', '', text).lower()
    return digits if re.fullmatch(r'(?:[0-9a-f]{16}){1,2}', digits) else ''


def trimmed(v, a, b):
    text = v[a:b]
    return a + len(text) - len(text.lstrip()), a + len(text.rstrip(' \t\r,;'))


def value_at(v, at, whole=False, wwn=False):
    """The value that begins at at: (start, end, doubt). whole says that it goes to the end of the line."""
    first = v[at:at + 1]
    m = WWN.match(v, at) if wwn else None
    if m:
        return *m.span(1), False
    if first in QUOTED:
        end = QUOTED[first].match(v, at + 1).end()
        return *trimmed(v, at + 1, end), v[end:end + 1] != first or first in v[at + 1:end]
    if first == '<':
        m = ANGLED.match(v, at)
        if m or v[at + 1:at + 2] in ('<', '"', "'"):
            return *trimmed(v, at + 1, m.end(1) if m else TOKEN.match(v, at + 1).end()), False
        return value_at(v, at + 1)
    end = UNQUOTED.match(v, at).end()
    text, doubt = v[at:end], end - at == LONGEST
    if not whole:
        cuts = [(m.start(), unsure) for pattern, unsure in ((ENDS, False), (SEEMS, True)) for m in pattern.finditer(text) if m.start()]
        if cuts:
            cut, doubt = min(cuts)
            end = at + cut
    a, b = trimmed(v, at, end)
    # With a blank in it the value may be two columns.
    return a, b, doubt or bool(re.search(r'\s', v[a:b]))


def serial(v, a, b, doubt=False, quote='', end=None):
    """What the value of a label is: a UUID or an address behind it is still that. end is where the name ends that holds it."""
    text, doubt = v[a:b], doubt or glued(v, a, end or b)
    if not text or NO_SERIAL.fullmatch(text) or DONE.fullmatch(text):
        return a, b, 'SERIAL', None if doubt and DONE.fullmatch(text) else '', False, ''
    if re.match(r'(?:%s)-\d+(?!\w)' % '|'.join(KINDS), text):
        return a, b, 'SERIAL', None, False, ''
    if UUIDS.fullmatch(text):
        return a, b, 'UUID', uuid_key(text), doubt, quote
    m = OCTETS.fullmatch(text)
    got = octets(text, m, None) if m else None
    if got and got[2]:
        return a, b, 'MAC', got[2], doubt, quote
    return a, b, 'SERIAL', wwn_key(text) or unquote(text), doubt, quote


# Behind a short label only words of digits and capital letters are taken for a number of several words.
CAPITALS = re.compile(r'[0-9A-Z][0-9A-Z-]{0,40}(?:[ \t]+[0-9A-Z][0-9A-Z-]{0,40}){1,5}(?![\w.:=+-])')
ONE_MORE = re.compile(r'[ \t]+[0-9A-Z-]{1,40}(?![\w.:=+-])')
CHARACTERS = re.compile(r'(?:[ \t]+[0-9A-Z](?![^\s,;])){1,5}')  # too short for a column


def short_serial(v, at, quote):
    """Behind "serial", "ser" and "sn", which also stand for other things."""
    closed = v[at:at + 1] in ('"', "'", '<')
    a, b = value_at(v, at)[:2] if closed else (at, TOKEN.match(v, at).end())
    m = None if closed else CAPITALS.match(v, at)
    if m and re.search(r'\d', m.group()) and (b - a < 5 or not re.search(r'\d', v[a:b])):
        b = m.end()  # the first word alone is no number
    text = v[a:b]
    if not text or text[0] == '/' or NO_SERIAL.fullmatch(text):
        return None
    if not re.search(r'\d', text):
        return (a, b, 'SERIAL', None, False, '') if re.fullmatch('[A-Z-]{5,}', text) else None
    one = re.fullmatch(r'[\w.+:-]+', text, re.A)
    if len(text) < 5 or not (one or closed or m):
        return a, b, 'SERIAL', None, False, ''
    more = None if closed else CHARACTERS.match(v, b)
    return serial(v, a, more.end() if more else b, not one or not closed and bool(ONE_MORE.match(v, b)), quote)


def continued(v, b):
    """A serial number that goes on, or stands, on the next line."""
    m = NEXT.match(v, b)
    if m and re.search('[0-9]', m[1]) and not DONE.fullmatch(m[1]):
        yield *m.span(1), 'SERIAL', m[1] if re.search('[A-Z]', m[1]) else None, True, ''


def serials(v):
    for m in LABEL.finditer(v):
        at = m.end()
        # In JSON a number has no quotes, and the word in its place needs them.
        quote = m['q'] or ''
        quote = quote if quote and v[at:at + 1].isdigit() else ''
        if m['short']:
            got = short_serial(v, at, quote)
            if got:
                yield got
            continue
        if quote:
            a, b, doubt = at, TOKEN.match(v, at).end(), False
        else:
            a, b, doubt = value_at(v, at, wwn=bool(m['wwn']))
        if a < b:
            yield serial(v, a, b, doubt, quote)
            if not quote and m['name']:
                yield from continued(v, b)
        elif m['name']:
            below = NEXT_INDENTED.match(v, at)
            if below and re.search(r'\d', below[1]):
                yield serial(v, *below.span(1))
    for m in TABLE.finditer(v):
        yield serial(v, *value_at(v, m.end(), wwn=bool(m['wwn'])))
    for m in KERNEL.finditer(v):
        yield serial(v, *value_at(v, m.end()))
    for m in GEOM.finditer(v):
        yield serial(v, *value_at(v, m.end(), whole=bool(m['whole'])))
    for pattern in AROUND:
        for m in pattern.finditer(v):
            yield serial(v, *trimmed(v, *m.span(1)))
    for m in NAMED.finditer(v):
        yield *m.span(1), 'SERIAL', m[1].lower(), False, ''


def disk_names(v, is_known):
    """Serial numbers inside the names of disks. Which part is the number is partly a guess: doubt says so."""
    for m in DISK.finditer(v):
        name = m[1]
        part = PARTITION.fullmatch(name)
        if part and not is_known(name):
            # A number can itself end in p1. Only one that has no other small letter is surely cut right.
            yield serial(v, m.start(1), m.start(1) + len(part[1]), bool(re.search('[a-z]', part[1])) and not is_known(part[1]), end=m.end(1))
        else:
            yield serial(v, *m.span(1))
    for m in BY_ID.finditer(v):
        name = re.sub(r'(?:-\d+:\d+)?(?:-part\d+)?$', '', m[1]).rstrip('_')  # a script had no number to put behind the last _
        a, b = m.start(1), m.start(1) + len(name)
        if re.fullmatch(r'scsi-3SERIAL-\d+', name):
            continue  # cleaned already
        if re.match(r'(?:wwn|dm|md|lvm|google)-|(?:nvme|scsi)-(?:eui|naa|nvme|uuid|[0-9a-f])', name):
            cut = name.index('-') + (2 if re.fullmatch(r'scsi-3[0-9a-f]{16}(?:[0-9a-f]{16})?', name) else 1)  # 3 says that a WWN follows
            yield serial(v, a + cut, b, end=m.end(1))
        elif '_' in name:
            cut = re.search(r'_([^_]+(?:_\d{1,2})?)$', name)
            # Without by-id/ before it, it can be a package: nvme-cli-2.9-1.x86_64.
            if v[m.start():a].endswith(('/', '=', '"', ' ')) or len(cut[1]) > 4 and cut[1] != 'x86_64':
                yield serial(v, a + cut.start(1), a + cut.end(1), not is_known(cut[1]), end=m.end(1))
        elif re.search(r'\d', name):
            yield serial(v, a, b, True, end=m.end(1))


LINE = re.compile(r'(?<![A-Za-z])(?:serial|s/n)(?![A-Za-z])([^\n]{0,120})', re.I)


def near_serials(v):
    """A line that speaks of a serial number and has something behind it that looks like one."""
    for m in LINE.finditer(v):
        if re.search(r'(?i)console|port|line|tty|uart|com\d|getty', m[1]):
            continue
        for t in re.finditer(r'(?<![0-9A-Za-z])[0-9A-Z][0-9A-Z-]{4,}(?![0-9A-Za-z])', m[1]):
            if re.search(r'\d', t.group()) and not NO_SERIAL.fullmatch(t.group()) and not DONE.fullmatch(t.group()):
                yield m.start(1) + t.start(), m.start(1) + t.end(), 'SERIAL', None, False, ''


# --- home paths and private addresses ------------------------------------------------------------

NAME = r'[^\s/"\'\\:;,()<>|&*?\[\]{}$`@]+'
HOMES = re.compile(r'(?<![\w.-])(?:/(?:usr/|var/|export/|zroot/)?home|/Users|zroot/home)/(%s)' % NAME, re.A)
ANY_HOME = re.compile(r'(?<![0-9A-Za-z])home/(%s)' % NAME, re.A)
IPV4 = re.compile(r'(?<!\d)\d{1,3}(?:\.\d{1,3}){3}(?!\d)', re.A)
REVERSE = re.compile(r'(?<![\d.])(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?=\.in-addr\.arpa)', re.A)


def homes(v, known=None):
    for m in HOMES.finditer(v):
        name = m[1].rstrip('.')
        if name:
            yield m.start(), m.start(1) + len(name), 'HOME', v[m.start():m.start(1)] + name, False, ''
    for m in ANY_HOME.finditer(v) if known is not None else ():
        name = m[1].rstrip('.')
        if name in known:
            yield m.start(), m.start(1) + len(name), 'HOME', known[name], False, ''
        elif name and '.' not in name:
            yield m.start(), m.start(1) + len(name), 'HOME', None, False, ''


def private(text):
    """The address, '' for a public one and for the lab's own, None if it is no address."""
    try:
        a = ipaddress.ip_address(text)
    except ValueError:
        return None
    return str(a) if any(a in n for n in PRIVATE) and not any(a in n for n in LAB) else ''


def addresses(v):
    for m in REVERSE.finditer(v):
        yield *m.span(), 'ADDR', private('.'.join(reversed(m.groups()))) or '', False, ''
    for m in IPV4.finditer(v):
        key = private(m.group())
        if key is not None:
            before = v[max(0, m.start() - 12):m.start()]
            version = key and re.search(r'(?i)(?:(?<![a-z])v|version["\' :=]*|\d\.)$', before)
            yield *m.span(), 'ADDR', None if version else key, False, ''


# --- a value that a line end cuts --------------------------------------------------------------

CUT = re.compile(r'(?<![0-9A-Fa-f:-])([0-9A-Fa-f][0-9A-Fa-f:-]{0,35})[ \t]*\r?\n[ \t]*(?=([0-9A-Fa-f:-]{1,36})(?![0-9A-Fa-f:-]))')
SIX = forms(r'HH(?::HH){5}|HH(?:-HH){5}')


def cut(v):
    """Both parts get the word, so that the lines stay."""
    for m in CUT.finditer(v):
        text = m[1] + m[2]
        kind, key = ('UUID', uuid_key(text)) if UUIDS.fullmatch(text) else ('MAC', mac_key(re.sub('[:-]', '', text))) if SIX.fullmatch(text) else ('', '')
        if key:
            yield *m.span(1), kind, key, False, ''
            yield *m.span(2), kind, key, False, ''
