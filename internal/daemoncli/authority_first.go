package daemoncli

// M1 first formation on one host. The three private config and control
// trees must stay under exclusive administration throughout the exchange.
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

func runAuthorityFirst(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("authority-first", flag.ContinueOnError)
	f.SetOutput(stderr)
	lab := f.Bool("disposable-validation", false, "three fresh local daemons and one empty disposable volume")
	var names [4]string
	for i, key := range []string{"a", "b", "c", "output"} {
		f.Func(key, "private daemon config for a, b, c or new authority source for output", func(s string) error {
			if names[i] != "" || s == "" {
				return fmt.Errorf("need one nonempty --%s", key)
			}
			names[i] = s
			return nil
		})
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if !*lab || f.NArg() != 0 || slices.Contains(names[:], "") {
		return errors.New("authority-first requires --disposable-validation --a CONFIG --b CONFIG --c CONFIG --output FILE")
	}
	dst := names[3]
	if !filepath.IsAbs(dst) || filepath.Clean(dst) != dst {
		return errors.New("authority-first requires a clean absolute output path")
	}
	if err := privateDir(filepath.Dir(dst)); err != nil {
		return err
	}
	a, err := firstAuthority(ctx, [3]string(names[:3]), dst)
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
	if err := normalnode.InstallAuthorityFile(dst, a); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]string{"source": dst, "cluster_id": a.Cluster.String(), "authority_hash": hexHash(hash)})
}

func firstAuthority(ctx context.Context, names [3]string, dst string) (record.NormalAuthority, error) {
	var zero record.NormalAuthority
	var launches [3]record.Launch
	var configs [3]Config
	var members cluster.Config
	for i, name := range names {
		c, err := loadStatusConfig(ctx, name)
		if err != nil {
			return zero, err
		}
		configs[i] = c
		if err := checkFirstConfig(c, configs[0], configs[:i], dst); err != nil {
			return zero, err
		}
		m, err := (cluster.JSONFile{Path: c.AllOriginCluster}).Load(ctx)
		if err != nil {
			return zero, err
		}
		if i == 0 {
			members = m
		}
		if !reflect.DeepEqual(m, members) || len(m.Nodes) != 3 || len(m.Volumes) != 0 {
			return zero, errors.New("authority-first needs one static registry with three nodes and no earlier volumes")
		}
		launches[i], err = firstLaunch(ctx, c, m)
		if err != nil {
			return zero, fmt.Errorf("authority-first node %s: %w", c.NodeID, err)
		}
	}
	return newFirstAuthority(configs[0], members, launches)
}

func checkFirstConfig(c, first Config, prior []Config, dst string) error {
	if !c.AllOriginClientIO || c.AllOriginPort == 0 || c.AllOriginCluster == "" ||
		c.AllOriginReadiness || c.AllOriginCheckpoints || c.AllOriginEmergency || c.AllOriginAcceptLoss || c.Trim {
		return errors.New("authority-first needs all_origin_client_io with a static cluster and port, without readiness, checkpoints, emergency, accept-loss or trim")
	}
	if c.AllOriginNFSLab != first.AllOriginNFSLab {
		return errors.New("authority-first needs all_origin_nfs_lab on every node or on none")
	}
	if c.VolumeID != first.VolumeID || c.AllOriginPromiseGeneration != first.AllOriginPromiseGeneration || c.AllOriginPort != first.AllOriginPort {
		return errors.New("authority-first needs a common volume, promise generation and replication port")
	}
	for _, other := range prior {
		if other.NodeID == c.NodeID || other.AllOriginAuthority == c.AllOriginAuthority {
			return errors.New("authority-first needs three distinct nodes and installation paths")
		}
	}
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
// static registry, the on-disk manifest and the journal birth record.
func firstLaunch(ctx context.Context, c Config, m cluster.Config) (record.Launch, error) {
	var zero record.Launch
	node, _ := fsapi.ParseUUID(c.NodeID) // loadStatusConfig
	if !slices.ContainsFunc(m.Nodes, func(n cluster.Node) bool { return n.ID == node && n.Admission == cluster.Admitted }) {
		return zero, errors.New("node is not admitted")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := admin.Call(ctx, filepath.Join(c.ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "status"})
	if err != nil {
		return zero, err
	}
	if r.Status == nil || r.Status.NodeID != c.NodeID || len(r.Status.Volumes) != 0 {
		return zero, errors.New("live replication status names a different node")
	}
	dir := filepath.Join(c.ControlDir, incarnationsName)
	if err := privateDir(dir); err != nil {
		return zero, err
	}
	ids, err := incarnations(c.ControlDir)
	if err != nil || len(ids) != 1 {
		return zero, errors.Join(err, errors.New("need exactly one launch"))
	}
	raw, err := readRegular(filepath.Join(dir, ids[0]+".json"), 4096)
	if err != nil {
		return zero, err
	}
	var manifest struct {
		Version uint64 `json:"format_version"`
		Cluster string `json:"cluster_id"`
		Node    string `json:"node_id"`
		ID      string `json:"incarnation_id"`
	}
	if err := cluster.DecodeStrict(raw, &manifest); err != nil || manifest.Version != 1 || manifest.Cluster != m.Cluster.String() ||
		manifest.Node != c.NodeID || manifest.ID != ids[0] {
		return zero, errors.New("invalid or mismatched first incarnation")
	}
	if err := firstBirth(ctx, c.ControlDir, m.Cluster, node, ids); err != nil {
		return zero, err
	}
	id, _ := fsapi.ParseUUID(ids[0]) // incarnations
	return record.Launch{Node: node, Incarnation: id}, nil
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

func newFirstAuthority(c Config, m cluster.Config, launches [3]record.Launch) (record.NormalAuthority, error) {
	volume, _ := fsapi.ParseUUID(c.VolumeID)
	recovery, _ := fsapi.ParseUUID(c.AllOriginPromiseGeneration)
	ids := []fsapi.UUID{launches[0].Node, launches[1].Node, launches[2].Node}
	slices.SortFunc(ids, func(x, y fsapi.UUID) int { return bytes.Compare(x[:], y[:]) })
	// The lineage starts with this exact first formation, including C's
	// launch. There is no predecessor and no proof of fencing one.
	seed := fmt.Appendf(nil, "HOMELABFS-M1-FIRST/1 %s %d %s %s", m.Cluster, m.Revision, volume, recovery)
	seen := map[fsapi.UUID]bool{}
	for _, id := range []fsapi.UUID{m.Cluster, volume, recovery, ids[0], ids[1], ids[2]} {
		if !id.Valid() || seen[id] {
			return record.NormalAuthority{}, errors.New("ambiguous first formation identities")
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
	a := record.NormalAuthority{Cluster: m.Cluster, RegistryRevision: m.Revision, RecoveryGeneration: recovery, ManifestVersion: 1,
		Admitted: ids, Sequencer: launches[0], OwnerPartner: launches[1], FenceLineage: []record.Hash{sha256.Sum256(seed)},
		Volumes: []record.NormalVolume{{Volume: volume, Epoch: 1, Replicas: ids}}}
	for _, dst := range []*fsapi.UUID{&a.Registry, &a.Closure, &a.Volumes[0].Generation, &a.Volumes[0].Configuration} {
		id, err := freshID()
		if err != nil {
			return record.NormalAuthority{}, err
		}
		*dst = id
	}
	return a, nil
}
