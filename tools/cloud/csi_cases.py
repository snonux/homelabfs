"""The cases of docs/design/Canary-plan/10-csi-cases.md. Each function is one case and raises Failed at the
first answer that is not the expected one; csi_vms.py run calls them.

A case never repairs anything to get further: it uses the driver, kubelet, the supervisors'
signals and what an administrator may do. "want" records what was seen, so the case's log is
the evidence.
"""
import json
import os
import shlex
import time
import traceback

import csi_pki
import csi_pods as pods
import csi_probe
import csi_vms
from csi_lab import CREDENTIALS, DRIVER_NS, WORKERS, LabError, host_of, run, until, wire

W0, W1 = WORKERS
BLOCKED_FOR = 120  # seconds, and at least three refusals
HANG_FOR = 105  # seconds; the plan wants more than 100
STOP_REFUSED = 'stop refused: a stage is recorded'


class Failed(Exception):
    """An answer that the plan does not expect."""


class Skip(Exception):
    """A precondition is missing."""


class Untested(Exception):
    """A step could not be done here, so the case says nothing."""


class Case:
    """The log of one case, and the looks that several cases share."""

    def __init__(self, lab, name, where):
        self.lab, self.name = lab, name
        self.dir = where / name
        self.dir.mkdir(parents=True)  # never an earlier run's: a failure stays readable
        self.log = open(self.dir / 'log.txt', 'w', encoding='utf-8')
        self.rwo_a, self.rwo_b, self.shared = (lab.volumes[n] for n in ('rwo-a', 'rwo-b', 'shared'))

    def step(self, text):
        line = f'{time.strftime("%T", time.gmtime())} {text}'
        print(f'  {line}', flush=True)
        print(line, file=self.log, flush=True)

    def want(self, what, good, seen=''):
        self.step(f'{"seen" if good else "NOT AS EXPECTED"}: {what}' + (f' ({seen})' if seen != '' else ''))
        if not good:
            raise Failed(f'{what}: {seen}')

    # --- looks ---

    def generations(self, worker, volume):
        """What a repeated call or a restart must not change: stage, publications and mounts."""
        st = self.lab.status(worker, volume)
        stage = st['Stage']
        if not stage or stage['State'] != 'staged':
            raise Failed(f'{volume.name} is not staged at {worker}: {st}')
        return {'s': stage['Generation'], 'g': {p['Pod']: p['Generation'] for p in stage.get('Publications') or []},
                'mounts': sorted((m['id'], m['device'], m['target']) for m in self.lab.mounts(worker, volume))}

    def same(self, what, worker, volume, before):
        now = self.generations(worker, volume)
        self.want(f'{what}: the same stage, publications and mounts', now == before, f's={now["s"]} g={list(now["g"].values())} {len(now["mounts"])} mounts' if now == before else f'{before} -> {now}')

    def free(self, volume):
        c = self.lab.claim(volume)
        return not c['Worker'] and not c.get('Readers') and not c.get('Unproven')

    def wait_free(self, volume):
        until(f'the claim of {volume.name} is free', lambda: self.free(volume), 600)

    def no_mount(self, what, worker, volume):
        found = self.lab.mounts(worker, volume)
        self.want(f'{what}: no mount of {volume.name} at {worker}', not found, found or '')

    def writes_go_on(self, what, worker, uid, more=3, starts=1):
        """The writer confirms new lines, not one of its writes has failed so far, and it is still the same container."""
        count = len(self.lab.pod_log(worker, uid))

        def look():
            lines = self.lab.pod_log(worker, uid)
            return lines if len(lines) >= count + more else None
        confirmed, failed = pods.written(until(f'{what}: the pod writes on', look, 600))
        self.want(f'{what}: no write failed', confirmed and not failed, failed[:3] or f'{len(confirmed)} confirmed')
        have = self.lab.container_starts(worker, uid)
        self.want(f'{what}: the container was started {starts} times', have == starts, have)

    def confirmed(self, worker, uid):
        """The lines that the pod said were synced. None at all would make every later look at them empty."""
        good, failed = pods.written(self.lab.pod_log(worker, uid))
        self.want('the pod has confirmed lines and no failed one', good and not failed, failed[:3] or len(good))
        return good

    def from_the_server(self, worker, name, path):
        """A file as the pod reads it once the worker has dropped its page cache."""
        self.lab.ssh(worker, 'sync; echo 3 >/proc/sys/vm/drop_caches')
        done = pods.execute(self.lab, name, f'cat $DIRS/{path}')
        self.want(f'{path} can be read', done.returncode == 0, done.stderr[-200:])
        return done.stdout

    def all_there(self, worker, name, confirmed, uid):
        """Every line confirmed to the pod with this UID is in its file exactly once, read by the pod name."""
        have = self.from_the_server(worker, name, f'{uid}.log').split()
        wrong = [n for n in confirmed if have.count(str(n)) != 1]
        self.want('every confirmed line is in the file once', confirmed and not wrong, wrong[:5] or f'{len(confirmed)} lines')

    def answers(self, what, uid, volume, code, reason, claim=None):
        """All that the driver answered this pod for this volume: {answer: count}, and whether the last is the expected
        one. Any answer but that and those of a slow machine fails, however early it came."""
        counts, newest = pods.refusals(self.lab, uid, self.lab.pv(claim or volume.name))
        wrong = [k for k in counts if k != (code, reason) and k[1] not in pods.TRANSIENT]
        if wrong:
            raise Failed(f'{what}: another answer than {code} {reason}: {counts}')
        return counts, newest == (code, reason)

    def refused(self, what, uid, volume, code, reason, least=3, claim=None):
        """A new pod gets this answer for this volume at least so often, and no other."""
        def look():
            counts, last = self.answers(what, uid, volume, code, reason, claim)
            return counts if last and counts[code, reason] >= least else None
        try:
            seen = until(what, look, 1200, 5)
        except LabError as err:
            raise Failed(f'{what}: not {least} times {code} {reason}: {err}') from err
        self.want(f'{what}: {code} {reason} for {volume.name}', True, seen)

    def stays_blocked(self, what, worker, name, uid, volume, reason):
        """At least three new refusals with the reason, over at least two minutes, and all the time no container and no mount."""
        began = time.monotonic()
        expected = ('Unavailable', reason)
        first = self.answers(what, uid, volume, *expected)[0].get(expected, 0)
        while True:
            self.not_started(what, name, quiet=True)
            if self.lab.mounts(worker, volume):
                self.no_mount(what, worker, volume)
            counts, last = self.answers(what, uid, volume, *expected)
            new, took = counts.get(expected, 0) - first, time.monotonic() - began
            if new >= 3 and took >= BLOCKED_FOR and last:
                break
            if took > 1500:
                raise Failed(f'{what}: only {new} new answers {reason} in {int(took)} s: {counts}')
            time.sleep(10)
        self.not_started(what, name)
        self.no_mount(what, worker, volume)
        self.want(f'{what}: blocked for {int(took)} s', True, f'{new} times {reason}; in all {counts}')

    def not_started(self, what, name, quiet=False, pod=None):
        """The pod exists and none of its containers ever ran, not even one that ended again."""
        pod = pod or self.lab.pod(name)
        have = pods.container(pod)
        ran = [k for part in ('state', 'lastState') for k in have.get(part, {}) if k in ('running', 'terminated')]
        good = pod is not None and not ran and have.get('restartCount', 0) == 0
        if not (quiet and good):
            self.want(f'{what}: no container of {name} ever started', good, have.get('state') or ('' if pod else 'no such pod'))

    def supervisor_states(self, worker, volume, since=0):
        return [s['supervisor'] for s in self.lab.supervisor(host_of(worker), volume)[since:]]

    def hangup(self, worker, volume):
        """An operator's SIGHUP; waits for a new daemon that serves."""
        host = host_of(worker)
        seen = len(self.lab.supervisor(host, volume))
        self.lab.signal(host, volume, 'HUP')
        csi_vms.wait_serving(self.lab, host, volume, seen)
        until(f'{volume.name} is ServingReady', lambda: self.lab.status(worker, volume)['Ready'], 600)

    def kill_daemon(self, worker, volume):
        host = host_of(worker)
        seen = len(self.lab.supervisor(host, volume))
        self.lab.ssh(host, f'kill -9 {self.lab.daemon(host, volume)}')
        until('the supervisor refuses', lambda: 'refusing' in self.supervisor_states(worker, volume, seen), 120)
        self.step(f'the daemon of {volume.name} at {host} is killed; its supervisor says refusing')

    def new_driver(self, worker, old):
        return until(f'a new driver at {worker}', lambda: (lambda u: u[1] and u[0] != old and u)(self.lab.driver_unit(worker)), 900, 5)

    def driver_pod(self, worker):
        out = json.loads(self.lab.kubectl('-n', DRIVER_NS, 'get', 'pods', '-l', 'app=homelabfs-csi-node', '--field-selector', f'spec.nodeName={worker}', '-o', 'json'))
        return [p['metadata']['name'] for p in out['items'] if not p['metadata'].get('deletionTimestamp')]


