package daemoncli

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
)

// marginTable is one line for each case, so that what was left of each bound is seen together.
type marginTable struct {
	mu    sync.Mutex
	lines []string
}

func (m *marginTable) add(line string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lines = append(m.lines, line)
}

const marginRow = "\n%-24s %9s %9s %9s %9s %9s %11s %11s %11s"

func (m *marginTable) print(t *testing.T) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	t.Logf("bytes, for each frame of the index and for the start at its most:"+marginRow+"%s",
		"case", "frames", "in place", "used", "bound", "left", "start", "bound", "left", strings.Join(m.lines, ""))
}

// bounded is what was used beside its bound.
type bounded struct {
	what        string
	used, bound int64
	sum         bool // over it the reserve did not hold; over another, only for a volume with more of that
}

// report prints and checks. Everything that is neither journal, payload nor index counts for
// the objects: their directories and identities, what the file system keeps for each, and
// the little that a workspace has besides. With copies all bounds are as many times as large.
// The bounds are those that a start reads from the journal.
func (v *smallVolume) report(full, end usage, started, low uint64) {
	v.t.Helper()
	journal := end.source - full.source
	all := int64(full.free) - int64(end.free)
	objects := all - end.index - end.payload - journal
	perObject := end.look.StartDisk - end.look.Index - end.look.PayloadPeak // and the fixed part
	most := int64(full.free) - int64(low)
	copies := int64(v.copies)
	rows := []bounded{
		{"all objects", objects, perObject, false},
		{"index.db of the new workspace", end.index, end.look.Index, false},
		{"index.db of the one before", full.index, full.look.Index, false},
		{"payload", end.payload, end.look.PayloadNow, false},
		{"sum: the start, when it was ready", int64(full.free) - int64(started), full.look.StartDisk, true},
		{"sum: the start, at its most", most, full.look.StartDisk, true},
		{"sum: start and stop, no journal", all - journal, end.look.StartDisk, true},
	}
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "\n%-38s %12s %12s %6s %12s", "bytes", "used", "bound", "", "left")
	sums, singles := 0, 0
	for _, r := range rows {
		bound, note := r.bound*copies, ""
		if r.used > bound {
			if note = "  MORE THAN THE BOUND"; r.sum {
				sums++
			} else {
				singles++
			}
		}
		_, _ = fmt.Fprintf(&b, "\n%-38s %12d %12d %4d %% %12d%s", r.what, r.used, bound, r.used*100/max(bound, 1), bound-r.used, note)
	}
	index := max(end.index, full.index)
	frame, bound := v.perFrame(&b, full, index)
	_, _ = fmt.Fprintf(&b, "\n%d objects, %d frames, %d of them in place; the start and stop took %d: index.db %d, payload %d, journal %d, all else %d", end.look.Objects, end.look.Frames, end.look.InPlace, all, end.index, end.payload, journal, objects)
	if v.says != nil {
		_, _ = fmt.Fprintf(&b, "\nZFS says: %s", v.says())
	}
	if v.copies > 1 {
		_, _ = fmt.Fprintf(&b, "\nthe bounds here are %d times those of the reserve, which does not know of copies", v.copies)
	}
	v.t.Log(b.String())
	v.margin(full.look, frame, bound, most)
	v.over(sums, singles)
}

// over fails the case for lines over their bound.
func (v *smallVolume) over(sums, singles int) {
	v.t.Helper()
	switch {
	case sums+singles > 0 && v.uncovered:
		v.t.Logf("%d lines are over their bound, which is known for such a dataset", sums+singles)
	case sums > 0:
		v.t.Errorf("%d sums are over their bound: the reserve does not hold here", sums)
	case singles > 0:
		v.t.Errorf("the sums hold here, but %d single bounds do not", singles)
	}
}

// margin adds the line of the case to the table of all.
func (v *smallVolume) margin(look fsservice.JournalLook, frame, frameBound, start int64) {
	d := func(n int64) string { return fmt.Sprint(n) }
	bound := look.StartDisk * int64(max(v.copies, 1))
	v.margins.add(fmt.Sprintf(marginRow, v.name, d(look.Frames), d(look.InPlace), d(frame), d(frameBound), d(frameBound-frame), d(start), d(bound), d(bound-start)))
}

// perFrame tells what the index took for each frame at the larger of its two sizes. In a history in place
// all of it counts for the frames in place, though the few files have their part: so the
// number is rather too high.
func (v *smallVolume) perFrame(b *strings.Builder, full usage, index int64) (used, bound int64) {
	frames, all, what := full.look.Frames, full.look.Index, "each frame"
	if v.history != 0 {
		const makes = 2 << 10 // the bound of a frame that makes something
		all -= (frames - full.look.InPlace) * makes
		frames, what = full.look.InPlace, "each frame in place"
	}
	copies := int64(v.copies)
	used, bound = index/max(frames, 1), all*copies/max(frames, 1)
	_, _ = fmt.Fprintf(b, "\nindex.db for %-24s %12d %12d %4d %% %12d", what, used, bound, used*100/max(bound, 1), bound-used)
	return used, bound
}
