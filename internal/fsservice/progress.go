package fsservice

import (
	"iter"
	"time"
)

// processStart is the monotonic base of Service.operation.
var processStart = time.Now()

// commands yields the queued commands to the worker and marks the time each
// one is in progress, from the moment the worker takes it until the worker is
// done with it (its retried lock waits included). A parked lock wait is not
// in progress: the worker has moved on.
func (s *Service) commands() iter.Seq[command] {
	return func(yield func(command) bool) {
		for cmd := range s.queue {
			s.operation.Store(max(1, int64(time.Since(processStart))))
			more := yield(cmd)
			s.operation.Store(0)
			if !more {
				return
			}
		}
	}
}

// OperationAge is how long the worker has been in its present operation, and
// 0 while it is idle. Status keeps showing the state the worker published
// last, so a worker hung on storage shows only here (task p15). It takes no
// lock, waits for nothing and confers no authority.
func (s *Service) OperationAge() time.Duration {
	started := s.operation.Load()
	if started == 0 {
		return 0
	}
	return time.Since(processStart) - time.Duration(started)
}
