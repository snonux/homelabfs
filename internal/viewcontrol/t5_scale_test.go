package viewcontrol

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// T5 scale test (task 945). zq3's T5 case (guest.py mapped_pressure) maps a
// 4 MiB file MAP_SHARED on m0, dirties all 1024 pages, msyncs, fsyncs and
// reads the whole file back on m1. Each dirty page costs a write lease, a
// DIRTY_RESERVE earmark, a DIRTY_FREEZE and one DRAIN_WRITE claim, so the
// case passes the committed zq3 spec's live bounds (Views Reservations 4,
// Identities 64, Tickets 16, ControlTickets 24; Providers Claims 128) many
// times over and only fits if retirement and recycling keep up.
//
// This test drives that dirtying through the REAL view controller, the real
// bridges, the real providers and the real controlled-view service at the
// exact values of ../runtimeprep/testdata/zq3-spec.json (nothing in the
// retirement path is mocked). The guest kernel is modelled, not run: m0
// dirties the pages in batches of Views.Reservations pages, one
// EXCLUSIVE_DIRTY PAGE lease and one DIRTY_RESERVE per page; releasing the
// batch's first lease starts the all-domain recall that freezes and drains
// the batch (one DRAIN_WRITE per page, carrying the page's guest.py
// pattern), the other leases are released after it, and the guest then
// retires every terminal view ticket (VIEW_RETIRE) and, once its window of
// zq3GuestWindow answered claims is full, its claims (RETIRE). Finally m1
// LOOKUPs, OPENs and READs the dirtied range in 64 KiB READs and compares
// the SHA-256, as check_canary does.
//
// Sizes: the default run dirties 64 pages (48 under -short or -race), which
// already admits at least 3*Identities view tickets. HFS_T5_PAGES=1024 runs
// the full T5 page count by hand (task 945's T5 scale-test note records it).
// The file is always ftruncated to the full 4 MiB, so the source cut holds
// the full canary payload at every size.
//
// It reports, on one log line: the peaks of every live bound, the source
// cut's catalog (receipt) bytes per DRAIN_WRITE and the host time per page.
// The time is the in-process rig on a development host, NOT a lab time.
func TestT5ScaleDirtyDrainRetirement(t *testing.T) {
	pages := 64
	if testing.Short() || raceSized() {
		pages = 48
	}
	if n, err := strconv.Atoi(os.Getenv("HFS_T5_PAGES")); err == nil && n > 0 {
		pages = n
	}
	t.Parallel()
	s := newT5Scale(t)
	if pages*4096 > t5Payload {
		t.Fatalf("HFS_T5_PAGES %d exceeds the %d-byte canary", pages, t5Payload)
	}
	s.setup()
	before := s.sourceSplit()
	started := time.Now()
	for first := 0; first < pages; first += s.batch {
		s.round(first, min(s.batch, pages-first))
	}
	s.retireClaims(0)
	elapsed := time.Since(started)
	after := s.sourceSplit()
	s.readBack(pages)

	b := s.bounds
	p := s.x.peaks
	admitted := s.x.admitted()
	t.Logf("T5 scale: pages %d, batch %d, recalls %d, DRAIN_WRITE claims %d (all retired: %v), view tickets admitted %d, claims retired %d (RETIREs %d); peaks: live reservations %d of %d, unretired claims %d of %d, identities %d of %d, ticket rows %d, leases %d, sources %d of %d, ledger %d B of %d",
		pages, s.batch, s.x.recalls, s.drains, s.allRetired(), admitted, s.retired, s.retires, s.peakReservations, b.Reservations, s.peakUnretired, s.limits.Claims, p.identities, b.Identities, p.tickets, p.leases, p.sources, b.Sources, p.ledgerBytes, b.LedgerBytes)
	t.Logf("T5 source cut: before dirtying %d B (catalog %d, payload %d), after %d B (catalog %d, payload %d), of SourceBytes %d; per DRAIN_WRITE: %.1f B total, %.1f B catalog (receipts)",
		before.total, before.catalog, before.payload, after.total, after.catalog, after.payload, b.SourceBytes,
		float64(after.total-before.total)/float64(s.drains), float64(after.catalog-before.catalog)/float64(s.drains))
	t.Logf("T5 rig time (NOT a lab time): %.3f s for %d pages, %.1f ms per page, %.1f ms per T5-note host operation (3 per page)",
		elapsed.Seconds(), pages, float64(elapsed.Milliseconds())/float64(pages), float64(elapsed.Milliseconds())/float64(3*pages))

	if s.drains != pages || !s.allRetired() {
		t.Fatalf("%d of %d pages drained, every DRAIN_WRITE retired: %v", s.drains, pages, s.allRetired())
	}
	if perDrain := float64(after.total-before.total) / float64(s.drains); perDrain > t5SourceBytesPerDrain {
		t.Fatalf("source cut grew %.1f B per DRAIN_WRITE, over the T5 note's limit of %d B (docs/lab/T5-replan.md)", perDrain, t5SourceBytesPerDrain)
	}
	if admitted < uint64(3*b.Identities) {
		t.Fatalf("run too small to prove recycling: %d view tickets admitted", admitted)
	}
	if s.peakReservations > b.Reservations || s.peakUnretired > s.limits.Claims {
		t.Fatalf("peaks over the live bounds: reservations %d, unretired claims %d", s.peakReservations, s.peakUnretired)
	}
	s.x.requireMargins(t, b)
}

