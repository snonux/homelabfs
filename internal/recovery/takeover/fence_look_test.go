package takeover

// The look of C3 at D1 and D5 (docs/spec/Takeover/19-the-successor.md, "The keys of a whole takeover").

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A disk that hangs behind D3 is a wait of the attempt and no end of it, whichever of the two readings of the join records it is.
// Once it answers again the attempt goes on.
func TestADiskThatHangsInTheLookOfC3IsAWait(t *testing.T) {
	for _, what := range []string{"look", "domains"} {
		w, b := fenced(t)
		var hangs atomic.Bool
		free := make(chan struct{})
		hang := func(here string) {
			if here == what && hangs.Load() {
				<-free
			}
		}
		w.close.Exclusion.Look = func(context.Context, record.NormalAuthority, [2]record.Launch) error { hang("look"); return nil }
		w.close.Exclusion.Domains = func(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) ([]fence.Domain, error) {
			hang("domains")
			return b.tells(ctx, a, pair)
		}
		s := w.sit(launch(nodeC, lifeC), newDisk(t, 1, vfs.Lose, vfs.Lose))
		s.clock.rounds(100 * time.Millisecond)
		a := s.start(w.command())
		hangs.Store(true)
		if got := s.waits(a); got != "WAITING(discovery)" {
			t.Errorf("%s: %s", what, got)
		}
		hangs.Store(false)
		close(free)
		if got := s.run(a); got != atC4 {
			t.Errorf("%s: %s", what, got)
		}
	}
}
