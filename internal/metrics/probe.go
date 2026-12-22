package metrics

import (
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// SnapshotMaxAge is the oldest snapshot, and the oldest operation in
// progress, that a readiness probe accepts: three sampling periods of the
// daemon. An older snapshot is no evidence of the present, and a worker that
// long in one operation is not serving.
const SnapshotMaxAge = 15 * time.Second

// Health is one volume's answer to a local health probe (Observability.md,
// "Liveness and readiness"). Live is a successful scrape and nothing else:
// waiting is never a liveness failure. Reason says why Ready is false. Both
// are observations and open no gate.
type Health struct {
	Live   bool   `json:"live"`
	Ready  bool   `json:"ready"`
	Reason string `json:"reason,omitempty"`
}

// Probe derives volume's health from its metrics exposition. Ready is
// serving_ready and serving_admitted of the volume's closure; a daemon that
// reports no closure readiness is ready when the volume's own admin state is
// SERVING and its worker's operation age is known. A missing source, a
// snapshot that is stale or of unknown age, a worker too long in one
// operation and an NFS front end that admits no calls are not ready.
func Probe(exposition []byte, volume record.UUID) (Health, error) {
	fams, err := Parse(exposition)
	if err != nil {
		return Health{Reason: "malformed exposition"}, err
	}
	value := func(family string, labels ...Label) (float64, bool) {
		return sampleOf(fams, family, append(labels, Label{"volume", volume.String()}))
	}
	if up, ok := value(famUp); !ok || up != 1 {
		return Health{Reason: "no " + famUp + " sample"}, fmt.Errorf("metrics: no %s sample for volume %s", famUp, volume)
	}
	state := "unknown"
	for _, s := range adminStates {
		if v, ok := value(famAdminState, Label{"admin_state", s}); ok && v == 1 {
			state = s
		}
	}
	ready, known := value(famReadiness, Label{"condition", "serving_ready"})
	admitted, _ := value(famReadiness, Label{"condition", "serving_admitted"})
	if !known && state == "SERVING" {
		ready, admitted = 1, 1
	}
	age, aged := value(famSnapshotAge)
	operation, worker := value(famOperationAge)
	frontend, fronted := value(famFrontendServing)
	limit := SnapshotMaxAge.Seconds()
	switch { // the negated comparisons also refuse NaN
	case !aged || !(age <= limit):
		return Health{Live: true, Reason: "stale snapshot"}, nil
	case ready != 1:
		return Health{Live: true, Reason: "admin state " + state}, nil
	case !worker && !known:
		return Health{Live: true, Reason: "unknown operation age"}, nil
	case worker && !(operation <= limit):
		return Health{Live: true, Reason: fmt.Sprintf("worker in one operation for %.0f s", operation)}, nil
	case admitted != 1:
		return Health{Live: true, Reason: "serving not admitted"}, nil
	case fronted && frontend != 1:
		return Health{Live: true, Reason: "NFS front end not serving"}, nil
	}
	return Health{Live: true, Ready: true}, nil
}

// sampleOf returns the family's sample carrying every label of want.
func sampleOf(fams []Family, family string, want []Label) (float64, bool) {
	for _, f := range fams {
		if f.Name != family {
			continue
		}
		for _, s := range f.Samples {
			match := true
			for _, l := range want {
				v, ok := labelValue(s.Labels, l.Name)
				match = match && ok && v == l.Value
			}
			if match {
				return s.Value, true
			}
		}
	}
	return 0, false
}
