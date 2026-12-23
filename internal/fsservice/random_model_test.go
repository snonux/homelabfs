package fsservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// modelLimits names the one limit that each volume is small in. The case
// "reservations" caps the reservation files at 12 and leaves the journal wide.
var modelLimits = []string{"reservations", "operations", "frames", "bytes", "segment-bytes", "segments"}

// TestRandomSmallVolumes is the random model from the review of tasks 2c5
// and vb5. Each volume is small in one limit. Random commands fill it, it
// stops, crashes (also inside a commit) and starts again with the same
// settings, and at the end it is filled for good and emptied. It proves:
//
//   - every start succeeds, and the acknowledged names are there and no others;
//   - no release or forget is refused, and no command blocks the service by
//     itself, however full the volume is;
//   - a full volume still removes files: as many as the journal's last share
//     carries, and all of them when only the reservation files are at their cap;
//   - an operation ID stays taken while a reservation file or a retained frame
//     names it, and a file's identity stays taken too, over restarts as well;
//   - a refused command keeps neither its operation ID nor its reservation
//     file, unless that file cannot be removed;
//   - the live counters equal a recount of the catalog and the journal, and
//     with Trim on the ID set is exactly what a restart would build;
//   - with Trim on a blocked stop keeps the guard (task 0c5).
//
// Volumes alternate between Trim off, where a crash loses unsynced data, and
// Trim on, where it does not (the kept index needs a real directory).
//
// Two faults of the model itself looked like faults of the service and had to
// be fixed; both are marked at modelIDs.Read. The first handed one ID out
// twice, the second handed out the ID of the fixture's first segment.
//
// The normal suite runs 12 volumes, each limit with Trim off and on; -short
// runs none. HFS_MODEL_VOLUMES=N runs N. All that is random in a volume comes
// from its number, so a failed one is repeated with the same N and -run; with
// Trim on the timing of commits and trims still differs from run to run.
func TestRandomSmallVolumes(t *testing.T) {
	volumes := 2 * len(modelLimits)
	if testing.Short() {
		volumes = 0
	}
	if v := os.Getenv("HFS_MODEL_VOLUMES"); v != "" {
		var err error
		if volumes, err = strconv.Atoi(v); err != nil {
			t.Fatalf("HFS_MODEL_VOLUMES=%q: %v", v, err)
		}
	}
	if volumes == 0 {
		t.Skip("no volumes")
	}
	models := make([]*volumeModel, volumes)
	t.Run("volumes", func(t *testing.T) {
		for i := range volumes {
			m := newVolumeModel(i)
			t.Run(m.name, func(t *testing.T) {
				t.Parallel()
				m.run(t)
				models[i] = m
			})
		}
	})
	if t.Failed() || slices.Contains(models, nil) {
		return // failed, or -run chose some of them
	}
	requireModelReach(t, models)
}

// requireModelReach fails if the volumes together missed what they are for.
func requireModelReach(t *testing.T, models []*volumeModel) {
	t.Helper()
	starts, cuts, reissued, kept, trims := 0, 0, 0, 0, 0
	for _, m := range models {
		starts += m.starts
		cuts += m.cuts
		reissued += m.ids.reissued
		kept = max(kept, m.kept)
		trims += m.trims
	}
	t.Logf("%d volumes: %d starts, %d after a cut, %d IDs handed out again, at most %d reservation files held, %d trims", len(models), starts, cuts, reissued, kept, trims)
	if len(models) >= 2*len(modelLimits) && (cuts == 0 || reissued == 0 || kept == 0 || trims == 0) {
		t.Fatal("the volumes missed a cut, an ID handed out again, a held file or a trim")
	}
}

// volumeModel is one small volume and what must be true of it.
type volumeModel struct {
	*fixture
	name    string
	limit   string
	trim    bool
	r       *rand.Rand
	disk    *modelDisk
	ids     *modelIDs
	names   map[string]bool // acknowledged names; true: a directory
	unsure  string          // the name of the command a cut hit: the start decides
	isDir   bool            // unsure is a directory
	lookups []fsapi.ObjectID
	handles []fsapi.OpenHandle
	next    int
	log     []string

	starts, cuts, trims int
	kept                int // most reservation files held at once
}

