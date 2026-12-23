"""Recorded host answers for the NFS7 whole-chain test (B7, observer condition).

Each answer is one command a tool sent to a host, with what the host printed
and its exit status, taken from a committed recording and nothing else. An
answer holds for one host state only: the state the recording read. The
chain test (test_nfs7_chain.py) runs undo-w3 and the window W0-W9 and the
rollback in order, and looks up every command sent to f3, Rocky and the
guest by (host, state, command line, stdin and its SHA-256). A command with
no answer here is unrecorded: the test lists it, with its exact command
line, in testdata/nfs7-unrecorded.txt, and fails.

States: START is r5's end state as the r6-undo dry run read it
(docs/lab/results/20261219-nfs7-r6-undo/, 2026-12-19): r5's W3 and W5b
still in place. No other state has a recording yet; every state after the
first apply is its own and starts empty.

Rules for an answer here:
- the source file and the lines taken are named;
- a remote tool's answer holds only for the tool SHA-256 the recording ran
  (artifacts.txt), or for a version that is the same byte for byte outside
  the functions of NOT_RUN, which no recorded action runs; a heredoc's only for the heredoc text of the driver at
  the recorded commit;
- the exit status is the recorded one; where a log shows only that the
  driver went on, the driver's own rule for going on is named.

Mined and not taken (B7 follow-up, 2026-12-19): r3's and r5's windows
(W1-W5b, rollback) and the W0 fills r2-r5 hold no exact answer for a listed
command, for these reasons:
- 470 of the 511 entries cannot match any earlier log. Their command line
  names the chain's own runs, or their stdin tool changed since (nfs7-rocky.sh,
  nfs7-net.sh, nfs7-serve.sh and the preflight heredocs), or they are an
  apply or a vms.sh action.
- 41 entries are blocked by the host state alone: who, true, uname -r,
  ip -br link, the iormesh check, the f3 snapshot heredoc (unchanged since
  r5), the zrepl dump, test -e PINNED, the devices line, and guest true and
  uname -a. r3 and r5 logged exact outputs of some of them at the same step,
  for example W1b-admission.txt, W2-after.txt, W5b-admission.txt,
  W2-iormesh.txt, W5b-links.txt and W5/uname.txt. Those runs were in another
  host state: their own leftovers, no undo-w3, no nm-private. The chain's
  states after undo-w3's apply were never reached on the lab.
- undo-w3-components.txt's lines after "rc=0" in section 1 are not raw
  output of rocky-iormesh-check.sh (it never prints "12 programs").
"""
from pathlib import Path
from types import MappingProxyType
import hashlib
import re
import subprocess

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
UNDO_EV = REPO / 'docs/lab/results/20261219-nfs7-r6-undo'
R5 = 'nfs7-20261218-r5'
START = 'r5 end (r6-undo dry run, 2026-12-19)'
HOSTS = {'f3': 'f3', 'root@rocky.lan': 'Rocky', 'root@172.31.253.11': 'guest'}

# --- The chain harness's bookkeeping (p65: closed by content; nfs7_fakescan) --
#
# test_nfs7_chain keeps three files in $T/harness/: start (the state the
# answers above were recorded in), state (the hosts' state now) and step (the
# step being run). Each file has its own fixed set (HARNESS_SETS): start
# holds START; state START or a state an apply makes; step a step label of
# the chain. HARNESS is their union, read-only; test_nfs7_chain checks that
# it is exactly what the chain meets. Only harness_write and harness_read
# touch the directory. Both refuse another name or a value outside the
# file's set, and harness_read stops a fake loudly on anything else found
# there. nfs7_fakescan reports every other harness path, every harness_write
# whose value is not HARNESS[...] or START, and every label that reaches
# output. The limit: a reader that hides the path from the scan and does
# not use harness_read has no run-time check (the scan guards against
# mistakes, not an attacker).
HARNESS_FILES = ('start', 'state', 'step')
CHAIN_RUNS = ('nfs7-20261219-r6', 'nfs7-20261219-r7')    # undo-w3's run, then the window's
STEP_NAMES = ('undo-w3', 'W0', 'W1', 'W1a', 'W1b', 'W2', 'W3', 'W4', 'W5', 'W5b', 'W5c', 'W6', 'W7', 'W8', 'W9',
              'rollback')
# The states an apply makes: the step, and what changed first (a tool's
# action or a vms.sh approved action). testdata/nfs7-unrecorded.txt names the
# same states (test_nfs7_chain checks it).
STATE_CHANGES = (
    ('undo-w3', 'vms.sh stop-rocky'), ('W1', 'nfs7-rocky.sh prep-packages'), ('W1a', 'nfs7-net.sh switch-apply'),
    ('W1b', 'vms.sh stop-rocky'), ('W2', 'vms.sh stop-rocky'), ('W3', 'nfs7-net.sh nic-apply'),
    ('W4', 'nfs7-serve.sh volume-init'), ('W5', 'vms.sh start-guest0'), ('W5b', 'vms.sh start-rocky'),
    ('W5c', 'nfs7-rocky.sh prep-net'), ('W6', 'nfs7-client.sh ns-up'), ('W7', 'nfs7-client.sh ns-up'),
    ('W8', 'nfs7-client.sh ns-up'), ('W9', 'nfs7-serve.sh stop'), ('rollback', 'nfs7-serve.sh stop'))
