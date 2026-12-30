//go:build linux

package daemoncli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// reviewLose takes C's last journal frame away whole, as a disk that lied about its sync.
func reviewLose(t *testing.T, x *labMounts) {
	t.Helper()
	last := ""
	err := filepath.WalkDir(filepath.Join(x.configs[2].ControlDir, "normal-journal"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".hfsn") && filepath.Base(p) > filepath.Base(last) {
			last = p
		}
		return err
	})
	if err != nil || last == "" {
		t.Fatal(last, err)
	}
	if err := os.Remove(filepath.Join(x.configs[2].ControlDir, endsFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(last); err != nil {
		t.Fatal(err)
	}
}

// C synced its fragment and told A so (DURABLE), and only then stopped, before its choice.
// Its disk then lacks or damaged exactly that frame. Lab-mount.md, "Limits", and
// stage-then-DECLINE, condition 5: C stays out.
func TestReviewStageFragmentThatWasDurable(t *testing.T) {
	for name, damage := range map[string]func(*testing.T, *labMounts){
		"damaged": func(t *testing.T, x *labMounts) { reviewTear(t, x, 9) },
		"empty":   func(t *testing.T, x *labMounts) { reviewTear(t, x, 0) },
		"gone":    reviewLose,
	} {
		t.Run(name, func(t *testing.T) {
			x, m, o, c := cutLab(t)
			file := x.create(0, "file")
			if st := x.write(0, file, "before"); st != 0 {
				t.Fatal(st)
			}
			c.arm(record.NormalChoiceKind, false) // the fragment is synced and said to be durable
			x.endAt(c, 0, 7, x.writeArgs(file, "during"))
			damage(t, x)
			x.back(m, o, 8)
			x.await("C's word", func() bool {
				l := x.logs[2].String()
				return strings.Contains(l, "restart driver failed") || strings.Contains(l, "restart driver stopped") || strings.Contains(l, "has ended")
			})
			if l := x.logs[2].String(); strings.Contains(l, "has ended") {
				i := strings.Index(l, "the write that was open")
				t.Fatalf("C came back although A had been told that the frame was durable: %s", l[i:min(len(l), i+160)])
			}
		})
	}
}

// The last change that the volume has room for never came to C's disk.
func TestReviewStageWhenFull(t *testing.T) {
	x, m, o, c := fullLab(t)
	file := x.create(0, "file")
	for i := range 60 {
		if st := x.write(0, file, "n"+itoa(100+i)); st != 0 {
			t.Fatalf("WRITE %d: %d", i, st)
		}
	}
	c.arm(record.NormalFragmentKind, false)
	x.endAt(c, 0, 7, x.writeArgs(file, "last"))
	x.back(m, o, 8)
	x.await("C's return", x.allReady)
	x.again("A's client", func() bool { got, ok := x.tryRead(0, file); return ok && x.same(got, "n159") })
}
