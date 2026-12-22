package fsservice

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The service's operation-ID set with Trim on (task q65, opids.go): it is
// what a restart would build, no more and no less.

// trimmingConfig turns Reuse and Trim on with small intervals and segments
// and leaves every limit at its default. With the default interval and
// segment size small writes reach a limit before the first trim (Durability
// part 3, "small writes can reach a limit before the first trim").
func trimmingConfig(c *Config) {
	c.Storage.Reuse, c.Storage.Trim = true, true
	c.Storage.IntervalBytes = 1 << 10
	c.Segment.MaximumBytes = 4 << 10
	c.Reclamation = &LocalReclamation{profile: *c.Validation}
	c.Logf = func(string, ...any) {}
}

// TestTrimmedRunPastIDBudget: with the default limits, but a 1 KiB interval
// and 4 KiB segments (trimmingConfig), a trimmed run of
// open and close cycles, one in four with a one-byte write, issues more IDs
// that no frame header carries (one pin per cycle, one segment per
// rotation) than the operation-ID budget holds (4,096 frames, 2 x 4,096
// reservations and 2 x 1,024 handles: 14,336), and is never refused; the
// set follows the retained journal, not the run.
func TestTrimmedRunPastIDBudget(t *testing.T) {
	f := setup(t, "sim")
	trimmingConfig(&f.c)
	f.start()
	file := f.create(f.c.Storage.Root, "long")
	object := file.Attr.Object
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: file.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: object, Count: 1})
	budget := f.service.config.Apply.MaxFrames + 2*f.service.config.Limits.Reservations + 2*f.service.config.Limits.Handles
	step := func(i int, c fsapi.Command) fsapi.Result {
		r := f.request(c)
		if r.Code != fsapi.OK {
			t.Fatalf("cycle %d, operation %d: %v with %d of %d operation IDs held, %+v", i, c.Operation, r.Code, len(f.service.ids), budget, f.service.Trim())
		}
		return r
	}
	cycles, largest := 0, 0
	for ; cycles+f.service.Trim().Removed <= budget+500; cycles++ {
		h := step(cycles, fsapi.Command{Operation: fsapi.Open, Object: object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
		if cycles%4 == 0 {
			step(cycles, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte{byte(cycles)}})
		}
		step(cycles, fsapi.Command{Operation: fsapi.Release, Handle: h})
		largest = max(largest, len(f.service.ids))
	}
	t.Logf("%d cycles, %d segments trimmed, at most %d of %d operation IDs held", cycles, f.service.Trim().Removed, largest, budget)
	if c := f.service.config; largest > c.Apply.MaxFrames+c.Limits.Reservations {
		t.Fatalf("%d operation IDs held, more than the retained frames and reservations allow", largest)
	}
}

// restartSet runs the start's own code (scanReservations, discover) over
// the reservation files and the journal after the service's floor.
func restartSet(t *testing.T, s *Service) map[fsapi.UUID]bool {
	t.Helper()
	p := &Service{config: s.config, anchor: s.anchor, ids: map[fsapi.UUID]bool{}, allocations: map[fsapi.ObjectID]bool{}, reserved: map[fsapi.UUID]reservation{}, releases: map[fsapi.ObjectID][]record.FrameRef{}}
	if err := p.scanReservations(t.Context()); err != nil {
		t.Fatalf("a restart refuses the reservations: %v", err)
	}
	if err := p.discover(t.Context()); err != nil {
		t.Fatalf("a restart refuses the journal: %v", err)
	}
	return p.ids
}

// missing lists the IDs of a that b does not hold.
func missing(a, b map[fsapi.UUID]bool) (out []fsapi.UUID) {
	for id := range a {
		if !b[id] {
			out = append(out, id)
		}
	}
	return out
}

// checkRestartSet requires the live set to equal the set a restart builds
// now. It runs between commands, when the worker is idle, and holds the
// source lock, so no trim runs; the window is first moved to the last
// trim's floor, as the next journal command would.
func checkRestartSet(t *testing.T, s *Service, at string) {
	t.Helper()
	s.sourceCut.Lock()
	defer s.sourceCut.Unlock()
	if err := s.syncWindow(); err != nil {
		t.Fatalf("%s: %v", at, err)
	}
	want := restartSet(t, s)
	if forgotten, kept := missing(want, s.ids), missing(s.ids, want); len(forgotten) != 0 || len(kept) != 0 {
		t.Fatalf("%s: live set %d IDs, a restart builds %d: %d forgotten (first %v), %d kept too long (first %v); %+v", at, len(s.ids), len(want), len(forgotten), first(forgotten), len(kept), first(kept), s.Trim())
	}
}

