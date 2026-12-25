package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// rcl5eFull cannot create anything below replica-lost-v3 while full is set.
type rcl5eFull struct {
	segment.Backend
	full  bool
	asked int
}

func (d *rcl5eFull) refuses(name string) bool {
	if !d.full || !strings.HasPrefix(name, "replica-lost-v3") {
		return false
	}
	d.asked++
	return true
}

func (d *rcl5eFull) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 && d.refuses(name) {
		return nil, syscall.EDQUOT
	}
	return d.Backend.Open(ctx, name, flag, mode)
}

func (d *rcl5eFull) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	if d.refuses(name) {
		return syscall.EDQUOT
	}
	return d.Backend.Mkdir(ctx, name, mode)
}

// N2 of the fourth review with the code that a daemon runs at the open of a round. Its closure store cannot be read and
// the first note cannot be written: the daemon reports it and goes on. Later in the same round there is room, and a journal
// comes of which it has no copy. Without the cure that copy had its note alone.
func TestRcl5eTheStateOfN2InADaemon(t *testing.T) {
	w := newCoveredWorld(t, 9940)
	current := w.root + "CURRENT"
	away := func(from, to string) {
		t.Helper()
		if err := w.disk.Simulator.Rename(t.Context(), from, to); err != nil {
			t.Fatal(err)
		}
	}
	away(current, current+"-away")
	w.nodes[roleA].r.retired = retiredState{}
	w.copies.lifetime(153) // a whole noting; it ended with a list until 2026-12-25, now the directory is the trace
	if _, err := w.disk.Stat(t.Context(), "replica-lost-v3"); err != nil {
		t.Fatal(err)
	}
	away(current+"-away", current)
	w.nodes[roleA].r.retired = retiredState{}
	c := w.copies.lifetime(154) // begins a journal that has no note
	w.copies.feedAll()
	w.copies.confirms(c)
	young := originStream(w.authority, w.nodes[roleA].launch.Node, id(154))
	note := func(s record.OriginStream) bool {
		_, err := w.disk.Stat(t.Context(), "replica-lost-v3"+strings.TrimPrefix(segment.OriginDirectory(s), "origin-v3")+"/lost")
		return err == nil
	}
	if names, err := w.disk.Stat(t.Context(), segment.OriginDirectory(young)+"/s00000000000000000001.hfsn"); err != nil || note(young) {
		t.Fatalf("journal 154: %v %v, noted %v", names, err, note(young))
	}
	// The round of the next lifetime.
	away(current, current+"-away")
	w.nodes[roleA].r.retired = retiredState{}
	full := &rcl5eFull{Backend: w.disk, full: true}
	reports := []string(nil)
	d := &CatchUp{o: c.o, repl: c.repl, roles: c.roles, self: record.Launch{Node: c.self.Node, Incarnation: id(155)}, journals: NewSharedJournals(full, trimLimits)}
	d.o.Report = func(what string, _ record.UUID, err error) { reports = append(reports, what+": "+err.Error()) }
	d.roles.Journal = id(155)
	w.copies.opens(d) // no error: the daemon goes on
	if full.asked == 0 || note(originStream(w.authority, c.self.Node, id(155))) {
		t.Fatal("the noting was not tried")
	}
	t.Logf("the daemon says: %.600s", strings.Join(reports, "\n"))
	full.full = false
	fresh := w.copies.streamOfC()
	fresh.Journal = id(222)
	r := record.NormalRecord{Stream: fresh, Sequence: 1, Operation: id(99), Creator: w.nodes[roleC].launch, Payload: record.OriginOpen{Segment: id(98), MaximumBytes: 1 << 16}}
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.copies.rcv.Ingest(t.Context(), w.nodes[roleC].launch.Node, raw)
	if err = errors.Join(err, w.copies.rcv.Flush(t.Context())); err != nil {
		t.Fatalf("the new copy takes no frame: %v", err)
	}
	if !note(fresh) || !note(young) {
		t.Errorf("the new copy has a note: %v; journal 154, older than the doubt, has one: %v", note(fresh), note(young))
	}
}
