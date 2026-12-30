package simtest

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// copyDir is where r has its copy of s, or what was set aside of it.
func copyDir(s record.OriginStream, aside bool) string {
	root := "replica-v3/"
	if aside {
		root += "divergent-evidence/"
	}
	return strings.Replace(segment.OriginDirectory(s), "origin-v3/", root, 1)
}

// badCopy is a fixture that is behind the checkpoint p, whose copy of C's stream has a bad byte.
func badCopy(t *testing.T, seed uint64) (f *resyncFixture, p *pinned, s record.OriginStream, bad string) {
	f = newResyncFixture(t, seed, vfs.Lose)
	p, s = f.behind(), f.w.Stream(NodeC)
	bad = f.entries(copyDir(s, false))[0].Name
	f.flip(copyDir(s, false) + "/" + bad)
	f.disk.Crash()
	return f, p, s, bad
}

// aside wants the damaged file of the copy of s among the evidence, and a note of the loss.
func (f *resyncFixture) copyAside(s record.OriginStream, bad string) {
	f.t.Helper()
	f.readFile(copyDir(s, true) + "/" + bad)
	if _, err := f.disk.Stat(f.ctx, receiver.LostRoot); err != nil {
		f.t.Fatal(err)
	}
}

// The copy is replaced by a node that mends and knows all that it confirmed. Else it stays as it is
// and stops the install, before another copy is changed.
func TestADamagedCopyIsReplacedOnlyByANodeThatKnowsWhatItConfirmed(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*receiver.Config){
		"mends nothing":              func(c *receiver.Config) { c.Mends = false },
		"an own journal is not read": func(c *receiver.Config) { c.EarlierUnknown = true },
		"":                           nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, p, s, bad := badCopy(t, 7860)
			if err := f.tryOpen(f.disk, edit); err != nil {
				t.Fatal(err)
			}
			if st := f.r.Status(s); st.State != receiver.StateFailed {
				t.Fatalf("%+v", st)
			}
			_, good := f.holders(p, -1)
			_, err := f.r.AdvanceResync(f.ctx, f.resync(p, good))
			if edit != nil {
				if err == nil {
					t.Fatal("installed")
				}
				f.readFile(copyDir(s, false) + "/" + bad)
				for other := range f.frames {
					if other != s && len(f.anchors(other)) != 0 {
						t.Fatal("another copy was changed")
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			f.copyAside(s, bad)
			f.replay(p)
			if n := f.claimed(s); n != uint64(len(f.frames[s])) {
				t.Fatal("confirmed up to", n)
			}
			f.crash()
		})
	}
}

// The install that a power cut ended behind its first changed copy finishes also if another copy
// went bad meanwhile.
func TestAnUnfinishedInstallReplacesADamagedCopy(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 7861, vfs.Lose)
	p := f.behind()
	f.stopAnchored(p)
	var s record.OriginStream
	for other := range f.frames {
		if len(f.anchors(other)) == 0 {
			s = other
		}
	}
	bad := f.entries(copyDir(s, false))[0].Name
	f.flip(copyDir(s, false) + "/" + bad)
	f.disk.Crash()
	f.mustOpen()
	if !f.finishResync() {
		t.Fatal("not finished")
	}
	f.copyAside(s, bad)
	f.replay(p)
	f.crash()
}

// A power cut at each change from the first copy on. The next start ends the install, and the
// damaged copy is kept.
func TestAPowerCutWhileADamagedCopyIsReplaced(t *testing.T) {
	t.Parallel()
	for n := 0; ; n += 2 {
		f, p, s, bad := badCopy(t, 7862)
		d := &stopDisk{Simulator: f.disk, left: 1 << 30}
		if err := f.tryOpen(d, nil); err != nil {
			t.Fatal(err)
		}
		_, good := f.holders(p, -1)
		rs := f.resync(p, good)
		rs.Failpoint = func(at string) error {
			if at == "root/baseline" {
				d.left = n
			}
			return nil
		}
		_, err := f.r.AdvanceResync(f.ctx, rs)
		if err == nil {
			if n < 10 {
				t.Fatal("too few steps", n)
			}
			return
		}
		if !errors.Is(err, errCrash) {
			t.Fatal(n, err)
		}
		f.disk.Crash()
		f.mustOpen()
		rs.Failpoint = nil
		if _, err := f.r.AdvanceResync(f.ctx, rs); err != nil {
			t.Fatal(n, err)
		}
		f.copyAside(s, bad)
		f.replay(p)
	}
}
