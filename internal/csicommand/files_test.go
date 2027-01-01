//go:build linux

package csicommand

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newAuthority(t *testing.T) authority {
	t.Helper()
	a := authority{key: newKey(t)}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	raw, err := x509.CreateCertificate(rand.Reader, c, c, &a.key.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	if a.cert, err = x509.ParseCertificate(raw); err != nil {
		t.Fatal(err)
	}
	return a
}

// issue signs c, which names its use and validity, and returns it and its key as PEM.
func (a authority) issue(t *testing.T, c *x509.Certificate) (cert, key []byte) {
	t.Helper()
	k := newKey(t)
	c.SerialNumber, c.KeyUsage = big.NewInt(2), x509.KeyUsageDigitalSignature
	raw, err := x509.CreateCertificate(rand.Reader, c, a.cert, &k.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
}

func (a authority) pem() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.cert.Raw})
}

func parseID(t *testing.T, s string) (id csirecord.ID) {
	t.Helper()
	if err := id.UnmarshalText([]byte(s)); err != nil {
		t.Fatal(err)
	}
	return id
}

// nodeCertificate is the template of a worker's certificate.
func nodeCertificate(t *testing.T, worker string) *x509.Certificate {
	t.Helper()
	u, err := url.Parse(csihostapi.Identity(parseID(t, cluster), worker))
	if err != nil {
		t.Fatal(err)
	}
	return &x509.Certificate{URIs: []*url.URL{u}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
}

// credentials makes a good directory.
func credentials(t *testing.T, a authority, c *x509.Certificate) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "credentials")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cert, key := a.issue(t, c)
	for name, raw := range map[string][]byte{"node.crt": cert, "node.key": key, "host-ca.crt": a.pem()} {
		mode := os.FileMode(0o644)
		if name == "node.key" {
			mode = 0o600
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, mode); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCredentials(t *testing.T) {
	a := newAuthority(t)
	cert, ca, err := loadCredentials(credentials(t, a, nodeCertificate(t, "worker-a")))
	if err != nil || !ca.Equal(a.cert) || cert.PrivateKey == nil {
		t.Fatalf("%v", err)
	}
	// The one that ends first counts, whichever it is.
	soon := &x509.Certificate{NotAfter: time.Now().Add(time.Second)}
	if !firstEnd(cert.Leaf, soon).Equal(soon.NotAfter) || !firstEnd(soon, ca).Equal(soon.NotAfter) {
		t.Fatal("not the first end")
	}
	for name, x := range map[string]struct {
		spoil func(dir string) error
		want  string
	}{
		"directory open to the group": {func(d string) error { return os.Chmod(d, 0o750) }, "0700"},
		"directory open to others":    {func(d string) error { return os.Chmod(d, 0o701) }, "0700"},
		"key open to the group":       {func(d string) error { return os.Chmod(filepath.Join(d, "node.key"), 0o640) }, "node.key"},
		"key open to others":          {func(d string) error { return os.Chmod(filepath.Join(d, "node.key"), 0o604) }, "node.key"},
		"certificate others write":    {func(d string) error { return os.Chmod(filepath.Join(d, "node.crt"), 0o646) }, "node.crt"},
		"CA the group writes":         {func(d string) error { return os.Chmod(filepath.Join(d, "host-ca.crt"), 0o664) }, "host-ca.crt"},
		"missing key":                 {func(d string) error { return os.Remove(filepath.Join(d, "node.key")) }, "node.key"},
		"second name of the key": {func(d string) error {
			return os.Link(filepath.Join(d, "node.key"), filepath.Join(filepath.Dir(d), "copy"))
		}, "node.key"},
		"key is a link": {func(d string) error {
			return os.Rename(filepath.Join(d, "node.key"), filepath.Join(d, "real"))
		}, "node.key"},
		"key is a pipe": {func(d string) error {
			k := filepath.Join(d, "node.key")
			if err := os.Remove(k); err != nil {
				return err
			}
			return syscall.Mkfifo(k, 0o600)
		}, "node.key"},
		"two CAs": {func(d string) error {
			return os.WriteFile(filepath.Join(d, "host-ca.crt"), append(a.pem(), a.pem()...), 0o600)
		}, "exactly one"},
		"another certificate's key": {func(d string) error {
			_, key := a.issue(t, nodeCertificate(t, "worker-a"))
			return os.WriteFile(filepath.Join(d, "node.key"), key, 0o600)
		}, "does not match"},
		"directory in a place that others can change": {func(d string) error { return os.Chmod(filepath.Dir(d), 0o777) }, "can be changed"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := credentials(t, a, nodeCertificate(t, "worker-a"))
			key, err := os.ReadFile(filepath.Join(dir, "node.key"))
			must(t, err)
			must(t, x.spoil(dir))
			if name == "key is a link" {
				must(t, os.Symlink("real", filepath.Join(dir, "node.key")))
			}
			_, _, err = loadCredentials(dir)
			wantError(t, err, x.want)
			for line := range strings.Lines(string(key)) {
				if !strings.HasPrefix(line, "-") && strings.Contains(err.Error(), strings.TrimSpace(line)) {
					t.Error("the error contains the key")
				}
			}
		})
	}
	dir := credentials(t, a, nodeCertificate(t, "worker-a"))
	must(t, os.Symlink(dir, dir+"-link"))
	_, _, err = loadCredentials(dir + "-link")
	wantError(t, err, "not a directory")

	old := nodeCertificate(t, "worker-a")
	old.NotAfter = time.Now().Add(-time.Minute)
	_, _, err = loadCredentials(credentials(t, a, old))
	wantError(t, err, "not valid now")
	early := nodeCertificate(t, "worker-a")
	early.NotBefore = time.Now().Add(time.Minute)
	_, _, err = loadCredentials(credentials(t, a, early))
	wantError(t, err, "not valid now")
}

func TestCredentialsOfAnotherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to give a file away")
	}
	for _, name := range []string{"", "node.key", "node.crt", "host-ca.crt"} {
		dir := credentials(t, newAuthority(t), nodeCertificate(t, "worker-a"))
		must(t, os.Chown(filepath.Join(dir, name), 65534, -1))
		if _, _, err := loadCredentials(dir); err == nil {
			t.Errorf("%q of another user was accepted", name)
		}
	}
}

func TestStateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	_, _, err := prepareState(dir)
	wantError(t, err, "no such file") // a lost directory is never made again
	must(t, os.Mkdir(dir, 0o755))
	must(t, os.Chmod(dir, 0o755)) // whatever the umask
	_, _, err = prepareState(dir)
	wantError(t, err, "0700")
	must(t, os.Chmod(dir, 0o700))
	mounts, intents, err := prepareState(dir)
	if err != nil || mounts != filepath.Join(dir, "mounts") || intents != filepath.Join(dir, "intents") {
		t.Fatal(mounts, intents, err)
	}
	for _, d := range []string{mounts, intents} {
		if st, err := os.Stat(d); err != nil || st.Mode() != os.ModeDir|0o700 {
			t.Fatal(st, err)
		}
	}
	// A crash between the two leaves one of them, still empty.
	must(t, os.Remove(intents))
	if _, _, err = prepareState(dir); err != nil {
		t.Fatal(err)
	}
	// One that is lost beside records may have named a claim or a mount.
	for _, x := range [][2]string{{mounts, intents}, {intents, mounts}} {
		record := filepath.Join(x[0], "x.json")
		must(t, os.WriteFile(record, nil, 0o600))
		must(t, os.Remove(x[1]))
		_, _, err = prepareState(dir)
		wantError(t, err, "is missing beside records")
		if _, err := os.Stat(x[1]); err == nil {
			t.Fatal("made again")
		}
		must(t, os.Remove(record))
		_, _, err = prepareState(dir)
		must(t, err)
	}
	must(t, os.Chmod(mounts, 0o770))
	_, _, err = prepareState(dir)
	wantError(t, err, "0700")
}
