package normalnode

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

type historyDisk struct {
	fakeRestart
	frames []recovery.Frame
}

func (d historyDisk) Scan(_ context.Context, s record.OriginStream) (recovery.Scan, error) {
	return recovery.Scan{Stream: s, Frames: d.frames}, nil
}

func earlierFrame(t *testing.T, s record.OriginStream, who record.Launch, at uint64, body any) recovery.Frame {
	t.Helper()
	r := record.NormalRecord{Stream: s, Sequence: at, Operation: id(74), Creator: who, Payload: body}
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return recovery.Frame{Ref: ref, Raw: raw, Record: r}
}

func TestRestartHistoryRejectsCurrentOrUnknown(t *testing.T) {
	for _, which := range []string{"unknown", "current", "prior"} {
		t.Run(which, func(t *testing.T) {
			a := restartAuthority()
			n := proofNode(t, a)
			p, c := orderedDiscovery(t, a, n)
			prior, ok, err := n.PreviousLaunch(t.Context())
			if !ok || err != nil {
				t.Fatal(err)
			}
			who := prior
			if which == "unknown" {
				who.Incarnation = id(75)
			}
			if which == "current" {
				who.Incarnation = n.Identity().Incarnation
			}
			f := earlierFrame(t, p.streams[0], who, 1, record.OriginOpen{Segment: id(76), MaximumBytes: 2048})
			c.Disk = &historyDisk{frames: []recovery.Frame{f}}
			p.reader.err = nil
			p.answer.Continuous = false
			s, err := n.RunRestart(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			if which == "prior" {
				if !heldAtDiscovery(n, s) || p.calls != 1 {
					t.Fatalf("prior: %+v calls %d", s, p.calls)
				}
			} else if s.Hold != recovery.Quarantined || s.Phase != recovery.LocalVerify || !s.LocalEvidence || s.RecoveryReady || p.calls != 0 {
				t.Fatalf("unverified local history: %+v peer calls %d", s, p.calls)
			}
		})
	}
}
