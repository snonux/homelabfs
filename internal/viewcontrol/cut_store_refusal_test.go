package viewcontrol

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	bolt "go.etcd.io/bbolt"
)

// Reopen refusals and accounting of the retained cut store (task c45,
// cut_store.go): a damaged or pre-c45 ledger is never misread.

// preC45Value rewrites a schema-4 ledger value into the pre-c45 layout:
// the cuts inline in Sources, no Cuts, and the given schema.
func preC45Value(t *testing.T, value []byte, cuts map[string][]byte, schema int) []byte {
	t.Helper()
	var fields map[string]json.RawMessage
	must(t, json.Unmarshal(value, &fields))
	sources := map[string]json.RawMessage{}
	for key, raw := range cuts {
		sources[key] = raw
	}
	delete(fields, "Cuts")
	fields["Sources"], _ = json.Marshal(sources)
	fields["Schema"], _ = json.Marshal(schema)
	raw, err := json.Marshal(fields)
	must(t, err)
	return raw
}

// TestCutStoreRefusesPreC45Ledger reopens ledgers in the layout before the
// cut store (schema 2, and the fenced schema 3), with and without a cut
// bucket: each is refused with Permission before any cut is read.
func TestCutStoreRefusesPreC45Ledger(t *testing.T) {
	for _, tc := range []struct {
		name   string
		schema int
		bucket bool
	}{{"schema 2", 2, false}, {"schema 3", 3, false}, {"schema 2 with cut bucket", 2, true}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newZQ3Rig(t, 0)
			newMutator(r, 0).run(2)
			cuts, value := diskCuts(t, r.controller.db)
			old := preC45Value(t, value, cuts, tc.schema)
			r.rewriteDisk(func(b *bolt.Bucket) error {
				if !tc.bucket {
					if err := b.DeleteBucket(cutBucket); err != nil {
						return err
					}
				}
				return b.Put([]byte("state"), old)
			})
			if err := r.reopenErr(old); !errors.Is(err, fsapi.Permission) {
				t.Fatalf("pre-c45 ledger reopened: %v", err)
			}
		})
	}
}

// TestCutStoreRefusesDamagedCuts reopens a schema-4 ledger whose cut bucket
// disagrees with its references: each is refused with Stale.
func TestCutStoreRefusesDamagedCuts(t *testing.T) {
	cases := map[string]func(t *testing.T, b *bolt.Bucket, cuts map[string][]byte) error{
		"missing bucket": func(_ *testing.T, b *bolt.Bucket, _ map[string][]byte) error { return b.DeleteBucket(cutBucket) },
		"missing cut": func(t *testing.T, b *bolt.Bucket, cuts map[string][]byte) error {
			key, _ := firstCut(t, cuts)
			return b.Bucket(cutBucket).Delete([]byte(key))
		},
		"unreferenced cut": func(t *testing.T, b *bolt.Bucket, cuts map[string][]byte) error {
			key, _ := firstCut(t, cuts)
			return b.Bucket(cutBucket).Put([]byte(digest("extra")+digest("cut")), cuts[key])
		},
		"state changed": func(t *testing.T, b *bolt.Bucket, cuts map[string][]byte) error {
			key, source := firstCut(t, cuts)
			source.State = append(source.State, 0)
			raw, _ := json.Marshal(source)
			return b.Bucket(cutBucket).Put([]byte(key), raw)
		},
		// Same length, so the reference (StateBytes) still matches: only the
		// key binding (hash of State) refuses it (durability review X2).
		"state byte flipped": func(t *testing.T, b *bolt.Bucket, cuts map[string][]byte) error {
			key, source := firstCut(t, cuts)
			source.State = slices.Clone(source.State)
			source.State[0] ^= 1
			raw, _ := json.Marshal(source)
			return b.Bucket(cutBucket).Put([]byte(key), raw)
		},
		"metadata changed": func(t *testing.T, b *bolt.Bucket, cuts map[string][]byte) error {
			key, source := firstCut(t, cuts)
			source.Applied.Sequence++
			raw, _ := json.Marshal(source)
			return b.Bucket(cutBucket).Put([]byte(key), raw)
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			r := newZQ3Rig(t, 0)
			newMutator(r, 0).run(2)
			cuts, value := diskCuts(t, r.controller.db)
			r.rewriteDisk(func(b *bolt.Bucket) error { return damage(t, b, cuts) })
			if err := r.reopenErr(value); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("damaged cuts reopened: %v", err)
			}
		})
	}
}

