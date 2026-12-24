package normalnode

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The limit of the archive (docs/spec/Checkpoints-W3-daemon-wiring.md, "The archive and its
// limit").

const roomTotal = 1 << 40

// roomy is a large empty disk.
func roomy(context.Context) (vfs.Space, error) {
	return vfs.Space{Total: roomTotal, Free: roomTotal}, nil
}

var roomLimit = archiveLimit(vfs.Space{Total: roomTotal}, 0)

func TestArchiveRoom(t *testing.T) {
	for _, c := range []struct {
		total, free, need uint64
		full              bool
	}{
		{100 << 30, 10<<30 + 5, 5, false},
		{100 << 30, 10<<30 + 5, 6, true},
		{100 << 30, 10 << 30, 0, false},
		{100 << 30, 10<<30 - 1, 0, true},
		{20 << 30, 4 << 30, 0, false}, // a tenth would be less than four checkpoints
		{20 << 30, 4<<30 - 1, 0, true},
		{1 << 30, 1 << 30, 0, true},    // a disk that is smaller than the limit
		{4 << 30, 4 << 30, 0, true},    // one that is just as large: any file ends its room
		{10 << 40, 16 << 30, 0, false}, // a tenth would be 1 TiB
		{10 << 40, 16<<30 - 1, 0, true},
		{100 << 30, 50 << 30, 1<<64 - 1, true},
	} {
		s := vfs.Space{Total: c.total, Free: c.free}
		err := archiveRoom(t.Context(), func(context.Context) (vfs.Space, error) { return s, nil }, 1<<30, c.need)
		if errors.Is(err, ErrArchiveFull) != c.full || (err != nil) != c.full {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

// watch counts what the store's disk is asked to change and whether the gate was closed.
func (c *checkpointWorld) watch() (steps *int, stop func()) {
	steps = new(int)
	step := func(string) error { *steps++; return nil }
	c.disk.step.Store(&step)
	c.p.drained = func() { c.w.t.Error("the gate was closed") }
	return steps, func() { c.disk.step.Store(nil); c.p.drained = nil }
}

// A capture that would leave less than the limit writes nothing and does not close the gate,
// by one byte. Writes go on. With that byte it publishes, and the archive has everything.
func TestCheckpointKeepsTheFreeSpace(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	c.pass()
	first, _ := c.current("first")
	c.create("three", "four")
	var need uint64
	for _, s := range c.evidence().streams() {
		n, err := c.p.store.ToArchive(s.Stream, s.Source)
		if err != nil {
			t.Fatal(err)
		}
		need += n
	}
	if need == 0 {
		t.Fatal("nothing to archive")
	}
	free := roomLimit + need - 1
	unknown := error(nil)
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: free}, unknown }
	steps, stop := c.watch()
	if err := c.p.pass(t.Context()); !errors.Is(err, ErrArchiveFull) {
		t.Errorf("one byte short: %v", err)
	}
	free, unknown = roomTotal, errInjected
	if err := c.p.pass(t.Context()); !errors.Is(err, errInjected) {
		t.Errorf("unknown: %v", err)
	}
	if *steps != 0 {
		t.Errorf("%d steps on the disk", *steps)
	}
	stop()
	if now, _ := c.current("full"); now.Checkpoint != first.Checkpoint {
		t.Error("a full archive has a new checkpoint")
	}
	c.create("beside a full archive")
	free, unknown = roomTotal, nil
	c.pass()
	if now, _ := c.current("with room"); now.Predecessor == nil || len(now.Archive) <= len(first.Archive) {
		t.Errorf("with room: %+v", now)
	}
}

// Exactly enough room is enough.
func TestCheckpointWithJustEnoughSpace(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	var need uint64
	for _, s := range c.evidence().streams() {
		n, err := c.p.store.ToArchive(s.Stream, s.Source)
		if err != nil {
			t.Fatal(err)
		}
		need += n
	}
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: roomLimit + need}, nil }
	c.pass()
	if _, ok := c.current("just enough"); !ok {
		t.Fatal("no checkpoint")
	}
}

// Below the limit a pass says so also when it has nothing to write, and a capture for the
// snapshot barrier, which always writes a baseline, is refused.
func TestCheckpointFullWithNothingNew(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	c.pass()
	c.space = func() (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: roomLimit - 1}, nil }
	steps, stop := c.watch()
	defer stop()
	if err := c.p.pass(t.Context()); !errors.Is(err, ErrArchiveFull) {
		t.Errorf("the loop: %v", err)
	}
	if _, err := (checkpointCapturer{c.p, c.in.Generation}).Capture(t.Context(), c.id); !errors.Is(err, ErrArchiveFull) {
		t.Errorf("the barrier: %v", err)
	}
	if *steps != 0 {
		t.Errorf("%d steps on the disk", *steps)
	}
}

