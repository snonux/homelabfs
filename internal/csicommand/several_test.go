//go:build linux

package csicommand

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

const (
	volume2 = "b5f0f2ac-1d0e-5c0b-8f57-0f1d3f3c5a11"
	oneLine = `"host_api": "10.9.0.1:7443"`
	several = `"host_apis": [{"volume": "` + volume + `", "host_api": "10.9.0.1:7443"}, {"volume": "` + volume2 + `", "host_api": "10.9.0.1:7444"}]`
)

// severalNodes has several APIs for the first node and one for the second.
var severalNodes = strings.Replace(goodNodes, oneLine, several, 1)

// The form in the specification is the one that both commands take, from the file
// over the launcher's command line to the driver.
func TestSeveralHostAPIs(t *testing.T) {
	raw, err := os.ReadFile("../../docs/spec/CSI-deployment.md")
	must(t, err)
	_, rest, _ := strings.Cut(string(raw), "### Several volumes on one worker\n")
	section, _, _ := strings.Cut(rest, "\n## ")
	_, rest, ok := strings.Cut(section, "```json\n")
	entry, _, closed := strings.Cut(rest, "```")
	_, rest, named := strings.Cut(section, "`--host-apis=")
	list, _, _ := strings.Cut(rest, "`")
	if !ok || !closed || !named {
		t.Fatal("the specification has no form for several APIs")
	}
	fill := strings.NewReplacer("NODE", "worker-a.example.invalid", "WORKER", "worker-a", "UUID-1", volume, "UUID-2", volume2, "ADDRESS", "10.9.0.1", "PORT-1", "7443", "PORT-2", "7444")
	nodes, err := loadNodes(file(t, `{"cluster": "`+cluster+`", "nodes": [`+fill.Replace(entry)+`]}`))
	must(t, err)
	node, err := nodes.find("worker-a.example.invalid")
	must(t, err)
	argv := nodeArgv("NAME", nodes.Cluster, node, "", "")
	if !slices.Contains(argv, "--host-apis="+fill.Replace(list)) || strings.Contains(strings.Join(argv, " "), "--host-api=") {
		t.Fatalf("arguments %q", argv)
	}
	c, err := parseNode(argv[2:])
	must(t, err)
	want := []hostAPI{{parseID(t, volume), netip.MustParseAddrPort("10.9.0.1:7443")}, {parseID(t, volume2), netip.MustParseAddrPort("10.9.0.1:7444")}}
	if !slices.Equal(c.apis, want) || c.host.IsValid() || c.address() != want[0].addr.Addr() {
		t.Fatalf("%+v", c)
	}
	// Another node of the same file can have one API, as before.
	nodes, err = loadNodes(file(t, severalNodes))
	must(t, err)
	node, err = nodes.find("worker-b.example.invalid")
	must(t, err)
	if argv := nodeArgv("NAME", nodes.Cluster, node, "", ""); !slices.Contains(argv, "--host-api=10.9.0.2:7443") || len(node.HostAPIs) != 0 {
		t.Fatalf("arguments %q", argv)
	}
}

