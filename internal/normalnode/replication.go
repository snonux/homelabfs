package normalnode

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"syscall"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/authz"
)

// ReplicationConfig turns on the all-origin replication wiring (R11). The zero
// value is off: Start then builds no replication service and the node behaves
// exactly as before (docs/Direction.md item 3).
//
// AuthorityFile names the installed NormalAuthority (G-06). Owner decision of
// 2026-12-15, the default under Paul's standing rule ("always assume the
// default"; Replication-protocol.md, "Daemon wiring (R11)"): a node learns its
// authority only from this local file, written by an explicit installer. It
// never discovers one from peers, etcd or an allocation. An absent file means
// no installed authority: the node stays unready and serves nothing. A file
// that is present but unreadable, not canonical or for another cluster fails
// Start closed.
//
// Dependencies supplies this node's manifest coverage for each session. Nil
// means no role state is attached, and the node never becomes READY.
type ReplicationConfig struct {
	Enabled       bool
	AuthorityFile string
	Dependencies  Dependencies
}

// Dependencies reports this node's coverage for a session with peer: the
// selected and visible cuts, durable sources, unresolved grants, retained
// acceptances and every dependency it still misses. A nonempty Missing gates
// that session's READY (Replication-protocol.md:53-61).
type Dependencies interface {
	Coverage(peer record.Launch) (Coverage, error)
}

// Coverage is the content of one SessionManifest. Sets must be canonical
// (sorted, unique); the control codec refuses them otherwise.
type Coverage struct {
	Selected, Visible             *record.SelectedRef
	Sources                       []record.SourceCoverage
	Unresolved, Retained, Missing []record.NormalRef
}

// ErrNotReady reports that the node may not serve: no installed authority,
// the local launch is not admitted, or a dependency session is not READY.
var ErrNotReady = errors.New("normalnode: replication not READY")

// maxAuthorityBytes bounds the installed authority file.
const maxAuthorityBytes = 1 << 20

// Replication is one node lifetime's replication wiring: the normal-role
// authorizer, the installed authority and the session table that gates READY.
// Nothing serves through it until Ready returns nil.
type Replication struct {
	local record.Launch
	deps  Dependencies
	auth  *authz.Authorizer

	mu        sync.Mutex
	authority *record.NormalAuthority
	hash      record.Hash
	sessions  map[fsapi.UUID]*session
	onClose   []func(record.UUID)
	closed    bool
}

// NewReplication returns the wiring for one local launch with no installed
// authority; everything is denied until Install.
func NewReplication(local record.Launch, deps Dependencies) (*Replication, error) {
	auth, err := authz.New(local)
	if err != nil {
		return nil, err
	}
	return &Replication{local: local, deps: deps, auth: auth, sessions: map[fsapi.UUID]*session{}}, nil
}

// Authorizer is the normal-role transport authorizer of this lifetime.
func (r *Replication) Authorizer() *authz.Authorizer { return r.auth }

// Install installs authority. Every session is closed first: sessions
// renegotiate under the new authority and never import readiness.
func (r *Replication) Install(authority record.NormalAuthority) error {
	hash, err := record.NormalAuthorityHash(authority)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return fmt.Errorf("normalnode: replication closed")
	}
	dropped := r.dropAllLocked()
	err = r.auth.Install(authority)
	if err == nil {
		r.authority, r.hash = &authority, hash
	} else {
		r.authority = nil
	}
	hooks := slices.Clone(r.onClose)
	r.mu.Unlock()
	notify(hooks, dropped)
	return err
}

// ExpectIncarnation installs the expected incarnation of an origin in S
// after its reconciliation (authz.Authorizer.ExpectIncarnation).
func (r *Replication) ExpectIncarnation(l record.Launch) error {
	return r.auth.ExpectIncarnation(l)
}

// OnSessionClose registers a hook called with each closed session ID, for
// example sequencer.ReadServer.DropSession, so per-session state ends with
// its transport session.
func (r *Replication) OnSessionClose(hook func(record.UUID)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onClose = append(r.onClose, hook)
}

// Ready returns nil only when an authority is installed, the local launch is
// admitted by it and a READY session exists with every dependency: A for a
// node other than A, and B for A (its owner-origin memory partner).
func (r *Replication) Ready() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.authority == nil || r.auth.Permitted(r.local) == 0 {
		return ErrNotReady
	}
	for _, dep := range r.dependenciesLocked() {
		if !r.readyWithLocked(dep) {
			return fmt.Errorf("%w: no READY session with %s", ErrNotReady, dep.Node)
		}
	}
	return nil
}

func (r *Replication) dependenciesLocked() []record.Launch {
	if r.local == r.authority.Sequencer {
		return []record.Launch{r.authority.OwnerPartner}
	}
	return []record.Launch{r.authority.Sequencer}
}

func (r *Replication) readyWithLocked(peer record.Launch) bool {
	for _, s := range r.sessions {
		if s.peer == peer && s.ready {
			return true
		}
	}
	return false
}

// Close drops every session and refuses further use.
func (r *Replication) Close() error {
	r.mu.Lock()
	r.closed = true
	dropped := r.dropAllLocked()
	hooks := slices.Clone(r.onClose)
	r.mu.Unlock()
	notify(hooks, dropped)
	return nil
}

func (r *Replication) dropAllLocked() []fsapi.UUID {
	ids := make([]fsapi.UUID, 0, len(r.sessions))
	for id := range r.sessions {
		r.auth.Drop(id)
		ids = append(ids, id)
	}
	clear(r.sessions)
	return ids
}

func notify(hooks []func(record.UUID), ids []fsapi.UUID) {
	for _, id := range ids {
		for _, hook := range hooks {
			hook(id)
		}
	}
}

// LoadAuthorityFile reads the installed authority (G-06). It reports false
// with no error only when the file does not exist. The file must be a
// private (0600) regular file holding exactly the canonical encoding.
func LoadAuthorityFile(name string) (record.NormalAuthority, bool, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return record.NormalAuthority{}, false, nil
	}
	if err != nil {
		return record.NormalAuthority{}, false, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return record.NormalAuthority{}, false, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 || st.Size() > maxAuthorityBytes {
		return record.NormalAuthority{}, false, fmt.Errorf("installed authority must be a private bounded regular file: %s", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxAuthorityBytes+1))
	if err != nil {
		return record.NormalAuthority{}, false, err
	}
	a, err := record.DecodeNormalAuthority(raw)
	if err != nil {
		return record.NormalAuthority{}, false, fmt.Errorf("installed authority: %w", err)
	}
	if canonical, err := record.EncodeNormalAuthority(a); err != nil || !bytes.Equal(canonical, raw) {
		return record.NormalAuthority{}, false, fmt.Errorf("installed authority is not canonical")
	}
	return a, true, nil
}