// t5Payload is guest.py's PAYLOAD: the 4 MiB T5 canary.
const t5Payload = 4 << 20

// t5SourceBytesPerDrain is the T5 note's source-byte limit per DRAIN_WRITE
// (docs/lab/T5-replan.md, the Views.SourceBytes row): 1,993,158 bytes left
// after a modelled run, over 1024 writes.
const t5SourceBytesPerDrain = 1946

// t5Scale is the T5 scale workload's state.
type t5Scale struct {
	r      *rig
	x      *recycleRun
	bounds Bounds
	limits *rigLimits
	batch  int
	// object and description of m0's "full", created exclusive and
	// ftruncated to t5Payload.
	object, description guestbridge.Capability
	// pending are each mount's answered, unretired claims in number order.
	pending [2][]zq3Claim
	// drains counts DRAIN_WRITEs; retired and retires count retired claims
	// and RETIRE calls.
	drains, retired, retires        int
	peakReservations, peakUnretired int
}

func newT5Scale(t *testing.T) *t5Scale {
	bounds, limits := zq3SpecBounds(t), zq3SpecLimits(t)
	// The four values the task names, read from the committed spec; a spec
	// drift is a different test, so fail loudly instead of measuring it.
	if bounds.Reservations != 4 || bounds.Identities != 64 || bounds.Tickets != 16 || limits.Claims != 128 {
		t.Fatalf("zq3 spec drifted: Reservations %d, Identities %d, Tickets %d, Claims %d", bounds.Reservations, bounds.Identities, bounds.Tickets, limits.Claims)
	}
	r := newRigWith(t, limits, func(c *Config) { c.Authorization.Enrollment.Bounds = bounds })
	s := &t5Scale{r: r, x: &recycleRun{r: r, leases: map[string]int{}}, bounds: bounds, limits: limits, batch: bounds.Reservations}
	// Each mount's ROOT from the rig's bridge start is claim 1.
	for i := range 2 {
		if r.next[i] != 1 {
			t.Fatalf("m%d starts after claim %d, want only its mount ROOT", i, r.next[i])
		}
		root := guestbridge.Claim{Realm: uid(100).String(), Subject: "616263", Anchor: uid(byte(101 + i)).String(), Nonce: uid(byte(103 + i)).String(), Number: 1, OriginalHash: digest(guestbridge.Intent{Opcode: "ROOT", Args: json.RawMessage("{}")})}
		raw, err := r.execute(i, "QUERY", map[string]any{"claim": root})
		must(t, err)
		var q zq3Query
		must(t, json.Unmarshal(raw, &q))
		s.answered(i, 1, q.Result.ID)
	}
	return s
}

// call sends one ordinary CALL on mount i, requires OK and records it.
func (s *t5Scale) call(i int, op string, args map[string]any) result {
	s.r.t.Helper()
	res := s.r.call(i, op, args)
	if res.Code != "OK" {
		s.r.t.Fatalf("m%d %s: %+v", i, op, res)
	}
	s.answered(i, s.r.next[i], res.ID)
	return res
}

func (s *t5Scale) answered(i int, number uint64, id string) {
	s.pending[i] = append(s.pending[i], zq3Claim{number: number, id: id})
	s.peakUnretired = max(s.peakUnretired, len(s.pending[0])+len(s.pending[1]))
}

// setup is mapped_pressure up to the mapping: the exclusive CREATE of
// "full" and its ftruncate to the full 4 MiB (TRUNCATE).
func (s *t5Scale) setup() {
	root := s.call(0, "ROOT", map[string]any{}).Capabilities[0]
	flags := map[string]any{"access": "READWRITE", "append": false, "create": true, "exclusive": true, "sync": "ORDINARY", "truncate": false}
	created := s.call(0, "CREATE", map[string]any{"parent": root, "name": hex.EncodeToString([]byte("full")), "mode": 0600, "umask": 0, "flags": flags})
	s.object, s.description = created.Capabilities[0], created.Capabilities[1]
	times := map[string]any{"atime": nil, "mtime": nil, "ctime": nil, "atime_now": false, "mtime_now": false}
	s.call(0, "TRUNCATE", map[string]any{"object": s.object, "description": s.description, "size": t5Payload, "times": times})
}

