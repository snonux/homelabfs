package segment

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of ad5, T3: appends beside a reader that goes back through a long journal in a loop, on a real
// directory. Set REVIEW_T3_DIR to a directory on the disk to measure; else it is a small check.
func TestReviewT3AppendsBesideAPlan(t *testing.T) {
	dir, frames, appends := t.TempDir(), 500, 100
	if d := os.Getenv("REVIEW_T3_DIR"); d != "" {
		dir, frames, appends = d, 20000, 400
	}
	disk, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	stream, path := originFixture().Stream, ""
	for _, part := range strings.Split(OriginDirectory(stream), "/") {
		path += part
		if err := disk.Mkdir(t.Context(), path, 0o700); err != nil {
			t.Fatal(err)
		}
		path += "/"
	}
	s, err := OpenRollingOriginSource(t.Context(), disk, stream, OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	add := func() time.Duration {
		raw := originFrame(t, s.Next())
		since := time.Now()
		_, err := s.Append(t.Context(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return time.Since(since)
	}
	for range frames {
		add()
	}
	measure := func() string {
		var all []time.Duration
		for range appends {
			all = append(all, add())
		}
		slices.Sort(all)
		return fmt.Sprintf("median %v, 99%% %v, worst %v", all[len(all)/2], all[len(all)*99/100], all[len(all)-1])
	}
	t.Log("alone: ", measure())
	ctx, cancel := context.WithCancel(t.Context())
	done, begun := make(chan int), make(chan struct{})
	go func() {
		read := 0
		for ctx.Err() == nil {
			_, _ = s.EachBack(ctx, func([]byte, record.NormalRef) (bool, error) {
				if read++; read == 1 {
					close(begun)
				}
				return true, nil
			})
		}
		done <- read
	}()
	<-begun // it has the lock of the journal once, and then reads without it
	since := time.Now()
	t.Log("beside:", measure())
	took := time.Since(since)
	cancel()
	t.Logf("%d frames were read in %v", <-done, took)
}
