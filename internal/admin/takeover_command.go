package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"
)

// takeover-start and takeover-end (task ad5, T9, slice 9e; docs/spec/Takeover/18-building-the-controller.md, "9e"):
// an operator begins an attempt at this node, or gives it up. etcd-accept (docs/spec/Takeover/08-rc01-close-and-notes.md,
// "The way back after a restored etcd") says to the etcd gate of this node which etcd is the right one. Without Config.TakeoverCommand, the default, they are
// requests like any unknown one. They are Control-level operations, each with its lines in the audit.

const (
	OpTakeoverStart  = "takeover-start"
	OpTakeoverEnd    = "takeover-end"
	OpEtcdAccept     = "etcd-accept"
	OpTakeoverBase   = "takeover-base"   // docs/spec/Takeover/21-a-node-that-comes-back.md, "The base"
	OpTakeoverFloors = "takeover-floors" // docs/spec/Takeover/19-the-successor.md, "The keys of a whole takeover"
)

// TakeoverCommandTime is the longest that a command takes. A start asks two nodes and etcd, and each of them has its
// minute; takeoverAnswer of it is kept to say what is known at its end.
const (
	TakeoverCommandTime = 4 * time.Minute
	takeoverAnswer      = 10 * time.Second
	maxTakeoverNames    = 64 // in each list of a request
)

// TakeoverRequest is what the operator names. Attempt is only for an end; LostNode, Authority, Supersede,
// OnB, Cold, Recorded, OwnerStays, Admit and CopyTo are only for a start, NodeGone for that and, with one node, for the floors, Etcd (its ID, 16 hexadecimal digits) and Revision only for an accept, NewGuests only for the floors, NewDisk only for the base. ExpectedNode has to be the node that is asked.
type TakeoverRequest struct {
	Version      int      `json:"version"`
	Operation    string   `json:"operation"`
	ExpectedNode string   `json:"expected_node"`
	Volume       string   `json:"volume"`
	Attempt      string   `json:"attempt,omitempty"`
	LostNode     string   `json:"lost_node,omitempty"`
	Authority    string   `json:"authority,omitempty"`
	Supersede    []string `json:"supersede,omitempty"`
	NodeGone     []string `json:"node_gone,omitempty"`
	OnB          bool     `json:"on_b,omitempty"`
	Cold         bool     `json:"cold,omitempty"`
	Etcd         string   `json:"etcd,omitempty"`
	Revision     int64    `json:"revision,omitempty"`
	NewGuests    bool     `json:"new_guests,omitempty"`
	Recorded     bool     `json:"stops_recorded,omitempty"`
	OwnerStays   bool     `json:"owner_stays,omitempty"`
	Admit        string   `json:"admit,omitempty"`
	CopyTo       string   `json:"copy_to,omitempty"`
	NewDisk      bool     `json:"new_disk,omitempty"`
}

// TakeoverReply is what became of a command. With Refused nothing was written and nobody was asked for a step. A start that
// is answered with an Attempt has only begun it: Controller of the status says how it goes on.
type TakeoverReply struct {
	Note       string              `json:"note"`
	Node       string              `json:"node"`
	Attempt    string              `json:"attempt,omitempty"`
	Refused    []PlanLine          `json:"refused,omitempty"`
	Files      []string            `json:"files,omitempty"` // that takeover-base has for the node that comes back
	Controller *TakeoverController `json:"controller,omitempty"`
}

// TakeoverAudit is what a command named, in its lines of the audit.
type TakeoverAudit struct {
	Volume     string   `json:"volume"`
	Attempt    string   `json:"attempt,omitempty"`
	LostNode   string   `json:"lost_node,omitempty"`
	Authority  string   `json:"authority,omitempty"`
	Supersede  []string `json:"supersede,omitempty"`
	NodeGone   []string `json:"node_gone,omitempty"`
	OnB        bool     `json:"on_b,omitempty"`
	Cold       bool     `json:"cold,omitempty"`
	Etcd       string   `json:"etcd,omitempty"`
	Revision   int64    `json:"revision,omitempty"`
	NewGuests  bool     `json:"new_guests,omitempty"`
	Recorded   bool     `json:"stops_recorded,omitempty"`
	OwnerStays bool     `json:"owner_stays,omitempty"`
	Admit      string   `json:"admit,omitempty"`
	CopyTo     string   `json:"copy_to,omitempty"`
	NewDisk    bool     `json:"new_disk,omitempty"`
}

// TakeoverHook carries a command out. It calls audit with "requested" before it does anything, which it leaves if that
// fails, and at the end with "applied", "rejected" (nothing was done) or "uncertain". It has to return soon after the end of ctx,
// also if a disk hangs, that of the audit included.
type TakeoverHook func(ctx context.Context, r TakeoverRequest, audit func(ctx context.Context, outcome string) error) (TakeoverReply, error)

// serveTakeoverCommand answers raw if it names one of the operations and the hook is set. The end of the connection does not
// end the command: whoever gave it finds in the status what became of it.
func (s *Server) serveTakeoverCommand(c *net.UnixConn, peer Peer, raw []byte) bool {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.TakeoverCommand == nil || json.Unmarshal(raw, &head) != nil || !slices.Contains([]string{OpTakeoverStart, OpTakeoverEnd, OpEtcdAccept, OpTakeoverFloors, OpTakeoverBase}, head.Operation) {
		return false
	}
	if c.SetDeadline(time.Now().Add(TakeoverCommandTime)) != nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), TakeoverCommandTime-takeoverAnswer)
	defer cancel()
	response := s.takeoverCommand(ctx, peer, raw)
	if c.SetDeadline(time.Now().Add(ioTimeout)) != nil { // whoever does not read holds up no end
		return true
	}
	if err := writeFrameLimit(c, response, maxPlanFrame); err != nil {
		_ = writeFrame(c, Response{Version: protocolVersion, Error: "the answer exceeds the admin bound; the status shows what became of the command"})
	}
	return true
}

