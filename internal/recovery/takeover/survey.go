package takeover

// S1 to S5 (task ad5, T8b; docs/spec/Takeover/19-the-successor.md, "The survey"): each of the two nodes of the pair seals
// its report and keeps that of the other one, and both have the same frames of every journal. Then every old launch is
// excluded, and every one without a report has something that stands for it, or the attempt waits.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

const (
	codeS1 uint16 = 49
	codeS2 uint16 = 50
	codeS3 uint16 = 51
	codeS4 uint16 = 52
	codeS5 uint16 = 53
)

// SurveyConfig lets a controller go on behind C4. A daemon has one only with the keys of the fence broker.
type SurveyConfig struct {
	// Ask sends one ask (ReportSessions). It returns when ctx ends.
	Ask func(context.Context, ReportCall) (record.ReportPart, error)
	// Equivalents proves what stands for the report of each launch of c.Missing (S4). Nil proves nothing: then the attempt
	// waits for a report that the lost node never gives (WithoutSequencer, Command.OwnerStays).
	Equivalents func(context.Context, Survey) ([]selection.Equivalent, error)
}

func (s *SurveyConfig) whole() bool { return s == nil || s.Ask != nil }

// Survey is what S1 to S3 found.
type Survey struct {
	Authority record.NormalAuthority
	Promise   record.TransitionPromise
	Sets      []survey.Set    // of the pair, each kept at both nodes
	Excluded  []record.Launch // every old launch but the two that report. C4 closed each
	Missing   []record.Launch // those of them that no report speaks of
	Cold      bool            // Command.Cold: no B lives that could say what it accepted
	// OwnerStays is Command.OwnerStays: the node without a report is B or the third one, and A has one.
	OwnerStays bool
}

// surveyed is what this process knows of the survey. All of it is at the nodes too.
type surveyed struct {
	sets map[record.UUID]survey.Set
	kept map[record.UUID][]record.NormalRef // where a node keeps the report of the other one
	// closed is what S5 just had from both nodes. To ask them the same again right behind it would never end at disks that need longer than a
	// whole try: each try would use up what the one before left. L1 reads both disks again and holds them against this digest.
	closed []transition.Evidence
}

// surveyor is the action of S1 to S5.
type surveyor struct{ discoverer }

var _ transition.Surveyor = surveyor{}

func (s surveyor) Perform(ctx context.Context, r transition.Request) (out transition.Outcome, err error) {
	a := s.a
	if out, ok, err := a.noEmergency(ctx); !ok || err != nil {
		return out, err
	}
	if r.Step.Code > codeS2 { // S1 and S2 hear from the node itself that it was started again
		if out, err := a.recheck(ctx); err != nil || out.Hold != transition.Running || out.Superseded {
			return out, err
		}
	} else if out, ok, err := a.unchanged(ctx); !ok || err != nil {
		return out, err
	}
	var ev []transition.Evidence
	switch r.Step.Code {
	case codeS1:
		a.survey.forget(*r.Instance)
		ev, err = a.reportOf(ctx, *r.Instance)
	case codeS2:
		delete(a.survey.kept, *r.Instance)
		ev, err = a.keptAt(ctx, *r.Instance)
	case codeS3:
		ev, err = a.excluded(ctx)
	case codeS4:
		ev, err = a.givenUp(ctx)
	case codeS5:
		a.survey.closed = nil
		ev, err = a.surveyCloses(ctx)
		a.survey.closed = ev
	default:
		err = errNotBuilt
	}
	if err != nil {
		return a.surveyEnds(ctx, err)
	}
	return transition.Outcome{Evidence: ev}, nil
}

// Verify asks again for what the evidence is of, unless this process just had it from the node.
func (s surveyor) Verify(ctx context.Context, r transition.Request, ev []transition.Evidence) (bool, error) {
	if s.a.past {
		return true, nil
	}
	var now []transition.Evidence
	var err error
	switch r.Step.Code {
	case codeS1:
		now, err = s.a.reportOf(ctx, *r.Instance)
	case codeS2:
		now, err = s.a.keptAt(ctx, *r.Instance)
	case codeS3:
		now, err = s.a.excluded(ctx)
	case codeS4:
		now, err = s.a.givenUp(ctx)
	case codeS5:
		if now = s.a.survey.closed; now == nil {
			now, err = s.a.surveyCloses(ctx)
		}
	}
	if end := new(surveyEnd); errors.As(err, &end) {
		return false, nil // the step rule names the step whose evidence is gone
	}
	if err != nil {
		return false, waitOf(err)
	}
	return slices.EqualFunc(transition.SortEvidence(now), transition.SortEvidence(ev), sameEvidence), nil
}

// surveyEnd is an error that ends the attempt.
type surveyEnd struct {
	action participant.AskAction
	reason string
	error
}

