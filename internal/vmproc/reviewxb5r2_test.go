package vmproc

import (
	"errors"
	"testing"
	"time"
)

// TestReview2Helpers: several generations of helpers beside one VM, and helpers alone.
func TestReview2Helpers(t *testing.T) {
	m, o := recorded()
	first := must(t, o)
	m.end(700)
	for i := range 5 { // each generation leaves its helpers behind
		m.run(710+10*i, time.Duration(80+i)*time.Second, "bhyve: rocky\x00")
		m.run(711+10*i, time.Duration(80+i)*time.Second+1000, "bhyve: system.pwd\x00")
		m.run(712+10*i, time.Duration(80+i)*time.Second+2000, "bhyve: system.grp\x00")
		now := must(t, o)
		wantEnded(t, o, first, true)
		wantEnded(t, o, now, false)
		m.end(710 + 10*i)
		wantEnded(t, o, now, true)
		if _, err := o.Current(t.Context()); !errors.Is(err, ErrNone) {
			t.Fatal(err)
		}
	}
	// A helper that keeps the VM's title for good, and outlives it.
	m, o = recorded()
	m.titles[702] = "bhyve: rocky\x00"
	wantEnded(t, o, first, false)
	m.end(700)
	wantEnded(t, o, first, true)
	name, err := o.Current(t.Context())
	t.Log("only a helper with the VM's title is left:", name, err)
	m.run(710, 90*time.Second, "bhyve: rocky\x00")
	_, err = o.Current(t.Context())
	t.Log("a new VM beside it:", err)
}

// TestReview2UUIDs: defaults that FreeBSD's own hostid script rejects, from memory.
func TestReview2UUIDs(t *testing.T) {
	for _, uuid := range []string{"890e2d14-cacd-45d1-ae66-bc80e8bfeb0f", "8e275844-178f-44a8-aceb-a7d7e5178c63", "dc698397-fa54-4cf2-82c8-b1b5307a6a7f", "12345678-ffff-ffff-ffff-ffffffffffff"} {
		if err := (host{uuid: uuid, boot: [16]byte{1}}).check(); err == nil {
			t.Log("ACCEPTED:", uuid)
		}
	}
}

// TestReview2OldFormat: a launch without a VM, from the commit before.
func TestReview2OldFormat(t *testing.T) {
	_, o := newMachine()
	old := "bhyve/1 8a6c2f10-2222-4333-8444-555555555555 01000000000000000000000000000000 1000000000 700 70000000000"
	if o.Mine(old) {
		t.Error("counted")
	}
	wantUnclear(t, "old format", o, old)
}
