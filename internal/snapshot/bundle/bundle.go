// Package bundle keeps what a person needs to use a snapshot set when every host of the volume is lost (task nv3;
// docs/spec/Backup-policy/07-recovery-bundle.md): the package of the daemon, configurations, public keys, where the private ones are, instructions. A
// signed manifest names each file with its hash, says why a kind of file is absent, and names the sets that the bundle belongs to.
package bundle

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// The files of a bundle beside the folder of the kept ones, which is files/ROLE/NAME.
const (
	ManifestName = "manifest.json"
	SealName     = "seal.json"
	SumsName     = "SHA256SUMS" // for sha256sum -c, where this program is not at hand
	filesDir     = "files"

	schema     = "homelabfs.recovery-bundle/1"
	sealSchema = "homelabfs.recovery-bundle-seal/1"
	maxPaper   = 4 << 20
	maxFiles   = 1000
)

// Role is a kind of file. Each has a file in the bundle, or a reason why there is none.
type Role struct {
	Name, What string
	Always     bool // no reason is good enough
	Programs   bool // its files are programs, sources or archives, where text that looks like a key says nothing
}

// Roles are those of "Test keys and independent recovery bundle" (01-policy.md).
var Roles = []Role{
	{"package", "package of the daemon that made the sets, with what it depends on", true, true},
	{"config", "configuration of the daemon on each node", true, false},
	{"trust", "public keys, CA certificates and policies", true, false},
	{"keys", "a text that says where each private key is and who can get it, and no key", true, false},
	{"runbook", "instructions for whoever restores", true, false},
	{"previous", "the last good package before, and what it can read", false, true},
	{"source", "source with its dependency locks, and the log of the build", false, true},
	{"hosts", "versions of the operating system and ZFS, datasets, pinned host keys", false, false},
	{"etcd", "etcd for a new cluster, or its exact version and origin", false, true},
	{"fence", "what the fence broker may stop, and how the hosts are managed", false, false},
	{"client", "kernel, nfs-utils and mount options of the guest", false, true},
	{"images", "container images by digest, and their manifests", false, true},
	{"oracle", "what the files have to be, written down by a client", false, false},
}

// File is one kept file.
type File struct {
	Role   string `json:"role"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Length int64  `json:"length"`
}

// Absent says why a role has no file.
type Absent struct {
	Role   string `json:"role"`
	Reason string `json:"reason"`
}

// Set is a snapshot set that the bundle belongs to. The set itself is kept elsewhere.
type Set struct {
	Set        string   `json:"set"`
	SHA256     string   `json:"set_sha256"`
	Cluster    string   `json:"cluster"`
	Volume     string   `json:"volume"`
	Generation string   `json:"generation"`
	Nodes      []string `json:"nodes"`
}

// Manifest is the signed list.
type Manifest struct {
	Schema string   `json:"schema"`
	Made   string   `json:"made"`
	Tool   string   `json:"tool"`
	Files  []File   `json:"files"` // by role and name
	Absent []Absent `json:"absent"`
	Sets   []Set    `json:"sets"`
}

type seal struct {
	Schema    string `json:"schema"`
	SHA256    string `json:"bundle_sha256"`
	Signer    string `json:"signer"`
	Signature string `json:"signature"`
}

// Input is what a bundle is made of. The caller has checked the sets.
type Input struct {
	Files  map[string][]string // paths by role
	Absent map[string]string   // reasons by role
	Sets   []Set
	Key    ed25519.PrivateKey
	Out    string // the new directory
	Tool   string
	Now    time.Time
}

// Make copies the files into a new directory, signs the list and checks all of it as Check does. Until then the directory has another name. It gives the
// SHA-256 of SHA256SUMS, which has that of the manifest and of each file: whoever knows it needs no program of ours to trust the files.
func Make(ctx context.Context, in Input) (Manifest, string, error) {
	var none Manifest
	if len(in.Key) != ed25519.PrivateKeySize {
		return none, "", fmt.Errorf("%w: a bundle needs a key", fsapi.Invalid)
	}
	m := Manifest{Schema: schema, Made: in.Now.UTC().Format(time.RFC3339), Tool: in.Tool, Files: []File{}, Absent: []Absent{}, Sets: slices.Clone(in.Sets)}
	slices.SortFunc(m.Sets, func(a, b Set) int { return strings.Compare(a.Set, b.Set) })
	for role, reason := range in.Absent {
		m.Absent = append(m.Absent, Absent{role, reason})
	}
	slices.SortFunc(m.Absent, func(a, b Absent) int { return strings.Compare(a.Role, b.Role) })
	from := map[string]string{}
	for role, names := range in.Files {
		for _, name := range names {
			f := File{Role: role, Name: filepath.Base(name)}
			if from[f.at()] != "" {
				return none, "", fmt.Errorf("%w: %s and %s would be one file of the bundle", fsapi.Exists, from[f.at()], name)
			}
			from[f.at()] = name
			m.Files = append(m.Files, f)
		}
	}
	slices.SortFunc(m.Files, func(a, b File) int { return strings.Compare(a.at(), b.at()) })
	if err := m.complete(); err != nil { // before the long work
		return none, "", err
	}
	part := in.Out + ".part"
	for _, name := range []string{in.Out, part} {
		if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			if err == nil {
				err = fs.ErrExist
			}
			return none, "", &fs.PathError{Op: "make a new directory", Path: name, Err: err}
		}
	}
	digest, err := m.lay(ctx, part, from, in.Key)
	if err == nil {
		_, _, err = Check(ctx, part, in.Key.Public().(ed25519.PublicKey))
	}
	if err != nil {
		return none, "", fmt.Errorf("%w (what there is of it is in %s, and is no bundle)", err, part)
	}
	for _, step := range []func() error{func() error { return os.Rename(part, in.Out) }, func() error { return syncPath(filepath.Dir(in.Out)) }} {
		if err := step(); err != nil {
			return none, "", err
		}
	}
	return m, digest, nil
}

func (f File) at() string { return filesDir + "/" + f.Role + "/" + f.Name }

func (f File) mayLookLikeKeys() bool {
	i := slices.IndexFunc(Roles, func(r Role) bool { return r.Name == f.Role })
	return i >= 0 && Roles[i].Programs
}

var goodName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+~@:,-]{0,199}$`)

