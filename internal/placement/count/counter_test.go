package count

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestChargeDeduplicatesRetriesAcrossBuckets(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	if o := chargeOne(t, c, domainB, 1, 100, volA); o != Counted {
		t.Fatalf("first charge = %v", o)
	}
	// A transport retry, a forward through A and a same-ID retry in a later
	// bucket keep the original identity and charge nothing more.
	for _, b := range []uint64{100, 101, 103} {
		if o := chargeOne(t, c, domainB, 1, b, volA, volB); o != Duplicate {
			t.Fatalf("retry in bucket %d = %v", b, o)
		}
	}
	_, s := summarize(t, c, launchB, 104)
	if b := bucketByID(t, s, 100); b.Identities != 1 || volumeCount(b, volA) != 1 || volumeCount(b, volB) != 0 {
		t.Fatalf("bucket 100 = %+v", b)
	}
	for _, id := range []uint64{101, 102, 103, 104} {
		if b := bucketByID(t, s, id); b.Identities != 0 {
			t.Fatalf("retry charged bucket %d: %+v", id, b)
		}
	}
}

func TestChargeIsHostScoped(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	// An identity of C's frontend domain forwarded through B is C's demand.
	if o := chargeOne(t, c, domainC, 7, 100, volA); o != Foreign {
		t.Fatalf("foreign identity = %v", o)
	}
	_, s := summarize(t, c, launchB, 104)
	if b := bucketByID(t, s, 100); b.Identities != 0 || b.Flags != 0 {
		t.Fatalf("foreign identity counted: %+v", b)
	}
	if s.Continuity != Complete || len(s.Domains) != 1 || s.Domains[0] != domainB {
		t.Fatalf("summary = %+v", s)
	}
}

func TestParticipantVectorUnionTotals(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	chargeOne(t, c, domainB, 1, 100, volA, volB, volA) // repeated visit to A charges once
	chargeOne(t, c, domainB, 2, 100, volA)
	chargeOne(t, c, domainB, 3, 100, volB)
	_, s := summarize(t, c, launchB, 104)
	b := bucketByID(t, s, 100)
	// Closure total is the union of identities (3), not the sum of the
	// per-volume charges (4).
	if b.Identities != 3 || volumeCount(b, volA) != 2 || volumeCount(b, volB) != 2 {
		t.Fatalf("bucket = %+v", b)
	}
	var want []byte
	for serial := uint64(1); serial <= 3; serial++ {
		want = append(want, domainB[:]...)
		want = binary.BigEndian.AppendUint64(want, serial)
	}
	if b.Digest != sha256.Sum256(want) {
		t.Fatalf("digest %x", b.Digest)
	}
	if e := bucketByID(t, s, 101); e.Digest != sha256.Sum256(nil) || len(e.Volumes) != 2 {
		t.Fatalf("empty bucket = %+v", e)
	}
}

func TestChargeRejectsWrongVolumeAndUnknownClosure(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	cases := []Admission{
		{Identity: Identity{domainB, 1}, Closure: uid(0x99), Volumes: []record.UUID{volA}, Bucket: 100},
		{Identity: Identity{domainB, 2}, Closure: closureX, Volumes: []record.UUID{uid(0x29)}, Bucket: 100},
		{Identity: Identity{domainB, 3}, Closure: closureX, Bucket: 100},
		{Identity: Identity{domainB, 4}, Closure: closureX, Volumes: []record.UUID{volA}, Bucket: 0},
	}
	for i, a := range cases {
		if _, err := c.Charge(a); !errors.Is(err, ErrInvalid) {
			t.Fatalf("case %d: err = %v", i, err)
		}
	}
	_, s := summarize(t, c, launchB, 104)
	if s.Continuity != Complete || bucketByID(t, s, 100).Identities != 0 {
		t.Fatalf("rejected admissions counted: %+v", s)
	}
}

func TestMissingIdentityMarksIncomplete(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	if o := chargeOne(t, c, domainB, 0, 101, volA); o != Flagged {
		t.Fatalf("missing serial = %v", o)
	}
	_, s := summarize(t, c, launchB, 104)
	if b := bucketByID(t, s, 101); b.Flags != FlagMissingIdentity || b.Identities != 0 {
		t.Fatalf("bucket = %+v", b)
	}
	if s.Continuity != Incomplete {
		t.Fatalf("continuity = %d", s.Continuity)
	}
}

func TestIdentityCreditOverflowFlagsBucket(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{IdentityCredit: 2})
	chargeOne(t, c, domainB, 1, 100, volA)
	chargeOne(t, c, domainB, 2, 100, volA)
	if o := chargeOne(t, c, domainB, 3, 101, volA); o != Flagged {
		t.Fatalf("overflow = %v", o)
	}
	_, s := summarize(t, c, launchB, 104)
	if b := bucketByID(t, s, 101); b.Flags != FlagDedupBudget {
		t.Fatalf("bucket = %+v", b)
	}
	if s.Continuity != Incomplete {
		t.Fatal("dedup overflow did not suppress the window")
	}
}

func TestCellCreditOverflowFlagsBucket(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{CellCredit: 2})
	chargeOne(t, c, domainB, 1, 100, volA) // allocates both member cells
	if o := chargeOne(t, c, domainB, 2, 101, volB); o != Flagged {
		t.Fatalf("cell overflow = %v", o)
	}
	_, s := summarize(t, c, launchB, 104)
	if b := bucketByID(t, s, 101); b.Flags != FlagCredit || b.Identities != 0 {
		t.Fatalf("bucket = %+v", b)
	}
	// After the full horizon the cells are free again.
	c.Advance(112)
	if o := chargeOne(t, c, domainB, 3, 112, volB); o != Counted {
		t.Fatalf("after GC = %v", o)
	}
}

