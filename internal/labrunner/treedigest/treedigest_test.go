package treedigest

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

var volume = fsapi.UUID{0, 1, 2, 3, 4, 5, 4, 7, 0x88, 9, 10, 11, 12, 13, 14, 15}

// example is the tree of docs/Live-smoke-tests.md: a file with two names, a link.
func example() []Object {
	return []Object{
		{Names: []string{""}, Kind: fsapi.Directory, Mode: 0o700},
		{Names: []string{"d"}, Kind: fsapi.Directory, Mode: 0o755},
		{Names: []string{"d/a", "d.b"}, Kind: fsapi.Regular, Mode: 0o640, UID: 21001, GID: 21002, Size: 2, SHA256: sha256.Sum256([]byte("fi"))},
		{Names: []string{"s"}, Kind: fsapi.Symlink, Mode: 0o777, Target: "d/a"},
	}
}

func digest(t *testing.T, objects []Object) string {
	t.Helper()
	d, err := Digest(volume, 9, objects)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// The bytes and the digest come from a separate Python program that follows the table in
// the document, not from this package.
func TestKnownAnswer(t *testing.T) {
	const (
		wantBytes = "6866732d6c6976652d747265652d76310a" + "000102030405040788090a0b0c0d0e0f" + "0000000000000009" + "00000004" +
			"0201c0" + "0000000000000000" + "00000001" + "00000000" +
			"0201ed" + "0000000000000000" + "00000001" + "0000000164" +
			"0101a0" + "000052090000520a" + "00000002" + "00000003642e62" + "00000003642f61" + "0000000000000002" +
			"b4bdc848109722a383d0a972c6eb859f2abd29565b8c4cc7199e7c9eb708f1b7" +
			"0301ff" + "0000000000000000" + "00000001" + "0000000173" + "00000003642f61"
		wantDigest = "6f4c0a3ce9ff871c3fd696f76442a44165f632ff74eef9e36f641a34881b7f45"
	)
	b, err := encode(volume, 9, example())
	if err != nil || hex.EncodeToString(b) != wantBytes {
		t.Errorf("bytes %x, err %v", b, err)
	}
	if d := digest(t, example()); d != wantDigest {
		t.Errorf("digest %s", d)
	}
}

func TestOrderOfTheListingDoesNotCount(t *testing.T) {
	objects := example()
	slices.Reverse(objects)
	names := objects[1].Names
	slices.Reverse(names)
	before := slices.Clone(names)
	if digest(t, objects) != digest(t, example()) {
		t.Error("another order gives another digest")
	}
	if !slices.Equal(names, before) {
		t.Error("the caller's names were sorted in place")
	}
}

// Every difference that a replica can have in what the form covers changes the digest.
func TestEveryDifferenceShows(t *testing.T) {
	seen := map[string]string{digest(t, example()): "unchanged"}
	note := func(name, d string) {
		if other, ok := seen[d]; ok {
			t.Errorf("%s has the digest of %s", name, other)
		}
		seen[d] = name
	}
	for name, edit := range map[string]func([]Object) []Object{
		"root mode":     func(o []Object) []Object { o[0].Mode = 0o755; return o },
		"special bit":   func(o []Object) []Object { o[1].Mode |= 0o1000; return o },
		"directory uid": func(o []Object) []Object { o[1].UID = 1; return o },
		"directory gid": func(o []Object) []Object { o[1].GID = 1; return o },
		"owners swapped": func(o []Object) []Object {
			o[2].UID, o[2].GID = o[2].GID, o[2].UID
			return o
		},
		"content":        func(o []Object) []Object { o[2].SHA256 = sha256.Sum256([]byte("if")); return o },
		"size":           func(o []Object) []Object { o[2].Size = 3; return o },
		"emptied":        func(o []Object) []Object { o[2].Size, o[2].SHA256 = 0, sha256.Sum256(nil); return o },
		"name":           func(o []Object) []Object { o[2].Names[0] = "d/A"; return o },
		"moved":          func(o []Object) []Object { o[2].Names[0] = "a"; return o },
		"second name":    func(o []Object) []Object { o[2].Names = o[2].Names[:1]; return o },
		"link target":    func(o []Object) []Object { o[3].Target = "d"; return o },
		"object missing": func(o []Object) []Object { return o[:3] },
		"object more": func(o []Object) []Object {
			return append(o, Object{Names: []string{"d/.nfs1"}, Kind: fsapi.Regular, SHA256: sha256.Sum256(nil)})
		},
		"two equal files, not one with two names": func(o []Object) []Object {
			second := o[2]
			o[2].Names, second.Names = []string{"d/a"}, []string{"d.b"}
			return append(o, second)
		},
	} {
		note(name, digest(t, edit(example())))
	}
	for name, at := range map[string]struct {
		volume     fsapi.UUID
		checkpoint uint64
	}{"checkpoint": {volume, 10}, "volume": {fsapi.UUID{1, 1, 2, 3, 4, 5, 4, 7, 0x88, 9, 10, 11, 12, 13, 14, 15}, 9}} {
		d, err := Digest(at.volume, at.checkpoint, example())
		if err != nil {
			t.Fatal(err)
		}
		note(name, d)
	}
}

func TestRefusesWhatIsNoWholeTree(t *testing.T) {
	file := func(names ...string) Object {
		return Object{Names: names, Kind: fsapi.Regular, SHA256: sha256.Sum256(nil)}
	}
	for name, edit := range map[string]func([]Object) []Object{
		"nothing":               func([]Object) []Object { return nil },
		"no root":               func(o []Object) []Object { return o[1:] },
		"root is a file":        func(o []Object) []Object { o[0] = file(""); return o },
		"two roots":             func(o []Object) []Object { return append(o, o[0]) },
		"directory missing":     func(o []Object) []Object { return append(o[:1], o[2:]...) },
		"file in a file":        func(o []Object) []Object { return append(o, file("d/a/x")) },
		"file in a link":        func(o []Object) []Object { return append(o, file("s/x")) },
		"no name":               func(o []Object) []Object { return append(o, file()) },
		"name twice":            func(o []Object) []Object { return append(o, file("s")) },
		"name twice in one":     func(o []Object) []Object { return append(o, file("x", "x")) },
		"directory, two names":  func(o []Object) []Object { o[1].Names = []string{"d", "e"}; return o },
		"leading slash":         func(o []Object) []Object { return append(o, file("/x")) },
		"trailing slash":        func(o []Object) []Object { return append(o, file("d/")) },
		"double slash":          func(o []Object) []Object { return append(o, file("d//x")) },
		"dot":                   func(o []Object) []Object { return append(o, file("d/.")) },
		"dot dot":               func(o []Object) []Object { return append(o, file("d/..")) },
		"zero byte":             func(o []Object) []Object { return append(o, file("d/x\x00")) },
		"long name":             func(o []Object) []Object { return append(o, file(strings.Repeat("x", 256))) },
		"file type in the mode": func(o []Object) []Object { o[2].Mode |= 0o40000; return o },
		"no kind":               func(o []Object) []Object { o[3].Kind = 0; return o },
		"unknown kind":          func(o []Object) []Object { o[3].Kind, o[3].Target = 4, ""; return o },
		"content never read":    func(o []Object) []Object { o[2].SHA256 = [32]byte{}; return o },
		"empty, other hash":     func(o []Object) []Object { o[2].Size = 0; return o },
		"hash of nothing":       func(o []Object) []Object { o[2].SHA256 = sha256.Sum256(nil); return o },
		"directory with size":   func(o []Object) []Object { o[1].Size = 2; return o },
		"directory with hash":   func(o []Object) []Object { o[1].SHA256[0] = 1; return o },
		"file with target":      func(o []Object) []Object { o[2].Target = "x"; return o },
		"link without target":   func(o []Object) []Object { o[3].Target = ""; return o },
	} {
		if d, err := Digest(volume, 9, edit(example())); err == nil || d != "" {
			t.Errorf("%s: digest %q, err %v", name, d, err)
		}
	}
	if _, err := Digest(fsapi.UUID{}, 9, example()); err == nil {
		t.Error("no volume was accepted")
	}
	if _, err := Digest(volume, 0, example()); err == nil {
		t.Error("checkpoint 0 was accepted")
	}
}

func TestNamesAreBounded(t *testing.T) {
	names := make([]string, MaxNames-1) // the root has the last one
	for i := range names {
		names[i] = strconv.Itoa(i)
	}
	tree := func(names []string) []Object {
		return []Object{example()[0], {Names: names, Kind: fsapi.Regular, SHA256: sha256.Sum256(nil)}}
	}
	digest(t, tree(names))
	if _, err := Digest(volume, 9, tree(append(names, "one more"))); err == nil {
		t.Error("a name more than the limit was accepted")
	}
}
