package diskfill

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// newDisk puts a new disk of C in the place of the older one, as node-init and mkdir make it. The last one of C is gone.
func (w *world) newDisk() Input {
	w.t.Helper()
	dir := filepath.Join(w.t.TempDir(), "control")
	w.ok(os.MkdirAll(filepath.Join(dir, journalName), 0o700), os.WriteFile(filepath.Join(dir, "node.json"), []byte(`{"format_version":1,"node_id":"`+id(nodeC).String()+`"}`), 0o600))
	w.dirs["older"] = dir
	in := w.input()
	in.NewDisk = true
	return in
}

// A new disk gets all that the other two have, and a stop behind any of its writes leaves a disk that no daemon starts on until the same command
// has ended. Another start can follow then.
func TestANewDiskIsFilledBehindAStopAnywhere(t *testing.T) {
	seen, lostBefore := map[string]bool{}, map[fsapi.UUID]bool(nil)
	for stop := 0; ; stop++ {
		w := newWorld(t)
		w.usual()
		w.join("a", nodeC, 23, 1)
		in, n := w.newDisk(), 0
		_, err := w.fill(in, func(what string) error {
			if n++; n > stop {
				return fmt.Errorf("%s: %w", what, errStop)
			}
			seen[what] = true
			return nil
		})
		if err != nil {
			if !errors.Is(err, errStop) {
				t.Fatal(err)
			}
			if err := cluster.CheckNotShut(in.Control); !errors.Is(err, cluster.ErrFilling) {
				t.Fatalf("a daemon would start behind stop %d: %v", stop, err)
			}
			if p, err := w.fill(in, nil); err != nil || !p.Begun {
				t.Fatalf("again behind stop %d: %+v, %v", stop, p, err)
			}
		}
		w.whole(nil, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: 7})
		lost, brought, e := cluster.FilledLost(in.Control) // the mark of the last run names what the first one recorded as well
		w.ok(e)
		if want := id(23); !lost[want] || lostBefore != nil && !maps.Equal(lost, lostBefore) || len(brought) == 0 {
			t.Fatalf("behind stop %d the mark says %v of the lost disk, and %v before; brought is %v", stop, lost, lostBefore, brought)
		}
		lostBefore = lost
		if _, err := w.fill(in, nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "no new disk") {
			t.Fatalf("a full disk is called new: %v", err)
		}
		if p, err := w.fill(w.input(), nil); err != nil || !p.Empty() {
			t.Fatalf("it lacks something: %+v, %v", p, err)
		}
		l, e := cluster.Start(t.Context(), in.Control, id(1), id(nodeC))
		w.ok(e)
		w.ok(l.Close())
		if err == nil {
			break
		}
	}
	for _, what := range []string{"begun", "authority", "bound", "launch", "join", "frame", "done"} {
		if !seen[what] {
			t.Errorf("no stop behind %q", what)
		}
	}
}

// What is no new disk, and what the other two cannot show.
func TestWhatANewDiskDoesNotGet(t *testing.T) {
	for name, x := range map[string]struct {
		do   func(w *world, in *Input)
		want string
	}{
		"no --new-disk":                {func(_ *world, in *Input) { in.NewDisk = false }, "gave it a new, empty one"},
		"a start was here":             {func(w *world, in *Input) { w.launch("older", nodeC, 23) }, "no new disk"},
		"a promise is here":            {func(w *world, in *Input) { w.put("older", "promise-v1/x", nil) }, "no new disk"},
		"frames are here":              {func(w *world, in *Input) { w.has("older", stream(nodeA), w.frames(stream(nodeA), 1, 1)...) }, "no new disk"},
		"the journals are not mounted": {func(w *world, in *Input) { w.ok(os.Remove(filepath.Join(in.Control, journalName))) }, "mount its dataset"},
		"with another disk of its own": {func(w *world, in *Input) { in.Own = []string{w.dirs["c"]} }, "without --new-disk"},
		"with the damaged disk of it":  {func(w *world, in *Input) { in.Starts = w.dirs["c"] }, "takes no --starts"},
		"an ordinary fill began": {func(w *world, in *Input) {
			w.put("older", cluster.FillBegunName, []byte(`{"format":"homelabfs.disk-fill/1"}`))
		}, "no new disk"},
		"a floor is here":          {func(w *world, in *Input) { w.put("older", "fence-floor-v1/x", nil) }, "no new disk"},
		"an activation is here":    {func(w *world, in *Input) { w.put("older", "authority.activation", nil) }, "no new disk"},
		"a book is here":           {func(w *world, in *Input) { w.put("older", "snapshot-records.log", nil) }, "no new disk"},
		"only the journals remain": {func(w *world, in *Input) { w.has("older", stream(nodeC), w.frames(stream(nodeC), 1, 1)...) }, "keep them aside"},
		"a certified frame is nowhere": {func(w *world, in *Input) {
			choice := w.kind(record.NormalChoiceKind)
			choice.Sequence = 9
			w.has("a", stream(nodeA), w.certifies(6, *choice))
		}, "on none of these disks"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.usual()
			in := w.newDisk()
			x.do(w, &in)
			before := w.files("older")
			if _, err := w.fill(in, nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), x.want) {
				t.Fatalf("%v, want %q", err, x.want)
			}
			if now := w.files("older"); fmt.Sprint(now) != fmt.Sprint(before) {
				t.Errorf("it wrote: %v", now)
			}
		})
	}
}

// What the configuration names may be in the control directory before the node ran: certificates, or the configuration itself.
func TestANewDiskMayHaveWhatTheConfigurationNames(t *testing.T) {
	w := newWorld(t)
	w.usual()
	in := w.newDisk()
	w.put("older", "etc/etcd.key", []byte("k"))
	w.put("older", "config.json", []byte("c"))
	in.Named = []string{"", filepath.Join(in.Control, "etc/etcd.key")}
	if _, err := w.fill(in, nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "config.json") {
		t.Fatal(err)
	}
	in.Named = append(in.Named, filepath.Join(in.Control, "config.json"))
	if _, err := w.fill(in, nil); err != nil {
		t.Fatal(err)
	}
}

// The command given again without --new-disk behind a stop is refused with the mark still there, or the disk is whole behind it.
func TestANewDiskGoesOnWithoutTheFlag(t *testing.T) {
	for stop := 1; ; stop++ {
		w := newWorld(t)
		w.usual()
		w.join("a", nodeC, 23, 1)
		in, n := w.newDisk(), 0
		_, err := w.fill(in, func(string) error {
			if n++; n >= stop {
				return errStop
			}
			return nil
		})
		if err == nil {
			return
		}
		plain := in
		plain.NewDisk = false
		if _, err := w.fill(plain, nil); err != nil {
			if !errors.Is(cluster.CheckNotShut(in.Control), cluster.ErrFilling) {
				t.Errorf("stop %d: refused, and the mark is gone: %v", stop, err)
			}
			if _, err := w.fill(in, nil); err != nil {
				t.Errorf("stop %d, then with the flag: %v", stop, err)
			}
		}
		w.whole(nil, map[byte]uint64{nodeA: 5, nodeB: 4, nodeC: 7})
	}
}
