package participant

// The asks of S1 and S2 at the node (task ad5, T8b; docs/spec/Takeover/13-building-the-messages.md, "The messages of S1
// and S2"). They are no steps: nothing of them is an answer that the store keeps, as the report is on the disk itself.
// They come through the same door: only the controller of the attempt is heard, nothing is done in an emergency or beside
// a step or an install, and the end of the daemon waits for what they began.

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// codeS1 and codeS2 say in an error of the door what runs there.
const (
	codeS1 uint16 = 49
	codeS2 uint16 = 50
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
// by itself, keeps its place, and the answer is BUSY: a repeat is then answered from what it left.
func (d *Door) Report(ctx context.Context, self record.Launch, q ReportRequest, work Reporter) record.ReportPart {
	ctx, end := context.WithTimeout(ctx, d.limit-d.last())
	defer end()
	defer context.AfterFunc(d.life.over, end)()
	out, err := d.report(ctx, q, work)
	if err != nil {
		out = reportRefusal(err)
	}
	out.Ask, out.By = q.Ask.Ask, self
	return out
}

func (d *Door) report(ctx context.Context, q ReportRequest, work Reporter) (record.ReportPart, error) {
	if err := d.askers.right(ctx, q.From, q.Ask.Attempt); err != nil {
		return record.ReportPart{}, err
	}
	code := codeS2
	if q.Ask.What == record.ReportSeal {
		code = codeS1
	}
	k := transition.Key{Attempt: q.Ask.Attempt, Code: code, Instance: q.Ask.To.Node}
	ended, err := d.begin(Request{Key: k})
	if err != nil {
		return record.ReportPart{}, err
	}
	type result struct {
		part record.ReportPart
		err  error
	}
	came := make(chan result, 1)
	go func() {
		part, err := d.works(k, q, work)
		ended() // before anybody hears of it
		came <- result{part, err}
	}()
	got, ok := await(ctx, d.last(), came)
	if !ok {
		return record.ReportPart{}, errOver
	}
	return got.part, got.err
}

func (d *Door) works(k transition.Key, q ReportRequest, work Reporter) (record.ReportPart, error) {
	if err := d.emergency(); err != nil {
		return record.ReportPart{}, err
	}
	leave, err := d.place.enter(k)
	if err != nil {
		return record.ReportPart{}, err
	}
	defer leave()
	part := work(d.life.over, q)
	return part, d.emergency()
}

// reportRefusal is what the asker is told of an ask that nobody worked on. One whose right is not shown is told nothing
// of this node, and the controller hears of a wait.
func reportRefusal(err error) record.ReportPart {
	noRight := new(noRightError)
	switch {
	case errors.As(err, &noRight):
		return record.ReportPart{State: record.ReportRefused}
	case errors.Is(err, ErrEmergency):
		return record.ReportPart{State: record.ReportNotSaid, Detail: "an emergency is on at this node, or it cannot say whether"}
	}
	return record.ReportPart{State: record.ReportBusy}
}

// report answers an ask of kind 54. Without a reporter this node has no reports, and says so to nobody but by that.
func (v *session) report(ctx context.Context, h record.ControlHeader, ask record.ReportAsk) any {
	if v.reports == nil {
		return record.ReportPart{Ask: ask.Ask, State: record.ReportNotSaid, By: v.Self, Detail: "this node makes no reports"}
	}
	return v.door.Report(ctx, v.Self, ReportRequest{From: h.Sender, Authority: h.Authority, Closure: h.Closure, Ask: ask}, v.reports)
}
