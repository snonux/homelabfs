package normalnode

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Exercise the lease holder itself, independently of the timed loop.
// The checkpoint covers all 15 frames. The survey still has to read them.
func TestLeaseReadsEachOwnFrameUnderAuthority(t *testing.T) {
	c := newLeaseWorld(t)
	dir := segment.OriginDirectory(c.stream()) + "/"
	seen := map[string]bool{}
	note := func(name string) {
		if strings.HasPrefix(name, dir) && strings.HasSuffix(name, ".hfsn") {
			if !c.a.lease.taken() {
				t.Errorf("unleased read %s", name)
			}
			seen[name] = true
		}
	}
	c.read.Store(&note)
	err := c.acquire(func(l RetentionLease) {
		if !c.a.lease.taken() || !slices.Contains(l.Evidence().Surveyed, retention.CategoryTransaction) {
			t.Error("incomplete or unleased survey")
		}
	})
	c.read.Store(nil)
	if err != nil || c.a.lease.taken() || len(seen) != 15 {
		t.Fatalf("acquire %v, held %t, %d distinct frames", err, c.a.lease.taken(), len(seen))
	}
	for i := 1; i <= 15; i++ {
		if !seen[fmt.Sprintf("%ss%020d.hfsn", dir, i)] {
			t.Errorf("missing frame %d", i)
		}
	}
	c.wantUntouched("after survey")
}

// BenchmarkCheckpointSurveyOwn isolates the extra scan in Acquire. Use a
// warmed OS directory and rolling instances. Setup, retention evidence
// gathering and archive validation are outside this measurement.
func BenchmarkCheckpointSurveyOwn(b *testing.B) {
	for _, n := range []int{64, 1024, 4096} {
		b.Run(fmt.Sprintf("frames=%d", n), func(b *testing.B) {
			var read atomic.Pointer[func(string)]
			s, src, bytes := surveyCostJournal(b, n, &read)
			names := make([]string, n)
			for i := range names {
				names[i] = fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(s), i+1)
			}
			at := 0
			count := func(path string) {
				if at >= n || names[at] != path {
					b.Fatalf("unexpected read %d of %q", at, path)
				}
				at++
			}
			read.Store(&count)
			var lease authorityLease
			b.ReportAllocs()
			b.SetBytes(bytes)
			for b.Loop() {
				ctx, end, err := lease.take(b.Context())
				if err != nil {
					b.Fatal(err)
				}
				at = 0
				got, err := surveyOwn(ctx, s, src)
				end()
				if at != n || err != nil || !got.known || got.unfinished != nil {
					b.Fatalf("survey %+v, %v, %d reads", got, err, at)
				}
			}
			if lease.taken() || src.Next() != uint64(n+1) {
				b.Fatal("lease or end changed")
			}
			b.ReportMetric(float64(n), "frames/op")
		})
	}
}

func surveyCostJournal(b *testing.B, n int, read *atomic.Pointer[func(string)]) (record.OriginStream, *segment.OriginSource, int64) {
	ctx := b.Context()
	disk, err := vfs.NewOS(ctx, b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := disk.Close(); err != nil {
			b.Error(err)
		}
	})
	a := restartAuthority()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		b.Fatal(err)
	}
	s := originStream(a, a.Sequencer.Node, id(50))
	if err := makeOriginDirectory(ctx, disk, s); err != nil {
		b.Fatal(err)
	}
	src, err := segment.OpenRollingOriginSource(ctx, readHook{disk, read}, s, segment.OriginLimits{Instance: segment.Limits{Segments: 256}, Instances: 32})
	if err != nil {
		b.Fatal(err)
	}
	return s, src, fillSurveyJournal(b, src, n, s, a, h)
}

func fillSurveyJournal(b *testing.B, src *segment.OriginSource, n int, s record.OriginStream, a record.NormalAuthority, h record.Hash) int64 {
	ctx := b.Context()
	p := record.ReplicaPolicy{Authority: h, Volume: s.Volume, Replica: a.OwnerPartner.Node, Policy: record.PolicyIncremental,
		Reason: record.PolicyReasonOperator, Approval: record.Hash{2}}
	var total int64
	for i := 1; i <= n; i++ {
		p.Serial = uint64(i)
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: p.Serial, Operation: id(7), Creator: a.Sequencer, Payload: p})
		if err != nil {
			b.Fatal(err)
		}
		ref, err := src.Append(ctx, raw)
		if err != nil {
			b.Fatal(err)
		}
		p.Previous = &ref
		total += int64(len(raw))
	}
	return total
}
