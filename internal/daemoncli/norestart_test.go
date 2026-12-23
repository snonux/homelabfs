package daemoncli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// writes keeps each write apart.
type writes struct{ all []string }

func (w *writes) Write(p []byte) (int, error) { w.all = append(w.all, string(p)); return len(p), nil }

// TestTeller: the ready line is always the first, the reason follows it once, and without the
// key the output is what it was.
func TestTeller(t *testing.T) {
	r := csiReady{nfsReady: nfsReady{Listen: "a<b"}, CSIListen: "c"}
	plain := &writes{}
	if err := json.NewEncoder(plain).Encode(r); err != nil {
		t.Fatal(err)
	}
	off := &writes{}
	var none *teller = newTeller(Config{NFSCSI: "/x"})
	none.no("nobody listens")
	if err := none.ready(off, r); err != nil || !slices.Equal(off.all, plain.all) || strings.Contains(off.all[0], "restart") {
		t.Errorf("key off: %q %v, want %q", off.all, err, plain.all)
	}
	none.no("nobody listens")
	if len(off.all) != 1 {
		t.Errorf("key off: %q", off.all)
	}
	for _, early := range []bool{true, false} {
		w, tell := &writes{}, newTeller(Config{NFSRestartAfterKill: true})
		if early {
			tell.no("first")
		}
		if err := tell.ready(w, r); err != nil {
			t.Fatal(err)
		}
		tell.no("first")
		tell.no("second")
		lines := strings.SplitAfter(strings.Join(w.all, ""), "\n")
		if len(lines) != 3 || !strings.Contains(lines[0], `"tells_no_restart":true`) || lines[1] != `{"no_restart":"first"}`+"\n" || early && len(w.all) != 1 {
			t.Errorf("early %v: %q", early, w.all)
		}
	}
}

// lines runs nfs-serve and gives its output line by line; stop is SIGTERM.
func (r *csiRig) lines() (next func(what string) string, stop func()) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	pr, pw := io.Pipe()
	out, done := make(chan string, 16), make(chan struct{})
	go func() {
		defer close(done)
		_ = Run(ctx, []string{"nfs-serve", "--config", r.config, "--disposable-validation"}, pw, io.Discard)
		_ = pw.Close()
	}()
	go func() {
		defer close(out)
		for s := bufio.NewScanner(pr); s.Scan(); {
			out <- s.Text()
		}
	}()
	r.t.Cleanup(func() { cancel(); <-done })
	return func(what string) string {
		r.t.Helper()
		select {
		case line := <-out:
			return line
		case <-time.After(30 * time.Second):
			r.t.Fatal(what, "no line")
			return ""
		}
	}, cancel
}

// TestCSIServeTellsNoRestart: a real daemon says why there should be no restart after it; one
// that has nothing to say, or that has not got the key, writes its ready line alone.
func TestCSIServeTellsNoRestart(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	sigs := withNFSSignals(t)
	const told, watchdog, another = `{"no_restart":"told to end"}`, `{"no_restart":"the volume is blocked: watchdog"}`, `{"no_restart":"the claim is another's"}`
	run := func(what string, act func(), want ...string) {
		t.Helper()
		next, stop := r.lines()
		if ready := next(what); !strings.Contains(ready, `"csi_dir"`) || strings.Contains(ready, "tells_no_restart") != r.c.NFSRestartAfterKill {
			t.Fatalf("%s: ready line %s", what, ready)
		}
		act()
		if len(want) > 0 && want[0] != told {
			if got := next(what); got != want[0] {
				t.Errorf("%s: %q, want %q", what, got, want[0])
			}
			want = want[1:]
		}
		stop()
		for _, line := range append(want, "") { // the last is the end of the output
			if got := next(what); got != line {
				t.Errorf("%s: at the end %q, want %q", what, got, line)
			}
		}
	}
	run("key off", func() { r.stage(); sigs <- syscall.SIGUSR1; r.refusing() })
	r.c.NFSRestartAfterKill = true
	writeAllOrigin(t, r.config, r.c)
	run("told to end", func() { r.stage() }, told)
	run("SIGUSR1", func() { sigs <- syscall.SIGUSR1 }, watchdog)
	r.claims = r.othersClaim()
	run("the first look at the claim", func() {}, another)
	if left := listing(t, r.file.Dir); slices.ContainsFunc(left, func(s string) bool { return !slices.Contains([]string{"records", "records/records", "stop"}, s) }) {
		t.Error("files", filepath.Join(r.file.Dir), left)
	}
}
