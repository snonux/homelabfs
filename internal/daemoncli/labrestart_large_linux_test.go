//go:build linux

package daemoncli

import (
	"bytes"
	"encoding/binary"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// readAll reads content's length of file at daemon m.
func (x *labMounts) readAll(m int, file []byte, size int) (out []byte) {
	x.t.Helper()
	for len(out) < size {
		st, body := x.nfs(m, 6, be32(be32(be32(opaque(nil, file), 0), uint32(len(out))), labIOBytes))
		if st != 0 {
			x.t.Fatalf("READ at daemon %d from %d: %d", m, len(out), st)
		}
		body = body[4+84:]
		n := binary.BigEndian.Uint32(body)
		if n == 0 {
			x.t.Fatalf("daemon %d ends the file at %d", m, len(out))
		}
		out = append(out, body[12:12+n]...)
	}
	return out
}

// Node C comes back to the larger volume with every change that it takes, the last one
// open, then a second time. All of them are of one launch, so the seal lists them all.
func TestLabRestartLargeVolume(t *testing.T) {
	for name, tc := range map[string]struct {
		kind    uint16
		behind  bool
		happens bool
	}{
		"never saved": {record.NormalFragmentKind, false, false},
		"decided":     {record.NormalChoiceKind, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			x, m, o, c := cutLab(t, withLabLarge)
			file := x.create(0, "file")
			content := x.fill(file, 254)
			c.arm(tc.kind, tc.behind)
			x.endAt(c, 0, 7, x.writeArgs(file, "during"))
			if tc.happens {
				copy(content, "during")
			}
			for boot := 8; boot < 10; boot++ {
				if boot > 8 {
					x.reviewGone()
				}
				x.back(m, o, boot)
				x.await("C's return", x.allReady)
				x.again("A's client", func() bool { x.rpc[0].xid += uint32(1000 * boot); _, ok := x.tryRead(0, file); return ok })
				x.dial(2)
				for _, at := range []int{0, 2} {
					if got := x.readAll(at, file, len(content)); !bytes.Equal(got, content) {
						t.Fatalf("daemon %d has other bytes after return %d", at, boot-7)
					}
				}
			}
			if st := x.writeAt(2, file, 0, []byte("x")); st != 28 {
				t.Errorf("a change too many: %d", st)
			}
		})
	}
}
