"""Offline tests of guestgate-rehearse.sh (task tb5). This container has no NFS
client, so the rehearsal itself is not run here. With the stub nfs-serve and
the fake mount of test_nfs7_rehearse.py, a plain directory in place of the
mount and made-up mount counters, whole attempts go through guestgate.sh's
functions, the real workloads and the real evaluator.

    python3 -B -m unittest discover -s tools/lab -p 'test_guestgate_rehearse.py' -v
"""
from pathlib import Path
import json
import os
import subprocess
import sys
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import guestgate_eval as ev  # noqa: E402
import test_nfs7_rehearse as nfs7r  # noqa: E402

SCRIPT = HERE / 'guestgate-rehearse.sh'

# The clients refuse a directory that is no NFS mount: a copy of the two files
# with that check off. Counters: every read-back asked the server.
LOCAL = r'''
RUN=rehearsal
mkdir -p "$RDIR/mnt-a" "$RDIR/mnt-b" "$RDIR/vols" "$HFS_TEST_T/lab"
: >"$HFS_TEST_T/hosts"
sed 's/^REQUIRE_MOUNT = True$/REQUIRE_MOUNT = None/' "$LAB/nfs7-client.py" >"$HFS_TEST_T/lab/nfs7-client.py"
cp "$LAB/guestgate-client.py" "$LAB/nfs7-serve.sh" "$LAB/nfs7-client.sh" "$LAB/nfs7-rocky.sh" "$HFS_TEST_T/lab/"
LAB=$HFS_TEST_T/lab
eval "real_$(declare -f client)"
client() {
	[ "$1" != mountstats ] || { cat "$HFS_TEST_T/stats"; return; }
	real_client "$@"
}
eval "real_$(declare -f gate_rocky)"
gate_rocky() {
	case $1 in
	kernlog) printf 'KERNLOG BEGIN\nKERNLOG END rc=0\n' ;;
	superblock) echo 'NFSFS GONE after 0 s' ;;
	facts) echo '{"kernel": "'"$(uname -r)"'", "boot_id": "b", "selinux": "Disabled", "tainted": 0, "modules_loaded": 3, "foreign_modules": [], "kernel_vendor": "Other"}' ;;
	*) real_gate_rocky "$@" ;;
	esac
}
eval "real_$(declare -f s_volume_init)"
s_volume_init() { rm -f "$RDIR"/mnt-a/*; real_s_volume_init; } # a new volume is empty
R_PROC=$HFS_TEST_T/proc
mkdir -p "$R_PROC/1/task"
ln -sf "$MOUNTINFO" "$R_PROC/1/mountinfo"
port_in_use() { return 1; }
nfs_guard_server() { :; }
'''


