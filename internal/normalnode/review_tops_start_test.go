package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// declined is a create of A's own that took a slot and that its origin declined. It has the next ID of A's row.
func (w *reviewNamelessWorld) declined(name string) record.UUID {
	w.t.Helper()
	w.n++
	w.a.handsOver.Store(false)
	defer w.a.handsOver.Store(true)
	q, p := w.net.b.claim(roleA, name)
	id, err := w.rows[roleA].next()
	if err != nil {
		w.t.Fatal(err)
	}
	q.Operation, p.Allocation.Allocation, p.Command.Parent = id, id, w.image().Root
	w.net.b.claims[id] = q
	q.Document.Internal.Intent = createIntent(p)
	cl, before := w.closure(), len(w.a.grants)
	err = cl.sequence(w.t.Context(), func(ctx context.Context) error {
		if err := cl.machine.Submit(sequencer.Request{Wire: q, Launch: w.nodes[roleA].launch, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation}); err != nil {
			return err
		}
		_, err := cl.pump(ctx, id)
		return err
	})
	if err != nil || len(w.a.grants) != before+1 {
		w.t.Fatalf("no grant: %v", err)
	}
	grant := w.a.grants[before]
	if err := w.net.b.bind(roleA, grant); err != nil {
		w.t.Fatal(err)
	}
	o, err := w.nodes[roleA].r.Origin()
	if err != nil {
		w.t.Fatal(err)
	}
	_, _ = o.Cancel(w.t.Context(), id)
	if err := o.HandleGrant(w.t.Context(), grant); err != nil {
		w.t.Fatal(err)
	}
	w.net.settle()
	if s, _ := w.toldAt(roleA, id); !s.NoEffect {
		w.t.Fatalf("not declined: %+v", s)
	}
	return id
}

// Every slot that gives a start gives it with the same operations and the same images, from the first baseline or from any start that is
// kept, with declined writes right before, at and behind the cuts, over a takeover.
func TestReviewTopsTheTableIsTheSameFromEachBeginning(t *testing.T) {
	w := newReviewTopsWorld(t, 2360, 64)
	w.creates(roleC, "a")
	compared, across := 0, 0
	var bases []record.Hash // of the starts of this authority and of the last one before
	for life := range 2 {
		for i := range 2 {
			w.creates(roleA, fmt.Sprintf("a%d%d", life, i))
			w.declined(fmt.Sprintf("x%d%d", life, i))
			w.creates(roleC, fmt.Sprintf("c%d%d", life, i))
			w.declined(fmt.Sprintf("y%d%d", life, i))
			if ok, _ := w.transact(fsapi.Rename, []string{"a"}, []string{"a"}); !ok {
				t.Log("no transaction")
			}
			w.declined(fmt.Sprintf("z%d%d", life, i))
			for _, p := range w.p[:1] {
				hash, err := record.NormalAuthorityHash(w.authority)
				if err != nil {
					t.Fatal(err)
				}
				type made struct {
					ops    record.MixedOperations
					images []record.MixedImage
				}
				at := map[uint64]made{}
				beginnings := bases
				if life == 0 {
					beginnings = append([]record.Hash{{}}, bases...)
				}
				for _, base := range beginnings {
					var in fsservice.TransactionRecovery
					if in, _, err = p.evidence(t.Context(), w.authority, hash, base, 0); err != nil {
						t.Fatalf("life %d, base %x: %v", life, base[:4], err)
					}
					below := uint64(0)
					if s := in.Evidence.Start; s != nil && s.Checkpoint.Manifest.Authority == hash {
						below = s.Checkpoint.Manifest.Cut.Slot.Serial
					}
					for k := below + 1; k <= newestSlot(in.Evidence.Journals, hash); k++ {
						s, _, err := startproof.Make(t.Context(), in, k)
						if errors.Is(err, startproof.ErrNoPlace) {
							continue
						} else if err != nil {
							t.Fatalf("life %d, base %x, slot %d: %v", life, base[:4], k, err)
						}
						m := s.Checkpoint.Mixed.Start
						if was, ok := at[k]; ok {
							compared++
							if was.ops != m.Operations || fmt.Sprint(was.images) != fmt.Sprint(m.Images) {
								t.Fatalf("life %d, slot %d: from base %x the start has %+v, and before %+v", life, k, base[:4], m, was)
							}
						}
						at[k] = made{m.Operations, m.Images}
					}
				}
			}
			m := w.start()
			w.oneOfEachRow(m.Digest)
			w.agree(m, i)
			bases = append(bases, m.Digest)
		}
		w.cut(true)
		got, err := w.recovered(tries)
		if err != nil {
			t.Fatal(err)
		}
		full := w.allOf()
		sameHistory(t, "from the starts and from all", got, full)
		one, two := got.history.Used(), full.history.Used()
		if len(one) != len(two) || len(one) != 2*(life+1) {
			t.Fatalf("life %d: %x and %x", life, one, two)
		}
		for i := range one {
			if !bytes.Equal(one[i][:], two[i][:]) {
				t.Fatalf("life %d: %x and %x", life, one, two)
			}
		}
		across++
		look5cOn(w.powerWorld)
		if !w.begin() {
			t.Fatal("dark")
		}
		w.launched()
		bases = bases[len(bases)-1:]
	}
	t.Logf("%d starts compared, %d takeovers", compared, across)
	if compared == 0 {
		t.Error("nothing was compared")
	}
}
