"""Tests of the run sheet docs/lab/Canary-run.md and of canary-hand.sh (task yk5, CN10).

The sheet cannot fall behind its scripts: every block of it is run here, with a
played `ssh` and recorders in the place of the driver and the other commands.
What the blocks then call is given to the scripts' own parsers and compared with
their own usage lines; every answer that the sheet quotes must stand in a script.

What is real: the blocks' text, bash, canary-hand.sh, canary_smoke.py, the
parsers (parse of canary-window.sh, nfs7-client.sh, canary-load.sh,
nfs7-rocky.sh, fence_parse; argparse of the two clients and the evaluator), and
the plain commands that a block sends to Rocky: they run in a directory of the
test. What is played: ssh, nsenter, doas, and every answer of a host.

    python3 -B -m unittest discover -s tools/lab -p test_canary_run_sheet.py -v
"""
from pathlib import Path
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import unittest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import canary_eval  # noqa: E402
import canary_sheet  # noqa: E402

REPO = HERE.parent.parent
SHEET = REPO / 'docs/lab/Canary-run.md'
RUN = 'canary-20270101-r1'
E = 'docs/lab/results/20270101-canary-r1'
DIR = '/var/tmp/hfs-nfs7-' + RUN
DRIVER = ('canary-window.sh', 'canary-steps.sh', 'canary-watchsteps.sh', 'canary-failsteps.sh')
TEXTS = DRIVER + ('canary-load.sh', 'canary-hand.sh', 'canary_smoke.py', 'nfs7-client.sh', 'nfs7-rocky.sh', 'rocky-iormesh-check.sh', 'fence-owed.sh', 'vms.sh')

# A command that only writes down how it was called.
RECORD = r'''#!/usr/bin/env python3
import json, os, sys
with open(os.environ['T'] + '/calls', 'a') as f:
    f.write(json.dumps([os.path.basename(sys.argv[0]), sys.argv[1:]]) + '\n')
'''

# ssh: a tool on stdin is kept with its words; any other command runs below the test's root.
SSH = r'''#!/usr/bin/env python3
import json, os, re, subprocess, sys
T = os.environ['T']
a, opts = sys.argv[1:], []
while a[0].startswith('-'):
    opts.append(a[1])
    a = a[2:]
host, cmd = a[0], ' '.join(a[1:])
data = sys.stdin.buffer.read() if cmd.startswith('bash -s') or 'cat >' in cmd else b''
with open(T + '/calls', 'a') as f:
    f.write(json.dumps(['ssh', [host, opts, cmd, data.decode()]]) + '\n')
if cmd.startswith('bash -s'):
    sys.exit(print('PASS played'))
root = T + ('/f3' if host == 'f3' else '/rocky')
for d in ('/var/tmp/', '/run/'):
    cmd = re.sub(r'(?<![A-Za-z0-9.])' + d, root + d, cmd)
sys.exit(subprocess.run(['sh', '-c', cmd], input=data, env={'PATH': T + '/hostbin:/usr/bin:/bin', 'T': T}).returncode)
'''
# bash: one of the recorders is run as it is, whatever its mode.
BASH = '''#!/bin/sh
case ${1-} in tools/lab/*.sh) exec python3 "$@" ;; esac
exec /bin/bash "$@"
'''
NSENTER = '''#!/bin/sh
while [ "$1" != -- ]; do shift; done
shift
exec "$@"
'''
DOAS = '#!/bin/sh\n[ "$1" = -n ] || exit 9\nshift\nexec "$@"\n'


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def script(path, text, mode=0o755):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)
    path.chmod(mode)


