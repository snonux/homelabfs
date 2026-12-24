package filestore

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// What "zpool list -H -v -L -P -o name POOL" wrote on FreeBSD 15.1-RELEASE-p8, byte
// for byte (REVIEW-mb5-local.md, third addition). The heading of the log device has no
// tab, so it looks like the name of another pool.
var realPools = map[string]string{
	"hfsdata0": "hfsdata0\n\t/dev/gpt/hfs-data0\n",
	"zroot":    "zroot\n\t/dev/vtbd0p5\n",
	"tpool":    "tpool\n\tmirror-0\n\t/dev/md91\n\t/dev/md92\nlogs\n\t/dev/md93\n",
}

// A pool is read with all its devices or refused by name, never with fewer.
func TestRealZpoolOutputIsNeverReadAsFewerDisks(t *testing.T) {
	t.Parallel()
	all := func(text string) (out []string) { // each device in it, wherever it stands
		for line := range strings.Lines(text) {
			if d := strings.TrimSpace(line); strings.HasPrefix(d, "/") {
				out = append(out, d)
			}
		}
		return out
	}
	mirror, _, _ := strings.Cut(realPools["tpool"], "logs\n")
	for _, c := range []struct{ pool, text, refused string }{
		{"hfsdata0", realPools["hfsdata0"], ""},
		{"zroot", realPools["zroot"], ""},
		{"tpool", mirror, ""},
		{"tpool", realPools["tpool"], `"tpool": unknown device line "logs"`},
		// A pool may have the name of the heading.
		{"logs", strings.Replace(realPools["tpool"], "tpool", "logs", 1), `"logs": unknown device line "logs"`},
	} {
		got, err := parseDevices(c.pool, c.text)
		if c.refused != "" {
			if !errors.Is(err, ErrInstall) || !strings.Contains(err.Error(), c.refused) || got != nil {
				t.Errorf("%q: %q %v", c.text, got, err)
			}
		} else if err != nil || !slices.Equal(got, all(c.text)) {
			t.Errorf("%q: %q %v", c.text, got, err)
		}
	}
}

// The same bytes through the check of the two pools: with the disk names of a real
// machine the mirror is seen whole, and the log device is not overlooked.
func TestRealZpoolOutputThroughTheDiskCheck(t *testing.T) {
	t.Parallel()
	asDisks := strings.NewReplacer("md91", "ada0p4", "md92", "ada1p4", "md93", "da1p1").Replace
	text := map[string]string{
		"withlog": strings.Replace(asDisks(realPools["tpool"]), "tpool", "withlog", 1),
		"f3":      "f3\n\t/dev/ada0p4\n",
		"second":  "second\n\t/dev/ada1p5\n",
		"third":   "third\n\t/dev/da1p1\n",
	}
	mirror, _, _ := strings.Cut(text["withlog"], "logs\n")
	text["mirror"] = strings.Replace(mirror, "withlog", "mirror", 1)
	for name, raw := range realPools {
		text[name] = raw
	}
	i := install{host: Host{Devices: func(_ context.Context, pool string) ([]string, error) { return parseDevices(pool, text[pool]) }}}
	for _, c := range []struct{ store, copied, refused string }{
		{"f3", "third", ""},
		{"mirror", "third", ""},
		{"f3", "mirror", "both on disk ada0"},
		{"mirror", "second", "both on disk ada1"}, // the second half of the mirror
		{"withlog", "third", `"withlog": unknown device line "logs"`},
		{"f3", "withlog", `"withlog": unknown device line "logs"`},
		{"f3", "hfsdata0", `cannot tell the disk of "/dev/gpt/hfs-data0"`},
		{"f3", "zroot", `cannot tell the disk of "/dev/vtbd0p5"`},
		{"f3", "tpool", `"tpool": unknown device line "logs"`},
	} {
		err := i.otherPool(t.Context(), Mount{Dataset: c.store + "/a"}, Mount{Dataset: c.copied + "/b"})
		if (err == nil) != (c.refused == "") || err != nil && !strings.Contains(err.Error(), c.refused) {
			t.Errorf("%s and %s: %v", c.store, c.copied, err)
		}
	}
}
