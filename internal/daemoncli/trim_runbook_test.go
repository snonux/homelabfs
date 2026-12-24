package daemoncli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task rc5: every message that docs/Trim-runbook.md quotes is the real one, and
// its steps lead where it says.

// trimVariables are the page's names for what differs between volumes.
var trimVariables = []struct {
	pattern *regexp.Regexp
	name    string
}{
	{regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`), "UUID"},
	{regexp.MustCompile(`\b[0-9]+\b`), "N"},
}

// inTrimRunbook requires that the page has said as a line of a quoted block, or
// between backquotes.
func inTrimRunbook(t *testing.T, said string) {
	t.Helper()
	if said == "" { // the page has empty lines
		t.Error("the message did not come")
		return
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "Trim-runbook.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range trimVariables {
		said = v.pattern.ReplaceAllString(said, v.name)
	}
	if page := string(raw); !strings.Contains(page, "\n"+said+"\n") && !strings.Contains(page, "`"+said+"`") {
		t.Errorf("not in the runbook:\n%s", said)
	}
}

// serviceLog collects the start lines of the volume's service.
func serviceLog(t *testing.T) func(part string) string {
	t.Helper()
	var out bytes.Buffer
	flags := log.Flags()
	log.SetOutput(&out)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(os.Stderr); log.SetFlags(flags) })
	return func(part string) (found string) {
		for line := range strings.Lines(out.String()) {
			if strings.Contains(line, part) {
				found = strings.TrimSpace(line)
			}
		}
		out.Reset()
		return found
	}
}

func try(t *testing.T, l *localService, cmd fsapi.Command) fsapi.Errno {
	t.Helper()
	cmd.Mount = l.service.FrontendInfo().Volume
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := l.service.Dispatch(t.Context(), r, cmd); err != nil {
		t.Fatal(err)
	}
	result, err := r.Completion().Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return result.Code
}

// makeFile makes an empty file and drops every reference to it: each keeps room
// for its release while it lasts.
func makeFile(t *testing.T, l *localService, name string) fsapi.Errno {
	t.Helper()
	info := l.service.FrontendInfo()
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := l.service.Dispatch(t.Context(), r, fsapi.Command{Operation: fsapi.Create, Mount: info.Volume, Parent: info.Root, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}); err != nil {
		t.Fatal(err)
	}
	made, err := r.Completion().Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if made.Code == fsapi.OK {
		send(t, l, fsapi.Command{Operation: fsapi.Release, Handle: made.Handle})
		send(t, l, fsapi.Command{Operation: fsapi.Forget, Object: made.Attr.Object, Count: 1})
	}
	return made.Code
}

func removeFile(t *testing.T, l *localService, name string) fsapi.Errno {
	return try(t, l, fsapi.Command{Operation: fsapi.Unlink, Parent: l.service.FrontendInfo().Root, Name: name})
}

// chmodRoot is the runbook's harmless change: the mode it has already.
func chmodRoot(t *testing.T, l *localService) fsapi.Errno {
	mode := uint16(0o700)
	return try(t, l, fsapi.Command{Operation: fsapi.Setattr, Object: l.service.FrontendInfo().Root, Attributes: fsapi.Attributes{Mode: &mode}})
}

// filledVolume has no room for growing commands, and with removes none for any.
func filledVolume(t *testing.T, removes bool) (Config, string) {
	t.Helper()
	c, names := grownOnce.copy(t, func() (Config, uint64) {
		c, _ := nfsFixture(t, func(c *Config) { c.Metrics = true })
		l := openTrimVolume(t, c)
		names := uint64(0)
		for makeFile(t, l, fmt.Sprint(names)) == fsapi.OK {
			names++
		}
		closeTrimVolume(t, l)
		return c, names
	})
	config := filepath.Join(filepath.Dir(c.VolumeDir), "config.json")
	if !removes {
		return c, config
	}
	l := openTrimVolume(t, c)
	for i := uint64(0); i < names && removeFile(t, l, fmt.Sprint(i)) == fsapi.OK; i++ {
	}
	for chmodRoot(t, l) == fsapi.OK {
	}
	closeTrimVolume(t, l)
	return c, config
}

var grownOnce savedVolume

// fullLine is the status line of the limit that is reached first.
func fullLine(t *testing.T, h *admin.HistoryUse) (admin.HistoryLimit, string) {
	t.Helper()
	for _, l := range h.Limits {
		if l.Name == h.FirstLimit {
			raw, err := json.Marshal(l)
			if err != nil {
				t.Fatal(err)
			}
			return l, string(raw)
		}
	}
	t.Fatalf("no first limit: %+v", h)
	return admin.HistoryLimit{}, ""
}

// TestRunbookFilledByGrowing: the look changes nothing, the key and a few
// harmless changes make room.
func TestRunbookFilledByGrowing(t *testing.T) {
	c, config := filledVolume(t, false)
	said := serviceLog(t)
	row, _ := historyLifetime(t, config)
	limit, line := fullLine(t, row.History)
	inTrimRunbook(t, line)
	inTrimRunbook(t, fmt.Sprintf(`"first_limit":%q`, row.History.FirstLimit))
	if limit.Use < limit.GrowthLimit*9/10 || limit.Use > limit.GrowthLimit || pointerOf(t, c) != "" {
		t.Fatalf("%+v, pointer %q", limit, pointerOf(t, c))
	}
	c.Trim = true
	l := openTrimVolume(t, c)
	inTrimRunbook(t, said("history used:"))
	for changes := 0; l.service.Trim().Trims == 0; changes++ {
		if code := chmodRoot(t, l); code != fsapi.OK || changes == 100 { // the runbook's number
			t.Fatalf("%v after %d changes", code, changes)
		}
	}
	for i := range 1000 { // far more than was free before
		if code := makeFile(t, l, fmt.Sprint("late", i)); code != fsapi.OK {
			t.Fatalf("name %d: %v", i, code)
		}
		if code := removeFile(t, l, fmt.Sprint("late", i)); code != fsapi.OK {
			t.Fatalf("remove %d: %v", i, code)
		}
	}
}

// TestRunbookFilledByRemoves: the start says that a trim may never come, every
// change is refused and reads go on.
func TestRunbookFilledByRemoves(t *testing.T) {
	c, config := filledVolume(t, true)
	said := serviceLog(t)
	row, _ := historyLifetime(t, config)
	limit, line := fullLine(t, row.History)
	inTrimRunbook(t, line)
	if limit.Use <= limit.GrowthLimit {
		t.Fatalf("%+v", limit)
	}
	c.Trim = true
	l := openTrimVolume(t, c)
	inTrimRunbook(t, said("may never come"))
	if a, b := chmodRoot(t, l), makeFile(t, l, "more"); a != fsapi.NoSpace || b != fsapi.NoSpace {
		t.Fatalf("%v, %v", a, b)
	}
	send(t, l, fsapi.Command{Operation: fsapi.Getattr, Object: l.service.FrontendInfo().Root})
}

// TestRunbookNoRoomInDataset: the dataset has no room for the first start with
// the key. The start fails, nothing is dropped, and with room again the volume
// starts with the key and without. A dataset that fills up at the first
// checkpoint is TestFirstCheckpointWithoutRoom in fsservice.
func TestRunbookNoRoomInDataset(t *testing.T) {
	c, last := ranWithoutTrim(t)
	before := firstSegment(t, c)
	reg, ctl := failpoint.NewForTesting()
	if _, err := ctl.Enable(failpoint.NFSDevReusePointer, failpoint.Rule{Action: failpoint.ReturnError, Err: syscall.ENOSPC}); err != nil {
		t.Fatal(err)
	}
	trimFailpoints = reg
	t.Cleanup(func() { trimFailpoints = nil })
	c.Trim = true
	if _, err := openLocal(t.Context(), c); err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Fatalf("the start: %v", err)
	}
	inTrimRunbook(t, "no space left on device")
	if firstSegment(t, c) != before || pointerOf(t, c) != "" {
		t.Fatal("the refused start changed the volume")
	}
	trimFailpoints = nil
	off := copyVolume(t, c)
	off.Trim = false
	requireAfterKill(t, off, last)
	requireAfterKill(t, c, last)
}

// TestRunbookOtherMessages: the lines of the key itself, of its refusals, and of
// a stop that the file system did not answer.
func TestRunbookOtherMessages(t *testing.T) {
	c := trimVolume(t)
	on, both := c, c
	on.Trim, both.Trim, both.AllOrigin = true, true, true
	inTrimRunbook(t, checkTrimKey(t.Context(), both, 0).Error())
	journal := filepath.Join(c.ControlDir, "normal-journal")
	if err := os.MkdirAll(filepath.Join(journal, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	inTrimRunbook(t, strings.ReplaceAll(checkTrimKey(t.Context(), on, 3).Error(), filepath.Dir(c.ControlDir), "DIR"))
	if err := errors.Join(os.Remove(filepath.Join(journal, "data")), os.Remove(journal)); err != nil {
		t.Fatal(err)
	}
	closeTrimVolume(t, openTrimVolume(t, on))
	both.Trim = false
	inTrimRunbook(t, strings.ReplaceAll(checkTrimKey(t.Context(), both, 3).Error(), filepath.Dir(c.ControlDir), "DIR"))
	inTrimRunbook(t, fmt.Errorf(apply.RedoRefused, 1, fmt.Errorf("%w: block %d", storage.ErrIntegrity, 1)).Error())
	inTrimRunbook(t, errTrimControlled.Error())
	inTrimRunbook(t, trimOffAgain)
	inTrimRunbook(t, apply.OverBoundAdvice)
	inTrimRunbook(t, fmt.Sprintf(segment.UndoNoAnswer, "SEGMENT", "5s"))
}

func writtenConfig(t *testing.T, name string, c Config) string {
	t.Helper()
	writeAllOrigin(t, name, c)
	return name
}
