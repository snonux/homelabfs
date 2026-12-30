//go:build linux

package daemoncli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Task 9d5: node C comes back on a volume that goes on (Takeover part 20).

func withLabGoesOn(c *Config) {
	withLabRetirement(c)
	c.AllOriginRetention = true
}

// goesOnLab is fullLab with both: C comes back, and A forgets what its checkpoints prove.
func goesOnLab(t *testing.T, more ...func(*Config)) (*labMounts, *coord.Memory, serveOptions, *cutJournals) {
	t.Helper()
	checkpoints := labRetireOptions().checkpoints
	x, m, o, c := cutLabFor(t, func(o *serveOptions) { o.checkpoints, o.timeout = checkpoints, defaultServeOptions.timeout }, append([]func(*Config){withLabGoesOn}, more...)...)
	o.checkpoints, o.timeout, x.limit = checkpoints, defaultServeOptions.timeout, 2*time.Minute
	return x, m, o, c
}

// turns makes n changes of file through both mounts, each synced, and returns the last one.
func (x *labMounts) turns(file []byte, round, n int) (last string) {
	x.t.Helper()
	for i := range n {
		last = fmt.Sprintf("round %d, turn %03d", round, i)
		x.untilRoom("WRITE", func() uint32 { return x.write(i%2*2, file, last) })
	}
	return last
}

// framesOfC are the frames of node C's journal in order.
func (x *labMounts) framesOfC() (out []record.NormalRecord) {
	x.t.Helper()
	err := filepath.WalkDir(filepath.Join(x.configs[2].ControlDir, "normal-journal"), func(p string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".hfsn") {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f, err := record.DecodeNormal(raw)
		out = append(out, f)
		return err
	})
	if err != nil {
		x.t.Fatal(err)
	}
	return out
}

func (x *labMounts) backServes(round int, file []byte, want string) {
	x.t.Helper()
	x.reviewBackServes(round, file, []byte(want))
}

// C stops and comes back four times, and between that the volume takes more changes than A's
// view has room for. C's reports name what lies above A's floor alone.
func TestLabRestartGoesOn(t *testing.T) {
	x, m, o, c := goesOnLab(t)
	file := x.create(0, "file")
	for round := range 4 {
		last := x.turns(file, round, 80)
		x.await("a checkpoint", func() bool { s := x.checkpoints(0); return s.Kept == nil && s.ProvenCut+33 > uint64(80*(round+1)) })
		x.stopOne(2)
		x.await("A's word", func() bool {
			log := x.logs[0].String()
			return strings.LastIndex(log, "node C is gone") > strings.LastIndex(log, "node C is back")
		})
		x.back(m, c.of(o), 8+round)
		x.backServes(round+1, file, last)
	}
	x.turns(file, 4, 20)
	reports := 0
	for _, f := range x.framesOfC() {
		p, ok := f.Payload.(record.LifetimeReport)
		if !ok {
			continue
		}
		reports++
		if p.Floor == nil || len(p.Fragments) > 70 || p.VerifiedThrough < 200 {
			t.Errorf("a report of %d fragments above %+v", len(p.Fragments), p.Floor)
		}
	}
	if reports != 4 {
		t.Errorf("%d reports", reports)
	}
	for _, m := range []int{0, 2} {
		if strings.Contains(x.logs[m].String(), labOver) {
			t.Errorf("daemon %d calls a good run over", m)
		}
	}
}

// C stops at each step of a write, with a floor below, and the volume goes on between.
func TestLabRestartGoesOnFromAnOpenWrite(t *testing.T) {
	x, m, o, c := goesOnLab(t)
	file := x.create(0, "file")
	for i, cut := range []struct {
		kind   uint16
		behind bool
		done   bool
	}{
		{record.NormalFragmentKind, false, false},
		{record.NormalFragmentKind, true, false},
		{record.NormalChoiceKind, false, false},
		{record.NormalChoiceKind, true, true},
		{record.NormalResultKind, false, true},
		{record.NormalResultKind, true, true},
	} {
		want := x.turns(file, i, 40)
		during := fmt.Sprintf("round %d, during! ", i) // as long
		c.again(cut.kind, cut.behind)
		x.endAt(c, i%2*2, 7, x.writeArgs(file, during))
		if cut.done {
			want = during
		}
		x.back(m, c.of(o), 8+i)
		x.backServes(i+1, file, want)
	}
	x.turns(file, 6, 40)
	x.await("a checkpoint of the last turns", func() bool { // ProvenCut is 0 between a checkpoint and its proof
		s := x.checkpoints(0)
		return s.Err == nil && s.Kept == nil && s.ProvenCut >= 200
	})
}

// C's disk was set back to an earlier state of itself. Each frame there is whole, and node A
// has forgotten what the disk lost: the floor alone tells. C stays out for good.
func TestLabRestartGoesOnRefusesAnOldDisk(t *testing.T) {
	x, m, o, c := goesOnLab(t)
	file := x.create(0, "file")
	last := x.turns(file, 0, 20)
	x.reviewGone()
	x.back(m, c.of(o), 8)
	x.backServes(1, file, last)
	x.turns(file, 1, 20)
	journal, old := filepath.Join(x.configs[2].ControlDir, "normal-journal"), filepath.Join(t.TempDir(), "old")
	if err := os.CopyFS(old, os.DirFS(journal)); err != nil {
		t.Fatal(err)
	}
	x.turns(file, 2, 80)
	x.reviewGone()
	if err := os.RemoveAll(journal); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(journal, os.DirFS(old)); err != nil {
		t.Fatal(err)
	}
	private := func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			err = os.Chmod(p, 0o600)
		} else if err == nil {
			err = os.Chmod(p, 0o700)
		}
		return err
	}
	if err := filepath.WalkDir(journal, private); err != nil {
		t.Fatal(err)
	}
	x.back(m, c.of(o), 9)
	x.await("C's refusal", func() bool { return strings.Contains(x.logs[2].String(), "restart driver failed") })
	if log := x.logs[2].String(); !strings.Contains(log, recovery.ErrBelowFloor.Error()) || x.allReady() {
		t.Fatalf("C serves with an old disk, or gives another reason: %s", log)
	}
}
