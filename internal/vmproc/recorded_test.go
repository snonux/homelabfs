package vmproc

import (
	"errors"
	"testing"
	"time"
)

// recorded is what a real host showed on 2026-12-23: FreeBSD 15.1-RELEASE-p2 on amd64,
// vm-bhyve, one VM named rocky. Three processes have a title of bhyve's and the same
// start second (ps adds the program name in brackets behind the title):
//
//	  PID  PPID  UID  RUID  JID  STATE  COMM   TITLE
//	49179 48799    0     0    0  SC     bhyve  bhyve: rocky
//	49202     1    0     0    0  Is     bhyve  bhyve: system.pwd
//	49203     1    0     0    0  Is     bhyve  bhyve: system.grp
//
// So nothing but the title tells the helpers from the VM here: they have the same
// program name and users, and init is their parent. The saved user, the exact bytes of
// the titles and the parts of the start second were not recorded.
func recorded() (*machine, *Observer) {
	m, o := newMachine()
	m.end(500)
	m.end(700)
	m.run(vmPID, 70*time.Second+100*time.Microsecond, "bhyve: rocky\x00")
	m.run(pwdPID, 70*time.Second+200*time.Microsecond, "bhyve: system.pwd\x00")
	m.run(grpPID, 70*time.Second+300*time.Microsecond, "bhyve: system.grp\x00")
	return m, o
}

const vmPID, pwdPID, grpPID = 49179, 49202, 49203

// TestRecordedHelpers: the helpers are neither the VM nor a doubt, whichever of them
// ends first.
func TestRecordedHelpers(t *testing.T) {
	m, o := recorded()
	first := must(t, o)
	if l, err := parseLaunch(first); err != nil || l.pid != vmPID {
		t.Fatal(first, err)
	}
	wantEnded(t, o, first, false)

	// The helpers end first: the VM still runs.
	m.end(pwdPID)
	if must(t, o) != first {
		t.Fatal("another launch without one helper")
	}
	m.end(grpPID)
	if must(t, o) != first {
		t.Fatal("another launch without the helpers")
	}
	wantEnded(t, o, first, false)

	// The VM ends first: it is over, although its helpers live on for a moment, and
	// they are not taken for it.
	m, o = recorded()
	m.end(vmPID)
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
	m.run(vmPID, 76*time.Second, "bhyve: system.grp\x00")
	wantEnded(t, o, first, true)

	// Between its fork and its own title a helper looks like a second rocky, or names no
	// VM. That is refused, and passes.
	for _, title := range []string{"bhyve: rocky\x00", ""} {
		m, o = recorded()
		m.titles[grpPID] = title
		if _, err := o.Current(t.Context()); !errors.Is(err, ErrUnclear) {
			t.Fatalf("%q: %v", title, err)
		}
		wantEnded(t, o, first, false)
	}
}

// TestHelperGenerations: each run of the VM leaves its helpers behind. The launch is
// always the VM's own.
func TestHelperGenerations(t *testing.T) {
	m, o := recorded()
	first := must(t, o)
	m.end(vmPID)
	for i := range 5 {
		start := time.Duration(80+i) * time.Second
		m.run(710+10*i, start, "bhyve: rocky\x00")
		m.run(711+10*i, start+1000, "bhyve: system.pwd\x00")
		m.run(712+10*i, start+2000, "bhyve: system.grp\x00")
		now := must(t, o)
		wantEnded(t, o, first, true)
		wantEnded(t, o, now, false)
		m.end(710 + 10*i)
		wantEnded(t, o, now, true)
		if _, err := o.Current(t.Context()); !errors.Is(err, ErrNone) {
			t.Fatal(err)
		}
	}
	// A helper that keeps the VM's title for good does not keep the VM's launch alive.
	m, o = recorded()
	m.titles[grpPID] = "bhyve: rocky\x00"
	wantEnded(t, o, first, false)
	m.end(vmPID)
	wantEnded(t, o, first, true)
}

// TestLaunchWithoutVM: the format before review 1 did not name the VM.
func TestLaunchWithoutVM(t *testing.T) {
	_, o := newMachine()
	old := "bhyve/1 8a6c2f10-2222-4333-8444-555555555555 01000000000000000000000000000000 1000000000 700 70000000000"
	if o.Mine(old) {
		t.Error("counted")
	}
	wantUnclear(t, "old format", o, old)
}

// TestHelperNamesAreRefused: guest_vm must not name a helper. Its end is no VM's.
func TestHelperNamesAreRefused(t *testing.T) {
	for _, vm := range []string{"system.pwd", "system.grp", "system.net", "zygote", "casper"} {
		if _, err := New(vm, testClient); err == nil || errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v", vm, err)
		}
	}
	if _, err := New("system1", testClient); err != nil && !errors.Is(err, ErrUnsupported) {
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
	for _, uuid := range []string{
		// /etc/rc.d/hostid of FreeBSD 15.1-RELEASE-p2.
		"00020003-0004-0005-0006-000700080009",
		"03000200-0400-0500-0006-000700080009",
		"07090201-0103-0301-0807-060504030201",
		"11111111-1111-1111-1111-111111111111",
		"11111111-2222-3333-4444-555555555555",
		"12345678-1234-5678-90ab-cddeefaabbcc",
		"4c4c4544-0000-2010-8020-80c04f202020",
		"58585858-5858-5858-5858-585858585858",
		"890e2d14-cacd-45d1-ae66-bc80e8bfeb0f",
		"8e275844-178f-44a8-aceb-a7d7e5178c63",
		"dc698397-fa54-4cf2-82c8-b1b5307a6a7f",
		"fefefefe-fefe-fefe-fefe-fefefefefefe",
		// Its pattern *-ffff-ffff-ffff-ffffffffffff, and one byte repeated.
		"ffffffff-ffff-ffff-ffff-ffffffffffff",
		"12345678-ffff-ffff-ffff-ffffffffffff",
		"00000000-0000-0000-0000-000000000000",
		"abababab-abab-abab-abab-abababababab",
	} {
		m, o := newMachine()
		m.uuid = uuid
		if _, err := o.Current(t.Context()); !errors.Is(err, ErrUnclear) {
			t.Error(uuid, err)
		}
	}
	for _, uuid := range []string{"abababab-abab-abab-abab-ababababacab", "12345678-ffff-ffff-ffff-fffffffffffe"} {
		if err := (host{uuid: uuid, boot: [16]byte{1}}).check(); err != nil {
			t.Error(err)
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
