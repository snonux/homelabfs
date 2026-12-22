package csi_test

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// The driver's own rules accept the configuration and every example PV.
func TestDriverAcceptsTheExamples(t *testing.T) {
	all := render(t)
	config := only(t, all, "ConfigMap")[0]
	var views struct {
		Views []struct {
			Volume   csirecord.ID `json:"volume"`
			View     string       `json:"view"`
			ReadOnly bool         `json:"read_only"`
			Subtree  bool         `json:"subtree"`
		} `json:"views"`
	}
	strict(t, str(config.raw, "data", "views.json"), &views)
	var list []csihostapi.View
	for _, v := range views.Views {
		list = append(list, csihostapi.View{Volume: v.Volume, Name: v.View, ReadOnly: v.ReadOnly, Subtree: v.Subtree})
	}
	controller, err := csidriver.NewController(list)
	if err != nil {
		t.Fatal(err)
	}
	volumes := only(t, all, "PersistentVolume")
	if len(volumes) != len(list) {
		t.Errorf("%d volumes, %d views", len(volumes), len(list))
	}
	for _, v := range volumes {
		// Kubernetes sends RWO in this way to a driver with SINGLE_NODE_MULTI_WRITER.
		r, err := controller.ValidateVolumeCapabilities(t.Context(), &csi.ValidateVolumeCapabilitiesRequest{VolumeId: str(v.raw, "spec", "csi", "volumeHandle"),
			VolumeCapabilities: []*csi.VolumeCapability{{AccessMode: &csi.VolumeCapability_AccessMode{Mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_MULTI_WRITER},
				AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}}}}})
		if err != nil || r.GetConfirmed() == nil {
			t.Errorf("%s: %v %v", v, r, err)
		}
	}
	var nodes struct {
		Cluster csirecord.ID `json:"cluster"`
		Nodes   []struct {
			Node    string         `json:"node"`
			Worker  string         `json:"worker"`
			HostAPI netip.AddrPort `json:"host_api"`
		} `json:"nodes"`
	}
	strict(t, str(config.raw, "data", "nodes.json"), &nodes)
	if len(nodes.Nodes) != 1 || !nodes.Cluster.Valid() || nodes.Nodes[0].Node == "" {
		t.Fatalf("nodes %+v", nodes)
	}
	// The worker's name fits its certificate; the example's address must not work.
	n := nodes.Nodes[0]
	if id := csihostapi.Identity(nodes.Cluster, n.Worker); !strings.HasSuffix(id, "/node/"+n.Worker) {
		t.Errorf("identity %s", id)
	}
	if n.HostAPI.Addr().IsPrivate() {
		t.Error("the example's address could be a real host")
	}
	// The plugin's name is the driver's.
	info, err := csidriver.Identity{}.GetPluginInfo(t.Context(), &csi.GetPluginInfoRequest{})
	if err != nil || info.GetName() != driverName {
		t.Errorf("plugin %v %v", info, err)
	}
}
