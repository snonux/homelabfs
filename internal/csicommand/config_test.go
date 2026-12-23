//go:build linux

package csicommand

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	cluster = "00000000-0000-4000-8000-000000000001"
	volume  = "6c2bd0f2-37c6-5f56-a32a-b6cbb15d9e7b"

	goodNodes = `{"cluster": "` + cluster + `", "nodes": [
  {"node": "worker-a.example.invalid", "worker": "worker-a", "host_api": "10.9.0.1:7443"},
  {"node": "worker-b.example.invalid", "worker": "worker-b", "host_api": "10.9.0.2:7443"}
]}`
	goodViews = `{"views": [
  {"volume": "` + volume + `", "view": "music-writer", "read_only": false, "subtree": false},
  {"volume": "` + volume + `", "view": "music-reader", "read_only": true, "subtree": false}
]}`
)

func file(t *testing.T, text string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return name
}

// wantError requires an error that contains text.
func wantError(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("got %v, want %q", err, text)
	}
}

func TestNodes(t *testing.T) {
	n, err := loadNodes(file(t, goodNodes))
	if err != nil {
		t.Fatal(err)
	}
	got, err := n.find("worker-b.example.invalid")
	if err != nil || n.Cluster.String() != cluster || got.Worker != "worker-b" || got.HostAPI != "10.9.0.2:7443" {
		t.Fatalf("%+v %v", got, err)
	}
	_, err = n.find("worker-c.example.invalid")
	wantError(t, err, "is not in the file")
}

func TestNodesRefused(t *testing.T) {
	for name, x := range map[string]struct{ old, new, want string }{
		"unknown field":      {`"worker": "worker-a"`, `"worker": "worker-a", "port": 1`, "unknown field"},
		"repeated field":     {`"worker": "worker-a"`, `"worker": "worker-x", "worker": "worker-a"`, "exactly"},
		"other case":         {`"worker": "worker-a"`, `"Worker": "worker-a"`, "exactly"},
		"missing field":      {`"worker": "worker-a", `, ``, "exactly"},
		"trailing data":      {"]}", "]}{}", "invalid character"},
		"cluster":            {cluster, "00000000-0000-0000-0000-000000000000", "cluster"},
		"node twice":         {"worker-b.example", "worker-a.example", "twice"},
		"worker twice":       {`"worker": "worker-b"`, `"worker": "worker-a"`, "twice"},
		"host twice":         {"10.9.0.2:7443", "10.9.0.1:7443", "twice"},
		"host twice by port": {"10.9.0.2:7443", "10.9.0.1:7444", "twice"},
		"worker name":        {`"worker": "worker-a"`, `"worker": "$HOME"`, "worker"},
		"node name":          {"worker-a.example.invalid", "worker a", "node name"},
		"public address":     {"10.9.0.1:7443", "192.0.2.10:7443", "private address"},
		"loopback":           {"10.9.0.1:7443", "127.0.0.1:7443", "private address"},
		"reserved port":      {"10.9.0.1:7443", "10.9.0.1:443", "private address"},
		"NFS port":           {"10.9.0.1:7443", "10.9.0.1:2049", "private address"},
		"name for address":   {"10.9.0.1:7443", "host:7443", "private address"},
		"address spelling":   {"10.9.0.1:7443", "10.9.0.1:07443", "private address"},
	} {
		t.Run(name, func(t *testing.T) {
			text := strings.Replace(goodNodes, x.old, x.new, 1)
			if text == goodNodes {
				t.Fatal("nothing replaced")
			}
			_, err := loadNodes(file(t, text))
			wantError(t, err, x.want)
		})
	}
	_, err := loadNodes(file(t, `{"cluster":"`+cluster+`","nodes":[]}`))
	wantError(t, err, "no nodes")
	_, err = loadNodes(file(t, goodNodes+strings.Repeat(" ", maxConfig)))
	wantError(t, err, "bytes")
	_, err = loadNodes(t.TempDir())
	wantError(t, err, "regular file")
	_, err = loadNodes(filepath.Join(t.TempDir(), "none"))
	wantError(t, err, "no such file")
}

