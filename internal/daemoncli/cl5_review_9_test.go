package daemoncli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Ninth review of cl5 (REVIEW-cl5-9.md), part 2: the note of the ends. The names with X are findings and red, the others
// are guards.

// rcl9Refused starts daemon m with an emergency binding file that is not there. The start is refused behind
// the look at the note and before the node has an incarnation.
func (s *catchUpCluster) rcl9Refused(m int) {
	s.t.Helper()
	before := len(cl5Launches(s.t, s, m))
	c := s.configs[m]
	c.AllOriginEmergencyControl = filepath.Join(s.t.TempDir(), "missing")
	d, err := startReplicationServe(s.t.Context(), c, slog.New(slog.NewTextHandler(io.Discard, nil)), retentionServeOptions)
	if err == nil {
		_ = d.node.Close()
		s.t.Fatal("it starts")
	}
	if len(cl5Launches(s.t, s, m)) != before {
		s.t.Fatal("this start counts, so the birth record tells a rollback behind it")
	}
	s.t.Logf("refused: %v", err)
}

// X1. B is stopped cleanly with frame 6, and has a note. A start of B is refused for a reason that has nothing to do with
// the journal, and has taken the note away. Then B's journal is set back. The list says that a clean stop tells this.
func TestRcl9X1_ARefusedStartTakesTheNote(t *testing.T) {
	s, ofA := rcl7Born(t, nil)
	root, snapshot := cl5Root(s, 1), filepath.Join(t.TempDir(), "snapshot")
	cl5Must(t, cl5CopyFiles(root, snapshot))
	s.rcl7Six(ofA)
	cl5Must(t, noteEnds(s.configs[1].ControlDir)) // the daemon that took frame 6 was stopped
	s.rcl9Refused(1)
	rcl8Back(t, root, snapshot)
	if cut, _ := s.rcl6Cut(ofA); cut {
		t.Error("B was stopped cleanly and its journal set back alone, and frame 6, which B had secured, is thrown away")
	}
}

// X1b. The other order. B's journal is set back, and the start that finds it is refused behind the trace. The person sets
// the journal back once more: the trace lay in the journal, and the note is gone.
func TestRcl9X1b_TheTraceIsSetBackToo(t *testing.T) {
	s, ofA := rcl7Born(t, nil)
	root, snapshot := cl5Root(s, 1), filepath.Join(t.TempDir(), "snapshot")
	cl5Must(t, cl5CopyFiles(root, snapshot))
	s.rcl7Six(ofA)
	cl5Must(t, noteEnds(s.configs[1].ControlDir))
	rcl8Back(t, root, snapshot)
	s.rcl9Refused(1)
	if !s.rcl6Trace(1) {
		t.Fatal("no trace")
	}
	cl5Must(t, os.RemoveAll(filepath.Join(root, "replica-lost-v3"))) // it was not in the snapshot
	if cut, _ := s.rcl6Cut(ofA); cut {
		t.Error("the program knew that B's disk was set back, and frame 6 is thrown away")
	}
}

// rcl9Stop ends the context between the write of a frame and its sync, as a stop of the daemon can.
type rcl9Stop struct {
	segment.Backend
	stop context.CancelFunc
}

func (b rcl9Stop) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flag, mode)
	if err != nil || flag&os.O_CREATE == 0 {
		return f, err
	}
	return rcl9StopFile{f, b.stop}, nil
}

type rcl9StopFile struct {
	vfs.File
	stop context.CancelFunc
}

func (f rcl9StopFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	defer f.stop()
	return f.File.WriteAt(ctx, p, off)
}

// rcl9Unsynced writes frames 1 and 2 of a copy, and frame 2 without its sync: the stop came in between.
func rcl9Unsynced(t *testing.T, root string) (last string) {
	t.Helper()
	disk, err := vfs.NewOS(t.Context(), root)
	cl5Must(t, err)
	defer func() { _ = disk.Close() }()
	stream := record.OriginStream{Cluster: uuidN(1), Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Origin: uuidN(2), Journal: uuidN(3)}
	dir := segment.OriginDirectory(stream)
	cl5Must(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	src, err := segment.OpenRollingOriginSource(t.Context(), disk, stream, segment.OriginLimits{})
	cl5Must(t, err)
	first, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: uuidN(101), Creator: record.Launch{Node: stream.Origin, Incarnation: uuidN(4)}, Payload: record.OriginOpen{Segment: uuidN(70), MaximumBytes: 1024}})
	cl5Must(t, err)
	_, err = src.Append(t.Context(), first)
	cl5Must(t, err)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	src, err = segment.OpenRollingOriginSource(t.Context(), rcl9Stop{disk, stop}, stream, segment.OriginLimits{})
	cl5Must(t, err)
	if _, err := src.Append(ctx, nextFrame(t, stream, 2)); !errors.Is(err, context.Canceled) {
		t.Fatalf("the append was not cut by the stop: %v", err)
	}
	return filepath.Join(root, dir, segment.FrameName(2))
}

// X3. An error of the disk at one copy or at the note, and not a passing one. Before the note the node started, with that
// copy closed. Now the start is refused, each time.
func TestRcl9X3_AReadErrorAtTheNoteStopsTheNode(t *testing.T) {
	control, _, _ := cl5EndsDisk(t)
	cl5Must(t, noteEnds(control))
	readEndsFile = func(string) ([]byte, error) {
		return nil, &os.PathError{Op: "read", Path: endsFile, Err: syscall.EIO}
	}
	defer func() { readEndsFile = os.ReadFile }()
	for range 3 {
		if trace, err := cl5EndsLook(t, control, true); err != nil && !trace {
			t.Fatalf("the disk does not give the bytes: no trace, and no start of the node: %v", err)
		}
	}
}

// X4. B noted a loss, and stops cleanly. Its journal is set back to a snapshot that ends with the same frames, and the
// trace is not in it. The note has only the ends.
func TestRcl9X4_TheNoteDoesNotNameTheTrace(t *testing.T) {
	control, _, _ := cl5EndsDisk(t)
	lost := filepath.Join(control, "normal-journal", "replica-lost-v3")
	cl5Must(t, os.Mkdir(lost, 0o700), noteEnds(control), os.Remove(lost))
	if trace, err := cl5EndsLook(t, control, true); !trace {
		t.Errorf("the disk had the trace at its clean stop and has none now, and nothing tells it: %v", err)
	}
}

// Guard. Two starts and stops, each with frames: the note is always of the last stop, and is gone while a daemon runs.
func TestRcl9TheNoteFollowsTheDaemon(t *testing.T) {
	s, _ := rcl7Born(t, nil)
	note := filepath.Join(s.configs[1].ControlDir, endsFile)
	for range 3 {
		s.restart(retentionServeOptions)
		if _, err := os.Stat(note); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a note while the node runs: %v", err)
		}
		own := s.own(1)
		s.append(1, 2)
		s.await("the copy", func() bool { return s.hasFrame(2, own, 2) })
		s.stop()
		for m, c := range s.configs {
			if says, err := shorterThanNoted(c.ControlDir); err != nil || says != "" {
				t.Fatalf("node %d: a clean stop, and its own note is against it: %q %v", m, says, err)
			}
			if _, err := os.Stat(filepath.Join(c.ControlDir, endsFile)); err != nil {
				t.Fatalf("node %d: no note: %v", m, err)
			}
			if s.rcl6Trace(m) {
				t.Fatalf("node %d has a trace", m)
			}
		}
	}
}