func (s *Server) takeoverCommand(ctx context.Context, peer Peer, raw []byte) Response {
	response := Response{Version: protocolVersion}
	r, err := decodeTakeover(raw)
	if err != nil {
		response.Error = "invalid request"
		return response
	}
	audit := func(ctx context.Context, outcome string) error { return s.auditTakeover(ctx, peer, r, outcome) }
	if !s.authorized(peer, Control) || r.ExpectedNode != s.config.NodeID {
		short, cancel := context.WithTimeout(ctx, ioTimeout)
		defer cancel()
		response.Error = "control denied or unsupported"
		if err := audit(short, "denied"); err != nil {
			response.Error = "audit unavailable; control denied"
		}
		return response
	}
	reply, err := s.config.TakeoverCommand(ctx, r, audit)
	if err != nil {
		response.Error = r.Operation + ": " + err.Error()
		return response
	}
	response.TakeoverCommand = &reply
	return response
}

// decodeTakeover admits no other key, also in another spelling, and no field of the other operation: an option that would
// do nothing is no option.
func decodeTakeover(raw []byte) (r TakeoverRequest, err error) {
	keys, err := StrictJSONKeys(raw, maxFrame, &r)
	if err != nil {
		return r, err
	}
	exact := []string{"version", "operation", "expected_node", "volume"}
	need := []string{r.ExpectedNode, r.Volume}
	switch r.Operation {
	case OpTakeoverStart:
		exact = append(exact, "lost_node", "authority", "supersede", "node_gone", "on_b", "cold", "stops_recorded", "owner_stays", "admit", "copy_to")
		need = append(need, r.LostNode, r.Authority)
		for _, node := range []string{r.Admit, r.CopyTo} {
			if node != "" {
				need = append(need, node)
			}
		}
	case OpEtcdAccept:
		exact, need = append(exact, "etcd", "revision"), append(need, r.Etcd)
		if r.Revision <= 0 {
			return r, errors.New("etcd-accept without a revision")
		}
	case OpTakeoverFloors:
		exact = append(exact, "new_guests", "node_gone")
		if len(r.NodeGone) > 1 {
			return r, errors.New("takeover-floors with more than one node that is gone")
		}
	case OpTakeoverBase:
		exact = append(exact, "new_disk")
	default:
		exact, need = append(exact, "attempt"), append(need, r.Attempt)
	}
	other := func(k string) bool { return !slices.Contains(exact, k) }
	bad := func(v string) bool { return v == "" || !validTarget(v) }
	names := slices.Concat(need, r.Supersede, r.NodeGone)
	if slices.ContainsFunc(keys, other) || r.Version != protocolVersion || slices.ContainsFunc(names, bad) || max(len(r.Supersede), len(r.NodeGone)) > maxTakeoverNames {
		return r, errors.New("invalid takeover command")
	}
	return r, nil
}

func (s *Server) auditTakeover(ctx context.Context, p Peer, r TakeoverRequest, outcome string) error {
	return s.config.Audit(ctx, Event{Time: time.Now().UTC(), Peer: p, NodeID: s.config.NodeID, VolumeID: s.config.VolumeID, Generation: s.config.Generation, Operation: r.Operation, Outcome: outcome, ExpectedNode: r.ExpectedNode,
		Takeover: &TakeoverAudit{Volume: r.Volume, Attempt: r.Attempt, LostNode: r.LostNode, Authority: r.Authority, Supersede: r.Supersede, NodeGone: r.NodeGone, OnB: r.OnB, Cold: r.Cold, Etcd: r.Etcd, Revision: r.Revision, NewGuests: r.NewGuests, Recorded: r.Recorded, OwnerStays: r.OwnerStays, Admit: r.Admit, CopyTo: r.CopyTo, NewDisk: r.NewDisk}})
}

// ErrTakeoverUnknown: the command was sent, and no answer came. It may have done all that it was to do.
var ErrTakeoverUnknown = errors.New("nobody knows what the command did; the status of the daemon shows it (replication-lag, takeover.controller)")

// CallTakeoverCommand gives the daemon at the private socket path a command, after the same server checks as Call.
func CallTakeoverCommand(ctx context.Context, path string, r TakeoverRequest) (TakeoverReply, error) {
	r.Version = protocolVersion
	c, err := dialPrivate(ctx, path, 0)
	if err != nil {
		return TakeoverReply{}, err
	}
	defer func() { _ = c.Close() }()
	if err := c.SetDeadline(time.Now().Add(TakeoverCommandTime)); err != nil {
		return TakeoverReply{}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err := writeFrame(c, r); err != nil {
		return TakeoverReply{}, fmt.Errorf("%w: %w", ErrTakeoverUnknown, err)
	}
	raw, err := readFrameLimit(c, maxPlanFrame)
	if err != nil {
		return TakeoverReply{}, fmt.Errorf("%w: %w", ErrTakeoverUnknown, err)
	}
	var response Response
	if err := json.Unmarshal(raw, &response); err != nil {
		return TakeoverReply{}, fmt.Errorf("%w: %w", ErrTakeoverUnknown, err)
	}
	switch {
	case response.Version != protocolVersion:
		return TakeoverReply{}, errors.New("unsupported admin response")
	case response.Error != "":
		return TakeoverReply{}, errors.New(response.Error)
	case response.TakeoverCommand == nil:
		return TakeoverReply{}, errors.New("admin answer without what became of the command")
	}
	return *response.TakeoverCommand, nil
}
