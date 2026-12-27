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
        self.assertTrue(json.loads(csi_vms.csi_config(self.lab, shared, 'csi-w0'))['shared_readers'])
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
        for text in ('', '-----BEGIN PRIVATE KEY-----\n', '-----BEGIN PRIVATE KEY-----\n-----BEGIN CERTIFICATE REQUEST-----'):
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

    def test_a_reader_must_begin_with_the_fixture(self):
        pod = {'metadata': {'uid': 'u'}, 'spec': {'nodeName': 'csi-w0'}, 'status': {'containerStatuses': [{'state': {'running': {'startedAt': 'x'}}}]}}
        with mock.patch.object(self.lab, 'pod', return_value=pod), mock.patch.object(self.lab, 'pod_log', return_value=['ok 3 aa']):
            pods.running(self.lab, 'p', first='ok 3 aa')
            with self.assertRaises(pods.WrongOutput):
                pods.running(self.lab, 'p', first='ok 4 bb')

    def test_two_drivers_are_never_waited_away(self):
        with mock.patch.object(self.lab, 'ssh', return_value='homelabfs-csi-node-a.service\nhomelabfs-csi-node-b.service\n'), self.assertRaises(csi_lab.TwoDrivers):
            csi_lab.until('x', lambda: self.lab.driver_unit('csi-w1'))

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

    def test_refused(self):
        look = lambda: self.c.refused('x', 'u', self.a, 'FailedPrecondition', 'mount-gone')
        self.world(refusals=self.refusing('FailedPrecondition', 'mount-gone'))
        look()
        for answers in (self.refusing('Unavailable', 'mount-gone'), self.refusing('FailedPrecondition', 'other-stage'), self.refusing('FailedPrecondition', 'mount-gone', 10**6, 5)):
            self.world(refusals=answers)
            self.assertRaises(cases.Failed, look)

    def test_not_started(self):
        self.world(pod=self.waiting)
        self.c.not_started('x', 'p')
        for status in ({'state': {'running': {}}}, {'state': {'terminated': {}}}, {'state': {'waiting': {}}, 'restartCount': 1}):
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
            self.world(ssh='', kubectl=csi_lab.subprocess.CompletedProcess([], 0, text, ''))
            if good:
                self.c.all_there('csi-w1', 'p', [0, 1, 2])
            else:
                self.assertRaises(cases.Failed, self.c.all_there, 'csi-w1', 'p', [0, 1, 2])
        self.assertRaises(cases.Failed, self.c.all_there, 'csi-w1', 'p', [])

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
        self.world(claim={'Worker': 'csi-w1', 'Stage': 4}, pod=self.waiting)
        self.assertFalse(cases.handed_over(self.c, 4))
        self.world(claim={'Worker': 'csi-w0', 'Stage': 5}, status={'Stage': None}, mounts=[])
        self.assertTrue(cases.handed_over(self.c, 4))
        for wrong in ({'status': {'Stage': {'Generation': 4}}, 'mounts': []}, {'status': {'Stage': None}, 'mounts': ['m']}):
            self.world(**wrong)
            self.assertRaises(cases.Failed, cases.handed_over, self.c, 4)

    def test_a_driver_that_must_not_start(self):
        systemd = 'Started homelabfs-csi-node-a.service - HomelabFS CSI node service.\nserver CA already used\n'
        for journal, good in ((systemd, True), (systemd + '{"level":"INFO","msg":"CSI node service"}\n', False), ('nothing', False)):
            self.world(ssh=lambda vm, cmd, journal=journal: journal if 'journalctl' in cmd else '7', driver_unit=('a', 1), kubectl='')
            with mock.patch.object(self.c, 'driver_pod', return_value=['d']):
                if good:
                    cases.restart_driver(self.c, 'server CA already used')
                else:
                    self.assertRaises(cases.Failed, cases.restart_driver, self.c, 'server CA already used')


class Runs(Offline):
    def run_them(self, answers):
        with mock.patch.object(cases, 'one', side_effect=lambda lab, name, where: f'{answers.get(name, "PASS")} {name}'), mock.patch.object(cases, 'versions', return_value=[]), mock.patch('builtins.print'):
            return cases.run_cases(self.lab, [])

    def test_the_first_failure_ends_the_run_and_every_case_has_a_line(self):
        self.assertEqual(self.run_them({'K03-stale': 'FAIL'}), 1)
        text = next((self.lab.dir / 'runs').glob('*/result.txt')).read_text()
        words = [x.split()[0] for x in text.splitlines()[1:-1]]
        self.assertEqual(words, ['PASS'] * 6 + ['FAIL'] + ['SKIP'] * 10)
        self.assertIn('total: 6 PASS, 1 FAIL, 10 SKIP, 0 UNTESTED, of 17 cases', text)

    def test_only_all_passes_are_a_success(self):
        self.assertEqual(self.run_them({}), 0)

    def test_a_run_never_writes_into_an_earlier_one(self):
        with mock.patch('time.strftime', return_value='same'):
            self.run_them({'K01-pod': 'FAIL'})
            self.assertRaises(FileExistsError, self.run_them, {})


class Verdict(Offline):
    """one() with a case that ends in each way."""

    def verdict(self, case, clean=''):
        with mock.patch.dict(cases.ORDER, {'K01-pod': case}), mock.patch.object(cases, 'clean', side_effect=clean if callable(clean) else lambda c: clean), \
                mock.patch.object(cases, 'wait_clean', side_effect=lambda c, t: cases.clean(c)), mock.patch.object(cases, 'end_pods'), mock.patch.object(cases, 'collect'), \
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


class Plan(unittest.TestCase):
    def test_every_case_of_the_plan_is_there_and_no_other(self):
        named = set(re.findall(r'^\*\*((?:K0\d|ROX|CERT)-[a-z-]+)[.*]', PLAN.read_text(), re.M))
        self.assertEqual(named, set(cases.ORDER))

    def test_the_last_case_is_the_one_that_uses_up_its_volumes(self):
        self.assertEqual(list(cases.ORDER)[-1], 'K01-guest-cut')


if __name__ == '__main__':
    unittest.main()
