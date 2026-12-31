package loss

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/fullrestart"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The R08 world (Takeover.md, "R08: owner disk plus partner RAM lost before
// persistence"): N0 = A, N1 = B, N2 = C (async replica), one closure, one
// volume. K1 and K2 are owner-origin writes committed through C's durable
// delivery; K3 is owner-origin, durable on A only (B held it in RAM) and
// its client got a reply. Then A's disk is destroyed and the sim host
// reboots: every old launch ends and the sim host boot ID changes. Each
// node's pool is a real directory, so preservation is checked on bytes.
const (
	n0 = iota
	n1
	n2
	nodeCount
)

var (
	clusterID  = record.UUID{0: 0xC1, 15: 1}
	closureID  = record.UUID{0: 0xCC, 15: 1}
	registryID = record.UUID{0: 0xE0, 15: 1}
	volumeID   = record.UUID{0: 0x0F, 15: 1}
	oldGen     = record.UUID{0: 0x06, 15: 1}
	configID   = record.UUID{0: 0x0C, 15: 1}
	journalA   = record.UUID{0: 0x0A, 15: 1}
	oldBoot    = record.UUID{0: 0xB0, 15: 1}
	newBoot    = record.UUID{0: 0xB0, 15: 2}
	at         = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	daemonUID  = uint32(1000)
	operator   = admin.Peer{UID: 1000, GID: 1000}
	reader     = admin.Peer{UID: 1000, GID: 2000} // same UID, Read level only
)

func nodeID(n int) record.UUID { return record.UUID{0: 0xA0, 15: byte(n + 1)} }
func oldLaunch(n int) record.Launch {
	return record.Launch{Node: nodeID(n), Incarnation: record.UUID{0: 0x01, 15: byte(n + 1)}}
}
func newLaunch(n int) record.Launch {
	return record.Launch{Node: nodeID(n), Incarnation: record.UUID{0: 0x02, 15: byte(n + 1)}}
}

// streamA is A's old owner-origin stream; its frames are refs below.
var streamA = record.OriginStream{Cluster: clusterID, Volume: volumeID, Generation: oldGen, Configuration: configID, Epoch: 1, Origin: nodeID(n0), Journal: journalA}

func refA(seq uint64, kind uint16) record.NormalRef {
	return record.NormalRef{Stream: streamA, Sequence: seq, Creator: oldLaunch(n0), Kind: kind, SHA256: sha256.Sum256(fmt.Appendf(nil, "A/%d/%d", seq, kind))}
}

// K1 = grant 1, selection 2; K2 = grant 3, selection 4 (the cut); K3 =
// grant 5, durable on A only.
var (
	k2Selection = refA(4, record.NormalSelectionKind)
	k3Grant     = refA(5, record.NormalGrantKind)
	k3Request   = record.RequestID{Number: 3}
)

func oldAuthority() record.NormalAuthority {
	return record.NormalAuthority{Cluster: clusterID, Registry: registryID, RegistryRevision: 3, RecoveryGeneration: oldGen, Closure: closureID,
		ManifestVersion: 1, Admitted: []record.UUID{nodeID(n0), nodeID(n1), nodeID(n2)},
		Volumes:   []record.NormalVolume{{Volume: volumeID, Generation: oldGen, Configuration: configID, Epoch: 1, Replicas: []record.UUID{nodeID(n0), nodeID(n1), nodeID(n2)}}},
		Sequencer: oldLaunch(n0), OwnerPartner: oldLaunch(n1), FenceLineage: []record.Hash{{1}}}
}

func oldHash() record.Hash {
	h, err := record.NormalAuthorityHash(oldAuthority())
	if err != nil {
		panic(err)
	}
	return h
}

// r08 is one seeded world after the crash, with every effect in memory
// except the pools, which are directories.
type r08 struct {
	t         *testing.T
	root      string
	survey    *fullrestart.Coordinator
	guard     fullrestart.Guard
	report    []byte
	registry  *MemRegistry
	emergency *MemEmergency
	store     *MemStore
	promises  map[record.UUID]*fakePromises
	installed []Install
	retired   int // calls of Retire, before the install
	fences    fenceLog
	audit     [][]byte
	original  map[string][]byte // pool-relative path -> bytes before the loss
	cmd       *Command
}

var k1k2 = []byte("K1:data-one\nK2:data-two\n")

