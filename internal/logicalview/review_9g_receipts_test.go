package logicalview_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// tight9g is a view with room bytes more than its empty files, and a permanent ledger.
func tight9g(t testing.TB, room int64) *viewFixture {
	t.Helper()
	c, root, file := viewConfig(t.(*testing.T))
	c.Limits.Ledger, c.Limits.Claims, c.Limits.Versions = 128, 64, 64
	view, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	empty, _ := view.UsedBytes()
	if err := view.Close(); err != nil {
		t.Fatal(err)
	}
	c.Limits.MaxSnapshotBytes = int64(empty) + room //nolint:gosec // small
	if view, err = logicalview.New(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	return &viewFixture{config: c, view: view, root: root, file: file}
}

// state9g is all of the state of a view, with its claims in their order.
func state9g(t *testing.T, v *logicalview.Store) []byte {
	t.Helper()
	var state logicalview.RecoveryState
	if err := json.Unmarshal(recoveryBytes(t, v), &state); err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(state.Claims, func(a, b logicalview.Claim) int { return cmp.Compare(a.Stage.Slot.Serial, b.Stage.Slot.Serial) })
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Two views take the same changes and retirements. One is also asked for changes that have no room, for room for a transaction and whether it is
// half full. Both have the same state all the time. And the name of each refusal is right: what only the receipts kept out goes behind a
// retirement of all, and nothing else does.
func TestReview9gARefusalIsRightAndLeavesNothing(t *testing.T) {
	receipts, never, room := 0, 0, 0
	for seed := range uint64(60) {
		rng := rand.New(rand.NewPCG(seed, 9))
		free := int64(1500 + rng.IntN(3000))
		plain, asked := tight9g(t, free), tight9g(t, free)
		var ids []byte
		var cut record.SelectedRef
		length := 0
		for id := byte(50); id < 80; id++ {
			used, _ := asked.view.UsedBytes()
			left := asked.config.Limits.MaxSnapshotBytes - int64(used) //nolint:gosec // small
			if len(ids) > 0 && (left < 400 || rng.IntN(6) == 0) {
				// The probe: larger than what is left now, also without the receipts that already go.
				size := length + int(left) + 160*len(asked.image(t).Receipts)*rng.IntN(3)/2 + rng.IntN(300)
				s := asked.stage(t, id+100, bytes.Repeat([]byte("p"), size))
				if rng.IntN(2) == 0 {
					if errors.Is(asked.view.RoomForTransaction(), logicalview.ErrReceipts) {
						room++
						if !asked.view.HalfFull() {
							t.Fatal("no start is due for a transaction")
						}
					}
				}
				before := state9g(t, asked.view)
				_, err := asked.view.Stage(t.Context(), s)
				if err == nil {
					break // it fits, and the two views are not the same any more
				}
				if !errors.Is(err, fsapi.NoSpace) {
					t.Fatal(seed, id, err)
				}
				only := errors.Is(err, logicalview.ErrReceipts)
				if only && !asked.view.HalfFull() {
					t.Fatal("no start is due")
				}
				if !bytes.Equal(before, state9g(t, asked.view)) || !bytes.Equal(before, state9g(t, plain.view)) {
					t.Fatalf("seed %d, change %d: the refusal left something", seed, id)
				}
				plain.retire(t, cut, ids...)
				asked.retire(t, cut, ids...)
				ids = nil
				_, err = asked.view.Stage(t.Context(), s)
				if only != (err == nil) || err != nil && !errors.Is(err, fsapi.NoSpace) {
					t.Fatalf("seed %d, change %d of %d bytes: said that only receipts were in the way: %v, and behind the retirement %v", seed, id, size, only, err)
				}
				if only {
					receipts++
					break
				}
				never++
				continue
			}
			if left < 400 {
				break
			}
			length = 1 + rng.IntN(60)
			data := string(bytes.Repeat([]byte("x"), length))
			ids, cut = append(ids, id), asked.publish(t, id, data)
			if other := plain.publish(t, id, data); other != cut {
				t.Fatalf("seed %d, change %d: another cut: %+v, %+v", seed, id, other, cut)
			}
			if a, b := state9g(t, asked.view), state9g(t, plain.view); !bytes.Equal(a, b) {
				n := 0
				for ; n < min(len(a), len(b)) && a[n] == b[n]; n++ {
				}
				t.Fatalf("seed %d, change %d: the views differ: %s\n%s", seed, id, a[max(n-150, 0):min(n+100, len(a))], b[max(n-150, 0):min(n+100, len(b))])
			}
		}
	}
	t.Logf("%d refusals for receipts, %d for good, %d transactions told to wait", receipts, never, room)
	if receipts < 10 || never < 10 || room < 1 {
		t.Error("too few of a kind")
	}
}

// Asked from all sides at once.
func TestReview9gAskedAtOnce(t *testing.T) {
	f := tight9g(t, 2000)
	f.publish(t, 50, "x")
	s := f.stage(t, 51, bytes.Repeat([]byte("p"), 1700))
	done := make(chan error, 3)
	for k := range 3 {
		go func() {
			for range 300 {
				switch k {
				case 0:
					if _, err := f.view.Stage(t.Context(), s); !errors.Is(err, logicalview.ErrReceipts) {
						done <- err
						return
					}
				case 1:
					_ = f.view.RoomForTransaction()
				default:
					_ = f.view.HalfFull()
				}
			}
			done <- nil
		}()
	}
	for range 3 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

// What a refusal costs: one that only the receipts keep out projects the files a second time.
func TestReview9gTheCostOfARefusal(t *testing.T) {
	f := tight9g(t, 14000)
	for id := range 55 {
		f.publish(t, byte(60+id), "x")
	}
	for _, size := range []int{7000, 1} {
		s := f.stage(t, 200, bytes.Repeat([]byte("p"), size))
		began, n := time.Now(), 200
		if size == 1 {
			n = 1
		}
		var err error
		for range n {
			_, err = f.view.Stage(t.Context(), s)
		}
		t.Logf("%d bytes: %v each: %v", size, time.Since(began)/time.Duration(n), err)
	}
}
