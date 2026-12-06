//go:build linux || freebsd

package controlledruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// TestMappedReleaseWouldBlockPollGetsSavedEvent (task dr4) is aq4's
// save-to-answer gap on the mapped protocol (bridge minor 4), with the real
// durable transport, its control worker, the controller and the runtime
// Producer. A VIEW_RELEASE of an active lease saves its recall (and the
// recall's EVENT) and its PENDING answer; the transport then protects the
// response base and the Producer asks the controller's ReceiptEvidence to
// vouch for it. Here another lane holds the controller's lock at exactly that
// moment (peer 1's VIEW_ACQUIRE, parked in its own protected write), so the
// real ReceiptEvidence TryLock refuses the release with WouldBlock and the
// worker puts the cell back into its retry ring. Every later attempt is
// refused by the receipt failpoint until the test opens it.
//
// While the release stays unanswered, a VIEW_WAIT of the same domain runs on
// the same control worker. It must get exactly the saved EVENT of that recall
// (recall ID from the controller's history, sequence 1, phase RECALL, and an
// EVENT receipt: ReceiptEvidence signs a poll's EVENT only if it equals the
// controller's saved event). A wrong EMPTY there would be a lost wakeup. A
// second poll, as after a dropped EVENT reply, gets the same bytes. The
// retried release then answers PENDING from its retained base without a
// second recall, and a poll after that answer still gets the same EVENT.
func TestMappedReleaseWouldBlockPollGetsSavedEvent(t *testing.T) {
	holder := newControllerLockHolder()
	r := newSourceRigDomainsBootstrapFailpoint(t, guestbridge.MappedProtocol(), 2, hashBytes([]byte("map")), true, holder.failpoint)
	t.Cleanup(holder.let) // runs before the rig's own cleanups close the controller
	domains := make([]guestbridge.Capability, len(r.peers))
	for i, peer := range r.peers {
		var root struct{ Capabilities []guestbridge.Capability }
		require(t, json.Unmarshal(peer.call("ROOT", map[string]any{}), &root))
		domains[i] = root.Capabilities[1]
	}
	lease := acquireDomainLease(t, r, r.facts.enrollment.TicketFamilies[0], 1, domains[0])
	gate := newReleaseReceiptGate(r.scope.Session)
	t.Cleanup(gate.openOnce)
	r.producer.receiptFailpoint = gate.failpoint
	control := guestbridge.Ticket{Anchor: r.facts.enrollment.TicketFamilies[0].Control.Anchor, Nonce: r.facts.enrollment.TicketFamilies[0].Control.Nonce, Number: 1, Credentials: r.credentials}
	r.cells++
	release, err := r.writeLeg(r.cells, 0, "VIEW_RELEASE", map[string]any{"request": control, "lease": lease}, nil, nil, nil)
	require(t, err)
	refuseReleaseReceipt(t, r, gate, holder, domains[1])

	wait := map[string]any{"domain": domains[0], "after_sequence": 0}
	recall := openRecallID(t, r)
	gap := gapPoll(t, r, wait, release, recall, "the first poll in the gap")
	again := gapPoll(t, r, wait, release, recall, "the poll after a dropped EVENT reply")
	if !bytes.Equal(again, gap) {
		t.Fatalf("the second poll in the gap got %s, want the first poll's EVENT %s", again, gap)
	}
	t.Logf("release receipt refused by the failpoint %d times while the polls ran", gate.retries())
	gate.openOnce()
	answered, _, _, _, err := release.finish()
	require(t, err)
	if !bytes.Contains(answered, []byte(`"status":"PENDING"`)) {
		t.Fatalf("retried VIEW_RELEASE answered %s, want PENDING", answered)
	}
	if id := openRecallID(t, r); id != recall {
		t.Fatalf("recall %s after the retried answer, want the saved recall %s", id, recall)
	}
	r.cells++
	after, receipt, _, _, err := r.mappedLeg(r.cells, 0, "VIEW_WAIT", wait, nil, nil, nil)
	require(t, err)
	require(t, savedEventError(after, receipt, recall, 1))
	if event := eventBytes(t, after); !bytes.Equal(event, gap) {
		t.Fatalf("poll after the release's answer got %s, want the gap's EVENT %s", event, gap)
	}
	requireSavedEventNegatives(t, after, receipt, recall)
}

