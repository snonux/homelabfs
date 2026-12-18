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
// it (Takeover.md, "Audit"). The simulator drives Handle directly; W2
// serves it on an admin socket through Serve (admin.Config.Loss), which
// only a configuration key turns on. Peers are the kernel-observed
// credentials only.
type Command struct {
	NodeID    string
	DaemonUID uint32
	// VolumeID, when set (W2, a served command), is the volume the
	// operator must type back on loss-approve, accept-loss and
	// loss-resume, together with the full evidence digest the plan binds;
	// the plan must cut that volume. Empty keeps the RC17 simulator rules.
	VolumeID  string
	Authorize func(admin.Peer, admin.Level) bool
	// Policy, when set (EW1, EM24), replaces the daemon-UID rule: a peer is
	// admitted at a level only when the policy lists its kernel UID there
	// (no implicit daemon UID, and recovery never lists it), and Authorize,
	// if set, can still only narrow. An invalid policy admits nobody. Nil
	// keeps the RC17/W2 rule (the daemon UID, narrowed by Authorize).
	Policy *admin.Policy
	// Audit durably appends one canonical admin.LossEvent line.
	Audit   func(ctx context.Context, line []byte) error
	Now     func() time.Time
	Nonce   func() [32]byte
	Report  func(ctx context.Context) ([]byte, error) // current evidence report bytes
	Store   Store
	Effects Effects
}

// Errors of a served command (W2).
var (
	// ErrNoEvidence: no evidence report is available (no BLOCKED closure
	// report, or no report source in this process).
	ErrNoEvidence = errors.New("loss: no evidence report")
	// ErrUnwired: the process has no step store or side effects.
	ErrUnwired = errors.New("loss: side effects not wired in this process")
)

// Reply is one command answer. Uncertain means the completion event could
// not be written: only loss-status and the step store say what happened.
type Reply struct {
	Error     string
	Evidence  []byte // recovery-evidence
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
	authorized := c.admits(peer, level)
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

// admits is the authorization rule: the Policy's listed UIDs when one is
// set (EW1, EM24), else the daemon UID; Authorize can only narrow either.
func (c *Command) admits(peer admin.Peer, level admin.Level) bool {
	base := peer.UID == c.DaemonUID
	if c.Policy != nil {
		base = c.Policy.Allows(peer, level)
	}
	return base && (c.Authorize == nil || c.Authorize(peer, level))
}

func (c *Command) read(ctx context.Context, r admin.LossRequest) Reply {
	if r.Operation == admin.OpRecoveryEvidence {
		if c.Report == nil {
			return Reply{Error: ErrNoEvidence.Error()}
		}
		b, err := c.Report(ctx)
		if err != nil || len(b) == 0 {
			return Reply{Error: ErrNoEvidence.Error()}
		}
		return Reply{Evidence: b}
	}
	if r.Operation != admin.OpLossStatus {
		// loss-preview: the plan is a pure function of the report
		// (Preview); no served preview yet.
		return Reply{Error: "not served"}
	}
	t, err := parseTransition(r.Transition)
	if err != nil {
		return Reply{Error: err.Error()}
	}
	if c.Store == nil {
		return Reply{Error: "unknown transition"}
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
	if err := c.checkTypedBack(r); err != nil {
		return Reply{}, nil, errors.Join(ErrRefused, err)
	}
	if r.Operation == admin.OpLossApprove {
		return c.approve(ctx, peer, r)
	}
	if r.Approval == nil {
		return Reply{}, nil, errors.Join(ErrRefused, errors.New("loss: no approval token"))
	}
	if c.Store == nil || c.Effects.Lineage == nil {
		return Reply{}, nil, errors.Join(ErrRefused, ErrUnwired)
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
	if c.Report == nil {
		return Reply{}, nil, errors.Join(ErrRefused, ErrNoEvidence)
	}
	report, err := c.Report(ctx)
	if err != nil || admin.RecoveryEvidenceDigest(report) != p.Evidence {
		return Reply{}, nil, errors.Join(ErrRefused, errors.New("loss: plan binds another evidence report"))
	}
	rep, err := admin.DecodeRecoveryEvidence(report)
	if err != nil {
		return Reply{}, nil, errors.Join(ErrRefused, err)
	}
	action := r.LossAction()
	slots, err := offeredSlots(action, rep, p)
	if err != nil {
		return Reply{}, nil, errors.Join(ErrRefused, err)
	}
	b, err := ApproveAction(action, r.Plan, r.Confirm, peer, c.Nonce(), slots)
	if err != nil {
		return Reply{}, nil, err
	}
	return Reply{Approval: b}, nil, nil
}

// checkTypedBack is the W2 confirmation of a served command: the request
// must carry the volume ID and the full evidence digest of its plan, typed
// back exactly, and the plan must cut that volume. A command without
// VolumeID (the simulator) skips it.
func (c *Command) checkTypedBack(r admin.LossRequest) error {
	if c.VolumeID == "" {
		return nil
	}
	p, err := DecodePlan(r.Plan)
	if err != nil {
		return err
	}
	if r.ConfirmVolume != c.VolumeID || r.ConfirmEvidence != hexOf(p.Evidence) {
		return errors.New("loss: the typed-back volume ID or evidence digest does not match")
	}
	for _, cut := range p.Cuts {
		if cut.Volume.String() == c.VolumeID {
			return nil
		}
	}
	return errors.New("loss: the plan does not cut this volume")
}

// Serve is Handle as an admin.LossHandler (W2). A served command must have
// a VolumeID, or the typed-back confirmation would be skipped: without one
// Serve refuses every request, unaudited, as a misconfiguration.
func (c *Command) Serve(ctx context.Context, peer admin.Peer, r admin.LossRequest) (admin.LossReply, error) {
	if c.VolumeID == "" {
		return admin.LossReply{}, errors.New("loss: served command has no volume ID")
	}
	reply := c.Handle(ctx, peer, r)
	out := admin.LossReply{Evidence: reply.Evidence, Approval: reply.Approval, Uncertain: reply.Uncertain}
	if reply.Reached != nil {
		s := reply.Reached.String()
		out.Reached = &s
	}
	if res := reply.Result; res != nil {
		if res.Reached > L0Planned {
			s := res.Reached.String()
			out.Reached = &s
		}
		out.Hold, out.Serving = string(res.Hold), res.Serving
	}
	if reply.Error != "" {
		return out, errors.New(reply.Error)
	}
	return out, nil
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
