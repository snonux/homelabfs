package normalnode

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// nextPair is old with B and C as its next pair, in the given epoch.
func nextPair(old record.NormalAuthority, epoch uint64) record.NormalAuthority {
	next := old
	next.ManifestVersion++
	next.Volumes = slices.Clone(old.Volumes)
	for i := range next.Volumes {
		next.Volumes[i].Epoch = epoch
	}
	next.Sequencer, next.OwnerPartner = old.OwnerPartner, record.Launch{Node: id(2), Incarnation: id(20)}
	return next
}

// besideFiles is an installed authority file in a directory of its own, seen from node 2.
type besideFiles struct {
	t    *testing.T
	name string
	raw  string
	old  record.NormalAuthority
	disk *cutDisk
}

func newBeside(t *testing.T) *besideFiles {
	t.Helper()
	name := writeAuthority(t, Config{}, id(1), 0o600)
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	old, err := record.DecodeNormalAuthority(raw)
	if err != nil {
		t.Fatal(err)
	}
	old.RegistryRevision, old.ManifestVersion = 3, 3
	old.FenceLineage = []record.Hash{{1}, {2}}
	if raw, err = record.EncodeNormalAuthority(old); err != nil {
		t.Fatal(err)
	}
	writeRaw(t, name, string(raw), 0o600)
	return &besideFiles{t: t, name: name, raw: string(raw), old: old, disk: newCutDisk(t, filepath.Dir(name))}
}

// process is a new process at that disk.
func (b *besideFiles) process() *SuccessorFiles {
	b.t.Helper()
	s, err := NewSuccessorFiles(b.name, id(2))
	if err != nil {
		b.t.Fatal(err)
	}
	s.syncFile, s.syncDir, s.rename = b.disk.syncFile, b.disk.syncDir, b.disk.rename
	return s
}

func (b *besideFiles) preds() []record.Hash { return []record.Hash{ptHash(b.t, b.old)} }

func (b *besideFiles) store(next record.NormalAuthority) {
	b.t.Helper()
	if err := b.process().Store(next, b.preds()); err != nil {
		b.t.Fatal(err)
	}
}

func (b *besideFiles) path(a record.NormalAuthority) string {
	h := ptHash(b.t, a)
	return b.name + ".successor-" + fmt.Sprintf("%x", h[:])
}

func (b *besideFiles) oldUntouched() {
	b.t.Helper()
	if raw, err := os.ReadFile(b.name); err != nil || string(raw) != b.raw {
		b.t.Fatalf("the installed authority file changed: %v", err)
	}
}

