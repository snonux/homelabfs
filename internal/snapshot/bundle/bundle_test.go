package bundle

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type making struct {
	t   *testing.T
	in  Input
	dir string
}

const volume = "11111111-1111-4111-8111-111111111111"

func newMaking(t *testing.T) *making {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &making{t: t, dir: t.TempDir()}
	m.in = Input{Key: key, Out: filepath.Join(m.dir, "bundle"), Tool: "test", Now: time.Unix(1e9, 0), Files: map[string][]string{}, Absent: map[string]string{},
		Sets: []Set{{Set: "22222222-2222-4222-8222-222222222222", SHA256: strings.Repeat("a", 64), Volume: volume, Nodes: []string{"n1", "n2", "n3"}}}}
	for _, n := range m.in.Sets[0].Nodes {
		m.adds("config", n+".json", `{"format_version":1,"node_id":"`+n+`","volume_id":"`+volume+`"}`)
	}
	for _, r := range Roles {
		switch {
		case r.Name == "config":
		case r.Always:
			m.adds(r.Name, r.Name+".txt", "the "+r.Name)
		default:
			m.in.Absent[r.Name] = "not needed in a test"
		}
	}
	return m
}

func (m *making) adds(role, name, content string) {
	m.t.Helper()
	to := filepath.Join(m.dir, "in", role)
	if err := errors.Join(os.MkdirAll(to, 0o700), os.WriteFile(filepath.Join(to, name), []byte(content), 0o644)); err != nil {
		m.t.Fatal(err)
	}
	m.in.Files[role] = append(m.in.Files[role], filepath.Join(to, name))
	delete(m.in.Absent, role)
}

func (m *making) public() ed25519.PublicKey { return m.in.Key.Public().(ed25519.PublicKey) }

func TestABundleIsWholeOrNone(t *testing.T) {
	m := newMaking(t)
	m.adds("etcd", "etcd", "\x7fELF -----BEGIN PRIVATE"+" KEY----- is a text in every program that reads keys")
	made, digest, err := Make(t.Context(), m.in)
	if err != nil {
		t.Fatal(err)
	}
	got, again, err := Check(t.Context(), m.in.Out, m.public())
	if err != nil || again != digest || len(got.Files) != len(made.Files) || len(got.Files) != 8 || len(got.Absent) != 7 {
		t.Fatalf("%+v %v %v", got, again, err)
	}
	sums, err := os.ReadFile(filepath.Join(m.in.Out, SumsName))
	if err != nil || strings.Count(string(sums), "\n") != 9 || !strings.Contains(string(sums), "  manifest.json\n") || hexSum(sums) != digest {
		t.Fatalf("%s %v", sums, err)
	}
	if _, _, err := Make(t.Context(), m.in); !errors.Is(err, fs.ErrExist) {
		t.Errorf("it wrote over a bundle: %v", err)
	}
	other, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Check(t.Context(), m.in.Out, other); err == nil {
		t.Error("a bundle of another signer")
	}
}

