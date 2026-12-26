package segment

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"testing"
)

// A reusable prefix must be durable before extending it. On a failed sync
// of that prefix, quarantine must leave every frame in the live directory.
func TestReviewF7QuarantineStopsBeforeExtendingPrefix(t *testing.T) {
	sim, stream, _ := suffixFixture(t, 3, false)
	q := SuffixQuarantine{From: 2, Frames: refsOf(t, 2, 3), Authorize: allowSuffix}
	dir := SuffixEvidenceDirectory(stream)
	mkdirAll(t, sim, path.Dir(dir))
	failure := &failDirSync{Backend: sim, armed: true, after: path.Dir(path.Dir(dir))}
	if _, err := QuarantineOriginSuffix(t.Context(), failure, stream, q); err == nil || failure.armed {
		t.Fatalf("quarantine missed the failed parent sync: %v", err)
	}
	if _, err := sim.Stat(t.Context(), dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("leaf directory after refusal: %v", err)
	}
	for i := uint64(1); i <= 3; i++ {
		assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(i), tornFrame(t, i))
	}
	if _, err := QuarantineOriginSuffix(t.Context(), sim, stream, q); err != nil {
		t.Fatal(err)
	}
	for _, frame := range q.Frames {
		assertFrameBytes(t, sim, SuffixEvidencePath(frame), tornFrame(t, frame.Sequence))
	}
}

func TestReviewF7ChecksPrivacyBeforeSyncingTheName(t *testing.T) {
	disk := keepAll(t)
	stream := originFixture().Stream
	for dir, refusal := range map[string]error{
		TornEvidenceDirectory(stream):   ErrTornRefused,
		SuffixEvidenceDirectory(stream): ErrSuffixRefused,
	} {
		parent := path.Dir(path.Dir(dir))
		mkdirAll(t, disk, parent)
		if err := disk.Mkdir(t.Context(), path.Dir(dir), 0o750); err != nil {
			t.Fatal(err)
		}
		var ops []string
		err := mkdirPrivate(t.Context(), recordingBackend{disk, &ops}, dir, refusal)
		if !errors.Is(err, refusal) || slices.Contains(ops, "syncdir "+parent) {
			t.Fatalf("unexpected handling of a shared component: %v, %v", err, ops)
		}
		if _, err := disk.Stat(t.Context(), dir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("leaf directory after refusal: %v", err)
		}
	}
}
