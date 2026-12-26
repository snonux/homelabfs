package sequencer_test

import (
	"bytes"
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// G-13, option (a), decided for good on 2026-12-26 (Replication-protocol, "Decision 2
// (G-13)"; Transactions part 10, item 2): a grant and its certificate are durable in A's
// stream before they are sent. A successor decides a slot whose origin's disk is gone by
// A's certificate, and that is sound only if A's journal has every grant and certificate
// that led to an answer (H1 of the review of part 10's text).

// placedSource is A's stream as the allocator's Source: Append returns once the frame is
// synced, so what it has taken is durable. It notes how many messages A had sent by then.
type placedSource struct {
	memorySource
	net    *network
	sentAt []int
}

func (s *placedSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	ref, err := s.memorySource.Append(ctx, frame)
	if err == nil {
		s.sentAt = append(s.sentAt, len(s.net.sent))
	}
	return ref, err
}

// Every grant and every certificate that A sends was placed in A's stream before, for a
// write of A's own and for a write of another origin, to its end.
func TestAGrantAndItsCertificateAreDurableBeforeTheyAreSent(t *testing.T) {
	for _, origin := range []record.Launch{launchA, launchB} {
		f := newFixture(t)
		source := &placedSource{net: f.net}
		f.shared = newAllocator(t, f, source)
		f.rebuildMachine(f.shared)
		h := f.appendHandle()
		f.submit(origin, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
		f.step(sequencer.Granted)
		f.origin(origin).complete(true)
		if got := f.content(); got != "ab" {
			t.Fatalf("origin %v: committed content %q", origin.Node, got)
		}
		grants, certificates := 0, 0
		for i, m := range f.net.sent {
			switch m.kind {
			case "grant":
				grants++
			case "selected":
				certificates++
			default:
				continue
			}
			at := -1
			for j, raw := range source.frames {
				if bytes.Equal(raw, m.frame) {
					at = j
				}
			}
			if at < 0 || source.sentAt[at] > i {
				t.Fatalf("origin %v: message %d, a %s, was sent before its frame was durable in A's stream (frame %d of %d)", origin.Node, i, m.kind, at, len(source.frames))
			}
		}
		if grants == 0 || certificates == 0 {
			t.Fatalf("origin %v: %d grants and %d certificates were sent", origin.Node, grants, certificates)
		}
	}
}