// evidence is what a capture would start from.
func (c *checkpointWorld) evidence() (e *checkpointEvidence) {
	c.w.t.Helper()
	err := c.p.leased(c.w.t.Context(), func(ctx context.Context) (err error) {
		e, err = c.p.gather(ctx, c.in.Authority, c.in.Generation)
		return err
	})
	if err != nil {
		c.w.t.Fatal(err)
	}
	return e
}

func TestAdminArchiveRoom(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	for _, c := range []struct {
		state string
		free  uint64
		err   error
	}{{"OK", roomLimit, nil}, {"FULL", roomLimit - 1, nil}, {"UNKNOWN", roomTotal, errInjected}} {
		got := adminArchiveRoom(t.Context(), func(context.Context) (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: c.free}, c.err }, 0, now)
		known := c.err == nil
		if got.State != c.state || got.Asked != "2023-11-14T22:13:20Z" || (got.Error == "") != known || known != (got.Free == c.free && got.Total == roomTotal && got.Limit == roomLimit) {
			t.Errorf("%s: %+v", c.state, got)
		}
	}
}

// The producer beside clients keeps the limit too: below it, or while the free space is
// unknown, it changes nothing in its store, clients go on, and it neither waits longer for the
// next try nor calls the disk broken. What it published stays. With room again it goes on.
func TestClientCheckpointKeepsTheFreeSpace(t *testing.T) {
	c := newClientWorld(t, 9710, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	c.writes(roleC, "one")
	c.mustPass(p)
	c.provenAt(p, disk, 1)
	before := filesBelow(t, disk.Simulator, "closure-v3")
	c.writes(roleB, "two")
	a := c.nodes[roleA].r
	for _, r := range []struct {
		space vfs.Space
		err   error
		want  error
		state string
	}{{vfs.Space{Total: roomTotal, Free: roomLimit - 1}, nil, ErrArchiveFull, "FULL"}, {vfs.Space{}, errInjected, errInjected, "UNKNOWN"}} {
		p.o.Space = func(context.Context) (vfs.Space, error) { return r.space, r.err }
		p.wrote = false
		if err := p.pass(t.Context()); !errors.Is(err, r.want) || p.wrote {
			t.Errorf("%s: %v, wrote %v", r.state, err, p.wrote)
		}
		if got := a.adminArchive(&admin.ArchiveRoom{State: "OK"}); got.State != r.state || got.Refused == "" {
			t.Errorf("%s: %+v", r.state, got)
		}
		if now := filesBelow(t, disk.Simulator, "closure-v3"); !maps.Equal(now, before) {
			t.Errorf("%s: %v, before %v", r.state, now, before)
		}
		c.writes(roleC, "beside "+r.state)
	}
	p.o.Space = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: roomTotal, Free: roomLimit}, nil }
	c.mustPass(p)
	c.provenAt(p, disk, 4)
	if a.roomRefused.Load() != nil {
		t.Error("still refused")
	}
}

// A pass that was stopped says nothing about room, and a disk that is known to be full stays so
// whatever the last checkpoint was refused for.
func TestAdminArchiveKeepsWhatIsKnown(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one")
	c.pass()
	c.space = func() (vfs.Space, error) { return vfs.Space{}, errInjected }
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if err := c.p.askRoom(stopped, 0); err == nil || c.a.roomRefused.Load() != nil {
		t.Errorf("a stopped pass: %v, status %v", err, c.a.roomRefused.Load())
	}
	if err := c.p.askRoom(t.Context(), 0); err == nil {
		t.Fatal("not refused")
	}
	if got := c.a.adminArchive(&admin.ArchiveRoom{State: "FULL"}); got.State != "FULL" || got.Refused == "" {
		t.Errorf("%+v", got)
	}
}

// On a small disk the gated producer keeps the four checkpoints of its own view free, also when
// it has nothing to archive, and the status has the same limit.
func TestCheckpointKeepsFourCheckpointsFree(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	limit := 4 * c.a.largestCheckpoint()
	small := func(free uint64) {
		c.space = func() (vfs.Space, error) { return vfs.Space{Total: 9 * limit, Free: free}, nil }
	}
	small(limit - 1)
	if err := c.p.pass(t.Context()); !errors.Is(err, ErrArchiveFull) {
		t.Errorf("one byte below the limit: %v", err)
	}
	small(limit + 32<<20)
	c.pass()
	small(limit - 1)
	_, stop := c.watch()
	defer stop()
	if err := c.p.pass(t.Context()); !errors.Is(err, ErrArchiveFull) {
		t.Errorf("with nothing to archive: %v", err)
	}
	status := &CatchUp{repl: c.a, o: CatchUpOptions{Space: c.p.o.Space}}
	status.askRoom(t.Context())
	if got := status.room.Load(); got.State != "FULL" || got.Limit != limit {
		t.Errorf("%+v", got)
	}
}
