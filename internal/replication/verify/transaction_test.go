package verify_test

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
)

type phases []logicalview.Phase

func (p *phases) Check(_ context.Context, c logicalview.Check) error {
	*p = append(*p, c.Phase)
	return nil
}

// Off by default: without the option the phase goes to the delegate, or is
// refused, as every phase this package does not know.
func TestTransactionPhaseIsOffByDefault(t *testing.T) {
	a, _ := authority(t)
	check := logicalview.Check{Phase: logicalview.TransactionPublished, Authority: a}
	var delegate phases
	v, err := verify.New(verify.Config{Authority: a, Frames: verify.FrameMap{}, Delegate: &delegate})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Check(t.Context(), check); err != nil || len(delegate) != 1 {
		t.Fatalf("delegate got %v: %v", delegate, err)
	}
	if v, err = verify.New(verify.Config{Authority: a, Frames: verify.FrameMap{}}); err != nil {
		t.Fatal(err)
	}
	if err := v.Check(t.Context(), check); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("without a delegate: %v", err)
	}
	if _, err := verify.New(verify.Config{Authority: a, Frames: verify.FrameMap{}, Transactions: &verify.Transactions{}}); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("the option without a chain: %v", err)
	}
}
