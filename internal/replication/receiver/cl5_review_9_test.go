package receiver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Ninth review of cl5 (REVIEW-cl5-9.md), part 1: the second look (secondlook.go). The names with W are findings and
// red, the others are guards.

var threeEach = segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8}

// rcl9Copy is a disk with a copy of whole frames that a checkpoint confirms up to its last one. trimmed: it begins at an
// anchor, with frame 7.
func rcl9Copy(t *testing.T, whole int, trimmed bool) (*lab, *foreign) {
	t.Helper()
	l, f := cutLab(t, whole, threeEach)
	l.flush()
	if !trimmed {
		return l, f
	}
	basis := record.NormalRef{Stream: streamOf(id(77)), Sequence: 3, Creator: launchOf(id(77)), Kind: record.NormalSourceReleaseKind, SHA256: sha256.Sum256([]byte("release"))}
	anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 2, First: 7, PreviousSeal: sha256.Sum256(sealOf(t, threeEach, 1)), LastHash: sha256.Sum256(f.frames[5]), Basis: segment.AnchorRelease, Ref: basis, Checkpoint: sha256.Sum256([]byte("checkpoint"))})
	if err != nil {
		t.Fatal(err)
	}
	put(t, l.sim, replicaDirectory(f.stream)+"/"+segment.OriginAnchorName(2), anchor, true)
	gone := []string{sealFile(f.stream, 0), sealFile(f.stream, 1)}
	for n := 1; n <= 6; n++ {
		gone = append(gone, copyFile(f.stream, n))
	}
	for _, name := range gone {
		rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, name, nil)
	}
	return l, f
}

// rcl9Faults are what a disk does to one file whose bytes were synced.
var rcl9Faults = map[string]func([]byte) []byte{
	"gone":           nil,
	"one bit":        func(raw []byte) []byte { raw[len(raw)/2] ^= 1; return raw },
	"half":           func(raw []byte) []byte { return raw[:len(raw)/2] },
	"zeros":          func(raw []byte) []byte { clear(raw); return raw },
	"zeros from 150": func(raw []byte) []byte { clear(raw[min(150, len(raw)/2):]); return raw },
	"empty":          func(raw []byte) []byte { return raw[:0] },
}

// rcl9Ends are what a power cut leaves of the next frame, which nobody confirmed.
var rcl9Ends = map[string]func([]byte) []byte{
	"no end":       nil,
	"a cut frame":  func(raw []byte) []byte { return raw[:150] },
	"an empty one": func([]byte) []byte { return nil },
	"zeros":        func(raw []byte) []byte { return append(bytes.Clone(raw[:150]), make([]byte, len(raw)-150)...) },
	"any bytes":    func(raw []byte) []byte { return bytes.Repeat([]byte{7}, len(raw)+30) },
}

// rcl9Hows are the conditions under which the open takes no end away.
var rcl9Hows = map[string]func(*lab, *Config, *bool){
	"as it is":              func(*lab, *Config, *bool) {},
	"an own journal is cut": func(_ *lab, c *Config, _ *bool) { c.EarlierUnknown = true },
	"no room":               func(l *lab, c *Config, full *bool) { *full = true; c.Backend = rcl9Full(l, full) },
	"no room, own journal cut": func(l *lab, c *Config, full *bool) {
		*full = true
		c.Backend = rcl9Full(l, full)
		c.EarlierUnknown = true
	},
	"one read of the store fails": func(_ *lab, c *Config, _ *bool) { c.Covered = rcl9Store(1) },
}

func rcl9Full(l *lab, full *bool) segment.Backend {
	return rcl8Disk{l.sim, func(op, _ string) error {
		if *full && op == "create" {
			return syscall.ENOSPC
		}
		return nil
	}}
}

// rcl9Store is a closure store that covers nothing, and that cannot be read the first fails times.
func rcl9Store(fails int) func(context.Context, record.OriginStream) (*record.NormalRef, error) {
	return func(context.Context, record.OriginStream) (*record.NormalRef, error) {
		if fails--; fails >= 0 {
			return nil, errNoStore
		}
		return nil, nil
	}
}

