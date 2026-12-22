package hostreg_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
)

// The binding round-trips as canonical bytes and holds no private key
// field.
func TestBindingCanonicalRoundTrip(t *testing.T) {
	f := hostregtest.New(t)
	raw, err := os.ReadFile(f.BindingFile)
	if err != nil {
		t.Fatal(err)
	}
	b, err := hostreg.LoadBinding(f.BindingFile, uint32(os.Geteuid()))
	if err != nil || !reflect.DeepEqual(b, f.Binding) {
		t.Fatalf("load: %+v %v", b, err)
	}
	again, err := hostreg.EncodeBinding(b)
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("re-encode differs: %s %v", again, err)
	}
	for _, word := range []string{"private", "signer", "seed"} {
		if strings.Contains(string(raw), word) {
			t.Fatalf("binding names %q: %s", word, raw)
		}
	}
}

// Every defect of the binding document is refused.
func TestBindingRefusesInvalidDocument(t *testing.T) {
	f := hostregtest.New(t)
	good, err := hostreg.EncodeBinding(f.Binding)
	if err != nil {
		t.Fatal(err)
	}
	edit := func(set func(*hostreg.Binding)) hostreg.Binding { b := f.Binding; set(&b); return b }
	for name, b := range map[string]hostreg.Binding{
		"schema":             edit(func(b *hostreg.Binding) { b.Schema = "homelabfs.emergency-binding/2" }),
		"minor":              edit(func(b *hostreg.Binding) { b.Minor = 2 }),
		"zero registry":      edit(func(b *hostreg.Binding) { b.Registry = "00000000-0000-0000-0000-000000000000" }),
		"uppercase registry": edit(func(b *hostreg.Binding) { b.Registry = strings.ToUpper(b.Registry) }),
		"short run":          edit(func(b *hostreg.Binding) { b.Run = b.Run[1:] }),
		"empty host boot":    edit(func(b *hostreg.Binding) { b.HostBoot = "" }),
		"short public key":   edit(func(b *hostreg.Binding) { b.FrontierPublicKey = b.FrontierPublicKey[2:] }),
		"zero policy pin":    edit(func(b *hostreg.Binding) { b.BrokerPolicySHA256 = strings.Repeat("0", 64) }),
		"empty allowlist":    edit(func(b *hostreg.Binding) { b.BrokerAllowlistSHA256 = "" }),
		"uppercase key pin":  edit(func(b *hostreg.Binding) { b.BrokerAttestationKeySHA256 = strings.Repeat("A", 64) }),
		"relative host":      edit(func(b *hostreg.Binding) { b.HostStore = "host" }),
		"unclean audit":      edit(func(b *hostreg.Binding) { b.AuditStore += "/" }),
		"root witness":       edit(func(b *hostreg.Binding) { b.Witness = "/" }),
		"empty journal":      edit(func(b *hostreg.Binding) { b.Journal = "" }),
		"same directories":   edit(func(b *hostreg.Binding) { b.AuditStore = b.HostStore }),
		"nested directories": edit(func(b *hostreg.Binding) { b.Witness = filepath.Join(b.Journal, "w") }),
	} {
		if _, err := hostreg.EncodeBinding(b); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	s := string(good)
	for name, raw := range map[string]string{
		"empty":         "",
		"whitespace":    s + "\n",
		"trailing":      s + "{}",
		"unknown field": strings.Replace(s, `{"audit_store"`, `{"a":1,"audit_store"`, 1),
		"missing field": strings.Replace(s, `"minor":0,`, "", 1),
		"null field":    strings.Replace(s, `"minor":0`, `"minor":null`, 1),
		"case variant":  strings.Replace(s, `"minor"`, `"Minor"`, 1),
		"duplicate":     strings.Replace(s, `"minor":0,`, `"minor":0,"minor":0,`, 1),
		"private key":   strings.Replace(s, `"minor":0,`, `"frontier_private_key":"00","minor":0,`, 1),
		"unsorted":      `{"schema":"` + hostreg.BindingSchema + `",` + s[1:],
		"array":         "[" + s + "]",
	} {
		if raw == s {
			t.Fatalf("%s: the edit did not change the document", name)
		}
		if _, err := hostreg.DecodeBinding([]byte(raw)); err == nil {
			t.Errorf("%s: decoded", name)
		}
	}
	if _, err := hostreg.DecodeBinding(good); err != nil {
		t.Fatalf("control: %v", err)
	}
}

// The file checks of the policy loader hold for the binding: a symlink, a
// directory, a group- or other-writable file, another owner, an oversized
// file and a missing file are refused.
func TestLoadBindingRefusesUnsafeFile(t *testing.T) {
	uid := uint32(os.Geteuid())
	f := hostregtest.New(t)
	good, err := os.ReadFile(f.BindingFile)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, raw []byte, mode os.FileMode) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(f.BindingFile, link); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		path string
		uid  uint32
	}{
		"symlink":        {link, uid},
		"directory":      {dir, uid},
		"missing":        {filepath.Join(dir, "absent"), uid},
		"group writable": {write("g", good, 0o620), uid},
		"other writable": {write("o", good, 0o602), uid},
		"foreign owner":  {f.BindingFile, uid + 1},
		"oversized":      {write("big", append(bytes.Clone(good), bytes.Repeat([]byte(" "), hostreg.MaxBinding)...), 0o600), uid},
	} {
		if b, err := hostreg.LoadBinding(tc.path, tc.uid); err == nil {
			t.Errorf("%s: loaded %+v", name, b)
		}
	}
	if _, err := hostreg.LoadBinding(write("ok", good, 0o644), uid); err != nil {
		t.Fatalf("control (0644, no group or other write): %v", err)
	}
}

