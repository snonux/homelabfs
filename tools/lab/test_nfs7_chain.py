"""The whole NFS7 chain from r5's recorded end state (B7, observer condition).

In order, each step's dry run and then its apply:
- undo-w3 --from r5, in its own run (nfs7-20261219-r6);
- the window in the next run (nfs7-20261219-r7): W0, W1, W1a, W1b, W2, W3,
  W4, W5, W5b, W5c, W6, W7, W8, W9 (cleanup);
- the rollback.

The start is r5's end as recorded: f3 and Rocky's reads are r5's end
(nfs7_fixtures f3_r5_end and rocky_r5_end: the second card, the NM profile
and the switch present), and the f3 snapshot is the r6-undo dry run's.

Every command sent to f3, Rocky or the guest is looked up in
nfs7_recorded (answers taken from committed recordings, for the host state
they read). A recorded answer is what the host answers. A command without
one is UNRECORDED. It is listed with its host, state, stdin and exact
command line in testdata/nfs7-unrecorded.txt, and test_every_command_is_recorded
fails while that list is not empty. To let the chain go on and find every
such command in one walk, the harness's existing fakes (test_nfs7_window's
FAKE_SSH and FAKE_VMS) stand in for an unrecorded answer. A stand-in is
never counted as an answer. Regenerate the list with
HFS_NFS7_WRITE_UNRECORDED=1.
"""
from pathlib import Path
import json
import os
import re
import sys
import time
import types
import unittest

import nfs7_fixtures as fx
import nfs7_recorded as rec
import test_nfs7_keep as K
import test_nfs7_tools as T
import test_nfs7_window as W

REPO = W.HERE.parent.parent
UNDO, WIN, R5 = rec.CHAIN_RUNS + (fx.R5,)
LIST = W.HERE / 'testdata/nfs7-unrecorded.txt'
GIT_KEYS = {k: v for k, v in K.GIT_ENV.items() if k.startswith('GIT_CONFIG_')}
SSH_HOST = {'f3': 'f3', 'Rocky': 'root@rocky.lan', 'guest': 'root@172.31.253.11'}
SNAP = (rec.UNDO_EV / 'pin-snapshot.txt').read_text()
SNAP_STOPPED = fx.snapshot_after_stop(SNAP)   # ASSUMED (nfs7_fixtures), never served as RECORDED
WINDOW_STEPS = list(rec.STEP_NAMES[rec.STEP_NAMES.index('W1'):rec.STEP_NAMES.index('W9')])


def read_only(e):
    """W.read_only, with W3's second-copy read for any run."""
    return W.read_only(e) or (e['stdin'] is None and re.fullmatch(
        r'doas -n cat /var/tmp/hfs-nfs7-keep/nfs7-\d{8}-r\d+/rocky\.conf\.before', e['cmd']) is not None)


def served_answers():
    """rec.answers() as the fake ssh is served them (its host names)."""
    table = rec.answers()
    for a in table:
        a['host'] = SSH_HOST[a['host']]
    return table


