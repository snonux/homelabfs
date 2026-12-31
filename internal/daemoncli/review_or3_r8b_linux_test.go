//go:build linux

package daemoncli

// The second look of the independent review of or3, R8.

import (
	"bytes"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/snapshot/setpack"
)

// A set that the successor captured behind a takeover is packed and sealed, and the volume goes back to it by the commands of the operator.
// The lost A has only the directory that it had, so its archives are made of that one and not by "snapshot pack", which wants the entries of the hold tool.
func TestRv8ARollbackToASetOfTheSuccessor(t *testing.T) {
	p := newPacking(t)
	p.takenOver()
	for i := range 12 {
		p.want[fmt.Sprint("file ", i)] = true
	}
	p.makes(4, 2)
	kept := maps.Clone(p.want)
	p.s = p.snapshotLab.s.set(0xc2)
	p.s.captured()
	p.makes(3, 2)
	p.want = kept
	if err := p.packs(1, "--papers"); err == nil || !strings.Contains(err.Error(), "has no entry of it") { // behind the papers
		t.Fatal(err)
	}
	for _, x := range p.s.e.allow.Entries {
		if _, err := setpack.WriteArchive(t.Context(), p.out, filepath.Join(p.s.dir, entryDir(x)), *p.s.entries[x.Dataset], p.s.id.String(), x.Role, func() error { return nil }, rollback.WriteNew); err != nil {
			t.Fatal(err)
		}
	}
	set := filepath.Join(privateTemp(t), "set")
	if _, err := p.seals(set); err != nil {
		t.Fatal(err)
	}
	p.stop()
	p.before = p.snapshotLab.s.auth
	p.rollsBackTo(set)
}

// One character of the papers changes on the way, and they are still good JSON.
func TestRv8OneCharacterOfThePapers(t *testing.T) {
	p := newPacking(t)
	p.rv8All()
	papers := filepath.Join(p.out, setpack.PapersName(p.s.id.String()))
	for _, field := range []string{`"coordination":"`, `"authority":"`, `"records":["`, `"allowlist":"`} {
		p.changed(papers, func(raw []byte) []byte {
			i := bytes.Index(raw, []byte(field)) + len(field) + 40
			if raw[i]++; raw[i] == '[' || raw[i] == '{' || raw[i] == ':' || raw[i] == ',' || raw[i] == '0' {
				raw[i] = 'A'
			}
			return raw
		}, func() {
			_, err := p.seals(filepath.Join(privateTemp(t), "set"))
			p.refuses(field, err, "changed since they were written")
		})
	}
}