// Each change of a finished bundle is seen, and undone the bundle is whole again.
func TestAChangedBundleIsRefused(t *testing.T) {
	m := newMaking(t)
	if _, _, err := Make(t.Context(), m.in); err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(m.in.Out, name) }
	write := func(name, text string) func() error {
		return func() error { return os.WriteFile(at(name), []byte(text), 0o600) }
	}
	read := func(name string) string {
		raw, err := os.ReadFile(at(name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	of := func(name string, change func(string) string) (do, undo func() error) {
		is := read(name)
		return write(name, change(is)), write(name, is)
	}
	type step struct{ do, undo func() error }
	steps := map[string]step{
		"one more file":      {write("files/keys/more", "x"), func() error { return os.Remove(at("files/keys/more")) }},
		"one more directory": {func() error { return os.Mkdir(at("x"), 0o700) }, func() error { return os.Remove(at("x")) }},
		"a file less":        {func() error { return os.Rename(at("files/keys/keys.txt"), m.dir+"/k") }, func() error { return os.Rename(m.dir+"/k", at("files/keys/keys.txt")) }},
		"a link to the same": {
			func() error {
				return errors.Join(os.Rename(at("files/keys/keys.txt"), m.dir+"/k"), os.Symlink(m.dir+"/k", at("files/keys/keys.txt")))
			},
			func() error { return os.Rename(m.dir+"/k", at("files/keys/keys.txt")) },
		},
	}
	for what, x := range map[string]struct {
		name   string
		change func(string) string
	}{
		"a changed file": {"files/package/package.txt", func(s string) string { return strings.ToUpper(s) }},
		"a changed list": {ManifestName, func(s string) string { return strings.Replace(s, `"tool":"test"`, `"tool":"tset"`, 1) }},
		"changed sums":   {SumsName, func(s string) string { return s + "\n" }},
		"another seal":   {SealName, func(s string) string { return strings.Replace(s, `"signature":"`, `"signature":"00`, 1) }},
	} {
		do, undo := of(x.name, x.change)
		steps[what] = step{do, undo}
	}
	for what, s := range steps {
		if err := s.do(); err != nil {
			t.Fatal(what, err)
		}
		if _, _, err := Check(t.Context(), m.in.Out, m.public()); err == nil {
			t.Errorf("%s was not seen", what)
		}
		if err := s.undo(); err != nil {
			t.Fatal(what, err)
		}
	}
	if _, _, err := Check(t.Context(), m.in.Out, m.public()); err != nil {
		t.Error(err)
	}
}

func TestWhatMakesNoBundle(t *testing.T) {
	for what, x := range map[string]struct {
		change func(m *making)
		says   string
	}{
		"a role without a word":   {func(m *making) { delete(m.in.Absent, "oracle") }, `no file of role "oracle"`},
		"a reason for no package": {func(m *making) { delete(m.in.Files, "package"); m.in.Absent["package"] = "lost" }, `no file of role "package"`},
		"an empty reason":         {func(m *making) { m.in.Absent["oracle"] = " " }, "without a reason"},
		"a file and a reason":     {func(m *making) { m.in.Absent["keys"] = "why" }, "a file and a reason"},
		"an unknown role":         {func(m *making) { m.in.Absent["orakel"] = "why" }, "there is no role"},
		"no set":                  {func(m *making) { m.in.Sets = nil }, "without a set"},
		"one set twice":           {func(m *making) { m.in.Sets = append(m.in.Sets, m.in.Sets[0]) }, "is there twice"},
		"two files of one name":   {func(m *making) { m.in.Files["keys"] = append(m.in.Files["keys"], m.in.Files["keys"][0]) }, "would be one file"},
		"an empty file":           {func(m *making) { m.adds("hosts", "h", "") }, "is empty"},
		"a name with a space":     {func(m *making) { m.adds("hosts", "h h", "x") }, "no name for a file"},
		"a private key":           {func(m *making) { m.adds("trust", "ca", "x\n-----BEGIN EC PRIVATE"+" KEY-----\n") }, "looks like a private key"},
		"a key across two reads": {func(m *making) {
			m.adds("trust", "ca", strings.Repeat("x", 1<<20-20)+"-----BEGIN EC PRIVATE"+" KEY-----\n")
		}, "looks like a private key"},
		"the signer":                  {func(m *making) { m.adds("keys", "s", `{"schema":"homelabfs.snapshot-signer/1","seed":"x"}`) }, "looks like a private key"},
		"a raw key":                   {func(m *making) { m.adds("keys", "zfs", strings.Repeat("\x07", 32)) }, "as a raw key has"},
		"a node without a config":     {func(m *making) { m.in.Sets[0].Nodes[2] = "n4" }, "no configuration of node n4"},
		"the config of another":       {func(m *making) { m.in.Sets[0].Volume = "v" }, "for volume v"},
		"a config that is none":       {func(m *making) { m.adds("config", "x.json", "{}") }, "no configuration of a daemon"},
		"two configs of a node":       {func(m *making) { m.adds("config", "x.json", `{"node_id":"n1","volume_id":"`+volume+`"}`) }, "one node and one volume"},
		"a file that is a link":       {func(m *making) { m.links() }, "too many levels"},
		"a file that is no more here": {func(m *making) { m.in.Files["keys"] = []string{m.dir + "/no"} }, "no such file"},
	} {
		m := newMaking(t)
		x.change(m)
		_, _, err := Make(t.Context(), m.in)
		if err == nil || !strings.Contains(err.Error(), x.says) {
			t.Errorf("%s: %v", what, err)
		}
		if _, err := os.Lstat(m.in.Out); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s left a bundle: %v", what, err)
		}
	}
}

func (m *making) links() {
	name := filepath.Join(m.dir, "link")
	if err := os.Symlink(m.in.Files["keys"][0], name); err != nil {
		m.t.Fatal(err)
	}
	m.in.Files["keys"] = []string{name}
}

// The list is what is signed, so it has one form only.
func TestTheManifestHasOneForm(t *testing.T) {
	m := newMaking(t)
	made, _, err := Make(t.Context(), m.in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(m.in.Out, ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	if want, err := json.Marshal(made); err != nil || string(want) != string(raw) {
		t.Errorf("%s, not %s (%v)", raw, want, err)
	}
	if roles := slices.Sorted(maps.Keys(m.in.Files)); !slices.IsSorted(roles) || len(roles) != 5 {
		t.Errorf("%v", roles)
	}
}

// A name that leads to the bundle is as good as its own, and no better.
func TestALinkToABundleHidesNothing(t *testing.T) {
	m := newMaking(t)
	if _, _, err := Make(t.Context(), m.in); err != nil {
		t.Fatal(err)
	}
	link := m.in.Out + "-latest"
	if err := os.Symlink(m.in.Out, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Check(t.Context(), link, m.public()); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(filepath.Join(m.in.Out, "README"), []byte("run this first"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Check(t.Context(), link, m.public()); err == nil {
		t.Error("a file that nobody signed passes behind a link")
	}
}
