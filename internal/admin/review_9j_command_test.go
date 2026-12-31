package admin

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Close with a rename and a cancel under way: both end, both have their audit pair before Close returns, and a second cancel was busy.
func TestReview9jCloseWithBoth(t *testing.T) {
	in := make(chan string, 2)
	c, calls, a := transactConfig(t, func(ctx context.Context, r TransactionRequest) (Transaction, error) {
		in <- r.Do
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		return Transaction{Number: r.Number, State: TransactionUnknown, Reason: "undecided"}, nil
	})
	s, err := Listen(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	cancel := TransactionRequest{Volume: inspectVolume, Number: 4, Do: TransactCancel}
	said := make(chan error, 2)
	for _, r := range []TransactionRequest{renameRequest(), cancel} {
		go func() {
			got, err := CallTransaction(context.WithoutCancel(t.Context()), c.SocketPath, r)
			if err == nil && got.State != TransactionUnknown {
				t.Errorf("%+v", got)
			}
			said <- err
		}()
		<-in
	}
	for _, r := range []TransactionRequest{renameRequest(), cancel} {
		if _, err := CallTransaction(t.Context(), c.SocketPath, r); err == nil || !strings.Contains(err.Error(), "busy") {
			t.Errorf("a second %s: %v", r.Do, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	trail := a.trail()
	if strings.Count(trail, ":requested") != 2 || strings.Count(trail, ":uncertain") != 2 || strings.Count(trail, ":denied") != 2 || calls.Load() != 2 {
		t.Errorf("behind Close: %s", trail)
	}
	for range 2 {
		if err := <-said; err != nil {
			t.Error(err)
		}
	}
}
