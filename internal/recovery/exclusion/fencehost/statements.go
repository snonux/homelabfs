package fencehost

// The broker's own inventory (internal/fencebroker/collateral) behind a host of a test: what "homelabfs fence-statement" said in each guest,
// made into the document of a run as "hfs-fence inventory" does it, and read from a real file.

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Statements implements fencebroker.Collateral. Dir is an empty folder for the documents.
type Statements struct {
	Dir string
	// Source is the inventory over a document and the static cluster file. The test gives it, as Config.Open: its files are not root's.
	Source func(document, cluster string) collateral.Source

	mu      sync.Mutex
	cluster []byte
	said    map[string][]byte // the newest of each VM
	written int
}

var _ fencebroker.Collateral = (*Statements)(nil)

// Say takes what a guest said, with the static cluster file of the broker. The newest of a VM counts.
func (s *Statements) Say(statement, cluster []byte) error {
	v, err := collateral.DecodeStatement(statement)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.said == nil {
		s.said = map[string][]byte{}
	}
	s.said[v.VM], s.cluster = slices.Clone(statement), slices.Clone(cluster)
	return nil
}

// Looks is how often the broker has looked at a document.
func (s *Statements) Looks() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.written
}

func (s *Statements) source(allow codec.Allowlist, run record.UUID) (collateral.Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := codec.EncodeAllowlist(allow)
	if err != nil {
		return collateral.Source{}, err
	}
	raw, err := collateral.Compose(run, list, s.cluster, slices.Collect(maps.Values(s.said))...)
	if err != nil {
		return collateral.Source{}, err
	}
	s.written++
	document, static := filepath.Join(s.Dir, fmt.Sprintf("collateral-%d.json", s.written)), filepath.Join(s.Dir, fmt.Sprintf("cluster-%d.json", s.written))
	for name, raw := range map[string][]byte{document: raw, static: s.cluster} {
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			return collateral.Source{}, err
		}
	}
	return s.Source(document, static), nil
}

// Roles implements fencebroker.Collateral.
func (s *Statements) Roles(ctx context.Context, a codec.Allowlist, t codec.EnrolledTarget, r codec.Request) (fencebroker.Found, error) {
	src, err := s.source(a, r.Run)
	if err != nil {
		return fencebroker.Found{}, err
	}
	return src.Roles(ctx, a, t, r)
}

// Present implements fencebroker.Collateral.
func (s *Statements) Present(ctx context.Context, a codec.Allowlist, t codec.EnrolledTarget, run record.UUID) ([]codec.GuestViews, string, error) {
	src, err := s.source(a, run)
	if err != nil {
		return nil, "", err
	}
	return src.Present(ctx, a, t, run)
}

// Targets is what the plan of run has to name, by what the guests said.
func (s *Statements) Targets(ctx context.Context, allowlist []byte, run record.UUID) ([]fencebroker.PlanTarget, error) {
	a, err := codec.DecodeAllowlist(allowlist)
	if err != nil {
		return nil, err
	}
	src, err := s.source(a, run)
	if err != nil {
		return nil, err
	}
	return src.Targets(ctx, allowlist, run)
}
