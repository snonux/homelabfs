package normalnode

// The power goes in a write to an own journal, of B, of C or of both, while clients write at both (task ad5, T15): whatever is left of the
// frame, both nodes build the same view, and it has every write that a client was told of.

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// cutWrites takes the power of all nodes in write number at of a frame at node role, of which eighths of 8 parts come to the file.
type cutWrites struct {
	SegmentJournals
	role, at, eighths int
	disks             [roles]*writeDisk
	out               context.CancelFunc
	mu                sync.Mutex
	gone              bool
}

func (c *cutWrites) over(t *testing.T, role int) (*vfs.Simulator, Journals) {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep}) // so that the part of the frame stays
	if err != nil {
		t.Fatal(err)
	}
	c.disks[role] = &writeDisk{Simulator: disk, c: c, role: role}
	return disk, SegmentJournals{Backend: c.disks[role]}
}

type writeDisk struct {
	*vfs.Simulator
	c      *cutWrites
	role   int
	writes int
	cut    bool
}

func (d *writeDisk) on() error {
	d.c.mu.Lock()
	defer d.c.mu.Unlock()
	if d.c.gone {
		return errPowerGone
	}
	return nil
}

// write is whether this write is cut.
func (d *writeDisk) write() (now bool, err error) {
	c := d.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return false, errPowerGone
	}
	d.writes++
	if d.cut = d.role == c.role && d.writes == c.at; d.cut {
		c.gone = true
		c.out()
	}
	return d.cut, nil
}

func (d *writeDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if err := d.on(); err != nil {
		return nil, err
	}
	f, err := d.Simulator.Open(ctx, name, flag, mode)
	if err != nil || flag&os.O_CREATE == 0 || !strings.HasSuffix(name, ".hfsn") {
		return f, err
	}
	return &writeFile{f, d}, nil
}

func (d *writeDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.on(); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, name)
}

type writeFile struct {
	vfs.File
	d *writeDisk
}

