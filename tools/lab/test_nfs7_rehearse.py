"""Offline tests of nfs7-rehearse.sh (task a55 phase 3), the off-lab
rehearsal of the NFS7 window's W6-W8.

docs/lab/NFS7-window-plan.md section 4 (n45 rule). This container has no
NFS client, so the rehearsal itself is not run here. Covered with fakes:

- static: bash parses, shellcheck, functions under 50 lines, loop
  variables local, no forced or lazy umount and no hard mount anywhere, the
  window's watchdog and W6-W8 functions are sourced, never redefined;
- values taken from the reviewed tools: nfs_logical_bytes (nfs7-serve.sh),
  the HARD options with only hard,timeo=600 swapped for soft,timeo=30
  (nfs7-client.sh), the profile options, the server address the real
  nfs7-client.py accepts;
- dry argument checks and refusals (bad arguments, settings, a run base
  under the home directory);
- the guard re-exec: the run happens in a new mount namespace, its run
  directory under the base, and a setup failure keeps it (root only);
- the local `client` and `serve` stand-ins: the mount gets the soft options
  and the umount no -f or -l; a stub nfs-serve then runs the window's own
  w6_fail_drill and w6_jukebox_drill through them: EIO within 5 s of
  SIGUSR1; with the hold the watchdog counts no JUKEBOX reply as progress
  and fails the lifetime after HFS_NFS_WATCHDOG; a lifetime that does not
  declare the hold fails the drill.

    python3 -B -m unittest discover -s tools/lab -p 'test_nfs7_rehearse.py' -v
"""
from pathlib import Path
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / 'nfs7-rehearse.sh'
sys.path.insert(0, str(HERE))
from test_nfs_scripts import functions, unscoped_loop_variables  # noqa: E402
import nfs7_fixtures as fx  # noqa: E402

WINDOW_FUNCTIONS = ('watch', 'watch_tick', 'watch_act', 'wd_fail', 'workload', 'expect_eio', 'w6_refusal',
                    'w6_fail_drill', 'w6_jukebox_drill', 'w6_refuse_all_drill', 'w6_basic', 'w7_body', 'w8_sub',
                    'w8_body', 'w8_summary')


def run(args=(), env=None, timeout=60):
    e = dict(os.environ)
    for k in list(e):
        if k.startswith('HFS_'):
            del e[k]
    e.update(env or {})
    return subprocess.run(['bash', str(SCRIPT), *args], env=e, capture_output=True, text=True, timeout=timeout,
                          stdin=subprocess.DEVNULL)


