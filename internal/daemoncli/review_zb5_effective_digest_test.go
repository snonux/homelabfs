package daemoncli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Independent review of 2a1ccc11: bind the effective view list in checkedDigest
// without changing the single-view digest. Synthetic files only.

func reviewZB5DigestPair(t *testing.T) (Config, csiFile) {
	t.Helper()
	cert := filepath.Join(t.TempDir(), "synth")
	if err := os.WriteFile(cert, []byte("synth-cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := csiFile{
		View: "root", APICert: cert, APIKey: cert, APIClientCA: cert,
		EtcdCA: cert, EtcdCert: cert, EtcdKey: cert,
	}
	c := Config{NFSListen: "127.0.0.1:12049", NFSCSI: "/synthetic/csi.json"}
	return c, f
}

func reviewZB5Digest(t *testing.T, c Config, f csiFile) string {
	t.Helper()
	sum, err := checkedDigest(c, f)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func reviewZB5LegacyDigest(t *testing.T, c Config, f csiFile) string {
	t.Helper()
	names := []string{f.APICert, f.APIKey, f.APIClientCA, f.EtcdCA, f.EtcdCert, f.EtcdKey}
	sums := make([][sha256.Size]byte, len(names))
	for i, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		sums[i] = sha256.Sum256(raw)
	}
	raw, err := json.Marshal([]any{c, f, sums})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestReviewZB5SingleViewDigestBytes(t *testing.T) {
	c, f := reviewZB5DigestPair(t)
	want := reviewZB5LegacyDigest(t, c, f)
	if got := reviewZB5Digest(t, c, f); got != want {
		t.Fatalf("nil Views digest %s, want legacy %s", got, want)
	}
	f.Views = []csiView{}
	if got := reviewZB5Digest(t, c, f); got != want {
		t.Fatalf("empty Views digest %s, want legacy %s", got, want)
	}
}

func TestReviewZB5EffectiveNameAndPortBind(t *testing.T) {
	c, f := reviewZB5DigestPair(t)
	c.NFSViews = []csiView{{View: "reader", ReadOnly: true, Port: 24000}}
	f.Views = []csiView{{View: "reader", ReadOnly: true, Port: 24000}}
	first := reviewZB5Digest(t, c, f)
	f.Views[0].View = "alias"
	if reviewZB5Digest(t, c, f) == first {
		t.Fatal("renaming the effective view left the digest unchanged")
	}
	f.Views[0] = csiView{View: "reader", ReadOnly: true, Port: 24001}
	if reviewZB5Digest(t, c, f) == first {
		t.Fatal("moving the effective port left the digest unchanged")
	}
}

func TestReviewZB5ViewOrderChangesDigest(t *testing.T) {
	c, f := reviewZB5DigestPair(t)
	a := csiView{View: "reader", ReadOnly: true, Port: 24000}
	b := csiView{View: "alias", Port: 24001}
	c.NFSViews = []csiView{a, b}
	f.Views = []csiView{a, b}
	first := reviewZB5Digest(t, c, f)
	f.Views[0], f.Views[1] = f.Views[1], f.Views[0]
	if reviewZB5Digest(t, c, f) == first {
		t.Fatal("reordering only the effective views left the digest unchanged")
	}
}

func TestReviewZB5SecondExtraViewCounts(t *testing.T) {
	c, f := reviewZB5DigestPair(t)
	c.NFSViews = []csiView{
		{View: "reader", ReadOnly: true, Port: 24000},
		{View: "alias", Port: 24001},
	}
	f.Views = append([]csiView(nil), c.NFSViews...)
	first := reviewZB5Digest(t, c, f)
	f.Views[1].Port = 24002
	if reviewZB5Digest(t, c, f) == first {
		t.Fatal("changing the second extra port left the digest unchanged")
	}
	f.Views = f.Views[:1]
	if reviewZB5Digest(t, c, f) == first {
		t.Fatal("dropping the second extra view left the digest unchanged")
	}
}

func TestReviewZB5DigestStableAndMismatch(t *testing.T) {
	c, f := reviewZB5DigestPair(t)
	c.NFSViews = []csiView{{View: "reader", ReadOnly: true, Port: 24000}}
	f.Views = []csiView{{View: "reader", ReadOnly: true, Port: 24000}}
	first := reviewZB5Digest(t, c, f)
	if reviewZB5Digest(t, c, f) != first {
		t.Fatal("the same synthetic inputs produced two digests")
	}
	f.Views[0].Port = 24009
	if reviewZB5Digest(t, c, f) == first {
		t.Fatal("Config.NFSViews hid a different effective port")
	}
}
