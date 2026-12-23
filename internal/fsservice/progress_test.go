package fsservice

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The operation age grows only while the worker is in an operation (task
// p15): an idle worker and one with a parked lock wait have none, however
// long that lasts.
func TestOperationAge(t *testing.T) {
	f := setup(t, "sim")
	f.c.Validation = nil
	p := &contractProtocol{entered: make(chan Proposal, 1), release: make(chan struct{})}
	f.c.Protocol, f.c.Permissions = p, allowPolicy()
	f.start()
	idle := func(when string) {
		t.Helper()
		// The reply is published just before the worker is done.
		for deadline := time.Now().Add(time.Minute); f.service.OperationAge() != 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: operation age %v", when, f.service.OperationAge())
			}
		}
	}
	idle("before any operation")
	r := fsapi.NewRequest(fsapi.Cred{UID: 123})
	if err := f.service.Dispatch(t.Context(), r, fsapi.Command{Operation: fsapi.Create, Mount: f.c.Storage.Volume, Parent: f.c.Storage.Root, Name: "file", Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true}, Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	<-p.entered
	first := f.service.OperationAge()
	time.Sleep(20 * time.Millisecond)
	if second := f.service.OperationAge(); first <= 0 || second < first+20*time.Millisecond {
		t.Fatalf("operation in progress: age %v, then %v", first, second)
	}
	close(p.release)
	a, err := r.Completion().Wait(t.Context())
	if err != nil || a.Code != fsapi.OK {
		t.Fatal(a.Code, err)
	}
	idle("after the operation")

	holder, waiter := owner(f, 1), owner(f, 2)
	f.ok(lockCommand(fsapi.TryLock, a.Handle, holder, fsapi.POSIXLock, fsapi.ExclusiveLock, 0, 1))
	c := lockCommand(fsapi.WaitLock, a.Handle, waiter, fsapi.POSIXLock, fsapi.ExclusiveLock, 0, 1)
	c.Lock.WaitID = uid(57000)
	pending := pendingLock(f, c)
	idle("with a parked lock wait")
	f.ok(lockCommand(fsapi.Unlock, a.Handle, holder, fsapi.POSIXLock, 0, 0, 1))
	awaitLock(t, pending, fsapi.OK)
}