// TestCutStoreCountsCutsAgainstLedgerBytes checks the accounting: a save
// counts the ledger value plus every stored cut, never less than the
// pre-c45 value with the cuts inline, and refuses with NoSpace (poisoning
// the controller, writing nothing) when the value alone would fit but the
// value plus the cuts would not.
func TestCutStoreCountsCutsAgainstLedgerBytes(t *testing.T) {
	r := newZQ3Rig(t, 0)
	newMutator(r, 0).run(2)
	c := r.controller
	cuts, value := diskCuts(t, c.db)
	c.mu.Lock()
	defer c.mu.Unlock()
	counted, err := c.countedBytes()
	must(t, err)
	stored := 0
	for _, raw := range cuts {
		stored += len(raw)
	}
	if counted != len(value)+stored || stored == 0 {
		t.Fatalf("counted %d B, want value %d + cuts %d", counted, len(value), stored)
	}
	if old := preC45Value(t, value, cuts, LedgerSchema); counted < len(old) {
		t.Fatalf("counted %d B is below the pre-c45 value's %d B", counted, len(old))
	}
	c.config.Authorization.Enrollment.Bounds.LedgerBytes = counted - 1
	if err = c.save(); !errors.Is(err, fsapi.NoSpace) || !c.poisoned.Load() {
		t.Fatalf("save over LedgerBytes: %v, poisoned %v", err, c.poisoned.Load())
	}
	after, _ := diskCuts(t, c.db)
	if !maps.EqualFunc(after, cuts, func(a, b []byte) bool { return string(a) == string(b) }) {
		t.Fatal("a refused save changed the stored cuts")
	}
}

// TestCutStoreReopenCountsCutsAgainstLedgerBytes (durability review X7)
// pads a closed ledger's value with an unknown field so that the value alone
// fits LedgerBytes but the value plus its stored cuts is one byte over: the
// reopen refuses with NoSpace. (The rig's LedgerBytes is about 190 MB, so
// the case pads once; every other reopen test is the fitting side.)
func TestCutStoreReopenCountsCutsAgainstLedgerBytes(t *testing.T) {
	r := newZQ3Rig(t, 0)
	newMutator(r, 0).run(2)
	cuts, value := diskCuts(t, r.controller.db)
	stored := 0
	for _, raw := range cuts {
		stored += len(raw)
	}
	limit := r.cc.Authorization.Enrollment.Bounds.LedgerBytes
	padded := padValue(t, value, limit-stored+1)
	if len(padded) > limit || len(padded)+stored != limit+1 {
		t.Fatalf("padded value %d B + cuts %d B against %d", len(padded), stored, limit)
	}
	r.rewriteDisk(func(b *bolt.Bucket) error { return b.Put([]byte("state"), padded) })
	if err := r.reopenErr(padded); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("value %d B + cuts %d B against %d: reopen %v", len(padded), stored, limit, err)
	}
}

// padValue adds an unknown string field to the JSON object value so that it
// encodes to exactly size bytes.
func padValue(t *testing.T, value []byte, size int) []byte {
	t.Helper()
	head, tail := `{"Pad":"`, `",`
	fill := size - (len(value) - 1) - len(head) - len(tail)
	if fill < 0 {
		t.Fatalf("value %d B does not fit %d B", len(value), size)
	}
	return []byte(head + strings.Repeat("p", fill) + tail + string(value[1:]))
}

