//go:build linux || freebsd

package controlledruntime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// TestZQ3R29DrainWriteResumesUnderQuery replays zq3-r29 T2 sync's dirty
// drain (docs/lab/results/20261206-zq3-r29/README.md, R29-4, task ou4) on
// the assembled runtime (recall_workload_test.go).
//
// T2 wrote a MAP_SHARED page on m0 and called msync(MS_SYNC). m0 held an
// EXCLUSIVE_DIRTY PAGE lease with an open dirty reservation; its
// VIEW_RELEASE started the run's only all-domain recall (d94fd472). On the
// RECALL event m0's event executor froze the page (DIRTY_FREEZE), sent
// STOPPED with that entry in its manifest and at once queued the
// DRAIN_WRITE (patch 0004 hfs_mmap_process -> hfs_mmap_drains). m1's
// STOPPED came about 2 s later. The DRAIN_WRITE CALL therefore reached
// Admit while the recall was still in RECALL: WouldBlock, the bridge
// answered ADMITTED and the claim stayed RESERVED/UNPREPARED for QUERY to
// resume. Every resume was then refused with PERMISSION (provider claim
// 337: ADMISSION:Permission 39 times, 18:52:54-18:53:33Z): the QUERY
// continuation was minted only for an entry with an Original binding, and
// an earmark-bound DRAIN_WRITE has none (BindFrozen binds it from the
// frozen reservation, not from an ALLOCATE). The recall waited in DRAIN for
// that frozen result forever, msync failed with ETIMEDOUT and m0's view
// worker stopped with -110 at DRAIN_WRITE.
//
// The model holds m1's event worker until m0's DRAIN_WRITE was CALLed, so
// the CALL is always held by the recall barrier and only QUERY resume can
// finish it. It must reach TERMINAL OK inside the guest's 30 s window and
// the recall must then complete (DRAIN -> ... -> REOPEN) with the release
// RELEASED.
func TestZQ3R29DrainWriteResumesUnderQuery(t *testing.T) {
	if testing.Short() {
		t.Skip("replays an all-domain dirty recall on the assembled runtime")
	}
	t.Parallel()
	m := newRecallModelVirtual(t, readZQ3Values(t), recallModelLatency(t))
	m.mount(0)
	m.mount(1)
	m.settle()
	m.begin("r29 T2 msync m0")
	mount, peer := m.mounts[0], m.mounts[1]
	release, call := m.dirtyStopped(mount, peer)
	drain := m.drainWrite(mount, call)
	if drain.done {
		t.Fatalf("DRAIN_WRITE was admitted at once (%s): the model no longer exercises QUERY resume", drain.status)
	}
	peer.hold = false
	m.awaitDrain(mount, drain, call.Claim.Number)
	t.Logf("DRAIN_WRITE %s after %s (%d observations); claims %s", drain.status, drain.latency, drain.observations, m.claimEvidence(mount))
	if drain.expired || drain.status != "TERMINAL" {
		t.Fatalf("DRAIN_WRITE parked: %s after %s (last reply %s); recall stays in DRAIN", drain.status, drain.latency, drain.payload)
	}
	var result struct{ Code string }
	if err := json.Unmarshal(claimResult(t, drain), &result); err != nil || result.Code != "OK" {
		t.Errorf("resumed DRAIN_WRITE result %s: %v", claimResult(t, drain), err)
	}
	m.await(release)
	m.settle()
	if release.expired || release.status != "RELEASED" {
		t.Errorf("dirty VIEW_RELEASE %s after %s (last reply %s)", release.status, release.latency, release.payload)
	}
	if m.recallActive() {
		t.Error("the all-domain recall did not finish after its drain")
	}
}

// dirtyStopped replays T2 up to m0's accepted STOPPED: a process creates a
// file on mount, dirties its first page under an EXCLUSIVE_DIRTY lease and
// a dirty reservation, and releases that lease, which starts the
// all-domain recall. Both event workers are held; mount freezes the page
// and sends STOPPED with the frozen entry, while peer stays held (the late
// peer). It returns the pending release and the bound DRAIN_WRITE call.
func (m *recallModel) dirtyStopped(mount, peer *modelMount) (*guestWait, guestbridge.Call) {
	p := m.process("sync", nil)
	description := m.createFile(mount, p)
	lease, acquired := m.dirtyLease(mount, p, description)
	reservation, number := m.dirtyReserve(mount, p, lease, description)
	mount.hold, peer.hold = true, true
	release := m.register(m.releaseWait(mount, p, lease, acquired))
	m.sendRelease(release)
	if !m.recallActive() {
		m.t.Fatalf("dirty VIEW_RELEASE started no recall (%s)", release.status)
	}
	recall := m.recallEvent(mount)
	call := m.dirtyFreeze(mount, p, reservation, recall, number)
	mount.hold = false
	d, ok := m.nextACK(mount)
	if !ok || d.ack["phase"] != "STOPPED" {
		m.t.Fatalf("m%d owes no STOPPED for recall %s", mount.index, recall)
	}
	m.observeACK(d)
	if !m.sendACK(d) {
		m.t.Fatalf("m%d STOPPED with its frozen entry not ACCEPTED", mount.index)
	}
	return release, call
}

