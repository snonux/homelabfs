#!/usr/bin/env python3
"""Offline tests of csi_vms.py and its modules: what they send, how they read answers, and that
a case which could not be judged is never a PASS. No VM, no network; openssl only.

  python3 -m unittest tools/cloud/test_csi_vms.py
"""
import json
import pathlib
import re
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import csi_cases as cases
import csi_lab
import csi_pki
import csi_pods as pods
import csi_probe as probe
import csi_vms

PLAN = csi_lab.REPO / 'docs/design/Canary-plan/10-csi-cases.md'


def lab_in(tmp):
    lab = csi_lab.Lab(tmp)
    lab.volumes = {v.name: v for v in csi_lab.new_volumes()}
    lab.state = {'cluster': '11111111-2222-4333-8444-555555555555', 'run': 'ab12', 'namespace': 'hfs-ab12',
                 'images': {n: f'r/{n}@sha256:{"0" * 64}' for n in ('busybox', 'driver', 'registrar', 'pause')}}
    lab.dir.mkdir()
    return lab


class Offline(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = pathlib.Path(tmp.name)
        self.lab = lab_in(self.tmp)


class Reaching(Offline):
    def test_only_the_four_vms(self):
        for name in ('f3', 'r2', 'hfs-test0', '-oProxyCommand=x'):
            with mock.patch.object(csi_lab, 'run') as run, self.assertRaises(csi_lab.LabError):
                self.lab.ssh(name, 'true')
            run.assert_not_called()

    def test_each_worker_has_its_own_host_and_addresses(self):
        self.assertEqual([csi_lab.host_of(w) for w in csi_lab.WORKERS], list(csi_lab.HOSTS))
        every = [csi_lab.wire(v, n) for v in csi_lab.SSH_PORTS for n in (77, 78)]
        self.assertEqual(len(set(every)), 8)

    def test_a_download_with_another_digest_is_refused(self):
        (self.tmp / 'dl').mkdir()
        (self.tmp / 'dl/x').write_text('something else')
        with mock.patch.object(csi_vms, 'VMS', self.tmp), self.assertRaisesRegex(csi_lab.LabError, 'digest'):
            csi_vms.fetch('https://example.invalid/x', 'x', '0' * 64)


class Sent(Offline):
    def test_the_filter_is_the_specifications(self):
        rules = csi_lab.filter_rules((csi_lab.REPO / 'docs/spec/CSI-deployment.md').read_text(), '10.77.0.30', '10.77.0.20')
        self.assertNotRegex(rules, r'\b(INTERFACE|NETWORK|GUEST|HOST)\b')
        self.assertIn('oifname "eth1" ip saddr 10.77.0.30 ip daddr 10.77.0.20 tcp sport 1-1023 accept', rules)
        self.assertIn('ip daddr 10.77.0.0/24 counter drop', rules)

    def test_configurations(self):
        shared, a = self.lab.volumes['shared'], self.lab.volumes['rwo-a']
        plain = json.loads(csi_vms.host_config(a, 'n', 'csi-w1', False))
        self.assertNotIn('nfs_csi', plain)
        self.assertEqual((plain['nfs_listen'], plain['nfs_client']), ('10.77.0.21:20490', '10.77.0.31'))
        csi = json.loads(csi_vms.csi_config(self.lab, shared, 'csi-w0'))
        self.assertTrue(csi['shared_readers'])
        self.assertEqual({k: v.rsplit('/', 1)[1] for k, v in csi.items() if k in ('api_cert', 'api_' 'key', 'api_client_ca')}, {'api_cert': 'api.crt', 'api_' 'key': 'api.key', 'api_client_ca': 'client-ca.crt'})
        self.assertNotIn('shared_readers', json.loads(csi_vms.csi_config(self.lab, a, 'csi-w0')))
        nodes = json.loads(csi_vms.driver_config(self.lab)['data']['nodes.json'])['nodes']
        self.assertEqual([list(n) for n in nodes], [['node', 'worker', 'host_apis', 'distinct_server_cas']] * 2)

    def test_the_repositorys_manifests_are_filled(self):
        text = csi_vms.manifests(self.lab)
        self.assertNotIn('${', text)
        self.assertIn('kind: DaemonSet', text)

    def test_pods_pass_restricted_pod_security(self):
        p = pods.spec(self.lab, 'p', 'csi-w0', ['rwo-a', 'rwo-b'], pods.WRITER)['spec']
        c = p['containers'][0]
        self.assertTrue(p['securityContext']['runAsNonRoot'])
        self.assertEqual(c['securityContext'], {'allowPrivilegeEscalation': False, 'capabilities': {'drop': ['ALL']}})
        self.assertIn('@sha256:', c['image'])
        self.assertEqual(c['env'][0], {'name': 'NAME', 'valueFrom': {'fieldRef': {'fieldPath': 'metadata.uid'}}})  # no file of an earlier pod
        self.assertEqual({m['mountPath'] for m in c['volumeMounts']}, {'/v/rwo-a', '/v/rwo-b'})

    def test_a_cut_drops_both_directions(self):
        rules = cases.cut_rules(78, 'eth2')
        self.assertEqual(len(re.findall(r'ifname "eth2" drop', rules)), 3)
        self.assertEqual(rules.count('{'), rules.count('}'))


class Certificates(Offline):
    def test_names_and_usages(self):
        ca = csi_pki.new_ca(self.tmp / 'ca', 'clients')
        request = csi_lab.run(['openssl', 'req', '-new', '-newkey', 'ed25519', '-noenc', '-keyout', self.tmp / 'k', '-subj', '/CN=x', '-addext', 'subjectAltName=DNS:evil'])
        cert = csi_pki.sign(ca, request, csi_pki.worker_name('C', 'csi-w0'))
        text = csi_lab.run(['openssl', 'x509', '-noout', '-text'], cert)
        self.assertIn('URI:homelabfs-csi://C/node/csi-w0', text)
        self.assertNotIn('evil', text)
        self.assertIn('TLS Web Client Authentication', text)
        self.assertIn('CA:FALSE', text)

    def test_only_a_request_is_signed(self):
        ca = csi_pki.new_ca(self.tmp / 'ca', 'clients')
        key = '-----BEGIN ' 'PRIVATE KEY-----\n'  # in two parts: premerge.sh looks for the whole
        for text in ('', key, key + '-----BEGIN CERTIFICATE REQUEST-----'):
            with self.assertRaises(csi_lab.LabError):
                csi_pki.sign(ca, text, '')

    def test_a_reissued_ca_has_the_same_key(self):
        first = csi_pki.new_ca(self.tmp / 'ca', 'a')
        again = csi_pki.new_ca(self.tmp / 'b', 'other', first.with_suffix('.key'))
        key = lambda p: csi_lab.run(['openssl', 'x509', '-in', p, '-noout', '-pubkey'])
        self.assertEqual(key(first), key(again))
        self.assertNotEqual(first.read_text(), again.read_text())


class Read(Offline):
    def test_mounts(self):
        line = '612 30 0:52 / /var/lib/kubelet/x/globalmount rw,nosuid shared:3 - nfs 10.77.0.21:/ rw,vers=3,port=20490,mountport=20490,addr=10.77.0.21\n'
        self.assertEqual(csi_lab.parse_mounts(line)[0]['port'], 20490)
        with mock.patch.object(self.lab, 'ssh', return_value=line):
            self.assertEqual(len(self.lab.mounts('csi-w1', self.lab.volumes['rwo-a'])), 1)
            self.assertEqual(self.lab.mounts('csi-w1', self.lab.volumes['rwo-b']), [])

    def test_a_failed_write_is_seen(self):
        self.assertEqual(pods.written(['ok 0', 'ok 1', 'ERR 2', 'ok 3', 'sh: write error']), ([0, 1, 3], ['ERR 2', 'sh: write error']))

    def test_refusals_keep_what_they_do_not_know(self):
        pv = self.lab.pv('rwo-a')
        texts = [(4, event(pv, 'Unavailable', 'claim-held'), '1'), (1, f'MountVolume.SetUp failed for volume "{pv}" : something else', '3'),
                 (2, event(self.lab.pv('rwo-b'), 'Unavailable', 'not-ready'), '4'), (1, 'timed out waiting for the condition', '5')]
        with mock.patch.object(self.lab, 'refusals', return_value=texts):
            counts, newest = pods.refusals(self.lab, 'u', pv)
        self.assertEqual(counts.pop(('Unavailable', 'claim-held')), 4)
        self.assertEqual([k[0] for k in counts], ['?'])
        self.assertEqual(newest[0], '?')

    def test_only_kubelets_own_time_limit_is_no_answer(self):
        pv = self.lab.pv('rwo-a')
        head = f'MountVolume.MountDevice failed for volume "{pv}" : rpc error: code = '
        for text, answer in (('DeadlineExceeded desc = context deadline exceeded', ('DeadlineExceeded', pods.NO_ANSWER)),
                             ('DeadlineExceeded desc = mount-running: the mount still runs', ('DeadlineExceeded', 'mount-running')),
                             ('Internal desc = records-failed: context deadline exceeded', ('Internal', 'records-failed')),
                             ('Unavailable desc = connection error: desc = x', ('?', (head + 'Unavailable desc = connection error: desc = x')[:200]))):
            with mock.patch.object(self.lab, 'refusals', return_value=[(1, head + text, '1')]):
                self.assertEqual(pods.refusals(self.lab, 'u', pv)[1], answer)
        self.assertNotIn('mount-running', pods.TRANSIENT)

    def test_a_reader_must_begin_with_the_fixture(self):
        pod = {'metadata': {'uid': 'u'}, 'spec': {'nodeName': 'csi-w0'}, 'status': {'containerStatuses': [{'state': {'running': {'startedAt': 'x'}}}]}}
        with mock.patch.object(self.lab, 'pod', return_value=pod), mock.patch.object(self.lab, 'pod_log', return_value=['ok 3 aa']):
            pods.running(self.lab, 'p', first='ok 3 aa')
            with self.assertRaises(pods.WrongOutput):
                pods.running(self.lab, 'p', first='ok 4 bb')

    def test_two_drivers_are_never_waited_away(self):
        with mock.patch.object(self.lab, 'ssh', side_effect=lambda vm, command, check=True: 'a\nb\n' if 'list-units' in command else done('1\n')), self.assertRaises(csi_lab.TwoDrivers):
            csi_lab.until('x', lambda: self.lab.driver_unit('csi-w1'))
        with mock.patch.object(self.lab, 'ssh', side_effect=lambda vm, command, check=True: 'a\n' if 'list-units' in command else done('1\n2\n')), self.assertRaises(csi_lab.TwoDrivers):
            self.lab.driver_unit('csi-w1')

    def test_the_open_files_error(self):
        for said, good in (("dd: error writing 'standard output': Input/output error\n0+1 records in\nexit 1\n", True), ('dd: I/O error\nexit 1\n', True), ('0+1 records in\nexit 0\n', False),
                           ('dd: Stale file handle\nexit 1\n', False), ('dd: Input/output error\n', False), ('', False)):
            self.assertEqual(cases.io_error(said), good, said)

    def test_the_log_after_a_size(self):
        with mock.patch.object(csi_lab, 'run', side_effect=lambda argv, *a: subprocess.run(['sh', '-c', argv[-1]], capture_output=True, text=True, check=True).stdout):
            v = csi_lab.Volume('x', 'u', 'w', 1, 2)
            with mock.patch.object(csi_lab.Volume, 'dir', str(self.tmp)):
                (self.tmp / 'log').write_text('stop refused\n')
                size = self.lab.log_size('csi-h0', v)
                with open(self.tmp / 'log', 'a', encoding='utf-8') as f:
                    f.write('new\n')
                self.assertEqual(self.lab.log_since('csi-h0', v, size), 'new\n')

    def test_the_claims_history(self):
        kept = {3: 'a', 5: '', 9: 'b'}

        def at(volume, revision=0):
            key = max(k for k in kept if k <= (revision or 99))
            return kept[key], key
        with mock.patch.object(self.lab, 'claim_at', side_effect=at):
            self.assertEqual(self.lab.claim_history(None, 3), ['a', '', 'b'])

    def test_the_writer_syncs_and_says_what_failed(self):
        good, bad = self.tmp / 'good', self.tmp / 'none'
        good.mkdir()
        script = pods.WRITER.replace('while :;', 'while [ $i -lt 2 ];').replace('sleep 0.3', 'true')
        for dirs, begins in ((good, 'ok '), (f'{good} {bad}', 'ERR ')):
            out = csi_lab.run(['env', f'DIRS={dirs}', 'NAME=n', 'sh', '-c', script]).splitlines()
            self.assertEqual([x.startswith(begins) for x in out], [True, True], out)
        self.assertEqual((good / 'n.log').read_text(), '0\n1\n0\n1\n')
        self.assertIn('fsync', pods.WRITER)

    def test_the_reader_shows_a_short_or_wrong_fixture(self):
        (self.tmp / 'f').write_text('x')
        script = pods.READER.replace('while :;', 'for i in 1;').replace('sleep 2', 'true')
        look = lambda: csi_lab.run(['env', f'DIRS={self.tmp}', 'sh', '-c', script]).strip()
        (self.tmp / 'SHA256SUMS').write_text(csi_lab.run(['sha256sum', self.tmp / 'f']))
        right = look()
        self.assertRegex(right, '^ok 1 [0-9a-f]{64}$')
        (self.tmp / 'f').write_text('y')
        self.assertTrue(look().startswith('ERR'))
        (self.tmp / 'SHA256SUMS').write_text('')
        self.assertNotEqual(look(), right)

    def test_a_failed_command_never_shows_its_output(self):
        with self.assertRaises(csi_lab.LabError) as seen:
            csi_lab.run(['sh', '-c', 'echo SECRET; echo why >&2; exit 3'])
        self.assertIn('why', str(seen.exception))
        self.assertNotIn('SECRET\n', str(seen.exception))

    def test_a_pid_of_somebody_else_is_not_ours(self):
        proc = subprocess.Popen(['sleep', '60'])
        self.addCleanup(proc.wait)
        self.addCleanup(proc.kill)
        note = self.lab.dir / 'x.pid'
        note.write_text(json.dumps([proc.pid, ['sleep', '60']]))
        until_exec(proc.pid)
        self.assertEqual(csi_vms.own_pid(self.lab, 'x'), proc.pid)
        for other in (json.dumps([proc.pid, ['etcd']]), str(proc.pid), ''):
            note.write_text(other)
            self.assertEqual(csi_vms.own_pid(self.lab, 'x'), 0)


def done(text, code=0):
    return subprocess.CompletedProcess([], code, text, '')


def event(pv, code, reason):
    return f'MountVolume.MountDevice failed for volume "{pv}" : rpc error: code = {code} desc = {reason}: text'


def until_exec(pid):
    while not pathlib.Path(f'/proc/{pid}/cmdline').read_bytes().startswith(b'sleep'):
        time.sleep(0.01)


class Clock:
    """Time that passes only while somebody sleeps."""

    def __init__(self):
        self.now = 0.0

    def sleep(self, seconds):
        self.now += seconds


class Looks(Offline):
    """Each look with a product that is right, and with one that is wrong in one way: that must raise Failed."""

    def setUp(self):
        super().setUp()
        self.clock = Clock()
        for target in (mock.patch('builtins.print'), mock.patch('time.monotonic', lambda: self.clock.now), mock.patch('time.sleep', self.clock.sleep)):
            target.start()
            self.addCleanup(target.stop)
        self.c = cases.Case(self.lab, 'x', self.tmp / 'run')
        self.addCleanup(self.c.log.close)
        self.a = self.lab.volumes['rwo-a']

    def world(self, **answers):
        """Lab methods with these answers; a function is called, for example to depend on the clock."""
        for name, answer in answers.items():
            patch = mock.patch.object(self.lab, name, side_effect=answer if callable(answer) else (lambda *a, _x=answer, **k: _x))
            patch.start()
            self.addCleanup(patch.stop)

    def refusing(self, code='Unavailable', reason='claim-held', every=20, before=0):
        """Kubelet's one event, whose count grows."""
        return lambda uid: [(before + int(self.clock.now // every), event(self.lab.pv('rwo-a'), code, reason), f'{self.clock.now:09.1f}')]

    waiting = {'status': {'containerStatuses': [{'state': {'waiting': {}}, 'restartCount': 0}]}}

    def blocked(self):
        self.c.stays_blocked('x', 'csi-w0', 'p', 'u', self.a, 'claim-held')

    def test_blocked(self):
        self.world(pod=self.waiting, mounts=[], refusals=self.refusing())
        self.blocked()
        self.assertGreaterEqual(self.clock.now, cases.BLOCKED_FOR)

    def test_blocked_needs_fresh_refusals(self):
        self.world(pod=self.waiting, mounts=[], refusals=self.refusing(every=10**6, before=7))
        self.assertRaises(cases.Failed, self.blocked)

    def test_a_mount_for_a_moment_is_not_blocked(self):
        self.world(pod=self.waiting, refusals=self.refusing(), mounts=lambda w, v: ['m'] if 40 <= self.clock.now < 60 else [])
        self.assertRaises(cases.Failed, self.blocked)

    def test_a_container_for_a_moment_is_not_blocked(self):
        ran = {'status': {'containerStatuses': [{'state': {'waiting': {}}, 'lastState': {'terminated': {}}, 'restartCount': 0}]}}
        self.world(mounts=[], refusals=self.refusing(), pod=lambda n: ran if self.clock.now >= 40 else self.waiting)
        self.assertRaises(cases.Failed, self.blocked)

    def test_blocked_for_another_reason(self):
        self.world(pod=self.waiting, mounts=[], refusals=lambda u: self.refusing()(u) + [(1, event(self.lab.pv('rwo-a'), 'Internal', 'claim-lost'), '0')])
        self.assertRaises(cases.Failed, self.blocked)

    def test_blocked_by_a_slow_machine_only(self):
        self.world(pod=self.waiting, mounts=[], refusals=self.refusing(reason='host-unreachable'))
        self.assertRaises(cases.Failed, self.blocked)

    def test_blocked_only_if_the_last_answer_is_the_expected_one(self):
        self.world(pod=self.waiting, mounts=[], refusals=lambda u: self.refusing()(u) + [(1, event(self.lab.pv('rwo-a'), 'Unavailable', 'host-unreachable'), '9')])
        self.assertRaises(cases.Failed, self.blocked)
        with self.assertRaises(cases.Failed):
            self.c.refused('x', 'u', self.a, 'Unavailable', 'claim-held')

    def test_refused(self):
        look = lambda: self.c.refused('x', 'u', self.a, 'FailedPrecondition', 'mount-gone')
        self.world(refusals=self.refusing('FailedPrecondition', 'mount-gone'))
        look()
        for answers in (self.refusing('Unavailable', 'mount-gone'), self.refusing('FailedPrecondition', 'other-stage'), lambda u: self.refusing('FailedPrecondition', 'mount-gone')(u) + [(1, event(self.lab.pv('rwo-a'), 'Internal', 'records-failed'), '0')]):
            self.world(refusals=answers)
            self.assertRaises(cases.Failed, look)

    def test_not_started(self):
        self.world(pod=self.waiting)
        self.c.not_started('x', 'p')
        for status in ({'state': {'running': {'startedAt': 'x'}}}, {'state': {'terminated': {}}}, {'state': {'waiting': {}}, 'restartCount': 1}):
            self.world(pod={'status': {'containerStatuses': [status]}})
            self.assertRaises(cases.Failed, self.c.not_started, 'x', 'p')
        self.world(pod=None)
        self.assertRaises(cases.Failed, self.c.not_started, 'x', 'p')

    def writer(self, *more):
        """A line for each second, and these."""
        return lambda w, u: [*more, *(f'ok {n}' for n in range(int(self.clock.now)))]

    def test_writes_go_on(self):
        look = lambda: self.c.writes_go_on('x', 'csi-w1', 'u')
        self.world(pod_log=self.writer(), container_starts=1)
        look()
        self.world(container_starts=2)
        self.assertRaises(cases.Failed, look)
        self.world(pod_log=self.writer('ERR 0 /v/rwo-a: dd: I/O error'), container_starts=1)
        self.assertRaises(cases.Failed, look)

    def test_no_confirmed_line_is_a_failure(self):
        for lines in ([], ['ERR 0'], ['ok 0', 'ERR 1']):
            self.world(pod_log=lines)
            self.assertRaises(cases.Failed, self.c.confirmed, 'csi-w1', 'u')

    def test_confirmed_lines_are_there_once(self):
        for text, good in (('0\n1\n2\n', True), ('0\n2\n', False), ('0\n1\n1\n2\n', False), ('', False)):
            self.world(ssh='', kubectl=done(text))
            if good:
                self.c.all_there('csi-w1', 'p', [0, 1, 2], 'u')
            else:
                self.assertRaises(cases.Failed, self.c.all_there, 'csi-w1', 'p', [0, 1, 2], 'u')
        self.assertRaises(cases.Failed, self.c.all_there, 'csi-w1', 'p', [], 'u')

    def test_a_reader_with_another_fixture(self):
        with mock.patch.object(pods, 'fixture_line', return_value='ok 3 aa'):
            for line, starts, good in (('ok 3 aa', 1, True), ('ok 2 bb', 1, False), ('ok 0 aa', 1, False), ('ERR big', 1, False), ('ok 3 aa', 2, False)):
                self.clock.now = 0
                self.world(pod_log=lambda w, u, line=line: [line] * int(self.clock.now), container_starts=starts)
                if good:
                    cases.reads_on(self.c, 'csi-w0', 'u')
                else:
                    self.assertRaises(cases.Failed, cases.reads_on, self.c, 'csi-w0', 'u')

    def test_handed_over_before_the_old_worker_ended(self):
        look = lambda: cases.handed_over(self.c, self.a, 'p', 'csi-w1', 4)
        for claim in ({'Worker': 'csi-w1', 'Stage': 4}, {'Worker': '', 'Stage': 0}):
            self.world(claim=claim, pod=self.waiting)
            self.assertFalse(look())
        self.world(claim={'Worker': 'csi-w1', 'Stage': 5})
        self.assertRaises(cases.Failed, look)
        self.world(claim={'Worker': '', 'Stage': 0}, pod={'status': {'containerStatuses': [{'state': {'running': {'startedAt': 'x'}}}]}})
        self.assertRaises(cases.Failed, look)
        self.world(claim={'Worker': 'csi-w0', 'Stage': 5}, status={'Stage': None}, mounts=[])
        self.assertTrue(look())
        self.world(status={'Stage': {'Generation': 4, 'State': 'releasing'}})
        self.assertTrue(look())
        for wrong in ({'status': {'Stage': {'Generation': 4, 'State': 'staged'}}, 'mounts': []}, {'status': {'Stage': None}, 'mounts': ['m']}):
            self.world(**wrong)
            self.assertRaises(cases.Failed, look)

    def test_a_claim_that_moved_without_being_free(self):
        w0, w1, free = {'Worker': 'csi-w0', 'Stage': 5}, {'Worker': 'csi-w1', 'Stage': 4}, {'Worker': '', 'Stage': 0}
        self.world(claim_history=[free, w1, w1, free, w0])
        cases.moves_only_when_free(self.c, self.a, 1)
        for wrong in ([free, w1, w0], [w1, {'Worker': 'csi-w1', 'Stage': 5}]):
            self.world(claim_history=wrong)
            self.assertRaises(cases.Failed, cases.moves_only_when_free, self.c, self.a, 1)

    staged = {'Ready': True, 'Stage': {'State': 'staged', 'Generation': 4, 'Publications': [{'Pod': 'u', 'Generation': 7}]}}
    mount = {'id': '1', 'device': '0:5', 'target': '/t'}

    def test_the_same_generations_and_mounts(self):
        self.world(status=self.staged, mounts=[self.mount])
        before = self.c.generations('csi-w1', self.a)
        self.c.same('x', 'csi-w1', self.a, before)
        stage = self.staged['Stage']
        for wrong in ({'status': {'Stage': {**stage, 'Generation': 5}}}, {'status': {'Stage': {**stage, 'Publications': [{'Pod': 'u', 'Generation': 8}]}}}, {'status': {'Stage': None}},
                      {'status': {'Stage': {**stage, 'State': 'unstaging'}}}, {'status': self.staged, 'mounts': [{**self.mount, 'id': '2'}]}, {'mounts': []}):
            self.world(**wrong)
            self.assertRaises(cases.Failed, self.c.same, 'x', 'csi-w1', self.a, before)

    def test_free_and_clean(self):
        free = {'Worker': '', 'Readers': [], 'Unproven': []}
        right = {'claim': free, 'supervisor': [{'supervisor': 'serving'}], 'status': {'Stage': None}, 'mounts': []}
        self.world(**right)
        self.assertEqual(cases.clean(self.c), '')
        for wrong in ({'claim': {**free, 'Worker': 'csi-w0'}}, {'claim': {**free, 'Readers': [{}]}}, {'claim': {**free, 'Unproven': [{}]}}, {'supervisor': [{'supervisor': 'refusing'}]},
                      {'supervisor': []}, {'status': self.staged}, {'mounts': [self.mount]}):
            self.world(**{**right, **wrong})
            self.assertNotEqual(cases.clean(self.c), '', wrong)

    def test_a_reader_that_can_write(self):
        names = ('mkdir', 'create', 'append', 'remove', 'rename', 'chmod')
        right = [f'{n} Read-only file system' for n in names]
        self.world(ssh='\n'.join(right))
        cases.refuses_writes(self.c, 'x', '/m')
        for wrong in (right[:-1], [*right[:-1], 'chmod WORKED'], [*right[:-1], 'chmod Stale file handle'], []):
            self.world(ssh='\n'.join(wrong))
            self.assertRaises(cases.Failed, cases.refuses_writes, self.c, 'x', '/m')

    def test_what_lies_below_a_mount(self):
        self.world(ssh='/mnt/t/left\n')
        self.assertEqual(self.lab.below('csi-w1', '/t'), ['/mnt/t/left'])
        self.world(ssh='')
        self.assertEqual(self.lab.below('csi-w1', '/t'), [])

    def test_a_file_is_read_past_the_page_cache(self):
        sent = []
        self.world(ssh=lambda vm, command: sent.append(command) or '', kubectl=done('x'))
        self.c.from_the_server('csi-w1', 'p', 'f')
        self.assertIn('drop_caches', sent[0])

    def test_a_driver_that_must_not_start(self):
        systemd = 'Started homelabfs-csi-node-a.service - HomelabFS CSI node service.\nserver CA already used\n'
        for journal, good in ((systemd, True), (systemd + '{"level":"INFO","msg":"CSI node service"}\n', False), ('nothing', False)):
            self.world(ssh=lambda vm, cmd, journal=journal: journal if 'journalctl' in cmd else '7', driver_unit=('a', 1), kubectl='')
            with mock.patch.object(self.c, 'driver_pod', return_value=['d']):
                if good:
                    cases.restart_driver(self.c, 'server CA already used')
                else:
                    self.assertRaises(cases.Failed, cases.restart_driver, self.c, 'server CA already used')


class Bodies(Offline):
    """Whole cases against a product in memory: right once, and then wrong in one way each."""

    def setUp(self):
        super().setUp()
        self.clock = Clock()
        self.wrong = ''
        self.w = csi_lab.WORKERS
        self.claims = {v: {'Worker': '', 'Stage': 0, 'Highest': 3} for v in self.lab.volumes}
        self.stages, self.uids, self.gone, self.cut, self.late = {}, {}, set(), set(), {}
        for target in (mock.patch('builtins.print'), mock.patch('time.monotonic', lambda: self.clock.now), mock.patch('time.sleep', self.clock.sleep), mock.patch.multiple(self.lab,
                       claim=lambda v: self.settle() or dict(self.claims[v.name]), status=self.status, mounts=self.mounts, pod=self.pod, pod_log=self.log, container_starts=lambda w, u: 1, ssh=self.ssh, kubectl=self.kubectl),
                       mock.patch.object(pods, 'create', self.create), mock.patch.multiple(pods, refusals=self.refusals, delete=self.delete, start=self.start, running=lambda lab, name, *a: self.settle() or self.clock.sleep(10) or self.settle())):
            target.start()
            self.addCleanup(target.stop)
        self.c = cases.Case(self.lab, 'x', self.tmp / 'run')
        self.addCleanup(self.c.log.close)

    def stage(self, worker, volume):
        self.claims[volume].update(Worker=worker, Stage=self.claims[volume]['Highest'] + 1, Highest=self.claims[volume]['Highest'] + 1)
        self.stages[worker, volume] = self.claims[volume]['Stage']

    def unstage(self, worker, volume):
        self.stages.pop((worker, volume))
        if self.claims[volume]['Worker'] == worker:
            self.claims[volume].update(Worker='', Stage=0)

    def status(self, worker, v):
        g = self.stages.get((worker, v.name))
        return {'Ready': True, 'Stage': g and {'State': 'staged', 'Generation': g, 'Publications': []}}

    def mounts(self, worker, v=None):
        return [{'id': '1', 'device': '0', 'target': '/t'}] if (worker, v.name) in self.stages else []

    def create(self, lab, name, worker, claims, script=None):
        self.uids[name] = (worker, claims)
        return name

    def start(self, lab, name, worker, claims, script=None):
        self.create(lab, name, worker, claims)
        self.settle()
        return name

    def settle(self):
        """What the two kubelets do: end what was deleted, unless cut off, then start what can start."""
        for (worker, v), when in self.late.items():
            if self.clock.now >= when:  # the old stage ends too late, and then everything looks right
                self.stages.pop((worker, v), None)
        for name in list(self.gone):
            worker, claims = self.uids[name]
            if worker in self.cut:
                continue
            for v in claims:
                if self.wrong == 'moved at once' and self.claims[v]['Worker'] == worker and self.waits(v, worker):
                    self.stage(self.waits(v, worker), v)
                    self.late[worker, v] = self.clock.now + 5
                elif (worker, v) in self.stages and (worker, v) not in self.late and not any(v in c for n, (w, c) in self.uids.items() if w == worker and n not in self.gone and self.runs(n)):
                    self.unstage(worker, v)
            self.gone.discard(name)
            self.uids.pop(name)
        for worker, claims in self.uids.values():
            for v in claims:
                if (worker, v) not in self.stages and (not self.claims[v]['Worker'] or (self.wrong == 'taken' and self.cut)):
                    self.stage(worker, v)

    def waits(self, v, but):
        return next((w for n, (w, c) in self.uids.items() if v in c and w != but), None)

    def runs(self, name):
        worker, claims = self.uids[name]
        return all((worker, v) in self.stages for v in claims)

    def delete(self, lab, *names, wait=True):
        self.gone.update(names)
        self.settle()

    def pod(self, name):
        self.settle()
        if name not in self.uids or name in self.gone:
            return None
        return {'status': {'containerStatuses': [{'state': {'running': {'startedAt': 'x'}} if self.runs(name) else {'waiting': {}}, 'restartCount': 0}]}}

    def refusals(self, lab, uid, pv):
        return {('Unavailable', 'claim-held'): int(self.clock.now // 20)}, ('Unavailable', 'claim-held')

    def log(self, worker, uid):
        self.settle()
        if 77 in self.cut:
            return self.frozen + (['ERR 7 x: I/O error'] if self.wrong == 'an error' else [])
        self.frozen = [f'ok {n}' for n in range(int(self.clock.now) + 1)]
        return self.frozen

    def ssh(self, vm, command, text=None, **more):
        for net in (77, 78):
            if text and f'cut{net}' in text:
                self.cut |= {net, vm}
            elif f'delete table inet cut{net}' in command:
                self.cut.discard(net)
        if not self.cut & {77, 78}:
            self.cut.clear()
        return ''

    def kubectl(self, *args, **more):
        if 'node' in args:
            return json.dumps({'status': {'conditions': [{'type': 'Ready', 'status': 'Unknown'}]}})
        self.gone.add('k02')
        return ''

    def failed(self, case, wrong):
        self.wrong = wrong
        self.assertRaises(cases.Failed, case, self.c)

    def test_partition(self):
        cases.k02_partition(self.c)

    def test_partition_ends_early(self):
        self.failed(cases.k02_partition, 'taken')

    def test_partition_gives_an_error(self):
        self.failed(cases.k02_partition, 'an error')

    def test_partition_moves_before_the_unstage(self):
        self.failed(cases.k02_partition, 'moved at once')

    def test_crosswise(self):
        cases.k05_crosswise(self.c)

    def test_crosswise_moves_before_the_unstage(self):
        self.failed(cases.k05_crosswise, 'moved at once')


class Runs(Offline):
    def run_them(self, answers):
        with mock.patch.object(cases, 'one', side_effect=lambda lab, name, where: f'{answers.get(name, "PASS")} {name}'), mock.patch.object(cases, 'versions', return_value=[]), mock.patch('builtins.print'):
            return cases.run_cases(self.lab, [])

    def test_the_first_failure_ends_the_run_and_every_case_has_a_line(self):
        self.assertEqual(self.run_them({'K03-stale': 'FAIL'}), 1)
        text = next((self.lab.dir / 'runs').glob('*/result.txt')).read_text()
        words = [x.split()[0] for x in text.splitlines()[1:-1]]
        self.assertEqual(words, ['PASS'] * 8 + ['FAIL'] + ['SKIP'] * 10)
        self.assertIn('total: 8 PASS, 1 FAIL, 10 SKIP, 0 UNTESTED, of 19 cases', text)

    def test_tidy_says_when_something_is_left(self):
        for wrong, code in (('', 0), ('a mount is left', 1)):
            with mock.patch.object(cases, 'end_pods') as end, mock.patch.object(cases, 'wait_clean', return_value=wrong), mock.patch.object(self.lab, 'supervisor', side_effect=lambda h, v: [{'supervisor': 'refusing' if v.name == 'rwo-b' else 'serving'}]), \
                    mock.patch.object(cases.Case, 'hangup') as up, mock.patch.object(probe, 'config_of', return_value={}), mock.patch('builtins.print'), mock.patch('time.strftime', return_value=f't{code}'):
                self.assertEqual(cases.tidy(self.lab), code)
            self.assertEqual([x.args[1].name for x in up.call_args_list], ['rwo-b'] * 2)
            end.assert_called_once()

    def test_only_all_passes_are_a_success(self):
        self.assertEqual(self.run_them({}), 0)

    def test_a_run_never_writes_into_an_earlier_one(self):
        with mock.patch('time.strftime', return_value='same'):
            self.run_them({'K01-pod': 'FAIL'})
            self.assertRaises(FileExistsError, self.run_them, {})


class Verdict(Offline):
    """one() with a case that ends in each way."""

    def verdict(self, case, clean='', moves=None):
        with mock.patch.dict(cases.ORDER, {'K01-pod': case}), mock.patch.object(cases, 'clean', side_effect=clean if callable(clean) else lambda c: clean), \
                mock.patch.object(cases, 'wait_clean', side_effect=lambda c, t: cases.clean(c)), mock.patch.object(cases, 'end_pods'), mock.patch.object(cases, 'collect'), \
                mock.patch.object(cases, 'moves_only_when_free', side_effect=moves), mock.patch.object(self.lab, 'claim_at', return_value=({}, 1)), \
                mock.patch('builtins.print'):
            return cases.one(self.lab, 'K01-pod', self.tmp / str(time.monotonic_ns()))

    def raises(self, err):
        def case(c):
            raise err
        return case

    def test_pass_only_without_any_objection(self):
        self.assertEqual(self.verdict(lambda c: None), 'PASS K01-pod')

    def test_everything_else(self):
        self.assertTrue(self.verdict(self.raises(cases.Failed('x'))).startswith('FAIL'))
        self.assertTrue(self.verdict(self.raises(csi_lab.LabError('x'))).startswith('FAIL'))
        self.assertTrue(self.verdict(self.raises(KeyError('x'))).startswith('FAIL'))
        self.assertTrue(self.verdict(self.raises(cases.Untested('x'))).startswith('UNTESTED'))
        self.assertTrue(self.verdict(lambda c: None, 'a claim is held').startswith('SKIP'))

    def test_a_claim_that_was_never_free_fails(self):
        for name in ('rwo-a', 'rwo-b'):
            def moved(c, volume, since, name=name):
                if volume.name == name:
                    raise cases.Failed('moved')
            self.assertTrue(self.verdict(lambda c: None, moves=moved).startswith('FAIL'), name)

    def test_something_left_behind_fails(self):
        answers = iter(['', 'a mount is left'])
        self.assertTrue(self.verdict(lambda c: None, lambda c: next(answers)).startswith('FAIL'))

    def test_want(self):
        with mock.patch('builtins.print'):
            c = cases.Case(self.lab, 'x', self.tmp)
            c.want('fine', True)
            with self.assertRaises(cases.Failed):
                c.want('not fine', [])
            c.log.close()


class Probe(Offline):
    """csi_probe.py: what it sends and how it reads."""

    def setUp(self):
        super().setUp()
        self.c = mock.Mock(lab=self.lab, rwo_a=self.lab.volumes['rwo-a'], dir=self.tmp)
        self.lab.state['nodes'] = {'csi-h1/rwo-a': 'n1'}

        def want(what, good, seen=''):
            if not good:
                raise cases.Failed(what)
        self.c.want.side_effect = want

    def ssh(self, text):
        return mock.patch.object(self.lab, 'ssh', return_value=text)

    def test_the_key_goes_in_and_out(self):
        config = {}
        for on in (True, False):
            with mock.patch.object(self.lab, 'ssh', return_value=mock.Mock(stdout='yes')), mock.patch.object(self.lab, 'put') as put:
                probe.set_key(self.c, on)
            config[on] = json.loads(put.call_args.args[2])
        self.assertEqual(config[False], json.loads(csi_vms.host_config(self.c.rwo_a, 'n1', 'csi-w1', True)))
        self.assertEqual(config[True], config[False] | {probe.KEY: True, probe.READY: 120000})  # more is a no: restartable() of the supervisor
        self.assertEqual(self.c.hangup.call_count, 2)

    def test_only_a_pod_that_asks_for_it_has_a_probe(self):
        one = lambda *more: pods.spec(self.lab, 'p', 'csi-w1', ['rwo-a'], probe.WRITER, *more)['spec']['containers'][0]
        self.assertNotIn('livenessProbe', one())
        self.assertEqual(one(probe.PROBE)['livenessProbe']['failureThreshold'], 3)
        self.assertEqual(one()['env'][1]['value'], '/v/rwo-a/data')

    def kernel(self, *lines):
        with self.ssh('\n'.join(['[1.0] w kernel: hfs-probe begin u', *lines, '[9.9] w kernel: hfs-probe end u'])):
            return probe.kernel(self.c, 'u')

    def test_the_kernel_log(self):
        waits = '[ 9.1] w kernel: INFO: task dd:4711 blocked in I/O wait for more than 122 seconds.'
        self.assertEqual(self.kernel(waits, ' Call Trace:', ' nfs_wait'), [])
        self.assertIn('dd over 122 s', self.c.step.call_args.args[0])
        self.assertEqual(self.kernel('debug: nothing'), [])
        for bad in ('BUG: unable to handle', 'Oops: 0000', 'Kernel panic - not syncing', 'WARNING: CPU: 0 at nfs', 'list_del corruption', 'Out of memory: Killed process 1', 'Call Trace:'):
            self.assertRaises(cases.Failed, self.kernel, bad)

    def test_a_starved_cpu_is_no_fault_but_told(self):
        lockup = 'watchdog: BUG: soft lockup - CPU#0 stuck for 22s!'
        self.assertEqual(self.kernel(lockup, 'Call Trace:', 'do_idle'), [lockup])
        self.assertRaises(cases.Failed, self.kernel, lockup, 'Call Trace:', 'nfs_updatepage')

    def test_a_kernel_log_without_the_marks_is_no_answer(self):
        for text in ('', '-- No entries --', 'hfs-probe begin u'):
            with self.ssh(text), self.assertRaises(csi_lab.LabError):
                probe.kernel(self.c, 'u')

    def test_waiting_programs(self):
        with self.ssh('  1  9 D    dd rpc_wait\n 2 9 Dl   umount.nfs x\n 3 9 S    sh -\n 4 2 D    kworker/0:1 -\n 5 1 D runc:[2:INIT] y\n'):
            self.assertEqual(probe.waiting(self.c), {'1': 'dd rpc_wait', '2': 'umount.nfs x', '5': 'runc:[2:INIT] y'})

    def test_no_new_daemon_is_no_answer(self):
        with self.ssh(''), self.assertRaises(csi_lab.LabError):
            probe.hold_new(self.c, 7, 0)

    def test_the_held_daemon_is_the_supervisors(self):
        for line, good in (({'supervisor': 'starting', 'pid': 9}, True), ({'supervisor': 'starting', 'pid': 8}, False), ({'supervisor': 'serving', 'pid': 9}, False)):
            with self.ssh('9\n'), mock.patch('time.sleep'), mock.patch.object(self.lab, 'supervisor', return_value=[line]):
                if good:
                    self.assertEqual(probe.hold_new(self.c, 7, 0), '9')
                else:
                    self.assertRaises(cases.Failed, probe.hold_new, self.c, 7, 0)

    def test_the_workers_settings(self):
        for text, good in (('b\n0\n120\n10\n', True), ('b\n1\n120\n10\n', False), ('b\n0\n0\n10\n', False), ('b\n0\n120\n0\n', False), ('b\n0\n120\n-1\n', True)):
            with self.ssh(text):
                if good:
                    self.assertEqual(probe.worker_facts(self.c), 'b')
                else:
                    self.assertRaises(cases.Failed, probe.worker_facts, self.c)

    def test_only_a_hard_mount(self):
        line = '10.77.0.31:/ /x nfs rw,vers=3,{},port=20490,timeo=600,retrans=2 0 0'
        with self.ssh(line.format('hard')):
            probe.mount_line(self.c)
        for text in (line.format('soft'), ''):
            with self.ssh(text), self.assertRaises(cases.Failed):
                probe.mount_line(self.c)

    def test_a_later_container_does_not_answer_for_a_lost_line(self):
        for have, good in (([0, 1, 2, 3, 0, 1], True), ([0, 1, 0, 1, 2, 3], False), ([0, 1, 1, 2, 3], False), ([0, 1, 3], False)):
            self.c.from_the_server.return_value = '\n'.join(map(str, have))
            if good:
                probe.begins_with(self.c, 'u', [0, 1, 2, 3])
            else:
                self.assertRaises(cases.Failed, probe.begins_with, self.c, 'u', [0, 1, 2, 3])
        self.assertRaises(cases.Failed, probe.begins_with, self.c, 'u', [])

    def well(self, *logs, restarts=(1, 1, 1)):
        """well_again with a log for each look: the newest container's lines only."""
        pod = {'status': {'containerStatuses': [{'state': {'running': {'startedAt': 'x'}}, 'restartCount': restarts[0]}]}}
        with mock.patch.object(self.lab, 'pod', return_value=pod), mock.patch.object(self.lab, 'pod_log', side_effect=logs), mock.patch.object(probe, 'kubelet_said', return_value={}), \
                mock.patch.object(probe, 'probed', return_value=[(1, 2)]), mock.patch('time.sleep'), mock.patch.object(probe, 'until', side_effect=lambda what, look, *a: look() or self.fail(what)):
            probe.well_again(self.c, 'u', 0)

    def test_well_again(self):
        ok = [f'ok {i}' for i in range(6)]
        self.well(ok, ok + ['ok 6'])
        self.assertRaises(cases.Failed, self.well, ok, ok)  # it prints nothing more
        self.assertRaises(cases.Failed, self.well, ok, ok + ['ERR 6 I/O error'])
        for silent in ([], ok[:2], ok + ['ERR 6']):
            self.assertRaises(self.failureException, self.well, silent)

    def test_the_story_of_a_pod(self):
        found = [{'reason': 'Started', 'firstTimestamp': '1970-01-01T00:01:00Z', 'lastTimestamp': '1970-01-01T00:01:00Z'},
                 {'reason': 'Unhealthy', 'count': 2, 'firstTimestamp': '1970-01-01T00:01:50Z', 'lastTimestamp': '1970-01-01T00:02:00Z'}, {'reason': 'Odd', 'eventTime': 'x'}]
        with mock.patch.object(probe, 'events', return_value=found):
            self.assertEqual(probe.story(self.c, 'u', 100), 'Unhealthy 2 times from 10 s to 20 s')

    def test_the_probes_of_a_container(self):
        with mock.patch.object(pods, 'execute', return_value=mock.Mock(stdout='begin 5\ngood 6\nbegin 15\nbegin 25\ngood 26\n')):
            self.assertEqual(probe.probed(self.c), [(5, 6), (15, None), (25, 26)])


class Plan(unittest.TestCase):
    def test_every_case_of_the_plan_is_there_and_no_other(self):
        named = set(re.findall(r'^\*\*((?:K0\d|ROX|CERT)-[a-z-]+)[.*]', PLAN.read_text(), re.M))
        self.assertEqual(named, set(cases.ORDER))

    def test_the_last_case_is_the_one_that_uses_up_its_volumes(self):
        self.assertEqual(list(cases.ORDER)[-1], 'K01-guest-cut')


if __name__ == '__main__':
    unittest.main()