# --- K01 ---

def k01_pod(c):
    uid = pods.start(c.lab, 'k01', W1, ['rwo-a'])
    c.writes_go_on('at first', W1, uid)
    before = c.generations(W1, c.rwo_a)
    states = c.supervisor_states(W1, c.rwo_a)
    confirmed = c.confirmed(W1, uid)
    pid = pods.container_pid(c.lab, W1, uid)
    c.lab.ssh(W1, f'kill -9 {pid}')
    until('kubelet started the container again', lambda: pods.container(c.lab.pod('k01')).get('restartCount', 0) >= 1 and pods.container(c.lab.pod('k01'))['state'].get('running'), 600)
    c.want('it is the same pod', c.lab.pod('k01')['metadata']['uid'] == uid)
    c.same('after the crash of the container', W1, c.rwo_a, before)
    have = c.from_the_server(W1, 'k01', f'{uid}.log').split()
    c.want('the confirmed lines are there', all(str(n) in have for n in confirmed), f'{len(confirmed)} lines')
    c.writes_go_on('after the crash of the container', W1, uid, starts=2)
    c.want('the supervisor said nothing new', c.supervisor_states(W1, c.rwo_a) == states)


def k01_driver(c):
    uid = pods.start(c.lab, 'k01', W1, ['rwo-a'])
    before = c.generations(W1, c.rwo_a)
    unit, _ = c.lab.driver_unit(W1)
    c.lab.kubectl('-n', DRIVER_NS, 'delete', 'pod', *c.driver_pod(W1), '--wait=true', '--timeout=300s', timeout=320)
    second, pid = c.new_driver(W1, unit)
    c.step(f'the driver pod was deleted: {unit} -> {second}')
    c.same('after the driver pod was deleted', W1, c.rwo_a, before)
    c.writes_go_on('after the driver pod was deleted', W1, uid)
    c.lab.ssh(W1, f'kill -9 {pid}')
    third, _ = c.new_driver(W1, second)
    c.step(f'the driver was killed: {second} -> {third}')
    c.same('after the driver was killed', W1, c.rwo_a, before)
    c.writes_go_on('after the driver was killed', W1, uid)
    pods.start(c.lab, 'k01-2', W1, ['rwo-a'])
    now = c.generations(W1, c.rwo_a)
    c.want('the new driver publishes for a second pod under the same stage', now['s'] == before['s'] and len(now['g']) == 2, now['g'])


def k01_daemon_planned(c):
    uid = pods.start(c.lab, 'k01', W1, ['rwo-a'])
    before, old = c.generations(W1, c.rwo_a), c.lab.status(W1, c.rwo_a)['Authority']
    seen = len(c.lab.supervisor(host_of(W1), c.rwo_a))
    c.hangup(W1, c.rwo_a)
    states = c.supervisor_states(W1, c.rwo_a, seen)
    c.want('the supervisor never refused', 'refusing' not in states, states)
    c.same('after the planned restart', W1, c.rwo_a, before)
    now = c.lab.status(W1, c.rwo_a)['Authority']
    c.want('the authority is another one', now['Incarnation'] != old['Incarnation'])
    c.writes_go_on('over the planned restart', W1, uid)
    c.all_there(W1, 'k01', c.confirmed(W1, uid), uid)


# dd syncs the descriptor that was open before the kill; "sync PATH" would open the file anew.
OPEN_FILE = '''cd $DIRS; echo synced | dd of=kept-$NAME conv=fsync 2>/dev/null || exit 9
exec 3>>open-$NAME; touch /tmp/opened
while [ ! -e /tmp/go ]; do sleep 1; done
echo lost | dd conv=notrunc,fsync >&3 2>/tmp/err; echo "exit $?" >>/tmp/err; mv /tmp/err /tmp/result'''


def io_error(said):
    """Whether OPEN_FILE's write ended with EIO, in the words of either C library."""
    return said.splitlines()[-1:] == ['exit 1'] and ('Input/output error' in said or 'I/O error' in said)


def k01_daemon_killed(c):
    first = pods.start(c.lab, 'k01', W1, ['rwo-a'], pods.IDLE)
    before = c.generations(W1, c.rwo_a)
    pods.execute(c.lab, 'k01', f'({OPEN_FILE}) >/dev/null 2>&1 & sleep 0')
    until('the file is open', lambda: pods.execute(c.lab, 'k01', 'test -e /tmp/opened').returncode == 0, 120)
    c.kill_daemon(W1, c.rwo_a)
    pods.execute(c.lab, 'k01', 'touch /tmp/go')
    said = until('the write has an answer', lambda: pods.execute(c.lab, 'k01', 'cat /tmp/result').stdout, 300)
    c.want('the open file gets an I/O error', io_error(said), said.strip())
    uid = pods.create(c.lab, 'k01-2', W1, ['rwo-a'])
    c.refused('a second pod while it refuses', uid, c.rwo_a, 'Unavailable', 'not-ready')
    c.not_started('while it refuses', 'k01-2')
    c.want('it still refuses, nobody restarted it', c.supervisor_states(W1, c.rwo_a)[-1] == 'refusing')
    c.want('the first mount stays', sorted((m['id'], m['device'], m['target']) for m in c.lab.mounts(W1, c.rwo_a)) == before['mounts'])
    c.hangup(W1, c.rwo_a)
    pods.running(c.lab, 'k01-2')
    now = c.generations(W1, c.rwo_a)
    c.want('the same stage, publication and mounts, and one publication more', now['s'] == before['s'] and before['g'].items() <= now['g'].items() and set(before['mounts']) <= set(now['mounts']) and len(now['g']) == 2, now['g'])
    kept = c.from_the_server(W1, 'k01', f'kept-{first}')
    c.want('the synced line is there', kept == 'synced\n', repr(kept))
    c.kill_daemon(W1, c.rwo_a)
    pods.delete(c.lab, 'k01', 'k01-2')
    c.wait_free(c.rwo_a)
    c.no_mount('unpublished and unstaged', W1, c.rwo_a)
    c.want('and all that while it refused', c.supervisor_states(W1, c.rwo_a)[-1] == 'refusing')
    c.hangup(W1, c.rwo_a)


