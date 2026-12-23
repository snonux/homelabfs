package metrics

import (
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The export supervisor's own families (docs/spec/CSI-supervisor.md, "Alarms"). They are
// not in the catalog: no daemon reply may carry them, since they are about the time when
// there is no daemon.
const (
	famSupervisorState  = "homelabfs_supervisor_state"
	famSupervisorUpdate = "homelabfs_supervisor_last_update_timestamp_seconds"
)

// SupervisorStates are the states of nfs-supervise, and "stopped" after an accepted stop.
var SupervisorStates = []string{"starting", "serving", "hung", "refusing", "ending", "waiting", "unanswered", "stopped"}

// Supervisor is the textfile of one supervised volume. It has a sample for every state, so
// that an alert ends when the state does, not when a series grows stale.
func Supervisor(node, volume record.UUID, state string, at time.Time) ([]byte, error) {
	if !slices.Contains(SupervisorStates, state) {
		return nil, invalid("supervisor state %q", state)
	}
	labels := func(more ...Label) []Label {
		return append(more, Label{"node", node.String()}, Label{"volume", volume.String()})
	}
	states := Family{Name: famSupervisorState, Type: Gauge, Help: "1 for the present state of the volume's NFS export supervisor."}
	for _, s := range SupervisorStates {
		value := 0.0
		if s == state {
			value = 1
		}
		states.Samples = append(states.Samples, Sample{Labels: labels(Label{"state", s}), Value: value})
	}
	return Encode([]Family{states, {Name: famSupervisorUpdate, Type: Gauge, Help: "Unix time the supervisor wrote its state.",
		Samples: []Sample{{Labels: labels(), Value: float64(at.UnixMilli()) / 1000}}}})
}

// SupervisorFileName is the volume's own file beside the bridge's homelabfs-<node>.prom.
func SupervisorFileName(volume record.UUID) string {
	return "homelabfs-supervisor-" + volume.String() + ".prom"
}
