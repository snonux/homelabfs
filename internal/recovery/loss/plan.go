package loss

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
)

// Plan is the typed homelabfs.loss-plan/1. EncodePlan gives its canonical
// bytes; the plan digest is SHA-256 over them.
type Plan struct {
	Evidence                         [32]byte
	Cluster, Closure, Transition     record.UUID
	RegistryRevision, PolicyRevision uint64
	EmergencyRevision                uint64
	Predecessors                     []record.Hash
	Cuts                             []record.NormalCut
	Baselines                        []record.Hash
	Suffixes                         []record.LossSuffix
	Uncertain                        []record.NormalRef
	Preserve                         []Preserve
	Former                           []Former
	A, B                             record.Launch
	ObservedMaxSerial                uint64
	Terms                            record.Hash // of a rollback, which always has them; zero for accept-loss
}

// Rollback says whether p takes the closure back to a snapshot set. L4 and L7 differ then (Machine).
func (p Plan) Rollback() bool { return p.Terms != record.Hash{} }

// action is the one that an approval of p has to name.
func (p Plan) action() string {
	if p.Rollback() {
		return admin.ActionRestoreBaseline
	}
	return admin.OpAcceptLoss
}

// Preserve is one holder's old stream copy to preserve at L3.
type Preserve struct {
	Holder  record.Launch
	Stream  record.OriginStream
	Through uint64
	Last    *record.NormalRef
}

// Former is one former launch with the positive exclusion route that the
// evidence report recorded for it.
type Former struct {
	Launch      record.Launch
	Route       evidence.Route
	Attestation record.Hash
}

// EncodePlan returns the canonical plan bytes and their digest.
func EncodePlan(p Plan) ([]byte, [32]byte, error) {
	b, err := admin.EncodeLossPlan(p.wire())
	if err != nil {
		return nil, [32]byte{}, err
	}
	return b, admin.LossDigest(b), nil
}

// DecodePlan accepts exact canonical plan bytes and returns the typed plan.
func DecodePlan(b []byte) (Plan, error) {
	w, err := admin.DecodeLossPlan(b)
	if err != nil {
		return Plan{}, err
	}
	return planFromWire(w)
}

// Offer is the ACCEPT_LOSS offer RC17 computes for a blocked report
// (fullrestart.Coordinator.OfferLoss): the per-volume cut serials, the
// excluded suffixes and the count of known excluded slots.
func Offer(cuts []record.NormalCut, suffixes []record.LossSuffix, excludedSlots uint64) *evidence.AcceptLoss {
	out := &evidence.AcceptLoss{ExcludedSlots: excludedSlots}
	for _, c := range cuts {
		out.Cuts = append(out.Cuts, evidence.Cut{Volume: c.Volume, Serial: c.Selected.Slot.Serial})
	}
	for _, s := range suffixes {
		out.Suffixes = append(out.Suffixes, evidence.Suffix{Stream: s.Stream, After: s.After})
	}
	return out
}

// PreviewInput is what loss-preview binds besides the report.
type PreviewInput struct {
	Evidence                         []byte // canonical report bytes
	Transition                       record.UUID
	RegistryRevision, PolicyRevision uint64
	EmergencyRevision                uint64
	Cuts                             []record.NormalCut
	Baselines                        []record.Hash
	Uncertain                        []record.NormalRef
	Preserve                         []Preserve
	A, B                             record.Launch
	ObservedMaxSerial                uint64
}

// Preview builds the plan (L0: no durable change). The report must be
// BLOCKED and offer ACCEPT_LOSS; the plan's cut serials and suffixes are
// exactly the offer's, every former launch is a report exclusion with a
// positive route, and the predecessors are the report's authorities.
func Preview(in PreviewInput) (Plan, error) {
	rep, err := admin.DecodeRecoveryEvidence(in.Evidence)
	if err != nil {
		return Plan{}, err
	}
	offer := acceptOffer(rep)
	if rep.State != admin.EvidenceBlocked || offer == nil {
		return Plan{}, errors.New("loss: the report offers no ACCEPT_LOSS")
	}
	p, err := basePlan(in, rep)
	if err != nil {
		return Plan{}, err
	}
	if err := previewOffer(&p, offer); err != nil {
		return Plan{}, err
	}
	return finishPlan(p, rep)
}

