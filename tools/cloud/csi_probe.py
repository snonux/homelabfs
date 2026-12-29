"""K1 of task 8m5: a pod with a liveness probe on the mount, while the daemon is killed and started again by its
supervisor (nfs_restart_after_kill). Two cases of docs/design/Canary-plan/10-csi-cases.md; csi_cases.py runs them.

The key is on only in the config of rwo-a at csi-h1 and only during the case. A case that fails
leaves it as it is, like everything else; csi_vms.py tidy takes it away.
"""
import calendar
import json
import re
import time

import csi_pods as pods
import csi_vms
from csi_lab import WORKERS, LabError, host_of, until

W1 = WORKERS[1]
POD = 'probe'
KEY, READY = 'nfs_restart_after_kill', 'nfs_ready_timeout_ms'
READY_MS = 120000  # with a longer limit for a start the supervisor never restarts (restartable in supervise_verdict.go)
PROBE_S, PROBES = 10, 3  # kubelet ends the container after three failures in a row, each up to 10 s
QUICK = 20  # seconds: a gap below this cannot hold three failed probes
RESTARTS = 'restarting the daemon by itself, once'
# O_DIRECT: the data comes from the server, never from the page cache. /tmp is the container's own.
PROBE = {'exec': {'command': ['sh', '-c', 'echo "begin $(date +%s)" >>/tmp/probes; dd if=$DIRS/probe-$NAME of=/dev/null bs=4096 count=1 iflag=direct 2>/dev/null && echo "good $(date +%s)" >>/tmp/probes']},
         'periodSeconds': PROBE_S, 'timeoutSeconds': PROBE_S, 'failureThreshold': PROBES}
WRITER = 'echo up >$DIRS/probe-$NAME\n' + pods.WRITER
IO = re.compile(r'input/output error|I/O error', re.I)  # of dd in C, of the container runtime in Go
FAULT = re.compile(r'BUG:|Oops|Kernel panic|general protection|WARNING: |corruption|Out of memory|refcount_t|Killed process')
SLOW = re.compile(r'soft lockup|hard LOCKUP|rcu.*(?:stall|starved)|hrtimer: interrupt took|clocksource', re.I)  # a starved emulated CPU makes these by itself
HUNG = re.compile(r'task (\S+):\d+ (?:is )?blocked (?:in I/O wait )?for more than (\d+) seconds')


# --- the key ---

def config_of(c):
    return json.loads(c.lab.ssh(host_of(W1), f'cat {c.rwo_a.dir}/config.json'))


def set_key(c, on):
    """Writes the daemon's config with or without the key; the supervisor takes it over at SIGHUP. With the key it waits
    until a restart is allowed, which is when the last verdict is gone."""
    host, v = host_of(W1), c.rwo_a
    config = json.loads(csi_vms.host_config(v, c.lab.state['nodes'][f'{host}/{v.name}'], W1, True))
    if on:
        config |= {KEY: True, READY: READY_MS}
    c.lab.put(host, f'{v.dir}/config.json', json.dumps(config))
    c.hangup(W1, v)
    if on:
        until('one restart is allowed', lambda: c.lab.ssh(host, f'test ! -e {v.dir}/csi/killed.json && echo yes', check=False).stdout, 200)
    c.step(f'{KEY} is {"on" if on else "off"} for {v.name} at {host}, taken over by SIGHUP')


# --- the worker ---

def mark(c, text):
    c.lab.ssh(W1, f'echo "hfs-probe {text}" >/dev/kmsg')


def between(text, first, last):
    """The lines of the kernel log between two marks. A log without both says nothing."""
    lines = text.splitlines()
    at = [[i for i, line in enumerate(lines) if line.endswith(f'hfs-probe {m}')] for m in (first, last)]
    if not at[0] or not at[1]:
        raise LabError('the kernel log has not both marks')
    return lines[at[0][-1] + 1:at[1][-1]]


