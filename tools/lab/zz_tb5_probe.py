"""Probes of review tb5. For the review branch only, not to be merged. Each prints what it saw.

Needs tcsh, ausearch and sshd. Probe G overwrites /var/log/audit/audit.log:
run it only in a throwaway container, never on a real host.
"""
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_fixtures as fx  # noqa: E402
import test_guestgate_runner as tr  # noqa: E402

MARK = "    if action == 'pin':\n        put('marker', '1') if '--set' in words else (T / 'marker').unlink(missing_ok=True)\n        out('')\n    out('')\nmounts = set("
PINFAKE = tr.SSH.replace("    out('')\nmounts = set(", MARK)
assert PINFAKE != tr.SSH
TCSH = PINFAKE.replace("        if 'PINNED' in command:\n", "        if 'PINNED' in command or 'ifconfig' in command:\n            p = subprocess.run(['tcsh', '-f', '-c', command], capture_output=True, text=True)\n            (T / 'tcsh').open('a').write(p.stderr)\n            out(p.stdout, p.returncode)\n        if 'PINNED' in command:\n")
assert TCSH != PINFAKE
NMFAKE = PINFAKE.replace("    put('mounts', ' '.join(mounts | {'n'}", "    if extra[0] == 'umount' and 'n' not in mounts:\n        out('{\"ok\": false, \"reason\": \"no-record\"}', 1)\n    put('mounts', ' '.join(mounts | {'n'}")
assert NMFAKE != PINFAKE


class P(tr.Driver):
    def fake(self, text):
        (self.t / 'bin/ssh').write_text(text)

    def test_a_tcsh(self):
        self.plan()
        self.fake(TCSH)
        p = self.do('prepare', '--apply')
        print('A prepare rc', p.returncode, '\n', p.stdout[-600:], '\ntcsh said:', (self.t / 'tcsh').read_text()[:400])

    def test_b_marker(self):
        self.prepared()
        self.fake(PINFAKE)
        self.tell('busy', '1')
        print('B run rc', self.do('run', '--gate', 'G1', '--apply').returncode)
        (self.t / 'busy').unlink()
        self.tell('mounts', '')
        for _ in range(2):
            p = self.do('cleanup', '--apply')
            print('B no mount is left; cleanup rc', p.returncode, p.stdout[-300:])
        p = self.do('run', '--gate', 'G2', '--apply')
        print('B run rc', p.returncode, p.stdout[-300:])

    def test_c_false_pin(self):
        self.prepared()
        self.fake(NMFAKE)
        self.tell('faults', 'nm 1 fail')
        p = self.do('run', '--gate', 'G8', '--apply')
        print('C one failed stage call: run rc', p.returncode, 'mounts', repr((self.t / 'mounts').read_text()), p.stdout[-900:])

    def test_f_overlap(self):
        self.prepared()
        for n in (1, 2):
            fx.attempt(self.e, 'G8', 'open', n)
        self.tell('faults', 'status 1 hang')
        p = self.do('run', '--gate', 'G8', '--apply', GUESTGATE_LOOK_S='14')
        d = self.e / 'G8/open-03'
        a, b = (d / 'acks.out').stat().st_mtime, (d / 'drill-actions.log').stat().st_mtime
        print('F the writer ended %.1f s before the restart was done;' % (b - a), [l for l in p.stdout.splitlines() if 'open-03' in l])


class Cleanup(tr.Kill):
    def test_d_stop_of_a_removed_volume(self):
        self.init()
        self.start()
        print('D stop rc', self.gate('stop', '--name', 'w6', '--pin', 'clear', '--apply').returncode)
        time.sleep(1)
        shutil.move(str(self.vol), str(self.vol) + '.moved')
        p = self.gate('stop', '--name', 'w6', '--pin', 'clear', '--apply')
        print('D stop of a removed volume: rc', p.returncode, p.stdout, p.stderr)


for _n in dir(tr.Kill):
    if _n.startswith('test_') and _n not in Cleanup.__dict__:
        setattr(Cleanup, _n, None)


class Rest(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='tb5-'))
        self.addCleanup(shutil.rmtree, self.t, True)

    def test_e_a_dropped_last_attempt(self):
        e = self.t / 'e'
        fx.plan(e)
        for n in (1, 2, 3):
            fx.attempt(e, 'G1', 'mount', n)
        bad = e / 'G1/mount-03'
        (bad / 'umount.txt').write_text('FAIL umount /x: still mounted\n')
        fx.seal(bad)
        ev = [sys.executable, '-B', str(HERE / 'guestgate_eval.py'), 'evaluate', str(e), '--gate', 'G1']
        print('E with the failed attempt 03:', subprocess.run(ev, capture_output=True, text=True).stdout.splitlines()[0])
        shutil.move(str(bad), str(self.t / 'dropped'))
        fx.attempt(e, 'G1', 'mount', 3)
        (e / 'journal').write_text('t intent attempt G1/mount-03\nt result attempt G1/mount-03 rc=1\nt intent attempt G1/mount-03\nt result attempt G1/mount-03 rc=0\n')
        p = subprocess.run(ev, capture_output=True, text=True)
        print('E dropped and repeated, the journal has it twice: rc', p.returncode, p.stdout)

    def test_g_ausearch(self):
        log = Path('/var/log/audit/audit.log')
        log.parent.mkdir(parents=True, exist_ok=True)
        now = int(time.time())
        log.write_text('type=AVC msg=audit(%d.123:100): avc:  denied  { read } for  pid=1 comm="cat" name="x" dev="0:50" ino=5 '
                       'scontext=system_u:system_r:container_t:s0:c1,c2 tcontext=system_u:object_r:nfs_t:s0 tclass=file permissive=0\n' % (now - 5))
        text = (HERE / 'nfs7-client.sh').read_text().splitlines(True)
        joined = ''.join(text[:-1]) + (HERE / 'guestgate-rocky.sh').read_text()
        args = ['--', 'avc', '--run', fx.RUN, '--apply', '--', str(now - 60)]
        p = subprocess.run(['bash', '-s', *args], input=joined, text=True, capture_output=True)
        print('G one denial is in the audit log; stdin is a pipe:', p.stdout, p.stderr)
        fixed = joined.replace('ausearch -m AVC', 'ausearch --input-logs -m AVC')
        p = subprocess.run(['bash', '-s', *args], input=fixed, text=True, capture_output=True)
        print('G the same with --input-logs:', p.stdout, p.stderr)

    def test_h_sshd_stdin(self):
        key, host, cfg = self.t / 'key', self.t / 'host', self.t / 'cfg'
        for k in (key, host):
            subprocess.run(['ssh-keygen', '-q', '-t', 'ed25519', '-N', '', '-f', str(k)], check=True)
        cfg.write_text('HostKey %s\nAuthorizedKeysFile %s.pub\nStrictModes no\nUsePAM no\nPermitRootLogin yes\nPidFile none\n' % (host, key))
        os.makedirs('/run/sshd', exist_ok=True)
        p = subprocess.run(['ssh', '-F', 'none', '-i', str(key), '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=no', '-o', 'UserKnownHostsFile=/dev/null',
                            '-o', 'ProxyCommand=/usr/sbin/sshd -i -f %s' % cfg, 'root@localhost', 'readlink /proc/self/fd/0'],
                           input='x', text=True, capture_output=True, timeout=60)
        print('H stdin of a command under a real sshd:', p.stdout, p.stderr[-300:])


for _c in ('Driver',):
    pass

if __name__ == '__main__':
    unittest.main(verbosity=1)
