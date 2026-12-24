package smokeadapter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// ledger records the commands with effects on one volume in the controller's state
// directory: one file before a command is sent and one after its end is known.
// Both are created exclusively and synced, and neither is ever changed or removed.
// IDs have no dots, so the dots keep volumes apart.
type ledger struct {
	dir, volume, step, planHash string
}

type sentRecord struct {
	PlanHash    string    `json:"plan_hash"`
	Step        string    `json:"step"`
	Command     string    `json:"command"`
	Machine     string    `json:"machine"`
	StdinSHA256 string    `json:"stdin_sha256"`
	At          time.Time `json:"at"`
}

type endedRecord struct {
	// Sent is false if ssh never started, so the command cannot have run.
	Sent bool      `json:"sent"`
	Exit int       `json:"exit"`
	At   time.Time `json:"at"`
}

const sentPrefix, endedPrefix = "smoke-sent.", "smoke-ended."

func (l ledger) key(command string) string {
	return l.volume + "." + l.step + "." + command + ".json"
}

// begin admits a command to be sent once. It refuses if any command on the volume
// has no recorded end, and if this one was sent before, whatever its end was.
func (l ledger) begin(r sentRecord) error {
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return refused("operation record: %w", err)
	}
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name()] = true
	}
	for name := range names {
		if key, ok := strings.CutPrefix(name, sentPrefix); ok && strings.HasPrefix(key, l.volume+".") && !names[endedPrefix+key] {
			return uncertain("the end of an earlier command is unknown: %s has no %s; nothing with effects is sent to this volume", name, endedPrefix+key)
		}
	}
	key := l.key(r.Command)
	if names[sentPrefix+key] {
		return refused("%s was sent already in step %s and is not sent again", r.Command, l.step)
	}
	r.PlanHash, r.Step, r.At = l.planHash, l.step, time.Now().UTC()
	if err := labrunner.WriteJSON(filepath.Join(l.dir, sentPrefix+key), r); err != nil {
		return refused("operation record: %w", err)
	}
	return nil
}

func (l ledger) end(command string, r endedRecord) error {
	r.At = time.Now().UTC()
	return labrunner.WriteJSON(filepath.Join(l.dir, endedPrefix+l.key(command)), r)
}

// refused is an error with nothing sent, or with a known end.
func refused(format string, args ...any) error {
	return &labrunner.Error{Category: "infrastructure", Err: fmt.Errorf(format, args...)}
}

func uncertain(format string, args ...any) error {
	return &labrunner.Error{Category: "infrastructure", Uncertain: true, Err: fmt.Errorf(format, args...)}
}
