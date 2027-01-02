package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
	"unicode/utf8"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Serving transaction (r15; docs/spec/Transactions/21-the-command.md). Off by default: only a server whose Config.Transact is set dispatches it.
// It is Control-level, for the daemon's UID only. The server owns authorization, the volume, the audit and the time limit; the hook decides whether
// this node is A, and gives the outcome that the transaction service has for the number.

// OpTransaction asks A for one transaction, or what became of one.
const OpTransaction = "transaction"

const (
	// TransactTimeout replaces ioTimeout for the hook. A view that is full takes about a second until the next start gives it room.
	TransactTimeout = 30 * time.Second
	// transactAnswerTime is how long the caller waits: the hook, both audit events and the answer.
	transactAnswerTime = TransactTimeout + 3*ioTimeout
	// maxTransactionPath bounds each path in bytes, so that a request fits into a frame however JSON writes it.
	maxTransactionPath = 1024
)

// transactAudit is how much of the audit log the operation may fill: a full one ends every audited control of the daemon, a takeover too.
const transactAudit = maxAuditBytes / 4 * 3

var errTransactAudit = errors.New("the audit log is three quarters full, and the rest is for other controls: stop the daemon, move the log away, and start it again; nothing was asked")

var errTransactBusy = errors.New("busy: another transaction of the command runs on this node; ask again")

// What a TransactionRequest can want.
const (
	TransactRename = "rename"
	TransactLink   = "link"
	TransactStatus = "status"
	TransactCancel = "cancel"
	// TransactRetire gives up all numbers up to Number, which makes room for new ones.
	TransactRetire = "retire"
)

// TransactionRequest names a transaction by its number, which the caller chooses and nobody else may use: all requests of the command on a volume
// belong to one session, as a volume has room for 16 of those in its whole life. The same request again has the same outcome. From and To are only there for a rename or a link: paths from the root of the volume. Replace is only there for a rename.
// Generation is the recovery generation that the number is of. It has to be there once the volume went back to a snapshot set, and then the numbers
// begin again at 1: without it a command from before would be done a second time.
type TransactionRequest struct {
	Version   int    `json:"version"`
	Operation string `json:"operation"`
	Volume    string `json:"volume"`
	Number    uint64 `json:"number"`
	Do        string `json:"do"`
	From      string `json:"from,omitempty"`
	To        string `json:"to,omitempty"`
	Replace   bool   `json:"replace,omitempty"`

	Generation string `json:"generation,omitempty"`
}

// The states of a Transaction. TransactionRefused did nothing. With Claimed it never will under this number; without, the number is as good as
// never asked, and the same request may go later. TransactionUnknown may still come about, or did.
const (
	TransactionCommitted = "committed"
	TransactionRefused   = "refused"
	TransactionAborted   = "aborted"
	TransactionPending   = "pending"
	TransactionUnknown   = "unknown"
	// TransactionRetired: the number was given up, so nobody says any more what became of it. It is the answer to retire too.
	TransactionRetired = "retired"
)

// TransactionRolledBack is the reason of an unknown one that is not of the present recovery generation, which Transaction.Generation names: the volume
// went back to a snapshot set since, or may have. Nothing was asked or done.
const TransactionRolledBack = "rolled_back"

// Transaction is the outcome under a number. Reason is there for refused, aborted and unknown. Claimed: the number is used for good, by this
// request or, with the reason number_taken, by another one.
// Object is the file or directory that a committed one moved or linked.
type Transaction struct {
	Number         uint64 `json:"number"`
	State          string `json:"state"`
	Reason         string `json:"reason,omitempty"`
	Claimed        bool   `json:"claimed"`
	Object         string `json:"object,omitempty"`
	RetiredThrough uint64 `json:"retired_through,omitempty"`
	Generation     string `json:"generation,omitempty"` // only with TransactionRolledBack
}

