package participant

import "context"

// The tests of the steps ask a Node without a Door. No other package can.

func NewNode(cfg Config) (*Node, error) { return newNode(cfg) }

func (n *Node) Handle(ctx context.Context, r Request) (Response, error) { return n.handle(ctx, r) }
