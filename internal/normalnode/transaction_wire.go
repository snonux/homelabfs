package normalnode

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// transaction takes the transaction kinds (r15), which arrive only on a session
// that negotiated them. A has no transaction service, so it refuses each ask by
// name; the session goes on. The refusal does not say Rejected: an earlier
// lifetime of A may have decided the transaction. An answer goes to Observe;
// nothing here asks.
func (s *SessionCarrier) transaction(ctx context.Context, l carrierLink, c record.NormalControl) error {
	ask, kind, ok := record.TransactionAsk(c.Payload)
	if !ok {
		if s.observe != nil {
			s.observe(c)
		}
		return nil
	}
	return s.controlTo(ctx, l.launch, record.TransactionRefusal{Ask: ask, Kind: kind, Reason: record.TransactionNoService})
}
