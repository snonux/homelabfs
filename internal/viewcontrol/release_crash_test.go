package viewcontrol

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// Host crash in the recall save-to-answer gap (task fr4, follow-up to aq4).
// A VIEW_RELEASE that starts a recall saves the recall, with its EVENT,
// before its PENDING answer is published. These tests crash the host in that
// gap and reopen the controller from its ledger file, as a restarted host
// does: New on the same directory, Initialize false, with the recovery
// facts granted for exactly the bytes on disk. Nothing in memory survives.
//
// The pending EVENT must never be answered EMPTY after the restart: a poll
// (and every VIEW_WAIT leg, which the bridge sends as VIEW_POLL) must return
// the saved EVENT byte for byte, with its recall ID and sequence, as often as
// it is asked; the replayed release must not start a second recall or move
// the sequence. The rig's bridges and transports are bound to the crashed
// controller and cannot follow the reopened one (there is no crash restore
// of the endpoint, only the barriered Suspend path), so after the restart
// the tests call the reopened controller the way the bridge does
// (ExchangeView, Exchange, CheckResponse), and require the old bridge to
// refuse with an error rather than answer EMPTY.

// errCrash is the injected crash: the failpoint returns it after the
// protected write, so the write is durable but the process never learns that
// (an uncertain save). save() poisons the controller, so it serves nothing
// more, like a dead process.
var errCrash = errors.New("injected host crash")

// crashPoint makes the Nth "state-protected" failpoint after arm crash.
type crashPoint struct{ left atomic.Int32 }

func (p *crashPoint) arm(n int32) { p.left.Store(n) }

func (p *crashPoint) failpoint(name string) error {
	if name != "state-protected" || p.left.Load() <= 0 {
		return nil
	}
	if p.left.Add(-1) == 0 {
		return errCrash
	}
	return nil
}

// newCrashRig is newRig with p as the controller's failpoint; it stays
// installed (disarmed) in the reopened controller's config.
func newCrashRig(t *testing.T, p *crashPoint) *rig {
	return newRig(t, func(c *Config) { c.Failpoint = p.failpoint })
}

// diskLedger reads the protected ledger bytes from the controller's file. A
// poisoned controller's memory is not the protected ledger; the file is.
func (r *rig) diskLedger() json.RawMessage {
	r.t.Helper()
	var raw json.RawMessage
	must(r.t, r.controller.db.View(func(tx *bolt.Tx) error {
		raw = bytes.Clone(tx.Bucket([]byte(version)).Get([]byte("state")))
		return nil
	}))
	return raw
}

// crashReopen abandons the controller and reopens its ledger file, granting
// recovery for exactly the ledger bytes recovered. A non-nil rollback
// replaces the file first: a protected write that never reached the disk.
func (r *rig) crashReopen(recovered json.RawMessage, rollback []byte) {
	r.t.Helper()
	path := r.controller.db.Path()
	// Close only releases the bbolt lock: it writes nothing, so it is the
	// same as the process dying here.
	must(r.t, r.controller.Close())
	if rollback != nil {
		must(r.t, os.WriteFile(path, rollback, 0600))
	}
	r.facts.mu.Lock()
	r.facts.recovery = hash(recovered)
	r.facts.mu.Unlock()
	var err error
	r.controller, err = New(r.t.Context(), r.cc)
	must(r.t, err)
}

// pollReply is one decoded VIEW_POLL reply.
type pollReply struct {
	Status string
	Event  json.RawMessage
}

// directPollAfter sends domain i's VIEW_POLL with after_sequence straight to
// the current controller, as the bridge forwards a poll or a VIEW_WAIT leg.
func (r *rig) directPollAfter(i int, after uint64) pollReply {
	r.t.Helper()
	raw, err := r.tryExchange(i, "VIEW_POLL", map[string]any{"domain": r.domains[i], "after_sequence": after})
	must(r.t, err)
	var reply pollReply
	must(r.t, json.Unmarshal(raw, &reply))
	return reply
}

// requireSameEvent requires a poll reply to be exactly the saved EVENT.
func requireSameEvent(t *testing.T, when string, got pollReply, saved json.RawMessage) {
	t.Helper()
	if got.Status != "EVENT" || !bytes.Equal(got.Event, saved) {
		t.Fatalf("%s: %s %s, want the saved EVENT %s", when, got.Status, got.Event, saved)
	}
}

