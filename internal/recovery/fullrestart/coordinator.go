package fullrestart

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Phase is a node's phase as the survey sees it. There is no serving
// phase: opening service belongs to the transition's install.
type Phase string

const (
	PhaseDown       Phase = "DOWN"
	PhaseRecovering Phase = "RECOVERING"
)

// State is the closure's survey state.
type State string

const (
	Recovering State = "RECOVERING" // evidence missing, within the survey bound
	Blocked    State = "BLOCKED"    // evidence missing after the bound, or a contradiction
	Selected   State = "SELECTED"   // RC11 selected the cut; MATERIALIZING follows
)

// Predecessor is one predecessor authority and every launch of its S
// members that must report or be replaced by an equivalent.
type Predecessor struct {
	Authority record.NormalAuthority
	Launches  []record.Launch
}

// Config is one closure's survey. Base is the last serial the predecessor
// manifest installed; Enrolled is the broker allowlist.
type Config struct {
	Observer     record.Launch
	Base         uint64
	Predecessors []Predecessor
	Enrolled     []record.UUID
}

// Contribution is the verified evidence one booted launch hands in from its
// intact disk: its sealed reports or equivalents, the sequencer's ledger
// frontier and grants, its choices, selections, results and durable
// prefixes. Ledger names the sequencer launch whose durable ledger proved
// Frontier; the report attributes the issued frontier to that launch only.
type Contribution struct {
	Ledger      record.Launch
	Frontier    *selection.Frontier
	Grants      []selection.Grant
	Choices     []selection.Choice
	Selections  []selection.Selection
	Results     []selection.Result
	Reports     []selection.Report
	Equivalents []selection.Equivalent
	Sources     []record.SourceCoverage
	// Disk is what else the launch's disk says of any journal. Without that of every
	// admitted node no missing choice counts as absent.
	Disk *selection.Disk
}

// Status is one evaluation. Report and ReportDigest are set unless
// SELECTED; Digest only when SELECTED.
type Status struct {
	State        State
	WaitReason   evidence.WaitReason
	Reasons      []evidence.WaitReason
	Missing      []record.Launch // member launches without a report or equivalent
	Unexcluded   []record.Launch // predecessor launches without a route
	Decision     selection.Decision
	Digest       record.Hash
	Report       []byte
	ReportDigest [32]byte
	Err          error // the report failed to build: a bug; the closure is BLOCKED
}

// Coordinator is one closure's cold-restart survey.
type Coordinator struct {
	cfg      Config
	launches []record.Launch // every predecessor launch, sorted
	admitted map[record.UUID]bool
	booted   map[record.UUID]record.Launch
	contrib  map[record.Launch]Contribution
	guard    *Guard
	proofs   []Proof
	expired  bool
	offer    *evidence.AcceptLoss
}

// New validates the predecessor membership: every admitted node of every
// predecessor S has a launch, and every launch belongs to S.
func New(cfg Config) (*Coordinator, error) {
	if len(cfg.Predecessors) == 0 {
		return nil, errors.New("fullrestart: no predecessor authority")
	}
	c := &Coordinator{cfg: cfg, admitted: map[record.UUID]bool{}, booted: map[record.UUID]record.Launch{}, contrib: map[record.Launch]Contribution{}}
	seen := map[record.Launch]bool{}
	for _, p := range cfg.Predecessors {
		has := map[record.UUID]bool{}
		for _, l := range p.Launches {
			if !slices.Contains(p.Authority.Admitted, l.Node) {
				return nil, fmt.Errorf("fullrestart: launch %s outside S", l.Node)
			}
			has[l.Node] = true
			if !seen[l] {
				seen[l] = true
				c.launches = append(c.launches, l)
			}
		}
		for _, n := range p.Authority.Admitted {
			if !has[n] {
				return nil, fmt.Errorf("fullrestart: S member %s has no launch", n)
			}
			c.admitted[n] = true
		}
	}
	slices.SortFunc(c.launches, compareLaunch)
	return c, nil
}