def k01_guest_cut(c):
    pods.start(c.lab, 'cut-a', W1, ['rwo-a'])
    pods.start(c.lab, 'cut-s', W1, ['shared'], pods.READER)
    reader = pods.start(c.lab, 'stay-s', W0, ['shared'], pods.READER)
    old, old_s = c.generations(W1, c.rwo_a), c.generations(W1, c.shared)
    run([csi_vms.csi_lab.VM_SH, 'cut', W1])
    (c.lab.vms / W1 / 'ctl').unlink(missing_ok=True)
    c.step(f'{W1} was switched off without warning; it starts again')
    if c.lab.vm_start(W1).wait() != 0:
        raise LabError(f'{W1} did not start again')
    csi_vms.load_filter(c.lab, W1)
    until('the driver is back', lambda: csi_vms.driver_ready(c.lab), 900, 5)
    reads_on(c, W0, reader)
    pods.delete(c.lab, 'cut-a', 'cut-s')
    for name, volume in (('again-a', c.rwo_a), ('again-s', c.shared)):
        uid = pods.create(c.lab, name, W1, [volume.name], pods.WRITER if volume is c.rwo_a else pods.READER)
        c.stays_blocked(f'{W1} asks for {volume.name} after its boot', W1, name, uid, volume, 'other-stage')
    uid = pods.create(c.lab, 'other-a', W0, ['rwo-a'])
    c.stays_blocked(f'{W0} asks for rwo-a', W0, 'other-a', uid, c.rwo_a, 'claim-held')
    reads_on(c, W0, reader)
    pods.delete(c.lab, 'stay-s')
    dead = (W1, old_s['s'])
    until('only the dead reader is left in the claim', lambda: readers(c)[1] == [dead], 600)
    new = pods.start(c.lab, 'new-s', W0, ['shared'], pods.READER)
    reads_on(c, W0, new)
    now = readers(c)[1]
    c.want(f'a new reader at {W0} was admitted beside the dead one', len(now) == 2 and dead in now and {w for w, _ in now} == {W0, W1}, now)
    for volume, was in ((c.rwo_a, old), (c.shared, old_s)):
        stage = c.lab.status(W1, volume)['Stage']
        c.want(f'the old stage of {volume.name} stays at the host', stage and stage['Generation'] == was['s'] and stage['State'] == 'staged', stage and stage['Generation'])
    host = host_of(W1)
    size = c.lab.log_size(host, c.rwo_a)
    c.lab.signal(host, c.rwo_a, 'TERM')
    until('the supervisor refuses the stop', lambda: STOP_REFUSED in c.lab.log_since(host, c.rwo_a, size), 120)
    c.want('the supervisor is alive', c.lab.ssh(host, f'kill -0 $(cat {c.rwo_a.dir}/pid) && echo yes', check=False).stdout.strip() == 'yes')
    st = c.lab.status(W1, c.rwo_a)
    c.want('it serves on', st['Ready'] and st['Stage']['Generation'] == old['s'] and len(c.lab.servers(host, c.rwo_a)) == 1 and c.supervisor_states(W1, c.rwo_a)[-1] == 'serving')
    claim = c.lab.claim(c.rwo_a)
    c.want(f'the claim of rwo-a still names {W1} and the old stage', (claim['Worker'], claim['Stage']) == (W1, old['s']), (claim['Worker'], claim['Stage']))


# --- K02 ---

def cut_rules(net, interface):
    """Drops everything on one interface, before every other chain, in both directions."""
    chains = ''.join(f'chain {hook} {{ type filter hook {hook} priority -400; {side}ifname "{interface}" drop; }}\n'
                     for hook, side in (('input', 'i'), ('output', 'o'), ('forward', 'o')))
    return f'table inet cut{net} {{\n{chains}}}\n'


def cut_wire(c, worker, net):
    c.lab.ssh(worker, 'nft -f -', cut_rules(net, {77: 'eth1', 78: 'eth2'}[net]))
    c.step(f'{worker} is cut from 10.{net}')


def join_wire(c, worker, net):
    c.lab.ssh(worker, f'nft delete table inet cut{net}')
    c.step(f'{worker} is back on 10.{net}')


def handed_over(c, volume, waiting, old, stage):
    """True once the claim names the other worker. Until then the waiting pod has not started, and then nothing
    may be left of the old stage. Moves between two looks are in the claim's history (moves_only_when_free)."""
    pod = c.lab.pod(waiting)  # before the claim: a pod that starts between the two looks is no early start
    claim = c.lab.claim(volume)
    if claim['Worker'] in ('', old):
        c.not_started(f'before the claim of {volume.name} moved', waiting, quiet=True, pod=pod)
        if claim['Worker'] and claim['Stage'] != stage:
            raise Failed(f'{old} has a new stage of {volume.name}: {claim["Stage"]}, not {stage}')
        return False
    left, mounts = c.lab.status(old, volume)['Stage'], c.lab.mounts(old, volume)
    ended = left is None or left['State'] == 'releasing'  # the host frees the claim, then removes its record
    c.want(f'when the claim of {volume.name} named {claim["Worker"]}, nothing was left at {old} and {host_of(old)}', ended and not mounts, left or mounts or '')
    return True


def moves_only_when_free(c, volume, since):
    """No writer's claim ever went from one stage to another without a free one between them."""
    history = [(x['Worker'], x['Stage']) for x in c.lab.claim_history(volume, since)]
    direct = [(x, y) for x, y in zip(history, history[1:]) if x[0] and y[0] and x != y]
    c.want(f'every claim of {volume.name} was free before the next', not direct, direct or f'{len(history)} revisions')


