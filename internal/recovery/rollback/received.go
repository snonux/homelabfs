package rollback

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The files of a directory with a received set, beside the components themselves. SealSet writes them.
const (
	SetComponents   = "components.json" // SetComponent of each dataset
	SetAllowlist    = "allowlist.json"
	SetManifest     = "manifest.json"
	SetSeal         = "seal.json"
	SetInventory    = "inventory"    // a directory: the records of the chain, in the order of their names
	SetCoordination = "coordination" // the export of etcd, as the manifest has its SHA-256
	SetRecords      = "records"      // optional, a directory: frames of the set, where no statement has them
	SetAuthority    = "authority"    // optional: the authority of the set, where no statement has it
)

// SetComponent says where a received dataset is and what ZFS says of it there.
type SetComponent struct {
	Node         string `json:"node"`
	Dataset      string `json:"dataset"`       // its name in the allowlist
	Target       string `json:"target"`        // below the directory of the set
	DatasetGUID  uint64 `json:"dataset_guid"`  // of the allowlist, as the stream had it
	SnapshotGUID uint64 `json:"snapshot_guid"` // as received
	Publication  bool   `json:"publication"`   // something shares or mounts it for clients
}

// SetInput is what the operator says of a received set.
type SetInput struct {
	Dir        string
	Signer     ed25519.PublicKey // of the seal, pinned
	Statements []Statement       // of all old directories. They are the state of the nodes: each was made while no daemon ran there
	Content    bool              // without the state of the nodes, for a look before the daemons are stopped
	Live       []string          // directories of daemons on this host, which no component may touch
	View       logicalview.Limits
	Journals   segment.OriginLimits
}

// CheckSet is Check for a set in a directory. It writes nothing there.
func CheckSet(ctx context.Context, in SetInput) (_ *nextview.View, _ Checked, retErr error) {
	dir, err := filepath.EvalSymlinks(in.Dir)
	if err != nil {
		return nil, Checked{}, err
	}
	in.Dir = dir
	r := &receivedSet{SetInput: in, in: restore.Input{Signer: in.Signer, Limits: in.Journals, Journals: map[record.UUID]segment.Backend{}}, controls: map[record.UUID]keepstore.Backend{}}
	defer func() { retErr = errors.Join(retErr, r.close()) }()
	for _, step := range []func(context.Context) error{r.papers, r.records, r.authority, r.components, r.nodes} {
		if err := step(ctx); err != nil {
			return nil, Checked{}, fmt.Errorf("rollback: the set in %s: %w", in.Dir, err)
		}
	}
	v, out, err := Check(ctx, r.in, r.controls, in.View)
	if err != nil {
		return nil, Checked{}, err
	}
	c := Checked{Whole: !in.Content, Cluster: r.in.Cluster, Closure: r.in.Closure, Set: out.Set, SetDigest: out.SetDigest, Checkpoint: out.Checkpoint, Cut: out.Cuts[0], Sources: out.Sources, View: v.Digest()}
	for _, s := range in.Statements {
		h, err := s.Whole()
		if err != nil {
			return nil, Checked{}, err
		}
		c.Statements = append(c.Statements, h)
	}
	slices.SortFunc(c.Statements, func(a, b record.Hash) int { return bytes.Compare(a[:], b[:]) })
	return v, c, nil
}

type receivedSet struct {
	SetInput
	in       restore.Input
	controls map[record.UUID]keepstore.Backend
	allow    admin.SnapshotAllowlist
	set      record.UUID
	opened   []*vfs.OS
}

func (r *receivedSet) close() (err error) {
	for _, d := range r.opened {
		err = errors.Join(err, d.Close())
	}
	return err
}

func (r *receivedSet) file(names ...string) ([]byte, error) {
	return ReadFile(filepath.Join(append([]string{r.Dir}, names...)...), maxPaper)
}

