package smokeadapter

import (
	"strings"
	"testing"
)

// The probe did its work, but the owner kept other bytes: the step failed, and only the
// runner's journal would say so. There is none, so nobody can say that the run was clean, and
// the volume with the wrong bytes must stay.
func TestCleanL10WithoutTheRunnersJournal(t *testing.T) {
	t.Parallel()
	m := writing(t, "").asks(t)
	m.record(t, func(r *made) { r.Before = beforeOf(t, plainFacts) })
	m.file(t, "keeps", strings.Repeat("\x00", 4096))
	if r, err := m.step(t, "L03"); err != nil || r.Success || !strings.Contains(r.Message, "f0 journal: ") {
		t.Fatalf("L03: %q, %v", r.Message, err)
	}
	m.file(t, "facts", laterFacts().String())
	if r, err := m.step(t, "L10"); err != nil || r.VolumeDeleted || r.Success {
		t.Errorf("the volume whose owner kept other bytes is removed: %q, %v", r.Message, err)
	}
}
