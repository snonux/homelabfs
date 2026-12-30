package normalnode

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// ReadSource returns A's committed view, observer, namespace view and
// published history for one installed authority (sequencer.ReadConfig; its
// Authority field is ignored and set to the installed authority). The view
// must be bound to that same authority. An error fails the install closed.
// It is called under the replication lock and must not call Replication.
type ReadSource interface {
	ReadConfig(record.NormalAuthority) (sequencer.ReadConfig, error)
}

// ReadSourceFunc adapts a function to ReadSource.
type ReadSourceFunc func(record.NormalAuthority) (sequencer.ReadConfig, error)

// ReadConfig calls f.
func (f ReadSourceFunc) ReadConfig(a record.NormalAuthority) (sequencer.ReadConfig, error) {
	return f(a)
}

// AttachReads attaches A's read source. On every install whose sequencer is
// this launch, Replication builds a new sequencer.ReadServer bound to that
// authority and drops the previous one; on any other node it builds none.
// Each closed session's read gates are dropped with the session
// (ReadServer.DropSession). Reads served through Reads only. An authority
// already installed gets its server now; if that build fails, it fails
// closed as a failed Install does: every session is dropped and no
// authority is left installed. The source stays attached, so the next
// Install builds from it again.
func (r *Replication) AttachReads(source ReadSource) error {
	if source == nil {
		return fmt.Errorf("normalnode: no read source")
	}
	done, err := r.lease.change(context.Background()) // it may uninstall the authority
	if err != nil {
		return err
	}
	defer done()
	r.mu.Lock()
	if r.closed || r.source != nil {
		r.mu.Unlock()
		return fmt.Errorf("normalnode: read source closed or already attached")
	}
	r.source = source
	if r.authority == nil {
		r.mu.Unlock()
		return nil
	}
	reads, err := r.newReadsLocked(*r.authority)
	if err == nil {
		r.reads = reads
		r.mu.Unlock()
		return nil
	}
	dropped := r.dropAllLocked()
	hooks := r.hooksLocked()
	r.authority, r.reads = nil, nil
	r.serving.Store(0)
	r.auth.Uninstall()
	installed := r.onInstall
	r.mu.Unlock()
	notify(hooks, dropped)
	for _, hook := range installed {
		hook()
	}
	return err
}

// newReadsLocked builds the read server for authority: nil on a node other
// than its sequencer or without a source.
func (r *Replication) newReadsLocked(authority record.NormalAuthority) (*sequencer.ReadServer, error) {
	if r.source == nil || authority.Sequencer != r.local {
		return nil, nil
	}
	c, err := r.source.ReadConfig(authority)
	if err != nil {
		return nil, fmt.Errorf("normalnode: read source: %w", err)
	}
	c.Authority = authority
	return sequencer.NewReadServer(c)
}

// Reads is A's read service behind the READY gate (GatedReads): it serves
// through the read server of the installed authority, and nothing before
// that server exists, on a node other than A, or after Close.
func (r *Replication) Reads() *GatedReads {
	return &GatedReads{replication: r, reads: installedReads{r}}
}

type installedReads struct{ r *Replication }

func (i installedReads) Serve(ctx context.Context, request record.NormalControl) (record.NormalControl, error) {
	i.r.mu.Lock()
	reads := i.r.reads
	i.r.mu.Unlock()
	if reads == nil {
		return record.NormalControl{}, fmt.Errorf("%w: no read server", ErrNotReady)
	}
	return reads.Serve(ctx, request)
}

// hooksLocked returns the session-close hooks, the read server's and the
// role state's (which revokes the origin bound to the session) included.
func (r *Replication) hooksLocked() []func(record.UUID) {
	hooks := make([]func(record.UUID), 0, len(r.onClose)+2)
	hooks = append(hooks, r.onClose...)
	if r.reads != nil {
		hooks = append(hooks, r.reads.DropSession)
	}
	if r.roles != nil {
		hooks = append(hooks, r.roles.sessionClosed)
	}
	return hooks
}