// complete: each role has a file or a reason, and there are sets.
func (m Manifest) complete() error {
	has, why := map[string]bool{}, map[string]bool{}
	for i, f := range m.Files {
		if !goodName.MatchString(f.Name) {
			return fmt.Errorf("%w: %q is no name for a file of a bundle", fsapi.Invalid, f.Name)
		}
		if i > 0 && m.Files[i-1].at() >= f.at() {
			return fmt.Errorf("%w: %s is there twice, or out of order", fsapi.Invalid, f.at())
		}
		has[f.Role] = true
	}
	for i, a := range m.Absent {
		if strings.TrimSpace(a.Reason) == "" || i > 0 && m.Absent[i-1].Role >= a.Role {
			return fmt.Errorf("%w: role %q is absent without a reason, or twice", fsapi.Invalid, a.Role)
		}
		why[a.Role] = true
	}
	known := map[string]bool{}
	for _, r := range Roles {
		known[r.Name] = true
		switch {
		case has[r.Name] && why[r.Name]:
			return fmt.Errorf("%w: role %q has a file and a reason for none", fsapi.Invalid, r.Name)
		case !has[r.Name] && r.Always:
			return fmt.Errorf("%w: no file of role %q (%s), without which nobody can restore", fsapi.NotFound, r.Name, r.What)
		case !has[r.Name] && !why[r.Name]:
			return fmt.Errorf("%w: no file of role %q (%s), and no reason", fsapi.NotFound, r.Name, r.What)
		}
	}
	for _, all := range []map[string]bool{has, why} {
		for role := range all {
			if !known[role] {
				return fmt.Errorf("%w: there is no role %q", fsapi.Invalid, role)
			}
		}
	}
	if len(m.Files) > maxFiles {
		return fmt.Errorf("%w: %d files, and at most %d can be in a bundle", fsapi.Invalid, len(m.Files), maxFiles)
	}
	if len(m.Sets) == 0 {
		return fmt.Errorf("%w: a bundle without a set belongs to nothing", fsapi.Invalid)
	}
	for i, s := range m.Sets {
		if i > 0 && m.Sets[i-1].Set >= s.Set {
			return fmt.Errorf("%w: set %s is there twice, or out of order", fsapi.Invalid, s.Set)
		}
	}
	return nil
}