// Boot records a cold boot: the node is RECOVERING under a new launch. A
// node booting again under a newer launch drops the contribution of its
// earlier launch: only the current launch's disk counts.
func (c *Coordinator) Boot(l record.Launch) error {
	switch {
	case !c.admitted[l.Node]:
		return fmt.Errorf("fullrestart: node %s is not in any predecessor S", l.Node)
	case slices.Contains(c.launches, l):
		return errors.New("fullrestart: a cold boot is a new launch, not a predecessor launch")
	}
	if prev, ok := c.booted[l.Node]; ok && prev != l {
		delete(c.contrib, prev)
	}
	c.booted[l.Node] = l
	return nil
}

// Phase is DOWN until the node boots, then RECOVERING.
func (c *Coordinator) Phase(node record.UUID) Phase {
	if _, ok := c.booted[node]; ok {
		return PhaseRecovering
	}
	return PhaseDown
}

// Contribute hands in a booted launch's evidence, replacing its earlier
// contribution.
func (c *Coordinator) Contribute(from record.Launch, e Contribution) error {
	if c.booted[from.Node] != from {
		return errors.New("fullrestart: contribution from a launch that is not booted")
	}
	if e.Disk != nil && e.Disk.Node != from.Node {
		return fmt.Errorf("fullrestart: node %s hands in the disk of node %s", from.Node, e.Disk.Node)
	}
	c.contrib[from] = e
	return nil
}

// SetGuard replaces the broker's launch-guard view.
func (c *Coordinator) SetGuard(g Guard) { c.guard = &g }

// Prove adds verified fence or lifetime-exclusion route evidence.
func (c *Coordinator) Prove(p Proof) { c.proofs = append(c.proofs, p) }

// OfferLoss sets (or, with nil, withdraws) the ACCEPT_LOSS offer RC17
// computed for this closure. The report carries it only when the evidence
// guard holds (BLOCKED, no contradiction, every launch excluded).
func (c *Coordinator) OfferLoss(o *evidence.AcceptLoss) { c.offer = o }

// Expire records that the survey bound elapsed: missing evidence now blocks.
func (c *Coordinator) Expire() { c.expired = true }

// Evaluate runs the survey once. now is only the report's observed_at.
func (c *Coordinator) Evaluate(now time.Time) Status {
	in, ledgers := c.merge()
	origins, missing := c.originStates(in)
	exclusions, unexcluded := c.exclusions()
	s := Status{Missing: missing, Unexcluded: unexcluded}
	if len(missing) > 0 {
		s.Reasons = append(s.Reasons, evidence.MissingReport)
	}
	if len(unexcluded) > 0 {
		s.Reasons = append(s.Reasons, evidence.ExclusionUnproven)
	}
	if len(s.Reasons) == 0 {
		in.Origins = slices.Clone(c.launches)
		for _, x := range exclusions {
			in.Excluded = append(in.Excluded, x.Launch)
		}
		s.Decision = selection.Select(in)
		if s.Decision.Ready() {
			s.State, s.Digest = Selected, cutDigest(s.Decision)
			return s
		}
		s.Reasons = reasonsOf(s.Decision)
	}
	s.WaitReason, _ = evidence.Primary(s.Reasons)
	s.State = Recovering
	if c.expired || s.WaitReason == evidence.Contradiction {
		s.State = Blocked
	}
	c.report(&s, in, ledgers, origins, exclusions, now)
	return s
}

// merge unions the contributions in launch order (never arrival order).
// The frontier is the highest proven one handed in; ledgers maps each
// proving sequencer launch to the highest frontier its ledger proved.
func (c *Coordinator) merge() (selection.Input, map[record.Launch]selection.Frontier) {
	in := selection.Input{Base: c.cfg.Base}
	for _, p := range c.cfg.Predecessors {
		for _, n := range p.Authority.Admitted {
			if !slices.Contains(in.Admitted, n) {
				in.Admitted = append(in.Admitted, n)
			}
		}
	}
	ledgers := map[record.Launch]selection.Frontier{}
	from := make([]record.Launch, 0, len(c.contrib))
	for l := range c.contrib {
		from = append(from, l)
	}
	slices.SortFunc(from, compareLaunch)
	for _, l := range from {
		e := c.contrib[l]
		if f := e.Frontier; f != nil && f.Basis != selection.FrontierUnproven && (f.Through > in.Frontier.Through || in.Frontier.Basis == selection.FrontierUnproven) {
			in.Frontier = *f
		}
		if f := e.Frontier; f != nil && f.Basis != selection.FrontierUnproven && e.Ledger.Node.Valid() {
			if old, ok := ledgers[e.Ledger]; !ok || f.Through > old.Through {
				ledgers[e.Ledger] = *f
			}
		}
		in.Grants = append(in.Grants, e.Grants...)
		in.Choices = append(in.Choices, e.Choices...)
		in.Selections = append(in.Selections, e.Selections...)
		in.Results = append(in.Results, e.Results...)
		in.Reports = append(in.Reports, e.Reports...)
		in.Equivalents = append(in.Equivalents, e.Equivalents...)
		in.Sources = append(in.Sources, e.Sources...)
		if e.Disk != nil {
			in.Disks = append(in.Disks, *e.Disk)
		}
	}
	return in, ledgers
}