func TestCounterSaturationFlags(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	chargeOne(t, c, domainB, 1, 100, volA)
	b := c.closures[closureX].buckets[100]
	b.volumes[0] = math.MaxUint32 - 1
	chargeOne(t, c, domainB, 2, 100, volA)
	chargeOne(t, c, domainB, 3, 100, volA)
	_, s := summarize(t, c, launchB, 104)
	got := bucketByID(t, s, 100)
	if got.Flags&FlagSaturated == 0 || volumeCount(got, volA) != math.MaxUint32 {
		t.Fatalf("bucket = %+v", got)
	}
	if s.Continuity != Incomplete {
		t.Fatal("saturated bucket left the window complete")
	}
}

func TestDedupHorizon(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	chargeOne(t, c, domainB, 1, 100, volA)
	c.Advance(107) // bucket 100 is exactly 7 buckets old: still tracked
	if o := chargeOne(t, c, domainB, 1, 107, volA); o != Duplicate {
		t.Fatalf("within horizon = %v", o)
	}
	c.Advance(108)
	if c.Tracked() != 0 {
		t.Fatalf("tracked = %d after horizon", c.Tracked())
	}
	if _, err := c.Charge(Admission{Identity: Identity{domainB, 9}, Closure: closureX, Volumes: []record.UUID{volA}, Bucket: 101}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("charge into a dropped bucket: %v", err)
	}
}

func TestLateBinding(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	chargeOne(t, c, domainB, 1, 100, volA)
	chargeOne(t, c, domainB, 2, 101, volA)
	// Before any summary containing bucket 100: the exact bucket is updated.
	if o, err := c.Bind(Identity{domainB, 1}, closureX, 100, []record.UUID{volB}); err != nil || o != Counted {
		t.Fatalf("early bind = %v %v", o, err)
	}
	_, s := summarize(t, c, launchB, 104)
	if b := bucketByID(t, s, 100); b.Flags != 0 || volumeCount(b, volB) != 1 || b.Identities != 1 {
		t.Fatalf("bucket 100 = %+v", b)
	}
	// After publication: the bucket is flagged and later windows are incomplete.
	if o, err := c.Bind(Identity{domainB, 2}, closureX, 101, []record.UUID{volB}); err != nil || o != Flagged {
		t.Fatalf("late bind = %v %v", o, err)
	}
	_, s = summarize(t, c, launchB, 105)
	if b := bucketByID(t, s, 101); b.Flags != FlagLateBinding || volumeCount(b, volB) != 0 {
		t.Fatalf("bucket 101 = %+v", b)
	}
	if s.Continuity != Incomplete {
		t.Fatal("late binding left the window complete")
	}
	// An identity this host never tracked flags its bucket rather than guess.
	if o, err := c.Bind(Identity{domainB, 77}, closureX, 105, []record.UUID{volA}); err != nil || o != Flagged {
		t.Fatalf("untracked bind = %v %v", o, err)
	}
}

func TestRestartIsNotLowDemand(t *testing.T) {
	c, err := NewCounter(launchB2, []record.UUID{domainB}, at(100, 10), Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Register(closureX, members); err != nil {
		t.Fatal(err)
	}
	if c.Started() != 101 {
		t.Fatalf("started = %d", c.Started())
	}
	chargeOne(t, c, domainB, 1, 100, volA)
	_, s := summarize(t, c, launchB2, 103)
	if s.Continuity != Incomplete || s.Started != 101 {
		t.Fatalf("summary = %+v", s)
	}
	for _, b := range s.Buckets {
		if (b.ID < 101) != (b.Flags&FlagRestart != 0) {
			t.Fatalf("bucket %d flags %d", b.ID, b.Flags)
		}
	}
	_, s = summarize(t, c, launchB2, 105)
	if s.Continuity != Complete || s.First != 101 {
		t.Fatalf("first full window = %+v", s)
	}
}

func TestSummariesChainSerialAndPrevious(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	f1, s1 := summarize(t, c, launchB, 104)
	if s1.Serial != 1 || s1.Previous != nil {
		t.Fatalf("first = %+v", s1)
	}
	_, s2 := summarize(t, c, launchB, 105)
	if s2.Serial != 2 || s2.Previous == nil || *s2.Previous != sha256.Sum256(f1) {
		t.Fatalf("second = %+v", s2)
	}
}

func TestContinuedSummary(t *testing.T) {
	c := newCounter(t, launchB2, 100, Config{})
	prev := hashOf(0xee)
	if err := c.Continue(closureX, Continuation{Predecessor: launchB, Previous: prev, Serial: 41, Started: 90}); err != nil {
		t.Fatal(err)
	}
	_, s := summarize(t, c, launchB2, 104)
	if s.Continuity != Continued || s.Serial != 42 || s.Started != 90 || s.Predecessor == nil || *s.Predecessor != launchB || *s.Previous != prev {
		t.Fatalf("continued = %+v", s)
	}
	_, s = summarize(t, c, launchB2, 105)
	if s.Continuity != Complete || s.Serial != 43 || s.Predecessor != nil {
		t.Fatalf("after continued = %+v", s)
	}
	// A continuation from a different node is not continuity.
	if err := c.Continue(closureX, Continuation{Predecessor: launchC, Previous: prev, Serial: 1, Started: 90}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("foreign continuation: %v", err)
	}
}

func TestRegisterBounds(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	if err := c.Register(closureX, []record.UUID{volA}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed members: %v", err)
	}
	if err := c.Register(uid(0x12), []record.UUID{volB, volA}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsorted members: %v", err)
	}
	if _, err := NewCounter(launchB, nil, at(100, 0), Config{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no domains: %v", err)
	}
}
