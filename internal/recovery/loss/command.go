package loss

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Command is the admin side of accept-loss as the spec's audit rules define
// it (Takeover.md, "Audit"). It is not wired into the admin1.0 server, which
// still denies every loss operation (W2 serves them); the simulator drives it
// directly. Peers are the kernel-observed credentials only.
type Command struct {
	NodeID    string
	DaemonUID uint32
	Authorize func(admin.Peer, admin.Level) bool
	// Audit durably appends one canonical admin.LossEvent line.
	Audit   func(ctx context.Context, line []byte) error
	Now     func() time.Time
	Nonce   func() [32]byte
	Report  func(ctx context.Context) ([]byte, error) // current evidence report bytes
	Store   Store
	Effects Effects
}

// Reply is one command answer. Uncertain means the completion event could
// not be written: only loss-status and the step store say what happened.
type Reply struct {
	Error     string
	Approval  []byte
	Result    *Result
	Reached   *Step // loss-status
	Uncertain bool
}

// Handle answers one request. Read-level operations are never audited;
// Recovery-level operations write denied (and do nothing) unless admitted,
// otherwise requested, then applied or rejected.
func (c *Command) Handle(ctx context.Context, peer admin.Peer, r admin.LossRequest) Reply {
	level, known := admin.LossOperationLevel(r.Operation)
	if !known {
		level = admin.Recovery
	}
	authorized := peer.UID == c.DaemonUID && (c.Authorize == nil || c.Authorize(peer, level))
	if level == admin.Read {
		if !authorized {
			return Reply{Error: "permission denied"}
		}
		return c.read(ctx, r)
	}
	ev := c.event(peer, r)
	if !authorized || !known {
		_ = c.audit(ctx, ev, admin.LossDenied)
		return Reply{Error: "control denied or unsupported"}
	}
	if err := c.audit(ctx, ev, admin.LossRequested); err != nil {
		return Reply{Error: "audit unavailable; control denied"}
	}
	reply, step, err := c.apply(ctx, peer, r)
	outcome := admin.LossApplied
	if err != nil {
		outcome, reply.Error = admin.LossRejected, err.Error()
	}
	if reply.Approval != nil {
		h := hex.EncodeToString(sumOf(reply.Approval))
		ev.ApprovalSHA256 = &h
	}
	if step != nil {
		s := step.String()
		ev.Step = &s
	}
	if err := c.audit(ctx, ev, outcome); err != nil {
		reply.Uncertain = true
		reply.Error = "audit completion failed; inspect loss-status before retry"
	}
	return reply
}

func (c *Command) read(ctx context.Context, r admin.LossRequest) Reply {
	if r.Operation != admin.OpLossStatus {
		return Reply{Error: "not served before W2"}
	}
	t, err := parseTransition(r.Transition)
	if err != nil {
		return Reply{Error: err.Error()}
	}
	entries, err := c.Store.Load(ctx, t)
	if err != nil || len(entries) == 0 {
		return Reply{Error: "unknown transition"}
	}
	var reached Step
	for _, e := range entries {
		if e.Complete && e.Step > reached {
			reached = e.Step
		}
	}
	return Reply{Reached: &reached}
}

// apply runs an admitted request and returns the step for the event.
func (c *Command) apply(ctx context.Context, peer admin.Peer, r admin.LossRequest) (Reply, *Step, error) {
	if r.Operation == admin.OpLossApprove {
		return c.approve(ctx, peer, r)
	}
	if r.Approval == nil {
		return Reply{}, nil, errors.Join(ErrRefused, errors.New("loss: no approval token"))
	}
	if r.Operation == admin.OpLossResume {
		p, err := DecodePlan(r.Plan)
		if err != nil {
			return Reply{}, nil, errors.Join(ErrRefused, err)
		}
		if entries, err := c.Store.Load(ctx, p.Transition); err != nil || len(entries) == 0 {
			return Reply{}, nil, errors.Join(ErrRefused, errors.New("loss: resume of an unknown attempt"))
		}
	}
	m, err := New(ctx, r.Plan, r.Approval, c.Store, c.Effects)
	if err != nil {
		return Reply{}, nil, err
	}
	res, err := m.Run(ctx)
	var step *Step
	switch {
	case res.Hold != HoldNone:
		at := res.At
		step, err = &at, errors.Join(err, errors.New("loss: held with "+string(res.Hold)))
	case res.Reached > L0Planned:
		reached := res.Reached
		step = &reached
	}
	return Reply{Result: &res}, step, err
}

func (c *Command) approve(ctx context.Context, peer admin.Peer, r admin.LossRequest) (Reply, *Step, error) {
	p, err := DecodePlan(r.Plan)
	if err != nil {
		return Reply{}, nil, errors.Join(ErrRefused, err)
	}
	report, err := c.Report(ctx)
	if err != nil || admin.RecoveryEvidenceDigest(report) != p.Evidence {
		return Reply{}, nil, errors.Join(ErrRefused, errors.New("loss: plan binds another evidence report"))
	}
	rep, err := admin.DecodeRecoveryEvidence(report)
	if err != nil {
		return Reply{}, nil, errors.Join(ErrRefused, err)
	}
	offer := acceptOffer(rep)
	if offer == nil {
		return Reply{}, nil, errors.Join(ErrRefused, errors.New("loss: the report offers no ACCEPT_LOSS"))
	}
	var errs []error
	slots, errs := parseU64(offer.ExcludedSlots, errs)
	if err := errors.Join(errs...); err != nil {
		return Reply{}, nil, err
	}
	b, err := Approve(r.Plan, r.Confirm, peer, c.Nonce(), slots)
	if err != nil {
		return Reply{}, nil, err
	}
	return Reply{Approval: b}, nil, nil
}

func (c *Command) event(peer admin.Peer, r admin.LossRequest) admin.LossEvent {
	ev := admin.LossEvent{Time: c.Now().UTC(), Peer: peer, NodeID: c.NodeID, Operation: r.Operation, Closure: r.Closure}
	if r.Plan != nil {
		h := hex.EncodeToString(sumOf(r.Plan))
		ev.PlanSHA256 = &h
	}
	if r.Approval != nil {
		h := hex.EncodeToString(sumOf(r.Approval))
		ev.ApprovalSHA256 = &h
	}
	if _, err := parseTransition(r.Transition); err == nil {
		t := r.Transition
		ev.Transition = &t
	}
	return ev
}

// audit writes one event. An unknown operation is not a loss operation, so
// its single denied event uses the admin1.0 Event spelling, as the admin
// server writes it today.
func (c *Command) audit(ctx context.Context, ev admin.LossEvent, outcome string) error {
	ev.Outcome = outcome
	var line []byte
	var err error
	if admin.LossAudited(ev.Operation) {
		line, err = admin.EncodeLossEvent(ev)
	} else {
		line, err = json.Marshal(admin.Event{Time: ev.Time, Peer: ev.Peer, NodeID: ev.NodeID, Operation: ev.Operation, Outcome: outcome})
	}
	if err != nil {
		return err
	}
	return c.Audit(ctx, line)
}

func sumOf(b []byte) []byte {
	d := admin.LossDigest(b)
	return d[:]
}

func parseTransition(s string) (record.UUID, error) {
	id, errs := parseUUID(s, nil)
	return id, errors.Join(errs...)
}