// originStates classifies every member launch's report.
func (c *Coordinator) originStates(in selection.Input) ([]evidence.Origin, []record.Launch) {
	state := map[record.Launch]evidence.ReportState{}
	for _, r := range in.Reports {
		cov := r.Coverage()
		switch {
		case cov.State == selection.CloseComplete:
			state[cov.Origin] = evidence.Complete
		case cov.State == selection.CloseEmpty && state[cov.Origin] != evidence.Complete:
			state[cov.Origin] = evidence.SealedEmpty
		case cov.State == selection.CloseUnknown && state[cov.Origin] == "":
			state[cov.Origin] = evidence.Unknown
		}
	}
	for _, e := range in.Equivalents {
		if st := state[e.Missing]; st == "" || st == evidence.Unknown {
			state[e.Missing] = evidence.Equivalent
		}
	}
	var out []evidence.Origin
	var missing []record.Launch
	for _, l := range c.launches {
		st := state[l]
		if st == "" {
			st = evidence.Missing
		}
		if st == evidence.Missing || st == evidence.Unknown {
			missing = append(missing, l)
		}
		out = append(out, evidence.Origin{Launch: l, InReplicas: c.inReplicas(l.Node), Report: st})
	}
	return out, missing
}

func (c *Coordinator) inReplicas(node record.UUID) bool {
	for _, p := range c.cfg.Predecessors {
		for _, v := range p.Authority.Volumes {
			if slices.Contains(v.Replicas, node) {
				return true
			}
		}
	}
	return false
}

// exclusions evaluates every predecessor launch's route.
func (c *Coordinator) exclusions() ([]evidence.Exclusion, []record.Launch) {
	var out []evidence.Exclusion
	var none []record.Launch
	for _, l := range c.launches {
		x := Exclude(l, slices.Contains(c.cfg.Enrolled, l.Node), c.guard, c.proofs)
		if x.Route == evidence.RouteNone {
			none = append(none, l)
		}
		out = append(out, x)
	}
	return out, none
}

// reasonsOf maps RC11 block reasons to RC04 wait reasons.
func reasonsOf(d selection.Decision) []evidence.WaitReason {
	m := map[selection.Reason]evidence.WaitReason{
		selection.ReasonUnknownFrontier: evidence.MissingReport, selection.ReasonMissingReport: evidence.MissingReport,
		selection.ReasonDoubtfulDisk:  evidence.MissingReport,
		selection.ReasonUnknownSource: evidence.MissingSource, selection.ReasonUnknownDependency: evidence.MissingDependency,
		selection.ReasonUnknownChoice: evidence.UncertainResult, selection.ReasonContradiction: evidence.Contradiction,
	}
	var out []evidence.WaitReason
	for _, b := range d.Blocks {
		if r, ok := m[b.Reason]; ok && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// cutDigest binds the selected cut (serial, grant hash, outcome), in the
// RC13 harness's spelling.
func cutDigest(d selection.Decision) record.Hash {
	h := sha256.New()
	for _, s := range d.Cut {
		_, _ = fmt.Fprintf(h, "%d/%x/%d;", s.Serial, s.Grant.SHA256[:], s.Outcome) // hash.Hash writes never fail
	}
	return record.Hash(h.Sum(nil))
}

func compareLaunch(a, b record.Launch) int {
	if c := bytes.Compare(a.Node[:], b.Node[:]); c != 0 {
		return c
	}
	return bytes.Compare(a.Incarnation[:], b.Incarnation[:])
}
