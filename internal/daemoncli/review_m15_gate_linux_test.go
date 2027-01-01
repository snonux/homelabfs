//go:build linux

package daemoncli

// The attacks of the review of --version-gate beside a takeover (docs/reviews/REVIEW-m15-upgrade.md): states that this build leaves itself and
// starts on without the flag. The gate takes each.

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

func (l *wholeLab) gatedStart(m int) {
	l.p.t.Helper()
	l.p.ontoCopy(m)
	opts := l.opts()
	trimsSoon(&opts)
	opts.versionGate = true
	l.startOne(m, opts)
}

// A volume with transactions has trimmed its journals, which leaves the intents of the trims.
func TestReviewGateBehindATrim(t *testing.T) {
	l := newTxnLab(t)
	l.x.file(1, "one", "of B")
	l.moves("one", "three")
	l.changes(l.changesAt(1, "three", 150), 150)
	l.trimmed(0, 1, 2)
	firstBelow(t, l.configs[1], "normal-journal/origin-reclaim-v3/")
	l.stopOne(1)
	l.gatedStart(1)
}

// B lost its power with an empty file for the next frame of C, and a takeover set that aside.
func TestReviewGateBehindAPowerCut(t *testing.T) {
	l := newColdLab(t)
	l.allDown()
	dirs := l.ownJournals(2)
	copied := l.copyAt(1, dirs[len(dirs)-1])
	last, n := l.lastFrame(copied)
	next := filepath.Join(dirs[len(dirs)-1], segment.FrameName(n+1))
	if _, err := os.Stat(next); err != nil {
		if err := os.WriteFile(next, l.nextFrame(last), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(copied, segment.FrameName(n+1)), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l.cutsNext(1, 0)
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	l.finishes(2)
	l.servesAgain()
	l.stopOne(1)
	firstBelow(t, l.configs[1], "torn-evidence/", ".partial")
	if err := gateSays(t, l.configs[1]); err != nil {
		t.Error(err)
	}
}

// One state after the other in a control directory that is sound else, and then what stays refused.
func TestReviewGateStates(t *testing.T) {
	l := newWholeLabWith(t, nil)
	l.p.write(2)
	l.stopOne(1)
	c := l.configs[1]
	if err := gateSays(t, c); err != nil {
		t.Fatal(err)
	}
	first := firstBelow(t, c, "origin-v3", ".hfsn")
	own, journal := filepath.Dir(first), filepath.Join(c.ControlDir, "normal-journal")
	rel, err := filepath.Rel(filepath.Join(journal, "origin-v3"), own)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := os.ReadFile(first) //nolint:gosec // of this test
	if err != nil {
		t.Fatal(err)
	}
	later := append([]byte{}, frame...)
	later[9]++
	id := uuidN(77).String()
	for name, x := range map[string]struct {
		file, raw, refused string
	}{
		"a seal without a byte":                   {filepath.Join(own, "x00000000000000000009.seal"), "", ""},
		"a seal cut behind 5 bytes":               {filepath.Join(own, "x00000000000000000009.seal"), "HFSNS", ""},
		"a cut seal set aside":                    {filepath.Join(journal, "origin-v3", "torn-evidence", rel, "x00000000000000000009.aa.partial"), "HFSNSEAL\x00\x00\x00\x01", ""},
		"a damaged copy set aside":                {filepath.Join(journal, "replica-v3", "divergent-evidence", rel, filepath.Base(first)), string(frame[:len(frame)-1]) + "x", ""},
		"a whole copy set aside twice":            {filepath.Join(journal, "replica-v3", "divergent-evidence", rel+".2", filepath.Base(first)), string(frame), ""},
		"the record of a start without a byte":    {filepath.Join(c.ControlDir, "incarnations", id+".json"), "", ""},
		"the note of what the book let go":        {filepath.Join(journal, "snapshot-let-go-"+c.VolumeID+".log"), "x", ""},
		"a fill that stopped at its first write":  {filepath.Join(c.ControlDir, "disk-fill-begun-v1.tmp"), "{", ""},
		"a write into the store that did not end": {filepath.Join(journal, "closure-v3", "a", "b", "tmp-00"), "HFSNBASE\x00", ""},
		"the snapshots of the dataset":            {filepath.Join(c.ControlDir, ".zfs", "snapshot", "one", "what"), "HFSNEWX\x00\x00\x00\x00\x01", ""},
		"the configuration":                       {filepath.Join(c.ControlDir, "b.json"), "{}", ""},
		"a configuration that is not used":        {filepath.Join(c.ControlDir, "config.json"), "{}", ""},
		"a key that the configuration names":      {filepath.Join(c.ControlDir, "etcd.key"), "HFSNEWX\x00\x00\x00\x00\x01", ""},

		"another file":                   {filepath.Join(c.ControlDir, "c.json"), "{}", "UNSUPPORTED_VERSION: c.json"},
		"another tree, unfinished":       {filepath.Join(c.ControlDir, "transition-v2.tmp"), "", "UNSUPPORTED_VERSION: transition-v2.tmp"},
		"a frame in the place of nobody": {filepath.Join(journal, "origin-v3", "a", filepath.Base(first)), string(frame), "FOREIGN"},
		"a frame of a later format":      {filepath.Join(own, "s00000000000000009999.hfsn"), string(later), "UNSUPPORTED_VERSION"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Dir(x.file), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(x.file, []byte(x.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Remove(x.file) }()
			c := c
			c.AllOriginEtcdKey = filepath.Join(c.ControlDir, "etcd.key")
			err := gateSaysWith(t, c, filepath.Join(c.ControlDir, "b.json"))
			if x.refused == "" && err != nil || x.refused != "" && (err == nil || !strings.Contains(err.Error(), x.refused)) {
				t.Error(err)
			}
		})
	}

	t.Run("a link", func(t *testing.T) {
		link := filepath.Join(c.ControlDir, "incarnations", id+".json")
		if err := os.Symlink("/etc/hostname", link); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(link) }()
		if err := gateSays(t, c); err == nil || !strings.Contains(err.Error(), "non-regular") {
			t.Error(err)
		}
	})
	t.Run("without its binding", func(t *testing.T) {
		binding := filepath.Join(c.ControlDir, "cluster.json")
		if err := os.Rename(binding, binding+".tmp"); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Rename(binding+".tmp", binding) }()
		if err := gateSays(t, c); err == nil || !strings.Contains(err.Error(), "missing cluster.json") {
			t.Error(err)
		}
	})
	t.Run("an authority elsewhere", func(t *testing.T) {
		c, dir := c, t.TempDir()
		base := filepath.Base(c.AllOriginAuthority)
		for _, name := range []string{base, base + ".successor-00"} {
			raw, err := os.ReadFile(l.configs[1].AllOriginAuthority)
			if err == nil {
				err = os.WriteFile(filepath.Join(dir, name), raw, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if filepath.Dir(c.AllOriginAuthority) != c.ControlDir {
			t.Fatal("the lab has it elsewhere already")
		}
		c.AllOriginAuthority = filepath.Join(dir, base)
		if err := gateSays(t, c); err == nil || !strings.Contains(err.Error(), "does not know the name") {
			t.Errorf("the files of an authority that the configuration does not name: %v", err)
		}
		if err := os.Rename(l.configs[1].AllOriginAuthority, filepath.Join(dir, "kept")); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Rename(filepath.Join(dir, "kept"), l.configs[1].AllOriginAuthority) }()
		c.AllOriginEtcdKey = filepath.Join(dir, base+".key") // never opened
		if err := os.WriteFile(c.AllOriginEtcdKey, []byte("HFSNEWX\x00\x00\x00\x00\x01"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := gateSays(t, c); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(filepath.Join(dir, base+".successor-00"), []byte("HFSNOBJ\x00\x00\x09\x00\x00\x00\x00\x00\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := gateSays(t, c); err == nil || !strings.Contains(err.Error(), base+".successor-00") {
			t.Errorf("a later authority: %v", err)
		}
	})
	t.Run("a volume that is never taken over", func(t *testing.T) { // there a cut end is damage, as before
		c := c
		c.AllOriginTakeover = false
		archive, away := filepath.Join(journal, "closure-v3"), filepath.Join(t.TempDir(), "closure-v3") // refused there as it is
		if err := os.Rename(archive, away); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Rename(away, archive) }()
		name := filepath.Join(own, "s00000000000000009999.hfsn")
		if err := os.WriteFile(name, frame[:30], 0o600); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(name) }()
		if err := gateSays(t, c); err == nil || !strings.Contains(err.Error(), "CORRUPT") {
			t.Error(err)
		}
	})
}

// gateSaysWith is gateSays for a daemon whose configuration is the file config.
func gateSaysWith(t *testing.T, c Config, config string) error {
	t.Helper()
	opts := defaultServeOptions
	opts.versionGate, opts.configFile = true, config
	return (&replicationServe{opts: opts, log: slog.New(slog.NewTextHandler(io.Discard, nil))}).versionInventory(c)(uuidN(1))
}
