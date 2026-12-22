package failpoint_test

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// TestStorageNames pins the storage crash points of the storage step S4
// plan, 4.1 and 4.2 (task a65): every name is registered, can be enabled,
// and is distinct from the protocol names.
func TestStorageNames(t *testing.T) {
	want := []failpoint.Name{
		"apply.before_apply", "apply.after_apply", "apply.effects_durable", "apply.image_durable",
		"apply.before_publish", "apply.after_rename", "apply.applied_durable",
		"storage.apply-overlay-built", "storage.payload-written", "storage.sum-updated", "storage.apply-merged",
		"storage.cut", "storage.commit-pages", "storage.commit-meta", "storage.commit-reread",
		"storage.layer-dropped", "storage.hard-limit-wait", "storage.index-reset", "storage.index-keep",
		"storage.reservation-before-remove", "storage.reservation-after-remove", "storage.reservation-dir-synced",
		// Task g65: the steps of the files the store creates outside the
		// journal (docs/design/Storage-crash-harness.md, file inventory).
		"storage.format-marker", "storage.format-dirs", "storage.index-created",
		"storage.object-dir", "storage.object-identity", "storage.object-payload", "storage.payload-unlinked",
		"storage.commit-flushed", "storage.commit-tail-covered",
		"recover.index-opened", "recover.index-pass", "recover.anchored", "recover.through-checked", "recover.authorized",
		"recover.suffix-measured", "recover.redo-write", "recover.redo-committed", "recover.serving", "recover.trust-index",
		"storage.commit-floor-chosen",
		"storage.trim-before-unlink", "storage.trim-unlinked", "storage.trim-dir-synced",
		// Task m65 (S6b): the guard of a floored volume.
		"storage.guard-put", "storage.close-committed", "storage.guard-skip",
		"recover.journal-synced",
		"recover.l0-scanned", "recover.l0-pages", "recover.l0-committed", "recover.l0-reread", "recover.l0-reused",
		"recover.payload-recreated", "storage.truncate-cut", "recover.torn-merged", "recover.unverified-reported",
	}
	names := failpoint.StorageNames()
	if fmt.Sprint(names) != fmt.Sprint(want) {
		t.Fatalf("storage names = %v, want %v", names, want)
	}
	r, c := failpoint.NewForTesting()
	t.Cleanup(c.DisableAll)
	injected := errors.New("injected")
	for _, name := range names {
		for _, standard := range failpoint.StandardNames() {
			if name == standard {
				t.Fatalf("%s is also a protocol name", name)
			}
		}
		enable(t, c, name, failpoint.Rule{Action: failpoint.ReturnError, Err: injected})
		if err := r.Hit(t.Context(), name); !errors.Is(err, injected) {
			t.Errorf("%s: Hit = %v", name, err)
		}
	}
	names[0] = "modified"
	if failpoint.StorageNames()[0] != failpoint.ApplyBeforeApply {
		t.Fatal("StorageNames exposes mutable shared state")
	}
	// Negative: a near miss of a storage name stays unknown.
	if _, err := c.Enable("storage.cutt", failpoint.Rule{Action: failpoint.Block}); !errors.Is(err, failpoint.ErrUnknownName) {
		t.Fatalf("Enable near miss = %v", err)
	}
}
