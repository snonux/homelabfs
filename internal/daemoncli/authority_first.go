package daemoncli

// M1 first formation. On one host the command reads the three private config
// and control trees itself; for three hosts it reads what each node said about
// itself (authority_first_identity.go). The trees and those files must stay
// under exclusive administration throughout the exchange.
// The command writes only a source for authority-install. Each daemon
// checks the startup floor and the earlier-data reports as usual.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
)

type firstArgs struct {
	nodes      []string // a, b, c and perhaps d: configs, or identity files
	identities bool
	ordered    bool // authority_ordered.go
	spare      spareNode
	dst        string
}

// registry is how many nodes the static registry has to have.
func (o firstArgs) registry() int { return len(o.nodes) + o.spare.count() }

func parseAuthorityFirst(args []string, stderr io.Writer) (firstArgs, error) {
	f := flag.NewFlagSet("authority-first", flag.ContinueOnError)
	f.SetOutput(stderr)
	lab := f.Bool("disposable-validation", false, "fresh live daemons, three or with --d four, and one empty disposable volume")
	identities := f.Bool("from-identities", false, "a, b and c are files of authority-first-identity, for daemons on three hosts; whether they still run is not checked")
	ordered := f.Bool("ordered", false, orderedUsage)
	var names [4]string
	var fourth string
	f.Func("d", fourthUsage, onceFlag(&fourth, "d"))
	var spare spareNode
	f.Var(&spare, "spare", spareUsage)
	for i, key := range []string{"a", "b", "c", "output"} {
		f.Func(key, "private daemon config (or identity file) for a, b, c or new authority source for output", onceFlag(&names[i], key))
	}
	if err := f.Parse(args); err != nil {
		return firstArgs{}, err
	}
	if !*lab || f.NArg() != 0 || slices.Contains(names[:], "") {
		return firstArgs{}, errors.New("authority-first requires --disposable-validation --a CONFIG --b CONFIG --c CONFIG --output FILE, or --from-identities with three identity files instead of the configs")
	}
	nodes := names[:3:3]
	if fourth != "" && spare.count() != 0 {
		return firstArgs{}, errors.New("authority-first takes --d or --spare: four nodes are the most")
	}
	if fourth != "" {
		nodes = append(nodes, fourth)
	}
	return firstArgs{nodes: nodes, identities: *identities, ordered: *ordered, spare: spare, dst: names[3]}, firstOutput(names[3])
}

// onceFlag takes one nonempty value: a repeated flag would silently drop a node.
func onceFlag(dst *string, key string) func(string) error {
	return func(s string) error {
		if *dst != "" || s == "" {
			return fmt.Errorf("need one nonempty --%s", key)
		}
		*dst = s
		return nil
	}
}

// firstOutput admits a new file in a private directory.
func firstOutput(dst string) error {
	if !filepath.IsAbs(dst) || filepath.Clean(dst) != dst {
		return errors.New("authority-first requires a clean absolute output path")
	}
	return privateDir(filepath.Dir(dst))
}

