package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

type currentPeer struct{ through uint64 }

func (p currentPeer) Deliver(context.Context, []byte) (delivery.Progress, error) {
	return delivery.Progress{Received: p.through}, nil
}
func (p currentPeer) Need(context.Context, record.OriginStream) (delivery.Progress, error) {
	return delivery.Progress{Received: p.through}, nil
}
func (currentPeer) Close() error { return nil }

// Review of task sc5: what a used-up loan costs a start and a delivery pass at rest, on a
// real directory. It only measures: HOMELABFS_LOAN_FRAMES=150000 is one loan.
func TestReviewCostOfAUsedUpLoan(t *testing.T) {
	n, err := strconv.Atoi(os.Getenv("HOMELABFS_LOAN_FRAMES"))
	if err != nil {
		t.Skip("HOMELABFS_LOAN_FRAMES is not set")
	}
	ctx := t.Context()
	disk, err := vfs.NewOS(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	stream, about := deliveryStream(id(2)), deliveryStream(id(3))
	self := record.Launch{Node: id(2), Incarnation: id(99)}
	at := ""
	for _, part := range strings.Split(segment.OriginDirectory(stream), "/") {
		at = strings.TrimPrefix(at+"/"+part, "/")
		if err := disk.Mkdir(ctx, at, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	took := func(what string, do func() error) {
		t.Helper()
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		begin := time.Now()
		if err := do(); err != nil {
			t.Fatal(what, err)
		}
		d := time.Since(begin)
		runtime.ReadMemStats(&after)
		allocated, system := after.TotalAlloc-before.TotalAlloc, after.HeapSys-after.HeapReleased
		runtime.GC()
		runtime.ReadMemStats(&after)
		t.Logf("%7d frames: %-22s %8.0f ms, %5d MB allocated, %4d MB kept, %4d MB of memory taken", n, what, float64(d.Microseconds())/1000, allocated>>20, after.HeapAlloc>>20, system>>20)
	}
	src, err := segment.OpenRollingOriginSource(ctx, disk, stream, segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	took("writing", func() error {
		for seq := uint64(1); seq <= uint64(n); seq++ {
			r := record.NormalRecord{Stream: stream, Sequence: seq, Operation: id(80), Creator: self, Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}}
			if seq > 1 {
				last := record.NormalRef{Stream: about, Sequence: seq, Creator: record.Launch{Node: id(3), Incarnation: id(99)}, Kind: record.NormalSeal, SHA256: record.Hash{1}}
				r.Payload = record.NormalFrontier{Stream: about, Received: seq, Durable: seq, Sources: []record.SourceCoverage{{Stream: about, Holder: self, Through: seq, Last: last}}}
			}
			b, err := record.EncodeNormal(r)
			if err != nil {
				return err
			}
			if _, err := src.Append(ctx, b); err != nil {
				return err
			}
		}
		return nil
	})
	took("open of the stream", func() (err error) {
		src, err = segment.OpenRollingOriginSource(ctx, disk, stream, segment.OriginLimits{})
		return err
	})
	took("receiver.Open", func() error {
		_, err := receiver.Open(ctx, receiver.Config{Backend: disk, Self: self, Authority: deliveryAuthority(), Volume: id(13), Own: src, OwnStream: stream, Interval: time.Second, Now: time.Now, CheckpointLoan: true})
		return err
	})
	credits, err := admission.New(admission.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	s, err := delivery.NewSender(delivery.SenderConfig{Self: self, Volume: id(13), Held: []delivery.Held{{Stream: stream, Source: src}}, Credits: credits,
		Replicas: []record.Launch{{Node: id(3), Incarnation: id(99)}, {Node: id(4), Incarnation: id(99)}},
		Dial:     func(context.Context, record.Launch) (delivery.Peer, error) { return currentPeer{uint64(n)}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	// A pass is cut after 10 s in the daemon, and the first one takes longer. Here
	// each has a part of the time that it needs; the next must go on, not begin again.
	cut := 0
	took("first pass, cut short", func() error {
		for {
			ctx, cancel := context.WithTimeout(ctx, max(20*time.Millisecond, time.Duration(n)*20*time.Microsecond))
			_, err := s.Pass(ctx)
			cancel()
			if err == nil {
				return nil
			}
			if cut++; cut > 100 || !errors.Is(err, context.DeadlineExceeded) {
				return fmt.Errorf("after %d passes: %w", cut, err)
			}
		}
	})
	t.Logf("%7d frames: the first pass was cut %d times", n, cut)
	for _, what := range []string{"second", "a pass at rest", "another one"} {
		took(what, func() error { _, err := s.Pass(ctx); return err })
	}
}