def kernel(c, uid):
    """The worker's kernel log of the case, kept whole and read for faults. Returns the lines that only say that the
    emulated CPU was starved; with NFS in their trace they are a fault."""
    mark(c, f'end {uid}')
    lines = between(c.lab.ssh(W1, 'journalctl -k -b --no-pager -o short-monotonic'), f'begin {uid}', f'end {uid}')
    (c.dir / 'kernel.txt').write_text('\n'.join([*lines, '']))
    slow = [i for i, line in enumerate(lines) if SLOW.search(line)]
    bad = [line for line in lines if FAULT.search(line) and not SLOW.search(line)]
    bad += [lines[i] for i in slow if re.search(r'nfs|sunrpc|rpc_', ' '.join(lines[i:i + 60]))]
    hung = HUNG.findall('\n'.join(lines))
    traces = sum('Call Trace' in line for line in lines)
    if traces > len(hung) and not slow:
        bad.append(f'{traces} call traces, but {len(hung)} waiting tasks')
    c.want('the kernel log of the case has no fault', not bad, bad[:3] or f'{len(lines)} lines')
    c.step(f'the kernel told of waiting tasks: {", ".join(f"{who} over {s} s" for who, s in hung) or "none"}')
    return [lines[i] for i in slow]


def worker_facts(c):
    boot, panic, after, warnings = c.lab.ssh(W1, 'cat /proc/sys/kernel/random/boot_id; sysctl -n kernel.hung_task_panic kernel.hung_task_timeout_secs kernel.hung_task_warnings').split()
    c.want('kernel.hung_task_panic is 0', panic == '0', panic)
    c.want('the kernel tells of tasks that wait too long', int(after) > 0 and warnings != '0', f'after {after} s, {warnings} times')
    return boot


def mount_line(c):
    """The mount as the kernel has it. M7 is about a hard mount."""
    lines = [x for x in c.lab.ssh(W1, 'cat /proc/1/mounts').splitlines() if f'port={c.rwo_a.port},' in x]
    c.want('the mount is hard, with the options of the driver', lines and all({'hard', 'timeo=600', 'retrans=2'} <= set(x.split()[3].split(',')) for x in lines), lines[0] if lines else 'no mount')


def waiting(c):
    """{thread: program and where} of all that waits in the kernel and is no part of the kernel itself."""
    out = {}
    for line in c.lab.ssh(W1, 'ps -eLo tid=,ppid=,stat=,comm=,wchan:32=').splitlines():
        tid, parent, stat, what = line.split(None, 3)
        if stat.startswith('D') and parent != '2':
            out[tid] = ' '.join(what.split())
    return out


# --- the pod ---

def events(c, uid):
    return json.loads(c.lab.kubectl('-n', c.lab.state['namespace'], 'get', 'events', '-o', 'json', '--field-selector', f'involvedObject.uid={uid}'))['items']


def kubelet_said(c, uid):
    """What kubelet reported for the pod: {reason: count}."""
    out = {}
    for e in events(c, uid):
        out[e['reason']] = out.get(e['reason'], 0) + ((e.get('series') or {}).get('count') or e.get('count') or 1)
    return out


def story(c, uid, since):
    """What kubelet reported after the kill, each with the seconds from it to the first and the last time."""
    def after(at):
        return calendar.timegm(time.strptime(at, '%Y-%m-%dT%H:%M:%SZ')) - since if at else None
    all_ = sorted((after(e.get('firstTimestamp')) or 0, after(e.get('lastTimestamp')), e['reason'], e.get('count') or 1) for e in events(c, uid))
    return ', '.join(f'{what} {n} times from {first} s to {last} s' for first, last, what, n in all_ if last is not None and last >= 0)


def cannot_start(c, uid):
    """Why kubelet could not make the next container."""
    return [e['message'] for e in events(c, uid) if e['reason'] == 'Failed']


def restarts(c):
    return pods.container(c.lab.pod(POD)).get('restartCount', 0)


