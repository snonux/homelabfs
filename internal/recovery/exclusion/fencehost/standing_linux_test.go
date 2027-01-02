package fencehost

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A host of guests that somebody else started names each launch once, and does nothing else to them: its script is never called.
func TestAStandingHostTouchesNoGuest(t *testing.T) {
	called := filepath.Join(t.TempDir(), "called")
	script := filepath.Join(t.TempDir(), "vm.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"$*\" >>"+called+"\n"), 0o700); err != nil { //nolint:gosec // a program
		t.Fatal(err)
	}
	h, err := New(Config{Dir: t.TempDir(), VMs: t.TempDir(), Script: script, Names: []string{"a", "b"}, Standing: true, Open: filestore.OpenCopiedUnprivileged, Read: filestore.ReadUnprivileged})
	if err != nil {
		t.Fatal(err)
	}
	first, err := h.Start(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Enrol(draw(), Member{Node: draw()}, Member{Node: draw()}); err != nil {
		t.Fatal(err)
	}
	if is, err := h.Target("a"); err != nil || is.Launch.Launch != first.Launch.Launch || is.Launch.Node == (record.UUID{}) {
		t.Errorf("%+v, %v; started %+v", is, err, first)
	}
	_, again := h.Start(t.Context(), "a")
	for what, err := range map[string]error{
		"a second start": again,
		"slow":           h.SlowDisk(t.Context(), "a", 1),
		"pause":          h.Pause(t.Context(), "a"),
		"resume":         h.Resume(t.Context(), "a"),
		"a power cut":    h.PowerCut(),
		"a plan":         h.Plan(draw(), draw(), record.Hash{1}),
		"a run":          h.Run(t.Context(), &bytes.Buffer{}, "", "", ""),
		"a grant":        h.Grant(t.Context(), &bytes.Buffer{}, nil),
	} {
		if !errors.Is(err, errStanding) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := h.Close(); err != nil {
		t.Error(err)
	}
	if raw, err := os.ReadFile(called); err == nil {
		t.Errorf("vm.sh was called: %s", raw)
	}
}