// t5Page is guest.py's pattern for page n: 4096 bytes of n % 251.
func t5Page(n int) []byte { return bytes.Repeat([]byte{byte(n % 251)}, 4096) }

// round dirties pages first..first+count-1 (count <= Reservations) and
// drains, releases and retires them.
func (s *t5Scale) round(first, count int) {
	r := s.r
	r.t.Helper()
	var leases []*guestbridge.ViewLease
	var reservations []guestbridge.DirtyReservation
	for n := first; n < first+count; n++ {
		_, lease := r.acquire(0, page(s.description, uint64(n)*4096), "EXCLUSIVE_DIRTY")
		if lease.Status != "GRANTED" || lease.Lease == nil {
			r.t.Fatalf("page %d: write lease refused: %+v", n, lease)
		}
		s.x.granted(lease.Lease)
		_, payload := r.reserve(0, lease.Lease, s.description)
		reserved := r.view(0, "DIRTY_RESERVE", payload)
		if reserved.Status != "GRANTED" || reserved.Reservation == nil {
			r.t.Fatalf("page %d: DIRTY_RESERVE refused: %+v", n, reserved)
		}
		leases, reservations = append(leases, lease.Lease), append(reservations, *reserved.Reservation)
		s.observeReservations()
	}
	s.x.observe()
	release := map[string]any{"request": r.controlTicket(0), "lease": leases[0]}
	r.physical("VIEW_RELEASE", release)
	if reply := r.view(0, "VIEW_RELEASE", release); reply.Status != "PENDING" {
		r.t.Fatalf("page %d: dirty release did not recall: %+v", first, reply)
	}
	s.drainRecall(first, reservations)
	if reply := r.view(0, "VIEW_QUERY", map[string]any{"request": release["request"]}); reply.Status != "RELEASED" {
		r.t.Fatalf("page %d: dirty release query: %+v", first, reply)
	}
	for k, lease := range leases[1:] {
		if reply := r.release(0, lease); reply.Status != "RELEASED" {
			r.t.Fatalf("page %d: release: %+v", first+1+k, reply)
		}
	}
	s.x.observe()
	s.x.retireAll(0)
	s.x.retireAll(1)
	s.x.cycles++
	s.x.observe()
	if len(s.pending[0]) >= zq3GuestWindow {
		s.retireClaims(0)
	}
}

// drainRecall completes the current recall: it freezes m0's reservations
// with their pages' bytes, ACKs STOPPED (m0's manifest, an empty one for
// every other participant), sends each DRAIN_WRITE and finishes the recall
// in the guest's ACK order.
func (s *t5Scale) drainRecall(first int, reservations []guestbridge.DirtyReservation) {
	r := s.r
	r.t.Helper()
	_, participants, exists := r.recallSnapshot()
	if !exists || len(participants) == 0 || participants[0] != 0 {
		r.t.Fatalf("page %d: no recall with m0 to drain: %v", first, participants)
	}
	calls, manifest := s.freeze(first, reservations)
	manifests := make([]json.RawMessage, len(participants))
	for k, i := range participants {
		manifests[k] = r.emptyManifest()
		if i == 0 {
			manifests[k] = manifest
		}
		r.ack(i, "STOPPED", manifests[k])
	}
	for k, call := range calls {
		drained := r.sendCall(0, call)
		if drained.Code != "OK" || drained.Count != 4096 {
			r.t.Fatalf("page %d: DRAIN_WRITE: %+v", first+k, drained)
		}
		s.answered(0, call.Claim.Number, drained.ID)
		s.drains++
	}
	r.poll(participants[0])
	r.drainInGuestOrder(participants, manifests)
	for _, phase := range []string{"INSTALLED_FINAL", "REOPENED"} {
		for _, i := range participants {
			r.ack(i, phase, nil)
		}
	}
	if _, _, exists = r.recallSnapshot(); exists {
		r.t.Fatalf("page %d: recall did not close", first)
	}
	s.x.recalls++
}

