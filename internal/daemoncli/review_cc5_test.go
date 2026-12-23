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

// TestReviewRefusalIsLogged (review of task cc5, round 1): the daemon's log has the reason
// of a Stage without a proof, once, and the metric shows it until there is a proof. Without
// guest_vm there is no such metric.
func TestReviewRefusalIsLogged(t *testing.T) {
	allowGuestVM(t)
	fastSampler(t)
	r := newCSIRig(t)
	vm := &vmLaunches{now: "run 1", notClient: errors.New("the bridge does not know the guest")}
	old := openLaunches
	t.Cleanup(func() { openLaunches = old })
	openLaunches = func(string, netip.Addr) (csihost.Launches, error) { return vm, nil }
	r.file.GuestVM = "rocky"
	r.save()
	r.init()
	withRawKey(t, r.config, "metrics", true)
	const metric = "homelabfs_csi_guest_refused"
	dir := textfileDir(t)
	shows := func(text string) func() bool {
		return func() bool {
			if out, err := runCLI(t, "metrics", "--config", r.config, "--textfile", dir); err != nil {
				t.Fatal(out, err)
			}
			return strings.Contains(readTextfile(t, dir, r.c), text)
		}
	}
	value := func(v string) string {
		return metric + `{node="` + r.c.NodeID + `",volume="` + r.c.VolumeID + `"} ` + v + "\n"
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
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
	awaitCLI(t, "nothing refused yet", shows(value("0")))
	boot := csirecord.ID(uuidN(43))
	for range 3 {
		if e := r.stageBoot(boot); e == nil || e.Reason != "guest-not-client" {
			t.Error(e)
		}
	}
	if st := r.status(); !st.Ready {
		t.Error("not ready, so the driver would not ask again:", st.Reason)
	}
	awaitCLI(t, "refused", shows(value("1")))
	vm.proof(nil)
	if e := r.stageBoot(boot); e != nil {
		t.Error(e)
	}
	awaitCLI(t, "proved", shows(value("0")))
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if n := strings.Count(log.String(), "does not know the guest"); n != 1 {
		t.Errorf("the reason is %d times in the log:\n%s", n, log.String())
	}

	r.file.GuestVM = ""
	r.save()
	_, stop := startNFSServe(t, r.config)
	if !shows("homelabfs_up")() || shows(metric)() {
		t.Error("the metric is there without guest_vm")
	}
	if err := stop(); err != nil {
		t.Error(err)
	}
}
