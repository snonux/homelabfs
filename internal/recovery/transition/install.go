package transition

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// More step codes of INSTALLING and SERVING used by the RC12 Installer.
const (
	codeI3 uint16 = 99
	codeI4 uint16 = 100
	codeI5 uint16 = 101
	codeV1 uint16 = 113
)

// Hold reasons of the Installer.
const (
	reasonSuccessor = "successor-authority"
	reasonFrontend  = "frontend-not-fresh"
)

// ErrInstallLocal reports a refused local installation (I3 participant side);
// nothing was installed when the launch check failed.
var ErrInstallLocal = errors.New("transition: local installation refused")

// Successor is the input of INSTALLING: the successor authority the caller
// built from the D2 reservation (epochs and terms) with M1's pair, the
// predecessor authorities, the attempt's promise, the report refs and fence
// attestation hashes the manifest lists, the actual incarnations of the
// other new-S nodes, the nodes hosting a new frontend domain and the
// predecessor frontend generations.
type Successor struct {
	Authority    record.NormalAuthority
	Predecessors []record.NormalAuthority
	Promise      record.TransitionPromise
	Recovery     record.NormalRecovery
	Reports      []record.NormalRef
	Fences       []record.Hash
	Expected     []record.Launch
	Frontends    []record.UUID
	OldFrontends []record.UUID
	Trusted      *record.SelectedRef
}

// SuccessorSource returns the attempt's installation input.
type SuccessorSource interface {
	Successor(ctx context.Context, attempt record.UUID) (Successor, error)
}

// Installation is what I3 installs at one node of the new S. Expected names
// every member's actual launch, A and B included. Sources is the recovery's
// coverage, which seeds a replaced A's sequencer. Trusted, when present, is a
// selected cut of the successor authority; a fresh successor has none.
type Installation struct {
	Attempt      record.UUID
	Authority    record.NormalAuthority
	Predecessors []record.NormalAuthority
	Promise      record.TransitionPromise
	Manifests    []record.NormalRef
	Expected     []record.Launch
	Sources      []record.SourceCoverage
	Trusted      *record.SelectedRef
}

// InstallRequest is one participant request of I2, I3, I5 or V1; exactly one
// field is set.
type InstallRequest struct {
	Manifest     *record.TransitionManifest
	Installation *Installation
	Frontend     *record.UUID
	Serve        *record.NormalRef
}

// Answer is a participant's persisted answer to one key: the actual
// incarnation that answered, its acknowledgement digest, the durable frame
// ref (I2) or the manifest it serves (V1), and the current exclusion
// attestation hash it re-checked (I5).
type Answer struct {
	Launch      record.Launch
	Digest      record.Hash
	Ref         *record.NormalRef
	Attestation record.Hash
}

// InstallNodes is the participant side of I2, I3, I5 and V1. Send is
// idempotent by key; Answer reads the persisted answer without effect.
type InstallNodes interface {
	Send(ctx context.Context, k Key, to record.Launch, r InstallRequest) (Answer, error)
	Answer(ctx context.Context, k Key, to record.Launch) (Answer, bool, error)
}

// EtcdRead is a linearizable read of the activation: its key, revision, the
// SHA-256 of the exact value and the successor grant owner it names.
type EtcdRead struct {
	Key      []byte
	Revision uint64
	Value    record.Hash
	Owner    record.Launch
}

// Activator runs I4: Activate is the activation transaction (idempotent per
// attempt); Activation is a linearizable read without effect.
type Activator interface {
	Activate(ctx context.Context, attempt record.UUID, owner record.Launch) (EtcdRead, error)
	Activation(ctx context.Context, attempt record.UUID) (EtcdRead, bool, error)
}

// InstallConfig binds the Installer.
type InstallConfig struct {
	Log        Recorded
	Nodes      InstallNodes
	Activator  Activator
	Successors SuccessorSource
}