func (f *writeFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	now, err := f.d.write()
	if err != nil {
		return 0, err
	}
	if now {
		_, _ = f.File.WriteAt(ctx, p[:len(p)*f.d.c.eighths/8], off)
		return 0, errPowerGone
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f *writeFile) Sync(ctx context.Context) error {
	if err := f.d.on(); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

// losesTheLast cuts the last frame of an own journal, whose append had returned.
func (r *reported) losesTheLast() (kind uint16) {
	r.t.Helper()
	own, err := EarlierStreams(r.t.Context(), r.disk, r.auth, r.starts[0].Node, record.UUID{})
	if err != nil || len(own) != 1 {
		r.t.Fatal(own, err)
	}
	src, _, err := segment.LookAtOriginSource(r.t.Context(), r.disk, own[0], r.limits)
	if err != nil {
		r.t.Fatal(err)
	}
	last, err := src.LastFrame(r.t.Context())
	if err != nil || last == nil {
		r.t.Fatal(last, err)
	}
	(&small{reported: r}).cutTo(segment.OriginDirectory(own[0])+"/"+segment.FrameName(last.Sequence), 60)
	return last.Kind
}

// beganAnother puts the beginning of one more frame at the end of an own journal, as a confirmation that this node was writing at that
// moment: no client waits for one. It is false for a node without a frame.
func (r *reported) beganAnother(eighths int) bool {
	r.t.Helper()
	own, err := EarlierStreams(r.t.Context(), r.disk, r.auth, r.starts[0].Node, record.UUID{})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, s := range own {
		src, end, err := segment.LookAtOriginSource(r.t.Context(), r.disk, s, r.limits)
		if err != nil || end != nil {
			r.t.Fatal(end, err)
		}
		last, err := src.LastFrame(r.t.Context())
		if err != nil || last == nil {
			continue
		}
		(&small{reported: r}).put(segment.OriginDirectory(s)+"/"+segment.FrameName(last.Sequence+1), ownFrame(r.t, s, last.Sequence+1)[:20*eighths])
		return true
	}
	return false
}

// leaves puts on the disks what else is cut, and gives how many cut ends there are.
func (power *cutWrites) leaves(b, c *reported, both bool) (want int) {
	b.t.Helper()
	if power.at == 0 {
		want = 1
		if kind := []*reported{b, c}[power.role-1].losesTheLast(); kind != record.NormalResultKind {
			b.t.Fatalf("the last frame is of kind %d", kind)
		}
	} else if power.gone {
		want = 1
		if other := []*reported{b, c}[2-power.role]; both && other.beganAnother(power.eighths) {
			want = 2
		}
	}
	return want
}

// survivesTheCut lets both clients work until the power is gone, takes the disks of B and C through the reports to the view, and gives how
// many cut ends the reports have. A's disk is gone, as in each takeover by the pair.
func (power *cutWrites) survivesTheCut(t *testing.T, seed uint64, both bool) (cuts, want int) {
	t.Helper()
	ctx, out := context.WithCancel(t.Context())
	defer out()
	power.out = out
	w := newLastWorld(t, seed, func(rc *RoleConfig) { rc.Journals = power })
	w.power = ctx
	w.works(4)
	b, c := w.reported()
	b.cuts, c.cuts = true, true
	want = power.leaves(b, c, both)
	p := pairOfNodes(t, b, c)
	sets, err := p.exchange(b, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sets {
		if s.Unknown() {
			t.Fatal("a mark")
		}
		cuts += len(s.Cuts())
	}
	p.givesUpA(w.authority)
	agreed, err := p.agrees(b, c)
	if err != nil {
		for _, r := range []*reported{b, c} { // the message that the peer gets is cut short
			_, err := r.launch(nil).seal(t.Context())
			_, _, err2 := made(t.Context(), r.launch(nil))
			t.Logf("%v; %v", err, err2)
		}
		t.Fatal(err)
	}
	b.crash() // everything goes down once more behind S5
	c.crash()
	atB, in := w.view(b.launchAgain(), p.promise, agreed)
	atC, _ := w.view(c.launchAgain(), p.promise, agreed)
	if atB.Digest() != atC.Digest() {
		t.Fatal("the views of B and C differ")
	}
	w.tells(contents(atB.Inherited().Files))
	w.remembers(atB, in)
	w.succeeds(atB, in)
	return cuts, want
}

func TestTheSuccessorBehindACutInEachWrite(t *testing.T) {
	for _, x := range []struct {
		name string
		role int
		both bool
	}{{"B", roleB, false}, {"C", roleC, false}, {"both", roleC, true}} {
		t.Run(x.name, func(t *testing.T) {
			two := 0
			for n := 1; ; n++ {
				power := &cutWrites{role: x.role, at: n, eighths: n % 8}
				cuts, want := power.survivesTheCut(t, 1500+uint64(n), x.both)
				if t.Failed() || cuts != want {
					t.Fatalf("write %d: %d cut ends in the reports, want %d", n, cuts, want)
				}
				if want == 2 {
					two++
				}
				if want == 0 {
					if n < 8 || x.both && two == 0 {
						t.Fatalf("%d writes, %d times two cut ends", n-1, two)
					}
					t.Logf("%d writes, %d times two cut ends", n-1, two)
					return
				}
			}
		})
	}
}

// The disk of C, or of B, loses the one frame that was synced last, the result of a write that a client was told of. That is outside of
// what a disk may do, and still it costs nobody a write: the commit before it was synced first, and the survey takes that up.
func TestALastResultThatADiskLost(t *testing.T) {
	for _, role := range []int{roleB, roleC} {
		for seed := range uint64(4) {
			power := &cutWrites{role: role}
			if cuts, want := power.survivesTheCut(t, 1700+seed, false); cuts != want {
				t.Fatalf("%d cut ends, want %d", cuts, want)
			}
		}
	}
}
