package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/csihost"
	"git.buetow.org/homelabfs/internal/csirecord"
)

type reviewLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *reviewLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *reviewLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// TestReviewRefusalIsLogged: the spec says of a Stage without a proof that "the log has
// the reason".
func TestReviewRefusalIsLogged(t *testing.T) {
	allowGuestVM(t)
	r := newCSIRig(t)
	vm := &vmLaunches{now: "run 1", notClient: errors.New("the bridge does not know the guest")}
	old := openLaunches
	t.Cleanup(func() { openLaunches = old })
	openLaunches = func(string, netip.Addr) (csihost.Launches, error) { return vm, nil }
	r.file.GuestVM = "rocky"
	r.save()
	r.init()
	ctx, cancel := context.WithCancel(t.Context())
	log, done := &reviewLog{}, make(chan error, 1)
	pr, pw := io.Pipe()
	go func() {
		err := Run(ctx, []string{"nfs-serve", "--config", r.config, "--disposable-validation"}, pw, log)
		_ = pw.CloseWithError(io.EOF)
		done <- err
	}()
	var ready map[string]any
	if err := json.NewDecoder(pr).Decode(&ready); err != nil {
		cancel()
		t.Fatal(err, <-done)
	}
	for range 3 {
		if e := r.stageBoot(csirecord.ID(uuidN(43))); e == nil || e.Reason != "guest-not-client" {
			t.Error(e)
		}
	}
	st := r.status()
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
	t.Log("status meanwhile: ready", st.Ready, st.Reason)
	if !strings.Contains(log.String(), "does not know the guest") {
		t.Errorf("the reason is nowhere in the log:\n%s", log.String())
	}
}
