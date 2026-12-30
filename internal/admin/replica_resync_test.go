package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const (
	resyncReplica = "0c0c0c0c-0c0c-4c0c-8c0c-0c0c0c0c0c0c"
	resyncLine    = `{"version":1,"operation":"replica-resync","volume":"` + inspectVolume + `","replica":"` + resyncReplica + `"}`
)

func resyncRequest() ReplicaResyncRequest {
	return ReplicaResyncRequest{Volume: inspectVolume, Replica: resyncReplica}
}

func resyncAnswer() ReplicaResync {
	return ReplicaResync{Replica: resyncReplica, Checkpoint: strings.Repeat("d", 64), PolicySerial: 3, PolicySequence: 21}
}

// resyncConfig is a server with the hook, which counts its calls.
func resyncConfig(t *testing.T, hook func(context.Context) (ReplicaResync, error)) (Config, *atomic.Int32, *auditTrail) {
	c, calls, a := testConfig(t), &atomic.Int32{}, &auditTrail{}
	c.VolumeID, c.Audit = inspectVolume, a.record
	c.RequestResync = func(ctx context.Context, volume, replica string) (ReplicaResync, error) {
		if volume != inspectVolume || replica != resyncReplica {
			t.Errorf("the hook got %q and %q", volume, replica)
		}
		calls.Add(1)
		return hook(ctx)
	}
	return c, calls, a
}

func ordered(context.Context) (ReplicaResync, error) { return resyncAnswer(), nil }

// The exact request, answer and audit, also on a server that reads its requests another way.
func TestReplicaResyncOnTheWire(t *testing.T) {
	for name, more := range map[string]func(*Config){"plain": func(*Config) {}, "beside backup release": func(c *Config) { c.BackupRelease = &BackupReleaseHook{} }} {
		t.Run(name, func(t *testing.T) {
			c, _, a := resyncConfig(t, ordered)
			more(&c)
			testServer(t, c)
			want := `{"version":1,"replica_resync":{"replica":"` + resyncReplica + `","checkpoint":"` + strings.Repeat("d", 64) + `","policy_serial":3,"policy_sequence":21,"already":false}}`
			if got := raws(t, c, resyncLine); got != want {
				t.Fatalf("\n%s\n%s", got, want)
			}
			if got, err := CallReplicaResync(t.Context(), c.SocketPath, resyncRequest()); err != nil || got != resyncAnswer() {
				t.Fatalf("%+v, %v", got, err)
			}
			if got := a.trail(); got != "replica-resync:requested replica-resync:applied replica-resync:requested replica-resync:applied" {
				t.Fatalf("%q", got)
			}
			before, after := ReplicaResyncAudit{Replica: resyncReplica}, ReplicaResyncAudit{Replica: resyncReplica, Checkpoint: strings.Repeat("d", 64), PolicySerial: 3, PolicySequence: 21}
			if x, y := a.events[0], a.events[1]; *x.ReplicaResync != before || *y.ReplicaResync != after || x.ExpectedVolume != inspectVolume || x.Peer.UID != uint32(os.Geteuid()) {
				t.Fatalf("%+v, %+v", x, y)
			}
		})
	}
}

