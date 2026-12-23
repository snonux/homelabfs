package fsservice

import (
	"context"
	"math"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The history use (task ec5) shows how far a volume is from the limits at
// which admitJournal and reserve refuse growing commands (journal_budget.go,
// task 2c5). It is off unless Config.ReportHistory is set.
//
// Everything it reports is a running number that the writer, the store or the
// worker keeps anyway. After a command that changed one of them the worker
// copies them once: no I/O, no scan, no encoding, no allocation. A command
// that journals nothing pays one comparison. Shares, names and the order of
// the limits are worked out by whoever reads the status.

// HistoryLimit is one limit of the history.
type HistoryLimit struct {
	// Name is operations, frames, bytes, segments or reservations.
	Name string
	// Use is what admission counts against the limit: what is there, plus the
	// releases and reclaims the service still owes (journal_budget.go).
	Use int64
	// GrowthLimit is where growing commands stop. One is refused when it would
	// take Use past it, so the last ones are refused a little below.
	GrowthLimit int64
	// Limit is what a reopen enforces.
	Limit int64
}

// HistoryUse is the use of every limit of the history.
type HistoryUse struct {
	Limits []HistoryLimit
	// First names the limit with the largest share of its GrowthLimit used:
	// the first one reached if the volume goes on filling in the same
	// proportions.
	First string
	// UnreclaimableOrphans counts the objects without a name for whose reclaim
	// the history had no room when it was last tried, and UnreclaimableBytes
	// their logical sizes. Only objects with more releases than one frame
	// cites get there: nobody charges the room of their shortened reclaim
	// (shortReclaim). They keep their space until a start or a sweep finds
	// room, which takes a trim or a larger limit. Orphans that only wait for
	// a reference or a pin to end are not among them.
	UnreclaimableOrphans int
	UnreclaimableBytes   int64
}

// historyFacts are the running numbers as they were last copied.
type historyFacts struct {
	usage    segment.Usage // of the journal writer
	receipts int           // of the store
	// The rest is the worker's: pins and reclaims owed, reservation files,
	// unreclaimable orphans.
	held, owedReclaims, reservations, orphans int
	owedBytes, orphanBytes                    int64
}

// historyMark tells whether a command changed any of the worker's numbers.
// Every change of pins and owed reclaims comes with a journaled frame or with
// a new unreclaimable orphan. A failed append that blocks the volume may have
// rotated before; that is not reported, and nothing is admitted any more.
type historyMark struct {
	sequence              uint64
	reservations, orphans int
}

// historyReport is nil without Config.ReportHistory.
type historyReport struct {
	// copying makes reading the writer and the store and keeping the result
	// one step, so the worker and a trim cannot overwrite newer numbers with
	// older ones. A reader of the status never takes it.
	copying sync.Mutex
	mu      sync.Mutex // guards facts, held for a copy only
	facts   historyFacts
	release int64 // frame size of a HandleRelease, the same for every pin

	// The worker's own, and the start's sweep's before there is a worker.
	published     historyMark
	owedBytes     int64                    // the sum of Service.orphans
	unreclaimable map[fsapi.ObjectID]int64 // logical size by object
	orphanBytes   int64                    // the sum of unreclaimable
}

// startHistory sets up the report before the start's sweep.
func (s *Service) startHistory() error {
	if !s.config.ReportHistory {
		return nil
	}
	release, err := s.encodedSize(s.config.Workspace.ID, s.releaseOf(s.config.Workspace.ID, s.config.Storage.Root))
	if err != nil {
		return err
	}
	s.history = &historyReport{release: release, unreclaimable: make(map[fsapi.ObjectID]int64)}
	s.history.published.reservations = -1 // no count: the first publication always copies
	return nil
}

// owe records the reclaims a journaled command left the service to append.
func (s *Service) owe(reclaims map[fsapi.ObjectID]int64) {
	for id, size := range reclaims {
		if h := s.history; h != nil {
			h.owedBytes += size - s.orphans[id]
		}
		s.orphans[id] = size
	}
}

// settle records that the reclaim of id is owed no more.
func (s *Service) settle(id fsapi.ObjectID) {
	if h := s.history; h != nil {
		h.owedBytes -= s.orphans[id]
	}
	delete(s.orphans, id)
}

// orphanStays records whether an orphan of that size stays because there is no
// room for its reclaim. An orphan has no name and no reference, so its size does
// not change any more.
func (s *Service) orphanStays(id fsapi.ObjectID, size int64, stays bool) {
	h := s.history
	if h == nil {
		return
	}
	h.orphanBytes -= h.unreclaimable[id]
	delete(h.unreclaimable, id)
	if stays {
		h.unreclaimable[id] = size
		h.orphanBytes += size
	}
}

// publishHistory copies the numbers after a command, before its reply. Only
// the worker calls it, and the start's sweep before there is a worker.
func (s *Service) publishHistory() {
	h := s.history
	if h == nil {
		return
	}
	mark := historyMark{s.observedSource.Sequence, len(s.reserved), len(h.unreclaimable)}
	if mark == h.published {
		return
	}
	h.published = mark
	s.copyHistory(func(f *historyFacts) {
		f.held, f.owedReclaims, f.owedBytes = s.heldPins(), len(s.orphans), h.owedBytes
		f.reservations, f.orphans, f.orphanBytes = len(s.reserved), len(h.unreclaimable), h.orphanBytes
	})
}

// copyHistory copies what the writer and the store count, and what more adds.
// A trim calls it without more, from the committer's goroutine and with no
// lock held: it changes the journal while the worker may be idle.
func (s *Service) copyHistory(more func(*historyFacts)) {
	h := s.history
	h.copying.Lock()
	defer h.copying.Unlock()
	usage := s.writer.Usage()
	totals, err := s.applied.Store.Totals(context.Background())
	h.mu.Lock()
	defer h.mu.Unlock()
	h.facts.usage = usage
	if err == nil { // a store that failed keeps the last count
		h.facts.receipts = totals.Receipts
	}
	if more != nil {
		more(&h.facts)
	}
}

// historyUse is the report of Status, nil without Config.ReportHistory.
func (s *Service) historyUse() *HistoryUse {
	h := s.history
	if h == nil {
		return nil
	}
	h.mu.Lock()
	f := h.facts
	h.mu.Unlock()
	owed := int64(f.held + f.owedReclaims)
	owedBytes := int64(f.held)*h.release + f.owedBytes
	// One byte count has two limits; the smaller one is reached first.
	bytes := min(s.config.Apply.MaxBytes, f.usage.BytesLimit)
	operations, frames := s.operationsLimit(), int64(s.config.Apply.MaxFrames)
	segments, reservations := f.usage.SegmentsLimit, int64(s.config.Limits.Reservations)
	u := &HistoryUse{UnreclaimableOrphans: f.orphans, UnreclaimableBytes: f.orphanBytes, Limits: []HistoryLimit{
		{"operations", int64(f.receipts) + owed, growingTier.upTo(operations, 0), operations},
		{"frames", f.usage.Frames + owed, growingTier.upTo(frames, startFrames), frames},
		{"bytes", f.usage.Bytes + owedBytes, growingTier.upTo(bytes, startBytes), bytes},
		{"segments", int64(f.usage.Segments), int64(growingTier.segmentsFor(segments)), int64(segments)},
		{"reservations", int64(f.reservations), reservations, reservations}, // no tier: reserve refuses at the limit
	}}
	u.First = firstReached(u.Limits)
	return u
}

// firstReached is the name of the limit with the largest share used. A limit
// too small to grow under is reached already.
func firstReached(limits []HistoryLimit) string {
	first, most := "", -1.0
	for _, l := range limits {
		share := math.Inf(1)
		if l.GrowthLimit > 0 {
			share = float64(l.Use) / float64(l.GrowthLimit)
		}
		if share > most {
			first, most = l.Name, share
		}
	}
	return first
}