// lay writes everything into the new directory dir, and fills in the hashes. It gives the digest of the sums.
func (m *Manifest) lay(ctx context.Context, dir string, from map[string]string, key ed25519.PrivateKey) (string, error) {
	made := []string{dir, filepath.Join(dir, filesDir)}
	for _, f := range m.Files {
		if d := filepath.Join(dir, filesDir, f.Role); !slices.Contains(made, d) {
			made = append(made, d)
		}
	}
	for _, d := range made {
		if err := os.Mkdir(d, 0o700); err != nil {
			return "", err
		}
	}
	for i := range m.Files {
		f := &m.Files[i]
		var err error
		if f.SHA256, f.Length, err = copyFile(ctx, from[f.at()], filepath.Join(dir, f.at()), f.mayLookLikeKeys()); err != nil {
			return "", err
		}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	if len(raw) > maxPaper {
		return "", fmt.Errorf("%w: a manifest of %d bytes", fsapi.Invalid, len(raw))
	}
	d := sha256.Sum256(raw)
	digest := hex.EncodeToString(d[:])
	sealed, err := json.Marshal(seal{sealSchema, digest, snapshot.SignerFingerprint(key.Public().(ed25519.PublicKey)), hex.EncodeToString(ed25519.Sign(key, signed(d)))})
	if err != nil {
		return "", err
	}
	for name, b := range map[string][]byte{ManifestName: raw, SealName: sealed, SumsName: m.sums(digest)} {
		if err := writeFile(filepath.Join(dir, name), b); err != nil {
			return "", err
		}
	}
	for _, d := range made {
		if err := syncPath(d); err != nil {
			return "", err
		}
	}
	return hexSum(m.sums(digest)), nil
}

// signed is what the key signs: with the name of the format, so that no signature of a set is one of a bundle.
func signed(digest [32]byte) []byte { return append([]byte(sealSchema+"\x00"), digest[:]...) }

func (m Manifest) sums(manifest string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s  %s\n", manifest, ManifestName)
	for _, f := range m.Files {
		fmt.Fprintf(&b, "%s  %s\n", f.SHA256, f.at())
	}
	return b.Bytes()
}

// Check reads the whole bundle: signed by signer, each file as the manifest has it, nothing more and nothing less, no key in it, and for each set the
// configuration of each of its nodes. It gives the SHA-256 of SHA256SUMS, as Make does.
func Check(ctx context.Context, dir string, signer ed25519.PublicKey) (Manifest, string, error) {
	m, digest, err := check(ctx, dir, signer)
	if err != nil {
		return Manifest{}, "", fmt.Errorf("the bundle in %s: %w", dir, err)
	}
	return m, digest, nil
}

func check(ctx context.Context, dir string, signer ed25519.PublicKey) (m Manifest, _ string, _ error) {
	dir, err := filepath.EvalSymlinks(dir) // a walk does not go behind a link
	if err != nil {
		return m, "", err
	}
	raw, err := readFile(filepath.Join(dir, ManifestName), maxPaper)
	if err != nil {
		return m, "", err
	}
	d := sha256.Sum256(raw)
	digest := hex.EncodeToString(d[:])
	if err := verify(filepath.Join(dir, SealName), d, signer); err != nil { // before anything of it counts
		return m, "", err
	}
	if err := strict(raw, &m); err != nil {
		return m, "", fmt.Errorf("%s: %w", ManifestName, err)
	}
	if again, err := json.Marshal(m); err != nil || !bytes.Equal(again, raw) || m.Schema != schema {
		return m, "", fmt.Errorf("%w: %s is of another format", errors.Join(fsapi.Unsupported, err), ManifestName)
	}
	if err := m.complete(); err != nil {
		return m, "", err
	}
	if sums, err := readFile(filepath.Join(dir, SumsName), maxPaper); err != nil || !bytes.Equal(sums, m.sums(digest)) {
		return m, "", fmt.Errorf("%w: %s says something else than the manifest", errors.Join(fsapi.Stale, err), SumsName)
	}
	if err := m.nothingElse(dir); err != nil {
		return m, "", err
	}
	for _, f := range m.Files {
		sum, n, err := readThrough(ctx, filepath.Join(dir, f.at()), io.Discard, f.mayLookLikeKeys())
		if err != nil {
			return m, "", err
		}
		if sum != f.SHA256 || n != f.Length {
			return m, "", fmt.Errorf("%w: %s has %d bytes of SHA-256 %s, and the manifest says %d of %s", fsapi.Stale, f.at(), n, sum, f.Length, f.SHA256)
		}
	}
	return m, hexSum(m.sums(digest)), m.configured(dir)
}

func hexSum(b []byte) string {
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}

func verify(name string, d [32]byte, signer ed25519.PublicKey) error {
	raw, err := readFile(name, maxPaper)
	if err != nil {
		return err
	}
	var s seal
	if err := strict(raw, &s); err != nil {
		return fmt.Errorf("%s: %w", SealName, err)
	}
	sig, err := hex.DecodeString(s.Signature)
	if err != nil || s.Schema != sealSchema || len(signer) != ed25519.PublicKeySize || s.Signer != snapshot.SignerFingerprint(signer) || s.SHA256 != hex.EncodeToString(d[:]) || !ed25519.Verify(signer, signed(d), sig) {
		return fmt.Errorf("%w: it is not signed by this key, or was changed since", fsapi.Permission)
	}
	return nil
}

// nothingElse: no name in dir that the manifest does not know, as nobody would have checked it.
func (m Manifest) nothingElse(dir string) error {
	want := map[string]bool{ManifestName: false, SealName: false, SumsName: false, filesDir: true} // whether it is a directory
	for _, f := range m.Files {
		want[f.at()], want[filesDir+"/"+f.Role] = false, true
	}
	return filepath.WalkDir(dir, func(name string, e fs.DirEntry, err error) error {
		if err != nil || name == dir {
			return err
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		isDir, ok := want[filepath.ToSlash(rel)]
		if !ok || isDir != e.IsDir() || !isDir && !e.Type().IsRegular() {
			return fmt.Errorf("%w: %s is not in the manifest, or is no plain file", fsapi.Exists, rel)
		}
		return nil
	})
}

// configured: whoever restores a set finds the configuration of each of its nodes for this volume.
func (m Manifest) configured(dir string) error {
	have := map[[2]string]string{}
	for _, f := range m.Files {
		if f.Role != "config" {
			continue
		}
		raw, err := readFile(filepath.Join(dir, f.at()), maxPaper)
		if err != nil {
			return err
		}
		var c struct {
			Node   string `json:"node_id"`
			Volume string `json:"volume_id"`
		}
		if err := json.Unmarshal(raw, &c); err != nil || c.Node == "" || c.Volume == "" {
			return fmt.Errorf("%w: %s is no configuration of a daemon", errors.Join(fsapi.Invalid, err), f.at())
		}
		of := [2]string{c.Node, c.Volume}
		if have[of] != "" {
			return fmt.Errorf("%w: %s and %s are of one node and one volume", fsapi.Exists, have[of], f.at())
		}
		have[of] = f.at()
	}
	for _, s := range m.Sets {
		for _, n := range s.Nodes {
			if have[[2]string{n, s.Volume}] == "" {
				return fmt.Errorf("%w: no configuration of node %s for volume %s, which set %s has", fsapi.NotFound, n, s.Volume, s.Set)
			}
		}
	}
	return nil
}

func strict(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("something behind the end")
	}
	return nil
}

func copyFile(ctx context.Context, from, to string, keys bool) (sum string, n int64, retErr error) {
	f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", 0, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	if sum, n, err = readThrough(ctx, from, f, keys); err != nil {
		return "", 0, err
	}
	return sum, n, f.Sync()
}