// newVolumeModel derives everything about volume i from its number.
//
// Half the volumes hand IDs out again and the others put cuts into the
// reservation root, never both. Together they can refuse a start: a crash
// brings back a file whose unlink was not synced, and its operation, drawn
// again, is cut between the new file and the directory sync. Two files then
// name one operation. Outside this model that needs 122 random bits to repeat.
func newVolumeModel(i int) *volumeModel {
	limit, round := i%len(modelLimits), i/len(modelLimits)
	seed := uint64(i)
	again := (limit+round/2)%2 == 0
	m := &volumeModel{limit: modelLimits[limit], trim: round%2 == 1, names: map[string]bool{}}
	m.r = rand.New(rand.NewPCG(seed, 1))
	m.disk = &modelDisk{r: rand.New(rand.NewPCG(seed, 2)), rootCuts: !again}
	m.ids = &modelIDs{r: rand.New(rand.NewPCG(seed, 3)), again: again}
	m.name = fmt.Sprintf("%d-%s-trim-%v", i, m.limit, m.trim)
	return m
}

// run is the life of the volume.
func (m *volumeModel) run(t *testing.T) {
	m.setup(t)
	for range 6 {
		m.disk.refuse([]int{0, 10, 60, 100}[m.r.IntN(4)])
		m.steps(60+m.r.IntN(250), false)
		m.stop(m.r.IntN(2) == 0)
		if m.r.IntN(3) == 0 { // crashes in a row at the limit
			for range 3 {
				m.disk.cutAfter(1 + m.r.IntN(8))
				m.steps(30, m.r.IntN(2) == 0)
				m.stop(true)
			}
		}
	}
	m.finish()
}

func (m *volumeModel) setup(t *testing.T) {
	t.Helper()
	m.fixture = &fixture{t: t, backend: "sim", counter: 20000}
	if m.trim {
		m.backend = "os"
	}
	setupIn(t, m.fixture)
	m.c.Limits.Reservations, m.c.Limits.Handles = 4000, 64
	m.c.Segment.MaximumBytes = uint64(6000 + m.r.IntN(30000))
	m.shrink()
	m.c.Segment.Failpoint = func(string) error { return m.disk.hit() }
	m.c.Reservations = &modelRoot{Filesystem: m.c.Reservations, disk: m.disk}
	m.c.Random = m.ids
	m.c.Logf = func(string, ...any) {}
	m.c.Reclamation = localPolicy(t, m.fixture)
	if m.trim {
		m.c.Storage.Reuse, m.c.Storage.Trim = true, true
		m.c.Storage.IntervalBytes = 1 << 10
		m.c.FreshWorkspace = func(context.Context) (Workspace, error) {
			m.workspace()
			return m.c.Workspace, nil
		}
	}
	m.start()
}

// shrink makes the volume small in its one limit.
func (m *volumeModel) shrink() {
	switch m.limit {
	case "reservations":
		m.c.Limits.Reservations = 12
	case "operations":
		m.c.Storage.Limits.Operations = 130 + m.r.IntN(400)
	case "frames":
		m.c.Apply.MaxFrames = 200 + m.r.IntN(600)
	case "bytes":
		m.c.Apply.MaxBytes = int64(100<<10 + m.r.IntN(200<<10))
	case "segment-bytes":
		m.c.Segment.Recovery.Limits.Bytes = int64(100<<10 + m.r.IntN(200<<10))
	case "segments":
		m.c.Segment.MaximumBytes = uint64(6000 + m.r.IntN(4000))
		m.c.Segment.Recovery.Limits.Segments = 9 + m.r.IntN(12)
	}
}

func (m *volumeModel) fail(format string, args ...any) {
	m.t.Helper()
	m.t.Fatalf("%s\nlast commands: %v", fmt.Sprintf(format, args...), m.log[max(0, len(m.log)-15):])
}

