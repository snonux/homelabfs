package normalnode

import (
	"context"
	"reflect"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// No eviction: a denial has no durable grant at A, so sending it a second
// time could turn it into a write. The volume's ledger remains unchanged.
const maxNumberedRequests = 32

type clientJob struct {
	clientCall
	id    record.RequestID
	until time.Time // Client.until
	// first is the authority of a first write (successor_first_write.go), zero for every call of a client.
	first record.Hash
}

type requestSeries struct {
	// Session and installation are fixed on first use under Client.mu.
	session fsapi.SessionID
	install uint64

	// Only Client.run touches the ordered history, including refusals.
	history   []numberedAnswer
	uncertain bool
}

type numberedAnswer struct {
	command fsapi.Command
	cred    fsapi.Cred
	result  fsapi.Result
}

// MutationSession binds one trusted, in-process adapter to this origin
// and installation. This identity provides no authentication or authority.
// The adapter keeps the ID across retries and starts with number one.
func (c *Client) MutationSession() (fsapi.SessionID, error) {
	var zero fsapi.SessionID
	s := c.numbers
	if s == nil {
		return zero, fsapi.Unsupported
	}
	a, _, install, ok := c.repl.installedAt()
	if !ok || len(a.Volumes) != 1 {
		return zero, fsapi.Unavailable
	}
	if a.Sequencer.Node == c.repl.local.Node {
		return zero, fsapi.Unsupported
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return zero, fsapi.Unavailable
	}
	if s.session.Valid() {
		if install != s.install {
			return zero, fsapi.Stale
		}
		return s.session, nil
	}
	nonce, err := newCorrelation()
	if err != nil {
		return zero, err
	}
	p := fsapi.Principal{Realm: a.Cluster, Subject: "client-path/" + c.repl.local.Node.String()}
	s.session = fsapi.SessionID{Principal: p, Anchor: a.Volumes[0].Volume, Nonce: nonce}
	s.install = install
	return s.session, nil
}

func (c *Client) checkMutationSession(id fsapi.SessionID) error {
	session, err := c.MutationSession()
	if err != nil {
		return err
	}
	if session != id {
		return fsapi.Stale
	}
	return nil
}

// DispatchNumbered queues one mutation without name lookups. A dispatch
// error rejects this call and says nothing about an earlier one. Each
// accepted call needs a fresh Request even when it repeats an ID.
func (c *Client) DispatchNumbered(ctx context.Context, r *fsapi.Request, id fsapi.TransactionID, q fsapi.Command) error {
	if c.reserved() {
		return fsapi.Unsupported
	}
	if !id.Valid() {
		return fsapi.Invalid
	}
	if err := c.checkMutationSession(id.Session); err != nil {
		return err
	}
	return c.dispatch(ctx, r, q, id)
}

func (c *Client) executeJob(job clientJob) fsapi.Result {
	switch {
	case job.first != (record.Hash{}) && !c.lacksFirst(job.first):
		return fsapi.Result{Code: fsapi.Unavailable} // a client wrote since this was queued, and what it was told has to stay
	case job.id.Valid():
		return c.numbered(job)
	case job.command.Operation == fsapi.Sync:
		return c.syncCall(job.clientCall)
	case finds(job.command.Operation):
		return c.mutateNames(job.clientCall)
	default:
		return c.mutate(job.clientCall)
	}
}

func (c *Client) numbered(job clientJob) fsapi.Result {
	s := c.numbers
	if old, ok := c.replay(job); ok {
		return old
	}
	if err := c.checkMutationSession(job.id.Session); err != nil {
		return failed(err)
	}
	n := job.id.Number
	cred := job.request.Credentials()
	if n != uint64(len(s.history))+1 {
		return failed(fsapi.Invalid)
	}
	if s.uncertain {
		return failed(fsapi.Unavailable)
	}
	if len(s.history) >= maxNumberedRequests {
		return failed(fsapi.NoSpace)
	}
	result := c.sendID(job.clientCall, nil, job.id)
	// Do not retain a caller’s long backing string for a short path.
	job.command.Name = strings.Clone(job.command.Name)
	job.command.NewName = strings.Clone(job.command.NewName)
	s.history = append(s.history, numberedAnswer{job.command, cred, result})
	s.uncertain = result.Code == fsapi.IO
	return result
}

// replay runs only on the mutation worker. The queue checks the session
// before admission. A duplicate may still be waiting as the original
// times out and stops admission. Never call that duplicate "not sent".
func (c *Client) replay(job clientJob) (fsapi.Result, bool) {
	if !job.id.Valid() || job.id.Number > uint64(len(c.numbers.history)) {
		return fsapi.Result{}, false
	}
	_, _, install, ok := c.repl.installedAt()
	if !ok || install != c.numbers.install {
		return failed(fsapi.Stale), true
	}
	old := c.numbers.history[job.id.Number-1]
	if !reflect.DeepEqual(old.cred, job.request.Credentials()) || !reflect.DeepEqual(old.command, job.command) {
		return failed(fsapi.Invalid), true
	}
	return old.result, true
}

func (c *Client) finishStopped(job clientJob) {
	result, known := c.replay(job)
	if !known {
		result = failed(fsapi.Unavailable)
	}
	c.finishGated(job.clientCall, result, false) // the client has stopped, so it waits for nothing
}
