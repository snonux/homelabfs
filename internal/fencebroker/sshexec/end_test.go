package sshexec

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// endFixture is a store in real files with one operation that was accepted and nothing more, and a plans file.
func endFixture(t *testing.T) (c cli, out *bytes.Buffer, opened *int, args []string) {
	t.Helper()
	h := newHost(t)
	h.install(testGuard)
	e := h.enrol()
	key := ed25519.NewKeyFromSeed(make([]byte, 32))
	list, err := e.Allowlist([32]byte(key.Public().(ed25519.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	// No path may name a guest, and t.TempDir has the test's name only.
	store, copied := t.TempDir(), t.TempDir()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{store + "/ops", store + "/guard", store + "/attest", store + "/audit", store + "/key", copied + "/guard"} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	plans := filepath.Join(t.TempDir(), "plans.json")
	run := "42000000-0000-4000-8000-000000000070"
	doc := `{"plans":[{"run":"` + run + `","recovery":"` + run + `","form":1,"plan_sha256":"` + strings.Repeat("99", 32) +
		`","targets":[{"vm":"` + firstVM(t, list) + `","collateral":[{"kind":"etcd","subject":"` + run + `"}]}]}]}`
	if err := errors.Join(os.Chmod(store, 0o700), os.Chmod(copied, 0o700),
		os.WriteFile(filepath.Join(store, fencebroker.AllowlistPath), list, 0o400), os.WriteFile(filepath.Join(copied, fencebroker.AllowlistPath), list, 0o400),
		os.WriteFile(store+"/key/attest.ed25519", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o400),
		os.WriteFile(plans, []byte(doc), 0o600)); err != nil {
		t.Fatal(err)
	}
	accepted(t, h, store, copied)
	out, opened = &bytes.Buffer{}, new(int)
	c = cli{out: out, clock: &clock{now: time.Unix(1_800_000_000, 0)}, read: filestore.ReadUnprivileged, file: filestore.ReadFileUnprivileged,
		synced: func() error { return nil },
		open: func(dir, copyDir string) (brokerend.Store, error) {
			*opened++
			return filestore.OpenCopiedUnprivileged(dir, copyDir)
		}}
	return c, out, opened, []string{"broker-end", "-store", store, "-copy", copied, "-plans", plans, "-apply"}
}

func firstVM(t *testing.T, list []byte) string {
	t.Helper()
	a, err := codec.DecodeAllowlist(list)
	if err != nil {
		t.Fatal(err)
	}
	return a.Targets[0].VM.String()
}

// accepted stores one request, as a broker that is killed directly after it.
func accepted(t *testing.T, h *host, store, copied string) {
	t.Helper()
	_, request := brokerOver(t, h, &clock{now: time.Unix(1_800_000_000, 0)}, allow{})
	s, err := filestore.OpenCopiedUnprivileged(store, copied)
	if err != nil {
		t.Fatal(err)
	}
	raw := request(1)
	d := sha256.Sum256(raw)
	if err := errors.Join(s.Put("ops/"+hex.EncodeToString(d[:])+"/request.bin", raw), s.Close()); err != nil {
		t.Fatal(err)
	}
}

// The command ends the operation after its 120 s, with the key and the plans file from the disk, and then finds nothing.
func TestBrokerEndCommand(t *testing.T) {
	t.Parallel()
	c, out, opened, args := endFixture(t)
	if err := c.run(t.Context(), args); err != nil || !strings.Contains(out.String(), "ended UNKNOWN") || *opened != 1 {
		t.Fatalf("%v, %d locks\n%s", err, *opened, out)
	}
	if took := c.clock.Now().Sub(time.Unix(1_800_000_000, 0)); took != fencebroker.TotalBudget {
		t.Errorf("it took %v", took)
	}
	out.Reset()
	if err := c.run(t.Context(), args); err != nil || out.String() != "nothing is open\n" || *opened != 1 {
		t.Errorf("again: %v, %d locks\n%s", err, *opened, out)
	}
}

// Off by default: without -apply, or with any wrong call, no file is read and no lock is taken.
func TestBrokerEndNeedsApply(t *testing.T) {
	t.Parallel()
	c, out, opened, args := endFixture(t)
	files := 0
	file, read := c.file, c.read
	c.file = func(name string) ([]byte, error) { files++; return file(name) }
	c.read = func(dir, copyDir string) (fencebroker.Reader, error) { files++; return read(dir, copyDir) }
	named := append([]string{}, args...)
	named[6] = filepath.Join(t.TempDir(), "hfs-test1.json")
	for name, bad := range map[string][]string{"no -apply": args[:7], "no plans": append(args[:5:5], "-apply"), "no copy": append(args[:3:3], args[5:]...),
		"nothing": args[:1], "a word": append(args[:8:8], "x"), "a request": append(args[:8:8], "-request", "x"), "a key": append(args[:8:8], "-key", "x"), "names a guest": named} {
		if err := c.run(t.Context(), bad); err == nil || files+*opened != 0 || out.Len() != 0 {
			t.Errorf("%s: %v, %d files, %d locks\n%s", name, err, files, *opened, out)
		}
	}
}

// Another key than that of the allowlist, and a plans file that others may write, end nothing.
func TestBrokerEndRefusesUnsafeFiles(t *testing.T) {
	t.Parallel()
	c, out, opened, args := endFixture(t)
	if err := os.Chmod(args[6], 0o622); err != nil {
		t.Fatal(err)
	}
	if err := c.run(t.Context(), args); err == nil || *opened != 0 {
		t.Errorf("a plans file that others may write: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(args[2], "key/attest.ed25519")
	if err := errors.Join(os.Chmod(args[6], 0o600), os.Chmod(key, 0o600), os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := c.run(t.Context(), args); !errors.Is(err, fencebroker.ErrConfig) || *opened != 1 || strings.Contains(out.String(), "ended") {
		t.Errorf("another key: %v\n%s", err, out)
	}
	if err := brokerShowOpen(t, c, args); err != nil {
		t.Error(err)
	}
}

func brokerShowOpen(t *testing.T, c cli, args []string) error {
	t.Helper()
	var out bytes.Buffer
	c.out = &out
	if err := c.run(t.Context(), append([]string{"broker-show"}, args[1:5]...)); err == nil || !strings.Contains(out.String(), "stores its start") {
		return errors.New("not open any more: " + out.String())
	}
	return nil
}