// Install implements Installer (I1–I5 and V1).
type Install struct{ cfg InstallConfig }

var _ Installer = (*Install)(nil)

// NewInstall validates the configuration.
func NewInstall(cfg InstallConfig) (*Install, error) {
	if cfg.Log == nil || cfg.Nodes == nil || cfg.Activator == nil || cfg.Successors == nil {
		return nil, errors.New("transition: incomplete install configuration")
	}
	return &Install{cfg: cfg}, nil
}

// Participants: I2 and V1 are A and B, I3 every node of the new S, I5 every
// node hosting a new frontend domain.
func (in *Install) Participants(ctx context.Context, r Request) ([]record.UUID, error) {
	if err := errPartnerScope(r); err != nil {
		return nil, err
	}
	p, err := recordedPair(in.cfg.Log)
	if err != nil {
		return nil, err
	}
	switch r.Step.Code {
	case codeI2, codeV1:
		return []record.UUID{p.A.Node, p.B.Node}, nil
	}
	s, err := in.cfg.Successors.Successor(ctx, r.Attempt)
	if err != nil {
		return nil, err
	}
	switch r.Step.Code {
	case codeI3:
		return slices.Clone(s.Authority.Admitted), nil
	case codeI5:
		return slices.Clone(s.Frontends), nil
	}
	return nil, fmt.Errorf("transition: %s has no participants", r.Step.ID)
}

// Perform runs I1–I5 and V1.
func (in *Install) Perform(ctx context.Context, r Request) (Outcome, error) {
	if err := errPartnerScope(r); err != nil {
		return Outcome{}, err
	}
	p, err := recordedPair(in.cfg.Log)
	if err != nil {
		return Outcome{}, err
	}
	s, err := in.cfg.Successors.Successor(ctx, r.Attempt)
	if err != nil {
		return Outcome{}, err
	}
	if r.Step.Code == codeI4 {
		read, err := in.cfg.Activator.Activate(ctx, r.Attempt, p.A)
		if err != nil {
			return Outcome{}, err
		}
		return Outcome{Evidence: EtcdEvidence(read)}, nil
	}
	if r.Step.Code == codeI1 {
		h, reason := CheckSuccessor(s, p, r.Header)
		if reason != "" {
			return Outcome{Hold: NeedsOperator, Reason: reason}, nil
		}
		return Outcome{Evidence: []Evidence{{Class: ClassAuthority, Digest: h}}}, nil
	}
	return in.participant(ctx, r, p, s)
}

// participant runs one instance of I2, I3, I5 or V1.
func (in *Install) participant(ctx context.Context, r Request, p Pair, s Successor) (Outcome, error) {
	to, req, hold, err := in.request(r, p, s)
	if err != nil || hold.Hold != Running {
		return hold, err
	}
	a, err := in.cfg.Nodes.Send(ctx, keyFor(r), to, req)
	if err != nil {
		return Outcome{}, err
	}
	ev, ok := answerEvidence(r.Step.Code, to, req, a)
	if !ok {
		return Outcome{Hold: Waiting, Reason: "answer:" + r.Step.ID}, nil
	}
	return Outcome{Evidence: ev}, nil
}

