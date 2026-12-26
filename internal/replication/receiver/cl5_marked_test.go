package receiver

import (
	"bytes"
	"context"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// The warning of the eighth review (REVIEW-cl5-8.md, "Attack first"), written before the cures of
// U1 and U2: a copy that ends in a cut frame which nobody confirmed is no damage, also when the
// end cannot be set aside or the closure checkpoint fails one read. A disk whose copy ends that way
// AND that lost or changed something before the end must still be marked. So each loss below is
// put before the same cut end, under each condition that the cures spare, and the disk has the
// trace before another copy takes a frame.

// cl5Before are losses before the cut end: frames 1 to 3 are whole and frame 4 is cut.
var cl5Before = map[string]func(t *testing.T, l *lab, f *foreign) (covered *record.NormalRef){
	"a frame within is gone": func(t *testing.T, l *lab, f *foreign) *record.NormalRef {
		rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, 2), nil)
		return nil
	},
	"a frame within has a changed byte": func(t *testing.T, l *lab, f *foreign) *record.NormalRef {
		rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, 2), func(raw []byte) []byte { raw[len(raw)/2] ^= 1; return raw })
		return nil
	},
	"a frame within is half": func(t *testing.T, l *lab, f *foreign) *record.NormalRef {
		rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, 1), func(raw []byte) []byte { return raw[:len(raw)/2] })
		return nil
	},
	"the last whole frame, which the checkpoint names, is gone": func(t *testing.T, l *lab, f *foreign) *record.NormalRef {
		rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, 3), nil)
		return nil
	},
	"the last whole frame, which the checkpoint names, has a changed byte": func(t *testing.T, l *lab, f *foreign) *record.NormalRef {
		rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, 3), func(raw []byte) []byte { raw[len(raw)/2] ^= 1; return raw })
		return nil
	},
	"another frame lies where the checkpoint names one": func(t *testing.T, l *lab, f *foreign) *record.NormalRef {
		rcl5ePut(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, 3), swapped(f, 3))
		return nil
	},
	"another frame lies where the closure checkpoint names one": func(t *testing.T, l *lab, f *foreign) *record.NormalRef {
		rcl5ePut(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, 2), swapped(f, 2))
		ref := f.ref(2)
		return &ref
	},
	"the closure checkpoint names the cut frame": func(t *testing.T, l *lab, f *foreign) *record.NormalRef {
		ref := f.ref(4)
		return &ref
	},
}

func TestCl5ACutEndAndALossBeforeItIsStillMarked(t *testing.T) {
	for name, lose := range cl5Before {
		for how, change := range map[string]func(l *lab, c *Config, full *bool, covered *record.NormalRef){
			"as it is": func(_ *lab, c *Config, _ *bool, covered *record.NormalRef) {
				c.Covered = func(context.Context, record.OriginStream) (*record.NormalRef, error) { return covered, nil }
			},
			"an own journal is cut too": func(_ *lab, c *Config, _ *bool, covered *record.NormalRef) {
				c.EarlierUnknown = true
				c.Covered = func(context.Context, record.OriginStream) (*record.NormalRef, error) { return covered, nil }
			},
			"no room to set the end aside (U1)": func(l *lab, c *Config, full *bool, covered *record.NormalRef) {
				*full = true
				c.Backend = rcl8Disk{l.sim, func(op, _ string) error {
					if *full && op == "create" {
						return syscall.ENOSPC
					}
					return nil
				}}
				c.Covered = func(context.Context, record.OriginStream) (*record.NormalRef, error) { return covered, nil }
			},
			"one read of the closure checkpoint fails (U2)": func(_ *lab, c *Config, _ *bool, covered *record.NormalRef) {
				asked := 0
				c.Covered = func(context.Context, record.OriginStream) (*record.NormalRef, error) {
					if asked++; asked == 1 {
						return nil, errNoStore
					}
					return covered, nil
				}
			},
		} {
			for end, cut := range map[string]func(whole []byte) []byte{
				"half a frame":                func(whole []byte) []byte { return whole[:150] },
				"a frame's length with zeros": func(whole []byte) []byte { return append(bytes.Clone(whole[:150]), make([]byte, len(whole)-150)...) },
			} {
				cl5LostBefore(t, name+", "+how+", "+end, lose, change, cut)
			}
		}
	}
}

func cl5LostBefore(t *testing.T, name string, lose func(*testing.T, *lab, *foreign) *record.NormalRef, change func(*lab, *Config, *bool, *record.NormalRef), cut func([]byte) []byte) {
	t.Helper()
	{
		{
			l, f := cutLab(t, 3, twoEach)
			l.flush() // the checkpoint names frame 3
			put(t, l.sim, copyFile(f.stream, 4), cut(f.frames[3]), true)
			covered := lose(t, l, f)
			full := false
			r := rcl8Open(t, l, func(c *Config) { change(l, c, &full, covered) })
			wasFull := full
			full = false // and there is room again
			reply, err := r.Ingest(t.Context(), id(30), newForeign(t, origins[1]).next())
			took := err == nil && reply.Action == Appended
			if trace := rcl8Trace(t, l); took && !trace || !wasFull && !trace {
				t.Errorf("%s: another copy took a frame: %v; trace %v; the copy: %v", name, took, trace, r.streams[f.stream].err)
			}
		}
	}
}