// TestRestartDigestCoversCuts suspends a controller and checks that
// CheckCut accepts its exact ledger value and refuses one whose retained
// cuts differ in any field, or in number: the digest covers the cuts
// although they are stored outside the value.
func TestRestartDigestCoversCuts(t *testing.T) {
	r := newZQ3Rig(t, 0)
	c := r.controller
	c.mu.Lock()
	state, sources := c.state, maps.Clone(c.state.Sources)
	c.mu.Unlock()
	restart, err := c.SuspendRestart(t.Context())
	must(t, err)
	state.Sources = sources
	raw, err := encodeLedger(state)
	must(t, err)
	must(t, restart.CheckCut(raw))
	key := slices.Sorted(maps.Keys(sources))[0]
	one := func(change func(*fsservice.ControlledViewSource)) map[string]fsservice.ControlledViewSource {
		s := sources[key]
		s.State = slices.Clone(s.State)
		change(&s)
		return map[string]fsservice.ControlledViewSource{key: s}
	}
	for name, altered := range map[string]map[string]fsservice.ControlledViewSource{
		"applied":    one(func(s *fsservice.ControlledViewSource) { s.Applied.Sequence++ }),
		"through":    one(func(s *fsservice.ControlledViewSource) { s.Through.Position.Sequence++ }),
		"visibility": one(func(s *fsservice.ControlledViewSource) { s.Visibility[0] ^= 1 }),
		"journal":    one(func(s *fsservice.ControlledViewSource) { s.Journal.Incarnation[0] ^= 1 }),
		"state":      one(func(s *fsservice.ControlledViewSource) { s.State = append(s.State, 1) }),
		"removed":    {},
		"added":      {key: sources[key], digest("x") + digest("y"): sources[key]},
	} {
		state.Sources = altered
		value, err := encodeLedger(state)
		must(t, err)
		if err = restart.CheckCut(value); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("%s: CheckCut accepted an altered cut: %v", name, err)
		}
	}
}

// TestSuspendRestartComparesStoredCuts changes a retained cut's State in
// memory without changing its key or reference, so the ledger value still
// matches the disk: SuspendRestart must still refuse, because the stored
// cut is no longer the one the controller holds.
func TestSuspendRestartComparesStoredCuts(t *testing.T) {
	r := newZQ3Rig(t, 0)
	c := r.controller
	c.mu.Lock()
	for key, source := range c.state.Sources {
		source.State = slices.Clone(source.State)
		source.State[len(source.State)-1] ^= 1
		c.state.Sources[key] = source
	}
	c.mu.Unlock()
	if _, err := c.SuspendRestart(t.Context()); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("SuspendRestart accepted a cut that differs from the stored one: %v", err)
	}
}

// TestSuspendRestartRefusesExtraStoredCut stores one more cut on disk than
// the controller holds, under a key nothing names (durability review X16):
// SuspendRestart refuses before suspending, so the extra cut is never
// carried into a restart, and LedgerEvidence no longer Matches (X6).
func TestSuspendRestartRefusesExtraStoredCut(t *testing.T) {
	r := newZQ3Rig(t, 0)
	c := r.controller
	before, err := c.LedgerEvidence(t.Context())
	must(t, err)
	cuts, _ := diskCuts(t, c.db)
	key, _ := firstCut(t, cuts)
	must(t, c.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(version)).Bucket(cutBucket).Put([]byte(digest("extra")+digest("cut")), cuts[key])
	}))
	after, err := c.LedgerEvidence(t.Context())
	must(t, err)
	if !before.Matches || after.Matches {
		t.Fatalf("evidence Matches %v before, %v with an extra stored cut", before.Matches, after.Matches)
	}
	if _, err := c.SuspendRestart(t.Context()); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("SuspendRestart accepted an extra stored cut: %v", err)
	}
}

