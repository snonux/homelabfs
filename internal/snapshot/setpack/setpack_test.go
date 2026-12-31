package setpack

import (
	"archive/tar"
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"a/b", "empty", "a/.hidden"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{"a/b/file": "text", "zero": "", "a/large": strings.Repeat("x", 3<<20), "a/" + strings.Repeat("long", 50): "y"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	all := map[string]string{}
	err := filepath.Walk(dir, func(p string, st os.FileInfo, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if st.IsDir() {
			all[rel] = "a directory"
			return nil
		}
		raw, err := os.ReadFile(p)
		all[rel] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestATreeComesBackAsItWas(t *testing.T) {
	dir := tree(t)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	var one, two bytes.Buffer
	packed, err := PackTree(t.Context(), dir, &one)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := PackTree(t.Context(), dir, &two); err != nil || again != packed || packed.Length != int64(one.Len()) {
		t.Errorf("%+v and %+v, %v", packed, again, err)
	}
	to := filepath.Join(t.TempDir(), "to")
	got, err := UnpackTree(t.Context(), bytes.NewReader(one.Bytes()), to)
	if err != nil || got != packed {
		t.Fatalf("%+v, %v", got, err)
	}
	if err := l.Close(); err != nil { // its name goes too
		t.Fatal(err)
	}
	was, is := files(t, dir), files(t, to)
	if len(was) != len(is) {
		t.Errorf("%d names, and %d were packed", len(is), len(was))
	}
	for name, text := range was {
		if is[name] != text {
			t.Errorf("%s has %d bytes, and had %d", name, len(is[name]), len(text))
		}
	}
	if _, err := UnpackTree(t.Context(), bytes.NewReader(one.Bytes()), to); err == nil {
		t.Error("it unpacked over what is there")
	}
}

func TestALinkIsNotPacked(t *testing.T) {
	dir := tree(t)
	if err := os.Symlink("/etc", filepath.Join(dir, "a", "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := PackTree(t.Context(), dir, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "a/link") {
		t.Errorf("%v", err)
	}
	if _, err := PackTree(t.Context(), filepath.Join(dir, "zero"), &bytes.Buffer{}); err == nil {
		t.Error("a file passed for a directory")
	}
}

// An archive writes nowhere but below its directory, and no name twice.
func TestAnArchiveStaysInItsDirectory(t *testing.T) {
	for _, bad := range [][]tar.Header{
		{{Name: "../out", Typeflag: tar.TypeReg}},
		{{Name: "/out", Typeflag: tar.TypeReg}},
		{{Name: "a/../../out", Typeflag: tar.TypeReg}},
		{{Name: ".", Typeflag: tar.TypeDir}},
		{{Name: "l", Typeflag: tar.TypeSymlink, Linkname: ".."}, {Name: "l/out", Typeflag: tar.TypeReg}},
		{{Name: "l", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"}},
		{{Name: "f", Typeflag: tar.TypeReg}, {Name: "f", Typeflag: tar.TypeReg}},
		{{Name: "p", Typeflag: tar.TypeFifo}},
		{{Name: "no/parent", Typeflag: tar.TypeReg}},
	} {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for i := range bad {
			if err := w.WriteHeader(&bad[i]); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		at := t.TempDir()
		if _, err := UnpackTree(t.Context(), &b, filepath.Join(at, "to")); err == nil {
			t.Errorf("%q was unpacked", bad[len(bad)-1].Name)
		}
		if left, err := os.ReadDir(at); err != nil || len(left) != 1 {
			t.Errorf("%q left %v, %v", bad[len(bad)-1].Name, left, err)
		}
	}
}

func TestOnlyWholePapersAndSlips(t *testing.T) {
	good := Papers{Schema: PapersSchema, Set: "s", Allowlist: []byte{1}, Authority: []byte{1}, Records: [][]byte{{1}}, Coordination: []byte{1}, Format: "f", Revision: 1}
	raw, err := good.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodePapers(raw); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*Papers){func(p *Papers) { p.Schema = "x" }, func(p *Papers) { p.Records = nil }, func(p *Papers) { p.Authority = nil }, func(p *Papers) { p.Coordination = nil }, func(p *Papers) { p.Revision = 0 }} {
		bad := good
		edit(&bad)
		if raw, err := bad.Encode(); err != nil {
			t.Fatal(err)
		} else if _, err := DecodePapers(raw); err == nil {
			t.Errorf("%+v", bad)
		}
	}
	for _, bad := range []string{string(raw) + "{}", strings.Replace(string(raw), `"set"`, `"other"`, 1), "", string(raw[:len(raw)-3])} {
		if _, err := DecodePapers([]byte(bad)); err == nil {
			t.Errorf("%s", bad)
		}
	}
	for _, bad := range []Slip{{}, {Schema: SlipSchema, SHA256: "00", Length: 1}, {Schema: SlipSchema, SHA256: strings.Repeat("0", 64)}, {Schema: SlipSchema, SHA256: strings.Repeat("0", 64), Length: 1, Entry: []byte("{}")}} {
		if raw, err := bad.Encode(); err != nil {
			t.Fatal(err)
		} else if _, _, err := DecodeSlip(raw); err == nil {
			t.Errorf("%+v", bad)
		}
	}
}
