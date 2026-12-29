package daemoncli

// Attacks of the independent review of T9e at a daemon (docs/reviews/REVIEW-ad5-t3.md, "T9e"). A test with Shows in its name
// passes while the finding is there.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

func startOf(c Config) admin.TakeoverRequest {
	return admin.TakeoverRequest{Operation: admin.OpTakeoverStart, ExpectedNode: c.NodeID, Volume: c.VolumeID, LostNode: uuidN(77).String(), Authority: strings.Repeat("0", 64)}
}

// As the daemon is released. A person moved the damaged directory and gives the next command, as the status says. The log is not
// opened again, and the status goes on naming a directory that is not there.
func TestReviewT9eShowsARefusedStartOpensNoLog(t *testing.T) {
	s := aloneWithRights(t)
	c := s.configs[0]
	bad := "asks-v1/" + uuidN(1).String() + "/" + uuidN(60).String()
	name := filepath.Join(c.ControlDir, bad, "a00000000000000000001.hfsnask")
	if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, []byte("no record"), 0o600)); err != nil {
		t.Fatal(err)
	}
	s.startOne(0, takeoverOptions())
	defer func() { s.stopOne(0) }()
	if err := os.Rename(filepath.Join(c.ControlDir, bad), filepath.Join(t.TempDir(), "kept")); err != nil {
		t.Fatal(err)
	}
	r, err := admin.CallTakeoverCommand(t.Context(), filepath.Join(c.ControlDir, serveAdminSocket), startOf(c))
	if err != nil || len(r.Refused) != 1 || r.Refused[0].Name != takeoverNotBuilt {
		t.Fatalf("%+v, %v", r, err)
	}
	if at := controllerOf(t, c); at.State != "LOG_UNREADABLE" || at.Directory != bad || !strings.Contains(at.Needs, "The next command opens the log again") {
		t.Fatalf("cured: %+v", at)
	}
}

// The attempt runs and waits for a node, and an error of an earlier read is still kept (TestReviewT9eShowsAnErrorThatIsOverStays).
func TestReviewT9eShowsTheStatusAsksToMoveALiveLog(t *testing.T) {
	dir := t.TempDir()
	name := "asks-v1/" + uuidN(1).String() + "/" + uuidN(60).String()
	if err := errors.Join(os.MkdirAll(filepath.Join(dir, name), 0o700), os.WriteFile(filepath.Join(dir, name, "a00000000000000000001.hfsnask"), []byte("no record"), 0o600)); err != nil {
		t.Fatal(err)
	}
	root, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	_, damage := participant.OpenAskStore(t.Context(), root, uuidN(1), record.Launch{Node: uuidN(4), Incarnation: uuidN(5)})
	at := takeover.At{Runs: true, Stand: takeover.Stand{Attempt: uuidN(60), Step: "D3", Hold: transition.Waiting, Reason: "no-answer:" + uuidN(4).String()},
		LastErr: damage, ErrAt: time.Now()}
	if got := shownController(at); got.Directory != name || !strings.Contains(got.Needs, "move "+name) || !got.Runs {
		t.Fatalf("cured: %+v", got)
	}
}

// Without the certificate the command does not go through the Runner, so an audit whose disk hangs holds it, and with it the end of
// the admin server, past its time. TakeoverHook says that it returns.
func TestReviewT9eShowsAnAuditThatHangsHoldsTheCommand(t *testing.T) {
	c := Config{VolumeID: uuidN(7).String(), NodeID: uuidN(2).String()}
	control := &takeoverControl{c: c, log: slog.New(slog.DiscardHandler)}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	block, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = control.command(ctx, startOf(c), func(context.Context, string) error { <-block; return nil })
	}()
	select {
	case <-done:
		t.Fatal("cured")
	case <-time.After(2500 * time.Millisecond):
	}
	close(block)
	<-done
}

// No request lifts the refusal: neither each option that there is, nor a name for the switch. Nothing is made but the audit.
func TestReviewT9eNoRequestBeginsATakeover(t *testing.T) {
	s := aloneWithRights(t)
	c := s.configs[0]
	s.startOne(0, takeoverOptions())
	defer func() { s.stopOne(0) }()
	socket := filepath.Join(c.ControlDir, serveAdminSocket)
	all := startOf(c)
	all.OnB, all.Supersede, all.NodeGone = true, []string{uuidN(60).String()}, []string{uuidN(3).String()}
	for range 2 { // also as a repeated one
		if r, err := admin.CallTakeoverCommand(t.Context(), socket, all); err != nil || len(r.Refused) != 1 || r.Refused[0].Name != takeoverNotBuilt || r.Attempt != "" {
			t.Fatalf("%+v, %v", r, err)
		}
		if _, err := admin.CallTakeoverCommand(t.Context(), socket, endOf(c)); err == nil {
			t.Fatal("an end of nothing")
		}
	}
	for _, key := range []string{"unfinished_takeover", "unfinishedTakeover", "UnfinishedTakeover", "all_origin_takeover_unfinished"} {
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		m[key] = true
		if raw, err = json.Marshal(m); err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(t.TempDir(), "c.json")
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(t.Context(), name); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("%s: %v", key, err)
		}
	}
	for _, dir := range []string{"transition-v1", "asks-v1/" + uuidN(1).String()} {
		if _, err := os.Stat(filepath.Join(c.ControlDir, dir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", dir, err)
		}
	}
}