// eventIdentity is what identifies a recall event to the guest.
type eventIdentity struct {
	Sequence uint64
	Recall   string
	Phase    string
}

func identityOf(t *testing.T, event json.RawMessage) eventIdentity {
	t.Helper()
	var id eventIdentity
	must(t, json.Unmarshal(event, &id))
	return id
}

// savedRelease is what the crashed host left on disk for domain 0's release.
type savedRelease struct {
	ledger   ledger
	event    json.RawMessage
	ticket   ticketState
	sequence uint64
}

// releaseOnDisk decodes raw and requires it to hold domain 0's recall EVENT
// and the release ticket key.
func (r *rig) releaseOnDisk(raw json.RawMessage, key string) savedRelease {
	r.t.Helper()
	var s savedRelease
	must(r.t, json.Unmarshal(raw, &s.ledger))
	if s.ledger.Recall == nil || len(s.ledger.Recall.Events[r.scopes[0].Session]) == 0 {
		r.t.Fatal("the crash left no recall EVENT on disk: not the save-to-answer gap")
	}
	s.event = s.ledger.Recall.Events[r.scopes[0].Session]
	s.ticket = s.ledger.Tickets[key]
	s.sequence = s.ledger.Domains[r.scopes[0].Session].Sequence
	return s
}

// requireRecoveredEvent checks every way the guest can ask for the pending
// EVENT after the restart: a fresh poll, WAIT legs keyed by the last
// sequence the guest saw (0, or the one before this EVENT), and duplicates.
// Only a guest that already holds this sequence gets EMPTY.
func (r *rig) requireRecoveredEvent(saved savedRelease) {
	r.t.Helper()
	id := identityOf(r.t, saved.event)
	if id.Sequence != saved.sequence || id.Phase != "RECALL" || id.Recall != saved.ledger.Recall.ID {
		r.t.Fatalf("saved event %+v does not match the domain sequence %d and recall %s", id, saved.sequence, saved.ledger.Recall.ID)
	}
	requireSameEvent(r.t, "first poll after the restart", r.directPollAfter(0, 0), saved.event)
	requireSameEvent(r.t, "duplicate poll after the restart", r.directPollAfter(0, 0), saved.event)
	// A VIEW_WAIT leg is a VIEW_POLL keyed by the last sequence the guest
	// holds; the bridge reposts it only after EMPTY. Its first leg must
	// carry the EVENT: an EMPTY leg would be exactly the wrong EMPTY.
	requireSameEvent(r.t, "WAIT leg after the restart", r.directPollAfter(0, id.Sequence-1), saved.event)
	// The boundary: a guest that says it has this sequence is not sent it
	// again; that is the only EMPTY allowed while the recall is pending.
	if got := r.directPollAfter(0, id.Sequence); got.Status != "EMPTY" {
		r.t.Fatalf("poll after the event's own sequence %s %s, want EMPTY", got.Status, got.Event)
	}
}

// requireReplayedRelease replays the exact release bytes on the reopened
// controller: PENDING (the saved initial reply if one was saved), vouched
// for by CheckResponse so the transport can publish it, and without a new
// recall, sequence or event.
func (r *rig) requireReplayedRelease(payload json.RawMessage, saved savedRelease) json.RawMessage {
	r.t.Helper()
	reply, err := r.controller.ExchangeView(r.t.Context(), r.scopes[0], "VIEW_RELEASE", payload)
	must(r.t, err)
	if status(reply) != "PENDING" {
		r.t.Fatalf("replayed release %s, want PENDING", reply)
	}
	if !absent(saved.ticket.Initial) && !bytes.Equal(reply, saved.ticket.Initial) {
		r.t.Fatalf("replayed release %s, want the saved answer %s", reply, saved.ticket.Initial)
	}
	must(r.t, r.controller.CheckResponse(r.t.Context(), r.scopes[0], "VIEW_RELEASE", payload, reply))
	again, err := r.controller.ExchangeView(r.t.Context(), r.scopes[0], "VIEW_RELEASE", payload)
	must(r.t, err)
	if !bytes.Equal(again, reply) {
		r.t.Fatalf("second replay %s differs from %s", again, reply)
	}
	r.controller.mu.Lock()
	recall := r.controller.state.Recall
	sequence := r.controller.state.Domains[r.scopes[0].Session].Sequence
	var event json.RawMessage
	if recall != nil {
		event = recall.Events[r.scopes[0].Session]
	}
	r.controller.mu.Unlock()
	if recall == nil || recall.ID != saved.ledger.Recall.ID || sequence != saved.sequence || !bytes.Equal(event, saved.event) {
		r.t.Fatalf("replayed release changed the recall: %v sequence %d event %s", recall, sequence, event)
	}
	return reply
}

