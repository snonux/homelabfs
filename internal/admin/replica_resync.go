package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// Serving replica-resync (task hb5; docs/spec/Checkpoints.md, "Ask a replica to resync"). Off by default: only a server whose Config.RequestResync is set
// dispatches it. It is Control-level like csi-refused-end, for the daemon's UID only, since A
// writes a durable order. The server owns authorization, the volume, the audit and the time
// limit; the hook decides whether this node is A, and whether there is such a replica and a
// checkpoint for it.

// OpReplicaResync asks A to have a replica fetch A's newest checkpoint.
const OpReplicaResync = "replica-resync"

// resyncTimeout replaces ioTimeout for the hook. Before it writes the order A reads a whole
// checkpoint from its disk, and may wait for a step of the catch-up that reads one too.
const resyncTimeout = 2 * time.Minute

// resyncAnswerTime is how long the caller waits: the hook, both audit events and the answer.
const resyncAnswerTime = resyncTimeout + 3*ioTimeout

var errResyncBusy = errors.New("busy: another replica-resync runs on this node; ask again")

// ReplicaResyncRequest needs every field. Replica is the UUID of a node.
type ReplicaResyncRequest struct {
	Version   int    `json:"version"`
	Operation string `json:"operation"`
	Volume    string `json:"volume"`
	Replica   string `json:"replica"`
}

// ReplicaResync is the order in A's journal: its serial in the policies of this replica and
// its frame there. Already: it was there before, and nothing was written.
type ReplicaResync struct {
	Replica        string `json:"replica"`
	Checkpoint     string `json:"checkpoint"`
	PolicySerial   uint64 `json:"policy_serial"`
	PolicySequence uint64 `json:"policy_sequence"`
	Already        bool   `json:"already"`
}

// ReplicaResyncAudit is what an audit event of the operation adds. The order is there only
// once A has written it, or found it.
type ReplicaResyncAudit struct {
	Replica        string `json:"replica"`
	Checkpoint     string `json:"checkpoint,omitempty"`
	PolicySerial   uint64 `json:"policy_serial,omitempty"`
	PolicySequence uint64 `json:"policy_sequence,omitempty"`
}

// answers says why a is no answer to r, or nil. Both ends ask it.
func (a ReplicaResync) answers(r ReplicaResyncRequest) error {
	switch {
	case a.Replica != r.Replica:
		return fmt.Errorf("the order is for replica %q, not for %s", a.Replica, r.Replica)
	case checkHash(a.Checkpoint) != nil || a.PolicySerial == 0 || a.PolicySequence == 0:
		return errors.New("the order has no checkpoint, serial or sequence")
	}
	return nil
}

func decodeReplicaResync(raw []byte) (ReplicaResyncRequest, error) {
	var r ReplicaResyncRequest
	keys, err := StrictJSONKeys(raw, maxFrame, &r)
	if err != nil {
		return r, err
	}
	if strings.Join(keys, " ") != "operation replica version volume" || r.Version != protocolVersion || r.Operation != OpReplicaResync {
		return r, errors.New("admin: replica-resync needs exactly version, operation, volume and replica")
	}
	return r, errors.Join(checkUUID(r.Volume), checkUUID(r.Replica))
}

// serveResync answers raw if it names the operation and the hook is set.
func (s *Server) serveResync(c *net.UnixConn, peer Peer, raw []byte) bool {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.RequestResync == nil || json.Unmarshal(raw, &head) != nil || head.Operation != OpReplicaResync {
		return false
	}
	response := Response{Version: protocolVersion}
	if r, err := decodeReplicaResync(raw); err != nil {
		response.Error = "invalid request"
	} else {
		response = s.requestResync(peer, r)
	}
	answerLate(c, response)
	return true
}