def probed(c):
    """The probes of the running container: [(begin, end or None)], in the worker's seconds."""
    out = []
    for word, at in (x.split() for x in pods.execute(c.lab, POD, 'cat /tmp/probes').stdout.splitlines()):
        if word == 'begin':
            out.append([int(at), None])
        elif out:
            out[-1][1] = int(at)
    return [tuple(x) for x in out]


def clock(c):
    return int(c.lab.ssh(W1, 'date +%s'))


def begins_with(c, uid, confirmed):
    """The file begins with every line that the first container confirmed, each once and in order. A later container
    counts from 0 again and appends to the same file, so its lines must not answer for a lost one."""
    have = c.from_the_server(W1, POD, f'{uid}.log').split()[:len(confirmed)]
    good = have == [str(n) for n in confirmed]
    c.want('every line that the first container confirmed is in the file, once and in order', confirmed and good, f'{len(confirmed)} lines' if good else f'{have[-3:]} instead of {confirmed[-3:]}')


# --- the cases ---

def begin(c):
    set_key(c, True)
    boot = worker_facts(c)
    pods.create(c.lab, POD, W1, ['rwo-a'], WRITER, PROBE)
    uid = pods.running(c.lab, POD)['metadata']['uid']
    mark(c, f'begin {uid}')
    mount_line(c)
    c.writes_go_on('at first', W1, uid)
    until('two probes were good', lambda: len([1 for _, end in probed(c) if end]) >= 2, 300)
    said = kubelet_said(c, uid)
    c.want('no probe has failed', 'Unhealthy' not in said and restarts(c) == 0, said)
    return uid, c.generations(W1, c.rwo_a), boot


def finish(c, uid, boot):
    """The pod ends by itself, nothing of it stays, and the key goes off again."""
    from csi_cases import Untested
    began = time.monotonic()
    pods.delete(c.lab, POD)
    c.step(f'the pod ended by itself after {int(time.monotonic() - began)} s, without force')
    c.wait_free(c.rwo_a)
    c.no_mount('afterwards', W1, c.rwo_a)
    first = waiting(c)
    time.sleep(10)
    left = {tid: what for tid, what in waiting(c).items() if tid in first}
    c.want('no program waits in the kernel', not left, left or '')
    c.want('the worker did not boot', c.lab.ssh(W1, 'cat /proc/sys/kernel/random/boot_id').strip() == boot)
    slow = kernel(c, uid)
    set_key(c, False)
    if slow:
        raise Untested(f'all is as expected, but the emulated CPU was starved, so the kernel log does not count: {slow[:2]}')


def because(log):
    """Why the supervisor did not restart, from its log."""
    return re.findall(r'"because":"((?:[^"\\]|\\.)*)"', log)[-1:]


def probe_restart(c):
    host = host_of(W1)
    uid, before, boot = begin(c)
    seen, size, old = len(c.lab.supervisor(host, c.rwo_a)), c.lab.log_size(host, c.rwo_a), c.lab.daemon(host, c.rwo_a)
    began, from_ = time.monotonic(), clock(c)
    c.lab.ssh(host, f'kill -9 {old}')
    until('it serves or refuses', lambda: {'serving', 'refusing'} & set(c.supervisor_states(W1, c.rwo_a, seen)), 400, 1)
    gap, to = time.monotonic() - began, clock(c)
    states, log = c.supervisor_states(W1, c.rwo_a, seen), c.lab.log_since(host, c.rwo_a, size)
    c.want('the supervisor started the daemon again by itself, once, and did not refuse', 'refusing' not in states and log.count(RESTARTS) == 1, f'{states} {because(log)}')
    c.want('it is a new daemon', c.lab.daemon(host, c.rwo_a) != old)
    c.step(f'{gap:.0f} s from the kill until it served')
    time.sleep(PROBES * 2 * PROBE_S)  # what kubelet makes of the gap comes after it
    count, said = restarts(c), kubelet_said(c, uid)
    c.step(f'kubelet: {said}, the container was started again {count} times')
    if gap < QUICK:
        c.want('kubelet left the container alone', count == 0 and not said.get('Killing'), said)
    if count == 0:
        runs = probed(c)
        c.step(f'probes that met the gap: {[(b - from_, e and e - from_) for b, e in runs if b <= to and (e is None or e >= from_)]}, in seconds after the kill')
        c.want('probes were good after the gap', any(b > to and e for b, e in runs), len(runs))
        c.writes_go_on('over the kill', W1, uid)
        c.all_there(W1, POD, c.confirmed(W1, uid), uid)
    else:
        well_again(c, uid, 0)
        begins_with(c, uid, first_confirmed(c, uid))
    c.want('it is the same pod', c.lab.pod(POD)['metadata']['uid'] == uid)
    c.same('over the kill', W1, c.rwo_a, before)
    lines = c.lab.supervisor(host, c.rwo_a)[seen:]
    states, started = [x['supervisor'] for x in lines], {x['pid'] for x in lines if x.get('pid')}
    c.want('it served on, with no other start', states[-1] == 'serving' and len(started) == 1 and 'refusing' not in states, f'{states}, started {started}')
    finish(c, uid, boot)


