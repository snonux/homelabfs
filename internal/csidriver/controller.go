//go:build linux

package csidriver

import (
	"context"
	"fmt"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal"
	"git.buetow.org/homelabfs/internal/csihostapi"
)

// DriverName is the CSIDriver object's name.
const DriverName = "csi.homelabfs.buetow.org"

// Identity is the CSI Identity service of both plugins.
type Identity struct {
	csi.UnimplementedIdentityServer
}

// GetPluginInfo returns the driver's name and version.
func (Identity) GetPluginInfo(context.Context, *csi.GetPluginInfoRequest) (*csi.GetPluginInfoResponse, error) {
	return &csi.GetPluginInfoResponse{Name: DriverName, VendorVersion: internal.Version}, nil
}

// GetPluginCapabilities says that there is a Controller service.
func (Identity) GetPluginCapabilities(context.Context, *csi.GetPluginCapabilitiesRequest) (*csi.GetPluginCapabilitiesResponse, error) {
	return &csi.GetPluginCapabilitiesResponse{Capabilities: []*csi.PluginCapability{{Type: &csi.PluginCapability_Service_{
		Service: &csi.PluginCapability_Service{Type: csi.PluginCapability_Service_CONTROLLER_SERVICE}}}}}, nil
}

// Probe answers as soon as the process serves. The host is not asked: a
// restart of the driver would not repair it.
func (Identity) Probe(context.Context, *csi.ProbeRequest) (*csi.ProbeResponse, error) {
	return &csi.ProbeResponse{}, nil
}

// Controller is the CSI Controller service. It only validates.
type Controller struct {
	csi.UnimplementedControllerServer
	views map[view]csihostapi.View
}

// NewController takes the canary views, the same list as the hosts' allowlist.
func NewController(views []csihostapi.View) (*Controller, error) {
	c := &Controller{views: map[view]csihostapi.View{}}
	for _, x := range views {
		v := view{x.Volume, x.Name}
		if _, err := parseHandle(v.handle()); err != nil {
			return nil, err
		}
		if _, twice := c.views[v]; twice {
			return nil, fmt.Errorf("csidriver: view %s is listed twice", v.handle())
		}
		c.views[v] = x
	}
	if len(c.views) == 0 {
		return nil, fmt.Errorf("csidriver: no views")
	}
	return c, nil
}

// ControllerGetCapabilities advertises neither CREATE_DELETE_VOLUME nor
// PUBLISH_UNPUBLISH_VOLUME: there is no provisioning, and the destination
// worker's node service decides on every publication.
func (*Controller) ControllerGetCapabilities(context.Context, *csi.ControllerGetCapabilitiesRequest) (*csi.ControllerGetCapabilitiesResponse, error) {
	return &csi.ControllerGetCapabilitiesResponse{Capabilities: []*csi.ControllerServiceCapability{{Type: &csi.ControllerServiceCapability_Rpc{
		Rpc: &csi.ControllerServiceCapability_RPC{Type: csi.ControllerServiceCapability_RPC_SINGLE_NODE_MULTI_WRITER}}}}}, nil
}

// ValidateVolumeCapabilities confirms a static PV, or says in Message why the
// node service would refuse it.
func (c *Controller) ValidateVolumeCapabilities(_ context.Context, q *csi.ValidateVolumeCapabilitiesRequest) (*csi.ValidateVolumeCapabilitiesResponse, error) {
	v, err := parseHandle(q.GetVolumeId())
	if err != nil {
		return nil, err
	}
	if len(q.GetVolumeCapabilities()) == 0 {
		return nil, fail(codes.InvalidArgument, "capability-missing", "")
	}
	x, ok := c.views[v]
	if !ok {
		return nil, fail(codes.NotFound, "volume-unknown", "%s", v.handle())
	}
	for _, capability := range q.GetVolumeCapabilities() {
		if capability.GetAccessMode() == nil || capability.GetAccessType() == nil {
			return nil, fail(codes.InvalidArgument, "capability-missing", "access mode or access type")
		}
	}
	if err := c.refusal(x, q); err != nil {
		return &csi.ValidateVolumeCapabilitiesResponse{Message: status.Convert(err).Message()}, nil
	}
	return &csi.ValidateVolumeCapabilitiesResponse{Confirmed: &csi.ValidateVolumeCapabilitiesResponse_Confirmed{
		VolumeContext: q.GetVolumeContext(), VolumeCapabilities: q.GetVolumeCapabilities()}}, nil
}

func (c *Controller) refusal(x csihostapi.View, q *csi.ValidateVolumeCapabilitiesRequest) error {
	if x.Subtree {
		return fail(codes.FailedPrecondition, string(csihostapi.ReasonEnforcement), "subtree views are not served yet (D8)")
	}
	if len(q.GetParameters())+len(q.GetMutableParameters()) != 0 {
		return fail(codes.InvalidArgument, "parameters-refused", "there is no provisioning")
	}
	for _, capability := range q.GetVolumeCapabilities() {
		mode, err := checkCapability(capability)
		if err == nil {
			err = checkKind(x.ReadOnly, mode)
		}
		if err != nil {
			return err
		}
	}
	return checkContext(q.GetVolumeContext())
}
