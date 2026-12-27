"""The pods of the CSI cases, and what is read from them."""
import json
import re

from csi_lab import LabError, until

UID = 65532
# One line after another, each synced; "ok N" is printed only after the sync, so N is confirmed.
WRITER = 'f=$DIR/$NAME.log; i=0; while :; do if echo "$i" >>$f && sync $f; then echo "ok $i"; else echo "ERR $i"; fi; i=$((i+1)); sleep 0.3; done'
READER = 'cd $DIR; while :; do if sha256sum -c SHA256SUMS >/tmp/sums 2>&1; then echo "ok $(grep -c OK /tmp/sums)"; else echo "ERR"; tail -n 3 /tmp/sums; fi; sleep 2; done'
IDLE = 'echo "ok 0"; while :; do sleep 1; done'
REFUSAL = re.compile(r'code = (\w+) desc = ([a-z0-9-]+)')


def spec(lab, name, worker, claims, script):
    """One pod on one worker. DIR is the first volume's directory that the pod may write, or its root to read."""
    read_only = script == READER
    return {'apiVersion': 'v1', 'kind': 'Pod', 'metadata': {'name': name, 'namespace': lab.state['namespace']},
            'spec': {'nodeName': worker, 'terminationGracePeriodSeconds': 2, 'automountServiceAccountToken': False, 'enableServiceLinks': False,
                     'tolerations': [{'operator': 'Exists'}],  # a partition must not end the pod before the case does
                     'securityContext': {'runAsNonRoot': True, 'runAsUser': UID, 'runAsGroup': UID, 'seccompProfile': {'type': 'RuntimeDefault'}},
                     'volumes': [{'name': c, 'persistentVolumeClaim': {'claimName': c}} for c in claims],
                     'containers': [{'name': 'c', 'image': lab.state['images']['busybox'], 'command': ['sh', '-c', script],
                                     'env': [{'name': 'NAME', 'value': name}, {'name': 'DIR', 'value': f'/v/{claims[0]}' + ('' if read_only else '/data')}],
                                     'securityContext': {'allowPrivilegeEscalation': False, 'capabilities': {'drop': ['ALL']}},
                                     'volumeMounts': [{'name': c, 'mountPath': f'/v/{c}'} for c in claims]}]}}


def create(lab, name, worker, claims, script=WRITER):
    """Creates the pod and returns its UID, whether it can start or not."""
    lab.kubectl('create', '-f', '-', text=json.dumps(spec(lab, name, worker, claims, script)))
    return lab.pod(name)['metadata']['uid']


def container(pod):
    found = (pod or {}).get('status', {}).get('containerStatuses') or [{}]
    return found[0]


def running(lab, name, timeout=600):
    """Waits until the container runs and has printed its first line; returns the pod."""
    def look():
        pod = lab.pod(name)
        return pod and container(pod).get('state', {}).get('running') and lab.pod_log(pod['spec']['nodeName'], pod['metadata']['uid']) and pod
    return until(f'{name} runs', look, timeout)


def start(lab, name, worker, claims, script=WRITER):
    create(lab, name, worker, claims, script)
    return running(lab, name)['metadata']['uid']


def delete(lab, *names):
    lab.kubectl('-n', lab.state['namespace'], 'delete', 'pod', *names, '--ignore-not-found', '--wait=true', '--timeout=400s', timeout=420)


def execute(lab, name, script, timeout=120):
    """A shell in the pod; returns the finished process."""
    return lab.kubectl('-n', lab.state['namespace'], 'exec', name, '--', 'sh', '-c', script, timeout=timeout, check=False)


def written(lines):
    """(confirmed numbers, failed lines) of a writer's output."""
    confirmed = [int(x.split()[1]) for x in lines if x.startswith('ok ')]
    return confirmed, [x for x in lines if not x.startswith('ok ')]


def refusals(lab, uid):
    """[(count, code, reason)] of the driver's answers that kubelet reported for the pod. An event that has none
    of the driver's codes counts with its text as the reason, so it can never look like an expected one."""
    out = []
    for count, message in lab.refusals(uid):
        found = REFUSAL.search(message)
        out.append((count, *found.groups()) if found else (count, '?', message[:200]))
    return out


def container_pid(lab, worker, uid):
    out = lab.ssh(worker, f'c=$(k3s crictl ps -q --label io.kubernetes.pod.uid={uid}) && k3s crictl inspect -o go-template --template "{{{{.info.pid}}}}" $c').strip()
    if not out.isdigit():
        raise LabError(f'no process of pod {uid}: {out!r}')
    return int(out)