def hold_new(c, old, seen):
    """SIGKILL to the daemon and SIGSTOP to the one that the supervisor starts next, before it can serve. The loop
    runs on the host: a way over ssh for each look would be too slow."""
    host, sup = host_of(W1), f'$(cat {c.rwo_a.dir}/pid)'
    new = c.lab.ssh(host, f'kill -9 {old}; i=0; while [ $i -lt 3000 ]; do n=$(pgrep -P {sup} -f "[n]fs-serve --config" | grep -vx {old} | head -n 1); '
                          f'[ -n "$n" ] && kill -STOP $n && echo $n && exit 0; i=$((i+1)); sleep 0.02; done; exit 1', timeout=200).strip()
    if not new.isdigit():
        raise LabError(f'no new daemon to hold: {new!r}')
    time.sleep(3)
    lines = c.lab.supervisor(host, c.rwo_a)[seen:]
    c.want('the held daemon is the one that the supervisor starts, and it has not served', lines and lines[-1]['supervisor'] == 'starting' and str(lines[-1].get('pid')) == new, lines[-1:])
    return new


def first_confirmed(c, uid):
    """What the first container confirmed. Its log is there until the third one starts."""
    good, _ = pods.written(c.lab.pod_log(W1, uid, 0))
    return good


def watch_gap(c, uid, seen, began):
    """Says what changes at the worker until the supervisor refuses; returns after how many seconds that was."""
    last = None
    while time.monotonic() - began < 600:
        states, count, stuck = c.supervisor_states(W1, c.rwo_a, seen), restarts(c), sorted(set(waiting(c).values()))
        if (states[-1:], count, stuck) != last:
            c.step(f'{int(time.monotonic() - began)} s: supervisor {states[-1:]}, container started again {count} times, waiting programs {stuck}')
        last = (states[-1:], count, stuck)
        if 'refusing' in states or 'serving' in states:
            return time.monotonic() - began
        time.sleep(3)
    raise LabError('the supervisor neither served nor refused')


def well_again(c, uid, lines_before):
    """The newest container confirms new lines, and then for three probe periods nothing fails. What failed between is
    told, never waited away in silence."""
    def look():
        n = restarts(c)
        lines = c.lab.pod_log(W1, uid, n)
        return (n, lines) if pods.container(c.lab.pod(POD)).get('state', {}).get('running') and len(lines) >= lines_before + 5 and not pods.written(lines[-5:])[1] else None
    began = time.monotonic()
    n, lines = until('the pod is well again by itself', look, 1200, 5)
    c.step(f'the pod writes again after {int(time.monotonic() - began)} s, in container {n + 1}; failed lines of that container before: {len(pods.written(lines)[1])}')
    said = kubelet_said(c, uid)
    time.sleep(PROBES * PROBE_S + 5)
    after, now = c.lab.pod_log(W1, uid, n), kubelet_said(c, uid)
    good, failed = pods.written(after[len(lines):])
    c.want('it stays well', good and not failed and restarts(c) == n and now.get('Unhealthy') == said.get('Unhealthy'), failed[:3] or now)
    c.want('its probes are good', any(end for _, end in probed(c)[-3:]))