def walk():
    """Run the chain once. Returns the steps [(name, rc, output tail)], the
    calls [(step, state, entry, answer or None)], and the answer tables as
    served after the walk: recorded.json and the one lookups used."""
    h = W.Hosts(unittest.TestCase().addCleanup)
    h.env.update(GIT_KEYS, REPODIR=str(REPO))
    table = served_answers()
    (h.t / 'recorded.json').write_text(json.dumps(table))
    (h.t / 'snap-running').write_text(SNAP)
    (h.t / 'snap-stopped').write_text(SNAP_STOPPED)
    (h.t / 'f3pre').write_text(fx.render(fx.f3_r5_end()))
    (h.t / 'rpre').write_text(fx.render(fx.rocky_r5_end()))
    h.world('running')
    e_undo, e_win = h.t / 'e-undo', h.t / 'e-win'
    # The bookkeeping, apart from the answers: labels of rec.HARNESS only (p65, nfs7_fakescan).
    rec.harness_write(h.t, 'start', rec.START)
    rec.harness_write(h.t, 'state', rec.START)
    steps, calls = [], []

    def main(name, e, run, *args):
        # The hosts' state moves at each change (FAKE_SSH, FAKE_VMS); each call carries the state it met.
        rec.harness_write(h.t, 'step', rec.HARNESS[name])
        h.log()
        p = h.bash('main "$@"', *(list(args) + ['--run', run, '--evidence', str(e)]))
        for entry in h.log():
            answer = None if entry['host'] == 'local' else rec.lookup(
                table, entry['host'], entry['state'], entry['cmd'], None if entry['stdin'] is None else 'x', entry.get('sha'))
            calls.append((name, entry['state'], entry, answer))
        steps.append((name, p.returncode, (p.stdout + p.stderr)[-1500:]))
        return p

    def dry_and_apply(name, e, run, *args):
        main(name + ' dry run', e, run, *args)
        return main(name + ' apply', e, run, *(list(args) + ['--apply']))

    for e, run in ((e_undo, UNDO), (e_win, WIN)):
        e.mkdir()
        main('plan ' + run, e, run, 'plan', '--bin', str(h.t / 'hbin'), '--nfsfront-test', str(h.t / 'nft'),
             '--expect-slot', '5:1')
    dry_and_apply('undo-w3', e_undo, UNDO, 'undo-w3', '--from', R5)
    # Stand-ins for the reads after undo-w3: r6's start (nfs7_fixtures).
    (h.t / 'f3pre').write_text(fx.render(fx.f3_r6_start()))
    (h.t / 'rpre').write_text(fx.render(fx.rocky_r6_start()))
    main('W0', e_win, WIN, 'preflight')
    for step in WINDOW_STEPS:
        dry_and_apply(step, e_win, WIN, 'run', '--step', step)
    dry_and_apply('W9', e_win, WIN, 'cleanup')
    dry_and_apply('rollback', e_win, WIN, 'rollback')
    return steps, calls, (json.loads((h.t / 'recorded.json').read_text()), table)


def kind(state, e):
    """apply: the call changes a host; read-after-apply: a read in a state
    only an apply makes; read: a read in a recorded state (recordable now)."""
    if not read_only(e):
        return 'apply'
    return 'read' if state == rec.START else 'read-after-apply'


def unrecorded(calls):
    """The unrecorded calls, once each, per host: by state (in the order the
    chain met them), then sorted, so poll timing never reorders the list."""
    seen, rows, order = set(), {}, []
    for step, state, e, answer in calls:
        if state not in order:
            order.append(state)
        if answer is not None:
            continue
        host, row = list_row(step, state, e)
        if (host, row.split('\t', 3)[3], state) in seen:
            continue
        seen.add((host, row.split('\t', 3)[3], state))
        rows.setdefault(host, []).append((state, row))
    return {h: [l for _, l in sorted(v, key=lambda r: (order.index(r[0]), r[1]))] for h, v in rows.items()}


def list_row(step, state, e):
    host = {'local': WORKSTATION}.get(e['host'], rec.HOSTS.get(e['host'], e['host']))
    stdin = '-' if e['stdin'] is None else '%s@%s' % (e['stdin'], (e.get('sha') or '')[:12])
    return host, '%s\t%s\t%s\t%s\t%s' % (state, step, kind(state, e), stdin, e['cmd'])


# Tools the base revision of the list does not know, and how many entries each may bring.
NEW_TOOLS = {'nfs7-jail.sh': 10}
# Entries that were recorded and lost their recording by a reviewed change,
# by name (host, state, tool, command; any SHA-256): task pc5 changed
# nfs7-rocky.sh's pin-check, so r5's recorded answer no longer belongs to the
# tool and the undo-w3 dry run's pin-check of r5 is unrecorded now.
LOST_RECORDINGS = {('Rocky', rec.START, 'nfs7-rocky.sh', 'bash -s -- pin-check --run %s' % R5)}
WORKSTATION = 'workstation (vms.sh; its own ssh to f3 is not seen: vms.sh is replaced)'


