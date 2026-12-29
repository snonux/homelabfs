"""The pods of the CSI cases, and what is read from them."""
import hashlib
import json
import re
import tarfile

from csi_lab import LabError, until

UID = 65532
# One line after another into every volume of the pod. dd writes and syncs through one open file, so
# "ok N" is printed only after fsync confirmed N everywhere. Its error text goes with the failed line.
# NAME is the pod's UID: the volumes live through all cases, so a file of an earlier pod must never answer.
WRITER = '''i=0; while :; do bad=; for d in $DIRS; do echo "$i" | dd of=$d/$NAME.log oflag=append conv=notrunc,fsync 2>/tmp/err || bad="$bad $d: $(cat /tmp/err)"; done
if [ -z "$bad" ]; then echo "ok $i"; else echo "ERR $i" $bad; fi; i=$((i+1)); sleep 0.3; done'''
# The number of files that were right, and the hash of the list itself: a short list is another line.
READER = '''cd $DIRS; while :; do if sha256sum -c SHA256SUMS >/tmp/sums 2>&1; then echo "ok $(grep -c ": OK$" /tmp/sums) $(sha256sum <SHA256SUMS | cut -d" " -f1)"
else echo "ERR" $(grep -v ": OK$" /tmp/sums | head -n 3); fi; sleep 2; done'''
IDLE = 'echo "ok 0"; while :; do sleep 1; done'
# The driver's form is "reason: text". What gRPC says by itself has spaces before any colon.
REFUSAL = re.compile(r'code = (\w+) desc = ([a-z0-9]+(?:-[a-z0-9]+)*)(?::|$)')
OWN_LIMIT = re.compile(r'code = DeadlineExceeded desc = (?:context deadline exceeded|stream terminated)')
FOR_VOLUME = re.compile(r'for volume "([^"]+)"')
# What a slow, emulated machine can answer in between (the plan, "What the VMs cannot show"). Kubelet's
# own time limit has no reason of the driver. The last answer must still be the expected one.
NO_ANSWER = "kubelet's own time limit"
TRANSIENT = {'host-unreachable', 'host-deadline', 'call-running', NO_ANSWER}


class WrongOutput(Exception):
    """A pod started and its volume did not do what it had to. No LabError: nothing waits this away."""


def fixture_line(lab):
    """What a reader prints for the fixture that this run made, and nothing else is right."""
    with tarfile.open(lab.dir / 'fixture.tar') as t:
        sums = t.extractfile('SHA256SUMS').read()
    return f'ok {len(sums.splitlines())} {hashlib.sha256(sums).hexdigest()}'


def spec(lab, name, worker, claims, script, probe=None):
    """One pod on one worker. DIRS has each volume's directory that the pod may write, or its root to read."""
    sub = '' if script == READER else '/data'
    extra = {'livenessProbe': probe} if probe else {}
    return {'apiVersion': 'v1', 'kind': 'Pod', 'metadata': {'name': name, 'namespace': lab.state['namespace']},
            'spec': {'nodeName': worker, 'terminationGracePeriodSeconds': 2, 'automountServiceAccountToken': False, 'enableServiceLinks': False,
                     'tolerations': [{'operator': 'Exists'}],  # a partition must not end the pod before the case does
                     'securityContext': {'runAsNonRoot': True, 'runAsUser': UID, 'runAsGroup': UID, 'seccompProfile': {'type': 'RuntimeDefault'}},
                     'volumes': [{'name': c, 'persistentVolumeClaim': {'claimName': c}} for c in claims],
                     'containers': [{'name': 'c', 'image': lab.state['images']['busybox'], 'command': ['sh', '-c', script],
                                     'env': [{'name': 'NAME', 'valueFrom': {'fieldRef': {'fieldPath': 'metadata.uid'}}}, {'name': 'DIRS', 'value': ' '.join(f'/v/{c}{sub}' for c in claims)}],
                                     'securityContext': {'allowPrivilegeEscalation': False, 'capabilities': {'drop': ['ALL']}},
                                     'volumeMounts': [{'name': c, 'mountPath': f'/v/{c}'} for c in claims], **extra}]}}


def create(lab, name, worker, claims, script=WRITER, probe=None):
    """Creates the pod and returns its UID, whether it can start or not."""
    lab.kubectl('create', '-f', '-', text=json.dumps(spec(lab, name, worker, claims, script, probe)))
    return lab.pod(name)['metadata']['uid']


def container(pod):
    found = (pod or {}).get('status', {}).get('containerStatuses') or [{}]
    return found[0]


def running(lab, name, timeout=600, first='ok '):
    """Waits until the container runs and has printed its first line, which must be a right one; returns the pod."""
    def look():
        pod = lab.pod(name)
        if not pod or not container(pod).get('state', {}).get('running'):
            return None
        lines = lab.pod_log(pod['spec']['nodeName'], pod['metadata']['uid'])
        return (pod, lines) if lines else None
    pod, lines = until(f'{name} runs', look, timeout)
    if not lines[0].startswith(first):
        raise WrongOutput(f'{name} began with {lines[0][:300]!r}, not with {first!r}')
    return pod


def start(lab, name, worker, claims, script=WRITER):
    create(lab, name, worker, claims, script)
    return running(lab, name, first=fixture_line(lab) if script == READER else 'ok ')['metadata']['uid']


def delete(lab, *names, wait=True):
    lab.kubectl('-n', lab.state['namespace'], 'delete', 'pod', *names, '--ignore-not-found', *(['--wait=true', '--timeout=400s'] if wait else ['--wait=false']), timeout=420)


def execute(lab, name, script, timeout=120):
    """A shell in the pod; returns the finished process."""
    return lab.kubectl('-n', lab.state['namespace'], 'exec', name, '--', 'sh', '-c', script, timeout=timeout, check=False)


def written(lines):
    """(confirmed numbers, failed lines) of a writer's output."""
    confirmed = [int(x.split()[1]) for x in lines if x.startswith('ok ')]
    return confirmed, [x for x in lines if not x.startswith('ok ')]


def refusals(lab, uid, pv):
    """The driver's answers that kubelet reported for this pod and this PV: {(code, reason): count}, and the
    newest one. A text without the driver's form is kept as a reason, so it never looks like an expected one."""
    counts, newest = {}, ('', None)
    for count, message, at in lab.refusals(uid):
        volume = FOR_VOLUME.search(message)
        if not volume or volume.group(1) != pv:
            continue
        found = REFUSAL.search(message)
        answer = found.groups() if found else ('?', message[:200])
        if OWN_LIMIT.search(message):  # kubelet gave up waiting; the driver said nothing. mount-running, say, stays what it is
            answer = ('DeadlineExceeded', NO_ANSWER)
        counts[answer] = counts.get(answer, 0) + count
        newest = max(newest, (at, answer), key=lambda x: x[0])
    return counts, newest[1]


def container_pid(lab, worker, uid):
    out = lab.ssh(worker, f'c=$(k3s crictl ps -q --label io.kubernetes.pod.uid={uid}) && k3s crictl inspect -o go-template --template "{{{{.info.pid}}}}" $c').strip()
    if not out.isdigit():
        raise LabError(f'no process of pod {uid}: {out!r}')
    return int(out)
