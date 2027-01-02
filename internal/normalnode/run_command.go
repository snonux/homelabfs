package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// This file is the transaction command at A (r15; docs/spec/Transactions/21-the-command.md): one request of the admin socket against the
// transaction service of the installed authority.

const (
	// transactPause is between two questions to a service that says "not now".
	transactPause = 50 * time.Millisecond
	// transactMargin is what is left of the request's time when the last wait ends, to answer.
	transactMargin = time.Second
	// transactAhead is how far above the given up numbers a new one may be. A retirement gives up at most as many, so each number that was
	// used can be given up with one call; far ones would fill the volume's 256 answers for good.
	transactAhead = origintxn.FloorStep
)

// transactSession is the one session of the command, on whatever node A is. A volume has room for 16 sessions in its whole life, as a closed one
// counts too, so no run of the command may make one of its own.
//
// Behind a rollback the history of the volume begins again, and so do the sessions: there the recovery generation is the nonce.
func transactSession(cluster, volume, nonce fsapi.UUID) fsapi.SessionID {
	return fsapi.SessionID{Principal: fsapi.Principal{Realm: cluster, Subject: "homelabfs transaction"}, Anchor: volume, Nonce: nonce}
}

// wentBack says whether a is the authority of a rollback, or came of one by takeovers, which keep both generations. The first
// authority of a volume has two different ones.
func wentBack(a record.NormalAuthority) bool {
	return !record.FirstAuthority(a) && !slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool { return v.Generation != a.RecoveryGeneration })
}

var transactReasons = map[fsapi.TransactionCode]string{
	fsapi.InvalidInput: "invalid", fsapi.UnsupportedVersion: "unsupported_version", fsapi.UnsupportedOperation: "unsupported",
	fsapi.MissingObject: "not_found", fsapi.DestinationExists: "exists", fsapi.DirectoryNotEmpty: "not_empty", fsapi.AccessDenied: "denied",
	fsapi.ReadOnlyView: "read_only", fsapi.RevisionConflict: "changed", fsapi.CycleOrRoot: "cycle_or_root", fsapi.PlacementConflict: "placement",
	fsapi.AuthorityUnavailable: "unavailable", fsapi.ResourceLimit: "no_room", fsapi.TransactionIO: "io", fsapi.IDConflict: "number_taken",
	fsapi.UnknownID: "never_asked", fsapi.AbortRequested: "cancelled",
}

var transactDoubts = map[fsapi.Uncertainty]string{fsapi.MissingAuthority: "no_authority", fsapi.MissingHistory: "no_history", fsapi.DecisionUnresolved: "undecided"}

// AdminTransaction is admin.Config.Transact. An error comes from before anything was asked.
func (n *Node) AdminTransaction(ctx context.Context, peer admin.Peer, r admin.TransactionRequest) (admin.Transaction, error) {
	if end, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, end.Add(-transactMargin))
		defer cancel()
	}
	if _, err := n.Transactions(); errors.Is(err, errNoTransactions) {
		return admin.Transaction{}, fmt.Errorf("%w; run the command at the node that is A now", err)
	}
	t := transactAsk{node: n, r: r, cred: fsapi.Cred{UID: peer.UID, GID: peer.GID}}
	asks := r.Do == admin.TransactStatus || r.Do == admin.TransactCancel
	does := r.Do == admin.TransactRename || r.Do == admin.TransactLink
	if does {
		n.transactStop.Store(0)
		n.transactTrying.Store(r.Number)
		defer n.transactTrying.Store(0)
	}
	for {
		// Between two tries of a rename the service does not know its number, but the rename may still be done. Both looks are needed, as it can end
		// or begin during the question.
		tried := n.transactTrying.Load() == r.Number
		got, again, err := t.once(ctx)
		if tried = tried || n.transactTrying.Load() == r.Number; asks && tried && err == nil && got.State == admin.TransactionRefused && !got.Claimed {
			got = t.is(admin.TransactionPending, "")
			if again = r.Do == admin.TransactCancel; again {
				n.transactStop.Store(r.Number) // the rename ends with its next refusal, and then the answer is final
			}
		}
		if does && again && got.State == admin.TransactionRefused && n.transactStop.Load() == r.Number {
			return t.is(admin.TransactionRefused, transactReasons[fsapi.AbortRequested]), nil
		}
		if err != nil || !again {
			return got, err
		}
		select {
		case <-ctx.Done():
			return got, nil
		case <-time.After(transactPause):
		}
	}
}

