package viewcontrol

import (
	"bytes"
	"cmp"
	"context"
	"slices"
	"syscall"

	"git.buetow.org/homelabfs/internal/fsapi"
	bolt "go.etcd.io/bbolt"
)

// LedgerEvidence is inert read-only evidence about the actual protected
// controller ledger. Digest is the hash SuspendRestart compares (the ledger
// value, whose cut references cover the stored cuts, task c45); Bytes is
// what LedgerBytes bounds: the value plus every stored cut value. Matches
// says whether the live in-memory state equals those protected bytes and the
// cut bucket holds exactly the retained cuts' keys. Counts only describe
// that state. None of these values is a restart token, source receipt,
// physical acknowledgement or restoration authority.
type LedgerEvidence struct {
	Digest                                 string
	Bytes                                  int
	Matches                                bool
	Device, Inode                          uint64
	Sources, Leases, Reservations, Domains int
	Tickets, Terminal                      int
	Recall                                 bool
	// Fenced counts the sessions fenced as stalled recall participants
	// (participant_fence.go); omitted when zero, so evidence without a fence
	// keeps its exact bytes.
	Fenced int `json:",omitempty"`
	// RetiredFenced counts the fenced sessions an operator retired
	// (fenced_retirement.go, task fh4); they are included in Fenced.
	RetiredFenced int `json:",omitempty"`
	// LeaseKinds counts the lease rows (active or not) by access kind
	// (DOMAIN, OBJECT, PAGE; OTHER for anything else), and LeaseRows lists at
	// most MaxLeaseRows of them, sorted, with LeasesOmitted the rest (task
	// x35). They tell a Targeted DOMAIN READ observation from PAGE/OBJECT
	// leases. They carry no lease ID, capability, handle, credential hash,
	// key, path or cut; Domain is the lease's session UUID, already in
	// OBSERVE. All are omitted without leases, so evidence without a lease
	// keeps its exact bytes.
	LeaseKinds    map[string]int `json:",omitempty"`
	LeaseRows     []LeaseRow     `json:",omitempty"`
	LeasesOmitted int            `json:",omitempty"`
}

// MaxLeaseRows bounds LedgerEvidence.LeaseRows.
const MaxLeaseRows = 8

// LeaseRow is the token-free summary of one ledger lease row.
type LeaseRow struct {
	Domain   string // the lease's session UUID ("INVALID" if it is not one)
	Kind     string // access kind: DOMAIN, OBJECT, PAGE or OTHER
	Mode     string // READ, EXCLUSIVE_DIRTY or OTHER
	Targeted bool
	Active   bool
}

// LedgerEvidence captures the protected controller state under the controller
// mutex, so no ticket/recall transition is half observed. It allocates at most
// two copies bounded by the signed LedgerBytes (protected bytes plus one
// marshalled comparison copy), which runtime callers fund explicitly, plus the
// lease summary, which is not funded separately: it is bounded by the ledger's
// lease rows (x35 review note) and truncated to MaxLeaseRows. A closed or
// poisoned controller truthfully reports Unavailable and is never reopened here.
func (c *Controller) LedgerEvidence(ctx context.Context) (LedgerEvidence, error) {
	if err := ctx.Err(); err != nil {
		return LedgerEvidence{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() || c.poisoned.Load() {
		return LedgerEvidence{}, fsapi.Unavailable
	}
	protected, cuts, err := c.protectedLedger()
	if err != nil {
		return LedgerEvidence{}, err
	}
	live, err := c.rawState()
	if err != nil {
		return LedgerEvidence{}, err
	}
	s := c.state
	matches := bytes.Equal(live, protected) && c.storedLengths(cuts) && len(cuts) == len(s.Sources)
	e := LedgerEvidence{Digest: hash(protected), Bytes: len(protected) + sumValues(cuts), Matches: matches, Sources: len(s.Sources), Leases: len(s.Leases), Reservations: len(s.Reservations), Domains: len(s.Domains), Tickets: len(s.Tickets), Terminal: len(s.Terminal), Recall: s.Recall != nil, Fenced: len(s.Fenced), RetiredFenced: s.retiredFenced()}
	e.LeaseKinds, e.LeaseRows, e.LeasesOmitted = s.leaseSummary()
	if c.file != nil {
		if st, ok := c.file.Sys().(*syscall.Stat_t); ok {
			e.Device, e.Inode = uint64(st.Dev), uint64(st.Ino)
		}
	}
	return e, nil
}

// protectedLedger reads the committed ledger value and the length of every
// committed cut value, keyed by sourceKey, without decoding either.
func (c *Controller) protectedLedger() ([]byte, map[string]int, error) {
	var protected []byte
	cuts := map[string]int{}
	err := c.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(version))
		if b == nil || b.Bucket(cutBucket) == nil {
			return fsapi.Stale
		}
		protected = bytes.Clone(b.Get([]byte("state")))
		return b.Bucket(cutBucket).ForEach(func(k, v []byte) error { cuts[string(k)] = len(v); return nil })
	})
	return protected, cuts, err
}

// sumValues is the sum of m's values.
func sumValues(m map[string]int) int {
	total := 0
	for _, n := range m {
		total += n
	}
	return total
}

// retiredFenced counts the retired fence tombstones.
func (s ledger) retiredFenced() int {
	n := 0
	for _, f := range s.Fenced {
		if f.Retired != nil {
			n++
		}
	}
	return n
}

// leaseSummary returns the token-free lease counts by kind and at most
// MaxLeaseRows sorted rows plus the omitted count; all zero without leases.
// Only fixed vocabulary and validated session UUIDs are copied out.
func (s ledger) leaseSummary() (map[string]int, []LeaseRow, int) {
	if len(s.Leases) == 0 {
		return nil, nil, 0
	}
	kinds := map[string]int{}
	rows := make([]LeaseRow, 0, len(s.Leases))
	for _, l := range s.Leases {
		row := LeaseRow{Domain: "INVALID", Kind: vocabulary(l.Lease.Access.Kind, "DOMAIN", "OBJECT", "PAGE"), Mode: vocabulary(l.Lease.Mode, "READ", "EXCLUSIVE_DIRTY"), Targeted: l.Targeted, Active: l.Active}
		if id, err := fsapi.ParseUUID(l.Lease.Scope.Session); err == nil {
			row.Domain = id.String()
		}
		kinds[row.Kind]++
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b LeaseRow) int {
		return cmp.Or(cmp.Compare(a.Domain, b.Domain), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Mode, b.Mode), compareBool(a.Targeted, b.Targeted), compareBool(a.Active, b.Active))
	})
	if len(rows) > MaxLeaseRows {
		return kinds, rows[:MaxLeaseRows:MaxLeaseRows], len(rows) - MaxLeaseRows
	}
	return kinds, rows, 0
}

// vocabulary returns v when it is one of allowed, else OTHER, so no free
// text from a lease row reaches the evidence.
func vocabulary(v string, allowed ...string) string {
	if slices.Contains(allowed, v) {
		return v
	}
	return "OTHER"
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}