// TestLedgerEvidenceMatchesCoversCutLengths changes the length of one
// stored cut on disk under an open controller (durability review X6):
// LedgerEvidence's Matches turns false, and Bytes counts the stored cut.
func TestLedgerEvidenceMatchesCoversCutLengths(t *testing.T) {
	r := newZQ3Rig(t, 0)
	c := r.controller
	before, err := c.LedgerEvidence(t.Context())
	must(t, err)
	cuts, _ := diskCuts(t, c.db)
	key, _ := firstCut(t, cuts)
	must(t, c.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(version)).Bucket(cutBucket).Put([]byte(key), append(slices.Clone(cuts[key]), ' '))
	}))
	after, err := c.LedgerEvidence(t.Context())
	must(t, err)
	if !before.Matches || after.Matches || after.Bytes != before.Bytes+1 {
		t.Fatalf("evidence before %+v, after a grown cut %+v", before, after)
	}
}

// TestRestartRefusesAlteredStoredCut suspends a controller, alters its
// stored cut on disk and reopens it with current source restoration, as
// Restart.Reopen does, with recovery granted for exactly the suspended
// value (the restart digest). A cut changed alone is refused when it is
// loaded; a cut changed together with its reference passes loading but not
// the restart: the reopened ledger value differs, so CheckCut refuses it.
// The unaltered ledger reopens.
func TestRestartRefusesAlteredStoredCut(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reference bool
	}{{"unaltered", false}, {"cut only", false}, {"cut and reference", true}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newZQ3Rig(t, 0)
			restart, err := r.controller.SuspendRestart(t.Context())
			must(t, err)
			cuts, value := r.closedDiskCuts()
			if tc.name != "unaltered" {
				value = alterStoredCut(t, r, cuts, value, tc.reference)
			}
			r.facts.mu.Lock()
			r.facts.recovery = restart.digest
			r.facts.mu.Unlock()
			config := r.cc
			config.RestoreCurrentSources = true
			reopened, err := New(t.Context(), config)
			if tc.name == "unaltered" {
				must(t, err)
				must(t, reopened.Close())
				return
			}
			// A cut changed alone fails loadCuts (Stale). With its reference
			// it loads, and the primitive facts' recovery hash (the restart
			// digest) refuses the different value (Unavailable).
			if want := map[bool]error{false: fsapi.Stale, true: fsapi.Unavailable}[tc.reference]; !errors.Is(err, want) {
				t.Fatalf("a ledger with an altered cut reopened: %v, want %v", err, want)
			}
			if tc.reference {
				if err = restart.CheckCut(value); !errors.Is(err, fsapi.Stale) {
					t.Fatalf("CheckCut accepted the altered ledger: %v", err)
				}
			}
		})
	}
}

// alterStoredCut changes the Applied position of one stored cut on disk
// and, with reference, its reference in the ledger value too; it returns
// the value on disk afterwards. The controller is closed already.
func alterStoredCut(t *testing.T, r *rig, cuts map[string][]byte, value []byte, reference bool) []byte {
	t.Helper()
	key, source := firstCut(t, cuts)
	source.Applied.Sequence++
	raw, err := json.Marshal(source)
	must(t, err)
	if reference {
		var fields map[string]json.RawMessage
		must(t, json.Unmarshal(value, &fields))
		var refs map[string]cutRef
		must(t, json.Unmarshal(fields["Cuts"], &refs))
		refs[key] = refOf(source)
		fields["Cuts"], err = json.Marshal(refs)
		must(t, err)
		value, err = json.Marshal(fields)
		must(t, err)
	}
	db, err := bolt.Open(r.ledgerFile(), 0600, nil)
	must(t, err)
	must(t, db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(version))
		if err := b.Bucket(cutBucket).Put([]byte(key), raw); err != nil {
			return err
		}
		return b.Put([]byte("state"), value)
	}))
	must(t, db.Close())
	return value
}
