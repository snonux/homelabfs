//go:build linux

package csiintegration

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// pki is one case's own CA. Its keys live as long as the case (makeKeys).
type pki struct {
	t                 *testing.T
	dir, ca           string
	root              *x509.Certificate
	key               ed25519.PrivateKey
	serial            int64
	etcdCert, etcdKey string // the hosts' client certificate for the claim store
}

func newPKI(t *testing.T, dir string) *pki {
	t.Helper()
	must(t, os.Mkdir(dir, 0o700))
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	p := &pki{t: t, dir: dir, key: key, serial: 1}
	p.root = &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "case-ca"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(6 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, p.root, p.root, pub, key)
	must(t, err)
	p.root, err = x509.ParseCertificate(der)
	must(t, err)
	p.ca = p.write("ca.crt", "CERTIFICATE", der)
	return p
}

func (p *pki) write(name, kind string, der []byte) string {
	p.t.Helper()
	path := filepath.Join(p.dir, name)
	must(p.t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600))
	return path
}

func (p *pki) issue(name string, change func(*x509.Certificate)) (cert, key string) {
	p.t.Helper()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	must(p.t, err)
	p.serial++
	leaf := &x509.Certificate{SerialNumber: big.NewInt(p.serial), Subject: pkix.Name{CommonName: name}, NotBefore: p.root.NotBefore, NotAfter: p.root.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature}
	change(leaf)
	der, err := x509.CreateCertificate(rand.Reader, leaf, p.root, pub, p.key)
	must(p.t, err)
	raw, err := x509.MarshalPKCS8PrivateKey(private)
	must(p.t, err)
	return p.write(name+".crt", "CERTIFICATE", der), p.write(name+".key", "PRIVATE KEY", raw)
}

func serverFor(address string) func(*x509.Certificate) {
	return func(c *x509.Certificate) {
		c.IPAddresses, c.ExtKeyUsage = []net.IP{net.ParseIP(address)}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	}
}

// clientOf is a client certificate, with identity as its one URI if there is one.
func clientOf(identity string) func(*x509.Certificate) {
	return func(c *x509.Certificate) {
		c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		if u, err := url.Parse(identity); err == nil && identity != "" {
			c.URIs = []*url.URL{u}
		}
	}
}

func newID(t *testing.T) (id csirecord.ID) {
	t.Helper()
	_, err := rand.Read(id[:])
	must(t, err)
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	return id
}
