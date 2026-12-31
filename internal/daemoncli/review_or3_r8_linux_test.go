//go:build linux

package daemoncli

// The independent review of or3, R8.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/snapshot/setpack"
)

func (p *packing) rv8All() {
	p.t.Helper()
	for m, more := range [][]string{{"--papers"}, nil, nil} {
		if err := p.packs(m, more...); err != nil {
			p.t.Fatalf("host %d: %v", m, err)
		}
	}
}

func (p *packing) rv8Papers(edit func(*setpack.Papers)) {
	p.t.Helper()
	name := filepath.Join(p.out, setpack.PapersName(p.s.id.String()))
	raw, err := os.ReadFile(name)
	if err != nil {
		p.t.Fatal(err)
	}
	x, err := setpack.DecodePapers(raw)
	if err != nil {
		p.t.Fatal(err)
	}
	edit(&x)
	if raw, err = x.Encode(); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		p.t.Fatal(err)
	}
}

// The journal of one host is packed as nothing, with a slip that fits. Each node's own journal is needed.
func TestRv8AnEmptyJournal(t *testing.T) {
	for m := range 3 {
		t.Run(itoa(m), func(t *testing.T) { rv8Empty(t, m) })
	}
}

func rv8Empty(t *testing.T, empty ...int) {
	p := newPacking(t)
	p.rv8All()
	for _, m := range empty {
		name := p.file(m, setpack.SlipName, "journal")
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		s, _, err := setpack.DecodeSlip(raw)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		sum, err := setpack.PackTree(t.Context(), privateTemp(t), &b)
		if err != nil {
			t.Fatal(err)
		}
		s.SHA256, s.Length = sum.SHA256, sum.Length
		if raw, err = s.Encode(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.file(m, setpack.ArchiveName, "journal"), b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if says, err := p.seals(filepath.Join(privateTemp(t), "set")); err == nil {
		t.Errorf("sealed with the journal of daemon %v empty: %v", empty, says)
	} else {
		t.Log(err)
	}
}

// The export of etcd is none, and the sum of the papers fits. TestRv8OneCharacterOfThePapers has the sum.
func TestRv8TheExportIsDamagedOnTheWay(t *testing.T) {
	p := newPacking(t)
	p.rv8All()
	p.rv8Papers(func(x *setpack.Papers) { x.Coordination[len(x.Coordination)/2] ^= 1; x.Coordination[0] = '#' })
	out := filepath.Join(privateTemp(t), "set")
	if _, err := p.seals(out); err == nil {
		raw, _ := os.ReadFile(filepath.Join(out, rollback.SetInventory, "000000.json"))
		t.Errorf("sealed, and the inventory says %s", raw)
	} else {
		t.Log(err)
	}
}

// pack runs again where a slip is and its archive is not, or is cut.
func TestRv8ASlipWithoutItsArchive(t *testing.T) {
	p := newPacking(t)
	p.rv8All()
	if err := os.Remove(p.file(1, setpack.ArchiveName, "journal")); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(p.file(1, setpack.ArchiveName, "control"), 10); err != nil {
		t.Fatal(err)
	}
	if err := p.packs(1); err == nil {
		t.Error("pack says that both archives are there")
	}
}

// The operator gives the allowlist of another run.
func TestRv8PapersWithAnotherAllowlist(t *testing.T) {
	p := newPacking(t)
	other := p.s.e.allow
	other.Run = uuidN(0xee).String()
	raw, err := admin.EncodeSnapshotAllowlist(other)
	if err != nil {
		t.Fatal(err)
	}
	p.f.allow = p.s.e.file("other.json", raw)
	if err := p.packs(0, "--papers"); err == nil {
		t.Error("the papers have an allowlist that the CUT does not name")
	} else {
		t.Log(err)
	}
}

// Behind a takeover: papers of the set of before, and of one that the successor made.
func TestRv8PapersBehindATakeover(t *testing.T) {
	p := newPacking(t)
	p.takenOver()
	if err := p.packs(1, "--papers"); err != nil {
		t.Errorf("a set of before the takeover: %v", err)
	}
	for i := range 12 { // all that is there
		p.want[fmt.Sprint("file ", i)] = true
	}
	p.makes(4, 2)
	next := p.snapshotLab.s.set(0xc2)
	own := next.streams[:0:0]
	for _, s := range next.streams {
		if a := p.snapshotLab.s.auth; s.Origin == a.Sequencer.Node || s.Origin == a.OwnerPartner.Node {
			own = append(own, s)
		}
	}
	next.streams = own
	next.captured()
	p.s = next
	if err := p.packs(1, "--papers"); err != nil && !strings.Contains(err.Error(), "has no entry of it") { // this one comes behind the papers
		t.Errorf("a set that the successor made cannot be packed at its A: %v", err)
	}
}

// The journals of B and C lose their copies of the others' streams, with slips that fit. The set is sealed, as
// the text says ("What seal cannot see"): one node with each stream is enough.
func TestRv8CopiesAreMissing(t *testing.T) {
	p := newPacking(t)
	p.rv8All()
	for _, m := range []int{1, 2} {
		name, tar := p.file(m, setpack.SlipName, "journal"), p.file(m, setpack.ArchiveName, "journal")
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		s, _, err := setpack.DecodeSlip(raw)
		if err != nil {
			t.Fatal(err)
		}
		all, err := os.ReadFile(tar)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(privateTemp(t), "x")
		if _, err := setpack.UnpackTree(t.Context(), bytes.NewReader(all), dir); err != nil {
			t.Fatal(err)
		}
		copies, _ := filepath.Glob(dir + "/replica-*")
		t.Logf("daemon %d: %d copies", m, len(copies))
		for _, c := range copies {
			if err := os.RemoveAll(c); err != nil {
				t.Fatal(err)
			}
		}
		var b bytes.Buffer
		sum, err := setpack.PackTree(t.Context(), dir, &b)
		if err != nil {
			t.Fatal(err)
		}
		s.SHA256, s.Length = sum.SHA256, sum.Length
		if raw, err = s.Encode(); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.WriteFile(name, raw, 0o600), os.WriteFile(tar, b.Bytes(), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.seals(filepath.Join(privateTemp(t), "set")); err != nil {
		t.Error(err)
	}
}

// A later pair that lacked the record wrote the same end again (04-how-a-set-ends.md, "after D2 or D3"), and both came into one book.
func TestRv8TheSameEndTwice(t *testing.T) {
	p := newPacking(t)
	frames := p.framesOf(0)
	for _, raw := range slices.Clone(frames) {
		x, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if b, ok := x.Payload.(record.SnapshotBarrier); ok && b.Phase.Terminal() {
			x.Sequence += 1000
			again, err := record.EncodeNormal(x)
			if err != nil {
				t.Fatal(err)
			}
			frames = append(frames, again)
		}
	}
	if _, _, err := setpack.RecordsOf(frames, p.s.id); err != nil {
		t.Errorf("the set has one end, written twice: %v", err)
	}
}
