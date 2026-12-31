package brokerfiles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/transport"
)

func id(n byte) (u record.UUID) { u[0], u[15] = 1, n; return u }

func question() codec.StopQuestion {
	return codec.StopQuestion{Run: id(1), Attempt: id(2), Promise: record.Hash{1}, Nonce: record.Hash{2},
		Target: codec.Target{VM: id(3), Launch: codec.NodeLaunch{Node: id(4), Incarnation: id(5), Launch: id(6)}}, Views: []record.UUID{id(7)}}
}

func client(t *testing.T) (*Client, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "fence")
	c, err := NewClient(t.Context(), dir, transport.WallClock())
	if err != nil {
		t.Fatal(err)
	}
	return c, dir
}

// word is a broker with one word for everything.
type word struct {
	result exclusion.Result
	signed []byte
	err    error
	asked  int
}

func (w *word) Submit(context.Context, []byte) (exclusion.Result, error) {
	w.asked++
	return w.result, w.err
}
func (w *word) RecordedStop(_ context.Context, q codec.StopQuestion) ([]byte, error) {
	if w.asked++; q.Target.VM != id(3) || len(q.Views) != 1 {
		return nil, errors.New("another question")
	}
	return w.signed, w.err
}
func (w *word) Current(_ context.Context, vm record.UUID, l codec.NodeLaunch, g codec.GuardBinding) error {
	if w.asked++; vm != id(3) || l.Launch != id(6) || g.Revision != 4 {
		return errors.New("another guard")
	}
	return w.err
}

// served runs call while a host answers it by b.
func served(t *testing.T, dir string, b exclusion.Broker, call func(context.Context) error) error {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	got := make(chan error, 1)
	go func() { got <- call(ctx) }()
	for {
		select {
		case err := <-got:
			return err
		case <-time.After(5 * time.Millisecond):
			if _, err := Serve(ctx, dir, b); err != nil && ctx.Err() == nil {
				t.Fatal(err)
			}
		}
	}
}

func TestEachWordOfTheBroker(t *testing.T) {
	c, dir := client(t)
	ask := func(ctx context.Context) error { _, err := c.RecordedStop(ctx, question()); return err }
	guard := func(ctx context.Context) error {
		return c.Current(ctx, id(3), codec.NodeLaunch{Node: id(4), Incarnation: id(5), Launch: id(6)}, codec.GuardBinding{Guard: id(8), Revision: 4, SHA256: record.Hash{3}})
	}
	submit := func(ctx context.Context) error {
		r, err := c.Submit(ctx, []byte("request"))
		if err == nil && r.Unknown != (r.Reason == "late") {
			t.Errorf("%+v", r)
		}
		return err
	}
	for name, x := range map[string]struct {
		b    word
		call func(context.Context) error
		want string // "" for no error
		is   error
	}{
		"signed":              {word{signed: []byte("s")}, ask, "", nil},
		"not stopped":         {word{err: exclusion.ErrNotStopped}, ask, "recorded no completed stop", exclusion.ErrNotStopped},
		"an error is no word": {word{err: errors.New("conflict")}, ask, "host says: conflict", nil},
		"nothing":             {word{}, ask, "gave no result", nil},
		"attested":            {word{result: exclusion.Result{Attestation: []byte("a")}}, submit, "", nil},
		"unknown":             {word{result: exclusion.Result{Unknown: true, Reason: "late"}}, submit, "", nil},
		"no result":           {word{}, submit, "gave no result", nil},
		"both":                {word{result: exclusion.Result{Unknown: true, Attestation: []byte("a")}}, submit, "gave no result", nil},
		"current":             {word{}, guard, "", nil},
		"not current":         {word{err: errors.New("went on")}, guard, "went on", nil},
	} {
		err := served(t, dir, &x.b, x.call)
		if x.want == "" && err != nil || x.want != "" && (err == nil || !strings.Contains(err.Error(), x.want)) || x.is != nil && !errors.Is(err, x.is) || x.is == nil && errors.Is(err, exclusion.ErrNotStopped) || errors.Is(err, exclusion.ErrNotSent) {
			t.Errorf("%s: %v", name, err)
		}
		if x.b.asked != 1 {
			t.Errorf("%s: asked %d times", name, x.b.asked)
		}
	}
	for _, sub := range []string{askDir, answerDir} {
		if left, err := os.ReadDir(filepath.Join(dir, sub)); err != nil || len(left) != 0 {
			t.Errorf("%s has %v, %v", sub, left, err)
		}
	}
}

