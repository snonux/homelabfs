package admin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const reviewInspectLine = `{"version":1,"operation":"replica-inspect","volume":"` + inspectVolume + `","slot":7}`

// A daemon with a snapshot, loss or emergency service reads its requests by another way. The
// inspection has the same rules there: the level, the strict form, one at a time.
func TestReviewInspectBesideOtherServices(t *testing.T) {
	asked := 0
	c := inspectConfig(t, func(context.Context, string, uint64) (ReplicaInspection, error) {
		asked++
		return inspectAnswer(), nil
	})
	c.BackupRelease = &BackupReleaseHook{}
	level := true
	c.Authorize = func(Peer, Level) bool { return level }
	testServer(t, c)
	if got, err := CallReplicaInspect(t.Context(), c.SocketPath, inspectRequest()); err != nil || got != inspectAnswer() {
		t.Fatal(got, err)
	}
	level = false
	if raw := raws(t, c, reviewInspectLine); !strings.Contains(raw, "permission denied") || strings.Contains(raw, "digest") || asked != 1 {
		t.Fatal(raw, asked)
	}
	level = true
	for _, line := range []string{
		`{"version":1,"Operation":"replica-inspect","volume":"` + inspectVolume + `","slot":7}`,
		`{"version":1,"operation":"status","operation":"replica-inspect","volume":"` + inspectVolume + `","slot":7}`,
		`{"version":1,"operation":"replica-inspect","volume":"` + inspectVolume + `","slot":7,"slot":8}`,
		`{"version":1,"operation":"replica-inspect","volume":"` + inspectVolume + `","slot":7.0}`,
		`{"version":1,"operation":"replica-inspect","volume":"` + inspectVolume + `","slot":18446744073709551616}`,
		`{"version":1,"operation":"replica-inspect","volume":"` + inspectVolume + `","slot":7,"target":"x"}`,
	} {
		if raw := raws(t, c, line); !strings.Contains(raw, `"error"`) || strings.Contains(raw, "digest") {
			t.Errorf("%s: %s", line, raw)
		}
	}
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
}

// A hook that does not hear its context, as on a disk that hangs: other requests go on, the next
// inspection is busy, the end of the server waits, and after it nothing is held.
func TestReviewInspectThatHangs(t *testing.T) {
	started, disk := make(chan struct{}), make(chan struct{})
	c := inspectConfig(t, func(ctx context.Context, _ string, _ uint64) (ReplicaInspection, error) {
		close(started)
		<-disk
		return inspectAnswer(), nil // a digest after the end: too late, or right
	})
	s := testServer(t, c)
	got := make(chan error, 1)
	gone, leave := context.WithCancel(t.Context())
	go func() { _, err := CallReplicaInspect(gone, c.SocketPath, inspectRequest()); got <- err }()
	<-started
	leave() // the caller goes away
	if err := <-got; !errors.Is(err, context.Canceled) && err == nil {
		t.Fatal(err)
	}
	for range 3 {
		if raw := raws(t, c, reviewInspectLine); !strings.Contains(raw, "busy: ") {
			t.Fatal(raw)
		}
		if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil {
			t.Fatal(r, err)
		}
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		t.Fatal("the server ended while its hook ran", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(disk)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if !s.inspecting.TryLock() {
		t.Error("the place of an inspection is still held")
	}
}

// What a client refuses as an answer.
func TestReviewInspectAnswerForm(t *testing.T) {
	a := inspectAnswer()
	for name, change := range map[string]func(*ReplicaInspection){
		"upper case digest": func(a *ReplicaInspection) { a.Digest = strings.ToUpper(a.Digest[:63]) + "F" },
		"short digest":      func(a *ReplicaInspection) { a.Digest = a.Digest[1:] },
		"slot 0":            func(a *ReplicaInspection) { a.Slot = 0 },
	} {
		b := a
		change(&b)
		if b.answers(inspectRequest()) == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
