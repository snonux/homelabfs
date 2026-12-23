// Package fakehost is a colocated host for tests of the CSI node service: the
// real stage records and claims (internal/csirecord) in memory, without a
// network, a daemon or an NFS server. Only tests import it.
package fakehost

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Port is the export's of volume ID(10), the next one's of ID(11), and so on.
// FileID is every view's root.
const (
	Port   = 20490
	FileID = 14868532337183084562
)

// ID returns a fixed UUID for a test.
func ID(b byte) csirecord.ID { return csirecord.ID{0: 1, 15: b} }

// Fault is what happens to one request.
type Fault int

// Faults.
const (
	Lost  Fault = iota + 1 // the request never arrives
	Reply                  // the request is carried out and its reply is lost
	Late                   // like Lost, but Deliver carries it out later
	// Running is Late for a request that the daemon has begun: a Stage has passed
	// the check of its authority, so only the end of the daemon stops it.
	Running
)

// Daemon is a real backend that takes the place of the Host's own records.
type Daemon interface {
	csihostapi.Backend
	Restart()
	Transition()
	EndOtherBoots(boot csirecord.ID)
	Interrupt()
	Current(volume csirecord.ID) *csirecord.Stage
}

// Host is one worker's host.
type Host struct {
	t      testing.TB
	fs     vfs.FS
	claims *csirecord.MemoryClaims
	server netip.Addr

	mu     sync.Mutex
	store  *csirecord.Store
	auth   csirecord.Authority
	reason csihostapi.Reason
	ro     bool // every view is read-only
	answer csihostapi.Answer
	faults map[csihostapi.Operation][]Fault
	late   []func()
	log    []string
	boots  []csirecord.ID
	revoke int // revocations that fail
	daemon Daemon
	lives  int // restarts of daemon

	// Garble makes the answer of the next successful Stage unreadable.
	Garble bool
	// Ended, if set, runs once after the next Unstage or Unpublish was carried out.
	Ended func()
}

// Claims makes the claim store that the hosts of a test share.
func Claims(t testing.TB, volumes ...csirecord.ID) *csirecord.MemoryClaims {
	t.Helper()
	claims := csirecord.NewMemoryClaims(ID(1))
	for _, v := range volumes {
		if err := csirecord.ProvisionClaim(context.Background(), claims, v); err != nil {
			t.Fatal(err)
		}
	}
	return claims
}

// New makes the host of a worker, ready and serving. store tells the hosts of
// one test apart.
func New(t testing.TB, claims *csirecord.MemoryClaims, worker string, store byte, server netip.Addr) *Host {
	t.Helper()
	fs, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := csirecord.Create(context.Background(), fs, ID(1), ID(store), worker); err != nil {
		t.Fatal(err)
	}
	h := &Host{t: t, fs: &recordFS{FS: fs}, claims: claims, server: server, faults: map[csihostapi.Operation][]Fault{},
		auth: csirecord.Authority{Incarnation: ID(store + 100), Epoch: 1, Closure: strings.Repeat("ab", 32)}}
	h.open()
	return h
}

func (h *Host) open() {
	h.t.Helper()
	var err error
	if h.store, err = csirecord.Open(context.Background(), h.fs, h.claims, h.auth.Incarnation); err != nil {
		h.t.Fatal(err)
	}
	for _, s := range h.store.Stages() {
		if err := h.store.Readopt(context.Background(), s.Volume, h.auth); err != nil {
			h.t.Fatal(err)
		}
	}
}

// Use lets d answer the requests that arrive. Faults and SetReady still work;
// SetAnswer, Garble and EndBoot do not.
func (h *Host) Use(d Daemon) { h.daemon = d }

// Restart is a restart of the daemon: a new export authority, the same records.
func (h *Host) Restart() {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.daemon != nil {
		h.lives++
		h.daemon.Restart()
		return
	}
	h.auth.Incarnation[1]++
	h.open()
}

// FailRecords makes the next write of the record file fail after its rename: the
// store knows no outcome and refuses everything until Restart, which finds the
// new record.
func (h *Host) FailRecords() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fs.(*recordFS).fail.Store(true)
}

type recordFS struct {
	vfs.FS
	fail atomic.Bool
}

func (f *recordFS) SyncDir(ctx context.Context, name string) error {
	if f.fail.Swap(false) {
		return errors.New("broken disk")
	}
	return f.FS.SyncDir(ctx, name)
}

// Transition changes the export authority within the same daemon.
func (h *Host) Transition() {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.daemon != nil {
		h.daemon.Transition()
		return
	}
	h.auth.Epoch++
	for _, s := range h.store.Stages() {
		if err := readopt(h.store, s.Volume, h.auth); err != nil {
			h.t.Fatal(err)
		}
	}
}

