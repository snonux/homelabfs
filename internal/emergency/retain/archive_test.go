package retain

import (
	"context"
	"errors"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestE04ArchiveVerifies(t *testing.T) {
	f := newArchiveFixture(t, 8)
	v, err := VerifyArchive(context.Background(), profile(), f.set(t), need(), f.dest)
	if err != nil {
		t.Fatalf("complete archive: %v", err)
	}
	if !v.Independent || len(v.Obligations) != 2 || v.Through[stream(volA)] != 8 || v.Through[stream(volB)] != 8 {
		t.Fatalf("verified %+v", v)
	}
	if f.dest.opens != 3 {
		t.Fatalf("every retrieval file must be reread, opened %d", f.dest.opens)
	}
}

type archiveCase struct {
	name   string
	mutate func(f *archiveFixture, p *Profile, n *Need)
}

// TestE04ArchiveNegative: every incomplete, partial or failed recovery set
// is refused with ErrArchive.
func TestE04ArchiveNegative(t *testing.T) {
	for _, tc := range archiveNegativeCases() {
		t.Run(tc.name, func(t *testing.T) {
			f := newArchiveFixture(t, 8)
			p, n := profile(), need()
			tc.mutate(f, &p, &n)
			_, err := VerifyArchive(context.Background(), p, f.set(t), n, f.dest)
			if !errors.Is(err, ErrArchive) {
				t.Fatalf("want ErrArchive, got %v", err)
			}
		})
	}
}

// archiveNegativeCases are incomplete, partial or failed recovery sets.
func archiveNegativeCases() []archiveCase {
	return []archiveCase{
		{"no archive profile", func(_ *archiveFixture, p *Profile, _ *Need) { p.Configured = false }},
		{"other destination", func(_ *archiveFixture, p *Profile, _ *Need) { p.Destination = fill(0xdd) }},
		{"other binding", func(_ *archiveFixture, p *Profile, _ *Need) { p.Binding = hash(0xdc) }},
		{"other plan", func(_ *archiveFixture, p *Profile, _ *Need) { p.Plan.SHA256 = hash(0xa3) }},
		{"same disk unbudgeted", func(_ *archiveFixture, p *Profile, _ *Need) { p.Independent = false }},
		{"retrieval over budget", func(_ *archiveFixture, p *Profile, _ *Need) { p.Budget.ArchiveBytes = 10 }},
		{"failed retrieval", func(f *archiveFixture, _ *Profile, _ *Need) { f.dest.failOpen = true }},
		{"partial retrieval", func(f *archiveFixture, _ *Profile, _ *Need) { f.dest.truncated = true }},
		{"corrupt bytes", func(f *archiveFixture, _ *Profile, _ *Need) { f.dest.files[fill(0x5b)] = []byte("frames of X") }},
		{"hold released", func(f *archiveFixture, _ *Profile, _ *Need) { f.dest.holds[holdH] = false }},
		{"key unavailable", func(f *archiveFixture, _ *Profile, _ *Need) { f.dest.keys[keyK] = false }},
		{"file missing from retrieval", func(f *archiveFixture, _ *Profile, _ *Need) {
			f.retrieval.Files = f.retrieval.Files[1:]
			f.retrieval.RetrievedBytes -= uint64(len("payload of A"))
		}},
		{"archive hold not retrieved", func(f *archiveFixture, _ *Profile, _ *Need) {
			f.archive.Holds = []em.UUID{fill(0x47), holdH}
		}},
		{"volume not covered", func(f *archiveFixture, _ *Profile, _ *Need) {
			f.archive.SourceHistories3 = f.archive.SourceHistories3[:1]
		}},
		{"obligation not pinned", func(f *archiveFixture, _ *Profile, _ *Need) { f.archive.Obligations = []em.UUID{nodeO} }},
		{"archive starts after the replica position", func(f *archiveFixture, _ *Profile, n *Need) {
			f.archive.SourceHistories3[0] = historyFrom(volA, 5, 8)
			n.Obligations[0] = em.Obligation{Replica: nodeO, Histories3: []em.History3{history(volA, 2), history(volB, 2)}}
		}},
		{"obligation stream not archived", func(_ *archiveFixture, _ *Profile, n *Need) {
			h := history(volA, 2)
			h.Sources[0].Stream.Origin = record.UUID(fill(0x77))
			last := normalRef(h.Sources[0].Stream, 2)
			h.Sources[0].Last = &last
			n.Obligations[0] = em.Obligation{Replica: nodeO, Histories3: []em.History3{h, history(volB, 2)}}
		}},
		{"required dependency missing", func(_ *archiveFixture, _ *Profile, n *Need) {
			n.Required = []em.RecordRef{{Encoding: em.EncodingNormal3, Protection: em.ProtectionNormal, Normal: normalRef(stream(volA), 3)}}
		}},
		{"literal obligation semantic archive", func(f *archiveFixture, _ *Profile, _ *Need) {
			ck := em.ObjectRef{Kind: em.KindCheckpoint, Length: 900, SHA256: hash(0xc1)}
			f.archive.Checkpoint = &ck
		}},
	}
}

func TestArchiveRejectsForeignVerified(t *testing.T) {
	f := newArchiveFixture(t, 8)
	set := f.set(t)
	other := f.retrieval
	other.Verification = fill(0x14)
	rb, err := em.EncodeRetrievalObject(other, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	set.Retrieval = rb
	if _, err := VerifyArchive(context.Background(), profile(), set, need(), f.dest); !errors.Is(err, ErrArchive) {
		t.Fatalf("archive verified by another retrieval: %v", err)
	}
}

func TestSameDiskBudgetedAddsNoDiskLossProtection(t *testing.T) {
	f := newArchiveFixture(t, 8)
	p := profile()
	p.Independent, p.SameDiskBudgeted = false, true
	v, err := VerifyArchive(context.Background(), p, f.set(t), need(), f.dest)
	if err != nil {
		t.Fatalf("separately budgeted same-disk archive: %v", err)
	}
	if v.Independent {
		t.Fatal("same-disk archive claims disk-loss protection")
	}
	if out := AfterDiskLoss(closure(), []Verified{v}); !out.Unavailable {
		t.Fatalf("disk loss recovered from a same-disk archive: %+v", out)
	}
}