class Rig(unittest.TestCase):
    """A checkout with a plan, whose driver is a recorder."""

    def setUp(self):
        self.t = Path(tempfile.mkdtemp(prefix='canary-sheet-'))
        self.addCleanup(shutil.rmtree, self.t, True)
        self.co, self.e = self.t / 'checkout', self.t / 'checkout' / E
        lab = self.co / 'tools/lab'
        lab.mkdir(parents=True)
        for name in ('canary-hand.sh', 'canary_smoke.py', 'guestgate-client.py', 'nfs7-rocky.sh', 'rocky-iormesh-check.sh'):
            shutil.copy(HERE / name, lab / name)
        for name in ('canary-window.sh', 'fence-window.sh', 'vms.sh', 'canary_eval.py'):
            script(lab / name, RECORD, 0o755 if os.access(HERE / name, os.X_OK) else 0o644)  # what is not executable needs its bash
        script(self.t / 'bin/bash', BASH)
        copies = self.e / 'reviewed/tools/lab'
        copies.mkdir(parents=True)
        names = ('nfs7-client.sh', 'nfs7-client.py', 'canary-load.sh', 'canary-client.py', 'nfs7-rocky.sh')
        for name in names:
            shutil.copy(HERE / name, copies / name)
        plan = {'pace_seconds': 300, 'artifacts': {n: sha(copies / n) for n in names}}
        (self.e / 'plan.json').write_text(json.dumps(plan))
        (self.e / 'plan.sha256').write_text(sha(self.e / 'plan.json') + '\n')
        self.end = int(time.time()) + 90000
        (self.e / 'journal').write_text('2027-01-01T00:00:00Z intent daemon\n2027-01-01T00:00:00Z watching end=%d\n' % self.end)
        for name, text in {'ssh': SSH, 'go': RECORD, 'git': RECORD}.items():
            script(self.t / 'bin' / name, text)
        for name in ('journalctl', 'nmcli', 'nft', 'systemctl', 'uname', 'getenforce', 'who', 'uptime', 'sysctl', 'swapinfo', 'vm', 'zrepl', 'jls', 'ifconfig', 'zfs', 'sockstat'):
            script(self.t / 'hostbin' / name, RECORD)
        script(self.t / 'hostbin/nsenter', NSENTER)
        script(self.t / 'hostbin/doas', DOAS)
        for host in ('f3', 'rocky'):
            for d in ('/var/tmp', '/run'):
                (self.t / (host + d)).mkdir(parents=True)
        self.r = self.t / ('rocky' + DIR)
        (self.r / 'mnt-a').mkdir(parents=True)
        (self.r / 'mnt-b').mkdir()
        (self.r / 'holder.pid').write_text('4190001\n')
        metrics = self.t / ('f3' + DIR) / 'watcher/metrics'
        metrics.mkdir(parents=True)
        (metrics / 'homelabfs-node.prom').write_text('homelabfs_history_use{node="n",limit="bytes"} 5\nhomelabfs_history_use{node="n",limit="operations"} 12\n')
        self.env = {'PATH': '%s/bin:/usr/bin:/bin' % self.t, 'T': str(self.t), 'HOME': str(self.t), 'LC_ALL': 'C', 'HAND_METRICS_S': '0'}

    def calls(self):
        f = self.t / 'calls'
        return [json.loads(l) for l in f.read_text().splitlines()] if f.exists() else []

    def bash(self, text):
        """The block, after the block `name` with the test's paths, as the sheet has it."""
        (self.t / 'calls').unlink(missing_ok=True)
        name = canary_sheet.one(SHEET, 'name')['body']
        name = re.sub(r'(?m)^RUN=\S+', 'RUN=' + RUN, name)
        name = name.replace('/tmp/canary-build', str(self.t / 'build'))
        return subprocess.run(['/bin/bash', '-uo', 'pipefail', '-c', name + text], cwd=self.co, env=self.env, text=True, capture_output=True, stdin=subprocess.DEVNULL)


def usage_of(name):
    """{ACTION: options} from a script's own usage lines, and whether --apply is one of them."""
    text = (HERE / name).read_text()
    if name == 'canary-window.sh':
        out = {}
        for line in text.splitlines()[5:14]:
            m = re.match(r'#   canary-window\.sh (\S+)( F1\|F2\|F3)? +(.*)', line)
            for action in m[1].split('|'):
                out[action] = set(re.findall(r'--[a-z-]+', m[3].split('   ')[0]))
        return out
    line = re.search(r"Usage: %s \{([a-z|-]+)\} (.*?)['\"] >&2" % re.escape(name), text)
    return {a: set(re.findall(r'--[a-z-]+', line[2])) for a in line[1].split('|')}


