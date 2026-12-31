package fencebroker

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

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

// RequestOn is a stop request with its own nonce for launch l of VM index vm.
func (s *StoreRig) RequestOn(vm byte, l codec.NodeLaunch, nonce byte) []byte {
	q := request(s.r.t, vm, nonce)
	q.Target.Launch = l
	return encode(s.r.t, q)
}

// VM and Old are the enrolled VM with index i and its first launch.
func (s *StoreRig) VM(i byte) record.UUID       { return uid(0x10 + i) }
func (s *StoreRig) Old(i byte) codec.NodeLaunch { return oldLaunch(i) }
func (s *StoreRig) Fresh(n byte) codec.NodeLaunch {
	return codec.NodeLaunch{Node: uid(0x20), Incarnation: uid(0xb0 + n), Launch: uid(0xc0 + n)}
}

// Host replaces the simulated host by one with running VMs. A signalled VM
// exits after one observation, or never; loseReplies loses the next replies.
func (s *StoreRig) Host(hang bool, loseReplies int) {
	s.r.exec.vms = map[record.UUID]*vmState{}
	s.r.exec.exitAfter, s.r.exec.loseStopReply = 1, loseReplies
	if hang {
		s.r.exec.exitAfter = -1
	}
}

// Present sets the present inventory: the first VM was looked at in l and has these views,
// by default those of every request.
func (s *StoreRig) Present(l codec.NodeLaunch, views ...record.UUID) {
	s.r.exec.mu.Lock()
	defer s.r.exec.mu.Unlock()
	s.r.exec.present = presentAt(fixtureAllowlist(), l, views...)
}

// Views are those of every request.
func (s *StoreRig) Views() []record.UUID { return []record.UUID{uid(0x75), uid(0x76)} }

// Key and Plans are those of the broker.
func (s *StoreRig) Key() ed25519.PrivateKey { return brokerKey }
func (s *StoreRig) Plans() []Plan           { return []Plan{fixturePlan()} }

// Now is the time on the broker clock.
func (s *StoreRig) Now() time.Time { return s.r.clock.Now() }

// Elapsed and Advance read and move the broker clock.
func (s *StoreRig) Elapsed() time.Duration  { return s.r.clock.Now().Sub(t0) }
func (s *StoreRig) Advance(d time.Duration) { s.r.clock.Advance(d) }

// Authorize records l as the recovery launch of the first VM.
func (s *StoreRig) Authorize(l codec.NodeLaunch) error {
	return s.r.b.AuthorizeRecoveryLaunch(s.r.t.Context(), uid(0x10), l, recovery)
}

// AuthorizeAgain is Authorize as builds before M1 and M2 did it: also for a launch that was
// granted before. Their stores have such grants, and every rule has to hold there too.
func (s *StoreRig) AuthorizeAgain(l codec.NodeLaunch) error {
	return s.r.b.grantAgain(uid(0x10), l, recovery)
}

func (b *Broker) grantAgain(vm record.UUID, l codec.NodeLaunch, auth record.Artifact) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, err := checkVM(b.cfg.Store, vm)
	if err != nil {
		return b.met(vm, err)
	}
	if _, ok := v.open(vm); ok {
		return ErrConflict
	}
	if !v.exists {
		return ErrNotFound
	}
	if v.guard.revokes(l) {
		return ErrInhibited
	}
	if err := v.checkProof(); err != nil {
		return err
	}
	return b.writeGrant(vm, v.guard, l, auth)
}

// SubmitAgain is Submit as builds did it before a later start of the guest refused a request: also about a launch that is over by one. Their
// stores have such requests, and their tombstones.
func (s *StoreRig) SubmitAgain(raw []byte) (Result, error) {
	b, d := s.r.b, record.Hash(sha256.Sum256(raw))
	b.mu.Lock()
	defer b.mu.Unlock()
	req, err := decodeRequest(raw)
	if err != nil {
		return Result{}, err
	}
	pt, err := b.bind(req)
	if err != nil {
		return Result{}, err
	}
	if err := errors.Join(b.cfg.Store.Put(requestPath(d), raw), b.audit(EventAccepted, d, req.Target.VM, 0, "")); err != nil {
		return Result{}, err
	}
	return b.resume(s.r.t.Context(), raw, d, req, pt)
}

// VerifyOn checks a completed result that stopped launch l.
func (s *StoreRig) VerifyOn(res Result, l codec.NodeLaunch) error {
	return verifier(s.r.t, s.r).Verify(fenceAtt(res, l))
}

// Target is the VM and launch that Request fences.
func (s *StoreRig) Target() (record.UUID, codec.NodeLaunch) { return uid(0x10), oldLaunch(0) }

// Start is a broker process start over store.
func (s *StoreRig) Start(store Store) *Broker {
	s.r.t.Helper()
	b, err := s.TryStart(store)
	if err != nil {
		s.r.t.Fatal(err)
	}
	return b
}

// TryStart is Start for a store that may be refused.
func (s *StoreRig) TryStart(store Store) (*Broker, error) {
	s.r.exec.store, s.cfg.Store = store, store
	b, err := New(s.cfg)
	s.r.b = b
	return b, err
}

// Context is the test's context.
func (s *StoreRig) Context() context.Context { return s.r.t.Context() }

// Stops counts the stops sent to the fake host.
func (s *StoreRig) Stops() int { return s.r.exec.stopCalls }

// Verify checks a completed result as the takeover side does.
func (s *StoreRig) Verify(res Result) error {
	return verifier(s.r.t, s.r).Verify(fenceAtt(res, oldLaunch(0)))
}

// Machine lets the next broker process of the rig run in this boot of this machine.
func (s *StoreRig) Machine(k Kernel) {
	s.r.exec.hostBoot, s.cfg.HostBoot, s.cfg.Kernel = k.Boot, k.Boot, func() (Kernel, error) { return k, nil }
}

// Says replaces the word of the kernel, and leaves the boot for which the broker was started.
func (s *StoreRig) Says(k func() (Kernel, error)) { s.cfg.Kernel = k }

// Runs says whether the guest is on the host, for a look at how it stands.
func (s *StoreRig) Runs(vm byte, up bool) { s.r.exec.up[s.VM(vm)] = up }

// Stands lets a look at a guest say something else, nil for the truth.
func (s *StoreRig) Stands(f func(Standing) (Standing, error)) { s.r.exec.standing = f }

// Looks counts the looks at how a guest stands.
func (s *StoreRig) Looks() int { return s.r.exec.asked }

// Mute lets the next broker process have a host that cannot be asked how a guest stands.
func (s *StoreRig) Mute() { s.cfg.Executor = struct{ Executor }{s.r.exec} }

// Slow lets each answer about a guest take d.
func (s *StoreRig) Slow(d time.Duration) { s.r.exec.observeDelay = d }

// PutStart appends a start as a guard would that asks nobody, and as every guard did before EventStartedInTurn.
func PutStart(s Store, vm record.UUID, l codec.NodeLaunch, k Kernel) error {
	return appendAudit(s, AuditRecord{Event: EventStarted, VM: vm, Start: Start{Launch: l, Kernel: k}})
}

// PutIncident appends one about vm.
func PutIncident(s Store, vm record.UUID) error {
	return appendAudit(s, AuditRecord{Event: EventIncident, VM: vm, Detail: "test"})
}

// IsIncidentRecord reports whether raw is the audit record of an incident.
func IsIncidentRecord(raw []byte) bool {
	a, err := decodeAudit(raw)
	return err == nil && a.Event == EventIncident
}
