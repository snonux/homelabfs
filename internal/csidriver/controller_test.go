//go:build linux

package csidriver

import (
	"slices"
	"strings"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/csihostapi"
)

func testViews() []csihostapi.View {
	return []csihostapi.View{{Volume: volA, Name: viewA.Name}, {Volume: volB, Name: "reader", ReadOnly: true}, {Volume: volB, Name: "part", Subtree: true}, {Volume: volB, Name: "ro-part", ReadOnly: true, Subtree: true}}
}

func TestControllerValidates(t *testing.T) {
	c, err := NewController(testViews())
	if err != nil {
		t.Fatal(err)
	}
	flags := rwo()
	flags.GetMount().MountFlags = []string{"noresvport"}
	mode := capability
	for name, x := range map[string]struct {
		handle  string
		caps    []*csi.VolumeCapability
		change  func(*csi.ValidateVolumeCapabilitiesRequest)
		message string
	}{
		"RWO":           {caps: []*csi.VolumeCapability{rwo(), mode(csi.VolumeCapability_AccessMode_SINGLE_NODE_MULTI_WRITER)}},
		"RWX":           {caps: []*csi.VolumeCapability{rwo(), mode(csi.VolumeCapability_AccessMode_MULTI_NODE_MULTI_WRITER)}, message: "access-mode-refused"},
		"ROX":           {caps: []*csi.VolumeCapability{mode(csi.VolumeCapability_AccessMode_MULTI_NODE_READER_ONLY)}, message: "view-enforcement-missing"},
		"RWOP":          {caps: []*csi.VolumeCapability{mode(csi.VolumeCapability_AccessMode_SINGLE_NODE_SINGLE_WRITER)}, message: "access-mode-refused"},
		"RO view":       {handle: volB.String() + "/reader", caps: []*csi.VolumeCapability{rox()}},
		"RO view RW":    {handle: volB.String() + "/reader", caps: []*csi.VolumeCapability{rox(), rwo()}, message: "access-mode-refused"},
		"subtree view":  {handle: volB.String() + "/part", caps: []*csi.VolumeCapability{rwo()}, message: "view-enforcement-missing"},
		"RO subtree":    {handle: volB.String() + "/ro-part", caps: []*csi.VolumeCapability{rox()}, message: "view-enforcement-missing"},
		"mount options": {caps: []*csi.VolumeCapability{flags}, message: "mount-options-refused"},
		"attribute":     {caps: []*csi.VolumeCapability{rwo()}, change: func(q *csi.ValidateVolumeCapabilitiesRequest) { q.VolumeContext = map[string]string{"server": "x"} }, message: "volume-attribute-refused"},
		"parameters":    {caps: []*csi.VolumeCapability{rwo()}, change: func(q *csi.ValidateVolumeCapabilitiesRequest) { q.Parameters = map[string]string{"a": "b"} }, message: "parameters-refused"},
	} {
		q := &csi.ValidateVolumeCapabilitiesRequest{VolumeId: x.handle, VolumeCapabilities: x.caps}
		if x.handle == "" {
			q.VolumeId = viewA.handle()
		}
		if x.change != nil {
			x.change(q)
		}
		r, err := c.ValidateVolumeCapabilities(t.Context(), q)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got, _, _ := strings.Cut(r.Message, ":"); got != x.message || (r.Confirmed != nil) != (x.message == "") || r.Confirmed != nil && len(r.Confirmed.VolumeCapabilities) != len(x.caps) {
			t.Errorf("%s: %v", name, r)
		}
	}
	for _, x := range []struct {
		q      *csi.ValidateVolumeCapabilitiesRequest
		code   codes.Code
		reason string
	}{
		{&csi.ValidateVolumeCapabilitiesRequest{}, codes.InvalidArgument, "volume-id-missing"},
		{&csi.ValidateVolumeCapabilitiesRequest{VolumeId: viewA.handle()}, codes.InvalidArgument, "capability-missing"},
		{&csi.ValidateVolumeCapabilitiesRequest{VolumeId: viewA.handle(), VolumeCapabilities: []*csi.VolumeCapability{{}}}, codes.InvalidArgument, "capability-missing"},
		{&csi.ValidateVolumeCapabilitiesRequest{VolumeId: viewB.handle(), VolumeCapabilities: []*csi.VolumeCapability{rwo()}}, codes.NotFound, "volume-unknown"},
		{&csi.ValidateVolumeCapabilitiesRequest{VolumeId: strings.ToUpper(viewA.handle()), VolumeCapabilities: []*csi.VolumeCapability{rwo()}}, codes.NotFound, "volume-unknown"},
	} {
		_, err := c.ValidateVolumeCapabilities(t.Context(), x.q)
		wantStatus(t, err, x.code, x.reason)
	}
}

// There is no provisioning and no attach step, and neither is advertised.
func TestControllerOnlyValidates(t *testing.T) {
	c, err := NewController(testViews())
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.ControllerGetCapabilities(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var have []csi.ControllerServiceCapability_RPC_Type
	for _, x := range got.Capabilities {
		have = append(have, x.GetRpc().GetType())
	}
	if !slices.Equal(have, []csi.ControllerServiceCapability_RPC_Type{csi.ControllerServiceCapability_RPC_SINGLE_NODE_MULTI_WRITER}) {
		t.Fatalf("capabilities %v", have)
	}
	_, create := c.CreateVolume(t.Context(), &csi.CreateVolumeRequest{Name: "x"})
	_, remove := c.DeleteVolume(t.Context(), &csi.DeleteVolumeRequest{VolumeId: viewA.handle()})
	_, publish := c.ControllerPublishVolume(t.Context(), &csi.ControllerPublishVolumeRequest{VolumeId: viewA.handle()})
	_, unpublish := c.ControllerUnpublishVolume(t.Context(), &csi.ControllerUnpublishVolumeRequest{VolumeId: viewA.handle()})
	for _, err := range []error{create, remove, publish, unpublish} {
		wantCode(t, err, codes.Unimplemented)
	}
	for _, views := range [][]csihostapi.View{nil, {{Volume: volA, Name: "A"}}, {{Volume: volA, Name: "a"}, {Volume: volA, Name: "a"}}} {
		if _, err := NewController(views); err == nil {
			t.Errorf("%v: accepted", views)
		}
	}
}