class Commands(Rig):
    """Every command of the sheet exists, with these arguments."""

    def driver(self, args):
        p = subprocess.run(['bash', '-c', 'f=$1; shift; . "$f"; parse "$@" && echo "PARSED $ACTION $APPLY"', 'sheet', str(HERE / 'canary-window.sh'), *args], text=True, capture_output=True, env=dict(self.env, PATH='/usr/bin:/bin'))
        self.assertRegex(p.stdout, '^PARSED %s [01]\n$' % re.escape(args[0]), (args, p.stderr))
        options = usage_of('canary-window.sh')
        self.assertIn(args[0], options)
        self.assertLessEqual({a for a in args if a.startswith('--')}, options[args[0]], args)
        self.assertEqual(args[0] == 'fail', bool({'F1', 'F2', 'F3'} & set(args)), args)

    def tool(self, text, args):
        """A script on stdin: a file of this repository, whose own parser takes these words."""
        names = [n for n in ('nfs7-client.sh', 'canary-load.sh', 'nfs7-rocky.sh', 'rocky-iormesh-check.sh') if (HERE / n).read_text() == text]
        self.assertEqual(len(names), 1, text[:80])
        if names[0] == 'rocky-iormesh-check.sh':
            return self.assertEqual(args, [])
        self.assertTrue(text.endswith('\nmain "$@"\n'))
        p = subprocess.run(['bash', '-s', '--', *args], input=text[:-len('main "$@"\n')] + 'parse "$@" && echo "PARSED $ACTION"\n', text=True, capture_output=True)
        self.assertEqual(p.stdout, 'PARSED %s\n' % args[0], (args, p.stderr))
        if names[0] != 'nfs7-rocky.sh':
            options = usage_of(names[0])
            self.assertIn(args[0], options)
            self.assertLessEqual({a for a in args if a.startswith('--')}, options[args[0]], args)
        else:
            self.assertIn(args[0], ('pin-check', 'status'))  # the sheet itself only reads with it

    def called(self, name, args):
        if name == 'canary-window.sh':
            self.driver(args)
        elif name == 'fence-window.sh':
            self.assertEqual(args, ['owed'])
        elif name == 'vms.sh':
            self.assertEqual((len(args), args[0]), (2, '--approved-action'))
            self.assertIn(args[1], ('stop-rocky', 'start-rocky'))
            self.assertIn('\n    %s)' % args[1], (HERE / name).read_text())
        elif name == 'canary_eval.py':
            p = subprocess.run([sys.executable, '-B', str(HERE / name), args[0], str(self.t / 'no-evidence'), *args[2:]], text=True, capture_output=True)
            self.assertNotIn('usage:', p.stderr)
            self.assertEqual(args[1], str(self.e))
        elif name == 'ssh':
            host, opts, cmd, text = args
            self.assertIn(host, ('f3', 'root@rocky.lan'))
            self.assertIn('BatchMode=yes', opts)
            self.assertNotRegex(cmd, r'/keys|da0|umount -[fl]|zfs (destroy|set)|rm -[a-z]*r')
            if host != 'f3':
                self.assertIn('HostKeyAlias=rocky', opts)
            if cmd.startswith('bash -s'):
                self.tool(text, cmd.split(' -- ', 1)[1].split() if ' -- ' in cmd else [])

    def test_every_block(self):
        """Each block runs to its end; what it calls exists with these words."""
        seen = set()
        for step in canary_sheet.steps(SHEET):
            with self.subTest(step=step['name']):
                if step['name'] in ('smoke-after', 'smoke-verdict', 'smoke-clear', 'client-clear'):
                    continue  # in their order, below
                p = self.bash(step['body'])
                self.assertNotRegex(p.stderr, r'command not found|syntax error|unbound variable|[Uu]sage:', p.stdout)
                calls = self.calls()
                self.assertTrue(calls or step['name'] in ('name', 'check-final'), p.stdout + p.stderr)
                for name, args in calls:
                    self.called(name, args)
                    seen.add(name)
        self.assertLessEqual({'canary-window.sh', 'fence-window.sh', 'vms.sh', 'canary_eval.py', 'ssh', 'go', 'git'}, seen)

    def test_every_action_of_the_driver_has_its_place(self):
        """And a changing one stands behind its own dry run."""
        rows = [s for s in canary_sheet.steps(SHEET) if 'bash tools/lab/canary-window.sh ' in s['body']]
        said = [re.search(r'canary-window\.sh (\S+(?: F\d)?)', s['body'])[1] for s in rows]
        self.assertEqual({a.split()[0] for a in said}, set(usage_of('canary-window.sh')))
        dry = set()
        for s, action in zip(rows, said):
            if '--apply' not in s['body']:
                dry.add(action)
            elif action != 'kept':
                self.assertIn(action, dry, s['name'])
                self.assertTrue(s['last'] or s['name'] == 'look-apply', s['name'])

    def test_the_clients_take_the_smokes_words(self):
        """The nine workloads of the smoke reach the real clients, which refuse only the directory: it is no mount."""
        for text in ('smoke_stage', 'smoke_run before'):
            p = self.bash(text)
            self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        rows = {}
        for f in (self.e / 'smoke').glob('*.out'):
            rows[f.stem] = json.loads(f.read_text().splitlines()[-1][len('RESULT '):])
            self.assertNotIn('usage:', (self.e / 'smoke' / (f.stem + '.err')).read_text())
        self.assertEqual(sorted(rows), ['basic', 'ids', 'locks', 'mmap', 'rename', 'sqlite-paced'])
        self.assertTrue(all('refused' in r for r in rows.values()), rows)
        self.assertEqual((self.e / 'smoke/use-before').read_text(), '12\n')

    def test_the_rest_of_the_smoke(self):
        """After good outputs: the checks behind the remount, the verdict, and nothing is left on Rocky."""
        self.bash('smoke_stage')
        self.assertEqual(sorted(p.name for p in (self.t / 'rocky/run/hfs-smoke').iterdir()), ['guestgate-client.py', 'nfs7-client.py'])
        (self.e / 'smoke/use-before').write_text('2\n')
        import canary_smoke
        for row in canary_smoke.entries():
            word = {'mmap': canary_smoke.mmap_sha()}.get(row['name'], 'a' * 64)
            word = canary_smoke.mmap_sha() if row['name'] == 'verify-mmap' else word
            (self.e / 'smoke' / (row['name'] + '.out')).write_text('RESULT %s\n' % json.dumps({'workload': row['workload'], 'ok': True, 'sha256': word}))
        p = self.bash('smoke_verdict')
        self.assertEqual(canary_sheet.why_not(canary_sheet.one(SHEET, 'smoke-verdict'), RUN, p.returncode, p.stdout), '')
        self.assertEqual(json.loads((self.e / 'smoke/use.json').read_text()), {'run': RUN, 'before': 2, 'after': 12})
        p = self.bash('smoke_run after')
        self.assertEqual([l.split(':')[0] for l in p.stdout.splitlines()], ['verify-basic', 'verify-mmap', 'sqlite-check'], p.stderr)
        self.assertNotIn('NOT-READY', ''.join(str(c) for c in self.calls()))
        for _ in range(2):
            p = self.bash('smoke_clear')
            self.assertEqual((p.returncode, p.stdout), (0, 'SMOKE cleared\n'), p.stderr)
        self.assertFalse((self.r / 'mnt-b').exists() or (self.t / 'rocky/run/hfs-smoke').exists())


