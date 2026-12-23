package vmproc

import (
	"errors"
	"testing"
	"time"
)

// recorded is what a real host showed on 2026-12-23: FreeBSD 15.1-RELEASE-p2 on amd64,
// vm-bhyve, one VM named rocky. ps showed three processes with a title of bhyve's and
// the same start second. The other two are most likely the Casper helpers of the same
// bhyve. PIDs, users and the parts of the second were not recorded and are invented.
func recorded() (*machine, *Observer) {
	m, o := newMachine()
	m.end(500)
	m.run(700, 70*time.Second+100*time.Microsecond, "bhyve: rocky\x00")
	m.run(701, 70*time.Second+200*time.Microsecond, "bhyve: system.pwd\x00")
	m.run(702, 70*time.Second+300*time.Microsecond, "bhyve: system.grp\x00")
	return m, o
}

// TestRecordedHelpers: the helpers are neither the VM nor a doubt, whichever of them
// ends first.
func TestRecordedHelpers(t *testing.T) {
	m, o := recorded()
	first := must(t, o)
	if l, err := parseLaunch(first); err != nil || l.pid != 700 {
		t.Fatal(first, err)
	}
	wantEnded(t, o, first, false)

	// The helpers end first: the VM still runs.
	m.end(701)
	if must(t, o) != first {
		t.Fatal("another launch without one helper")
	}
	m.end(702)
	if must(t, o) != first {
		t.Fatal("another launch without the helpers")
	}
	wantEnded(t, o, first, false)

	// The VM ends first: it is over, although its helpers live on for a moment, and
	// they are not taken for it.
	m, o = recorded()
	m.end(700)
	wantEnded(t, o, first, true)
	if _, err := o.Current(t.Context()); !errors.Is(err, ErrNone) {
		t.Fatal(err)
	}
	// It starts again beside the old helpers, with helpers of its own.
	m.run(710, 75*time.Second, "bhyve: rocky\x00")
	m.run(711, 75*time.Second+time.Microsecond, "bhyve: system.pwd\x00")
	second := must(t, o)
	if l, err := parseLaunch(second); err != nil || l.pid != 710 || second == first {
		t.Fatal(second, err)
	}
	wantEnded(t, o, first, true)
	wantEnded(t, o, second, false)
	// A helper gets the old PID.
	m.run(700, 76*time.Second, "bhyve: system.grp\x00")
	wantEnded(t, o, first, true)

	// Between its fork and its own title a helper looks like a second rocky, or names no
	// VM. That is refused, and passes.
	for _, title := range []string{"bhyve: rocky\x00", ""} {
		m, o = recorded()
		m.titles[702] = title
		if _, err := o.Current(t.Context()); !errors.Is(err, ErrUnclear) {
			t.Fatalf("%q: %v", title, err)
		}
		wantEnded(t, o, first, false)
	}
}

// TestHelperNamesAreRefused: guest_vm must not name a helper. Its end is no VM's.
func TestHelperNamesAreRefused(t *testing.T) {
	for _, vm := range []string{"system.pwd", "system.grp", "system.net", "zygote", "casper"} {
		if _, err := New(vm); err == nil || errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v", vm, err)
		}
	}
	if _, err := New("system1"); err != nil && !errors.Is(err, ErrUnsupported) {
		t.Error(err)
	}
}

// TestLaunchOfAnotherVM (review 1 of xb5, B1): a launch says of which VM it is, and an
// observer of another one says nothing about it.
func TestLaunchOfAnotherVM(t *testing.T) {
	m, rocky := newMachine()
	other := &Observer{vm: "other", sys: m}
	name := must(t, other)
	if rocky.Mine(name) || !other.Mine(name) || !rocky.Mine(must(t, rocky)) || rocky.Mine("x") {
		t.Fatal("whose launch:", name)
	}
	m.end(500)
	wantUnclear(t, "a launch of other", rocky, name)
	wantEnded(t, other, name, true)
	wantEnded(t, rocky, must(t, rocky), false)
}

// TestKnownDefaultUUIDs (N4): many machines share these, so they do not tell a copy of
// the records on another host from a reboot of this one. With any other equal UUID that
// cannot be seen: the operator compares the hosts.
func TestKnownDefaultUUIDs(t *testing.T) {
	for _, uuid := range []string{"00000000-0000-0000-0000-000000000000", "03000200-0400-0500-0006-000700080009", "ffffffff-ffff-ffff-ffff-ffffffffffff", "4c4c4544-0000-2010-8020-80c04f202020"} {
		m, o := newMachine()
		m.uuid = uuid
		if _, err := o.Current(t.Context()); !errors.Is(err, ErrUnclear) {
			t.Error(uuid, err)
		}
	}
}

// TestIdentity: what keeps PID and start keeps the launch, whatever it is called, and a
// new process in the same second is another one.
func TestIdentity(t *testing.T) {
	m, o := newMachine()
	name := must(t, o)
	p := m.procs[700]
	p.comm = "renamed" // exec of another image, or a renamed process
	m.procs[700] = p
	wantEnded(t, o, name, false)
	m.titles[700] = "bhyve: rocky2"
	wantEnded(t, o, name, false)
	m.end(700)
	m.run(700, 70*time.Second+time.Microsecond, "bhyve: rocky\x00")
	wantEnded(t, o, name, true)
	if must(t, o) == name {
		t.Error("same name")
	}
	// A launch from a descriptor has the program name "4". It is not looked at: beside
	// the VM it is no second process, and alone it is none.
	want := must(t, o)
	m.procs[900] = process{pid: 900, started: 80 * time.Second, comm: "4"}
	m.titles[900] = "4: rocky\x00"
	if got := must(t, o); got != want {
		t.Error(got)
	}
	m.end(700)
	if _, err := o.Current(t.Context()); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
}
