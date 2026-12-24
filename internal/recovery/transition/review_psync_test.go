package transition

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Finding 6. Two stores over one control root. The first has made the log durable once and does not look again: a record that
// the second wrote, and never synced, is shown by the first and then lost.
func TestReviewPSyncShowsASecondWriterIsNotSettled(t *testing.T) {
	ctx := context.Background()
	disk := newCut(t, vfs.Lose, vfs.Lose, -1)
	first := openStore(t, disk)
	if _, err := first.Create(ctx, testAttempt, launch1, testHeader(TriggerSequencer)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := first.Owner(ctx, volA); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Load(ctx, testAttempt, launch1); err != nil {
		t.Fatal(err)
	}
	l, err := openStore(t, disk).Load(ctx, testAttempt, launch2)
	if err != nil {
		t.Fatal(err)
	}
	disk.Left = 2 // create and write; neither sync
	if err := l.commit(ctx, Record{Type: TypeIntent, Step: StepsFor(TriggerSequencer)[0].Code}); !errors.Is(err, vfstest.ErrCut) {
		t.Fatal(err)
	}
	disk.Left = -1
	log, err := first.Load(ctx, testAttempt, launch1)
	if err != nil {
		t.Fatal(err)
	}
	shown := len(log.Records())
	disk.Crash()
	if log, err = openStore(t, disk).Load(ctx, testAttempt, launch2); err == nil && len(log.Records()) == shown {
		t.Fatal("cured; turn this test round")
	}
	t.Logf("%d records shown; after the power cut: %v", shown, err)
}

// What held: the last record cannot be synced (its file or its directory), and the caller tries again. Each refusal is a refusal, no
// attempt is made twice, and as soon as the syncs work the whole log is there and stays over a power cut.
func TestReviewPSyncFailingSyncsAreRefusals(t *testing.T) {
	ctx := context.Background()
	for left := range 12 {
		disk := newCut(t, vfs.Lose, vfs.Lose, -1)
		if err := writeLog(openStore(t, disk)); err != nil {
			t.Fatal(err)
		}
		s := openStore(t, disk)
		for range 3 {
			disk.Left = left
			log, err := s.Load(ctx, testAttempt, launch2)
			disk.Left = -1
			if err != nil {
				if !errors.Is(err, vfstest.ErrCut) {
					t.Fatalf("left %d: %v", left, err)
				}
				continue
			}
			disk.Crash()
			again, err := openStore(t, disk).Load(ctx, testAttempt, launch2)
			if err != nil || len(again.Records()) != len(log.Records()) {
				t.Fatalf("left %d: shown %d records, then %v", left, len(log.Records()), err)
			}
		}
	}
}
