package codec

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	maxTargets  = 3
	maxDatasets = 64
	maxDisks    = 16
	maxPath     = 1024
	maxName     = 64
)

func validPath(p string) bool {
	if len(p) < 2 || len(p) > maxPath || p[0] != '/' || strings.IndexByte(p, 0) >= 0 {
		return false
	}
	for _, c := range strings.Split(p[1:], "/") {
		if c == "" || c == "." || c == ".." {
			return false
		}
	}
	return true
}

func validDatasets(v []uint64) bool {
	if len(v) < 1 || len(v) > maxDatasets {
		return false
	}
	for i, d := range v {
		if d == 0 || (i > 0 && v[i-1] >= d) {
			return false
		}
	}
	return true
}

func validDisks(v []record.Hash) bool {
	if len(v) < 1 || len(v) > maxDisks {
		return false
	}
	for i := 1; i < len(v); i++ {
		if bytes.Compare(v[i-1][:], v[i][:]) >= 0 {
			return false
		}
	}
	return true
}

func validTarget(t EnrolledTarget) bool {
	var zero record.UUID
	return slices.Contains(EnrolledNames, t.Name) && t.VM != zero && t.Node != zero &&
		t.Cluster != zero && validPath(t.ConfigPath) && validDatasets(t.Datasets) && validDisks(t.Disks)
}

func validTargets(v []EnrolledTarget) bool {
	if len(v) < 1 || len(v) > maxTargets {
		return false
	}
	vms, nodes := map[record.UUID]bool{}, map[record.UUID]bool{}
	for i, t := range v {
		if !validTarget(t) || (i > 0 && v[i-1].Name >= t.Name) || vms[t.VM] || nodes[t.Node] ||
			t.Cluster != v[0].Cluster {
			return false
		}
		vms[t.VM], nodes[t.Node] = true, true
	}
	return true
}

func validAllowlist(a Allowlist) error {
	if a.Datastore != Datastore || a.Root != DatastoreRoot || a.AttestationKey == ([32]byte{}) ||
		!validTargets(a.Targets) {
		return fmt.Errorf("%w: allowlist fields", ErrMalformed)
	}
	return nil
}

func appendAllowlistPayload(a Allowlist) []byte {
	w := &writer{}
	w.hash(a.HostKeySHA256)
	w.blob([]byte(a.Datastore))
	w.blob([]byte(a.Root))
	w.raw(a.AttestationKey[:])
	w.count(len(a.Targets))
	for _, t := range a.Targets {
		w.blob([]byte(t.Name))
		w.uuid(t.VM)
		w.uuid(t.Node)
		w.uuid(t.Cluster)
		w.blob([]byte(t.ConfigPath))
		w.hash(t.ConfigSHA256)
		w.count(len(t.Datasets))
		for _, d := range t.Datasets {
			w.u64(d)
		}
		w.count(len(t.Disks))
		for _, d := range t.Disks {
			w.hash(d)
		}
	}
	return w.b
}

func readEnrolled(r *reader) EnrolledTarget {
	t := EnrolledTarget{Name: string(r.blob(maxName)), VM: r.uuid(), Node: r.uuid(), Cluster: r.uuid()}
	t.ConfigPath = string(r.blob(maxPath))
	t.ConfigSHA256 = r.hash()
	if n := r.count(maxDatasets, 8); n > 0 {
		t.Datasets = make([]uint64, n)
		for i := range t.Datasets {
			t.Datasets[i] = r.u64()
		}
	}
	if n := r.count(maxDisks, 32); n > 0 {
		t.Disks = make([]record.Hash, n)
		for i := range t.Disks {
			t.Disks[i] = r.hash()
		}
	}
	return t
}

func readAllowlistPayload(p []byte) (Allowlist, bool) {
	r := &reader{b: p}
	a := Allowlist{HostKeySHA256: r.hash(), Datastore: string(r.blob(maxName)), Root: string(r.blob(maxPath))}
	copy(a.AttestationKey[:], r.take(32))
	if n := r.count(maxTargets, 4+48+4+32+4+4); n > 0 {
		a.Targets = make([]EnrolledTarget, n)
		for i := range a.Targets {
			a.Targets[i] = readEnrolled(r)
		}
	}
	return a, r.done()
}

// EncodeAllowlist validates a and returns the exact allowlist file bytes.
// The allowlist digest is SHA-256 of these bytes.
func EncodeAllowlist(a Allowlist) ([]byte, error) {
	if err := validAllowlist(a); err != nil {
		return nil, err
	}
	return appendEnvelope(nil, KindAllowlist, 0, appendAllowlistPayload(a)), nil
}

// DecodeAllowlist strictly decodes an allowlist file.
func DecodeAllowlist(data []byte) (Allowlist, error) {
	payload, n, err := parseEnvelope(data, KindAllowlist, 0)
	if err != nil {
		return Allowlist{}, err
	}
	a, ok := readAllowlistPayload(payload)
	if !ok || n != len(data) {
		return Allowlist{}, fmt.Errorf("%w: allowlist payload", ErrMalformed)
	}
	if err := validAllowlist(a); err != nil {
		return Allowlist{}, err
	}
	return a, nil
}

// enrolled reports whether the target VM is allowlisted with the target's node.
func (a Allowlist) enrolled(t Target) bool {
	for _, e := range a.Targets {
		if e.VM == t.VM {
			return e.Node == t.Launch.Node
		}
	}
	return false
}