def probe_gap(c):
    host = host_of(W1)
    uid, before, boot = begin(c)
    seen, size, old = len(c.lab.supervisor(host, c.rwo_a)), c.lab.log_size(host, c.rwo_a), c.lab.daemon(host, c.rwo_a)
    began, from_ = time.monotonic(), clock(c)
    held = hold_new(c, old, seen)
    c.step(f'the daemon was killed, and the new one ({held}) is stopped before it serves')
    confirmed = first_confirmed(c, uid)
    gap = watch_gap(c, uid, seen, began)
    states, log = c.supervisor_states(W1, c.rwo_a, seen), c.lab.log_since(host, c.rwo_a, size)
    c.want('nobody answered for at least 120 s, then the supervisor refused', gap >= 119 and states[-1] == 'refusing' and 'serving' not in states, f'{gap:.0f} s, {states}')
    c.want('because the new daemon did not serve in time', 'the restarted daemon did not serve within' in log)
    c.want('the held daemon is gone', c.lab.ssh(host, f'kill -0 {held} 2>/dev/null || echo gone').strip() == 'gone')
    verdict = json.loads(c.lab.ssh(host, f'cat {c.rwo_a.dir}/csi/killed.json'))['verdict']
    c.want('killed.json says refused', verdict == 'refused', verdict)
    target = next(m['target'] for m in c.lab.mounts(W1, c.rwo_a) if uid in m['target'])
    said = until('a read has an answer', lambda: c.lab.ssh(W1, f'timeout 200 dd if={target}/data/probe-{uid} of=/dev/null bs=4096 count=1 iflag=direct 2>&1; echo "exit $?"', timeout=240), 600)
    c.want('the volume answers an I/O error', IO.search(said) and 'exit 0' not in said, said.strip())
    until('kubelet ended the container', lambda: kubelet_said(c, uid).get('Killing'), 400)
    # A container whose volume answers an I/O error cannot even be made: the runtime looks at the mount first.
    until('kubelet tried to start it again', lambda: restarts(c) >= 1 or cannot_start(c, uid), 600)
    why, told = cannot_start(c, uid), kubelet_said(c, uid)
    c.want('nothing but the I/O error keeps the container from starting', all(IO.search(x) for x in why), [x[-200:] for x in why if not IO.search(x)][:2] or f'{len(why)} reasons, container started again {restarts(c)} times: {why[-1][-120:] if why else ""}')
    c.want('kubelet saw the probe fail and ended the container', told.get('Unhealthy') and told.get('Killing'), told)
    failed = [x for x in pods.written(c.lab.pod_log(W1, uid))[1]]
    c.step(f'kubelet, in seconds after the kill: {story(c, uid, from_)}')
    c.want('the pod got no other error than I/O errors', all(IO.search(x) for x in failed), [x for x in failed if not IO.search(x)][:3] or f'{len(failed)} failed lines')
    c.want('the mounts stay', sorted((m['id'], m['device'], m['target']) for m in c.lab.mounts(W1, c.rwo_a)) == before['mounts'])
    c.want('nobody started a daemon', c.supervisor_states(W1, c.rwo_a)[-1] == 'refusing')
    c.hangup(W1, c.rwo_a)
    c.step('SIGHUP: a new daemon serves')
    well_again(c, uid, 0)
    c.want('it is the same pod', c.lab.pod(POD)['metadata']['uid'] == uid, kubelet_said(c, uid))
    c.step(f'the container was started again {restarts(c)} times in all; kubelet, in seconds after the kill: {story(c, uid, from_)}')
    c.same('after the gap', W1, c.rwo_a, before)
    begins_with(c, uid, confirmed)
    finish(c, uid, boot)