func (e *surveyEnd) Unwrap() error { return e.error }

// EndName is what an attempt that ends by err shows, and empty if err ends none.
func EndName(err error) string {
	end := new(surveyEnd)
	if !errors.As(err, &end) {
		return ""
	}
	s := Stand{Hold: transition.NeedsOperator, Reason: end.reason}
	if end.action == participant.AskQuarantined {
		s.Hold = transition.Quarantined
	}
	return s.Name()
}

func person(reason string, err error) error {
	return &surveyEnd{participant.AskNeedsOperator, reason, err}
}

// surveyEnds ends the attempt for err or waits, by name.
func (a *Attempt) surveyEnds(ctx context.Context, err error) (transition.Outcome, error) {
	a.detail = reasonText(err.Error())
	end := new(surveyEnd)
	if errors.As(err, &end) {
		return a.stop(ctx, end.action, end.reason)
	}
	if ctx.Err() != nil {
		return transition.Outcome{}, ctx.Err()
	}
	return transition.Outcome{}, waitOf(err)
}

// waitOf is err as a wait: nothing of the survey is lost by asking again.
func waitOf(err error) error {
	if WaitReason(err) != "" {
		return err
	}
	return &passing{"survey", err}
}

// asks is err of an ask at a node, by its name. launch is the one whose report it was about.
func asks(node record.UUID, launch record.Launch, err error) error {
	says, other := new(reportSays), new(handedOn)
	switch {
	case err == nil:
		return nil
	case errors.As(err, &other):
		return person("other-launch:"+node.String(), err)
	case !errors.As(err, &says):
		return &passing{noAnswerOf + node.String(), err}
	}
	switch says.part.State {
	case record.ReportTooLarge:
		return person("report-too-large:"+launch.Incarnation.String(), err)
	case record.ReportPerson, record.ReportRefused:
		return person("refused-by:"+node.String(), err)
	}
	return &passing{"report:" + launch.Incarnation.String(), err}
}

func (s *surveyed) forget(node record.UUID) {
	delete(s.sets, node)
	clear(s.kept)
}

// courier is the way to the nodes under the promise of the attempt.
func (a *Attempt) courier() (c Courier, p record.TransitionPromise, err error) {
	stored, err := a.c.cfg.Asks.Promises(a.id)
	if err == nil && (len(stored) != 1 || a.seen == nil) {
		err = fmt.Errorf("takeover: a survey under %d promises", len(stored))
	}
	if err != nil {
		return c, p, err
	}
	call := ReportCall{Authority: a.cmd.Authority, Closure: a.seen.authority.Closure}
	call.Ask.Attempt, call.Ask.Promise = a.id, sha256.Sum256(stored[0].Promise)
	p, err = record.DecodeTransitionPromise(stored[0].Promise)
	return Courier{Ask: a.c.cfg.Close.Survey.Ask, NewID: a.c.cfg.NewID, Wait: a.c.wait, Busy: a.busy, Looks: a.looks, Call: call}, p, err
}

// busy tells what a step waits for while it still asks, which can take minutes: a node reads all of a long journal.
// Once that node gives another answer the line is gone, as the asks behind it can be of the other node.
func (a *Attempt) busy(node record.UUID, err error) {
	if err == nil {
		if a.busyAt == node {
			a.busyAt = record.UUID{}
			a.tell(Stand{Attempt: a.id, Step: a.now})
		}
		return
	}
	a.busyAt = node
	a.tell(Stand{Attempt: a.id, Step: a.now, Hold: transition.Waiting, Reason: WaitReason(err), Detail: reasonText(err.Error())})
}

// pairAt gives the launch of the pair at node, and the other one.
func (a *Attempt) pairAt(node record.UUID) (it, other record.Launch) {
	it, other = a.seen.pair[0], a.seen.pair[1]
	if it.Node != node {
		it, other = other, it
	}
	return it, other
}

// setOf is the whole report of a node, as that node has it. What comes is checked here before anybody else gets it.
func (a *Attempt) setOf(ctx context.Context, node record.UUID) (s survey.Set, err error) {
	if s, ok := a.survey.sets[node]; ok {
		return s, nil
	}
	way, p, err := a.courier()
	if err != nil {
		return s, err
	}
	it, _ := a.pairAt(node)
	if s, err = way.Report(ctx, a.seen.authority, p, it); err != nil {
		return s, err
	}
	switch {
	case s.Reporter() != it:
		return s, person("other-launch:"+node.String(), fmt.Errorf("the report is of launch %s", s.Reporter().Incarnation))
	case s.Unknown():
		return s, person("report-unknown:"+node.String(), errors.New("the disk of this node has a mark: it can have lost a write that somebody was told of, and only a person can decide"))
	case len(s.Refs) > record.MaxReportStarts:
		return s, person("report-too-large:"+it.Incarnation.String(), fmt.Errorf("it has %d frames", len(s.Refs)))
	}
	if a.survey.sets == nil {
		a.survey.sets = map[record.UUID]survey.Set{}
	}
	a.survey.sets[node] = s
	return s, nil
}

