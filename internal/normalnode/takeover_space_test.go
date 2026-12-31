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

// planSpaces gives f both places with exactly what they need, and then changes them.
func planSpaces(f *planFacts, edit func(control, beside *spaceAt)) {
	at := []spaceAt{{place: "the control directory"}, {place: "the directory of the authority file", beside: true}}
	for i := range at {
		at[i].free = f.disk.needs(at[i])
	}
	if edit != nil {
		edit(&at[0], &at[1])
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
	for _, c := range []struct{ place, want string }{
		{"the control directory", "61 MiB are free in the control directory, and a takeover may need 62"},
		{"the directory of the authority file", "8 MiB are free in the directory of the authority file, and a takeover may need 9"},
	} {
		planSpaces(&f, func(a, b *spaceAt) {
			for _, s := range []*spaceAt{a, b} {
				if s.place == c.place {
					s.free--
				}
			}
		})
		l := spaceLines(f)
		if len(l) != 1 || l[0].Name != takeover.BlockRoom || l[0].Reason != c.want || len(l[0].Reason) > record.MaxFactsText || !strings.Contains(l[0].Needs, "make room") {
			t.Errorf("%s: %+v", c.place, l)
		}
	}
}

// What the look knows counts: the own report twice, the slots and the files of the next base, and what copies leave free.
func TestTheRoomThatATakeoverNeeds(t *testing.T) {
	control, beside := spaceAt{}, spaceAt{beside: true}
	var none planDisk
	if got := none.needs(control); got != spaceSteps+record.ReportWorkMargin+maxReport {
		t.Fatal(got)
	}
	for name, c := range map[string]struct {
		set             func(*planDisk)
		control, beside int64
	}{
		"starts":   {func(d *planDisk) { d.begun = 7 }, 2 * 7 * recordRoom, 0},
		"slots":    {func(d *planDisk) { d.slot = 9 }, 9 * spaceSlot, 9 * spaceSlot},
		"files":    {func(d *planDisk) { d.files = 5 << 20 }, 5 << 20, 5 << 20},
		"copies":   {func(d *planDisk) { d.floor = 3 << 20 }, 3 << 20, 0},
		"after D3": {func(d *planDisk) { d.stopped = true }, record.ReportWorkUnderWay - record.ReportWorkMargin, 0}, // else a volume that wrote since D1 could end the attempt at D5
	} {
		var d planDisk
		c.set(&d)
		if got := int64(d.needs(control)) - int64(none.needs(control)); got != c.control {
			t.Errorf("%s: %d more in the control directory", name, got)
		}
		if got := int64(d.needs(beside)) - int64(none.needs(beside)); got != c.beside {
			t.Errorf("%s: %d more beside the authority file", name, got)
		}
	}
}

// A file system that never says what is free holds no takeover, and the plan says that nobody knows it. An error that can pass is a wait.
func TestAnUnknownRoomIsSaid(t *testing.T) {
	for _, c := range []struct {
		err  error
		wait bool
	}{{fmt.Errorf("no size: %w", fs.ErrInvalid), false}, {syscall.ENOSYS, false}, {syscall.EOPNOTSUPP, false}, {syscall.EIO, true}, {fs.ErrPermission, true}, {context.DeadlineExceeded, true}} {
		f := planGood(t)
		planSpaces(&f, func(a, _ *spaceAt) { a.free, a.err = 0, c.err })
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
	for _, at := range []*SpaceSource{&n.takeover.space, &n.takeover.besideSpace} {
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
	ctx, end := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer end()
	f, err := n.ownFacts(ctx)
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
	if most := d.needs(spaceAt{beside: true}) - spaceSteps; uint64(file.Len()) > most {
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
	if got := size[1] - size[0]; got > spaceSlot {
		t.Fatalf("%d bytes, and room for %d", got, spaceSlot)
	}
}

// The sources of a real node are the file systems of its two directories.
func TestTheRoomOfARealDisk(t *testing.T) {
	n := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond}).start()
	at := n.takeover.spaces(t.Context())
	if len(at) != 2 || at[0].err != nil || at[1].err != nil || at[0].free == 0 || at[1].free == 0 || at[0].beside || !at[1].beside {
		t.Fatalf("%+v", at)
	}
	if _, err := spaceBeside("/no/such/directory/authority")(t.Context()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}