func newR08(t *testing.T) *r08 {
	t.Helper()
	w := &r08{t: t, root: t.TempDir(), registry: NewMemRegistry(registryID, "r08", 9), emergency: &MemEmergency{}, store: &MemStore{},
		promises: map[record.UUID]*fakePromises{}, original: map[string][]byte{}}
	w.registry.SetRevision(closureID, 4)
	// Before the crash: A holds K1..K3, B and C hold K1, K2 durably.
	w.write(n0, "streams/a/frames", []byte("K1\nK2\nK3\n"))
	for _, n := range []int{n1, n2} {
		w.write(n, "streams/a/frames", []byte("K1\nK2\n"))
		w.write(n, "streams/a/control/root", fmt.Appendf(nil, "control root of %d", n))
	}
	// The crash: A's disk is destroyed; the sim host reboots.
	if err := os.RemoveAll(w.pool(n0)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(w.pool(n0), 0o700); err != nil {
		t.Fatal(err)
	}
	w.guard = fullrestart.Guard{Continuous: true, OnlyPath: true, CurrentBoot: newBoot}
	for n := range nodeCount {
		w.guard.Launches = append(w.guard.Launches, fullrestart.GuardLaunch{Launch: oldLaunch(n), HostBoot: oldBoot})
	}
	w.restart()
	for n := range nodeCount {
		w.promises[nodeID(n)] = &fakePromises{}
	}
	w.cmd = &Command{NodeID: nodeID(n1).String(), DaemonUID: daemonUID, Now: func() time.Time { return at },
		Authorize: func(p admin.Peer, l admin.Level) bool { return p.GID == operator.GID || l == admin.Read },
		Audit:     func(_ context.Context, line []byte) error { w.audit = append(w.audit, line); return nil },
		Nonce:     func() [32]byte { return sha256.Sum256([]byte("nonce")) },
		Report:    func(context.Context) ([]byte, error) { return w.report, nil },
		Store:     w.store, Effects: w.effects()}
	return w
}

func (w *r08) pool(n int) string { return filepath.Join(w.root, fmt.Sprintf("N%d", n)) }

func (w *r08) write(n int, rel string, b []byte) {
	p := filepath.Join(w.pool(n), rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		w.t.Fatal(err)
	}
	w.original[fmt.Sprintf("N%d/%s", n, rel)] = b
}

// restart cold-boots all three nodes (A with an empty disk) into the RC16
// survey and lets its bound elapse.
func (w *r08) restart() {
	launches := []record.Launch{oldLaunch(n0), oldLaunch(n1), oldLaunch(n2)}
	c, err := fullrestart.New(fullrestart.Config{Observer: newLaunch(n1), Predecessors: []fullrestart.Predecessor{{Authority: oldAuthority(), Launches: launches}},
		Enrolled: []record.UUID{nodeID(n0), nodeID(n1), nodeID(n2)}})
	if err != nil {
		w.t.Fatal(err)
	}
	c.SetGuard(w.guard)
	for n := range nodeCount {
		if err := c.Boot(newLaunch(n)); err != nil {
			w.t.Fatal(err)
		}
		if err := c.Contribute(newLaunch(n), w.contribution(n)); err != nil {
			w.t.Fatal(err)
		}
	}
	c.Expire()
	w.survey = c
	w.evaluate()
}

// contribution: the new A's disk is empty; B and C seal their own (empty)
// origin lifetimes and hold A's stream through K2.
func (w *r08) contribution(n int) fullrestart.Contribution {
	var c fullrestart.Contribution
	if n == n0 {
		return c
	}
	c.Reports = append(c.Reports, selectionReport(oldLaunch(n)))
	c.Sources = append(c.Sources, record.SourceCoverage{Stream: streamA, Holder: oldLaunch(n), Through: 4, Last: k2Selection})
	return c
}

func selectionReport(l record.Launch) selection.Report {
	return selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: l, Reporter: l, State: 2}}
}

func (w *r08) evaluate() fullrestart.Status {
	s := w.survey.Evaluate(at)
	w.report = s.Report
	return s
}

func (w *r08) cut() record.NormalCut {
	return record.NormalCut{Volume: volumeID, Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: oldHash(), Sequencer: oldLaunch(n0), Serial: 2}, Certificate: k2Selection}}
}

func (w *r08) suffix() record.LossSuffix { return record.LossSuffix{Stream: streamA, After: 4} }

// offer hands RC17's ACCEPT_LOSS offer (cut K2, A's stream after K2, no
// known excluded slot: nobody holds K3's grant) to the survey.
func (w *r08) offer() {
	w.survey.OfferLoss(Offer([]record.NormalCut{w.cut()}, []record.LossSuffix{w.suffix()}, 0))
	w.evaluate()
}

func (w *r08) preserveList() []Preserve {
	last := k2Selection
	var out []Preserve
	for _, n := range []int{n1, n2} {
		out = append(out, Preserve{Holder: oldLaunch(n), Stream: streamA, Through: 4, Last: &last})
	}
	return out
}

