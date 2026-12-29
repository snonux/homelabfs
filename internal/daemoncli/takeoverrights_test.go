package daemoncli

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rightsFiles are the certificate and key of the daemon and those of the controller.
type rightsFiles struct {
	pki                 *etcdPKI
	daemon, daemonKey   string
	control, controlKey string
}

func newRightsFiles(t *testing.T) rightsFiles {
	t.Helper()
	f := rightsFiles{pki: newEtcdPKI(t)}
	f.daemon, f.daemonKey = f.pki.identity(t, "daemon", false)
	f.control, f.controlKey = f.pki.identity(t, "controller", false)
	return f
}

func (f rightsFiles) set(c *Config) {
	c.AllOriginEtcdCert, c.AllOriginEtcdKey = f.daemon, f.daemonKey
	c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = f.control, f.controlKey
}

// issue writes a certificate of the test CA for the public key of private, and the key.
func (f rightsFiles) issue(t *testing.T, file, user string, private ed25519.PrivateKey, notAfter time.Time) (cert, key string) {
	t.Helper()
	f.pki.serial += 100
	leaf := &x509.Certificate{SerialNumber: big.NewInt(f.pki.serial), Subject: pkix.Name{CommonName: user}, NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, f.pki.root, private.Public(), f.pki.key)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return f.pki.write(t, file+".crt", "CERTIFICATE", der), f.pki.write(t, file+".key", "PRIVATE KEY", secret)
}

func (f rightsFiles) privateKey(t *testing.T, file string) ed25519.PrivateKey {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return key.(ed25519.PrivateKey)
}

func (f rightsFiles) copy(t *testing.T, file string) string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(f.pki.dir, "copy-of-"+filepath.Base(file))
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// The start refuses what gives no second user of etcd, by the names of the keys, and prints nothing of a key.
func TestTakeoverRightsKeys(t *testing.T) {
	f := newRightsFiles(t)
	hour := time.Now().Add(time.Hour)
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sameUser, sameUserKey := f.issue(t, "renewed", "daemon", other, hour)
	sameKey, sameKeyKey := f.issue(t, "second-name", "controller", f.privateKey(t, f.daemonKey), hour)
	nameless, namelessKey := f.issue(t, "nameless", "", other, hour)
	expired, expiredKey := f.issue(t, "expired", "controller", other, time.Now().Add(-time.Hour))
	open := f.copy(t, f.controlKey)
	if err := os.Chmod(open, 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.pki.dir, "link.key")
	if err := os.Symlink(f.controlKey, link); err != nil {
		t.Fatal(err)
	}
	pair := func(cert, key string) func(*Config) {
		return func(c *Config) { c.AllOriginTakeoverEtcdCert, c.AllOriginTakeoverEtcdKey = cert, key }
	}
	for name, x := range map[string]struct {
		set    func(*Config)
		want   string // "" is taken
		status bool   // refused without a look at the files too
	}{
		"a pair":                         {func(*Config) {}, "", false},
		"neither":                        {pair("", ""), "", false},
		"an expired one":                 {pair(expired, expiredKey), "", false},
		"without the takeover":           {func(c *Config) { c.AllOriginTakeover = false }, "require all_origin_takeover", true},
		"only the certificate":           {pair(f.control, ""), "go together", true},
		"only the key":                   {pair("", f.controlKey), "go together", true},
		"a relative path":                {pair("controller.crt", f.controlKey), "all_origin_takeover_etcd_cert must be clean", true},
		"a path that is not clean":       {pair(f.control, "/x/../key"), "all_origin_takeover_etcd_key must be clean", true},
		"a key in the volume":            {func(c *Config) { c.AllOriginTakeoverEtcdKey = filepath.Join(c.VolumeDir, "key") }, "overlaps volume_dir", true},
		"that of the daemon":             {pair(f.daemon, f.daemonKey), "another etcd user", true},
		"the daemon's key":               {pair(f.control, f.daemonKey), "another etcd user", true},
		"a copy of that of the daemon":   {pair(f.copy(t, f.daemon), f.copy(t, f.daemonKey)), "another etcd user", false},
		"another one of the same user":   {pair(sameUser, sameUserKey), "another etcd user", false},
		"another name with the same key": {pair(sameKey, sameKeyKey), "another etcd user", false},
		"no user":                        {pair(nameless, namelessKey), "names no etcd user", false},
		"a key of another certificate":   {pair(f.control, sameUserKey), "does not match", false},
		"both swapped":                   {pair(f.controlKey, f.control), "all_origin_takeover_etcd_cert", false},
		"a missing certificate":          {pair(f.control+"x", f.controlKey), "no such file", false},
		"a missing key":                  {pair(f.control, f.controlKey+"x"), "all_origin_takeover_etcd_key: no such file", false},
		"a key that others can read":     {pair(f.control, open), "all_origin_takeover_etcd_key must be a regular file", false},
		"a link to the key":              {pair(f.control, link), "all_origin_takeover_etcd_key must be a regular file", false},
		"no certificate of the daemon":   {func(c *Config) { c.AllOriginEtcdCert = f.daemonKey + "x" }, "all_origin_etcd_cert, to compare", false},
	} {
		t.Run(name, func(t *testing.T) {
			c, file := fixtureConfig(t)
			c.AllOrigin, c.AllOriginAuthority = true, filepath.Join(c.ControlDir, "authority")
			withTakeover(t, &c)
			f.set(&c)
			x.set(&c)
			writeAllOrigin(t, file, c)
			_, err := loadConfig(t.Context(), file)
			if x.want == "" && err != nil || x.want != "" && (err == nil || !strings.Contains(err.Error(), x.want)) {
				t.Errorf("%v", err)
			}
			for _, key := range []string{f.controlKey, f.daemonKey, sameUserKey} {
				raw, readErr := os.ReadFile(key)
				if secret := strings.Split(string(raw), "\n")[1]; readErr != nil || err != nil && strings.Contains(err.Error(), secret[len(secret)-24:]) {
					t.Errorf("the error prints a key: %v", readErr)
				}
			}
			if _, err := loadStatusConfig(t.Context(), file); (err != nil) != x.status {
				t.Errorf("status admission: %v", err)
			}
		})
	}
}

// A journal repair knows the two files in the control directory by the keys, and opens neither.
func TestTheControllersFilesAreNoRecords(t *testing.T) {
	c := Config{AllOriginTakeoverEtcdCert: "/control/x.crt", AllOriginTakeoverEtcdKey: "/control/x.key"}
	j := &stoppedJournal{c: c}
	if !j.isOther("/control/x.crt") || !j.isOther("/control/x.key") || j.isOther("/control/y.key") {
		t.Fatal("not told apart")
	}
}
