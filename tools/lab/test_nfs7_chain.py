"""The whole NFS7 chain from r5's recorded end state (B7, observer condition).

In order, each step's dry run and then its apply:
- undo-w3 --from r5, in its own run (nfs7-20261219-r6);
- the window in the next run (nfs7-20261219-r7): W0, W1, W1b, W2, W3, W4,
  W5, W5b, W5c, W6, W7, W8, W9 (cleanup);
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
import unittest

import nfs7_fixtures as fx
import nfs7_recorded as rec
import test_nfs7_keep as K
import test_nfs7_window as W

REPO = W.HERE.parent.parent
UNDO, WIN, R5 = 'nfs7-20261219-r6', 'nfs7-20261219-r7', fx.R5
LIST = W.HERE / 'testdata/nfs7-unrecorded.txt'
GIT_KEYS = {k: v for k, v in K.GIT_ENV.items() if k.startswith('GIT_CONFIG_')}
SSH_HOST = {'f3': 'f3', 'Rocky': 'root@rocky.lan', 'guest': 'root@172.31.253.11'}
SNAP = (rec.UNDO_EV / 'pin-snapshot.txt').read_text()
SNAP_STOPPED = re.sub(r'Running \(\d+\)', 'Stopped', SNAP).replace('== vmm\nrocky\n', '== vmm\n')
WINDOW_STEPS = ['W1', 'W1b', 'W2', 'W3', 'W4', 'W5', 'W5b', 'W5c', 'W6', 'W7', 'W8']


def read_only(e):
    """W.read_only, with W3's second-copy read for any run."""
    return W.read_only(e) or (e['stdin'] is None and re.fullmatch(
        r'doas -n cat /var/tmp/hfs-nfs7-keep/nfs7-\d{8}-r\d+/rocky\.conf\.before', e['cmd']) is not None)


def walk():
    """Run the chain once. Returns the steps [(name, rc, output tail)] and
    the calls [(step, state, entry, answer or None)]."""
    h = W.Hosts(unittest.TestCase().addCleanup)
    h.env.update(GIT_KEYS, REPODIR=str(REPO))
    table = rec.answers(dict(os.environ, **GIT_KEYS))
    for a in table:
        a['host'] = SSH_HOST[a['host']]
    (h.t / 'recorded.json').write_text(json.dumps(table))
    (h.t / 'snap-running').write_text(SNAP)
    (h.t / 'snap-stopped').write_text(SNAP_STOPPED)
    (h.t / 'f3pre').write_text(fx.render(fx.f3_r5_end()))
    (h.t / 'rpre').write_text(fx.render(fx.rocky_r5_end()))
    h.world('running')
    e_undo, e_win = h.t / 'e-undo', h.t / 'e-win'
    (h.t / 'rec-state').write_text(rec.START)
    steps, calls = [], []

    def main(name, e, run, *args):
        # The hosts' state moves at each change (FAKE_SSH, FAKE_VMS); each call carries the state it met.
        (h.t / 'rec-step').write_text(name)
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
    return steps, calls


def unrecorded(calls):
    """The unrecorded calls, once each, per host: by state (in the order the
    chain met them), then sorted, so poll timing never reorders the list."""
    seen, rows, order = set(), {}, []
    for step, state, e, answer in calls:
        if state not in order:
            order.append(state)
        if answer is not None:
            continue
        host = {'local': 'workstation (vms.sh; its own ssh to f3 is not seen: vms.sh is replaced)'}.get(
            e['host'], rec.HOSTS.get(e['host'], e['host']))
        stdin = '-' if e['stdin'] is None else '%s@%s' % (e['stdin'], (e.get('sha') or '')[:12])
        key = (host, state, stdin, e['cmd'])
        if key in seen:
            continue
        seen.add(key)
        mode = 'read-only' if read_only(e) else 'changes'
        rows.setdefault(host, []).append((state, '%s\t%s\t%s\t%s\t%s' % (state, step, mode, stdin, e['cmd'])))
    return {h: [l for _, l in sorted(v, key=lambda r: (order.index(r[0]), r[1]))] for h, v in rows.items()}


def render_list(by_host):
    lines = ['# NFS7 whole chain (test_nfs7_chain.py): commands sent to a host with no recorded answer.',
             '# Generated with HFS_NFS7_WRITE_UNRECORDED=1; do not edit. Columns, tab-separated:',
             '# host state | first step | read-only or changes | stdin (tool or heredoc @ SHA-256 prefix) | exact command line',
             '# Only "%s" has recordings so far; a later state exists only after an apply.' % rec.START, '']
    for host in sorted(by_host):
        lines += ['## %s (%d)' % (host, len(by_host[host]))] + by_host[host] + ['']
    return '\n'.join(lines)


class Chain(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.steps, cls.calls = walk()
        cls.by_host = unrecorded(cls.calls)
        if os.environ.get('HFS_NFS7_WRITE_UNRECORDED') == '1':
            LIST.parent.mkdir(exist_ok=True)
            LIST.write_text(render_list(cls.by_host))

    def test_the_chain_runs_in_order(self):
        """Every step's dry run and apply pass (recorded answers, else the stand-ins)."""
        names = [n for n, _, _ in self.steps]
        self.assertEqual(names[2:4], ['undo-w3 dry run', 'undo-w3 apply'])
        self.assertEqual(names[-2:], ['rollback dry run', 'rollback apply'])
        bad = [(n, rc, out) for n, rc, out in self.steps if rc != 0]
        self.assertEqual(bad, [])

    def test_recorded_answers_are_served(self):
        """At r5's end, the recorded snapshot, zrepl dump and pin-check answer."""
        used = {(a['host'], a['cmd']) for _, state, _, a in self.calls if a is not None}
        self.assertIn(('f3', 'doas -n /bin/sh -s'), used)
        self.assertIn(('root@rocky.lan', 'bash -s -- pin-check --run %s' % R5), used)
        self.assertIn(('f3', 'doas -n zrepl status --mode dump'), used)
        dry = [s for s in self.steps if s[0] == 'undo-w3 dry run'][0]
        self.assertIn('RESULT PASS undo-w3', dry[2])

    def test_unrecorded_list_is_current(self):
        self.assertTrue(LIST.exists(), 'run with HFS_NFS7_WRITE_UNRECORDED=1 to write %s' % LIST)
        self.assertEqual(LIST.read_text(), render_list(self.by_host))

    def test_every_command_is_recorded(self):
        """Fails until the operator's recordings answer every listed command."""
        counts = {h: len(v) for h, v in self.by_host.items()}
        self.assertEqual(counts, {}, 'unrecorded commands per host, listed in %s' % LIST.relative_to(REPO))


if __name__ == '__main__':
    unittest.main()
