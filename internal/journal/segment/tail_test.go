package segment

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9c5: what InspectTail takes for half a frame, and the cut.

// tailFixture is an owner journal of OPEN and three records. frames are the
// bytes of each, the last of them is frame 4.
func tailFixture(t *testing.T, config vfs.Config) (sim *vfs.Simulator, s Stream, name string, frames [][]byte) {
	t.Helper()
	s = testStream(1)
	sim = simulator(t, config, s)
	o := testOptions(s)
	o.MaximumBytes = 8192
	w := mustWriter(t, sim, s, o)
	for range 3 {
		mustAppend(t, w, s)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Recover(t.Context(), sim, s, RecoveryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	name = r.Segments[0].Name
	for rest := fileBytes(t, sim, name); len(rest) > 0; {
		n := binary.BigEndian.Uint32(rest[20:])
		frames, rest = append(frames, rest[:n]), rest[n:]
	}
	if len(frames) != 4 {
		t.Fatalf("%d frames", len(frames))
	}
	return sim, s, name, frames
}

// plantTail makes tail the bytes behind the first three frames.
func plantTail(t *testing.T, sim *vfs.Simulator, name string, frames [][]byte, tail []byte) (boundary int64) {
	t.Helper()
	before := bytes.Join(frames[:3], nil)
	replaceFile(t, sim, name, append(before, tail...))
	return int64(len(before))
}

func inspect(sim Backend, s Stream) (TornEnd, error) {
	return InspectTail(context.Background(), sim, s, id(5), RecoveryOptions{})
}

func requireRefusal(t *testing.T, err error, condition int) {
	t.Helper()
	var r *TailRefusal
	if !errors.As(err, &r) || r.Condition != condition {
		t.Fatalf("got %v, want a refusal by C%d", err, condition)
	}
}

func TestInspectTailTakesEveryPrefix(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	last := frames[3]
	for n := 1; n < len(last); n++ {
		boundary := plantTail(t, sim, name, frames, last[:n])
		end, err := inspect(sim, s)
		if err != nil {
			t.Fatalf("%d bytes: %v", n, err)
		}
		if end.Name != name || end.Boundary != boundary || end.Size != boundary+int64(n) || end.Sequence != 4 || !bytes.Equal(end.Bytes, last[:n]) || end.Last.Position.Sequence != 3 {
			t.Fatalf("%d bytes: %+v", n, end)
		}
	}
	plantTail(t, sim, name, frames, last)
	if _, err := inspect(sim, s); !errors.Is(err, ErrNoTornTail) {
		t.Fatalf("whole frame: %v", err)
	}
	plantTail(t, sim, name, frames, nil)
	if _, err := inspect(sim, s); !errors.Is(err, ErrNoTornTail) {
		t.Fatalf("no tail: %v", err)
	}
}

// TestInspectTailHeaderBytes (C5): one damaged byte of a checked header field
// refuses at every tail length at which it is there.
func TestInspectTailHeaderBytes(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	last := frames[3]
	free := func(at int) bool { // operation and observed time: any value is right
		return at >= 96 && at < 112 || at >= 128 && at < 140
	}
	for at := range frameHeader {
		for _, n := range []int{at + 1, frameHeader - 1, frameHeader, len(last) - 1} {
			if n <= at {
				continue
			}
			tail := bytes.Clone(last[:n])
			tail[at] ^= 0x80
			if at == 136 {
				tail[at] ^= 0x81 // 0x80 would be 2^31 nanoseconds, which no frame has
			}
			plantTail(t, sim, name, frames, tail)
			_, err := inspect(sim, s)
			// Above 143 bytes Recover itself refuses much of it (C4).
			if free(at) != (err == nil) {
				t.Fatalf("byte %d of a tail of %d: %v", at, n, err)
			}
			if n < frameHeader && !free(at) {
				requireRefusal(t, err, 5)
			}
		}
	}
}

func TestInspectTailRefusesGarbage(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	for _, fill := range []byte{0, 0xff} {
		for _, n := range []int{1, 143, 144, 300} {
			plantTail(t, sim, name, frames, bytes.Repeat([]byte{fill}, n))
			_, err := inspect(sim, s)
			if n < frameHeader {
				requireRefusal(t, err, 5)
			} else if !errors.Is(err, ErrCorrupt) && err == nil {
				t.Fatalf("%d bytes of %#x taken", n, fill)
			}
		}
	}
}

// TestInspectTailLengths (C5): both length fields wrong in the same way.
func TestInspectTailLengths(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	lengths := func(b []byte, total uint32) []byte {
		b = bytes.Clone(b)
		binary.BigEndian.PutUint32(b[20:], total)
		binary.BigEndian.PutUint32(b[24:], total-frameExtra)
		return b
	}
	head := frames[3][:100]
	for total, ok := range map[uint32]bool{uint32(len(frames[3])): true, 147: false, 8192: false, record.MaxFrame + 1: false} {
		plantTail(t, sim, name, frames, lengths(head, total))
		if _, err := inspect(sim, s); ok != (err == nil) {
			t.Fatalf("total %d: %v", total, err)
		} else if !ok {
			requireRefusal(t, err, 5)
		}
	}
	seal := lengths(head, sealBytes)
	binary.BigEndian.PutUint16(seal[14:], tailSeal)
	plantTail(t, sim, name, frames, seal)
	if _, err := inspect(sim, s); err != nil {
		t.Fatalf("torn SEAL: %v", err)
	}
	plantTail(t, sim, name, frames, lengths(seal, sealBytes+4))
	_, err := inspect(sim, s)
	requireRefusal(t, err, 5)
}

// resequenced is the frame with another sequence and a right checksum.
func resequenced(t *testing.T, frame []byte, sequence uint64) []byte {
	t.Helper()
	r, err := record.Decode(frame)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Sequence = sequence
	b, err := record.Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestInspectTailWholeFrameInside (C6): both lengths of frame 4 are damaged
// alike, so it looks torn and hides what follows.
func TestInspectTailWholeFrameInside(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	longer := func(by uint32) []byte {
		b := bytes.Clone(frames[3])
		binary.BigEndian.PutUint32(b[20:], uint32(len(b))+by)
		binary.BigEndian.PutUint32(b[24:], uint32(len(b))+by-frameExtra)
		return b
	}
	for sequence, refused := range map[uint64]bool{3: false, 4: true, 5: true} {
		inner := resequenced(t, frames[3], sequence)
		// The half magic before it must not hide it, nor the end behind it.
		tail := append(longer(4096), "HFSJHFSJREC"...)
		tail = append(append(tail, inner...), "end"...)
		plantTail(t, sim, name, frames, tail)
		_, err := inspect(sim, s)
		if !refused {
			// Frame 4 is whole here, but what follows it is no beginning of a
			// frame, so nothing shows where it ends ("Not told apart").
			if err != nil {
				t.Fatalf("a copy of frame 3 refuses: %v", err)
			}
			continue
		}
		requireRefusal(t, err, 6)
	}
	plantTail(t, sim, name, frames, longer(4096))
	_, err := inspect(sim, s)
	requireRefusal(t, err, 6)
}

// TestInspectTailWholeFrameThenPart (C6, K1 of the code review): frame 4 is whole
// and acknowledged, both its lengths are damaged alike, and a kill inside frame 5
// left any number of its bytes.
func TestInspectTailWholeFrameThenPart(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	next := resequenced(t, frames[3], 5)
	damaged := bytes.Clone(frames[3])
	size := uint32(len(damaged) + len(next)) // more than the file will hold
	binary.BigEndian.PutUint32(damaged[20:], size)
	binary.BigEndian.PutUint32(damaged[24:], size-frameExtra)
	for part := range next {
		plantTail(t, sim, name, frames, append(bytes.Clone(damaged), next[:part]...))
		_, err := inspect(sim, s)
		var r *TailRefusal
		if !errors.As(err, &r) || r.Condition != 6 {
			t.Fatalf("%d bytes of frame 5: %v", part, err)
		}
	}
	// A frame that is cut off stays one, also if its payload holds a magic.
	torn := bytes.Clone(frames[3][:len(frames[3])-4])
	copy(torn[len(torn)-12:], frameMagic)
	plantTail(t, sim, name, frames, torn)
	if _, err := inspect(sim, s); err != nil {
		t.Fatal(err)
	}
}

func TestFrameAtGivesTheReference(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	plantTail(t, sim, name, frames, frames[3][:200])
	end, err := inspect(sim, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []uint64{1, 2, 3} {
		r, err := record.Decode(frames[e-1])
		if err != nil {
			t.Fatal(err)
		}
		want, err := record.ReferenceTo(r, frames[e-1])
		if err != nil {
			t.Fatal(err)
		}
		if got, err := end.FrameAt(t.Context(), sim, e); err != nil || !sameReference(&got, &want) {
			t.Fatalf("frame %d: %+v, %v", e, got, err)
		}
	}
	for _, e := range []uint64{0, 4} {
		if _, err := end.FrameAt(t.Context(), sim, e); err == nil {
			t.Fatalf("frame %d found", e)
		}
	}
}

// opLog notes every change with its order and can fail one of them.
type opLog struct {
	Backend
	ops  []string
	fail string // prefix of the operation that fails
}

var errPlanted = errors.New("planted")

func (l *opLog) op(kind, name string) error {
	line := kind + " " + name
	l.ops = append(l.ops, line)
	if l.fail != "" && strings.HasPrefix(line, l.fail) {
		return errPlanted
	}
	return nil
}

func (l *opLog) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := l.Backend.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &opFile{f, l, name}, nil
}

func (l *opLog) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	if err := l.op("mkdir", name); err != nil {
		return err
	}
	return l.Backend.Mkdir(ctx, name, perm)
}

func (l *opLog) SyncDir(ctx context.Context, name string) error {
	if err := l.op("syncdir", name); err != nil {
		return err
	}
	return l.Backend.SyncDir(ctx, name)
}

func (l *opLog) Rename(ctx context.Context, from, to string) error {
	if err := l.op("rename", to); err != nil {
		return err
	}
	return l.Backend.Rename(ctx, from, to)
}

type opFile struct {
	vfs.File
	l    *opLog
	name string
}

func (f *opFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.l.op("write", f.name); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f *opFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	if strings.HasSuffix(f.name, ".tmp") {
		if err := f.l.op("read", f.name); err != nil {
			return 0, err
		}
	}
	return f.File.ReadAt(ctx, p, off)
}

func (f *opFile) Truncate(ctx context.Context, size int64) error {
	if err := f.l.op("truncate", f.name); err != nil {
		return err
	}
	return f.File.Truncate(ctx, size)
}

func (f *opFile) Sync(ctx context.Context) error {
	if err := f.l.op("sync", f.name); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

// repair is S2 to S5 on b.
func repair(b Backend, s Stream, step func(string) error) (TornEnd, error) {
	ctx := context.Background()
	end, err := inspect(b, s)
	if err != nil {
		return end, err
	}
	name := end.EvidencePath(s)
	if err = end.PreserveTail(ctx, b, name, []byte("note"), step); err != nil {
		return end, err
	}
	return end, end.CutTail(ctx, b, s, name, step, nil)
}

// TestTailRepairOrder: the evidence is durable before the truncate, and the
// truncate is synced before the repair returns.
func TestTailRepairOrder(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	boundary := plantTail(t, sim, name, frames, frames[3][:200])
	l := &opLog{Backend: sim}
	end, err := repair(l, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	evidence := end.EvidencePath(s)
	var got []string
	for _, op := range l.ops {
		if strings.Contains(op, "evidence") && !strings.HasPrefix(op, "mkdir") && !strings.HasPrefix(op, "syncdir torn-evidence") && !strings.HasPrefix(op, "read") || strings.Contains(op, "segments") && !strings.Contains(op, "evidence") || op == "syncdir ." {
			got = append(got, op)
		}
	}
	note := EvidenceNote(evidence)
	want := []string{"syncdir .", "write " + note + ".tmp", "sync " + note + ".tmp", "rename " + note, "write " + evidence + ".tmp", "sync " + evidence + ".tmp", "rename " + evidence, "truncate " + name, "sync " + name, "syncdir " + s.Directory()}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	if l.ops[len(l.ops)-4] != "syncdir "+evidence[:strings.LastIndex(evidence, "/")] {
		t.Fatalf("the evidence's directory is not synced before the cut: %v", l.ops)
	}
	if !bytes.Equal(fileBytes(t, sim, evidence), frames[3][:200]) || int64(len(fileBytes(t, sim, name))) != boundary {
		t.Fatal("evidence or cut")
	}
	if _, err = inspect(sim, s); !errors.Is(err, ErrNoTornTail) {
		t.Fatal(err)
	}
}

// TestTornTailEvidenceFails: whatever fails before the evidence is durable, no
// truncate is called and the journal keeps its bytes. The next run succeeds.
func TestTornTailEvidenceFails(t *testing.T) {
	for _, fail := range []string{
		"mkdir torn-evidence", "syncdir .", "syncdir torn-evidence", "write torn-evidence", "sync torn-evidence", "read torn-evidence", "rename torn-evidence",
	} {
		t.Run(fail, func(t *testing.T) {
			sim, s, name, frames := tailFixture(t, vfs.Config{})
			plantTail(t, sim, name, frames, frames[3][:200])
			before := fileBytes(t, sim, name)
			l := &opLog{Backend: sim, fail: fail}
			if _, err := repair(l, s, nil); !errors.Is(err, errPlanted) || errors.Is(err, ErrCutNotDurable) {
				t.Fatalf("got %v", err)
			}
			for _, op := range l.ops {
				if strings.HasPrefix(op, "truncate") {
					t.Fatalf("cut without evidence: %v", l.ops)
				}
			}
			if !bytes.Equal(before, fileBytes(t, sim, name)) {
				t.Fatal("the journal changed")
			}
			if _, err := repair(sim, s, nil); err != nil {
				t.Fatalf("second run: %v", err)
			}
		})
	}
}

// TestTornTailEvidenceDiffers: a finished evidence file is never overwritten.
func TestTornTailEvidenceDiffers(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	plantTail(t, sim, name, frames, frames[3][:200])
	end, err := inspect(sim, s)
	if err != nil {
		t.Fatal(err)
	}
	evidence := end.EvidencePath(s)
	if err = end.PreserveTail(t.Context(), sim, evidence, []byte("note"), nil); err != nil {
		t.Fatal(err)
	}
	replaceFile(t, sim, evidence, []byte("other"))
	if _, err = repair(sim, s, nil); err == nil || !strings.Contains(err.Error(), "holds other bytes") {
		t.Fatalf("got %v", err)
	}
	// R3: CutTail compares by itself too.
	if err = end.CutTail(t.Context(), sim, s, evidence, nil, nil); err == nil || int64(len(fileBytes(t, sim, name))) != end.Size {
		t.Fatalf("cut with foreign evidence: %v", err)
	}
	replaceFile(t, sim, evidence, end.Bytes)
	changed := bytes.Clone(end.Bytes)
	changed[len(changed)-1]++
	plantTail(t, sim, name, frames, changed)
	if err = end.CutTail(t.Context(), sim, s, evidence, nil, nil); err == nil || int64(len(fileBytes(t, sim, name))) != end.Size {
		t.Fatalf("cut a tail that is not in the evidence: %v", err)
	}
}

// TestCutTailFailures: what comes after a truncate that worked is "not durable",
// never success and never "nothing happened".
func TestCutTailFailures(t *testing.T) {
	s := testStream(1)
	for fail, notDurable := range map[string]bool{"truncate segments": false, "sync segments": true, "syncdir segments": true} {
		sim, _, name, frames := tailFixture(t, vfs.Config{})
		plantTail(t, sim, name, frames, frames[3][:200])
		if _, err := repair(&opLog{Backend: sim, fail: fail}, s, nil); !errors.Is(err, errPlanted) || errors.Is(err, ErrCutNotDurable) != notDurable {
			t.Fatalf("%s: %v", fail, err)
		}
	}
}

// tornZFS is a journal with half a frame, all of it on the disk of the model.
func tornZFS(t *testing.T, s Stream) (*zfsFull, []Entry) {
	t.Helper()
	z := newZFSFull(t, s)
	w := mustWriter(t, z, s, z.options(s, 10))
	mustAppend(t, w, s)
	before := readAll(t, z, s)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Recover(t.Context(), z, s, RecoveryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	whole := bigRecord(s, 512<<10)
	whole.Header.Sequence = r.Next
	frame, err := record.Encode(whole)
	if err != nil {
		t.Fatal(err)
	}
	last := r.Segments[len(r.Segments)-1]
	f, err := z.Open(t.Context(), last.Name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt(t.Context(), frame[:300<<10], last.Size); err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(f.Sync(t.Context()), f.Close()); err != nil {
		t.Fatal(err)
	}
	return z, before
}

// TestCutTailFullDataset: on a full dataset the truncate cuts and returns
// EDQUOT. The repair waits for the room its own cut frees, and only then says
// that it is done; after that a power loss changes nothing.
func TestCutTailFullDataset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z, before := tornZFS(t, s)
		z.mu.Lock()
		z.writeGroup()
		z.mu.Unlock()
		preserveThenFill(t, z, s)
		end, err := inspect(z, s)
		if err != nil {
			t.Fatal(err)
		}
		if err = end.CutTail(t.Context(), z, s, end.EvidencePath(s), nil, z.logf); err != nil {
			t.Fatal(err)
		}
		if z.truncates < 2 || len(z.lines) != 1 {
			t.Fatalf("%d truncates, logged %q", z.truncates, z.lines)
		}
		z.powerLoss(t)
		requireOpens(t, z, s, before)
	})
}

// TestCutTailStaysFull: without room it gives up and does not claim success. It
// must not sync either: that would log the half frame's writes without the cut.
func TestCutTailStaysFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z, _ := tornZFS(t, s)
		preserveThenFill(t, z, s)
		end, err := inspect(z, s)
		if err != nil {
			t.Fatal(err)
		}
		l := &opLog{Backend: alwaysFull{z}}
		err = end.CutTail(t.Context(), l, s, end.EvidencePath(s), nil, nil)
		if !errors.Is(err, ErrCutNotDurable) || !errors.Is(err, syscall.EDQUOT) {
			t.Fatalf("got %v", err)
		}
		for _, op := range l.ops {
			if !strings.HasPrefix(op, "truncate") {
				t.Fatalf("%s after a truncate that failed", op)
			}
		}
		ctx, stop := context.WithCancel(t.Context())
		stop()
		plantAgain(t, z, end)
		if err = end.CutTail(ctx, l, s, end.EvidencePath(s), nil, nil); err == nil {
			t.Fatal("a stopped repair says that it is done")
		}
	})
}

