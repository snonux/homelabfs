package normalnode

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs"
)

// planSpaces gives f each place with exactly what it needs, and then changes them.
func planSpaces(f *planFacts, edit func(journals, control, beside *spaceAt)) {
	at := []spaceAt{{place: record.PlaceJournals}, {place: record.PlaceControl}, {place: record.PlaceBeside}}
	for i := range at {
		at[i].free = f.disk.needs(at[i])
	}
	if edit != nil {
		edit(&at[0], &at[1], &at[2])
	}
	f.disk.spaces = at
}

func spaceLines(f planFacts) (out []admin.PlanLine) {
	for _, b := range f.blocks() {
		if b.Name == takeover.BlockRoom || b.Name == BlockDiscovery {
			out = append(out, b)
		}
	}
	return out
}

// One byte less than the bound is refused, with what is there and what is wanted, in the words that also another node gets.
func TestAPlanWantsRoomForWhatATakeoverWrites(t *testing.T) {
	f := planGood(t)
	planSpaces(&f, nil)
	if l := f.blocks(); len(l) != 0 {
		t.Fatalf("with all that it needs: %+v", l)
	}
	for i, want := range []string{
		"136 MiB are free in the directory of the journals, and a takeover may need 137",
		"8 MiB are free in the control directory, and a takeover may need 9",
		"8 MiB are free in the directory of the authority file, and a takeover may need 9",
	} {
		planSpaces(&f, func(a, b, c *spaceAt) { []*spaceAt{a, b, c}[i].free-- })
		l := spaceLines(f)
		if len(l) != 1 || l[0].Name != takeover.BlockRoom || l[0].Reason != want || len(l[0].Reason) > record.MaxFactsText || !strings.Contains(l[0].Needs, "make room") {
			t.Errorf("%+v", l)
		}
		if strings.Contains(l[0].Needs, "before anything is stopped") {
			t.Errorf("at D5 both nodes are stopped: %s", l[0].Needs)
		}
	}
}

// What the look knows counts, each at the places where it goes, in blocks of a disk: the frames that still come, the own reports, the slots
// and the files of the next base, and what copies leave free.
func TestTheRoomThatATakeoverNeeds(t *testing.T) {
	journals, control, beside := spaceAt{place: record.PlaceJournals}, spaceAt{place: record.PlaceControl}, spaceAt{place: record.PlaceBeside}
	var none planDisk
	if j, c, b := none.needs(journals), none.needs(control), none.needs(beside); b != spaceSteps || c != b+10*4096 || j != c+9*0+4*record.ReportWorkMargin {
		t.Fatal(j, c, b)
	}
	const seals, frames = 10, 9 // this start and the eight that are left, and one more seal for a moment
	for name, c := range map[string]struct {
		set                       func(*planDisk)
		journals, control, beside int64
	}{
		"starts":   {func(d *planDisk) { d.begun = 7 }, seals*7*recordRoom + frames*7*(recordRoom+4096), seals * 7 * recordRoom, 0},
		"slots":    {func(d *planDisk) { d.slot = 9 }, 9 << 10, 9 << 10, 9 << 10},
		"files":    {func(d *planDisk) { d.files = 5 << 20 }, 5 << 20, 5 << 20, 5 << 20},
		"copies":   {func(d *planDisk) { d.floor = 3 << 20 }, 3 << 20, 0, 0},
		"after D3": {func(d *planDisk) { d.stopped = true }, 4 * (record.ReportWorkUnderWay - record.ReportWorkMargin), 0, 0}, // else a volume that wrote since D1 could end the attempt at D5
	} {
		var d planDisk
		c.set(&d)
		for at, want := range map[spaceAt]int64{journals: c.journals, control: c.control, beside: c.beside} {
			if got := int64(d.needs(at)) - int64(none.needs(at)); got != want {
				t.Errorf("%s: %d more at place %d, want %d", name, got, at.place, want)
			}
		}
	}
}

