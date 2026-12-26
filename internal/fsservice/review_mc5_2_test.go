package fsservice

import (
	"bytes"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestReviewFailedCommitIsTold (review of mc5, slice 2): the committer runs beside the worker.
// If its sync of the data fails, the store serves nothing any more. A daemon that is killed
// before the next command must have told that, or the one automatic restart follows.
func TestReviewFailedCommitIsTold(t *testing.T) {
	eachTrim(t, func(t *testing.T, trim bool) {
		l := flooredVolume(t, trim, func(*Config) {})
		f := l.f.killed(trim)
		data, said := f.breakable(), &told{}
		f.start()
		said.tellTo(f.service)
		h, code := openFile(f, "kept")
		if code != fsapi.OK {
			t.Fatal(code)
		}
		// The commit runs concurrently with the final authority check. If
		// it fails first the write itself can return UNAVAILABLE. Exercise
		// the stricter case here: the caller already saw a successful write.
		f.service.applied.Store.WaitTrimmed()
		var fault error = syscall.EIO
		data.fail.Store(&fault)
		for i := range 200 {
			reply := make(chan struct{})
			data.afterReply.Store(&reply)
			r := f.try(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: bytes.Repeat([]byte{byte(i)}, largeWrite)})
			close(reply)
			if r.Code != fsapi.OK {
				t.Fatalf("fixture: write %d met the failure first: %v", i, r.Code)
			}
			f.service.applied.Store.WaitTrimmed() // the committer is idle, and so is the guest
			if data.replyTimeout.Load() {
				t.Fatal("the write waited for the failing sync instead of replying")
			}
			if _, err := f.service.applied.Store.Stat(t.Context(), f.c.Storage.Root); err == nil {
				continue
			}
			said.mu.Lock()
			reasons := len(said.reasons)
			said.mu.Unlock()
			if reasons == 0 {
				t.Errorf("after write %d the store serves nothing, the service is %v, and nothing was told", i, f.service.State())
			}
			said.want(t, "store-stopped")
			r = f.try(fsapi.Command{Operation: fsapi.Read, Handle: h, Size: 1})
			if r.Code != fsapi.Unavailable {
				t.Errorf("after failed commit: read %v", r.Code)
			}
			said.mu.Lock()
			t.Logf("the next command: %v, service %v, told %q", r.Code, f.service.State(), said.reasons)
			said.mu.Unlock()
			return
		}
		t.Fatal("fixture: no commit failed")
	})
}
