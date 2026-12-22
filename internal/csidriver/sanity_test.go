//go:build linux

package csidriver

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc"
)

// provisioned stands in front of the Controller for csi-sanity, which gets every
// volume from CreateVolume. It hands out one static view, whose volume context
// carries what kubelet adds (podInfoOnMount), and advertises nothing more than
// the Controller does.
type provisioned struct{ *Controller }

func (provisioned) CreateVolume(context.Context, *csi.CreateVolumeRequest) (*csi.CreateVolumeResponse, error) {
	return &csi.CreateVolumeResponse{Volume: &csi.Volume{VolumeId: viewA.handle(), VolumeContext: map[string]string{podUIDKey: "pod-1"}}}, nil
}

func (provisioned) DeleteVolume(context.Context, *csi.DeleteVolumeRequest) (*csi.DeleteVolumeResponse, error) {
	return &csi.DeleteVolumeResponse{}, nil
}

// sanitySkip names the one test of an advertised capability that does not
// apply: it wants SINGLE_NODE_SINGLE_WRITER, which CSI.md refuses.
const sanitySkip = "should fail when volume with single node single writer access mode is already mounted at a different target path"

// TestCSISanity runs the pinned csi-sanity of tools/csi-sanity against the three
// services over the fake host and mount library:
//
//	HFS_CSI_SANITY=1 go test -run '^TestCSISanity$' -v ./internal/csidriver
//
// It downloads modules, so it is off unless asked for. Its log lists the tests
// that passed and every skip with its reason.
func TestCSISanity(t *testing.T) {
	if os.Getenv("HFS_CSI_SANITY") != "1" {
		t.Skip("set HFS_CSI_SANITY=1 (builds csi-sanity)")
	}
	bin := filepath.Join(t.TempDir(), "csi-sanity")
	build := exec.Command("go", "build", "-o", bin, "github.com/kubernetes-csi/csi-test/v5/cmd/csi-sanity")
	build.Dir = "../../tools/csi-sanity"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	r := newRig(t)
	c, err := NewController(testViews())
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	csi.RegisterIdentityServer(server, Identity{})
	csi.RegisterControllerServer(server, provisioned{c})
	csi.RegisterNodeServer(server, r.node)
	short, err := os.MkdirTemp("", "csi") // a socket path has at most 107 bytes
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(short) }()
	socket := filepath.Join(short, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(l) }()
	defer server.Stop()

	report := filepath.Join(r.dir, "report.json")
	run := exec.Command(bin, "--csi.endpoint=unix:"+socket, "--csi.mountdir="+r.target("mount"), "--csi.stagingdir="+r.target("staging"),
		"--ginkgo.skip="+sanitySkip, "--ginkgo.json-report="+report, "--ginkgo.no-color")
	out, failed := run.CombinedOutput()
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var suites []struct {
		SpecReports []struct {
			ContainerHierarchyTexts []string
			LeafNodeText, State     string
			Failure                 struct{ Message string }
		}
	}
	if err := json.Unmarshal(raw, &suites); err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, suite := range suites {
		for _, s := range suite.SpecReports {
			count[s.State]++
			why := s.Failure.Message
			if s.LeafNodeText == sanitySkip {
				why = "skipped by this test: the access mode is refused (CSI.md)"
			}
			t.Logf("%s: %s %s: %s", s.State, strings.Join(s.ContainerHierarchyTexts, " "), s.LeafNodeText, why)
		}
	}
	t.Logf("%v", count)
	if failed != nil || count["passed"] < 25 || count["failed"] != 0 {
		t.Fatalf("%v\n%s", failed, out)
	}
	r.clean(viewA)
}
