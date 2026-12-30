package approvals_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/approvals"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

func id(b byte) (u record.UUID) {
	for i := range u {
		u[i] = b
	}
	u[6], u[8] = 0x40|b&0x0f, 0x80|b&0x3f
	return u
}

var target = codec.Target{VM: id(1), Launch: codec.NodeLaunch{Node: id(2), Incarnation: id(3), Launch: id(4)}}

// desk is a directory of approvals, and the order of attempt 8 for target.
type desk struct {
	*testing.T
	dir    string
	orders *approvals.Orders
	order  exclusion.Order
}

func newDesk(t *testing.T) *desk {
	dir := filepath.Join(t.TempDir(), "approval")
	o, err := approvals.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &desk{T: t, dir: dir, orders: o, order: exclusion.Order{Attempt: id(8), Run: id(9), Target: target}}
}

func approval(n int) approvals.Approval {
	return approvals.Approval{Version: 1, Attempt: id(8).String(), Number: n, Run: id(9).String(), PlanSHA256: strings.Repeat("ab", 32), Target: approvals.TargetOf(target)}
}

func (d *desk) writes(name string, a any) {
	d.Helper()
	raw, ok := a.([]byte)
	if !ok {
		raw, _ = json.Marshal(a)
	}
	if err := os.WriteFile(filepath.Join(d.dir, name), raw, 0o600); err != nil {
		d.Fatal(err)
	}
}

func name(n int) string { return fmt.Sprintf("%s-%d", id(8), n) }

// stops wants an authorization, waits the wait for a person who writes file.
func (d *desk) stops(earlier ...record.Artifact) record.Artifact {
	d.Helper()
	plan, a, err := d.orders.Stop(d.Context(), d.order, earlier)
	if err != nil || plan[0] != 0xab || a.Kind == 0 || a.Length == 0 || a.SHA256 == (record.Hash{}) || a.ID == (record.UUID{}) {
		d.Fatalf("Stop = %x, %+v, %v", plan, a, err)
	}
	if w := d.orders.Wanted(); w != nil {
		d.Fatalf("still wanted: %+v", w)
	}
	return a
}

func (d *desk) waits(file, why string, earlier ...record.Artifact) {
	d.Helper()
	_, _, err := d.orders.Stop(d.Context(), d.order, earlier)
	if got := takeover.WaitReason(err); got != "approval:"+d.order.Target.Launch.Node.String() {
		d.Fatalf("Stop waits for %q (%v)", got, err)
	}
	w := d.orders.Wanted()
	if w == nil || w.File != file || w.Target != d.order.Target || w.Attempt != d.order.Attempt || !w.Stop || !strings.Contains(w.Refused, why) || (why == "") != (w.Refused == "") {
		d.Fatalf("wanted = %+v, want file %s because of %q", w, file, why)
	}
}

// Without a file the attempt waits by name, for the question too, and says what has to be written. With it both go on.
func TestAStopWaitsForItsFile(t *testing.T) {
	d := newDesk(t)
	if _, err := d.orders.Run(t.Context(), id(8), target); takeover.WaitReason(err) != "approval:"+id(2).String() {
		t.Fatalf("Run = %v", err)
	}
	if w := d.orders.Wanted(); w == nil || w.Stop || w.File != name(1) || w.Target != target {
		t.Fatalf("wanted = %+v", w)
	}
	d.waits(name(1), "")
	d.writes(name(1), approval(1))
	if run, err := d.orders.Run(t.Context(), id(8), target); err != nil || run != id(9) {
		t.Fatalf("Run = %v, %v", run, err)
	}
	d.stops()
}

