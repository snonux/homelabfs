package smokeadapter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// adapter answers requests. Tests replace its fields.
type adapter struct {
	ssh    string
	stage1 func(labrunner.Plan) error
	pause  time.Duration // before a daemon is asked again
	// health says of L10's health-unchanged and L09's health-after what it saw and why that
	// is no proof. In Serve it is hostUnchanged if the plan sets live.daemon_facts, else nil:
	// then a real L10 unmounts and keeps the volume.
	health func(context.Context, *Transport, labrunner.SmokeVolume) (any, error)
}

// Serve answers the one request on in with one receipt on out. Built are preflight and L01,
// which only read, create, the steps in which the probe writes and those that ask the replicas, if the plan switches them on,
// L10 after a clean run and, if the plan switches it on, after a failed one; every other valid request gets a terminal failure and nothing
// is sent. An invalid request, and a remote command whose end is unknown, get
// no receipt but an error.
func Serve(in io.Reader, out io.Writer) error {
	req, err := labrunner.ReadSmokeRequest(in)
	if err != nil {
		return err
	}
	// The driver kills the adapter at the step's deadline; end before that.
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(req.Step.TimeoutSeconds)*time.Second-2*time.Second)
	defer cancel()
	receipt, err := adapter{ssh: sshProgram, stage1: labrunner.Plan.VerifyStage1, pause: 2 * time.Second}.handle(ctx, req)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(receipt)
}

func (a adapter) handle(ctx context.Context, req labrunner.SmokeRequest) (labrunner.SmokeReceipt, error) {
	f := findings{needed: map[string][]string{}, observed: map[string]map[string]any{}, missing: map[string][]string{}}
	receipt := labrunner.RefusedSmokeReceipt(req, "")
	if a.health == nil && req.Plan.Live.DaemonFacts {
		a.health = a.hostUnchanged
	}
	var perform func(context.Context, labrunner.SmokeRequest, findings, *labrunner.SmokeReceipt) error
	switch req.Operation {
	case "preflight":
		perform = a.preflight
	case "create":
		perform = a.create
	case "L01":
		perform = a.inventory
	case "L10":
		if req.PreserveFailedData {
			if !req.Plan.Live.FailedRun {
				receipt.Message = "L10 after a failed run is off: the plan does not set live.failed_run (docs/Live-smoke-tests.md); nothing was sent"
				return receipt, nil
			}
			perform = a.preserve
			break
		}
		perform = a.cleanup
	case "L02", "L03", "L04", "L05", "L06", "L09":
		if !req.Plan.Live.GuestWrites {
			receipt.Message = req.Operation + " is off: the plan does not set live.guest_writes (docs/Live-smoke-runner.md); nothing was sent"
			return receipt, nil
		}
		perform = a.workload
	case "L07", "L08":
		if !req.Plan.Live.ReplicaInspect {
			receipt.Message = req.Operation + " is off: the plan does not set live.replica_inspect (docs/Live-smoke-tests.md); nothing was sent"
			return receipt, nil
		}
		perform = a.catchUp
		if req.Operation == "L08" {
			perform = a.compareReplicas
		}
	default:
		receipt.Message = req.Operation + " is not built (cw3, docs/Live-smoke-runner.md); nothing was sent"
		return receipt, nil
	}
	// Every operation that contacts a machine is behind this, not only preflight.
	if a.authorize(req, f) {
		if err := perform(ctx, req, f, &receipt); err != nil {
			return labrunner.SmokeReceipt{}, err
		}
	}
	return receipt, f.fill(req, &receipt)
}

// findings collects what was seen for each check of an operation, by machine or
// volume, and why a check is not proven. needed names the subjects without which a
// check stays open.
type findings struct {
	needed   map[string][]string
	observed map[string]map[string]any
	missing  map[string][]string
}

func (f findings) needs(check string, subjects ...string) {
	f.needed[check] = append(f.needed[check], subjects...)
}

// note records what was seen of subject for check. err says why that does not prove
// it. An uncertain error is returned: then the operation ends without a receipt.
func (f findings) note(check, subject string, seen any, err error) error {
	if f.observed[check] == nil {
		f.observed[check] = map[string]any{}
	}
	f.observed[check][subject] = seen
	if isUncertain(err) {
		return err
	}
	if err != nil {
		f.lacks(check, subject+": "+err.Error())
	}
	return nil
}

// lacks takes only the beginning of a long reason: it can hold a machine's output.
func (f findings) lacks(check, why string) {
	if len(why) > maxText {
		why = strings.ToValidUTF8(why[:maxText], "") + " (cut)"
	}
	f.missing[check] = append(f.missing[check], why)
}

// fill writes the findings into the receipt. It succeeds only if every subject of every
// check of the operation was seen and nothing speaks against any finding.
func (f findings) fill(req labrunner.SmokeRequest, r *labrunner.SmokeReceipt) error {
	r.Evidence = map[string]json.RawMessage{}
	var open []string
	checks := labrunner.SmokeChecks(req)
	for _, check := range slices.Sorted(maps.Keys(f.missing)) {
		if !slices.Contains(checks, check) { // what an operation needs beside its own checks
			open = append(open, check+" ("+strings.Join(f.missing[check], "; ")+")")
		}
	}
	for _, check := range checks {
		seen := f.observed[check]
		for _, subject := range f.needed[check] {
			if _, ok := seen[subject]; !ok {
				f.lacks(check, subject+": not looked at")
			}
		}
		if len(seen) != 0 {
			raw, err := json.Marshal(seen)
			if err != nil {
				return err
			}
			if len(raw) <= maxSeen {
				r.Evidence[check] = raw
			} else {
				f.lacks(check, fmt.Sprintf("%d bytes of evidence are too much", len(raw)))
			}
		}
		switch why := f.missing[check]; {
		case len(why) != 0:
			open = append(open, check+" ("+strings.Join(why, "; ")+")")
		case len(seen) == 0:
			open = append(open, check+" (not looked at)")
		default:
			r.Checks = append(r.Checks, check)
		}
	}
	r.Success = len(open) == 0
	if !r.Success {
		r.Message = fmt.Sprintf("not proven: %s", strings.Join(open, ", "))
	}
	return nil
}
