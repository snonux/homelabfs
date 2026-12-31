package admin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The requests of the command fill the audit log, which every other control of the daemon needs too.
func TestReview9iTheCommandFillsTheAuditLog(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log, err := OpenAudit(t.Context(), filepath.Join(dir, "audit"))
	if err != nil {
		t.Fatal(err)
	}
	c, calls, _ := transactConfig(t, says(TransactionCommitted, ""))
	c.Audit = log.Record
	testServer(t, c)
	long := "/" + strings.Repeat(strings.Repeat("\x01", 200)+"/", 5) + "x"
	r := TransactionRequest{Volume: inspectVolume, Number: 1, Do: TransactRename, From: long, To: long}
	for n := uint64(1); ; n++ {
		r.Number = n
		if _, err = CallTransaction(t.Context(), c.SocketPath, r); err != nil || n > 1000 {
			break
		}
	}
	t.Logf("behind %d calls: %v", calls.Load(), err)
	if err := log.Record(t.Context(), Event{Time: time.Now().UTC(), Operation: "takeover", Outcome: "requested"}); err != nil {
		t.Errorf("another control of this daemon: %v", err)
	}
}

// Close waits for the hook and its audit, and the caller hears the hook's answer.
func TestReview9iCloseWaitsForTheHookAndItsAudit(t *testing.T) {
	in, late := make(chan struct{}), 200*time.Millisecond
	c, calls, a := transactConfig(t, func(ctx context.Context, r TransactionRequest) (Transaction, error) {
		close(in)
		<-ctx.Done()
		time.Sleep(late)
		return Transaction{Number: r.Number, State: TransactionCommitted, Claimed: true}, nil
	})
	s, err := Listen(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	said := make(chan error, 1)
	go func() {
		got, err := CallTransaction(context.WithoutCancel(t.Context()), c.SocketPath, renameRequest())
		if err == nil && got.State != TransactionCommitted {
			t.Errorf("%+v", got)
		}
		said <- err
	}()
	<-in
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := a.trail(); got != "transaction:requested transaction:applied" || calls.Load() != 1 {
		t.Errorf("behind Close: %s", got)
	}
	if err := <-said; err != nil {
		t.Error(err)
	}
}