def key(host, row):
    """An entry's identity: host, state, stdin and command (not the step)."""
    state, _, _, stdin, cmd = row.split('\t')
    return host, state, stdin, cmd


def render_list(by_host):
    lines = ['# NFS7 whole chain (test_nfs7_chain.py): the committed allowance of commands sent to a',
             '# host with no recorded answer. A fake answers them, marked ASSUMED, never as recorded.',
             '# Generated with HFS_NFS7_WRITE_UNRECORDED=1; do not edit by hand. It may only shrink',
             '# against the base revision (HFS_NFS7_UNRECORDED_BASE, default origin/main). Columns, tab-separated:',
             '# host state | first step | kind | stdin (tool or heredoc @ SHA-256 prefix) | exact command line',
             '# kind: apply (changes a host), read-after-apply (a read in a state only an apply makes),',
             '#       read (a read in a recorded state: recordable read-only now).',
             '# Only "%s" has recordings so far.' % rec.START, '']
    for host in sorted(by_host):
        lines += ['## %s (%d)' % (host, len(by_host[host]))] + by_host[host] + ['']
    return '\n'.join(lines)


def parse_list(text):
    """The list's entries as {key: row}."""
    out, host = {}, None
    for l in text.splitlines():
        if l.startswith('## '):
            host = re.sub(r' \(\d+\)$', '', l[3:])
        elif l and not l.startswith('#'):
            out[key(host, l)] = l
    return out


def base_list():
    """The list at the base revision: None if the file is not there yet;
    an unreadable revision fails (fail closed)."""
    import subprocess
    rev = os.environ.get('HFS_NFS7_UNRECORDED_BASE', 'origin/main')
    env = dict(os.environ, **GIT_KEYS)
    ok = subprocess.run(['git', '-C', str(REPO), 'rev-parse', '--verify', '-q', rev + '^{commit}'],
                        capture_output=True, env=env)
    if ok.returncode:
        raise AssertionError('cannot read the base revision %s (HFS_NFS7_UNRECORDED_BASE)' % rev)
    p = subprocess.run(['git', '-C', str(REPO), 'show', '%s:%s' % (rev, LIST.relative_to(REPO))],
                       capture_output=True, text=True, env=env)
    return (rev, parse_list(p.stdout)) if p.returncode == 0 else (rev, None)


