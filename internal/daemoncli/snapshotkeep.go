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
	"slices"
	"strconv"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal"
	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/snapshot/bundle"
	"git.buetow.org/homelabfs/internal/snapshot/writeout"
)

// What a person does with a set that is kept (task nv3; docs/spec/Backup-policy/07-recovery-bundle.md): "snapshot files" writes its files into a
// directory, "snapshot bundle" and "bundle-check" keep what is needed beside it, and "snapshot release-request" writes the request that lets the
// daemon forget it. None of them asks a daemon or etcd, or changes the set.

// keptSet reads what a restore needs of a set, as rollback-check --content does: the volume comes back out of it.
func keptSet(ctx context.Context, dir string, signer ed25519.PublicKey) (*nextview.View, rollback.Checked, error) {
	limits := largeViewLimits // as rollback-check
	limits.Ledger = ledgerLimit
	return rollback.CheckSet(ctx, rollback.SetInput{Dir: dir, Signer: signer, Content: true, View: limits, Journals: segment.OriginLimits{}})
}

// wholeSet is keptSet for a copy that somebody relies on: nothing of it is damaged, also where no restore needs it.
func wholeSet(ctx context.Context, dir string, signer ed25519.PublicKey) (*nextview.View, rollback.Checked, error) {
	v, c, err := keptSet(ctx, dir, signer)
	if err == nil {
		err = rollback.KeptWhole(ctx, dir)
	}
	if err != nil {
		return nil, rollback.Checked{}, err
	}
	return v, c, nil
}