// Nothing is guessed: whatever is ambiguous stops both commands.
func TestSeveralHostAPIsRefused(t *testing.T) {
	for name, x := range map[string]struct{ old, new, want string }{
		"both":                  {`"worker": "worker-a", `, `"worker": "worker-a", ` + oneLine + `, `, "exactly one of"},
		"neither":               {`, ` + several, ``, "exactly one of"},
		"empty list":            {several, `"host_apis": []`, "exactly"},
		"empty address":         {several, `"host_api": ""`, "exactly"},
		"volume twice":          {volume2, volume, "twice"},
		"API twice":             {":7444", ":7443", "twice"},
		"another address":       {"10.9.0.1:7444", "10.9.0.3:7444", "one address"},
		"address of another":    {`"host_api": "10.9.0.2:7443"`, `"host_api": "10.9.0.1:7445"`, "twice"},
		"public address":        {"10.9.0.1:7444", "192.0.2.10:7444", "private address"},
		"no volume":             {volume2, "00000000-0000-0000-0000-000000000000", "volume"},
		"volume in upper case":  {volume2, strings.ToUpper(volume2), "UUID"},
		"field of another kind": {`{"volume": "` + volume2 + `", `, `{"volume": "` + volume2 + `", "view": "x", `, "unknown field"},
	} {
		text := strings.Replace(severalNodes, x.old, x.new, 1)
		if text == severalNodes {
			t.Fatal(name, ": nothing replaced")
		}
		if _, err := loadNodes(file(t, text)); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	const a, b = volume + "=10.9.0.1:7443", volume2 + "=10.9.0.1:7444"
	good := []string{"--endpoint=unix:///run/p/csi.sock", "--cluster=" + cluster, "--worker=worker-a", "--credentials=/etc/c", "--state=/var/s"}
	if _, err := parseNode(append(slices.Clone(good), "--host-apis="+a+","+b)); err != nil {
		t.Fatal(err)
	}
	if _, err := parseNode(append(slices.Clone(good), "--host-apis="+b)); err != nil {
		t.Fatal("a list of one: ", err)
	}
	for name, x := range map[string]struct{ list, want string }{
		"volume twice":     {a + "," + volume + "=10.9.0.1:7444", "twice"},
		"the same twice":   {a + "," + a, "twice"},
		"API twice":        {a + "," + volume2 + "=10.9.0.1:7443", "twice"},
		"another address":  {a + "," + volume2 + "=10.9.0.2:7444", "one address"},
		"no address":       {a + "," + volume2, "VOLUME=ADDRESS:PORT"},
		"empty item":       {a + ",", "VOLUME=ADDRESS:PORT"},
		"no volume":        {"10.9.0.1:7443", "VOLUME=ADDRESS:PORT"},
		"wrong volume":     {"x=10.9.0.1:7443", "UUID"},
		"space":            {a + ", " + b, "UUID"},
		"public address":   {volume + "=192.0.2.10:7443", "private address"},
		"address spelling": {volume + "=10.9.0.1:07443", "private address"},
	} {
		if _, err := parseNode(append(slices.Clone(good), "--host-apis="+x.list)); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	list := make([]string, maxAPIs+1)
	for i := range list {
		list[i] = fmt.Sprintf("%s=10.9.0.1:%d", fakehost.ID(byte(i)), 7443+i)
	}
	_, err := parseNode(append(slices.Clone(good), "--host-apis="+strings.Join(list[:maxAPIs], ",")))
	must(t, err)
	_, err = parseNode(append(slices.Clone(good), "--host-apis="+strings.Join(list, ",")))
	wantError(t, err, "more than 16")
	_, err = parseNode(append(slices.Clone(good), "--host-apis="+a, "--host-api=10.9.0.1:7443"))
	wantError(t, err, "exactly one of")
	_, err = parseNode(good)
	wantError(t, err, "exactly one of")
}

// Every API has its own credentials. One that is missing or wrong stops the start and
// is named, and no other files take its place.
func TestSeveralCredentials(t *testing.T) {
	first, second := newAuthority(t), newAuthority(t)
	parent := credentials(t, first, nodeCertificate(t, "worker-a")) // three good files that must not be used
	c := nodeConfig{cluster: parseID(t, cluster), worker: "worker-a", credentials: parent,
		apis: []hostAPI{{parseID(t, volume), netip.MustParseAddrPort("10.9.0.1:7443")}, {parseID(t, volume2), netip.MustParseAddrPort("10.9.0.1:7444")}}}
	must(t, os.Rename(credentials(t, first, nodeCertificate(t, "worker-a")), filepath.Join(parent, volume)))
	at := map[string]string{} // by the ends of the client's certificate and CA, which differ
	client := func(x csihostapi.ClientConfig) (*csihostapi.Client, error) {
		at[x.Host.String()] = x.Certificate.Leaf.NotAfter.String()
		return csihostapi.NewClient(x)
	}
	_, _, err := openHosts(c, client)
	wantError(t, err, volume2)
	wantError(t, err, "no such file")

	other := filepath.Join(parent, volume2)
	must(t, os.Rename(credentials(t, second, nodeCertificate(t, "worker-b")), other))
	_, _, err = openHosts(c, client)
	wantError(t, err, volume2)
	wantError(t, err, "is not worker worker-a's")

	must(t, os.RemoveAll(other))
	soon := nodeCertificate(t, "worker-a")
	soon.NotAfter = time.Now().UTC().Add(time.Minute).Truncate(time.Second) // UTC, as a parsed certificate has it
	must(t, os.Rename(credentials(t, second, soon), other))
	clear(at)
	host, ends, err := openHosts(c, client)
	must(t, err)
	if second := at["10.9.0.1:7444"]; len(at) != 2 || second != soon.NotAfter.String() || at["10.9.0.1:7443"] == second {
		t.Fatal("not each client at its own API:", at)
	}
	if _, ok := host.(*csidriver.Hosts); !ok || len(ends) != 2 || !ends[volume2].Equal(soon.NotAfter) || !ends[volume].After(soon.NotAfter) || !firstOf(ends).Equal(soon.NotAfter) {
		t.Fatalf("%T %v", host, ends)
	}
	// One API uses the files in the directory itself, and its client directly.
	c.apis, c.host = nil, netip.MustParseAddrPort("10.9.0.1:7443")
	host, ends, err = openHosts(c, client)
	must(t, err)
	if _, ok := host.(*csidriver.Hosts); ok || len(ends) != 1 || ends[""].IsZero() {
		t.Fatalf("%T %v", host, ends)
	}
}

// The service mounts from the one address, serves both volumes and no third, and
// logs the end of each API's credentials.
func TestSeveralService(t *testing.T) {
	r := newNodeRig(t)
	one, two := fakehost.ID(10), fakehost.ID(11)
	addr := r.config.host
	r.config.apis, r.config.host = []hostAPI{{one, addr}, {two, netip.AddrPortFrom(addr.Addr(), 7444)}}, netip.AddrPort{}
	claims := fakehost.Claims(t, one, two)
	a, b := fakehost.New(t, claims, "worker-a", 3, addr.Addr()), fakehost.New(t, claims, "worker-a", 4, addr.Addr())
	hosts, err := csidriver.NewHosts(map[csirecord.ID]csidriver.Host{one: a, two: b})
	must(t, err)
	ends := map[string]time.Time{one.String(): time.Now().Add(1000 * time.Hour), two.String(): time.Now().Add(time.Hour)}
	var server, filtered netip.Addr
	r.config.metrics = t.TempDir()
	filter := func(host netip.Addr) func(context.Context) error { filtered = host; return noFilter(host) }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serveNode(ctx, r.config, nodeParts{host: hosts, boot: fakehost.ID(20), filter: filter, every: time.Hour, ends: ends,
			open: func(c nodemount.Config) (mounts, error) { server = c.Server; return r.guest, nil }}, slog.New(slog.NewTextHandler(&r.log, nil)))
	}()
	node := csi.NewNodeClient(dial(t, r.config.socket))
	stage := func(v csirecord.ID) error {
		_, err := node.NodeStageVolume(t.Context(), &csi.NodeStageVolumeRequest{VolumeId: v.String() + "/music-writer", VolumeCapability: writer,
			StagingTargetPath: filepath.Join(r.config.kubelet, "plugins/kubernetes.io/csi", v.String())})
		return err
	}
	must(t, stage(one))
	must(t, stage(two))
	if err := stage(fakehost.ID(12)); status.Code(err) != codes.NotFound {
		t.Fatal(err)
	}
	if a.Current(one) == nil || b.Current(two) == nil || a.Current(two) != nil || len(r.guest.Mounted) != 2 {
		t.Fatal("not both at their own API")
	}
	cancel()
	must(t, <-done)
	if server != addr.Addr() || filtered != addr.Addr() {
		t.Fatal("mounts from", server, "and the filter for", filtered)
	}
	if list := addr.String() + "," + r.config.apis[1].addr.String(); !strings.Contains(r.log.String(), "host="+list) {
		t.Errorf("the start does not name the APIs %s", list)
	}
	files, err := filepath.Glob(filepath.Join(r.config.metrics, "*.prom"))
	must(t, err)
	if len(files) != 1 {
		t.Fatal("metrics:", files)
	}
	raw, err := os.ReadFile(files[0])
	must(t, err)
	_, value, _ := strings.Cut(string(raw), "\nhomelabfs_csi_credentials_expiry_timestamp_seconds ")
	value, _, _ = strings.Cut(value, "\n")
	if got, err := strconv.ParseFloat(value, 64); err != nil || int64(got) != ends[two.String()].Unix() {
		t.Errorf("the metric has %q, not the first end", value)
	}
	warned := false
	for line := range strings.Lines(r.log.String()) {
		warned = warned || strings.Contains(line, "level=WARN") && strings.Contains(line, "expire soon") && strings.Contains(line, "volume="+two.String())
		if strings.Contains(line, "expire soon") && strings.Contains(line, one.String()) {
			t.Error("the wrong volume:", line)
		}
	}
	if !warned {
		t.Errorf("no warning names the volume:\n%s", r.log.String())
	}
}

// The launcher and the driver refuse the start itself, not only the parsing.
func TestSeveralRunChecks(t *testing.T) {
	twice := strings.Replace(severalNodes, volume2, volume, 1)
	wantError(t, Run(t.Context(), []string{"node-launch", "--node=worker-b.example.invalid", "--nodes=" + file(t, twice), "--install-dir=" + t.TempDir()}, io.Discard), "twice")
	if os.Geteuid() != 0 {
		return
	}
	args := nodeArgs(t, "worker-a")
	i := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "--host-api=") })
	args[i] = "--host-apis=" + volume + "=10.9.0.1:7443"
	wantError(t, Run(t.Context(), args, io.Discard), volume)
	if left, err := os.ReadDir(strings.TrimPrefix(args[len(args)-1], "--state=")); err != nil || len(left) != 0 {
		t.Fatal("a refused start made something:", left, err)
	}
}