// basePlan binds the report digest, the input's fields, and the report's
// cluster, closure and predecessor authorities.
func basePlan(in PreviewInput, rep admin.RecoveryEvidence) (Plan, error) {
	p := Plan{Evidence: admin.RecoveryEvidenceDigest(in.Evidence), Transition: in.Transition, RegistryRevision: in.RegistryRevision,
		PolicyRevision: in.PolicyRevision, EmergencyRevision: in.EmergencyRevision, Cuts: in.Cuts, Baselines: in.Baselines,
		Uncertain: in.Uncertain, Preserve: in.Preserve, A: in.A, B: in.B, ObservedMaxSerial: in.ObservedMaxSerial}
	var errs []error
	p.Cluster, errs = parseUUID(rep.Cluster, errs)
	p.Closure, errs = parseUUID(rep.Closure, errs)
	for _, a := range rep.Authorities {
		var h record.Hash
		h, errs = parseHash(a.Hash, errs)
		p.Predecessors = append(p.Predecessors, h)
	}
	return p, errors.Join(errs...)
}

// finishPlan adds every former launch with its positive route and checks
// that the plan encodes.
func finishPlan(p Plan, rep admin.RecoveryEvidence) (Plan, error) {
	if err := previewFormer(&p, rep); err != nil {
		return Plan{}, err
	}
	if _, _, err := EncodePlan(p); err != nil {
		return Plan{}, err
	}
	return p, nil
}

func acceptOffer(rep admin.RecoveryEvidence) *admin.EvidenceAcceptLoss {
	for _, c := range rep.Choices {
		if c.Action == "ACCEPT_LOSS" {
			return c.AcceptLoss
		}
	}
	return nil
}

func previewOffer(p *Plan, offer *admin.EvidenceAcceptLoss) error {
	want := map[string]string{}
	for _, c := range offer.Cuts {
		want[c.Volume] = c.Serial
	}
	for _, c := range p.Cuts {
		if want[c.Volume.String()] != strconv.FormatUint(c.Selected.Slot.Serial, 10) {
			return fmt.Errorf("loss: cut for volume %s differs from the offer", c.Volume)
		}
		delete(want, c.Volume.String())
	}
	if len(want) > 0 {
		return errors.New("loss: the plan omits an offered volume cut")
	}
	var errs []error
	for _, s := range offer.Suffixes {
		var st record.OriginStream
		var after uint64
		st, errs = parseStream(s.Stream, errs)
		after, errs = parseU64(s.After, errs)
		p.Suffixes = append(p.Suffixes, record.LossSuffix{Stream: st, After: after})
	}
	return errors.Join(errs...)
}

func previewFormer(p *Plan, rep admin.RecoveryEvidence) error {
	var errs []error
	for _, x := range rep.Exclusions {
		if x.Route == string(evidence.RouteNone) || x.Attestation == nil {
			return fmt.Errorf("loss: former launch %s/%s has no positive exclusion", x.Launch.Node, x.Launch.Incarnation)
		}
		f := Former{Route: evidence.Route(x.Route)}
		f.Launch, errs = parseLaunch(x.Launch, errs)
		f.Attestation, errs = parseHash(*x.Attestation, errs)
		p.Former = append(p.Former, f)
	}
	return errors.Join(errs...)
}

