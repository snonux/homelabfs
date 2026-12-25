"""Tests of evidence_scrub.py. Every value here is made up; none is from a run.

    python3 -B -m unittest discover -s tools/lab -p 'test_evidence_scrub.py' -v
"""
from pathlib import Path
from unittest import mock
import contextlib
import hashlib
import io
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import time
import unittest

import evidence_scrub as scrub

TOOL = Path(scrub.__file__).resolve()
MAC = '02:00:5e:10:0a:0b'
MAC2 = '02:00:5e:10:0a:0c'
UUID = '11112222-3333-4444-8555-666677778888'
UUID2 = 'aaaabbbb-cccc-4ddd-8eee-ffff00001111'
SERIAL = 'MADEUP7X001'
CLEAN = 'clean, but for what this tool does not see: 1 files\n'


class Base(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='scrub-'))
        self.addCleanup(shutil.rmtree, self.t)
        self.d = self.t / 'run'
        self.d.mkdir()

    def put(self, text, name='a.txt'):
        p = self.d / name
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_bytes(text if isinstance(text, bytes) else text.encode())
        return p

    def run_tool(self, *args, rc=0, where=None):
        r = subprocess.run([sys.executable, '-B', str(TOOL), str(where or self.d), *map(str, args)],
                           text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.assertEqual(r.returncode, rc, r.stdout)
        return r.stdout

    def scrubbed(self, text, *args, rc=0):
        p = self.put(text)
        self.out = self.run_tool(*args, rc=rc)
        return p.read_bytes().decode()

    def tree(self):
        return {str(p.relative_to(self.t)): (p.lstat().st_ino, 0 if p.is_dir() else p.lstat().st_mtime_ns, p.read_bytes() if p.is_file() else None)
                for p in sorted(self.t.rglob('*'))}


class Values(Base):
    def test_hardware_addresses_in_each_form(self):
        for text, want in (
                ('\tether %s\n' % MAC, '\tether MAC-1\n'),
                ('mac=%s -s 0:6:0,fbuf\n' % MAC, 'mac=MAC-1 -s 0:6:0,fbuf\n'),
                ('mac:%s\n' % MAC, 'mac:MAC-1\n'),
                ('(02-00-5E-10-0A-0B)\n', '(MAC-1)\n'),
                ('at 2:0:5e:10:a:b on\n', 'at MAC-1 on\n'),
                ('arp 0200.5e10.0a0b.\n', 'arp MAC-1.\n'),
                ('enx02005e100a0b: up\n', 'enxMAC-1: up\n'),
                ('{"log":"up\\n%s\\n"}\n' % MAC, '{"log":"up\\nMAC-1\\n"}\n'),
                ('client 01:%s\n' % MAC, 'client MAC-1\n'),
                ('duid 00:01:00:01:2a:2b:2c:2d:%s\n' % MAC, 'duid MAC-1\n'),
                ('GENERAL.HWADDR:02\\:00\\:5e\\:10\\:0a\\:0b\n', 'GENERAL.HWADDR:MAC-1\n'),
                ('arp_02_00_5e_10_0a_0b.txt\n', 'arp_MAC-1.txt\n'),
                ('ether 02 00 5e 10 0a 0b\n', 'ether MAC-1\n'),
                ('guid 02:00:5e:ff:fe:10:0a:0b\n', 'guid MAC-1\n')):
            with self.subTest(text=text):
                self.assertEqual(self.scrubbed(text), want)

    def test_a_port_behind_an_address(self):
        self.assertEqual(self.scrubbed('ether %s\n%s:22\n' % (MAC, MAC)), 'ether MAC-1\nMAC-1:22\n')
        self.assertEqual(self.scrubbed('%s:22\n' % MAC, rc=1), 'MAC-1\n')  # 22 can be the last octet, behind a number of something
        self.assertIn('a.txt:1: look at this: MAC\n', self.out)

    def test_an_ipv6_address_made_from_the_hardware_address(self):
        got = self.scrubbed('ether %s\ninet6 fe80::5eff:fe10:a0b%%vm0 prefixlen 64\ninet6 fe80::1%%lo0\n' % MAC)
        self.assertEqual(got, 'ether MAC-1\ninet6 fe80::MAC-1%vm0 prefixlen 64\ninet6 fe80::1%lo0\n')

    def test_the_universal_bit_of_such_an_address(self):
        got = self.scrubbed('ether 00:00:5e:10:0a:0b\ninet6 fe80::200:5eff:fe10:a0b%re0\n')
        self.assertEqual(got, 'ether MAC-1\ninet6 fe80::MAC-1%re0\n')

    def test_what_only_looks_like_an_address(self):
        text = ('12:13:14 2026-12-25T12:13:14Z 0:5:1 fe80::1\n'
                'ether 00:00:00:00:00:00 brd ff:ff:ff:ff:ff:ff\n'
                'MD5:00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff\n'
                'sha %s\n' % ('02005e100a0b' * 5 + 'abcd'))
        self.assertEqual(self.scrubbed(text), text)

    def test_uuids(self):
        got = self.scrubbed('uuid: %s\n-U %s -u\n%s\ngptid/%s\n' % (UUID, UUID.upper(), UUID2, UUID2))
        self.assertEqual(got, 'uuid: UUID-1\n-U UUID-1 -u\nUUID-2\ngptid/UUID-2\n')

    def test_a_uuid_without_its_dashes(self):
        got = self.scrubbed('%s\nx/%s/y\nMachine ID: 0123456789abcdef0123456789abcdef\nmd5 0123456789abcdef0123456789abcdee\n'
                            % (UUID, UUID.replace('-', '')), rc=1)
        self.assertIn('a.txt:4: look at this: UUID\n', self.out)
        self.assertEqual(got, 'UUID-1\nx/UUID-1/y\nMachine ID: UUID-2\nmd5 0123456789abcdef0123456789abcdee\n')

    def test_uuids_with_underscores(self):
        self.assertEqual(self.scrubbed('%s vol_%s_x\n' % (UUID, UUID.replace('-', '_'))), 'UUID-1 vol_UUID-1_x\n')

    def test_what_only_looks_like_an_address_in_other_dress(self):
        text = ('2026_12_25_10_11_12\n10 20 30 40 50 60\n0000: 02 00 5e 10 0a 0b 08 00 45 00\n   4004e0:\t0f 84 0a 0b 00 00    \tje\n'
                '20261225-1011-1213 2026-12-25-10-11 26-12-25-10-11 1:02:03\n')
        self.assertEqual(self.scrubbed(text), text)

    def test_the_boot_id_in_json(self):
        self.assertEqual(self.scrubbed('{"boot": "0123456789abcdef0123456789abcdef"}\n'), '{"boot": "UUID-1"}\n')

    def test_the_nil_uuid_stays(self):
        text = '00000000-0000-0000-0000-000000000000\n'
        self.assertEqual(self.scrubbed(text), text)

    def test_serial_numbers_as_the_tools_print_them(self):
        for text, want in (
                ('smbios.system.serial="%s"\n', 'smbios.system.serial="SERIAL-1"\n'),
                ('smbios.planar.serial: %s\n', 'smbios.planar.serial: SERIAL-1\n'),
                ('smbios.chassis.tag="%s"\n', 'smbios.chassis.tag="SERIAL-1"\n'),
                ('serial number         %s\n', 'serial number         SERIAL-1\n'),
                ('pass0: Serial Number %s\n', 'pass0: Serial Number SERIAL-1\n'),
                ('ada0: Serial Number %s\r\n', 'ada0: Serial Number SERIAL-1\r\n'),
                ('kernel: da0: Serial Number %s\n', 'kernel: da0: Serial Number SERIAL-1\n'),
                ('WWN                   %s\n', 'WWN                   SERIAL-1\n'),
                ('   ident: %s\n', '   ident: SERIAL-1\n'),
                ('   lunid: %s\n', '   lunid: SERIAL-1\n'),
                ('   lunname: %s\n', '   lunname: SERIAL-1\n'),
                ('\t%s\t# Disk ident.\n', '\tSERIAL-1\t# Disk ident.\n'),
                ('/dev/diskid/DISK-%sp2\n', '/dev/diskid/DISK-SERIAL-1p2\n'),
                ('\tSerial Number: %s\n', '\tSerial Number: SERIAL-1\n'),
                ('\tAsset Tag: %s\n', '\tAsset Tag: SERIAL-1\n'),
                ('"serial_number": "%s", "a": 1\n', '"serial_number": "SERIAL-1", "a": 1\n'),
                ('{"m":"{\\"serial_number\\":\\"%s\\"}"}\n', '{"m":"{\\"serial_number\\":\\"SERIAL-1\\"}"}\n'),
                ('iSerialNumber = 0x0003  <%s>\n', 'iSerialNumber = 0x0003  <SERIAL-1>\n')):
            with self.subTest(text=text):
                self.assertEqual(self.scrubbed(text % SERIAL), want)

    def test_a_serial_number_with_a_blank_may_be_two_columns(self):
        for text in ('Serial Number: /%s/A 1/\n', 'Serial Number: %s  512\n', 'WWN  %s 512\n', '   ident: %s 5400 RPM\n', '   lunname: ATA DISK %s\n'):
            with self.subTest(text=text):
                self.assertRegex(self.scrubbed(text % SERIAL, rc=1), r'^[\w ]+:? +SERIAL-1\n$')
                self.assertIn('a.txt:1: look at this: SERIAL\n', self.out)

    def test_a_serial_number_of_several_words(self):
        for text, want in (('"serial": "MADE7 X12", "n": 1', '"serial": "SERIAL-1", "n": 1'), ('"serial": "MADE 7X"', '"serial": "SERIAL-1"'),
                           ("SERIAL='AB CD 7'", "SERIAL='SERIAL-1'"), ('"serial":"AB,12","n":1', '"serial":"SERIAL-1","n":1'),
                           ('{"m":"{\\"serial\\":\\"MADE 7X\\"}"}', '{"m":"{\\"serial\\":\\"SERIAL-1\\"}"}'),
                           ('SN: MADE 7X1', 'SN: SERIAL-1'), ('ser=MADE 7X1,size=4096', 'ser=SERIAL-1,size=4096'), ('sn : AB CD 7 ', 'sn : SERIAL-1 '),
                           ('ada0: Serial Number MADE 7X1', 'ada0: Serial Number SERIAL-1'), ('kernel: ada0: Serial Number MADE7 X1 Z', 'kernel: ada0: Serial Number SERIAL-1'),
                           ('Serial Number: <MADE 7X1>', 'Serial Number: <SERIAL-1>'), ('Serial Number: <MADE 7X1', 'Serial Number: <SERIAL-1'),
                           ('serial=<MADE 7X1>', 'serial=<SERIAL-1>'), ('<serial>MADE 7X1</serial>', '<serial>SERIAL-1</serial>')):
            with self.subTest(text=text):
                self.assertEqual(self.scrubbed(text + '\n', rc=0 if text[:8] == '<serial>' or text == 'Serial Number: <MADE 7X1>' else 1), want + '\n')

    def test_the_last_word_of_one_character(self):
        for text, want in (('serial: MADE7 X', 'serial: SERIAL-1'), ('sn: MADE7X12 7', 'sn: SERIAL-1'), ('SN:MADE7 X 1 ', 'SN:SERIAL-1 '), ('ser=MADE7 X,size=4096', 'ser=SERIAL-1,size=4096')):
            with self.subTest(text=text):
                self.assertEqual(self.scrubbed(text + '\n', rc=1), want + '\n')
                self.assertIn('a.txt:1: look at this: SERIAL\n', self.out)

    def test_a_quote_inside_a_quoted_number(self):
        for text, want in (('"serial": "AB\\"CD12", "n": 1', '"serial": "SERIAL-1", "n": 1'), ('"serial_number":"AB\\"CD12","n":1', '"serial_number":"SERIAL-1","n":1'),
                           ("SERIAL='AB\\'CD12' SIZE='1'", "SERIAL='SERIAL-1' SIZE='1'"), ('smbios.system.serial="AB\\"-12"', 'smbios.system.serial="SERIAL-1"'),
                           ('{"m":"{\\"serial\\":\\"AB\\\\\\"CD12\\"}"}', '{"m":"{\\"serial\\":\\"SERIAL-1\\"}"}')):
            with self.subTest(text=text):
                self.assertEqual(self.scrubbed(text + '\n', rc=1), want + '\n')
                self.assertIn('a.txt:1: look at this: SERIAL\n', self.out)

    def test_a_table_needs_a_labelled_line(self):
        """The head says so."""
        table = 'NAME SERIAL\nada0 %s\n' % SERIAL
        self.assertEqual(self.scrubbed(table), table)
        self.assertRegex(self.out.replace('\n  ', ' '), 'only in a table')
        self.put('ada0: Serial Number %s\n' % SERIAL, 'dmesg')
        self.assertEqual(self.scrubbed(table), 'NAME SERIAL\nada0 SERIAL-1\n')

    def test_columns_behind_a_short_label_stay(self):
        for text, want, rc in (('sn=%s 5400 RPM', 'sn=SERIAL-1 5400 RPM', 1), ('SN:%s X12', 'SN:SERIAL-1 X12', 1), ('sn=%s ' + MAC, 'sn=SERIAL-1 MAC-1', 0),
                               ('serial: %s on ada0', 'serial: SERIAL-1 on ada0', 0), ('SERIAL="%s" SIZE="1"', 'SERIAL="SERIAL-1" SIZE="1"', 0),
                               ('ada0: Serial Number %s ada0: Command Queueing enabled', 'ada0: Serial Number SERIAL-1 ada0: Command Queueing enabled', 0)):
            with self.subTest(text=text):
                self.assertEqual(self.scrubbed(text % SERIAL + '\n', rc=rc), want + '\n')

    def test_a_short_label_of_something_else(self):
        text = ('serial: true\nserial = none\n"serial": "see below"\n"serial": "/dev/cuau0"\nSerial: Not Specified\nserial: see the console\n'
                '"serial": "UNKNOWN"\nser=yes,no\n')
        self.assertEqual(self.scrubbed(text), text)

    def test_a_wwn_ends_with_its_digits(self):
        wwn = '5002538e40abcdef'
        got = self.scrubbed('WWN: %s 500107862016 512\nLU WWN Device Id: 5 002538 e40abcdef 7\nWWN   0x%s   9\nby-id/scsi-3%s\n' % (wwn, wwn, wwn))
        self.assertEqual(got, 'WWN: SERIAL-1 500107862016 512\nLU WWN Device Id: SERIAL-1 7\nWWN   SERIAL-1   9\nby-id/scsi-3SERIAL-1\n')

    def test_what_follows_a_serial_number_directly(self):
        for text, look in (('{"serial":"%s","size":1}', 0), ('{"serial_number":"%s"}', 0), ('["DISK-%s","DISK-%s"]', 0), ('<ident>%s</ident>', 0),
                           ('{"m":"{\\"serial_number\\":\\"%s\\",\\"n\\":1}"}', 0), ("path: '/dev/diskid/DISK-%sp3'", 0), ('ser=%s,size=1', 0),
                           ('serial="%s\\",CD12"', 1), ('DISK-%s:77', 1), ('by-id/ata-Make_%s-part1,X7', 1), ('serial_number="%s\nCD12', 1)):
            with self.subTest(text=text):
                got = self.scrubbed(text.replace('%s', SERIAL) + '\nSerial Number: %s\n' % SERIAL, rc=look)
                self.assertNotIn(SERIAL, got)

    def test_a_long_counter_with_the_digits_of_a_wwn(self):
        self.assertEqual(self.scrubbed('WWN: 5002538840000001\nn 5002538840000001\n', rc=1), 'WWN: SERIAL-1\nn 5002538840000001\n')

    def test_a_serial_number_known_from_one_place_is_replaced_in_all(self):
        self.put('by-id/nvme-Make_%s-part1 and %sX\n' % (SERIAL, SERIAL), 'a.txt')
        self.put('Serial Number: %s\n' % SERIAL, 'z.txt')
        self.run_tool()
        self.assertEqual((self.d / 'a.txt').read_text(), 'by-id/nvme-Make_SERIAL-1-part1 and %sX\n' % SERIAL)
        self.assertEqual((self.d / 'z.txt').read_text(), 'Serial Number: SERIAL-1\n')

    def test_a_short_or_plain_serial_number_is_replaced_only_in_its_place(self):
        got = self.scrubbed('Asset Tag: 4096\nsize 4096\nSerial Number: Rack\nRack\n', rc=1)
        self.assertIn('a.txt:2: look at this: SERIAL\n', self.out)
        self.assertEqual(got, 'Asset Tag: SERIAL-1\nsize 4096\nSerial Number: SERIAL-2\nRack\n')

    def test_no_serial_number_at_all(self):
        text = ('Serial Number: Not Specified\nAsset Tag: None\nSerial Number: 00000000\n'
                '   ident: (null)\nsmbios.system.serial=""\niSerialNumber = 0x0000  <no string>\n'
                'facts/rocky-disk-20270101T010203Z.txt --disk-root DISK-\n  ident: vm-public1\n'
                'nvme-cli-2.9-1.el9.x86_64 ata-x_x86_64\nthe serial number of the disk\nserial console on ttyu0\n')
        self.assertEqual(self.scrubbed(text), text)

    def test_a_uuid_in_the_place_of_a_serial_number_is_the_same_uuid(self):
        got = self.scrubbed('smbios.system.uuid="%s"\nsmbios.system.serial="%s"\n' % (UUID, UUID))
        self.assertEqual(got, 'smbios.system.uuid="UUID-1"\nsmbios.system.serial="UUID-1"\n')

    def test_home_paths(self):
        got = self.scrubbed('/home/anna/git/x:/usr/home/bert\n"/Users/carla"\nfile:///home/anna\nzroot/home/bert\n{"m":"a\\n/home/anna."}\n')
        self.assertEqual(got, 'HOME-1/git/x:HOME-2\n"HOME-3"\nfile://HOME-1\nHOME-4\n{"m":"a\\nHOME-1."}\n')

    def test_what_is_no_home_path(self):
        text = '/var/tmp/hfs-r1/home/serve.pid\n/home/\n/homelab/x\n/root/x\n'
        self.assertEqual(self.scrubbed(text), text)

    def test_private_addresses(self):
        got = self.scrubbed('10.11.12.13 10.11.12.13:22 172.16.5.6/24 192.168.77.8.2049 100.64.1.2\n10.11.12.1x ::ffff:10.11.12.13\n')
        self.assertEqual(got, 'ADDR-1 ADDR-1:22 ADDR-2/24 ADDR-3.2049 ADDR-4\nADDR-5x ::ffff:ADDR-1\n')

    def test_addresses_that_stay(self):
        text = ('172.31.253.11 172.31.254.1/24 10.20.0.123 10.20.0.133 10.20.0.0/24 10.20.0.255\n'
                '192.168.251.1/30 192.168.251.2 10.254.254.1 10.254.254.2\n'
                '127.0.0.1 0.0.0.0 172.32.1.1 8.8.8.8 192.0.2.7 10.300.1.1 5.10.1.2.3\n')
        self.assertEqual(self.scrubbed(text), text)

    def test_neighbours_of_the_labs_addresses_do_not_stay(self):
        got = self.scrubbed('10.20.0.1 10.20.0.124 192.168.251.5 10.254.254.3 172.31.252.1\n')
        self.assertEqual(got, 'ADDR-1 ADDR-2 ADDR-3 ADDR-4 ADDR-5\n')

    def test_equal_stays_equal_over_files(self):
        self.put('%s %s\n' % (MAC, UUID), 'a')
        self.put('%s\n%s\n%s\n' % (MAC2, UUID, MAC.upper()), 'b/c')
        self.run_tool()
        self.assertEqual((self.d / 'a').read_text(), 'MAC-1 UUID-1\n')
        self.assertEqual((self.d / 'b/c').read_text(), 'MAC-2\nUUID-1\nMAC-1\n')


class Files(Base):
    def test_it_says_how_many_of_each_kind(self):
        self.put('%s %s\n10.1.1.1\n' % (MAC, MAC), 'a')
        self.put('nothing\n', 'b')
        out = self.run_tool()
        self.assertEqual(out.splitlines()[-1], 'replaced: MAC 2 (1 value), UUID 0, SERIAL 0, HOME 0, ADDR 1 (1 value); to look at: 0; 1 of 2 files written')

    def test_a_second_run_changes_nothing(self):
        self.put('%s\nSerial Number: %s\n/home/anna/x 10.1.1.1 %s\n' % (MAC, SERIAL, UUID))
        self.run_tool()
        before = self.tree()
        self.assertIn('0 of 1 files written', self.run_tool())
        self.assertEqual(self.tree(), before)
        self.assertEqual(self.run_tool('--check'), scrub.NOT_SEEN + '\n' + CLEAN)

    def test_lists_of_checksums_that_no_longer_fit_are_named(self):
        raw, plain = ('x\n%s\n' % MAC).encode(), b'nothing\n'
        self.put(raw, 'a')
        self.put(plain, 'b')
        lists = {'SHA256SUMS': '%s  a\n%s  b\n' % (hashlib.sha256(raw).hexdigest(), hashlib.sha256(plain).hexdigest()),
                 'home/anna/m.json': '{"a": {"sha512": "%s", "sha1": "%s"}}\n' % (hashlib.sha512(raw).hexdigest(), hashlib.sha1(raw).hexdigest().upper()),
                 'other': '%s  b\n' % hashlib.sha256(plain).hexdigest()}
        for name, text in lists.items():
            self.put(text, name)
        for args, when in ((('--check',), 'will no longer fit'), ((), 'no longer fit')):
            out = self.run_tool(*args, rc=1)
            self.assertEqual([x for x in out.splitlines() if 'checksum' in x],
                             ['SHA256SUMS:-: 1 checksum of files here %s, for the files are changed' % when,
                              '?/m.json:-: 2 checksums of files here %s, for the files are changed' % when])
        self.assertEqual({name: (self.d / name).read_text() for name in lists}, lists)

    def test_new_values_never_get_a_number_that_is_taken(self):
        self.assertEqual(self.scrubbed('MAC-7 %s\n' % MAC), 'MAC-7 MAC-8\n')

    def test_check_names_file_line_and_kind_and_no_value(self):
        values = (MAC, UUID, SERIAL, '/home/anna', 'anna', '10.1.1.1')
        self.put('x\n%s\n%s %s\nSerial Number: %s\n/home/anna\n10.1.1.1\n' % (MAC, UUID, UUID, SERIAL), 'sub/f')
        before = self.tree()
        out = self.run_tool('--check', rc=1)
        self.assertEqual(out.splitlines(), ['sub/f:2: MAC', 'sub/f:3: UUID', 'sub/f:4: SERIAL', 'sub/f:5: HOME', 'sub/f:6: ADDR',
                                            *scrub.NOT_SEEN.splitlines(),
                                            'found: MAC 1, UUID 2, SERIAL 1, HOME 1, ADDR 1; to look at: 0; 1 files'])
        for v in values:
            self.assertNotIn(v, out)
        self.assertEqual(self.tree(), before)

    def test_more_files_than_may_be_open(self):
        for i in range(120):
            self.put(MAC, 'd%d/f%d' % (i % 3, i))
        r = subprocess.run(['sh', '-c', 'ulimit -n 40; exec "$@"', 'sh', sys.executable, '-B', str(TOOL), str(self.d)],
                           text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.assertEqual((r.returncode, '120 of 120 files written' in r.stdout), (0, True), r.stdout)

    def test_every_other_byte_stays(self):
        p = self.put(b'\xff\xfe caf\xc3\xa9\r\n' + MAC.encode() + b'\r\n\xe9 no newline at the end')
        self.run_tool()
        self.assertEqual(p.read_bytes(), b'\xff\xfe caf\xc3\xa9\r\nMAC-1\r\n\xe9 no newline at the end')

    def test_the_file_is_new_and_keeps_mode_and_time(self):
        p = self.put(MAC)
        os.chmod(p, 0o640)
        os.utime(p, (1000, 2000))
        other = self.t / 'outside'
        os.link(p, other)
        self.run_tool()
        self.assertEqual((p.read_text(), other.read_text()), ('MAC-1', MAC))
        self.assertEqual((stat.S_IMODE(p.stat().st_mode), p.stat().st_mtime), (0o640, 2000))
        self.assertEqual([x.name for x in self.d.iterdir()], ['a.txt'])

    def test_a_file_that_cannot_be_looked_through_is_named(self):
        for name, data in (('core', b'a\0b ' + MAC.encode()), ('log.gz', b'\x1f\x8b\x08rest'), ('x.zst', b'\x28\xb5\x2f\xfd..')):
            with self.subTest(name=name):
                p = self.put(data, name)
                self.assertIn('%s:-: BINARY' % name, self.run_tool('--check', rc=1))
                self.assertIn('%s:-: BINARY' % name, self.run_tool(rc=1))
                self.assertEqual(p.read_bytes(), data)
                p.unlink()

    def test_a_name_that_holds_a_value(self):
        self.put('x\n', 'arp-02-00-5e-10-0a-0b.txt')
        for args in ((), ('--check',)):
            out = self.run_tool(*args, rc=1)
            self.assertIn('arp-MAC-1.txt:-: NAME', out)
            self.assertNotIn('02-00-5e', out)
        self.assertTrue((self.d / 'arp-02-00-5e-10-0a-0b.txt').exists())


class LookAtThis(Base):
    def test_a_guess_is_named_and_not_replaced(self):
        for kind, value in (('MAC', '1:2:3:4:5:6'), ('MAC', 'a' + MAC), ('UUID', 'f' + UUID), ('UUID', '0123456789abcdef' * 2),
                            ('UUID', 'PARTUUID="abcd1234-01"'), ('MAC', MAC[:14]), ('MAC', '12_34_56_70_81_92'), ('MAC', 'run_26_12_25_10_11_12.log'), ('MAC', 'run-26-12-25-10-11-12.log'), ('MAC', 'x ab cd ef 12 34 56'), ('UUID', UUID[:-4]),
                            ('UUID', UUID2[:18]), ('UUID', UUID[19:]), ('UUID', '| %s |' % UUID[:19]), ('ADDR', 'version 10.1.2.3'), ('HOME', '/mnt/home/anna'),
                            ('SERIAL', 'the serial of it is %s' % SERIAL), ('SERIAL', '"serial": "MADEUPX"'), ('SERIAL', 'SN: AB 1'), ('HOSTID', 'hostid: 0x1234abcd')):
            with self.subTest(value=value):
                p = self.put('x\n%s\n' % value)
                out = self.run_tool('--check', rc=1)
                self.assertEqual(out.splitlines()[0], 'a.txt:2: look at this: %s' % kind)
                self.assertNotIn(value, out)
                self.assertIn('to look at: 1;', out)
                self.assertNotIn('clean', out.splitlines()[-1])
                self.assertIn('a.txt:2: look at this: %s\n' % kind, self.run_tool(rc=1))
                self.assertEqual(p.read_text(), 'x\n%s\n' % value)

    def test_a_guess_in_a_name_is_not_printed(self):
        for name in ('a%s.txt' % MAC, 'f%s' % UUID, 'home/anna/x', 'home/bert'):
            with self.subTest(name=name):
                p = self.put('10.1.1.1\n', name)
                for args in (('--check',), ()):
                    out = self.run_tool(*args, rc=1)
                    self.assertRegex(out, r'(?m)^\S*\?\S*:-: NAME, look at this$')
                    for value in (MAC, UUID, 'anna', 'bert'):
                        self.assertNotIn(value, out)
                p.unlink()

    def test_one_that_may_hold_more_is_replaced_and_named(self):
        got = self.scrubbed('Serial Number: %s, firmware 1.2\nby-id/ata-Make_Disk_%s2-part3\n' % (SERIAL, SERIAL), rc=1)
        self.assertEqual(got, 'Serial Number: SERIAL-1, firmware 1.2\nby-id/ata-Make_Disk_SERIAL-2-part3\n')
        self.assertIn('a.txt:1: look at this: SERIAL\na.txt:2: look at this: SERIAL\n', self.out)

    def test_clean_is_never_said_without_what_is_not_seen(self):
        self.put('nothing\n')
        self.assertEqual(self.run_tool('--check'), scrub.NOT_SEEN + '\n' + CLEAN)
        self.assertIn(scrub.NOT_SEEN, scrub.__doc__)
        self.assertIn(scrub.NOT_SEEN, self.run_tool())

    def test_many_values_take_no_longer_each(self):
        def seconds(n):
            text = ''.join('Serial Number: MADEUP%06dX\nx MADEUP%06dX %08x-0000-4000-8000-000000000001\n' % (i, i, i + 1) for i in range(n))
            s, at = scrub.Scrubber(), time.process_time()
            scrub.examine([scrub.Entry('f', '', text)], s)
            return time.process_time() - at
        self.assertLess(seconds(16000), 12 * seconds(2000))  # 8 times as long if linear, 64 if quadratic

    def test_a_long_line_of_one_thing_takes_no_longer_each(self):
        for part in ('\\', 'ab:', 'serial ', 'Serial Number:\n ', 'DISK-', '-', '12-', '\xc3\x9b', '/home/a', 'ata-_', ' ', '0'):
            with self.subTest(part=part):
                at = time.process_time()
                scrub.examine([scrub.Entry('f', '', part * (100000 // len(part)))], scrub.Scrubber())
                self.assertLess(time.process_time() - at, 10)  # under 1 s; backslashes took minutes

    def test_the_next_label_on_the_line_stays(self):
        got = self.scrubbed('Serial Number: %s Device Model: Make\n' % SERIAL, rc=1)
        self.assertEqual(got, 'Serial Number: SERIAL-1 Device Model: Make\n')


class Outside(Base):
    def test_no_symbolic_link_is_followed(self):
        out = self.t / 'out'
        (out / 'deep').mkdir(parents=True)
        (out / 'f').write_text(MAC)
        (out / 'deep/g').write_text(MAC)
        os.symlink('../out/f', self.d / 'file')
        os.symlink('../out/deep', self.d / 'dir')
        self.put('ok\n')
        before = self.tree()
        self.assertIn(CLEAN, self.run_tool('--check'))
        self.run_tool()
        self.assertEqual(self.tree(), before)

    def test_a_link_whose_target_holds_a_value_is_named(self):
        os.symlink('/home/anna/x', self.d / 'l')
        out = self.run_tool(rc=1)
        self.assertIn('l:-: LINK', out)
        self.assertNotIn('anna', out)
        self.assertEqual(os.readlink(self.d / 'l'), '/home/anna/x')

    def test_the_directory_itself_is_no_link(self):
        self.put(MAC)
        os.symlink('run', self.t / 'l')
        for where in (self.t / 'l', str(self.t / 'l') + '/'):
            self.assertIn('REFUSED', self.run_tool(rc=2, where=where))
        self.assertEqual((self.d / 'a.txt').read_text(), MAC)

    def test_no_directory(self):
        p = self.put(MAC)
        self.assertIn('REFUSED', self.run_tool(rc=2, where=p))
        self.assertIn('REFUSED', self.run_tool(rc=2, where=self.t / 'none'))

    def test_a_repository_is_refused(self):
        p = self.put(MAC)
        for make in (lambda: (self.d / 'sub/.git').mkdir(parents=True), lambda: self.put('gitdir: x\n', '.git')):
            make()
            self.assertIn('REFUSED', self.run_tool(rc=2))
            self.assertEqual(p.read_text(), MAC)

    def test_a_pipe_does_not_hold_it_up(self):
        os.mkfifo(self.d / 'p')
        self.assertIn('p:-: SPECIAL', self.run_tool(rc=1))

    def test_a_file_that_changes_meanwhile_is_not_overwritten(self):
        p, q = self.put(MAC, 'a'), self.put(MAC, 'b')
        real = scrub.write_new

        def late(fd, name, data, info):
            if name == 'b':
                q.write_text('a new line ' + MAC)
            return real(fd, name, data, info)
        with mock.patch.object(scrub, 'write_new', late), contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(scrub.main([str(self.d)]), 2)
        self.assertIn('REFUSED b changed', out.getvalue())
        self.assertEqual((p.read_text(), q.read_text()), (MAC, 'a new line ' + MAC))
        self.assertEqual(sorted(x.name for x in self.d.iterdir()), ['a', 'b'])

    def test_a_write_that_fails_leaves_everything(self):
        self.put(MAC, 'a')
        self.put(MAC, 'b')
        before = self.tree()
        with mock.patch.object(scrub.os, 'fsync', side_effect=[None, OSError(28, 'No space left on device', '/home/anna')]), \
                contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(scrub.main([str(self.d)]), 2)
        self.assertNotIn('anna', out.getvalue())
        self.assertEqual(self.tree(), before)


class Status(Base):
    """1 means "cleaned, look at this" or "found". No error ends with it."""
    def main(self, *args):
        with contextlib.redirect_stdout(io.StringIO()) as out:
            rc = scrub.main([str(self.d), *args])
        return rc, out.getvalue()

    def test_an_error_that_nobody_expected(self):
        self.put(MAC)
        for error in (AttributeError(MAC), RecursionError(MAC), MemoryError(), KeyboardInterrupt(), SystemExit(1)):
            for args in ((), ('--check',)):
                with self.subTest(error=type(error).__name__, args=args), mock.patch.object(scrub, 'examine', side_effect=error):
                    rc, out = self.main(*args)
                    self.assertEqual(rc, 2)
                    self.assertRegex(out, r'^REFUSED .*%s; nothing was changed\n$' % type(error).__name__)
                    self.assertEqual((self.d / 'a.txt').read_text(), MAC)

    def test_an_error_after_the_first_rename_says_how_many(self):
        for name in 'abc':
            self.put(MAC, name)
        real = os.rename

        def broken(new, name, **kw):
            if name == 'b':
                raise ValueError(MAC)
            return real(new, name, **kw)
        with mock.patch.object(scrub.os, 'rename', broken):
            rc, out = self.main()
        self.assertEqual((rc, 'ValueError; 1 of 3 files are cleaned already: throw this copy away' in out, MAC in out), (2, True, False), out)
        self.assertEqual(self.main()[0], 2)

    def test_an_error_after_the_last_rename_does_not_say_that_nothing_changed(self):
        self.put(MAC)
        with mock.patch.object(scrub, 'print_looks', side_effect=OSError(5, 'Input/output error')):
            rc, out = self.main()
        self.assertEqual((rc, out), (2, 'REFUSED Input/output error; 1 of 1 files are cleaned already: %s\n' % scrub.AGAIN))

    def test_wrong_arguments_are_not_printed(self):
        for args in ((MAC,), ('--%s' % MAC,), ('--check=%s' % MAC,), ('--keep-from',)):
            with self.subTest(args=args):
                out = self.run_tool(*args, rc=2)
                self.assertEqual((MAC in out, 'REFUSED the arguments' in out), (False, True), out)

    def test_a_disk_s_name_with_a_line_behind_its_number(self):
        self.assertEqual(self.scrubbed('by-id/ata-Make_%s_ by-id/ata-_ by-id/_\n' % SERIAL, rc=1), 'by-id/ata-Make_SERIAL-1_ by-id/ata-_ by-id/_\n')

    def test_an_output_that_nobody_reads(self):
        self.put(MAC)
        r = subprocess.run(['bash', '-c', '"$@" > /dev/full; echo $?', 'bash', sys.executable, '-B', str(TOOL), str(self.d), '--check'],
                           text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.assertEqual(r.stdout, '2\n')

    def test_python_that_leaves_out_docstrings(self):
        p = self.put(MAC)
        for option in ('-O', '-OO'):
            for args, rc, want in ((('--help',), 0, scrub.NOT_SEEN), (('--check',), 1, 'found: MAC 1'), ((), 0, 'replaced: MAC 1')):
                with self.subTest(option=option, args=args):
                    p.write_text(MAC)
                    r = subprocess.run([sys.executable, option, '-B', str(TOOL), str(self.d), *args], text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
                    self.assertEqual((r.returncode, want in r.stdout), (rc, True), r.stdout)

    def test_without_its_other_file(self):
        shutil.copy(TOOL, self.t / 'tool.py')
        r = subprocess.run([sys.executable, '-B', str(self.t / 'tool.py'), str(self.d)], env={}, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.assertEqual((r.returncode, r.stdout), (2, 'REFUSED ModuleNotFoundError in evidence_forms.py; nothing was changed\n'))


class Colours(Base):
    """One file with a terminal escape sequence, and nothing is written in the whole folder."""
    def test_it_is_refused_with_its_name_and_the_advice(self):
        self.put(MAC, 'a')
        for text in (b'\x1b[31m%s\x1b[0m', b'x\x1b]0;%s\x07', b'\x1b(B %s', b'%s\x1b', b'\x9b31m%s', b'\xe9\x9b1m%s', b'\xc2\x9b31m%s', b'\xe0\x80\x9b %s',
                     b'{"m":"\\u001b[31m%s"}', b'{"m":"{\\"m\\":\\"\\\\u001B[1m%s\\"}"}', b'"\\u009b1m%s"', b'\\x1b[1m%s', b'\\033[1m%s', b'\\e[1m%s', b'%%1B[1m%s', b'^[[01;31m%s^[[0m'):
            for args in ((), ('--check',)):
                with self.subTest(text=text, args=args):
                    self.put(text % MAC.encode(), 'logs/tap%s.txt' % MAC)
                    before = self.tree()
                    out = self.run_tool(*args, rc=2)
                    self.assertEqual(out, 'REFUSED terminal escape sequences (colours) in logs/tapMAC-1.txt: take the evidence again without colours; nothing was changed\n')
                    self.assertEqual(self.tree(), before)

    def test_all_such_files_are_named(self):
        for name in 'abc':
            self.put('\x1b[0m' if name != 'b' else 'b', name)
        self.assertIn(' in a, c: ', self.run_tool(rc=2))

    def test_in_the_name_of_a_file_or_the_target_of_a_link(self):
        p = self.put('x', 'd/10.1\x1b[m.1.1')
        self.assertIn(' in d/?: ', self.run_tool(rc=2))
        p.unlink()
        os.symlink('/home/an\x1b[mna', self.d / 'l')
        self.assertIn(' in l: ', self.run_tool(rc=2))
        os.unlink(self.d / 'l')
        Path(os.fsdecode(os.fsencode(self.d) + b'/10.1\x9bm.1.1')).write_text('x')
        self.assertIn(' in ?: ', self.run_tool(rc=2))

    def test_letters_that_only_hold_the_byte(self):
        text = '\u00db \u2adb \u6728\u66db \U0001f6db \\xe2\\x9b\\x94 ^[[0-9]*m \\e x1b[0m'
        self.assertEqual(self.scrubbed(text + '\n'), text + '\n')

    def test_a_binary_file_is_no_text_with_colours(self):
        self.put(b'\x89PNG\0\x1b\x9b', 'x.png')
        self.assertIn('x.png:-: BINARY', self.run_tool(rc=1))


class Keep(Base):
    def keep(self, text):
        p = self.t / 'keep'
        p.write_text(text)
        return p

    def test_uuids_of_the_run_stay(self):
        k = self.keep('# the volumes of this run\n\n%s\n' % UUID.upper())
        got = self.scrubbed('%s %s %s\n' % (UUID, UUID2, UUID.replace('-', '')), '--keep-from', k)
        self.assertEqual(got, '%s UUID-1 %s\n' % (UUID, UUID.replace('-', '')))
        self.put('%s %s %s %s\n' % (UUID, UUID.replace('-', '_'), UUID[:-4], UUID[19:]), 'b.txt')
        self.assertEqual(self.run_tool('--check', '--keep-from', k)[-8:], '2 files\n')
        (self.d / 'b.txt').unlink()
        self.assertEqual(self.run_tool('--check', '--keep-from', k), scrub.NOT_SEEN + '\n' + CLEAN)
        self.assertIn('UUID', self.run_tool('--check', rc=1))

    def test_only_a_plain_list_is_taken(self):
        """Pointed at a log, the option would keep the host's UUID too."""
        for text in ('uuid: %s\n' % UUID, '%s %s\n' % (UUID, UUID2), MAC + '\n', '', '# none\n'):
            with self.subTest(text=text):
                self.put(UUID)
                out = self.run_tool('--keep-from', self.keep(text), rc=2)
                self.assertIn('REFUSED', out)
                self.assertNotRegex(out, re.escape(UUID))
                self.assertEqual((self.d / 'a.txt').read_text(), UUID)

    def test_a_list_that_is_not_there(self):
        self.put(UUID)
        self.assertIn('REFUSED', self.run_tool('--keep-from', self.t / 'none', rc=2))


if __name__ == '__main__':
    unittest.main()