def k02_partition(c):
    old = pods.start(c.lab, 'k02', W1, ['rwo-a'])
    before = c.generations(W1, c.rwo_a)
    cut_wire(c, W1, 78)
    try:
        until('the API server has lost the node', lambda: any(x['type'] == 'Ready' and x['status'] != 'True' for x in json.loads(c.lab.kubectl('get', 'node', W1, '-o', 'json'))['status']['conditions']), 600, 5)
        c.lab.kubectl('-n', c.lab.state['namespace'], 'delete', 'pod', 'k02', '--force', '--grace-period=0', '--wait=true')
        c.want('the API has no pod k02', c.lab.pod('k02') is None)
        c.writes_go_on('the deleted pod is alive', W1, old)
        uid = pods.create(c.lab, 'k02-new', W0, ['rwo-a'])
        c.stays_blocked(f'the new pod at {W0}', W0, 'k02-new', uid, c.rwo_a, 'claim-held')
        cut_wire(c, W1, 77)
        lines = len(c.lab.pod_log(W1, old))
        c.stays_blocked(f'the new pod at {W0}, with {W1} cut from its host too', W0, 'k02-new', uid, c.rwo_a, 'claim-held')
        now = c.lab.claim(c.rwo_a)
        c.want(f'the claim still names {W1} and its stage', (now['Worker'], now['Stage']) == (W1, before['s']), (now['Worker'], now['Stage']))
        after = c.lab.pod_log(W1, old)
        c.want("the old pod's write waits, without an error", len(after) <= lines + 2 and not pods.written(after)[1], f'{lines} -> {len(after)} lines')
        join_wire(c, W1, 77)
        c.writes_go_on('back at its host the old pod writes on', W1, old)
        c.not_started('before the normal unstage', 'k02-new')
    finally:
        c.lab.ssh(W1, 'nft delete table inet cut77 2>/dev/null; nft delete table inet cut78 2>/dev/null; true')
    c.step(f'{W1} is back in the cluster')
    until(f'{W0} gets the volume', lambda: handed_over(c, c.rwo_a, 'k02-new', W1, before['s']), 1500, 2)
    pods.running(c.lab, 'k02-new', 900)
    now = c.lab.claim(c.rwo_a)
    c.want(f'after the normal unstage at {W1} the pod at {W0} has the volume, under a higher stage', now['Worker'] == W0 and now['Stage'] > before['s'], (now['Worker'], now['Stage'], before['s']))
    c.no_mount('the old pod ended', W1, c.rwo_a)
    c.want(f'no stage is left at {host_of(W1)}', c.lab.status(W1, c.rwo_a)['Stage'] is None)


# --- K03 ---

def k03_repeat(c):
    uid = pods.start(c.lab, 'k03', W1, ['rwo-a'])
    before = c.generations(W1, c.rwo_a)
    c.lab.ssh(W1, 'systemctl restart k3s', timeout=600)
    until('kubelet is back', lambda: pods.execute(c.lab, 'k03', 'true').returncode == 0, 900, 5)
    c.same('after a restart of kubelet', W1, c.rwo_a, before)
    c.writes_go_on('after a restart of kubelet', W1, uid)
    pods.start(c.lab, 'k03-2', W1, ['rwo-a'])
    two = c.generations(W1, c.rwo_a)
    c.want('a second pod: the same stage, a higher publication', two['s'] == before['s'] and len(two['g']) == 2 and max(two['g'].values()) > max(before['g'].values()), two['g'])
    c.want('one stage mount and one for each pod', len(two['mounts']) == 3, two['mounts'])
    pods.delete(c.lab, 'k03-2')
    c.same('after the second pod ended', W1, c.rwo_a, before)
    c.writes_go_on('after the second pod ended', W1, uid)
    pods.delete(c.lab, 'k03')
    c.wait_free(c.rwo_a)
    pods.start(c.lab, 'k03', W1, ['rwo-a'])
    now = c.generations(W1, c.rwo_a)
    c.want('a new stage after the unstage has a higher number, and its publication too', now['s'] > before['s'] and min(now['g'].values()) > max(two['g'].values()), (before, now))


def late_requests(c, volume, stage, publication, authority):
    """The old Unpublish and Unstage as the wire has them."""
    ref = {'Volume': volume.uuid, 'View': volume.view, 'Boot': stage['Boot'], 'Stage': stage['Generation']}
    p = {**ref, 'Pod': publication['Pod'], 'Target': publication['Target'], 'Mode': publication['Mode'], 'Authority': authority}
    return ref, p, {'Unpublish': {**p, 'Publication': publication['Generation']}, 'Unstage': {**ref, 'Authority': authority}}


def k03_stale(c):
    pods.start(c.lab, 'k03', W1, ['rwo-a'])
    old = c.lab.status(W1, c.rwo_a)
    pods.delete(c.lab, 'k03')
    c.wait_free(c.rwo_a)
    uid = pods.start(c.lab, 'k03', W1, ['rwo-a'])
    now, st = c.generations(W1, c.rwo_a), c.lab.status(W1, c.rwo_a)
    c.want('the volume is staged again', now['s'] > old['Stage']['Generation'], (old['Stage']['Generation'], now['s']))
    c.want('the old authority is another one', old['Authority'] != st['Authority'])
    for which, authority in (('old', old['Authority']), ('present', st['Authority'])):
        for operation, request in late_requests(c, c.rwo_a, old['Stage'], old['Stage']['Publications'][0], authority)[2].items():
            error = c.lab.ask(W1, c.rwo_a, operation, request).get('Error')
            c.want(f'a late {operation} under the {which} authority has no effect', error is None or error['Reason'] == 'stale-authority', error or 'success')
            c.same(f'after the late {operation}', W1, c.rwo_a, now)
    c.hangup(W1, c.rwo_a)
    _, publish, requests = late_requests(c, c.rwo_a, st['Stage'], st['Stage']['Publications'][0], st['Authority'])
    for operation, request in (('Unstage', requests['Unstage']), ('Publish', publish)):
        error = (c.lab.ask(W1, c.rwo_a, operation, request).get('Error') or {}).get('Reason')
        c.want(f'{operation} of the present stage under the authority from before the restart', error == 'stale-authority', error or 'success')
        c.same(f'after that {operation}', W1, c.rwo_a, now)
    c.writes_go_on('after all late calls', W1, uid)


# --- K04 ---

def pod_target(c, uid, volume):
    return next(m['target'] for m in c.lab.mounts(W1, volume) if uid in m['target'])


def k04_daemon_hangs(c):
    host = host_of(W1)
    uid = pods.start(c.lab, 'k04', W1, ['rwo-a'])
    before = c.generations(W1, c.rwo_a)
    size = c.lab.log_size(host, c.rwo_a)
    c.lab.signal(host, c.rwo_a, 'TERM')
    until('the stop is refused', lambda: STOP_REFUSED in c.lab.log_since(host, c.rwo_a, size), 120)
    c.writes_go_on('after the refused stop', W1, uid)
    pid, seen = c.lab.daemon(host, c.rwo_a), len(c.lab.supervisor(host, c.rwo_a))
    c.lab.ssh(host, f'kill -STOP {pid}')
    began = time.monotonic()
    try:
        until('the supervisor reports the hang', lambda: 'hung' in c.supervisor_states(W1, c.rwo_a, seen) and 'THE DAEMON HANGS' in c.lab.log_since(host, c.rwo_a, size), 600)
        lines = c.lab.pod_log(W1, uid)
        time.sleep(max(20, HANG_FOR - (time.monotonic() - began)))
        after = c.lab.pod_log(W1, uid)
        c.want('the write waits, without an error', len(after) <= len(lines) + 1 and not pods.written(after)[1], f'{len(lines)} -> {len(after)} lines in a hang of {int(time.monotonic() - began)} s')
        c.want('the mounts stay', sorted((m['id'], m['device'], m['target']) for m in c.lab.mounts(W1, c.rwo_a)) == before['mounts'])
        c.want('no second server was started', c.supervisor_states(W1, c.rwo_a, seen) == ['hung'] and c.lab.servers(host, c.rwo_a) == [str(pid)], c.lab.servers(host, c.rwo_a))
        left = c.lab.below(W1, pod_target(c, uid, c.rwo_a))
        c.want('nothing was written into the directory below the mount', not left, left)
    finally:
        c.lab.ssh(host, f'kill -CONT {pid}')
    until('it serves again', lambda: c.supervisor_states(W1, c.rwo_a)[-1] == 'serving', 300)
    c.writes_go_on('after the hang', W1, uid)
    c.want('it is the same daemon', c.lab.daemon(host, c.rwo_a) == pid)
    c.same('after the hang', W1, c.rwo_a, before)
    c.all_there(W1, 'k04', c.confirmed(W1, uid), uid)


