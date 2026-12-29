package daemoncli

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// replaceWorld is a configuration with an installed authority, the arguments that replace
// it by a successor with another B, and that successor.
func replaceWorld(t *testing.T) (c Config, args []string, next record.NormalAuthority) {
	t.Helper()
	c, name := fixtureConfig(t)
	c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
	writeAllOrigin(t, name, c)
	old := installable(t, c)
	var out bytes.Buffer
	if err := Run(t.Context(), install(name, writeSource(t, old, nil)), &out, &out); err != nil {
		t.Fatal(err, out.String())
	}
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		t.Fatal(err)
	}
	next = old
	next.ManifestVersion++
	next.Volumes = slices.Clone(old.Volumes)
	next.Volumes[0].Epoch++
	next.OwnerPartner.Incarnation = uuidN(41)
	args = []string{"authority-replace", "--config", name, "--authority", writeSource(t, next, nil), "--cluster", uuidN(1).String(), "--replaces", hex.EncodeToString(hash[:])}
	return c, args, next
}

func replaceOn(t *testing.T) {
	t.Helper()
	authorityReplaceOn = true
	t.Cleanup(func() { authorityReplaceOn = false })
}

// The command is switched off: it says so and changes nothing.
func TestAuthorityReplaceIsSwitchedOff(t *testing.T) {
	c, args, _ := replaceWorld(t)
	var out bytes.Buffer
	err := Run(t.Context(), args, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "switched off") {
		t.Fatal(err)
	}
	if got, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority); err != nil || !ok || got.ManifestVersion != 1 {
		t.Fatalf("the installed authority changed: %v %v", ok, err)
	}
}

// Switched on, it replaces the installed authority by its successor, says where the
// replaced one is kept, and does it once.
func TestAuthorityReplace(t *testing.T) {
	replaceOn(t)
	c, args, next := replaceWorld(t)
	var out bytes.Buffer
	if err := Run(t.Context(), args, &out, &out); err != nil {
		t.Fatal(err, out.String())
	}
	got, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority)
	if err != nil || !ok || got.OwnerPartner != next.OwnerPartner || got.ManifestVersion != 2 {
		t.Fatalf("%v %v %+v", ok, err, got)
	}
	if !strings.Contains(out.String(), `"replaced_kept"`) || !strings.Contains(out.String(), ".replaced-") {
		t.Fatal(out.String())
	}
	if err := Run(t.Context(), args, &out, &out); err == nil {
		t.Fatal("replaced a second time")
	}
}

// What authority-install refuses of its arguments this command refuses too, and an
// authority that does not follow the one named.
func TestAuthorityReplaceRefusals(t *testing.T) {
	replaceOn(t)
	for what, edit := range map[string]func(args []string) []string{
		"no hash":               func(args []string) []string { return args[:len(args)-2] },
		"a short hash":          func(args []string) []string { args[len(args)-1] = "abcd"; return args },
		"another hash":          func(args []string) []string { args[len(args)-1] = strings.Repeat("0", 64); return args },
		"another cluster":       func(args []string) []string { args[6] = uuidN(2).String(); return args },
		"a positional argument": func(args []string) []string { return append(args, "more") },
	} {
		c, args, _ := replaceWorld(t)
		var out bytes.Buffer
		if err := Run(t.Context(), edit(args), &out, &out); err == nil {
			t.Fatalf("%s: replaced", what)
		}
		if got, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority); err != nil || !ok || got.ManifestVersion != 1 {
			t.Fatalf("%s: the installed authority changed: %v %v", what, ok, err)
		}
	}
	c, args, _ := replaceWorld(t)
	same := installable(t, c)
	args[4] = writeSource(t, same, nil)
	var out bytes.Buffer
	if err := Run(t.Context(), args, &out, &out); !errors.Is(err, normalnode.ErrNoSuccessor) {
		t.Fatalf("the installed authority again: %v", err)
	}
}

// R3: beside a daemon of the node, or another such command, it changes nothing and says
// why; it starts no launch. Of several at once exactly one replaces the file.
func TestAuthorityReplaceIsAlone(t *testing.T) {
	replaceOn(t)
	c, args, next := replaceWorld(t)
	node, err := fsapi.ParseUUID(c.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	life, err := cluster.Start(t.Context(), c.ControlDir, uuidN(1), node)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(t.Context(), args, &out, &out); err == nil || !strings.Contains(err.Error(), "needs a stopped daemon") {
		t.Fatalf("beside a daemon: %v", err)
	}
	if got, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority); err != nil || !ok || got.ManifestVersion != 1 {
		t.Fatalf("the installed authority changed: %v %v", ok, err)
	}
	if err := life.Close(); err != nil {
		t.Fatal(err)
	}
	launches := func() int {
		entries, err := os.ReadDir(filepath.Join(c.ControlDir, incarnationsName))
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	before := launches()
	sources := [2][]string{args, slices.Clone(args)}
	other := next
	other.OwnerPartner.Incarnation = uuidN(42)
	sources[1][4] = writeSource(t, other, nil)
	var all sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		all.Go(func() {
			var out bytes.Buffer
			errs[i] = Run(t.Context(), sources[i%2], &out, &out)
		})
	}
	all.Wait()
	won := -1
	for i, err := range errs {
		if err == nil && won >= 0 {
			t.Fatalf("both %d and %d replaced the file", won, i)
		} else if err == nil {
			won = i
		}
	}
	if won < 0 {
		t.Fatalf("nobody replaced it: %v", errs)
	}
	want := []record.UUID{next.OwnerPartner.Incarnation, other.OwnerPartner.Incarnation}[won%2]
	if got, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority); err != nil || !ok || got.OwnerPartner.Incarnation != want {
		t.Fatalf("who was told so did not install it: %v %v", ok, err)
	}
	if launches() != before {
		t.Fatal("the command started a launch")
	}
}
