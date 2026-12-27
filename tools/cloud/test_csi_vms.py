#!/usr/bin/env python3
"""Offline tests of csi_vms.py and its modules: what they send, how they read answers, and that
a case which could not be judged is never a PASS. No VM, no network; openssl only.

  python3 -m unittest tools/cloud/test_csi_vms.py
"""
import json
import pathlib
import re
import sys
import tempfile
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
        texts = [(4, 'MountVolume.MountDevice failed for volume "x" : rpc error: code = Unavailable desc = claim-held: volume held'), (1, 'timed out waiting for the condition')]
        with mock.patch.object(self.lab, 'refusals', return_value=texts):
            self.assertEqual(pods.refusals(self.lab, 'u'), [(4, 'Unavailable', 'claim-held'), (1, '?', 'timed out waiting for the condition')])


class Verdict(Offline):
    """one() with a case that ends in each way."""

    def verdict(self, case, clean=''):
        with mock.patch.dict(cases.ORDER, {'K01-pod': case}), mock.patch.object(cases, 'clean', side_effect=clean if callable(clean) else lambda c: clean), \
                mock.patch.object(cases, 'wait_clean', side_effect=lambda c, t: cases.clean(c)), mock.patch.object(cases, 'end_pods'), mock.patch.object(cases, 'collect'), \
                mock.patch('builtins.print'):
            return cases.one(self.lab, 'K01-pod')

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
            c = cases.Case(self.lab, 'x')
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
