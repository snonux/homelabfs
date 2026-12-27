package fsservice

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// RecoverArchivedTransactions is RecoverTransactions with all archive
// artifacts supplied by one open store. The caller still chooses the mixed
// checkpoint and provides the independent sealed witnesses. Neither a
// successful read nor a successful recovery authorizes a trim.
func RecoverArchivedTransactions(ctx context.Context, in TransactionRecovery, store *closurestore.Store) (*TransactionHistory, error) {
	if store == nil || in.Evidence.Checkpoint == nil || in.Evidence.Archives != nil {
		return nil, fmt.Errorf("%w: expected one store, a mixed checkpoint and no separate archive bytes", fsapi.Invalid)
	}
	data, err := store.ReadMixedArchives(ctx, *in.Evidence.Checkpoint)
	if err != nil {
		code := fsapi.Unavailable
		switch {
		case errors.Is(err, closurestore.ErrCorrupt):
			code = fsapi.Stale
		case errors.Is(err, closurestore.ErrRefused):
			code = fsapi.Unsupported
		}
		return nil, fmt.Errorf("%w: read mixed archives: %w", code, err)
	}
	in.Evidence.Archives = data
	return RecoverTransactions(ctx, in)
}