// freeze freezes m0's reservations (pages first, first+1, ...) into the
// current recall with their pages' bytes and returns their DRAIN_WRITE calls
// plus m0's STOPPED/DRAINED manifest (entries sorted by id, as the
// controller builds it).
func (s *t5Scale) freeze(first int, reservations []guestbridge.DirtyReservation) ([]guestbridge.Call, json.RawMessage) {
	r := s.r
	r.t.Helper()
	recall := r.controller.state.Recall.ID
	var calls []guestbridge.Call
	var entries []json.RawMessage
	for k, reservation := range reservations {
		payload := freezeRequest(r.controlTicket(0), reservation, recall, hex.EncodeToString(t5Page(first+k)))
		reply := r.view(0, "DIRTY_FREEZE", payload)
		if reply.Status != "FROZEN" {
			r.t.Fatalf("page %d: freeze: %+v", first+k, reply)
		}
		entries = append(entries, reply.Entry)
		raw, _ := canonical(payload)
		var req request
		must(r.t, json.Unmarshal(raw, &req))
		_, call, err := frozen(req)
		must(r.t, err)
		calls = append(calls, call)
	}
	sort.Slice(entries, func(i, j int) bool { return entryID(entries[i]) < entryID(entries[j]) })
	manifest, _ := canonical(map[string]any{"entries": entries, "hash": digest(entries)})
	return calls, manifest
}

// observeReservations records the peak of live (not CLOSED) reservations.
func (s *t5Scale) observeReservations() {
	c := s.r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	live := 0
	for _, reservation := range c.state.Reservations {
		if reservation.Status != "CLOSED" {
			live++
		}
	}
	s.peakReservations = max(s.peakReservations, live)
}

// retireClaims retires every answered claim of mount i (RETIRE through the
// last one); the claim numbers must be contiguous from the provider floor.
func (s *t5Scale) retireClaims(i int) {
	r := s.r
	r.t.Helper()
	if len(s.pending[i]) == 0 {
		return
	}
	sort.Slice(s.pending[i], func(a, b int) bool { return s.pending[i][a].number < s.pending[i][b].number })
	var hashes []string
	for _, c := range s.pending[i] {
		hashes = append(hashes, c.id)
	}
	through := s.pending[i][len(s.pending[i])-1].number
	payload := map[string]any{"realm": uid(100).String(), "subject": "616263", "anchor": uid(byte(101 + i)).String(), "nonce": uid(byte(103 + i)).String(), "through": through, "result_hashes": hashes}
	raw, err := r.execute(i, "RETIRE", payload)
	must(r.t, err)
	var reply struct {
		Status string
		Floor  uint64
	}
	must(r.t, json.Unmarshal(raw, &reply))
	if reply.Status != "RETIRED" || reply.Floor != through {
		r.t.Fatalf("m%d RETIRE through %d: %s", i, through, raw)
	}
	s.retired += len(s.pending[i])
	s.retires++
	s.pending[i] = nil
}

func (s *t5Scale) allRetired() bool { return len(s.pending[0]) == 0 }

// readBack is check_canary for the dirtied range: m1 LOOKUPs and OPENs
// "full" and READs it in 64 KiB READs; the SHA-256 must equal the pattern's.
func (s *t5Scale) readBack(pages int) {
	r := s.r
	r.t.Helper()
	root := s.call(1, "ROOT", map[string]any{}).Capabilities[0]
	object := s.call(1, "LOOKUP", map[string]any{"parent": root, "name": hex.EncodeToString([]byte("full"))}).Capabilities[0]
	flags := map[string]any{"access": "READ", "append": false, "create": false, "exclusive": false, "sync": "ORDINARY", "truncate": false}
	description := s.call(1, "OPEN", map[string]any{"object": object, "flags": flags}).Capabilities[0]
	want, got := sha256.New(), sha256.New()
	for n := range pages {
		want.Write(t5Page(n))
	}
	end := pages * 4096
	for offset := 0; offset < end; offset += 65536 {
		count := min(65536, end-offset)
		read := s.call(1, "READ", map[string]any{"description": description, "offset": offset, "count": count})
		data, err := hex.DecodeString(read.Data)
		must(r.t, err)
		if len(data) != count {
			r.t.Fatalf("short cross-domain read at %d: %d of %d", offset, len(data), count)
		}
		got.Write(data)
		if len(s.pending[1]) >= zq3GuestWindow {
			s.retireClaims(1)
		}
	}
	s.retireClaims(1)
	if !bytes.Equal(want.Sum(nil), got.Sum(nil)) {
		r.t.Fatal("cross-domain hash of the dirtied range differs")
	}
}

// t5Source is the current source cut split as captureState lays it out: a
// length-prefixed catalog (receipts, descriptors, afterimages), then each
// payload length-prefixed.
type t5Source struct{ total, catalog, payload int }

func (s *t5Scale) sourceSplit() t5Source {
	r := s.r
	r.t.Helper()
	source, err := r.controller.capture(r.t.Context())
	must(r.t, err)
	catalog := int(binary.BigEndian.Uint64(source.State[:8]))
	return t5Source{total: len(source.State), catalog: catalog, payload: len(source.State) - 8 - catalog}
}