class Chain(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.steps, cls.calls, cls.served = walk()
        cls.by_host = unrecorded(cls.calls)
        cls.found = {key(h, r): r for h, rows in cls.by_host.items() for r in rows}
        if os.environ.get('HFS_NFS7_WRITE_UNRECORDED') == '1':
            LIST.parent.mkdir(exist_ok=True)
            LIST.write_text(render_list(cls.by_host))
        cls.listed = parse_list(LIST.read_text()) if LIST.exists() else {}
        # The test output names every fake answer as ASSUMED, per step.
        for name, rc, _ in cls.steps:
            here = [(s, e, a) for n, s, e, a in cls.calls if n == name]
            assumed = [e for s, e, a in here if a is None]
            sys.stderr.write('chain %-18s rc %d: %d RECORDED, %d ASSUMED (a fake answered a listed command)\n'
                             % (name, rc, len(here) - len(assumed), len(assumed)))
            if os.environ.get('HFS_NFS7_CHAIN_VERBOSE') == '1':
                for s, e, a in here:
                    sys.stderr.write('  %s %s %s\n' % ('RECORDED' if a else 'ASSUMED ', e['host'], e['cmd']))

    def test_the_chain_runs_in_order(self):
        """Every step's dry run and apply pass, the rollback after W9 ends with
        1 because NIC and switch stay (review 2, P2) (recorded answers, else ASSUMED fake answers)."""
        names = [n for n, _, _ in self.steps]
        self.assertEqual(names[2:4], ['undo-w3 dry run', 'undo-w3 apply'])
        self.assertEqual(names[-2:], ['rollback dry run', 'rollback apply'])
        bad = [(n, rc, out) for n, rc, out in self.steps if rc != int(n.startswith('rollback'))]
        self.assertEqual(bad, [])

    def test_recorded_answers_are_served(self):
        """At r5's end, the recorded snapshot and zrepl dump. r5's recorded
        pin-check answer belongs to nfs7-rocky.sh 2b423fa7 only: task pc5
        changed pin-check, so it is history and no longer served."""
        used = {(a['host'], a['cmd']) for _, state, _, a in self.calls if a is not None}
        self.assertIn(('f3', 'doas -n /bin/sh -s'), used)
        self.assertNotIn(('root@rocky.lan', 'bash -s -- pin-check --run %s' % R5), used)
        kept = [a for a in rec.answers() if a['cmd'].split() == ['bash', '-s', '--', 'pin-check', '--run', R5]]
        self.assertEqual([a['sha'] for a in kept], [rec.tool_shas()['nfs7-rocky.sh']], 'the recording stays, of 2b423fa7')
        self.assertIn(('f3', 'doas -n zrepl status --mode dump'), used)
        dry = [s for s in self.steps if s[0] == 'undo-w3 dry run'][0]
        self.assertEqual(dry[2].rstrip('\n').splitlines()[-1], W.DRY_END % 'undo-w3')   # task bc5

    def test_a_recording_holds_only_outside_the_functions_r5_did_not_run(self):
        """NOT_RUN names nft_file, prep_net_table and prep_net_verify. A change
        of nfs7-rocky.sh outside them, or an unreviewed one, loses its recordings.
        Task pc5 changed pin-check: the current tool is no longer CARRIED and
        has no recorded answer (r5's stay as the history of 2b423fa7)."""
        now, then = (rec.HERE / 'nfs7-rocky.sh').read_text(), rec.tool_shas()['nfs7-rocky.sh']
        self.assertNotEqual(rec.sha(now), rec.CARRIED)
        self.assertEqual(rec.rocky_sha(now), then)
        probe = now.replace('sourceport=40000', 'sourceport=40001')
        self.assertNotEqual(probe, now)
        self.assertEqual(rec.without(probe, rec.NOT_RUN), rec.without(now, rec.NOT_RUN))
        self.assertEqual(rec.rocky_sha(probe), then, 'only the reviewed version is carried')
        for old, new in (('say "RESULT NOT PINNED"', 'say "NOT PINNED"'), ('\nprep_net() {', '\n\nprep_net() {')):
            other = now.replace(old, new)
            self.assertNotEqual(rec.without(other, rec.NOT_RUN), rec.without(now, rec.NOT_RUN))
            self.assertEqual(rec.rocky_sha(other), then)
        with self.assertRaises(AssertionError):
            rec.without(now.replace('\npin_check() {', '\npin_check() {\n\tprep_net_verify', 1), rec.NOT_RUN)

    def test_every_command_is_recorded_or_listed(self):
        """A command with neither a recording nor a list entry fails, by name."""
        self.assertTrue(LIST.exists(), 'run with HFS_NFS7_WRITE_UNRECORDED=1 to write %s' % LIST)
        new = sorted('%s\t%s' % (k[0], r) for k, r in self.found.items() if k not in self.listed)
        self.assertEqual(new, [], 'unrecorded and not listed in %s' % LIST.relative_to(REPO))

    def test_recorded_answers_carry_no_state_label(self):
        """recorded.json holds the answers and where they came from, never the
        state label: that is the start label (rec.harness_write)."""
        for a in rec.answers():
            self.assertEqual(set(a), {'host', 'cmd', 'kind', 'sha', 'out', 'rc', 'source'})

    def test_served_answers_are_the_recordings(self):
        """p65 review, non-blocking 1: the scan does not follow list.append
        into recorded.json, so the tables the walk served (recorded.json
        after the walk, and the one lookups used) must equal rec.answers():
        a row added or changed in the test would count as RECORDED."""
        on_disk, looked_up = self.served
        self.assertEqual(on_disk, served_answers())
        self.assertEqual(looked_up, served_answers())

    def test_the_walk_never_returns_to_a_state_it_left(self):
        """p65 review, non-blocking 2: a state set back (START again before
        W0) would list later reads as recordable in r5's end state."""
        order = []
        for _, s, _, _ in self.calls:
            if not order or order[-1] != s:
                self.assertNotIn(s, order, 'the walk returned to %r' % (s,))
                order.append(s)
        self.assertEqual(order[0], rec.START)

    def test_harness_labels_are_the_chains(self):
        """p65: rec.HARNESS is closed and exact: read-only, and the labels
        the chain meets, no more. The scan's file names are nfs7_recorded's;
        each file's set is START, the states the walk met (also the list's
        states) or the chain's steps."""
        import nfs7_fakescan
        self.assertEqual(nfs7_fakescan.HARNESS_FILES, rec.HARNESS_FILES)
        self.assertIsInstance(rec.HARNESS, types.MappingProxyType)
        self.assertIsInstance(rec.HARNESS_SETS, types.MappingProxyType)
        met = {s for _, s, _, _ in self.calls if s is not None} - {rec.START}
        listed = {k[1] for k in self.listed} - {rec.START}
        steps = {n for n, _, _ in self.steps}
        self.assertEqual(set(rec.STATE_LABELS), met)
        self.assertEqual(set(rec.STATE_LABELS), listed)
        self.assertEqual(set(rec.STEP_LABELS), steps)
        self.assertEqual(set(rec.HARNESS), {rec.START} | met | steps)
        self.assertEqual(dict(rec.HARNESS_SETS), {'start': {rec.START}, 'state': {rec.START} | met, 'step': steps})

    def test_assumed_snapshots_are_listed(self):
        """fx.snapshot_after_stop is ASSUMED: after r5's end (every state an
        apply makes, the stop included) no f3 snapshot read is served from a
        recording, and each is on the shrink-only list."""
        self.assertIn('snapshot_after_stop', fx.ASSUMED_HELPERS)
        after = [(n, s, e, a) for n, s, e, a in self.calls if s != rec.START and e['host'] == 'f3'
                 and (e['stdin'] or '').startswith("heredoc:echo '== vm list'")]
        self.assertTrue([1 for _, s, _, _ in after if 'stop-rocky' in s], 'no snapshot read after the stop')
        self.assertEqual([(n, s) for n, s, _, a in after if a is not None], [])
        self.assertEqual([key(*list_row(n, s, e)) for n, s, e, _ in after
                          if key(*list_row(n, s, e)) not in self.listed], [])

    def test_no_listed_command_has_a_recording(self):
        """An entry the chain now answers from a recording, or no longer sends, must leave the list."""
        table = rec.answers()
        sent = {(list_row(n, s, e)[0], s, list_row(n, s, e)[1].split('\t')[3], e['cmd']): a
                for n, s, e, a in self.calls}
        recorded = sorted(r for k, r in self.listed.items() if k in sent and sent[k] is not None)
        self.assertEqual(recorded, [], 'listed but recorded now: remove them (HFS_NFS7_WRITE_UNRECORDED=1)')
        stale = sorted(r for k, r in self.listed.items() if k not in sent)
        self.assertEqual(stale, [], 'listed but no longer sent: regenerate the list')
        self.assertTrue(table)

    def test_new_lifetimes_after_an_old_heartbeat(self):
        """Task n65 (observer): the chain's own nfs7-serve.sh calls for w6,
        W4 to W7 in the order the walk sent them, replayed against the real
        tool and dead-man (test_nfs7_tools.Serve's fake f3). Before each call
        that stops or starts a lifetime, the heartbeat is 195 s old (W6.5 to
        W7's umnt, mnt, stop --g8, umnt without a watch tick) and a dead-man
        tick is held right after its heartbeat read (the held-tick fake; no
        sleeps decide the order). Each new lifetime gets no SIGUSR1, and no
        lifetime starts that the calls did not start (no refuse-all)."""
        calls = [e['cmd'].split(' -- ', 1)[1].split() for n, _, e, _ in self.calls
                 if n in ('W4 apply', 'W6 apply', 'W7 apply') and e['stdin'] == 'nfs7-serve.sh'
                 and ' -- ' in e['cmd'] and '--apply' in e['cmd'].split() and '--name w6 ' in e['cmd'] + ' ']
        self.assertEqual([c[0] for c in calls].count('start'), 5, calls)  # W6's lives and W7's
        srv = T.Serve('test_volume_init')
        srv.setUp()
        self.addCleanup(srv.doCleanups)
        srv.r.text = srv.r.text.replace('\nG8_S=2\n', '\nG8_S=30\n')  # f3's: the window releases well within it
        (srv.rundir / 'bin/nfs7-serve.sh').write_text(srv.r.text)
        modes, done = [], []
        for c in calls:
            act, extra = c[0], [a for i, a in enumerate(c[1:], 1)
                                if a not in ('--run', '--name', '--apply', '--bin-sha') and c[i - 1] not in ('--run', '--name', '--bin-sha')]
            done.append(' '.join([act] + extra))
            if act == 'volume-init':
                srv.init()
                continue
            if act not in ('start', 'stop', 'release'):
                self.assertEqual(srv.sv(act, '--apply', *extra).returncode, 0, done)
                continue
            (srv.vol / 'heartbeat').write_text('%d\n' % (int(time.time()) - 195))
            srv.during_held_tick(act, '--apply', *extra, need_tick=False)
            if act == 'start' or set(extra) & {'--restart', '--then-refuse-all'}:
                modes.append('refuse-all' if set(extra) & {'--refuse-all', '--then-refuse-all'} else 'run')
                pid = (srv.vol / ('life-%d/server.pid' % len(modes))).read_text().strip()
                self.assertNotIn('USR1 %s\n' % pid, srv.log(), 'the dead-man failed the new lifetime after: %s' % done)
            lives = sorted(srv.vol.glob('life-*'), key=lambda d: int(d.name[5:]))
            self.assertEqual([(d / 'mode').read_text().strip() for d in lives], modes,
                             'a lifetime the calls did not start, after: %s' % done)
        self.assertEqual(modes, ['run', 'run', 'refuse-all', 'run', 'run', 'run'])

    def test_the_list_only_shrinks(self):
        """Checked like tools/docs/oversized-docs.txt: never more entries than
        the base revision. One exception, by name (task a55, fill r8): a tool
        in NEW_TOOLS, which the base revision does not have, may bring its own
        entries, at most as many as stated here. Every other entry, of a tool
        the base has or of none, is counted as before. Once the base has the
        tool's entries, the exception has no effect."""
        rev, base = base_list()
        if base is None:
            self.assertTrue(LIST.exists())  # the list is new at this revision
            return
        def split(entries):
            new = {t: [k for k in entries if k[2].split('@')[0] == t] for t in NEW_TOOLS
                   if not [k for k in base if k[2].split('@')[0] == t]}
            return len(entries) - sum(map(len, new.values())), new
        named = lambda k: (k[0], k[1], k[2].split('@')[0], ' '.join(k[3].split()))
        lost = [k for k in self.listed if named(k) in LOST_RECORDINGS and named(k) not in set(map(named, base))]
        self.assertLessEqual(len(lost), len(LOST_RECORDINGS))
        old, new = split({k: r for k, r in self.listed.items() if k not in lost})
        self.assertLessEqual(old, len(base), 'the list grew against %s' % rev)
        for tool, keys in new.items():
            self.assertLessEqual(len(keys), NEW_TOOLS[tool], '%s sends more unrecorded commands than allowed' % tool)


if __name__ == '__main__':
    unittest.main()
