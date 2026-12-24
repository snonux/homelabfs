package smokeadapter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// adapter answers requests. Tests replace its two fields.
type adapter struct {
	ssh    string
	stage1 func(labrunner.Plan) error
}

// Serve answers the one request on in with one receipt on out. Only preflight and L01
// are built, and both only read; every other valid request gets a terminal failure and
// nothing is sent. An invalid request, and a remote command whose end is unknown, get
// no receipt but an error.
func Serve(in io.Reader, out io.Writer) error {
	req, err := labrunner.ReadSmokeRequest(in)
	if err != nil {
		return err
	}
	// The driver kills the adapter at the step's deadline; end before that.
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(req.Step.TimeoutSeconds)*time.Second-2*time.Second)
	defer cancel()
	receipt, err := adapter{ssh: sshProgram, stage1: labrunner.Plan.VerifyStage1}.handle(ctx, req)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(receipt)
}

func (a adapter) handle(ctx context.Context, req labrunner.SmokeRequest) (labrunner.SmokeReceipt, error) {
	f := findings{observed: map[string]map[string]any{}, missing: map[string][]string{}}
	receipt := labrunner.RefusedSmokeReceipt(req, "")
	var err error
	switch req.Operation {
	case "preflight":
		err = a.preflight(ctx, req, f)
	case "L01":
		err = a.inventory(ctx, req, f, &receipt)
	default:
		receipt.Message = req.Operation + " is not built (cw3, docs/Live-smoke-runner.md); nothing was sent"
		return receipt, nil
	}
	if err != nil {
		return labrunner.SmokeReceipt{}, err
	}
	return receipt, f.fill(req, &receipt)
}

// findings collects what was seen for each check of an operation, by machine or
// volume, and why a check is not proven.
type findings struct {
	observed map[string]map[string]any
	missing  map[string][]string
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

func (f findings) lacks(check, why string) { f.missing[check] = append(f.missing[check], why) }

// fill writes the findings into the receipt. It succeeds only if every check of the
// operation was seen and nothing speaks against it.
func (f findings) fill(req labrunner.SmokeRequest, r *labrunner.SmokeReceipt) error {
	r.Evidence = map[string]json.RawMessage{}
	var open []string
	for _, check := range labrunner.SmokeChecks(req) {
		seen := f.observed[check]
		if len(seen) != 0 {
			raw, err := json.Marshal(seen)
			if err != nil {
				return err
			}
			r.Evidence[check] = raw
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
