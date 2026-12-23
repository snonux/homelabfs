package daemoncli

// The supervisor's state as a node_exporter textfile, for the rules in docs/ops/alerts
// (task 7c5). Only the flag --textfile turns it on. Metrics must never take an answer
// away: a directory that cannot be written is logged and tried again, and one that hangs
// holds only this goroutine.

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/metrics"
)

// superviseReport is the time between two writes without a change. The rule for "no news"
// allows 120 s. Tests replace it.
var superviseReport = 15 * time.Second

// reporter writes the last state given to set. A nil one does nothing.
type reporter struct {
	dir          string
	node, volume fsapi.UUID
	logger       *slog.Logger

	mu     sync.Mutex
	state  string
	wake   chan struct{}
	quit   chan struct{}
	ended  chan struct{}
	failed string // the last error, so that it is logged once
}

// newReporter starts the writer. dir is compared with the daemon's own trees by name only:
// a look at a path could hang.
func newReporter(dir string, c Config, rec *csiDir, logger *slog.Logger) *reporter {
	if dir == "" {
		return nil
	}
	trees := []string{c.ControlDir, c.VolumeDir, c.Mountpoint}
	if rec != nil {
		trees = append(trees, rec.file.Dir)
	}
	for _, own := range trees {
		if containsPath(own, dir) || containsPath(dir, own) {
			logger.Error("no state is reported: the textfile directory overlaps one of the daemon's", "textfile", dir, "overlaps", own)
			return nil
		}
	}
	r := &reporter{dir: dir, logger: logger, wake: make(chan struct{}, 1), quit: make(chan struct{}), ended: make(chan struct{})}
	r.node, _ = fsapi.ParseUUID(c.NodeID)     // checked with the configuration
	r.volume, _ = fsapi.ParseUUID(c.VolumeID) // likewise
	go r.run()
	return r
}

func (r *reporter) run() {
	defer close(r.ended)
	tick := time.NewTicker(superviseReport)
	defer tick.Stop()
	for {
		select {
		case <-r.wake:
		case <-tick.C:
		case <-r.quit:
			r.write() // the last state
			return
		}
		r.write()
	}
}

func (r *reporter) write() {
	r.mu.Lock()
	state := r.state
	r.mu.Unlock()
	if state == "" {
		return
	}
	body, err := metrics.Supervisor(r.node, r.volume, state, time.Now())
	if err == nil {
		err = checkPath(r.dir, false)
	}
	if err == nil {
		err = metrics.WriteTextfileAs(r.dir, metrics.SupervisorFileName(r.volume), body)
	}
	text := ""
	if err != nil {
		text = fmt.Sprint(err)
	}
	if text != r.failed && text != "" {
		r.logger.Error("the state was not written for the alarm; trying again", "textfile", filepath.Clean(r.dir), "error", text)
	}
	r.failed = text
}

func (r *reporter) set(state string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.state = state
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default: // a write that has not begun will see it
	}
}

// stopped reports an accepted stop, after which silence is no fault. It waits at most 2 s;
// without that last word the alarm for silence comes, which is the safe side.
func (r *reporter) stopped() {
	if r == nil {
		return
	}
	r.set("stopped")
	close(r.quit)
	select {
	case <-r.ended:
	case <-time.After(2 * time.Second):
		r.logger.Error("the stop was not written for the alarm: the textfile directory hangs", "textfile", r.dir)
	}
}