// Each directory must exist as a real 0700 directory of the daemon UID
// outside the daemon's trees. A missing one is refused and not created.
func TestCheckDirsRefusesAndCreatesNothing(t *testing.T) {
	uid := uint32(os.Geteuid())
	for name, tc := range map[string]struct {
		setup   func(t *testing.T, b hostreg.Binding)
		uid     uint32
		outside func(b hostreg.Binding) []hostreg.Dir
	}{
		"missing": {setup: func(t *testing.T, b hostreg.Binding) {
			if err := os.Remove(b.Witness); err != nil {
				t.Fatal(err)
			}
		}, uid: uid},
		"mode 0750": {setup: func(t *testing.T, b hostreg.Binding) {
			if err := os.Chmod(b.AuditStore, 0o750); err != nil {
				t.Fatal(err)
			}
		}, uid: uid},
		"regular file": {setup: func(t *testing.T, b hostreg.Binding) {
			if err := os.Remove(b.Journal); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(b.Journal, nil, 0o700); err != nil {
				t.Fatal(err)
			}
		}, uid: uid},
		"symlink": {setup: func(t *testing.T, b hostreg.Binding) {
			if err := os.Rename(b.HostStore, b.HostStore+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(b.HostStore+".real", b.HostStore); err != nil {
				t.Fatal(err)
			}
		}, uid: uid},
		"foreign owner": {setup: func(*testing.T, hostreg.Binding) {}, uid: uid + 1},
		"inside volume_dir": {setup: func(*testing.T, hostreg.Binding) {}, uid: uid, outside: func(b hostreg.Binding) []hostreg.Dir {
			return []hostreg.Dir{{Field: "volume_dir", Path: filepath.Dir(b.HostStore)}}
		}},
		"around mountpoint": {setup: func(*testing.T, hostreg.Binding) {}, uid: uid, outside: func(b hostreg.Binding) []hostreg.Dir {
			return []hostreg.Dir{{Field: "mountpoint", Path: filepath.Join(b.Journal, "mnt")}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := hostregtest.New(t)
			tc.setup(t, f.Binding)
			var outside []hostreg.Dir
			if tc.outside != nil {
				outside = tc.outside(f.Binding)
			}
			check := func() {
				t.Helper()
				if err := f.Binding.CheckDirs(tc.uid, outside); err == nil {
					t.Fatal("directories accepted")
				}
			}
			switch name {
			case "missing":
				check()
				if _, err := os.Lstat(f.Binding.Witness); !os.IsNotExist(err) {
					t.Fatalf("missing directory after the check: %v", err)
				}
			case "symlink", "regular file":
				check()
			default:
				before := tree(t, f.Binding)
				check()
				sameTree(t, before, tree(t, f.Binding))
			}
		})
	}
	f := hostregtest.New(t)
	if err := f.Binding.CheckDirs(uid, []hostreg.Dir{{Field: "volume_dir", Path: t.TempDir()}, {Field: "mountpoint", Path: ""}}); err != nil {
		t.Fatalf("control: %v", err)
	}
}
