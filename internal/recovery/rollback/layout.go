package rollback

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/setpack"
)

// SealInput is what "snapshot seal" makes a set of.
type SealInput struct {
	Packs       string // the folder with the archives, slips and papers of all hosts
	Set         record.UUID
	Key         ed25519.PrivateKey
	Destination string // what the inventory calls the place of the set
	Out         string // the new directory
	Tool        string // the version of this program
	Now         time.Time
	View        logicalview.Limits
	Journals    segment.OriginLimits
}

// SealSet lays a packed set out as CheckSet wants it, and seals it. Every archive has to be what its slip says, to the last byte, and the volume has to
// come back out of the set: only then the key signs. Until all of it is on the disk, the directory has another name.
func SealSet(ctx context.Context, in SealInput) (Checked, error) {
	var none Checked
	if len(in.Key) != ed25519.PrivateKeySize || in.Destination == "" {
		return none, fmt.Errorf("%w: a set needs a key and the name of its place", fsapi.Invalid)
	}
	part := in.Out + ".part"
	for _, name := range []string{in.Out, part} {
		if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			if err == nil {
				err = fs.ErrExist
			}
			return none, &fs.PathError{Op: "make a new directory", Path: name, Err: err}
		}
	}
	s := &sealing{SealInput: in, dir: part}
	if err := s.reads(); err != nil {
		return none, err
	}
	if err := os.Mkdir(part, 0o700); err != nil {
		return none, err
	}
	for _, step := range []func(context.Context) error{s.unpacks, s.writes} {
		if err := step(ctx); err != nil {
			return none, fmt.Errorf("%w (what there is of it is in %s, and is no set)", err, part)
		}
	}
	c, err := s.seals(ctx)
	if err != nil {
		return none, fmt.Errorf("%w (what there is of it is in %s, and is no set)", err, part)
	}
	for _, step := range []func() error{func() error { return syncDir(part) }, func() error { return os.Rename(part, in.Out) }, func() error { return syncDir(filepath.Dir(in.Out)) }} {
		if err := step(); err != nil {
			return none, err
		}
	}
	return c, nil
}

type sealing struct {
	SealInput
	dir        string
	papers     setpack.Papers
	allow      admin.SnapshotAllowlist
	slips      []setpack.Slip // in the order of the allowlist, as all below
	entries    []snapshot.StorageEntry
	components []SetComponent
	manifest   []byte
}

