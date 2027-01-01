package diskfill

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// floorOfC is what the promise store of the filled disk says at a start, with the promise that C's own journal carries.
func (w *world) floorOfC(p record.TransitionPromise) error {
	w.t.Helper()
	b, err := vfs.NewOS(w.t.Context(), w.dirs["older"])
	w.ok(err)
	defer func() { w.ok(b.Close()) }()
	s, err := promise.Open(w.t.Context(), b, promise.Config{Cluster: id(1), Generation: id(3)})
	w.ok(err)
	_, err = s.Startup(w.t.Context(), promise.Lineage{Cluster: id(1), Generation: id(3), Volume: id(5)}, []record.TransitionPromise{p}, noGrant{})
	return err
}

// The fill of a new disk is stopped, and given again without --new-disk. It says that everything is there. Then the promise has to be, too.
func TestReviewANewDiskFinishedWithoutTheFlagHasThePromise(t *testing.T) {
	for stop := 1; stop < 8; stop++ {
		w := newWorld(t)
		file, report := w.lostAtS2()
		in, n := w.newDisk(), 0
		at := ""
		if _, err := w.fill(in, func(what string) error {
			if n++; n >= stop {
				at = what
				return errStop
			}
			return nil
		}); !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		plain := in
		plain.NewDisk = false
		if _, err := w.fill(plain, nil); err != nil {
			t.Logf("stop %d (%s): refused: %v", stop, at, err)
			continue
		}
		r, err := record.DecodeNormal(report[0])
		w.ok(err)
		_, err = os.Lstat(filepath.Join(in.Control, file))
		if floor := w.floorOfC(r.Payload.(record.OriginCloseReport).Promise); err != nil || floor != nil {
			t.Errorf("stop %d (%s), then without the flag: done, but promise file: %v; the store at a start: %v", stop, at, err, floor)
		}
	}
}

// An older disk of C from behind its answer to an attempt, and from before its promise. The report of C comes back, so its promise has to come as well.
func TestReviewAnOlderDiskBetweenAnswerAndPromise(t *testing.T) {
	w := newWorld(t)
	file, report := w.lostAtS2()
	w.answered("older", nodeC, w.hash)
	_, err := w.fill(w.input(), nil)
	if err != nil {
		t.Skip("refused, which is right as well: ", err)
	}
	r, err := record.DecodeNormal(report[0])
	w.ok(err)
	_, err = os.Lstat(filepath.Join(w.dirs["older"], file))
	if floor := w.floorOfC(r.Payload.(record.OriginCloseReport).Promise); err != nil || floor != nil {
		t.Errorf("filled, but promise file: %v; the store at a start: %v", err, floor)
	}
}

// reportOf is a report of C's launch 25 for p behind frame through.
func (w *world) reportOf(p record.TransitionPromise, through uint64, last record.NormalRef) (out [][]byte) {
	by := func(n byte) record.Launch { return record.Launch{Node: id(nodeC), Incarnation: id(n)} }
	f := []record.NormalFrontier{{Stream: stream(nodeC), Received: through, Durable: through, Sources: []record.SourceCoverage{{Stream: stream(nodeC), Holder: by(25), Through: through, Last: last}}}}
	for i, r := range []record.OriginCloseReport{
		{Origin: by(23), Reporter: by(25), Promise: p, State: 3, IssuedThrough: 1, LostRAM: true, Frontiers: f},
		{Origin: by(24), Reporter: by(25), Promise: p, State: 3, LostRAM: true, Frontiers: f},
		{Origin: by(25), Reporter: by(25), Promise: p, State: 2},
	} {
		out = append(out, w.encode(stream(nodeC), 25, through+1+uint64(i), r))
	}
	return out
}

// Attempt 50 came to its I2 and C was only started again. Attempt 51 took the reservation away at its D2, and its S2 brought B all of C's journal, with the
// recovery that the manifest of 50 names. Then C's disk is lost within 51. Nothing is missing, and 50 can never commit.
func TestReviewAManifestOfAnAttemptThatIsOver(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.answered("b", nodeB, w.hash)
	p50, _ := w.promised("c", 50, 8) // the lost disk; B has the higher one of 51 by now
	report := w.report(p50, 7, w.ref(w.frames(stream(nodeC), 7, 7)[0]))
	w.has("b", stream(nodeB), w.keeps(5, report...)...)
	b, c := w.authority.OwnerPartner, record.Launch{Node: id(nodeC), Incarnation: id(24)}
	recovery := w.encode(stream(nodeC), 24, 10, record.NormalRecovery{Authority: w.authority, IssuedThrough: 1, Graph: []record.RecoveryNode{{Frame: w.grant()}}})
	w.has("b", stream(nodeB), w.encode(stream(nodeB), 22, 7, record.TransitionManifest{Transition: id(50), Trigger: 1, Predecessors: []record.Hash{w.hash}, Successor: record.Hash{9},
		Promise: p50, Reservation: record.Hash{2}, ReservationRevision: 1, Sequencer: b, Partner: c, Frontend: id(80), Recoveries: []record.NormalRef{
			{Stream: stream(nodeB), Sequence: 9, Creator: b, Kind: record.NormalRecoveryKind, SHA256: record.Hash{1}}, w.ref(recovery)}}))
	w.answeredTo("b", nodeB, 51, w.hash)
	p51, _ := w.promised("b", 51, 9)
	w.has("b", stream(nodeC), append(append(w.frames(stream(nodeC), 6, 7), report...), recovery)...)
	for i, raw := range w.reportOf(p51, 10, w.ref(recovery)) {
		w.has("b", stream(nodeB), w.encode(stream(nodeB), 22, 8+uint64(i), record.ForwardedReport{Transition: id(51), Original: w.ref(raw), Frame: raw}))
	}
	if _, err := w.fill(w.newDisk(), nil); err != nil {
		t.Error(err)
	}
}