def k04_mount_gone(c):
    uid = pods.start(c.lab, 'k04', W1, ['rwo-a'])
    before = c.generations(W1, c.rwo_a)
    staging = [m['target'] for m in c.lab.mounts(W1, c.rwo_a) if '/globalmount' in m['target']]
    c.want('there is one staging mount', len(staging) == 1, staging)
    c.lab.ssh(W1, f'umount -i {shlex.quote(staging[0])}')
    c.writes_go_on("the pod's own mount works on", W1, uid)
    second = pods.create(c.lab, 'k04-2', W1, ['rwo-a'])
    pv = c.lab.pv('rwo-a')
    until('the second pod has an answer', lambda: pods.refusals(c.lab, second, pv)[0] or pods.container(c.lab.pod('k04-2')).get('state', {}).get('running'), 600)
    if [m for m in c.lab.mounts(W1, c.rwo_a) if m['target'] == staging[0]]:
        raise Untested(f'kubelet staged the volume again by itself: {pods.refusals(c.lab, second, pv)}')
    c.refused('a second pod', second, c.rwo_a, 'FailedPrecondition', 'mount-gone')
    c.not_started('without the staging mount', 'k04-2')
    mounted = [m for m in c.lab.mounts(W1, c.rwo_a) if second in m['target']]
    c.want('no mount for the second pod', not mounted, mounted)
    left = c.lab.below(W1, staging[0])
    c.want('nothing was written into the staging directory', not left, left)
    confirmed = c.confirmed(W1, uid)
    pods.delete(c.lab, 'k04', 'k04-2')
    c.wait_free(c.rwo_a)
    pods.start(c.lab, 'k04-3', W1, ['rwo-a'])
    c.want('a new stage with a higher number', c.generations(W1, c.rwo_a)['s'] > before['s'])
    c.all_there(W1, 'k04-3', confirmed, uid)


# --- K05 ---

def k05_uneven(c):
    c.kill_daemon(W1, c.rwo_b)
    uid = pods.create(c.lab, 'k05', W1, ['rwo-a', 'rwo-b'])
    c.refused('rwo-b is not ready', uid, c.rwo_b, 'Unavailable', 'not-ready')
    until('rwo-a is published', lambda: len(c.lab.mounts(W1, c.rwo_a)) == 2, 300)
    before = c.generations(W1, c.rwo_a)
    c.no_mount('while it is not ready', W1, c.rwo_b)
    c.want('and no claim of rwo-b', c.free(c.rwo_b))
    c.not_started('with one volume of two', 'k05')
    c.hangup(W1, c.rwo_b)
    pods.running(c.lab, 'k05')
    c.writes_go_on('into both volumes', W1, uid)
    c.same('rwo-a, after rwo-b came', W1, c.rwo_a, before)
    c.want('rwo-b has its two mounts', len(c.lab.mounts(W1, c.rwo_b)) == 2)


def k05_crosswise(c):
    pods.start(c.lab, 'has-a', W0, ['rwo-a'])
    pods.start(c.lab, 'has-b', W1, ['rwo-b'])
    a, b = c.generations(W0, c.rwo_a), c.generations(W1, c.rwo_b)
    left, right = pods.create(c.lab, 'both-0', W0, ['rwo-a', 'rwo-b']), pods.create(c.lab, 'both-1', W1, ['rwo-a', 'rwo-b'])
    c.stays_blocked(f'{W0} wants rwo-b too', W0, 'both-0', left, c.rwo_b, 'claim-held')
    c.stays_blocked(f'{W1} wants rwo-a too', W1, 'both-1', right, c.rwo_a, 'claim-held')
    for volume, worker, was in ((c.rwo_a, W0, a), (c.rwo_b, W1, b)):
        now = c.lab.claim(volume)
        c.want(f'the claim of {volume.name} did not move', (now['Worker'], now['Stage']) == (worker, was['s']), (now['Worker'], now['Stage']))
    pods.delete(c.lab, 'has-b', 'both-1', wait=False)
    until(f'{W0} gets rwo-b', lambda: handed_over(c, c.rwo_b, 'both-0', W1, b['s']), 1500, 2)
    pods.running(c.lab, 'both-0', 900)
    c.writes_go_on('into both volumes', W0, left)
    c.want(f'{W0} has both volumes after {W1} unstaged', c.lab.claim(c.rwo_b)['Worker'] == W0)
    c.want('and rwo-a kept its stage', c.generations(W0, c.rwo_a)['s'] == a['s'])


# --- readers at several workers ---

def readers(c):
    claim = c.lab.claim(c.shared)
    return claim['Format'], [(r['Worker'], r['Stage']) for r in claim.get('Readers') or []], claim['Highest']


def reads_on(c, worker, uid):
    count = len(c.lab.pod_log(worker, uid))
    right = pods.fixture_line(c.lab)
    lines = until(f'the reader at {worker} reads on', lambda: (lambda x: len(x) > count + 1 and x)(c.lab.pod_log(worker, uid)), 600)
    wrong = [x for x in lines if x != right]
    c.want(f'every check at {worker} was that of the fixture made here', not wrong, wrong[:3] or f'{len(lines)} checks, {right.split()[1]} files each')
    have = c.lab.container_starts(worker, uid)
    c.want(f'the reader at {worker} was never restarted', have == 1, have)


def rox_two_workers(c):
    first = pods.start(c.lab, 'read-0', W0, ['shared'], pods.READER)
    other = pods.start(c.lab, 'read-1', W1, ['shared'], pods.READER)
    form, two, highest = readers(c)
    c.want('the claim has format 2 and both workers, each with its own stage', form == 2 and sorted(w for w, _ in two) == [W0, W1] and len({s for _, s in two}) == 2, two)
    reads_on(c, W0, first)
    reads_on(c, W1, other)
    one = c.generations(W0, c.shared)
    pods.start(c.lab, 'read-0b', W0, ['shared'], pods.READER)
    now = c.generations(W0, c.shared)
    c.want('a second pod: one publication more, no new reader', now['s'] == one['s'] and len(now['g']) == 2 and readers(c)[1] == two, now['g'])
    keep = c.generations(W1, c.shared)
    pods.delete(c.lab, 'read-0', 'read-0b')
    until(f'{W0} has left the claim', lambda: [w for w, _ in readers(c)[1]] == [W1], 600)
    c.same(f'{W1}, after {W0} left', W1, c.shared, keep)
    reads_on(c, W1, other)
    pods.delete(c.lab, 'read-1')
    c.wait_free(c.shared)
    c.want('the highest stage number did not go down', readers(c)[2] >= highest, (highest, readers(c)[2]))


