"""old_workspaces_log.py: the log of the supervisor and its daemon in the window of docs/lab/Old-workspaces-pair.md.

EXPECTED names every line that belongs there, and in which steps. Any other line is a finding, whatever its
level: an ERROR of the journal, a WARN of a marker, a panic, and also an INFO that nobody thought of. If such
a line turns out to be harmless, name it here with its reason and judge the same evidence again.
The programs' messages are in internal/daemoncli (supervise*.go, nfscsi.go, nfsserve.go, oldremoval.go) and
internal/fsservice (disk_reserve.go, the watch of the disk).
"""
import datetime
import json
import re

DAY = r'\d{4}/\d\d/\d\d \d\d:\d\d:\d\d '


def slog(level, message, more=''):
    """A JSON line of slog; more is what must follow the message."""
    return re.compile(r'\{"time":"[^"]+","level":"%s","msg":"%s"%s' % (level, message, more or r'(?:,.*)?\}'))


def plain(text):
    return re.compile(DAY + text)


REMOVED = plain(r'INFO removed a workspace of an earlier start volume=\S+ workspace=(\S+) marker=([A-Z]+) files=\d+ bytes=\d+')
STAYS = plain(r'INFO a workspace of an earlier start stays volume=\S+ workspace=(\S+) reason="it did not stop cleanly: evidence [^"]*"')
NO_ROOM = re.compile(r'^homelabfs: .*With remove_old_workspaces \d+ workspaces of earlier starts were removed before that')
SERVES = slog('INFO', 'the daemon serves the export under supervision')
ASKED = slog('INFO', '(?:restarting the daemon|starting the daemon on an operator\'s request)')
ANY = None
REFUSING = ('kill', 'held')            # where the supervisor comes to refuse-all
FROM_REFUSING = ('kill', 'freed')      # where SIGHUP finds it refusing
STOPPING = ('clean-1', 'clean-2', 'clean-3', 'clean-4', 'snapshot', 'held')
STARTING = ('begin', 'clean-1', 'clean-2', 'clean-3', 'kill', 'clean-4', 'snapshot', 'freed')
# (what it is, its form, the steps that may have it; ANY also between two steps)
EXPECTED = (
    ('the planned restart begins', slog('INFO', 'restarting the daemon', r'\}'), STOPPING),
    ('the front end stops', slog('INFO', 'stopping NFS front end', r',"reason":"context canceled"\}'), STOPPING + ('end',)),
    ('it has closed, and leaks nothing', slog('INFO', 'NFS front end closed', r',"leaked_references":0\}'), STOPPING + ('end',)),
    ('the reserve at the start', plain(r'fsservice: start: disk reserve \d+ bytes, \d+ are free, \d+ are left to grow'), STARTING),
    ('the front end is there, after a clean stop', slog('INFO', 'disposable NFS front end ready under CSI publication', r',.*"read_only":false,.*"last_stop":"clean",.*\}'),
     ('clean-1', 'clean-2', 'clean-3', 'clean-4', 'snapshot', 'freed')),
    # "killed" is also what it says of a volume that never ran, and after refuse-all.
    ('the front end is there, not after a clean stop', slog('INFO', 'disposable NFS front end ready under CSI publication', r',.*"read_only":false,.*"last_stop":"killed",.*\}'),
     ('begin', 'kill', 'freed')),
    ('the supervisor sees it serve', SERVES, STARTING),
    ('the stage of before serves again', slog('INFO', 'CSI stage readopted; the export serves'), ANY),
    ('an old workspace went', REMOVED, STARTING),
    ('the evidence of the kill stays', STAYS, ('kill',)),
    ('the volume gets full, as it should', plain(r'fsservice: the disk is short of space: \d+ bytes are free and a command that grows the volume must leave \d+; '
                                                 r'until then such commands get NO_SPACE, and reads and removes go on'), ANY),
    ('and has room again', plain(r'fsservice: the disk has room again: \d+ bytes are free'), ANY),
    ('refuse-all answers', slog('WARN', 'NFS refuse-all front end ready: no volume opened, every volume call answers NFS3ERR_IO'), REFUSING),
    ('after the kill', slog('ERROR', r'the export is not served: [^"]*', r',"reason":"the daemon exited: signal: killed"\}'), ('kill',)),
    ('after the refused start', slog('ERROR', r'the export is not served: [^"]*', r',"reason":"the daemon exited: exit status 1"\}'), ('held',)),
    ('why that start was refused', NO_ROOM, ('held',)),
    ('the host API while it refuses', slog('INFO', 'the host API answers Status, Unpublish and Unstage while the export refuses'), REFUSING),
    ('refuse-all ends', slog('INFO', 'stopping NFS refuse-all front end', r',"reason":"context canceled"\}'), FROM_REFUSING),
    ('the start that was asked for', slog('INFO', "starting the daemon on an operator's request"), FROM_REFUSING),
    ('the supervisor ends', slog('INFO', 'export supervisor stopped; no stage is recorded and nothing answers now', r'\}'), ('end',)),
)
ONCE = {'the supervisor ends': ('end',), 'the supervisor sees it serve': STARTING, 'the planned restart begins': STOPPING}
ETCD = (
    re.compile(r'=== RUN   TestGuestVMLab'), re.compile(r'LAB \{"role":"etcd".*\}'), re.compile(r'--- PASS: TestGuestVMLab \(.*\)'), re.compile('PASS'),
    # Its own listeners closing at the end.
    re.compile(r'\{"level":"error",.*"msg":"setting up serving from embedded etcd failed\.","error":"(?:http: Server closed|[^"]*use of closed network connection)".*\}'),
)
MOST = 5  # lines of one kind of finding that are printed: a panic has hundreds


