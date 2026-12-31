package cluster

import (
	"context"
	"crypto/sha256"
	"slices"
	"sync"
)

// Once loads a static file one single time and answers with that ever after, so that all of a daemon works with the same
// bytes and can say which they were (Sum). A load that fails is tried again.
type Once struct {
	File JSONFile

	mu     sync.Mutex
	loaded bool
	config Config
	sum    [sha256.Size]byte
}

var _ Loader = (*Once)(nil)

// Load implements Loader.
func (o *Once) Load(ctx context.Context) (Config, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	if !o.loaded {
		c, sum, err := o.File.LoadSum(ctx)
		if err != nil {
			return Config{}, err
		}
		o.loaded, o.config, o.sum = true, c, sum
	}
	c := o.config
	c.Nodes, c.Volumes = slices.Clone(c.Nodes), slices.Clone(c.Volumes)
	for i := range c.Nodes {
		c.Nodes[i].Addresses = slices.Clone(c.Nodes[i].Addresses)
	}
	for i := range c.Volumes {
		c.Volumes[i].Members = slices.Clone(c.Volumes[i].Members)
	}
	return c, nil
}

// Sum is the SHA-256 of the loaded file, false before it was loaded.
func (o *Once) Sum() ([sha256.Size]byte, bool) {
	if o == nil {
		return [sha256.Size]byte{}, false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.sum, o.loaded
}
