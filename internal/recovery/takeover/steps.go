package takeover

// D1, D2 and D5, the steps that this node makes alone.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

const (
	codeD1 uint16 = 17
	codeD2 uint16 = 18
	codeD5 uint16 = 21
)

const reasonRestored = "etcd-restored"

// discoverer is the action of D1 to D5 for one attempt.
type discoverer struct{ a *Attempt }

var _ transition.Discoverer = discoverer{}

// Participants are the two nodes of the pair, for D3 and D4. A is not asked: C3 is what stops it.
func (d discoverer) Participants(context.Context, transition.Request) ([]record.UUID, error) {
	asked, ok, err := d.a.c.asked(d.a.id)
	if err == nil && !ok {
		err = errors.New("takeover: D3 without what D1 found")
	}
	return []record.UUID{asked.Found.Pair[0].Node, asked.Found.Pair[1].Node}, err
}

func (d discoverer) Perform(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	switch r.Step.Code {
	case codeD1:
		return d.a.discover(ctx)
	case codeD2:
		return d.a.reserve(ctx)
	case codeD5:
		return d.a.recheck(ctx)
	}
	return d.a.ask(ctx, r)
}

// Verify reads again what the evidence is of. It has no effect, but for the end of the attempt.
func (d discoverer) Verify(ctx context.Context, r transition.Request, ev []transition.Evidence) (bool, error) {
	if d.a.past {
		return true, nil
	}
	var now []transition.Evidence
	switch r.Step.Code {
	case codeD1, codeD5:
		f, err := d.a.c.cfg.Facts(ctx, d.a.c.self().Node)
		if errors.Is(err, ErrLookRuns) {
			return false, &passing{reasonOtherLook, err}
		}
		if err != nil {
			return false, &passing{"discovery", err}
		}
		hash, err := record.NormalAuthorityHash(f.Authority)
		if err != nil {
			return false, err
		}
		now = authorityEvidence(hash)
	case codeD2:
		rec, why, err := d.a.readReserved(ctx)
		if err == nil && why != "" { // the step rule would only say that the evidence is not there
			_, err = d.a.lost(ctx, why)
		}
		if err != nil && noAnswer(err) {
			err = &passing{BlockEtcdAnswer, err}
		}
		if err != nil || why != "" {
			return false, err
		}
		if now, err = reservedEvidence(rec); err != nil {
			return false, err
		}
	default:
		p, err := d.a.c.cfg.Asks.Load(ctx, keyOf(r))
		if err != nil {
			return false, err
		}
		if now, err = answerEvidence(p.Stored); err != nil {
			return false, err
		}
	}
	return slices.EqualFunc(transition.SortEvidence(now), transition.SortEvidence(ev), func(x, y transition.Evidence) bool {
		return x.Class == y.Class && x.Digest == y.Digest && bytes.Equal(x.Locator, y.Locator)
	}), nil
}

func authorityEvidence(hash record.Hash) []transition.Evidence {
	return []transition.Evidence{{Class: transition.ClassAuthority, Digest: hash}}
}

// stop ends the attempt, first in the log of the asks. The outcome is what the attempt log gets.
func (a *Attempt) stop(ctx context.Context, action participant.AskAction, problem string) (transition.Outcome, error) {
	if err := a.end(ctx, action, problem); err != nil {
		return transition.Outcome{}, err
	}
	a.over.Detail = a.detail
	if a.over.Superseded {
		return transition.Outcome{Superseded: true}, nil
	}
	return transition.Outcome{Hold: a.over.Hold, Reason: a.over.Reason}, nil
}

// against is what the lines of a look mean for an attempt that has begun.
func (a *Attempt) against(ctx context.Context, l lines) (transition.Outcome, error) {
	h, reason := l.hold()
	a.detail = l.text()
	if h == transition.Waiting {
		return transition.Outcome{Hold: h, Reason: reasonText(reason)}, nil
	}
	return a.stop(ctx, participant.AskNeedsOperator, reason)
}

// noEmergency is the look right before something that others see. A caller that left ends nothing.
func (a *Attempt) noEmergency(ctx context.Context) (out transition.Outcome, ok bool, err error) {
	var l lines
	l.emergency(a.c.cfg.Emergency(ctx))
	if len(l) == 0 || ctx.Err() != nil {
		return out, len(l) == 0, ctx.Err()
	}
	out, err = a.against(ctx, l)
	return out, false, err
}

