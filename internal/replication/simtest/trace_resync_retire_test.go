package simtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Retiring superseded resync stages and the spool files of crashed resync
// installs (task ib5; docs/spec/Checkpoints-W3-cleanup.md).

// stepDisk calls step before every unlink, directory removal and directory
// sync; an error fails that operation before it does anything.
type stepDisk struct {
	*vfs.Simulator
	step func(op string) error
}

func (d stepDisk) Unlink(ctx context.Context, name string) error {
	if err := d.step("unlink " + name); err != nil {
		return err
	}
	return d.Simulator.Unlink(ctx, name)
}

func (d stepDisk) Rmdir(ctx context.Context, name string) error {
	if err := d.step("rmdir " + name); err != nil {
		return err
	}
	return d.Simulator.Rmdir(ctx, name)
}

func (d stepDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.step("syncdir " + name); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, name)
}

// noRmdir is a backend without directory removal.
type noRmdir struct{ segment.Backend }

func (f *resyncFixture) entries(dir string) []vfs.Entry {
	f.t.Helper()
	d, err := f.disk.OpenDir(f.ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	var out []vfs.Entry
	for {
		es, err := d.ReadDir(f.ctx, 64)
		out = append(out, es...)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			f.t.Fatal(err)
		}
	}
}

// tree returns every file below dir with its bytes; a directory is "dir".
func (f *resyncFixture) tree(dir string) map[string]string {
	f.t.Helper()
	out := map[string]string{}
	for _, e := range f.entries(dir) {
		name := dir + "/" + e.Name
		if e.Info.Mode.IsDir() {
			out[name] = "dir"
			maps.Copy(out, f.tree(name))
			continue
		}
		out[name] = string(f.readFile(name))
	}
	return out
}