// The audit log takes the events, and a later start reads them.
func TestReplicaResyncInTheAuditLog(t *testing.T) {
	c, _, _ := resyncConfig(t, ordered)
	name := filepath.Join(filepath.Dir(c.SocketPath), "audit.jsonl")
	for range 2 {
		log, err := OpenAudit(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		c.Audit = log.Record
		s := testServer(t, c)
		if _, err := CallReplicaResync(t.Context(), c.SocketPath, resyncRequest()); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(s.Close(), log.Close()); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(name)
	if err != nil || strings.Count(string(raw), `"replica_resync":{"replica":"`+resyncReplica+`"`) != 4 {
		t.Fatalf("%s, %v", raw, err)
	}
}

// Without the hook the fields make the request invalid, and the bare name is an unknown
// operation, denied and audited.
func TestReplicaResyncOffByDefault(t *testing.T) {
	c, _, a := resyncConfig(t, ordered)
	c.RequestResync = nil
	testServer(t, c)
	if got, err := CallReplicaResync(t.Context(), c.SocketPath, resyncRequest()); err == nil || err.Error() != "invalid request" || got != (ReplicaResync{}) {
		t.Fatalf("%+v, %v", got, err)
	}
	if r, err := call(t, c, Request{Operation: OpReplicaResync}); err == nil || err.Error() != "control denied or unsupported" || r.ReplicaResync != nil {
		t.Fatalf("%+v, %v", r, err)
	}
	if got := a.trail(); got != "replica-resync:denied" {
		t.Fatal(got)
	}
}

// A malformed request reaches neither the hook nor the audit.
func TestReplicaResyncStrictRequest(t *testing.T) {
	c, calls, a := resyncConfig(t, ordered)
	testServer(t, c)
	for name, x := range map[string][2]string{
		"no replica":          {`,"replica":"` + resyncReplica + `"`, ``},
		"no volume":           {`"volume":"` + inspectVolume + `",`, ``},
		"no version":          {`"version":1,`, ``},
		"null replica":        {`"` + resyncReplica + `"`, `null`},
		"replica as number":   {`"` + resyncReplica + `"`, `7`},
		"empty replica":       {resyncReplica, ``},
		"zero replica":        {resyncReplica, "00000000-0000-0000-0000-000000000000"},
		"replica in capitals": {`"replica":"0c`, `"replica":"0C`},
		"two replicas":        {`"replica":`, `"replica":"` + inspectVolume + `","replica":`},
		"two operations":      {`"operation":`, `"operation":"status","operation":`},
		"another spelling":    {`"replica"`, `"Replica"`},
		"another version":     {`"version":1`, `"version":2`},
		"zero volume":         {inspectVolume, "00000000-0000-0000-0000-000000000000"},
		"an unknown field":    {`"version":1`, `"version":1,"force":true`},
		"a field of controls": {`"version":1`, `"version":1,"expected_node":"node"`},
		"more data":           {`"}`, `"}{}`},
	} {
		if got := raws(t, c, strings.Replace(resyncLine, x[0], x[1], 1)); got != `{"version":1,"error":"invalid request"}` {
			t.Errorf("%s: %s", name, got)
		}
	}
	if calls.Load() != 0 || a.trail() != "" {
		t.Fatal(calls.Load(), a.trail())
	}
	// The client refuses the same before it dials.
	for _, r := range []ReplicaResyncRequest{{Volume: inspectVolume}, {Replica: resyncReplica}, {Volume: "x", Replica: resyncReplica}} {
		if _, err := CallReplicaResync(t.Context(), "/nowhere", r); err == nil || !strings.Contains(err.Error(), "admin: ") {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

// Another volume, another level and a failed audit of the intent do not reach the hook.
func TestReplicaResyncDenied(t *testing.T) {
	for name, x := range map[string]struct {
		change func(*Config, *auditTrail)
		trail  string
	}{
		"another volume": {func(c *Config, _ *auditTrail) { c.VolumeID = resyncReplica }, "replica-resync:denied"},
		"all but control": {func(c *Config, _ *auditTrail) {
			c.Authorize = func(_ Peer, l Level) bool { return l != Control }
		}, "replica-resync:denied"},
		"audit failed": {func(_ *Config, a *auditTrail) { a.fail = 1 }, "replica-resync:requested"},
	} {
		c, calls, a := resyncConfig(t, ordered)
		x.change(&c, a)
		testServer(t, c)
		got, err := CallReplicaResync(t.Context(), c.SocketPath, resyncRequest())
		if err == nil || !strings.Contains(err.Error(), "control denied") || got != (ReplicaResync{}) || calls.Load() != 0 || a.trail() != x.trail {
			t.Errorf("%s: %+v, %v, %d calls, %s", name, got, err, calls.Load(), a.trail())
		}
	}
}

// Each end is answered and audited as itself. No error has an order with it.
func TestReplicaResyncOutcomes(t *testing.T) {
	edited := func(edit func(*ReplicaResync)) func(context.Context) (ReplicaResync, error) {
		return func(context.Context) (ReplicaResync, error) { a := resyncAnswer(); edit(&a); return a, nil }
	}
	fails := func(err error) func(context.Context) (ReplicaResync, error) {
		return func(context.Context) (ReplicaResync, error) { return resyncAnswer(), err }
	}
	for name, x := range map[string]struct {
		hook          func(context.Context) (ReplicaResync, error)
		outcome, says string
	}{
		"there already":   {edited(func(a *ReplicaResync) { a.Already = true }), "unchanged", ""},
		"refused":         {fails(errors.New("this node is not A")), "rejected", "this node is not A"},
		"a long error":    {fails(errors.New(strings.Repeat("\x01é", maxFrame))), "rejected", "replica resync: "},
		"in doubt":        {fails(fmt.Errorf("the append: %w", ErrUncertain)), "uncertain", "outcome unknown"},
		"another replica": {edited(func(a *ReplicaResync) { a.Replica = inspectVolume }), "uncertain", "not for " + resyncReplica},
		"no checkpoint":   {edited(func(a *ReplicaResync) { a.Checkpoint = "" }), "uncertain", "no checkpoint"},
		"no serial":       {edited(func(a *ReplicaResync) { a.PolicySerial = 0 }), "uncertain", "no checkpoint, serial"},
		"no sequence":     {edited(func(a *ReplicaResync) { a.PolicySequence = 0 }), "uncertain", "sequence"},
	} {
		c, _, a := resyncConfig(t, x.hook)
		testServer(t, c)
		var r Response
		if err := json.Unmarshal([]byte(raws(t, c, resyncLine)), &r); err != nil {
			t.Fatal(name, err)
		}
		if (r.Error == "") != (x.says == "") || !strings.Contains(r.Error, x.says) || (r.Error == "") != (r.ReplicaResync != nil) {
			t.Errorf("%s: %+v", name, r)
		}
		if got := a.trail(); got != "replica-resync:requested replica-resync:"+x.outcome {
			t.Errorf("%s: %s", name, got)
		}
	}
	c, calls, a := resyncConfig(t, ordered)
	a.fail = 2
	testServer(t, c)
	if got, err := CallReplicaResync(t.Context(), c.SocketPath, resyncRequest()); err == nil || !strings.Contains(err.Error(), "outcome unknown; ask again (audit completion failed") || calls.Load() != 1 || got != (ReplicaResync{}) {
		t.Fatalf("%+v, %v", got, err)
	}
}

// One request runs at a time. A second one is refused at once and audited, other requests are
// served, denied ones too, and the end of the server cancels it.
func TestReplicaResyncOneAtATime(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	c, _, a := resyncConfig(t, func(ctx context.Context) (ReplicaResync, error) {
		started <- struct{}{}
		select {
		case <-finish:
			return resyncAnswer(), nil
		case <-ctx.Done():
			return ReplicaResync{}, ctx.Err()
		}
	})
	s := testServer(t, c)
	ask := func() chan error {
		done := make(chan error, 1)
		go func() {
			_, err := CallReplicaResync(t.Context(), c.SocketPath, resyncRequest())
			done <- err
		}()
		return done
	}
	first := ask()
	<-started
	if err := <-ask(); err == nil || !strings.HasPrefix(err.Error(), "busy: ") {
		t.Fatal(err)
	}
	if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil {
		t.Fatal(r, err)
	}
	if _, err := call(t, c, Request{Operation: "unknown"}); err == nil || !strings.Contains(err.Error(), "control denied") {
		t.Fatal(err)
	}
	finish <- struct{}{}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	last := ask()
	<-started
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-last; !strings.Contains(fmt.Sprint(err), ErrUncertain.Error()) {
		t.Fatal(err)
	}
	want := "replica-resync:requested replica-resync:denied unknown:denied replica-resync:applied replica-resync:requested replica-resync:uncertain"
	if got := a.trail(); got != want {
		t.Fatal(got)
	}
}

// The hook gets more than the 2 s of other requests, and exactly its limit.
func TestReplicaResyncTimeLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var trail auditTrail
		s := &Server{inspectCtx: t.Context(), config: Config{VolumeID: inspectVolume, Audit: trail.record, RequestResync: func(ctx context.Context, _, _ string) (ReplicaResync, error) {
			begin := time.Now()
			<-ctx.Done()
			if d := time.Since(begin); d != 2*time.Minute {
				t.Errorf("the hook had %v", d)
			}
			return ReplicaResync{}, ctx.Err()
		}}}
		r := s.requestResync(Peer{UID: uint32(os.Geteuid())}, resyncRequest())
		if !strings.Contains(r.Error, "outcome unknown") || r.ReplicaResync != nil || !strings.HasSuffix(trail.trail(), ":uncertain") {
			t.Fatalf("%+v, %s", r, trail.trail())
		}
	})
}

// At the end of its time the hook knows that it had not begun to write. The log says so then.
func TestReplicaResyncTimeEndsBeforeTheOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var trail auditTrail
		s := &Server{inspectCtx: t.Context(), config: Config{VolumeID: inspectVolume, Audit: trail.record, RequestResync: func(ctx context.Context, _, _ string) (ReplicaResync, error) {
			<-ctx.Done()
			return ReplicaResync{}, NotOrdered(ctx.Err())
		}}}
		r := s.requestResync(Peer{UID: uint32(os.Geteuid())}, resyncRequest())
		if r.Error != "replica resync: context deadline exceeded" || !strings.HasSuffix(trail.trail(), ":rejected") {
			t.Fatalf("%+v, %s", r, trail.trail())
		}
	})
	if err := NotOrdered(ErrUncertain); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	} else if outcome, _ := resyncOutcome(t.Context(), resyncRequest(), ReplicaResync{}, err); outcome != "uncertain" {
		t.Fatal("a doubt is told as a refusal")
	}
}

// A hook that takes longer than the connection's first deadline is still answered.
func TestReplicaResyncLongerThanOthers(t *testing.T) {
	t.Parallel()
	c, _, _ := resyncConfig(t, func(context.Context) (ReplicaResync, error) {
		time.Sleep(ioTimeout + 300*time.Millisecond)
		return resyncAnswer(), nil
	})
	testServer(t, c)
	if got, err := CallReplicaResync(t.Context(), c.SocketPath, resyncRequest()); err != nil || got != resyncAnswer() {
		t.Fatalf("%+v, %v", got, err)
	}
}
