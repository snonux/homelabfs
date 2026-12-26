package receiver

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Seventh review of cl5 (REVIEW-cl5-7.md): damage that is not ErrCorrupt, and every file that a copy has.

// rcl7Unreadable gives EIO for each read of one file, which is what ZFS and btrfs answer for a block whose check
// sum is wrong. Neither ever gives bytes that were not written.
type rcl7Unreadable struct {
	segment.Backend
	name string
}

type rcl7File struct{ rcl7Whole }

// rcl7Whole is what the journal asks of a file.
type rcl7Whole interface {
	vfs.File
	Stat(context.Context) (vfs.Info, error)
}

func (rcl7File) ReadAt(context.Context, []byte, int64) (int, error) { return 0, syscall.EIO }

func (b rcl7Unreadable) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flag, mode)
	if err == nil && name == b.name {
		f = rcl7File{f.(rcl7Whole)}
	}
	return f, err
}

// rcl7Two is a disk with three frames of f and one of g, both confirmed.
func rcl7Two(t *testing.T) (c *vfstest.Cut, f, g *foreign) {
	t.Helper()
	c = rcl5eDisk(t)
	r, err := starts(t, c, 62)
	if err != nil {
		t.Fatal(err)
	}
	f, g = newForeign(t, origins[0]), newForeign(t, origins[1])
	for _, raw := range [][]byte{f.next(), f.next(), f.next(), g.next()} {
		if _, err := r.Ingest(t.Context(), id(30), raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	return c, f, g
}

// rcl7Goes starts the node on b, and reports whether f is closed or lacks frames, whether g takes its next frame, and the trace.
func rcl7Goes(t *testing.T, c *vfstest.Cut, b segment.Backend, f, g *foreign) (took, trace bool, wrong error) {
	t.Helper()
	r, err := starts(t, b, 63, 62)
	if err != nil {
		return false, false, err
	}
	st := r.Status(f.stream)
	if wrong = r.streams[f.stream].err; wrong == nil && (st.State == StateFailed || st.Through < 3) {
		wrong = errors.New("it is short")
	}
	reply, err := r.Ingest(t.Context(), id(30), g.next())
	c.Crash()
	_, none := c.Stat(t.Context(), lostRoot)
	return err == nil && reply.Action == Appended, none == nil, wrong
}

// S2. The disk answers EIO for a frame of f: the block is damaged. f is closed and the daemon says so; g takes frames, and
// there is no trace. This is Q6 as ZFS shows it.
func TestRcl7S2_ADamagedBlockLeavesNoTrace(t *testing.T) {
	for n := 1; n <= 3; n++ {
		c, f, g := rcl7Two(t)
		took, trace, wrong := rcl7Goes(t, c, rcl7Unreadable{c, copyFile(f.stream, n)}, f, g)
		if wrong == nil || !errors.Is(wrong, syscall.EIO) {
			t.Fatalf("frame %d: f is not closed for EIO: %v", n, wrong)
		}
		if took && !trace {
			t.Errorf("frame %d of f cannot be read (%v); g took a frame, and there is no trace", n, wrong)
		}
	}
}

// Every file below the journal root in turn is lost, cut in half, emptied and changed. If the daemon sees that f is
// wrong, g may take a frame only with the trace. Red: a changed byte is ErrFrame of the record, not ErrCorrupt (S2).
func TestRcl7S2_EveryFileOfACopyDamaged(t *testing.T) {
	c, _, _ := rcl7Two(t)
	files := rcl7Files(t, c, ".")
	seen := 0
	for _, name := range files {
		for how, change := range map[string]func(raw []byte) []byte{
			"gone": nil, "emptied": func([]byte) []byte { return nil }, "half": func(raw []byte) []byte { return raw[:len(raw)/2] },
			"changed": func(raw []byte) []byte { raw[len(raw)/2] ^= 1; return raw },
		} {
			c, f, g := rcl7Two(t)
			rcl7Change(t, c, name, change)
			took, trace, wrong := rcl7Goes(t, c, c, f, g)
			if wrong != nil {
				seen++
			}
			if wrong != nil && took && !trace {
				t.Errorf("%s %s: the daemon says %q, g took a frame, no trace", name, how, wrong)
			}
		}
	}
	if seen == 0 {
		t.Error("this shows nothing")
	}
}

func rcl7Files(t *testing.T, c *vfstest.Cut, dir string) (out []string) {
	t.Helper()
	names, err := listNames(t.Context(), c, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		name = path.Join(dir, name)
		if info, err := c.Stat(t.Context(), name); err != nil {
			t.Fatal(err)
		} else if info.Mode.IsDir() {
			out = append(out, rcl7Files(t, c, name)...)
		} else {
			out = append(out, name)
		}
	}
	return out
}

func rcl7Change(t *testing.T, c *vfstest.Cut, name string, change func([]byte) []byte) {
	t.Helper()
	if change == nil {
		if err := errors.Join(c.Unlink(t.Context(), name), c.SyncDir(t.Context(), path.Dir(name))); err != nil {
			t.Fatal(err)
		}
		return
	}
	info, err := c.Stat(t.Context(), name)
	raw := make([]byte, info.Size)
	if err == nil && len(raw) > 0 {
		f, openErr := c.Simulator.Open(t.Context(), name, 0, 0)
		if openErr != nil {
			t.Fatal(openErr)
		}
		_, err = f.ReadAt(t.Context(), raw, 0)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 0 {
		raw = change(raw)
	}
	rcl5ePut(t, c, name, raw)
}

// S6. The copy of an origin that left S lost a confirmed frame, or is damaged. The receiver sees it (StateLost,
// StateFailed) while it looks whether that copy's checkpoint may be written again. Another copy takes a frame, and there is no
// trace. The table says that "the next start's load judges the disk"; load is never called for a departed origin.
func TestRcl7S6_ADepartedCopyThatLostLeavesNoTrace(t *testing.T) {
	for name, change := range map[string]func([]byte) []byte{"a confirmed frame is gone": nil, "half of the first frame is gone": func(raw []byte) []byte { return raw[:len(raw)/2] }} {
		t.Run(name, func(t *testing.T) {
			l, f := keptLab(t, true)
			fillOwn(t, l, 9)
			l.ingest(f.next())
			l.flush()
			n := 2
			if change != nil {
				n = 1
			}
			rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, n), change)
			for launch := byte(61); launch <= 62; launch++ { // and the next start does not either
				l.self.Incarnation = id(launch)
				l.mustKeep(l.sim, true, origins[0])
				fillOwn(t, l, int(l.own.Next())+16) //nolint:gosec // small
				l.flush()
				l.flush()
				st := l.rcv.Status(f.stream)
				if st.State != StateLost && st.State != StateFailed {
					t.Fatalf("the loss is not seen: %+v", st)
				}
				g := newForeign(t, origins[1])
				reply, err := l.rcv.Ingest(t.Context(), id(30), g.next())
				if err != nil {
					t.Fatal(err)
				}
				if _, err := l.sim.Stat(t.Context(), lostRoot); err != nil {
					t.Errorf("start %d: the departed copy is %v, another copy answered %v, no trace", launch, st.State, reply.Action)
				}
			}
		})
	}
}

// S7. A place that the word list of TestCl5EveryPlaceThatLearnsOfALossIsInTheTable cannot see: Receiver.Holds reads a
// frame of a copy again and finds that it is gone or changed. It uses none of the words, so it is in no row. The copy stays
// OK, it takes its next frame, and there is no trace.
func TestRcl7S7_HoldsLearnsOfDamageAndIsInNoRow(t *testing.T) {
	for name, change := range map[string]func([]byte) []byte{"gone": nil, "changed": func(raw []byte) []byte { raw[len(raw)/2] ^= 1; return raw }} {
		c := rcl5eDisk(t)
		r, err := starts(t, c, 62)
		if err != nil {
			t.Fatal(err)
		}
		f := newForeign(t, origins[0])
		for range 2 {
			if _, err := r.Ingest(t.Context(), id(30), f.next()); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(f.frames[0])
		if err != nil {
			t.Fatal(err)
		}
		rcl7Change(t, c, copyFile(f.stream, 1), change)
		seen := r.Holds(t.Context(), ref)
		if seen == nil || errors.Is(seen, ErrNotYet) {
			t.Fatalf("%s: not seen: %v", name, seen)
		}
		reply, err := r.Ingest(t.Context(), id(30), f.next())
		c.Crash()
		if _, none := c.Stat(t.Context(), lostRoot); err == nil && reply.Action == Appended && none != nil {
			t.Errorf("%s: Holds says %q, the copy is %v and took frame %d, no trace", name, seen, r.Status(f.stream).State, reply.Through)
		}
	}
}
