package fsservice

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// An offered base without a 5c checkpoint is refused: until item 5 the refusal
// of a base below the recovered generation stays, and an image from elsewhere
// is not taken on trust (part 10, item 4).
func TestAnOfferedBaseWithoutAMixedCheckpointIsRefused(t *testing.T) {
	f := openTx(t, nil, nil)
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	in.Offered = in.Images
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("offered without a checkpoint: %v", err)
	}
}

// A 3.0 checkpoint is no recovery base: Recover refuses it by name before a
// successor is built.
func TestRecoverTransactionsRefusesACheckpointBefore5c(t *testing.T) {
	f := openTx(t, nil, nil)
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	in.Evidence.Checkpoint = &record.MixedClosureCheckpoint{}
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("a checkpoint before 5c: %v", err)
	}
}
