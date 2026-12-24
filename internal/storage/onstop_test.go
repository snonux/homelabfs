package storage

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// TestOnStop: a store that stops for good says so while it still serves, whoever met the
// failure: the committer, which nobody waits for, or a reader. Told late, it says so at once.
func TestOnStop(t *testing.T) {
	spoil := func(f *fixture, bucket string, key []byte) {
		if err := f.store.idx.Update(func(w index.Writer) error { return w.Put(bucket, key, []byte("not a record")) }); err != nil {
			t.Error(err)
		}
	}
	for what, fail := range map[string]func(*fixture){
		"a commit that reads back different": func(f *fixture) {
			setHook(f.store, func(e string) {
				if e == "commit-meta" {
					spoil(f, index.Meta, index.StateKey)
				}
			})
			f.store.mu.Lock()
			job, err := f.store.startCommit(false)
			f.store.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			<-job.done // nobody else asks for its result
		},
		"an index read": func(f *fixture) {
			if err := f.store.flushLayer(t.Context(), false); err != nil {
				t.Fatal(err)
			}
			f.store.mu.Lock()
			defer f.store.mu.Unlock()
			_ = f.store.cat.fail(errors.New("synthetic"))
		},
	} {
		f := fixtureFor(t, "simulator")
		metadataOps(f, 0, 3)
		var told []error
		f.store.OnStop(func(err error) {
			if !f.store.ready || f.store.cat.err != nil {
				t.Error(what, "is told too late")
			}
			told = append(told, err)
		})
		fail(f)
		if len(told) != 1 || !errors.Is(told[0], fsapi.IO) {
			t.Errorf("%s: told %v", what, told)
		}
		var late []error
		f.store.OnStop(func(err error) { late = append(late, err) })
		if !slices.Equal(late, told) {
			t.Errorf("%s: told late %v", what, late)
		}
	}
}