// requireOldBridgeRefuses: the crashed host's bridge answers a poll with an
// error, never EMPTY.
func (r *rig) requireOldBridgeRefuses() {
	r.t.Helper()
	if raw, err := r.execute(0, "VIEW_POLL", map[string]any{"domain": r.domains[0], "after_sequence": 0}); err == nil {
		r.t.Fatalf("the crashed host's bridge answered a poll %s", raw)
	}
}

// requireStoppedAccepted ACKs the recovered EVENT's STOPPED on the reopened
// controller: the EVENT the guest got is the live recall's, so it advances.
func (r *rig) requireStoppedAccepted() {
	r.t.Helper()
	r.directACK(0, r.ackPayload(0, "STOPPED", r.emptyManifest()))
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	if r.controller.state.Recall == nil || r.controller.state.Recall.Phase == "RECALL" {
		r.t.Fatal("the recovered EVENT's STOPPED did not advance the recall")
	}
}

// releasePayload acquires a DOMAIN READ lease of domain 0 and returns its
// release payload and ticket key.
func (r *rig) releasePayload() (json.RawMessage, string) {
	r.t.Helper()
	_, granted := r.acquire(0, guestbridge.ViewAccess{Kind: "DOMAIN"}, "READ")
	if granted.Status != "GRANTED" {
		r.t.Fatalf("acquire %+v", granted)
	}
	ticket := r.controlTicket(0)
	key, _ := ticketKeys(r.scopes[0], ticket)
	return mustRaw(r.t, map[string]any{"request": ticket, "lease": granted.Lease}), key
}

// TestReleaseCrashAfterRecallSaveRecoversEvent crashes the release at both
// protected writes after its recall exists. "recall-saved" is beginRecall's
// write: the recall and EVENT are durable, the ticket has no answer yet.
// "answer-saved" is admitNew's write: PENDING is durable but unpublished.
// Both are uncertain saves: durable, but reported as failed. Before the
// restart the poisoned controller answers no poll (error, not EMPTY). After
// it, every poll and WAIT leg gets the same EVENT, the replayed release
// answers PENDING without a new recall, and the EVENT's STOPPED is accepted.
func TestReleaseCrashAfterRecallSaveRecoversEvent(t *testing.T) {
	for name, write := range map[string]int32{"recall-saved": 1, "answer-saved": 2} {
		t.Run(name, func(t *testing.T) {
			var crash crashPoint
			r := newCrashRig(t, &crash)
			payload, key := r.releasePayload()
			crash.arm(write)
			if raw, err := r.execute(0, "VIEW_RELEASE", payload); err == nil {
				t.Fatalf("crashed release answered %s", raw)
			}
			if !r.controller.poisoned.Load() {
				t.Fatal("the crash did not stop the controller")
			}
			if raw, err := r.tryExchange(0, "VIEW_POLL", map[string]any{"domain": r.domains[0], "after_sequence": 0}); err == nil {
				t.Fatalf("the crashed controller answered a poll %s", raw)
			}
			disk := r.diskLedger()
			saved := r.releaseOnDisk(disk, key)
			if answered := !absent(saved.ticket.Initial); answered != (write == 2) {
				t.Fatalf("crash point %s: saved answer %s", name, saved.ticket.Initial)
			}
			r.crashReopen(disk, nil)
			r.requireOldBridgeRefuses()
			r.requireRecoveredEvent(saved)
			r.requireReplayedRelease(payload, saved)
			requireSameEvent(t, "poll after the replayed release", r.directPollAfter(0, 0), saved.event)
			r.requireStoppedAccepted()
		})
	}
}