// do sends one command. After it the caller must look at m.disk.dead(): a cut
// leaves the outcome open.
func (m *volumeModel) do(what string, c fsapi.Command) fsapi.Result {
	m.t.Helper()
	m.ids.drawn = nil
	held := len(m.service.reserved)
	res := m.try(c)
	m.log = append(m.log, fmt.Sprintf("%s=%v", what, res.Code))
	state := m.service.State() // before dead: a background cut may come between
	if m.disk.dead() {
		return res
	}
	if state != Serving {
		m.fail("%s answered %v and blocked the service", what, res.Code)
	}
	if res.Code == fsapi.NoSpace {
		m.requireNothingKept(what, held)
		m.ids.back = append(m.ids.back, m.ids.drawn...)
	}
	m.requireHeld()
	return res
}

// requireNothingKept: a refused command gives back its reservation file,
// unless the disk refuses the unlink, and every ID that no such file names.
// held is the number of files before it.
func (m *volumeModel) requireNothingKept(what string, held int) {
	m.t.Helper()
	s := m.service
	if now := len(s.reserved); now > held && !m.disk.refuses() {
		m.fail("a refused %s left its reservation file: %d held, before %d", what, now, held)
	}
	for _, id := range m.ids.drawn {
		if _, named := s.reserved[id]; s.ids[id] && !named {
			m.fail("a refused %s left its operation ID %v taken", what, fsapi.UUID(id))
		}
	}
}

// requireHeld: every reservation file held keeps its operation ID and its
// identity taken. With Trim on the service forgets an applied identity, which
// the catalog then names.
func (m *volumeModel) requireHeld() {
	m.t.Helper()
	s := m.service
	for op, file := range s.reserved {
		taken := s.allocations[file.id]
		if !taken {
			var err error
			if taken, err = s.applied.Store.Allocated(m.t.Context(), file.id); err != nil {
				m.fail("allocated: %v", err)
			}
		}
		if !s.ids[op] || !taken {
			m.fail("a reservation file names operation %v, but its ID (taken: %v) or its identity (taken: %v) is free", op, s.ids[op], taken)
		}
	}
	m.kept = max(m.kept, len(s.reserved))
}

// audit checks the whole volume between two commands.
func (m *volumeModel) audit() {
	m.t.Helper()
	m.requireHeld()
	held := map[string]bool{}
	for _, file := range m.service.reserved {
		held[reservationName(file.id)] = true
	}
	for _, name := range reservationFiles(m.t, m.fixture) {
		if !held[name] {
			m.fail("%s is on disk but not held", name)
		}
	}
	if err := m.service.writer.Flush(m.t.Context()); err != nil {
		m.fail("flush: %v", err)
	}
	var err error
	for range 5 { // the committer may move the catalog between two reads of it
		if err = m.recount(); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	m.fail("%v", err)
}

// recount compares the live counters with what is stored.
func (m *volumeModel) recount() error {
	s, ctx := m.service, m.t.Context()
	s.sourceCut.Lock() // no trim removes a segment meanwhile
	defer s.sourceCut.Unlock()
	if err := s.syncWindow(); err != nil {
		return err
	}
	live, err := s.applied.Store.Totals(ctx)
	if err != nil {
		return err
	}
	counted, err := verifyCatalogIndex(s.applied.Store, ctx)
	if err != nil {
		return err
	}
	if live != counted {
		return fmt.Errorf("live totals %+v, recounted %+v", live, counted)
	}
	frames, named, err := m.retained()
	if err != nil {
		return err
	}
	if u := s.writer.Usage(); frames != u.Frames {
		return fmt.Errorf("the writer counts %d frames, a reader %d", u.Frames, frames)
	}
	for op := range s.reserved {
		named[op] = true
	}
	if m.trim && !maps.Equal(named, s.ids) {
		return fmt.Errorf("%d live operation IDs, a restart would build %d", len(s.ids), len(named))
	}
	return nil
}

// retained reads the journal: the number of frames and their operations, each
// of which must be taken and belong to one frame, or to one mutation and its
// commit. The caller holds sourceCut.
func (m *volumeModel) retained() (frames int64, named map[fsapi.UUID]bool, err error) {
	r, err := m.service.reader(m.t.Context())
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = r.Close() }()
	named, kinds := map[fsapi.UUID]bool{}, map[fsapi.UUID]string{}
	for {
		e, err := r.Next(m.t.Context())
		if err == io.EOF {
			return frames, named, nil
		}
		if err != nil {
			return 0, nil, err
		}
		op, kind := e.Record.Header.Operation, fmt.Sprintf("%T", e.Record.Payload)
		if !m.service.ids[op] {
			return 0, nil, fmt.Errorf("a retained %s frame names operation %v, whose ID is free", kind, op)
		}
		if was := kinds[op]; was != "" && (was != "record.Mutation" || kind != "record.Commit") {
			return 0, nil, fmt.Errorf("operation %v is in a %s and a %s frame", op, was, kind)
		}
		frames, named[op], kinds[op] = frames+1, true, kind
	}
}

