package fsservice

import "context"

// The used bytes of the volume are what STATFS counts against Limits.LogicalBytes: the sum
// of the sizes of all files, also of removed ones that are not reclaimed yet. The store
// keeps that sum anyway. The worker copies it before it answers a command that journaled
// something, so whoever asks waits for neither the worker nor the store. A command that
// journals nothing pays one comparison.

// publishUsed copies the sum. Only the worker calls it, and the start's sweep before there
// is a worker.
func (s *Service) publishUsed() {
	at := s.observedSource.Sequence
	if at == s.usedAt {
		return
	}
	totals, err := s.applied.Store.Totals(context.Background())
	if err != nil {
		return // a store that failed keeps the last sum
	}
	s.usedAt = at
	s.used.Store(totals.Bytes.Lo + 1)
}

// UsedBytes is the sum after the last command that was answered, false before the first.
// A start recounts it from the journal, so it is exact after an unclean stop too: it is the
// sum of what the start recovered. On a blocked volume it is the last one known.
func (s *Service) UsedBytes() (uint64, bool) {
	n := s.used.Load()
	return max(n, 1) - 1, n != 0
}
