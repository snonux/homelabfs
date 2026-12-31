package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const inspectVolume = "07070707-0707-4707-8707-070707070707"

func inspectRequest() ReplicaInspectRequest {
	return ReplicaInspectRequest{Volume: inspectVolume, Slot: 7}
}

func inspectAnswer() ReplicaInspection {
	return ReplicaInspection{Node: "node", Volume: inspectVolume, Slot: 7, Certificate: CertificateOfSlot{StreamOrigin: "a", StreamJournal: "j", Sequence: 21, SHA256: strings.Repeat("c", 64)},
		Received: 7, Durable: 7, Applied: 7, JournalReceived: 25, JournalDurable: 21, Digest: strings.Repeat("d", 64), Objects: 2, Bytes: 3}
}

// inspectConfig is a server with the hook; the audit fails the test, as a read has none.
func inspectConfig(t *testing.T, hook func(context.Context, string, uint64) (ReplicaInspection, error)) Config {
	c := testConfig(t)
	c.InspectReplica = hook
	c.Audit = func(context.Context, Event) error { t.Error("a read was audited"); return nil }
	return c
}

// raws sends one line and returns the answer's bytes.
func raws(t *testing.T, c Config, line string) string {
	t.Helper()
	conn, err := net.Dial("unix", c.SocketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(got))
}

// The exact request and answer: both are an interface to the smoke adapter.
func TestReplicaInspectOnTheWire(t *testing.T) {
	for name, more := range map[string]func(*Config){"plain": func(*Config) {}, "beside loss": func(c *Config) {
		c.Loss = func(context.Context, Peer, LossRequest) (LossReply, error) { return LossReply{}, context.Canceled }
	}} {
		t.Run(name, func(t *testing.T) {
			c := inspectConfig(t, func(_ context.Context, volume string, slot uint64) (ReplicaInspection, error) {
				a := inspectAnswer()
				a.Volume, a.Slot = volume, slot
				return a, nil
			})
			more(&c)
			testServer(t, c)
			got := raws(t, c, `{"version":1,"operation":"replica-inspect","volume":"`+inspectVolume+`","slot":7}`)
			want := `{"version":1,"replica_inspection":{"node":"node","volume":"` + inspectVolume + `","slot":7,"certificate":{"stream_origin":"a","stream_journal":"j","sequence":21,"sha256":"` + strings.Repeat("c", 64) +
				`"},"received":7,"durable":7,"applied":7,"journal_received":25,"journal_durable":21,"digest":"` + strings.Repeat("d", 64) + `","objects":2,"bytes":3}}`
			if got != want {
				t.Fatalf("\n%s\n%s", got, want)
			}
			if a, err := CallReplicaInspect(t.Context(), c.SocketPath, inspectRequest()); err != nil || a != inspectAnswer() {
				t.Fatalf("%+v, %v", a, err)
			}
		})
	}
}

// A view that began at a checkpoint names it behind all that was there before.
func TestReplicaInspectNamesItsStart(t *testing.T) {
	want := inspectAnswer()
	want.Checkpoint = CheckpointOfView{SHA256: strings.Repeat("e", 64), Slot: 5}
	c := inspectConfig(t, func(context.Context, string, uint64) (ReplicaInspection, error) { return want, nil })
	testServer(t, c)
	got := raws(t, c, `{"version":1,"operation":"replica-inspect","volume":"`+inspectVolume+`","slot":7}`)
	if end := `,"bytes":3,"checkpoint":{"sha256":"` + strings.Repeat("e", 64) + `","slot":5}}}`; !strings.HasSuffix(got, end) {
		t.Fatal(got)
	}
	if a, err := CallReplicaInspect(t.Context(), c.SocketPath, inspectRequest()); err != nil || a != want {
		t.Fatalf("%+v, %v", a, err)
	}
}

// Behind a takeover the answer also names what the authority began with, behind all that was there before.
func TestReplicaInspectNamesItsBase(t *testing.T) {
	want := inspectAnswer()
	want.Base = strings.Repeat("b", 64)
	c := inspectConfig(t, func(context.Context, string, uint64) (ReplicaInspection, error) { return want, nil })
	testServer(t, c)
	got := raws(t, c, `{"version":1,"operation":"replica-inspect","volume":"`+inspectVolume+`","slot":7}`)
	if end := `,"bytes":3,"base":"` + want.Base + `"}}`; !strings.HasSuffix(got, end) {
		t.Fatal(got)
	}
	if a, err := CallReplicaInspect(t.Context(), c.SocketPath, inspectRequest()); err != nil || a != want {
		t.Fatalf("%+v, %v", a, err)
	}
}