// Silence is an error and never the word that nothing was stopped. An answer to another ask, or of another kind, is refused.
func TestWhatIsNoAnswer(t *testing.T) {
	c, dir := client(t)
	ctx, stop := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer stop()
	if _, err := c.RecordedStop(ctx, question()); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, exclusion.ErrNotStopped) || errors.Is(err, exclusion.ErrNotSent) {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*answer){
		"other ask":  func(a *answer) { a.Ask = digest([]byte("x")) },
		"other kind": func(a *answer) { a.NotStopped, a.Current = false, true },
		"two words":  func(a *answer) { a.Signed = []byte("s") },
		"none":       func(a *answer) { a.NotStopped = false },
		"version":    func(a *answer) { a.Version++ },
	} {
		ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
		got := make(chan error, 1)
		go func() { _, err := c.RecordedStop(ctx, question()); got <- err }()
		for done := false; !done; time.Sleep(5 * time.Millisecond) {
			all, err := names(ctx, filepath.Join(dir, askDir))
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range all {
				raw, err := os.ReadFile(filepath.Join(dir, askDir, n))
				if err != nil {
					t.Fatal(err)
				}
				a := answer{Version: version, Ask: digest(raw), NotStopped: true}
				change(&a)
				if _, _, err := write(filepath.Join(dir, answerDir), n, a); err != nil {
					t.Fatal(err)
				}
				done = true
			}
		}
		if err := <-got; !errors.Is(err, ErrInvalid) || errors.Is(err, exclusion.ErrNotStopped) {
			t.Errorf("%s: %v", name, err)
		}
		stop()
	}
}

