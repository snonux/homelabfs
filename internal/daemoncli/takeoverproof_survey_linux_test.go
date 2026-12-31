//go:build linux

package daemoncli

// S1 and S2 of a takeover over real daemons (task ad5, T8b): behind the four steps the controller has both nodes of the
// pair report on real takeover sessions. A stands for a node that is gone: nobody asks it, and nobody reads its disk.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/transport"
)

// surveying is the controller l behind C2.
type surveying struct {
	*lead
	sessions *takeover.ReportSessions
	promise  record.TransitionPromise
	raw      []byte
	sent     int // asks, also those that a fault repeats
	pair     [3]record.Launch
	agreed   record.Hash // of the survey at S5
	late     takeover.ReportCall
	// before may lose an ask, and after an answer. Nil changes nothing.
	before, after func(q takeover.ReportCall) error
}

// surveys is the survey under the promise raw, by the launches that the nodes have now.
func (l *lead) surveys(raw []byte) *surveying {
	l.t.Helper()
	x := &surveying{lead: l, raw: raw, sessions: l.reportSessions(), pair: [3]record.Launch{1: l.p.launch(1), 2: l.p.launch(2)}}
	var err error
	if x.promise, err = record.DecodeTransitionPromise(raw); err != nil {
		l.t.Fatal(err)
	}
	return x
}

func (l *lead) reportSessions() *takeover.ReportSessions {
	s := &takeover.ReportSessions{Self: l.me.Node, Clock: transport.WallClock(),
		Own: func(ctx context.Context, q takeover.ReportCall) (record.ReportPart, error) {
			return l.p.serves[l.m].node.AskReport(ctx, q.Authority, q.Closure, q.Ask)
		},
		Dial: func(ctx context.Context, node record.UUID) (participant.Ends, participant.Carrier, error) {
			s, err := l.open(ctx, l.p.indexOf(node))
			if err != nil {
				return participant.Ends{}, nil, err
			}
			i := s.Info()
			return participant.Ends{Cluster: uuidN(1), Session: i.Session, Self: l.me, Peer: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}, s.TakeoverSession, nil
		}}
	l.t.Cleanup(s.Close)
	return s
}

func (x *surveying) courier() takeover.Courier {
	c := takeover.Courier{Ask: x.asks, NewID: func() (id record.UUID, err error) { _, err = rand.Read(id[:]); return id, err },
		Wait: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		}}
	c.Call.Authority, c.Call.Closure = x.hash, x.auth.Closure
	c.Call.Ask.Attempt, c.Call.Ask.Promise = x.attempt.Attempt, sha256.Sum256(x.raw)
	return c
}

func (x *surveying) asks(ctx context.Context, q takeover.ReportCall) (record.ReportPart, error) {
	x.sent++
	if x.before != nil {
		if err := x.before(q); err != nil {
			return record.ReportPart{}, err
		}
	}
	part, err := x.sessions.Ask(ctx, q)
	if err == nil && x.after != nil {
		err = x.after(q)
	}
	return part, err
}

// exchange is S1 and S2 at both nodes, and S5.
func (x *surveying) exchange() (sets [3]survey.Set, err error) {
	ctx, cancel := context.WithTimeout(x.t.Context(), proofPatience)
	defer cancel()
	way := x.courier()
	var says [3]record.ReportSaid
	for _, m := range []int{1, 2} {
		if sets[m], err = way.Report(ctx, x.auth, x.promise, x.pair[m]); err != nil {
			return sets, err
		}
	}
	for _, m := range []int{1, 2} {
		if _, err = way.Keep(ctx, sets[3-m], x.pair[m]); err == nil {
			err = way.Bring(ctx, sets[3-m], x.pair[3-m], x.pair[m])
		}
		if err != nil {
			return sets, err
		}
	}
	gone := x.auth.Sequencer // S4: no client was at A
	proven, err := survey.LostSequencer(survey.Attempt{Authority: x.auth, Promise: x.promise, Excluded: []record.Launch{gone}, NoOwnWrites: true},
		[]record.Launch{gone}, slices.Concat(sets[1].Records, sets[2].Records))
	if err != nil {
		for _, m := range []int{1, 2} {
			for _, r := range sets[m].Records {
				x.t.Logf("daemon %d reports state %d, RAM lost %v, of %v by %v", m, r.State, r.LostRAM, r.Origin, r.Reporter)
			}
		}
		return sets, err
	}
	basis := survey.BasisOf(proven)
	for _, m := range []int{1, 2} {
		if says[m], err = way.Says(ctx, sets[3-m], x.pair[m]); err != nil {
			return sets, err
		}
		says[m].GivenUp, says[m].Own = basis.GivenUp, uint8(basis.Own)
	}
	x.agreed, err = way.Agree(ctx, [2]record.Launch(x.pair[1:]), [2]record.ReportSaid(says[1:]))
	return sets, err
}

