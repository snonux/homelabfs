//go:build linux

package daemoncli

// What is done with a set that is kept (task nv3): its files into a directory, a bundle beside it, and the daemon forgets it.

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/writeout"
)

// keeping is a sealed set of a volume that serves.
type keeping struct {
	*packing
	set, shelf string
	authority  string
}

func newKeeping(t *testing.T) *keeping {
	t.Helper()
	k := &keeping{packing: newPacking(t), shelf: privateTemp(t)}
	for m, more := range [][]string{{"--papers"}, nil, nil} {
		if err := k.packs(m, more...); err != nil {
			t.Fatalf("host %d: %v", m, err)
		}
	}
	k.set = filepath.Join(k.shelf, "set")
	if _, err := k.seals(k.set); err != nil {
		t.Fatal(err)
	}
	h, err := record.NormalAuthorityHash(k.s.e.auth)
	if err != nil {
		t.Fatal(err)
	}
	k.authority = hex.EncodeToString(h[:])
	return k
}

// The volume serves on, a person gets the files of the set and packs a bundle, the daemon forgets the set and has room again, and the volume still
// goes back to the copy.
func TestASetIsKeptAndTheDaemonForgetsIt(t *testing.T) {
	k := newKeeping(t)
	k.filesComeOut()
	k.bundled()
	k.requestsRefused()
	k.forgets()
	k.stop()
	k.rollsBackTo(k.set)
}

