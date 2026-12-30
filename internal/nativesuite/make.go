package nativesuite

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal/daemoncli"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Addresses and ports of the lab. All ports are above 1024.
var labNodes = [Nodes]Node{
	{Main: "172.31.253.11", Replication: "172.31.253.21"},
	{Main: "172.31.253.12", Replication: "172.31.253.22"},
	{Main: "172.31.253.13", Replication: "172.31.253.23"},
}

const (
	portDaemon, portEtcdClient, portEtcdPeer, portEcho = 32443, 32379, 32380, 32444
	// Certificates begin a day early (a guest's clock may be behind) and
	// outlast any window.
	certEarly, certLife = 24 * time.Hour, 30 * 24 * time.Hour
)

// Make writes one folder per node below out, a new private folder: identities,
// the static cluster file and certificates of a CA that only this run has.
// homelabfs is the reviewed daemon for this machine; it makes the node identities.
func Make(out, run, homelabfs string) (Topology, error) {
	return makeOn(out, run, homelabfs, Topology{Nodes: labNodes})
}

// makeOn fills t, which has the nodes' addresses and what else is not the same in each suite.
func makeOn(out, run, homelabfs string, t Topology) (Topology, error) {
	t.Run, t.Port, t.EtcdClient, t.EtcdPeer, t.Echo = run, portDaemon, portEtcdClient, portEtcdPeer, portEcho
	for _, p := range []*string{&t.Cluster, &t.Volume, &t.Generation, &t.Configuration, &t.Registry, &t.Recovery, &t.Closure} {
		var id fsapi.UUID
		if _, err := rand.Read(id[:]); err != nil {
			return t, err
		}
		id[6], id[8] = id[6]&15|64, id[8]&63|128
		*p = id.String()
	}
	if err := os.Mkdir(out, 0o700); err != nil {
		return t, err
	}
	for n := range t.Nodes {
		dir := nodeFolder(out, n)
		if err := os.Mkdir(dir, 0o700); err != nil {
			return t, err
		}
		raw, err := exec.Command(homelabfs, "node-init", "--control", filepath.Join(dir, "control")).Output()
		if err != nil {
			return t, fmt.Errorf("homelabfs node-init: %w", err)
		}
		var id struct {
			NodeID string `json:"node_id"`
		}
		if err := json.Unmarshal(raw, &id); err != nil {
			return t, err
		}
		t.Nodes[n].ID = id.NodeID
	}
	if err := t.Check(); err != nil {
		return t, err
	}
	ca, err := newAuthority(run)
	if err != nil {
		return t, err
	}
	for n := range t.Nodes {
		if err := t.writeNode(nodeFolder(out, n), n, ca); err != nil {
			return t, err
		}
	}
	return t, writeJSON(filepath.Join(out, "topology.json"), t)
}

func nodeFolder(out string, n int) string { return filepath.Join(out, fmt.Sprintf("node%d", n)) }

func (t Topology) writeNode(dir string, n int, ca *certAuthority) error {
	if err := writeJSON(filepath.Join(dir, "topology.json"), t); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "self"), fmt.Appendln(nil, n), 0o600); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, "cluster.json"), t.clusterFile()); err != nil {
		return err
	}
	if err := writePEM(filepath.Join(dir, "ca.crt"), "CERTIFICATE", ca.root.Raw); err != nil {
		return err
	}
	// etcd's members use one certificate as server and, to each other, as client.
	both := []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
	if err := ca.issue(dir, "etcd", both, net.ParseIP(t.Nodes[n].Main)); err != nil {
		return err
	}
	return ca.issue(dir, "daemon", both[1:])
}

// clusterFile is the static registry: the replication address alone, since it
// is what a daemon binds, dials from and dials.
func (t Topology) clusterFile() any {
	type node struct {
		ID        string   `json:"node_id"`
		Admission string   `json:"admission"`
		Addresses []string `json:"replication_addresses"`
	}
	var nodes []node
	for _, n := range t.Nodes {
		nodes = append(nodes, node{n.ID, "admitted", []string{n.Replication}})
	}
	return map[string]any{"format_version": 1, "cluster_id": t.Cluster, "registry_revision": 1, "nodes": nodes, "volumes": []any{}}
}

func (t Topology) etcdEndpoints() []string {
	var out []string
	for _, n := range t.Nodes {
		out = append(out, fmt.Sprintf("https://%s:%d", n.Main, t.EtcdClient))
	}
	return out
}

// Prepare gives a part its own daemon state: a copy of the node identity, no
// journal, and a configuration. So no part runs over what a failed one left.
func (g Guest) Prepare(part string) error {
	if err := os.MkdirAll(filepath.Join(g.Root, "state"), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(g.state(part), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(g.control(part), 0o700); err != nil {
		return err
	}
	identity, err := os.ReadFile(g.conf("control/node.json"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(g.control(part), "node.json"), identity, 0o600); err != nil {
		return err
	}
	if err := os.MkdirAll(g.partDir(part), 0o700); err != nil {
		return err
	}
	return writeJSON(g.config(part), g.daemonConfig(part))
}

// daemonConfig has every key that a part of today needs. all_origin_readiness
// is not there: with it no daemon ever gets READY, which would hide faults.
func (g Guest) daemonConfig(part string) daemoncli.Config {
	return daemoncli.Config{FormatVersion: 1, NodeID: g.Nodes[g.Self].ID, VolumeID: g.Volume, ControlDir: g.control(part),
		VolumeDir: filepath.Join(g.state(part), "volume"), Mountpoint: filepath.Join(g.state(part), "mnt"),
		AllOrigin: true, AllOriginAuthority: g.authority(part), AllOriginCluster: g.conf("cluster.json"), AllOriginPort: g.Port,
		AllOriginPromises: true, AllOriginPromiseGeneration: g.Recovery, AllOriginEtcdEndpoints: g.etcdEndpoints(),
		AllOriginEtcdCA: g.conf("ca.crt"), AllOriginEtcdCert: g.conf("daemon.crt"), AllOriginEtcdKey: g.conf("daemon.key"),
		AllOriginAdmin: true, AllOriginRetention: true, AllOriginSecurityLog: g.SecurityLog, AllOriginReplicationInterface: g.Interface}
}

// certAuthority signs the run's certificates. Its key is never written.
type certAuthority struct {
	root   *x509.Certificate
	key    ed25519.PrivateKey
	serial int64
}

func newAuthority(run string) (*certAuthority, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: run}, NotBefore: time.Now().Add(-certEarly), NotAfter: time.Now().Add(certLife),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, root, root, pub, key)
	if err != nil {
		return nil, err
	}
	root, err = x509.ParseCertificate(der)
	return &certAuthority{root: root, key: key, serial: 1}, err
}

func (c *certAuthority) issue(dir, name string, usage []x509.ExtKeyUsage, ips ...net.IP) error {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	c.serial++
	leaf := &x509.Certificate{SerialNumber: big.NewInt(c.serial), Subject: pkix.Name{CommonName: name}, NotBefore: c.root.NotBefore, NotAfter: c.root.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: usage, IPAddresses: ips}
	der, err := x509.CreateCertificate(rand.Reader, leaf, c.root, pub, c.key)
	if err != nil {
		return err
	}
	if err := writePEM(filepath.Join(dir, name+".crt"), "CERTIFICATE", der); err != nil {
		return err
	}
	if der, err = x509.MarshalPKCS8PrivateKey(key); err != nil {
		return err
	}
	return writePEM(filepath.Join(dir, name+".key"), "PRIVATE KEY", der)
}

func writePEM(name, kind string, der []byte) error {
	return os.WriteFile(name, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600)
}