// wire converts the typed plan to the admin spelling (the codec sorts).
func (p Plan) wire() admin.LossPlan {
	w := admin.LossPlan{Schema: admin.LossPlanSchema, Evidence: hex.EncodeToString(p.Evidence[:]), Cluster: p.Cluster.String(),
		Closure: p.Closure.String(), Transition: p.Transition.String(), ExpectedRegistryRevision: u64(p.RegistryRevision),
		ExpectedPolicyRevision: u64(p.PolicyRevision), Emergency: admin.LossEmergency{Revision: u64(p.EmergencyRevision)},
		Prospective: admin.LossPair{A: launchOf(p.A), B: launchOf(p.B)}, ObservedMaxSerial: u64(p.ObservedMaxSerial)}
	if p.Rollback() {
		w.Terms = hexOf(p.Terms)
	}
	for _, h := range p.Predecessors {
		w.Predecessors = append(w.Predecessors, hexOf(h))
	}
	for _, h := range p.Baselines {
		w.Baselines = append(w.Baselines, hexOf(h))
	}
	for _, c := range p.Cuts {
		w.Cuts = append(w.Cuts, admin.LossCut{Volume: c.Volume.String(), Authority: hexOf(c.Selected.Slot.Authority),
			Sequencer: launchOf(c.Selected.Slot.Sequencer), Serial: u64(c.Selected.Slot.Serial), Certificate: refOf(c.Selected.Certificate)})
	}
	for _, s := range p.Suffixes {
		w.Suffixes = append(w.Suffixes, admin.EvidenceSuffix{Stream: streamOf(s.Stream), After: u64(s.After)})
	}
	for _, r := range p.Uncertain {
		w.Uncertain = append(w.Uncertain, refOf(r))
	}
	for _, x := range p.Preserve {
		lp := admin.LossPreserve{Holder: launchOf(x.Holder), Stream: streamOf(x.Stream), Through: u64(x.Through)}
		if x.Last != nil {
			r := refOf(*x.Last)
			lp.Last = &r
		}
		w.Preserve = append(w.Preserve, lp)
	}
	for _, f := range p.Former {
		w.Former = append(w.Former, admin.LossFormer{Launch: launchOf(f.Launch), Route: string(f.Route), Attestation: hexOf(f.Attestation)})
	}
	return w
}

// planFromWire parses a validated, canonical wire plan. Arrays come back in
// canonical order, so DecodePlan(EncodePlan(p)) re-encodes to the same bytes.
func planFromWire(w admin.LossPlan) (Plan, error) {
	var p Plan
	var errs []error
	var ev record.Hash
	ev, errs = parseHash(w.Evidence, errs)
	p.Evidence = ev
	p.Cluster, errs = parseUUID(w.Cluster, errs)
	p.Closure, errs = parseUUID(w.Closure, errs)
	p.Transition, errs = parseUUID(w.Transition, errs)
	p.RegistryRevision, errs = parseU64(w.ExpectedRegistryRevision, errs)
	p.PolicyRevision, errs = parseU64(w.ExpectedPolicyRevision, errs)
	p.EmergencyRevision, errs = parseU64(w.Emergency.Revision, errs)
	p.ObservedMaxSerial, errs = parseU64(w.ObservedMaxSerial, errs)
	p.A, errs = parseLaunch(w.Prospective.A, errs)
	p.B, errs = parseLaunch(w.Prospective.B, errs)
	if w.Terms != "" {
		p.Terms, errs = parseHash(w.Terms, errs)
	}
	for _, s := range w.Predecessors {
		var h record.Hash
		h, errs = parseHash(s, errs)
		p.Predecessors = append(p.Predecessors, h)
	}
	for _, s := range w.Baselines {
		var h record.Hash
		h, errs = parseHash(s, errs)
		p.Baselines = append(p.Baselines, h)
	}
	errs = cutsFromWire(&p, w, errs)
	errs = listsFromWire(&p, w, errs)
	return p, errors.Join(errs...)
}

func cutsFromWire(p *Plan, w admin.LossPlan, errs []error) []error {
	for _, c := range w.Cuts {
		var cut record.NormalCut
		cut.Volume, errs = parseUUID(c.Volume, errs)
		cut.Selected.Slot.Authority, errs = parseHash(c.Authority, errs)
		cut.Selected.Slot.Sequencer, errs = parseLaunch(c.Sequencer, errs)
		cut.Selected.Slot.Serial, errs = parseU64(c.Serial, errs)
		cut.Selected.Certificate, errs = parseRef(c.Certificate, errs)
		p.Cuts = append(p.Cuts, cut)
	}
	return errs
}