class Static(unittest.TestCase):
    text = SCRIPT.read_text()

    def test_bash_parses(self):
        subprocess.run(['bash', '-n', str(SCRIPT)], check=True)

    @unittest.skipUnless(shutil.which('shellcheck'), 'needs shellcheck')
    def test_shellcheck(self):
        p = subprocess.run(['shellcheck', '-x', '-P', str(HERE), str(SCRIPT)], capture_output=True, text=True)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)

    def test_functions_are_short_and_loops_local(self):
        for name, body in functions(self.text):
            self.assertLess(len(body), 50, name)
        self.assertEqual(unscoped_loop_variables(self.text), [])

    def test_never_forced_lazy_or_hard(self):
        # Code lines only; the one substitution that removes 'hard' and the
        # checks that refuse it are the allowed mentions.
        code = [l for l in self.text.splitlines() if not l.lstrip().startswith('#')]
        allowed = ('SOFT=${SOFT/,hard,timeo=600,retrans=2/', '*hard*')
        for line in code:
            if any(a in line for a in allowed):
                continue
            for bad in (r'umount\s+(-\w*[fl]|--force|--lazy)', r'\bhard\b', r'kill -9'):
                self.assertNotRegex(line, bad)
        for line in self.text.splitlines():
            if re.search(r'\bmount -t nfs', line):
                self.assertRegex(line, r'-o ("\$(opts|PROBE)"|\$\(r_mount_opts )', line)
            if re.search(r'\bumount\b', line) and not line.lstrip().startswith('#'):
                self.assertNotRegex(line, r'(?<!client )\bumount -', line)

    def test_mount_state_only_from_mountinfo(self):
        code = '\n'.join(l for l in self.text.splitlines() if not l.lstrip().startswith('#'))
        self.assertNotIn('findmnt', code)
        self.assertIn('MOUNTINFO=/proc/self/mountinfo', code)
        for line in code.splitlines():
            if re.search(r'mnt-|\$m\b|"\$m"|\$MNT', line):
                self.assertNotRegex(line, r'\b(stat|ls|readlink|realpath|test)\b|\[ -[defL] ', line)

    def test_the_5_s_bound_is_exact(self):
        steps = '\n'.join(dict(functions(self.text))['r_steps'])
        self.assertRegex(steps, r'(?m)^\s*r_w6 fail-for-good-eio-5s expect_eio 2-writer 5$')

    def test_window_code_is_sourced_not_copied(self):
        self.assertIn('. "$REPO/tools/lab/nfs7-window.sh"', self.text)
        self.assertIn('. "$REPO/tools/lab/nfs-guard.sh"', self.text)
        mine = dict(functions(self.text))
        for name in WINDOW_FUNCTIONS:
            self.assertNotIn(name, mine, 'the window function %s is redefined' % name)
        for call in ('w6_fail_drill', 'w6_jukebox_drill', 'w6_refuse_all_drill', 'w6_basic', 'w7_body', 'w8_sub',
                     'expect_eio 2-writer 5'):
            self.assertIn(call, '\n'.join(mine['r_steps']))

    def test_guard_entered_before_the_run_directory(self):
        body = '\n'.join(dict(functions(self.text))['r_main'])
        self.assertLess(body.index('nfs_guard_enter "$0" "$@"'), body.index('r_setup'))
        self.assertIn('RDIR=$(nfs_guard_mktemp ', self.text)
        self.assertNotIn('/home/', self.text)