func TestViews(t *testing.T) {
	v, err := loadViews(file(t, goodViews))
	if err != nil || len(v) != 2 || v[0].Volume.String() != volume || v[0].Name != "music-writer" || v[0].ReadOnly || !v[1].ReadOnly || v[1].Subtree {
		t.Fatalf("%+v %v", v, err)
	}
	for name, x := range map[string]struct{ old, new, want string }{
		"unknown field": {`"subtree": false`, `"subtree": false, "path": "/"`, "unknown field"},
		"missing field": {`, "subtree": false`, ``, "exactly"},
		"null":          {`"read_only": false`, `"read_only": null`, "exactly"},
	} {
		_, err := loadViews(file(t, strings.Replace(goodViews, x.old, x.new, 1)))
		if err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// contract is the part of the block in docs/spec/CSI-deployment.md that this
// command must follow. deploy/csi checks the manifests against the same block.
type contract struct {
	Controller []string          `json:"controller"`
	NodeLaunch []string          `json:"node-launch"`
	Node       []string          `json:"node"`
	Unit       map[string]string `json:"unit"`
	HostPaths  map[string]string `json:"host_paths"`
}

func readContract(t *testing.T) (c contract) {
	t.Helper()
	raw, err := os.ReadFile("../../docs/spec/CSI-deployment.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(raw), "```json contract\n")
	block, _, closed := strings.Cut(rest, "\n```")
	if !ok || !closed {
		t.Fatal("no contract block")
	}
	if err := json.Unmarshal([]byte(block), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// The command accepts exactly the arguments that the specification promises.
func TestContractArguments(t *testing.T) {
	c := readContract(t)
	if _, err := parseController(c.Controller[1:]); err != nil || c.Controller[0] != "controller" {
		t.Errorf("controller: %v", err)
	}
	launch := strings.Split(strings.ReplaceAll(strings.Join(c.NodeLaunch, "\n"), "$(NODE_NAME)", "worker-a"), "\n")
	if _, err := parseLaunch(launch[1:]); err != nil || launch[0] != "node-launch" {
		t.Errorf("node-launch: %v", err)
	}
	node := strings.Split(strings.NewReplacer("=CLUSTER", "="+cluster, "=WORKER", "=worker-a", "=HOST_API", "=10.9.0.1:7443").Replace(strings.Join(c.Node, "\n")), "\n")
	n, err := parseNode(node[1:])
	if err != nil || node[0] != "node" {
		t.Fatalf("node: %v", err)
	}
	if n.socket != "/var/lib/kubelet/plugins/csi.homelabfs.buetow.org/csi.sock" || n.host.String() != "10.9.0.1:7443" || n.worker != "worker-a" {
		t.Errorf("node: %+v", n)
	}
}

func TestArgumentsRefused(t *testing.T) {
	good := []string{"--endpoint=unix:///run/p/csi.sock", "--cluster=" + cluster, "--worker=worker-a", "--host-api=10.9.0.1:7443", "--credentials=/etc/c", "--state=/var/s"}
	if _, err := parseNode(good); err != nil {
		t.Fatal(err)
	}
	for name, x := range map[string]struct {
		i    int
		arg  string
		want string
	}{
		"tcp endpoint":      {0, "--endpoint=tcp://0.0.0.0:1", "unix://"},
		"relative endpoint": {0, "--endpoint=unix://csi.sock", "clean, absolute"},
		"long endpoint":     {0, "--endpoint=unix:///" + strings.Repeat("a", 108), "too long"},
		"cluster":           {1, "--cluster=x", "--cluster"},
		"worker":            {2, "--worker=Worker", "--worker"},
		"public host":       {3, "--host-api=192.0.2.10:7443", "private address"},
		"unclean path":      {4, "--credentials=/etc/../c", "clean, absolute"},
		"root":              {5, "--state=/", "clean, absolute"},
		"state in keys":     {5, "--state=/etc/c/s", "overlap"},
		"socket in state":   {5, "--state=/run/p", "overlap"},
		"empty":             {5, "--state=", "--state"},
		"missing":           {5, "--cluster=" + cluster, "twice"},
		"unknown":           {5, "--key=SECRET", "unknown"},
		"one dash":          {5, "-state=/var/s", "unknown"},
		"no value":          {5, "--state", "unknown"},
		"positional":        {5, "SECRET", "unknown"},
	} {
		args := append([]string(nil), good...)
		args[x.i] = x.arg
		_, err := parseNode(args)
		if err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		} else if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: the error repeats what may be a secret: %v", name, err)
		}
	}
	if _, err := parseNode(good[1:]); err == nil || !strings.Contains(err.Error(), "--endpoint is missing") {
		t.Errorf("missing: %v", err)
	}
}