// TestReleaseLostSaveRecoversWithoutStaleEvent: the uncertain save that did
// not reach the disk (the file rolls back to its state before the release).
// The guest never saw that EVENT: the release had no answer and the
// poisoned controller answered no poll. After the restart there is no
// recall, so EMPTY is the truth, and the replayed release starts the recall
// afresh: PENDING, and its EVENT is then delivered like any other.
func TestReleaseLostSaveRecoversWithoutStaleEvent(t *testing.T) {
	var crash crashPoint
	r := newCrashRig(t, &crash)
	payload, key := r.releasePayload()
	before := r.ledgerBytes()
	file, err := os.ReadFile(r.controller.db.Path())
	must(t, err)
	crash.arm(1)
	if raw, err := r.execute(0, "VIEW_RELEASE", payload); err == nil {
		t.Fatalf("crashed release answered %s", raw)
	}
	if raw, err := r.tryExchange(0, "VIEW_POLL", map[string]any{"domain": r.domains[0], "after_sequence": 0}); err == nil {
		t.Fatalf("the crashed controller answered a poll %s", raw)
	}
	r.crashReopen(before, file)
	r.requireOldBridgeRefuses()
	if got := r.directPollAfter(0, 0); got.Status != "EMPTY" {
		t.Fatalf("poll without a durable recall %s %s, want EMPTY", got.Status, got.Event)
	}
	reply, err := r.controller.ExchangeView(t.Context(), r.scopes[0], "VIEW_RELEASE", payload)
	must(t, err)
	if status(reply) != "PENDING" {
		t.Fatalf("replayed release %s, want PENDING", reply)
	}
	saved := r.releaseOnDisk(r.diskLedger(), key)
	r.requireRecoveredEvent(saved)
	r.requireReplayedRelease(payload, saved)
	r.requireStoppedAccepted()
}

// TestReleaseCrashInPublishGapAfterPollRecoversEvent is aq4's gap with a
// restart: over the real durable transport the release is executed and its
// recall saved, CheckResponse keeps its answer unpublished (releaseGate),
// and a poll in between already gets the EVENT. Then the host crashes: the
// transport and controller are abandoned with the release cell unanswered.
// After the restart the guest gets the same EVENT again (duplicate
// delivery), and the replayed release gets exactly the saved PENDING.
func TestReleaseCrashInPublishGapAfterPollRecoversEvent(t *testing.T) {
	r := newRig(t)
	roots := r.useDurableTransport()
	payload, key := r.releasePayload()
	gate := newReleaseGate(r)
	var request map[string]any
	must(t, json.Unmarshal(payload, &request))
	release := r.send(0, "VIEW_RELEASE", request)
	select {
	case <-gate.refused:
	case <-time.After(answerBound):
		t.Fatal("the release never reached CheckResponse with its recall saved")
	}
	saved := r.releaseOnDisk(r.diskLedger(), key)
	poll := r.send(0, "VIEW_POLL", map[string]any{"domain": r.domains[0], "after_sequence": 0})
	var before pollReply
	must(t, json.Unmarshal(r.receive(0, poll), &before))
	requireSameEvent(t, "poll before the crash", before, saved.event)
	// The crash: the transport stops with the release unanswered.
	r.transport[0].Close()
	gate.stop()
	unanswered := false
	_, err := guestbridge.InspectTransport(roots[0], func(c guestbridge.ProtectedTransportCell) error {
		if c.Header.Cell == release.Cell {
			unanswered = c.JobPhase != "responded"
		}
		return nil
	})
	must(t, err)
	if !unanswered {
		t.Fatal("the release was answered before the crash: not the save-to-answer gap")
	}
	disk := r.diskLedger()
	r.crashReopen(disk, nil)
	saved = r.releaseOnDisk(disk, key)
	r.requireRecoveredEvent(saved)
	r.requireReplayedRelease(payload, saved)
	r.requireStoppedAccepted()
}

// TestReleaseCrashRecoveryRefusedWithoutFacts: without recovery facts for
// the exact bytes on disk the restarted host does not reopen at all, so it
// answers nothing rather than EMPTY.
func TestReleaseCrashRecoveryRefusedWithoutFacts(t *testing.T) {
	var crash crashPoint
	r := newCrashRig(t, &crash)
	payload, _ := r.releasePayload()
	crash.arm(1)
	if _, err := r.execute(0, "VIEW_RELEASE", payload); err == nil {
		t.Fatal("crashed release answered")
	}
	disk := r.diskLedger()
	must(t, r.controller.Close())
	r.facts.mu.Lock()
	r.facts.recovery = hash(append(bytes.Clone(disk), ' '))
	r.facts.mu.Unlock()
	if c, err := New(t.Context(), r.cc); !errors.Is(err, fsapi.Unavailable) {
		if c != nil {
			_ = c.Close()
		}
		t.Fatalf("reopen without recovery facts: %v, want Unavailable", err)
	}
}
