package fsservice

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

type astraResWatch struct {
	storage.Filesystem
	excl atomic.Int32
}

func (w *astraResWatch) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 && flag&os.O_EXCL != 0 {
		w.excl.Add(1)
	}
	return w.Filesystem.Open(ctx, name, flag, mode)
}

func astraBorn(parent fsapi.ObjectID, name string, at, mt fsapi.Timestamp) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Create, Parent: parent, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}, Attributes: fsapi.Attributes{Atime: &at, Mtime: &mt}}
}

func astraVerifierTimes() (fsapi.Timestamp, fsapi.Timestamp) {
	return fsapi.Timestamp{Seconds: 0x0a0b0c0d}, fsapi.Timestamp{Seconds: 0x10203040}
}

func astraReleaseForget(t *testing.T, f *fixture, r fsapi.Result) {
	t.Helper()
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
}

// The file and its times are one Create: Lookup sees them at once, a restart
// replays them, and the reservation of that allocation is a finished file.
func TestReviewAstraCreateTimesOneMutationAndReservation(t *testing.T) {
	f := setup(t, "os")
	watch := &astraResWatch{Filesystem: f.c.Reservations}
	f.c.Reservations = watch
	f.start()
	at, mt := astraVerifierTimes()
	beforeSeq := f.service.Status().SourcePosition.Sequence
	beforeExcl := watch.excl.Load()
	r := f.ok(astraBorn(f.c.Storage.Root, "born", at, mt))
	if r.Attr.Atime != at || r.Attr.Mtime != mt || r.Attr.Ctime == at {
		t.Fatalf("created as %+v", r.Attr)
	}
	if n := f.service.Status().SourcePosition.Sequence - beforeSeq; n < 1 {
		t.Fatal("create wrote no journal frame")
	}
	if watch.excl.Load() <= beforeExcl {
		t.Fatal("timed create wrote no O_EXCL reservation")
	}
	astraReleaseForget(t, f, r)
	f.restart()
	l := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "born"})
	if l.Attr.Atime != at || l.Attr.Mtime != mt {
		t.Fatalf("after replay %+v", l.Attr)
	}
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: l.Attr.Object, Count: 1})
}

func TestReviewAstraDispatchRefusesDroppedTimes(t *testing.T) {
	f := setup(t, "os")
	f.start()
	at, mt := astraVerifierTimes()
	root := f.c.Storage.Root
	held := reservationFiles(t, f)
	bad := astraBorn(root, "nope", at, mt)
	bad.Flags.Exclusive = false
	bad.Mount = f.c.Storage.Volume
	if err := f.service.Dispatch(t.Context(), fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001}), bad); !errors.Is(err, fsapi.Invalid) {
		t.Fatal("non-exclusive create with times", err)
	}
	mkdir := fsapi.Command{Operation: fsapi.Mkdir, Mount: f.c.Storage.Volume, Parent: root, Name: "d", Mode: 0o755, Attributes: fsapi.Attributes{Atime: &at}}
	if err := f.service.Dispatch(t.Context(), fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001}), mkdir); !errors.Is(err, fsapi.Invalid) {
		t.Fatal("mkdir with times", err)
	}
	if f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "nope"}).Code != fsapi.NotFound {
		t.Fatal("refused create left a name")
	}
	if got := reservationFiles(t, f); len(got) != len(held) {
		t.Fatalf("refused create wrote a reservation: %v", got)
	}
}

func TestReviewAstraPlannerKeepsTimes(t *testing.T) {
	f := newLogicalFixture(t)
	at, mt := astraVerifierTimes()
	c := astraBorn(f.local.c.Storage.Root, "planned", at, mt)
	c.Mount = f.local.c.Storage.Volume
	o := f.observation()
	defer func() { _ = o.Close() }()
	p, err := f.planner.Plan(t.Context(), o, logicalCred(), c, uid(77), fsapi.ObjectID{Home: c.Mount, Allocation: uid(78)})
	if err != nil {
		t.Fatal(err)
	}
	id := p.Mutation.Intent.Arguments.(record.Create).Object
	found := false
	for _, e := range p.Mutation.Intent.SelectedMetadata {
		if e.Object == id {
			found = e.After.Atime == at && e.After.Mtime == mt
		}
	}
	if !found {
		t.Fatal("planner dropped the create times", p.Mutation.Intent.SelectedMetadata)
	}
	c.Attributes.AtimeNow = true
	o2 := f.observation()
	defer func() { _ = o2.Close() }()
	if _, err := f.planner.Plan(t.Context(), o2, logicalCred(), c, uid(79), fsapi.ObjectID{Home: c.Mount, Allocation: uid(80)}); !errors.Is(err, fsapi.Invalid) {
		t.Fatal("planner accepted atime now", err)
	}
}

func TestReviewAstraControlledPlanRefusesTimesOnMkdir(t *testing.T) {
	f := setup(t, "os")
	permissions, err := NewUnixPermissions(uid(60))
	if err != nil {
		t.Fatal(err)
	}
	f.c.Permissions = permissions
	f.start()
	at, _ := astraVerifierTimes()
	err = f.service.Controlled(t.Context(), *f.c.Validation, func(ctx context.Context, cut *ControlledCut) error {
		c := fsapi.Command{Mount: f.c.Storage.Volume, Generation: f.c.Workspace.ID, Operation: fsapi.Mkdir, Parent: f.c.Storage.Root, Name: "d", Mode: 0o755, Attributes: fsapi.Attributes{Atime: &at}}
		_, err := cut.PlanControlled(ctx, fsapi.Cred{UID: 1000, GID: 1001, Groups: []uint32{200}}, c, uid(61), fsapi.ObjectID{Home: f.c.Storage.Volume, Allocation: uid(62)}, nil)
		if !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("controlled mkdir with times: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func astraDispatch(f *fixture, c fsapi.Command) (fsapi.Result, error) {
	c.Mount = f.c.Storage.Volume
	req := fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001, Groups: []uint32{200, 300}})
	if err := f.service.Dispatch(f.t.Context(), req, c); err != nil {
		return fsapi.Result{}, err
	}
	return req.Completion().Wait(f.t.Context())
}

func TestReviewAstraConcurrentCreatesKeepTimes(t *testing.T) {
	f := setup(t, "os")
	f.start()
	at, mt := astraVerifierTimes()
	var wg sync.WaitGroup
	errc := make(chan string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := string(rune('a' + i))
			r, err := astraDispatch(f, astraBorn(f.c.Storage.Root, name, at, mt))
			if err != nil || r.Code != fsapi.OK || r.Attr.Atime != at || r.Attr.Mtime != mt {
				errc <- name
			}
		}(i)
	}
	wg.Wait()
	close(errc)
	for name := range errc {
		t.Error("concurrent create", name)
	}
}

func TestReviewAstraCreateWithoutTimesKeepsTheClock(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	r := f.create(f.c.Storage.Root, "plain")
	now := (fixedClock{}).Now()
	if r.Attr.Atime != now || r.Attr.Mtime != now {
		t.Fatalf("plain create times %+v", r.Attr)
	}
}
