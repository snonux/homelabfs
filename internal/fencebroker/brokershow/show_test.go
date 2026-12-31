package brokershow

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The tests over real stores are in internal/fencebroker (show_test.go, show_attack_test.go), beside the broker
// that makes them. Here is what needs none.

// What read says decides the status, and an error that is none of them comes out as it is, with nothing printed.
func TestStatusOfARefusedRead(t *testing.T) {
	t.Parallel()
	other := errors.New("no such store")
	for _, c := range []struct {
		err, want error
		say       string
	}{
		{fmt.Errorf("%w: x: %w", fencebroker.ErrIncident, fencebroker.ErrCopyDiffers), StatusCopy, "INCIDENT"},
		{fencebroker.ErrIncident, StatusRecords, "FAIL"},
		{fencebroker.ErrCorrupt, StatusRecords, "FAIL"},
		{fencebroker.ErrNewer, StatusRecords, "FAIL"},
		{other, other, ""},
	} {
		var out bytes.Buffer
		err := Show(&out, func() (fencebroker.Reader, error) { return nil, c.err }, time.Now, nil)
		if !errors.Is(err, c.want) || !strings.Contains(out.String(), c.say) || (c.say == "") != (out.Len() == 0) || c.say != "" && !strings.Contains(out.String(), "store-check") {
			t.Errorf("%v: %v\n%s", c.err, err, &out)
		}
	}
}

// Each kind of open operation has its own words, and says whether a run would start.
func TestWordsOfAnOperation(t *testing.T) {
	t.Parallel()
	const starts, refuses = "would start, if", "would refuse to start"
	op := func(change func(*fencebroker.OpenOperation)) fencebroker.OpenOperation {
		o := fencebroker.OpenOperation{Request: sha256.Sum256(nil), Run: record.UUID{2}, Step: fencebroker.StepStopping, Started: time.Unix(1_800_000_000, 0)}
		change(&o)
		return o
	}
	for name, c := range map[string]struct {
		op       fencebroker.OpenOperation
		damaged  bool
		say, run string
	}{
		"not over":       {op(func(*fencebroker.OpenOperation) {}), false, "waits for the rest of its time", starts},
		"over":           {op(func(o *fencebroker.OpenOperation) { o.Over = true }), false, "ends it UNKNOWN at once", starts},
		"no state":       {op(func(o *fencebroker.OpenOperation) { o.Step, o.Started = 0, time.Time{} }), false, "stores its start", starts},
		"exit":           {op(func(o *fencebroker.OpenOperation) { o.Exit = true }), false, "needs an Authorizer", refuses},
		"exit, over":     {op(func(o *fencebroker.OpenOperation) { o.Exit, o.Over = true, true }), false, "needs an Authorizer", refuses},
		"proof":          {op(func(o *fencebroker.OpenOperation) { o.Exit, o.Proof = true, true }), false, "only the last step is missing", starts},
		"other list":     {op(func(o *fencebroker.OpenOperation) { o.Exit, o.Proof, o.Other = true, true, "allowlist" }), false, "put the old allowlist back", refuses},
		"other policy":   {op(func(o *fencebroker.OpenOperation) { o.Over, o.Other = true, "policy" }), false, "end it with the build that accepted it", refuses},
		"other both":     {op(func(o *fencebroker.OpenOperation) { o.Exit, o.Other = true, fencebroker.OtherBoth }), false, "allowlist back\n            it was accepted under ANOTHER policy", refuses},
		"records failed": {op(func(o *fencebroker.OpenOperation) { o.Exit, o.Proof = true, true }), true, "no run can end it", refuses},
	} {
		var out bytes.Buffer
		r := &report{out: &out}
		r.operation("guest", c.op, c.damaged)
		refused := map[record.UUID]bool{}
		if c.damaged {
			refused[c.op.Target.VM] = true
		}
		r.start(false, refused, []fencebroker.OpenOperation{c.op})
		if r.err != nil || !strings.Contains(out.String(), c.say) || !strings.Contains(out.String(), c.run) {
			t.Errorf("%s: %v\n%s", name, r.err, &out)
		}
	}
}
