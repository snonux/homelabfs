package participant

import (
	"context"
	"math"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The tests of the steps ask a Node without a Door, whoever asks. No other package can.

func NewNode(cfg Config) (*Node, error) {
	if cfg.Revision == nil { // no promise of a test is above it unless the test says so
		cfg.Revision = func() uint64 { return math.MaxUint64 }
	}
	return newNode(cfg)
}

func (n *Node) Handle(ctx context.Context, r Request) (Response, error) {
	return n.handle(ctx, r, func(context.Context, map[record.Hash]Closure) error { return nil })
}
