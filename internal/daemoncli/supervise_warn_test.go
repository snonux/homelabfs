//go:build linux

package daemoncli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// What SIGHUP's warning rests on (review 1 of task 7c5, N12).

// warns runs f and checks which of the warnings it logs; "" is none.
func warns(t *testing.T, log *strings.Builder, what, want string, f func()) {
	t.Helper()
	log.Reset()
	f()
	for _, text := range []string{sighupIO, sighupMarked, sighupUnsure} {
		if got := strings.Contains(log.String(), text); got != (text == want) {
			t.Errorf("%s: %s", what, log)
		}
	}
}

// TestWarnRestartAsksOnceMore: what the daemon says now counts, not what it said before, and
// without its answer there is a doubt.
func TestWarnRestartAsksOnceMore(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	stage := r.stage().Stage
	s, log := inProcess(t, r)
	s.claimIO = stage
	warns(t, log, "healthy by now", "", func() { s.warnRestart(t.Context(), os.Getpid()) })
	if s.claimIO != 0 {
		t.Error("the old answer stays:", s.claimIO)
	}
	warns(t, log, "another process answers", sighupUnsure, func() { s.warnRestart(t.Context(), os.Getpid()+1) })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestWarnStartWithoutStage: what the dead daemon said is about a stage that is still recorded,
// or it is no reason to warn.
func TestWarnStartWithoutStage(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	s, log := inProcess(t, r)
	f := &refusal{s: s, cancel: func() {}}
	s.claimIO = 1
	warns(t, log, "no stage", "", func() { f.warnStart(t.Context()) })

	_, stop := startNFSServe(t, r.config)
	stage := r.stage().Stage
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	s.claimIO = stage
	warns(t, log, "this stage, no host API", sighupIO, func() { f.warnStart(t.Context()) })
	s.claimIO = stage + 1
	warns(t, log, "another stage, no host API", sighupUnsure, func() { f.warnStart(t.Context()) })
	if s.claimIO != 0 {
		t.Error("still about another stage:", s.claimIO)
	}
}

// settle waits until the host API knows about the claim, and ends it: then nothing else logs.
func (a *refusingAPI) settle(t *testing.T) {
	t.Helper()
	settled := func() bool {
		_, io := a.backend.ClaimIO()
		st, err := a.backend.Status(t.Context(), csirecord.ID{}, "")
		return io || err == nil && st.Authority.Check() == nil
	}
	for deadline := time.Now().Add(30 * time.Second); !settled(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never settled")
		}
	}
	a.cancel()
	<-a.ended
}

// TestWarnStartAsksTheHostAPI: once the refusing host API has settled, its look at the claim
// is the answer. Before that it knows nothing.
func TestWarnStartAsksTheHostAPI(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	stage := r.stage().Stage
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	// The records as they are without the mark that the host API will write.
	unmarked := t.TempDir()
	if err := os.Chmod(unmarked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(unmarked, "records"), os.DirFS(filepath.Join(r.file.Dir, "records"))); err != nil {
		t.Fatal(err)
	}
	own := r.claims
	for _, c := range []struct {
		what   string
		claims *csirecord.MemoryClaims
		want   string
	}{{"names the stage", own, ""}, {"another worker's", r.othersClaim(), sighupIO}} {
		r.claims = c.claims
		s, log := inProcess(t, r)
		f := &refusal{s: s, cancel: func() {}}
		f.listening.Store(true)
		a, err := s.openAPI(t.Context(), f.listening.Load)
		if err != nil {
			t.Fatal(err)
		}
		f.api = a
		s.rec.file.Dir = unmarked
		warns(t, log, c.what+", not settled", sighupUnsure, func() { f.warnStart(t.Context()) })
		a.run(t.Context(), s)
		a.settle(t)
		warns(t, log, c.what, c.want, func() { f.warnStart(t.Context()) })
		if want := map[string]uint64{sighupIO: stage}[c.want]; s.claimIO != want {
			t.Errorf("%s: stage %d, want %d", c.what, s.claimIO, want)
		}
		s.rec.close()
	}
}

// TestWarnSlowStart: with the key a start that took more than a quarter of a restart's time is
// told, so that a history that grows is seen before a restart ends as IO (8m5, K3).
func TestWarnSlowStart(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	s, log := inProcess(t, r)
	for _, x := range []struct {
		judges bool
		took   time.Duration
		warned bool
	}{
		{true, superviseRestart/slowStart + time.Second, true},
		{true, superviseRestart/slowStart - 5*time.Second, false},
		{false, superviseRestart, false},
	} {
		s.judges = x.judges
		d := sleeping(t, s)
		d.begun = time.Now().Add(-x.took)
		log.Reset()
		d.serving(t.Context())
		d.watch.stop()
		if got := strings.Contains(log.String(), startSlow); got != x.warned || !strings.Contains(log.String(), "start_ms=") {
			t.Errorf("%+v: %s", x, log)
		}
	}
}