MUTATE = '''import os, sys
os.chdir(sys.argv[1])
def append():
    with open('big', 'ab') as f:
        f.write(b'x'); f.flush(); os.fsync(f.fileno())
for name, f in (('mkdir', lambda: os.mkdir('new')), ('create', lambda: open('new-file', 'x').close()), ('append', append),
                ('remove', lambda: os.remove('SHA256SUMS')), ('rename', lambda: os.rename('big', 'big2')), ('chmod', lambda: os.chmod('big', 0o777))):
    try:
        f(); print(name, 'WORKED')
    except OSError as err:
        print(name, err.strerror)
'''


def refuses_writes(c, what, path):
    out = c.lab.ssh(W1, f'python3 - {shlex.quote(path)}', MUTATE).splitlines()
    good = len(out) == 6 and all(x.split(' ', 1)[1] in ('Read-only file system', 'Permission denied') for x in out)
    c.want(f'{what}: root on the worker can change nothing', good, '; '.join(out))


def rox_no_writer(c):
    apply = lambda name, volume, mode: csi_vms.apply(c.lab, csi_vms.pv_and_claim(c.lab, name, volume, mode))
    swap = lambda drop, *keep: (drop_claim(c, drop), apply(*keep))
    swap('shared', 'wrong-rwo', c.shared, 'ReadWriteOnce')
    swap('rwo-a', 'wrong-rox', c.rwo_a, 'ReadOnlyMany')
    try:
        for name, volume, reason in (('wrong-rwo', c.shared, 'access-mode-refused'), ('wrong-rox', c.rwo_a, 'view-enforcement-missing')):
            uid = pods.create(c.lab, name, W1, [name])
            c.refused(f'a PV of the other kind for {volume.name}', uid, volume, 'FailedPrecondition', reason, claim=name)
            c.not_started('with the wrong kind', name)
            c.want(f'no stage and no claim of {volume.name}', c.lab.status(W1, volume)['Stage'] is None and c.free(volume))
            pods.delete(c.lab, name)
    finally:
        pods.delete(c.lab, 'wrong-rwo', 'wrong-rox')
        swap('wrong-rwo', 'shared', c.shared, 'ReadOnlyMany')
        swap('wrong-rox', 'rwo-a', c.rwo_a, 'ReadWriteOnce')
    first = pods.start(c.lab, 'read-0', W0, ['shared'], pods.READER)
    other = pods.start(c.lab, 'read-1', W1, ['shared'], pods.READER)
    mounts = {('stage' if '/globalmount' in m['target'] else 'pod'): m['target'] for m in c.lab.mounts(W1, c.shared)}
    refuses_writes(c, "the pod's mount", mounts['pod'])
    c.lab.ssh(W1, f'mount -i -o remount,rw,nosuid,nodev {shlex.quote(mounts["stage"])}')
    try:
        line = c.lab.ssh(W1, f'findmnt -no VFS-OPTIONS,FS-OPTIONS {shlex.quote(mounts["stage"])}').split()
        c.want('the worker mounted the stage read-write', all(x.split(',')[0] == 'rw' for x in line), line[0])
        refuses_writes(c, "the worker's own read-write mount", mounts['stage'])
    finally:
        c.lab.ssh(W1, f'mount -i -o remount,ro,nosuid,nodev {shlex.quote(mounts["stage"])}')
    reads_on(c, W0, first)
    reads_on(c, W1, other)


def drop_claim(c, name):
    """Deletes a PV and its claim; the volume stays (Retain)."""
    ns = c.lab.state['namespace']
    c.lab.kubectl('-n', ns, 'delete', 'pvc', name, '--ignore-not-found', '--timeout=80s')
    c.lab.kubectl('delete', 'pv', f'{ns}-{name}', '--ignore-not-found', '--timeout=80s')


# --- certificates ---

def all_status(c):
    for w in WORKERS:
        for v in c.lab.volumes.values():
            st = c.lab.status(w, v)
            c.want(f'Status of {v.name} for {w}: ready, the right kind', st['Ready'] and st.get('ReadOnly', False) == v.read_only)


def cert_issue(c):
    lab = c.lab
    for w in WORKERS:
        for v in lab.volumes.values():
            where = f'{CREDENTIALS}/{v.uuid}'
            text = lab.ssh(w, f'openssl x509 -in {where}/node.crt -noout -ext subjectAltName,extendedKeyUsage')
            names = [x.strip() for x in text.splitlines() if ':' in x and 'X509v3' not in x]
            uri = f'URI:homelabfs-csi://{lab.state["cluster"]}/node/{w}'
            c.want(f"{w}'s certificate for {v.name}: its one name, client only", names == [uri] and 'TLS Web Client Authentication' in text and 'Server' not in text, names)
            modes = lab.ssh(w, f'stat -c %a:%U {where} {where}/node.key').split() + lab.ssh(host_of(w), f'stat -f %Lp:%Su /hfs/keys/{v.name} /hfs/keys/{v.name}/api.key').split()
            c.want('the keys are root\'s alone', modes == ['700:root', '600:root'] * 2, modes)
            server = lab.ssh(host_of(w), f'openssl x509 -in /hfs/keys/{v.name}/api.crt -noout -ext subjectAltName')
            c.want(f"{host_of(w)}'s certificate has its address", f'IP Address:{wire(host_of(w))}' in server)
    keys = sorted(p.name for p in (lab.dir / 'ca').rglob('*.key'))
    c.want('here are only keys of CAs', set(keys) == {'clients.key', *(f'{v}.key' for v in lab.volumes)}, keys)
    unit, _ = lab.driver_unit(W1)
    c.want('the driver runs with the check for distinct CAs', '--distinct-server-cas=true' in lab.ssh(W1, f'systemctl show -p ExecStart {unit}'))
    all_status(c)
    for v in lab.volumes.values():
        c.want(f'{v.name} has a claim that nobody holds', c.free(v))


def restart_driver(c, starts=None):
    """Restarts the driver at W1 by deleting its pod. With starts it must not start, and say this."""
    since = int(c.lab.ssh(W1, 'date +%s')) + 1  # the journal's @ is in whole seconds: nothing of the driver before
    time.sleep(1)
    old, _ = c.lab.driver_unit(W1)
    c.lab.kubectl('-n', DRIVER_NS, 'delete', 'pod', *c.driver_pod(W1), '--wait=true', '--timeout=300s', timeout=320)
    if starts is None:
        c.new_driver(W1, old)
        # an active unit is not yet registered; a pod before that gets kubelet's answer, not the driver's
        until(f'the driver at {W1} is registered', lambda: csi_vms.driver_ready(c.lab, [W1]), 900, 5)
        return
    journal = lambda: c.lab.ssh(W1, f"journalctl --since=@{since} --no-pager -o cat -u 'homelabfs-csi-node-*'")
    try:
        until('the driver says why it does not start', lambda: starts in journal(), 600)
    except LabError as err:
        raise Failed(f'the driver never said "{starts}": {journal()[-600:]}') from err
    # systemd's own lines have the unit's description, so the driver's message is matched as it logs it
    for _ in range(2):  # and not at one of its next attempts either
        time.sleep(15)
        c.want(f'the driver does not start: "{starts}"', '"msg":"CSI node service"' not in journal())