// createFile creates a read-write file in mount's root with p's
// credentials and returns its description capability.
func (m *recallModel) createFile(mount *modelMount, p *modelProcess) guestbridge.Capability {
	flags := map[string]any{"access": "READWRITE", "append": false, "create": true, "exclusive": true, "sync": "ORDINARY", "truncate": false}
	created := m.claim(mount, p, "CREATE", map[string]any{"parent": mount.root, "name": "6d6170706564", "mode": 0o600, "umask": 0, "flags": flags})
	m.await(created)
	var file struct {
		Code         string
		Capabilities []guestbridge.Capability
	}
	require(m.t, json.Unmarshal(claimResult(m.t, created), &file))
	if file.Code != "OK" || len(file.Capabilities) != 2 {
		m.t.Fatalf("CREATE: %s", created.payload)
	}
	return file.Capabilities[1]
}

// dirtyLease acquires the EXCLUSIVE_DIRTY PAGE lease of the description's
// first page (hfs_mmap_mkwrite) on the acquisition lane.
func (m *recallModel) dirtyLease(mount *modelMount, p *modelProcess, description guestbridge.Capability) (guestbridge.ViewLease, *ticketRec) {
	ticket, rec := m.ticket(mount, p, "acquire", m.families[mount.index].Acquisition)
	offset, length := uint64(0), uint64(4096)
	access := guestbridge.ViewAccess{Kind: "PAGE", Description: &description, Offset: &offset, Length: &length}
	w := m.viewExchange(mount, mount.ordinary, ticket, "VIEW_ACQUIRE", map[string]any{"request": ticket, "domain": mount.domain, "access": access, "mode": "EXCLUSIVE_DIRTY", "target": nil})
	rec.wait, rec.acquire = w, true
	if w.status != "GRANTED" {
		m.t.Fatalf("EXCLUSIVE_DIRTY VIEW_ACQUIRE: %s", w.payload)
	}
	return *grantedLease(m.t, w), rec
}

// dirtyReserve reserves the page's dirty earmark under the lease. Its claim
// number is the mount's next one: the earmark spends it, and the
// DRAIN_WRITE later binds to it without an ALLOCATE.
func (m *recallModel) dirtyReserve(mount *modelMount, p *modelProcess, lease guestbridge.ViewLease, description guestbridge.Capability) (guestbridge.DirtyReservation, guestbridge.ClaimNumber) {
	ticket, rec := m.ticket(mount, p, "acquire", m.families[mount.index].Acquisition)
	mount.peer.claims++
	number := guestbridge.ClaimNumber{Realm: testUUID(100).String(), Subject: "616263", Anchor: testUUID(101).String(), Nonce: testUUID(103).String(), Number: mount.peer.claims}
	w := m.viewExchange(mount, mount.ordinary, ticket, "DIRTY_RESERVE", map[string]any{"request": ticket, "lease": lease, "description": description, "offset": 0, "length": 4096, "claim_number": number})
	rec.wait = w
	var reserved struct {
		Status      string
		Reservation guestbridge.DirtyReservation
	}
	require(m.t, json.Unmarshal(w.payload, &reserved))
	if reserved.Status != "GRANTED" {
		m.t.Fatalf("DIRTY_RESERVE: %s", w.payload)
	}
	return reserved.Reservation, number
}

// recallEvent returns the recall id of mount's outstanding event.
func (m *recallModel) recallEvent(mount *modelMount) string {
	payload := mount.chain.exec(m.t, "VIEW_WAIT", map[string]any{"domain": mount.domain, "after_sequence": 0})
	var poll struct{ Event map[string]json.RawMessage }
	require(m.t, json.Unmarshal(payload, &poll))
	var recall string
	require(m.t, json.Unmarshal(poll.Event["recall"], &recall))
	return recall
}

