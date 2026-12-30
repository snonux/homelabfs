package survey

import (
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/selection/squaretest"
)

// decides is Decide, held against the walk through all evidence for each slot (task ad5, review of T11, H1). So every history
// of the models here shows that the index of Select changes nothing.
func decides(t testing.TB, a Attempt, reports []Report) (selection.Decision, error) {
	t.Helper()
	if in, err := InputOf(a, reports); err == nil {
		squaretest.Same(t, in)
	}
	return Decide(a, reports)
}