class Rehearse(nfs7r.Shims):
    def setUp(self):
        super().setUp()
        self.prelude = self.prelude.replace(str(nfs7r.SCRIPT), str(SCRIPT)) + LOCAL
        stub = self.t / 'stub'
        stub.write_text(stub.read_text().replace("{'profile': 'stub',", "{'profile': 'stub', 'logical_bytes': 67108864,"))
        import guestgate_fixtures as fx
        (self.t / 'stats').write_text(fx.mountstats(500, 64 << 20, READDIRPLUS=9))

    def steps(self, *cases):
        return self.steps_with('', *cases)

    def steps_with(self, before, *cases):
        table = '\n'.join('%s %s' % c for c in cases)
        return self.bash(before + 'r_cases() { cat <<X\n%s\nX\n}\nr_steps; echo failed=$FAILED\n' % table)

    def test_attempts_pass_end_to_end(self):
        p = self.steps(('G3', 'kill'), ('G6', 'locks'), ('G8', 'clean'))
        self.assertIn('failed=0', p.stdout, p.stdout + p.stderr)
        for s in ('PASS G3-kill', 'PASS G6-locks', 'SKIP G8-clean', 'EXPECTED SELinux is Disabled'):
            self.assertIn(s, p.stdout)
        self.assertEqual(list((self.rdir / 'vols').iterdir()), [])

    def test_cleanup_from_a_pinned_state(self):
        p = self.steps(('G6', 'locks'))
        self.assertIn('PASS cleanup-pinned', p.stdout, p.stdout + p.stderr)
        self.assertRegex(p.stdout, r'(?s)RESULT PINNED .*RESULT PASS cleanup')
        self.assertEqual(list((self.rdir / 'vols').iterdir()), [])

    def test_a_cleanup_that_stops_at_the_marker_is_found(self):
        p = self.steps_with('eval "$(declare -f cleanup | sed "s/nothing_mounted/[ \\"\\$(pin_state)\\" = clear ]/")"\n', ('G6', 'locks'))
        self.assertIn('FAIL cleanup-pinned', p.stdout, p.stdout + p.stderr)
        self.assertIn('although nothing is mounted', p.stdout)

    def test_the_audit_control(self):
        import guestgate_hosts as hosts
        for name, text in (('ausearch', hosts.AUSEARCH), ('auditctl', hosts.AUDITCTL.replace('[ "$1" = -m ]', '[ "$1" != -s ] || { echo "pid 42"; exit 0; }\n[ "$1" = -m ]'))):
            f = Path(self.path.split(':')[0]) / name
            f.write_text(text)
            f.chmod(0o755)
        (self.t / 'audit.log').write_text('')
        env = {'T': str(self.t)}
        body = 'r_cases() { :; }\nr_pinned_cleanup() { :; }\nr_steps; echo failed=$FAILED\n'
        self.assertIn('PASS audit-control', self.bash(body, env).stdout)
        (self.t / 'no-audit').touch()
        self.assertIn('FAIL audit-control', self.bash(body, env).stdout)

    def test_a_clean_restart_under_open_files(self):
        p = self.steps(('G8', 'open'))
        self.assertIn('PASS G8-open', p.stdout, p.stdout + p.stderr)

    def test_sqlite_needs_reads_after_the_restart(self):
        """One set of counters for all: the old mount shows no new READ."""
        p = self.steps(('G9', 'between'))
        self.assertIn('failed=1', p.stdout, p.stdout + p.stderr)
        self.assertIn('FOUND inconclusive: check: 0 READ calls', p.stdout)

    def test_the_journal_case_has_its_own_small_volume(self):
        p = self.bash('for v in g4-journal-01 g4-payload-01; do VOL=$v G=G4 CASE=${v#g4-} CASE=${CASE%-01} NN=01 D=$E; made; grep -o \'"nfs_logical_bytes":[0-9]*\' "$RDIR/vols/$v/config.json"; done')
        self.assertEqual([l for l in p.stdout.splitlines() if 'logical' in l], ['"nfs_logical_bytes":%d' % n for n in (ev.JOURNAL_LOGICAL, ev.LOGICAL)], p.stdout + p.stderr)

    def test_the_pods_exchange(self):
        p = self.steps(('G7', 'pods'))
        self.assertIn('PASS G7-pods', p.stdout, p.stdout + p.stderr)

    def ended(self, before=''):
        """The rehearsal's own list and end; every step that runs passes."""
        p = self.bash(before + 'r_step() { say "PASS $1"; r_record "$1" PASS 1; }\nSTARTED=1 DEADLINE=60\nr_deadline_check() { :; }\n'
                      'r_steps; STAGE=finished; r_cleanup\n')
        f = self.rdir / 'summary.json'
        return p, json.loads(f.read_text()) if f.exists() else p.stdout + p.stderr

    def test_a_skipped_case_is_no_full_pass(self):
        """Review 2, C3."""
        p, j = self.ended('no_audit() { echo "auditd does not run"; }\n')
        names = ['G7-podman-selinux', 'G8-clean', 'G8-killed', 'audit-control']
        self.assertEqual(p.returncode, 4, p.stdout + p.stderr)
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT PASS WITH SKIPS: ' + ' '.join(names))
        self.assertNotIn('ALL STEPS PASS', p.stdout)
        self.assertEqual(j['result'], 'PASS WITH SKIPS')
        self.assertEqual([s['step'] for s in j['steps'] if s['result'] == 'SKIP'], names)
        self.assertEqual(len([s for s in j['steps'] if s['result'] == 'PASS']), sum(map(len, ev.TABLE.values())) - 2 + 1)
        self.assertFalse((self.rdir / 'vols').exists())  # cleaned as after a pass

    def test_a_failure_with_skips_is_a_failure(self):
        p, j = self.ended('FAILED=1\n')
        self.assertEqual((p.returncode, j['result']), (1, 'FAIL'), p.stdout + p.stderr)
        self.assertNotIn('PASS WITH', p.stdout)

    def test_without_a_skip_all_steps_passed(self):
        p, j = self.ended('no_audit() { :; }\nr_cases() { echo G6 locks; }\n')
        self.assertEqual((p.returncode, j['result']), (0, 'PASS'), p.stdout + p.stderr)
        self.assertIn('RESULT ALL STEPS PASS', p.stdout)

    def test_a_cached_read_back_is_found(self):
        import guestgate_fixtures as fx
        (self.t / 'stats').write_text(fx.mountstats())
        p = self.steps(('G8', 'open'))
        self.assertIn('failed=1', p.stdout, p.stdout + p.stderr)
        self.assertIn('page cache', p.stdout)
        self.assertEqual([d.name for d in (self.rdir / 'vols').iterdir()], ['g8-open-01'])


