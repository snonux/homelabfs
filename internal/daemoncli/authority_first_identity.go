package daemoncli

// M1 first formation across hosts. Nobody can read three nodes' configs,
// control directories and admin sockets from one place there, so each node
// checks itself beside its live daemon and writes down who it is; then
// authority-first --from-identities builds the authority from the three files.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// identitiesNote is part of the command's output: an operator who reads only
// that must not take the source for a statement about the daemons of now.
const identitiesNote = "built from identity files: whether the daemons still run as those files say was not checked; if A or B has started again since, the volume takes no write"

// firstIdentity is what one node says about itself, and format 1 of the file (orderedIdentity is format 2). Only public facts: the
// file travels between hosts, so it has no path, no address and no secret.
type firstIdentity struct {
	Version     uint64 `json:"format_version"`
	Cluster     string `json:"cluster_id"`
	Revision    uint64 `json:"registry_revision"`
	Registry    string `json:"registry_sha256"`
	Volume      string `json:"volume_id"`
	Promise     string `json:"promise_generation"`
	Port        uint64 `json:"replication_port"`
	NFSLab      bool   `json:"all_origin_nfs_lab"`
	Large       bool   `json:"all_origin_nfs_lab_large"`
	Retires     bool   `json:"all_origin_retirement"`
	Ends        bool   `json:"all_origin_nameless_end"`
	Node        string `json:"node_id"`
	Incarnation string `json:"incarnation_id"`
}

func runFirstIdentity(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("authority-first-identity", flag.ContinueOnError)
	f.SetOutput(stderr)
	lab := f.Bool("disposable-validation", false, "a fresh live daemon of one empty disposable volume")
	ordered := f.Bool("ordered", false, orderedUsage)
	var config, dst string
	f.Func("config", "private config of the daemon that runs on this host", onceFlag(&config, "config"))
	f.Func("output", "new private identity file", onceFlag(&dst, "output"))
	if err := f.Parse(args); err != nil {
		return err
	}
	if !*lab || f.NArg() != 0 || config == "" || dst == "" {
		return errors.New("authority-first-identity requires --disposable-validation --config CONFIG --output FILE")
	}
	if err := firstOutput(dst); err != nil {
		return err
	}
	x, err := identifyFirst(ctx, config, dst, *ordered)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := writeNewJSON(ctx, dst, x.file()); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]string{"identity": dst, "node_id": x.Node, "incarnation_id": x.Incarnation})
}

// identifyFirst makes every check that authority-first makes of one node of its
// own host. What the nodes must share is left to the reader of the files.
func identifyFirst(ctx context.Context, name, dst string, ordered bool) (firstNode, error) {
	var zero firstNode
	c, err := withSockets(loadStatusConfig(ctx, name))
	if err != nil {
		return zero, err
	}
	if err := checkFirstMode(c, ordered); err != nil {
		return zero, err
	}
	if c.AllOriginTransactions && !ordered {
		return zero, errors.New("authority-first-identity without --ordered has no word for all_origin_transactions: make the authority with authority-first from the three configurations")
	}
	if err := checkFirstPaths(c, dst); err != nil {
		return zero, err
	}
	m, err := firstRegistry(ctx, c, 3, 4)
	if err == nil && len(m.Nodes) == 4 {
		err = checkFourthKeys(c)
	}
	if err != nil {
		return zero, err
	}
	registry, err := registryHash(m)
	if err != nil {
		return zero, err
	}
	launch, formation, err := firstLaunch(ctx, c, m, ordered)
	if err != nil {
		return zero, fmt.Errorf("authority-first-identity node %s: %w", c.NodeID, err)
	}
	t := firstTermsOf(c)
	return firstNode{labPartner: t.labPartner, takeover: t.takeover, gate: t.gate, restored: t.restored, transactions: t.transactions, formation: formation, firstIdentity: firstIdentity{Version: firstFormat(ordered, len(m.Nodes)), Cluster: m.Cluster.String(), Revision: m.Revision, Registry: registry, Volume: t.volume, Promise: t.promise,
		Port: t.port, NFSLab: t.nfsLab, Large: t.large, Retires: t.retires, Ends: t.namelessEnd, Node: launch.Node.String(), Incarnation: launch.Incarnation.String()}}, nil
}

