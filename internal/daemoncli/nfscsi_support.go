package daemoncli

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/secevent"
)

// The stop file says how the last server stopped. It is written as "killed"
// before a server answers and as "clean" after its domain closed.
const stopFile = "stop"

// readStop returns StopUnknown if no server ever ran here, or if the file is
// not exactly one of the two values.
func readStop(dir string) csihostapi.Stop {
	raw, err := os.ReadFile(filepath.Join(dir, stopFile))
	if err != nil {
		return csihostapi.StopUnknown
	}
	for _, s := range []csihostapi.Stop{csihostapi.StopClean, csihostapi.StopKilled} {
		if string(raw) == string(s)+"\n" {
			return s
		}
	}
	return csihostapi.StopUnknown
}

// writeStop replaces the file durably.
func writeStop(dir string, s csihostapi.Stop) (err error) {
	temp := filepath.Join(dir, stopFile+".tmp")
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(string(s) + "\n")
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(temp, filepath.Join(dir, stopFile)); err != nil {
		return err
	}
	return syncDir(dir)
}

// reportEvents logs the host API's refusals: one line per interval with a new
// one, so that a caller cannot fill the log.
func reportEvents(ctx context.Context, sink *secevent.Sink, every time.Duration, logger *slog.Logger) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var seen uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		s := sink.Stats()
		if total := s.Recorded + s.Suppressed; total != seen {
			events := sink.Snapshot()
			logger.Warn("CSI host API refusals", "new", total-seen, "recorded", s.Recorded, "suppressed", s.Suppressed, "last", events[len(events)-1].String())
			seen = total
		}
	}
}

// limitedLog passes at most burst records per interval, and the number it held
// back with the first record of the next interval that has one.
type limitedLog struct {
	slog.Handler
	budget *logBudget // shared by every derived handler
}

type logBudget struct {
	mu       sync.Mutex
	burst    int
	interval time.Duration
	start    time.Time
	used     int
	held     int
}

func limitLog(h slog.Handler, burst int, interval time.Duration) slog.Handler {
	return limitedLog{h, &logBudget{burst: burst, interval: interval}}
}

func (b *logBudget) take(now time.Time) (held int, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.start.IsZero() || now.Sub(b.start) >= b.interval {
		b.start, b.used = now, 0
	}
	if b.used >= b.burst {
		b.held++
		return 0, false
	}
	b.used++
	held, b.held = b.held, 0
	return held, true
}

func (l limitedLog) Handle(ctx context.Context, r slog.Record) error {
	held, ok := l.budget.take(r.Time)
	if !ok {
		return nil
	}
	if held > 0 {
		r = r.Clone()
		r.AddAttrs(slog.Int("suppressed_before", held))
	}
	return l.Handler.Handle(ctx, r)
}

func (l limitedLog) WithAttrs(a []slog.Attr) slog.Handler {
	return limitedLog{l.Handler.WithAttrs(a), l.budget}
}

func (l limitedLog) WithGroup(name string) slog.Handler {
	return limitedLog{l.Handler.WithGroup(name), l.budget}
}