STEP_LABELS = tuple(['plan ' + r for r in CHAIN_RUNS] + ['W0']
                    + [n + m for n in STEP_NAMES if n != 'W0' for m in (' dry run', ' apply')])
STATE_LABELS = tuple('in %s apply, from %s on' % c for c in STATE_CHANGES)
HARNESS_SETS = MappingProxyType({'start': frozenset((START,)), 'state': frozenset((START,) + STATE_LABELS),
                                 'step': frozenset(STEP_LABELS)})
HARNESS = MappingProxyType({v: v for v in (START,) + STATE_LABELS + STEP_LABELS})


def _harness_file(t, name):
    if name not in HARNESS_FILES:
        raise SystemExit('nfs7 harness: %r is not one of %s' % (name, ', '.join(HARNESS_FILES)))
    return Path(t) / 'harness' / name


def _is_label(name, value):
    return isinstance(value, str) and HARNESS.get(value) == value and value in HARNESS_SETS[name]


def harness_write(t, name, value):
    """Write VALUE, a label of HARNESS_SETS[NAME], to $T/harness/NAME."""
    p = _harness_file(t, name)
    if not _is_label(name, value):
        raise SystemExit('nfs7 harness: %r is not a label of nfs7_recorded.HARNESS for %s' % (value, name))
    p.parent.mkdir(exist_ok=True)
    p.write_text(value)


def harness_read(t, name):
    """$T/harness/NAME's label, or None if there is none. Anything else
    there stops the caller loudly (a fake exits with the message)."""
    p = _harness_file(t, name)
    if not p.exists():
        return None
    value = p.read_text()
    if not _is_label(name, value):
        raise SystemExit('nfs7 harness: %s holds %r, not a label of nfs7_recorded.HARNESS for %s'
                         % (p, value[:80], name))
    return value


def check_stopped_snapshot(t):
    """In the chain, the stopped snapshot a stop copies into place is
    fx.snapshot_after_stop(snap-running), the one ASSUMED helper; any other
    content stops the caller (vms.sh's fake) loudly."""
    import nfs7_fixtures as fx
    t = Path(t)
    if (t / 'snap-stopped').read_text() != fx.snapshot_after_stop((t / 'snap-running').read_text()):
        raise SystemExit('nfs7 harness: snap-stopped is not fx.snapshot_after_stop(snap-running) (fx.ASSUMED_HELPERS)')


def sha(data):
    return hashlib.sha256(data if isinstance(data, bytes) else data.encode()).hexdigest()


def norm(cmd):
    """A command line with runs of blanks as one (safe_args ends in a blank)."""
    return ' '.join(cmd.split())


def _ev(name):
    return (UNDO_EV / name).read_text()


def tool_shas():
    """artifacts.txt: the tool SHA-256s the r6-undo dry run ran."""
    out = {}
    for l in _ev('artifacts.txt').splitlines():
        m = re.fullmatch(r'(\S+\.(?:sh|py)) ([0-9a-f]{64})', l)
        if m:
            out[m.group(1)] = m.group(2)
    return out


def recorded_commit():
    """The driver's commit the r6-undo dry run ran (README: main `...`)."""
    return re.search(r'main `([0-9a-f]{7,40})`', _ev('README.md')).group(1)


def heredoc(script, func):
    """The heredoc FUNC of SCRIPT sends on stdin, as bash sends it."""
    m = re.search(r"(?ms)^%s\(\) \{\n.*?<<'(\w+)'\n(.*?\n)\1\n" % re.escape(func), script)
    return m.group(2)


def _then(tool):
    """TOOL as the recording ran it."""
    # safe.directory: the non-root run (setpriv nobody) reads a checkout it
    # does not own; this one git read trusts it (test_nfs7_keep.GIT_ENV).
    text = subprocess.run(['git', '-c', 'safe.directory=' + str(REPO), '-C', str(REPO), 'show',
                           '%s:tools/lab/%s' % (recorded_commit(), tool)],
                          capture_output=True, check=True).stdout
    if sha(text) != tool_shas()[tool]:
        raise AssertionError('the recorded commit does not hold the recorded %s' % tool)
    return text.decode()