// readopt gives a stage, if there is one, the authority.
func readopt(s *csirecord.Store, volume csirecord.ID, a csirecord.Authority) error {
	if cur, ok := s.Current(volume); !ok || cur.Authority == a {
		return nil
	}
	return s.Readopt(context.Background(), volume, a)
}

// EndBoot is the host seeing that the guest's VM process ended.
func (h *Host) EndBoot(volume csirecord.ID) {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	s, _ := h.store.Current(volume)
	r := csirecord.StageRef{Volume: volume, View: s.View, Boot: s.Boot, Stage: s.Generation}
	if err := h.store.EndBoot(context.Background(), r, h.auth, func(context.Context) error { return nil }); err != nil {
		h.t.Fatal(err)
	}
}

// SetReadOnly makes every view read-only, or none.
func (h *Host) SetReadOnly(ro bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ro = ro
}

// SetReady makes every view ready (""), or not for reason.
func (h *Host) SetReady(reason csihostapi.Reason) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reason = reason
}

// SetAnswer fixes what exports answer; "" follows the stage records.
func (h *Host) SetAnswer(a csihostapi.Answer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answer = a
}

// Fail gives the next request of o a fault; called again, the one after that.
func (h *Host) Fail(o csihostapi.Operation, f Fault) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.faults[o] = append(h.faults[o], f)
}

// Heal takes back every fault that did not happen yet.
func (h *Host) Heal() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.faults, h.revoke, h.reason, h.answer = map[csihostapi.Operation][]Fault{}, 0, "", ""
}

// Interrupt makes one more Unstage fail after its end was recorded, before the
// front end is revoked.
func (h *Host) Interrupt() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.daemon != nil {
		h.daemon.Interrupt()
		return
	}
	h.revoke++
}

// Deliver carries out the requests that are late.
func (h *Host) Deliver() {
	h.mu.Lock()
	late := h.late
	h.late = nil
	h.mu.Unlock()
	for _, do := range late {
		do()
	}
}

// Waiting is the number of late requests.
func (h *Host) Waiting() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.late)
}

// DeliverOne carries out the i-th late request only.
func (h *Host) DeliverOne(i int) {
	h.mu.Lock()
	do := h.late[i]
	h.late = slices.Delete(h.late, i, i+1)
	h.mu.Unlock()
	do()
}

// EndOtherBoots is the host seeing that every VM process but boot's ended. A
// stage that the old boot had begun to end is finished as the daemon would.
func (h *Host) EndOtherBoots(boot csirecord.ID) {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.daemon != nil {
		h.daemon.EndOtherBoots(boot)
		return
	}
	revoked := func(context.Context) error { return nil }
	for _, s := range h.store.Stages() {
		if s.Boot == boot {
			continue
		}
		r := csirecord.StageRef{Volume: s.Volume, View: s.View, Boot: s.Boot, Stage: s.Generation}
		err := h.store.EndBoot(context.Background(), r, h.auth, revoked)
		if errors.Is(err, csirecord.ErrEnding) {
			err = h.store.Unstage(context.Background(), r, h.auth, revoked)
		}
		if err != nil {
			h.t.Fatal(err)
		}
	}
}

// Calls returns and clears the operations that changed or could change something.
func (h *Host) Calls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.log
	h.log = nil
	return out
}

// Boots returns every boot ID that a request carried, once.
func (h *Host) Boots() []csirecord.ID {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.boots)
}

// Current returns the volume's stage record, nil if there is none.
func (h *Host) Current(volume csirecord.ID) *csirecord.Stage {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.daemon != nil {
		return h.daemon.Current(volume)
	}
	if s, ok := h.store.Current(volume); ok {
		return &s
	}
	return nil
}

// Claim returns the volume's claim.
func (h *Host) Claim(volume csirecord.ID) csirecord.Claim {
	h.t.Helper()
	r, err := csirecord.ReadClaim(context.Background(), h.claims, volume)
	if err != nil {
		h.t.Fatal(err)
	}
	return r.Claim
}

var errGone = &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "host-unreachable"}

// call runs do under o's fault. A nil boot is an operation without one.
func (h *Host) call(o csihostapi.Operation, boot *csirecord.ID, do func(Fault) error) error {
	h.mu.Lock()
	var f Fault
	if q := h.faults[o]; len(q) > 0 {
		f, h.faults[o] = q[0], q[1:]
	}
	if boot != nil {
		h.log = append(h.log, string(o))
		if !slices.Contains(h.boots, *boot) {
			h.boots = append(h.boots, *boot)
		}
	}
	if f == Late || f == Running {
		h.late = append(h.late, func() { _ = do(f) })
	}
	h.mu.Unlock()
	if f == Lost || f == Late || f == Running {
		return errGone
	}
	err := do(f)
	if f == Reply {
		return errGone
	}
	if err != nil {
		return csihostapi.AsError(err)
	}
	return nil
}