// B kept only the first frame of C's report for attempt 50. Attempt 51 brought B all of C's journal, so B has the rest in its copy. Then C's disk is lost.
func TestReviewAPartOfAReportWithTheRestInTheCopy(t *testing.T) {
	w := newWorld(t)
	w.usual()
	w.answered("b", nodeB, w.hash)
	p50, _ := w.promised("c", 50, 8)
	report := w.report(p50, 7, w.ref(w.frames(stream(nodeC), 7, 7)[0]))
	w.has("b", stream(nodeB), w.keeps(5, report[0])...)
	w.answeredTo("b", nodeB, 51, w.hash)
	p51, _ := w.promised("b", 51, 9)
	w.has("b", stream(nodeC), append(w.frames(stream(nodeC), 6, 7), report...)...)
	for i, raw := range w.reportOf(p51, 9, w.ref(report[1])) {
		w.has("b", stream(nodeB), w.encode(stream(nodeB), 22, 6+uint64(i), record.ForwardedReport{Transition: id(51), Original: w.ref(raw), Frame: raw}))
	}
	if _, err := w.fill(w.newDisk(), nil); err != nil {
		t.Error(err)
	}
}

// Every frame that comes back is of a launch that the disk knows already, and behind the promise.
func TestReviewStartsAndPromiseComeBeforeFrames(t *testing.T) {
	w := newWorld(t)
	file, _ := w.lostAtS2()
	in, n := w.newDisk(), 0
	if _, err := w.fill(in, func(what string) error {
		if what == "frame" || what == "report" {
			n++
			for _, f := range []string{"incarnations/" + id(23).String() + ".json", "incarnations/" + id(24).String() + ".json", file} {
				if _, err := os.Lstat(filepath.Join(in.Control, f)); err != nil {
					t.Errorf("at %s: %v", what, err)
				}
			}
		}
		return nil
	}); err != nil || n == 0 {
		t.Fatal(n, err)
	}
}

// C led attempt 50 up to that step and was only stopped. Then it was started on an older disk by mistake, which knows the attempt. Its last disk is given by
// --own and has every frame: the whole report, and the recovery that B's manifest names. Before this change that was filled.
func TestReviewAnOlderDiskWithTheLastOneBesideIt(t *testing.T) {
	for _, step := range []string{"S2, which B was cut in", "I2"} {
		t.Run(step, func(t *testing.T) {
			w := newWorld(t)
			w.usual()
			for name, node := range map[string]byte{"b": nodeB, "c": nodeC, "older": nodeC} {
				w.answered(name, node, w.hash)
			}
			p, _ := w.promised("b", 50, 8)
			w.promised("c", 50, 8)
			w.promised("older", 50, 8)
			last := w.frames(stream(nodeC), 8, 8)[0]
			report := w.report(p, 8, w.ref(last))
			recovery := w.encode(stream(nodeC), 24, 11, record.NormalRecovery{Authority: w.authority, IssuedThrough: 1, Graph: []record.RecoveryNode{{Frame: w.grant()}}})
			w.launch("c", nodeC, 24)
			if step != "I2" {
				w.has("c", stream(nodeC), report...)
				w.has("b", stream(nodeB), w.keeps(5, report[0])...)
			} else {
				w.has("c", stream(nodeC), append(report, recovery)...)
				w.has("b", stream(nodeC), w.frames(stream(nodeC), 6, 8)...)
				b, c := w.authority.OwnerPartner, record.Launch{Node: id(nodeC), Incarnation: id(24)}
				w.has("b", stream(nodeB), append(w.keeps(5, report...), w.encode(stream(nodeB), 22, 7, record.TransitionManifest{Transition: id(50), Trigger: 1, Predecessors: []record.Hash{w.hash},
					Successor: record.Hash{9}, Promise: p, Reservation: record.Hash{2}, ReservationRevision: 1, Sequencer: b, Partner: c, Frontend: id(80), Recoveries: []record.NormalRef{
						{Stream: stream(nodeB), Sequence: 9, Creator: b, Kind: record.NormalRecoveryKind, SHA256: record.Hash{1}}, w.ref(recovery)}}))...)
			}
			if _, err := w.fill(w.input("c"), nil); err != nil {
				t.Error(err)
			}
		})
	}
}
