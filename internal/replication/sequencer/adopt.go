package sequencer

import (
	"bytes"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// What a restarted origin left open (docs/design/Lab-mount.md, "Node C comes back"). The
// caller has A's seal of the earlier launch on disk and holds the stream lock throughout.

// Left is the work of an earlier launch that this Machine still has.
type Left struct {
	Grant    []byte // the exact frame of the grant without a published result, or nil
	Selected bool   // its choice is selected
	Barrier  bool   // a barrier took its cut, or waits for it
}

// LeftBy says what of old is open. false: there is other work too, or the state of the
// open slot is one that no frame of old can have left behind.
func (m *Machine) LeftBy(old record.Launch) (Left, bool) {
	var l Left
	if m.poisoned || len(m.queued) != 0 || m.runs.any() {
		return l, false
	}
	for _, r := range m.barriers {
		if r.Launch != old {
			return l, false
		}
		l.Barrier = true
	}
	if b := m.barrier; b != nil {
		if b.request.Launch != old {
			return l, false
		}
		l.Barrier = true
	}
	s := m.slot
	if s == nil {
		return l, true
	}
	if s.request.Launch != old || s.phase != granted && s.phase != selected || l.Barrier {
		return l, false
	}
	l.Grant, l.Selected = bytes.Clone(s.grantRaw), s.phase == selected
	return l, true
}

// Adopt hands the open slot of old to the successor that a names: it is told the rest of
// the slot, and its frames count. Until Adopted nothing is sent.
func (m *Machine) Adopt(old record.Launch, a *record.Adoption) error {
	s := m.slot
	if s == nil || s.request.Launch != old || s.phase != granted && s.phase != selected ||
		!a.Holds(s.stage.Slot, old, a.Successor()) || a.Declines() && s.phase != granted {
		return reject(fsapi.Stale, "no open slot of the earlier launch")
	}
	s.request.Launch, s.request.Session, s.adopted, s.silent = a.Successor(), record.UUID{}, a, true
	return nil
}

// Adopted ends that and returns the certificate of the slot's choice, or nil if the slot
// has its result already. An open slot without a certificate is an error.
func (m *Machine) Adopted() ([]byte, error) {
	s := m.slot
	if s == nil {
		return nil, nil
	}
	if s.adopted == nil || s.phase != selected {
		return nil, reject(fsapi.Stale, "the adopted slot has no selected choice")
	}
	s.silent = false
	return bytes.Clone(s.selRaw), nil
}