func listsFromWire(p *Plan, w admin.LossPlan, errs []error) []error {
	for _, s := range w.Suffixes {
		var x record.LossSuffix
		x.Stream, errs = parseStream(s.Stream, errs)
		x.After, errs = parseU64(s.After, errs)
		p.Suffixes = append(p.Suffixes, x)
	}
	for _, r := range w.Uncertain {
		var ref record.NormalRef
		ref, errs = parseRef(r, errs)
		p.Uncertain = append(p.Uncertain, ref)
	}
	for _, x := range w.Preserve {
		var pr Preserve
		pr.Holder, errs = parseLaunch(x.Holder, errs)
		pr.Stream, errs = parseStream(x.Stream, errs)
		pr.Through, errs = parseU64(x.Through, errs)
		if x.Last != nil {
			var ref record.NormalRef
			ref, errs = parseRef(*x.Last, errs)
			pr.Last = &ref
		}
		p.Preserve = append(p.Preserve, pr)
	}
	for _, f := range w.Former {
		x := Former{Route: evidence.Route(f.Route)}
		x.Launch, errs = parseLaunch(f.Launch, errs)
		x.Attestation, errs = parseHash(f.Attestation, errs)
		p.Former = append(p.Former, x)
	}
	return errs
}

// formerLaunches lists the plan's former launches.
func (p Plan) formerLaunches() []record.Launch {
	out := make([]record.Launch, 0, len(p.Former))
	for _, f := range p.Former {
		out = append(out, f.Launch)
	}
	return out
}

// IsFormer reports whether l is one of the plan's former launches.
func (p Plan) IsFormer(l record.Launch) bool { return slices.Contains(p.formerLaunches(), l) }

// Representation helpers (admin wire spellings).

func u64(n uint64) string        { return strconv.FormatUint(n, 10) }
func hexOf(h record.Hash) string { return hex.EncodeToString(h[:]) }
func launchOf(l record.Launch) admin.EvidenceLaunch {
	return admin.EvidenceLaunch{Node: l.Node.String(), Incarnation: l.Incarnation.String()}
}

func streamOf(s record.OriginStream) admin.EvidenceStream {
	return admin.EvidenceStream{Cluster: s.Cluster.String(), Volume: s.Volume.String(), Generation: s.Generation.String(),
		Configuration: s.Configuration.String(), Epoch: u64(s.Epoch), Origin: s.Origin.String(), Journal: s.Journal.String()}
}

func refOf(r record.NormalRef) admin.EvidenceRef {
	return admin.EvidenceRef{Stream: streamOf(r.Stream), Sequence: u64(r.Sequence), Creator: launchOf(r.Creator), Kind: r.Kind, SHA256: hexOf(r.SHA256)}
}

func parseUUID(s string, errs []error) (record.UUID, []error) {
	id, err := fsapi.ParseUUID(s)
	if err != nil {
		errs = append(errs, err)
	}
	return id, errs
}

func parseHash(s string, errs []error) (record.Hash, []error) {
	var h record.Hash
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(h) {
		return h, append(errs, fmt.Errorf("loss: hash %q", s))
	}
	copy(h[:], b)
	return h, errs
}

func parseU64(s string, errs []error) (uint64, []error) {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		errs = append(errs, err)
	}
	return n, errs
}

func parseLaunch(l admin.EvidenceLaunch, errs []error) (record.Launch, []error) {
	var out record.Launch
	out.Node, errs = parseUUID(l.Node, errs)
	out.Incarnation, errs = parseUUID(l.Incarnation, errs)
	return out, errs
}

func parseStream(s admin.EvidenceStream, errs []error) (record.OriginStream, []error) {
	var out record.OriginStream
	out.Cluster, errs = parseUUID(s.Cluster, errs)
	out.Volume, errs = parseUUID(s.Volume, errs)
	out.Generation, errs = parseUUID(s.Generation, errs)
	out.Configuration, errs = parseUUID(s.Configuration, errs)
	out.Epoch, errs = parseU64(s.Epoch, errs)
	out.Origin, errs = parseUUID(s.Origin, errs)
	out.Journal, errs = parseUUID(s.Journal, errs)
	return out, errs
}

func parseRef(r admin.EvidenceRef, errs []error) (record.NormalRef, []error) {
	var out record.NormalRef
	out.Stream, errs = parseStream(r.Stream, errs)
	out.Sequence, errs = parseU64(r.Sequence, errs)
	out.Creator, errs = parseLaunch(r.Creator, errs)
	out.Kind = r.Kind
	out.SHA256, errs = parseHash(r.SHA256, errs)
	return out, errs
}
