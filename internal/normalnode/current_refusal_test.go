package normalnode

import (
	"errors"
	"maps"
	"strings"
	"testing"
)

func TestEarlierDataNamesUnreadableCheckpoint(t *testing.T) {
	w := newClaimWorld(t, 17985, 256)
	w.more(2)
	if err := w.p.pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := w.p.closeStore(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CURRENT", "manifest", "baseline", ""} {
		t.Run(name, func(t *testing.T) {
			disk := diskWith(t, diskFiles(t, w.disk))
			if name != "" && damage(t, disk, w.fileOf(name, nil), nil) != 1 {
				t.Fatal(name)
			}
			before := diskFiles(t, disk)
			n := &Node{journal: disk, repl: &Replication{roles: w.nodes[roleA].r.roles}}
			err := n.refuseEarlierData(t.Context(), another(w.authority))
			if !errors.Is(err, ErrEarlierData) || !maps.Equal(before, diskFiles(t, disk)) {
				t.Fatalf("refusal %v", err)
			}
			if strings.Contains(err.Error(), "checkpoint inspection failed") != (name != "") || !strings.Contains(err.Error(), name) {
				t.Fatalf("missing or misplaced diagnostic for %q: %v", name, err)
			}
		})
	}
}
