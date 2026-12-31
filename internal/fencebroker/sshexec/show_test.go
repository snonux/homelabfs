package sshexec

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokershow"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// The command reads the two places it was given, uses no host, helper or key, and has no other flag.
func TestBrokerShowCommand(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	h.install(testGuard)
	key := ed25519.NewKeyFromSeed(make([]byte, 32))
	list, err := h.enrol().Allowlist([32]byte(key.Public().(ed25519.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	store, copied := t.TempDir(), t.TempDir()
	for _, dir := range []string{store, copied} {
		for _, d := range []string{"ops", "guard", "attest", "audit"} {
			if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := errors.Join(os.Chmod(dir, 0o700), os.WriteFile(filepath.Join(dir, fencebroker.AllowlistPath), list, 0o400)); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	c := cli{out: &out, clock: &clock{now: time.Unix(1_800_000_000, 0)}, read: filestore.ReadUnprivileged}
	args := []string{"broker-show", "-store", store, "-copy", copied}
	if err := c.run(t.Context(), args); err != nil || !strings.Contains(out.String(), "open        nothing") {
		t.Errorf("%v\n%s", err, &out)
	}
	out.Reset()
	c.kernel = func() (fencebroker.Kernel, error) { return fencebroker.Kernel{}, errors.New("no sysctl") }
	if err := c.run(t.Context(), args); err != nil || !strings.Contains(out.String(), "proves no later start: no sysctl") {
		t.Errorf("%v\n%s", err, &out)
	}
	out.Reset()
	for _, more := range [][]string{{"-apply"}, {"-plans", "x"}, {"-key", "x"}, {"x"}} {
		if err := c.run(t.Context(), append(args[:5:5], more...)); err == nil || errors.As(err, new(brokershow.Status)) || out.Len() != 0 {
			t.Errorf("%q: %v\n%s", more, err, &out)
		}
	}
	for _, few := range [][]string{args[:1], args[:3]} {
		if err := c.run(t.Context(), few); err == nil || out.Len() != 0 {
			t.Errorf("%q: %v", few, err)
		}
	}
}
