package viewcontrol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"testing"
	"time"
)

// Capacity of the two OBSERVE sections of the recall history (task c45
// review round 1, B1): the records keep their pre-c45 capacity, and the
// timings have their own bound.

// fullRecall records one complete recall in h with every field set: the
// given number of participants, every phase with its advance save, one
// BLOCKED ACK row per ACK phase and participant with its full timing row,
// one poll row per event, one fenced participant and a dropped ACK. Every
// number is large, so every field encodes at its realistic width.
func fullRecall(h *recallHistory, n, participants int, start time.Time) {
	id := fmt.Sprintf("%08d-0000-4000-8000-000000000000", n)
	events := map[string]json.RawMessage{}
	for p := range participants {
		events[fmt.Sprintf("%08d-1111-4111-8111-111111111111", p)] = nil
	}
	r := &recallState{ID: id, Phase: "RECALL", Domain: "", Events: events}
	if participants == 1 {
		r.Domain = "dddddddd-2222-4222-8222-222222222222"
	}
	h.begin(r, recallTrigger{Kind: TriggerAcquireConflict, Opcode: "VIEW_ACQUIRE", Domain: r.Domain}, start, 987654*time.Microsecond)
	at := start.Add(123 * time.Second)
	for i, phase := range recallPhases[1:] {
		h.issue = 876543 * time.Microsecond
		h.save = phaseSave{took: 765432 * time.Microsecond, timing: saveTiming{encode: 54321 * time.Microsecond, write: 43210 * time.Microsecond, bytes: 1234567}}
		h.phase(id, phase, false, at.Add(time.Duration(i)*time.Second))
		for session := range events {
			seq := uint64(1000 + i)
			h.polled(id, session, phase, seq, at)
			h.acked(id, RecallAck{Domain: session, Phase: "INSTALLED_DRAIN", Sequence: seq, Blocked: 12, BlockedMicros: 3456789, CheckMicros: 234567}, fullAckTiming(), at)
		}
	}
	for session := range events {
		h.fenced(id, session, "WAIT_DRAINED", at)
		break
	}
	h.records[len(h.records)-1].AcksDropped = 3
	h.phase(id, "", true, at.Add(9*time.Second))
}

// fullAckTiming is an ACK timing row with every field at a large value.
func fullAckTiming() RecallAckTiming {
	return RecallAckTiming{SaveMicros: 765432, SaveEncodeMicros: 54321, SaveWriteMicros: 43210, SaveBytes: 1234567,
		ArrivedMicros: 123456789, AcceptedMicros: 123456790, StartedMicros: 123456791, Retries: 12, GuestCell: 123456, PollIndex: 123456,
		ReceivedMicros: 123456792, PrepareMicros: 765432, Probe: "REUSE", Probes: 2, RefreshWaitMicros: 345678, ProbeAtMicros: 123456793,
		ProbeMicros: 456789, PublishedMicros: 123456794, ReadOutMicros: 123456795}
}

// fullRing fills a history ring with RecallHistoryLimit full recalls.
func fullRing(participants int) *recallHistory {
	h := &recallHistory{}
	start := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	for n := range RecallHistoryLimit {
		fullRecall(h, n, participants, start.Add(time.Duration(n)*time.Minute))
	}
	return h
}

var seqField = regexp.MustCompile(`"seq":[0-9]+,`)

// preC45Kept is how many of h's newest records the pre-c45 records section
// kept: the same records and wrapper, encoded without their seq field (the
// only field c45 added to the records section).
func preC45Kept(t *testing.T, h RecallHistory) int {
	t.Helper()
	base, err := fitBlocked(&h, len(h.Recalls))
	must(t, err)
	used, kept := base, 0
	for i := len(h.Recalls) - 1; i >= 0; i-- {
		raw, err := json.Marshal(h.Recalls[i])
		must(t, err)
		size := len(seqField.ReplaceAll(raw, nil))
		if kept > 0 {
			size++
		}
		if used+size > RecallEvidenceBytes {
			break
		}
		used, kept = used+size, kept+1
	}
	return kept
}

// TestRecallRecordsKeepPreC45Capacity fills the ring with DOMAIN recalls
// (one participant) and with two-domain recalls, every field set, and
// requires the records section to keep at least as many records as the
// pre-c45 section did, within RecallEvidenceBytes, seq included.
func TestRecallRecordsKeepPreC45Capacity(t *testing.T) {
	for _, participants := range []int{1, 2, 3} {
		h := fullRing(participants)
		all := h.copyAll()
		want := preC45Kept(t, all)
		got := h.snapshot()
		raw, err := json.Marshal(got)
		must(t, err)
		if len(got.Recalls) < want || len(raw) > RecallEvidenceBytes || got.Omitted != RecallHistoryLimit-len(got.Recalls) {
			t.Fatalf("%d participants: kept %d records (pre-c45 %d), %d bytes, omitted %d", participants, len(got.Recalls), want, len(raw), got.Omitted)
		}
		if participants == 1 && want < 20 {
			t.Fatalf("DOMAIN capacity %d: the pre-c45 measure is off", want)
		}
		t.Logf("%d participants: %d records kept (pre-c45 %d), %d bytes", participants, len(got.Recalls), want, len(raw))
	}
}

// TestRecallTimingsFitTheirBound fills the ring at 3 domains with every
// field set and requires the timings section to fit RecallTimingBytes and
// a smaller budget, newest entries first, with its omitted count and the
// seq of its oldest entry, and to be empty when no entry fits.
func TestRecallTimingsFitTheirBound(t *testing.T) {
	h := fullRing(3)
	for _, budget := range []int{RecallTimingBytes, 20 << 10, 200} {
		got := fitTimings(h.copyTimings(), budget)
		raw, err := json.Marshal(got)
		must(t, err)
		n := len(got.Records)
		if len(raw) > budget || got.Omitted != RecallHistoryLimit-n {
			t.Fatalf("budget %d: %d bytes, %d entries, omitted %d", budget, len(raw), n, got.Omitted)
		}
		if n > 0 && (got.OldestSeq != got.Records[0].Seq || got.Records[n-1].Seq != RecallHistoryLimit) {
			t.Fatalf("budget %d: oldest seq %d, entries %d..%d", budget, got.OldestSeq, got.Records[0].Seq, got.Records[n-1].Seq)
		}
		if (n == 0) != (budget == 200) || (n == 0 && got.OldestSeq != 0) {
			t.Fatalf("budget %d: %d entries, oldest seq %d", budget, n, got.OldestSeq)
		}
		t.Logf("budget %d: %d entries, %d bytes", budget, n, len(raw))
	}
}
