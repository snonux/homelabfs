"""K1 of task 8m5: a pod with a liveness probe on the mount, while the daemon is killed and started again by its
supervisor (nfs_restart_after_kill). Two cases of docs/design/Canary-plan/10-csi-cases.md; csi_cases.py runs them.

The key is on only in the config of rwo-a at csi-h1 and only during the case. A case that fails
leaves it as it is, like everything else.
"""
import json
import re
import time

import csi_pods as pods
from csi_lab import WORKERS, LabError, host_of, until

W1 = WORKERS[1]
KEY = 'nfs_restart_after_kill'
PROBE_S, PROBES = 10, 3  # kubelet ends the container after three failures in a row, each up to 10 s
QUICK = 20  # seconds: a gap below this cannot hold three failed probes
RESTARTS = 'restarting the daemon by itself, once'
# open() asks the server although the file is in the page cache (close-to-open), so this reads the mount and not the memory.
PROBE = {'exec': {'command': ['sh', '-c', 'cat $DIRS/probe-$NAME >/dev/null']}, 'periodSeconds': PROBE_S, 'timeoutSeconds': PROBE_S, 'failureThreshold': PROBES}
WRITER = 'echo up >$DIRS/probe-$NAME\n' + pods.WRITER
BAD_KERNEL = re.compile(r'BUG|Oops|panic|general protection|soft lockup|hard LOCKUP|rcu.*stall|refcount_t', re.I)
HUNG = re.compile(r'task (\S+?):\d+ (?:is )?blocked (?:in I/O wait )?for more than (\d+) seconds')


def set_key(c, on):
    """Writes the daemon's config with or without the key; the supervisor takes it over at SIGHUP."""
    host, path = host_of(W1), f'{c.rwo_a.dir}/config.json'
    config = json.loads(c.lab.ssh(host, f'cat {path}'))
    config.pop(KEY, None)
    c.lab.put(host, path, json.dumps(config | ({KEY: True} if on else {})))
    c.hangup(W1, c.rwo_a)
    c.step(f'{KEY} is {"on" if on else "off"} for {c.rwo_a.name} at {host}, taken over by SIGHUP')


def kernel(c, since):
    """The worker's whole kernel log since then: kept, and read for what K4 asks."""
    text = c.lab.ssh(W1, f'journalctl -k -b --no-pager -o short-monotonic --since "@{since}"')
    (c.dir / 'kernel.txt').write_text(text)
    bad = [line for line in text.splitlines() if BAD_KERNEL.search(line)]
    c.want('the kernel log has no fault', not bad, bad[:3] or f'{len(text.splitlines())} lines')
    hung = HUNG.findall(text)
    c.step(f'the kernel told of waiting tasks: {", ".join(f"{who} over {s} s" for who, s in hung) or "none"}')


def worker_facts(c):
    boot, clock, panic = c.lab.ssh(W1, 'cat /proc/sys/kernel/random/boot_id; date +%s; sysctl -n kernel.hung_task_panic').split()
    c.want('kernel.hung_task_panic is 0', panic == '0', panic)
    return boot, int(clock)


def kubelet_said(c, uid):
    """What kubelet reported for the pod: {reason: count}."""
    events = json.loads(c.lab.kubectl('-n', c.lab.state['namespace'], 'get', 'events', '-o', 'json', '--field-selector', f'involvedObject.uid={uid}'))
    out = {}
    for e in events['items']:
        out[e['reason']] = out.get(e['reason'], 0) + ((e.get('series') or {}).get('count') or e.get('count') or 1)
    return out


def waiting(c):
    """The programs of pods that wait in the kernel and cannot be ended by a normal signal."""
    lines = c.lab.ssh(W1, 'ps -eo stat=,comm=').splitlines()
    return [x for x in lines if x.startswith('D') and x.split()[-1] in ('sh', 'cat', 'dd', 'busybox')]


def begin(c, name):
    set_key(c, True)
    facts = worker_facts(c)
    pods.create(c.lab, name, W1, ['rwo-a'], WRITER, PROBE)
    uid = pods.running(c.lab, name)['metadata']['uid']
    c.writes_go_on('at first', W1, uid)
    time.sleep(2 * PROBE_S)
    c.want('the probe passes', 'Unhealthy' not in kubelet_said(c, uid), kubelet_said(c, uid))
    return uid, c.generations(W1, c.rwo_a), facts


def finish(c, name, uid, facts):
    """The pod ends by itself, nothing of it stays, and the key goes off again."""
    began = time.monotonic()
    pods.delete(c.lab, name)
    c.step(f'the pod ended by itself after {int(time.monotonic() - began)} s, without force')
    c.wait_free(c.rwo_a)
    c.no_mount('afterwards', W1, c.rwo_a)
    left = waiting(c)
    c.want('no program of the pod waits in the kernel', not left, left or '')
    c.want('the worker did not boot', c.lab.ssh(W1, 'cat /proc/sys/kernel/random/boot_id').strip() == facts[0])
    kernel(c, facts[1])
    set_key(c, False)


