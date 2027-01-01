package diskfill

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// C lost its disk within a takeover that it led (docs/spec/Takeover/24-a-new-disk.md, "A disk that is lost within a takeover"). The same with real
// daemons is TestTheDiskIsLostInAnAttempt in internal/daemoncli.

type noGrant struct{}

func (noGrant) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, coord.ErrNotFound
}

// promised puts the promise for attempt at that epoch on a disk, and gives its file.
func (w *world) promised(name string, attempt byte, epoch uint64) (record.TransitionPromise, string) {
	w.t.Helper()
	p := record.TransitionPromise{Transition: id(attempt), PredecessorAuthority: w.hash, RegistryRevision: 2, Epoch: epoch, Term: 1,
		Exclusions: []record.NormalRef{{Stream: stream(nodeB), Sequence: 1, Creator: w.authority.OwnerPartner, Kind: record.NormalCloseKind, SHA256: record.Hash{1}}}}
	b, err := vfs.NewOS(w.t.Context(), w.dirs[name])
	w.ok(err)
	s, err := promise.Open(w.t.Context(), b, promise.Config{Cluster: id(1), Generation: id(3)})
	w.ok(err)
	_, err = s.Startup(w.t.Context(), promise.Lineage{Cluster: id(1), Generation: id(3), Volume: id(5)}, nil, noGrant{})
	w.ok(err)
	r, err := s.Promise(w.t.Context(), w.authority, p, noGrant{})
	w.ok(err, b.Close())
	if r.Outcome != promise.Accepted && r.Outcome != promise.Duplicate {
		w.t.Fatalf("%+v", r)
	}
	return p, fmt.Sprintf("%s/%s/%s/%s/p%020d-%020d.hfsp", promise.Directory, id(1), id(3), id(5), epoch, 1)
}

// report is the one of C for p, in two frames behind frame through of its journal: of the start that wrote, and of the one that leads.
func (w *world) report(p record.TransitionPromise, through uint64, last record.NormalRef) (out [][]byte) {
	w.t.Helper()
	wrote, leads := record.Launch{Node: id(nodeC), Incarnation: id(23)}, record.Launch{Node: id(nodeC), Incarnation: id(24)}
	for i, r := range []record.OriginCloseReport{
		{Origin: wrote, Reporter: leads, Promise: p, State: 3, IssuedThrough: 1, LostRAM: true, Frontiers: []record.NormalFrontier{{Stream: stream(nodeC), Received: through, Durable: through,
			Sources: []record.SourceCoverage{{Stream: stream(nodeC), Holder: leads, Through: through, Last: last}}}}},
		{Origin: leads, Reporter: leads, Promise: p, State: 2},
	} {
		out = append(out, w.encode(stream(nodeC), 24, through+1+uint64(i), r))
	}
	return out
}

// keeps is how B has frames of C's report from its frame n on.
func (w *world) keeps(n uint64, frames ...[]byte) (out [][]byte) {
	for i, raw := range frames {
		out = append(out, w.encode(stream(nodeB), 22, n+uint64(i), record.ForwardedReport{Transition: id(50), Original: w.ref(raw), Frame: raw}))
	}
	return out
}

// lostAtS2 is usual, but C's journal ended with frame 7, and then it led attempt 50 up to S2: A and B answered and promised, and B keeps the report.
func (w *world) lostAtS2() (file string, report [][]byte) {
	w.t.Helper()
	w.usual()
	w.answered("a", nodeA, w.hash)
	w.answered("b", nodeB, w.hash)
	w.promised("a", 50, 8)
	p, file := w.promised("b", 50, 8)
	report = w.report(p, 7, w.ref(w.frames(stream(nodeC), 7, 7)[0]))
	kept := w.keeps(5, report...)
	w.has("b", stream(nodeB), kept...)
	w.has("a", stream(nodeB), append(w.frames(stream(nodeB), 4, 4), kept[0])...)
	return file, report
}

