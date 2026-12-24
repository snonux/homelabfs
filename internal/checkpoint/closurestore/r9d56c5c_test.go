package closurestore

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The review of 9d5 slice 6c5c. A whole pointer that names an unknown checkpoint stays and is
// refused, and so is one of another cluster or closure (decided with 6c5c2; the review found
// it written over), by Point and at the open. No copy is made, for nothing is replaced.
func TestR9d56c5cPointerOfAnotherClosure(t *testing.T) {
	for how, foreign := range map[string]pointer{
		"cluster": {cluster: id(2), closure: id(9), digest: record.Hash{7}, length: 9},
		"closure": {cluster: id(1), closure: id(8), digest: record.Hash{7}, length: 9},
	} {
		t.Run(how, func(t *testing.T) {
			f, _, point := healingFixture(t, vfs.Config{}, "pointer")
			for _, heal := range []func() error{point, func() error { return f.heals(f.s.Known(), nil) }} {
				f.overwrite(pointerName, foreign.encode())
				if err := heal(); !errors.Is(err, ErrCorrupt) || f.files()[pointerName] != string(foreign.encode()) {
					t.Fatalf("written over: %v", err)
				}
				kept := 0
				for name, data := range f.files() {
					if strings.HasPrefix(name, damagedPrefix) && data == string(foreign.encode()) {
						kept++
					}
				}
				if kept != 0 {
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
