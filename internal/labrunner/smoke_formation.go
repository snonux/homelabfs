package labrunner

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
)

// SmokeFormation is what create needs, beside replica_ssh, to form a volume on three nodes
// (docs/Live-smoke-tests.md, "A volume on three nodes"). The owner becomes node C, which
// serves the guest. The other two become A and B, in the order of Replicas.
type SmokeFormation struct {
	// Addresses are where the nodes reach each other, in the order of Replicas; the owner's is
	// nfs_server. Every node listens there on Port, and A on the volume's nfs_port too.
	Addresses []string `json:"addresses"`
	Port      int      `json:"port"`
	// Etcd is the cluster of which the daemons ask whether the volume has another authority.
	// They only read. The three files are the same on each node: the operator puts them there
	// before the run, and the adapter names them to the daemon and never reads them.
	Etcd SmokeEtcd `json:"etcd"`
}

// SmokeEtcd is how a daemon reaches etcd.
type SmokeEtcd struct {
	Endpoints []string `json:"endpoints"`
	CA        string   `json:"ca"`
	Cert      string   `json:"cert"`
	Key       string   `json:"key"`
}

// The two sizes of a volume on three nodes. The daemon has no key for a number: the larger one
// is all_origin_nfs_lab_large, and only it has room for the changes of L06.
const (
	SmokeFormedBytes = 64 << 10
	SmokeFormedLarge = 512 << 10
)

// SmokeFormedSeconds is the least time for the steps that make and end such a volume: create
// starts three daemons one after the other, and L10 waits for the end of each.
const SmokeFormedSeconds = 300

// SmokeFormedRoot holds the control directories of volumes on three nodes. Their journals are
// in there, so unlike SmokeControlRoot it must survive a boot, and it is as short because of
// the socket's name.
const SmokeFormedRoot = "/var/db/hfs-smoke"

// ControlDir is the control directory of v on each of its nodes.
func (v SmokeVolume) ControlDir(runID string) string {
	if v.Formation != nil {
		return SmokeFormedRoot + "/" + shortSmokeName(runID, v.ID)
	}
	return SmokeControlDir(runID, v.ID)
}

// plainSmokePath is a file that a daemon's configuration may name.
var plainSmokePath = regexp.MustCompile(`^/[A-Za-z0-9/._-]+$`)

func (p Plan) checkSmokeFormation(v SmokeVolume) error {
	f := v.Formation
	if f == nil {
		return nil
	}
	switch {
	case !p.Live.ReplicaInspect || !p.Live.FailedRun:
		return errors.New("a formation needs live.replica_inspect, for replica_ssh, and live.failed_run: only the preservation ends its daemons")
	case p.Live.DaemonFacts:
		return errors.New("a formation excludes live.daemon_facts: its daemons say nothing of their use and host, and no clean L10 removes such a volume")
	case len(v.Replicas) != 3 || len(f.Addresses) != 3:
		return fmt.Errorf("a formation has three replicas with an address each: %s has %d and %d", v.ID, len(v.Replicas), len(f.Addresses))
	case v.MaxBytes != SmokeFormedBytes && v.MaxBytes != SmokeFormedLarge:
		return fmt.Errorf("a volume on three nodes has %d or %d bytes, not %d", SmokeFormedBytes, SmokeFormedLarge, v.MaxBytes)
	case v.Epoch != 1:
		return fmt.Errorf("a new volume on three nodes has epoch 1, not %d", v.Epoch)
	case f.Port < 1024 || f.Port > 65535 || f.Port == v.NFSPort || f.Port == 2049:
		return fmt.Errorf("formation port must be 1024-65535, not 2049 and not the NFS port: %d", f.Port)
	}
	for i, address := range f.Addresses {
		a, err := netip.ParseAddr(address)
		if err != nil || a.String() != address || !a.Is4() || !a.IsPrivate() || address == v.NFSClient || slices.Contains(f.Addresses[:i], address) {
			return fmt.Errorf("formation addresses must be three plain private IPv4 addresses, none of them the guest's: %q", address)
		}
		if (v.Replicas[i] == v.Owner) != (address == v.NFSServer) {
			return fmt.Errorf("formation address %q of %s: nfs_server is the owner's address and nobody else's", address, v.Replicas[i])
		}
	}
	for _, s := range p.Steps {
		if (s.Contract == "live-smoke-v1:create:"+v.ID || s.Contract == "live-smoke-v1:L10:"+v.ID) && s.TimeoutSeconds < SmokeFormedSeconds {
			return fmt.Errorf("step %s makes or ends a volume on three nodes and needs at least %d s, not %d", s.ID, SmokeFormedSeconds, s.TimeoutSeconds)
		}
	}
	return f.Etcd.check()
}

func (e SmokeEtcd) check() error {
	if len(e.Endpoints) == 0 || len(e.Endpoints) > 16 {
		return fmt.Errorf("formation needs 1 to 16 etcd endpoints, not %d", len(e.Endpoints))
	}
	for _, endpoint := range e.Endpoints {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || endpoint != "https://"+u.Host {
			return fmt.Errorf("formation etcd endpoints must be https://HOST:PORT: %q", endpoint)
		}
	}
	if e.CA == e.Cert || e.CA == e.Key || e.Cert == e.Key {
		return errors.New("formation etcd files must be three files")
	}
	for _, file := range []string{e.CA, e.Cert, e.Key} {
		if !plainSmokePath.MatchString(file) || filepath.Clean(file) != file || pathOverlap(file, SmokeHostRoot) || pathOverlap(file, SmokeFormedRoot) {
			return fmt.Errorf("formation etcd files must be plain absolute paths outside the volumes' directories: %q", file)
		}
	}
	return nil
}
