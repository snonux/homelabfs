package normalnode

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

type badOpen6e3 struct {
	segment.Backend
	name string
}

func (b badOpen6e3) Open(ctx context.Context, name string, flags int, mode os.FileMode) (vfs.File, error) {
	if name == b.name {
		return nil, errors.New("input/output error")
	}
	return b.Backend.Open(ctx, name, flags, mode)
}

// A mark of this volume under an authority that the list lacks: one that has one wrong digit in the volume, and one
// that cannot be read. Neither may be taken for one of another volume.
func TestReview6e3AMarkOfThisVolumeWithDamage(t *testing.T) {
	w := newEndedWorld(t, 6370)
	w.serve()
	a := w.authority
	name := markOfEnded(record.Hash{7})
	mark := endedMark(name, []record.UUID{a.Volumes[0].Volume})
	for _, what := range []string{"whole", "unread", "one digit"} {
		d, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		raw := append([]byte(nil), mark...)
		var root segment.Backend = d
		switch what {
		case "unread":
			root = badOpen6e3{d, name}
		case "one digit":
			if at := len(endedHead); raw[at] == '1' {
				raw[at] = '2'
			} else {
				raw[at] = '1'
			}
		}
		putFile(t, d, name, raw)
		l := &diskLook{root: root, node: w.nodes[roleA].launch.Node, authorities: []record.NormalAuthority{a}}
		err = l.walk(t.Context())
		t.Logf("%s: unknown %q, unread %q, %v", what, l.unknown, l.unread, err)
		if err != nil || !strings.HasPrefix(l.unknown, segment.EndedMark) {
			t.Errorf("%s: passed over", what)
		}
	}
}