// discover is D1: the look again, now for the attempt, and what it found into the log.
func (a *Attempt) discover(ctx context.Context) (transition.Outcome, error) {
	s, l, err := a.c.look(ctx, a.cmd, a.id)
	asked, _, bad := a.c.asked(a.id)
	if err = errors.Join(err, bad); err != nil || len(l) > 0 || s.pair != a.pair || asked.Finds() {
		// First of all, as what comes next can end the attempt. Else it follows what D1 found.
		if err = errors.Join(err, a.keep(ctx, s.authority)); err != nil {
			return transition.Outcome{}, err
		}
	}
	if len(l) > 0 {
		return a.against(ctx, l)
	}
	if s.pair != a.pair { // the attempt log has to name the pair, for when the log of the asks is moved away
		return a.stop(ctx, participant.AskSuperseded, "changed:pair")
	}
	if what := differs(asked.Found, a.c.found(a.cmd, s)); asked.Finds() && what != "" {
		return a.stop(ctx, participant.AskSuperseded, "changed:"+what)
	}
	if err := a.c.cfg.Asks.Found(ctx, a.id, a.c.found(a.cmd, s)); err != nil {
		return transition.Outcome{}, err
	}
	a.seen = &s
	if err := a.keep(ctx, s.authority); err != nil {
		return transition.Outcome{}, err
	}
	return transition.Outcome{Members: []record.UUID{s.volume()}, Evidence: authorityEvidence(a.cmd.Authority)}, nil
}

// differs names what D5 finds other than D1, empty for nothing.
func differs(was, is participant.AskFound) string {
	switch {
	case !slices.Equal(was.Members, is.Members):
		return "volumes"
	case !slices.Equal(was.Predecessors, is.Predecessors):
		return "authority"
	case was.Pair != is.Pair:
		return "pair"
	case !slices.Equal(was.Activations, is.Activations):
		return "activation"
	case was.Revision != is.Revision || was.Controller != is.Controller || was.Trigger != is.Trigger:
		return "controller"
	}
	return ""
}

// reserve is D2. It holds the lock of the asker, so that no reply can name a registry revision
// that forbids the reservation while it is made.
func (a *Attempt) reserve(ctx context.Context) (out transition.Outcome, err error) {
	if a.seen == nil {
		return out, errors.New("takeover: D2 without a look of this process")
	}
	if out, ok, err := a.noEmergency(ctx); !ok || err != nil {
		return out, err
	}
	err = a.c.asker.Reserve(ctx, []record.UUID{a.seen.volume()}, func(ctx context.Context) error {
		out, err = a.reserveLocked(ctx)
		return err
	})
	if errors.Is(err, participant.ErrRegistryBehind) {
		return a.stop(ctx, participant.AskNeedsOperator, BlockKept)
	}
	return out, err
}

// reserveLocked reads the record of the attempt first and after every end of the transaction: only
// that says what became of it, also if the answer was lost, late or of an earlier try.
func (a *Attempt) reserveLocked(ctx context.Context) (transition.Outcome, error) {
	rec, why, err := a.readReserved(ctx)
	if err == nil && why == gone && a.reserved == nil {
		_, tried := a.c.cfg.Etcd.Reserve(ctx, a.reserveRequest())
		if ctx.Err() != nil {
			return transition.Outcome{}, ctx.Err()
		}
		if rec, why, err = a.readReserved(ctx); err == nil && why == gone {
			return a.notReserved(ctx, tried)
		}
	}
	switch {
	case err != nil:
		return a.unread(ctx, err)
	case why != "":
		return a.lost(ctx, why)
	}
	h := rec.Attempt.Reserved[0].History
	if epoch, term := a.seen.etcd.Next(a.seen.volume()); h.Epoch < epoch || h.CoordinatorTerm < term { // the look compared those with every floor
		return a.stop(ctx, participant.AskNeedsOperator, reasonRestored)
	}
	a.reserved = &rec // before the write: also if that fails, there is no second transaction
	if err := a.c.cfg.Asks.Reserved(ctx, a.id, participant.AskReserved{Epoch: h.Epoch, Term: h.CoordinatorTerm, Revision: uint64(rec.Revision)}); err != nil {
		return transition.Outcome{}, err
	}
	ev, err := reservedEvidence(rec)
	return transition.Outcome{Evidence: ev}, err
}

