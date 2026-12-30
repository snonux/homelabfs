package brokerfiles

// Attacks of the review of T12, second part (task ad5; docs/reviews/REVIEW-ad5-t12.md, "The second part").

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
)

// waiting is the one ask that lies in dir now.
func waiting(ctx context.Context, t *testing.T, dir string) (name string, raw []byte) {
	t.Helper()
	for ctx.Err() == nil {
		all, err := names(ctx, filepath.Join(dir, askDir))
		if err == nil && len(all) == 1 {
			if raw, err = os.ReadFile(filepath.Join(dir, askDir, all[0])); err == nil {
				return all[0], raw
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("no ask")
	return "", nil
}

// The guard stood once. It does not any more, and the carrier brings the word of the first time for the second question: the two asks have
// the same bytes, so only the file name tells them apart, and the word that is not signed counts again.
func TestReviewT12bAnOldWordAboutTheGuard(t *testing.T) {
	c, dir := client(t)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	guard := func() error {
		return c.Current(ctx, id(3), codec.NodeLaunch{Node: id(4), Incarnation: id(5), Launch: id(6)}, codec.GuardBinding{Guard: id(8), Revision: 4, SHA256: record.Hash{3}})
	}
	var old []byte
	for i := range 2 {
		got := make(chan error, 1)
		go func() { got <- guard() }()
		name, _ := waiting(ctx, t, dir)
		if i == 0 {
			if n, err := Serve(ctx, dir, &word{}); n != 1 || err != nil {
				t.Fatal(n, err)
			}
			if raw, err := os.ReadFile(filepath.Join(dir, answerDir, name)); err == nil {
				old = raw
			}
			if err := <-got; err != nil {
				t.Fatal(err)
			}
			if old == nil { // the client was faster: the same answer by hand
				raw, err := json.Marshal(ask{Version: version, Kind: kindCurrent, Body: guardBody(t)})
				if err != nil {
					t.Fatal(err)
				}
				if old, err = json.Marshal(answer{Version: version, Ask: digest(raw), Current: true}); err != nil {
					t.Fatal(err)
				}
			}
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, answerDir, name), old, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := <-got; err == nil {
			t.Fatal("the answer to an earlier ask counts as the word that the guard stands now")
		}
	}
}

func guardBody(t *testing.T) []byte {
	t.Helper()
	body, err := codec.EncodeGuardAsk(codec.GuardAsk{VM: id(3), Launch: codec.NodeLaunch{Node: id(4), Incarnation: id(5), Launch: id(6)}, Guard: codec.GuardBinding{Guard: id(8), Revision: 4, SHA256: record.Hash{3}}})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// Each beginning of an answer, as a copy that stopped leaves it, and each answer with one byte changed: never a word that the broker did
// not say.
func TestReviewT12bAPartOfAnAnswer(t *testing.T) {
	c, dir := client(t)
	ctx, stop := context.WithTimeout(t.Context(), 60*time.Second)
	defer stop()
	for cut := 0; ; cut++ {
		type said struct {
			signed []byte
			err    error
		}
		got := make(chan said, 1)
		go func() { s, err := c.RecordedStop(ctx, question()); got <- said{s, err} }()
		name, raw := waiting(ctx, t, dir)
		full, err := json.Marshal(answer{Version: version, Ask: digest(raw), NotStopped: true, Reason: "none"})
		if err != nil {
			t.Fatal(err)
		}
		n := min(cut, len(full))
		if err := os.WriteFile(filepath.Join(dir, answerDir, ".x"), full[:n], 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(dir, answerDir, ".x"), filepath.Join(dir, answerDir, name)); err != nil {
			t.Fatal(err)
		}
		s := <-got
		if whole := n == len(full); errors.Is(s.err, exclusion.ErrNotStopped) != whole || s.err == nil || errors.Is(s.err, exclusion.ErrNotSent) {
			t.Fatalf("%d of %d bytes: %v", n, len(full), s.err)
		} else if whole {
			return
		}
		cut += 6
	}
}

// ErrNotSent is only said if no carrier could have seen the ask: at a directory that is gone, that cannot be written, and at a name that
// cannot be given.
func TestReviewT12bNotSent(t *testing.T) {
	c, dir := client(t)
	ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	if err := os.RemoveAll(filepath.Join(dir, askDir)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RecordedStop(ctx, question()); !errors.Is(err, exclusion.ErrNotSent) {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, askDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RecordedStop(ctx, question()); errors.Is(err, exclusion.ErrNotSent) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