// A number counts once, also if its file was written anew: a stop after one that ended UNKNOWN needs a higher one.
func TestAnApprovalCountsOnce(t *testing.T) {
	d := newDesk(t)
	d.writes(name(1), approval(1))
	first := d.stops()
	d.waits(name(2), "", first)
	again := approval(1)
	again.PlanSHA256 = strings.Repeat("ac", 32)
	d.writes(name(1), again)
	d.waits(name(2), "", first)
	d.writes(name(2), approval(1)) // a copy of the used one
	d.waits(name(3), "copy", first)
	d.writes(name(2), approval(2))
	if second := d.stops(first); second.ID == first.ID || second.SHA256 == first.SHA256 {
		t.Fatalf("the authorization of the first stop came again: %+v", second)
	}
	if err := os.Remove(filepath.Join(d.dir, name(1))); err != nil {
		t.Fatal(err)
	}
	d.stops(first)
}

// What is not for exactly this attempt, run and launch approves nothing, and the wait says why.
func TestAnApprovalIsForOneLaunch(t *testing.T) {
	for why, change := range map[string]func(*approvals.Approval){
		"version 2":   func(a *approvals.Approval) { a.Version = 2 },
		"for attempt": func(a *approvals.Approval) { a.Attempt = id(7).String() },
		"number 2":    func(a *approvals.Approval) { a.Number = 2 },
		"for launch":  func(a *approvals.Approval) { a.Target.Launch = id(5).String() },
		"of VM":       func(a *approvals.Approval) { a.Target.VM = id(5).String() },
		"it is for":   func(a *approvals.Approval) { a.Target.Node = id(5).String() },
		"is for":      func(a *approvals.Approval) { a.Target.Incarnation = id(5).String() },
		"for run":     func(a *approvals.Approval) { a.Run = id(5).String() },
		"UUID":        func(a *approvals.Approval) { a.Target.VM = "" },
		"plan_sha256": func(a *approvals.Approval) { a.PlanSHA256 = "ab" },
		"zeros":       func(a *approvals.Approval) { a.PlanSHA256 = strings.Repeat("0", 64) },
	} {
		t.Run(why, func(t *testing.T) {
			d, a := newDesk(t), approval(1)
			change(&a)
			d.writes(name(1), a)
			d.waits(name(2), why)
			d.writes(name(2), approval(2))
			d.stops()
		})
	}
}

// Only a strict file that nobody else could write counts. A file under another name is none.
func TestAnApprovalIsAStrictPrivateFile(t *testing.T) {
	good, _ := json.Marshal(approval(1))
	for what, raw := range map[string][]byte{
		"unknown": []byte(strings.Replace(string(good), "{", `{"force":true,`, 1)),
		"twice":   []byte(strings.Replace(string(good), "{", `{"version":1,`, 1)),
		"more":    append(append([]byte{}, good...), "{}"...),
		"missing": []byte(strings.Replace(string(good), `"number":1,`, "", 1)),
	} {
		d := newDesk(t)
		d.writes(name(1), raw)
		if _, _, err := d.orders.Stop(t.Context(), d.order, nil); takeover.WaitReason(err) == "" {
			t.Errorf("%s: %v", what, err)
		}
	}
	d := newDesk(t)
	for _, other := range []string{name(1) + ".tmp", id(8).String() + "-01", id(8).String() + "-0", id(8).String() + "-+1", id(7).String() + "-1"} {
		d.writes(other, approval(1))
	}
	d.waits(name(1), "")
	d.writes("elsewhere", approval(1))
	if err := os.Symlink("elsewhere", filepath.Join(d.dir, name(1))); err != nil {
		t.Fatal(err)
	}
	d.waits(name(2), "symbolic links")
	d.writes(name(2), approval(2))
	if err := os.Chmod(filepath.Join(d.dir, name(2)), 0o620); err != nil {
		t.Fatal(err)
	}
	d.waits(name(3), "nobody else can write")
	if err := os.Chmod(d.dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.orders.Stop(t.Context(), d.order, nil); err == nil || takeover.WaitReason(err) != "" {
		t.Fatalf("a directory that others can read: %v", err)
	}
	if _, err := approvals.Open(d.dir); err == nil {
		t.Fatal("opened a directory that others can read")
	}
}