func first(ids []fsapi.UUID) string {
	if len(ids) == 0 {
		return "none"
	}
	return ids[0].String()
}

// mixedCycle is cycle i of a workload that issues every kind of ID: it
// creates a file, writes it, is refused a second exclusive create and a
// removal of a non-empty directory, renames, and unlinks and releases the
// file, which a reclaim then retires. after runs after every command.
func mixedCycle(f *fixture, i int, after func()) {
	f.t.Helper()
	root := f.c.Storage.Root
	run := func(want fsapi.Errno, c fsapi.Command) fsapi.Result {
		f.t.Helper()
		r := f.try(c)
		if r.Code != want {
			f.t.Fatalf("cycle %d, operation %d: %v, want %v", i, c.Operation, r.Code, want)
		}
		after()
		return r
	}
	name, moved := fmt.Sprintf("n%d", i), fmt.Sprintf("m%d", i)
	create := fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
	file := run(fsapi.OK, create)
	for n := range 3 {
		run(fsapi.OK, fsapi.Command{Operation: fsapi.Write, Handle: file.Handle, Offset: int64(n), Data: []byte{byte(i)}})
	}
	run(fsapi.Exists, create)
	run(fsapi.OK, fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: name, Destination: root, NewName: moved, DestinationMount: f.c.Storage.Volume})
	run(fsapi.NotFound, fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name})
	run(fsapi.OK, fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: moved})
	run(fsapi.OK, fsapi.Command{Operation: fsapi.Release, Handle: file.Handle})
	run(fsapi.OK, fsapi.Command{Operation: fsapi.Forget, Object: file.Attr.Object, Count: 1})
}

// TestLiveIDSetEqualsRestart: after every command of a trimmed run, also
// one whose trim was cut short at each of its stages, the live set equals
// the set a restart would build; and a real restart in the middle builds
// that set.
func TestLiveIDSetEqualsRestart(t *testing.T) {
	for _, stage := range []failpoint.Name{"", failpoint.StorageTrimBeforeUnlink, failpoint.StorageTrimUnlinked, failpoint.StorageTrimDirSynced} {
		t.Run("trim-error="+string(stage), func(t *testing.T) {
			t.Parallel()
			f := setup(t, "os")
			trimmingConfig(&f.c)
			reg, ctl := failpoint.NewForTesting()
			f.c.Storage.Failpoints = reg
			if stage != "" {
				if _, err := ctl.Enable(stage, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("trim cut short"), Nth: 3}); err != nil {
					t.Fatal(err)
				}
			}
			f.start()
			for round := range 2 {
				for i := range 25 {
					i += 100 * round
					mixedCycle(f, i, func() { checkRestartSet(t, f.service, fmt.Sprintf("cycle %d", i)) })
				}
				st := f.service.Trim()
				if st.Trims == 0 || st.Window == 0 || (stage != "" && round == 0) != (st.Failures > 0) {
					t.Fatalf("round %d: fixture: %+v", round, st)
				}
				if err := f.service.Close(); err != nil {
					t.Fatal(err)
				}
				f.service = nil
				f.counter++
				f.c.Workspace.ID = uid(f.counter)
				f.start()
				checkRestartSet(t, f.service, "restart")
			}
		})
	}
}

const opidChildEnv = "HFS_Q65_CHILD"

// opidChild is what the parent hands the child process; Paths are the
// volume's five roots.
type opidChild struct {
	Base      string
	Paths     []string
	Selection apply.Selection
	Hook      failpoint.Name
	Nth       uint64
}

// opidReport is the child's live set after an acknowledged command.
type opidReport struct {
	IDs      []fsapi.UUID
	Reserved int
	Through  uint64
}

const opidChildExit = 77