// reads takes the papers and all slips, before anything is written.
func (s *sealing) reads() error {
	raw, err := ReadFile(filepath.Join(s.Packs, setpack.PapersName(s.Set.String())), setpack.MaxPapers)
	if err != nil {
		return err
	}
	if s.papers, err = setpack.DecodePapers(raw); err != nil {
		return err
	}
	if s.papers.Set != s.Set.String() {
		return fmt.Errorf("%w: the papers are of set %s", fsapi.Stale, s.papers.Set)
	}
	if s.allow, err = admin.DecodeSnapshotAllowlist(s.papers.Allowlist); err != nil {
		return err
	}
	if err := s.exported(); err != nil {
		return err
	}
	for _, a := range s.allow.Entries {
		name := filepath.Join(s.Packs, setpack.SlipName(s.Set.String(), a.Node, a.Role))
		raw, err := ReadFile(name, maxPaper)
		if err != nil {
			return err
		}
		slip, e, err := setpack.DecodeSlip(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if e.Node != a.Node || e.Role != a.Role || e.Dataset != a.Dataset {
			return fmt.Errorf("%w: %s is of %s", fsapi.Stale, name, e.Dataset)
		}
		dataset, err := strconv.ParseUint(e.DatasetGUID, 10, 64)
		if err != nil {
			return err
		}
		guid, err := strconv.ParseUint(e.SnapshotGUID, 10, 64)
		if err != nil {
			return err
		}
		s.slips, s.entries = append(s.slips, slip), append(s.entries, e)
		s.components = append(s.components, SetComponent{Node: e.Node, Dataset: e.Dataset, Target: a.Node + "-" + a.Role, DatasetGUID: dataset, SnapshotGUID: guid})
	}
	return nil
}

// exported: the export of etcd is one of this cluster, and of the revision that the papers say.
func (s *sealing) exported() error {
	var e coord.Exported
	if err := json.Unmarshal(s.papers.Coordination, &e); err != nil {
		return fmt.Errorf("the export of etcd: %w", err)
	}
	if e.Schema != coord.ExportFormat || s.papers.Format != e.Schema || e.Cluster != s.allow.Cluster || e.Revision != s.papers.Revision || len(e.Keys) == 0 {
		return fmt.Errorf("%w: the export of etcd is a %s of cluster %s at revision %d, with %d keys", fsapi.Stale, e.Schema, e.Cluster, e.Revision, len(e.Keys))
	}
	return nil
}

func (s *sealing) unpacks(ctx context.Context) error {
	for i, c := range s.components {
		name := filepath.Join(s.Packs, setpack.ArchiveName(s.Set.String(), s.entries[i].Node, s.entries[i].Role))
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		sum, err := setpack.UnpackTree(ctx, f, filepath.Join(s.dir, c.Target))
		if err = errors.Join(err, f.Close()); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if sum.SHA256 != s.slips[i].SHA256 || sum.Length != s.slips[i].Length {
			return fmt.Errorf("%w: %s has %d bytes of SHA-256 %s, and its host packed %d of %s", fsapi.Stale, name, sum.Length, sum.SHA256, s.slips[i].Length, s.slips[i].SHA256)
		}
	}
	return nil
}

// writes everything but the seal.
func (s *sealing) writes(ctx context.Context) error {
	records := filepath.Join(s.dir, SetRecords)
	inventory := filepath.Join(s.dir, SetInventory)
	if err := errors.Join(os.Mkdir(records, 0o700), os.Mkdir(inventory, 0o700)); err != nil {
		return err
	}
	for i, raw := range s.papers.Records {
		if err := WriteNew(ctx, filepath.Join(records, fmt.Sprintf("%06d", i)), raw); err != nil {
			return err
		}
	}
	chain, err := s.inventory()
	if err != nil {
		return err
	}
	for i, raw := range chain {
		if err := WriteNew(ctx, filepath.Join(inventory, fmt.Sprintf("%06d.json", i)), raw); err != nil {
			return err
		}
	}
	components, err := json.Marshal(s.components)
	if err != nil {
		return err
	}
	if s.manifest, err = s.set(); err != nil {
		return err
	}
	for name, raw := range map[string][]byte{SetComponents: components, SetAllowlist: s.papers.Allowlist, SetManifest: s.manifest, SetCoordination: s.papers.Coordination, SetAuthority: s.papers.Authority} {
		if err := WriteNew(ctx, filepath.Join(s.dir, name), raw); err != nil {
			return err
		}
	}
	return nil
}

// inventory says of each component that it arrived whole. Its stream is the archive that unpacks compared.
func (s *sealing) inventory() (chain [][]byte, _ error) {
	add := func(component, sum string, length int64) error {
		var before *string
		if len(chain) > 0 {
			h := hexSum(chain[len(chain)-1])
			before = &h
		}
		raw, err := snapshot.EncodeInventoryRecord(snapshot.InventoryRecord{Schema: snapshot.InventorySchema, Sequence: strconv.Itoa(len(chain) + 1), PreviousSHA256: before, Set: s.Set.String(),
			Component: component, State: "RECEIVED_VERIFIED", Destination: s.Destination, StreamSHA256: sum, Length: strconv.FormatInt(length, 10), Time: s.Now.UTC().Format(time.RFC3339)})
		chain = append(chain, raw)
		return err
	}
	of := hexSum(s.papers.Coordination)
	if err := add(of, of, int64(len(s.papers.Coordination))); err != nil {
		return nil, err
	}
	for i, e := range s.entries {
		d, err := snapshot.StorageEntryDigest(e)
		if err != nil {
			return nil, err
		}
		if err := add(hex.EncodeToString(d[:]), s.slips[i].SHA256, s.slips[i].Length); err != nil {
			return nil, err
		}
	}
	return chain, nil
}

// set is the manifest. What it says of the cut it takes from the records, which CheckSet compares with everything else.
func (s *sealing) set() ([]byte, error) {
	m := snapshot.RecoverySet{Schema: snapshot.RecoverySetSchema, Set: s.Set.String(), AllowlistSHA256: hexSum(s.papers.Allowlist), PlanSHA256: s.allow.PlanSHA256, Storage: s.entries, Sections: map[string]json.RawMessage{},
		Coordination: snapshot.Coordination{Revision: strconv.FormatInt(s.papers.Revision, 10), Format: s.papers.Format, SHA256: hexSum(s.papers.Coordination), Length: strconv.Itoa(len(s.papers.Coordination))}}
	for _, raw := range s.papers.Records {
		x, err := record.DecodeNormal(raw)
		if err != nil {
			return nil, err
		}
		p, ok := x.Payload.(snapshot.Barrier)
		switch {
		case !ok:
		case p.Phase == snapshot.PhaseCut && p.Checkpoint != nil:
			m.CheckpointSHA256 = hex.EncodeToString(p.Checkpoint[:])
			if m.Cuts, err = snapshot.ManifestCuts(p.Cuts); err != nil {
				return nil, err
			}
		case p.Phase == snapshot.PhaseReleased:
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, err
			}
			if m.Barrier, err = snapshot.ManifestBarrier(ref); err != nil {
				return nil, err
			}
		}
	}
	for _, name := range snapshot.ManifestSections { // of 01-policy.md; nothing fills them yet, and the manifest says so
		m.Sections[name] = json.RawMessage(`{"covered":false}`)
	}
	provenance, err := json.Marshal(map[string]any{"covered": false, "sealed": s.Now.UTC().Format(time.RFC3339), "tool": s.Tool})
	if err != nil {
		return nil, err
	}
	m.Sections["provenance"] = provenance
	return snapshot.EncodeRecoverySet(m)
}