# Functions of nfs7-rocky.sh that only `prep-net` runs, never the recorded
# pin-check, lan-check and boot-check (fill r7 changed its table and probe),
# and the one newer version whose difference was reviewed to be only that.
# Task pc5 changed pin-check itself (a zombie holds no mount namespace) and
# gave the tool its dry-run line: r5's recorded answers belong to 2b423fa7
# and stay here as its history, but no longer to the tool; rocky_sha(now)
# gives the recorded SHA-256, so the current tool has no recorded answer.
NOT_RUN = ('nft_file', 'prep_net_table', 'prep_net_verify')
CARRIED = '2b423fa7bca56f90b2186237c2b2d2bf74ac4c27b4a13fe3b9e81ec86c7f7cf1'


def without(script, funcs):
    """SCRIPT without FUNCS and the comments right above them; each is defined
    once and named, outside FUNCS and comments, only in prep_net, else
    AssertionError (then nothing is carried over). A function ends at a line
    "}" with a blank line after it: the first table held a line "}" too."""
    for f in funcs:
        script, n = re.subn(r'(?ms)(?:^#[^\n]*\n)*^%s\(\) \{\n.*?^\}\n(?=\n|\Z)' % re.escape(f), '', script)
        if n != 1:
            raise AssertionError('%s is defined %d times' % (f, n))
    others = re.sub(r'(?m)^\s*#.*\n', '', re.sub(r'(?ms)^prep_net\(\) \{\n.*?^\}\n', '', script))
    for f in funcs:
        if re.search(r'\b%s\b' % re.escape(f), others):
            raise AssertionError('%s is used outside prep_net' % f)
    return script


def rocky_sha(now):
    """The nfs7-rocky.sh SHA-256 the recorded answers hold for: that of NOW
    if it is CARRIED and equals the recorded version outside NOT_RUN, else
    the recorded one (NOW then has no answer, and the chain test fails)."""
    if sha(now) == CARRIED and without(now, NOT_RUN) == without(_then('nfs7-rocky.sh'), NOT_RUN):
        return sha(now)
    return tool_shas()['nfs7-rocky.sh']


def _components(n):
    """Section N of undo-w3-components.txt (its lines, header dropped)."""
    text = _ev('undo-w3-components.txt')
    parts = re.split(r'(?m)^## (\d+)\. .*\n', text)
    return parts[parts.index(str(n)) + 1].splitlines()


def answers():
    """Every recorded answer: dicts host, cmd, kind, sha, out, rc, source.
    All were recorded in START; the state label is harness bookkeeping
    (harness_write's start), never part of an answer (nfs7_fakescan)."""
    rocky = rocky_sha((HERE / 'nfs7-rocky.sh').read_text())
    out = []

    def add(host, cmd, kind, data_sha, text, rc, source):
        out.append({'host': host, 'cmd': norm(cmd), 'kind': kind, 'sha': data_sha,
                    'out': text, 'rc': rc, 'source': source})

    snap = heredoc(_then('nfs7-window.sh'), 'f3_snapshot')
    add('f3', 'doas -n /bin/sh -s', 'heredoc', sha(snap), _ev('pin-snapshot.txt'), 0,
        "pin-snapshot.txt: pin_state's f3_snapshot (heredoc of %s)" % recorded_commit())
    add('Rocky', 'bash -s -- pin-check --run %s' % R5, 'nfs7-rocky.sh', rocky,
        _ev('pin-check.log'), 0,
        'pin-check.log; rc 0: pin_state says clear only on rc 0, and undo-w3.log goes on past the pin')
    repl = _ev('replication.txt').splitlines()
    add('f3', 'doas -n zrepl status --mode dump', None, None,
        ''.join(l + '\n' for l in repl[1:repl.index('repl_done rc=0')]), 0,
        'replication.txt: the dump before "repl_done rc=0"')
    c4 = _components(4)
    lan_rc = next(i for i, l in enumerate(c4) if l.startswith('lan-check rc='))
    boot_rc = next(i for i, l in enumerate(c4) if l.startswith('boot-check rc='))
    # lan-check printed one line (the one before its rc); boot-check printed
    # every line between the two rc lines. The initramfs lines are lsinitrd's.
    for action, first, last in (('lan-check', lan_rc - 1, lan_rc), ('boot-check', lan_rc + 1, boot_rc)):
        add('Rocky', 'bash -s -- %s --run %s' % (action, R5), 'nfs7-rocky.sh', rocky,
            ''.join(l + '\n' for l in c4[first:last]), int(c4[last].split('=')[1]),
            'undo-w3-components.txt section 4 (%s)' % action)
    return out


def lookup(table, host, state, cmd, kind, data_sha):
    """The recorded answer for one call, or None."""
    for a in table:
        if state != START or (a['host'], a['cmd']) != (host, norm(cmd)):
            continue
        if a['kind'] is None and kind is None:
            return a
        if a['kind'] is not None and a['sha'] == data_sha:
            return a
    return None
