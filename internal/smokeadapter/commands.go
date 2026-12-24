package smokeadapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// systems is what uname -s prints on each machine.
var systems = map[Machine]string{Guest: "Linux\n", Host: "FreeBSD\n"}

// CheckSystem connects and compares the machine's operating system with its role,
// so that two swapped endpoints are noticed. It changes nothing.
func (t *Transport) CheckSystem(ctx context.Context, m Machine) error {
	r, err := t.run(ctx, m, command{name: "system", line: "uname -s", ends: []int{0}}, nil)
	if err != nil {
		return err
	}
	if string(r.Stdout) != systems[m] {
		return refused("the %s says that it is %q", m, r.Stdout)
	}
	return nil
}

// probeRefused is the loader's status for a probe that did not arrive as pinned.
const probeRefused = 97

// loader runs the probe from stdin without a file in the guest: it reads as many
// bytes as it was told, compares their SHA-256 and runs exactly those; the request
// follows them. It stands in single quotes for the login shell, so it contains no
// quote of that kind, backslash, exclamation mark or line break (csh).
const loader = `import sys,hashlib;d,n=sys.argv[1:3];b=sys.stdin.buffer.read(int(n));` +
	`hashlib.sha256(b).hexdigest()==d or sys.exit(97);` +
	`exec(compile(b,"smoke-probe.py","exec"),{"__name__":"__main__"})`

// probeOperations are the steps that the guest probe knows. Only L01 writes nothing.
var probeOperations = []string{"L01", "L02", "L03", "L04", "L05", "L06", "L09"}

// RunProbe runs the plan's probe in the guest for the request's step. rootFileID is
// the inode number that the daemon gives its export's root. A nil error means that
// the probe ended and left no process: with status 0 it passed, with 10 it failed.
func (t *Transport) RunProbe(ctx context.Context, rootFileID uint64) (Result, error) {
	if rootFileID == 0 || !slices.Contains(probeOperations, t.req.Operation) {
		return Result{}, refused("no probe for %s with root inode %d", t.req.Operation, rootFileID)
	}
	seconds, err := remoteSeconds(ctx)
	if err != nil {
		return Result{}, err
	}
	if seconds < 4 {
		return Result{}, refused("%d s are too short for the probe", seconds)
	}
	req := t.req
	req.RootFileID = rootFileID
	// The probe's alarm goes off 2 s before this, so before the remote limit.
	req.Step.TimeoutSeconds = min(req.Step.TimeoutSeconds, seconds-1)
	raw, err := json.Marshal(req)
	if err != nil {
		return Result{}, refused("%w", err)
	}
	sum := sha256.Sum256(t.probe)
	c := command{name: "probe", ends: []int{0, 10, probeRefused}, effects: t.req.Operation != "L01", proof: probeEnded,
		line: fmt.Sprintf("python3 -I -c '%s' %s %d", loader, hex.EncodeToString(sum[:]), len(t.probe))}
	r, err := t.run(ctx, Guest, c, slices.Concat(t.probe, raw))
	if err != nil {
		return r, err
	}
	if r.Exit == probeRefused {
		return r, refused("the probe did not arrive as pinned and did not run")
	}
	return r, nil
}

// probeEnded accepts a probe that never began, or one whose report says itself that
// no child is left. The status alone could be another program's.
func probeEnded(r Result) error {
	if r.Exit == probeRefused {
		return nil
	}
	var report struct {
		Probe     string `json:"probe"`
		Uncertain *[]int `json:"uncertain_children"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(r.Stdout), &report); err != nil {
		return fmt.Errorf("it ended with status %d and without a report: %w", r.Exit, err)
	}
	if report.Probe != labrunner.SmokeProbe || report.Uncertain == nil || len(*report.Uncertain) != 0 {
		return errors.New("its report does not say that all its processes ended")
	}
	return nil
}