// TransactionAudit is what an audit event of the operation adds. State is only there behind the hook.
type TransactionAudit struct {
	Number  uint64 `json:"number"`
	Do      string `json:"do"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Replace bool   `json:"replace,omitempty"`
	State   string `json:"state,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// answers says why a is no answer to r, or nil. Both ends ask it.
func (a Transaction) answers(r TransactionRequest) error {
	switch {
	case a.Number != r.Number:
		return errors.New("the answer is about another transaction")
	case (a.Generation != "") != (a.State == TransactionUnknown && a.Reason == TransactionRolledBack):
		return errors.New("a recovery generation without that reason, or the reason without one")
	case checkEnum("state", a.State, []string{TransactionCommitted, TransactionRefused, TransactionAborted, TransactionPending, TransactionUnknown, TransactionRetired}) != nil:
		return fmt.Errorf("the state %q is not known here", a.State)
	case r.Do == TransactRetire && a.State == TransactionRetired && a.RetiredThrough < r.Number:
		return errors.New("the numbers were not given up")
	case r.Do == TransactRetire && (a.State == TransactionCommitted || a.State == TransactionAborted):
		return fmt.Errorf("the state %q does not answer %s", a.State, r.Do)
	}
	return nil
}

func decodeTransaction(raw []byte) (TransactionRequest, error) {
	var r TransactionRequest
	keys, err := StrictJSONKeys(raw, maxFrame, &r)
	if err != nil {
		return r, err
	}
	wants := "do number operation version volume"
	switch r.Do {
	case TransactRename, TransactLink:
		wants = "do from number operation to version volume"
		if r.Replace { // false is not written
			wants = "do from number operation replace to version volume"
		}
	case TransactStatus, TransactCancel, TransactRetire:
	default:
		return r, fmt.Errorf("admin: a transaction cannot do %q", r.Do)
	}
	if r.Generation != "" {
		wants = strings.Replace(wants, "number", "generation number", 1)
		if err := checkUUID(r.Generation); err != nil {
			return r, err
		}
	}
	if strings.Join(keys, " ") != wants || r.Version != protocolVersion || r.Operation != OpTransaction || r.Replace && r.Do != TransactRename {
		return r, fmt.Errorf("admin: transaction to %s needs exactly %s", r.Do, strings.ReplaceAll(wants, " ", ", "))
	}
	if r.Number == 0 {
		return r, errors.New("admin: the numbers of transactions begin at 1")
	}
	if err := checkUUID(r.Volume); err != nil || r.From == "" && r.To == "" {
		return r, err
	}
	_, from := TransactionPath(r.From)
	_, to := TransactionPath(r.To)
	return r, errors.Join(from, to)
}

// TransactionPath is the components of a path from the root of the volume.
func TransactionPath(path string) ([]string, error) {
	switch {
	case !strings.HasPrefix(path, "/") || path == "/":
		return nil, fmt.Errorf("admin: %q is no path from the root of the volume, as /directory/file", path)
	case len(path) > maxTransactionPath:
		return nil, fmt.Errorf("admin: a path of a transaction has at most %d bytes here", maxTransactionPath)
	case !utf8.ValidString(path):
		return nil, fmt.Errorf("admin: %q is not UTF-8, which this command cannot send", path)
	}
	components := strings.Split(path[1:], "/")
	if len(components) > fsapi.MaxPathComponents {
		return nil, fmt.Errorf("admin: a path of a transaction has at most %d components", fsapi.MaxPathComponents)
	}
	for _, c := range components {
		if c == "" || c == "." || c == ".." || len(c) > fsapi.MaxNameBytes || strings.ContainsRune(c, 0) {
			return nil, fmt.Errorf("admin: %q has a component %q", path, c)
		}
	}
	return components, nil
}

// serveTransaction answers raw if it names the operation and the hook is set.
func (s *Server) serveTransaction(c *net.UnixConn, peer Peer, raw []byte) bool {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.Transact == nil || json.Unmarshal(raw, &head) != nil || head.Operation != OpTransaction {
		return false
	}
	response := Response{Version: protocolVersion}
	if r, err := decodeTransaction(raw); err != nil {
		response.Error = "invalid request"
	} else {
		response = s.transact(peer, r)
	}
	answerLate(c, response)
	return true
}

// transact brackets the effect between its audit events, like requestResync. One rename, link or retire runs at a time, and beside it one
// status or cancel, as a cancel is for one that still runs.
func (s *Server) transact(peer Peer, r TransactionRequest) Response {
	ctx, cancel := context.WithTimeout(s.inspectCtx, TransactTimeout)
	defer cancel()
	response := Response{Version: protocolVersion}
	audit := func(outcome string, got Transaction) error {
		// The record does not depend on the request's time.
		return s.config.Audit(context.WithoutCancel(ctx), Event{Time: time.Now().UTC(), Peer: peer, NodeID: s.config.NodeID, VolumeID: s.config.VolumeID, Generation: s.config.Generation,
			Operation: OpTransaction, Outcome: outcome, ExpectedVolume: r.Volume,
			Transaction: &TransactionAudit{Number: r.Number, Do: r.Do, From: r.From, To: r.To, Replace: r.Replace, State: got.State, Reason: got.Reason}})
	}
	outcome, denial := "denied", "control denied or unsupported"
	if s.authorized(peer, Control) && r.Volume == s.config.VolumeID {
		turn := &s.transacting
		if r.Do == TransactStatus || r.Do == TransactCancel {
			turn = &s.transactAsking
		}
		if turn.TryLock() {
			defer turn.Unlock()
			outcome = "requested"
		} else {
			denial = errTransactBusy.Error()
		}
	}
	if err := audit(outcome, Transaction{}); err != nil {
		response.Error = "audit unavailable; control denied"
		if errors.Is(err, errTransactAudit) {
			response.Error = "transaction: " + err.Error()
		}
		return response
	}
	if outcome == "denied" {
		response.Error = denial
		return response
	}
	got, err := s.config.Transact(ctx, peer, r)
	if err == nil {
		if wrong := got.answers(r); wrong != nil {
			got, err = Transaction{}, fmt.Errorf("%w (%w)", ErrUncertain, wrong)
		}
	}
	if err != nil {
		got = Transaction{}
		response.Error = clip("transaction: "+err.Error(), maxInspectError)
	} else {
		response.Transaction = &got
	}
	if err := audit(transactOutcome(r.Do, got, err), got); err != nil {
		response.Error, response.Transaction = ErrUncertain.Error()+" (audit completion failed; inspect the audit log first)", nil
	}
	return response
}

// transactOutcome names the end of the hook for the audit. An error is one from before anything was asked, unless it is ErrUncertain.
func transactOutcome(do string, got Transaction, err error) string {
	switch {
	case errors.Is(err, ErrUncertain) || got.State == TransactionPending || got.State == TransactionUnknown:
		return "uncertain"
	case err != nil:
		return "rejected"
	case do == TransactStatus || do == TransactCancel && got.State != TransactionAborted || do != TransactRetire && got.State == TransactionRetired:
		return "unchanged"
	case got.State == TransactionRefused || got.State == TransactionAborted && do != TransactCancel:
		return "rejected"
	}
	return "applied"
}

// CallTransaction sends the request to the private socket after the same server checks as Call. With an error the answer is empty.
// ErrUncertain: the transaction may have been done, and the same request again tells.
func CallTransaction(ctx context.Context, path string, r TransactionRequest) (Transaction, error) {
	r.Version, r.Operation = protocolVersion, OpTransaction
	for _, p := range []string{r.From, r.To} { // JSON would write other bytes in their place
		if !utf8.ValidString(p) {
			_, err := TransactionPath("/" + p)
			return Transaction{}, err
		}
	}
	if raw, err := json.Marshal(r); err != nil {
		return Transaction{}, err
	} else if _, err := decodeTransaction(raw); err != nil {
		return Transaction{}, err
	}
	response, err := exchangeWithin(ctx, path, r, 0, transactAnswerTime)
	if err == nil && response.Transaction == nil {
		err = fmt.Errorf("%w: it names no transaction", ErrNoAnswer)
	}
	if err == nil {
		if wrong := response.Transaction.answers(r); wrong != nil {
			err = fmt.Errorf("%w: %w", ErrNoAnswer, wrong)
		}
	}
	if errors.Is(err, ErrNoAnswer) {
		return Transaction{}, fmt.Errorf("%w (%w)", ErrUncertain, err)
	}
	if err != nil {
		return Transaction{}, err
	}
	return *response.Transaction, nil
}