type transactAsk struct {
	node *Node
	r    admin.TransactionRequest
	cred fsapi.Cred
}

func (t *transactAsk) is(state, reason string) admin.Transaction {
	return admin.Transaction{Number: t.r.Number, State: state, Reason: reason}
}

// notNow is the answer while nothing can be asked. It never says that nothing was done: an earlier run of the same command may have done it.
func (t *transactAsk) notNow() admin.Transaction {
	return t.is(admin.TransactionUnknown, transactDoubts[fsapi.MissingAuthority])
}

// once asks one time. Again: it may be another answer later.
func (t *transactAsk) once(ctx context.Context) (got admin.Transaction, again bool, err error) {
	service, view, session, generation, err := t.node.transactService()
	if err != nil {
		return t.notNow(), true, nil
	}
	if had := t.r.Generation; had != generation.String() && (had != "" || session.Nonce == generation) {
		// The number is of a history that ended, or nobody said of which. What became of it there is not known here, and it may be in the files.
		got = t.is(admin.TransactionUnknown, admin.TransactionRolledBack)
		got.Generation = generation.String()
		return got, false, nil
	}
	register, err := fsapi.NewSessionRequest(session, t.cred)
	if err != nil {
		return got, false, err
	}
	s, err := service.RegisterSession(register).Wait(ctx)
	switch {
	case err != nil:
		return t.notNow(), false, nil
	case s.State == fsapi.SessionRejected: // this history has no such session, so nobody ever asked for one of its numbers
		return t.is(admin.TransactionRefused, transactReasons[s.Code]), s.Code == fsapi.AuthorityUnavailable, nil
	case s.State != fsapi.SessionReady:
		return t.notNow(), true, nil
	}
	// The floor only rises, so a number that was once let through is never too far later.
	if t.r.Do != admin.TransactStatus && t.r.Do != admin.TransactCancel && t.r.Number > s.RetiredThrough && t.r.Number-s.RetiredThrough > transactAhead {
		return t.is(admin.TransactionRefused, "number_too_far"), false, nil
	}
	switch t.r.Do {
	case admin.TransactRename, admin.TransactLink:
		request, err := t.request(session, view)
		if err != nil {
			return got, false, err
		}
		return t.outcome(service.Execute(request).Wait(ctx))
	case admin.TransactRetire:
		request, err := fsapi.NewRetirementRequest(register, t.r.Number, false)
		if err != nil {
			return got, false, err
		}
		return t.retired(service.RetireSession(request).Wait(ctx))
	}
	identity, err := fsapi.NewIdentityRequest(register, t.r.Number)
	if err != nil {
		return got, false, err
	}
	if t.r.Do == admin.TransactCancel {
		return t.outcome(service.Cancel(identity).Wait(ctx))
	}
	got, _, err = t.outcome(service.GetStatus(identity).Wait(ctx))
	return got, false, err
}

