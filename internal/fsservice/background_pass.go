package fsservice

import (
	"context"
	"errors"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// The background checksum pass (g55's Store.RunPass), started by the
// service (storage step S4a A6, docs/design/Storage-core-S4-plan.md 6). It
// is always on, with no off switch at S4 (decision P10); its rate is the
// Config.Pass setting. It only reads, skips open groups and blocks the
// store only after a second read confirms a mismatch. The service then
// stops serving with the reason payload-check-failed or
// index-check-failed. Every start rebuilds the store from the journal, so
// even a false mismatch cannot outlive a restart.

// defaultPassPeriod is the pass period when Config.Pass.Interval is zero.
const defaultPassPeriod = 24 * time.Hour

type backgroundPass struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// startPass starts the pass loop: wait one period, run a pass, repeat.
func (s *Service) startPass() {
	o := s.config.Pass
	if o.Interval <= 0 {
		o.Interval = defaultPassPeriod
	}
	o.Blocking = func(blocked string) { s.blocking(passReason(blocked)) } // before the store itself blocks
	ctx, cancel := context.WithCancel(context.Background())
	s.pass = backgroundPass{cancel: cancel, done: make(chan struct{})}
	store := s.applied.Store
	go func() {
		defer close(s.pass.done)
		select {
		case <-ctx.Done():
			return
		case <-time.After(o.Interval):
		}
		if err := store.RunPass(ctx, o); errors.Is(err, storage.ErrBlocked) {
			s.passFailed(store.PassStatus().Blocked)
		}
	}()
}

// passFailed stops serving after a confirmed mismatch, as a failed journal
// prefix check does: only a new service serves again.
func (s *Service) passFailed(blocked string) {
	s.blockCause.CompareAndSwap(0, uint32(fsapi.IO))
	s.stopFor(passReason(blocked))
}

func passReason(blocked string) string {
	if strings.HasPrefix(blocked, "index record") {
		return "index-check-failed"
	}
	return "payload-check-failed"
}

// stopPass cancels the pass and waits for it, before the store closes.
func (s *Service) stopPass() {
	if s.pass.cancel == nil {
		return
	}
	s.pass.cancel()
	<-s.pass.done
}

// catalogStatus is the store's last committed checkpoint record, if any.
func (s *Service) catalogStatus() storage.Committed {
	if s.applied.Store == nil {
		return storage.Committed{}
	}
	c, _ := s.applied.Store.Committed()
	return c
}

// PayloadsSynced is storage.Store.PayloadsSynced, for the power-cut test.
func (s *Service) PayloadsSynced() uint64 {
	if s.applied.Store == nil {
		return 0
	}
	return s.applied.Store.PayloadsSynced()
}

// PassStatus reports the background pass: passes completed, the last one,
// and the block reason after a confirmed mismatch.
func (s *Service) PassStatus() storage.PassStatus {
	if s.applied.Store == nil {
		return storage.PassStatus{}
	}
	return s.applied.Store.PassStatus()
}