def cert_refuse(c):
    lab, a, b = c.lab, c.rwo_a, c.rwo_b
    ca, there = lab.dir / 'ca' / lab.state['certificates'], f'{CREDENTIALS}/{b.uuid}'
    uid = pods.start(lab, 'cert', W1, ['rwo-a'])
    before = c.generations(W1, a)
    wrong = lab.dir / 'ca' / 'wrong'
    csi_pki.new_ca(wrong, 'foreign')
    lab.ssh(W1, f'umask 077; rm -rf /root/good; cp -a {there} /root/good')
    again = csi_pki.new_ca(wrong, 'reissued', ca / 'rwo-a.key').read_text()
    signed = lambda signer, days, name=W1: csi_pki.sign(signer, lab.ssh(W1, f'openssl req -new -key {there}/node.key -subj /CN={name}'), csi_pki.worker_name(lab.state['cluster'], name), days)
    no_start = [('the CA of rwo-a for rwo-b', {'host-ca.crt': (ca / 'rwo-a.crt').read_text()}, 'server CA already used by another volume'),
                ('the same CA key in a new certificate', {'host-ca.crt': again}, 'server CA already used by another volume'),
                (f"a certificate for {W0}", {'node.crt': signed(ca / 'clients.crt', 1, W0)}, f"the certificate is not worker {W1}'s"),
                ('an expired certificate', {'node.crt': signed(ca / 'clients.crt', 0)}, 'is not valid now')]
    start = [('an unknown CA for the host', {'host-ca.crt': (wrong / 'foreign.crt').read_text()}), ('the right name from a foreign CA', {'node.crt': signed(wrong / 'foreign.crt', 1)})]

    def put(files):
        lab.ssh(W1, f'cp -a /root/good/. {there}/')
        for name, content in files.items():
            lab.put(W1, f'{there}/{name}', content)
    try:
        for what, files, says in no_start:
            c.step(f'wrong: {what}')
            put(files)
            restart_driver(c, says)
            c.want('the running pod keeps its mounts', len(lab.mounts(W1, a)) == len(before['mounts']))
        for what, files in start:
            c.step(f'wrong: {what}')
            put(files)
            restart_driver(c)
            size = lab.log_size(host_of(W1), b)
            blocked = pods.create(lab, 'cert-b', W1, ['rwo-b'])
            c.refused(what, blocked, b, 'Unavailable', 'host-unreachable')
            if 'node.crt' in files:
                until('the host logs a security event', lambda: 'hostapi-handshake-failed' in lab.log_since(host_of(W1), b, size), 120)
                c.step('seen: the host logged hostapi-handshake-failed')
            c.not_started(what, 'cert-b')
            c.want('no claim and no mount of rwo-b', c.free(b) and not lab.mounts(W1, b))
            second = pods.start(lab, 'cert-2', W1, ['rwo-a'])
            c.want('rwo-a still works', second in c.generations(W1, a)['g'])
            pods.delete(lab, 'cert-b', 'cert-2')
    finally:
        put({})
        lab.ssh(W1, 'rm -rf /root/good')
        lab.kubectl('-n', DRIVER_NS, 'delete', 'pod', *c.driver_pod(W1), '--wait=true', '--timeout=300s', timeout=320)
        until('the driver is back with its own files', lambda: csi_vms.driver_ready(lab), 900, 5)
    c.same('after all wrong sets', W1, a, before)
    c.writes_go_on('after all wrong sets', W1, uid)
    pods.start(lab, 'cert-b', W1, ['rwo-b'])
    c.step('with the right set back rwo-b works')


def cert_renew(c):
    """The procedure of CSI-deployment.md, "Renewing certificates", with new keys and new CAs for all."""
    lab = c.lab
    kept = pods.start(lab, 'before', W1, ['rwo-a'])
    confirmed = c.confirmed(W1, kept)
    pods.delete(lab, 'before')
    for v in lab.volumes.values():
        c.wait_free(v)
    highest = {v.name: lab.claim(v)['Highest'] for v in lab.volumes.values()}
    lab.kubectl('label', 'nodes', '--all', '--overwrite', 'homelabfs.buetow.org/canary=false')
    until('the drivers have stopped', lambda: not any(lab.driver_unit(w)[1] for w in WORKERS), 600)
    for w in WORKERS:
        for v in lab.volumes.values():
            lab.signal(host_of(w), v, 'TERM')
        for v in lab.volumes.values():
            until(f'the supervisor of {v.name} at {host_of(w)} stopped', lambda v=v, w=w: lab.ssh(host_of(w), f'kill -0 $(cat {v.dir}/pid) 2>/dev/null || echo ended').strip() == 'ended', 300)
    c.step('all pods, drivers and supervisors have ended; every stop was accepted')
    ends = lambda: {(w, v.name): lab.ssh(w, f'openssl x509 -in {CREDENTIALS}/{v.uuid}/node.crt -noout -serial -enddate') for w in WORKERS for v in lab.volumes.values()}
    was = ends()
    csi_pki.issue_all(lab, 'second')
    lab.save()
    c.want('every certificate is another one', not set(was.values()) & set(ends().values()))
    seen = {(w, v.name): len(lab.supervisor(host_of(w), v)) for w in WORKERS for v in lab.volumes.values()}
    for w in WORKERS:
        for v in lab.volumes.values():
            lab.supervise(host_of(w), v)
    for w in WORKERS:
        for v in lab.volumes.values():
            csi_vms.wait_serving(lab, host_of(w), v, seen[w, v.name])
            until('ServingReady', lambda v=v, w=w: lab.status(w, v)['Ready'], 300)
    lab.kubectl('label', 'nodes', '--all', '--overwrite', 'homelabfs.buetow.org/canary=true')
    until('the drivers are back', lambda: csi_vms.driver_ready(lab), 900, 5)
    all_status(c)
    pods.start(lab, 'after-a', W1, ['rwo-a'])
    pods.start(lab, 'after-b', W0, ['rwo-b'])
    pods.start(lab, 'after-0', W0, ['shared'], pods.READER)
    pods.start(lab, 'after-1', W1, ['shared'], pods.READER)
    for v in lab.volumes.values():
        now = lab.claim(v)
        c.want(f'the claim of {v.name} goes on', now['Highest'] > highest[v.name], (highest[v.name], now['Highest']))
    c.all_there(W1, 'after-a', confirmed, kept)
    old = f'/root/old-credentials/before-second/{c.rwo_a.name}'
    good = f'{CREDENTIALS}/{c.rwo_a.uuid}'
    lab.ssh(W1, f'umask 077; rm -rf /root/mixed; mkdir /root/mixed; cp {old}/node.crt {old}/node.key /root/mixed/; cp {good}/host-ca.crt /root/mixed/')
    for what, where, says in (('the host refuses the old client certificate', '/root/mixed', 'ALERT'), ('a client with the whole old set does not trust the new host', old, 'CERTIFICATE_VERIFY_FAILED')):
        c.want('the right set works just before', lab.status(W1, c.rwo_a)['Ready'])
        error = lab.ask(W1, c.rwo_a, 'Status', credentials=where).get('Error') or {}
        c.want(what, error.get('Code') == 'unreachable' and says in error['Reason'].upper(), error or 'IT WORKED')
        c.want('and just after', lab.status(W1, c.rwo_a)['Ready'])
    lab.ssh(W1, 'rm -rf /root/mixed')