func (k *keeping) filesComeOut() {
	k.t.Helper()
	out := filepath.Join(k.shelf, "out")
	args := []string{"snapshot", "files", "--set-dir", k.set, "--out"}
	k.refuses("another signer", k.ranErr(append(args, out, "--signer", strings.Repeat("0", 64))...), "seal")
	k.refuses("into the set", k.ranErr(append(args, k.set+"/records/out", "--signer", k.signerHex)...), "would be a part of")
	for _, name := range []string{out, out + ".part"} {
		if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			k.t.Fatalf("a refusal left %s: %v", name, err)
		}
	}
	says := k.says(append(args, out, "--signer", k.signerHex)...)
	if says["set"] != k.s.id.String() || says["volume"] != k.configs[0].VolumeID {
		k.t.Errorf("%v", says)
	}
	for name := range k.want { // that of the set, as newPacking left it
		want := ""
		if name == "file 0" {
			want = packedText
		}
		if raw, err := os.ReadFile(filepath.Join(out, keptFiles, name)); err != nil || string(raw) != want {
			k.t.Errorf("%s has %q: %v", name, raw, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(out, keptListing))
	if err != nil {
		k.t.Fatal(err)
	}
	n := 0
	for s := bufio.NewScanner(bytes.NewReader(raw)); s.Scan(); n++ {
		var l writeout.Line
		if err := json.Unmarshal(s.Bytes(), &l); err != nil || l.Path != "." && !k.want[l.Path] {
			k.t.Errorf("%s: %v", s.Text(), err)
		}
	}
	if n != len(k.want)+1 {
		k.t.Errorf("%d lines for %d files", n, len(k.want))
	}
	k.refuses("a second time", k.ranErr(append(args, out, "--signer", k.signerHex)...), "is there already")
}

func (k *keeping) bundled() {
	k.t.Helper()
	out := filepath.Join(k.shelf, "bundle")
	args := []string{"snapshot", "bundle", "--set-dir", k.set, "--key", k.key, "--out", out}
	for _, role := range []string{"package", "trust", "keys", "runbook"} {
		name := filepath.Join(k.shelf, role+".txt")
		if err := os.WriteFile(name, []byte("the "+role), 0o600); err != nil {
			k.t.Fatal(err)
		}
		args = append(args, "--file", role+"="+name)
	}
	for _, role := range []string{"previous", "source", "hosts", "etcd", "fence", "client", "images", "oracle"} {
		args = append(args, "--without", role+"=a test")
	}
	for m := range 2 {
		args = append(args, "--file", "config="+k.copied(m))
	}
	k.refuses("a node without a configuration", k.ranErr(args...), "no configuration of node "+k.configs[2].NodeID)
	if err := os.RemoveAll(out + ".part"); err != nil { // as the operator does, who has looked at it
		k.t.Fatal(err)
	}
	made := k.says(append(args, "--file", "config="+k.copied(2))...)
	check := []string{"snapshot", "bundle-check", "--bundle", out, "--signer"}
	says := k.says(append(check, k.signerHex, "--set-dir", k.set)...)
	if says["sums_sha256"] != made["sums_sha256"] || len(says["sets_read"].([]any)) != 1 || says["files"] != 7.0 {
		k.t.Errorf("%v, made as %v", says, made)
	}
	k.refuses("another signer", k.ranErr(append(check, strings.Repeat("0", 64))...), "not signed by this key")
	k.refuses("files into it", k.ranErr("snapshot", "files", "--set-dir", k.set, "--signer", k.signerHex, "--out", out+"/files/out"), "which has a seal")
	k.damaged(func() error { return k.ranErr(append(check, k.signerHex, "--set-dir", k.set)...) })
}

// damaged changes in turn a byte of a file of each component, also of those that no restore reads, and takes one away. The check has to see all of it.
func (k *keeping) damaged(check func() error) {
	k.t.Helper()
	seen := map[string]bool{}
	err := filepath.WalkDir(k.set, func(p string, d fs.DirEntry, err error) error {
		of := filepath.Dir(p)
		if err != nil || !d.Type().IsRegular() || seen[of] {
			return err
		}
		if st, err := d.Info(); err != nil || st.Size() == 0 {
			return err
		}
		seen[of] = true
		k.changed(p, func(b []byte) []byte { b[len(b)/2] ^= 1; return b }, func() {
			if check() == nil {
				k.t.Errorf("a changed byte in %s passes", strings.TrimPrefix(p, k.set))
			}
		})
		if err := os.Rename(p, k.shelf+"/away"); err != nil {
			return err
		}
		if check() == nil {
			k.t.Errorf("without %s it passes", strings.TrimPrefix(p, k.set))
		}
		return os.Rename(k.shelf+"/away", p)
	})
	if err != nil || len(seen) < 8 {
		k.t.Errorf("%d directories damaged: %v", len(seen), err)
	}
	if err := check(); err != nil {
		k.t.Errorf("the whole set: %v", err)
	}
}

// copied is the configuration of host m under a name of its own.
func (k *keeping) copied(m int) string {
	k.t.Helper()
	raw, err := os.ReadFile(configName(k.configs[m]))
	name := filepath.Join(k.shelf, "node-"+itoa(m)+".json")
	if err = errors.Join(err, os.WriteFile(name, raw, 0o600)); err != nil {
		k.t.Fatal(err)
	}
	return name
}

func (k *keeping) request(name string, more ...string) []string {
	return append([]string{"snapshot", "release-request", "--closure", k.s.e.auth.Closure.String(), "--set", k.s.id.String(), "--expected-authority-sha256", k.authority, "--out", filepath.Join(k.shelf, name)}, more...)
}

func (k *keeping) requestsRefused() {
	k.t.Helper()
	the := []string{"--set-dir", k.set, "--signer", k.signerHex}
	for what, x := range map[string]struct {
		args []string
		says string
	}{
		"no word on the copy":     {[]string{"--mode", "DISCARD"}, "needs its copy"},
		"a copy and none":         {append([]string{"--mode", "DISCARD", "--no-copy"}, the...), "needs its copy"},
		"a copy of an incomplete": {append([]string{"--mode", "DISCARD", "--outcome", "INCOMPLETE"}, the...), "only a CAPTURED set"},
		"REPLACE without one":     {[]string{"--mode", "REPLACE"}, "a REPLACE needs the copy"},
		"RETIRE":                  {append([]string{"--mode", "RETIRE"}, the...), "refuses every RETIRE"},
		"another set":             {append([]string{"--mode", "DISCARD", "--set", uuidN(0xc7).String()}, the...), "has set " + k.s.id.String()},
		"another signer":          {[]string{"--mode", "DISCARD", "--set-dir", k.set, "--signer", strings.Repeat("0", 64)}, "seal"},
	} {
		k.refuses(what, k.ranErr(k.request("no", x.args...)...), x.says)
	}
	// A copy that lost a byte is none.
	name := filepath.Join(k.set, k.configs[0].NodeID+"-journal")
	var victim string // its largest file
	most := int64(0)
	err := filepath.WalkDir(name, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		st, err := d.Info()
		if err == nil && st.Size() > most {
			victim, most = p, st.Size()
		}
		return err
	})
	if err != nil || victim == "" {
		k.t.Fatalf("no file in %s: %v", name, err)
	}
	k.t.Logf("damaging %s", strings.TrimPrefix(victim, k.set))
	k.changed(victim, func(b []byte) []byte { b[len(b)/2] ^= 1; return b }, func() {
		if err := k.ranErr(k.request("no", append([]string{"--mode", "DISCARD"}, the...)...)...); err == nil {
			k.t.Error("a damaged copy let the daemon forget the set")
		}
	})
	if _, err := os.Lstat(filepath.Join(k.shelf, "no")); !errors.Is(err, fs.ErrNotExist) {
		k.t.Errorf("a refusal left a request: %v", err)
	}
	k.says(k.request("replace", append([]string{"--mode", "REPLACE"}, the...)...)...)
	if c := k.call("replace"); c.Confirm != "" || len(c.Manifest) == 0 || len(c.Seal) == 0 || len(c.Inventory) != 10 {
		k.t.Errorf("the REPLACE has %d inventory records and confirms %q", len(c.Inventory), c.Confirm)
	}
}

func (k *keeping) call(name string) (c admin.BackupReleaseCall) {
	k.t.Helper()
	raw, err := os.ReadFile(filepath.Join(k.shelf, name))
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		k.t.Fatal(err)
	}
	return c
}

// forgets hands the request to A's daemon. The pins go at A and at B.
func (k *keeping) forgets() {
	t := k.t
	t.Helper()
	s := k.s.e.snapshotCluster
	if held, err := s.serves[0].snapshot.Pins(); err != nil || len(held) == 0 {
		t.Fatalf("nothing is pinned: %v", err)
	}
	k.says(k.request("discard", "--mode", "DISCARD", "--set-dir", k.set, "--signer", k.signerHex)...)
	c := k.call("discard")
	in := s.discard(k.s.id, "CAPTURED") // with a token as the server makes it
	if !bytes.Equal(in.Request, c.Request) || c.Confirm != admin.BackupReleaseConfirmText(admin.BackupDiscard, k.s.id.String(), c.Request) {
		t.Fatalf("%s confirms %q", c.Request, c.Confirm)
	}
	if out, err := s.release(0, in); err != nil || out.Status.Pinned {
		t.Fatalf("%+v %v", out, err)
	}
	s.wantPins(0, 0)
	s.wantPins(1, 0)
}