// rcl9Files are the files of the copy, of which each one was synced and is still needed.
func rcl9Files(t *testing.T, l *lab, f *foreign) []string {
	return slices.Sorted(maps.Keys(treeOf(t, l.sim, replicaDirectory(f.stream))))
}

// Each file of a copy, frame, seal and anchor, is lost or changed in six ways, before each end that a power cut leaves,
// under each condition that the cures spare, for whole and for trimmed copies. All frames were confirmed. No other copy
// takes a frame before the disk has its trace. Left out: a lost seal (W1).
func TestRcl9EveryLossBeforeEveryEnd(t *testing.T) {
	unmarked, all := map[string]int{}, 0
	for _, trimmed := range []bool{false, true} {
		for whole := 7; whole <= 10; whole++ {
			l, f := rcl9Copy(t, whole, trimmed)
			for at, name := range rcl9Files(t, l, f) {
				for fault := range rcl9Faults {
					if strings.HasSuffix(name, ".seal") && (fault == "gone" || fault == "half" || fault == "empty") {
						continue // W1
					}
					for end := range rcl9Ends {
						for how := range rcl9Hows {
							all++
							if !rcl9Marked(t, whole, trimmed, at, fault, end, how) {
								unmarked[fmt.Sprintf("trimmed %v, %d whole, %s: %s", trimmed, whole, path.Base(name), fault)]++
							}
						}
					}
				}
			}
		}
	}
	for _, what := range slices.Sorted(maps.Keys(unmarked)) {
		t.Errorf("%s: in %d of %d cases another copy takes a frame, and there is no trace", what, unmarked[what], len(rcl9Ends)*len(rcl9Hows))
	}
	t.Logf("%d cases", all)
}

func rcl9Marked(t *testing.T, whole int, trimmed bool, at int, fault, end, how string) bool {
	t.Helper()
	l, f := rcl9Copy(t, whole, trimmed)
	name := rcl9Files(t, l, f)[at]
	if cut := rcl9Ends[end]; cut != nil {
		put(t, l.sim, copyFile(f.stream, whole+1), cut(bytes.Clone(f.frames[whole])), true)
	}
	rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, name, rcl9Faults[fault])
	full := false
	r := rcl8Open(t, l, func(c *Config) { rcl9Hows[how](l, c, &full) })
	full = false
	reply, err := r.Ingest(t.Context(), id(30), newForeign(t, origins[1]).next())
	return rcl8Trace(t, l) || err != nil || reply.Action != Appended
}

// The opposite: the same ends, and nothing else. Nothing was lost, so there is no trace. A copy that stays closed is
// named in the status.
func TestRcl9NoLossBeforeAnyEnd(t *testing.T) {
	for _, trimmed := range []bool{false, true} {
		for whole := 7; whole <= 10; whole++ {
			for end, cut := range rcl9Ends {
				for how, change := range rcl9Hows {
					if how == "one read of the store fails" && (end == "zeros" || end == "any bytes") {
						continue // W2
					}
					l, f := rcl9Copy(t, whole, trimmed)
					if cut != nil {
						put(t, l.sim, copyFile(f.stream, whole+1), cut(bytes.Clone(f.frames[whole])), true)
					}
					full := false
					r := rcl8Open(t, l, func(c *Config) { change(l, c, &full) })
					full = false
					if _, err := r.Ingest(t.Context(), id(30), newForeign(t, origins[1]).next()); err != nil || rcl8Trace(t, l) {
						t.Errorf("trimmed %v, %d whole, %s, %s: trace %v, %v; %v", trimmed, whole, end, how, rcl8Trace(t, l), err, r.streams[f.stream].err)
					}
					named := slices.ContainsFunc(r.Refused(), func(c RefusedCopy) bool { return c.Stream == f.stream && c.Err != nil })
					if (r.Status(f.stream).State == StateFailed) != named {
						t.Errorf("trimmed %v, %d whole, %s, %s: closed, and nobody hears of it", trimmed, whole, end, how)
					}
				}
			}
		}
	}
}