// registryHash is over what the registry says, not over the bytes of its file:
// on one host too, two files that differ only in white space are one registry.
func registryHash(m cluster.Config) (string, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = io.WriteString(h, "HOMELABFS-M1-REGISTRY/1 ") // a hash takes every write
	_, _ = h.Write(raw)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// identifiedAuthority builds the authority from the files of A, B and C, and of a fourth node. It
// reaches no daemon and so cannot tell whether one stopped or started again
// since. That is safe: the authority names the launches of A and B, so a later
// one gets no role, and A grants nothing before all nodes said, with
// this authority installed, that their disks hold no earlier data
// (TestFirstIdentityOfAnEndedLaunch). The files need no list of the admitted
// nodes: each node found itself admitted in a registry of three, or of four by the
// format of the file (identifyFirst), so as many distinct ones of the same registry are all of it, or with
// --spare all but the one that is named.
func identifiedAuthority(names []string, ordered bool, spare spareNode) (record.NormalAuthority, error) {
	var zero record.NormalAuthority
	ids, launches := make([]firstNode, len(names)), make([]record.Launch, len(names))
	var m cluster.Config
	for i, name := range names {
		var err error
		if ids[i], err = readFirstIdentity(name, ordered, len(names)+spare.count()); err == nil {
			m.Cluster, launches[i], err = ids[i].parse()
		}
		if err == nil {
			err = ids[i].agree(ids[0])
		}
		if err != nil {
			return zero, fmt.Errorf("identity file %s: %w", name, err)
		}
	}
	if err := spare.beside(launches); err != nil { // that the registry has it is for authority-register to see: the files have its hash only
		return zero, err
	}
	m.Revision = ids[0].Revision
	return newFirstAuthority(Config{VolumeID: ids[0].Volume, AllOriginPromiseGeneration: ids[0].Promise, AllOriginNamelessEnd: ids[0].Ends, AllOriginTransactions: ids[0].transactions}, m, launches)
}

// parse checks every value: the file came from another host, and what follows
// takes the fields for valid, as it may with those of a loaded config.
func (x firstIdentity) parse() (clusterID fsapi.UUID, l record.Launch, err error) {
	if hash, err := hex.DecodeString(x.Registry); err != nil || len(hash) != sha256.Size || x.Revision == 0 || x.Port == 0 || x.Port > 65535 {
		return clusterID, l, errors.New("invalid registry revision or hash, or replication port")
	}
	var volume, promise fsapi.UUID
	for _, f := range []struct {
		dst  *fsapi.UUID
		text string
	}{{&clusterID, x.Cluster}, {&volume, x.Volume}, {&promise, x.Promise}, {&l.Node, x.Node}, {&l.Incarnation, x.Incarnation}} {
		if *f.dst, err = fsapi.ParseUUID(f.text); err != nil {
			return clusterID, l, err
		}
	}
	return clusterID, l, nil
}

func (x firstNode) agree(first firstNode) error {
	if x.Cluster != first.Cluster || x.Revision != first.Revision || x.Registry != first.Registry {
		return errFirstRegistry
	}
	if err := x.terms().agree(first.terms()); err != nil {
		return err
	}
	return oneFormation(x.formation, first.formation)
}

func (x firstNode) terms() firstTerms {
	return firstTerms{volume: x.Volume, promise: x.Promise, port: x.Port, nfsLab: x.NFSLab, large: x.Large, labPartner: x.labPartner, retires: x.Retires, namelessEnd: x.Ends, takeover: x.takeover, gate: x.gate, restored: x.restored, transactions: x.transactions}
}
