package transition

import (
	"bytes"
	"errors"
	"maps"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Whoever only reads the files of a log sees the same damage as a load.
func TestCheckDirSeesDamage(t *testing.T) {
	w := newWorld(t)
	log, err := w.store.Create(t.Context(), testAttempt, launch1, testHeader(TriggerSequencer))
	if err == nil {
		err = errors.Join(log.commit(t.Context(), Record{Type: TypeIntent, Step: 17}), log.commit(t.Context(), Record{Type: TypeIntent, Step: 17}))
	}
	if err != nil {
		t.Fatal(err)
	}
	attempts, volumes := w.store.attemptDir(testAttempt), w.store.volumeDir(testHeader(TriggerSequencer).Members[0])
	for dir, count := range map[string]uint64{attempts: 3, volumes: 1} {
		files := map[string][]byte{recordName(9) + tempSuffix: []byte("half of")}
		for n := uint64(1); n <= count; n++ {
			if files[recordName(n)], err = w.store.readFile(t.Context(), dir+"/"+recordName(n)); err != nil {
				t.Fatal(err)
			}
		}
		if err := CheckDir(dir, files); err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		other := strings.Replace(dir, testCluster.String(), record.UUID{9}.String(), 1)
		for what, change := range map[string]func(map[string][]byte) string{
			"another cluster": func(map[string][]byte) string { return other },
			"no log":          func(map[string][]byte) string { return Directory + "/" + testCluster.String() },
			"another kind": func(map[string][]byte) string {
				return strings.NewReplacer("attempts", "volumes", "volumes", "attempts").Replace(dir)
			},
			"a byte": func(f map[string][]byte) string {
				f[recordName(1)] = bytes.Clone(f[recordName(1)])
				f[recordName(1)][40] ^= 1
				return dir
			},
			"a hole":         func(f map[string][]byte) string { f[recordName(count+2)] = f[recordName(count)]; return dir },
			"a foreign name": func(f map[string][]byte) string { f["x"] = nil; return dir },
		} {
			f := maps.Clone(files)
			if err := CheckDir(change(f), f); err == nil {
				t.Errorf("%s: %s", dir, what)
			}
		}
	}
}