// refuseReleaseReceipt waits until the release reached ReceiptEvidence with
// its recall saved, lets peer 1's VIEW_ACQUIRE take the controller's lock
// (it parks in its protected write) and requires the real ReceiptEvidence to
// refuse the release with WouldBlock. Then it lets the acquire finish.
func refuseReleaseReceipt(t *testing.T, r *sourceRig, gate *releaseReceiptGate, holder *controllerLockHolder, domain guestbridge.Capability) {
	t.Helper()
	await(t, gate.reached, "the release never reached ReceiptEvidence")
	peer := r.peers[1]
	family := r.facts.enrollment.TicketFamilies[1].Acquisition
	ticket := guestbridge.Ticket{Anchor: family.Anchor, Nonce: family.Nonce, Number: 1, Credentials: peer.credentials}
	holder.armed.Store(true)
	peer.cells++
	acquire, err := peer.writeLeg(peer.cells, 0, "VIEW_ACQUIRE", map[string]any{"request": ticket, "domain": domain, "access": guestbridge.ViewAccess{Kind: "DOMAIN"}, "mode": "READ", "target": nil}, nil, nil, nil)
	require(t, err)
	await(t, holder.held, "peer 1's VIEW_ACQUIRE never held the controller's lock")
	close(gate.proceed)
	select {
	case err = <-gate.refused:
	case <-time.After(answerBound):
		t.Fatal("the release's ReceiptEvidence never returned")
	}
	if !errors.Is(err, fsapi.WouldBlock) {
		t.Fatalf("ReceiptEvidence with the controller's lock held: %v, want WouldBlock", err)
	}
	holder.let()
	if _, _, _, _, err = acquire.finish(); err != nil {
		t.Fatalf("peer 1's VIEW_ACQUIRE: %v", err)
	}
}

// gapPoll sends one VIEW_WAIT while the release is still unanswered and
// requires the recall's saved EVENT. It returns the event's bytes.
func gapPoll(t *testing.T, r *sourceRig, wait map[string]any, release *writtenLeg, recall, when string) json.RawMessage {
	t.Helper()
	r.cells++
	payload, receipt, _, _, err := r.mappedLeg(r.cells, 0, "VIEW_WAIT", wait, nil, nil, nil)
	require(t, err)
	if err = savedEventError(payload, receipt, recall, 1); err != nil {
		t.Fatalf("%s: %v", when, err)
	}
	raw, err := r.mappingTransport.Read(t.Context(), r.native, r.native.Endpoint.ResultNode, release.native.Cell*guestbridge.CellStride, guestbridge.HeaderBytes)
	if len(raw) != 0 || !errors.Is(err, fsapi.WouldBlock) {
		t.Fatalf("%s: release read %d bytes, %v; want it still unanswered", when, len(raw), err)
	}
	return eventBytes(t, payload)
}

// savedEventError reports why a poll's payload and mapped receipt are not
// the saved EVENT of recall with sequence: a missing reply (a dropped
// EVENT), any other status (a wrong EMPTY), another recall, sequence or
// phase, or no EVENT receipt naming exactly that event.
func savedEventError(payload json.RawMessage, receipt *guestbridge.VerificationReceiptV2, recall string, sequence uint64) error {
	if len(payload) == 0 {
		return errors.New("no poll reply: the EVENT was dropped")
	}
	var reply struct {
		Status string
		Event  json.RawMessage
	}
	if err := json.Unmarshal(payload, &reply); err != nil {
		return err
	}
	if reply.Status != "EVENT" {
		return fmt.Errorf("poll %s, want the saved EVENT", payload)
	}
	type identity struct {
		Sequence      uint64
		Recall, Phase string
	}
	var event identity
	if err := json.Unmarshal(reply.Event, &event); err != nil {
		return err
	}
	want := identity{Sequence: sequence, Recall: recall, Phase: "RECALL"}
	if event != want {
		return fmt.Errorf("poll EVENT %+v, want the saved %+v", event, want)
	}
	if receipt == nil || receipt.Kind != "EVENT" {
		return fmt.Errorf("poll EVENT %s has no EVENT receipt", payload)
	}
	var evidence identity
	if err := json.Unmarshal(receipt.Evidence, &evidence); err != nil {
		return err
	}
	if evidence != want {
		return fmt.Errorf("EVENT receipt vouches for %+v, want %+v", evidence, want)
	}
	return nil
}