// TestIDSetAfterKill: a child dies (no cleanup runs) inside a commit that
// raises the floor or at a stage of its trim. The restart's set then holds
// nothing the child's live set had forgotten, except operations journaled
// after the child's last report; and the live set of the restarted service
// goes on equal to a restart's.
func TestIDSetAfterKill(t *testing.T) {
	for _, hook := range []failpoint.Name{failpoint.StorageCommitFloorChosen, failpoint.StorageCommitMeta, failpoint.StorageCommitReread, failpoint.StorageTrimBeforeUnlink, failpoint.StorageTrimUnlinked, failpoint.StorageTrimDirSynced} {
		for _, nth := range []uint64{4, 13} {
			t.Run(fmt.Sprintf("%s/%d", hook, nth), func(t *testing.T) {
				t.Parallel()
				f := &fixture{t: t, backend: "os", counter: 20000, base: t.TempDir()}
				setupIn(t, f)
				trimmingConfig(&f.c)
				last := runOpidChild(t, opidChild{Base: f.base, Paths: f.paths, Selection: f.c.Selection, Hook: hook, Nth: nth})
				f.start()
				live := map[fsapi.UUID]bool{}
				for _, id := range last.IDs {
					live[id] = true
				}
				// The command in flight may have left one reservation file and
				// no frame yet.
				inFlight := len(f.service.reserved) - last.Reserved
				if inFlight < 0 || inFlight > 1 {
					t.Fatalf("%d reservations after the kill, %d reported", len(f.service.reserved), last.Reserved)
				}
				for _, id := range missing(f.service.ids, live) {
					seq := lastFrameOf(t, f.service, id)
					if seq > last.Through {
						continue
					}
					if inFlight--; seq != 0 || inFlight < 0 {
						t.Fatalf("the restart keeps %v (last frame %d); the live set had forgotten it at %d", id, seq, last.Through)
					}
				}
				checkRestartSet(t, f.service, "restart after the kill")
				for i := range 10 {
					i += 1000
					mixedCycle(f, i, func() { checkRestartSet(t, f.service, fmt.Sprintf("cycle %d", i)) })
				}
				if st := f.service.Trim(); st.Trims == 0 {
					t.Fatalf("no trim after the restart: %+v", st)
				}
			})
		}
	}
}

// lastFrameOf is the last retained sequence whose header carries id (0 for
// an ID only a reservation file carries).
func lastFrameOf(t *testing.T, s *Service, id fsapi.UUID) (seq uint64) {
	t.Helper()
	s.sourceCut.Lock()
	defer s.sourceCut.Unlock()
	r, err := s.reader(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	for {
		e, err := r.Next(t.Context())
		if err != nil {
			return seq
		}
		if e.Record.Header.Operation == id {
			seq = e.Reference.Position.Sequence
		}
	}
}

func runOpidChild(t *testing.T, spec opidChild) (last opidReport) {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestIDSetAfterKillChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), opidChildEnv+"="+string(raw))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != opidChildExit {
		t.Fatalf("the child did not die at %s: %v\n%s", spec.Hook, err, out)
	}
	if raw, err = os.ReadFile(filepath.Join(spec.Base, "report.json")); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &last); err != nil {
		t.Fatal(err)
	}
	return last
}

// TestIDSetAfterKillChild is the child process of TestIDSetAfterKill. It
// does nothing in a normal run.
func TestIDSetAfterKillChild(t *testing.T) {
	raw := os.Getenv(opidChildEnv)
	if raw == "" {
		t.Skip("child: run only by TestIDSetAfterKill")
	}
	var spec opidChild
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, backend: "os", counter: 30000, base: spec.Base}
	f.c = fixtureConfig("os")
	var roots []*vfs.OS
	for _, dir := range spec.Paths {
		root, err := vfs.NewOS(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	f.c.Source, f.c.Reservations = roots[0], roots[1]
	f.c.Workspace = Workspace{ID: uid(30000), Data: roots[2], Journal: roots[3], Progress: roots[4]}
	f.c.Selection = spec.Selection
	trimmingConfig(&f.c)
	reg, ctl := failpoint.NewForTesting()
	f.c.Storage.Failpoints = reg
	if _, err := ctl.Enable(spec.Hook, failpoint.Rule{Action: failpoint.Crash, ExitCode: opidChildExit, Nth: spec.Nth}); err != nil {
		t.Fatal(err)
	}
	f.start()
	report := func() {
		r := opidReport{Reserved: len(f.service.reserved), Through: f.service.selection.Through.Position.Sequence}
		for id := range f.service.ids {
			r.IDs = append(r.IDs, id)
		}
		encoded, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		// Renamed into place: the death can come at any moment.
		name := filepath.Join(spec.Base, "report.json")
		if err = os.WriteFile(name+".new", encoded, 0o600); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(name+".new", name); err != nil {
			t.Fatal(err)
		}
	}
	report()
	for i := range 200 {
		mixedCycle(f, i, report)
	}
}