// all reads each file of a directory, by name. Without the directory there are none.
func (r *receivedSet) all(dir string) (all [][]byte, _ error) {
	entries, err := os.ReadDir(filepath.Join(r.Dir, dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		raw, err := r.file(dir, e.Name())
		if err != nil {
			return nil, err
		}
		all = append(all, raw)
	}
	return all, nil
}

// papers are the manifest and what it binds. Whether they are true is for restore.Validate; here they only have to be readable.
func (r *receivedSet) papers(context.Context) error {
	for _, x := range []struct {
		name string
		to   *[]byte
	}{{SetAllowlist, &r.in.Allowlist}, {SetManifest, &r.in.Manifest}, {SetSeal, &r.in.Seal}, {SetCoordination, &r.in.Coordination}} {
		var err error
		if *x.to, err = r.file(x.name); err != nil {
			return err
		}
	}
	var err error
	if r.in.Inventory, err = r.all(SetInventory); err != nil {
		return err
	}
	if r.allow, err = admin.DecodeSnapshotAllowlist(r.in.Allowlist); err != nil {
		return fmt.Errorf("%s: %w", SetAllowlist, err)
	}
	m, err := snapshot.DecodeRecoverySet(r.in.Manifest)
	if err != nil {
		return fmt.Errorf("%s: %w", SetManifest, err)
	}
	for _, x := range []struct {
		text string
		to   *record.UUID
	}{{r.allow.Run, &r.in.Run}, {r.allow.Cluster, &r.in.Cluster}, {r.allow.Closure, &r.in.Closure}, {m.Set, &r.set}} {
		if *x.to, err = fsapi.ParseUUID(x.text); err != nil {
			return err
		}
	}
	return nil
}

// records takes those of the set: the CUT, the RELEASED record that the manifest names, and the holds that this one names.
func (r *receivedSet) records(context.Context) error {
	m, err := snapshot.DecodeRecoverySet(r.in.Manifest)
	if err != nil {
		return err
	}
	frames, err := r.all(SetRecords)
	if err != nil {
		return err
	}
	for _, s := range r.Statements {
		if s.Set != nil && s.Set.Set == r.set {
			frames = append(frames, s.Set.Records...)
		}
	}
	acks := map[record.NormalRef]snapshot.HoldAck{}
	for _, raw := range frames {
		x, err := record.DecodeNormal(raw)
		if err != nil {
			return fmt.Errorf("a record of the set: %w", err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return fmt.Errorf("a record of the set: %w", err)
		}
		switch p := x.Payload.(type) {
		case snapshot.Barrier:
			named, err := snapshot.ManifestBarrier(ref)
			switch {
			case err != nil:
				return err
			case p.Set != r.set:
			case p.Phase == snapshot.PhaseReleased && named == m.Barrier:
				r.in.Released, r.in.ReleasedRef = p, ref
			case p.Phase == snapshot.PhaseCut && r.in.CutRef != (record.NormalRef{}) && r.in.CutRef != ref:
				return fmt.Errorf("%w: two records say where the set was cut", fsapi.Stale)
			case p.Phase == snapshot.PhaseCut:
				r.in.Cut, r.in.CutRef = p, ref
			}
		case snapshot.HoldAck:
			if p.Set == r.set {
				acks[ref] = p
			}
		}
	}
	if r.in.CutRef == (record.NormalRef{}) || r.in.ReleasedRef == (record.NormalRef{}) {
		return fmt.Errorf("%w: no statement and no file has the cut of set %s and the release that its manifest names. A set that was not captured whole cannot be used", fsapi.NotFound, r.set)
	}
	for _, ref := range r.in.Released.Acks {
		if a, ok := acks[ref]; ok { // one that is missing is refused with the others
			r.in.Acks = append(r.in.Acks, a)
		}
	}
	return nil
}

// authority is the one that the cut names.
func (r *receivedSet) authority(context.Context) error {
	var raws [][]byte
	switch raw, err := r.file(SetAuthority); {
	case err == nil:
		raws = append(raws, raw)
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	for _, s := range r.Statements {
		raws = append(raws, s.Authorities...)
	}
	for _, raw := range raws {
		a, err := record.DecodeNormalAuthority(raw)
		if err != nil {
			return err
		}
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return err
		}
		if h == r.in.Cut.Authority {
			r.in.CheckpointInputs.Authority = a
			return nil
		}
	}
	return fmt.Errorf("%w: no statement and no file has authority %x, which made the set", fsapi.NotFound, r.in.Cut.Authority[:6])
}

func (r *receivedSet) components(ctx context.Context) error {
	raw, err := r.file(SetComponents)
	if err != nil {
		return err
	}
	var all []SetComponent
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&all); err != nil || d.More() {
		return errors.Join(fmt.Errorf("%w: %s is no list of components", fsapi.Invalid, SetComponents), err)
	}
	for _, c := range all {
		node, err := fsapi.ParseUUID(c.Node)
		if err != nil {
			return err
		}
		if !filepath.IsLocal(c.Target) || filepath.Clean(c.Target) == "." {
			return fmt.Errorf("%w: the component %s is in %q, and it has to be in a directory below that of the set", fsapi.Invalid, c.Dataset, c.Target)
		}
		target := filepath.Join(r.Dir, c.Target)
		if real, err := filepath.EvalSymlinks(target); err != nil || real != target {
			return errors.Join(fmt.Errorf("%w: %s has to be a directory and no link", fsapi.Invalid, target), err)
		}
		r.in.Components = append(r.in.Components, restore.Component{Node: node, Dataset: c.Dataset, Target: target, DatasetGUID: c.DatasetGUID, SnapshotGUID: c.SnapshotGUID, Publication: c.Publication})
		for _, e := range r.allow.Entries {
			if e.Node != c.Node || e.Dataset != c.Dataset || e.Role != "journal" && e.Role != "control" {
				continue
			}
			disk, err := vfs.NewOS(ctx, target)
			if err != nil {
				return err
			}
			if r.opened = append(r.opened, disk); e.Role == "control" {
				r.controls[node] = disk
			} else {
				r.in.Journals[node] = disk
			}
		}
	}
	return nil
}

// nodes: a statement was made under the lifetime lock of its directory, so no daemon ran there. A node without one has no state, and that is refused.
func (r *receivedSet) nodes(context.Context) error {
	var all []record.UUID
	if r.Content {
		for _, e := range r.allow.Entries {
			node, err := fsapi.ParseUUID(e.Node)
			if err != nil {
				return err
			}
			all = append(all, node)
		}
	}
	for _, s := range r.Statements {
		if s.Cluster != r.in.Cluster {
			return fmt.Errorf("%w: a statement of cluster %s", fsapi.Stale, s.Cluster)
		}
		all = append(all, s.Node)
	}
	for _, n := range ascending(all) {
		r.in.Nodes = append(r.in.Nodes, restore.Node{ID: n, Live: r.Live})
	}
	return nil
}