// A place that others can write is refused on both sides, a new launch waits for nothing old, and a host leaves alone what is no ask.
func TestThePlace(t *testing.T) {
	_, dir := client(t)
	bad := filepath.Join(dir, askDir, "submit-"+strings.Repeat("0", 32))
	if err := os.WriteFile(bad, []byte(`{"version":2,"kind":"current"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, askDir, ".new-1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := Serve(t.Context(), dir, &word{}); n != 0 || !errors.Is(err, ErrInvalid) {
		t.Fatal(n, err)
	}
	if _, err := NewClient(t.Context(), dir, transport.WallClock()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bad); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, answerDir), 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := NewClient(t.Context(), dir, transport.WallClock()); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := Serve(t.Context(), dir, &word{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

// A question and a request stay when the time of the call is over, and the next call takes the answer that came meanwhile, to the very file
// that the host saw. Asked anew behind an answer, or behind other bytes, each has a new name.
func TestAnAnswerThatComesLate(t *testing.T) {
	c, dir := client(t)
	for kind, call := range map[string]func(context.Context) error{
		kindRecorded: func(ctx context.Context) error { _, err := c.RecordedStop(ctx, question()); return err },
		kindSubmit:   func(ctx context.Context) error { _, err := c.Submit(ctx, []byte("request")); return err },
	} {
		short := func() error {
			ctx, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer stop()
			return call(ctx)
		}
		lies := func() string {
			all, err := names(t.Context(), filepath.Join(dir, askDir))
			if err != nil || len(all) != 1 {
				t.Fatal(all, err)
			}
			return all[0]
		}
		late := func(err error) bool {
			return errors.Is(err, exclusion.ErrStillAsked) && errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, exclusion.ErrNotSent)
		}
		if err := short(); !late(err) {
			t.Fatal(kind, err)
		}
		first := lies()
		if err := short(); !late(err) || lies() != first {
			t.Fatal(kind, err, lies())
		}
		w := &word{signed: []byte("s"), result: exclusion.Result{Attestation: []byte("a")}}
		if n, err := Serve(t.Context(), dir, w); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		if err := short(); err != nil {
			t.Fatal(kind, err)
		}
		if err := short(); !late(err) || lies() == first {
			t.Fatal(kind, "one answer counts twice", err)
		}
		// The host says that it could not: that is no answer to the same call later.
		if _, err := Serve(t.Context(), dir, &word{err: errors.New("busy")}); err != nil {
			t.Fatal(err)
		}
		if err := short(); err == nil || late(err) {
			t.Fatal(kind, err)
		}
		if err := short(); !late(err) {
			t.Fatal(kind, err)
		}
	}
}

// What nobody wants any more does not lie there: behind a caller that left, another ask, the end of the attempt, and a new launch. A word
// about the guard is of its own call alone.
func TestAnAskThatNobodyWants(t *testing.T) {
	c, dir := client(t)
	lie := func(call func(context.Context) error, left int) {
		t.Helper()
		ctx, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer stop()
		if err := call(ctx); err == nil {
			t.Fatal("answered")
		}
		if all, err := names(t.Context(), filepath.Join(dir, askDir)); err != nil || len(all) != left {
			t.Fatal(all, err)
		}
	}
	ask := func(ctx context.Context) error { _, err := c.RecordedStop(ctx, question()); return err }
	submit := func(ctx context.Context) error { _, err := c.Submit(ctx, []byte("request")); return err }
	guard := func(ctx context.Context) error {
		err := c.Current(ctx, id(3), codec.NodeLaunch{Node: id(4), Incarnation: id(5), Launch: id(6)}, codec.GuardBinding{Guard: id(8), Revision: 4, SHA256: record.Hash{3}})
		if errors.Is(err, exclusion.ErrStillAsked) {
			t.Error("a word about the guard is waited for")
		}
		return err
	}
	gone := func(ctx context.Context) error {
		ctx, leave := context.WithCancel(ctx)
		time.AfterFunc(5*time.Millisecond, leave)
		err := submit(ctx)
		if errors.Is(err, exclusion.ErrStillAsked) || errors.Is(err, exclusion.ErrNotSent) {
			t.Error(err)
		}
		return err
	}
	lie(ask, 1)
	lie(submit, 1)
	lie(guard, 1)
	lie(gone, 0)
	lie(guard, 0)
	lie(submit, 1)
	if err := c.Clear(t.Context()); err != nil {
		t.Fatal(err)
	}
	lie(guard, 0)
	lie(submit, 1)
	if _, err := NewClient(t.Context(), dir, transport.WallClock()); err != nil {
		t.Fatal(err)
	}
	if all, err := names(t.Context(), filepath.Join(dir, askDir)); err != nil || len(all) != 0 {
		t.Fatal(all, err)
	}
}

// Behind an ask that a carrier could have seen nothing says any more that these bytes never left, also if they cannot be written again.
func TestNotSentIsOfAllCalls(t *testing.T) {
	c, dir := client(t)
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if _, err := c.RecordedStop(ctx, question()); !errors.Is(err, exclusion.ErrStillAsked) {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, askDir)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RecordedStop(t.Context(), question()); err == nil || errors.Is(err, exclusion.ErrNotSent) {
		t.Fatal(err)
	}
	other := question()
	other.Nonce[1]++
	if _, err := c.RecordedStop(t.Context(), other); !errors.Is(err, exclusion.ErrNotSent) {
		t.Fatal(err)
	}
}

// A broker of an older build has one text for a question that it cannot read, and every build has the same one. Only the whole of it counts, and only as
// the answer to a question.
func TestAQuestionThatTheBrokerCannotRead(t *testing.T) {
	const older = "fencecodec: malformed artefact: question about a stop" // the builds with HFSFSQ1 and with HFSFSQ2
	if _, err := codec.DecodeStopQuestion([]byte("HFSFSQ9\n")); err == nil || err.Error() != older {
		t.Fatal("this build says something else to a later one:", err)
	}
	c, dir := client(t)
	ask := func(ctx context.Context) error { _, err := c.RecordedStop(ctx, question()); return err }
	submit := func(ctx context.Context) error { _, err := c.Submit(ctx, []byte("request")); return err }
	for says, x := range map[string]struct {
		call func(context.Context) error
		is   bool
	}{
		older:                               {ask, true},
		older + " ":                         {ask, false},
		"fencebroker: conflict: " + older:   {ask, false},
		"fencecodec: malformed artefact":    {ask, false},
		"fencecodec: malformed artefact: x": {ask, false},
	} {
		if err := served(t, dir, &word{err: errors.New(says)}, x.call); errors.Is(err, exclusion.ErrNotUnderstood) != x.is || !errors.Is(err, exclusion.ErrRefused) || errors.Is(err, exclusion.ErrNotStopped) {
			t.Errorf("%q: %v", says, err)
		}
	}
	if err := served(t, dir, &word{err: errors.New(older)}, submit); errors.Is(err, exclusion.ErrNotUnderstood) {
		t.Error("a request:", err)
	}
}
