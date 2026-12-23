package vmproc

import (
	"testing"
	"time"
)

// TestReviewLaunchOfAnotherVM: a launch does not say of which VM it is.
func TestReviewLaunchOfAnotherVM(t *testing.T) {
	m, rocky := newMachine()
	wrong := &Observer{vm: "other", sys: m}
	name := must(t, wrong)
	t.Log(name)
	m.end(500)
	if over, err := rocky.Ended(t.Context(), name); over || err == nil {
		t.Error("FAULT: the observer of rocky says ended for a launch of other:", over, err)
	}
	wantEnded(t, rocky, must(t, rocky), false)
}

// TestReviewSameUUIDOtherHost: a second machine with the same UUID.
func TestReviewSameUUIDOtherHost(t *testing.T) {
	_, first := newMachine()
	name := must(t, first)
	m, second := newMachine()
	m.boot = [16]byte{7}
	over, err := second.Ended(t.Context(), name)
	t.Log("copied records on a host with an equal UUID: ended", over, err)
}

// TestReviewIdentity: what keeps the PID keeps the launch.
func TestReviewIdentity(t *testing.T) {
	m, o := newMachine()
	name := must(t, o)
	p := m.procs[700]
	p.comm = "renamed" // exec of another image, or a renamed process
	m.procs[700] = p
	wantEnded(t, o, name, false)
	m.titles[700] = "bhyve: rocky2"
	wantEnded(t, o, name, false)
	m.end(700)
	m.run(700, 70*time.Second+time.Microsecond, "bhyve: rocky\x00") // the same second
	wantEnded(t, o, name, true)
	if must(t, o) == name {
		t.Error("same name")
	}
	// A launch from a descriptor has comm "4": not seen as a second process.
	m.procs[900] = process{pid: 900, started: 80 * time.Second, comm: "4"}
	m.titles[900] = "4: rocky\x00"
	n, err := o.Current(t.Context())
	t.Log("with a descriptor launch beside it:", n, err)
	m.end(700)
	_, err = o.Current(t.Context())
	t.Log("with a descriptor launch alone:", err)
}