// steps runs up to n random commands, until a cut. removing prefers commands
// that make room.
func (m *volumeModel) steps(n int, removing bool) {
	m.t.Helper()
	for range n {
		m.step(removing)
		if m.disk.dead() {
			return
		}
		if m.r.IntN(80) == 0 {
			m.disk.cutAfter(1 + m.r.IntN(12))
		}
	}
}

func (m *volumeModel) step(removing bool) {
	m.t.Helper()
	n := m.r.IntN(100)
	if removing {
		n = 60 + m.r.IntN(40)
	}
	switch {
	case n < 30:
		m.create()
	case n < 35:
		m.mkdir()
	case n < 48:
		m.write()
	case n < 52:
		m.setattr()
	case n < 58:
		m.rename()
	case n < 66:
		m.open()
	case n < 74:
		m.forget()
	case n < 80:
		m.release()
	case n < 84:
		m.truncate()
	default:
		m.remove()
	}
}

func (m *volumeModel) root() fsapi.ObjectID { return m.c.Storage.Root }

func (m *volumeModel) fresh(prefix string) string {
	m.next++
	return fmt.Sprintf("%s%05d", prefix, m.next)
}

// pick returns a random file (or directory) name, "" if there is none.
func (m *volumeModel) pick(dir bool) string {
	var all []string
	for name, d := range m.names {
		if d == dir {
			all = append(all, name)
		}
	}
	if len(all) == 0 {
		return ""
	}
	slices.Sort(all)
	return all[m.r.IntN(len(all))]
}

// settled reports whether the command on name succeeded. After a cut the name
// is unsure; any code but OK and NO_SPACE fails the test.
func (m *volumeModel) settled(what, name string, dir bool, code fsapi.Errno) bool {
	m.t.Helper()
	if m.disk.dead() {
		m.unsure, m.isDir = name, dir
		return false
	}
	if code != fsapi.OK && code != fsapi.NoSpace {
		m.fail("%s: %v", what, code)
	}
	return code == fsapi.OK
}