def names(line, step):
    """What the line is, or None if it is not expected in this step (None: between two steps)."""
    for name, form, steps in EXPECTED:
        if form.fullmatch(line) if form is not NO_ROOM else form.search(line):
            if steps is ANY or step in steps:
                return name
    return None


def whole(lines, parts):
    """The findings of the whole log, of which parts, (step, its lines), are pieces in this order."""
    at, all_lines = 0, []
    for step, part in parts:
        if not part:
            continue
        found = next((i for i in range(at, len(lines) - len(part) + 1) if lines[i:i + len(part)] == part), None)
        if found is None:
            yield '%s: its part of the log is not in supervise.log' % step
            return
        all_lines += [(None, x) for x in lines[at:found]] + [(step, x) for x in part]
        at = found + len(part)
    all_lines += [(None, x) for x in lines[at:]]
    odd = [(step or 'between two steps', x) for step, x in all_lines if names(x, step) is None]
    for step, line in odd[:MOST]:
        yield '%s: a line of the log that nobody expected there: %s' % (step, line[:300])
    if len(odd) > MOST:
        yield 'supervise.log: %d more lines that nobody expected' % (len(odd) - MOST)
    for name, steps in ONCE.items():
        for step in steps:
            if [names(x, step) for s, x in all_lines if s == step].count(name) != 1:
                yield '%s: the log does not say once: %s' % (step, name)


def etcd(lines):
    odd = [x for x in lines if not any(form.fullmatch(x) for form in ETCD)]
    for line in odd[:MOST]:
        yield 'etcd.log: a line that nobody expected: %s' % line[:300]
    if lines[-1:] != ['PASS'] or sum(x.startswith('LAB ') for x in lines) != 1:
        yield 'etcd.log: the claim store did not begin once and end cleanly'


def removed(lines, before_serving=False):
    """{workspace: marker} of what the log says went; before_serving: before the new daemon served."""
    found = {}
    for line in lines:
        if before_serving and SERVES.fullmatch(line):
            break
        m = REMOVED.fullmatch(line)
        if m:
            found[m[1]] = m[2]
    return found


def stays(lines):
    return [m[1] for m in map(STAYS.fullmatch, lines) if m]


def took(lines):
    """Seconds from the supervisor's restart to its word that the daemon serves, by its own clock; None without both."""
    times = []
    for form in (ASKED, SERVES):
        stamp = next((json.loads(x)['time'] for x in lines if form.fullmatch(x)), None)
        if stamp is None:
            return None
        whole_, _, part = stamp.partition('.')
        moment = datetime.datetime.strptime(whole_[:19], '%Y-%m-%dT%H:%M:%S')
        times.append(moment.timestamp() + float('0.' + (re.match(r'\d*', part)[0] or '0')))
    return round(times[1] - times[0], 3)