// requestResync brackets the effect between its audit events, like endRefused. It does not
// hold s.control, which would keep every denied request waiting for minutes: a second request
// is refused at once instead, so the events of two never mix.
func (s *Server) requestResync(peer Peer, r ReplicaResyncRequest) Response {
	ctx, cancel := context.WithTimeout(s.inspectCtx, resyncTimeout)
	defer cancel()
	response := Response{Version: protocolVersion}
	audit := func(outcome string, about ReplicaResyncAudit) error {
		// The record does not depend on the request's time.
		return s.config.Audit(context.WithoutCancel(ctx), Event{Time: time.Now().UTC(), Peer: peer, NodeID: s.config.NodeID, VolumeID: s.config.VolumeID, Generation: s.config.Generation,
			Operation: OpReplicaResync, Outcome: outcome, ExpectedVolume: r.Volume, ReplicaResync: &about})
	}
	outcome, denial := "denied", "control denied or unsupported"
	if s.authorized(peer, Control) && r.Volume == s.config.VolumeID {
		if s.resyncing.TryLock() {
			defer s.resyncing.Unlock()
			outcome = "requested"
		} else {
			denial = errResyncBusy.Error()
		}
	}
	if err := audit(outcome, ReplicaResyncAudit{Replica: r.Replica}); err != nil {
		response.Error = "audit unavailable; control denied"
		return response
	}
	if outcome == "denied" {
		response.Error = denial
		return response
	}
	got, err := s.config.RequestResync(ctx, r.Volume, r.Replica)
	outcome, err = resyncOutcome(ctx, r, got, err)
	about := ReplicaResyncAudit{Replica: r.Replica}
	if err != nil {
		response.Error = clip("replica resync: "+err.Error(), maxInspectError)
	} else {
		about.Checkpoint, about.PolicySerial, about.PolicySequence = got.Checkpoint, got.PolicySerial, got.PolicySequence
		response.ReplicaResync = &got
	}
	if err := audit(outcome, about); err != nil {
		response.Error, response.ReplicaResync = ErrUncertain.Error()+" (audit completion failed; inspect the audit log first)", nil
	}
	return response
}

// ErrNotOrdered is what an error of NotOrdered is. Its text shows nowhere.
var ErrNotOrdered = errors.New("no order was written")

// NotOrdered marks an error of the hook that came before it began to write the order. The text
// stays as it is.
func NotOrdered(err error) error { return notOrdered{err} }

type notOrdered struct{ error }

func (e notOrdered) Unwrap() error        { return e.error }
func (e notOrdered) Is(target error) bool { return target == ErrNotOrdered }

// resyncOutcome names the end of the hook for the audit. An error at the end of the time, unless it
// is ErrNotOrdered, or an answer that is none, does not say whether the order was written.
func resyncOutcome(ctx context.Context, r ReplicaResyncRequest, got ReplicaResync, err error) (string, error) {
	unknown := errors.Is(err, ErrUncertain) || ctx.Err() != nil && !errors.Is(err, ErrNotOrdered)
	if err == nil {
		err = got.answers(r)
		unknown = err != nil
	}
	switch {
	case err != nil && unknown:
		if !errors.Is(err, ErrUncertain) {
			err = fmt.Errorf("%w (%w)", ErrUncertain, err)
		}
		return "uncertain", err
	case err != nil:
		return "rejected", err
	case got.Already:
		return "unchanged", nil
	}
	return "applied", nil
}

// CallReplicaResync sends the request to the private socket after the same server checks as
// Call. With an error the answer is empty. ErrUncertain: the order may have been written, and
// asking again is safe.
func CallReplicaResync(ctx context.Context, path string, r ReplicaResyncRequest) (ReplicaResync, error) {
	r.Version, r.Operation = protocolVersion, OpReplicaResync
	if raw, err := json.Marshal(r); err != nil {
		return ReplicaResync{}, err
	} else if _, err := decodeReplicaResync(raw); err != nil {
		return ReplicaResync{}, err
	}
	response, err := exchangeWithin(ctx, path, r, 0, resyncAnswerTime)
	if err == nil && response.ReplicaResync == nil {
		err = fmt.Errorf("%w: it names no order", ErrNoAnswer)
	}
	if err == nil {
		err = response.ReplicaResync.answers(r)
	}
	if errors.Is(err, ErrNoAnswer) {
		return ReplicaResync{}, fmt.Errorf("%w (%w)", ErrUncertain, err)
	}
	if err != nil {
		return ReplicaResync{}, err
	}
	return *response.ReplicaResync, nil
}