// W1. The seal of a full instance is lost: 80 synced bytes, and the node had confirmed frames behind them. The read then
// runs over the limit of an instance, and the error is "journal segment limit". So the disk's loss passes for a limit.
func TestRcl9W1_ALostSealIsCalledALimit(t *testing.T) {
	l, f := rcl9Copy(t, 7, false)
	rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, sealFile(f.stream, 1), nil)
	r := rcl8Open(t, l, func(*Config) {})
	if _, err := r.Ingest(t.Context(), id(30), newForeign(t, origins[1]).next()); err != nil {
		t.Fatal(err)
	}
	if err := r.streams[f.stream].err; !rcl8Trace(t, l) {
		t.Errorf("a synced file is gone, another copy took a frame, and there is no trace: %v", err)
	}
}

// W2. An own journal and a copy are cut by the same power cut, or the copy's last file has zeros. The open does not ask
// the closure checkpoint then, so the second look asks for the first time, and one failed read makes the trace: U2 again.
func TestRcl9W2_OneFailedReadThatTheSecondLookAsksFirst(t *testing.T) {
	for how, c := range map[string]struct {
		unknown bool
		end     string
	}{"an own journal is cut": {true, "a cut frame"}, "zeros at the end": {false, "zeros"}} {
		l, f := rcl9Copy(t, 7, false)
		put(t, l.sim, copyFile(f.stream, 8), rcl9Ends[c.end](bytes.Clone(f.frames[7])), true)
		r := rcl8Open(t, l, func(cfg *Config) { cfg.EarlierUnknown, cfg.Covered = c.unknown, rcl9Store(1) })
		if rcl8Trace(t, l) {
			t.Errorf("%s: nothing was lost, one read failed, and the disk has a trace: %v", how, r.streams[f.stream].err)
		}
	}
}

// W3. The first look fails once, and the copy, which reads whole a moment later, ends before a frame that this node
// confirmed. The second look does not compare it with the checkpoints then.
func TestRcl9W3_AShortCopyAndOneFailedRead(t *testing.T) {
	l, f := rcl9Copy(t, 8, false)
	rcl7Change(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, 8), nil)
	failed := false
	r := rcl8Open(t, l, func(c *Config) {
		c.Backend = rcl8Disk{l.sim, func(op, name string) error {
			if op == "open" && !failed && strings.HasPrefix(name, replicaDirectory(f.stream)) {
				failed = true
				return syscall.EIO
			}
			return nil
		}}
	})
	reply, err := r.Ingest(t.Context(), id(30), newForeign(t, origins[1]).next())
	if took := err == nil && reply.Action == Appended; took && !rcl8Trace(t, l) {
		t.Errorf("confirmed frame 8 is gone, another copy took a frame, and there is no trace: %v", r.streams[f.stream].err)
	}
	again := rcl8Open(t, l, func(*Config) {})
	t.Logf("the next start: trace %v, %v", rcl8Trace(t, l), again.Status(f.stream).State)
}

// W4. U5 for a seal. The power goes within the write of a seal, and the disk keeps its length and zeros.
func TestRcl9W4_APowerCutThatLeavesZerosInASeal(t *testing.T) {
	refused, traces := 0, 0
	for seed := range uint64(60) {
		sim, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Tear, NamespaceLoss: vfs.Keep})
		if err != nil {
			t.Fatal(err)
		}
		l, f := cutLabOn(t, sim, twoEach) // two frames, so the next one writes the seal before it
		l.flush()
		c := &vfstest.Cut{Simulator: sim, Left: -1, Part: 1}
		r := rcl8Open(t, l, func(cfg *Config) { cfg.Backend = c })
		c.Left = 1
		if _, err = r.Ingest(t.Context(), id(30), f.frames[2]); !c.Hit || err == nil {
			t.Fatalf("no cut: %v", err)
		}
		sim.Crash()
		l.open()
		if l.rcv.Status(f.stream).State == StateFailed {
			refused++
		}
		if rcl8Trace(t, l) {
			traces++
		}
	}
	if traces > 0 {
		t.Errorf("60 power cuts within the write of a seal, nothing confirmed was lost: %d copies do not open, %d disks have a trace", refused, traces)
	}
}
