package daemoncli

// The first authority of an ordered formation (ad5; Static-cluster.md, "The first
// authority of an ordered formation"): --ordered of authority-first and of
// authority-first-identity, and what authority-install asks etcd. Such a formation needs all_origin_readiness, which both refuse
// without the flag, as a daemon with readiness serves under no authority that it did not
// form. Everything else that they check stays.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const orderedUsage = "for a formation with --ordered-formation-dir: the daemons have readiness and the etcd keys, and started with that flag and with --ordered-restart-port, or with all_origin_takeover without that port"

// orderedNext is part of the output, as the wrong order costs the cluster ID.
const orderedNext = "run authority-register before the authority-install of each node"

// checkFirstMode is what the keys of one node must be.
func checkFirstMode(c Config, ordered bool) error {
	if !ordered {
		return checkFirstKeys(c)
	}
	var o serveOptions
	if !c.AllOriginTakeover {
		if o.restartPort = 1; c.AllOriginPort == 1 { // the daemon's own is a flag, so any that its keys allow
			o.restartPort++
		}
	}
	err := checkFormationKeys(c, o)
	if err == nil && o.restartPort != 0 {
		err = checkRestartPort(c, o)
	}
	if err != nil {
		return fmt.Errorf("authority-first --ordered: a daemon with these keys begins no ordered formation: %w", err)
	}
	if c.AllOriginPort == 0 || c.AllOriginCluster == "" || !c.AllOriginPromises || len(c.AllOriginEtcdEndpoints) == 0 || c.Trim {
		return errors.New("authority-first --ordered needs all_origin_promises and the all_origin_etcd keys with a static cluster and port, without trim")
	}
	return nil
}

// checkFirstOrder refuses a daemon that started without the flag of an ordered formation, and one that waits for none. It
// would never serve, and once the file is in etcd the cluster ID takes no other. It gives the ID of the formation.
func checkFirstOrder(ctx context.Context, c Config, m cluster.Config, l record.Launch, says *admin.OrderedFormation, ordered bool) (string, error) {
	if !ordered {
		return "", nil
	}
	flag := "--ordered-restart-port"
	if c.AllOriginTakeover {
		flag = formationFlag
	}
	if err := cluster.OnlyOrdered(ctx, c.ControlDir, cluster.Identity{Cluster: m.Cluster, Node: l.Node, Incarnation: l.Incarnation}); err != nil {
		return "", fmt.Errorf("the daemon was not started with %s: %w", flag, err)
	}
	switch {
	case says == nil:
		return "", errors.New("the status of the daemon has no formation that waits: it was not started with " + formationFlag)
	case says.Formed || strings.HasPrefix(says.Waits, formationEnded):
		return "", fmt.Errorf("the formation %s of the daemon waits for no authority any more: formed %t, %s", says.ID, says.Formed, says.Waits)
	}
	return says.ID, nil
}

// oneFormation: each node takes only records of the formation that its directory names, so three that differ never form.
func oneFormation(id, first string) error {
	if id != first {
		return fmt.Errorf("the daemons wait for different formations, %s and %s: the directory of %s has the same UUID as its name on every node", first, id, formationFlag)
	}
	return nil
}

// gateNote is of three nodes that a takeover will never take. They agree by now, so the first one speaks for all.
func gateNote(ctx context.Context, o firstArgs) (string, error) {
	var t firstTerms
	if o.identities {
		x, err := readFirstIdentity(o.nodes[0], o.ordered, len(o.nodes))
		if err != nil {
			return "", err
		}
		t = x.terms()
	} else {
		c, err := loadStatusConfig(ctx, o.nodes[0])
		if err != nil {
			return "", err
		}
		t = firstTermsOf(c)
	}
	if !t.takeover || t.gate {
		return "", nil
	}
	return "no takeover can ever begin in this cluster: the three daemons have all_origin_takeover without all_origin_etcd_gate, and one that is started again to get the key is no member any more. " +
		"Until authority-register has run, nothing is spent but the three launches: begin again with the key on all three", nil
}

const formationFlag = "--ordered-formation-dir"

// checkRegistered is for authority-install beside a daemon that forms: there the file has to be in etcd first. The floor of
// the node takes the grant when it installs, once, so the wrong order costs the launch of each node. A node without an
// ordered launch, or without the etcd keys, forms nothing in this way.
func checkRegistered(ctx context.Context, c Config, a record.NormalAuthority) (retErr error) {
	if len(c.AllOriginEtcdEndpoints) == 0 {
		return nil
	}
	if ordered, err := cluster.HasOrdered(ctx, c.ControlDir); !ordered || err != nil {
		return err
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	client, err := coord.NewEtcd(ctx, etcdConfig(c, a.Cluster, defaultServeOptions.etcdTimeout))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, client.Close()) }()
	o, err := client.Observe(ctx, a.Volumes[0].Volume)
	switch {
	case err != nil:
		return fmt.Errorf("nothing was installed: this node waits for an ordered formation, and etcd did not say whether the authority is registered: %w", err)
	case o.Activation == nil || o.Grant == nil:
		return errors.New("nothing was installed: this node waits for an ordered formation, and etcd has no authority of the volume. Run authority-register first, then this again")
	case o.Activation.Activation.Authority != hexHash(hash) || o.Activation.Revision != o.Grant.Revision:
		return fmt.Errorf("nothing was installed: etcd names authority %s for the volume, and this file is %s", o.Activation.Activation.Authority, hexHash(hash))
	}
	return nil
}