func (h *Host) life() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lives
}

func (h *Host) state() (*csirecord.Store, csirecord.Authority) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.store, h.auth
}

// Status implements csidriver.Host.
func (h *Host) Status(ctx context.Context, volume csirecord.ID, view string) (r csihostapi.StatusResult, err error) {
	err = h.call(csihostapi.OpStatus, nil, func(Fault) (err error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.daemon != nil {
			if r, err = h.daemon.Status(ctx, volume, view); err == nil && h.reason != "" {
				r.Ready, r.Reason = false, h.reason
			}
			return err
		}
		r = csihostapi.StatusResult{Ready: h.reason == "", Reason: h.reason, ReadOnly: h.ro, Answer: csihostapi.AnswerRefusing, Stop: csihostapi.StopUnknown, Authority: h.auth}
		if s, ok := h.store.Current(volume); ok && s.View == view {
			r.Stage, r.Answer = &s, csihostapi.AnswerServing
		}
		if h.answer != "" {
			r.Answer = h.answer
		}
		return nil
	})
	if err != nil {
		r = csihostapi.StatusResult{}
	}
	return r, err
}

// Stage implements csidriver.Host.
func (h *Host) Stage(ctx context.Context, q csirecord.StageRequest) (r csihostapi.StageResult, err error) {
	begun, checked := h.state()
	life := h.life()
	err = h.call(csihostapi.OpStage, &q.Boot, func(f Fault) (err error) {
		if h.daemon != nil {
			if f == Running && life != h.life() {
				return errGone // one step at a time: it waits, and passes no check first
			}
			r, err = h.daemon.Stage(context.WithoutCancel(ctx), q)
			return err
		}
		store, auth := h.state()
		if f == Running {
			if store != begun {
				return errGone
			}
			auth = checked
		}
		s, err := store.Stage(context.WithoutCancel(ctx), q, auth)
		if _, now := h.state(); now != auth { // as the Backend contract asks
			err = errors.Join(csirecord.ErrStaleAuthority, err, readopt(store, q.Volume, now))
		}
		r = csihostapi.StageResult{Stage: s, Export: netip.AddrPortFrom(h.server, Port+uint16(q.Volume[15])-10), RootFileID: FileID}
		if err == nil && h.Garble {
			h.Garble = false
			err = &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "garbled"}
		}
		return err
	})
	if e := (*csihostapi.Error)(nil); errors.As(err, &e) && e.Reason == "garbled" {
		err = &csihostapi.Error{Code: csihostapi.CodeInternal, Reason: "malformed-response"}
	}
	return r, err
}

// Unstage implements csidriver.Host.
func (h *Host) Unstage(ctx context.Context, q csihostapi.UnstageRequest) error {
	return h.call(csihostapi.OpUnstage, &q.Boot, func(Fault) error {
		if h.daemon != nil {
			return h.daemon.Unstage(context.WithoutCancel(ctx), q.StageRef, q.Authority)
		}
		store, _ := h.state()
		defer h.ended()
		return store.Unstage(context.WithoutCancel(ctx), q.StageRef, q.Authority, func(context.Context) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.revoke > 0 {
				h.revoke--
				return errors.New("revocation failed")
			}
			return nil
		})
	})
}

func (h *Host) ended() {
	if f := h.Ended; f != nil {
		h.Ended = nil
		f()
	}
}

// Publish implements csidriver.Host.
func (h *Host) Publish(ctx context.Context, q csirecord.PublishRequest) (g uint64, err error) {
	err = h.call(csihostapi.OpPublish, &q.Boot, func(Fault) (err error) {
		if h.daemon != nil {
			g, err = h.daemon.Publish(context.WithoutCancel(ctx), q)
			return err
		}
		store, _ := h.state()
		g, err = store.Publish(context.WithoutCancel(ctx), q)
		return err
	})
	return g, err
}

// Unpublish implements csidriver.Host.
func (h *Host) Unpublish(ctx context.Context, q csihostapi.UnpublishRequest) error {
	return h.call(csihostapi.OpUnpublish, &q.Boot, func(Fault) error {
		if h.daemon != nil {
			return h.daemon.Unpublish(context.WithoutCancel(ctx), q.PublishRequest, q.Publication)
		}
		store, _ := h.state()
		defer h.ended()
		return store.Unpublish(context.WithoutCancel(ctx), q.PublishRequest, q.Publication)
	})
}
