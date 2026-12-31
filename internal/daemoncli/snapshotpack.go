package daemoncli

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal"
	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/book"
	"git.buetow.org/homelabfs/internal/snapshot/setpack"
	"git.buetow.org/homelabfs/internal/snapshot/zfshold"
	"git.buetow.org/homelabfs/internal/vfs"
)

// From a held set to the directory that rollback-check takes (task or3, R8; docs/spec/Backup-policy/06-pack-and-seal.md): "snapshot pack" on each host
// reads the held snapshots, "snapshot seal" on the host that keeps the set lays them out, checks and signs, and "snapshot key" makes the key for it.
// None of them changes a dataset, a daemon or etcd.

const signerSchema = "homelabfs.snapshot-signer/1"

// signerFile is the private key of whoever seals sets. It belongs to the operator and not to a node.
type signerFile struct {
	Schema string `json:"schema"`
	Seed   []byte `json:"seed"`
}

func runSnapshotKey(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("snapshot key", flag.ContinueOnError)
	f.SetOutput(stderr)
	out := f.String("out", "", "new private file for the key")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *out == "" || f.NArg() != 0 {
		return errors.New("snapshot key requires --out FILE")
	}
	if err := newRollbackFile(*out); err != nil {
		return fmt.Errorf("snapshot key: %w", err)
	}
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(signerFile{Schema: signerSchema, Seed: key.Seed()})
	if err != nil {
		return err
	}
	if err := rollback.WriteNew(ctx, *out, raw); err != nil {
		return fmt.Errorf("snapshot key: %w", err)
	}
	return json.NewEncoder(output).Encode(map[string]any{"signer": hex.EncodeToString(public)})
}

func readSigner(name string) (ed25519.PrivateKey, error) {
	raw, err := readPrivateFile(name)
	if err != nil {
		return nil, err
	}
	var s signerFile
	if err := json.Unmarshal(raw, &s); err != nil || s.Schema != signerSchema || len(s.Seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is no key of \"snapshot key\"", name) // without what it says
	}
	return ed25519.NewKeyFromSeed(s.Seed), nil
}

func runSnapshotSeal(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("snapshot seal", flag.ContinueOnError)
	f.SetOutput(stderr)
	set := f.String("set", "", "recovery set UUID")
	packs := f.String("packs", "", "folder with what \"snapshot pack\" wrote on all hosts")
	key := f.String("key", "", "private file of \"snapshot key\"")
	destination := f.String("destination", "", "name of the place where the set is kept, for its inventory")
	out := f.String("out", "", "new directory for the set")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *set == "" || *packs == "" || *key == "" || *destination == "" || *out == "" || f.NArg() != 0 {
		return errors.New("snapshot seal requires --set UUID --packs DIR --key FILE --destination NAME --out DIR")
	}
	id, err := fsapi.ParseUUID(*set)
	if err != nil {
		return fmt.Errorf("snapshot seal: --set: %w", err)
	}
	if err := newRollbackFile(*out); err != nil {
		return fmt.Errorf("snapshot seal: %w", err)
	}
	signer, err := readSigner(*key)
	if err != nil {
		return fmt.Errorf("snapshot seal: %w", err)
	}
	limits := largeViewLimits // as rollback-check
	limits.Ledger = ledgerLimit
	c, err := rollback.SealSet(ctx, rollback.SealInput{Packs: *packs, Set: id, Key: signer, Destination: *destination, Out: *out, Tool: internal.Version, Now: time.Now(), View: limits, Journals: segment.OriginLimits{}})
	if err != nil {
		return fmt.Errorf("snapshot seal: %w", err)
	}
	return json.NewEncoder(output).Encode(map[string]any{"set": c.Set.String(), "set_dir": *out, "set_sha256": hexHash(c.SetDigest), "checkpoint": hexHash(c.Checkpoint), "last_slot": c.Cut.Selected.Slot.Serial,
		"view": hexHash(c.View), "signer": hex.EncodeToString(signer.Public().(ed25519.PublicKey))})
}

