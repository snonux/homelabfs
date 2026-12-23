//go:build linux

package daemoncli

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// One server, one owner: what keeps the refusing host API and a daemon apart (task 7c5,
// review 1, N8 to N10).

// inProcess is a supervisor in this process that runs nothing yet, and its log.
func inProcess(t *testing.T, r *csiRig) (*supervisor, *strings.Builder) {
	t.Helper()
	c, err := loadExportConfig(t.Context(), r.config)
	if err != nil {
		t.Fatal(err)
	}
	n, err := nfsSettingsOf(c)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := openCSIDir(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rec.close)
	log := &strings.Builder{}
	return &supervisor{config: r.config, c: c, n: n, rec: rec, output: io.Discard, stderr: io.Discard, logger: slog.New(slog.NewTextHandler(log, nil))}, log
}

// TestSuperviseHandoverWaitsForAPI (N8): as long as something of the refusing host API is
// left that has the records open, SIGHUP starts no daemon. Here the close of its claim store
// hangs. The export goes on refusing, under the records' lock.
func TestSuperviseHandoverWaitsForAPI(t *testing.T) {
	r := etcdRig(t)
	hold := filepath.Join(filepath.Dir(r.config), "hold")
	s := supervise(t, r, "daemon", holdEnv+"="+hold)
	pid := s.want("serving", "").PID
	r.stage()
	kill(t, pid)
	s.want("refusing", "killed")
	r.adopted()
	put(t, hold, nil)
	s.signal(syscall.SIGHUP)
	s.logged("a call of the host API still runs", 1)
	s.logged("keeps refusing", 1)
	select {
	case st := <-s.states:
		t.Fatalf("a daemon beside the host API: %+v", st)
	case <-time.After(500 * time.Millisecond):
	}
	r.wantNFS("the API has not ended", nfs3StatusIO)
	if _, err := openCSI(t.Context(), r.c); err == nil || !strings.Contains(err.Error(), "another daemon uses") {
		t.Fatal("the records' lock:", err)
	}

	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	r.adopted() // once it has ended, a new one runs
	// Whatever the file says by now, the daemon must report the refusal.
	if err := writeStop(r.file.Dir, csihostapi.StopClean); err != nil {
		t.Fatal(err)
	}
	s.signal(syscall.SIGHUP)
	s.want("serving", "")
	if st := r.ready(); st.Stop != csihostapi.StopKilled {
		t.Fatalf("status %+v", st)
	}
	r.wantNFS("handed over", 0)
}

// TestRefusingAPINeedsThePort (N9): the host API runs only while this process has the
// export's port, and knows when it has lost it. Then no stage can end, because something
// else may serve it.
func TestRefusingAPINeedsThePort(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	s, _ := inProcess(t, r)
	f := &refusal{s: s, cancel: func() {}}
	f.tendAPI(t.Context())
	if f.api != nil || !f.apiNext.IsZero() {
		t.Fatal("a host API without the port")
	}
	f.listening.Store(true)
	f.tendAPI(t.Context())
	if f.api == nil {
		t.Fatal("no host API")
	}
	answer := func(want csihostapi.Answer) {
		t.Helper()
		if st, err := f.api.backend.Status(t.Context(), csirecord.ID{}, ""); err != nil || st.Answer != want {
			t.Fatalf("%+v %v, want %s", st, err, want)
		}
	}
	answer(csihostapi.AnswerRefusing)
	f.listening.Store(false)
	answer(csihostapi.AnswerWaiting)
	f.listening.Store(true)

	f.silent(errors.New("the listener is lost"))
	if f.listening.Load() {
		t.Fatal("still listening")
	}
	select {
	case <-f.api.ended:
	case <-time.After(30 * time.Second):
		t.Fatal("the host API goes on without the port")
	}

	has := false
	c := s.refusingBackend(&csiHost{file: s.rec.file}, r.volume, func() bool { return has })
	if err := c.Drop(t.Context()); !errors.Is(err, errNotListening) || c.Health() == csihost.Serving {
		t.Fatal("without the port:", err, c.Health())
	}
	has = true
	if err := c.Drop(t.Context()); err != nil || c.Health() != csihost.Serving {
		t.Fatal("with the port:", err, c.Health())
	}
}

// TestRefusingAPIOwnRecords (N10): the lock is on the directory that was opened. Another one
// under its name, or a look that still hangs on it, gives no host API.
func TestRefusingAPIOwnRecords(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	s, log := inProcess(t, r)
	f := &refusal{s: s, cancel: func() {}}
	f.listening.Store(true)
	s.records.busy.Store(true) // as by a markKilled that hangs
	f.tendAPI(t.Context())
	if f.api != nil || !strings.Contains(log.String(), "still hangs") {
		t.Fatal("beside another writer:", log)
	}
	s.records.busy.Store(false)

	if err := errors.Join(os.Rename(r.file.Dir, r.file.Dir+".old"), os.Mkdir(r.file.Dir, 0o700)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(r.file.Dir+".old", "records"), filepath.Join(r.file.Dir, "records")); err != nil {
		t.Fatal(err)
	}
	f.apiNext = time.Time{}
	f.tendAPI(t.Context())
	if f.api != nil || !strings.Contains(log.String(), "was replaced") {
		t.Fatal("another directory:", log)
	}
}

// TestAskBoth (N11): each of the two questions counts by itself.
func TestAskBoth(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	s, _ := inProcess(t, r)
	oldAnswer, oldOperation := superviseAnswer, superviseOperation
	t.Cleanup(func() { superviseAnswer, superviseOperation = oldAnswer, oldOperation })
	superviseAnswer = time.Second
	if a := s.ask(t.Context(), os.Getpid()); a.err != nil || a.csi == nil {
		t.Fatalf("%+v", a)
	}
	superviseOperation = -1
	if a := s.ask(t.Context(), os.Getpid()); a.err == nil || !strings.Contains(a.err.Error(), "one operation") {
		t.Errorf("a hung worker: %+v", a)
	}
	superviseOperation = oldOperation
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n := *s.n
	n.listen = netip.MustParseAddrPort(silent.Addr().String())
	s.n = &n
	if a := s.ask(t.Context(), os.Getpid()); a.err == nil || !strings.Contains(a.err.Error(), "the export") {
		t.Errorf("a silent export: %+v", a)
	}
	if err := errors.Join(silent.Close(), stop()); err != nil {
		t.Fatal(err)
	}

	d := &child{s: s, hung: "it hung"}
	d.reaped(errors.New("signal: killed"))
	if !strings.Contains(s.reason, "it hung") || !strings.Contains(s.reason, "killed") {
		t.Errorf("reason %q", s.reason)
	}
}
