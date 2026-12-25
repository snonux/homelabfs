package closurestore

// Review of T6 slice 6i-1 (18fb7058): the right that a publication holds. "Shows" in a name: it
// passes while its finding is open. See REVIEW-ad5-t6-4.md, part 15.

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Whatever step of a publication fails, before or after its effect: a permit that was given is
// given back exactly once, nothing touches the disk before that but the rename and its sync (and
// the removal of a spool), and nothing at all touches it afterwards.
func TestReviewT66i1TheRightIsGivenBackOnce(t *testing.T) {
	asked, ends := 0, map[string]int{}
	for _, lost := range []bool{false, true} {
		for k := 0; ; k++ {
			f, _, _ := healingFixture(t, vfs.Config{}, "pointer")
			f.append(6)
			base, err := f.s.Put(t.Context(), []byte("third"))
			if err != nil {
				t.Fatal(err)
			}
			m, held, gave, n, failed := f.manifest(base, nil), 0, 0, 0, ""
			hook := func(op string) error {
				if held == 1 && gave == 0 && op != "rename" && op != "syncdir" {
					t.Errorf("%s under the right", op)
				}
				if gave != 0 {
					t.Errorf("%s behind the right", op)
				}
				if n++; n-1 == k {
					failed = op
					return errInjected
				}
				return nil
			}
			if lost {
				f.w.after = hook
			} else {
				f.w.step = hook
			}
			_, err = f.s.Publish(t.Context(), m, func() (func(), error) { held++; return func() { gave++ }, nil })
			f.w.step, f.w.after = nil, nil
			if held != gave || held > 1 || failed == "" && (held != 1 || err != nil) {
				t.Fatalf("step %d (%s): taken %d times, given back %d times: %v", k, failed, held, gave, err)
			}
			if asked += held; held == 1 && failed != "" {
				ends[failed]++
				if !errors.Is(err, ErrUncertain) {
					t.Fatalf("step %d (%s): %v", k, failed, err)
				}
			}
			if failed == "" {
				// The current one again moves nothing and asks nobody.
				if _, err := f.s.Publish(t.Context(), m, func() (func(), error) { return nil, errInjected }); err != nil {
					t.Fatal(err)
				}
				break
			}
		}
	}
	if ends["rename"] != 2 || ends["syncdir"] != 2 {
		t.Fatalf("failures under the right: %v, %d asked", ends, asked)
	}
}

// Finding 72: a pointer whose rename took effect and whose sync failed is under no right any more.
// The next open of this launch makes it durable and takes it as current. So the pointer can still
// become durable after Drain, if the stop falls between the look before the open and the open.
func TestReviewT66i1ShowsAPointerThatAnOpenMakesDurable(t *testing.T) {
	for _, open := range []bool{false, true} {
		f, _, _ := healingFixture(t, vfs.Config{NamespaceLoss: vfs.Lose, DataLoss: vfs.Lose}, "pointer")
		before := f.files()[pointerName]
		f.failPointer(true)
		moved, known := f.files()[pointerName], f.s.Known()
		if moved == before {
			t.Fatal("not moved")
		}
		if open {
			if err := f.heals(known, nil); err != nil {
				t.Fatal(err)
			}
			if c, ok, err := f.s.Current(); err != nil || !ok || c.Digest != known.next.Digest || c.Digest == (record.Hash{}) {
				t.Fatal("not current:", err)
			}
		}
		f.w.Crash()
		if durable := f.files()[pointerName] == moved; durable != open {
			t.Fatalf("opened %v: durable %v", open, durable)
		}
	}
}