// packed is one line of the output of "snapshot pack".
type packed struct {
	Role    string `json:"role,omitempty"`
	Dataset string `json:"dataset,omitempty"`
	File    string `json:"file"`
	SHA256  string `json:"sha256,omitempty"`
	Length  int64  `json:"length,omitempty"`
}

func runSnapshotPack(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("snapshot pack", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", "", "configuration of the daemon on this host")
	set := f.String("set", "", "recovery set UUID")
	allowlist := f.String("allowlist", "", "file holding the canonical homelabfs.snapshot-allowlist/1 of the barrier")
	entries := f.String("entries", "", "directory that \"snapshot hold\" had as --out")
	papers := f.Bool("papers", false, "write what only A and B of the authority that made the set have, too; on one of the two")
	out := f.String("out", "", "private directory for the archives, on no dataset of the set")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || *set == "" || *allowlist == "" || *entries == "" || *out == "" || f.NArg() != 0 {
		return errors.New("snapshot pack requires --config FILE --set UUID --allowlist FILE --entries DIR --out DIR, and --papers on A or B")
	}
	c, err := loadStatusConfig(ctx, *config)
	if err != nil {
		return err
	}
	p := packer{c: c, set: *set, entries: *entries, out: *out, output: json.NewEncoder(output)}
	if err := p.pack(ctx, *allowlist, *papers); err != nil {
		return fmt.Errorf("snapshot pack: %w", err)
	}
	return nil
}

type packer struct {
	c                 Config
	set, entries, out string
	allow             admin.SnapshotAllowlist
	output            *json.Encoder
}

func (p packer) pack(ctx context.Context, allowlist string, papers bool) error {
	if p.c.AllOriginSnapshotHolder == "" {
		return errors.New("it needs all_origin_snapshot_holder, which is off by default")
	}
	id, err := fsapi.ParseUUID(p.set)
	if err != nil {
		return fmt.Errorf("--set: %w", err)
	}
	raw, err := readDocument(allowlist)
	if err != nil {
		return err
	}
	if p.allow, err = admin.DecodeSnapshotAllowlist(raw); err != nil {
		return err
	}
	if err := privateDir(p.out); err != nil {
		return err
	}
	if err := (snapshotFlags{out: p.out}).checkOut(zfshold.Request{Node: p.c.NodeID, Allowlist: p.allow}); err != nil {
		return err
	}
	if papers { // first, as an archive can take long and these can be refused
		if err := p.papers(ctx, id, raw); err != nil {
			return err
		}
	}
	n := 0
	for _, a := range p.allow.Entries {
		if a.Node != p.c.NodeID {
			continue
		}
		n++
		if err := p.archive(ctx, a); err != nil {
			return fmt.Errorf("%s: %w", a.Dataset, err)
		}
	}
	if n == 0 {
		return fmt.Errorf("the allowlist has no dataset of node %s", p.c.NodeID)
	}
	return nil
}

func (p packer) archive(ctx context.Context, a admin.SnapshotAllowlistEntry) error {
	raw, err := zfshold.Dir(p.entries).Load(zfshold.Key{Set: p.set, Node: a.Node, Role: a.Role})
	if err != nil {
		return err
	}
	if raw == nil {
		return fmt.Errorf("%s has no entry of it: \"snapshot hold\" ran elsewhere, or not to its end", p.entries)
	}
	e, err := snapshot.DecodeStorageEntry(raw)
	if err != nil {
		return err
	}
	if e.Node != a.Node || e.Role != a.Role || e.Dataset != a.Dataset || e.DatasetGUID != a.DatasetGUID {
		return fmt.Errorf("the entry is of %s, and not of this dataset", e.Dataset)
	}
	live := map[string]string{"control": p.c.ControlDir, "journal": filepath.Join(p.c.ControlDir, "normal-journal"), "data": p.c.VolumeDir}[a.Role]
	kept, err := holdHost.Kept(ctx, e, live)
	if err != nil {
		return err
	}
	again := func() error {
		now, err := holdHost.Kept(ctx, e, live)
		if err == nil && now != kept {
			err = fmt.Errorf("the snapshot was at %s and is now at %s", kept, now)
		}
		return err
	}
	slip, err := setpack.WriteArchive(ctx, p.out, kept, e, p.set, a.Role, again, rollback.WriteNew)
	if err != nil {
		return err
	}
	return p.output.Encode(packed{Role: a.Role, Dataset: a.Dataset, File: filepath.Join(p.out, setpack.ArchiveName(p.set, a.Node, a.Role)), SHA256: slip.SHA256, Length: slip.Length})
}

// papers are the records of the set, the authority that made it, and what etcd says now.
func (p packer) papers(ctx context.Context, id record.UUID, allowlist []byte) error {
	name := filepath.Join(p.out, setpack.PapersName(p.set))
	if err := newRollbackFile(name); err != nil {
		return err
	}
	frames, err := p.records(ctx)
	if err != nil {
		return err
	}
	out := setpack.Papers{Schema: setpack.PapersSchema, Set: p.set, Allowlist: allowlist}
	var cut snapshot.Barrier
	if out.Records, cut, err = setpack.RecordsOf(frames, id); err != nil {
		return err
	}
	if record.Hash(sha256.Sum256(allowlist)) != cut.Allowlist {
		return fmt.Errorf("set %s was made with another allowlist, of SHA-256 %x", p.set, cut.Allowlist)
	}
	a, err := authorityOf(p.c.AllOriginAuthority, cut.Authority)
	if err != nil {
		return err
	}
	if out.Authority, err = record.EncodeNormalAuthority(a); err != nil {
		return err
	}
	if len(p.c.AllOriginEtcdEndpoints) == 0 {
		return errors.New("the configuration names no etcd (all_origin_etcd_endpoints)")
	}
	e, err := coord.Export(ctx, etcdConfig(p.c, a.Cluster, defaultServeOptions.etcdTimeout))
	if err != nil {
		return err
	}
	if out.Coordination, err = e.Encode(); err != nil {
		return err
	}
	out.Format, out.Revision = coord.ExportFormat, e.Revision
	raw, err := out.Encode()
	if err != nil {
		return err
	}
	if len(raw) > setpack.MaxPapers {
		return fmt.Errorf("the papers have %d bytes, and at most %d can be read", len(raw), setpack.MaxPapers)
	}
	if err := rollback.WriteNew(ctx, name, raw); err != nil {
		return err
	}
	return p.output.Encode(packed{File: name})
}

// authorityOf is the installed authority or, behind a takeover, the successor that lies beside it.
func authorityOf(installed string, hash record.Hash) (record.NormalAuthority, error) {
	var none record.NormalAuthority
	for _, name := range []string{installed, normalnode.SuccessorName(installed, hash)} {
		a, err := readAuthority(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return none, err
		}
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return none, err
		}
		if h == hash {
			return a, nil
		}
	}
	return none, fmt.Errorf("authority %x made the set, and this node has no file of it (%s)", hash[:6], installed)
}

// records reads a copy of the book, as the daemon has its own open. The daemon only adds to it, so a copy can miss the end and nothing else.
func (p packer) records(ctx context.Context) (frames [][]byte, retErr error) {
	raw, err := rollback.ReadFile(filepath.Join(p.c.ControlDir, snapshotBookName), setpack.MaxPapers)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(p.out, p.set+".book")
	if err := os.RemoveAll(dir); err != nil { // of a run that died
		return nil, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(dir)) }()
	if err := os.WriteFile(filepath.Join(dir, snapshotBookName), raw, 0o600); err != nil {
		return nil, err
	}
	node, err := fsapi.ParseUUID(p.c.NodeID)
	if err != nil {
		return nil, err
	}
	volume, err := fsapi.ParseUUID(p.c.VolumeID)
	if err != nil {
		return nil, err
	}
	cluster, err := fsapi.ParseUUID(p.allow.Cluster)
	if err != nil {
		return nil, err
	}
	disk, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, disk.Close()) }()
	b, err := book.Open(ctx, disk, snapshotBookName, record.Launch{Node: node, Incarnation: volume}, cluster, volume)
	if err != nil {
		return nil, err
	}
	frames, err = b.Frames(ctx)
	return frames, errors.Join(err, b.Close())
}
