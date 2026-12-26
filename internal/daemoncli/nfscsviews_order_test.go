package daemoncli

import (
	"encoding/json"
	"net/netip"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/csirecord"
)

func TestCSIViewBrokenCSIRefusal(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	r.putViews([]map[string]any{{"view": "reader", "port": port, "read_only": true}})
	if err := os.WriteFile(r.c.NFSCSI, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stop := startNFSServeArgs(t, r.config, "--refuse-all")
	defer func() {
		if err := stop(); err != nil {
			t.Error(err)
		}
	}()
	for _, addr := range []string{r.c.NFSListen, "127.0.0.2:" + itoa(port)} {
		if got := nfsAt(t, addr); got != nfs3StatusIO {
			t.Fatalf("refusal at %s returned %d", addr, got)
		}
	}
}

func TestCSIViewObserverDisabled(t *testing.T) {
	f := csiFile{View: "root", GuestVM: "test", Views: []csiView{{View: "reader", Port: 24000}}}
	if err := checkCSIViews(Config{NFSListen: "127.0.0.2:21000", NFSCSI: "csi"}, f); err == nil {
		t.Fatal("enabled guest_vm across several views")
	}
}

func TestCSIViewNoNull(t *testing.T) {
	raw := json.RawMessage(`[{"view":"reader","port":24000,"read_only":null}]`)
	if err := checkCSIViewsJSON(raw); err == nil {
		t.Fatal("null read_only must not become a writer")
	}
}

func TestCSIViewDigestTracksEffectiveViews(t *testing.T) {
	r := newCSIRig(t)
	r.c.NFSViews = []csiView{{View: "reader", ReadOnly: true, Port: 24000}}
	r.file.Views = append([]csiView(nil), r.c.NFSViews...)
	sum := func() string {
		t.Helper()
		s, err := checkedDigest(r.c, r.file)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := sum()
	r.file.Views[0].ReadOnly = false
	if sum() == first {
		t.Fatal("changing the effective kind left the digest unchanged")
	}
	r.file.Views[0] = r.c.NFSViews[0]
	r.c.NFSViews[0].Port++
	if sum() == first {
		t.Fatal("changing the configured port left the digest unchanged")
	}
}

func TestCSIViewNeedsCSI(t *testing.T) {
	c := Config{NFSViews: []csiView{{View: "reader", Port: 24000}}}
	if !hasNFSKey(c) || checkCSIKey(c) == nil {
		t.Fatal("extra views accepted without nfs_csi")
	}
}

func TestCSIViewPortPinned(t *testing.T) {
	was := csiFile{View: "root", Views: []csiView{{View: "reader", ReadOnly: true, Port: 24000}}}
	s := supervisor{rec: &csiDir{file: was}}
	stage := []csirecord.Stage{{View: "reader", ReadOnly: true}}
	if err := s.checkView(was, stage); err != nil {
		t.Fatal(err)
	}
	moved := csiFile{View: "root", Views: []csiView{{View: "reader", ReadOnly: true, Port: 24001}}}
	if err := s.checkView(moved, stage); err == nil {
		t.Fatal("SIGHUP moved a staged view to another port")
	}
}

func TestCSIViewReadyListsPorts(t *testing.T) {
	f := csiFile{View: "root", Views: []csiView{{View: "reader", ReadOnly: true, Port: 24000}}}
	n := &nfsSettings{listen: netip.MustParseAddrPort("127.0.0.2:21000"), client: netip.MustParseAddr("127.0.0.3")}
	s := supervisor{n: n, rec: &csiDir{file: f}}
	s.c.VolumeID = "9a7f68ee-c5ba-44a7-b94b-fc920913dccc"
	line := map[string]any{"listen": n.listen, "client": n.client, "volume_id": s.c.VolumeID, "csi_listen": "127.0.0.2:22000"}
	check := func() error {
		raw, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}
		return s.checkReady(raw)
	}
	if err := check(); err == nil {
		t.Fatal("accepted a daemon without the supervised views")
	}
	line["views"] = f.views()
	if err := check(); err != nil {
		t.Fatal(err)
	}
	line["views"] = []csiView{{View: "root"}, {View: "reader", Port: 24000}}
	if err := check(); err == nil {
		t.Fatal("accepted a writer instead of the supervised reader")
	}
}
