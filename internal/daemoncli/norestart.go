package daemoncli

// What a daemon tells its supervisor before it acts on something that only its memory holds
// (task mc5, docs/design/Restart-after-kill.md), off by default: only nfs_restart_after_kill
// turns it on. A volume that is blocked, a claim seen to be another's or a failed record store
// die with the process, and the next daemon would serve again. What was written into the
// pipe of the ready line outlives a SIGKILL and needs no disk.

import (
	"encoding/json"
	"io"
	"sync"
)

// noRestart is the one line that can follow the ready line.
type noRestart struct {
	Reason string `json:"no_restart"`
}

// teller writes that line, at most once: the first reason is enough. A nil teller only
// writes the ready line, unchanged.
type teller struct {
	mu     sync.Mutex
	output io.Writer // nil until the ready line is written, which must be the first
	reason string
}

func newTeller(c Config) *teller {
	if !c.NFSRestartAfterKill {
		return nil
	}
	return &teller{}
}

// no tells the reason. It returns once the line is in the pipe, so whatever the caller does
// next is known. A write that fails is not repeated: the supervisor is gone then, and the next
// one never has this daemon's pipe.
func (t *teller) no(reason string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.reason != "" {
		return
	}
	t.reason = reason
	if t.output != nil {
		_, _ = t.output.Write(t.line())
	}
}

func (t *teller) line() []byte {
	raw, _ := json.Marshal(noRestart{t.reason}) // a string always encodes
	return append(raw, '\n')
}

// ready writes the ready line and, in the same write, what was to be told before it.
func (t *teller) ready(output io.Writer, r csiReady) error {
	if t == nil {
		return json.NewEncoder(output).Encode(r)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r.TellsNoRestart = true
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if t.reason != "" {
		raw = append(raw, t.line()...)
	}
	if _, err := output.Write(raw); err != nil {
		return err
	}
	t.output = output
	return nil
}