// request builds the identical request of one participant instance.
func (in *Install) request(r Request, p Pair, s Successor) (record.Launch, InstallRequest, Outcome, error) {
	if r.Instance == nil {
		return record.Launch{}, InstallRequest{}, Outcome{}, fmt.Errorf("%w: %s without instance", ErrPlan, r.Step.ID)
	}
	node := *r.Instance
	to, ok := expectedLaunch(p, s, node)
	if !ok {
		return to, InstallRequest{}, Outcome{Hold: Waiting, Reason: "incarnation:" + node.String()}, nil
	}
	switch r.Step.Code {
	case codeI2:
		m, err := BuildManifest(in.cfg.Log, r, p, s)
		return to, InstallRequest{Manifest: &m}, Outcome{}, err
	case codeI3:
		inst, err := in.installation(r, p, s)
		return to, InstallRequest{Installation: &inst}, Outcome{}, err
	case codeI5:
		f := FrontendFor(r.Attempt)
		if slices.Contains(s.OldFrontends, f) {
			return to, InstallRequest{}, Outcome{Hold: Quarantined, Reason: reasonFrontend}, nil
		}
		return to, InstallRequest{Frontend: &f}, Outcome{}, nil
	case codeV1:
		ref, ok := in.manifestAt(to)
		if !ok {
			return to, InstallRequest{}, Outcome{}, fmt.Errorf("%w: I2 at %s", ErrPlan, node)
		}
		return to, InstallRequest{Serve: &ref}, Outcome{}, nil
	}
	return to, InstallRequest{}, Outcome{}, fmt.Errorf("transition: install cannot run %s", r.Step.ID)
}

// expectedLaunch is the actual incarnation I2–V1 address at a node: M1's
// launch for A and B, the successor's expected launch for any other node.
func expectedLaunch(p Pair, s Successor, node record.UUID) (record.Launch, bool) {
	if l, ok := memberLaunch(p, &node); ok {
		return l, true
	}
	for _, l := range s.Expected {
		if l.Node == node && l.Incarnation.Valid() {
			return l, true
		}
	}
	return record.Launch{}, false
}

func (in *Install) installation(r Request, p Pair, s Successor) (Installation, error) {
	inst := Installation{Attempt: r.Attempt, Authority: s.Authority, Predecessors: s.Predecessors, Promise: s.Promise,
		Expected: []record.Launch{p.A, p.B}, Sources: s.Recovery.Sources, Trusted: s.Trusted}
	for _, node := range []record.UUID{p.A.Node, p.B.Node} {
		ref, ok := in.manifestAt(record.Launch{Node: node})
		if !ok {
			return inst, fmt.Errorf("%w: I2 at %s", ErrPlan, node)
		}
		inst.Manifests = append(inst.Manifests, ref)
	}
	for _, node := range s.Authority.Admitted {
		if node != p.A.Node && node != p.B.Node {
			l, ok := expectedLaunch(p, s, node)
			if !ok {
				return inst, fmt.Errorf("%w: no expected incarnation of %s", ErrPlan, node)
			}
			inst.Expected = append(inst.Expected, l)
		}
	}
	return inst, nil
}

// manifestAt returns the recorded I2 manifest ref at a member node.
func (in *Install) manifestAt(to record.Launch) (record.NormalRef, bool) {
	for _, e := range completed(in.cfg.Log, codeI2)[to.Node] {
		if e.Class == ClassFrame {
			return decodeRef(e.Locator)
		}
	}
	return record.NormalRef{}, false
}

// answerEvidence checks one participant answer and returns its evidence: the
// answering incarnation must be the addressed one, and the digest or ref must
// bind exactly this request.
func answerEvidence(code uint16, to record.Launch, req InstallRequest, a Answer) ([]Evidence, bool) {
	if a.Launch != to {
		return nil, false
	}
	ack := Evidence{Class: ClassAcknowledge, Digest: a.Digest, Locator: launchBytes(to)}
	switch code {
	case codeI2:
		ok := a.Ref != nil && a.Ref.Kind == record.NormalTransitionManifestKind && a.Ref.Creator == to
		if !ok {
			return nil, false
		}
		return []Evidence{{Class: ClassFrame, Digest: a.Ref.SHA256, Locator: encodeRef(*a.Ref)}}, true
	case codeI3:
		d, err := InstallationDigest(*req.Installation)
		return []Evidence{ack}, err == nil && a.Digest == d
	case codeI5:
		ok := a.Digest == frontendDigest(*req.Frontend, to) && a.Attestation != (record.Hash{})
		return []Evidence{{Class: ClassExclusion, Digest: a.Attestation}, ack}, ok
	case codeV1:
		ok := a.Ref != nil && *a.Ref == *req.Serve && a.Digest == serveDigest(*req.Serve, to)
		return []Evidence{ack}, ok
	}
	return nil, false
}