class DryRun(unittest.TestCase):
    def test_dry_run_prints_soft_options_only(self):
        p = run(['--dry-run'])
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        mounts = [l for l in p.stdout.splitlines() if l.startswith('DRY-RUN mount ')]
        self.assertEqual(len(mounts), 6)
        for l in mounts:
            self.assertIn(',nolock,soft,timeo=30,retrans=2', l)
            self.assertNotIn('hard', l)
        self.assertIn('nosharecache', mounts[1])
        self.assertIn('actimeo=1,lookupcache=positive', mounts[2])
        self.assertIn('noac', mounts[4])
        self.assertIn('RESULT DRY-RUN', p.stdout)

    def test_values_come_from_the_reviewed_tools(self):
        p = run(['--dry-run'])
        serve = (HERE / 'nfs7-serve.sh').read_text()
        client = (HERE / 'nfs7-client.sh').read_text()
        logical = re.search(r'^LOGICAL=(\d+)$', serve, re.M).group(1)
        self.assertIn('nfs_logical_bytes %s ' % logical, p.stdout)
        hard = re.search(r'^HARD=(\S+)$', client, re.M).group(1)
        soft = hard.replace(',hard,timeo=600,retrans=2', ',soft,timeo=30,retrans=2')
        self.assertIn('-o %s 172.31.254.1:/ mnt-a' % soft, p.stdout)
        self.assertIn('p2) opts+=,actimeo=1,lookupcache=positive ;; p3) opts+=,noac ;;', client)
        self.assertIn('[ "$MNT" = a ] || opts+=,nosharecache', client)
        self.assertIn("SOURCE = '172.31.254.1:'", (HERE / 'nfs7-client.py').read_text())

    def test_steps_in_the_plan_order(self):
        p = run(['--dry-run'])
        steps = re.search(r'^DRY-RUN steps: (.*)$', p.stdout, re.M).group(1).split()
        self.assertEqual(steps[:7], ['W6.1-refusal', 'W6.2-fail-drill', 'fail-for-good-eio-5s', 'W6.3-jukebox-drill',
                                     'W6.4-refuse-all', 'W6.5-basic', 'W7-restart'])
        self.assertEqual(steps[7:-1], ['W8-%s-%s' % (pr, s) for pr in ('p1', 'p2', 'p3') for s in 'abcdef'])
        self.assertEqual(steps[-1], 'W8-summary')

    def test_short_watchdog_is_allowed(self):
        p = run(['--dry-run'], {'HFS_NFS_WATCHDOG': '20', 'HFS_NFS_WATCHDOG_GRACE': '3', 'HFS_NFS7_POLL': '1'})
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn('watchdog 20 s, grace 3 s, poll 1 s; guard backstop', p.stdout)

    def test_bad_arguments_are_usage(self):
        for args in (['--apply'], ['--dry-run', 'x'], ['run']):
            with self.subTest(args=args):
                p = run(args)
                self.assertEqual(p.returncode, 2, p.stdout + p.stderr)
                self.assertNotIn('PASS', p.stdout)

    def test_bad_settings_are_refused(self):
        for env in ({'HFS_NFS_WATCHDOG': 'x'}, {'HFS_NFS_WATCHDOG': '0'}, {'HFS_NFS7_POLL': '-1'},
                    {'HFS_NFS7R_PORT': '2049'}, {'HFS_NFS7R_PORT': '80'}):
            with self.subTest(env=env):
                p = run(['--dry-run'], env)
                self.assertEqual(p.returncode, 1, p.stdout)
                self.assertIn('FAIL settings', p.stdout)

    def test_run_base_under_home_is_refused(self):
        # Not "~": HOME is the fixtures' temporary directory, under /var/tmp with TMPDIR=/var/tmp (hl5).
        home = fx.outside_run_base(self, 'hfs-nfs7r-home-')
        p = run(['--dry-run'], {'HFS_NFS_RUN_BASE': home})
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('%s resolves to %s, not under /var/tmp or /run' % (home, os.path.realpath(home)), p.stdout)
        self.assertEqual(os.listdir(home), [])

    def test_the_refusal_is_for_the_place_not_for_a_missing_directory(self):
        outside = fx.outside_run_base(self, 'hfs-nfs7r-place-')
        p = run(['--dry-run'], {'HFS_NFS_RUN_BASE': outside + '/absent'})
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('does not exist', p.stdout)
        self.assertNotIn('not under /var/tmp or /run', p.stdout)
        if not os.access('/var/tmp', os.W_OK | os.X_OK):
            self.skipTest('/var/tmp takes no directory: the allowed place is not tried')
        allowed = tempfile.mkdtemp(prefix='hfs-nfs7r-place-', dir='/var/tmp')
        self.addCleanup(shutil.rmtree, allowed, True)
        p = run(['--dry-run'], {'HFS_NFS_RUN_BASE': allowed})
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertNotIn('not under /var/tmp or /run', p.stdout + p.stderr)
        self.assertEqual(os.listdir(allowed), [])


def fake_bin(t, extra=None):
    """Fakes on PATH: ip, ss, mount.nfs, nsenter, mount, umount. mount and
    umount log their argv and keep $HFS_TEST_T/mountinfo, which the tests
    point MOUNTINFO at (an HFS_ variable: the guard passes only allowlisted
    ones). There is no findmnt: the script must not need one."""
    b = t / 'bin'
    b.mkdir()
    (t / 'mountinfo-line').write_text(fx.NOT_RECORDED['rehearsal mountinfo'])
    fakes = {
        'ss': '#!/bin/sh\nexit 0\n',
        'mount.nfs': '#!/bin/sh\nexit 0\n',
        'nsenter': '#!/bin/sh\nshift\nexec "$@"\n',
        'mount': '#!/bin/sh\necho "$*" >>"$HFS_TEST_T/mount.log"\nfor a; do last=$a; done\n'
                 'sed "s#@MNT@#$last#" "$HFS_TEST_T/mountinfo-line" >>"$HFS_TEST_T/mountinfo"\n',
        'umount': '#!/bin/sh\necho "$*" >>"$HFS_TEST_T/umount.log"\n[ -f "$HFS_TEST_T/umount-fails" ] && exit 32\n'
                  '[ -f "$HFS_TEST_T/busy-once" ] && { rm "$HFS_TEST_T/busy-once"; exit 16; }\n'
                  'awk -v p="$1" \'$5 != p\' "$HFS_TEST_T/mountinfo" >"$HFS_TEST_T/m.tmp"\n'
                  'mv "$HFS_TEST_T/m.tmp" "$HFS_TEST_T/mountinfo"\n',
        'ip': '#!/bin/sh\necho "ip $* $(readlink /proc/self/ns/mnt)" >>"$HFS_TEST_T/ip.log"\n'
              'case "$*" in "-o addr show") [ -f "$HFS_TEST_T/addr" ] && cat "$HFS_TEST_T/addr"; exit 0;; esac\nexit 1\n',
    }
    fakes.update(extra or {})
    for name, body in fakes.items():
        (b / name).write_text(body)
        (b / name).chmod(0o755)
    return b


