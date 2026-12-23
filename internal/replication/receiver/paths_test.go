package receiver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// F7 of the second gb5 review. The receiver is killed between making a
// directory of a copy's path and syncing that name. The next lifetime finds the
// directory, takes frames and confirms them. A power cut after that must not
// take the copy away, whichever directory of the path it was.
func TestConfirmedCopySurvivesKillBeforeDirectorySync(t *testing.T) {
	levels := len(strings.Split(replicaDirectory(streamOf(origins[0])), "/"))
	for at := 1; at <= levels; at++ {
		t.Run(fmt.Sprintf("level=%d", at), func(t *testing.T) {
			const frames = 5
			l := newLab(t, segment.OriginLimits{})
			f := newForeign(t, origins[0])
			disk := &failDisk{Simulator: l.sim, at: at}
			l.mustKeep(disk, false)
			first := f.next()
			disk.armed = true // the first steps are the syncs of the path
			if _, err := l.rcv.Ingest(context.Background(), id(30), first); !errors.Is(err, errDisk) {
				t.Fatalf("ingest: %v", err)
			}

			l.self.Incarnation = id(61) // killed; the disk runs on
			l.open()
			l.ingest(first)
			for range frames - 1 {
				l.ingest(f.next())
			}
			l.flush()
			if st := l.rcv.Status(f.stream); st.CheckpointThrough != frames {
				t.Fatalf("not confirmed: %+v", st)
			}

			l.sim.Crash()
			l.self.Incarnation = id(62)
			l.open()
			if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != frames {
				t.Fatalf("confirmed %d frames, after the power cut: %+v", frames, st)
			}
		})
	}
}