// apartFrom: a new name in the directory of a set or a bundle would spoil it. dirs are those that the caller names; another one shows by its seal.
func apartFrom(out string, dirs ...string) error {
	parent, err := filepath.EvalSymlinks(filepath.Dir(out))
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		in, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(in, parent); err == nil && filepath.IsLocal(rel) {
			return fmt.Errorf("%s would be a part of %s", out, dir)
		}
	}
	for dir := parent; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, bundle.SealName)); err == nil {
			return fmt.Errorf("%s would be a part of %s, which has a seal", out, dir)
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

// The files of a directory of "snapshot files".
const (
	keptFiles   = "files"
	keptListing = "files.jsonl"
	keptAbout   = "about.json"

	aboutSchema = "homelabfs.set-files/1"
)

// aboutFiles says what the files are, for whoever finds the directory later.
type aboutFiles struct {
	Schema        string           `json:"schema"`
	Note          string           `json:"note"`
	Set           string           `json:"set"`
	SetSHA256     string           `json:"set_sha256"`
	Checkpoint    string           `json:"checkpoint"`
	Cluster       string           `json:"cluster"`
	Volume        string           `json:"volume"`
	Generation    string           `json:"generation"`
	LastSlot      uint64           `json:"last_slot"`
	ListingSHA256 string           `json:"listing_sha256"`
	Wrote         writeout.Summary `json:"wrote"`
}

func runSnapshotFiles(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("snapshot files", flag.ContinueOnError)
	f.SetOutput(stderr)
	dir := f.String("set-dir", "", "directory of \"snapshot seal\"")
	signerHex := f.String("signer", "", "Ed25519 public key that has to have sealed the set, 64 lowercase hex digits")
	owners := f.Bool("owners", false, "set the owners and the special bits too; only for root")
	out := f.String("out", "", "new directory for the files")
	if err := f.Parse(args); err != nil {
		return err
	}
	signer := snapshotSigner(*signerHex)
	if *dir == "" || signer == nil || *out == "" || f.NArg() != 0 {
		return errors.New("snapshot files requires --set-dir DIR --signer KEY --out DIR, and as root it can take --owners")
	}
	about, err := writeFiles(ctx, *dir, signer, *owners, *out)
	if err != nil {
		return fmt.Errorf("snapshot files: %w", err)
	}
	if err := json.NewEncoder(output).Encode(about); err != nil {
		return err
	}
	if n := about.Wrote.Differs; n > 0 {
		return fmt.Errorf("snapshot files: everything is in %s, but %d names could not be made as the volume has them: see \"differs\" in %s there", *out, n, keptListing)
	}
	return nil
}

func writeFiles(ctx context.Context, dir string, signer ed25519.PublicKey, owners bool, out string) (about aboutFiles, _ error) {
	if owners && os.Geteuid() != 0 {
		return about, errors.New("--owners needs root")
	}
	part := out + ".part"
	if err := errors.Join(newRollbackFile(out), newRollbackFile(part)); err != nil {
		return about, err
	}
	if err := apartFrom(out, dir); err != nil {
		return about, err
	}
	v, c, err := keptSet(ctx, dir, signer)
	if err != nil {
		return about, err
	}
	if err := os.Mkdir(part, 0o700); err != nil {
		return about, err
	}
	failed := func(err error) (aboutFiles, error) {
		return about, fmt.Errorf("%w (what there is of it is in %s, and is not whole)", err, part)
	}
	listing, wrote, err := writeout.Write(ctx, v.Inherited().Files, filepath.Join(part, keptFiles), owners)
	if err != nil {
		if len(listing) > 0 {
			err = errors.Join(err, rollback.WriteNew(ctx, filepath.Join(part, keptListing), listing))
		}
		return failed(err)
	}
	of, sum := v.Old().Volumes[0], sha256.Sum256(listing)
	about = aboutFiles{Schema: aboutSchema, Note: "a copy of the files of a snapshot set; no replica, and no daemon may start on it", Set: c.Set.String(), SetSHA256: hexHash(c.SetDigest), Checkpoint: hexHash(c.Checkpoint),
		Cluster: c.Cluster.String(), Volume: of.Volume.String(), Generation: of.Generation.String(), LastSlot: c.Cut.Selected.Slot.Serial, ListingSHA256: hex.EncodeToString(sum[:]), Wrote: wrote}
	raw, err := json.Marshal(about)
	if err != nil {
		return failed(err)
	}
	for _, step := range []func() error{
		func() error { return rollback.WriteNew(ctx, filepath.Join(part, keptListing), listing) },
		func() error { return rollback.WriteNew(ctx, filepath.Join(part, keptAbout), append(raw, '\n')) },
		func() error { return syncDirectory(part) },
		func() error { return os.Rename(part, out) },
	} {
		if err := step(); err != nil {
			return failed(err)
		}
	}
	if err := syncDirectory(filepath.Dir(out)); err != nil {
		return about, fmt.Errorf("%w (%s is whole, but it is not known that a power cut leaves it there)", err, out)
	}
	return about, nil
}

// named is a flag ROLE=VALUE that can be repeated.
func named(put func(role, value string) error) func(string) error {
	return func(s string) error {
		role, value, ok := strings.Cut(s, "=")
		if !ok || role == "" || value == "" {
			return errors.New("it is ROLE=VALUE")
		}
		return put(role, value)
	}
}

func bundleRoles() string {
	var b strings.Builder
	for _, r := range bundle.Roles {
		must := ""
		if r.Always {
			must = " (always)"
		}
		fmt.Fprintf(&b, "\n  %-9s %s%s", r.Name, r.What, must)
	}
	return b.String()
}

func runSnapshotBundle(ctx context.Context, args []string, output, stderr io.Writer) error {
	in := bundle.Input{Files: map[string][]string{}, Absent: map[string]string{}, Tool: internal.Version, Now: time.Now()}
	var sets []string
	f := flag.NewFlagSet("snapshot bundle", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Func("file", "ROLE=PATH, once for each file. The roles:"+bundleRoles(), named(func(role, name string) error {
		in.Files[role] = append(in.Files[role], name)
		return nil
	}))
	f.Func("without", "ROLE=REASON for a role that has no file", named(func(role, reason string) error {
		if in.Absent[role] != "" {
			return fmt.Errorf("role %s has a reason already", role)
		}
		in.Absent[role] = reason
		return nil
	}))
	f.Func("set-dir", "directory of \"snapshot seal\", once for each set that the bundle belongs to", listFlag(&sets, "set-dir"))
	key := f.String("key", "", "private file of \"snapshot key\", that of the sets")
	f.StringVar(&in.Out, "out", "", "new directory for the bundle")
	if err := f.Parse(args); err != nil {
		return err
	}
	if len(sets) == 0 || len(in.Files) == 0 || *key == "" || in.Out == "" || f.NArg() != 0 {
		return errors.New("snapshot bundle requires --set-dir DIR and --file ROLE=PATH, each once or more, --key FILE and --out DIR, and --without ROLE=REASON for each role that has no file")
	}
	says, err := makeBundle(ctx, in, sets, *key)
	if err != nil {
		return fmt.Errorf("snapshot bundle: %w", err)
	}
	return json.NewEncoder(output).Encode(says)
}

func makeBundle(ctx context.Context, in bundle.Input, sets []string, key string) (says map[string]any, err error) {
	if err := newRollbackFile(in.Out); err != nil {
		return nil, err
	}
	if err := apartFrom(in.Out, sets...); err != nil {
		return nil, err
	}
	if in.Key, err = readSigner(key); err != nil {
		return nil, err
	}
	public := in.Key.Public().(ed25519.PublicKey)
	for _, dir := range sets {
		s, err := setOfBundle(ctx, dir, public)
		if err != nil {
			return nil, err
		}
		in.Sets = append(in.Sets, s)
	}
	m, digest, err := bundle.Make(ctx, in)
	if err != nil {
		return nil, err
	}
	return bundleSays(m, digest, in.Out, public), nil
}

func bundleSays(m bundle.Manifest, digest, dir string, signer ed25519.PublicKey) map[string]any {
	n := int64(0)
	for _, f := range m.Files {
		n += f.Length
	}
	return map[string]any{"bundle": dir, "sums_sha256": digest, "signer": hex.EncodeToString(signer), "files": len(m.Files), "bytes": n, "absent": m.Absent, "sets": m.Sets, "made": m.Made, "tool": m.Tool}
}

func setOfBundle(ctx context.Context, dir string, signer ed25519.PublicKey) (s bundle.Set, _ error) {
	v, c, err := wholeSet(ctx, dir, signer)
	if err != nil {
		return s, err
	}
	a := v.Old()
	s = bundle.Set{Set: c.Set.String(), SHA256: hexHash(c.SetDigest), Cluster: c.Cluster.String(), Volume: a.Volumes[0].Volume.String(), Generation: a.Volumes[0].Generation.String()}
	for _, n := range a.Volumes[0].Replicas {
		s.Nodes = append(s.Nodes, n.String())
	}
	return s, nil
}

func runSnapshotBundleCheck(ctx context.Context, args []string, output, stderr io.Writer) error {
	var sets []string
	f := flag.NewFlagSet("snapshot bundle-check", flag.ContinueOnError)
	f.SetOutput(stderr)
	dir := f.String("bundle", "", "directory of \"snapshot bundle\"")
	signerHex := f.String("signer", "", "Ed25519 public key that has to have signed the bundle, 64 lowercase hex digits; from your own records and not from the bundle")
	f.Func("set-dir", "directory of a set that has to belong to the bundle, and is read whole; can be repeated", listFlag(&sets, "set-dir"))
	if err := f.Parse(args); err != nil {
		return err
	}
	signer := snapshotSigner(*signerHex)
	if *dir == "" || signer == nil || f.NArg() != 0 {
		return errors.New("snapshot bundle-check requires --bundle DIR --signer KEY, and can take --set-dir DIR")
	}
	says, err := checkBundle(ctx, *dir, signer, sets)
	if err != nil {
		return fmt.Errorf("snapshot bundle-check: %w", err)
	}
	return json.NewEncoder(output).Encode(says)
}

func checkBundle(ctx context.Context, dir string, signer ed25519.PublicKey, sets []string) (map[string]any, error) {
	m, digest, err := bundle.Check(ctx, dir, signer)
	if err != nil {
		return nil, err
	}
	seen := []string{}
	for _, name := range sets {
		s, err := setOfBundle(ctx, name, signer)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(m.Sets, func(of bundle.Set) bool { return of.Set == s.Set && of.SHA256 == s.SHA256 }) {
			return nil, fmt.Errorf("%w: the bundle does not belong to set %s in %s", fsapi.Stale, s.Set, name)
		}
		seen = append(seen, s.Set)
	}
	says := bundleSays(m, digest, dir, signer)
	says["sets_read"] = seen
	return says, nil
}

type releaseArgs struct {
	mode, closure, set, authority, outcome, dir, signer, out string
	lost                                                     bool
}

func runSnapshotReleaseRequest(ctx context.Context, args []string, output, stderr io.Writer) error {
	var a releaseArgs
	f := flag.NewFlagSet("snapshot release-request", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&a.mode, "mode", "", "DISCARD: the daemon forgets the set, and room is there for the next one. REPLACE: it goes on keeping its journals for the set, and nothing undoes that today")
	f.StringVar(&a.closure, "closure", "", "closure UUID")
	f.StringVar(&a.set, "set", "", "recovery set UUID")
	f.StringVar(&a.authority, "expected-authority-sha256", "", "hash of the authority that is installed now")
	f.StringVar(&a.dir, "set-dir", "", "directory of \"snapshot seal\" with this set. It is read whole before the request is written")
	f.StringVar(&a.signer, "signer", "", "Ed25519 public key that has to have sealed it, 64 lowercase hex digits")
	f.BoolVar(&a.lost, "no-copy", false, "with DISCARD in place of --set-dir: nobody keeps this captured set")
	f.StringVar(&a.outcome, "outcome", "CAPTURED", "with DISCARD: how the set ended, CAPTURED or INCOMPLETE. An INCOMPLETE one has no copy")
	f.StringVar(&a.out, "out", "", "new private file for the request, for \"homelabfs recovery --request\"")
	if err := f.Parse(args); err != nil {
		return err
	}
	if a.mode == "" || a.closure == "" || a.set == "" || a.authority == "" || a.out == "" || f.NArg() != 0 {
		return errors.New("snapshot release-request requires --mode DISCARD or REPLACE, --closure UUID --set UUID --expected-authority-sha256 HASH --out FILE, and --set-dir DIR --signer KEY for the copy that is kept")
	}
	says, err := a.writes(ctx)
	if err != nil {
		return fmt.Errorf("snapshot release-request: %w", err)
	}
	return json.NewEncoder(output).Encode(says)
}

func (a releaseArgs) writes(ctx context.Context) (map[string]any, error) {
	if err := newRollbackFile(a.out); err != nil {
		return nil, err
	}
	call := admin.BackupReleaseCall{Version: 1, Operation: admin.OpBackupRelease}
	req := admin.BackupReleaseRequest{Schema: admin.BackupReleaseRequestSchema, Closure: a.closure, Set: a.set, Mode: a.mode, ExpectedAuthoritySHA256: a.authority}
	hasCopy := a.dir != "" || a.signer != ""
	switch {
	case a.mode == admin.BackupReplace && (a.lost || !hasCopy):
		return nil, errors.New("a REPLACE needs the copy: --set-dir DIR --signer KEY")
	case a.mode == admin.BackupReplace:
	case a.mode != admin.BackupDiscard:
		return nil, fmt.Errorf("the mode is DISCARD or REPLACE, and not %q: a daemon refuses every RETIRE today", a.mode)
	case a.outcome != "CAPTURED" && hasCopy:
		return nil, errors.New("only a CAPTURED set has a copy")
	case a.outcome == "CAPTURED" && hasCopy == a.lost:
		return nil, errors.New("a DISCARD of a CAPTURED set needs its copy, --set-dir DIR --signer KEY, or the word that there is none, --no-copy")
	}
	if a.mode == admin.BackupDiscard {
		req.Outcome = &a.outcome
	}
	says := map[string]any{"mode": a.mode, "set": a.set, "request": a.out}
	if hasCopy {
		digest, err := a.copied(ctx)
		if err != nil {
			return nil, err
		}
		says["set_sha256"] = digest
		if a.mode == admin.BackupReplace {
			if err := a.attach(&call, &req, digest); err != nil {
				return nil, err
			}
		}
	}
	var err error
	if call.Request, err = admin.EncodeBackupReleaseRequest(req); err != nil {
		return nil, err
	}
	if admin.BackupReleaseNeedsApproval(a.mode) {
		call.Confirm = admin.BackupReleaseConfirmText(a.mode, a.set, call.Request)
		says["confirms"] = call.Confirm
	}
	raw, err := json.Marshal(call)
	if err != nil {
		return nil, err
	}
	return says, rollback.WriteNew(ctx, a.out, raw)
}

// copied reads the kept set whole. It has to be the one of the request.
func (a releaseArgs) copied(ctx context.Context) (string, error) {
	signer := snapshotSigner(a.signer)
	if a.dir == "" || signer == nil {
		return "", errors.New("the copy needs both, --set-dir DIR and --signer KEY")
	}
	if err := apartFrom(a.out, a.dir); err != nil {
		return "", err
	}
	_, c, err := wholeSet(ctx, a.dir, signer)
	if err != nil {
		return "", err
	}
	if c.Set.String() != a.set || c.Closure.String() != a.closure {
		return "", fmt.Errorf("%w: %s has set %s of closure %s", fsapi.Stale, a.dir, c.Set, c.Closure)
	}
	return hexHash(c.SetDigest), nil
}

// attach adds what the daemon checks a REPLACE by.
func (a releaseArgs) attach(call *admin.BackupReleaseCall, req *admin.BackupReleaseRequest, digest string) error {
	var err error
	if call.Manifest, err = rollback.ReadFile(filepath.Join(a.dir, rollback.SetManifest), maxRollbackPaper); err != nil {
		return err
	}
	if call.Seal, err = rollback.ReadFile(filepath.Join(a.dir, rollback.SetSeal), maxRollbackPaper); err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(a.dir, rollback.SetInventory))
	if err != nil {
		return err
	}
	for _, e := range entries {
		raw, err := rollback.ReadFile(filepath.Join(a.dir, rollback.SetInventory, e.Name()), maxRollbackPaper)
		if err != nil {
			return err
		}
		call.Inventory = append(call.Inventory, raw)
	}
	if len(call.Inventory) == 0 {
		return &fs.PathError{Op: "read", Path: rollback.SetInventory, Err: fs.ErrNotExist}
	}
	last := sha256.Sum256(call.Inventory[len(call.Inventory)-1])
	req.SetSHA256, req.Inventory = &digest, &admin.BackupInventory{Sequence: strconv.Itoa(len(call.Inventory)), SHA256: hex.EncodeToString(last[:])}
	return nil
}