// A large report is made less often than a small one: behind maxSealed of them in all no launch makes any.
func TestHowOftenAReportIsWritten(t *testing.T) {
	for begun, times := range map[int]uint64{1: 9, 1000: 9, 2881: 6} {
		d := planDisk{begun: begun}
		seals, frames := d.ownReports()
		one := uint64(begun) * recordRoom
		if seals != (times+1)*(one+4096) || frames != times*(one+uint64(begun)*4096) {
			t.Errorf("%d starts: %d and %d", begun, seals, frames)
		}
		if times < 9 && 2*times*one < maxSealed {
			t.Errorf("%d starts: one more fits into %d", begun, maxSealed)
		}
	}
}

// What D1 lets through D5 does too, as long as no more was written in between than a report has room for: also if all of it is small
// frames, and if the other node has them and this one not yet.
func TestTheRoomAtD5IsNoLessThanAtD1(t *testing.T) {
	d1 := planDisk{streams: []planStream{{stream: record.OriginStream{Journal: planID(1)}, disk: 1}}}
	free := d1.needs(spaceAt{place: record.PlaceJournals})
	const frame = 270
	for left := int64(record.ReportWorkMargin - record.ReportWorkUnderWay); left > 0; left -= frame + record.ReportFrameRoom {
		d1.streams[0].disk += record.DiskOf(make([]byte, frame))
	}
	written := d1.streams[0].disk
	slots := written / 5 / 4096 // a slot has five frames at the least
	here := planDisk{stopped: true, slot: slots, streams: d1.streams}
	if need := here.needs(spaceAt{place: record.PlaceJournals}); free-written < need {
		t.Errorf("%d are left, and D5 wants %d", free-written, need)
	}
	behind := planDisk{stopped: true, streams: []planStream{{disk: 1}}}
	there := here.told()
	there.Report = 0 // D1 counted it
	if need := behind.needs(spaceAt{place: record.PlaceJournals}) + takeover.Brought(record.PlaceJournals, behind.told(), there); free < need {
		t.Errorf("%d are free, and D5 wants %d", free, need)
	}
}

// The directory of the fence can be a small file system of its own. Nothing of the volume goes there, also nothing that the other node has.
func TestAFullFenceDirectoryIsSaid(t *testing.T) {
	f := planGood(t)
	f.disk.other = &record.FactsSpace{Slots: 1 << 30}
	for free, want := range map[uint64]int{8<<20 - 1: 1, 8 << 20: 0} {
		f.disk.spaces = []spaceAt{{place: placeFence, free: free}}
		l := spaceLines(f)
		if len(l) != want || want == 1 && (l[0].Name != takeover.BlockRoom || l[0].Reason != "7 MiB are free in the directory of the fence, and a takeover may need 8") {
			t.Errorf("%d: %+v", free, l)
		}
	}
}

// The plan says what D1 would, with what the other node has. Without an answer it says that, and it is no block.
func TestAPlanCountsWhatTheOtherNodeBrings(t *testing.T) {
	f := planGood(t)
	stream := record.OriginStream{Origin: planID(3), Journal: planID(70)}
	f.disk.streams[2].stream, f.disk.streams[2].disk = stream, 1<<20
	f.disk.other = &record.FactsSpace{Slots: 9 + 2<<10, Report: 1 << 20, Journals: []record.JournalWork{{Stream: stream, Bytes: 201 << 20}}}
	planSpaces(&f, nil)
	l := spaceLines(f)
	if len(l) != 3 || l[0].Name != takeover.BlockRoom || l[0].Reason != "136 MiB are free in the directory of the journals, and a takeover may need 340, with 203 for what the other node brings" || len(l[0].Reason) > record.MaxFactsText {
		t.Fatalf("%+v", l)
	}
	planSpaces(&f, func(a, b, c *spaceAt) { a.free += 203 << 20; b.free += 2 << 20; c.free += 2 << 20 })
	if l := f.blocks(); len(l) != 0 {
		t.Fatalf("with room for all: %+v", l)
	}
	f.disk.other, f.disk.otherErr = nil, errors.New("no answer")
	if l := f.blocks(); len(l) != 0 || !slices.Contains(planNames(f.notKnown()), UnknownSpace) {
		t.Fatalf("%+v, %v", l, planNames(f.notKnown()))
	}
	f.disk.other = &record.FactsSpace{Slots: 1 << 30}
	f.disk.streams[1].err = errPlanTime
	if l := spaceLines(f); len(l) != 1 || l[0].Name != BlockDiscovery || f.disk.told() != nil {
		t.Fatalf("a part of the journals looks like a loss: %+v", l)
	}
}