func (b *besideFiles) entries() []string {
	b.t.Helper()
	entries, err := os.ReadDir(filepath.Dir(b.name))
	if err != nil {
		b.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// cutDisk ends a process before or after any sync or rename, and then takes away what a
// power cut may take: bytes that no sync of their file, and names that no sync of the
// directory made durable.
type cutDisk struct {
	t       *testing.T
	dir     string
	names   map[string]uint64 // durable names, by inode
	bytes   map[uint64]string // synced bytes
	at, n   int               // the process ends at step at; 0: never
	fail    error             // syncs of the directory fail with it
	noBytes error             // and those of files
	back    bool              // names that were removed and not synced come back
}

type processEnd struct{}

func newCutDisk(t *testing.T, dir string) *cutDisk {
	d := &cutDisk{t: t, dir: dir, names: map[string]uint64{}, bytes: map[uint64]string{}}
	d.settle()
	return d
}

func inode(t *testing.T, name string) uint64 {
	t.Helper()
	fi, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	return uint64(fi.Sys().(*syscall.Stat_t).Ino)
}

// live is what the running system sees.
func (d *cutDisk) live() map[string]uint64 {
	d.t.Helper()
	entries, err := os.ReadDir(d.dir)
	if err != nil {
		d.t.Fatal(err)
	}
	out := map[string]uint64{}
	for _, e := range entries {
		out[e.Name()] = inode(d.t, filepath.Join(d.dir, e.Name()))
	}
	return out
}

// settle makes everything durable that is there.
func (d *cutDisk) settle() {
	d.t.Helper()
	d.names = d.live()
	for name, ino := range d.names {
		raw, err := os.ReadFile(filepath.Join(d.dir, name))
		if err != nil {
			d.t.Fatal(err)
		}
		d.bytes[ino] = string(raw)
	}
}

func (d *cutDisk) step() {
	if d.n++; d.n == d.at {
		panic(processEnd{})
	}
}

func (d *cutDisk) syncFile(f *os.File) error {
	d.step()
	if d.noBytes != nil {
		return d.noBytes
	}
	raw, err := os.ReadFile(f.Name())
	if err != nil {
		d.t.Fatal(err)
	}
	d.bytes[inode(d.t, f.Name())] = string(raw)
	d.step()
	return nil
}

func (d *cutDisk) syncDir(dir string) error {
	d.step()
	if d.fail != nil {
		return d.fail
	}
	if dir != d.dir {
		d.t.Errorf("sync of %s, not of %s", dir, d.dir)
	}
	d.names = d.live()
	d.step()
	return nil
}

func (d *cutDisk) rename(from, to string) error {
	d.step()
	err := os.Rename(from, to)
	d.step()
	return err
}

// powerCut leaves the durable names, or by chance all names that were there, and under each
// only bytes that were synced.
func (d *cutDisk) powerCut(allNames bool) {
	d.t.Helper()
	names := d.names
	if allNames {
		names = d.live()
	}
	if d.back {
		maps.Copy(names, d.names)
	}
	for name := range d.live() {
		if err := os.Remove(filepath.Join(d.dir, name)); err != nil {
			d.t.Fatal(err)
		}
	}
	after := map[string]uint64{}
	bytes := map[uint64]string{}
	for name, ino := range names {
		full := filepath.Join(d.dir, name)
		if err := os.WriteFile(full, []byte(d.bytes[ino]), 0o600); err != nil {
			d.t.Fatal(err)
		}
		after[name] = inode(d.t, full)
		bytes[after[name]] = d.bytes[ino]
	}
	d.names, d.bytes = after, bytes
}

// until runs f and ends its process at step at. It reports whether f came to its end.
func (d *cutDisk) until(at int, f func() error) (done bool, err error) {
	d.at, d.n = at, 0
	defer func() {
		d.at = 0
		if p := recover(); p != nil {
			if _, ok := p.(processEnd); !ok {
				panic(p)
			}
			done, err = false, nil
		}
	}()
	return true, f()
}

// The successor lies beside the installed file, private, under its hash, and nothing else
// is left. The installed file is the same file with the same bytes and times. I3 again
// changes nothing.
func TestStoreSuccessorBesideTheOldOne(t *testing.T) {
	b := newBeside(t)
	next := nextPair(b.old, 2)
	before, err := os.Lstat(b.name)
	if err != nil {
		t.Fatal(err)
	}
	mask := syscall.Umask(0o277)
	err = b.process().Store(next, b.preds())
	syscall.Umask(mask)
	if err != nil {
		t.Fatal(err)
	}
	if !sameAuthority(t, b.path(next), next) {
		t.Fatal("another authority was stored")
	}
	stored := inode(t, b.path(next))
	b.store(next)
	if inode(t, b.path(next)) != stored {
		t.Fatal("the same authority again was written again")
	}
	after, err := os.Lstat(b.name)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) || before.Mode() != after.Mode() {
		t.Fatalf("the installed file was touched: %v", err)
	}
	b.oldUntouched()
	if got := b.entries(); len(got) != 2 {
		t.Fatalf("left behind: %v", got)
	}
}

// The process ends before and after each sync and the rename of I3; then the power goes, or
// not. The next start finds the old authority as it was, and the successor whole or not at
// all. What a start chose or a repeated I3 answered survives the next power cut.
func TestStoreSuccessorEndsAnywhere(t *testing.T) {
	for _, cut := range []string{"process only", "names lost", "names kept"} {
		t.Run(cut, func(t *testing.T) {
			shown, absent := 0, 0
			for at := 1; ; at++ {
				b := newBeside(t)
				next := nextPair(b.old, 2)
				done, err := b.disk.until(at, func() error { return b.process().Store(next, b.preds()) })
				if err != nil {
					t.Fatalf("end at %d: %v", at, err)
				}
				if cut != "process only" {
					b.disk.powerCut(cut == "names kept")
				}
				if b.afterEnd(at, next, done) {
					shown++
				} else {
					absent++
				}
				if done {
					if at < 11 { // two around each: old's directory, bytes, rename, bytes, directory
						t.Fatalf("only %d steps", at-1)
					}
					break
				}
			}
			if shown < 2 || absent < 2 {
				t.Fatalf("the end was not on both sides of the store: %d with, %d without", shown, absent)
			}
		})
	}
}

// afterEnd is the next process, after a Store of next that ended at step at. It reports
// whether that process found next.
func (b *besideFiles) afterEnd(at int, next record.NormalAuthority, answered bool) bool {
	t := b.t
	t.Helper()
	b.oldUntouched()
	if n := len(b.entries()); n > 2 {
		t.Fatalf("end at %d left %v", at, b.entries())
	}
	// Etcd still names the old one: I4 was not reached.
	if c, err := b.process().Choose(t.Context(), activationOf(t, b.old)); err != nil || c.Successor || c.Hash != ptHash(t, b.old) {
		t.Fatalf("end at %d, not activated: %+v %v", at, c, err)
	}
	// Etcd names the successor: this one or none, and never the old one.
	c, err := b.process().Choose(t.Context(), activationOf(t, next, b.old))
	found := err == nil
	switch {
	case found && (!c.Successor || c.Hash != ptHash(t, next)):
		t.Fatalf("end at %d: chose %+v", at, c)
	case !found && (answered || !errors.Is(err, ErrSuccessorAbsent)):
		t.Fatalf("end at %d, answered %v: %v", at, answered, err)
	}
	if found {
		b.disk.powerCut(false)
		b.chosen(at, next)
	}
	b.store(next)
	b.disk.powerCut(false)
	b.chosen(at, next)
	b.oldUntouched()
	if n := len(b.entries()); n != 2 {
		t.Fatalf("end at %d: left behind after the repeat: %v", at, b.entries())
	}
	return found
}

func (b *besideFiles) chosen(at int, next record.NormalAuthority) {
	b.t.Helper()
	c, err := b.process().Choose(b.t.Context(), activationOf(b.t, next, b.old))
	if err != nil || !c.Successor || c.Hash != ptHash(b.t, next) {
		b.t.Fatalf("end at %d: what was there is gone after the power cut: %v", at, err)
	}
}

// With the system's own syncs and rename, and several at once.
func TestStoreSuccessorOnARealDisk(t *testing.T) {
	b := newBeside(t)
	s, err := NewSuccessorFiles(b.name, id(2))
	if err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	for i := range uint64(8) {
		all.Go(func() {
			if err := s.Store(nextPair(b.old, 2+i/2), b.preds()); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if len(b.entries()) != 5 {
		t.Fatalf("%v", b.entries())
	}
	if c, err := s.Choose(t.Context(), activationOf(t, nextPair(b.old, 4), b.old)); err != nil || c.Authority.Volumes[0].Epoch != 4 {
		t.Fatalf("%+v %v", c, err)
	}
	b.oldUntouched()
}

// The shortest case: the writer ended between the rename and the sync of the directory, the
// next process answers the same I3, then the power goes.
func TestStoreSuccessorAgainIsDurable(t *testing.T) {
	b := newBeside(t)
	next := nextPair(b.old, 2)
	if done, _ := b.disk.until(6, func() error { return b.process().Store(next, b.preds()) }); done {
		t.Fatal("the writer did not end")
	}
	if _, durable := b.disk.names[filepath.Base(b.path(next))]; durable || len(b.entries()) != 2 {
		t.Fatalf("not between the rename and the sync: %v", b.entries())
	}
	b.store(next)
	b.disk.powerCut(false)
	b.chosen(6, next)
}

// Attempts that ended between I3 and I4 leave a successor each. The next one stores its own
// beside them, and etcd's word decides between them.
func TestStoreSuccessorOfAnotherAttempt(t *testing.T) {
	b := newBeside(t)
	var all []record.NormalAuthority
	for epoch := uint64(2); epoch < 5; epoch++ {
		next := nextPair(b.old, epoch)
		all = append(all, next)
		b.store(next)
	}
	b.oldUntouched()
	for i, a := range all {
		c, err := b.process().Choose(t.Context(), activationOf(t, a, b.old))
		if err != nil || c.Hash != ptHash(t, a) || !c.Successor || c.Authority.Volumes[0].Epoch != uint64(i+2) {
			t.Fatalf("attempt %d: %+v %v", i, c, err)
		}
	}
	if c, err := b.process().Choose(t.Context(), activationOf(t, b.old)); err != nil || c.Successor {
		t.Fatalf("none was activated: %+v %v", c, err)
	}
}

// At the bound one more is refused by name and nothing is removed; what is there already is
// still answered.
func TestStoreSuccessorBound(t *testing.T) {
	b := newBeside(t)
	for i := range uint64(maxSuccessorFiles) {
		if err := b.process().Room(); err != nil {
			t.Fatalf("with %d files: %v", i, err)
		}
		b.store(nextPair(b.old, 2+i))
	}
	before := b.entries()
	if err := b.process().Room(); !errors.Is(err, ErrSuccessorRoom) {
		t.Fatalf("room beside %d files: %v", maxSuccessorFiles, err)
	}
	if err := b.process().Store(nextPair(b.old, 99), b.preds()); !errors.Is(err, ErrSuccessorRoom) {
		t.Fatalf("one more: %v", err)
	}
	b.store(nextPair(b.old, 2))
	if after := b.entries(); !slices.Equal(before, after) || len(after) != 1+maxSuccessorFiles {
		t.Fatalf("%v became %v", before, after)
	}
}

// What a write left that did not end is gone after the next Store, whatever its bytes. Names
// that are not of this code or of another authority file stay.
func TestStoreSuccessorSweeps(t *testing.T) {
	b := newBeside(t)
	mine := []string{b.name + ".successor-tmp-0123456789abcdef", b.name + ".successor-tmp-00000000000000aa"}
	others := []string{b.name + ".successor-tmp-xyz", b.name + ".successor-tmp-0123456789abcde", b.name + "2.successor-tmp-0123456789abcdef",
		filepath.Join(filepath.Dir(b.name), ".authority-install-0123456789abcdef")}
	for i, name := range append(slices.Clone(mine), others...) {
		if err := os.WriteFile(name, []byte(b.raw[:i]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := b.name + ".successor-tmp-00000000000000bb"
	if err := os.Symlink(b.name, link); err != nil {
		t.Fatal(err)
	}
	b.store(nextPair(b.old, 2))
	for _, name := range mine {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s stays: %v", name, err)
		}
	}
	for _, name := range append(others, link) {
		if _, err := os.Lstat(name); err != nil {
			t.Fatal(err)
		}
	}
	b.oldUntouched()
}

// One attempt after another is cut, and each time all names stay that ever were on the disk:
// there is never more than one unfinished write.
func TestStoreSuccessorLeavesOneUnfinished(t *testing.T) {
	for at := 2; at < 9; at++ {
		b := newBeside(t)
		b.disk.back = true
		left := 0
		for i := range uint64(6) {
			if done, err := b.disk.until(at, func() error { return b.process().Store(nextPair(b.old, 2+i), b.preds()) }); done || err != nil {
				t.Fatalf("end at %d: %v %v", at, done, err)
			}
			b.disk.powerCut(true)
			n := 0
			for _, name := range b.entries() {
				if strings.Contains(name, ".successor-tmp-") {
					n++
				}
			}
			if n > 1 {
				t.Fatalf("end at %d: %v", at, b.entries())
			}
			left += n
		}
		if at == 3 && left == 0 {
			t.Fatal("no write was cut")
		}
	}
}

// A sync that fails is no answer, and no later call of this process gives one either: the
// system may say yes to the next sync of what it has already lost.
func TestStoreSuccessorSyncFails(t *testing.T) {
	errDisk := errors.New("the disk failed")
	for what, fail := range map[string]func(*cutDisk, error){
		"directory": func(d *cutDisk, err error) { d.fail = err },
		"bytes":     func(d *cutDisk, err error) { d.noBytes = err },
	} {
		b := newBeside(t)
		next := nextPair(b.old, 2)
		if what == "bytes" {
			// A new file whose bytes cannot be synced never gets its name.
			fail(b.disk, errDisk)
			if err := b.process().Store(next, b.preds()); !errors.Is(err, errDisk) || len(b.entries()) != 1 {
				t.Fatalf("bytes of a new file: %v %v", err, b.entries())
			}
			fail(b.disk, nil)
			b.store(next)
		}
		s := b.process()
		fail(b.disk, errDisk)
		if err := s.Store(next, b.preds()); !errors.Is(err, ErrSuccessorUnsynced) || !errors.Is(err, errDisk) {
			t.Fatalf("%s: %v", what, err)
		}
		fail(b.disk, nil)
		if err := s.Store(next, b.preds()); !errors.Is(err, ErrSuccessorUnsynced) {
			t.Fatalf("%s: answered after a failed sync: %v", what, err)
		}
		if _, err := s.Choose(t.Context(), activationOf(t, b.old)); !errors.Is(err, ErrSuccessorUnsynced) {
			t.Fatalf("%s: chose after a failed sync: %v", what, err)
		}
		b.store(next) // the next start
	}
}

// What a start could not choose is refused at I3, and nothing is written.
func TestStoreSuccessorRefusals(t *testing.T) {
	for what, edit := range notSuccessors {
		b := newBeside(t)
		next, preds := nextPair(b.old, 2), b.preds()
		edit(&next, &preds)
		if err := b.process().Store(next, preds); !errors.Is(err, ErrNotSuccessor) {
			t.Errorf("%s: %v", what, err)
		}
		if got := b.entries(); len(got) != 1 {
			t.Errorf("%s: wrote %v", what, got)
		}
	}
	b := newBeside(t)
	bad := nextPair(b.old, 2)
	bad.Volumes = nil
	if err := b.process().Store(bad, b.preds()); err == nil || len(b.entries()) != 1 {
		t.Fatalf("an invalid authority: %v", err)
	}
	huge := nextPair(b.old, 2)
	huge.Admitted = slices.Clone(huge.Admitted)
	for i := range 4000 { // each volume names them all
		huge.Admitted = append(huge.Admitted, record.UUID{0: 1, 1: byte(i >> 8), 2: byte(i)})
	}
	huge.Volumes = nil
	for i := range byte(20) {
		v := b.old.Volumes[0]
		v.Volume, v.Epoch, v.Replicas = id(100+i), 2, huge.Admitted
		huge.Volumes = append(huge.Volumes, v)
	}
	if err := b.process().Store(huge, b.preds()); !errors.Is(err, ErrNotSuccessor) || !strings.Contains(err.Error(), "bytes") || len(b.entries()) != 1 {
		t.Fatalf("an authority that no start would load: %v", err)
	}
	if err := os.Remove(b.name); err != nil {
		t.Fatal(err)
	}
	if err := b.process().Store(nextPair(b.old, 2), b.preds()); !errors.Is(err, os.ErrNotExist) || len(b.entries()) != 0 {
		t.Fatalf("without an installed authority: %v", err)
	}
}

// notSuccessors makes of a good successor what does not follow the installed authority.
var notSuccessors = map[string]func(next *record.NormalAuthority, preds *[]record.Hash){
	"another cluster":             func(n *record.NormalAuthority, _ *[]record.Hash) { n.Cluster = id(90) },
	"another registry":            func(n *record.NormalAuthority, _ *[]record.Hash) { n.Registry = id(90) },
	"another closure":             func(n *record.NormalAuthority, _ *[]record.Hash) { n.Closure = id(90) },
	"another recovery generation": func(n *record.NormalAuthority, _ *[]record.Hash) { n.RecoveryGeneration = id(90) },
	"an older registry":           func(n *record.NormalAuthority, _ *[]record.Hash) { n.RegistryRevision = 2 },
	"an older manifest":           func(n *record.NormalAuthority, _ *[]record.Hash) { n.ManifestVersion = 2 },
	"a fence lost":                func(n *record.NormalAuthority, _ *[]record.Hash) { n.FenceLineage = []record.Hash{{2}, {3}} },
	"another volume":              func(n *record.NormalAuthority, _ *[]record.Hash) { n.Volumes[0].Volume = id(90) },
	"another volume generation":   func(n *record.NormalAuthority, _ *[]record.Hash) { n.Volumes[0].Generation = id(90) },
	"one volume more": func(n *record.NormalAuthority, _ *[]record.Hash) {
		v := n.Volumes[0]
		v.Volume = id(90)
		n.Volumes = append(n.Volumes, v)
	},
	"the epoch of before": func(n *record.NormalAuthority, _ *[]record.Hash) { n.Volumes[0].Epoch = 1 },
	"this node is not admitted": func(n *record.NormalAuthority, _ *[]record.Hash) {
		n.Admitted = []record.UUID{id(3), id(4), id(5)}
		n.Volumes[0].Replicas = n.Admitted
		n.OwnerPartner.Node = id(5)
	},
	"no predecessor":      func(_ *record.NormalAuthority, p *[]record.Hash) { *p = nil },
	"unknown predecessor": func(_ *record.NormalAuthority, p *[]record.Hash) { *p = []record.Hash{{7}} },
}

// The second takeover: the installed file is still the first authority, the predecessor is a
// stored successor. The new one must follow that too.
func TestStoreSuccessorOfASuccessor(t *testing.T) {
	b := newBeside(t)
	second := nextPair(b.old, 5)
	b.store(second)
	preds := []record.Hash{ptHash(t, second)}
	if err := b.process().Store(nextPair(b.old, 4), preds); !errors.Is(err, ErrNotSuccessor) {
		t.Fatalf("an epoch above the first and not above the second: %v", err)
	}
	third := nextPair(b.old, 6)
	if err := b.process().Store(third, preds); err != nil {
		t.Fatal(err)
	}
	if c, err := b.process().Choose(t.Context(), activationOf(t, third, second)); err != nil || c.Hash != ptHash(t, third) {
		t.Fatalf("%+v %v", c, err)
	}
	if err := os.WriteFile(b.path(second), []byte("torn"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.process().Choose(t.Context(), activationOf(t, third, second)); !errors.Is(err, ErrSuccessorFile) {
		t.Fatalf("its predecessor is damaged: %v", err)
	}
}

func TestNewSuccessorFilesRefuses(t *testing.T) {
	for _, name := range []string{"", "authority", "/", "/a/../b", "/a/"} {
		if _, err := NewSuccessorFiles(name, id(2)); err == nil {
			t.Errorf("%q", name)
		}
	}
	if _, err := NewSuccessorFiles("/a/b", record.UUID{}); err == nil {
		t.Error("no node")
	}
}

// damages puts something at the name of next that is not next.
var damages = map[string]func(t *testing.T, b *besideFiles, name, raw string){
	"empty":        func(t *testing.T, _ *besideFiles, name, _ string) { writeRaw(t, name, "", 0o600) },
	"torn":         func(t *testing.T, _ *besideFiles, name, raw string) { writeRaw(t, name, raw[:len(raw)/2], 0o600) },
	"one more":     func(t *testing.T, _ *besideFiles, name, raw string) { writeRaw(t, name, raw+"\x00", 0o600) },
	"foreign mode": func(t *testing.T, _ *besideFiles, name, raw string) { writeRaw(t, name, raw, 0o640) },
	"too large": func(t *testing.T, _ *besideFiles, name, raw string) {
		writeRaw(t, name, raw+strings.Repeat("\x00", maxAuthorityBytes), 0o600)
	},
	"misnamed, the old one": func(t *testing.T, b *besideFiles, name, _ string) { writeRaw(t, name, b.raw, 0o600) },
	"misnamed, another": func(t *testing.T, b *besideFiles, name, _ string) {
		raw, err := record.EncodeNormalAuthority(nextPair(b.old, 9))
		if err != nil {
			t.Fatal(err)
		}
		writeRaw(t, name, string(raw), 0o600)
	},
	"symbolic link": func(t *testing.T, b *besideFiles, name, raw string) {
		target := filepath.Join(t.TempDir(), "target")
		writeRaw(t, target, raw, 0o600)
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	},
	"two links": func(t *testing.T, b *besideFiles, name, raw string) {
		target := filepath.Join(t.TempDir(), "target")
		writeRaw(t, target, raw, 0o600)
		if err := os.Link(target, name); err != nil {
			t.Fatal(err)
		}
	},
	"pipe": func(t *testing.T, _ *besideFiles, name, _ string) {
		if err := syscall.Mkfifo(name, 0o600); err != nil {
			t.Fatal(err)
		}
	},
	"directory": func(t *testing.T, _ *besideFiles, name, _ string) {
		if err := os.Mkdir(name, 0o700); err != nil {
			t.Fatal(err)
		}
	},
}

func writeRaw(t *testing.T, name, raw string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(name, []byte(raw), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
}

// Such a file is refused, by I3 and by a start that etcd sends to it, and stays as it is. It
// holds neither another successor nor the installed authority, if etcd names those.
func TestDamagedSuccessor(t *testing.T) {
	for what, damage := range damages {
		t.Run(what, func(t *testing.T) {
			b := newBeside(t)
			next, healthy := nextPair(b.old, 2), nextPair(b.old, 3)
			raw, err := record.EncodeNormalAuthority(next)
			if err != nil {
				t.Fatal(err)
			}
			damage(t, b, b.path(next), string(raw))
			before, err := os.Lstat(b.path(next))
			if err != nil {
				t.Fatal(err)
			}
			s := b.process()
			if err := s.Store(next, b.preds()); !errors.Is(err, ErrSuccessorFile) {
				t.Fatalf("I3: %v", err)
			}
			if _, err := s.Choose(t.Context(), activationOf(t, next, b.old)); !errors.Is(err, ErrSuccessorFile) || !strings.Contains(err.Error(), b.path(next)) {
				t.Fatalf("a start: %v", err)
			}
			if err := s.Store(healthy, b.preds()); err != nil {
				t.Fatalf("another attempt: %v", err)
			}
			if c, err := s.Choose(t.Context(), activationOf(t, healthy, b.old)); err != nil || c.Hash != ptHash(t, healthy) {
				t.Fatalf("a healthy one: %v", err)
			}
			if c, err := s.Choose(t.Context(), activationOf(t, b.old)); err != nil || c.Successor {
				t.Fatalf("the installed one: %v", err)
			}
			after, err := os.Lstat(b.path(next))
			if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() || before.Size() != after.Size() {
				t.Fatalf("the damaged file was not kept: %v", err)
			}
			b.oldUntouched()
		})
	}
}