// dirtyFreeze freezes the reserved page with its written bytes, records the
// frozen entry for mount's STOPPED and DRAINED manifests and returns the
// exact DRAIN_WRITE call the freeze bound (patch 0004 hfs_dirty_freeze).
func (m *recallModel) dirtyFreeze(mount *modelMount, p *modelProcess, reservation guestbridge.DirtyReservation, recall string, number guestbridge.ClaimNumber) guestbridge.Call {
	data := "58595a" // "XYZ"
	entry := map[string]any{"description": reservation.Description, "offset": reservation.Offset, "length": 3, "payload_hash": hashBytes([]byte("XYZ")), "reservation": reservation.ID}
	raw, err := canonicalJSON(entry)
	require(m.t, err)
	args, err := canonicalJSON(map[string]any{"description": reservation.Description, "offset": reservation.Offset, "data": data, "recall": recall, "dirty_entry": hashBytes(raw), "reservation": reservation.ID})
	require(m.t, err)
	intent := guestbridge.Intent{Opcode: "DRAIN_WRITE", Args: args}
	original, err := canonicalJSON(intent)
	require(m.t, err)
	claim := guestbridge.Claim{Realm: number.Realm, Subject: number.Subject, Anchor: number.Anchor, Nonce: number.Nonce, Number: number.Number, OriginalHash: hashBytes(original)}
	ticket, rec := m.ticket(mount, p, "control", m.families[mount.index].Control)
	w := m.viewExchange(mount, mount.chain, ticket, "DIRTY_FREEZE", map[string]any{"request": ticket, "reservation": reservation, "recall": recall, "data": data, "claim": claim})
	rec.wait = w
	var frozen struct {
		Status string
		Entry  json.RawMessage
	}
	require(m.t, json.Unmarshal(w.payload, &frozen))
	if frozen.Status != "FROZEN" {
		m.t.Fatalf("DIRTY_FREEZE: %s", w.payload)
	}
	mount.frozen = []json.RawMessage{frozen.Entry}
	return guestbridge.Call{Claim: claim, Credentials: reservation.Credentials, Intent: intent}
}

// drainWrite CALLs the frozen DRAIN_WRITE on the control lane, as
// hfs_dirty_drain does through hfs_request_run (no ALLOCATE: the earmark
// owns the number), and tracks its QUERY retries until TERMINAL.
func (m *recallModel) drainWrite(mount *modelMount, call guestbridge.Call) *guestWait {
	w := m.register(&guestWait{label: "m0 DRAIN_WRITE claim", phase: m.phase, mount: mount.index, kind: "claim", terminal: func(s string) bool { return s == "TERMINAL" }})
	w.start = m.startWait()
	mount.claims = append(mount.claims, &claimRec{number: call.Claim.Number, cred: call.Credentials, wait: w})
	if reply := mount.chain.exec(m.t, "CALL", call); !bytes.Contains(reply, []byte(`"status":"ADMITTED"`)) {
		m.t.Fatalf("DRAIN_WRITE CALL: %s", reply)
	}
	w.query = func() json.RawMessage {
		return mount.chain.exec(m.t, "QUERY", map[string]any{"claim": call.Claim})
	}
	m.launch(w, w.query())
	return w
}

// awaitDrain runs the scheduler until the DRAIN_WRITE claim number ends.
// A resume the provider refused with PERMISSION is final (the inner CALL
// check fails the same way on every later QUERY), so it fails at once with
// the claim's refusal trace instead of spending the guest's whole window:
// each modelled QUERY costs real host work, and 30 s of them run past
// modelDeadline on the wall clock.
func (m *recallModel) awaitDrain(mount *modelMount, w *guestWait, number uint64) {
	deadline := time.Now().Add(modelDeadline)
	for !w.done {
		if time.Now().After(deadline) {
			m.t.Fatalf("model deadline waiting for %s", w.label)
		}
		m.step()
		evidence, err := m.a.Providers[mount.peer.scope.Session].LedgerEvidence(m.t.Context())
		require(m.t, err)
		for _, c := range evidence.Claims.Pending {
			if c.Number == number && c.Refusal == "ADMISSION:Permission" {
				m.t.Fatalf("%s resume refused after %s: %+v; the recall stays in DRAIN", w.label, m.elapsed(w), c)
			}
		}
	}
}

// viewExchange sends one view ticket op on lane and waits for its terminal
// reply (hfs_view_exchange's VIEW_QUERY loop on the control lane).
func (m *recallModel) viewExchange(mount *modelMount, lane *r5Chain, ticket guestbridge.Ticket, op string, request map[string]any) *guestWait {
	m.tickets++
	w := m.register(m.viewWait(fmt.Sprintf("m%d %s", mount.index, op), mount, ticket))
	w.start = m.startWait()
	m.launch(w, lane.exec(m.t, op, request))
	m.await(w)
	return w
}

// claimEvidence summarizes mount's provider claims that are still open
// (OBSERVE's Pending: opcode, stage and last refusal class).
func (m *recallModel) claimEvidence(mount *modelMount) string {
	evidence, err := m.a.Providers[mount.peer.scope.Session].LedgerEvidence(m.t.Context())
	require(m.t, err)
	raw, err := json.Marshal(evidence.Claims.Pending)
	require(m.t, err)
	return string(raw)
}
