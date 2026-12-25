package segment

import (
	"slices"
	"strings"
	"testing"
)

// The list of the noted own journals is read only whole: its format, its check, names in
// order and each once. An empty list is one.
func TestNotedOwnIsReadOnlyWhole(t *testing.T) {
	raw, err := EncodeNotedOwn([]string{"b", "a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeNotedOwn(raw); err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("%v, %v", got, err)
	}
	empty, err := EncodeNotedOwn(nil)
	if got, err2 := DecodeNotedOwn(empty); err != nil || err2 != nil || got == nil || len(got) != 0 {
		t.Fatalf("an empty list: %v, %v, %v", got, err, err2)
	}
	for name, bad := range map[string]string{
		"half":           string(raw[:len(raw)/2]),
		"nothing":        "",
		"more behind it": string(raw) + "{}",
		"another field":  strings.Replace(string(raw), `"own"`, `"more": 1, "own"`, 1),
		"a name changed": strings.Replace(string(raw), `"a"`, `"c"`, 1),
		"a later format": strings.Replace(string(raw), "noted-own/1", "noted-own/2", 1),
		"no list":        strings.Replace(string(empty), `"own": []`, `"own": null`, 1),
	} {
		if got, err := DecodeNotedOwn([]byte(bad)); err == nil {
			t.Errorf("%s is read: %v", name, got)
		}
	}
}