// lost ends the attempt for what readReserved found instead of its reservation.
func (a *Attempt) lost(ctx context.Context, why string) (transition.Outcome, error) {
	if why == gone || why == reasonRestored {
		return a.stop(ctx, participant.AskNeedsOperator, reasonRestored)
	}
	return a.stop(ctx, participant.AskSuperseded, why)
}

func (a *Attempt) reserveRequest() coord.ReserveRequest {
	e := a.seen.etcd
	r := coord.ReserveRequest{Attempt: a.id, Controller: coord.Launch(a.c.self()), Trigger: coord.Trigger(a.cmd.trigger(a.seen.authority)), PolicyRevision: e.Policy.Revision,
		Members:      []coord.MemberRevision{{Volume: a.seen.volume(), Revision: e.Grant.Revision}},
		Predecessors: []string{hex.EncodeToString(a.cmd.Authority[:])}}
	if e.Reservation != nil { // exactly the attempt that has the volume in etcd, and none of the log here
		r.Supersedes = []record.UUID{e.Reservation.Reservation.Attempt}
	}
	return r
}

// notReserved: etcd does not have the attempt, and tried is what the transaction said. Nobody was asked.
func (a *Attempt) notReserved(ctx context.Context, tried error) (transition.Outcome, error) {
	switch {
	case tried == nil:
		return a.stop(ctx, participant.AskNeedsOperator, reasonRestored)
	case errors.Is(tried, coord.ErrConflict), errors.Is(tried, coord.ErrRediscover):
		return a.stop(ctx, participant.AskSuperseded, "race-lost")
	}
	return a.unread(ctx, tried)
}

// unread is an etcd that did not answer, or not well. Only the first passes by itself.
func (a *Attempt) unread(ctx context.Context, err error) (transition.Outcome, error) {
	if ctx.Err() != nil {
		return transition.Outcome{}, ctx.Err()
	}
	var l lines
	l.unread(err)
	return a.against(ctx, l)
}

// gone is that etcd has no such attempt.
const gone = "attempt-gone"

// readReserved reads the record of the attempt and the reservation. why is empty if both are what this
// attempt wrote, and once D2 is done, what D2 read.
func (a *Attempt) readReserved(ctx context.Context) (rec coord.AttemptRecord, why string, err error) {
	rec, err = a.c.cfg.Etcd.GetAttempt(ctx, a.id)
	if errors.Is(err, coord.ErrNotFound) {
		return rec, gone, nil
	}
	if err != nil {
		return rec, "", err
	}
	if a.reserved != nil && !reflect.DeepEqual(rec, *a.reserved) {
		return rec, reasonRestored, nil
	}
	want := a.reserveRequest()
	x := rec.Attempt
	if x.Controller != want.Controller || x.Trigger != want.Trigger || !slices.Equal(x.Predecessors, want.Predecessors) || !slices.Equal(x.Supersedes, want.Supersedes) ||
		x.PolicyRevision != want.PolicyRevision || len(x.Reserved) != 1 || x.Reserved[0].Volume != want.Members[0].Volume || x.Reserved[0].ExpectedGrant != want.Members[0].Revision {
		return rec, reasonRestored, nil
	}
	r, err := a.c.cfg.Etcd.GetReservation(ctx, x.Reserved[0].Volume)
	switch {
	case errors.Is(err, coord.ErrNotFound):
		return rec, reasonRestored, nil
	case err != nil:
		return rec, "", err
	case r.Reservation.Attempt != a.id:
		return rec, reservedBy + r.Reservation.Attempt.String(), nil
	case r.Revision != rec.Revision || r.Reservation.History != x.Reserved[0].History:
		return rec, reasonRestored, nil
	}
	return rec, "", nil
}

// reservedEvidence is of the two values as etcd has them: coord writes them as this does.
func reservedEvidence(rec coord.AttemptRecord) ([]transition.Evidence, error) {
	x := rec.Attempt
	m := x.Reserved[0]
	of := func(key string, v any) (transition.Evidence, error) {
		raw, err := json.Marshal(v)
		return transition.Evidence{Class: transition.ClassEtcd, Digest: sha256.Sum256(raw), Locator: binary.BigEndian.AppendUint64([]byte(key), uint64(rec.Revision))}, err
	}
	attempt, err1 := of(coord.AttemptKey(x.Cluster, x.Attempt), x)
	volume, err2 := of(coord.ReservationKey(x.Cluster, m.Volume), coord.Reservation{Format: 1, Cluster: x.Cluster, Volume: m.Volume, Attempt: x.Attempt, Members: x.Members, History: m.History})
	return []transition.Evidence{attempt, volume}, errors.Join(err1, err2)
}

