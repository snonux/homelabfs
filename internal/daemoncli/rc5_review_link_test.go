package daemoncli

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/reuseptr"
)

// Review of rc5: REUSE is a link to nothing (say, to a dataset that is not
// mounted), which reuseptr.Read takes for "no pointer".

// linkPointer moves REUSE to another place, leaves a link, and returns what takes
// the target away and what brings it back.
func linkPointer(t *testing.T, c Config) (away, back func()) {
	t.Helper()
	name := filepath.Join(workspacesDir(c), reuseptr.Name)
	target := filepath.Join(t.TempDir(), "REUSE")
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Remove(name))
	must(os.Symlink(target, name))
	return func() { _ = os.Remove(target) }, func() { must(os.WriteFile(target, raw, 0o600)) }
}

// TestRC5ReviewDanglingPointerTrimmed: over a trimmed journal no start may serve or
// change the journal, and with the target back the volume serves everything.
func TestRC5ReviewDanglingPointerTrimmed(t *testing.T) {
	c, _, last := trimmedByKey(t)
	first := firstSegment(t, c)
	away, back := linkPointer(t, c)
	away()
	for _, on := range []bool{true, false, true} {
		c.Trim = on
		l, err := openLocal(t.Context(), c)
		if err == nil {
			_ = l.close()
			t.Fatalf("trim=%v: a trimmed volume started without its workspace", on)
		}
		t.Logf("trim=%v: %v", on, err)
		if firstSegment(t, c) != first {
			t.Fatal("the refused start changed the journal")
		}
		if to, err := os.Readlink(filepath.Join(workspacesDir(c), reuseptr.Name)); err != nil {
			t.Fatalf("the refused start replaced the link: %q, %v", to, err)
		}
	}
	back()
	for _, on := range []bool{false, true} {
		c.Trim = on
		l := openTrimVolume(t, c)
		if got := readNumber(t, l, numbered(t, l, false)); got != last {
			t.Fatalf("trim=%v: read %d, want %d", on, got, last)
		}
		closeTrimVolume(t, l)
	}
}

// TestRC5ReviewDanglingPointerWhole: over a whole journal the start with a link to
// nothing is refused as well, since the daemon reads REUSE with keptstore (the review
// saw it start fresh and leave the link). With the pointer gone for good the volume
// runs on without it. If the old one then comes back behind the volume, no later
// start may serve the old state.
func TestRC5ReviewDanglingPointerWhole(t *testing.T) {
	for _, next := range []bool{true, false} {
		c := trimVolume(t)
		c.Trim = true
		l := openTrimVolume(t, c)
		writeNumber(t, l, numbered(t, l, true), 1)
		closeTrimVolume(t, l)
		away, back := linkPointer(t, c)
		away()
		c.Trim = false
		if l, err := openLocal(t.Context(), c); err == nil {
			_ = l.close()
			t.Fatal("started over a link to nothing")
		}
		link := filepath.Join(workspacesDir(c), reuseptr.Name)
		if err := os.Rename(link, link+".away"); err != nil {
			t.Fatal(err)
		}
		l = openTrimVolume(t, c)
		h := numbered(t, l, false)
		const last = 300
		for i := uint64(2); i <= last; i++ {
			writeNumber(t, l, h, i)
		}
		closeTrimVolume(t, l)
		if err := os.Rename(link+".away", link); err != nil {
			t.Fatal(err)
		}
		back()
		c.Trim = next
		l = openTrimVolume(t, c)
		if got := readNumber(t, l, numbered(t, l, false)); got != last {
			t.Fatalf("trim=%v: read %d, want %d", next, got, last)
		}
		t.Logf("trim=%v: start %+v, reuse %+v", next, l.start, l.service.Reuse())
		closeTrimVolume(t, l)
	}
}