// firstFormat is the format of an identity file. A node writes format 2 for an ordered
// formation, so neither kind is taken for the other, nor by a build that knows only one. Formats 3 and 4 are 1 and 2 of a node whose
// registry has four nodes: without them three such files would pass for all of a registry.
func firstFormat(ordered bool, nodes int) uint64 {
	switch {
	case ordered && nodes == 4:
		return 4
	case ordered:
		return 2
	case nodes == 4:
		return 3
	}
	return 1
}

// firstNode is what a file of either format says. Format 1 has no place for the two settings of a takeover, and both are off in
// it: its writer refuses readiness (checkFirstKeys), without which no config has them. So it means "off", and is no
// "not known".
type firstNode struct {
	firstIdentity
	takeover, gate bool
	restored       bool
	labPartner     bool   // format 1 has no place for it, and needs none: it goes only with a takeover or with transactions
	transactions   bool   // format 1 has no place for it either, and its writer refuses the key
	formation      string // empty in format 1, which is for no ordered formation
}

// orderedIdentity is format 2. A file without one of its fields is refused, not read as "off".
type orderedIdentity struct {
	Version     uint64 `json:"format_version"`
	Cluster     string `json:"cluster_id"`
	Revision    uint64 `json:"registry_revision"`
	Registry    string `json:"registry_sha256"`
	Volume      string `json:"volume_id"`
	Promise     string `json:"promise_generation"`
	Port        uint64 `json:"replication_port"`
	NFSLab      bool   `json:"all_origin_nfs_lab"`
	Large       bool   `json:"all_origin_nfs_lab_large"`
	LabPartner  bool   `json:"all_origin_nfs_lab_partner"`
	Retires     bool   `json:"all_origin_retirement"`
	NamelessEnd bool   `json:"all_origin_nameless_end"`
	Takeover    bool   `json:"all_origin_takeover"`
	Gate        bool   `json:"all_origin_etcd_gate"`
	Restored    bool   `json:"all_origin_restored"`
	Transacts   bool   `json:"all_origin_transactions"`
	Formation   string `json:"formation_id"`
	Node        string `json:"node_id"`
	Incarnation string `json:"incarnation_id"`
}

// file is what is written.
func (x firstNode) file() any {
	if x.Version != firstFormat(true, 3) && x.Version != firstFormat(true, 4) {
		return x.firstIdentity
	}
	return orderedIdentity{Version: x.Version, Cluster: x.Cluster, Revision: x.Revision, Registry: x.Registry, Volume: x.Volume, Promise: x.Promise, Port: x.Port,
		NFSLab: x.NFSLab, Large: x.Large, LabPartner: x.labPartner, Retires: x.Retires, NamelessEnd: x.Ends, Takeover: x.takeover, Gate: x.gate, Restored: x.restored, Transacts: x.transactions, Formation: x.formation, Node: x.Node, Incarnation: x.Incarnation}
}

func readFirstIdentity(name string, ordered bool, nodes int) (x firstNode, err error) {
	raw, err := readPrivateFile(name)
	if err != nil {
		return x, err
	}
	var kind struct {
		Version uint64 `json:"format_version"`
	}
	if want := firstFormat(ordered, nodes); json.Unmarshal(raw, &kind) == nil && kind.Version != want {
		return x, fmt.Errorf("unsupported format %d, need %d: format 1 is written without --ordered, 2 with it, and 3 and 4 for the same by a node of a registry with four nodes", kind.Version, want)
	}
	if !ordered {
		err = cluster.DecodeStrict(raw, &x.firstIdentity)
		return x, err
	}
	var file orderedIdentity
	if err := cluster.DecodeStrict(raw, &file); err != nil {
		return x, fmt.Errorf("format %d, with all_origin_nfs_lab_partner, all_origin_retirement, all_origin_nameless_end, all_origin_takeover, all_origin_etcd_gate, all_origin_restored, all_origin_transactions and formation_id: %w", kind.Version, err)
	}
	if _, err := fsapi.ParseUUID(file.Formation); err != nil {
		return x, fmt.Errorf("formation_id: %w", err)
	}
	x.labPartner, x.takeover, x.gate, x.restored, x.transactions, x.formation = file.LabPartner, file.Takeover, file.Gate, file.Restored, file.Transacts, file.Formation
	err = json.Unmarshal(raw, &x.firstIdentity) // the fields that both formats have
	return x, err
}
