"""Third look at 3m5 and yk5 (REVIEW-canary-load.md): a load that stopped once, through to the verdict of the
whole day. No host is contacted: the play is test_canary_whole.py's.

    python3 -B -m unittest discover -s tools/lab -p 'test_canary_load_review2.py' -v
"""
import subprocess
import unittest
from pathlib import Path

import test_canary_whole as cw


def setUpModule():
    cw.setUpModule()


class AStoppedLoad(cw.Whole):
    """R1. The second `load` of the script is a true one: one workload, one mark, and a day that is judged as
    one whose load went at once. The first one's stop stays to be read in the driver's journal."""

    def day(self, *kills):
        self.prepared()
        self.ok('smoke')
        self.ok('watch')
        for kill, rc in kills:
            p = self.act('load', '--apply', kill=kill)
            self.assertEqual(p.returncode, rc, p.stdout + p.stderr)
            self.assertRegex(p.last, '^RESULT (STOP|NOT KNOWN) load')  # what again= of the sheet takes
        self.ok('load')
        ok, self.ok = self.ok, lambda action, **kw: None if action in ('smoke', 'watch', 'load') else ok(action, **kw)
        self.prepared = lambda: None
        self.until_unload()
        self.ok = ok
        self.ok('unload')
        self.ok('unwatch')
        p = self.act('cleanup', '--apply')
        self.assertEqual((p.returncode, p.last[:19]), (0, 'RESULT PASS cleanup'), p.stdout + p.stderr)
        self.verdict('PASS')
        log = (self.e / 'evidence/workload/acks.log').read_text()
        self.assertEqual(len([l for l in log.splitlines() if l.startswith('START ')]), 2, log[:2000])  # the load's, and F3's
        self.assertIn(' rc=1', (self.e / 'journal').read_text())

    def test_the_mount_failed_once(self):
        self.day(('c-mount 1 fail', 1))

    def test_the_answer_of_the_start_was_lost(self):
        self.day(('c-mount 1 fail', 1), ('load-start 1 lost', 4))


PLAY = r'''
. "$LAB_DIR/canary-steps.sh"; . "$LAB_DIR/canary-watchsteps.sh"; . "$LAB_DIR/canary-failsteps.sh"
CVOL=canary STATUS_S=$1 T=0; RD=$(mktemp); FN=$2; shift 2
sleep() { T=$((T + $1)); }
date() { echo "$T"; }
plan_field() { echo h; }
rd() { # the next answer; the last one stays
	RD_WHY="no answer"
	case $1 in cut) shift ;; esac
	printf 'LIFETIME life-3 MODE run\nALIVE %s\nNFSSTATUS {"serving":true,"domain_closed":false,"binary_sha256":"h"}\nHEARTBEAT 1 s old\n' "${ANSWERS[0]}" >"$RD"
	[ ${#ANSWERS[@]} = 1 ] || ANSWERS=("${ANSWERS[@]:1}")
}
ANSWERS=("$@")
"$FN"; echo "rc=$? pid=${D_PID-}"
'''
UNKNOWN = 'unknown (no reading)'


class NoAnswerIsNoLife(unittest.TestCase):
    """`ALIVE unknown` is asked again. A dead daemon behind it stays dead, and a silence without end is not life."""

    def ask(self, fn, *answers):
        p = subprocess.run(['bash', '-c', PLAY, 'play', '30', fn] + list(answers), capture_output=True, text=True, timeout=60,
                           stdin=subprocess.DEVNULL, env={'PATH': '/usr/sbin:/usr/bin:/sbin:/bin', 'LAB_DIR': str(Path(__file__).resolve().parent)})
        return p.stdout.splitlines()[-1]

    def test_the_answers(self):
        for fn, lives in (('daemon_read', 'rc=0 pid=7'), ('serves_now', 'rc=0 pid=')):
            with self.subTest(fn):
                self.assertEqual(self.ask(fn, 'yes PID 7'), lives)
                self.assertEqual(self.ask(fn, UNKNOWN, UNKNOWN, 'yes PID 7'), lives)
                self.assertRegex(self.ask(fn, 'no'), '^rc=1 pid=$')
                self.assertRegex(self.ask(fn, UNKNOWN, 'no'), '^rc=1 pid=$')
                self.assertRegex(self.ask(fn, UNKNOWN), '^rc=[14] pid=$')


if __name__ == '__main__':
    unittest.main()
