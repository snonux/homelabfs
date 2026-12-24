package smokeadapter

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// ledger records the commands with effects on one volume in the controller's state
// directory: one file before a command is sent and one after its end is known.
// Both are created exclusively and synced, and neither is ever changed or removed.
// IDs and command names have no dots, so the dots keep volumes and attempts apart. A
// lock file for the volume keeps two adapters from looking at the same time.
type ledger struct {
	dir, volume, step, planHash string
}

func ledgerOf(req labrunner.SmokeRequest) ledger {
	return ledger{dir: req.Plan.StateDir, volume: req.Volume, step: req.Step.ID, planHash: req.PlanHash}
}

// maxAttempts bounds how often one command is tried in one step. The unmount rule
// (docs/spec/CSI.md) tries once a second for at most 15 s.
const maxAttempts = 20

type sentRecord struct {
	PlanHash    string    `json:"plan_hash"`
	Step        string    `json:"step"`
	Command     string    `json:"command"`
	Attempt     int       `json:"attempt"`
	Machine     string    `json:"machine"`
	StdinSHA256 string    `json:"stdin_sha256"`
	At          time.Time `json:"at"`
}

type endedRecord struct {
	// Sent is false if ssh never started, so the command cannot have run.
	Sent bool `json:"sent"`
	Exit int  `json:"exit"`
	// Busy is true if the command ended, said that something was in use, and changed
	// nothing. Only then, or if it was not sent, may a new attempt follow.
	Busy bool      `json:"busy"`
	At   time.Time `json:"at"`
}

// readEnd reads the record of an end. A person may have written it (docs/Live-smoke-tests.md,
// "After a kill"), so each member must be there: one that is left out says nothing.
func readEnd(path string) (endedRecord, error) {
	var r struct {
		Sent *bool      `json:"sent"`
		Exit *int       `json:"exit"`
		Busy *bool      `json:"busy"`
		At   *time.Time `json:"at"`
	}
	if err := labrunner.ReadJSON(path, &r); err != nil {
		return endedRecord{}, err
	}
	var missing []string
	for _, m := range []struct {
		name  string
		there bool
	}{{"sent", r.Sent != nil}, {"exit", r.Exit != nil}, {"busy", r.Busy != nil}, {"at", r.At != nil}} {
		if !m.there {
			missing = append(missing, m.name)
		}
	}
	if len(missing) != 0 {
		return endedRecord{}, fmt.Errorf("%s does not say %s", filepath.Base(path), strings.Join(missing, ", "))
	}
	return endedRecord{Sent: *r.Sent, Exit: *r.Exit, Busy: *r.Busy, At: *r.At}, nil
}

const sentPrefix, endedPrefix, lockPrefix = "smoke-sent.", "smoke-ended.", "smoke-lock."

// key names an attempt's two files. The first attempt has no number; the dot before
// the others' keeps them apart from every command name.
func (l ledger) key(command string, attempt int) string {
	if attempt > 1 {
		command += "." + strconv.Itoa(attempt)
	}
	return l.volume + "." + l.step + "." + command + ".json"
}

// sending is an admitted attempt. It holds the volume's lock until release.
type sending struct {
	path string // of the record of its end
	lock *os.File
}

// begin admits one attempt of a command. It refuses while another adapter is between
// its own look and its recorded end, while any command on the volume has no recorded
// end, and if this command was sent before in this step, unless that attempt is known
// to have changed nothing.
func (l ledger) begin(r sentRecord) (*sending, error) {
	lock, err := os.OpenFile(filepath.Join(l.dir, lockPrefix+l.volume), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, refused("operation record: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, refused("another adapter is sending to this volume: %w", err)
	}
	key, err := l.admit(r)
	admitted := &sending{path: filepath.Join(l.dir, endedPrefix+key), lock: lock}
	if err != nil {
		admitted.release()
		return nil, err
	}
	return admitted, nil
}

// admit looks and writes the record of the start. The caller holds the lock.
func (l ledger) admit(r sentRecord) (string, error) {
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return "", refused("operation record: %w", err)
	}
	ends := map[string]endedRecord{}
	for _, e := range entries {
		key, ok := strings.CutPrefix(e.Name(), sentPrefix)
		if !ok || !strings.HasPrefix(key, l.volume+".") {
			continue
		}
		if ends[key], err = readEnd(filepath.Join(l.dir, endedPrefix+key)); err != nil {
			return "", uncertain("the end of an earlier command is unknown, and nothing with effects is sent to this volume: %w", err)
		}
	}
	r.Attempt = 1
	for {
		last, ok := ends[l.key(r.Command, r.Attempt)]
		if !ok {
			break
		}
		if last.Sent && !last.Busy {
			return "", refused("%s was sent already in step %s and is not sent again", r.Command, l.step)
		}
		if r.Attempt++; r.Attempt > maxAttempts {
			return "", refused("%s was tried %d times in step %s", r.Command, maxAttempts, l.step)
		}
	}
	key := l.key(r.Command, r.Attempt)
	r.PlanHash, r.Step, r.At = l.planHash, l.step, time.Now().UTC()
	if err := labrunner.WriteJSON(filepath.Join(l.dir, sentPrefix+key), r); err != nil {
		return "", refused("operation record: %w", err)
	}
	return key, nil
}

// ended lists the commands with effects on the volume, of all steps, by the end on record.
// It is uncertain if one has none.
func (l ledger) ended() (map[string]endedRecord, error) {
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return nil, refused("operation record: %w", err)
	}
	all := map[string]endedRecord{}
	for _, e := range entries {
		key, ok := strings.CutPrefix(e.Name(), sentPrefix)
		if !ok || !strings.HasPrefix(key, l.volume+".") {
			continue
		}
		end, err := readEnd(filepath.Join(l.dir, endedPrefix+key))
		if err != nil {
			return nil, uncertain("the end of an earlier command is unknown: %w", err)
		}
		all[strings.TrimSuffix(strings.TrimPrefix(key, l.volume+"."), ".json")] = end
	}
	return all, nil
}

func (s *sending) end(r endedRecord) error {
	r.At = time.Now().UTC()
	return labrunner.WriteJSON(s.path, r)
}

// release lets other adapters look. Without a recorded end they are stopped by that.
// It unlocks before it closes: a child of this process that is between fork and exec
// has a copy of the file, and with a close alone would keep the lock.
func (s *sending) release() {
	_ = syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN)
	_ = s.lock.Close()
}

// refused is an error with nothing sent, or with a known end.
func refused(format string, args ...any) error {
	return &labrunner.Error{Category: "infrastructure", Err: fmt.Errorf(format, args...)}
}

func uncertain(format string, args ...any) error {
	return &labrunner.Error{Category: "infrastructure", Uncertain: true, Err: fmt.Errorf(format, args...)}
}

// isUncertain reports whether err, or any error joined or wrapped in it, leaves open what
// a remote command did.
func isUncertain(err error) bool {
	if e, ok := err.(*labrunner.Error); ok && e.Uncertain { // errors.As would stop at the first of several
		return true
	}
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		return slices.ContainsFunc(e.Unwrap(), isUncertain)
	case interface{ Unwrap() error }:
		return isUncertain(e.Unwrap())
	}
	return false
}