// A file system that never says what is free holds no takeover, and the plan says that nobody knows it. An error that can pass is a wait.
func TestAnUnknownRoomIsSaid(t *testing.T) {
	for _, c := range []struct {
		err  error
		wait bool
	}{{fmt.Errorf("no size: %w", fs.ErrInvalid), false}, {syscall.ENOSYS, false}, {syscall.EOPNOTSUPP, false}, {syscall.EIO, true}, {fs.ErrPermission, true}, {context.DeadlineExceeded, true}} {
		f := planGood(t)
		planSpaces(&f, func(a, _, _ *spaceAt) { a.free, a.err = 0, c.err })
		l := spaceLines(f)
		if (len(l) == 1 && l[0].Name == BlockDiscovery && strings.Contains(l[0].Reason, "is not known")) != c.wait || !c.wait && len(l) != 0 {
			t.Errorf("%v: %+v", c.err, l)
		}
		if slices.Contains(planNames(f.notKnown()), UnknownSpace) == c.wait {
			t.Errorf("%v: not known are %v", c.err, planNames(f.notKnown()))
		}
	}
}

// The facts and the plan ask the same in one look. Room of the facts counts the files only, for which the controller has a line of its own.
// Once a promise closed the authority a full disk is no block: to end the attempt would open nothing.
func TestAFullDiskIsABlockUntilC1(t *testing.T) {
	h, n := inRole(t, roleC)
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	full := func(what string, want bool) {
		t.Helper()
		f := h.facts(n)
		p, err := n.TakeoverPlan(t.Context(), admin.TakeoverPlanRequest{}, PlanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(factNames(f), takeover.BlockRoom); got != want || !f.Room || slices.Contains(planNames(p.Blocks), takeover.BlockRoom) != want {
			t.Fatalf("%s: room %t, %v, the plan %v", what, f.Room, factNames(f), planNames(p.Blocks))
		}
	}
	full("the disk of this machine", false)
	for _, at := range []*SpaceSource{&n.takeover.space, &n.takeover.besideSpace, &n.takeover.fenceSpace} {
		was := *at
		*at = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40, Free: 1 << 20}, nil }
		full("1 MiB", true)
		*at = was
	}
	n.takeover.space = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40}, nil }
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	full("after D3", true)
	h.closes(n, 0)
	full("after C2", false)
}