// The new disk gets the promise and the report, its mark names the attempt, and a stop behind any write leaves it shut until the command has ended.
// The same again, and as an ordinary disk, brings nothing more.
func TestANewDiskBehindALostTakeover(t *testing.T) {
	seen := map[string]bool{}
	for stop := 0; ; stop++ {
		w := newWorld(t)
		file, report := w.lostAtS2()
		in, n := w.newDisk(), 0
		p, err := w.fill(in, func(what string) error {
			if n++; n > stop {
				return fmt.Errorf("%s: %w", what, errStop)
			}
			seen[what] = true
			return nil
		})
		if !slices.Equal(p.Attempts, []record.UUID{id(50)}) || p.Promise != file {
			t.Fatalf("%+v", p)
		}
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
		w.whole(nil, map[byte]uint64{nodeA: 5, nodeB: 6, nodeC: 9})
		now := w.files("older")
		if now[file] == "" || now[file] != w.files("b")[file] {
			t.Errorf("stop %d: the promise is not there as B has it", stop)
		}
		if told, err := cluster.FilledAttempts(in.Control); err != nil || !slices.Equal(told[fmt.Sprintf("%x", w.hash[:])], []record.UUID{id(50)}) {
			t.Errorf("stop %d: the mark names %v, %v", stop, told, err)
		}
		if got := w.raw(8); string(got) != string(report[0]) {
			t.Errorf("stop %d: frame 8 is another one", stop)
		}
		if p, err := w.fill(w.input(), nil); err != nil || !p.Empty() {
			t.Fatalf("it lacks something: %+v, %v", p, err)
		}
		if err == nil {
			break
		}
	}
	for _, what := range []string{"promise", "frame", "report"} {
		if !seen[what] {
			t.Errorf("no stop behind %q", what)
		}
	}
}

// raw is frame n of C's journal on the filled disk.
func (w *world) raw(n uint64) []byte {
	w.t.Helper()
	b, err := vfs.NewOS(w.t.Context(), filepath.Join(w.dirs["older"], journalName))
	w.ok(err)
	defer func() { w.ok(b.Close()) }()
	src, _, err := segment.LookAtOriginSource(w.t.Context(), b, stream(nodeC), w.limits)
	w.ok(err)
	c, err := src.Cursor(w.t.Context(), nil)
	w.ok(err)
	for {
		raw, ref, err := c.Next(w.t.Context())
		w.ok(err)
		if ref.Sequence == n {
			return raw
		}
	}
}

// A second takeover can be lost too, and the disk of before is lost with it. The highest promise counts, and both attempts are named, also by the mark of
// a later fill.
func TestANewDiskBehindTwoLostTakeovers(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.answered("a", nodeA, w.hash)
	w.answeredTo("b", nodeB, 51, w.hash)
	w.promised("a", 50, 8)
	_, file := w.promised("b", 51, 9)
	in := w.newDisk()
	p, err := w.fill(in, nil)
	if err != nil || p.Promise != file || !slices.Equal(p.Attempts, []record.UUID{id(50), id(51)}) {
		t.Fatalf("%+v, %v", p, err)
	}
	w.has("a", stream(nodeA), w.frames(stream(nodeA), 6, 6)...) // and the disk is the older one of a later fill
	if p, err := w.fill(w.input(), nil); err != nil || p.Empty() {
		t.Fatalf("%+v, %v", p, err)
	}
	if told, err := cluster.FilledAttempts(in.Control); err != nil || len(told[fmt.Sprintf("%x", w.hash[:])]) != 2 {
		t.Errorf("the mark of the later fill names %v, %v", told, err)
	}
}

