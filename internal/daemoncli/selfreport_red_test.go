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
	first := r.fs.Load().at
	time.Sleep(50 * fsPeriod)
	if r.fs.Load().at.Equal(first) {
		t.Errorf("the file system was not asked again in %s, though it should be every %s", time.Since(first), fsPeriod)
	}
}
