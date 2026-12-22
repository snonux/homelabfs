package hostreg

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"golang.org/x/sys/unix"
)

// BindingSchema names the binding document; MaxBinding bounds its file.
const (
	BindingSchema = "homelabfs.emergency-binding/1"
	MaxBinding    = 16 << 10
)

// Binding is homelabfs.emergency-binding/1. UUIDs are nonzero lowercase,
// digests and the public key 64 lowercase hex digits, directories clean
// absolute paths. Every field is required.
type Binding struct {
	Schema   string `json:"schema"`
	Registry string `json:"registry"`
	Cluster  string `json:"cluster"`
	Run      string `json:"run"`
	Minor    uint16 `json:"minor"`
	// Members are the enrolled members (C3: the boot gate's identity
	// check and the peers it bars): a sorted set of exactly three.
	Members           []string `json:"members"`
	FrontierKeyID     string   `json:"frontier_key_id"`
	FrontierPublicKey string   `json:"frontier_public_key"`
	HostBoot          string   `json:"host_boot"`
	HostStore         string   `json:"host_store"`
	AuditStore        string   `json:"audit_store"`
	Witness           string   `json:"witness"`
	Journal           string   `json:"journal"`
	// Broker pins (D11): the launch verifier is chosen by these alone (C4).
	BrokerPolicySHA256         string `json:"broker_policy_sha256"`
	BrokerAllowlistSHA256      string `json:"broker_allowlist_sha256"`
	BrokerAttestationKeySHA256 string `json:"broker_attestation_key_sha256"`
}

// Dir is one directory the binding names.
type Dir struct{ Field, Path string }

// Dirs lists the four directories in a fixed order.
func (b Binding) Dirs() []Dir {
	return []Dir{{"host_store", b.HostStore}, {"audit_store", b.AuditStore}, {"witness", b.Witness}, {"journal", b.Journal}}
}

// Validate checks every rule that needs no file system.
func (b Binding) Validate() error {
	if b.Schema != BindingSchema {
		return fmt.Errorf("hostreg: binding schema %q", b.Schema)
	}
	if b.Minor != em.Minor20 && b.Minor != em.Minor21 {
		return fmt.Errorf("hostreg: binding minor %d", b.Minor)
	}
	for _, u := range []struct{ field, value string }{{"registry", b.Registry}, {"cluster", b.Cluster}, {"run", b.Run},
		{"frontier_key_id", b.FrontierKeyID}, {"host_boot", b.HostBoot}} {
		if err := admin.CheckUUID(u.value); err != nil {
			return fmt.Errorf("hostreg: binding %s: %w", u.field, err)
		}
	}
	if len(b.Members) != em.MembersPerAuthority {
		return fmt.Errorf("hostreg: binding names %d members, want %d", len(b.Members), em.MembersPerAuthority)
	}
	for i, m := range b.Members {
		if err := admin.CheckUUID(m); err != nil || i > 0 && b.Members[i-1] >= m {
			return fmt.Errorf("hostreg: binding members are not a sorted set of UUIDs")
		}
	}
	zero := strings.Repeat("0", 64)
	for _, h := range []struct{ field, value string }{{"frontier_public_key", b.FrontierPublicKey},
		{"broker_policy_sha256", b.BrokerPolicySHA256}, {"broker_allowlist_sha256", b.BrokerAllowlistSHA256},
		{"broker_attestation_key_sha256", b.BrokerAttestationKeySHA256}} {
		if err := admin.CheckHash(h.value); err != nil || h.value == zero {
			return fmt.Errorf("hostreg: binding %s is not 64 nonzero lowercase hex digits", h.field)
		}
	}
	dirs := b.Dirs()
	for i, d := range dirs {
		if !filepath.IsAbs(d.Path) || filepath.Clean(d.Path) != d.Path || d.Path == "/" {
			return fmt.Errorf("hostreg: binding %s must be clean, absolute and below root: %q", d.Field, d.Path)
		}
		for _, other := range dirs[:i] {
			if overlaps(d.Path, other.Path) {
				return fmt.Errorf("hostreg: binding %s overlaps %s", d.Field, other.Field)
			}
		}
	}
	return nil
}