ORDER = {'CERT-issue': cert_issue, 'K01-pod': k01_pod, 'K01-driver': k01_driver, 'K01-daemon-planned': k01_daemon_planned, 'K01-daemon-killed': k01_daemon_killed,
         'K01-probe-restart': csi_probe.probe_restart, 'K01-probe-gap': csi_probe.probe_gap,
         'K03-repeat': k03_repeat, 'K03-stale': k03_stale, 'K04-daemon-hangs': k04_daemon_hangs, 'K04-mount-gone': k04_mount_gone, 'K05-uneven': k05_uneven,
         'K05-crosswise': k05_crosswise, 'ROX-two-workers': rox_two_workers, 'ROX-no-writer': rox_no_writer, 'CERT-refuse': cert_refuse, 'CERT-renew': cert_renew,
         'K02-partition': k02_partition, 'K01-guest-cut': k01_guest_cut}


# --- running them ---

def end_pods(c):
    """The normal end of every pod, and with it of every stage. Nothing is forced."""
    names = [p['metadata']['name'] for p in json.loads(c.lab.kubectl('-n', c.lab.state['namespace'], 'get', 'pods', '-o', 'json'))['items']]
    if names:
        pods.delete(c.lab, *names)


def clean(c):
    """What must hold before and after a case: "" or what does not."""
    lab = c.lab
    for v in lab.volumes.values():
        if not c.free(v):
            return f'the claim of {v.name} is held'
        for w in WORKERS:
            if c.supervisor_states(w, v)[-1:] != ['serving']:
                return f'{v.name} at {host_of(w)} is not served'
            if lab.status(w, v)['Stage']:
                return f'{v.name} has a stage at {host_of(w)}'
    left = [m for w in WORKERS for m in lab.mounts(w)]
    return f'mounts are left: {left}' if left else ''


def wait_clean(c, timeout):
    try:
        until('clean', lambda: not clean(c), timeout, 5)
    except LabError:
        return clean(c)
    return ''


def one(lab, name, where):
    """Runs a case; returns its line of the result."""
    c = Case(lab, name, where)
    print(name, flush=True)
    try:
        wrong = wait_clean(c, 60)
        if wrong:
            raise Skip(wrong)
        since = {v.name: lab.claim_at(v)[1] for v in (c.rwo_a, c.rwo_b)}
        ORDER[name](c)
        if name != 'K01-guest-cut':
            end_pods(c)
            wrong = wait_clean(c, 600)
            c.want('afterwards nothing is left', not wrong, wrong)
        for v in (c.rwo_a, c.rwo_b):
            moves_only_when_free(c, v, since[v.name])
        line = f'PASS {name}'
    except Skip as err:
        line = f'SKIP {name}: {err}'
    except Untested as err:
        line = f'UNTESTED {name}: {err}'
    except Exception as err:  # whatever went wrong, the case has not shown what it had to
        traceback.print_exc(file=c.log)
        line = f'FAIL {name}: {type(err).__name__}: {err}'
    if not line.startswith('PASS'):
        collect(c)
    c.step(line)
    c.log.close()
    return line.replace('\n', ' ')[:700]


def collect(c):
    """What a person needs to judge a case that did not pass."""
    looks = {'events.txt': lambda: c.lab.kubectl('get', 'events', '-A', '-o', 'wide'), 'pods.txt': lambda: c.lab.kubectl('get', 'pods', '-A', '-o', 'yaml')}
    for w in WORKERS:
        looks[f'{w}.driver.txt'] = lambda w=w: c.lab.ssh(w, "journalctl --no-pager -n 400 -u 'homelabfs-csi-node-*'")
        looks[f'{w}.kernel.txt'] = lambda w=w: c.lab.ssh(w, 'journalctl -k -b --no-pager -o short-monotonic')
        looks[f'{w}.mounts.txt'] = lambda w=w: c.lab.ssh(w, 'cat /proc/1/mountinfo')
        for v in c.lab.volumes.values():
            looks[f'{host_of(w)}.{v.name}.txt'] = lambda w=w, v=v: c.lab.ssh(host_of(w), f'tail -n 200 {v.dir}/out.jsonl {v.dir}/log')
    for name, look in looks.items():
        try:
            (c.dir / name).write_text(look())
        except LabError as err:
            (c.dir / name).write_text(f'not collected: {err}\n')


def versions(lab):
    kernel = [lab.ssh(vm, 'uname -r').strip() for vm in (WORKERS[1], host_of(W1))]
    git = lambda *args: run(['git', '-C', csi_vms.csi_lab.REPO, *args]).strip()
    cases = git('rev-parse', 'HEAD') + (' and changes' if git('status', '--porcelain', '--', 'tools/cloud') else '')
    return [f'commit {lab.state["commit"]}, cases of {cases}', f'k3s {lab.ssh(W0, "k3s --version").split()[2]}, Rocky {kernel[0]}, FreeBSD {kernel[1]}',
            f'SELinux {lab.ssh(W1, "getenforce").strip()}, KVM {"yes" if os.access("/dev/kvm", os.W_OK) else "no"}'] + [f'{n} {r}' for n, r in lab.state['images'].items()]


def run_cases(lab, names):
    """Runs the named cases, or all. The result has a line for every one, whatever happens."""
    unknown = [n for n in names if n not in ORDER]
    if unknown:
        raise LabError(f'no such case: {unknown}; there are {list(ORDER)}')
    chosen = [n for n in ORDER if n in names] if names else list(ORDER)
    where = lab.dir / 'runs' / time.strftime('%Y%m%dT%H%M%SZ', time.gmtime())
    where.mkdir(parents=True)
    head, lines, failed = [f'CSI with two workers in VMs, {time.strftime("%FT%TZ", time.gmtime())}', *versions(lab)], [], ''
    for name in chosen:
        lines.append(f'SKIP {name}: {failed} did not pass, and everything is kept as it was' if failed else one(lab, name, where))
        failed = failed or ('' if lines[-1].startswith('PASS ') else name)
        (where / 'result.txt').write_text('\n'.join([*head, *lines, '']))
    count = {w: sum(x.startswith(w + ' ') for x in lines) for w in ('PASS', 'FAIL', 'SKIP', 'UNTESTED')}
    total = f'total: {", ".join(f"{n} {w}" for w, n in count.items())}, of {len(ORDER)} cases'
    (where / 'result.txt').write_text('\n'.join([*head, *lines, total, '']))
    print('\n'.join([*lines, total, f'{where}/result.txt']))
    return 0 if count['PASS'] == len(lines) else 1


def tidy(lab):
    """After somebody has looked at a failure: the operator's SIGHUP where a supervisor refuses, and the normal end of
    all pods, so that the next run can begin."""
    c = Case(lab, 'tidy', lab.dir / 'runs' / time.strftime('tidy-%Y%m%dT%H%M%SZ', time.gmtime()))
    for w in WORKERS:
        for v in lab.volumes.values():
            if c.supervisor_states(w, v)[-1:] == ['refusing']:
                c.hangup(w, v)
    end_pods(c)
    if csi_probe.KEY in csi_probe.config_of(c):
        csi_probe.set_key(c, False)
    wrong = wait_clean(c, 600)
    c.step(wrong or 'clean')
    return 1 if wrong else 0
