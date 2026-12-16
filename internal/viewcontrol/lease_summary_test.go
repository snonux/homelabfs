package viewcontrol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Token-free lease summary in LedgerEvidence (task x35, R38-3).

// TestLedgerEvidenceLeaseSummaryLive: a granted DOMAIN READ lease shows up in
// the real controller's evidence as one row with its session, kind and mode,
// counted under DOMAIN, while Leases stays the plain row count.
func TestLedgerEvidenceLeaseSummaryLive(t *testing.T) {
	r := newZQ3Rig(t, 0)
	empty, err := r.controller.LedgerEvidence(t.Context())
	must(t, err)
	raw, err := json.Marshal(empty)
	must(t, err)
	for _, key := range []string{"LeaseKinds", "LeaseRows", "LeasesOmitted"} {
		if strings.Contains(string(raw), key) {
			t.Fatalf("lease-free evidence carries %s: %s", key, raw)
		}
	}
	if _, granted := r.acquire(0, guestbridge.ViewAccess{Kind: "DOMAIN"}, "READ"); granted.Status != "GRANTED" {
		t.Fatalf("acquire: %+v", granted)
	}
	e, err := r.controller.LedgerEvidence(t.Context())
	must(t, err)
	if e.Leases != 1 || e.LeaseKinds["DOMAIN"] != 1 || len(e.LeaseKinds) != 1 || e.LeasesOmitted != 0 || len(e.LeaseRows) != 1 {
		t.Fatalf("evidence %+v", e)
	}
	if row := e.LeaseRows[0]; row.Domain != r.scopes[0].Session || row.Kind != "DOMAIN" || row.Mode != "READ" || !row.Active {
		t.Fatalf("row %+v", row)
	}
	requireTokenFree(t, r.controller.state, e)
}

// TestLeaseSummaryKindsOrderAndBound: kinds are counted over every row,
// rows are sorted (domain, kind, mode, targeted, active), at most
// MaxLeaseRows are listed and the rest counted as omitted; free text in a
// lease row (kind, mode, session) never reaches the summary.
func TestLeaseSummaryKindsOrderAndBound(t *testing.T) {
	m0, m1 := "00000000-0000-4000-8000-000000000000", "11111111-1111-4111-8111-111111111111"
	lease := func(session, kind, mode string, targeted, active bool) leaseState {
		return leaseState{Active: active, Targeted: targeted, ReleaseTicket: "ticket-secret", Process: "process-secret",
			Lease: guestbridge.ViewLease{ID: "lease-" + kind, Domain: guestbridge.Capability{Token: "token-secret", Kind: "DOMAIN"}, Scope: guestbridge.Context{Session: session, GuestMount: "/mnt/secret-path"}, Access: guestbridge.ViewAccess{Kind: kind}, Mode: mode, CredentialHash: strings.Repeat("c", 64)}}
	}
	s := ledger{Leases: map[string]leaseState{
		"a": lease(m1, "PAGE", "EXCLUSIVE_DIRTY", false, true),
		"b": lease(m0, "DOMAIN", "READ", true, true),
		"c": lease(m0, "OBJECT", "READ", false, false),
		"d": lease("not-a-uuid /etc/secret", "BOGUS kind", "WRITE secret", false, true),
	}}
	kinds, rows, omitted := s.leaseSummary()
	want := []LeaseRow{
		{Domain: m0, Kind: "DOMAIN", Mode: "READ", Targeted: true, Active: true},
		{Domain: m0, Kind: "OBJECT", Mode: "READ"},
		{Domain: m1, Kind: "PAGE", Mode: "EXCLUSIVE_DIRTY", Active: true},
		{Domain: "INVALID", Kind: "OTHER", Mode: "OTHER", Active: true},
	}
	if omitted != 0 || fmt.Sprint(rows) != fmt.Sprint(want) || fmt.Sprint(kinds) != "map[DOMAIN:1 OBJECT:1 OTHER:1 PAGE:1]" {
		t.Fatalf("kinds %v rows %+v omitted %d", kinds, rows, omitted)
	}
	requireTokenFree(t, s, LedgerEvidence{LeaseKinds: kinds, LeaseRows: rows})

	for i := range 2*MaxLeaseRows + 1 {
		s.Leases[fmt.Sprint("p", i)] = lease(m1, "PAGE", "READ", false, true)
	}
	kinds, rows, omitted = s.leaseSummary()
	if len(rows) != MaxLeaseRows || cap(rows) != MaxLeaseRows || omitted != len(s.Leases)-MaxLeaseRows || kinds["PAGE"] != 2*MaxLeaseRows+2 {
		t.Fatalf("bounded: %d rows, %d omitted, kinds %v", len(rows), omitted, kinds)
	}
	if k, r, o := (ledger{}).leaseSummary(); k != nil || r != nil || o != 0 {
		t.Fatalf("empty ledger summary %v %v %d", k, r, o)
	}
}