for _name in [n for n in dir(nfs7r.Shims) if n.startswith('test_')]:
    if _name not in Rehearse.__dict__:
        setattr(Rehearse, _name, None)  # only the rig


class Command(unittest.TestCase):
    def go(self, *args, **env):
        return subprocess.run(['bash', str(SCRIPT), *args], capture_output=True, text=True, env=dict(os.environ, **env), stdin=subprocess.DEVNULL)

    def test_dry_run_names_every_case(self):
        p = self.go('--dry-run')
        self.assertEqual(p.returncode, 3, p.stderr)  # as every dry run of guestgate.sh
        self.assertEqual(p.stdout.splitlines()[-1], 'RESULT DRY-RUN (nothing started, nothing mounted)')
        steps = [l for l in p.stdout.splitlines() if l.startswith('DRY-RUN steps:')][0]
        for g, cases in ev.TABLE.items():
            for c, _, _ in cases:
                self.assertIn('%s-%s' % (g, c), steps)
        self.assertNotIn('hard', p.stdout)

    def test_refusals(self):
        self.assertEqual(self.go('--apply').returncode, 2)
        # Not Path.home(): HOME is the fixtures' temporary directory, under /var/tmp with TMPDIR=/var/tmp (hl5).
        outside = nfs7r.fx.outside_run_base(self, 'hfs-gate-home-')
        p = self.go('--dry-run', HFS_NFS_RUN_BASE=outside)
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('%s resolves to %s, not under /var/tmp or /run' % (outside, os.path.realpath(outside)), p.stdout + p.stderr)
        self.assertEqual(os.listdir(outside), [])
        p = self.go('--dry-run', HFS_NFS_RUN_BASE=outside + '/absent')  # another refusal, with another reason
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn('does not exist', p.stdout + p.stderr)
        self.assertNotIn('not under /var/tmp or /run', p.stdout + p.stderr)

    def test_no_hard_mount_and_no_host(self):
        code = '\n'.join(l for l in SCRIPT.read_text().splitlines() if not l.lstrip().startswith('#') and 'SKIP' not in l)
        self.assertNotRegex(code, r'(?i)\bhard\b|umount -|\bssh\b|vms\.sh|\$\{F3|\$\{ROCKY')


if __name__ == '__main__':
    unittest.main()