// create reports whether the volume took one more file.
func (m *volumeModel) create() bool {
	m.t.Helper()
	name := m.fresh("f")
	res := m.do("create", fsapi.Command{Operation: fsapi.Create, Parent: m.root(), Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if !m.settled("create", name, false, res.Code) {
		return false
	}
	m.names[name] = false
	m.lookups = append(m.lookups, res.Attr.Object)
	m.handles = append(m.handles, res.Handle)
	return true
}

func (m *volumeModel) mkdir() {
	m.t.Helper()
	name := m.fresh("d")
	res := m.do("mkdir", fsapi.Command{Operation: fsapi.Mkdir, Parent: m.root(), Name: name, Mode: 0o777})
	if m.settled("mkdir", name, true, res.Code) {
		m.names[name] = true
		m.lookups = append(m.lookups, res.Attr.Object)
	}
}

func (m *volumeModel) write() {
	m.t.Helper()
	if len(m.handles) == 0 {
		return
	}
	h := m.handles[m.r.IntN(len(m.handles))]
	m.do("write", fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: int64(m.r.IntN(5000)), Data: make([]byte, 1+m.r.IntN(3000))})
}

func (m *volumeModel) setattr() {
	m.t.Helper()
	mode := uint16(0o600 + m.r.IntN(8))
	m.do("setattr", fsapi.Command{Operation: fsapi.Setattr, Object: m.root(), Attributes: fsapi.Attributes{Mode: &mode}})
}

// rename replaces one file by another, so the second name exists either way.
func (m *volumeModel) rename() {
	m.t.Helper()
	from, to := m.pick(false), m.pick(false)
	if from == to {
		return
	}
	res := m.do("rename", fsapi.Command{Operation: fsapi.RenameOp, Parent: m.root(), Name: from, Destination: m.root(), NewName: to, DestinationMount: m.c.Storage.Volume})
	if m.settled("rename", from, false, res.Code) {
		delete(m.names, from)
	}
}

// open looks a name up and opens it if it is a file; both keep a pin.
func (m *volumeModel) open() {
	m.t.Helper()
	name := m.pick(m.r.IntN(6) == 0)
	if name == "" {
		return
	}
	res := m.do("lookup", fsapi.Command{Operation: fsapi.Lookup, Parent: m.root(), Name: name})
	if m.disk.dead() || res.Code == fsapi.NoSpace {
		return
	}
	if res.Code != fsapi.OK {
		m.fail("lookup %s: %v", name, res.Code)
	}
	m.lookups = append(m.lookups, res.Attr.Object)
	if m.names[name] {
		return
	}
	res = m.do("open", fsapi.Command{Operation: fsapi.Open, Object: res.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
	if !m.disk.dead() && res.Code == fsapi.OK {
		m.handles = append(m.handles, res.Handle)
	}
}

func (m *volumeModel) forget() {
	m.t.Helper()
	if len(m.lookups) == 0 {
		return
	}
	i := m.r.IntN(len(m.lookups))
	res := m.do("forget", fsapi.Command{Operation: fsapi.Forget, Object: m.lookups[i], Count: 1})
	if !m.disk.dead() && res.Code != fsapi.OK {
		m.fail("a forget was refused: %v", res.Code)
	}
	m.lookups = slices.Delete(m.lookups, i, i+1)
}

func (m *volumeModel) release() {
	m.t.Helper()
	if len(m.handles) == 0 {
		return
	}
	i := m.r.IntN(len(m.handles))
	res := m.do("release", fsapi.Command{Operation: fsapi.Release, Handle: m.handles[i]})
	if !m.disk.dead() && res.Code != fsapi.OK {
		m.fail("a release was refused: %v", res.Code)
	}
	m.handles = slices.Delete(m.handles, i, i+1)
}

func (m *volumeModel) truncate() {
	m.t.Helper()
	name := m.pick(false)
	if name == "" {
		return
	}
	res := m.do("look", fsapi.Command{Operation: fsapi.Lookup, Parent: m.root(), Name: name, Unreferenced: true})
	if m.disk.dead() {
		return
	}
	if res.Code != fsapi.OK {
		m.fail("lookup without a reference of %s: %v", name, res.Code)
	}
	m.do("truncate", fsapi.Command{Operation: fsapi.Truncate, Object: res.Attr.Object, Size: res.Attr.Size / 2})
}

// remove reports whether a name went.
func (m *volumeModel) remove() bool {
	m.t.Helper()
	dir := m.r.IntN(6) == 0
	name := m.pick(dir)
	if name == "" {
		dir = !dir
		name = m.pick(dir)
	}
	if name == "" {
		return false
	}
	op := fsapi.Unlink
	if dir {
		op = fsapi.Rmdir
	}
	res := m.do("remove", fsapi.Command{Operation: op, Parent: m.root(), Name: name})
	if !m.settled("remove", name, dir, res.Code) {
		return false
	}
	delete(m.names, name)
	return true
}

// stop ends the serving lifetime and starts the next one. A clean stop gives
// all references back first; a crash loses what was not synced (Trim off).
func (m *volumeModel) stop(crash bool) {
	m.t.Helper()
	for !crash && !m.disk.dead() && len(m.handles)+len(m.lookups) > 0 {
		m.release()
		if !m.disk.dead() {
			m.forget()
		}
	}
	if m.disk.dead() {
		crash = true
		m.cuts++
	} else {
		m.audit()
	}
	m.close()
	if crash && !m.trim {
		crashAll(m.fixture)
	}
	m.handles, m.lookups = nil, nil
	m.disk.repair(m.r.IntN(4) == 0)
	if err := m.restart(); err != nil {
		m.fail("start refused: %v", err)
	}
	m.disk.repair(false)
	m.starts++
	m.audit()
	m.requireNames()
}

// close closes the service. With Trim on a blocked one keeps the guard.
func (m *volumeModel) close() {
	m.t.Helper()
	trim, blocked := m.service.Trim(), m.service.State() != Serving
	m.trims += int(trim.Trims)
	if err := m.service.Close(); err != nil && !m.disk.dead() {
		m.fail("close: %v", err)
	}
	m.service = nil
	if m.trim && blocked && storage.MarkSequence(trim.Anchor) != 0 && !(&stopFixture{fixture: m.fixture}).guard() {
		m.fail("a blocked stop dropped the guard")
	}
}

// restart starts from the kept store with Trim on, else by a full replay.
func (m *volumeModel) restart() error {
	if !m.trim {
		return reopen(m.fixture)
	}
	m.counter++
	m.c.Workspace.ID = uid(m.counter)
	m.c.Reclamation = localPolicy(m.t, m.fixture)
	s, err := New(m.t.Context(), m.c)
	m.service = s
	return err
}

// requireNames compares the root directory with the model and settles the
// name that a cut left open.
func (m *volumeModel) requireNames() {
	m.t.Helper()
	res := m.try(fsapi.Command{Operation: fsapi.Readdir, Object: m.root(), Limit: 1000})
	if res.Code != fsapi.OK {
		m.fail("readdir: %v", res.Code)
	}
	got := map[string]bool{}
	for _, e := range res.Entries {
		got[e.Name] = true
	}
	if m.unsure != "" {
		delete(m.names, m.unsure)
		if got[m.unsure] {
			m.names[m.unsure] = m.isDir
		}
		m.unsure = ""
	}
	for name := range m.names {
		if !got[name] {
			m.fail("%s is lost", name)
		}
	}
	if len(got) != len(m.names) {
		m.fail("%d names after the start, want %d", len(got), len(m.names))
	}
}

// finish fills the volume for good, uses up what setattrs and lookups may
// take, and then removes files until nothing goes.
func (m *volumeModel) finish() {
	m.t.Helper()
	if m.limit == "reservations" {
		m.disk.refuse(100) // no file goes, so creates stop at the cap
	}
	// With Trim on the journal may never fill, so the tries are bounded.
	for refused, tried := 0, 0; refused < 5 && (!m.trim || tried < 400); tried++ {
		if !m.create() {
			refused++
		}
		if len(m.handles) > 20 {
			m.release()
			m.forget()
		}
	}
	for range 200 {
		m.setattr()
		m.open()
		if m.r.IntN(2) == 0 {
			m.forget()
		}
	}
	if m.r.IntN(2) == 0 {
		m.stop(m.r.IntN(2) == 0)
	}
	removed, want := 0, m.removable()
	for m.remove() {
		removed++
	}
	if removed < want && len(m.names) > 0 {
		m.fail("%d removes on the full volume, want %d", removed, want)
	}
	m.stop(false)
	for range 3 {
		m.stop(true)
	}
}

// removable is the number of removes that must still work. The random phase
// may have used some of the last share. What is left of it, less the releases
// and reclaims already owed, must carry an unlink and a reclaim per file. A
// limit in frames also pays for seals: one rotation of margin, one that may
// come, and one frame more per file. Limits in bytes promise no number.
func (m *volumeModel) removable() int {
	m.t.Helper()
	s := m.service
	owed := s.heldPins() + len(s.orphans)
	switch {
	case m.limit == "reservations":
		return len(m.names)
	case m.trim:
		return 0 // a trim moves the counters meanwhile
	case m.limit == "operations":
		tot, err := s.applied.Store.Totals(m.t.Context())
		if err != nil {
			m.fail("totals: %v", err)
		}
		return (m.c.Storage.Limits.Operations - tot.Receipts - owed) / 2
	case m.limit == "frames":
		return (m.c.Apply.MaxFrames-int(s.writer.Usage().Frames)-owed-4)/3 - 1
	}
	return 0
}

// modelIDs is the service's source of random IDs. If again is set it hands
// the IDs that a refused command drew out once more, so that one given back
// too early meets the file or the frame that still names it.
type modelIDs struct {
	r        *rand.Rand
	again    bool
	n        uint64
	reissued int
	drawn    [][16]byte // by the command that runs
	back     [][16]byte // by refused commands, not yet handed out again
}

func (q *modelIDs) Read(p []byte) (int, error) {
	var id [16]byte
	if q.again && len(p) == len(id) && len(q.back) > 0 && q.r.IntN(2) == 0 {
		// First fault of the model: reading back[i] in the statement that
		// deletes it returned the next ID, which then went out twice, and the
		// service rightly refused it (Stale). Copy first, then delete.
		i := q.r.IntN(len(q.back))
		id = q.back[i]
		q.back = slices.Delete(q.back, i, i+1)
		q.reissued++
	} else {
		// Second fault of the model: IDs counted like the fixture's own uid(n)
		// reached the ID of its first segment, and the service rightly blocked
		// ("segment identity reused"). Byte 1 keeps this range apart.
		q.n++
		id = uid(q.n)
		id[1], id[2] = 0xee, byte(q.n>>16)
	}
	q.drawn = append(q.drawn, id)
	return copy(p, id[:]), nil
}

var errModelCut = errors.New("model: power cut")

// modelDisk decides when the power goes and what the disk refuses. The
// service calls it from its own goroutines too.
type modelDisk struct {
	mu       sync.Mutex
	r        *rand.Rand
	rootCuts bool // the reservation root counts as a step that a cut can hit
	left     int  // steps until the cut; 0: none planned
	cut      bool
	percent  int  // of reservation unlinks refused
	badSync  bool // directory syncs of the reservation root fail
}

func (d *modelDisk) cutAfter(steps int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.left = steps
}

func (d *modelDisk) refuse(percent int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.percent = percent
}

func (d *modelDisk) refuses() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.percent > 0
}

// repair ends a cut and drops a planned one.
func (d *modelDisk) repair(badSync bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.left, d.cut, d.badSync = 0, false, badSync
}

func (d *modelDisk) dead() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cut
}

// hit is one step on the disk; after the cut every step fails.
func (d *modelDisk) hit() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.step()
}

