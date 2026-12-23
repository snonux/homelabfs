"""Review of b55's fill: evidence that shows an error of the server, or a fault of the rig,
judged by the real evaluator. Each case is one bad attempt, then as many good ones as the
gate needs. Made up by hand from guestgate_fixtures.py; no host. Round 2: 1b to 3b and 20 on.

    python3 -B tools/lab/zz_b55_probe_eval.py
"""
import json
import sys
import tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import guestgate_eval as ev  # noqa: E402
import guestgate_fixtures as fx  # noqa: E402

NOT_READY = 'FAIL lifetime /var/tmp/hfs-nfs7-x/v/life-2 not ready within 100 s (see its server.err)\n'
KLOG = 'KERNLOG BEGIN\n%s\nKERNLOG END rc=0\n'
DEAD = 'no live lifetime\n'  # nfs7-serve.sh's stop_one, exit 0
SELF = 'ENDED BY ITSELF life=%d status=%s ready=%s\n' + DEAD  # guestgate-f3.sh, round 2
CHECK = ['check.out', 'check.mountstats']


def case(label, gate, name, edits, drop=(), rc=0, why='', **frame):
    with tempfile.TemporaryDirectory() as t:
        fx.plan(t)
        d = fx.attempt(t, gate, name, 1)
        for f, text in edits.items():
            (d / f).write_text(text)
        for f in drop:
            (d / f).unlink()
        j = json.loads((d / 'attempt.json').read_text())
        j = dict(j, rc=rc, why=why, **frame)
        (d / 'attempt.json').write_text(json.dumps({k: v for k, v in j.items() if v is not None}))
        fx.seal(d)
        run, limits = ev.load_plan(t)
        a = ev.judge(t, gate, name + '-01', limits, run)
        for c, runs, _ in ev.TABLE[gate]:
            first = 2 if c == name else 1
            for n in range(first, first + runs):
                fx.attempt(t, gate, c, n)
        print('%-46s %-4s attempt %-13s gate %s' % (label, gate, a.verdict(), ev.judge_gate(t, gate, run, limits)['verdict']))
        for x in a.fails + a.gaps:
            print('      ' + x)


case('1 daemon dead before the last stop', 'G1', 'mount', {'stop.txt': DEAD})
case('2 the same after a kill and a restart', 'G3', 'kill', {'stop.txt': DEAD})
case('3 the same after a clean restart', 'G9', 'between', {'stop.txt': DEAD})
case('1b as 1, with what the tool prints now', 'G1', 'mount', {'stop.txt': SELF % (1, '2', 'yes')})
case('2b as 2, with what the tool prints now', 'G3', 'kill', {'stop.txt': SELF % (2, '137', 'yes')})
case('3b as 3, with what the tool prints now', 'G9', 'between', {'stop.txt': SELF % (2, 'unknown', 'yes')})
case('4 daemon does not start', 'G1', 'mount', {'server.txt': NOT_READY, 'umount.txt': 'not mounted\n', 'stop.txt': DEAD}, ['basic.out'], 1, 'the daemon did not start')
case('5 server refuses the first mount', 'G1', 'mount', {'mount.txt': 'mount.nfs: access denied by server\nFAIL mount\n', 'umount.txt': 'not mounted\n'}, ['basic.out'], 1, 'mount a failed')
case('6 server refuses the mount after kill -9', 'G3', 'kill', {'mount.txt': 'PASS mount\nmount.nfs: Stale file handle\nFAIL mount\n'}, CHECK, 1, 'mount a failed')
case('7 full volume: refuses the mount', 'G4', 'payload', {'mount.txt': 'PASS mount\nmount.nfs: Input/output error\nFAIL mount\n'}, CHECK, 1, 'mount a failed')
case('8 no start after the loss of authority', 'G10', 'revoked', {'server.txt': fx.READY + NOT_READY}, CHECK, 1, 'the daemon did not start')
case('9 podman gets EIO from the mount', 'G7', 'pods', {'pods.out': 'Error: statfs /var/tmp/x/mnt-a: input/output error\n' * 2}, ['avc.txt'], 1, 'pods gave no result (rc 1)')
case('10 nodemount: the server refuses the mount', 'G8', 'clean', {'nm.txt': '{"op":"stage","ok":false,"error":"mount.nfs: Stale file handle"}\n'},
     ['acks.out', 'restart.txt', 'record.json'] + CHECK, 1, 'nodemount did not mount')