func (f *resyncFixture) readFile(name string) []byte {
	f.t.Helper()
	file, err := f.disk.Open(f.ctx, name, os.O_RDONLY, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.(vfs.Statter).Stat(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	data := make([]byte, info.Size)
	if n, err := file.ReadAt(f.ctx, data, 0); n != len(data) {
		f.t.Fatal(n, err)
	}
	return data
}

// put writes one durable file; its directory must exist.
func (f *resyncFixture) put(name string, data []byte) {
	f.t.Helper()
	file, err := f.disk.Open(f.ctx, name, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := file.Truncate(f.ctx, 0); err != nil {
		f.t.Fatal(err)
	}
	if _, err := file.WriteAt(f.ctx, data, 0); err != nil {
		f.t.Fatal(err)
	}
	if err := errors.Join(file.Sync(f.ctx), file.Close(), f.disk.SyncDir(f.ctx, path.Dir(name))); err != nil {
		f.t.Fatal(err)
	}
}

func (f *resyncFixture) gated() string { return path.Dir(f.stageDir(&pinned{})) }

func (f *resyncFixture) rootDir(p *pinned) string {
	return fmt.Sprintf("%s/root-%x", f.gated(), p.d)
}

// belongs are p's stage and install root.
func (f *resyncFixture) belongs(p *pinned) map[string]string {
	out := f.tree(f.stageDir(p))
	maps.Copy(out, f.tree(f.rootDir(p)))
	return out
}

// temps lists every tmp-* file of the gated tree and the spool.
func (f *resyncFixture) temps() (out []string) {
	all := f.tree(f.gated())
	maps.Copy(all, f.tree(segment.OriginSpool))
	for name := range all {
		if strings.HasPrefix(path.Base(name), "tmp-") {
			out = append(out, name)
		}
	}
	return out
}

func (f *resyncFixture) retire() receiver.RetiredResync {
	f.t.Helper()
	got, err := f.r.RetireResync(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

// stopAt drives p until point, then crashes r.
func (f *resyncFixture) stopAt(p *pinned, point string) {
	f.t.Helper()
	f.stop(p, point)
	f.crash()
}

// stop is stopAt without the crash.
func (f *resyncFixture) stop(p *pinned, point string) {
	f.t.Helper()
	_, good := f.holders(p, -1)
	rs := f.resync(p, good)
	rs.Failpoint = func(at string) error {
		if at == point || strings.HasSuffix(point, "*") && strings.HasPrefix(at, strings.TrimSuffix(point, "*")) {
			return errCrash
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(f.ctx, rs); !errors.Is(err, errCrash) {
		f.t.Fatalf("did not stop at %s: %v", point, err)
	}
}

func (f *resyncFixture) finish(p *pinned) {
	f.t.Helper()
	_, good := f.holders(p, -1)
	if ph, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil || ph != receiver.PhaseReplaying {
		f.t.Fatalf("install: %s %v", ph, err)
	}
}

// supersede pins D3 with the next serial after p2 and leaves a suffix above it.
func (f *resyncFixture) supersede(p2 *pinned) *pinned {
	f.t.Helper()
	for i, n := range []Node{NodeC, NodeE} {
		f.write(n, fmt.Sprintf("d%d", i))
	}
	p3 := f.capture("D3")
	p3.policy, p3.ref = f.policyFrame(p3, f.w.machines[NodeB].id, 2, record.PolicyReasonOperator, &p2.ref, f.w.Launch(NodeA))
	f.write(NodeD, "e0")
	f.refresh()
	return p3
}

// superseded installs D2 with process crashes that leave tmp-* files in its stage,
// its install root, the gated directory and the spool, and then D3.
func superseded(t *testing.T, seed uint64, mode vfs.LossMode) (*resyncFixture, *pinned, *pinned) {
	t.Helper()
	f := newResyncFixture(t, seed, mode)
	p2 := f.behind()
	for _, point := range []string{"tmp:INTENT", "tmp:manifest", "tmp:" + fmt.Sprintf("%020d.chunk", 0), "tmp:root/baseline", "copy:*", "tmp:ROOT"} {
		f.stop(p2, point) // r's process ends; the disk loses nothing
		f.open()
	}
	f.finish(p2)
	f.crash()
	p3 := f.supersede(p2)
	f.finish(p3)
	f.crash()
	return f, p2, p3
}

func (f *resyncFixture) checkRetired(p2, p3 *pinned, keep map[string]string) {
	f.t.Helper()
	if got := f.belongs(p2); len(got) != 0 {
		f.t.Fatalf("left of the superseded stage: %v", slices.Collect(maps.Keys(got)))
	}
	for _, e := range f.entries(f.gated()) {
		if name := f.gated() + "/" + e.Name; e.Name != "ROOT" && name != f.stageDir(p3) && name != f.rootDir(p3) {
			f.t.Fatalf("%s left", name)
		}
	}
	if !maps.Equal(f.belongs(p3), keep) {
		f.t.Fatal("the installed stage changed")
	}
	if got := f.temps(); len(got) != 0 {
		f.t.Fatalf("tmp files left: %v", got)
	}
	if d, ok, err := f.r.InstalledCheckpoint(f.ctx); err != nil || !ok || d != p3.d {
		f.t.Fatalf("installed %x %v %v", d, ok, err)
	}
}

func TestRetireResyncSupersededStage(t *testing.T) {
	t.Parallel()
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		f, p2, p3 := superseded(t, 21, mode)
		if len(f.temps()) < 3 {
			t.Fatalf("mode %d: the crashes left only %v", mode, f.temps())
		}
		// The files of a trim and of nobody known are not a resync's.
		trims := []string{segment.OriginSpool + "/tmp-00000000-0000-4000-8000-000000000001-anchor", segment.OriginSpool + "/note"}
		for _, name := range trims {
			f.put(name, []byte("x"))
		}
		keep := f.belongs(p3)
		if got := f.retire(); got.Stages != 1 || got.Spooled == 0 || got.Temps == 0 || len(got.Kept) != 0 {
			t.Fatalf("mode %d: %+v", mode, got)
		}
		for _, name := range trims {
			f.readFile(name)
			if err := errors.Join(f.disk.Unlink(f.ctx, name), f.disk.SyncDir(f.ctx, segment.OriginSpool)); err != nil {
				t.Fatal(err)
			}
		}
		f.checkRetired(p2, p3, keep)
		f.crash() // what was removed stays removed
		f.checkRetired(p2, p3, keep)
		if got := f.retire(); got.Stages != 0 || got.Spooled != 0 || got.Temps != 0 || len(got.Kept) != 0 {
			t.Fatalf("mode %d: second call %+v", mode, got)
		}
		f.replay(p3)
		f.final("e0")
	}
}

// Nothing is retired before a newer stage is installed, whatever it reached.
func TestRetireResyncWaitsForInstall(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 22, vfs.Lose)
	p2 := f.behind()
	check := func(why string, p *pinned) {
		t.Helper()
		before := f.belongs(p)
		if got := f.retire(); got.Stages != 0 || len(got.Kept) != 0 {
			t.Fatalf("%s: %+v", why, got)
		}
		if len(before) == 0 || !maps.Equal(before, f.belongs(p)) {
			t.Fatalf("%s: stage changed", why)
		}
	}
	if got := f.retire(); got.Stages != 0 || got.Spooled != 0 || got.Temps != 0 {
		t.Fatalf("empty tree: %+v", got)
	}
	f.stopAt(p2, "staged")
	check("no pointer", p2)
	f.finish(p2)
	check("installed", p2)
	p3 := f.supersede(p2)
	for _, point := range []string{"tmp:manifest", "table:baseline", "staged", "root/baseline", "copy:*", "tmp:ROOT"} {
		f.stopAt(p3, point)
		check("old stage, D3 at "+point, p2)
		check("newer stage at "+point, p3)
	}
	f.finish(p3)
	if got := f.retire(); got.Stages != 1 {
		t.Fatalf("after the install: %+v", got)
	}
	f.replay(p3)
}

// A stage under the installed one's own serial is not older, so it stays.
func TestRetireResyncKeepsEqualSerial(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 23, vfs.Lose)
	p2 := f.behind()
	f.stopAt(p2, "staged")
	p3 := f.supersede(p2)
	p3.policy, p3.ref = f.policyFrame(p3, f.w.machines[NodeB].id, 1, record.PolicyReasonOperator, nil, f.w.Launch(NodeA))
	f.finish(p3)
	before := f.belongs(p2)
	if got := f.retire(); got.Stages != 0 || !maps.Equal(before, f.belongs(p2)) {
		t.Fatalf("%+v", got)
	}
}

// A superseded stage that is damaged or holds something unknown is kept
// whole and reported.
func TestRetireResyncKeepsWhatItCannotJudge(t *testing.T) {
	t.Parallel()
	chunk := func(i int) string { return fmt.Sprintf("baseline/%020d.chunk", i) }
	rot := func(name string) func(*resyncFixture, *pinned) {
		return func(f *resyncFixture, p *pinned) {
			data := f.readFile(f.stageDir(p) + "/" + name)
			data[len(data)/2] ^= 1
			f.put(f.stageDir(p)+"/"+name, data)
		}
	}
	add := func(name string) func(*resyncFixture, *pinned) {
		return func(f *resyncFixture, p *pinned) { f.put(f.stageDir(p)+"/"+name, []byte("x")) }
	}
	drop := func(names ...string) func(*resyncFixture, *pinned) {
		return func(f *resyncFixture, p *pinned) {
			for _, name := range names {
				if err := f.disk.Unlink(f.ctx, f.stageDir(p)+"/"+name); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.disk.SyncDir(f.ctx, f.stageDir(p)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, damage := range map[string]func(*resyncFixture, *pinned){
		"intent": rot("INTENT"), "manifest": rot("manifest"), "table": rot("baseline.chunks"), "staged": rot("STAGED"),
		"first chunk": rot(chunk(0)), "last chunk": rot(chunk(1)),
		"last chunk, first missing": func(f *resyncFixture, p *pinned) { drop(chunk(0))(f, p); rot(chunk(1))(f, p) },
		"unknown file":              add("note"), "unknown in artifact": add("baseline/note"), "chunk beyond the end": add(chunk(2)),
		"no intent": drop("INTENT"), "no manifest": drop("manifest"), "no table": drop("baseline.chunks"),
		"root artifact": func(f *resyncFixture, p *pinned) {
			data := f.readFile(f.rootDir(p) + "/baseline")
			data[7] ^= 1
			f.put(f.rootDir(p)+"/baseline", data)
		},
		"intent of another node": func(f *resyncFixture, p *pinned) {
			f.reseal(p, func(b []byte) []byte { b[48] ^= 1; return b })
		},
		"intent of another checkpoint": func(f *resyncFixture, p *pinned) {
			f.reseal(p, func(b []byte) []byte { b[16] ^= 1; return b })
		},
		"unknown in root": func(f *resyncFixture, p *pinned) { f.put(f.rootDir(p)+"/note", []byte("x")) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newResyncFixture(t, 24, vfs.Lose)
			p2 := f.behind()
			f.finish(p2)
			p3 := f.supersede(p2)
			f.finish(p3)
			damage(f, p2)
			before, keep := f.belongs(p2), f.belongs(p3)
			got := f.retire()
			if got.Stages != 0 || len(got.Kept) != 1 || got.Kept[0].Checkpoint != p2.d || got.Kept[0].Reason == nil {
				t.Fatalf("%+v", got)
			}
			if !maps.Equal(before, f.belongs(p2)) || !maps.Equal(keep, f.belongs(p3)) {
				t.Fatal("something was removed or changed")
			}
			f.crash()
			f.replay(p3)
		})
	}
}

// reseal rewrites p's INTENT with edit applied to the body before its digest
// (layout: magic, version, reserved, D at 16, node at 48, incarnation, u32
// length at 80, policy frame).
func (f *resyncFixture) reseal(p *pinned, edit func(body []byte) []byte) {
	f.t.Helper()
	name := f.stageDir(p) + "/INTENT"
	raw := f.readFile(name)
	body := edit(slices.Clone(raw[:len(raw)-sha256.Size]))
	sum := sha256.Sum256(body)
	f.put(name, append(body, sum[:]...))
}

// If the installed stage itself cannot be judged, nothing is retired.
func TestRetireResyncNeedsInstalledIntent(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 25, vfs.Lose)
	p2 := f.behind()
	f.finish(p2)
	p3 := f.supersede(p2)
	f.finish(p3)
	intent := f.stageDir(p3) + "/INTENT"
	good := f.readFile(intent)
	other, _ := f.policyFrame(p3, f.w.machines[NodeB].id, 5, record.PolicyReasonOperator, &p2.ref, f.w.Launch(NodeA))
	for name, damage := range map[string]func(){
		"another stage's": func() { f.put(intent, f.readFile(f.stageDir(p2)+"/INTENT")) },
		"another policy than the pointer's": func() {
			f.reseal(p3, func(b []byte) []byte {
				return append(binary.BigEndian.AppendUint32(b[:80], uint32(len(other))), other...)
			})
		},
	} {
		damage()
		before := f.tree(f.gated())
		if got, err := f.r.RetireResync(f.ctx); err == nil || got.Stages != 0 {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
		if !maps.Equal(before, f.tree(f.gated())) {
			t.Fatalf("%s: something was removed", name)
		}
		f.put(intent, good)
	}
	if got := f.retire(); got.Stages != 1 {
		t.Fatalf("repaired: %+v", got)
	}
}

// Every unlink, directory removal and directory sync fails once, followed by
// a crash or by a retry in the same lifetime. The installed stage never
// changes, no half-retired stage is mistaken for a damaged one, and the retry
// finishes.
func TestRetireResyncCrashAndFailedStep(t *testing.T) {
	t.Parallel()
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for _, crash := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode%d/crash%v", mode, crash), func(t *testing.T) {
				t.Parallel()
				f, p2, p3 := superseded(t, 26, mode)
				keep := f.belongs(p3)
				failed, armed := map[string]bool{}, false
				disk := stepDisk{Simulator: f.disk, step: func(op string) error {
					if strings.HasPrefix(op, "syncdir ") { // the same directory is synced more than once
						op = fmt.Sprintf("%s with %d left", op, len(f.entries(strings.TrimPrefix(op, "syncdir "))))
					}
					if !armed || failed[op] {
						return nil
					}
					failed[op] = true
					return errCrash
				}}
				f.openOn(disk)
				for {
					armed = true
					got, err := f.r.RetireResync(f.ctx)
					armed = false
					if len(got.Kept) != 0 {
						t.Fatalf("step %d: kept %+v", len(failed), got.Kept)
					}
					if err == nil {
						break
					}
					if !errors.Is(err, errCrash) {
						t.Fatalf("step %d: %v", len(failed), err)
					}
					if crash {
						f.disk.Crash()
						f.openOn(disk)
					}
					if !maps.Equal(keep, f.belongs(p3)) {
						t.Fatalf("step %d: the installed stage changed", len(failed))
					}
				}
				if len(failed) < 20 {
					t.Fatalf("only %d steps failed: %v", len(failed), slices.Sorted(maps.Keys(failed)))
				}
				f.crash()
				f.checkRetired(p2, p3, keep)
				f.replay(p3)
				f.final("e0")
			})
		}
	}
}

// The pointer's rename can be visible without being durable. If its directory
// sync failed, the superseded stage may be removed only once it is durable:
// a crash would bring the old pointer back.
func TestRetireResyncPointerNotDurable(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		f := newResyncFixture(t, 27, vfs.Lose)
		p2 := f.behind()
		f.finish(p2)
		p3 := f.supersede(p2)
		_, good := f.holders(p3, -1)
		rs := f.resync(p3, good)
		rs.Failpoint = func(point string) error {
			if point == "link:ROOT" {
				return errCrash
			}
			return nil
		}
		failing := false
		disk := stepDisk{Simulator: f.disk, step: func(op string) error {
			if failing && op == "syncdir "+f.gated() {
				return errCrash
			}
			return nil
		}}
		f.openOn(disk)
		if _, err := f.r.AdvanceResync(f.ctx, rs); !errors.Is(err, errCrash) {
			t.Fatal(err)
		}
		failing = fail
		got, err := f.r.RetireResync(f.ctx)
		if fail && (!errors.Is(err, errCrash) || got.Stages != 0) || !fail && (err != nil || got.Stages != 1) {
			t.Fatalf("fail %v: %+v %v", fail, got, err)
		}
		f.crash()
		d, ok, err := f.r.InstalledCheckpoint(f.ctx)
		if want := map[bool]record.Hash{true: p2.d, false: p3.d}[fail]; err != nil || !ok || d != want {
			t.Fatalf("fail %v: installed %x %v %v", fail, d, ok, err)
		}
		f.finish(p3)
		f.replay(p3)
	}
}

// r's process ends between a rename and the sync of its directory, the next one
// goes on from what it finds, and then the power goes. What the next one
// reported as installed must still be there. A failed sync is no report.
func TestResyncProcessEndThenPowerCut(t *testing.T) {
	t.Parallel()
	t.Run("root pointer", func(t *testing.T) {
		t.Parallel()
		f := newResyncFixture(t, 28, vfs.Lose)
		p2 := f.behind()
		f.finish(p2)
		p3 := f.supersede(p2)
		f.stop(p3, "link:ROOT")
		failing := false
		f.openOn(stepDisk{Simulator: f.disk, step: func(op string) error {
			if failing && op == "syncdir "+f.gated() {
				return errCrash
			}
			return nil
		}})
		failing = true
		if _, ok, err := f.r.InstalledCheckpoint(f.ctx); ok || !errors.Is(err, errCrash) {
			t.Fatalf("installed without a sync: %v %v", ok, err)
		}
		failing = false
		f.crash() // Open alone made the pointer durable
		if d, ok, err := f.r.InstalledCheckpoint(f.ctx); err != nil || !ok || d != p3.d {
			t.Fatalf("installed %x %v %v after the power cut, want D3", d, ok, err)
		}
		f.replay(p3)
	})
	t.Run("artifact of the install root", func(t *testing.T) {
		t.Parallel()
		f := newResyncFixture(t, 29, vfs.Lose)
		p := f.behind()
		f.openOn(stepDisk{Simulator: f.disk, step: func(op string) error {
			if op == "syncdir "+f.rootDir(p) {
				return errCrash
			}
			return nil
		}})
		_, good := f.holders(p, -1)
		if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); !errors.Is(err, errCrash) {
			t.Fatal(err)
		}
		f.open()
		f.finish(p)
		f.crash()
		if d, ok, err := f.r.InstalledCheckpoint(f.ctx); err != nil || !ok || d != p.d {
			t.Fatalf("installed %x %v %v", d, ok, err)
		}
		if got := f.readFile(f.rootDir(p) + "/baseline"); !bytes.Equal(got, p.baseline) {
			t.Fatalf("the installed root lost its artifact: %d bytes", len(got))
		}
	})
}

// Without directory removal the emptied directories stay and are no reason to
// report anything.
func TestRetireResyncWithoutRmdir(t *testing.T) {
	t.Parallel()
	f, p2, p3 := superseded(t, 28, vfs.Lose)
	f.openOn(noRmdir{f.disk})
	for i, stages := range []int{1, 0} {
		if got := f.retire(); got.Stages != stages || len(got.Kept) != 0 {
			t.Fatalf("call %d: %+v", i, got)
		}
	}
	for name, data := range f.belongs(p2) {
		if data != "dir" {
			t.Fatalf("%s left", name)
		}
	}
	f.crash() // back on a backend that can
	keep := f.belongs(p3)
	if got := f.retire(); got.Stages != 0 || len(got.Kept) != 0 {
		t.Fatalf("%+v", got)
	}
	f.checkRetired(p2, p3, keep)
	f.replay(p3)
}

// A stage that was retired can be pinned again and is staged from nothing.
func TestRetireResyncStageCanReturn(t *testing.T) {
	t.Parallel()
	f := newResyncFixture(t, 29, vfs.Lose)
	p2 := f.behind()
	f.stopAt(p2, "copy:*")
	p3 := f.supersede(p2)
	f.finish(p3)
	if got := f.retire(); got.Stages != 1 {
		t.Fatalf("%+v", got)
	}
	again := *p2
	again.policy, again.ref = f.policyFrame(p2, f.w.machines[NodeB].id, 3, record.PolicyReasonOperator, &p3.ref, f.w.Launch(NodeA))
	if ph := f.phase(&again); ph != receiver.PhaseResyncRequired {
		t.Fatalf("phase %s", ph)
	}
	f.stopAt(&again, "staged")
	if got := f.retire(); got.Stages != 0 || len(got.Kept) != 0 {
		t.Fatalf("newer stage: %+v", got)
	}
}