// Verify re-checks recorded evidence: I1 against the rebuilt successor, I4
// against a linearizable read, the participant steps against the persisted
// answer of their key.
func (in *Install) Verify(ctx context.Context, r Request, ev []Evidence) (bool, error) {
	p, err := recordedPair(in.cfg.Log)
	if err != nil {
		return false, err
	}
	s, err := in.cfg.Successors.Successor(ctx, r.Attempt)
	if err != nil {
		return false, err
	}
	switch r.Step.Code {
	case codeI1:
		h, reason := CheckSuccessor(s, p, r.Header)
		return reason == "" && sameEvidence(ev, []Evidence{{Class: ClassAuthority, Digest: h}}), nil
	case codeI4:
		read, ok, err := in.cfg.Activator.Activation(ctx, r.Attempt)
		if err != nil || !ok || read.Owner != p.A {
			return false, err
		}
		return sameEvidence(ev, EtcdEvidence(read)), nil
	}
	to, req, hold, err := in.request(r, p, s)
	if err != nil || hold.Hold != Running {
		return false, err
	}
	a, ok, err := in.cfg.Nodes.Answer(ctx, keyFor(r), to)
	if err != nil || !ok {
		return false, err
	}
	want, ok := answerEvidence(r.Step.Code, to, req, a)
	return ok && sameEvidence(ev, SortEvidence(want)), nil
}

// CheckSuccessor is the I1 rule. The successor binds M1's pair, its hash is
// new, the predecessors are exactly the header's, it has the fences of each, the
// promise closes one of them, and every successor volume's epoch equals the promise epoch and
// exceeds that of every predecessor holding the volume (RC01 G-P3). It
// returns the authority hash, or a hold reason.
func CheckSuccessor(s Successor, p Pair, h AttemptHeader) (record.Hash, string) {
	a := s.Authority
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || a.Sequencer != p.A || a.OwnerPartner != p.B || p.A.Node == p.B.Node {
		return hash, reasonSuccessor
	}
	preds := make([]record.Hash, 0, len(s.Predecessors))
	for _, pa := range s.Predecessors {
		ph, err := record.NormalAuthorityHash(pa)
		if err != nil || ph == hash || pa.Cluster != a.Cluster || pa.RecoveryGeneration != a.RecoveryGeneration || !record.InheritsFences(a, pa) {
			return hash, reasonSuccessor
		}
		preds = append(preds, ph)
		for _, v := range a.Volumes {
			for _, pv := range pa.Volumes {
				if pv.Volume == v.Volume && (v.Epoch <= pv.Epoch || v.Epoch != s.Promise.Epoch) {
					return hash, reasonSuccessor
				}
			}
		}
	}
	slices.SortFunc(preds, func(x, y record.Hash) int { return bytes.Compare(x[:], y[:]) })
	want := slices.Clone(h.Predecessors)
	slices.SortFunc(want, func(x, y record.Hash) int { return bytes.Compare(x[:], y[:]) })
	if !slices.Equal(preds, want) || !slices.Contains(preds, s.Promise.PredecessorAuthority) {
		return hash, reasonSuccessor
	}
	return hash, ""
}