case('11 kernel log: fileid changed', 'G4', 'names', {'kernel.log': KLOG % 'kernel: NFS: server 172.31.254.1 error: fileid changed'})
case('12 kernel log: readdir loop', 'G4', 'names', {'kernel.log': KLOG % 'kernel: NFS: directory /d contains a readdir loop.Please contact your server vendor.'})
case('13 control: exit status 2', 'G1', 'mount', {'stop.txt': 'exit status 2\n'})

print('\n--- round 2: a restart that fails, and what is no finding')
case('20 the restart of a full volume fails', 'G4', 'payload', {'restart.txt': 'exit status 0\n' + NOT_READY}, CHECK, 1, 'the exhausted volume did not restart')
case('21 the start after kill -9 fails', 'G8', 'killed', {'kill.txt': 'KILLED pid=4711 life=1 status=137\n' + NOT_READY}, CHECK, 1, 'the restart failed')
case('22 a start with no answer', 'G1', 'mount', {'server.txt': '\nNO ANSWER rc=124\n', 'stop.txt': SELF % (1, '1', 'no')}, ['basic.out'], 1, 'the daemon did not start')
case('23 a mount with no answer', 'G1', 'mount', {'mount.txt': '\nNO ANSWER rc=255\n'}, ['basic.out'], 1, 'mount a failed')
case('24 stop for memory, then the daemon is gone', 'G1', 'mount', {'stop.txt': SELF % (1, '137', 'yes')}, ['basic.out'], 1, 'phase-c', acted={'basic': 'phase-c'})
print('\n--- round 2: faults of the rig, not of the server')
case('30 killed for memory by FreeBSD, no phase-c', 'G1', 'mount', {'stop.txt': SELF % (1, '137', 'yes')})
case('31 port in use, or netstat failed', 'G1', 'mount', {'server.txt': 'FAIL port 32049 is already in use in jail hfsnfs7, or netstat failed\n'}, ['basic.out'], 1, 'the daemon did not start')
case('32 netstat failed at the last stop', 'G1', 'mount', {'stop.txt': 'exit status 0\nFAIL port 32049 still in use in jail hfsnfs7, or netstat failed\n'}, (), 1, 'the daemon did not stop cleanly')
case('33 netstat failed at a restart', 'G9', 'between', {'restart.txt': 'exit status 0\nFAIL port 32049 still in use in jail hfsnfs7, or netstat failed\n' + fx.READY}, (), 1, 'the restart failed')
case('34 volume lock held', 'G1', 'mount', {'server.txt': 'FAIL /x/lock held over 60 s (PID 5); not removed: inspect it\n'}, ['basic.out'], 1, 'volume-init failed')
case("35 Rocky's holder is gone", 'G1', 'mount', {'mount.txt': 'FAIL no live holder (ns-up first)\n'}, ['basic.out'], 1, 'mount a failed')
case('36 nodemount: its own target or records', 'G8', 'clean', {'nm.txt': '{"op":"stage","ok":false,"reason":"mountinfo","error":"internal: mountinfo: read failed"}\n'},
     ['acks.out', 'restart.txt', 'record.json'] + CHECK, 1, 'nodemount did not mount')
case('37 readdir loop of another NFS mount', 'G1', 'mount', {'kernel.log': KLOG % 'kernel: NFS: directory pub/x contains a readdir loop.Please contact your server vendor.  The file: a has duplicate cookie 7'})
case('38 "FAIL" inside other lines', 'G1', 'mount', {'server.txt': 'init: 0 FAIL\nnote: FAIL is no result\n' + fx.READY, 'mount.txt': 'mount.nfs: trying FAIL\n' + fx.MOUNTED})
case('39 cut attempt, then the host rebooted', 'G1', 'mount', {'stop.txt': SELF % (1, 'unknown', 'yes')}, ['basic.out'], None, None, ended=None, acted=None)
case('41 one failed ps, then a clean stop of the same', 'G1', 'mount', {'stop.txt': SELF.replace(DEAD, '') % (1, 'unknown', 'yes') + 'exit status 0\n'})
case("40 dead-man's journal line, stop answer lost", 'G1', 'mount', {'stop.txt': '\nNO ANSWER rc=255\n', 'daemon.log': 'x g1-mount-01 found life-1 ended by itself status=2\nLOGS END\n'}, (), 1, 'the daemon did not stop cleanly')