// requireSavedEventNegatives shows that savedEventError refuses a wrong
// EMPTY, a wrong sequence and a dropped EVENT, built from a real poll.
func requireSavedEventNegatives(t *testing.T, payload json.RawMessage, receipt *guestbridge.VerificationReceiptV2, recall string) {
	t.Helper()
	var reply map[string]json.RawMessage
	require(t, json.Unmarshal(payload, &reply))
	var event map[string]json.RawMessage
	require(t, json.Unmarshal(reply["event"], &event))
	event["sequence"] = json.RawMessage("2")
	reply["event"], _ = canonicalJSON(event)
	wrongSequence, err := canonicalJSON(reply)
	require(t, err)
	for name, c := range map[string]struct {
		payload json.RawMessage
		receipt *guestbridge.VerificationReceiptV2
	}{
		"wrong EMPTY":    {json.RawMessage(`{"event":null,"status":"EMPTY"}`), nil},
		"wrong sequence": {wrongSequence, receipt},
		"dropped EVENT":  {nil, nil},
		"no receipt":     {payload, nil},
	} {
		if savedEventError(c.payload, c.receipt, recall, 1) == nil {
			t.Errorf("%s accepted as the saved EVENT", name)
		}
	}
	if err := savedEventError(payload, receipt, "another-recall", 1); err == nil {
		t.Error("another recall's EVENT accepted as the saved EVENT")
	}
}

// eventBytes returns the event of an EVENT poll payload.
func eventBytes(t *testing.T, payload json.RawMessage) json.RawMessage {
	t.Helper()
	var reply struct{ Event json.RawMessage }
	require(t, json.Unmarshal(payload, &reply))
	return reply.Event
}

// openRecallID requires exactly one recall in the controller's history, the
// release's, still open in its RECALL phase, and returns its ID.
func openRecallID(t *testing.T, r *sourceRig) string {
	t.Helper()
	history, err := r.controller.History(t.Context())
	require(t, err)
	if history.Total != 1 || len(history.Recalls) != 1 {
		t.Fatalf("recall history %+v, want exactly the release's recall", history)
	}
	record := history.Recalls[0]
	if record.Opcode != "VIEW_RELEASE" || record.Outcome != "OPEN" || len(record.Phases) != 1 || record.Phases[0].Phase != "RECALL" {
		t.Fatalf("recall %+v, want the release's recall open in RECALL", record)
	}
	return record.ID
}

func await(t *testing.T, signal <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(answerBound):
		t.Fatal(failure)
	}
}

// controllerLockHolder parks the first protected controller write after it
// is armed, inside the controller's lock, until let.
type controllerLockHolder struct {
	armed   atomic.Bool
	held    chan struct{}
	release chan struct{}
	once    sync.Once
}

func newControllerLockHolder() *controllerLockHolder {
	return &controllerLockHolder{held: make(chan struct{}), release: make(chan struct{})}
}

func (h *controllerLockHolder) failpoint(owner int, stage string) error {
	if owner != -1 || stage != "state-protected" || !h.armed.CompareAndSwap(true, false) {
		return nil
	}
	close(h.held)
	select {
	case <-h.release:
	case <-time.After(answerBound):
	}
	return nil
}

func (h *controllerLockHolder) let() { h.once.Do(func() { close(h.release) }) }

// releaseReceiptGate is the Producer's receiptFailpoint for session's
// VIEW_RELEASE. Its first attempt waits for proceed before the real
// ReceiptEvidence runs and reports that call's result on refused; every
// later attempt is refused with WouldBlock until open.
type releaseReceiptGate struct {
	session                string
	reached, proceed, open chan struct{}
	refused                chan error
	mu                     sync.Mutex
	started, reported      bool
	refusals               int
	opened                 sync.Once
}

func newReleaseReceiptGate(session string) *releaseReceiptGate {
	return &releaseReceiptGate{session: session, reached: make(chan struct{}), proceed: make(chan struct{}), open: make(chan struct{}), refused: make(chan error, 1)}
}

func (g *releaseReceiptGate) failpoint(c guestbridge.Command, stage string, result error) error {
	if c.Op != "VIEW_RELEASE" || c.Context.Session != g.session {
		return nil
	}
	g.mu.Lock()
	first := !g.started
	g.started = true
	report := stage == "receipt-evidence-done" && !g.reported
	g.reported = g.reported || report
	g.mu.Unlock()
	switch {
	case report:
		g.refused <- result
	case stage != "receipt-evidence":
	case first:
		close(g.reached)
		select {
		case <-g.proceed:
		case <-time.After(answerBound):
		}
	default:
		select {
		case <-g.open:
		default:
			g.mu.Lock()
			g.refusals++
			g.mu.Unlock()
			return fsapi.WouldBlock
		}
	}
	return nil
}

func (g *releaseReceiptGate) openOnce() { g.opened.Do(func() { close(g.open) }) }

func (g *releaseReceiptGate) retries() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.refusals
}
