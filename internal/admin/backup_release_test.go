package admin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const hex64 = "0303030303030303030303030303030303030303030303030303030303030303"

func backupRequest(mode string) BackupReleaseRequest {
	hash, outcome := hex64, "CAPTURED"
	r := BackupReleaseRequest{Schema: BackupReleaseRequestSchema, Closure: snapNode, Set: snapSet, Mode: mode, ExpectedAuthoritySHA256: hex64}
	switch mode {
	case BackupReplace:
		r.SetSHA256, r.Inventory = &hash, &BackupInventory{Sequence: "4", SHA256: hex64}
	case BackupDiscard:
		r.Outcome = &outcome
	case BackupRetire:
		r.SetSHA256 = &hash
	}
	return r
}

func backupBytes(t *testing.T, mode string) []byte {
	t.Helper()
	b, err := EncodeBackupReleaseRequest(backupRequest(mode))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeBackup answers every release with the approval it was given, or with the
// one recorded earlier.
type fakeBackup struct {
	in       []BackupReleaseInput
	recorded *string
	err      error
}

func (f *fakeBackup) BackupRelease(_ context.Context, in BackupReleaseInput) (BackupReleaseResult, error) {
	f.in = append(f.in, in)
	if f.err != nil {
		return BackupReleaseResult{}, f.err
	}
	approval := f.recorded
	if approval == nil && in.Approval != nil {
		h := documentHash(in.Approval)
		approval = &h
	}
	return BackupReleaseResult{Set: snapSet, RecordSHA256: hex64, ApprovalSHA256: approval, Status: SnapshotBarrierStatus{Set: snapSet, Phase: "RELEASED", Step: "B5"}}, nil
}

// backupPolicy lists this process's UID for Recovery, as the policy of a
// daemon with another UID would.
func backupPolicy() Policy {
	me := uint32(os.Geteuid())
	return Policy{Schema: PolicySchema, DaemonUID: me + 1, Realm: snapSet, Read: []uint32{me}, Control: []uint32{}, Recovery: []uint32{me}}
}

func backupConfig(t *testing.T) (Config, *fakeBackup, *auditTrail) {
	c, _, a := snapConfig(t)
	f := &fakeBackup{}
	c.BackupRelease = &BackupReleaseHook{Policy: backupPolicy(), Service: f}
	return c, f, a
}

func confirmed(t *testing.T, mode string) BackupReleaseCall {
	b := backupBytes(t, mode)
	return BackupReleaseCall{Request: b, Confirm: BackupReleaseConfirmText(mode, snapSet, b)}
}

func TestBackupReleaseDocuments(t *testing.T) {
	for _, mode := range []string{BackupReplace, BackupDiscard, BackupRetire} {
		b := backupBytes(t, mode)
		if r, err := DecodeBackupReleaseRequest(b); err != nil || r.Mode != mode {
			t.Fatalf("%s: %+v %v", mode, r, err)
		}
		if _, err := DecodeBackupReleaseRequest(append(b, '\n')); err == nil {
			t.Fatalf("%s: trailing byte accepted", mode)
		}
		for _, other := range []string{BackupReplace, BackupDiscard, BackupRetire, "replace", ""} {
			r := backupRequest(mode)
			if r.Mode = other; other == mode {
				continue
			}
			if _, err := EncodeBackupReleaseRequest(r); err == nil {
				t.Fatalf("the fields of %s accepted for %q", mode, other)
			}
		}
	}
	bad := "PENDING"
	for name, change := range map[string]func(*BackupReleaseRequest){
		"outcome":   func(r *BackupReleaseRequest) { r.Outcome = &bad },
		"set":       func(r *BackupReleaseRequest) { r.Set = "x" },
		"closure":   func(r *BackupReleaseRequest) { r.Closure = "" },
		"authority": func(r *BackupReleaseRequest) { r.ExpectedAuthoritySHA256 = "" },
		"schema":    func(r *BackupReleaseRequest) { r.Schema = "homelabfs.backup-release-request/2" },
	} {
		r := backupRequest(BackupDiscard)
		change(&r)
		if _, err := EncodeBackupReleaseRequest(r); err == nil {
			t.Errorf("bad %s accepted", name)
		}
	}
	r := backupRequest(BackupReplace)
	r.Inventory.Sequence = "0"
	if _, err := EncodeBackupReleaseRequest(r); err == nil {
		t.Error("inventory sequence 0 accepted")
	}
	req := backupBytes(t, BackupDiscard)
	d := sha256.Sum256(req)
	if got, want := BackupReleaseConfirmText(BackupDiscard, snapSet, req), "backup-release DISCARD "+snapSet+" "+hex.EncodeToString(d[:])[:16]; got != want {
		t.Fatalf("confirm text %q, want %q", got, want)
	}
	if _, err := approveBackupRelease(req, BackupReleaseConfirmText(BackupDiscard, snapSet, req), Peer{UID: 1}, [32]byte{}); err == nil {
		t.Error("an approval with a zero nonce")
	}
}

// The token is minted by the server from the observed peer, reaches the
// service and the caller, and the audit holds all it is made of.
func TestBackupReleaseServed(t *testing.T) {
	c, f, a := backupConfig(t)
	testServer(t, c)
	for _, mode := range []string{BackupDiscard, BackupRetire} {
		call := confirmed(t, mode)
		first, err := CallBackupRelease(t.Context(), c.SocketPath, call)
		if err != nil || first.Result == nil {
			t.Fatalf("%s: %+v %v", mode, first, err)
		}
		in := f.in[len(f.in)-1]
		token, err := DecodeBackupReleaseApproval(in.Approval)
		if err != nil || !bytes.Equal(first.Approval, in.Approval) || token.Approver.UID != uint32(os.Geteuid()) || token.Mode != mode || token.Set != snapSet ||
			token.RequestSHA256 != documentHash(call.Request) {
			t.Fatalf("%s: token %+v %v", mode, token, err)
		}
		e := a.events[len(a.events)-2:]
		if e[0].Outcome != "requested" || e[1].Outcome != "applied" || e[0].Snapshot.Mode != mode || e[0].Snapshot.RequestSHA256 != token.RequestSHA256 ||
			e[0].Snapshot.ApprovalSHA256 != documentHash(in.Approval) || e[0].Snapshot.ApprovalNonce != token.Nonce || e[1].Snapshot.ApprovalSHA256 != documentHash(in.Approval) {
			t.Fatalf("%s: events %+v %+v", mode, e[0].Snapshot, e[1].Snapshot)
		}
		again, err := CallBackupRelease(t.Context(), c.SocketPath, call)
		if err != nil || bytes.Equal(again.Approval, first.Approval) {
			t.Fatalf("%s: the nonce was used twice: %v", mode, err)
		}
	}
	// A manifest near its 4 MiB bound passes; REPLACE carries no approval.
	big := BackupReleaseCall{Request: backupBytes(t, BackupReplace), Manifest: bytes.Repeat([]byte("m"), 4<<20), Seal: []byte("s"), Inventory: [][]byte{[]byte("1"), []byte("2")}}
	if r, err := CallBackupRelease(t.Context(), c.SocketPath, big); err != nil || r.Approval != nil {
		t.Fatalf("REPLACE: %+v %v", r, err)
	}
	if in := f.in[len(f.in)-1]; len(in.Manifest) != 4<<20 || in.Approval != nil || len(in.Inventory) != 2 {
		t.Fatal("the documents did not reach the service")
	}
	// A repeat of an older release: the answer is that one's approval.
	old := hex64
	f.recorded = &old
	r, err := CallBackupRelease(t.Context(), c.SocketPath, confirmed(t, BackupDiscard))
	last := a.events[len(a.events)-1].Snapshot
	if err != nil || r.Approval != nil || *r.Result.ApprovalSHA256 != old || last.ApprovalSHA256 != old || last.ApprovalNonce != "" {
		t.Fatalf("repeat: %+v %v, event %+v", r, err, last)
	}
}

// Nothing but the exact text confirms, and a wrong one is a refusal on record.
func TestBackupReleaseConfirmation(t *testing.T) {
	c, f, a := backupConfig(t)
	testServer(t, c)
	discard, retire := confirmed(t, BackupDiscard), confirmed(t, BackupRetire)
	for name, call := range map[string]BackupReleaseCall{
		"none":            {Request: discard.Request},
		"yes":             {Request: discard.Request, Confirm: "yes"},
		"another request": {Request: discard.Request, Confirm: retire.Confirm},
		"a longer hash":   {Request: discard.Request, Confirm: discard.Confirm + "0"},
		"for REPLACE":     {Request: backupBytes(t, BackupReplace), Confirm: discard.Confirm},
	} {
		n := len(a.events)
		if r, err := CallBackupRelease(t.Context(), c.SocketPath, call); err == nil || r.Refusal != "approval-refused" || r.Approval != nil {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
		if e := a.events[n:]; len(e) != 2 || e[0].Outcome != "requested" || e[1].Outcome != "rejected" || e[1].Snapshot.Reason != "approval-refused" {
			t.Fatalf("%s: events %+v", name, e)
		}
	}
	if r, err := CallBackupRelease(t.Context(), c.SocketPath, BackupReleaseCall{Request: []byte("{}")}); err == nil || r.Refusal != "malformed-document" {
		t.Fatalf("a malformed request: %+v %v", r, err)
	}
	if len(f.in) != 0 {
		t.Fatalf("%d releases reached the service", len(f.in))
	}
}

// Whoever the policy does not list for Recovery is denied and audited, the
// daemon's own UID included, whatever the request looks like; and so is
// everybody when a guard of the server fails.
func TestBackupReleaseFailsClosed(t *testing.T) {
	me := uint32(os.Geteuid())
	for name, change := range map[string]func(*Config, *BackupReleaseCall){
		"no policy":    func(c *Config, _ *BackupReleaseCall) { c.BackupRelease.Policy = Policy{} },
		"not listed":   func(c *Config, _ *BackupReleaseCall) { c.BackupRelease.Policy.Recovery = []uint32{} },
		"the daemon's": func(c *Config, _ *BackupReleaseCall) { c.BackupRelease.Policy.DaemonUID = me },
		"narrowed": func(c *Config, _ *BackupReleaseCall) {
			c.Authorize = func(_ Peer, l Level) bool { return l != Recovery }
		},
		"foreign target": func(_ *Config, r *BackupReleaseCall) {
			r.ExpectedNode, r.ExpectedVolume, r.ExpectedGeneration = "node", "volume", "other"
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, f, a := backupConfig(t)
			call := confirmed(t, BackupDiscard)
			change(&c, &call)
			testServer(t, c)
			if r, err := CallBackupRelease(t.Context(), c.SocketPath, call); err == nil || err.Error() != "control denied or unsupported" || r.Result != nil {
				t.Fatalf("%+v %v", r, err)
			}
			if a.trail() != "backup-release:denied" || a.events[0].Snapshot.Set != snapSet || a.events[0].Snapshot.ApprovalSHA256 != "" || len(f.in) != 0 {
				t.Fatalf("audit %s, %d releases", a.trail(), len(f.in))
			}
		})
	}
	t.Run("a bare request without the level", func(t *testing.T) {
		c, _, a := backupConfig(t)
		c.BackupRelease.Policy = Policy{}
		testServer(t, c)
		if _, err := rawCall(t, c.SocketPath, `{"version":1,"operation":"backup-release"}`); err == nil || err.Error() != "control denied or unsupported" || a.trail() != "backup-release:denied" {
			t.Fatalf("%v, audit %s", err, a.trail())
		}
	})
	t.Run("intent not recorded", func(t *testing.T) {
		c, f, a := backupConfig(t)
		a.fail = 1
		testServer(t, c)
		if _, err := CallBackupRelease(t.Context(), c.SocketPath, confirmed(t, BackupDiscard)); err == nil || !strings.Contains(err.Error(), "audit unavailable") || len(f.in) != 0 {
			t.Fatalf("%v, %d releases", err, len(f.in))
		}
	})
	t.Run("completion not recorded", func(t *testing.T) {
		c, f, a := backupConfig(t)
		a.fail = 2
		testServer(t, c)
		if _, err := CallBackupRelease(t.Context(), c.SocketPath, confirmed(t, BackupDiscard)); err == nil || !strings.Contains(err.Error(), "audit completion failed") || len(f.in) != 1 {
			t.Fatalf("%v, %d releases", err, len(f.in))
		}
	})
	t.Run("refused by the service", func(t *testing.T) {
		c, f, a := backupConfig(t)
		f.err = snapRefusal("release-pending")
		testServer(t, c)
		if r, err := CallBackupRelease(t.Context(), c.SocketPath, confirmed(t, BackupDiscard)); err == nil || r.Refusal != "release-pending" || r.Approval != nil {
			t.Fatalf("%+v %v", r, err)
		}
		if got := a.trail(); got != "backup-release:requested backup-release:rejected:release-pending" {
			t.Fatal(got)
		}
		f.err = errors.New("disk")
		if r, err := CallBackupRelease(t.Context(), c.SocketPath, confirmed(t, BackupDiscard)); err == nil || r.Refusal != "" || a.events[3].Snapshot.Reason != "error" {
			t.Fatalf("%+v %v", r, err)
		}
	})
}

// Strict fields for an admitted peer, and the larger frame is this operation's
// alone, with and without the other hooks.
func TestBackupReleaseWireIsStrict(t *testing.T) {
	c, f, a := backupConfig(t)
	testServer(t, c)
	head := `{"version":1,"operation":"backup-release"`
	for name, frame := range map[string]string{
		"no request":     head + `}`,
		"unknown":        head + `,"request":"e30=","yes":true}`,
		"approved run":   head + `,"request":"e30=","approved_run":true}`,
		"a token":        head + `,"request":"e30=","approval":"e30="}`,
		"null":           head + `,"request":"e30=","confirm":null}`,
		"duplicate":      head + `,"request":"e30=","request":"e30="}`,
		"partial target": head + `,"request":"e30=","expected_node":"node"}`,
		"version":        `{"version":2,"operation":"backup-release","request":"e30="}`,
	} {
		if _, err := rawCall(t, c.SocketPath, frame); err == nil || err.Error() != "invalid request" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if len(f.in) != 0 || a.trail() != "" {
		t.Fatalf("%d releases, audit %s", len(f.in), a.trail())
	}
	oversized := func(path, op string, size int) {
		t.Helper()
		if _, err := rawCall(t, path, `{"version":1,"operation":"`+op+`"`+strings.Repeat(" ", size)+`}`); err == nil || err.Error() != "invalid request frame" {
			t.Fatalf("oversized %s: %v", op, err)
		}
	}
	oversized(c.SocketPath, OpSnapshotBarrierStatus, maxSnapshotFrame)
	oversized(c.SocketPath, "status", maxFrame)
	// N5 of review 1: who may not release a backup gets no larger frame either.
	for _, change := range []func(*Config){
		func(c *Config) { c.BackupRelease.Policy.Recovery = []uint32{} },                      // not listed
		func(c *Config) { c.Authorize = func(_ Peer, l Level) bool { return l != Recovery } }, // narrowed
	} {
		low, _, _ := backupConfig(t)
		change(&low)
		testServer(t, low)
		oversized(low.SocketPath, OpBackupRelease, maxSnapshotFrame)
	}
	alone, _, _ := backupConfig(t)
	alone.Snapshot = nil
	testServer(t, alone)
	oversized(alone.SocketPath, "status", maxFrame)
	if r, err := call(t, alone, Request{Operation: "status"}); err != nil || r.Status == nil {
		t.Fatalf("status: %+v %v", r, err)
	}
	if _, err := CallBackupRelease(t.Context(), alone.SocketPath, confirmed(t, BackupDiscard)); err != nil {
		t.Fatal(err)
	}
}

// The real audit file takes the new fields and validates them on reopening.
func TestAuditFileKeepsBackupReleaseEvents(t *testing.T) {
	c, _, _ := backupConfig(t)
	name := filepath.Join(filepath.Dir(c.SocketPath), "audit.jsonl")
	log, err := OpenAudit(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	c.Audit = log.Record
	testServer(t, c)
	_, e1 := CallBackupRelease(t.Context(), c.SocketPath, confirmed(t, BackupRetire))
	e2 := log.Close()
	again, e3 := OpenAudit(t.Context(), name)
	if err := errors.Join(e1, e2, e3); err != nil {
		t.Fatal(err)
	}
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
}
