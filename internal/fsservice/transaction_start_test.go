package fsservice

import (
	"errors"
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

// startAtEnd is checkpointAtEnd with a checkpoint that a recovery can start at.
func startAtEnd(t *testing.T, f *txFixture) (TransactionRecovery, *origintxn.Start) {
	t.Helper()
	f.idle()
	f.down()
	next, in := f.recovery(uid(6), uid(8))
	v := checkpointEvidence(t, f, &in)
	h, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	in.Offered = atAuthority(slices.Clone(h.Images()), v.Authority)
	digests, err := StartImages(in.Offered, in.Limits, in.MaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := h.recovered.StartFacts(v.Cut, digests)
	if err != nil {
		t.Fatal(err)
	}
	m := look5cCheckpoint(h.Baseline()).Manifest
	cp, err := closure.CaptureMixed(v, closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers}, facts)
	if err != nil {
		t.Fatal(err)
	}
	in.Evidence.Checkpoint = &cp
	if _, err := RecoverTransactions(t.Context(), in); err != nil {
		t.Fatalf("the proof: %v", err)
	}
	d, err := record.MixedClosureCheckpointDigest(cp)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.start(next, h); err != nil {
		t.Fatal(err)
	}
	f.resumed()
	return in, &origintxn.Start{Checkpoint: cp, Digest: d}
}

// from is in that begins at the start of proof, with nothing left of the authorities below.
func from(in, proof TransactionRecovery, s *origintxn.Start) TransactionRecovery {
	in.Evidence.Start, in.Images = s, proof.Offered
	below := proof.Evidence.Successor.Volumes[0].Epoch
	in.Evidence.Journals = slices.Clone(in.Evidence.Journals)
	for i, j := range in.Evidence.Journals {
		in.Evidence.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			return err != nil || ref.Stream.Epoch < below
		})
	}
	old := func(h record.Hash) bool {
		return slices.ContainsFunc(proof.Evidence.Predecessors, func(a record.NormalAuthority) bool {
			x, err := record.NormalAuthorityHash(a)
			return err != nil || x == h
		})
	}
	in.Evidence.Equivalents = slices.DeleteFunc(slices.Clone(in.Evidence.Equivalents), func(x origintxn.Equivalent) bool { return old(x.Authority) })
	in.Evidence.Witnesses = slices.DeleteFunc(slices.Clone(in.Evidence.Witnesses), func(x origintxn.Witness) bool { return old(x.Authority) })
	return in
}

// withoutReceipts is what a reader can see of the images. The receipt of an operation below
// the start keeps the epoch of the successor that it was proven for.
func withoutReceipts(images []storage.Snapshot) []storage.Snapshot {
	images = slices.Clone(images)
	for i := range images {
		images[i].Image.Receipts = nil
	}
	return images
}

// The images of a start and what came behind it are those of the full replay; a service
// starts from them and still answers a request of below the start, and the next start is
// proven from this one.
func TestServiceStartsAtACheckpoint(t *testing.T) {
	f := openTx(t, nil, nil)
	request := func(number uint64, name string) fsapi.ExecuteRequest {
		return f.request(number, fsapi.Link, one("d/f"), two(name), txconformance.User, nil)
	}
	link := func(number uint64, name string) fsapi.TransactionOutcome {
		t.Helper()
		got := wait(t, f.Execute(request(number, name)))
		if got.State != fsapi.Committed {
			t.Fatalf("link %d: %+v", number, got)
		}
		return got
	}
	first := link(1, "first")
	firstProof, firstStart := startAtEnd(t, f)

	// The immediate successor: not a byte differs, receipts included.
	full := firstProof
	full.Evidence.Checkpoint, full.Offered = nil, nil
	want, err := RecoverTransactions(t.Context(), full)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RecoverTransactions(t.Context(), from(full, firstProof, firstStart))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Images(), want.Images()) || got.Baseline() != want.Baseline() || got.Generation() != want.Generation() {
		t.Fatal("the immediate successor differs from the full replay")
	}

	link(2, "second")
	secondProof, secondStart := startAtEnd(t, f)

	// The second start, proven from the first one.
	chained := from(secondProof, firstProof, firstStart)
	chainedImages := chained
	chainedImages.Evidence.Checkpoint, chainedImages.Offered = nil, nil
	h, err := RecoverTransactions(t.Context(), chainedImages)
	if err != nil {
		t.Fatal(err)
	}
	last := chained.Evidence.Predecessors[len(chained.Evidence.Predecessors)-1]
	chained.Offered = atAuthority(slices.Clone(h.Images()), last)
	digests, err := StartImages(chained.Offered, chained.Limits, chained.MaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	c := *secondProof.Evidence.Checkpoint
	facts, err := h.recovered.StartFacts(c.Manifest.Cut, digests)
	if err != nil {
		t.Fatal(err)
	}
	c.Mixed = facts
	chained.Evidence.Checkpoint = &c
	if _, err := RecoverTransactions(t.Context(), chained); err != nil {
		t.Fatalf("a start proven from an earlier one: %v", err)
	}

	link(3, "third")
	f.idle()
	f.down()
	next, in := f.recovery(uid(6), uid(8))
	if want, err = RecoverTransactions(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	for name, x := range map[string]TransactionRecovery{"first": from(in, firstProof, firstStart), "second": from(in, secondProof, secondStart)} {
		got, err := RecoverTransactions(t.Context(), x)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(withoutReceipts(got.Images()), withoutReceipts(want.Images())) || got.Baseline() != want.Baseline() || got.Generation() != want.Generation() {
			t.Fatalf("from the %s start: another state than the full replay", name)
		}
	}

	bad := from(in, secondProof, secondStart)
	for name, images := range map[string][]storage.Snapshot{
		"of the first start":                        firstProof.Offered,
		"of the first start, at the second's epoch": atAuthority(slices.Clone(firstProof.Offered), in.Evidence.Predecessors[1]),
		"of the first baseline":                     in.Images,
	} {
		bad.Images = images
		if _, err := RecoverTransactions(t.Context(), bad); !errors.Is(err, fsapi.Stale) {
			t.Errorf("images %s: %v", name, err)
		}
	}
	proof := secondProof
	proof.Offered = nil
	if _, err := RecoverTransactions(t.Context(), proof); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("a proof without the images: %v", err)
	}
	inside := from(in, secondProof, secondStart)
	s := *inside.Evidence.Start
	s.Checkpoint.Mixed.Version, s.Checkpoint.Mixed.Inside = 3, &record.MixedInside{}
	inside.Evidence.Start = &s
	if _, err := RecoverTransactions(t.Context(), inside); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("a start inside an authority: %v", err)
	}
	other := *secondProof.Evidence.Checkpoint
	start := *other.Mixed.Start
	start.Images = slices.Clone(start.Images)
	start.Images[0].SHA256[0] ^= 1
	other.Mixed.Start = &start
	proof.Offered, proof.Evidence.Checkpoint = secondProof.Offered, &other
	if _, err := RecoverTransactions(t.Context(), proof); !errors.Is(err, fsapi.Stale) {
		t.Errorf("a proof with other digests: %v", err)
	}

	if h, err = RecoverTransactions(t.Context(), from(in, secondProof, secondStart)); err != nil {
		t.Fatal(err)
	}
	if err := f.start(next, h); err != nil {
		t.Fatal(err)
	}
	f.resumed()
	if again := wait(t, f.Execute(request(1, "first"))); !reflect.DeepEqual(again, first) {
		t.Fatalf("the repeated first request: %+v, was %+v", again, first)
	}
	link(4, "fourth")
}
