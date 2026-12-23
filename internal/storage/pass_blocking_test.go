package storage

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/index"
)

// TestPassBlockingIsToldFirst (task mc5): each of the pass's three ways to block the store
// says so while the store still serves.
func TestPassBlockingIsToldFirst(t *testing.T) {
	for name, damage := range map[string]func(*testing.T) *fixture{
		"payload": func(t *testing.T) *fixture {
			f, ids := passFixture(t, "os")
			f.corruptPayload(ids[1], 300<<10, []byte{0xff})
			return f
		},
		"index record": func(t *testing.T) *fixture {
			f, ids := passFixture(t, "simulator")
			f.store.idx.(*index.Model).Corrupt(index.Sum, sumKey(ids[2], 1))
			return f
		},
		"catalog": func(t *testing.T) *fixture {
			f, _ := passFixture(t, "simulator")
			commitAll(t, f)
			behindRecord(f.store, index.Entries, index.NameKey(f.config.Root.Allocation, "ghost"),
				index.EncodeEntry(index.EntryRecord{Revision: 1, Target: objectID(2)}))
			return f
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := damage(t)
			calls, o := 0, quick
			o.Blocking = func(reason string) {
				calls++
				_, err := f.store.Totals(t.Context())
				if reason == "" || err != nil || f.store.PassStatus().Blocked != "" {
					t.Errorf("told %q too late: %v", reason, err)
				}
			}
			if _, err := f.store.VerifyPass(t.Context(), o); !errors.Is(err, ErrBlocked) {
				t.Fatal("fixture:", err)
			}
			if calls != 1 {
				t.Errorf("told %d times", calls)
			}
		})
	}
}