// overlaps reports whether one path is the other or lies inside it.
func overlaps(a, b string) bool {
	in := func(parent, child string) bool {
		return parent == child || strings.HasPrefix(child, parent+string(os.PathSeparator))
	}
	return in(a, b) || in(b, a)
}

// EncodeBinding validates b and returns its canonical bytes.
func EncodeBinding(b Binding) ([]byte, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	out, err := admin.CanonicalJSON(raw)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxBinding {
		return nil, fmt.Errorf("hostreg: binding exceeds %d bytes", MaxBinding)
	}
	return out, nil
}

// DecodeBinding accepts only exact canonical binding bytes: no unknown,
// duplicate, case-variant or missing field, no null, no trailing data.
func DecodeBinding(data []byte) (Binding, error) {
	var b Binding
	if _, err := admin.StrictJSONKeys(data, MaxBinding, &b); err != nil {
		return Binding{}, err
	}
	out, err := EncodeBinding(b)
	if err != nil {
		return Binding{}, err
	}
	if !bytes.Equal(out, data) {
		return Binding{}, errors.New("hostreg: noncanonical binding")
	}
	return b, nil
}

// LoadBinding reads the binding file, checked like the EM24 policy file: no
// symlink, a regular file owned by uid with no group or other write, at
// most MaxBinding bytes of exact canonical binding.
func LoadBinding(name string, uid uint32) (Binding, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return Binding{}, err
	}
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return Binding{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uid || st.Mode&0o022 != 0 {
		return Binding{}, fmt.Errorf("hostreg: binding must be a regular file owned by the daemon uid with no group or other write: %s", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxBinding+1))
	if err != nil {
		return Binding{}, err
	}
	if len(raw) > MaxBinding {
		return Binding{}, fmt.Errorf("hostreg: binding exceeds %d bytes", MaxBinding)
	}
	return DecodeBinding(raw)
}

// CheckDirs refuses unless each named directory exists as a real directory
// (no symlink) owned by uid with mode exactly 0700 and outside every tree
// of outside. It creates nothing.
func (b Binding) CheckDirs(uid uint32, outside []Dir) error {
	for _, d := range b.Dirs() {
		for _, tree := range outside {
			if tree.Path != "" && overlaps(d.Path, tree.Path) {
				return fmt.Errorf("hostreg: binding %s overlaps %s %s", d.Field, tree.Field, tree.Path)
			}
		}
		var st unix.Stat_t
		if err := unix.Lstat(d.Path, &st); err != nil {
			return fmt.Errorf("hostreg: binding %s: %w", d.Field, &os.PathError{Op: "lstat", Path: d.Path, Err: err})
		}
		if st.Mode != unix.S_IFDIR|0o700 || st.Uid != uid {
			return fmt.Errorf("hostreg: binding %s must be a directory owned by the daemon uid with mode 0700: %s", d.Field, d.Path)
		}
	}
	return nil
}

// config is the read-only registry configuration of a validated binding.
func (b Binding) config() (registry.Config, error) {
	var ids [5]em.UUID
	for i, s := range []string{b.Registry, b.Cluster, b.Run, b.FrontierKeyID, b.HostBoot} {
		raw, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
		if err != nil || len(raw) != len(ids[i]) {
			return registry.Config{}, fmt.Errorf("hostreg: binding UUID %q", s)
		}
		copy(ids[i][:], raw)
	}
	key, err := hex.DecodeString(b.FrontierPublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return registry.Config{}, errors.New("hostreg: binding frontier_public_key")
	}
	return registry.Config{Enrollment: registry.Enrollment{Registry: ids[0], Cluster: ids[1], Run: ids[2], Minor: b.Minor,
		KeyID: ids[3], PublicKey: ed25519.PublicKey(key)}, HostBoot: ids[4]}, nil
}