// TestLeaseSummaryJSONShape pins the JSON field names and the worst-case
// size of the summary, which shares the OBSERVE reply's 16 KiB reserve
// (claimEvidenceReserveBytes) with the transport index and the ledger.
func TestLeaseSummaryJSONShape(t *testing.T) {
	e := LedgerEvidence{LeaseKinds: map[string]int{"DOMAIN": 1, "PAGE": 1}, LeaseRows: []LeaseRow{{Domain: "00000000-0000-4000-8000-000000000000", Kind: "DOMAIN", Mode: "READ", Targeted: true, Active: true}}, LeasesOmitted: 1}
	raw, err := json.Marshal(struct {
		LeaseKinds    map[string]int
		LeaseRows     []LeaseRow
		LeasesOmitted int
	}{e.LeaseKinds, e.LeaseRows, e.LeasesOmitted})
	must(t, err)
	const golden = `{"LeaseKinds":{"DOMAIN":1,"PAGE":1},"LeaseRows":[{"Domain":"00000000-0000-4000-8000-000000000000","Kind":"DOMAIN","Mode":"READ","Targeted":true,"Active":true}],"LeasesOmitted":1}`
	if string(raw) != golden {
		t.Fatalf("JSON shape\n got %s\nwant %s", raw, golden)
	}
	worst := make([]LeaseRow, MaxLeaseRows)
	for i := range worst {
		worst[i] = LeaseRow{Domain: "INVALID-INVALID-INVALID-INVALID-INVA", Kind: "OBJECT", Mode: "EXCLUSIVE_DIRTY", Targeted: true, Active: true}
	}
	raw, err = json.Marshal(LedgerEvidence{LeaseKinds: map[string]int{"DOMAIN": 1 << 62, "OBJECT": 1 << 62, "PAGE": 1 << 62, "OTHER": 1 << 62}, LeaseRows: worst, LeasesOmitted: 1 << 62})
	must(t, err)
	if len(raw) > 2<<10 {
		t.Fatalf("worst-case ledger evidence %d bytes, want at most 2 KiB", len(raw))
	}
}

// requireTokenFree fails when the evidence JSON contains a lease ID,
// credential hash, release ticket, process, mount path or any other
// non-session string of a lease row.
func requireTokenFree(t *testing.T, s ledger, e LedgerEvidence) {
	t.Helper()
	raw, err := json.Marshal(e)
	must(t, err)
	for id, l := range s.Leases {
		for _, secret := range []string{id, l.Lease.ID, l.Lease.CredentialHash, l.ReleaseTicket, l.Process, l.Lease.Scope.GuestMount, l.Lease.Scope.FuseSession, l.Lease.Domain.Token, l.Lease.Domain.Home} {
			if len(secret) > 3 && strings.Contains(string(raw), secret) {
				t.Fatalf("evidence leaks %q: %s", secret, raw)
			}
		}
	}
	for _, word := range []string{"secret", "/etc", "/mnt", "ticket"} {
		if strings.Contains(string(raw), word) {
			t.Fatalf("evidence leaks %q: %s", word, raw)
		}
	}
}

// TestFencedLeaseSummaryInactive pins the w35/x35 interaction: after w35's
// unstopped fence, m0's revoked observation lease stays as a ledger row and
// the summary shows it Active=false, Targeted DOMAIN READ. Such a row still
// counts in Leases, so T10's quiesce check (Leases 0) refuses (PM-7).
// From the x35 review's probe.
func TestFencedLeaseSummaryInactive(t *testing.T) {
	r := newZQ3Rig(t, 0)
	advance, held, _ := r38Open(t, r, false)
	advance(StalledParticipantBound)
	r.poll(1)
	r.requireFenced(0)
	e, err := r.controller.LedgerEvidence(t.Context())
	must(t, err)
	found := false
	for _, row := range e.LeaseRows {
		if row.Domain == r.scopes[0].Session && row.Kind == "DOMAIN" && row.Mode == "READ" && row.Targeted {
			found = true
			if row.Active {
				t.Fatalf("fenced m0's revoked lease shows Active: %+v", row)
			}
		}
	}
	if !found || r.leaseActive(held) {
		t.Fatalf("no inactive targeted DOMAIN READ row for m0: %+v", e.LeaseRows)
	}
	requireTokenFree(t, r.controller.state, e)
}
