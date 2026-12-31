package powercycle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// Phase is how far a run has come. A phase is written before its first step.
type Phase string

// The phases, in their order.
const (
	Planned         Phase = "PLANNED"
	Quiescing       Phase = "QUIESCING"
	Draining        Phase = "DRAINING"
	StorageStopping Phase = "STORAGE_STOPPING"
	CoordStopping   Phase = "COORD_STOPPING"
	GuestStopping   Phase = "GUEST_STOPPING"
	Stopped         Phase = "STOPPED"
	CoordStarting   Phase = "COORD_STARTING"
	PairStarting    Phase = "PAIR_STARTING"
	Recovering      Phase = "RECOVERING"
	Returning       Phase = "RETURNING"
	Opening         Phase = "OPENING"
	Serving         Phase = "SERVING"
)

const (
	maxTries = 3 // of one step without its effect, over all calls
	maxSteps = 4096
)

// Done is one command that had an effect. Ended is zero until its effect was seen: whoever finds it so looks first.
type Done struct {
	Op     string    `json:"op"`
	Target string    `json:"target"`
	Begun  time.Time `json:"begun"`
	Ended  time.Time `json:"ended,omitzero"`
	Saw    string    `json:"saw,omitempty"`
	Error  string    `json:"error,omitempty"`
	Aside  bool      `json:"aside,omitempty"` // a person looked, and the step may be tried again
}

// State is all that a run knows, replaced on the disk before and behind each effect.
type State struct {
	Version  int       `json:"version"`
	Manifest string    `json:"manifest_sha256"`
	Run      string    `json:"run"`
	Phase    Phase     `json:"phase"`
	Since    time.Time `json:"since"`
	Steps    []Done    `json:"steps"`
	// Ran is what each daemon and guest was at the beginning: its launch or process, which must not come again.
	Ran map[string]string `json:"ran,omitempty"`
	// Cut is there once the drain was complete. Unclean says why the stop is no clean one all the same.
	Cut     *Cut     `json:"cut,omitempty"`
	Unclean []string `json:"unclean,omitempty"`
	// Now is the launch of each guest behind the power-off.
	Now map[string]string `json:"now,omitempty"`
	// Before is the attempt that the leader knew at the beginning, and Attempt the one of the cold start.
	Before   string   `json:"before,omitempty"`
	Attempt  string   `json:"attempt,omitempty"`
	Verified []string `json:"verified,omitempty"`
	Notes    []string `json:"notes,omitempty"`
	// Done is there once the last look of STOPPED or SERVING has passed.
	Done bool `json:"done,omitempty"`
}

// ErrOther is a state that belongs to another manifest.
var ErrOther = errors.New("the state belongs to another manifest")

// store is the state on the disk, with the lock that keeps a second harness out.
type store struct {
	path string
	lock *os.File
	State
}

func openStore(m Manifest, now time.Time, create bool) (*store, error) {
	hash, err := m.Hash()
	if err != nil {
		return nil, err
	}
	if create {
		if err := os.MkdirAll(m.StateDir, 0o700); err != nil {
			return nil, err
		}
	}
	lock, err := os.OpenFile(filepath.Join(m.StateDir, "power.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	s := &store{path: filepath.Join(m.StateDir, "power.json"), lock: lock}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(errors.New("another harness is at work on this run"), lock.Close())
	}
	err = labrunner.ReadJSON(s.path, &s.State)
	switch {
	case errors.Is(err, os.ErrNotExist) && create:
		s.State = State{Version: 1, Manifest: hash, Run: m.Run, Phase: Planned, Since: now, Ran: map[string]string{}, Now: map[string]string{}}
		err = s.save()
	case err == nil && (s.Version != 1 || s.Manifest != hash || s.Run != m.Run):
		err = fmt.Errorf("%w: %s", ErrOther, s.path)
	}
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return s, nil
}

func (s *store) close() error { return s.lock.Close() }

func (s *store) save() error {
	if len(s.Steps) > maxSteps {
		return errors.New("the state has too many steps")
	}
	return labrunner.ReplaceJSON(s.path, s.State)
}

// enter writes the phase.
func (s *store) enter(p Phase, now time.Time) error {
	s.Phase, s.Since, s.Done = p, now, false
	return s.save()
}

// tries counts what was begun and did not show its effect.
func (s *store) tries(op, target string) (n int) {
	for _, d := range s.Steps {
		if d.Op == op && d.Target == target && d.Saw == "" && !d.Aside {
			n++
		}
	}
	return n
}

// asked says whether this step was ever begun, also in an earlier call, and whatever came of it.
func (s *store) asked(op, target string) bool {
	return slices.ContainsFunc(s.Steps, func(d Done) bool { return d.Op == op && d.Target == target })
}
