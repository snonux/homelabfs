package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The first and second local journals confirm different positions of
// the same incoming copy. Construct both claims from the intended bytes.
func reviewCopyHistory(t *testing.T, changeFirst bool) (reviewTwoJournals, string, int64) {
	t.Helper()
	r := reviewScanSet(t)
	s := r.streams[0]
	s.Origin = uuidN(12)
	r.a.Admitted = []record.UUID{r.prev.Node, s.Origin}
	r.a.Volumes[0].Replicas = r.a.Admitted
	root := strings.TrimSuffix(filepath.Dir(r.paths[0]), segment.OriginDirectory(r.streams[0]))
	copyDir := filepath.Join(root, strings.Replace(segment.OriginDirectory(s), "origin-v3", "replica-v3", 1))
	if err := os.MkdirAll(copyDir, 0700); err != nil {
		t.Fatal(err)
	}
	var size int64
	for i := range 2 {
		raw := restartCopyFrame(t, s, 1, 90)
		if i == 1 {
			raw = nextFrame(t, s, 2)
		}
		ck := restartCheckpointFrame(t, r.streams[i], r.prev, raw)
		if err := os.WriteFile(r.paths[i], ck, 0600); err != nil {
			t.Fatal(err)
		}
		if changeFirst && i == 0 {
			raw = restartCopyFrame(t, s, 1, 93)
		}
		if err := os.WriteFile(filepath.Join(copyDir, segment.FrameName(uint64(i+1))), raw, 0600); err != nil {
			t.Fatal(err)
		}
		size += int64(len(ck) + len(raw))
	}
	return r, copyDir, size
}

func TestReviewCopyOlderConfirmation(t *testing.T) {
	r, dir, _ := reviewCopyHistory(t, true)
	r.list(t)
	first, second := r.streams[0], r.streams[1]
	ctx := t.Context()
	if scan, err := r.cfg.Disk.Scan(ctx, first); err != nil || len(scan.Frames) != 1 {
		t.Fatalf("first journal %v", err)
	}
	if scan, err := r.cfg.Disk.Scan(ctx, second); !errors.Is(err, segment.ErrCorrupt) || len(scan.Frames) > 0 {
		t.Fatalf("unmatched first confirmation: %+v %v", scan, err)
	}
	if _, err := r.cfg.Disk.Scan(ctx, second); err == nil {
		t.Fatal("failed pass was reusable")
	}
	if _, err := os.Stat(filepath.Join(dir, segment.FrameName(1))); err != nil {
		t.Fatal(err)
	}
}

func TestReviewCopyCombinedLimits(t *testing.T) {
	r, _, total := reviewCopyHistory(t, false)
	disk := r.cfg.Disk.(*restartDisk)
	for _, tc := range []struct {
		entries int
		bytes   int64
		want    error
	}{{3, total, segment.ErrLimit}, {4, total - 1, segment.ErrLimit}, {4, total, nil}} {
		r.list(t)
		disk.files.entries, disk.files.bytes = tc.entries, tc.bytes
		for i, s := range r.streams {
			scan, err := disk.Scan(t.Context(), s)
			if i == 1 && tc.want != nil {
				if !errors.Is(err, tc.want) || len(scan.Frames) > 0 {
					t.Fatalf("%v: got %v", tc, err)
				}
				continue
			}
			if err != nil || len(scan.Frames) != 1 || scan.Frames[0].Record.Stream != s || scan.Frames[0].Ref.Kind != record.NormalFrontierKind {
				t.Fatalf("%v: own scan %+v %v", tc, scan, err)
			}
		}
	}
}

// A frame at the right sequence in a local origin path cannot supply
// the bytes of a missing copy. Leave the copy directory intact.
func TestReviewCopyCannotUseOrigin(t *testing.T) {
	r, dir, _ := reviewCopyHistory(t, false)
	own := strings.Replace(dir, "replica-v3", "origin-v3", 1)
	if err := os.MkdirAll(own, 0700); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		leaf := segment.FrameName(uint64(i + 1))
		if err := os.Rename(filepath.Join(dir, leaf), filepath.Join(own, leaf)); err != nil {
			t.Fatal(err)
		}
	}
	r.list(t)
	if _, err := r.cfg.Disk.Scan(t.Context(), r.streams[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.cfg.Disk.Scan(t.Context(), r.streams[1]); !errors.Is(err, segment.ErrCorrupt) {
		t.Fatalf("origin bytes used as a copy: %v", err)
	}
}
