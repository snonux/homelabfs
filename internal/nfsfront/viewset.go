package nfsfront

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// ViewSet is the front end of one volume with one Server per view (task
// oa5). The servers share only the filesystem service and, with a subtree
// view, the lock that keeps moves out of its calls (confine.go): each has
// its own listener, authority, connections, duplicate request cache, READDIR
// cookies and references, so revoking or closing one leaves the others
// serving. Under CSI the daemon runs one Server per configured whole-volume
// view. It never configures a subtree.
//
// The lock is the one exception to that independence. A call that waits for
// it is already admitted, so a call of one view that is stuck in the service
// can make Revoke of another view return ErrNotClosed. That is safe (the
// domain stays not closed) and Revoke may be called again.
//
// An unlink through one view does not tell the others. Another view that
// holds a reference to the object answers STALE for it at once, but keeps
// its space until that view's IdleRelease.
type ViewSet struct{ servers []*Server }

// NewViewSet builds one Server per configuration, in order. Every view
// needs its own Authority and a Claim source, so none serves without a stage
// record (docs/spec/CSI.md), and all must name the same volume and root. The
// service's limits hold for all views together, so References and
// OpenHandles left at zero get an equal share of their defaults. It starts
// nothing; the caller runs Serve on each Server with that view's listener.
func NewViewSet(configs ...Config) (*ViewSet, error) {
	if len(configs) == 0 {
		return nil, fmt.Errorf("nfsfront: %w: no view", fsapi.Invalid)
	}
	v := &ViewSet{}
	seen := make(map[*Authority]bool)
	var moves *sync.RWMutex
	if slices.ContainsFunc(configs, func(c Config) bool { return c.View.confined() }) {
		moves = new(sync.RWMutex)
	}
	for i, c := range configs {
		if c.Authority == nil || seen[c.Authority] {
			return nil, fmt.Errorf("nfsfront: %w: view %d needs its own authority", fsapi.Invalid, i)
		}
		seen[c.Authority] = true
		if c.Claim == nil {
			return nil, fmt.Errorf("nfsfront: %w: view %d has no claim source", fsapi.Invalid, i)
		}
		if c.Volume != configs[0].Volume || c.Root != configs[0].Root {
			return nil, fmt.Errorf("nfsfront: %w: view %d is of another volume", fsapi.Invalid, i)
		}
		if c.References == 0 {
			c.References = max(DefaultReferences/len(configs), 1)
		}
		if c.OpenHandles == 0 {
			c.OpenHandles = max(DefaultOpenHandles/len(configs), 1)
		}
		s, err := New(c)
		if err != nil {
			return nil, fmt.Errorf("view %d: %w", i, err)
		}
		s.moves = moves
		v.servers = append(v.servers, s)
	}
	return v, nil
}

// Servers returns the servers in the order of their configurations.
func (v *ViewSet) Servers() []*Server { return append([]*Server(nil), v.servers...) }

// Holds reports whether any view's front end holds the object; it is the
// volume's fsservice.LocalReclamation.SetReferences function. It asks every
// server, because each remembers a refusal it caused (refTable.holds).
func (v *ViewSet) Holds(id fsapi.ObjectID) bool {
	held := false
	for _, s := range v.servers {
		held = s.Holds(id) || held
	}
	return held
}

// Close closes every server (Server.Close), one after the other.
func (v *ViewSet) Close() error {
	var err error
	for _, s := range v.servers {
		err = errors.Join(err, s.Close())
	}
	return err
}