func plantAgain(t *testing.T, z *zfsFull, end TornEnd) {
	t.Helper()
	z.setQuota(false, 0)
	f, err := z.Open(t.Context(), end.Name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt(t.Context(), end.Bytes, end.Boundary); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}

func preserveThenFill(t *testing.T, z *zfsFull, s Stream) {
	t.Helper()
	end, err := inspect(z, s)
	if err != nil {
		t.Fatal(err)
	}
	if err = end.PreserveTail(t.Context(), z, end.EvidencePath(s), []byte("note"), nil); err != nil {
		t.Fatal(err)
	}
	z.setQuota(true, 0)
}

// alwaysFull cuts and returns EDQUOT, however long one waits.
type alwaysFull struct{ *zfsFull }

func (a alwaysFull) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := a.zfsFull.Open(ctx, name, flag, perm)
	return fullFile{f}, err
}

type fullFile struct{ vfs.File }

func (f fullFile) Truncate(ctx context.Context, size int64) error {
	return errors.Join(f.File.Truncate(ctx, size), syscall.EDQUOT)
}

// readEvidence wants the metadata of the descriptor.
func (f *opFile) Stat(ctx context.Context) (vfs.Info, error)  { return statOf(ctx, f.File) }
func (f fullFile) Stat(ctx context.Context) (vfs.Info, error) { return statOf(ctx, f.File) }
func (f *zfsFile) Stat(ctx context.Context) (vfs.Info, error) { return statOf(ctx, f.File) }

func statOf(ctx context.Context, f vfs.File) (vfs.Info, error) { return f.(vfs.Statter).Stat(ctx) }
