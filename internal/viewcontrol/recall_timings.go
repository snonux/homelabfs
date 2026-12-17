package viewcontrol

import (
	"context"
	"encoding/json"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Recall timings (task c45, docs/lab/T5-lab-timing.md and
// docs/lab/Recall-phase-trace.md) split an accepted ACK's wait and each
// save. They are diagnostics only, like the rest of the recall history, and
// live in the same ring records, but OBSERVE reads them as their own
// section (Timings) with their own bound, so the records section keeps its
// pre-c45 capacity (correlate.py anchors its new-recall check on it).
//
// From the bridge request that carried the accepted ACK
// (guestbridge.RequestTiming; a BLOCKED ACK's accepting resend):
// arrive_us, accept_us and start_us (the transport stored the cell's first
// chunk, accepted the complete cell, the worker first started it), retries
// (re-run executions, WouldBlock included), cell and poll_index (a mapped
// cell's guest cell number and VIEW_WAIT index), recv_us (Service.Execute
// entered), prepare_us, probe, probes, refresh_wait_us, probe_at_us and
// probe_us (its Prepare), and published_us and read_us (the response
// published and its last byte read out, resolved when the timings are
// copied). save_us is the ACK's own ledger save and a phase's save_us the
// save that entered it, each split into save_encode_us, save_write_us and
// save_bytes (saveTiming). polls say when each participant's VIEW_POLL
// first took each event. Every *_us time of the request is an offset from
// the recall start counted back in real time from the acceptance, so it is
// recorded only on the real clock (c.now nil); the transport times only for
// a transport cell. Every field is omitted while zero, except the row index.

// RecallTimingBytes bounds the encoded timings section (RecallTimings) one
// OBSERVE carries; the caller may pass a smaller budget (what the lifecycle
// reply leaves after its other sections).
const RecallTimingBytes = 64 << 10

// RecallPhaseTiming is the advance save that entered the record's phase row
// Index (the first phase, which begin records, has none).
type RecallPhaseTiming struct {
	Index            int   `json:"phase"`
	SaveMicros       int64 `json:"save_us,omitempty"`
	SaveEncodeMicros int64 `json:"save_encode_us,omitempty"`
	SaveWriteMicros  int64 `json:"save_write_us,omitempty"`
	SaveBytes        int   `json:"save_bytes,omitempty"`
}

// RecallAckTiming is the timing of the record's ACK row Index (field
// meanings at the top of this file).
type RecallAckTiming struct {
	Index             int    `json:"ack"`
	SaveMicros        int64  `json:"save_us,omitempty"`
	SaveEncodeMicros  int64  `json:"save_encode_us,omitempty"`
	SaveWriteMicros   int64  `json:"save_write_us,omitempty"`
	SaveBytes         int    `json:"save_bytes,omitempty"`
	ArrivedMicros     int64  `json:"arrive_us,omitempty"`
	AcceptedMicros    int64  `json:"accept_us,omitempty"`
	StartedMicros     int64  `json:"start_us,omitempty"`
	Retries           int    `json:"retries,omitempty"`
	GuestCell         uint64 `json:"cell,omitempty"`
	PollIndex         uint64 `json:"poll_index,omitempty"`
	ReceivedMicros    int64  `json:"recv_us,omitempty"`
	PrepareMicros     int64  `json:"prepare_us,omitempty"`
	Probe             string `json:"probe,omitempty"`
	Probes            int    `json:"probes,omitempty"`
	RefreshWaitMicros int64  `json:"refresh_wait_us,omitempty"`
	ProbeAtMicros     int64  `json:"probe_at_us,omitempty"`
	ProbeMicros       int64  `json:"probe_us,omitempty"`
	PublishedMicros   int64  `json:"published_us,omitempty"`
	ReadOutMicros     int64  `json:"read_us,omitempty"`

	// timing is the bridge request's timing, kept to resolve PublishedMicros
	// and ReadOutMicros, which happen after the row is recorded, when the
	// timings are copied (copyTimings); arrived is ArrivedMicros' exact
	// origin.
	timing  *guestbridge.RequestTiming
	arrived int64
}

// RecallPoll is the first VIEW_POLL that delivered one event (domain
// session and event sequence) to its participant, during recall phase
// Phase, OffsetMicros after the recall started.
type RecallPoll struct {
	Domain       string `json:"domain"`
	Phase        string `json:"phase"`
	Sequence     uint64 `json:"sequence"`
	OffsetMicros int64  `json:"at_us"`
}

// RecallTiming is one record's timings, named by the record's ID and Seq.
// Polls holds at most RecallAckLimit rows; PollsDropped counts the
// deliveries past that bound (a dropped event's repeated delivery counts
// again: only kept rows are deduplicated).
type RecallTiming struct {
	ID           string              `json:"id"`
	Seq          uint64              `json:"seq"`
	Phases       []RecallPhaseTiming `json:"phases,omitempty"`
	Acks         []RecallAckTiming   `json:"acks"`
	Polls        []RecallPoll        `json:"polls,omitempty"`
	PollsDropped int                 `json:"polls_dropped,omitempty"`
}

// RecallTimings is the OBSERVE timings section: the newest records'
// timings, oldest first, that fit the bound. Omitted counts the older ring
// records left out and OldestSeq is the Seq of the oldest one kept (0 when
// none is), so a reader sees where the section starts without the records
// section.
type RecallTimings struct {
	Omitted   int            `json:"omitted"`
	OldestSeq uint64         `json:"oldest_seq"`
	Records   []RecallTiming `json:"records"`
}

// phaseTiming is the timing row of phase row index entered by save.
func phaseTiming(index int, save phaseSave) RecallPhaseTiming {
	return RecallPhaseTiming{Index: index, SaveMicros: micros(save.took), SaveEncodeMicros: micros(save.timing.encode), SaveWriteMicros: micros(save.timing.write), SaveBytes: save.timing.bytes}
}

// copyTimings copies every ring record's timings, oldest first, sharing no
// slice with the ring, and resolves the late request times.
func (h *recallHistory) copyTimings() []RecallTiming {
	out := make([]RecallTiming, 0, len(h.records))
	for _, r := range h.records {
		t := r.timing
		t.Phases = append([]RecallPhaseTiming(nil), t.Phases...)
		t.Acks = append([]RecallAckTiming{}, t.Acks...)
		for i := range t.Acks {
			t.Acks[i].resolveLate()
		}
		t.Polls = append([]RecallPoll(nil), t.Polls...)
		out = append(out, t)
	}
	return out
}

// fitTimings keeps the newest entries of all whose complete encoding,
// wrapper and separators included, fits budget bytes. The wrapper is
// measured with Omitted and OldestSeq at their largest possible values, so
// the actual encoding stays within the budget.
func fitTimings(all []RecallTiming, budget int) RecallTimings {
	out := RecallTimings{Omitted: len(all), Records: []RecallTiming{}}
	wrapper, err := json.Marshal(RecallTimings{Omitted: len(all), OldestSeq: ^uint64(0), Records: []RecallTiming{}})
	if err != nil {
		return out
	}
	used, first := len(wrapper), len(all)
	for first > 0 {
		raw, err := json.Marshal(all[first-1])
		size := len(raw)
		if first < len(all) {
			size++ // the comma between this entry and the next kept one
		}
		if err != nil || used+size > budget {
			break
		}
		used += size
		first--
	}
	out.Omitted, out.Records = first, all[first:]
	if len(out.Records) > 0 {
		out.OldestSeq = out.Records[0].Seq
	}
	return out
}

// Timings returns the timings section (task c45) in at most
// min(budget, RecallTimingBytes) encoded bytes. Like History it copies
// under the controller mutex, measures outside it and is answered by a
// closed or poisoned controller too. A budget too small for even the empty
// section (about 42 bytes) is refused with fsapi.NoSpace, so the caller
// leaves the section out instead of exceeding its bound (task g45: before,
// such a budget got the empty section, larger than the budget).
func (c *Controller) Timings(ctx context.Context, budget int) (RecallTimings, error) {
	if err := ctx.Err(); err != nil {
		return RecallTimings{}, err
	}
	c.mu.Lock()
	all := c.history.copyTimings()
	c.mu.Unlock()
	budget = min(budget, RecallTimingBytes)
	out := fitTimings(all, budget)
	if raw, err := json.Marshal(out); err != nil || len(raw) > budget {
		return RecallTimings{}, fsapi.NoSpace
	}
	return out, nil
}

// recordAck records the ACK raw of scope accepted at now after a validation
// of check and a protecting save of save (split by c.lastSave). Its BLOCKED
// history is the session's blockedACKs entry, which still names these exact
// bytes when they were BLOCKED before (ackReply clears it only afterwards).
// ctx's bridge RequestTiming, if any, adds the request's timing.
func (c *Controller) recordAck(ctx context.Context, ack acknowledgement, raw json.RawMessage, check, save time.Duration, now time.Time) {
	row := RecallAck{Domain: ack.Session, Phase: ack.Phase, Sequence: ack.Sequence, CheckMicros: micros(check)}
	if b, ok := c.blockedACKs[ack.Session]; ok && b.hash == hash(raw) {
		row.Blocked, row.BlockedMicros = b.count, micros(now.Sub(b.since))
	}
	timing := RecallAckTiming{SaveMicros: micros(save), SaveEncodeMicros: micros(c.lastSave.encode), SaveWriteMicros: micros(c.lastSave.write), SaveBytes: c.lastSave.bytes}
	if request := guestbridge.RequestTimingOf(ctx); request != nil {
		timing.request(request)
		if record := c.history.current(ack.Recall); record != nil && c.now == nil {
			timing.offsets(request, micros(now.Sub(record.started)))
		}
	}
	c.history.acked(ack.Recall, row, timing, now)
}

// request copies the request's durations, counts and cell numbers.
func (a *RecallAckTiming) request(t *guestbridge.RequestTiming) {
	a.PrepareMicros, a.Probe, a.ProbeMicros = micros(t.Prepare), t.Probe, micros(t.ProbeTook)
	a.Probes, a.RefreshWaitMicros = t.Probes, micros(t.RefreshWait)
	a.Retries, a.GuestCell, a.PollIndex = max(t.Attempts-1, 0), t.GuestCell, t.PollIndex
}

// offsets sets the request's times as offsets from the recall start, given
// the acceptance at accepted microseconds after that start: each is counted
// back from now in real time, and a time the request does not have (no
// transport, no probe) stays 0. It keeps t for resolveLate.
func (a *RecallAckTiming) offsets(t *guestbridge.RequestTiming, accepted int64) {
	back := func(at time.Time) int64 {
		if at.IsZero() {
			return 0
		}
		return accepted - micros(time.Since(at))
	}
	a.arrived = back(t.Arrived)
	a.ReceivedMicros, a.ProbeAtMicros = back(t.Received), back(t.ProbeStarted)
	a.AcceptedMicros, a.StartedMicros = back(t.Accepted), back(t.Started)
	if !t.Accepted.IsZero() { // a transport cell: its arrival is distinct
		a.ArrivedMicros, a.timing = a.arrived, t
	}
}

// resolveLate fills PublishedMicros and ReadOutMicros from the kept
// request timing once the transport has recorded them.
func (a *RecallAckTiming) resolveLate() {
	if a.timing == nil {
		return
	}
	published, readOut := a.timing.Late()
	if published > 0 {
		a.PublishedMicros = a.arrived + micros(published)
	}
	if readOut > 0 {
		a.ReadOutMicros = a.arrived + micros(readOut)
	}
}
