package viewcontrol

import (
	"encoding/json"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Recall timings section (task c45, docs/lab/T5-lab-timing.md).

// timings returns c's whole timings section.
func timings(t *testing.T, c *Controller) RecallTimings {
	t.Helper()
	got, err := c.Timings(t.Context(), RecallTimingBytes)
	must(t, err)
	return got
}

// TestRecallHistoryRecordsSavesAndPolls drives one recall on the stepping
// clock and checks the timings section: it names the record by id and seq,
// every phase after the first has its advance save, every accepted ACK its
// own save, and every participant's first poll of each event is recorded
// once, before the ACK that answers it. Without a bridge request no request
// timing is recorded.
func TestRecallHistoryRecordsSavesAndPolls(t *testing.T) {
	r := newRig(t)
	steppingClock(r)
	stopped := r.startReleaseRecall()
	_, participants, _ := r.recallSnapshot()
	r.directExchange(0, "VIEW_POLL", map[string]any{"domain": r.domains[0], "after_sequence": 0})
	r.physical("VIEW_ACK", json.RawMessage(stopped))
	r.directExchange(0, "VIEW_ACK", json.RawMessage(stopped))
	finishAcks(r, participants)
	record, section := history(t, r.controller).Recalls[0], timings(t, r.controller)
	if record.Seq != 1 || section.Omitted != 0 || section.OldestSeq != 1 || len(section.Records) != 1 {
		t.Fatalf("seq %d section %+v", record.Seq, section)
	}
	got := section.Records[0]
	if got.ID != record.ID || got.Seq != 1 || len(got.Phases) != len(record.Phases)-1 || len(got.Acks) != len(record.Acks) {
		t.Fatalf("timing entry %+v for record %+v", got, record)
	}
	for i, p := range got.Phases {
		if p.Index != i+1 || p.SaveMicros <= 0 || p.SaveBytes <= 0 || p.SaveEncodeMicros < 0 || p.SaveWriteMicros < 0 {
			t.Fatalf("phase timing %d %+v", i, p)
		}
	}
	for i, a := range got.Acks {
		if a.Index != i || a.SaveMicros <= 0 || a.SaveBytes <= 0 || a.ReceivedMicros != 0 || a.PrepareMicros != 0 || a.Probe != "" || a.ArrivedMicros != 0 || a.PublishedMicros != 0 {
			t.Fatalf("ack timing %+v", a)
		}
	}
	checkPollsBeforeAcks(t, record, got)
}

// checkPollsBeforeAcks requires one poll row per delivered event and, for
// every accepted ACK, the poll that delivered its event strictly before it.
func checkPollsBeforeAcks(t *testing.T, record RecallRecord, got RecallTiming) {
	t.Helper()
	if len(got.Polls) == 0 || got.PollsDropped != 0 {
		t.Fatalf("polls %+v", got.Polls)
	}
	polled := map[string]RecallPoll{}
	for _, p := range got.Polls {
		key := p.Domain + "/" + stringNumber(p.Sequence)
		if _, seen := polled[key]; seen || p.OffsetMicros <= 0 || p.Phase == "" {
			t.Fatalf("poll row %+v", p)
		}
		polled[key] = p
	}
	for _, a := range record.Acks {
		p, ok := polled[a.Domain+"/"+stringNumber(a.Sequence)]
		if !ok || p.OffsetMicros >= a.OffsetMicros {
			t.Fatalf("ACK %+v without an earlier poll (%+v, %v)", a, p, ok)
		}
	}
}

// TestRecallHistoryRecordsRequestTiming accepts an ACK on the real clock
// with a transport cell's RequestTiming in its context, as the transport,
// the worker, Service.Execute and the producer's Prepare leave it, and
// checks the copied durations, counts and cell numbers, the offsets, which
// lie in the cell's order before the acceptance, and the publication and
// read-out, which the section resolves when it is copied.
func TestRecallHistoryRecordsRequestTiming(t *testing.T) {
	r := newRig(t)
	stopped := r.startReleaseRecall()
	r.physical("VIEW_ACK", json.RawMessage(stopped))
	ctx := guestbridge.WithRequestTiming(t.Context(), time.Now().Add(-30*time.Millisecond))
	timing := guestbridge.RequestTimingOf(ctx)
	fillCellTiming(timing)
	reply, err := r.controller.Exchange(ctx, r.scopes[0], "VIEW_ACK", json.RawMessage(stopped))
	must(t, err)
	if status(reply) != "ACCEPTED" {
		t.Fatalf("STOPPED %s", reply)
	}
	ackAt := history(t, r.controller).Recalls[0].Acks[0].OffsetMicros
	a := timings(t, r.controller).Records[0].Acks[0]
	if a.PrepareMicros != 20000 || a.Probe != "PROBE" || a.ProbeMicros != 15000 || a.SaveMicros <= 0 || a.Probes != 2 || a.RefreshWaitMicros != 3000 || a.Retries != 1 || a.GuestCell != 7 || a.PollIndex != 4 {
		t.Fatalf("copied timing %+v", a)
	}
	order := []int64{a.ArrivedMicros, a.AcceptedMicros, a.StartedMicros, a.ReceivedMicros, a.ProbeAtMicros, ackAt}
	for i := 1; i < len(order); i++ {
		if order[i-1] >= order[i] {
			t.Fatalf("offsets out of order %v: %+v", order, a)
		}
	}
	if ackAt-a.ReceivedMicros < 30000 || a.PublishedMicros != 0 || a.ReadOutMicros != 0 {
		t.Fatalf("offsets %+v", a)
	}
	timing.MarkPublished()
	timing.MarkReadOut()
	if a = timings(t, r.controller).Records[0].Acks[0]; a.PublishedMicros < ackAt || a.ReadOutMicros < a.PublishedMicros {
		t.Fatalf("late times %+v", a)
	}
}

// TestRecallHistoryDirectRequestHasNoTransportTimes accepts an ACK on the
// real clock with the timing a direct Service.Execute attaches (no
// transport cell): the receipt is recorded, every transport time is not.
func TestRecallHistoryDirectRequestHasNoTransportTimes(t *testing.T) {
	r := newRig(t)
	stopped := r.startReleaseRecall()
	r.physical("VIEW_ACK", json.RawMessage(stopped))
	ctx := guestbridge.WithRequestTiming(t.Context(), time.Now().Add(-5*time.Millisecond))
	_, err := r.controller.Exchange(ctx, r.scopes[0], "VIEW_ACK", json.RawMessage(stopped))
	must(t, err)
	a := timings(t, r.controller).Records[0].Acks[0]
	if a.ReceivedMicros == 0 || a.ArrivedMicros != 0 || a.AcceptedMicros != 0 || a.StartedMicros != 0 || a.Retries != 0 || a.GuestCell != 0 {
		t.Fatalf("direct request timing %+v", a)
	}
	guestbridge.RequestTimingOf(ctx).MarkPublished()
	if a = timings(t, r.controller).Records[0].Acks[0]; a.PublishedMicros != 0 {
		t.Fatalf("direct request resolved a publication: %+v", a)
	}
}

// fillCellTiming makes t look like a retried transport cell (guest cell 7,
// poll index 4) whose second execution's Prepare probed twice.
func fillCellTiming(t *guestbridge.RequestTiming) {
	now := time.Now()
	t.Arrived, t.Accepted, t.Started = now.Add(-40*time.Millisecond), now.Add(-38*time.Millisecond), now.Add(-35*time.Millisecond)
	t.Attempts, t.GuestCell, t.PollIndex = 2, 7, 4
	t.Prepare, t.Probe, t.Probes, t.RefreshWait = 20*time.Millisecond, guestbridge.ProbeProbed, 2, 3*time.Millisecond
	t.ProbeStarted, t.ProbeTook = now.Add(-25*time.Millisecond), 15*time.Millisecond
}

// TestRecallHistoryPollRowsBounded keeps at most RecallAckLimit poll rows
// per record and counts every delivery past them; a kept event's repeated
// delivery is recorded once.
func TestRecallHistoryPollRowsBounded(t *testing.T) {
	var h recallHistory
	start := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	h.begin(&recallState{ID: "r", Phase: "RECALL", Events: map[string]json.RawMessage{}}, recallTrigger{Kind: TriggerRelease}, start, 0)
	for i := range RecallAckLimit + 3 {
		h.polled("r", "d", "RECALL", uint64(i+1), start.Add(time.Millisecond))
		h.polled("r", "d", "RECALL", uint64(i+1), start.Add(2*time.Millisecond))
	}
	got := h.copyTimings()[0]
	if len(got.Polls) != RecallAckLimit || got.PollsDropped != 6 || got.Polls[0].OffsetMicros != 1000 {
		t.Fatalf("polls %d dropped %d first %+v", len(got.Polls), got.PollsDropped, got.Polls[0])
	}
}