// passes repeats the exchange while nothing but messages goes wrong.
func (x *surveying) passes() [3]survey.Set {
	x.t.Helper()
	for tries := 0; ; tries++ {
		sets, err := x.exchange()
		if err == nil {
			return sets
		}
		if tries > 100 || takeover.WaitReason(err) == "" {
			x.t.Fatalf("after %d asks: %v", x.sent, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// same: each of the nodes in this process has the survey of both from its own disk, and it is the one of S5.
func (x *surveying) same(nodes ...int) (out survey.Both) {
	x.t.Helper()
	var first [][]record.NormalRef
	for i, m := range nodes {
		both, err := x.p.serves[m].node.SurveyedPair(x.t.Context(), x.me, x.promise, x.agreed)
		for until := time.Now().Add(proofPatience); errors.Is(err, normalnode.ErrDoorBusy) && time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
			both, err = x.p.serves[m].node.SurveyedPair(x.t.Context(), x.me, x.promise, x.agreed)
		}
		if err != nil {
			x.t.Fatalf("daemon %d: %v", m, err)
		}
		refs := refsOf(x.t, both.Disks)
		if i == 0 {
			out, first = both, refs
		} else if !slices.EqualFunc(first, refs, slices.Equal[[]record.NormalRef]) {
			x.t.Fatalf("daemon %d has another survey than daemon %d", m, nodes[0])
		}
	}
	return out
}

func refsOf(t *testing.T, disks []survey.Disk) (out [][]record.NormalRef) {
	t.Helper()
	for _, d := range disks {
		for _, j := range d.Journals {
			var refs []record.NormalRef
			for _, raw := range j.Frames {
				ref, err := record.NormalReference(raw)
				if err != nil {
					t.Fatal(err)
				}
				refs = append(refs, ref)
			}
			out = append(out, refs)
		}
	}
	return out
}

// cut wants each write that a client was told of in the cut that these two disks give, without A's (survey.LostSequencer). No
// client was at A. There is always a cut: a grant that A's death left open has no effect.
func (x *surveying) cut(both survey.Both) {
	x.t.Helper()
	a, disks, reports := both.Attempt(x.auth, x.promise), both.Disks, both.Reports
	d, err := survey.Decide(a, reports)
	if err != nil || !d.Ready() {
		x.t.Fatalf("no cut: %v, %+v", err, d.Blocks)
	}
	var commits []record.NormalRef
	for _, s := range d.Cut {
		if s.Outcome == selection.OutcomeCommit {
			commits = append(commits, s.Grant)
		}
	}
	written := x.written(disks, commits)
	for _, data := range x.p.done() {
		if !written[data] {
			x.t.Errorf("%q is acknowledged, and it is no commit", data)
		}
	}
	x.t.Logf("%d slots, %d writes acknowledged of %d", len(d.Cut), len(x.p.done()), len(written))
}

// written are the bytes of the writes that these grants gave.
func (x *surveying) written(disks []survey.Disk, commits []record.NormalRef) map[string]bool {
	x.t.Helper()
	grants, err := nextview.FromDisks(disks)
	if err != nil {
		x.t.Fatal(err)
	}
	out := map[string]bool{}
	for _, ref := range commits {
		raw, ok := grants.Grant(ref)
		if !ok {
			x.t.Fatalf("no disk has the grant %d", ref.Sequence)
		}
		f, err := record.DecodeNormal(raw)
		if err != nil {
			x.t.Fatal(err)
		}
		if w, ok := f.Payload.(record.NormalGrant).Mutation.Intent.Arguments.(record.Write); ok {
			out[string(w.Data)] = true
		}
	}
	return out
}

// Messages are lost, come twice and come late, and sessions end, at every ask in turn. Both nodes end with the same
// survey, and it has every write that a client was told of.
func TestProofSurvey(t *testing.T) {
	for _, at := range []int{1, 2} {
		t.Run(fmt.Sprintf("controller at %d", at), func(t *testing.T) {
			t.Parallel()
			p := newProof(t, startEtcdMembers(t, 1), "", nil).serve(proofOptions())
			l := p.leadAt(at, nil)
			if err := l.reserves(60); err != nil {
				t.Fatal(err)
			}
			early := l.surveys(l.request(participant.StepRights, l.p.launch(1)).Closes[0].Promise)
			if _, err := early.exchange(); takeover.WaitReason(err) == "" {
				t.Fatalf("a report before the promise: %v", err)
			}
			l.everyStep()
			x := l.surveys(l.result(participant.StepRights, 1).Promise)
			for n := 1; ; n++ {
				x.sent = 0
				x.fails(n)
				_, err := x.exchange()
				if x.sent < n {
					break
				}
				if err != nil && takeover.WaitReason(err) == "" {
					t.Fatalf("message %d: %v", n, err)
				}
			}
			x.before, x.after = nil, nil
			sets := x.passes()
			if sets[1].Unknown() || sets[2].Unknown() {
				t.Fatal("a report with a mark")
			}
			p.ends()
			p.moreAfter()
			x.cut(x.same(1, 2))
		})
	}
}

// Behind S5 both daemons choose the same cut, write the same recovery and build the same view, while each ask of it fails in
// turn, and a repeat writes nothing. Every write that a client was told of is in that cut. Then
// both store the successor, and etcd activates it.
func TestProofChoice(t *testing.T) {
	p := newProof(t, startEtcdMembers(t, 1), "", func(c *catchUpCluster) {
		c.settings = record.SettingsManifest(false)
		c.retirement(true)
	}).serve(proofOptions())
	l := p.leadAt(2, nil)
	l.selected = p.firstCertificate()
	if err := l.reserves(60); err != nil {
		t.Fatal(err)
	}
	l.everyStep()
	x := l.surveys(l.result(participant.StepRights, 1).Promise)
	sets := x.passes()
	next, err := resolved.Successor(x.auth, x.promise, record.UUID(l.attempt.Reserved[0].History.Configuration), [2]record.Launch(x.pair[1:]), []record.Hash{fenceOf(l.attempt.Attempt)}) // of what C3 would show
	if err != nil {
		t.Fatal(err)
	}
	var first [3]record.ReportChosen
	for n := range 12 {
		if n > 0 {
			x.sent = 0
			x.fails(n)
		}
		says, err := x.chooses(record.ReportChoice{Survey: x.agreed, Successor: next})
		if n == 0 && err == nil {
			first = says
		}
		if err != nil && (n == 0 || takeover.WaitReason(err) == "") || err == nil && !reflect.DeepEqual(says, first) {
			t.Fatalf("message %d: %+v, and first %+v: %v", n, says, first, err)
		}
	}
	x.before, x.after = nil, nil
	p.ends()
	p.moreAfter()
	x.cut(x.same(1, 2))
	if both, err := p.serves[1].node.SurveyedPair(t.Context(), p.launch(1), x.promise, x.agreed); err == nil || both.Disks != nil { // the controller is at 2
		t.Error("the survey is for whoever asks")
	}
	t.Logf("the recoveries are frames %d and %d", first[1].At.Sequence, first[2].At.Sequence)
	x.installs(sets, next, first)
	p.moreAfter()
}

// firstCertificate is the first one of A, which every copy of its journal has.
func (p *proof) firstCertificate() *record.NormalRef {
	p.t.Helper()
	for _, j := range p.journalsOf(0) {
		for _, raw := range j.Frames {
			if ref, err := record.NormalReference(raw); err == nil && ref.Kind == record.NormalSelectionKind {
				return &ref
			}
		}
	}
	p.t.Fatal("A selected nothing")
	return nil
}

// chooses is L1 to M4, and gives where each node has its recovery.
func (x *surveying) chooses(q record.ReportChoice) (says [3]record.ReportChosen, err error) {
	ctx, cancel := context.WithTimeout(x.t.Context(), proofPatience)
	defer cancel()
	way := x.courier()
	for _, what := range []uint8{record.ReportSelect, record.ReportRecover, record.ReportView} {
		for _, m := range []int{1, 2} {
			if says[m], err = way.Choice(ctx, what, x.pair[m], q); err != nil {
				return says, err
			}
		}
		if what == record.ReportSelect {
			if says[1] != says[2] {
				x.t.Fatalf("daemon 1 says %+v\ndaemon 2 says %+v", says[1], says[2])
			}
			agreed := says[1]
			q.Agreed = &agreed
		}
	}
	return says, nil
}

// fails has ask n go wrong, in one of five ways by turns.
func (x *surveying) fails(n int) {
	x.before = func(q takeover.ReportCall) error {
		if x.sent != n {
			return nil
		}
		switch n % 5 {
		case 0:
			return errMessageLost
		case 1: // twice at once, on two sessions
			other := x.reportSessions()
			defer other.Close()
			_, err := other.Ask(x.t.Context(), q)
			return err
		case 2:
			x.sessions.Close()
		}
		return nil
	}
	x.after = func(q takeover.ReportCall) error {
		switch {
		case x.sent == n && n%5 == 3:
			return errMessageLost
		case x.sent == n+3 && n%5 == 4 && x.late.Authority != (record.Hash{}): // an ask that was answered long ago
			other := x.reportSessions()
			defer other.Close()
			_, _ = other.Ask(x.t.Context(), x.late)
		case x.sent == n:
			x.late = q
		}
		return nil
	}
}

// The other node of the pair is killed with kill -9 at each ask to it, while the ask is on its way or once it is
// answered. Its next launch is held and is no part of the pair, so the attempt can go no further. The next attempt
// seals both disks again, and its survey has every write that a client was told of.
func TestProofSurveyWithAKill(t *testing.T) {
	const asks = 6 // to one node: its report, what it holds twice, its journal, the report of the other and its frames
	for n := range 2 * asks {
		victim, when := 1+n%2, []int{killNow, killAnswered}[(n/2)%2]
		t.Run(fmt.Sprintf("ask %d, %d, daemon %d", n/2+1, when, victim), func(t *testing.T) {
			t.Parallel()
			p := newProof(t, startEtcdMembers(t, 1), "", nil).serveBeside(victim, nil)
			l := p.leadAt(3-victim, nil)
			if err := l.reserves(60); err != nil {
				t.Fatal(err)
			}
			l.goesThrough(victim)
			x := l.surveys(l.result(participant.StepRights, 1).Promise)
			x.killsAt(victim, n/2+1, when)
			_, err := x.exchange()
			for tries := 0; err != nil && takeover.WaitReason(err) != "" && tries < 200; tries++ {
				time.Sleep(20 * time.Millisecond)
				_, err = x.exchange()
			}
			if err == nil { // the kill came behind the last ask to that node: S5 asks each once more
				_, err = x.exchange()
			}
			if len(p.lives[victim]) != 2 {
				t.Fatalf("only %d asks: %v", x.sent, err)
			}
			if err == nil || !strings.Contains(err.Error(), "another launch") {
				t.Fatalf("the attempt went on with a launch that is over: %v", err)
			}
			x.before, x.after = nil, nil
			if err := l.reserves(61, uuidN(60)); err != nil {
				t.Fatal(err)
			}
			l.goesThrough(victim)
			x = l.surveys(l.result(participant.StepRights, 1).Promise)
			x.passes()
			p.ends()
			p.moreAfter()
			p.victim().ends(t)
			p.published = true
			p.starts(victim)
			x.cut(x.same(1, 2))
		})
	}
}

// killsAt has the victim killed at ask k to it, and started again.
func (x *surveying) killsAt(victim, k, when int) {
	p, seen := x.p, 0
	kill := func() {
		p.victim().kill9(x.t, p.configs[victim])
		p.startsVictim(victim, nil)
		p.held(victim)
	}
	its := func(q takeover.ReportCall) bool { return p.indexOf(q.Ask.To.Node) == victim }
	x.before = func(q takeover.ReportCall) error {
		if its(q) {
			seen++
		}
		if !its(q) || seen != k || when != killNow {
			return nil
		}
		other := x.reportSessions()
		go func() { _, _ = other.Ask(x.t.Context(), q) }()
		time.Sleep(time.Duration(k) * time.Millisecond) // it is on its way, or at work
		kill()
		return errMessageLost
	}
	x.after = func(q takeover.ReportCall) error {
		if its(q) && seen == k && when == killAnswered {
			seen++
			kill()
		}
		return nil
	}
}