// reportOf is S1 at one node.
func (a *Attempt) reportOf(ctx context.Context, node record.UUID) ([]transition.Evidence, error) {
	s, err := a.setOf(ctx, node)
	if err != nil {
		return nil, err
	}
	return frameEvidence(s.Refs)
}

func frameEvidence(refs []record.NormalRef) (out []transition.Evidence, err error) {
	for _, ref := range refs {
		at, err := record.EncodeNormalRef(ref)
		if err != nil {
			return nil, err
		}
		out = append(out, transition.Evidence{Class: transition.ClassFrame, Digest: ref.SHA256, Locator: at})
	}
	return out, nil
}

// keptAt is S2 at one node: it keeps the report of the other one, and has every frame that the other one has.
func (a *Attempt) keptAt(ctx context.Context, node record.UUID) ([]transition.Evidence, error) {
	if refs, ok := a.survey.kept[node]; ok {
		return frameEvidence(refs)
	}
	it, other := a.pairAt(node)
	if _, err := a.setOf(ctx, node); err != nil { // a node keeps no report before its own
		return nil, err
	}
	s, err := a.whole(ctx, other.Node)
	if err != nil {
		return nil, err
	}
	way, _, err := a.courier()
	if err != nil {
		return nil, err
	}
	// The frames first: the report names them, and if the disk of the reporter is lost in between, a report that is kept would name what nobody has any more
	// (docs/spec/Takeover/24-a-new-disk.md, "A disk that is lost within a takeover").
	if err := way.Bring(ctx, s, other, it); err != nil {
		return nil, err
	}
	refs, err := way.Keep(ctx, s, it)
	if err != nil {
		return nil, err
	}
	if a.survey.kept == nil {
		a.survey.kept = map[record.UUID][]record.NormalRef{}
	}
	a.survey.kept[node] = refs
	a.survey.lighten(other.Node)
	return frameEvidence(refs)
}

// lighten lets the frames of a report go once the other node keeps it too. A report can be large, and this process is a node
// of the pair itself.
func (s *surveyed) lighten(node record.UUID) {
	set := s.sets[node]
	set.Frames = nil
	s.sets[node] = set
}

// whole is setOf with the frames, which are asked for again if they were let go.
func (a *Attempt) whole(ctx context.Context, node record.UUID) (survey.Set, error) {
	had, err := a.setOf(ctx, node)
	if err != nil || len(had.Frames) > 0 {
		return had, err
	}
	delete(a.survey.sets, node)
	s, err := a.setOf(ctx, node)
	if err == nil && !slices.Equal(s.Refs, had.Refs) {
		err = person("report-invalid:"+node.String(), errors.New("it gives another report than before"))
	}
	if err != nil {
		a.survey.sets[node] = had
	}
	return s, err
}

// excluded is S3: each launch of which the reports speak is closed by C4, beside those that C4 knew. The evidence is
// what C3 had of it. A fence stands for no report.
func (a *Attempt) excluded(ctx context.Context) (out []transition.Evidence, err error) {
	s, err := a.surveyNow(ctx)
	if err != nil {
		return nil, err
	}
	for _, set := range s.Sets {
		for _, r := range set.Records {
			if r.Origin != set.Reporter() && !slices.Contains(s.Excluded, r.Origin) {
				return nil, &passing{"exclusion:" + r.Origin.Incarnation.String(), fmt.Errorf("launch %s of node %s began once, and nothing shows that it is over", r.Origin.Incarnation, r.Origin.Node)}
			}
		}
	}
	return a.exclusions(), nil
}

// exclusions are what C3 has in the log.
func (a *Attempt) exclusions() (out []transition.Evidence) {
	for _, r := range a.log.Records() {
		if r.Type != transition.TypeComplete || r.Step != codeC3 {
			continue
		}
		for _, e := range r.Evidence {
			if e.Class == transition.ClassFence || e.Class == transition.ClassExclusion {
				out = append(out, e)
			}
		}
	}
	return slices.CompactFunc(transition.SortEvidence(out), sameEvidence) // C3 can have been done twice
}

func sameEvidence(x, y transition.Evidence) bool {
	return x.Class == y.Class && x.Digest == y.Digest && string(x.Locator) == string(y.Locator)
}

