package guestbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
)

// fakeRetirement is a controlled retirement provider that records what the
// bridge asks of it. Its embedded Claims is nil: only the methods below run.
type fakeRetirement struct {
	Claims
	enrollErr  error
	receipt    bool
	receiptErr error
	asked      json.RawMessage
	retired    int
}

func (f *fakeRetirement) RetireOriginal(context.Context, Context, json.RawMessage) (json.RawMessage, error) {
	f.retired++
	return json.RawMessage(`{"status":"RETIRED"}`), nil
}

func (f *fakeRetirement) HasRetirementReceipt(_ context.Context, _ Context, raw json.RawMessage) (bool, error) {
	f.asked = raw
	return f.receipt, f.receiptErr
}

func (f *fakeRetirement) CheckValidation(context.Context, Context, fsservice.ValidationProfile, Endpoint) error {
	return f.enrollErr
}

// fakeEnrolledExecution is an Execution whose only method in use is the
// enrollment check.
type fakeEnrolledExecution struct {
	Execution
	err error
}

func (f fakeEnrolledExecution) CheckValidation(context.Context, Context, fsservice.ValidationProfile, Endpoint) error {
	return f.err
}

type fakeAttestor struct{ err error }

func (f fakeAttestor) Verify(context.Context, Context, Credentials) error { return f.err }

// retirementService is a bridge whose session "s" holds a revision 1 row for
// the live process "live" and the exited process "kept", and none for the
// exited process "gone" (recycled by rt4).
func retirementService(claims Claims, execution Execution, attest error) *Service {
	row := func(process string) []byte {
		raw, _ := marshal(Credentials{Process: process, Revision: 1})
		return raw
	}
	return &Service{
		config: Config{Validation: &fsservice.ValidationProfile{Disposable: true}, Attestor: fakeAttestor{attest}, Claims: claims, Execution: execution, MaxCredentialRevisions: 8},
		sessions: map[string]*session{"s": {
			Credentials: map[string][]byte{"live:1": row("live"), "kept:1": row("kept")},
			Exited:      map[string]uint64{"kept": 1, "gone": 1},
		}},
	}
}

func retirementCommand(t *testing.T, process string, revision uint64) Command {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"through": 2, "credentials": Credentials{Process: process, Revision: revision}})
	if err != nil {
		t.Fatal(err)
	}
	return Command{Context: Context{Session: "s"}, Payload: raw}
}

// TestRetireControlledRecycledCredentials (8u4): a recycled process's RETIRE
// is attested, then passed to the provider only when it holds the exact
// request's receipt (the retry); otherwise STALE ("any fresh credential
// revision refuses STALE"). A process that still has rows is admitted as
// before (an exited one only with a retained revision) and never asks for a
// receipt.
func TestRetireControlledRecycledCredentials(t *testing.T) {
	attestErr := errors.New("attest")
	lookupErr := errors.New("lookup")
	for _, tc := range []struct {
		name     string
		process  string
		revision uint64
		attest   error
		receipt  bool
		lookup   error
		want     error
		asked    bool
		passedOn bool
	}{
		{name: "recycled-attest-fails", process: "gone", revision: 2, attest: attestErr, want: attestErr},
		{name: "recycled-lookup-error", process: "gone", revision: 2, lookup: lookupErr, want: lookupErr, asked: true},
		{name: "recycled-no-receipt", process: "gone", revision: 2, want: fsapi.Stale, asked: true},
		{name: "recycled-replay", process: "gone", revision: 1, receipt: true, asked: true, passedOn: true},
		{name: "live-new-revision-admitted", process: "live", revision: 2, passedOn: true},
		{name: "exited-retained-revision-admitted", process: "kept", revision: 1, passedOn: true},
		{name: "exited-fresh-revision-stale", process: "kept", revision: 2, want: fsapi.Stale},
		{name: "exited-attest-fails", process: "kept", revision: 1, attest: attestErr, want: attestErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := &fakeRetirement{receipt: tc.receipt, receiptErr: tc.lookup}
			s := retirementService(claims, fakeEnrolledExecution{}, tc.attest)
			c := retirementCommand(t, tc.process, tc.revision)
			_, err := s.retireControlled(t.Context(), c)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err %v, want %v", err, tc.want)
			}
			if tc.asked != (claims.asked != nil) || (tc.asked && !bytes.Equal(claims.asked, c.Payload)) {
				t.Fatalf("receipt lookup asked with %s, want asked=%t", claims.asked, tc.asked)
			}
			if tc.passedOn != (claims.retired == 1) {
				t.Fatalf("RetireOriginal ran %d times, want passed on=%t", claims.retired, tc.passedOn)
			}
		})
	}
}

// TestRetireControlledRefusals: retireControlled refuses before credentials
// when the provider is not a controlled retirement provider, the bridge is
// not a validation bridge, enrollment fails, or the payload does not decode.
func TestRetireControlledRefusals(t *testing.T) {
	enrollErr := errors.New("enroll")
	plain := struct{ Claims }{}
	for _, tc := range []struct {
		name string
		s    *Service
		c    func(Command) Command
		want error
	}{
		{name: "not-controlled", s: retirementService(plain, fakeEnrolledExecution{}, nil), want: fsapi.Permission},
		{name: "no-validation", s: func() *Service {
			s := retirementService(&fakeRetirement{}, fakeEnrolledExecution{}, nil)
			s.config.Validation = nil
			return s
		}(), want: fsapi.Permission},
		{name: "execution-not-enrollable", s: retirementService(&fakeRetirement{}, struct{ Execution }{}, nil), want: fsapi.Permission},
		{name: "claims-enrollment-fails", s: retirementService(&fakeRetirement{enrollErr: enrollErr}, fakeEnrolledExecution{}, nil), want: enrollErr},
		{name: "execution-enrollment-fails", s: retirementService(&fakeRetirement{}, fakeEnrolledExecution{err: enrollErr}, nil), want: enrollErr},
		{name: "undecodable-payload", s: retirementService(&fakeRetirement{}, fakeEnrolledExecution{}, nil), c: func(c Command) Command {
			c.Payload = json.RawMessage(`[]`)
			return c
		}, want: fsapi.Invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := retirementCommand(t, "gone", 2)
			if tc.c != nil {
				c = tc.c(c)
			}
			if _, err := tc.s.retireControlled(t.Context(), c); !errors.Is(err, tc.want) {
				t.Fatalf("err %v, want %v", err, tc.want)
			}
			if claims, ok := tc.s.config.Claims.(*fakeRetirement); ok && (claims.retired != 0 || claims.asked != nil) {
				t.Fatal("a refused RETIRE reached the provider")
			}
		})
	}
}
