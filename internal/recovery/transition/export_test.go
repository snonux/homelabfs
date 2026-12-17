package transition

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Exports of the RC12 fixture for the external participant test (task 255).
var (
	RC12LaunchA, RC12LaunchB, RC12LaunchW = launchA, launchB, launchW
	RC12Authorities                       = rc12Authorities
	RC12Points                            = ControllerPoints
)

// RunRC12Through runs the fixture's SEQUENCER attempt with the real
// Materialize and Install, I3 and V1 at the nodes in parts answered by those
// participants. A nonempty crashAt crashes the controller at that failpoint
// first and resumes it. It returns the result and status of the last run,
// and fails t if a completed side effect was repeated.
func RunRC12Through(t *testing.T, parts map[record.UUID]InstallNodes, crashAt string) (Result, Status, error) {
	t.Helper()
	w := newRC12World(t)
	w.nodes.parts = parts
	c := w.begin()
	if crashAt != "" {
		w.fail = crashAt
		if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
			t.Fatalf("failpoint %s not reached: %v", crashAt, err)
		}
		c = w.crash()
	}
	s, err := c.Run(context.Background())
	return c.Result(), s, err
}
