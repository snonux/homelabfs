package closurestore

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The review of 9d5 slice 6c5c. A whole pointer that names an unknown checkpoint stays and is
// refused; one of another cluster or closure, whole as well, is written over like a damaged
// one, by Point and at the open. The copy keeps it.
func TestR9d56c5cPointerOfAnotherClosure(t *testing.T) {
	for how, foreign := range map[string]pointer{
		"cluster": {cluster: id(2), closure: id(9), digest: record.Hash{7}, length: 9},
		"closure": {cluster: id(1), closure: id(8), digest: record.Hash{7}, length: 9},
	} {
		t.Run(how, func(t *testing.T) {
			f, _, point := healingFixture(t, vfs.Config{}, "pointer")
			right := f.files()[pointerName]
			for _, heal := range []func() error{point, func() error { return f.heals(f.s.Known(), nil) }} {
				f.overwrite(pointerName, foreign.encode())
				if err := heal(); err != nil || f.files()[pointerName] != right {
					t.Fatalf("not healed: %v", err)
				}
				kept := 0
				for name, data := range f.files() {
					if strings.HasPrefix(name, damagedPrefix) && data == string(foreign.encode()) {
						kept++
					}
				}
				if kept != 1 {
					t.Fatalf("%d copies", kept)
				}
			}
			f.overwrite(pointerName, foreign.encode())
			if _, err := f.reopen(); err == nil {
				t.Fatal("a store that does not heal opened it")
			}
		})
	}
}