func runAuthorityFirst(ctx context.Context, args []string, output, stderr io.Writer) error {
	o, err := parseAuthorityFirst(args, stderr)
	if err != nil {
		return err
	}
	var a record.NormalAuthority
	if o.identities {
		a, err = identifiedAuthority(o.nodes, o.ordered, o.spare)
	} else {
		a, err = firstAuthority(ctx, o)
	}
	if err != nil {
		return err
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var warning string // before the file is there, as it reads one more file
	if o.ordered {
		if warning, err = gateNote(ctx, o); err != nil {
			return err
		}
	}
	if err := normalnode.InstallAuthorityFile(o.dst, a); err != nil {
		return err
	}
	report := map[string]string{"source": o.dst, "cluster_id": a.Cluster.String(), "authority_hash": hexHash(hash)}
	if o.identities {
		report["note"] = identitiesNote
	}
	if o.ordered {
		report["next"] = orderedNext
		if warning != "" {
			report["warning"] = warning
		}
	}
	return json.NewEncoder(output).Encode(report)
}

func firstAuthority(ctx context.Context, o firstArgs) (record.NormalAuthority, error) {
	names, dst, ordered := o.nodes, o.dst, o.ordered
	var zero record.NormalAuthority
	launches, formations, configs := make([]record.Launch, len(names)), make([]string, len(names)), make([]Config, len(names))
	var members cluster.Config
	for i, name := range names {
		c, err := withSockets(loadStatusConfig(ctx, name))
		if err != nil {
			return zero, err
		}
		configs[i] = c
		if err := checkFirstConfig(c, configs[0], configs[:i], dst, ordered); err != nil {
			return zero, err
		}
		m, err := firstRegistry(ctx, c, o.registry())
		if err == nil && o.registry() == 4 {
			err = errors.Join(checkFourthKeys(c), o.spare.in(m))
		}
		if err != nil {
			return zero, err
		}
		if i == 0 {
			members = m
		}
		if !reflect.DeepEqual(m, members) {
			return zero, errFirstRegistry
		}
		launches[i], formations[i], err = firstLaunch(ctx, c, m, ordered)
		if err == nil {
			err = oneFormation(formations[i], formations[0])
		}
		if err != nil {
			return zero, fmt.Errorf("authority-first node %s: %w", c.NodeID, err)
		}
	}
	if err := o.spare.beside(launches); err != nil {
		return zero, err
	}
	return newFirstAuthority(configs[0], members, launches)
}

var errFirstRegistry = errors.New("authority-first needs one static registry with three nodes and no earlier volumes, or with --d or --spare one with four nodes")

// firstRegistry wants one of these numbers of nodes.
func firstRegistry(ctx context.Context, c Config, nodes ...int) (cluster.Config, error) {
	m, err := (cluster.JSONFile{Path: c.AllOriginCluster}).Load(ctx)
	if err == nil && (!slices.Contains(nodes, len(m.Nodes)) || len(m.Volumes) != 0) {
		err = errFirstRegistry
	}
	return m, err
}

// checkFirstConfig is one config beside the others of the same host.
func checkFirstConfig(c, first Config, prior []Config, dst string, ordered bool) error {
	if err := checkFirstMode(c, ordered); err != nil {
		return err
	}
	if err := firstTermsOf(c).agree(firstTermsOf(first)); err != nil {
		return err
	}
	for _, other := range prior {
		if other.NodeID == c.NodeID || other.AllOriginAuthority == c.AllOriginAuthority {
			return errors.New("authority-first needs distinct nodes and installation paths")
		}
	}
	return checkFirstPaths(c, dst)
}

func checkFirstKeys(c Config) error {
	if !c.AllOriginClientIO || c.AllOriginPort == 0 || c.AllOriginCluster == "" ||
		c.AllOriginReadiness || c.AllOriginCheckpoints && (!c.AllOriginNFSLabMount || !c.AllOriginRetirement) || c.AllOriginEmergency || c.AllOriginAcceptLoss || c.Trim {
		return errors.New("authority-first needs all_origin_client_io with a static cluster and port, without readiness, emergency, accept-loss or trim, and with checkpoints only beside all_origin_nfs_lab_mount and all_origin_retirement")
	}
	return nil
}

// firstTerms are the keys that the configs of the three nodes must share.
type firstTerms struct {
	volume, promise string
	port            uint64
	nfsLab, large   bool
	labPartner      bool
	retires         bool
	namelessEnd     bool // the authority says it for all three (record.SettingsManifest)
	takeover, gate  bool
	restored        bool
	transactions    bool // the authority says it for all three too (record.RunsManifest)
}

func firstTermsOf(c Config) firstTerms {
	return firstTerms{volume: c.VolumeID, promise: c.AllOriginPromiseGeneration, port: uint64(c.AllOriginPort), nfsLab: c.AllOriginNFSLab, large: c.AllOriginNFSLabLarge, labPartner: c.AllOriginNFSLabPartner, retires: c.AllOriginRetirement, namelessEnd: c.AllOriginNamelessEnd, takeover: c.AllOriginTakeover, gate: c.AllOriginEtcdGate, restored: c.AllOriginRestored, transactions: c.AllOriginTransactions} //nolint:gosec // checkAllOrigin bounds the port
}

func (t firstTerms) agree(first firstTerms) error {
	if t.nfsLab != first.nfsLab {
		return errors.New("authority-first needs all_origin_nfs_lab on every node or on none")
	}
	if t.large != first.large {
		return errors.New("authority-first needs all_origin_nfs_lab_large on every node or on none")
	}
	if t.labPartner != first.labPartner {
		return errors.New("authority-first needs all_origin_nfs_lab_partner on every node or on none")
	}
	if t.retires != first.retires || t.namelessEnd != first.namelessEnd {
		return errors.New("authority-first needs all_origin_retirement and all_origin_nameless_end each on every node or on none")
	}
	if t.takeover != first.takeover {
		return errors.New("authority-first needs all_origin_takeover on every node or on none")
	}
	if t.gate != first.gate {
		return errors.New("authority-first needs all_origin_etcd_gate on every node or on none")
	}
	if t.restored != first.restored {
		return errors.New("authority-first needs all_origin_restored on every node or on none")
	}
	if t.transactions != first.transactions {
		return errors.New("authority-first needs all_origin_transactions on every node or on none")
	}
	if t != first {
		return errors.New("authority-first needs a common volume, promise generation and replication port")
	}
	return nil
}

// checkFirstPaths is what one node's disk must look like before the first start
// of its volume, and keeps the output away from it.
func checkFirstPaths(c Config, dst string) error {
	for _, path := range []string{c.ControlDir, c.VolumeDir, c.Mountpoint, c.AllOriginAuthority} {
		if containsPath(path, dst) || containsPath(dst, path) {
			return errors.New("authority-first output must be outside every daemon tree and installation path")
		}
	}
	if err := checkPath(c.VolumeDir, true); err != nil {
		return err
	}
	if present(c.VolumeDir) && !emptyDir(c.VolumeDir) {
		return errors.New("authority-first refuses a populated local volume")
	}
	if err := checkPath(filepath.Dir(c.AllOriginAuthority), false); err != nil {
		return err
	}
	if present(c.AllOriginAuthority) {
		return errors.New("authority-first refuses an existing authority")
	}
	return privateDir(c.ControlDir)
}

// Status identifies the live node. Its single launch must agree with the
// static registry, the on-disk manifest and the journal birth record. formation is the ordered one that it waits for.
func firstLaunch(ctx context.Context, c Config, m cluster.Config, ordered bool) (_ record.Launch, formation string, _ error) {
	var zero record.Launch
	node, _ := fsapi.ParseUUID(c.NodeID) // loadStatusConfig
	if !slices.ContainsFunc(m.Nodes, func(n cluster.Node) bool { return n.ID == node && n.Admission == cluster.Admitted }) {
		return zero, "", errors.New("node is not admitted")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := admin.Call(ctx, filepath.Join(c.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "status"})
	if err != nil {
		return zero, "", err
	}
	if r.Status == nil || r.Status.NodeID != c.NodeID || len(r.Status.Volumes) != 0 {
		return zero, "", errors.New("live replication status names a different node")
	}
	dir := filepath.Join(c.ControlDir, incarnationsName)
	if err := privateDir(dir); err != nil {
		return zero, "", err
	}
	ids, err := incarnations(c.ControlDir)
	if err != nil || len(ids) != 1 {
		return zero, "", errors.Join(err, errors.New("need exactly one launch"))
	}
	raw, err := readRegular(filepath.Join(dir, ids[0]+".json"), 4096)
	if err != nil {
		return zero, "", err
	}
	var manifest struct {
		Version uint64 `json:"format_version"`
		Cluster string `json:"cluster_id"`
		Node    string `json:"node_id"`
		ID      string `json:"incarnation_id"`
	}
	if err := cluster.DecodeStrict(raw, &manifest); err != nil || manifest.Version != 1 || manifest.Cluster != m.Cluster.String() ||
		manifest.Node != c.NodeID || manifest.ID != ids[0] {
		return zero, "", errors.New("invalid or mismatched first incarnation")
	}
	if err := firstBirth(ctx, c.ControlDir, m.Cluster, node, ids); err != nil {
		return zero, "", err
	}
	id, _ := fsapi.ParseUUID(ids[0]) // incarnations
	l := record.Launch{Node: node, Incarnation: id}
	formation, err = checkFirstOrder(ctx, c, m, l, r.Status.Formation, ordered)
	return l, formation, err
}

// Before installation there must be exactly the three files of a fresh
// birth record (born, since and the one launch). Nothing else, even under
// a different volume. The installer will check for earlier data again.
func firstBirth(ctx context.Context, control string, clusterID, node fsapi.UUID, ids []string) (retErr error) {
	dir := filepath.Join(control, "normal-journal")
	if err := privateDir(dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != tornwitness.BirthTree || !entries[0].IsDir() {
		return errors.Join(err, errors.New("expected only a fresh journal birth record"))
	}
	birth := filepath.Join(dir, tornwitness.BirthTree)
	if err := privateDir(birth); err != nil {
		return err
	}
	info, err := os.Lstat(filepath.Join(birth, tornwitness.BirthFile))
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return errors.Join(err, errors.New("expected a bounded birth record"))
	}
	root, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	r, err := tornwitness.Scan(ctx, root, tornwitness.Question{}, nil)
	if err != nil {
		return err
	}
	changed, err := bornChanged(birth)
	if err != nil {
		return err
	}
	r.FitBirth(clusterID, node, ids, changed)
	if r.Files != 3 || r.Birth == nil || r.Unborn != "" {
		return errors.New("journal birth does not match the first launch")
	}
	return nil
}

func newFirstAuthority(c Config, m cluster.Config, launches []record.Launch) (record.NormalAuthority, error) {
	volume, _ := fsapi.ParseUUID(c.VolumeID)
	recovery, _ := fsapi.ParseUUID(c.AllOriginPromiseGeneration)
	var ids []fsapi.UUID
	for _, l := range launches {
		ids = append(ids, l.Node)
	}
	copies := slices.Clone(ids[:3]) // a fourth node writes and keeps none
	for _, of := range [][]fsapi.UUID{ids, copies} {
		slices.SortFunc(of, func(x, y fsapi.UUID) int { return bytes.Compare(x[:], y[:]) })
	}
	// The lineage starts with this exact first formation, including C's
	// launch. There is no predecessor and no proof of fencing one.
	seed := fmt.Appendf(nil, "HOMELABFS-M1-FIRST/1 %s %d %s %s", m.Cluster, m.Revision, volume, recovery)
	seen := map[fsapi.UUID]bool{}
	for _, id := range append([]fsapi.UUID{m.Cluster, volume, recovery}, ids...) {
		if !id.Valid() || seen[id] {
			return record.NormalAuthority{}, errors.New("ambiguous first formation identities: need three distinct nodes, or with --d four distinct nodes, and a cluster, volume and promise generation of their own")
		}
		seen[id] = true
	}
	for _, l := range launches {
		if !l.Incarnation.Valid() || seen[l.Incarnation] {
			return record.NormalAuthority{}, errors.New("ambiguous first launch")
		}
		seen[l.Incarnation] = true
		seed = fmt.Appendf(seed, " %s %s", l.Node, l.Incarnation)
	}
	a := record.NormalAuthority{Cluster: m.Cluster, RegistryRevision: m.Revision, RecoveryGeneration: recovery, ManifestVersion: 1, ManifestSHA256: record.SettingsManifest(c.AllOriginNamelessEnd),
		Admitted: ids, Sequencer: launches[0], OwnerPartner: launches[1], FenceLineage: []record.Hash{sha256.Sum256(seed)},
		Volumes: []record.NormalVolume{{Volume: volume, Epoch: 1, Replicas: copies}}}
	if c.AllOriginTransactions {
		a.ManifestSHA256 = record.RunsManifest()
		if c.AllOriginNamelessEnd {
			a.ManifestSHA256 = record.RunsNamelessManifest()
		}
	}
	for _, dst := range []*fsapi.UUID{&a.Registry, &a.Closure, &a.Volumes[0].Generation, &a.Volumes[0].Configuration} {
		id, err := freshID()
		if err != nil {
			return record.NormalAuthority{}, err
		}
		*dst = id
	}
	return a, nil
}