// BuildManifest assembles the kind-18 manifest from recorded evidence: the
// D2 attempt reservation, the I1 successor hash, the M2/M3 recovery refs, and
// the successor input. Every retry builds the identical manifest.
func BuildManifest(log Recorded, r Request, p Pair, s Successor) (record.TransitionManifest, error) {
	m := record.TransitionManifest{Transition: s.Promise.Transition, Trigger: r.Header.Trigger.ofManifest(), Promise: s.Promise,
		Sequencer: p.A, Partner: p.B, Reports: sortedRefs(s.Reports), Fences: sortedHashes(s.Fences),
		Predecessors: sortedHashes(r.Header.Predecessors), Frontend: FrontendFor(r.Attempt)}
	i1 := completed(log, codeI1)[record.UUID{}]
	if len(i1) != 1 {
		return m, fmt.Errorf("%w: I1", ErrPlan)
	}
	m.Successor = i1[0].Digest
	var err error
	if m.Reservation, m.ReservationRevision, err = reservation(log, r.Attempt); err != nil {
		return m, err
	}
	for _, code := range []uint16{codeM2, codeM3} {
		for _, ev := range completed(log, code) {
			for _, e := range ev {
				if ref, ok := decodeRef(e.Locator); ok && e.Class == ClassFrame {
					m.Recoveries = append(m.Recoveries, ref)
				}
			}
		}
	}
	if len(m.Recoveries) != 2 {
		return m, fmt.Errorf("%w: M2/M3 recovery refs", ErrPlan)
	}
	m.Recoveries = sortedRefs(m.Recoveries)
	return m, nil
}

// reservation reads the D2 evidence item of transitions/<attempt>: its value
// digest and its revision (the locator is key || revision).
func reservation(log Recorded, attempt record.UUID) (record.Hash, uint64, error) {
	suffix := "transitions/" + attempt.String()
	for _, e := range completed(log, codeD2)[record.UUID{}] {
		n := len(e.Locator) - 8
		if e.Class == ClassEtcd && n > 0 && strings.HasSuffix(string(e.Locator[:n]), suffix) {
			if rev := binary.BigEndian.Uint64(e.Locator[n:]); rev > 0 {
				return e.Digest, rev, nil
			}
		}
	}
	return record.Hash{}, 0, fmt.Errorf("%w: D2 attempt reservation", ErrPlan)
}

// EtcdEvidence is that of I4.
func EtcdEvidence(r EtcdRead) []Evidence {
	return []Evidence{{Class: ClassEtcd, Digest: r.Value, Locator: binary.BigEndian.AppendUint64(slices.Clone(r.Key), r.Revision)}}
}

// FrontendFor is the fresh frontend generation of an attempt. It is derived,
// so every retry and restart names the same generation, and it is never a
// predecessor's (I5 holds QUARANTINED(frontend-not-fresh) otherwise).
func FrontendFor(attempt record.UUID) record.UUID {
	sum := sha256.Sum256(append([]byte("hfs-rc12-frontend\x00"), attempt[:]...))
	var u record.UUID
	copy(u[:], sum[:16])
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	return u
}

func frontendDigest(f record.UUID, to record.Launch) record.Hash {
	return sha256.Sum256(append(append([]byte("hfs-rc12-frontend-ack\x00"), f[:]...), launchBytes(to)...))
}

// ServeDigest is the V1 acknowledgement digest a participant at to returns
// for manifest m (normalnode's transition participant, task 255).
func ServeDigest(m record.NormalRef, to record.Launch) record.Hash { return serveDigest(m, to) }

func serveDigest(m record.NormalRef, to record.Launch) record.Hash {
	return sha256.Sum256(append(append([]byte("hfs-rc12-serve\x00"), encodeRef(m)...), launchBytes(to)...))
}

func sortedRefs(refs []record.NormalRef) []record.NormalRef {
	out := slices.Clone(refs)
	if out == nil {
		out = []record.NormalRef{}
	}
	slices.SortFunc(out, func(a, b record.NormalRef) int { return bytes.Compare(encodeRef(a), encodeRef(b)) })
	return out
}

func sortedHashes(hs []record.Hash) []record.Hash {
	out := slices.Clone(hs)
	if out == nil {
		out = []record.Hash{}
	}
	slices.SortFunc(out, func(a, b record.Hash) int { return bytes.Compare(a[:], b[:]) })
	return out
}
