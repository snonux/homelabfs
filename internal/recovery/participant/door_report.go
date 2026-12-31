package participant

// The asks of S1 to V1 at the node (task ad5, T8b, T11 and T12; docs/spec/Takeover/13-building-the-messages.md, "The messages of S1
// and S2"). They are no steps: nothing of them is an answer that the store keeps, as the report is on the disk itself.
// They come through the same door: only the controller of the attempt is heard, nothing is done in an emergency or beside
// a step or an install, and the end of the daemon waits for what they began.

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// They say in an error of the door what runs there.
const (
	codeS1 uint16 = 49
	codeS2 uint16 = 50
	codeS5 uint16 = 53
	codeL1 uint16 = 65
	codeM2 uint16 = 82 // and M3, which is the same at the other node
	codeM4 uint16 = 84
	codeI2 uint16 = 98
	codeI3 uint16 = 99
	codeI5 uint16 = 101
	codeV1 uint16 = 113
)

// ReportRequest is an ask of kind 54 with what its header says. From is the launch that sent it.
type ReportRequest struct {
	From      record.Launch
	Authority record.Hash
	Closure   record.UUID
	Ask       record.ReportAsk
}

// Reporter does what an ask of kind 54 wants. ctx ends with the daemon and not with the ask: a disk can take longer
// for a report than one ask may. It fills all but Ask, and gives no reason with a line end in it.
type Reporter func(ctx context.Context, q ReportRequest) record.ReportPart

// Reports gives the sessions what they answer a ReportAsk with. Call it before Serve.
func (s *Sessions) Reports(r Reporter) { s.reports = r }

// Report answers q by work, for this launch, self. It returns within the time of one ask. If work takes longer it goes on
// by itself, keeps its place, and the answer is BUSY: a repeat is then answered from what it left. What it left if it failed is kept here,
// for the next ask alone.
func (d *Door) Report(ctx context.Context, self record.Launch, q ReportRequest, work Reporter) record.ReportPart {
	out, _ := d.reported(ctx, self, q, work)
	return out
}

// reported is Report, with why nobody worked on q.
func (d *Door) reported(ctx context.Context, self record.Launch, q ReportRequest, work Reporter) (record.ReportPart, error) {
	ctx, end := context.WithTimeout(ctx, d.limit-d.last())
	defer end()
	defer context.AfterFunc(d.life.over, end)()
	out, err := d.report(ctx, q, work)
	if err != nil {
		out = reportRefusal(err)
	}
	out.Ask, out.By = q.Ask.Ask, self
	return out, err
}

// stepOf is the step that q is for.
func stepOf(q record.ReportAsk) uint16 {
	switch q.What {
	case record.ReportSeal:
		return codeS1
	case record.ReportSurvey:
		return codeS5
	case record.ReportSelect:
		return codeL1
	case record.ReportRecover:
		return codeM2
	case record.ReportView:
		return codeM4
	case record.ReportManifest:
		return codeI2
	case record.ReportStored:
		return codeI3
	case record.ReportActivated:
		return codeI5
	case record.ReportServe:
		return codeV1
	}
	return codeS2
}

func (d *Door) report(ctx context.Context, q ReportRequest, work Reporter) (record.ReportPart, error) {
	if d.life.over.Err() != nil {
		return record.ReportPart{}, fmt.Errorf("%w: %w", ErrBusy, errEnds)
	}
	if err := d.askers.right(ctx, q.From, q.Ask.Attempt); err != nil {
		return record.ReportPart{}, err
	}
	k := transition.Key{Attempt: q.Ask.Attempt, Code: stepOf(q.Ask), Instance: q.Ask.To.Node}
	r := Request{Key: k, Closes: []Close{{Predecessor: q.Authority}}}
	noted := d.ask(r) // as a step: the status shows that somebody asks here
	ended, err := d.begin(r)
	if err != nil {
		noted(err)
		return record.ReportPart{}, err
	}
	type result struct {
		part record.ReportPart
		err  error
	}
	came := make(chan result, 1)
	var settled atomic.Bool // whoever sets it says whether the asker still hears of a failure
	go func() {
		part, err := d.works(k, q, work, &settled)
		noted(err)
		ended() // before anybody hears of it
		came <- result{part, err}
	}()
	got, ok := await(ctx, d.last(), came)
	if !ok && settled.CompareAndSwap(false, true) {
		return record.ReportPart{}, errOver
	}
	if !ok { // it failed just now, and only its last words are missing
		got = <-came
	}
	return got.part, got.err
}

func (d *Door) works(k transition.Key, q ReportRequest, work Reporter, settled *atomic.Bool) (record.ReportPart, error) {
	if err := d.emergency(); err != nil {
		return record.ReportPart{}, err
	}
	leave, err := d.place.enter(k)
	if err != nil {
		return record.ReportPart{}, err
	}
	defer leave()
	part, failed := d.failedBefore(q)
	if !failed {
		part = work(d.life.over, q)
	}
	if err := d.emergency(); err != nil {
		return part, err
	}
	if fails := part.State != record.ReportTold && part.State != record.ReportMore; fails && !settled.CompareAndSwap(false, true) {
		d.keepsFailure(q, part)
	}
	return part, nil
}

// reportRefusal is what the asker is told of an ask that nobody worked on, or whose work goes on. One whose right is not shown is told
// nothing of this node but that it cannot read the right yet, and the controller hears of a wait.
func reportRefusal(err error) record.ReportPart {
	noRight := new(noRightError)
	switch {
	case errors.As(err, &noRight):
		return record.ReportPart{State: record.ReportRefused}
	case errors.Is(err, ErrEmergency):
		return record.ReportPart{State: record.ReportNotSaid, Detail: "an emergency is on at this node, or it cannot say whether"}
	}
	return record.ReportPart{State: record.ReportBusy, Detail: busyWith(err)}
}

// busyWith is short, as the controller puts the node before it and shows 128 bytes in all.
func busyWith(err error) string {
	switch {
	case errors.Is(err, errEnds):
		return "its daemon ends"
	case errors.Is(err, errOver):
		return "it works on this ask, and is not done"
	case errors.Is(err, ErrInstalling):
		return "it installs an authority"
	case errors.Is(err, ErrNotYet):
		return "it cannot read yet from etcd whose the attempt is"
	}
	return "it works on another ask or step"
}

// report answers an ask of kind 54. Without a reporter this node has no reports, and says so to nobody but by that.
func (v *session) report(ctx context.Context, h record.ControlHeader, ask record.ReportAsk) any {
	if v.reports == nil {
		return record.ReportPart{Ask: ask.Ask, State: record.ReportNotSaid, By: v.Self, Detail: "this node makes no reports"}
	}
	out, err := v.door.reported(ctx, v.Self, ReportRequest{From: h.Sender, Authority: h.Authority, Closure: h.Closure, Ask: ask}, v.reports)
	if err != nil && out.State != record.ReportBusy { // a controller hears BUSY again and again while a report runs
		step := record.StepAsk{Attempt: ask.Attempt, Step: stepOf(ask), Closes: []record.StepClose{{Predecessor: h.Authority}}}
		if told, ok := (Refused{Err: err}).Reply(step); ok {
			v.say(h.Sender, step, told, err)
		}
	}
	return out
}
