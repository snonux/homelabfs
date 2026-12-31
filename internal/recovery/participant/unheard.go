package participant

// A report that failed when nobody waited for it any more (task ad5, finding 2 of docs/reviews/REVIEW-ad5-long-look.md;
// docs/spec/Takeover/13-building-the-messages.md, "The messages of S1 and S2"). Whoever has the place calls what is here.

import (
	"reflect"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// unheard is one failure. Without it the next ask would begin the same work again, fail behind its time again, and so on: BUSY for good,
// and the reason nowhere.
type unheard struct {
	q    ReportRequest
	part record.ReportPart
	said time.Time // when the log had it
	kept bool      // no ask has heard it yet
}

// sameAsk: y is a repeat of x. The bytes that it brings are named by their digest.
func sameAsk(x, y ReportRequest) bool {
	for _, q := range []*ReportRequest{&x, &y} {
		q.Ask.Ask, q.Ask.Bytes = record.UUID{}, nil
	}
	return reflect.DeepEqual(x, y)
}

// failedBefore gives what q failed with behind its time, once: the next ask works again, as a failure can pass.
func (d *Door) failedBefore(q ReportRequest) (part record.ReportPart, ok bool) {
	u := d.unheard
	if u == nil || u.q.Ask.Attempt != q.Ask.Attempt {
		d.unheard = nil
		return part, false
	}
	if !u.kept || !sameAsk(u.q, q) {
		return part, false
	}
	u.kept = false
	return u.part, true
}

// keepsFailure is for a part that its asker did not wait for. The same one is in the log once a minute at most. At the end of the daemon
// everything fails, and nobody asks again.
func (d *Door) keepsFailure(q ReportRequest, part record.ReportPart) {
	if d.life.over.Err() != nil {
		return
	}
	u, now := &unheard{q: q, part: part, kept: true}, time.Now()
	u.q.Ask.Bytes = nil
	if was := d.unheard; was != nil && was.part.Detail == part.Detail && was.part.State == part.State && was.q.Ask.What == q.Ask.What && now.Sub(was.said) < sayAgain {
		u.said = was.said
	} else if log := d.log.Load(); log != nil {
		u.said = now
		log.Warn("takeover: work for an ask failed when its asker did not wait any more; the next ask hears it", "asker", q.From.Node, "attempt", q.Ask.Attempt,
			"step", stepOf(q.Ask), "cause", part.Detail)
	}
	d.unheard = u
}
