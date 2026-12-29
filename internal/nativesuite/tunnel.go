package nativesuite

import "path/filepath"

// Keyless is the name of a daemon that must not start. That it ends by itself, with an
// error, is wanted.
const Keyless = "keyless"

// The security suite (docs/lab/Security-suite.md) puts the daemons on WireGuard
// addresses. Main, where etcd and ssh are, stays outside of the tunnel.
var (
	tunnelNodes = [Nodes]Node{
		{Main: "172.31.253.11", Replication: "10.78.0.1"},
		{Main: "172.31.253.12", Replication: "10.78.0.2"},
		{Main: "172.31.253.13", Replication: "10.78.0.3"},
	}
	tunnel6 = [Nodes]string{"fd78::1", "fd78::2", "fd78::3"}
)

// MakeTunnel is Make with the replication in the tunnel and the security log on. Beside topology.json and
// cluster.json each node gets topology6.json and cluster6.json: the same identities on
// the IPv6 addresses.
func MakeTunnel(out, run, homelabfs string) (Topology, error) {
	t, err := makeOn(out, run, homelabfs, Topology{Nodes: tunnelNodes, SecurityLog: true})
	if err != nil {
		return t, err
	}
	six := t
	for n := range six.Nodes {
		six.Nodes[n].Replication = tunnel6[n]
	}
	for n := range t.Nodes {
		dir := nodeFolder(out, n)
		if err := writeJSON(filepath.Join(dir, "topology6.json"), six); err != nil {
			return t, err
		}
		if err := writeJSON(filepath.Join(dir, "cluster6.json"), six.clusterFile()); err != nil {
			return t, err
		}
	}
	return t, nil
}