// surveyNow is all that is known now. The launches are those that C4 looks for, so one that somebody told of since is
// among them only if it is closed too.
func (a *Attempt) surveyNow(ctx context.Context) (s Survey, err error) {
	if ok, err := a.closeStands(ctx); err != nil || !ok {
		return s, errors.Join(err, &passing{"discovery", errors.New("not every launch that is known now was closed at C4")})
	}
	inventory, err := a.inventory(ctx)
	if err != nil {
		return s, err
	}
	s.Authority, s.Cold, s.OwnerStays = a.seen.authority, a.cmd.Cold, a.cmd.OwnerStays
	if _, s.Promise, err = a.courier(); err != nil {
		return s, err
	}
	speaks := map[record.Launch]bool{}
	for _, l := range a.seen.pair {
		set, err := a.setOf(ctx, l.Node)
		if err != nil {
			return s, err
		}
		s.Sets = append(s.Sets, set)
		for _, r := range set.Records {
			speaks[r.Origin] = true
		}
	}
	for _, l := range launchesOf(inventory) {
		if l != a.seen.pair[0] && l != a.seen.pair[1] {
			s.Excluded = append(s.Excluded, l)
		}
		if !speaks[l] {
			s.Missing = append(s.Missing, l)
		}
	}
	return s, nil
}

// equivalents is S4. Without a proof for each launch that is missing the attempt waits for its report. A person can bring
// the disk back, or end the attempt.
func (a *Attempt) equivalents(ctx context.Context) (basis survey.Basis, err error) {
	s, err := a.surveyNow(ctx)
	if err != nil || len(s.Missing) == 0 {
		return basis, err
	}
	var proven []selection.Equivalent
	if by := a.c.cfg.Close.Survey.Equivalents; by != nil {
		if proven, err = by(ctx, s); err != nil && (WaitReason(err) != "" || errors.As(err, new(*surveyEnd))) {
			return basis, err
		}
	}
	var stands []selection.Equivalent
	for _, l := range s.Missing {
		i := slices.IndexFunc(proven, func(e selection.Equivalent) bool { return e.Missing == l && e.Proof != selection.FrontierUnproven })
		if err != nil || i < 0 {
			return basis, &passing{"report:" + l.Incarnation.String(), errors.Join(fmt.Errorf("nobody has a report of launch %s of node %s, and nothing proves what it did", l.Incarnation, l.Node), err)}
		}
		stands = append(stands, proven[i])
	}
	return survey.BasisOf(stands), nil
}

// givenUpName begins what the evidence of S4 is a digest of.
const givenUpName = "HOMELABFS-GIVEN-UP/1\x00"

// givenUp is S4 with its evidence: each launch that was given up, and on what its own clients rest. Nothing else in the log says
// afterwards why a sequencer without a report was no reason to wait.
func (a *Attempt) givenUp(ctx context.Context) (out []transition.Evidence, err error) {
	basis, err := a.equivalents(ctx)
	for _, l := range basis.GivenUp {
		at := slices.Concat(l.Node[:], l.Incarnation[:])
		out = append(out, transition.Evidence{Class: transition.ClassAcknowledge, Digest: sha256.Sum256(slices.Concat([]byte(givenUpName), []byte{byte(basis.Own)}, at)), Locator: at})
	}
	return out, err
}

// surveyCloses is S5: S4 again, both reports are where S2 put them, and both disks make the same survey. The evidence is the
// last frame of each report, which ends it, and the digest of the survey, which stands once for both nodes. L1
// hands that to each of them, and neither uses another survey.
func (a *Attempt) surveyCloses(ctx context.Context) ([]transition.Evidence, error) {
	basis, err := a.equivalents(ctx)
	if err != nil {
		return nil, err
	}
	var sets [2]survey.Set
	var ends []record.NormalRef
	pair := a.seen.pair
	for i, l := range pair {
		if _, err := a.keptAt(ctx, l.Node); err != nil {
			return nil, err
		}
		if sets[i], err = a.setOf(ctx, l.Node); err != nil {
			return nil, err
		}
		ends = append(ends, sets[i].Refs[len(sets[i].Refs)-1])
	}
	way, _, err := a.courier()
	if err != nil {
		return nil, err
	}
	var says [2]record.ReportSaid
	for i, l := range pair { // each node decides by what S4 proved, and by no word that somebody gives it later
		if says[i], err = way.Says(ctx, sets[1-i], l); err != nil {
			return nil, err
		}
		says[i].GivenUp, says[i].Own = basis.GivenUp, uint8(basis.Own)
	}
	digest, err := way.Agree(ctx, pair, says)
	if err != nil {
		return nil, err
	}
	ev, err := frameEvidence(ends)
	return append(ev, transition.Evidence{Class: transition.ClassAcknowledge, Digest: digest, Locator: slices.Concat(pair[0].Node[:], pair[0].Incarnation[:])}), err
}