func TestWhatANewDiskDoesNotGetBehindALostTakeover(t *testing.T) {
	recovery := func(node byte, l record.Launch) record.NormalRef {
		return record.NormalRef{Stream: stream(node), Sequence: 9, Creator: l, Kind: record.NormalRecoveryKind, SHA256: record.Hash{1}}
	}
	for name, x := range map[string]struct {
		do   func(w *world)
		want string
	}{
		"an answer that cannot be read": {func(w *world) {
			w.lostAtS2()
			w.put("a", participant.Directory+"/"+id(1).String()+"/"+id(50).String()+"/s004.hfsntpa", []byte("x"))
		}, "cannot be read"},
		"a promise that cannot be read": {func(w *world) {
			file, _ := w.lostAtS2()
			w.put("a", file, []byte("x"))
		}, "has a promise that cannot be read"},
		"the manifest": {func(w *world) {
			w.lostAtS2()
			b, c := w.authority.OwnerPartner, record.Launch{Node: id(nodeC), Incarnation: id(24)}
			p, _ := w.promised("b", 50, 8)
			w.has("b", stream(nodeB), w.encode(stream(nodeB), 22, 7, record.TransitionManifest{Transition: id(50), Trigger: 1, Predecessors: []record.Hash{w.hash}, Successor: record.Hash{9},
				Promise: p, Reservation: record.Hash{2}, ReservationRevision: 1, Sequencer: b, Partner: c, Recoveries: []record.NormalRef{recovery(nodeB, b), recovery(nodeC, c)}, Frontend: id(80)}))
		}, "came to its I2"},
		"a report without its beginning": {func(w *world) {
			w.usual()
			w.answered("b", nodeB, w.hash)
			p, _ := w.promised("b", 50, 8)
			w.has("b", stream(nodeB), w.keeps(5, w.encode(stream(nodeC), 24, 8, record.OriginCloseReport{Origin: record.Launch{Node: id(nodeC), Incarnation: id(24)},
				Reporter: record.Launch{Node: id(nodeC), Incarnation: id(24)}, Promise: p, State: 2}))...)
		}, "is no report"},
		"frames before the report": {func(w *world) {
			w.usual()
			w.answered("b", nodeB, w.hash)
			p, _ := w.promised("b", 50, 8)
			w.has("b", stream(nodeB), w.keeps(5, w.report(p, 8, w.ref(w.frames(stream(nodeC), 8, 8)[0]))...)...)
		}, "frame 8 of this node's journal"},
		"another frame in its place": {func(w *world) {
			w.usual()
			w.answered("b", nodeB, w.hash)
			p, _ := w.promised("b", 50, 8)
			w.has("b", stream(nodeB), w.keeps(5, w.report(p, 6, w.ref(w.frames(stream(nodeC), 6, 6)[0]))...)...)
		}, "another one"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			x.do(w)
			in := w.newDisk()
			before := w.files("older")
			if _, err := w.fill(in, nil); err == nil || !strings.Contains(err.Error(), x.want) {
				t.Fatalf("%v, want %q", err, x.want)
			}
			if now := w.files("older"); fmt.Sprint(now) != fmt.Sprint(before) {
				t.Errorf("it wrote: %v", now)
			}
		})
	}
}

// B went down while it wrote the report, so it has the first record of it alone. The new disk gets that one, as a disk of C that went down in the same
// place would have it, and each end that it names has to be there as ever.
func TestANewDiskGetsTheBeginningOfAReport(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.answered("b", nodeB, w.hash)
	p, _ := w.promised("b", 50, 8)
	report := w.report(p, 7, w.ref(w.frames(stream(nodeC), 7, 7)[0]))
	w.has("b", stream(nodeB), w.keeps(5, report[0])...)
	if got, err := w.fill(w.newDisk(), nil); err != nil || got.Promise == "" {
		t.Fatalf("%+v, %v", got, err)
	}
	w.whole(nil, map[byte]uint64{nodeA: 5, nodeB: 5, nodeC: 8})
	if got := w.raw(8); string(got) != string(report[0]) {
		t.Error("frame 8 is another one")
	}
	if got, err := w.fill(w.input(), nil); err != nil || !got.Empty() {
		t.Fatalf("it lacks something: %+v, %v", got, err)
	}
}
