package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// ConfigV2 is static cluster config format 2 (EM20): registry admission only.
// It lists node identities, exact replication addresses and the admission
// state pending/admitted/removed, and never a volume or a replica set R. R is
// authoritative only in the installed normal3 authority (Takeover.md, "Joint
// node and replica-set admission (nr3)", G11). Format 1 (Config/JSONFile) is
// unchanged and keeps its fixed Primary/Sync/Async triple.
type ConfigV2 struct {
	Cluster  fsapi.UUID
	Revision uint64
	Nodes    []Node
}

// JSONFileV2 loads a format-2 static file with the same private-file and
// strict-schema rules as JSONFile. It rejects format 1 and JSONFile rejects
// format 2, so neither loader reinterprets the other's bytes.
type JSONFileV2 struct{ Path string }

type fileConfigV2 struct {
	FormatVersion uint64     `json:"format_version"`
	Cluster       string     `json:"cluster_id"`
	Revision      uint64     `json:"registry_revision"`
	Nodes         []fileNode `json:"nodes"`
}

// LoadV2 reads one bounded, strictly named format-2 JSON snapshot and
// validates it with NewV2. Every field is required; duplicate or unknown keys
// (a "volumes" key included), nulls and trailing values are rejected.
func (f JSONFileV2) LoadV2(ctx context.Context) (_ ConfigV2, retErr error) {
	if err := ctx.Err(); err != nil {
		return ConfigV2{}, err
	}
	file, err := openPrivate(f.Path)
	if err != nil {
		return ConfigV2{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return ConfigV2{}, err
	}
	if len(data) > maxConfigBytes {
		return ConfigV2{}, fmt.Errorf("cluster JSON exceeds 1 MiB")
	}
	var raw fileConfigV2
	if err := decodeStrict(data, &raw); err != nil {
		return ConfigV2{}, fmt.Errorf("cluster configuration v2: %w", err)
	}
	if raw.FormatVersion != 2 {
		return ConfigV2{}, fmt.Errorf("unsupported static cluster format %d", raw.FormatVersion)
	}
	c, err := convertConfig(fileConfig{FormatVersion: 1, Cluster: raw.Cluster, Revision: raw.Revision, Nodes: raw.Nodes})
	if err != nil {
		return ConfigV2{}, err
	}
	v2 := ConfigV2{Cluster: c.Cluster, Revision: c.Revision, Nodes: c.Nodes}
	if _, err := NewV2(v2); err != nil {
		return ConfigV2{}, err
	}
	return v2, ctx.Err()
}

// EncodeConfigV2 returns the canonical format-2 JSON of a valid snapshot, the
// exact bytes LoadV2 accepts.
func EncodeConfigV2(c ConfigV2) ([]byte, error) {
	if _, err := NewV2(c); err != nil {
		return nil, err
	}
	raw := fileConfigV2{FormatVersion: 2, Cluster: c.Cluster.String(), Revision: c.Revision, Nodes: []fileNode{}}
	for _, n := range c.Nodes {
		f := fileNode{ID: n.ID.String(), Admission: n.Admission, Addresses: []string{}}
		for _, a := range n.Addresses {
			f.Addresses = append(f.Addresses, a.String())
		}
		raw.Nodes = append(raw.Nodes, f)
	}
	return json.Marshal(raw)
}

// NewV2 validates a format-2 snapshot with the format-1 node rules (1..4096
// unique nodes, exact unique addresses, explicit admission) and returns a
// Registry that holds no volume. Its CheckPeer admits only admitted nodes;
// CheckAssignment and CheckOrigin refuse everything, because format 2 never
// places a replica: a pending node holds nothing, and an admitted node gains
// origin or replica rights only from installed authority.
func NewV2(c ConfigV2) (*Registry, error) {
	return New(Config{Cluster: c.Cluster, Revision: c.Revision, Nodes: c.Nodes})
}

// AdmitV2 returns the next registry revision with node moved from pending to
// admitted. It refuses an unknown, already admitted or removed node: removal
// is retirement, and re-admitting a removed identity is out of scope. The
// registry flip is transport eligibility only; membership in S comes from the
// ADMIT transition's activated authority.
func AdmitV2(c ConfigV2, node fsapi.UUID) (ConfigV2, error) {
	if _, err := NewV2(c); err != nil {
		return ConfigV2{}, err
	}
	if c.Revision == ^uint64(0) {
		return ConfigV2{}, fmt.Errorf("registry revision exhausted")
	}
	next := ConfigV2{Cluster: c.Cluster, Revision: c.Revision + 1, Nodes: make([]Node, len(c.Nodes))}
	found := false
	for i, n := range c.Nodes {
		n.Addresses = slices.Clone(n.Addresses)
		if n.ID == node {
			if n.Admission != Pending {
				return ConfigV2{}, fmt.Errorf("node %s is %q, not pending", node, n.Admission)
			}
			n.Admission, found = Admitted, true
		}
		next.Nodes[i] = n
	}
	if !found {
		return ConfigV2{}, fmt.Errorf("unknown node %s", node)
	}
	return next, nil
}