class Hand(Rig):
    def test_a_changed_copy_or_a_changed_file_is_not_sent(self):
        p = self.bash('client status')
        self.assertEqual(p.returncode, 0, p.stderr)
        for f in (self.e / 'reviewed/tools/lab/nfs7-client.sh', self.co / 'tools/lab/canary_smoke.py', self.e / 'plan.json'):
            with self.subTest(file=f.name):
                old = f.read_text()
                f.write_text(old + '\n')
                p = self.bash('client status')
                self.assertEqual((p.returncode, self.calls()), (2, []), p.stderr)
                self.assertIn('REFUSED', p.stderr)
                f.write_text(old)

    def test_no_run_no_plan(self):
        p = subprocess.run(['bash', '-c', 'RUN=canary-1; . tools/lab/canary-hand.sh; echo "rc $?"'], cwd=self.co, env=self.env, text=True, capture_output=True)
        self.assertIn('REFUSED RUN', p.stderr)
        self.assertEqual(p.stdout, 'rc 2\n')
        (self.e / 'plan.json').unlink()
        self.assertEqual((self.bash('client status').returncode, self.calls()), (2, []))

    def test_the_workloads_time_ends_an_hour_before_the_watchers(self):
        self.bash('load_first --apply')
        words = self.calls()[-1][1][2].split()
        self.assertEqual(words[words.index('--pace') + 1], '300')
        self.assertLessEqual(abs(self.end - 3600 - int(time.time()) - int(words[words.index('--max-seconds') + 1])), 60)
        (self.e / 'journal').write_text('')
        self.assertNotEqual(self.bash('load_first --apply').returncode, 0)
        self.assertEqual(self.calls(), [])

    def test_the_last_checks_first_answer_stays(self):
        for want in ('check-final.out', 'check-final-2.out', 'check-final-3.out'):
            self.assertEqual(self.bash('check_final').returncode, 0)
            self.assertTrue((self.e / 'workload' / want).exists())

    def left(self):
        (self.r / 'holder.pid').unlink(missing_ok=True)
        shutil.rmtree(self.r / 'mnt-b', True)
        (self.r / 'workload').mkdir()
        for name in ('client.journal', 'client.log', 'holder.log', 'workload/acks.log', 'workload/acks.log.run', 'workload/paced-01.out'):
            (self.r / name).write_text(name + '\n')
        (self.r / 'workload/acks.log.lock').write_text('')

    def test_client_clear_takes_all_home_and_leaves_what_cleanup_knows(self):
        self.left()
        (self.r / 'bin').mkdir()
        p = self.bash('client_clear')
        self.assertEqual((p.returncode, p.stdout), (0, 'CLIENT cleared\n'), p.stderr)
        self.assertEqual([f.name for f in self.r.iterdir()], ['bin'])
        self.assertEqual((self.e / 'workload/acks.log').read_text(), 'workload/acks.log\n')
        self.assertEqual((self.e / 'rocky-client/client.journal').read_text(), 'client.journal\n')

    def test_client_clear_after_a_mount_alone(self):
        (self.r / 'holder.pid').unlink()
        (self.r / 'mnt-b').rmdir()
        (self.r / 'client.journal').write_text('x\n')
        self.assertEqual(self.bash('client_clear').stdout, 'CLIENT cleared\n')
        self.assertEqual(list(self.r.iterdir()), [])

    def test_client_clear_refuses(self):
        """While the holder lives, after a planned failure, and when something is not known by name."""
        self.left()
        (self.r / 'holder.pid').write_text('1\n')
        self.assertEqual(self.bash('client_clear').returncode, 2)
        (self.r / 'holder.pid').unlink()
        (self.r / 'mnt-a/odd').write_text('x')
        self.assertNotEqual(self.bash('client_clear').returncode, 0)
        self.assertTrue((self.r / 'mnt-a/odd').exists())
        with open(self.e / 'journal', 'a') as f:
            f.write('2027-01-01T00:00:00Z intent F1\n')
        self.assertEqual(self.bash('client_clear').returncode, 2)

    def test_the_metrics_that_are_not_there(self):
        for f in (self.t / 'f3').rglob('*.prom'):
            f.unlink()
        script(self.t / 'bin/sleep', '#!/bin/sh\n')
        self.assertEqual(self.bash('use').returncode, 1)


