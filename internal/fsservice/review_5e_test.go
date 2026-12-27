package fsservice

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// stored is what comes back of images that were written down as bytes.
func stored(t *testing.T, in TransactionRecovery) []storage.Snapshot {
	t.Helper()
	out := slices.Clone(in.Offered)
	for i, s := range out {
		raw, err := storage.EncodeImage(s.Image, in.Limits)
		if err != nil {
			t.Fatal(err)
		}
		if out[i].Image, err = storage.DecodeImage(raw, in.Limits); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func ids(images []storage.Snapshot) (out []fsapi.UUID) {
	for _, s := range images {
		for _, r := range s.Image.Receipts {
			out = append(out, r.ID)
		}
	}
	return out
}

// Review of slice 5e: random renames, links and retirements over services that each begin at
// the start before, whose images were read back from bytes. Each start is proven from the one
// before it only. Compared with the full replay, nothing but the epochs of receipts differs,
// and no answer changes.
func TestReview5eServicesOfStartsInARow(t *testing.T) {
	for seed := range uint64(3) {
		rng := rand.New(rand.NewPCG(seed, 7)) //nolint:gosec // a seeded history
		f := openTx(t, nil, nil)
		answers, requests := map[uint64]fsapi.TransactionOutcome{}, map[uint64]fsapi.ExecuteRequest{}
		var proof TransactionRecovery
		var start *origintxn.Start
		number, floor := uint64(0), uint64(0)
		for link := range 4 {
			for range 3 {
				number++
				requests[number] = f.script(rng, number)
				if number == 1 { // a symlink: its text goes through the stored images
					requests[number] = f.request(number, fsapi.Rename, one("d/s"), two("s"), txconformance.User, nil)
				}
				answers[number] = wait(t, f.Execute(requests[number]))
			}
			if rng.IntN(2) == 0 {
				floor = number - 2
				f.wantSession("retired", wait(t, f.retire(floor, false)), fsapi.SessionReady, floor, 0)
			}
			f.idle()
			f.down()
			next, full := f.recovery(uid(6), uid(8))
			v := checkpointEvidence(t, f, &full)
			want, err := RecoverTransactions(t.Context(), full)
			if err != nil {
				t.Fatal(err)
			}
			in, got := full, want
			if start != nil {
				in = from(full, proof, start)
				in.Images = stored(t, proof)
				if got, err = RecoverTransactions(t.Context(), in); err != nil {
					t.Fatalf("seed %d, link %d: %v", seed, link, err)
				}
				if !reflect.DeepEqual(withoutReceipts(got.Images()), withoutReceipts(want.Images())) || !slices.Equal(ids(got.Images()), ids(want.Images())) ||
					got.Baseline() != want.Baseline() || got.Generation() != want.Generation() {
					t.Fatalf("seed %d, link %d: another state than the full replay", seed, link)
				}
			}
			in.Offered = atAuthority(slices.Clone(got.Images()), v.Authority)
			digests, err := StartImages(in.Offered, in.Limits, in.MaxBytes)
			if err != nil {
				t.Fatal(err)
			}
			facts, err := got.recovered.StartFacts(v.Cut, digests)
			if err != nil {
				t.Fatal(err)
			}
			m := look5cCheckpoint(got.Baseline()).Manifest
			cp, err := closure.CaptureMixed(v, closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers}, facts)
			if err != nil {
				t.Fatal(err)
			}
			in.Evidence.Checkpoint = &cp
			in.Offered = stored(t, in)
			if _, err := RecoverTransactions(t.Context(), in); err != nil {
				t.Fatalf("seed %d, link %d: the proof: %v", seed, link, err)
			}
			d, err := record.MixedClosureCheckpointDigest(cp)
			if err != nil {
				t.Fatal(err)
			}
			proof, start = in, &origintxn.Start{Checkpoint: cp, Digest: d}
			if err := f.start(next, got); err != nil {
				t.Fatal(err)
			}
			f.resumed()
			for n := uint64(1); n <= number; n++ {
				out := wait(t, f.Execute(requests[n]))
				if n <= floor {
					if out.State != fsapi.RetiredID {
						t.Fatalf("seed %d: retired request %d: %+v", seed, n, out)
					}
				} else if answers[n].Claimed && !reflect.DeepEqual(out, answers[n]) {
					t.Fatalf("seed %d: the answer of %d is %+v, was %+v", seed, n, out, answers[n])
				}
			}
		}
	}
}

// Review of slice 5e: a start and archives together. The start's authority is not read, the
// one behind it is read from its archive and its journal, and its checkpoint is proven.
func TestReview5eAStartWithArchivesBehindIt(t *testing.T) {
	f := openTx(t, nil, nil)
	first := f.request(7, fsapi.Link, one("d/f"), two("first"), txconformance.User, nil)
	if got := wait(t, f.Execute(first)); got.State != fsapi.Committed {
		t.Fatal(got)
	}
	proof, start := startAtEnd(t, f)
	full, stream, i := replayJournalOf(t, f)
	in := from(full, proof, start)
	bare := in
	bare.Evidence.Checkpoint, bare.Evidence.Archives, bare.Evidence.ArchiveThrough = nil, nil, nil
	want, err := RecoverTransactions(t.Context(), bare)
	if err != nil {
		t.Fatal(err)
	}
	in.Offered = atAuthority(slices.Clone(want.Images()), in.Evidence.Predecessors[1])
	digests, err := StartImages(in.Offered, in.Limits, in.MaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	c := *full.Evidence.Checkpoint
	if c.Mixed, err = want.recovered.StartFacts(c.Manifest.Cut, digests); err != nil {
		t.Fatal(err)
	}
	in.Evidence.Checkpoint, in.Evidence.ReplayArchive = &c, true
	through := int(in.Evidence.ArchiveThrough[stream])
	in.Evidence.Journals[i].Frames = in.Evidence.Journals[i].Frames[through:]
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Baseline() != want.Baseline() || !reflect.DeepEqual(got.Images(), want.Images()) {
		t.Fatal("another history than from the whole journal")
	}
	in.Evidence.Journals[i].Frames = in.Evidence.Journals[i].Frames[1:]
	requireArchiveRefusal(t, in)
}
