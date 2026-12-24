package fsservice

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/storage"
)

// told collects what Config.Blocking says, and what a caller could see at that moment.
type told struct {
	mu      sync.Mutex
	service *Service
	reasons []string
	before  []bool // the service still served, and its store too
}

// tellTo makes the service tell x. The service must be idle.
func (x *told) tellTo(s *Service) {
	x.service, s.config.Blocking = s, func(reason string) {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.reasons = append(x.reasons, reason)
		x.before = append(x.before, s.State() == Serving && s.PassStatus().Blocked == "")
	}
}

// want checks the first thing that was said.
func (x *told) want(t *testing.T, reason string) {
	t.Helper()
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.reasons) == 0 || x.reasons[0] != reason || !x.before[0] {
		t.Errorf("told %q, before anybody could see it %v; want %q first", x.reasons, x.before, reason)
	}
}

// TestBlockingIsToldFirst (task mc5): each way into Blocked says so before anybody can see
// it. A process that is killed a moment later has then told what the next one cannot know.
func TestBlockingIsToldFirst(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		block        func(*stopFixture)
	}{
		{"SIGUSR1", "watchdog", func(x *stopFixture) { x.service.BlockAdmission("watchdog") }},
		{"no reason given", "external-admission-stopped", func(x *stopFixture) { x.service.BlockAdmission("") }},
		{"journal prefix", "journal-prefix-check-failed", func(x *stopFixture) { x.service.prefixFailed(errInjected) }},
		{"index pass", "index-check-failed", func(x *stopFixture) { x.service.passFailed("index record: synthetic") }},
		{"payload pass", "payload-check-failed", func(x *stopFixture) { x.service.passFailed("synthetic") }},
		{"a stopped store", "store-stopped", func(x *stopFixture) { x.service.storeStopped(errInjected) }},
		{"authority", "authority-check-failed", func(x *stopFixture) { x.service.setState(Blocked, "authority-check-failed") }},
		{"completion", "completion-failed", func(x *stopFixture) { x.service.setState(Blocked, "completion-failed") }},
		{"a real failed sync", "operation-failed-preserve-state", func(x *stopFixture) { x.fail = at("before-sync", 1); x.block() }},
		{"a real failed append", "operation-failed-preserve-state", func(x *stopFixture) { x.fail = at("before-append", 1); x.block() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			x, said := newStopFixture(t, 121), &told{}
			said.tellTo(x.service)
			c.block(x)
			if x.service.State() != Blocked {
				t.Fatal("fixture: not blocked")
			}
			said.want(t, c.reason)
			x.stop(true)
		})
	}
}

// TestPassTellsBeforeReadsFail: the background pass blocks the store itself, a moment before
// the service hears of it. It tells before that.
func TestPassTellsBeforeReadsFail(t *testing.T) {
	x, said := newStopFixture(t, 121), &told{}
	s := x.service
	s.stopPass()
	said.tellTo(s)
	host := x.c.Workspace.Data.(interface{ HostPath() string }).HostPath()
	damaged := 0
	err := filepath.WalkDir(host, func(name string, e fs.DirEntry, err error) error {
		if err != nil || e.Name() != "payload" {
			return err
		}
		damaged++
		raw, err := os.ReadFile(name)
		if err != nil || len(raw) == 0 {
			return err
		}
		raw[0] ^= 0xff
		return os.WriteFile(name, raw, 0o600)
	})
	if err != nil || damaged == 0 {
		t.Fatal("fixture: no payload:", err)
	}
	s.config.Pass = storage.PassOptions{Interval: time.Nanosecond, SlicePause: time.Nanosecond, BusyWindow: time.Nanosecond}
	s.startPass()
	select {
	case <-s.pass.done:
	case <-time.After(30 * time.Second):
		t.Fatal("fixture: the pass found nothing")
	}
	said.want(t, "payload-check-failed")
	x.stop(true)
}

// TestBlockingHasNoOtherWay: whoever adds a way into Blocked has to go through one of the two
// functions that tell. Only they, in status.go, store the state and the reason.
func TestBlockingHasNoOtherWay(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	stores := regexp.MustCompile(`(stopReason|\.state)\.(CompareAndSwap|Store|Swap)\(`)
	var found []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for range stores.FindAll(raw, -1) {
			found = append(found, name)
		}
	}
	if !slices.Equal(found, []string{"status.go", "status.go"}) {
		t.Error("the state or the reason is stored in", found)
	}
}
