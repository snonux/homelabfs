package csirecord

import (
	"fmt"
	"slices"
)

const (
	readerFormat = 2
	maxReaders   = 8
)

// SharedReaders selects a separate, read-only claim format for every volume
// accessed through store. Provisioning never converts an existing claim.
func SharedReaders(store ClaimStore) ClaimStore { return readerStore{store} }

type readerStore struct{ ClaimStore }

func formatOf(store ClaimStore) uint64 {
	if _, ok := store.(readerStore); ok {
		return readerFormat
	}
	return claimFormat
}

// Reader names one worker's whole-volume read-only stage. An end without
// proof retains the slot permanently and prevents further admissions.
type Reader struct {
	Worker   string
	Store    ID
	Stage    uint64
	View     string
	Boot     ID
	Unproven bool
}

func (c Claim) validReaders() bool {
	if c.Format == claimFormat {
		return c.Readers == nil
	}
	if c.Worker != "" || len(c.Readers) > maxReaders {
		return false
	}
	for i, r := range c.Readers {
		if !validName(r.Worker) || !r.Store.Valid() || !validName(r.View) || !r.Boot.Valid() ||
			r.Stage == 0 || r.Stage > c.Highest || i > 0 && c.Readers[i-1].Stage >= r.Stage {
			return false
		}
		for _, prior := range c.Readers[:i] {
			if prior.Worker == r.Worker || prior.Store == r.Store {
				return false
			}
		}
	}
	return true
}

func (c Claim) readerNames(o owner, s Stage) (bool, error) {
	for _, r := range c.Readers {
		if r.Worker != o.Worker || r.Store != o.Store || r.Stage != s.Generation {
			continue
		}
		if !s.ReadOnly || r.View != s.View || r.Boot != s.Boot {
			return false, fmt.Errorf("%w: reader stage %d", ErrClaimMismatch, s.Generation)
		}
		return !r.Unproven, nil
	}
	return false, nil
}

func (c Claim) admitReader(o owner, readOnly bool) error {
	if !readOnly {
		return ErrModeRefused
	}
	for _, r := range c.Readers {
		if r.Worker == o.Worker || r.Store == o.Store {
			return ErrClaimMismatch
		}
		if r.Unproven {
			return ErrClaimHeld
		}
	}
	if len(c.Readers) >= maxReaders {
		return ErrClaimHeld
	}
	return nil
}

// endStage is called only after names matched the exact owner and stage.
func (c Claim) endStage(s Stage) Claim {
	if c.Format != readerFormat {
		return c.drop(s.End)
	}
	c.Readers = slices.Clone(c.Readers)
	for i, r := range c.Readers {
		if r.Stage == s.Generation {
			if s.End == Rebooted {
				c.Readers[i].Unproven = true
			} else {
				c.Readers = slices.Delete(c.Readers, i, i+1)
			}
			break
		}
	}
	return c
}

// Summary preserves the single-holder status fields. For a shared claim
// they describe the oldest retained reader, and readers counts all slots.
func (c Claim) Summary() (worker string, stage uint64, unproven, readers int) {
	if len(c.Readers) == 0 {
		return c.Worker, c.Stage, len(c.Unproven), 0
	}
	first := c.Readers[0]
	if !first.Unproven {
		stage = first.Stage
	}
	for _, r := range c.Readers {
		if r.Unproven {
			unproven++
		}
	}
	return first.Worker, stage, unproven, len(c.Readers)
}