// Without the hook, and so on every daemon that does not know the request, there is no
// answer about a replica: the fields make the request invalid, and the bare name is an
// unknown operation, denied and audited.
func TestReplicaInspectOffByDefault(t *testing.T) {
	c, a := testConfig(t), &auditTrail{}
	c.Audit = a.record
	testServer(t, c)
	if got, err := CallReplicaInspect(t.Context(), c.SocketPath, inspectRequest()); err == nil || err.Error() != "invalid request" || got != (ReplicaInspection{}) {
		t.Fatalf("%+v, %v", got, err)
	}
	if r, err := call(t, c, Request{Operation: OpReplicaInspect}); err == nil || err.Error() != "control denied or unsupported" || r.ReplicaInspection != nil {
		t.Fatalf("%+v, %v", r, err)
	}
	if got := a.trail(); got != "replica-inspect:denied" {
		t.Fatal(got)
	}
}

func TestReplicaInspectStrictRequest(t *testing.T) {
	c := inspectConfig(t, func(context.Context, string, uint64) (ReplicaInspection, error) {
		t.Error("the hook got an invalid request")
		return inspectAnswer(), nil
	})
	testServer(t, c)
	good := `{"version":1,"operation":"replica-inspect","volume":"` + inspectVolume + `","slot":7}`
	for name, x := range map[string][2]string{
		"no slot":             {`,"slot":7`, ``},
		"slot 0":              {`"slot":7`, `"slot":0`},
		"negative slot":       {`"slot":7`, `"slot":-7`},
		"part of a slot":      {`"slot":7`, `"slot":7.5`},
		"slot as text":        {`"slot":7`, `"slot":"7"`},
		"null slot":           {`"slot":7`, `"slot":null`},
		"two slots":           {`"slot":7`, `"slot":7,"slot":8`},
		"another spelling":    {`"slot"`, `"Slot"`},
		"no volume":           {`"volume":"` + inspectVolume + `",`, ``},
		"zero volume":         {inspectVolume, "00000000-0000-0000-0000-000000000000"},
		"volume in capitals":  {`"volume":"0`, `"volume":"A`},
		"another version":     {`"version":1`, `"version":2`},
		"a field of controls": {`"slot":7`, `"slot":7,"fault":"x"`},
		"more data":           {`"slot":7}`, `"slot":7}{}`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := raws(t, c, strings.Replace(good, x[0], x[1], 1)); got != `{"version":1,"error":"invalid request"}` {
				t.Fatal(got)
			}
		})
	}
	// The client refuses the same before it dials.
	for _, r := range []ReplicaInspectRequest{{Volume: inspectVolume}, {Slot: 7}, {Volume: "x", Slot: 7}} {
		if _, err := CallReplicaInspect(t.Context(), "/nowhere", r); err == nil || !strings.Contains(err.Error(), "admin: ") {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

// An error is an error and never has a digest with it, and neither does an answer that is
// not the one that was asked for.
func TestReplicaInspectFailures(t *testing.T) {
	bad := func(edit func(*ReplicaInspection)) func(context.Context, string, uint64) (ReplicaInspection, error) {
		return func(context.Context, string, uint64) (ReplicaInspection, error) {
			a := inspectAnswer()
			edit(&a)
			return a, nil
		}
	}
	for name, x := range map[string]struct {
		hook func(context.Context, string, uint64) (ReplicaInspection, error)
		want string
	}{
		"an error beside a digest": {func(context.Context, string, uint64) (ReplicaInspection, error) {
			return inspectAnswer(), errors.New("slot 7 is not here yet")
		}, "slot 7 is not here yet"},
		"a long error": {func(context.Context, string, uint64) (ReplicaInspection, error) {
			return ReplicaInspection{}, errors.New(strings.Repeat("\x01é", maxFrame))
		}, "replica inspection: "},
		"another slot":        {bad(func(a *ReplicaInspection) { a.Slot++ }), "slot 8"},
		"another volume":      {bad(func(a *ReplicaInspection) { a.Volume = "x" }), "of volume x"},
		"no node":             {bad(func(a *ReplicaInspection) { a.Node = "" }), "no node"},
		"no digest":           {bad(func(a *ReplicaInspection) { a.Digest = "" }), "no node, digest"},
		"no certificate":      {bad(func(a *ReplicaInspection) { a.Certificate.SHA256 = "" }), "certificate"},
		"received before it":  {bad(func(a *ReplicaInspection) { a.Received-- }), "before its slot"},
		"durable before it":   {bad(func(a *ReplicaInspection) { a.Durable-- }), "before its slot"},
		"applied before it":   {bad(func(a *ReplicaInspection) { a.Applied-- }), "before its slot"},
		"begins behind it":    {bad(func(a *ReplicaInspection) { a.Checkpoint = CheckpointOfView{strings.Repeat("e", 64), 8} }), "begins with a checkpoint"},
		"a base that is none": {bad(func(a *ReplicaInspection) { a.Base = "b" }), "no digest"},
		"begins nowhere":      {bad(func(a *ReplicaInspection) { a.Checkpoint.Slot = 5 }), "begins with a checkpoint"},
		"certificate not yet": {bad(func(a *ReplicaInspection) { a.JournalDurable = 20 }), "before its slot"},
	} {
		t.Run(name, func(t *testing.T) {
			c := inspectConfig(t, x.hook)
			testServer(t, c)
			raw := raws(t, c, `{"version":1,"operation":"replica-inspect","volume":"`+inspectVolume+`","slot":7}`)
			var got map[string]any
			if err := json.Unmarshal([]byte(raw), &got); err != nil || len(got) != 2 || !strings.Contains(got["error"].(string), x.want) {
				t.Fatalf("%.300s, %v", raw, err)
			}
			if a, err := CallReplicaInspect(t.Context(), c.SocketPath, inspectRequest()); err == nil || a != (ReplicaInspection{}) {
				t.Fatalf("%+v, %v", a, err)
			}
		})
	}
}

func TestReplicaInspectNeedsTheReadLevel(t *testing.T) {
	c := inspectConfig(t, func(context.Context, string, uint64) (ReplicaInspection, error) {
		t.Error("asked without the level")
		return inspectAnswer(), nil
	})
	c.Authorize = func(_ Peer, l Level) bool { return l != Read }
	testServer(t, c)
	if _, err := CallReplicaInspect(t.Context(), c.SocketPath, inspectRequest()); err == nil || err.Error() != "permission denied" {
		t.Fatal(err)
	}
}

// One inspection runs at a time; a second one is answered at once, other requests are served
// as before, and after the first one the next is served. The end of the server cancels it.
func TestReplicaInspectOneAtATime(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	c := inspectConfig(t, func(ctx context.Context, _ string, _ uint64) (ReplicaInspection, error) {
		started <- struct{}{}
		select {
		case <-finish:
			return inspectAnswer(), nil
		case <-ctx.Done():
			return ReplicaInspection{}, ctx.Err()
		}
	})
	s := testServer(t, c)
	ask := func() chan error {
		done := make(chan error, 1)
		go func() {
			_, err := CallReplicaInspect(t.Context(), c.SocketPath, inspectRequest())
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
	finish <- struct{}{}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	last := ask()
	<-started
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-last; err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatal(err)
	}
}

// An inspection that takes longer than the 2 s of the other requests is answered.
func TestReplicaInspectLongerThanOthers(t *testing.T) {
	t.Parallel()
	c := inspectConfig(t, func(context.Context, string, uint64) (ReplicaInspection, error) {
		time.Sleep(ioTimeout + 300*time.Millisecond)
		return inspectAnswer(), nil
	})
	testServer(t, c)
	if got, err := CallReplicaInspect(t.Context(), c.SocketPath, inspectRequest()); err != nil || got != inspectAnswer() {
		t.Fatalf("%+v, %v", got, err)
	}
}

// The hook gets exactly its time limit. The clock is that of the bubble, so the socket is
// made outside it and serveInspect is called directly. The limit of a real daemon is 30 s.
func TestReplicaInspectTimeLimit(t *testing.T) {
	dir := testConfig(t).SocketPath
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: dir, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: dir, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	synctest.Test(t, func(t *testing.T) {
		c := Config{InspectReplica: func(ctx context.Context, _ string, _ uint64) (ReplicaInspection, error) {
			begin := time.Now()
			<-ctx.Done()
			if d := time.Since(begin); d != inspectSlowdown*30*time.Second {
				t.Errorf("the hook had %v", d)
			}
			return ReplicaInspection{}, ctx.Err()
		}}
		s := &Server{config: c, inspectCtx: t.Context()}
		r, ok := s.serveInspect(conn, Peer{UID: uint32(os.Geteuid())}, []byte(`{"version":1,"operation":"replica-inspect","volume":"`+inspectVolume+`","slot":7}`))
		if !ok || !strings.Contains(r.Error, "deadline exceeded") || r.ReplicaInspection != nil {
			t.Fatalf("%+v", r)
		}
	})
}