// transactService is the service of the installed authority with the view and the session of the command, and the recovery generation. That is the
// nonce of the session if the volume went back to a snapshot set.
func (n *Node) transactService() (_ fsapi.TransactionService, view fsapi.UUID, session fsapi.SessionID, generation fsapi.UUID, _ error) {
	service, err := n.Transactions()
	if err != nil {
		return nil, view, session, generation, err
	}
	n.repl.mu.Lock()
	defer n.repl.mu.Unlock()
	a := n.repl.authority
	if a == nil || len(a.Volumes) != 1 {
		return nil, view, session, generation, ErrNotReady
	}
	nonce := a.Volumes[0].Volume
	if wentBack(*a) {
		nonce = a.RecoveryGeneration
	}
	return service, n.repl.roles.cfg.PermissionView, transactSession(a.Cluster, a.Volumes[0].Volume, nonce), a.RecoveryGeneration, nil
}

func (t *transactAsk) request(session fsapi.SessionID, view fsapi.UUID) (fsapi.ExecuteRequest, error) {
	from, err := admin.TransactionPath(t.r.From)
	if err != nil {
		return fsapi.ExecuteRequest{}, err
	}
	to, err := admin.TransactionPath(t.r.To)
	if err != nil {
		return fsapi.ExecuteRequest{}, err
	}
	at := func(path []string) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: session.Anchor, View: view, Components: path}
	}
	spec := fsapi.TransactionSpec{Version: fsapi.TransactionVersion, ID: fsapi.TransactionID{Session: session, Number: t.r.Number}, Operation: fsapi.Rename,
		Source: at(from), Destination: at(to), Replacement: fsapi.NoReplace}
	if t.r.Do == admin.TransactLink {
		spec.Operation = fsapi.Link
	} else if t.r.Replace {
		spec.Replacement = fsapi.Replace
	}
	original, err := fsapi.NewOriginalRequest(spec)
	if err != nil {
		return fsapi.ExecuteRequest{}, err
	}
	return fsapi.NewExecuteRequest(original, t.cred)
}

// outcome puts the service's word into that of the command. A wait that ended says nothing about the transaction.
func (t *transactAsk) outcome(out fsapi.TransactionOutcome, wait error) (admin.Transaction, bool, error) {
	if wait != nil {
		return t.is(admin.TransactionUnknown, transactDoubts[fsapi.DecisionUnresolved]), false, nil
	}
	got := t.is("", "")
	got.Claimed = out.Claimed
	switch out.State {
	case fsapi.Committed:
		got.State, got.Object = admin.TransactionCommitted, out.Result.Object.Allocation.String()
	case fsapi.Rejected:
		got.State, got.Reason = admin.TransactionRefused, transactReasons[out.Code]
		return got, !out.Claimed && out.Code == fsapi.AuthorityUnavailable, nil
	case fsapi.Aborted:
		got.State, got.Reason = admin.TransactionAborted, transactReasons[out.Code]
	case fsapi.RetiredID:
		got.State = admin.TransactionRetired
	case fsapi.Pending:
		got.State = admin.TransactionPending
		return got, true, nil
	default:
		got.State, got.Reason = admin.TransactionUnknown, transactDoubts[out.Uncertainty]
		return got, true, nil
	}
	return got, false, nil
}

func (t *transactAsk) retired(out fsapi.SessionOutcome, wait error) (admin.Transaction, bool, error) {
	if wait != nil {
		return t.is(admin.TransactionUnknown, transactDoubts[fsapi.DecisionUnresolved]), false, nil
	}
	got := t.is(admin.TransactionPending, "")
	got.RetiredThrough = out.RetiredThrough
	switch out.State {
	case fsapi.SessionReady, fsapi.SessionClosed:
		got.State = admin.TransactionRetired
		if out.RetiredThrough < t.r.Number {
			got.State = admin.TransactionPending
			return got, true, nil
		}
		return got, false, nil
	case fsapi.SessionRejected:
		got.State, got.Reason = admin.TransactionRefused, transactReasons[out.Code]
		return got, out.Code == fsapi.AuthorityUnavailable, nil
	case fsapi.SessionIndeterminate:
		got.State, got.Reason = admin.TransactionUnknown, transactDoubts[out.Uncertainty]
	}
	return got, true, nil
}
