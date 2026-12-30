package daemoncli

// A cold start behind a power cut in the middle of a write (task ad5, T15; docs/spec/Takeover/13-building-the-messages.md, "An end that
// was never written"): real daemons, a real etcd, and the beginning of a frame at the end of an own journal.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// ownJournals are the directories of the own journals of node m that have a frame, the one with the youngest frame last.
func (l *coldLab) ownJournals(m int) (dirs []string) {
	l.t.Helper()
	young := map[string]int64{}
	root := filepath.Join(l.configs[m].ControlDir, "normal-journal", "origin-v3")
	if err := filepath.WalkDir(root, func(name string, d os.DirEntry, err error) error {
		if err != nil || filepath.Ext(name) != ".hfsn" || !strings.Contains(name, l.configs[m].NodeID) {
			return err
		}
		info, err := d.Info()
		if err == nil {
			young[filepath.Dir(name)] = max(young[filepath.Dir(name)], info.ModTime().UnixNano())
		}
		return err
	}); err != nil || len(young) == 0 {
		l.t.Fatal(young, err)
	}
	for dir := range young {
		dirs = append(dirs, dir)
	}
	slices.SortFunc(dirs, func(x, y string) int { return int(min(1, max(-1, young[x]-young[y]))) })
	return dirs
}

// lastFrame is the last file with a frame in dir, and its number.
func (l *coldLab) lastFrame(dir string) (name string, n uint64) {
	l.t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil {
		l.t.Fatal(err)
	}
	for _, f := range files {
		if at, ok := segment.FrameNumber(f.Name()); ok && at > n {
			name, n = filepath.Join(dir, f.Name()), at
		}
	}
	return name, n
}

// cutsNext puts the first bytes of a frame behind the last one of the youngest own journal of node m, all but a part of them: size 0 is
// none, and a negative size counts from the end. The daemon of the lab ended cleanly, and a guest that lost its power leaves no note of its ends.
func (l *coldLab) cutsNext(m, size int) (dir string, cut uint64) {
	l.t.Helper()
	dirs := l.ownJournals(m)
	dir = dirs[len(dirs)-1]
	name, n := l.lastFrame(dir)
	raw := l.nextFrame(name)
	if size < 0 {
		size += len(raw)
	}
	l.powerWent(m)
	if err := os.WriteFile(filepath.Join(dir, segment.FrameName(n+1)), raw[:size], 0o600); err != nil {
		l.t.Fatal(err)
	}
	return dir, n + 1
}

func (l *coldLab) powerWent(m int) {
	l.t.Helper()
	if err := os.Remove(filepath.Join(l.configs[m].ControlDir, endsFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		l.t.Fatal(err)
	}
}

// nextFrame is the frame of the file name again, as the one behind it.
func (l *coldLab) nextFrame(name string) []byte {
	l.t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		l.t.Fatal(err)
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		l.t.Fatal(err)
	}
	r.Sequence++
	if raw, err = record.EncodeNormal(r); err != nil {
		l.t.Fatal(err)
	}
	return raw
}

// finishes gives the command at m and takes the attempt to its end.
func (l *coldLab) finishes(m int, more ...string) (attempt string) {
	l.t.Helper()
	l.leads(m)
	attempt = l.cold(m, more...)
	if c := l.goesThroughIt(attempt); c.State != "FINISHED" || c.Attempt != attempt {
		l.t.Fatalf("%+v", c)
	}
	return attempt
}

// The power went in a write of C, of B, or of both, at some byte of the frame. The volume comes back with every write that a client was
// told of, whoever leads.
func TestAColdStartBehindACutWrite(t *testing.T) {
	for _, x := range []struct {
		name  string
		cuts  map[int]int
		leads int
	}{
		{"b0", map[int]int{1: 0}, 2},
		{"c100", map[int]int{2: 100}, 1},
		{"bc", map[int]int{1: -1, 2: -1}, 2},
	} {
		t.Run(x.name, func(t *testing.T) {
			l := newColdLab(t)
			l.allDown()
			for m, size := range x.cuts {
				l.cutsNext(m, size)
			}
			l.rises(1, 41)
			l.rises(2, 42)
			l.settled(1, 2)
			l.finishes(x.leads)
			l.servesAgain()
		})
	}
}