def plain(text):
    """A script's text or a quote, in one form: names for what differs from run to run."""
    text = re.sub(r'\$\{?(RUN|UNIT)\}?', lambda m: {'RUN': 'RUN', 'UNIT': 'hfs-RUN.service'}[m[1]], text)
    text = re.sub(r'\$\{?FN\}?|\bF[123]\b', 'Fn', text)
    text = re.sub(r'\$\{?BEFORE\}?', 'Fn', text)
    text = re.sub(r'\$\{?NOT_KNOWN\}?', 'NAME', text)
    text = text.replace('$BETWEEN_S', '900').replace('$ACTION', 'ACTION').replace('$nn', '01').replace('$(wc -l <<<"$runs")', 'N')
    return text


class Answers(unittest.TestCase):
    """Every answer that the sheet quotes stands in a script."""

    @classmethod
    def setUpClass(cls):
        cls.text = '\n'.join(plain((HERE / n).read_text()) for n in TEXTS)
        cls.sheet = SHEET.read_text()

    def stands(self, quote):
        q = plain(quote)
        q = re.sub(r'RESULT DRY RUN (ns-up|mount|start|stop):', 'RESULT DRY RUN ACTION:', q)
        for part in filter(None, (p.strip() for p in q.split('...'))):  # "A ... B": both parts
            m = re.fullmatch(r'(FAIL|REFUSED) (.+)', part)  # the tools say these two by a function
            said = [part] + (['%s "%s' % ({'FAIL': 'fail', 'REFUSED': 'refuse'}[m[1]], m[2])] if m else [])
            self.assertTrue(any(s in self.text for s in said), 'no script says: ' + quote)

    def test_the_last_lines(self):
        for s in canary_sheet.steps(SHEET):
            with self.subTest(step=s['name']):
                self.assertTrue(s['last'] or s['on'] == 'lab' or s['name'] in ('name', 'owed', 'look-apply', 'sums', 'evaluate', 'status'), 'no last=')
                m = re.fullmatch(r'(\S+): RESULT \{', s['last'])
                if s['last'] == 'RESULT {':  # json.dumps behind it
                    self.stands("out.write('RESULT %s\\n' % json.dumps(")
                else:
                    self.stands("'%s'" % m[1] if m else s['last'])

    def test_the_quotes_in_the_text(self):
        body = re.sub(r'(?ms)^```.*?^```$', '', self.sheet)
        quotes = re.findall(r'`((?:RESULT|PASS|STOP|FAIL|REFUSED|NOT TRUE|NO RECORD|OWES|A DRIVER|Timed out|SWAP|READ ONLY|none of|iormesh-check|LOAD|SMOKE)[^`]*)`', body)
        self.assertGreater(len(quotes), 40)
        for q in quotes:
            with self.subTest(quote=q):
                if q != 'FAIL' and q != 'REFUSED':
                    self.stands(q.replace('\n', ' '))

    def test_a_quote_that_no_script_has_is_found(self):
        for q in ('RESULT PASS prepared', 'RESULT GOOD looks', 'STOP checks:'):
            with self.assertRaises(AssertionError):
                self.stands(q)

    def test_the_times_of_the_failures(self):
        """The table's latest times are the driver's own numbers."""
        n = {k: int(v) for k, v in re.findall(r'(?m)^(BETWEEN_S|SHORT_S|LONG_S)=(\d+)', (HERE / 'canary-failsteps.sh').read_text())}
        code = (HERE / 'canary-failsteps.sh').read_text()
        self.assertIn('need=$((SHORT_S + 600))', code)
        self.assertIn('need=$((LONG_S + 900))', code)
        self.assertRegex((HERE / 'canary-watchsteps.sh').read_text(), r'end=\$\(\(\$\(date \+%s\) \+ \(HOURS \+ 1\) \* 3600\)\)')
        hours = json.loads((REPO / 'docs/lab/canary-values.json').read_text())['watch_hours']
        self.assertIn('T0 + %d h' % (hours + 1), self.sheet)
        for f, left in (('F1', n['SHORT_S'] + 600), ('F2', n['SHORT_S'] + 600), ('F3', n['LONG_S'] + 900)):
            row = next(l for l in self.sheet.splitlines() if l.startswith('| %s | T0' % f))
            last = (hours + 1) * 3600 - left
            self.assertIn('T0 + %d:%02d (%d s left)' % (last // 3600, last % 3600 // 60, left), row)
            if f != 'F1':
                self.assertIn('%d s after' % n['BETWEEN_S'], row)

    def test_what_the_sheet_says_of_the_limits(self):
        first = self.sheet[:self.sheet.index('## How to read')]
        for word in ('production', 'force', 'three lab guests', 'received sink', 'iormesh', 'never their content', 'da0'):
            self.assertIn(word, first)
        self.assertIn(str(13 << 30), self.sheet)
        self.assertIn('B10_AGE_S=43200', (HERE / 'canary-window.sh').read_text())
        for point in range(1, 14):
            self.assertRegex(self.sheet, r'\| (B\d+ to )?B%d|B1 to B3, B7|B4 to B6' % point)

    def test_the_evaluators_words(self):
        self.assertEqual({k: canary_eval.EXIT[k] for k in ('PASS', 'FAIL', 'INCONCLUSIVE')}, {'PASS': 0, 'FAIL': 1, 'INCONCLUSIVE': 3})
        names = {row[0] for row in canary_eval.FILES}
        for name in ('workload/check-final.out', 'smoke/use.json', 'smoke/NAME.out'):
            self.assertIn(name, names)


class Reader(unittest.TestCase):
    """canary_sheet.py: what it takes for a good answer, and what it refuses to read."""

    STEP = '```bash step=a on=both rc=0,3 last="PASS RUN" wants="^X [1-9]"\ntrue\n```\n'

    def test_why_not(self):
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / 'sheet.md'
            f.write_text(self.STEP)
            s = canary_sheet.one(f, 'a')
        self.assertEqual(canary_sheet.why_not(s, 'r1', 3, 'X 1\nPASS r1 and more\n\n'), '')
        self.assertEqual(canary_sheet.why_not(dict(s, last='RESULT DRY RUN x'), 'r1', 0, 'X 1\nRESULT DRY RUN x\n'), '')
        for rc, text in ((1, 'X 1\nPASS r1\n'), (0, 'X 1\nPASS r1\nother\n'), (0, 'X 0\nPASS r1\n'), (0, '')):
            self.assertNotEqual(canary_sheet.why_not(s, 'r1', rc, text), '')

    def test_a_sheet_that_is_not_understood(self):
        good = self.STEP
        for text in (good + good, good[:-4], good.replace('rc=0,3 ', ''), good.replace('on=both', 'on=lab'), good.replace('wants', 'want'), '```sh\nx\n```\n', ''):
            with self.subTest(text=text), tempfile.TemporaryDirectory() as d:
                (Path(d) / 's').write_text(text)
                p = subprocess.run([sys.executable, '-B', str(HERE / 'canary_sheet.py'), 'steps', d + '/s'], capture_output=True, text=True)
                self.assertEqual(p.returncode, 2, p.stdout)


class Static(unittest.TestCase):
    def test_functions_are_short(self):
        n, name = 0, ''
        for line in (HERE / 'canary-hand.sh').read_text().splitlines():
            m = re.match(r'(\w+)\(\) \{$', line)
            name, n = (m[1], 0) if m else (name, n + 1)
            if line == '}':
                self.assertLess(n, 50, name)

    def test_shellcheck(self):
        if not shutil.which('shellcheck'):
            self.skipTest('shellcheck is not installed: the lint of canary-hand.sh did not run')
        p = subprocess.run(['shellcheck', '-x', '-P', str(HERE), '-e', 'SC2015', '-S', 'warning', str(HERE / 'canary-hand.sh')], capture_output=True, text=True)
        self.assertEqual(p.stdout, '')


if __name__ == '__main__':
    unittest.main()
