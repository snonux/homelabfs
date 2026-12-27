//go:build linux

package daemoncli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Keep the report, the frame it names as Last and the entire inventory
// intact. Change only the time of a valid earlier result on C.
type reviewActivationPrefix struct {
	*coord.Client
	ready        func() bool
	dir          string
	tip, changed []byte
}

func (r *reviewActivationPrefix) Observe(ctx context.Context, volume record.UUID) (coord.Observation, error) {
	o, err := r.Client.Observe(ctx, volume)
	if err != nil || r.changed != nil || !r.ready() {
		return o, err
	}
	tip, err := os.ReadFile(filepath.Join(r.dir, segment.FrameName(7)))
	if err != nil {
		return o, nil // before the append
	}
	name := filepath.Join(r.dir, segment.FrameName(3))
	raw, err := os.ReadFile(name)
	if err != nil {
		return o, err
	}
	frame, err := record.DecodeNormal(raw)
	if err != nil {
		return o, err
	}
	frame.Observed.Nanoseconds ^= 1
	changed, err := record.EncodeNormal(frame)
	if err != nil || len(raw) != len(changed) || bytes.Equal(changed, raw) {
		return o, fmt.Errorf("wanted another full frame, %v", err)
	}
	if err := os.WriteFile(name, changed, 0600); err != nil {
		return o, err
	}
	r.tip, r.changed = tip, changed
	return o, nil
}

func TestReviewActivationEvidencePublishedPrefix(t *testing.T) {
	for _, after := range []bool{false, true} {
		t.Run(fmt.Sprintf("after=%t", after), func(t *testing.T) {
			s, o, a, stream := orderedPublishedOrigin(t)
			auth := s.serves[0].node.Replication().Authorizer()
			old, ok := auth.Expected(stream.Origin)
			if !ok {
				t.Fatal("no old pin")
			}
			r := &reviewActivationPrefix{Client: o.activations.(*coord.Client),
				dir: filepath.Join(s.configs[2].ControlDir, "normal-journal", segment.OriginDirectory(stream))}
			r.ready = func() bool {
				pin, ok := auth.Expected(stream.Origin)
				return ok && (pin != old) == after
			}
			o.orderedPublished, o.activations = true, r
			s.startOne(2, o)
			c := s.serves[2]
			st, known := c.node.Readiness().Status(a.Closure)
			if !known || st.Phase != recovery.Installing || st.Readiness().ServingReady || c.node.Replication().Ready() == nil {
				t.Fatalf("changed interior, C status %+v", st)
			}
			scan, err := recovery.ScanStream(t.Context(), c.journal, stream, o.journals)
			if err != nil || len(scan.Frames) != 7 || !bytes.Equal(scan.Frames[2].Raw, r.changed) ||
				!bytes.Equal(scan.Frames[6].Raw, r.tip) || scan.Inspection.Torn != nil {
				t.Fatalf("wanted complete changed prefix and untouched report, %v", err)
			}
			want := old
			if after {
				want.Incarnation = c.node.Identity().Incarnation
			}
			if pin, ok := auth.Expected(stream.Origin); !ok || pin != want {
				t.Fatalf("A pin %+v, want %+v", pin, want)
			}
		})
	}
}
