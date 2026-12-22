package fencebroker

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// StoreRig runs the broker with the package's fakes over another Store.
type StoreRig struct {
	r   *rig
	cfg Config
}

// NewStoreRig returns a rig whose VM exits after one observation.
func NewStoreRig(t testing.TB) *StoreRig {
	r := newRig(t)
	r.exec.exitAfter = 1
	return &StoreRig{r: r, cfg: r.config()}
}

// Allowlist is the rig's allowlist.bin.
func (s *StoreRig) Allowlist() []byte { return allowlistBytes(s.r.t) }

// Request is a stop request for the first VM.
func (s *StoreRig) Request() []byte { return encode(s.r.t, request(s.r.t, 0, 0x5a)) }

// Target is the VM and launch that Request fences.
func (s *StoreRig) Target() (record.UUID, codec.NodeLaunch) { return uid(0x10), oldLaunch(0) }

// Start is a broker process start over store.
func (s *StoreRig) Start(store Store) *Broker {
	s.r.t.Helper()
	s.r.exec.store, s.cfg.Store = store, store
	b, err := New(s.cfg)
	if err != nil {
		s.r.t.Fatal(err)
	}
	s.r.b = b
	return b
}

// Stops counts the stops sent to the fake host.
func (s *StoreRig) Stops() int { return s.r.exec.stopCalls }

// Verify checks a completed result as the takeover side does.
func (s *StoreRig) Verify(res Result) error {
	return verifier(s.r.t, s.r).Verify(fenceAtt(res, oldLaunch(0)))
}
