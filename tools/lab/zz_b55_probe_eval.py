"""Review of b55's fill: evidence that shows an error of the server, judged by the real
evaluator. Each case is one bad attempt, then as many good ones as the gate needs.
Made up by hand from guestgate_fixtures.py; no host.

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
CHECK = ['check.out', 'check.mountstats']


def case(label, gate, name, edits, drop=(), rc=0, why=''):
    with tempfile.TemporaryDirectory() as t:
        fx.plan(t)
        d = fx.attempt(t, gate, name, 1)
        for f, text in edits.items():
            (d / f).write_text(text)
        for f in drop:
            (d / f).unlink()
        j = json.loads((d / 'attempt.json').read_text())
        (d / 'attempt.json').write_text(json.dumps(dict(j, rc=rc, why=why)))
        fx.seal(d)
        run, limits = ev.load_plan(t)
        a = ev.judge(t, gate, name + '-01', limits, run)
        for c, runs, _ in ev.TABLE[gate]:
            first = 2 if c == name else 1
            for n in range(first, first + runs):
                fx.attempt(t, gate, c, n)
        print('%-44s %-4s attempt %-13s gate %s' % (label, gate, a.verdict(), ev.judge_gate(t, gate, run, limits)['verdict']))
        for x in a.fails + a.gaps:
            print('      ' + x)


case('1 daemon dead before the last stop', 'G1', 'mount', {'stop.txt': DEAD})
case('2 the same after a kill and a restart', 'G3', 'kill', {'stop.txt': DEAD})
case('3 the same after a clean restart', 'G9', 'between', {'stop.txt': DEAD})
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