// A file system that does not return is a disk that hangs: only that is said, in the time of the look.
func TestTheRoomOfADiskThatHangs(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.start()
	free := make(chan struct{})
	n.takeover.looks.grace = 20 * time.Millisecond
	n.takeover.besideSpace = func(context.Context) (vfs.Space, error) { <-free; return vfs.Space{}, errors.New("late") }
	ctx, end := context.WithTimeout(t.Context(), 4*time.Second)
	defer end()
	f, err := n.ownFacts(ctx, record.Launch{})
	if err != nil || ctx.Err() != nil || !slices.Contains(factNames(f), BlockDiskHangs) || slices.Contains(factNames(f), takeover.BlockRoom) || slices.Contains(factNames(f), BlockDiscovery) {
		t.Fatalf("%v %v", factNames(f), err)
	}
	close(free)
	if err := n.takeover.looks.end(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
}

// The bound of a base is above a real one. An answer is what each slot adds.
func TestABaseFitsItsRoom(t *testing.T) {
	x := newInheriting(t, 975)
	var file bytes.Buffer
	if err := x.k.view.WriteBase(&file, x.k.hash); err != nil {
		t.Fatal(err)
	}
	slots, _ := x.k.view.Through()
	d := planDisk{slot: slots, files: 2 * uint64(x.in.Limits.WithDefaults().MaxSnapshotBytes)}
	if most := d.needs(spaceAt{place: record.PlaceBeside}) - spaceSteps; uint64(file.Len()) > most {
		t.Fatalf("a base of %d bytes behind %d slots, and room for %d", file.Len(), slots, most)
	}
}

// One more slot with the largest numbers in it. gob writes most bytes of an ID as two.
func TestASlotOfABaseFitsItsRoom(t *testing.T) {
	type slot struct {
		Answer     nextview.Answer
		ID         logicalview.RecoveryIdentity
		Used       record.ObjectID
		Allocation logicalview.RecoveryAllocation
	}
	var u record.UUID
	var sum record.Hash
	for i := range sum {
		u[i%len(u)], sum[i] = 0xff, 0xff
	}
	l, object := record.Launch{Node: u, Incarnation: u}, record.ObjectID{Home: u, Allocation: u}
	grant := record.NormalRef{Stream: record.OriginStream{Cluster: u, Volume: u, Generation: u, Configuration: u, Epoch: math.MaxUint64, Origin: u, Journal: u}, Sequence: math.MaxUint64, Creator: l, Kind: math.MaxUint16, SHA256: sum}
	one := slot{nextview.Answer{Slot: math.MaxUint64, Operation: u, Grant: grant, Origin: l, NoEffect: true, Value: record.GrantResult{Code: math.MaxUint16, AcceptedBytes: math.MaxInt64, Objects: []record.ObjectID{object}}},
		logicalview.RecoveryIdentity{ID: u, State: 3}, object, logicalview.RecoveryAllocation{Object: object, Claim: u}}
	var file bytes.Buffer
	e := gob.NewEncoder(&file)
	size := [2]int{}
	for i := range size { // the first one brings the types
		if err := e.Encode(one); err != nil {
			t.Fatal(err)
		}
		size[i] = file.Len()
	}
	if got := size[1] - size[0]; got > takeover.RoomSlot {
		t.Fatalf("%d bytes, and room for %d", got, takeover.RoomSlot)
	}
}

// The sources of a real node are the file systems of its directories. One that has all of them is asked for the sum, once; the journals can
// be a dataset of their own.
func TestTheRoomOfARealDisk(t *testing.T) {
	n := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond}).start()
	places := func(journals SpaceSource) (out []uint8) {
		for _, s := range n.takeover.spaces(t.Context(), journals) {
			if s.err != nil || s.free == 0 {
				t.Fatalf("%+v", s)
			}
			out = append(out, s.place)
		}
		return out
	}
	if got := places(n.journalSpace()); !slices.Equal(got, []uint8{record.PlaceJournals}) {
		t.Fatal(got)
	}
	on := func(device uint64) SpaceSource {
		return func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 9, Free: 9, Device: device}, nil }
	}
	was := n.catchUp.Swap(&CatchUp{o: CatchUpOptions{Space: on(1 << 60)}}) // the root of the journals, as in a daemon
	apart := places(n.journalSpace())
	n.catchUp.Store(was)
	if got := apart; !slices.Equal(got, []uint8{record.PlaceJournals, record.PlaceControl}) {
		t.Fatal(got)
	}
	if n.takeover.space, n.takeover.besideSpace = on(0), on(0); len(places(on(0))) != 3 {
		t.Fatal("nobody knows whether they are the same")
	}
	n.takeover.fenceSpace = on(7)
	if got := places(on(0)); len(got) != 4 || got[3] != placeFence {
		t.Fatal(got)
	}
	fence := spaceAt{place: placeFence, free: 9 << 20}
	d := planDisk{slot: 1 << 20, files: 1 << 30, streams: []planStream{{disk: 1}}, spaces: []spaceAt{fence, {place: record.PlaceControl}}}
	if s := d.told(); d.needs(fence) != 8<<20 || s == nil || len(s.Places) != 1 || s.Places[0].Place != record.PlaceControl {
		t.Fatalf("what the volume has goes into no file there, and no other node hears of that place: %+v", s)
	}
	if _, err := spaceBeside("/no/such/directory/authority")(t.Context()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}