// plan previews the plan against the current report.
func (w *r08) plan(transition byte, observedMax uint64) []byte {
	w.t.Helper()
	rev, _ := w.registry.Revisions(context.Background(), closureID)
	em, _ := w.emergency.Observe(context.Background(), closureID)
	p, err := Preview(PreviewInput{Evidence: w.report, Transition: record.UUID{0: 0x7A, 15: transition}, RegistryRevision: rev.Registry,
		PolicyRevision: rev.Policy, EmergencyRevision: em.Revision, Cuts: []record.NormalCut{w.cut()}, Preserve: w.preserveList(),
		A: newLaunch(n0), B: newLaunch(n1), ObservedMaxSerial: observedMax})
	if err != nil {
		w.t.Fatal(err)
	}
	b, _, err := EncodePlan(p)
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

func (w *r08) request(op string, plan, approval []byte, confirm string) admin.LossRequest {
	r := admin.LossRequest{Version: 1, Operation: op, Closure: closureID.String(), Plan: plan, Approval: approval, Confirm: confirm}
	if plan != nil {
		if p, err := DecodePlan(plan); err == nil {
			r.Transition = p.Transition.String()
		}
	}
	return r
}

func confirmFor(plan []byte) string {
	d := admin.LossDigest(plan)
	return admin.LossConfirmText(closureID.String(), fmt.Sprintf("%x", d[:]))
}

func (w *r08) approve(plan []byte) []byte {
	w.t.Helper()
	rep := w.cmd.Handle(context.Background(), operator, w.request(admin.OpLossApprove, plan, nil, confirmFor(plan)))
	if rep.Error != "" || rep.Approval == nil {
		w.t.Fatalf("approve: %s", rep.Error)
	}
	return rep.Approval
}

// events decodes the audit lines' outcome and step.
func (w *r08) events() []string {
	var out []string
	for _, line := range w.audit {
		var e struct {
			Operation, Outcome string
			Step               *string
		}
		if err := json.Unmarshal(line, &e); err != nil {
			w.t.Fatal(err)
		}
		s := e.Operation + ":" + e.Outcome
		if e.Step != nil {
			s += ":" + *e.Step
		}
		out = append(out, s)
	}
	return out
}

// untouched asserts that nothing durable happened: no reservation, hold,
// preservation, promise, fence, record or install.
func (w *r08) untouched() {
	w.t.Helper()
	if w.registry.Generations != 0 || w.registry.Serials != 0 {
		w.t.Fatal("a generation or serial was allocated")
	}
	if _, ok := w.registry.Hold(closureID); ok {
		w.t.Fatal("loss_hold present")
	}
	w.noEffectsAfterL2()
}

func (w *r08) noEffectsAfterL2() {
	w.t.Helper()
	for n := range nodeCount {
		if _, err := os.Stat(filepath.Join(w.pool(n), PreservedDir)); err == nil {
			w.t.Fatalf("N%d preserved something", n)
		}
		if _, err := os.Stat(filepath.Join(w.pool(n), "new-stream")); err == nil {
			w.t.Fatalf("N%d holds a loss record", n)
		}
		if len(w.promises[nodeID(n)].seen) > 0 {
			w.t.Fatalf("N%d persisted a promise", n)
		}
	}
	if len(w.fences.records) > 0 || len(w.installed) > 0 {
		w.t.Fatal("fence or install happened")
	}
}

func (w *r08) effects() Effects {
	return Effects{Registry: w.registry, Emergency: w.emergency, Fences: &w.fences,
		Preserver: DirPreserver{Root: func(l record.Launch) string { return w.pool(int(l.Node[15]) - 1) }, Rel: func(Preserve) string { return "streams/a" }},
		Excluder:  excluder{w}, Promises: w.promiseStores(), Materialize: materializer{w}, Recorder: recorder{w}, Installer: installer{w}, Retirer: retirer{w}, Lineage: lineage{},
		Evidence: func(context.Context) ([32]byte, error) { return admin.RecoveryEvidenceDigest(w.report), nil }}
}

func (w *r08) promiseStores() map[record.UUID]fence.PromiseStore {
	out := map[record.UUID]fence.PromiseStore{}
	for n := range nodeCount {
		if w.promises[nodeID(n)] == nil {
			w.promises[nodeID(n)] = &fakePromises{}
		}
		out[nodeID(n)] = w.promises[nodeID(n)]
	}
	return out
}

// Sim effects.

type excluder struct{ w *r08 }

func (e excluder) Exclude(_ context.Context, l record.Launch) evidence.Exclusion {
	g := e.w.guard
	return fullrestart.Exclude(l, true, &g, nil)
}

type fakePromises struct {
	mu   sync.Mutex
	seen [][]byte
}

func (f *fakePromises) Closed(record.NormalAuthority) error { return nil }

func (f *fakePromises) Promise(_ context.Context, _ record.NormalAuthority, p record.TransitionPromise, _ promise.GrantReader) (promise.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, err := record.EncodeTransitionPromise(p)
	if err != nil {
		return promise.Result{}, err
	}
	for _, s := range f.seen {
		if bytes.Equal(s, b) {
			return promise.Result{Outcome: promise.Duplicate}, nil
		}
	}
	f.seen = append(f.seen, b)
	return promise.Result{Outcome: promise.Accepted}, nil
}

type fenceLog struct{ records []fence.Completion }

func (l *fenceLog) AppendCompletion(_ context.Context, c fence.Completion) error {
	l.records = append(l.records, c)
	return nil
}

// materializer writes the baseline plus the cut (K1, K2) into fresh private
// roots on A and B.
type materializer struct{ w *r08 }

func (m materializer) Materialize(_ context.Context, p Plan, r Reservation) ([2]record.Hash, error) {
	var out [2]record.Hash
	for i, l := range []record.Launch{p.A, p.B} {
		dir := filepath.Join(m.w.pool(int(l.Node[15])-1), "private-"+r.Generation.String())
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return out, err
		}
		if err := os.WriteFile(filepath.Join(dir, "view"), k1k2, 0o600); err != nil {
			return out, err
		}
		b, err := os.ReadFile(filepath.Join(dir, "view"))
		if err != nil {
			return out, err
		}
		out[i] = sha256.Sum256(b)
	}
	return out, nil
}

