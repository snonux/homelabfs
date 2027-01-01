//go:build linux

package daemoncli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/diskfill"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// isOn puts another disk in the place of C's.
func (l *snapshotLab) isOn(dir string) { l.nodeIsOn(2, dir) }

func (l *snapshotLab) nodeIsOn(m int, dir string) {
	c := &l.configs[m]
	c.ControlDir, c.AllOriginAuthority = dir, filepath.Join(dir, filepath.Base(c.AllOriginAuthority))
}

// fills gives disk-fill at C, whose daemon is down.
func (l *snapshotLab) fills(a, b string, more ...string) (string, error) {
	l.t.Helper()
	return l.nodeFills(2, a, b, more...)
}

func (l *snapshotLab) nodeFills(m int, a, b string, more ...string) (string, error) {
	l.t.Helper()
	diskFillLimits = retentionServeOptions.journals
	defer func() { diskFillLimits = segment.OriginLimits{} }()
	var out, warned bytes.Buffer
	c := l.configs[m]
	writeAllOrigin(l.t, configName(c), c)
	err := Run(l.t.Context(), append([]string{"disk-fill", "--config", configName(c), "--a", a, "--b", b}, more...), &out, &warned)
	return out.String(), err
}

// filled wants the fill to bring something once, and to have nothing left to do then. No file that was there changes.
func (l *snapshotLab) filled(more ...string) {
	l.t.Helper()
	b := l.diskOf(1) // before A: see the design
	a, dir := l.diskOf(0), l.configs[2].ControlDir
	before := l.bytesOf(dir)
	out, err := l.fills(a, b, more...)
	if err != nil || !strings.Contains(out, "Nothing was changed. The same command with --confirm brings it.") {
		l.t.Fatalf("%v: %s", err, out)
	}
	if now := l.bytesOf(dir); len(now) != len(before) {
		l.t.Fatalf("%d files behind a look, %d before", len(now), len(before))
	}
	if out, err = l.fills(a, b, append(more, "--confirm")...); err != nil || !strings.Contains(out, "Everything is there that these disks can show.") {
		l.t.Fatalf("%v: %s", err, out)
	}
	l.t.Log(out)
	now := l.bytesOf(dir)
	for name, raw := range before {
		if now[name] != raw {
			l.t.Errorf("%s changed", name)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, cluster.FillBegunName)); !errors.Is(err, fs.ErrNotExist) {
		l.t.Error(err)
	}
	if out, err = l.fills(a, b, append(more, "--confirm")...); err != nil || !strings.Contains(out, "lacks nothing") {
		l.t.Fatalf("%v: %s", err, out)
	}
}

func (l *snapshotLab) bytesOf(dir string) map[string]string {
	l.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(name)
		out[name] = string(raw)
		return err
	})
	if err != nil {
		l.t.Fatal(err)
	}
	return out
}

// comesBack runs the takeover behind the start of C, up to a write of C and a snapshot set that has every file that a client was told of.
func (l *snapshotLab) comesBack(c *coldLab) {
	l.t.Helper()
	attempt, said := "", ""
	defer func() {
		if l.t.Failed() {
			l.t.Log(said)
		}
	}()
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(2, "takeover-start", append(c.named(), "--stops-recorded")...)
		if said = fmt.Sprintf("%v %+v", err, r); strings.Contains(said, takeover.BlockSetBack) {
			l.t.Fatal(said)
		}
		attempt = r.Attempt
		return err == nil
	})
	if got := c.goesThroughIt(attempt); got.State != "FINISHED" {
		l.t.Fatalf("%+v", got)
	}
	l.follows(1)
	c.pairServes()
	l.makes(2, 2)
	l.takes(0xb7)
}

// C gets an older disk in the place of its own, which is gone. Filled from the disks of A and B it comes back with every file, also those that it
// wrote itself behind the snapshot. Step 4 of S01.
func TestAnOlderDiskIsFilledAndComesBack(t *testing.T) {
	c, l, older := olderLab(t)
	l.isOn(older)
	was := l.configs[2]
	x := &l.configs[2]
	x.AllOriginTransactions, x.AllOriginRetirement, x.AllOriginCheckpoints, x.AllOriginSnapshotCheckpoints, x.AllOriginSnapshotHolder = true, false, false, false, ""
	if out, err := l.fills(l.diskOf(0), l.diskOf(1)); err == nil || !strings.Contains(err.Error(), "not built for a node with") {
		t.Fatalf("with transactions: %v: %s", err, out)
	}
	l.configs[2] = was
	l.filled()
	c.rises(2, 42)
	l.comesBack(c)
}

// C ran on the older disk by mistake, and was refused. The disk that it had last before is there. The one that it ran on last is filled, with the
// other one beside it.
func TestADiskThatCRanOnByMistakeIsFilled(t *testing.T) {
	c, l, older := olderLab(t)
	last := l.configs[2].ControlDir
	l.isOn(older)
	c.rises(2, 42)
	l.refusedFor(c, takeover.BlockSetBack)
	c.goesDown(2)
	l.filled("--own", last)
	c.rises(2, 43)
	l.comesBack(c)
}

// The same, and the disk from before the mistake is filled: it learns of the start on the older one.
func TestTheDiskFromBeforeAMistakeIsFilled(t *testing.T) {
	c, l, older := olderLab(t)
	last := l.configs[2].ControlDir
	l.isOn(older)
	c.rises(2, 42)
	l.refusedFor(c, takeover.BlockSetBack)
	mistaken := launchOf(l.serves[2]).Incarnation.String()
	c.goesDown(2)
	l.isOn(last)
	b := l.diskOf(1)
	if out, err := l.fills(l.diskOf(0), b); !errors.Is(err, diskfill.ErrRefused) && !strings.Contains(out, mistaken) {
		t.Fatalf("%v: %s", err, out)
	}
	l.filled("--own", older)
	c.rises(2, 43)
	l.comesBack(c)
}

// C's own journal ends in the middle of a frame that the others have whole, and C was started on it. An older disk takes its place. It learns of
// that start from the damaged one, of which no journal is read, and comes back with every file.
func TestTheDiskFromBeforeADamageIsFilled(t *testing.T) {
	c, l, older := olderLab(t)
	frames, err := filepath.Glob(filepath.Join(l.configs[2].ControlDir, "normal-journal/origin-v3/*/*/*/*/*/*/*/s*.hfsn"))
	if err != nil || len(frames) < 20 {
		t.Fatalf("%d frames, %v", len(frames), err)
	}
	for i, name := range frames[len(frames)-10:] { // the last ones of C are perhaps nowhere else
		if i > 0 {
			err = os.Remove(name)
		} else if info, e := os.Stat(name); e != nil {
			err = e
		} else {
			err = os.Truncate(name, info.Size()/2)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	c.rises(2, 42)
	l.refusedFor(c, takeover.BlockDiscovery, "was cut off at frame")
	started := launchOf(l.serves[2]).Incarnation.String()
	c.goesDown(2)
	damaged := l.configs[2].ControlDir
	l.isOn(older)
	if out, err := l.fills(l.diskOf(0), l.diskOf(1), "--own", damaged); !errors.Is(err, diskfill.ErrRefused) {
		t.Fatalf("with the damaged disk as --own: %v: %s", err, out)
	}
	l.filled("--starts", damaged)
	if _, err := os.Stat(filepath.Join(older, "incarnations", started+".json")); err != nil {
		t.Error(err)
	}
	c.rises(2, 43)
	l.comesBack(c)
}
