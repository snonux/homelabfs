package fsservice

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/txconformance"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A node keeps each start that it proves, over two authorities, and begins with the next one, and
// with a recovery, at what comes back from its disk. With nothing left below, each recovery has the
// state of the full replay. The first start of the second authority names the last one of the first.
func TestStartsOfAServiceAreKept(t *testing.T) {
	disk, err := vfs.NewSimulator(vfs.Config{Seed: 1, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	f := openTx(t, nil, nil)
	link := func(number uint64, name string) {
		t.Helper()
		if got := wait(t, f.Execute(f.request(number, fsapi.Link, one("d/f"), two(name), txconformance.User, nil))); got.State != fsapi.Committed {
			t.Fatalf("link %d: %+v", number, got)
		}
	}
	link(1, "first")
	link(2, "second")
	at := 0 // the authority that the last start is inside of
	var sealed []origintxn.Witness
	for life := range 2 {
		f.idle()
		f.down()
		next, in := f.recovery(uid(6), uid(8))
		copy(in.Evidence.Witnesses, sealed)
		v := checkpointEvidence(t, f, &in)
		sealed = slices.Clone(in.Evidence.Witnesses)
		want, err := RecoverTransactions(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		// kept is in from the last start as it comes from the disk, or in itself.
		kept := func(in TransactionRecovery, use func(*keepstore.Starts) error) (TransactionRecovery, bool) {
			t.Helper()
			disk.Crash()
			s, err := keepstore.OpenStarts(t.Context(), disk, "starts", keepstore.StartLimits{Images: in.Limits})
			if err != nil {
				t.Fatal(err)
			}
			if use != nil {
				err = use(s)
			}
			start, images, ok, errL := s.Load(t.Context())
			if err := errors.Join(err, errL, s.Close()); err != nil {
				t.Fatal(err)
			}
			if !ok {
				return in, false
			}
			return behindStart(t, in, at, start, images), true
		}
		ran, made := whileItRan(t, in, v), 0
		for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
			p, ok := placeOf(t, v, k)
			if !ok {
				t.Fatalf("no slot %d", k)
			}
			from, any := kept(ran, nil)
			if any && at == life {
				for i := range p.Sources {
					for _, s := range from.Evidence.Start.Checkpoint.Manifest.Sources {
						if s.Stream == p.Sources[i].Stream {
							p.Sources[i].Anchor = max(s.Through, 1)
						}
					}
				}
			}
			s, images, err := startInside(t, from, v, p)
			if errors.Is(err, fsapi.Unsupported) {
				continue
			} else if err != nil {
				t.Fatal(err)
			}
			if any && at != life {
				s = goesBehind(t, from, p, s)
			}
			at, made = life, made+1
			bare, _ := kept(in, func(x *keepstore.Starts) error { return x.Keep(t.Context(), *s, images) })
			got, err := RecoverTransactions(t.Context(), bare)
			if err != nil {
				t.Fatalf("life %d slot %d: %v", life, k, err)
			}
			if !reflect.DeepEqual(withoutReceipts(got.Images()), withoutReceipts(want.Images())) || got.Baseline() != want.Baseline() || got.Generation() != want.Generation() {
				t.Fatalf("life %d slot %d: another state than the full replay", life, k)
			}
		}
		if made < 2 {
			t.Fatalf("life %d: %d starts", life, made)
		}
		if life == 0 {
			if err := f.start(next, want); err != nil {
				t.Fatal(err)
			}
			f.resumed()
			link(3, "third")
		}
	}
}

// goesBehind is s, which is in a later authority than the start that ran begins at, with that start as
// its predecessor, proven again.
func goesBehind(t *testing.T, ran TransactionRecovery, p origintxn.Prefix, s *origintxn.Start) *origintxn.Start {
	t.Helper()
	x, err := RecoverTransactionPrefix(t.Context(), ran, p)
	if err != nil {
		t.Fatal(err)
	}
	cp := s.Checkpoint
	cp.Manifest.Predecessor = &ran.Evidence.Start.Digest
	if s, err = x.StartInside(cp); err != nil {
		t.Fatal(err)
	}
	return s
}
