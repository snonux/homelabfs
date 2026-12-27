package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

type reviewHeldStore struct {
	segment.Backend
	current int
}

func (d *reviewHeldStore) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if strings.HasSuffix(name, "/CURRENT") {
		d.current++
		return nil, context.DeadlineExceeded
	}
	return d.Backend.Open(ctx, name, flag, mode)
}

// A timeout in the extra diagnostic cannot change the refused install's
// identity, retry policy, existing view, or generation.
func TestReviewCurrentHeldInstallCause(t *testing.T) {
	c, _, _ := written(t, 19281)
	n := c.hosts[roleA]
	d := &reviewHeldStore{Backend: c.disks[roleA]}
	if err := n.takeJournal(ReplicationConfig{Client: &ClientOptions{Journal: d}}); err != nil {
		t.Fatal(err)
	}
	_, hash, before, known := n.repl.installedAt()
	if !known {
		t.Fatal("missing initial authority")
	}
	view := n.repl.clientClosure()
	for range 2 {
		err := n.repl.Install(another(c.authority))
		if !errors.Is(err, ErrEarlierData) || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
			t.Fatalf("refusal: %v", err)
		}
		if _, got, now, ok := n.repl.installedAt(); !ok || got != hash || now != before || n.repl.clientClosure() != view || n.repl.Ready() != nil {
			t.Fatal("held attempt changed the initial install")
		}
		if d.current != 1 || n.earlier.left != 0 || n.repl.wrongKey.Load() != nil {
			t.Fatalf("reads %d, retries %d, wrong setting %v", d.current, n.earlier.left, n.repl.wrongKey.Load())
		}
	}
}
