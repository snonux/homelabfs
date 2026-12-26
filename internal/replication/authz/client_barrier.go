package authz

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// For now M must be A. Check both roles even on the first request and
// the empty reply. A session with a memory-only peer cannot attest a cut.
func (v view) barrierOrigin(stream record.OriginStream) error {
	if !v.barriers {
		return fmt.Errorf("client barriers disabled")
	}
	if err := v.need(Origin, Sequencer); err != nil {
		return err
	}
	if err := v.toMemory(); err != nil {
		return err
	}
	return v.installedStream(stream)
}

func (v view) barrierAnswer(ref *record.NormalRef) error {
	if !v.barriers {
		return fmt.Errorf("client barriers disabled")
	}
	if err := v.need(Sequencer, Origin); err != nil {
		return err
	}
	if err := v.need(Memory, Origin); err != nil {
		return err
	}
	if ref != nil {
		return v.installedStream(ref.Stream)
	}
	return nil
}

// The control codec binds Stream.Origin to the sender. A barrier also
// needs the exact creator launch of this session.
func (v view) durable(p record.Durable) error {
	if p.Last.Kind == record.NormalBarrierKind {
		if p.Last.Creator != v.sender {
			return fmt.Errorf("client barrier DURABLE from another launch")
		}
		return v.barrierOrigin(p.Stream)
	}
	if err := v.installedStream(p.Stream); err != nil {
		return err
	}
	return v.toMemory()
}