// seals has the set checked as before a rollback, under a key that is thrown away, and then signs it.
func (s *sealing) seals(ctx context.Context) (Checked, error) {
	public, trial, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Checked{}, err
	}
	name := filepath.Join(s.dir, SetSeal)
	if err := s.sign(ctx, name, trial); err != nil {
		return Checked{}, err
	}
	in := SetInput{Dir: s.dir, Signer: public, Content: true, View: s.View, Journals: s.Journals}
	_, _, err = CheckSet(ctx, in)
	if err = errors.Join(err, os.Remove(name), syncDir(s.dir)); err != nil {
		return Checked{}, err
	}
	if err := s.sign(ctx, name, s.Key); err != nil {
		return Checked{}, err
	}
	in.Signer = s.Key.Public().(ed25519.PublicKey)
	_, c, err := CheckSet(ctx, in) // again, as whoever takes it will
	if err != nil {
		return Checked{}, errors.Join(err, os.Remove(name), syncDir(s.dir))
	}
	return c, nil
}

func (s *sealing) sign(ctx context.Context, name string, key ed25519.PrivateKey) error {
	d := sha256.Sum256(s.manifest)
	raw, err := snapshot.EncodeSeal(snapshot.Seal{Schema: snapshot.SealSchema, SetSHA256: hex.EncodeToString(d[:]), Signer: snapshot.SignerFingerprint(key.Public().(ed25519.PublicKey)), Algorithm: "ed25519",
		Signature: hex.EncodeToString(ed25519.Sign(key, d[:]))})
	if err != nil {
		return err
	}
	return WriteNew(ctx, name, raw)
}

// KeptWhole reads every byte of the components of a set that SealSet made, and compares each with its archive as the inventory has it. CheckSet reads only
// what a rollback needs, so it does not see that the rest is damaged. The inventory is not signed: this finds damage, not a person. Call it behind CheckSet.
func KeptWhole(ctx context.Context, dir string) error {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	r := &receivedSet{SetInput: SetInput{Dir: dir}}
	var components []SetComponent
	raw, err := r.file(SetComponents)
	if err == nil {
		err = json.Unmarshal(raw, &components)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", SetComponents, err)
	}
	if raw, err = r.file(SetManifest); err != nil {
		return err
	}
	m, err := snapshot.DecodeRecoverySet(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", SetManifest, err)
	}
	chain, err := r.all(SetInventory)
	if err != nil {
		return err
	}
	arrived := map[string]snapshot.InventoryRecord{}
	for _, raw := range chain {
		var x snapshot.InventoryRecord // CheckSet looked at the chain
		if err := json.Unmarshal(raw, &x); err != nil {
			return fmt.Errorf("%s: %w", SetInventory, err)
		}
		arrived[x.Component] = x
	}
	known := []string{SetComponents, SetAllowlist, SetManifest, SetSeal, SetInventory, SetCoordination, SetRecords, SetAuthority}
	for _, e := range m.Storage {
		i := slices.IndexFunc(components, func(c SetComponent) bool { return c.Node == e.Node && c.Dataset == e.Dataset })
		if i < 0 || !filepath.IsLocal(components[i].Target) {
			return fmt.Errorf("%w: %s has no place for %s of node %s", fsapi.NotFound, SetComponents, e.Dataset, e.Node)
		}
		known = append(known, components[i].Target)
		d, err := snapshot.StorageEntryDigest(e)
		if err != nil {
			return err
		}
		sum, err := setpack.PackTree(ctx, filepath.Join(dir, components[i].Target), io.Discard)
		if err != nil {
			return err
		}
		if x := arrived[hex.EncodeToString(d[:])]; x.State != "RECEIVED_VERIFIED" || sum.SHA256 != x.StreamSHA256 || strconv.FormatInt(sum.Length, 10) != x.Length {
			return fmt.Errorf("%w: %s in %s is not what arrived: something in it is damaged, missing or new", fsapi.Stale, components[i].Target, dir)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !slices.Contains(known, e.Name()) {
			return fmt.Errorf("%w: %s is no part of the set in %s", fsapi.Exists, e.Name(), dir)
		}
	}
	return nil
}

func hexSum(raw []byte) string {
	d := sha256.Sum256(raw)
	return hex.EncodeToString(d[:])
}

func syncDir(name string) error {
	d, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