// unchanged reads whether the attempt still has what D2 reserved, and whether the authority that D1
// found is still the active one: Reserve compared the policy and the grant, not the activation.
func (a *Attempt) unchanged(ctx context.Context) (out transition.Outcome, ok bool, err error) {
	if a.reserved == nil {
		return out, false, errors.New("takeover: an ask without the reservation of D2")
	}
	stop := func(action participant.AskAction, why string) (transition.Outcome, bool, error) {
		out, err := a.stop(ctx, action, why)
		return out, false, err
	}
	_, why, err := a.readReserved(ctx)
	if err != nil {
		out, err = a.unread(ctx, err)
		return out, false, err
	}
	o, err := a.c.cfg.Etcd.Observe(ctx, a.seen.volume())
	was := a.seen.etcd
	switch {
	case why != "":
		out, err := a.lost(ctx, why)
		return out, false, err
	case err != nil:
		out, err = a.unread(ctx, err)
		return out, false, err
	case a.began(codeI4) && o.Activation != nil && o.Activation.Activation.Attempt == a.id: // a late I4 of this process, which the next try reads
		return out, false, WaitFor(BlockEtcdChanged, errors.New("the activation of this attempt came now"))
	case o.Store != was.Store || o.Grant == nil || o.Activation == nil || o.Grant.Revision < was.Grant.Revision || o.Activation.Revision < was.Activation.Revision:
		return stop(participant.AskNeedsOperator, reasonRestored)
	case !reflect.DeepEqual(o.Activation, was.Activation) || !reflect.DeepEqual(o.Grant, was.Grant):
		return stop(participant.AskSuperseded, "changed:activation")
	}
	return out, true, nil
}

// recheck is D5: the look once more, now that both nodes are stopped, compared with D1 and D2.
func (a *Attempt) recheck(ctx context.Context) (transition.Outcome, error) {
	asked, ok, err := a.c.asked(a.id)
	if err != nil || !ok || a.seen == nil {
		return transition.Outcome{}, errors.Join(err, fmt.Errorf("takeover: D5 without what D1 found (%t)", ok))
	}
	if out, ok, err := a.unchanged(ctx); !ok || err != nil {
		return out, err
	}
	s, l, err := a.c.look(ctx, a.cmd, a.id)
	if err = errors.Join(err, a.keep(ctx, a.seen.authority)); err != nil { // first of all, as what comes next can end the attempt
		return transition.Outcome{}, err
	}
	if x := s.etcd.Activation; a.began(codeI4) && x != nil && x.Activation.Attempt == a.id { // as in unchanged, a few reads later
		return transition.Outcome{}, WaitFor(BlockEtcdChanged, errors.New("the activation of this attempt came now"))
	}
	for _, by := range s.launches { // before the lines, which would only say that B is another one
		if by != (record.Launch{}) && by != asked.Found.Pair[0] && by != asked.Found.Pair[1] {
			return a.stop(ctx, participant.AskNeedsOperator, "other-launch:"+by.Node.String())
		}
	}
	if a.began(codeI3) { // the successor that took the last room is that of this attempt
		l = slices.DeleteFunc(l, func(x Line) bool { return x.Name == BlockRoom })
	}
	if len(l) > 0 {
		return a.against(ctx, l)
	}
	what := differs(asked.Found, a.c.found(a.cmd, s))
	if what == "" && s.etcd.Policy.Revision != a.seen.etcd.Policy.Revision {
		what = "policy"
	}
	if what == "" && !reflect.DeepEqual(s.etcd.Grant, a.seen.etcd.Grant) {
		what = "grant"
	}
	if what != "" {
		return a.stop(ctx, participant.AskSuperseded, "changed:"+what)
	}
	return transition.Outcome{Members: []record.UUID{s.volume()}, Evidence: authorityEvidence(a.cmd.Authority)}, nil
}
