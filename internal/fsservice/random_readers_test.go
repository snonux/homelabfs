package fsservice

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// TestRandomReaders is the random model of the review of task xc5, for task
// 3d5: readers without a durable pin, because there is no room for one or
// because they asked for none (Command.Unpinned). Files have bytes of their
// own and lose their names, by unlink and by rename, while they are read and
// written; room for pins comes and goes; the volume stops cleanly or is killed
// with everything open. After every command it proves:
//
//   - every read answers the acknowledged bytes, also of a file without a name;
//   - the live objects are exactly those with a name, those without one that a
//     reference of this generation holds, and those that a pin of a killed
//     generation holds (known limit D45-1);
//   - the pins counted equal the pins held and the active pins in the store;
//   - the reclaim owed for an orphan is not smaller than the one it needs;
//   - a reader that may go without a pin is never refused, and no release is;
//   - whoever opened for writing has a pin.
//
// After a kill no handle of the old generation answers, and a file that only
// readers without a pin had open, and that has no name, is gone.
//
// Volumes alternate between Trim off, on, and turned on at a later start, and
// between readers that ask for no pin and readers that do not. Every fourth
// has a short history, so it fills. The normal suite runs 12 volumes and
// -short none; HFS_READER_VOLUMES=N runs N. All that is random in a volume
// comes from its number; only the timing of trims differs from run to run.
func TestRandomReaders(t *testing.T) {
	volumes := 12
	if testing.Short() {
		volumes = 0
	}
	if v := os.Getenv("HFS_READER_VOLUMES"); v != "" {
		var err error
		if volumes, err = strconv.Atoi(v); err != nil {
			t.Fatalf("HFS_READER_VOLUMES=%q: %v", v, err)
		}
	}
	if volumes == 0 {
		t.Skip("no volumes")
	}
	models := make([]*readerModel, volumes)
	t.Run("volumes", func(t *testing.T) {
		for i := range volumes {
			m := newReaderModel(i)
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
	requireReaderReach(t, models)
}

// readerReach counts what the volumes are for.
type readerReach struct{ asked, unasked, nameless, late, reclaimed, leaked, refused, trims int }

func requireReaderReach(t *testing.T, models []*readerModel) {
	t.Helper()
	var n readerReach
	for _, m := range models {
		n.asked += m.n.asked
		n.unasked += m.n.unasked
		n.nameless += m.n.nameless
		n.late += m.n.late
		n.reclaimed += m.n.reclaimed
		n.leaked += m.n.leaked
		n.refused += m.n.refused
		n.trims += m.n.trims
	}
	t.Logf("%d volumes: %+v", len(models), n)
	if len(models) >= 12 && (n.asked == 0 || n.unasked == 0 || n.nameless == 0 || n.late == 0 || n.reclaimed == 0 || n.leaked == 0 || n.refused == 0 || n.trims == 0) {
		t.Fatal("the volumes together missed something they are for")
	}
}

// readerFile is one object and what must be true of it.
type readerFile struct {
	id      fsapi.ObjectID
	data    []byte
	name    string // "" once the last name is gone
	lookups int
	handles int
	leaked  bool // an active pin of a killed generation holds it
}

type readerHandle struct {
	h      fsapi.OpenHandle
	file   *readerFile
	writes bool
}

type readerModel struct {
	*fixture
	name    string
	trim    string // off, on, later
	asks    bool   // readers ask for no pin
	r       *rand.Rand
	files   []*readerFile
	handles []readerHandle
	log     []string
	next    int
	n       readerReach
}

func newReaderModel(i int) *readerModel {
	m := &readerModel{trim: []string{"off", "on", "later"}[i%3], asks: i/3%2 == 1}
	m.r = rand.New(rand.NewPCG(uint64(i), 35))
	m.name = fmt.Sprintf("%d-trim-%s-asks-%v", i, m.trim, m.asks)
	m.fixture = &fixture{backend: "sim", counter: 20000}
	if m.trim != "off" {
		m.backend = "os"
	}
	if i%4 == 3 {
		m.c.Storage.Limits.Operations = 300 + m.r.IntN(200)
	}
	return m
}

func (m *readerModel) run(t *testing.T) {
	operations := m.c.Storage.Limits.Operations
	m.t = t
	setupIn(t, m.fixture)
	m.c.Storage.Limits.Operations = operations
	m.c.Limits.Reservations = 4000
	m.c.Segment.MaximumBytes = uint64(6000 + m.r.IntN(20000))
	m.c.Reclamation = localPolicy(t, m.fixture)
	m.c.Logf = func(string, ...any) {}
	m.setTrim(m.trim == "on")
	m.start()
	for life := range 7 {
		for range 150 {
			m.step()
			m.audit()
		}
		m.stop(life%3 != 2, m.trim == "later" && life == 2)
	}
	for len(m.handles) > 0 {
		m.release()
	}
}

func (m *readerModel) setTrim(on bool) {
	m.c.Storage.Reuse, m.c.Storage.Trim = on, on
	if on {
		m.c.Storage.IntervalBytes = 1 << 10
	}
}

func (m *readerModel) fail(format string, args ...any) {
	m.t.Helper()
	m.t.Fatalf("%s\nlast commands: %v", fmt.Sprintf(format, args...), m.log[max(0, len(m.log)-20):])
}

// do sends one command. may lists the codes besides OK that are right.
func (m *readerModel) do(what string, c fsapi.Command, may ...fsapi.Errno) fsapi.Result {
	m.t.Helper()
	res := m.try(c)
	m.log = append(m.log, fmt.Sprintf("%s=%v", what, res.Code))
	if m.service.State() != Serving {
		m.fail("%s answered %v and blocked the service", what, res.Code)
	}
	if res.Code != fsapi.OK && !slices.Contains(may, res.Code) {
		m.fail("%s: %v", what, res.Code)
	}
	if res.Code == fsapi.NoSpace {
		m.n.refused++
	}
	return res
}

func (m *readerModel) step() {
	m.t.Helper()
	switch n := m.r.IntN(100); {
	case n < 10:
		m.create()
	case n < 20:
		m.write()
	case n < 28:
		m.unlink()
	case n < 32:
		m.rename()
	case n < 44:
		m.lookup()
	case n < 60:
		m.open(fsapi.ReadOnly)
	case n < 65:
		m.open(fsapi.ReadWrite)
	case n < 80:
		m.read()
	case n < 88:
		m.release()
	case n < 94:
		m.forget()
	case n < 95:
		m.do("reap", fsapi.Command{Operation: fsapi.Reap})
	default:
		// Room for pins comes and goes. The worker is idle.
		m.service.config.Storage.Limits.Pins = []int{1, 3, 4096}[m.r.IntN(3)]
	}
}

func (m *readerModel) root() fsapi.ObjectID { return m.c.Storage.Root }

// pick returns a random file for which ok holds, or nil.
func (m *readerModel) pick(ok func(*readerFile) bool) *readerFile {
	var some []*readerFile
	for _, f := range m.files {
		if ok(f) {
			some = append(some, f)
		}
	}
	if len(some) == 0 {
		return nil
	}
	return some[m.r.IntN(len(some))]
}

func named(f *readerFile) bool { return f.name != "" }

// held: a reference of this generation keeps it, or it has a name, so a client
// can still name it by its ID.
func held(f *readerFile) bool { return named(f) || f.lookups+f.handles > 0 }

func (m *readerModel) create() {
	m.t.Helper()
	files := 0
	for _, f := range m.files {
		if held(f) {
			files++
		}
	}
	if files > 25 {
		m.unlink()
		return
	}
	m.next++
	f := &readerFile{name: fmt.Sprintf("f%04d", m.next)}
	res := m.do("create "+f.name, fsapi.Command{Operation: fsapi.Create, Parent: m.root(), Name: f.name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}, fsapi.NoSpace)
	if res.Code != fsapi.OK {
		return
	}
	f.id, f.lookups, f.handles = res.Attr.Object, 1, 1
	m.files = append(m.files, f)
	m.handles = append(m.handles, readerHandle{res.Handle, f, true})
	m.writeTo(m.handles[len(m.handles)-1])
	if m.r.IntN(4) != 0 { // or its pin covers every reader that comes later
		m.releaseAt(len(m.handles) - 1)
		m.forgetOne(f)
	}
}

func (m *readerModel) write() {
	m.t.Helper()
	var some []readerHandle
	for _, h := range m.handles {
		if h.writes {
			some = append(some, h)
		}
	}
	if len(some) > 0 {
		m.writeTo(some[m.r.IntN(len(some))])
	}
}

func (m *readerModel) writeTo(h readerHandle) {
	m.t.Helper()
	data := make([]byte, 1+m.r.IntN(400))
	for i := range data {
		data[i] = byte(m.r.Uint32())
	}
	off := m.r.IntN(len(h.file.data) + 1)
	res := m.do(fmt.Sprintf("write %v", h.file.name), fsapi.Command{Operation: fsapi.Write, Handle: h.h, Offset: int64(off), Data: data}, fsapi.NoSpace)
	if res.Code == fsapi.OK {
		next := make([]byte, max(len(h.file.data), off+len(data)))
		copy(next, h.file.data)
		copy(next[off:], data)
		h.file.data = next
	}
}

func (m *readerModel) unlink() {
	m.t.Helper()
	f := m.pick(named)
	if f == nil {
		return
	}
	if m.do("unlink "+f.name, fsapi.Command{Operation: fsapi.Unlink, Parent: m.root(), Name: f.name}, fsapi.NoSpace).Code == fsapi.OK {
		m.lose(f)
	}
}

// rename replaces one file by another.
func (m *readerModel) rename() {
	m.t.Helper()
	from, to := m.pick(named), m.pick(named)
	if from == to {
		return
	}
	res := m.do(fmt.Sprintf("rename %s over %s", from.name, to.name), fsapi.Command{Operation: fsapi.RenameOp, Parent: m.root(), Name: from.name, Destination: m.root(), NewName: to.name, DestinationMount: m.c.Storage.Volume}, fsapi.NoSpace)
	if res.Code == fsapi.OK {
		name := to.name
		m.lose(to)
		from.name = name
	}
}

// lose takes f's last name.
func (m *readerModel) lose(f *readerFile) {
	f.name = ""
	m.settle(f)
}

// settle forgets f if nothing holds it any more.
func (m *readerModel) settle(f *readerFile) {
	if !held(f) && !f.leaked {
		m.files = slices.DeleteFunc(m.files, func(g *readerFile) bool { return g == f })
	}
}

// unpinned: most readers of a volume whose readers ask do so; some do not, as
// a create's lookup does not, and their pin then comes on top.
func (m *readerModel) unpinned() bool { return m.asks && m.r.IntN(5) != 0 }

func (m *readerModel) lookup() {
	m.t.Helper()
	f := m.pick(named)
	if f == nil {
		return
	}
	c := fsapi.Command{Operation: fsapi.Lookup, Parent: m.root(), Name: f.name, Unpinned: m.unpinned()}
	may := []fsapi.Errno{fsapi.NoSpace}
	if c.Unpinned {
		may = nil
	}
	pins := m.service.heldPins()
	res := m.do(fmt.Sprintf("lookup %s unpinned=%v", f.name, c.Unpinned), c, may...)
	if res.Code != fsapi.OK {
		return
	}
	if res.Attr.Object != f.id {
		m.fail("lookup of %s found another object", f.name)
	}
	m.took(f, c.Unpinned, pins)
	f.lookups++
}

// open opens a file by its ID, also one without a name that is still held.
func (m *readerModel) open(access fsapi.AccessMode) {
	m.t.Helper()
	f := m.pick(held)
	if f == nil {
		return
	}
	c := fsapi.Command{Operation: fsapi.Open, Object: f.id, Flags: fsapi.OpenFlags{Access: access}}
	may := []fsapi.Errno{fsapi.NoSpace}
	if access == fsapi.ReadOnly {
		c.Unpinned = m.unpinned()
		may = nil // a reader is never refused
	}
	pins := m.service.heldPins()
	res := m.do(fmt.Sprintf("open %q access=%v unpinned=%v", f.name, access, c.Unpinned), c, may...)
	if res.Code != fsapi.OK {
		return
	}
	m.took(f, c.Unpinned, pins)
	if access != fsapi.ReadOnly && m.service.lifetimes[f.id].unpinned {
		m.fail("a writer has no pin")
	}
	f.handles++
	m.handles = append(m.handles, readerHandle{res.Handle, f, access != fsapi.ReadOnly})
}

// took counts what a new reference reached. pins is the number held before.
func (m *readerModel) took(f *readerFile, asked bool, pins int) {
	m.t.Helper()
	now := m.service.heldPins()
	if asked && now != pins {
		m.fail("a reader that asked for no pin took one")
	}
	if asked {
		m.n.asked++
	} else if m.service.lifetimes[f.id].unpinned {
		m.n.unasked++
	}
	if f.name == "" && now > pins {
		m.n.late++
	}
}

func (m *readerModel) read() {
	m.t.Helper()
	if len(m.handles) == 0 {
		return
	}
	h := m.handles[m.r.IntN(len(m.handles))]
	res := m.do(fmt.Sprintf("read %q", h.file.name), fsapi.Command{Operation: fsapi.Read, Handle: h.h, Size: 32 << 10})
	if !bytes.Equal(res.Data, h.file.data) {
		m.fail("a read of %q answered %d bytes that are not the %d acknowledged", h.file.name, len(res.Data), len(h.file.data))
	}
	if h.file.name == "" {
		m.n.nameless++
	}
}

func (m *readerModel) release() {
	m.t.Helper()
	if len(m.handles) == 0 {
		return
	}
	m.releaseAt(m.r.IntN(len(m.handles)))
}

func (m *readerModel) releaseAt(i int) {
	m.t.Helper()
	h := m.handles[i]
	m.handles = slices.Delete(m.handles, i, i+1)
	m.do(fmt.Sprintf("release %q", h.file.name), fsapi.Command{Operation: fsapi.Release, Handle: h.h})
	h.file.handles--
	m.settle(h.file)
}

func (m *readerModel) forget() {
	m.t.Helper()
	f := m.pick(func(f *readerFile) bool { return f.lookups > 0 })
	if f != nil {
		m.forgetOne(f)
	}
}

func (m *readerModel) forgetOne(f *readerFile) {
	m.t.Helper()
	m.do(fmt.Sprintf("forget %q", f.name), fsapi.Command{Operation: fsapi.Forget, Object: f.id, Count: 1})
	f.lookups--
	m.settle(f)
}

// audit compares the volume with the model. The worker is idle.
func (m *readerModel) audit() {
	m.t.Helper()
	s := m.service
	if n := liveObjects(m.fixture); n != len(m.files)+1 { // and the root
		m.fail("%d live objects, want %d", n, len(m.files)+1)
	}
	active := 0
	for _, f := range m.files {
		if m.activePin(f, true) {
			active++
		}
	}
	pinned, unpinned := 0, 0
	for _, life := range s.lifetimes {
		if life.pin.Valid() == life.unpinned {
			m.fail("a lifetime has a pin and none: %+v", life)
		}
		if life.unpinned {
			unpinned++
		} else {
			pinned++
		}
	}
	if n := s.heldPins(); n != pinned || n != active || s.unpinned != unpinned {
		m.fail("%d pins counted, %d held, %d active in the store; %d lifetimes without one, counted %d", n, pinned, active, unpinned, s.unpinned)
	}
	m.auditOwed()
}

// auditOwed: the reclaim an orphan will need fits what is owed for it.
func (m *readerModel) auditOwed() {
	m.t.Helper()
	s := m.service
	for id, owed := range s.orphans {
		releases := slices.Clone(s.releases[id])
		if life := s.lifetimes[id]; life != nil && !life.unpinned {
			releases = append(releases, s.selection.Through)
		}
		size, err := s.encodedSize(uid(9), record.Reclaim{Object: id, ExpectedObjectRevision: 1, ExpectedLedgerRevision: 1, Retention: s.selection.Through, PinsReleased: releases})
		if err != nil {
			m.fail("reclaim size: %v", err)
		}
		if size > owed {
			m.fail("a reclaim of %d bytes is owed as %d", size, owed)
		}
	}
}

// activePin reports an active pin of f in the store, of this generation or of
// an earlier one.
func (m *readerModel) activePin(f *readerFile, ours bool) bool {
	m.t.Helper()
	pins, err := m.service.applied.Store.PinsOf(m.t.Context(), f.id)
	if err != nil {
		m.fail("pins: %v", err)
	}
	for _, p := range pins {
		if p.Active && (p.Generation == m.c.Workspace.ID) == ours {
			return true
		}
	}
	return false
}

// stop ends the serving generation and starts the next one. Clean stops give
// every reference back first; a kill leaves all as it is.
func (m *readerModel) stop(kill, trimNow bool) {
	m.t.Helper()
	for !kill && len(m.handles) > 0 {
		m.release()
	}
	for _, f := range slices.Clone(m.files) {
		for !kill && f.lookups > 0 {
			m.forgetOne(f)
		}
	}
	m.audit()
	for _, f := range m.files {
		f.leaked = f.leaked || m.activePin(f, true)
	}
	old, handles := m.c.Workspace.ID, m.handles
	m.n.trims += int(m.service.Trim().Trims)
	if err := m.service.Close(); err != nil {
		m.fail("close: %v", err)
	}
	if kill && m.backend == "sim" {
		crashAll(m.fixture)
	}
	m.restart(trimNow)
	m.handles = nil
	for _, f := range slices.Clone(m.files) {
		used := f.lookups+f.handles > 0
		f.lookups, f.handles = 0, 0
		if f.name == "" && f.leaked {
			m.n.leaked++
		} else if f.name == "" && used {
			m.n.reclaimed++
		}
		m.settle(f)
	}
	m.audit()
	m.requireStale(handles, old)
	m.requireNames()
}

func (m *readerModel) restart(trimNow bool) {
	m.t.Helper()
	if trimNow {
		m.setTrim(true)
	}
	if m.c.Storage.Trim && !trimNow {
		m.counter++
		m.c.Workspace.ID = uid(m.counter) // a trimmed journal needs its workspace
	} else {
		m.workspace()
	}
	s, err := New(m.t.Context(), m.c)
	if err != nil {
		m.fail("start refused: %v", err)
	}
	m.service = s
}

// requireStale: no handle of the last generation answers, under its own
// generation or under the new one, which has opened none yet.
func (m *readerModel) requireStale(handles []readerHandle, old fsapi.UUID) {
	m.t.Helper()
	for _, h := range handles {
		for _, generation := range []fsapi.UUID{old, m.c.Workspace.ID} {
			res := m.try(fsapi.Command{Operation: fsapi.Read, Handle: h.h, Generation: generation, Size: 1024})
			if res.Code != fsapi.Stale || len(res.Data) != 0 {
				m.fail("a handle of the last generation answered %v and %d bytes", res.Code, len(res.Data))
			}
		}
	}
}

// requireNames: after a start every name leads to its file and its bytes.
func (m *readerModel) requireNames() {
	m.t.Helper()
	for _, f := range m.files {
		if !named(f) {
			continue
		}
		h, code := openToRead(m.fixture, f.name)
		if code != fsapi.OK {
			m.fail("open of %s after the start: %v", f.name, code)
		}
		if res := m.do("read "+f.name, fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 32 << 10}); !bytes.Equal(res.Data, f.data) {
			m.fail("%s has other bytes after the start", f.name)
		}
		m.do("release "+f.name, fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
}