@unittest.skipUnless(os.geteuid() == 0 and shutil.which('unshare'), 'needs root and unshare')
class GuardReExec(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='nfs7r-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.base = Path(tempfile.mkdtemp(prefix='nfs7r-base-', dir='/var/tmp'))
        self.addCleanup(shutil.rmtree, self.base, True)
        self.env = {'PATH': '%s:%s' % (fake_bin(self.t), os.environ['PATH']), 'HFS_TEST_T': str(self.t),
                    'HFS_NFS_RUN_BASE': str(self.base), 'TMPDIR': str(self.t)}

    def test_runs_in_a_new_mount_namespace_and_keeps_a_failed_run(self):
        p = run([], self.env)
        out = p.stdout + p.stderr
        self.assertEqual(p.returncode, 1, out)
        ns = re.search(r'^PASS preflight \(mount namespace (\S+), run directory (\S+),', p.stdout, re.M)
        self.assertIsNotNone(ns, out)
        self.assertNotEqual(ns.group(1), os.readlink('/proc/self/ns/mnt'))
        rdir = Path(ns.group(2))
        self.assertEqual(rdir.parent, self.base)
        self.assertIn('FAIL network', p.stdout)
        self.assertIn('RESULT INCOMPLETE', p.stdout)
        self.assertIn('run directory kept for inspection: %s' % rdir, p.stdout)
        self.assertEqual(json.loads((rdir / 'summary.json').read_text())['result'], 'INCOMPLETE')
        self.assertFalse((self.t / 'mount.log').exists(), 'nothing may be mounted')
        netns = [l for l in (self.t / 'ip.log').read_text().splitlines() if l.startswith('ip netns add')]
        self.assertEqual(len(netns), 1)
        self.assertTrue(netns[0].endswith(ns.group(1)), 'ip ran in the private namespace')
        self.assertNotIn('link del', (self.t / 'ip.log').read_text(), 'removed a link it did not create')

    def test_address_in_use_refused_before_any_netns(self):
        (self.t / 'addr').write_text(fx.NOT_RECORDED['rehearsal addr in use'])
        p = run([], self.env)
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('FAIL preflight: 172.31.254.0/24 is already in use', p.stdout)
        self.assertIn('RESULT INCOMPLETE', p.stdout)
        self.assertNotIn('netns add', (self.t / 'ip.log').read_text())
        self.assertEqual(os.listdir(self.base), [])

    def test_home_run_base_refused_before_anything(self):
        home = fx.outside_run_base(self, 'hfs-nfs7r-home-')  # not "~": see Static's test (hl5)
        p = run([], dict(self.env, HFS_NFS_RUN_BASE=home))
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('%s resolves to %s, not under /var/tmp or /run' % (home, os.path.realpath(home)), p.stdout)
        self.assertIn('RESULT INCOMPLETE', p.stdout)
        self.assertEqual(os.listdir(home), [])
        self.assertNotIn('netns', (self.t / 'ip.log').read_text() if (self.t / 'ip.log').exists() else '')


@unittest.skipUnless(os.geteuid() != 0, 'only as a normal user')
class NotRoot(unittest.TestCase):
    def test_refused_without_root(self):
        p = run([])
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn('run as root', p.stdout)


# A stand-in for homelabfs: node-init, volume-init, nfs-status and an
# nfs-serve that prints the ready line, holds on SIGUSR2 (every call then a
# JUKEBOX reply), fails on SIGUSR1, exits 0 on SIGTERM and dumps on SIGQUIT.
# HFS_STUB_NO_HOLD: the ready line does not declare drill_hold;
# HFS_STUB_IGNORE_TERM: SIGTERM is ignored.
STUB = r'''#!/usr/bin/env python3
import json, os, signal, sys, time
a = sys.argv[1:]
if a[0] == 'node-init':
    os.makedirs(a[a.index('--control') + 1], exist_ok=True)
    print(json.dumps({'node_id': 'n1'}))
    sys.exit(0)
if a[0] == 'volume-init':
    sys.exit(0)
vol = os.path.dirname(a[a.index('--config') + 1])
if a[0] == 'nfs-status':
    cur = open(vol + '/current').read().strip()
    print(open('%s/life-%s/stub.json' % (vol, cur)).read())
    sys.exit(0)
st = {'calls': 10, 'jukebox_replies': 0, 'dropped_replies': 0, 'refused_connections': 0, 'serving': True}
def flag(name):
    open(name, 'w').close()
def dump(*_):
    sys.stderr.write('goroutine 1 [stub]\n')
    sys.exit(2)
signal.signal(signal.SIGUSR1, lambda *_: flag('failed'))
signal.signal(signal.SIGUSR2, lambda *_: flag('held'))
signal.signal(signal.SIGTERM, signal.SIG_IGN if os.environ.get('HFS_STUB_IGNORE_TERM') else (lambda *_: sys.exit(0)))
signal.signal(signal.SIGQUIT, dump)
ready = {'profile': 'stub', 'listen': '172.31.254.1:32049', 'fail_for_good': True,
         'drill_hold': not os.environ.get('HFS_STUB_NO_HOLD'), 'refuse_all': '--refuse-all' in a}
print(json.dumps(ready, separators=(',', ':')), flush=True)
while True:
    if os.path.exists('held') and not os.path.exists('failed'):
        st['calls'] += 1
        st['jukebox_replies'] += 1
    with open('stub.tmp', 'w') as f:
        json.dump(st, f)
    os.replace('stub.tmp', 'stub.json')
    time.sleep(0.2)
'''

# The workload stand-in: nfs7-client.py's writer and drill as the window
# sees them. The writer completes a write every 0.3 s, blocks while the
# lifetime holds (a JUKEBOX-answered call does not return) and gets EIO
# once the lifetime failed; without a hold it ends after 30 writes.
FAKE_WORKLOAD = r'''
c_workload() {
	local L i=0 since=''
	case $3 in
	drill) echo "PROGRESS drill 1 create ok 1.0"; echo 'RESULT {"ok": true}'; return 0 ;;
	esac
	L=$RDIR/vols/w6/life-$(cat "$RDIR/vols/w6/current")
	while :; do
		if [ -f "$L/failed" ]; then
			echo "ERROR writer $((i + 1)) write EIO $(( ${since:+$(date +%s%3N) - since}+0 )).0"
			echo 'RESULT {"error": "EIO", "ok": true}'
			return 0
		fi
		if [ -f "$L/held" ]; then since=${since:-$(date +%s%3N)}; sleep 0.1; continue; fi
		[ "$i" -lt 30 ] || { echo 'RESULT {"error": null, "ok": false}'; return 0; }
		i=$((i + 1)); echo "PROGRESS writer $i write ok 1.0"; sleep 0.3
	done
}
'''


class Shims(unittest.TestCase):
    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='nfs7r-shim-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.rdir = self.t / 'run'
        (self.rdir / 'vols').mkdir(parents=True)
        stub = self.t / 'stub'
        stub.write_text(STUB)
        stub.chmod(0o755)
        self.path = '%s:%s' % (fake_bin(self.t), os.environ['PATH'])
        self.prelude = ('source "%s"\nRDIR=%s E=%s/e STEP=W6 APPLY=1 BIN=%s NS=x\nAF=(--apply)\nmkdir -p "$E/W6"\n'
                        'MOUNTINFO=$HFS_TEST_T/mountinfo\n: >"$MOUNTINFO"\n' % (SCRIPT, self.rdir, self.rdir, stub))

    def bash(self, body, env=None, timeout=90):
        e = dict(os.environ, HFS_TEST_T=str(self.t), PATH=self.path, HFS_NFS_WATCHDOG='3', HFS_NFS_WATCHDOG_GRACE='2',
                 HFS_NFS7_POLL='1')
        e.update(env or {})
        cleanup = ('trap \'for f in "$RDIR"/vols/*/life-*/server.pid; do kill -TERM $(cat "$f") 2>/dev/null; '
                   'kill -KILL $(cat "$f") 2>/dev/null; done\' EXIT\n')
        return subprocess.run(['bash', '-c', self.prelude + cleanup + body], env=e, capture_output=True, text=True,
                              timeout=timeout, stdin=subprocess.DEVNULL)

    def test_mount_is_soft_and_umount_plain(self):
        p = self.bash('client mount --mnt b --profile p3 --apply; echo rc=$?\n'
                      'client umount --mnt b --apply; echo rc=$?\n')
        self.assertEqual(p.stdout.count('rc=0'), 2, p.stdout + p.stderr)
        argv = (self.t / 'mount.log').read_text().split()
        opts = argv[argv.index('-o') + 1]
        self.assertTrue(opts.startswith('vers=3,proto=tcp,port=32049,'), opts)
        self.assertIn(',soft,timeo=30,retrans=2,noac,nosharecache', opts)
        self.assertNotIn('hard', opts)
        self.assertEqual((self.t / 'umount.log').read_text().split(), [str(self.rdir / 'mnt-b')])

    def test_umount_that_fails_keeps_the_mount(self):
        (self.t / 'umount-fails').touch()
        p = self.bash('client mount --mnt a --apply; client umount --mnt a --apply; echo rc=$?; pin_state\n')
        self.assertIn('rc=3', p.stdout)
        self.assertIn('kept (never forced or lazy)', p.stdout)
        self.assertEqual(p.stdout.split()[-1], 'held')
        self.assertEqual(len((self.t / 'umount.log').read_text().splitlines()), 1, 'one try only')

    def test_serve_lifetimes(self):
        p = self.bash('serve volume-init --name w6 && serve start --name w6 && echo started\n'
                      'serve start --name w6; echo again=$?\n'
                      'serve stop --name w6 --pin held; echo pinned=$?\n'
                      'serve hung --name w6; echo hung=$?; serve status --name w6\n'
                      'serve fail --name w6; echo fail-refuse-all=$?\n'
                      'serve stop --name w6 --pin clear; echo stop=$?\n')
        out = p.stdout + p.stderr
        self.assertIn('started', out)
        self.assertIn('again=2', out)
        self.assertIn('pinned=2', out)
        self.assertIn('hung=0', out)
        self.assertIn('LIFETIME life-2 MODE refuse-all', out)
        self.assertIn('fail-refuse-all=2', out)
        self.assertIn('stop=0', out)
        self.assertIn('goroutine 1 [stub]', (self.rdir / 'vols/w6/life-1/server.err').read_text())
        self.assertIn('SIGQUIT', (self.rdir / 'signals.log').read_text())

    def test_fail_drill_eio_within_5_s(self):
        p = self.bash('serve volume-init --name w6 && life w6 || exit 9\n' + FAKE_WORKLOAD +
                      'w6_fail_drill; echo rc=$?\nexpect_eio 2-writer 5; echo eio=$?\n')
        out = p.stdout + p.stderr
        self.assertIn('rc=0', out)
        self.assertIn('eio=0', out)
        self.assertIn('SIGUSR1', (self.rdir / 'signals.log').read_text())
        self.assertNotIn('WATCHDOG', p.stdout, 'a planned fail is no watchdog action')
        self.assertEqual((self.rdir / 'vols/w6/life-1/server.exit').read_text().strip(), '0', 'a clean stop')

    def test_jukebox_drill_fails_after_the_watchdog(self):
        p = self.bash('serve volume-init --name w6 || exit 9\n' + FAKE_WORKLOAD +
                      'w6_jukebox_drill; echo "rc=$? acted=$WD_ACTED wait=$((W_FAILED_AT - PLANNED_AT))"\n')
        out = p.stdout + p.stderr
        m = re.search(r'rc=(\d+) acted=(\S+) wait=(\d+)', p.stdout)
        self.assertIsNotNone(m, out)
        self.assertEqual(m.group(1, 2), ('0', 'fail'), out)
        self.assertGreaterEqual(int(m.group(3)), 3, 'the JUKEBOX replies counted as progress')
        self.assertIn('WATCHDOG W6 w6: no progress', p.stdout)
        sig = (self.rdir / 'signals.log').read_text()
        self.assertLess(sig.index('SIGUSR2'), sig.index('SIGUSR1'))
        self.assertIn('"jukebox_replies": ', (self.rdir / 'e/W6/status.log').read_text())

    def test_jukebox_drill_fails_without_a_declared_hold(self):
        p = self.bash('serve volume-init --name w6 || exit 9\n' + FAKE_WORKLOAD +
                      'w6_jukebox_drill; echo "rc=$? acted=$WD_ACTED"\n', env={'HFS_STUB_NO_HOLD': '1'})
        self.assertIn('planned hold refused', p.stdout)
        self.assertNotIn('rc=0', p.stdout)


    def test_unrelated_live_pid_is_never_signalled(self):
        # server.pid of a run lifetime that names a live process which is not
        # this volume's nfs-serve (a stale or reused PID).
        p = self.bash('''serve volume-init --name w6 || exit 9
L=$RDIR/vols/w6/life-1; mkdir "$L"; echo 1 >"$RDIR/vols/w6/current"; echo run >"$L/mode"
echo '{"profile":"x","fail_for_good":true,"drill_hold":true}' >"$L/server.out"
sleep 300 >/dev/null 2>&1 & other=$!; echo $other >"$L/server.pid"; echo $other >"$RDIR/server.pid"
serve fail --name w6; echo fail=$?
serve hold --name w6; echo hold=$?
serve hung --name w6 >/dev/null; echo hung=$?
serve stop --name w6 --pin clear; echo stop=$?
VOL=$RDIR/vols/w6; L=$(s_life); [ "$L" = "$RDIR/vols/w6/life-1" ] || s_stop_one "$L" >/dev/null
r_stop_all; r_deadline_fail
kill -0 $other && echo OTHER-ALIVE; kill $other
''')
        out = p.stdout + p.stderr
        self.assertIn('fail=2', out)
        self.assertIn('hold=2', out)
        self.assertIn('stop=0', out)
        self.assertIn('OTHER-ALIVE', out)
        self.assertNotIn('FAIL server-stop', out)
        self.assertFalse((self.rdir / 'signals.log').exists() and 'life-1' in (self.rdir / 'signals.log').read_text(),
                         'the unrelated PID was signalled')

    def test_daemon_that_ignores_sigterm_is_a_failed_stop(self):
        p = self.bash('serve volume-init --name w6 && life w6 >/dev/null || exit 9\n'
                      'r_stop_all; echo "failed=$FAILED"; s_live && echo STILL-LIVE\n',
                      env={'HFS_STUB_IGNORE_TERM': '1'}, timeout=120)
        out = p.stdout + p.stderr
        self.assertIn('FAIL server-stop: PID', out)
        self.assertIn('needed SIGQUIT', out)
        self.assertIn('failed=1', out)
        self.assertNotIn('STILL-LIVE', out)
        self.assertIn('goroutine 1 [stub]', (self.rdir / 'vols/w6/life-1/server.err').read_text())

    def test_5_s_bound_of_the_fail_for_good_step(self):
        # The args r_steps gives the step, run against EIO after 6000 ms
        # (5 s plus the writer's 1 s interval: passes) and 6001 ms (fails).
        p = self.bash('''r_w6() { [ "$1" = fail-for-good-eio-5s ] && printf '%s\\n' "${@:2}" >"$HFS_TEST_T/args"; return 0; }
r_step() { :; }
r_steps
mapfile -t args <"$HFS_TEST_T/args"
for ms in 6000 6001; do
	printf 'ERROR writer 4 write EIO %s.0\\nRESULT {"error": "EIO", "ok": true}\\n' $ms >"$E/W6/2-writer.out"
	"${args[@]}" >/dev/null; echo "ms=$ms rc=$?"
done
''')
        self.assertIn('ms=6000 rc=0', p.stdout, p.stdout + p.stderr)
        self.assertIn('ms=6001 rc=1', p.stdout, p.stdout + p.stderr)
        self.assertEqual((self.t / 'args').read_text().split(), ['expect_eio', '2-writer', '5'])

    def test_deadline_fails_the_lifetime_and_skips_later_steps(self):
        p = self.bash('NFS_GUARD_DIR=$RDIR DEADLINE=2\n'
                      'serve volume-init --name w6 && life w6 >/dev/null || exit 9\n'
                      'r_deadline_start; sleep 4\n'
                      'r_step W7-restart W7 true; echo rc=$?\n'
                      'r_step W8-p1-a W8 true; r_deadline_stop\n'
                      'cat "$RDIR/steps.tsv"\n')
        out = p.stdout + p.stderr
        self.assertTrue((self.rdir / 'deadline').exists(), out)
        self.assertTrue((self.rdir / 'vols/w6/life-1/failed').exists(), 'no SIGUSR1 at the deadline')
        self.assertIn('SIGUSR1 to nfs-serve PID', (self.rdir / 'signals.log').read_text())
        self.assertEqual(out.count('FAIL deadline: HFS_NFS7R_DEADLINE 2 s expired'), 1, out)
        self.assertIn('FAIL W7-restart: not run: deadline expired', out)
        self.assertIn('FAIL W8-p1-a: not run: deadline expired', out)
        self.assertNotIn('PASS W7-restart', out)

    def test_deadline_spares_a_refuse_all_lifetime(self):
        p = self.bash('NFS_GUARD_DIR=$RDIR DEADLINE=1\n'
                      'serve volume-init --name w6 && serve start --name w6 --refuse-all >/dev/null || exit 9\n'
                      'r_deadline_start; sleep 3; r_deadline_stop; VOL=$RDIR/vols/w6; s_live && echo LIVE\n')
        self.assertTrue((self.rdir / 'deadline').exists(), p.stdout + p.stderr)
        self.assertIn('LIVE', p.stdout)
        self.assertFalse((self.rdir / 'signals.log').exists())

    def test_cleanup_tries_one_more_umount_after_the_daemons_stop(self):
        # The first umount is busy (a workload still blocked on the daemon);
        # the second, after r_stop_all, works. Never forced or lazy.
        body = ('''serve volume-init --name w6 && life w6 >/dev/null || exit 9
client mount --mnt a >/dev/null
touch "$HFS_TEST_T/busy-once"
r_unmount_end; pin_state; echo failed=$FAILED
''')
        p = self.bash(body)
        out = p.stdout + p.stderr
        self.assertIn('PASS unmount mnt-a (second try, after the daemons stopped)', out)
        self.assertIn('clear', p.stdout.split())
        self.assertIn('failed=0', out)
        self.assertEqual((self.t / 'umount.log').read_text().split(), [str(self.rdir / 'mnt-a')] * 2)
        self.assertFalse(list(self.rdir.glob('vols/w6/life-*/server.pid')) and
                         subprocess.run(['pgrep', '-f', str(self.rdir / 'vols/w6/config.json')]).returncode == 0)


if __name__ == '__main__':
    unittest.main()