func (d *modelDisk) step() error {
	if d.left > 0 {
		d.left--
		d.cut = d.cut || d.left == 0
	}
	if d.cut {
		return errModelCut
	}
	return nil
}

// hitRoot is one step in the reservation root.
func (d *modelDisk) hitRoot(unlink, sync bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if sync && d.badSync || unlink && d.r.IntN(100) < d.percent {
		return fsapi.IO
	}
	if d.rootCuts {
		return d.step()
	}
	if d.cut {
		return errModelCut
	}
	return nil
}

// modelRoot is the reservation root on that disk.
type modelRoot struct {
	storage.Filesystem
	disk *modelDisk
}

func (f *modelRoot) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	if flags&os.O_CREATE != 0 {
		if err := f.disk.hitRoot(false, false); err != nil {
			return nil, err
		}
	}
	return f.Filesystem.Open(ctx, name, flags, mode)
}

func (f *modelRoot) Unlink(ctx context.Context, name string) error {
	if err := f.disk.hitRoot(true, false); err != nil {
		return err
	}
	return f.Filesystem.Unlink(ctx, name)
}

func (f *modelRoot) SyncDir(ctx context.Context, name string) error {
	if err := f.disk.hitRoot(false, true); err != nil {
		return err
	}
	return f.Filesystem.SyncDir(ctx, name)
}
