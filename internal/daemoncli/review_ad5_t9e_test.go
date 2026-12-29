package daemoncli

// Attacks of the independent review of T9e at a daemon (docs/reviews/REVIEW-ad5-t3.md, "T9e"). Those that showed a finding
// are turned round: they hold the cure.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

// As the daemon is released. A person moved the damaged directory and gives the next command, as the status says. It is refused,
// and the log is open again.
func TestReviewT9eARefusedStartOpensTheLog(t *testing.T) {
	s := aloneWithRights(t)
	c := s.configs[0]
	bad := "asks-v1/" + uuidN(1).String() + "/" + uuidN(60).String()
	name := filepath.Join(c.ControlDir, bad, "a00000000000000000001.hfsnask")
	if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, []byte("no record"), 0o600)); err != nil {
		t.Fatal(err)
	}
	s.startOne(0, takeoverOptions())
	defer func() { s.stopOne(0) }()
	if at := controllerOf(t, c); at.State != "LOG_UNREADABLE" || at.Directory != bad || !strings.Contains(at.Needs, "The next command opens the log again") {
		t.Fatalf("%+v", at)
	}
	if err := os.Rename(filepath.Join(c.ControlDir, bad), filepath.Join(t.TempDir(), "kept")); err != nil {
		t.Fatal(err)
	}
	r, err := admin.CallTakeoverCommand(t.Context(), filepath.Join(c.ControlDir, serveAdminSocket), startOf(c))
	if err != nil || len(r.Refused) != 1 || r.Refused[0].Name != takeoverNotBuilt {
		t.Fatalf("%+v, %v", r, err)
	}
	if at := controllerOf(t, c); at.State != "NO_ATTEMPT" || at.Directory != "" || r.Controller.State != "NO_ATTEMPT" {
		t.Fatalf("%+v, the reply %+v", at, r.Controller)
	}
}

// The attempt runs and waits for a node, and an error of an earlier read is still kept (TestReviewT9eAnErrorThatIsOverIsSaidToBe).
// The status shows it, and asks to move a directory only while it is of the last call.
func TestReviewT9eTheStatusMovesNoLiveLog(t *testing.T) {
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
	if got := shownController(at); got.Directory != "" || strings.Contains(got.Needs, "move ") || !got.Runs || got.LastError == "" || got.LastErrorAt == "" {
		t.Fatalf("%+v", got)
	}
	at.Fails = true
	if got := shownController(at); got.Directory != name || !strings.Contains(got.Needs, "move "+name) || !got.Runs {
		t.Fatalf("%+v", got)
	}
}

// Without the certificate too the command leaves an audit whose disk hangs behind, as TakeoverHook says that it returns. The
// next command is told what is at work, also if its own line in the audit hangs, and the end of the daemon that nothing may be closed.
func TestReviewT9eAnAuditThatHangsHoldsNoCommand(t *testing.T) {
	control := withoutRights(t)
	c := control.c
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	block := make(chan struct{})
	hangs := func(context.Context, string) error { <-block; return nil }
	for _, want := range []error{takeover.ErrHangs, takeover.ErrRuns, takeover.ErrRuns} {
		since := time.Now()
		if _, err := control.command(ctx, startOf(c), hangs); !errors.Is(err, want) || time.Since(since) > time.Minute {
			t.Fatalf("%v after %v, want %v", err, time.Since(since), want)
		}
	}
	control.patience = 10 * time.Millisecond
	if err := control.close(); !errors.Is(err, takeover.ErrHangs) {
		t.Fatal(err)
	}
	close(block)
	control.patience = time.Minute
	if err := control.close(); err != nil {
		t.Fatal(err)
	}
}

// withoutRights is the control of a daemon that has all_origin_takeover and no certificate of a controller.
func withoutRights(t *testing.T) *takeoverControl {
	t.Helper()
	c := Config{AllOriginTakeover: true, VolumeID: uuidN(7).String(), NodeID: uuidN(2).String()}
	control, err := (&replicationServe{log: slog.New(slog.DiscardHandler), opts: takeoverOptions()}).openTakeoverControl(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return control
}

// Each command has its line in the audit, also one that gets no turn: one beside another one, and one for another volume.
// Without the certificate the status shows no controller all the same.
func TestReviewT9eEachCommandIsInTheAudit(t *testing.T) {
	control := withoutRights(t)
	var mu sync.Mutex
	var lines []string
	audit := func(_ context.Context, outcome string) error {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, outcome)
		return nil
	}
	wrote := func(what string, want ...string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(lines, want) {
			t.Fatalf("%s: %q", what, lines)
		}
		lines = nil
	}
	r, err := control.command(t.Context(), startOf(control.c), audit)
	if err != nil || len(r.Refused) != 1 || r.Refused[0].Name != takeover.BlockNoClient || r.Controller != nil {
		t.Fatalf("%+v, %v", r, err)
	}
	wrote("one that is refused", "requested", "rejected")
	other := startOf(control.c)
	other.Volume = uuidN(8).String()
	if _, err := control.command(t.Context(), other, audit); err == nil || !strings.Contains(err.Error(), "is not the one of this daemon") {
		t.Fatal(err)
	}
	wrote("another volume", "rejected")
	_, err = takeover.Do(t.Context(), control.runner, "a command", func(ctx context.Context, _ takeover.Turn) (int, error) {
		if _, err := control.command(ctx, startOf(control.c), audit); !errors.Is(err, takeover.ErrRuns) {
			t.Error(err)
		}
		wrote("beside another one", "rejected")
		full := func(context.Context, string) error { return errors.New("full") }
		if _, err := control.command(ctx, startOf(control.c), full); !errors.Is(err, takeover.ErrRuns) || !strings.Contains(err.Error(), "full") {
			t.Error(err)
		}
		return 0, nil
	})
	if err := errors.Join(err, control.stop(), control.close()); err != nil {
		t.Fatal(err)
	}
	if _, err := control.command(t.Context(), startOf(control.c), audit); !errors.Is(err, takeover.ErrEnds) {
		t.Fatal(err)
	}
	wrote("behind the end")
}

// The way back to an older build is in the help of both commands, with the file as the daemon names it.
func TestReviewT9eTheHelpHasTheWayBack(t *testing.T) {
	for _, help := range []string{takeoverStartHelp, takeoverEndHelp} {
		if !strings.Contains(help, "An older build") || !strings.Contains(help, serveAdminAudit) || !strings.Contains(help, "move\n") {
			t.Fatal(help)
		}
	}
}

// What the reply of takeover-end says of the volume.
func TestReviewT9eTheNoteOfAnEnd(t *testing.T) {
	at := takeover.Stand{Attempt: uuidN(60)}
	if got := endNote(at); !strings.Contains(got, "the volume stays with it") {
		t.Fatal(got)
	}
	at.Dir = "transition-v1/x"
	if got := endNote(at); !strings.Contains(got, "is damaged") {
		t.Fatal(got)
	}
	at.Owner = uuidN(61)
	if got := endNote(at); !strings.Contains(got, uuidN(61).String()) || strings.Contains(got, "stays with it") {
		t.Fatal(got)
	}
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