// secrets are what a private key has in it. The first is of PEM, also OpenSSH's, and the second of PGP.
var secrets = [][]byte{[]byte("PRIVATE KEY-----"), []byte("PRIVATE KEY BLOCK-----"), []byte("homelabfs.snapshot-signer/"), []byte("AGE-SECRET-KEY-")}

// rawKey is the length of a raw key of ZFS or of Ed25519. A text as short as that can have another line.
const rawKey = 32

// readThrough copies a plain file to w. Without keys it refuses one that looks like a private key; what is packed or encrypted it does not see.
func readThrough(ctx context.Context, name string, w io.Writer, keys bool) (sum string, n int64, _ error) {
	f, err := open(name)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h, buf, kept := sha256.New(), make([]byte, 1<<20), []byte(nil)
	for {
		k, err := f.Read(buf)
		if k > 0 {
			seen := append(kept, buf[:k]...)
			for _, s := range secrets {
				if !keys && bytes.Contains(seen, s) {
					return "", 0, fmt.Errorf("%w: %s looks like a private key, and a bundle has none: only a text that says where it is", fsapi.Permission, name)
				}
			}
			kept = bytes.Clone(seen[max(0, len(seen)-64):])
			h.Write(buf[:k])
			n += int64(k)
			if _, err := w.Write(buf[:k]); err != nil {
				return "", 0, err
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err = errors.Join(err, ctx.Err()); err != nil {
			return "", 0, err
		}
	}
	if n == rawKey && !keys {
		return "", 0, fmt.Errorf("%w: %s has %d bytes, as a raw key has, and a bundle has none", fsapi.Permission, name, rawKey)
	}
	if n == 0 {
		return "", 0, fmt.Errorf("%w: %s is empty", fsapi.Invalid, name)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func open(name string) (*os.File, error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), name)
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = fmt.Errorf("%w: %s is no plain file", fsapi.Invalid, name)
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func readFile(name string, most int64) ([]byte, error) {
	f, err := open(name)
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, most+1))
	if err == nil && int64(len(raw)) > most {
		err = fmt.Errorf("%w: %s has more than %d bytes", fsapi.Invalid, name, most)
	}
	return raw, errors.Join(err, f.Close())
}

func writeFile(name string, raw []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func syncPath(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