type recorder struct{ w *r08 }

func (r recorder) dir(l record.Launch) string {
	return filepath.Join(r.w.pool(int(l.Node[15])-1), "new-stream")
}

func (r recorder) Write(_ context.Context, l record.Launch, open, loss []byte) error {
	if err := os.MkdirAll(r.dir(l), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(r.dir(l), "1"), open, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.dir(l), "2"), loss, 0o600)
}

func (r recorder) Read(_ context.Context, l record.Launch) ([]byte, []byte, error) {
	open, err := os.ReadFile(filepath.Join(r.dir(l), "1"))
	if err != nil {
		return nil, nil, err
	}
	loss, err := os.ReadFile(filepath.Join(r.dir(l), "2"))
	return open, loss, err
}

type installer struct{ w *r08 }

type retirer struct{ w *r08 }

func (r retirer) Retire(_ context.Context, frame []byte) error {
	if len(r.w.installed) > 0 {
		return errors.New("retired behind the install")
	}
	if x, err := record.DecodeNormal(frame); err != nil || x.Payload.(record.NormalLossRecovery).Closure != closureID {
		return fmt.Errorf("retired with another record: %w", err)
	}
	r.w.retired++
	return nil
}

func (i installer) Install(_ context.Context, in Install) error {
	i.w.installed = append(i.w.installed, in)
	return nil
}

// lineage: the successor keeps the closure, the placement and the
// configuration, under the new generation, epoch 2, new A and B.
type lineage struct{}

func (lineage) Predecessors() []record.NormalAuthority {
	return []record.NormalAuthority{oldAuthority()}
}

func (lineage) Successor(r Reservation) record.NormalAuthority {
	a := oldAuthority()
	a.RegistryRevision, a.RecoveryGeneration, a.ManifestVersion = r.Revision, r.Generation, 2
	a.Volumes = []record.NormalVolume{{Volume: volumeID, Generation: r.Generation, Configuration: configID, Epoch: 2, Replicas: a.Volumes[0].Replicas}}
	a.Sequencer, a.OwnerPartner = newLaunch(n0), newLaunch(n1)
	return a
}

func (lineage) Stream(r Reservation) record.OriginStream {
	return record.OriginStream{Cluster: clusterID, Volume: volumeID, Generation: r.Generation, Configuration: configID, Epoch: 2, Origin: nodeID(n0), Journal: record.UUID{0: 0x0A, 15: 2}}
}

func (lineage) Promise(pred record.NormalAuthority, transition record.UUID, r Reservation) record.TransitionPromise {
	h, _ := record.NormalAuthorityHash(pred)
	return record.TransitionPromise{Transition: transition, PredecessorAuthority: h, RegistryRevision: r.Revision, Epoch: 2, Term: r.Revision,
		Exclusions: []record.NormalRef{refA(1, record.NormalCloseKind)}}
}