def probe_restart(c):
    host = host_of(W1)
    uid, before, facts = begin(c, 'probe')
    seen, size, old = len(c.lab.supervisor(host, c.rwo_a)), c.lab.log_size(host, c.rwo_a), c.lab.daemon(host, c.rwo_a)
    began = time.monotonic()
    c.lab.ssh(host, f'kill -9 {old}')
    until('it serves again', lambda: 'serving' in c.supervisor_states(W1, c.rwo_a, seen), 400, 1)
    gap = time.monotonic() - began
    states = c.supervisor_states(W1, c.rwo_a, seen)
    c.want('the supervisor started the daemon again by itself and never refused', 'refusing' not in states and c.lab.log_since(host, c.rwo_a, size).count(RESTARTS) == 1, states)
    c.want('it is a new daemon', c.lab.daemon(host, c.rwo_a) != old)
    c.step(f'{gap:.0f} s from the kill until it served')
    time.sleep(PROBES * 2 * PROBE_S)  # what kubelet makes of the gap comes after it
    starts, said = c.lab.container_starts(W1, uid), kubelet_said(c, uid)
    c.step(f'kubelet: {said}, the container was started {starts} times')
    if gap < QUICK:
        c.want('kubelet left the container alone', starts == 1 and not said.get('Killing'), starts)
    c.writes_go_on('over the kill', W1, uid, starts=starts)
    c.want('it is the same pod', c.lab.pod('probe')['metadata']['uid'] == uid)
    c.same('over the kill', W1, c.rwo_a, before)
    if starts == 1:
        c.all_there(W1, 'probe', c.confirmed(W1, uid), uid)
    finish(c, 'probe', uid, facts)


def hold_new(c, old):
    """SIGKILL to the daemon and SIGSTOP to the one that the supervisor starts next, before it can serve. The loop
    runs on the host: a way over ssh for each look would be too slow."""
    host, sup = host_of(W1), f'$(cat {c.rwo_a.dir}/pid)'
    new = c.lab.ssh(host, f'kill -9 {old}; i=0; while [ $i -lt 3000 ]; do n=$(pgrep -P {sup} -f "[n]fs-serve --config" | grep -vx {old} | head -n 1); '
                          f'[ -n "$n" ] && kill -STOP $n && echo $n && exit 0; i=$((i+1)); sleep 0.02; done; exit 1', timeout=200).strip()
    if not new.isdigit():
        raise LabError(f'no new daemon to hold: {new!r}')
    return new


def watch_gap(c, uid, seen, began):
    """Says what changes at the worker until the supervisor refuses; returns after how many seconds that was."""
    last = None
    while time.monotonic() - began < 600:
        states, starts = c.supervisor_states(W1, c.rwo_a, seen), c.lab.container_starts(W1, uid)
        now = (states[-1:], starts, len(waiting(c)))
        if now != last:
            c.step(f'{int(time.monotonic() - began)} s: supervisor {states[-1:]}, container starts {starts}, waiting programs {now[2]}')
        if 'refusing' in states or 'serving' in states:
            return time.monotonic() - began
        last = now
        time.sleep(3)
    raise LabError('the supervisor neither served nor refused')


def well_again(c, uid):
    """The pod is ready and its last three lines are confirmed ones."""
    pod = c.lab.pod('probe')
    lines = c.lab.pod_log(W1, uid)[-3:]
    return pods.container(pod).get('ready') and len(lines) == 3 and not pods.written(lines)[1]


def probe_gap(c):
    host = host_of(W1)
    uid, before, facts = begin(c, 'probe')
    seen, old = len(c.lab.supervisor(host, c.rwo_a)), c.lab.daemon(host, c.rwo_a)
    confirmed = c.confirmed(W1, uid)
    began = time.monotonic()
    held = hold_new(c, old)
    c.step(f'the daemon was killed, and the new one ({held}) is stopped before it serves')
    gap = watch_gap(c, uid, seen, began)
    states = c.supervisor_states(W1, c.rwo_a, seen)
    c.want('nobody answered for at least 120 s, then the supervisor refused', gap >= 119 and states[-1] == 'refusing' and 'serving' not in states, f'{gap:.0f} s, {states}')
    until('kubelet started the container again', lambda: c.lab.container_starts(W1, uid) >= 2, 400)
    said = kubelet_said(c, uid)
    c.want('kubelet saw the probe fail and ended the container', said.get('Unhealthy', 0) >= 1 and said.get('Killing', 0) >= 1, said)
    c.want('the volume answers I/O errors, and the mounts stay', sorted((m['id'], m['device'], m['target']) for m in c.lab.mounts(W1, c.rwo_a)) == before['mounts'])
    c.want('nobody started a daemon', c.supervisor_states(W1, c.rwo_a)[-1] == 'refusing')
    c.hangup(W1, c.rwo_a)
    until('the pod is well again by itself', lambda: well_again(c, uid), 1200, 5)
    c.want('it is the same pod', c.lab.pod('probe')['metadata']['uid'] == uid, kubelet_said(c, uid))
    c.step(f'the container was started {pods.container(c.lab.pod("probe")).get("restartCount", 0) + 1} times in all')
    c.same('after the gap', W1, c.rwo_a, before)
    have = c.from_the_server(W1, 'probe', f'{uid}.log').split()
    missing = [n for n in confirmed if str(n) not in have]
    c.want('every line confirmed before the kill is there', not missing, missing[:5] or f'{len(confirmed)} lines')
    finish(c, 'probe', uid, facts)
