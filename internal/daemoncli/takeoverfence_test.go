package daemoncli

// The two keys of the fence broker (task ad5, T12): what they need, and what they name.

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

func TestTheFenceKeysNeeds(t *testing.T) {
	whole := func(c *Config) {
		c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey, c.AllOriginEtcdGate = "/c/cert", "/c/key", true
		c.AllOriginTakeoverFenceDir, c.AllOriginTakeoverGuestLaunch = "/c/fence", "/c/guest"
	}
	if err := checkFenceWith(t, whole, func(*Config) {}); err != nil {
		t.Fatalf("the whole set: %v", err)
	}
	for why, set := range map[string]func(*Config){
		"go together":                        func(c *Config) { c.AllOriginTakeoverGuestLaunch = "" },
		fenceDirField + " and " + guestField: func(c *Config) { c.AllOriginTakeoverFenceDir = "" },
		"requires all_origin_takeover":       func(c *Config) { c.AllOriginTakeover = false },
		"and all_origin_etcd_gate":           func(c *Config) { c.AllOriginEtcdGate = false },
		"excludes the all_origin_nfs_lab":    func(c *Config) { c.AllOriginNFSLab = true },
		fenceDirField + " must be clean":     func(c *Config) { c.AllOriginTakeoverFenceDir = "fence" },
		"outside of control_dir":             func(c *Config) { c.AllOriginTakeoverFenceDir = filepath.Join(c.ControlDir, "fence") },
		"old guest launch":                   func(c *Config) { c.AllOriginTakeoverGuestLaunch = filepath.Join(c.ControlDir, "guest") },
		guestField + " must be clean":        func(c *Config) { c.AllOriginTakeoverGuestLaunch = "/c/../guest" },
	} {
		if err := checkFenceWith(t, whole, set); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", why, err)
		}
	}
	// The whole configuration refuses one key alone too, and a daemon with neither is what it was.
	if _, err := loadTakeover(t, func(c *Config) { c.AllOriginTakeoverFenceDir = "/c/fence" }); err == nil || !strings.Contains(err.Error(), "go together") {
		t.Errorf("one key alone: %v", err)
	}
	c, err := loadTakeover(t, func(*Config) {})
	if err != nil {
		t.Fatal(err)
	}
	s := &replicationServe{log: slog.New(slog.DiscardHandler)}
	if f, err := s.openTakeoverFence(t.Context(), c); f != nil || err != nil || f.options() != nil || s.servesSuccessors() != nil {
		t.Errorf("without the keys: %+v, %v", f, err)
	}
	refused := new(takeover.Refused)
	if _, err := (&takeoverControl{}).settleFloors(t.Context(), admin.TakeoverRequest{}); !errors.As(err, &refused) || refused.Lines[0].Name != takeoverNotBuilt {
		t.Errorf("takeover-floors without the keys: %v", err)
	}
}

func checkFenceWith(t *testing.T, all ...func(*Config)) error {
	t.Helper()
	c, _ := fixtureConfig(t)
	c.AllOriginTakeover = true
	for _, set := range all {
		set(&c)
	}
	return checkTakeoverFence(c)
}

// What the keys name is read at the start, and each fault stops it by the name of the key: later it would be found with two nodes
// stopped.
func TestWhatTheFenceKeysName(t *testing.T) {
	limit := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(limit)
	node, err := fsapi.ParseUUID("10000000-0000-4000-8000-000000000001")
	if err != nil {
		t.Fatal(err)
	}
	rig := exclusiontest.New(t, uuidN(1), node, uuidN(3))
	place := func() (c Config, allowlist string) {
		dir := filepath.Join(t.TempDir(), "fence")
		c = Config{NodeID: node.String(), AllOriginTakeoverFenceDir: dir, AllOriginTakeoverGuestLaunch: filepath.Join(t.TempDir(), "guest")}
		raw, _ := exclusion.EncodeGuest(rig.Guest(node).Target)
		allowlist = filepath.Join(dir, fenceAllowlist)
		if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(allowlist, rig.Allowlist, 0o600), os.WriteFile(c.AllOriginTakeoverGuestLaunch, raw, 0o600)); err != nil {
			t.Fatal(err)
		}
		return c, allowlist
	}
	s := &replicationServe{log: slog.New(slog.DiscardHandler)}
	c, _ := place()
	f, err := s.openTakeoverFence(t.Context(), c)
	if err != nil || f.broker == nil || f.orders == nil || f.options().Guest != rig.Guest(node).Target || string(f.options().Allowlist) != string(rig.Allowlist) {
		t.Fatalf("%+v, %v", f, err)
	}
	if got := debug.SetMemoryLimit(-1); got > 1<<50 || got < 256<<20 {
		t.Errorf("the memory limit is %d", got)
	}
	foreign, _ := exclusion.EncodeGuest(rig.Guest(uuidN(3)).Target)
	for what, x := range map[string]struct {
		field string
		spoil func(c Config, allowlist string) error
	}{
		"no directory":               {fenceDirField, func(c Config, _ string) error { return os.RemoveAll(c.AllOriginTakeoverFenceDir) }},
		"others read the directory":  {fenceDirField, func(c Config, _ string) error { return os.Chmod(c.AllOriginTakeoverFenceDir, 0o750) }},
		"no allowlist":               {fenceDirField, func(_ Config, a string) error { return os.Remove(a) }},
		"a broken allowlist":         {fenceDirField, func(_ Config, a string) error { return os.WriteFile(a, rig.Allowlist[1:], 0o600) }},
		"others write the allowlist": {fenceDirField, func(_ Config, a string) error { return os.Chmod(a, 0o622) }},
		"no guest launch":            {guestField, func(c Config, _ string) error { return os.Remove(c.AllOriginTakeoverGuestLaunch) }},
		"the guest of another node":  {guestField, func(c Config, _ string) error { return os.WriteFile(c.AllOriginTakeoverGuestLaunch, foreign, 0o600) }},
		"an empty guest launch":      {guestField, func(c Config, _ string) error { return os.Truncate(c.AllOriginTakeoverGuestLaunch, 0) }},
		"approval is no directory": {fenceDirField, func(c Config, _ string) error {
			return os.WriteFile(filepath.Join(c.AllOriginTakeoverFenceDir, fenceApprovals), nil, 0o600)
		}},
		"others read what is approved": {fenceDirField, func(c Config, _ string) error {
			return os.Mkdir(filepath.Join(c.AllOriginTakeoverFenceDir, fenceApprovals), 0o755)
		}},
	} {
		c, allowlist := place()
		if err := x.spoil(c, allowlist); err != nil {
			t.Fatal(err)
		}
		if f, err := s.openTakeoverFence(t.Context(), c); err == nil || f != nil || !strings.HasPrefix(err.Error(), x.field+": ") {
			t.Errorf("%s: %+v, %v", what, f, err)
		}
	}
}
