package daemoncli

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// The look at a large volume takes long. The file system answers all that time and is said
// to be asked every 10 s, so its age must not grow with the look.
func TestALongLookDoesNotAgeTheFileSystem(t *testing.T) {
	fastDisk(t)
	ctx, cancel := context.WithCancel(context.Background())
	r := &selfReport{cancel: cancel, done: make(chan struct{})}
	looking := make(chan struct{})
	go r.askDisk(ctx, func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 2, Free: 1}, nil }, func(ctx context.Context) (diskUse, error) {
		close(looking)
		<-ctx.Done()
		return diskUse{}, errors.New("no look")
	})
	defer r.close()
	<-looking
	// The look may begin before the first question to the file system has its answer, and the next
	// one may be late. The look ends only with the test, so an age that hangs on it grows for ever.
	answer := func(what string, not time.Time) time.Time {
		t.Helper()
		for end := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
			if a := r.fs.Load(); a != nil && !a.at.Equal(not) {
				return a.at
			}
			if time.Now().After(end) {
				t.Fatalf("the file system was not asked %s beside the look, though it should be every %s", what, fsPeriod)
			}
		}
	}
	answer("again", answer("at all", time.Time{}))
}
