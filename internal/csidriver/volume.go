//go:build linux

package csidriver

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// view is one canary view. Its volumeHandle is "<volume UUID>/<view ID>".
type view struct {
	Volume csirecord.ID
	Name   string
}

func (v view) handle() string { return v.Volume.String() + "/" + v.Name }

func (v view) identity(stage, publication uint64) nodemount.Identity {
	return nodemount.Identity{Volume: v.Volume.String(), View: v.Name, Stage: stage, Publication: publication}
}

func (v view) of(id nodemount.Identity) bool {
	return id.Volume == v.Volume.String() && id.View == v.Name
}

// parseHandle accepts only the canonical spelling. Any other handle names no
// volume that could exist.
func parseHandle(handle string) (view, error) {
	if handle == "" {
		return view{}, fail(codes.InvalidArgument, "volume-id-missing", "")
	}
	var v view
	volume, name, _ := strings.Cut(handle, "/")
	err := v.Volume.UnmarshalText([]byte(volume))
	v.Name = name
	if err != nil || (csirecord.StageRef{Volume: v.Volume, View: name, Boot: v.Volume, Stage: 1}).Check() != nil {
		return view{}, fail(codes.NotFound, "volume-unknown", "%q is not <volume UUID>/<view ID>", handle)
	}
	return v, nil
}

// parseRequest returns the view, or the first thing wrong with a request. What
// its fields say comes before an unknown volume, as csi-sanity wants it.
func parseRequest(handle string, fields ...error) (view, error) {
	v, unknown := parseHandle(handle)
	if handle == "" {
		return v, unknown
	}
	for _, err := range fields {
		if err != nil {
			return view{}, err
		}
	}
	return v, unknown
}

// checkCapability is the table of docs/spec/CSI.md "Access modes" and the rule
// that a PV names no mount options.
func checkCapability(c *csi.VolumeCapability) (csirecord.Mode, error) {
	if c.GetAccessMode() == nil || c.GetAccessType() == nil {
		return "", fail(codes.InvalidArgument, "capability-missing", "access mode or access type")
	}
	mount := c.GetMount()
	switch {
	case mount == nil:
		return "", fail(codes.InvalidArgument, "block-access-refused", "")
	case len(mount.GetMountFlags()) != 0:
		return "", fail(codes.InvalidArgument, "mount-options-refused", "they are cluster configuration, not the PV's")
	case mount.GetFsType() != "" && mount.GetFsType() != "nfs":
		return "", fail(codes.InvalidArgument, "fs-type-refused", "%q", mount.GetFsType())
	case mount.GetVolumeMountGroup() != "":
		return "", fail(codes.InvalidArgument, "mount-group-refused", "")
	}
	switch m := c.GetAccessMode().GetMode(); m {
	case csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER:
		return csirecord.SingleNodeWriter, nil
	case csi.VolumeCapability_AccessMode_SINGLE_NODE_MULTI_WRITER:
		return csirecord.SingleNodeMultiWriter, nil
	case csi.VolumeCapability_AccessMode_MULTI_NODE_READER_ONLY:
		return csirecord.MultiNodeReaderOnly, nil
	case csi.VolumeCapability_AccessMode_MULTI_NODE_MULTI_WRITER:
		return "", fail(codes.FailedPrecondition, csihostapi.ReasonModeRefused, "%s (D1)", m)
	default:
		return "", fail(codes.InvalidArgument, csihostapi.ReasonModeRefused, "%s", m)
	}
}

// checkKind refuses an access mode that is not of the view's kind. A reader's PV for a
// view that can write would trust the guest's mount flag, which is no enforcement; a
// writer's PV for a read-only view would give a pod a volume that refuses its writes.
func checkKind(readOnly bool, m csirecord.Mode) error {
	switch {
	case m.ReadOnly() && !readOnly:
		return fail(codes.FailedPrecondition, string(csihostapi.ReasonEnforcement), "%s needs a read-only view", m)
	case readOnly && !m.ReadOnly():
		return fail(codes.FailedPrecondition, csihostapi.ReasonModeRefused, "%s for a read-only view", m)
	}
	return nil
}

const (
	kubernetesPrefix = "csi.storage.k8s.io/"
	podUIDKey        = kubernetesPrefix + "pod.uid"
	ephemeralKey     = kubernetesPrefix + "ephemeral"
)

// kubeletKeys are what kubelet adds because of podInfoOnMount.
var kubeletKeys = []string{podUIDKey, kubernetesPrefix + "pod.name", kubernetesPrefix + "pod.namespace", kubernetesPrefix + "serviceAccount.name", ephemeralKey}

// checkContext refuses PV attributes. None has a meaning yet, and a PV that asks
// for something must not be published without it.
func checkContext(attributes map[string]string) error {
	for k, v := range attributes {
		if !slices.Contains(kubeletKeys, k) || k == ephemeralKey && v != "false" {
			return fail(codes.InvalidArgument, "volume-attribute-refused", "%q", k)
		}
	}
	return nil
}

func checkPath(p, reason string) error {
	// The library's own rule: a path it refuses must not cost a claim first.
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" || len(p) > 4000 || strings.ContainsFunc(p, func(c rune) bool { return c < ' ' || c == 0x7f }) {
		return fail(codes.InvalidArgument, reason, "%q is not an absolute, clean path", p)
	}
	return nil
}

// fail makes the only form of error the services return.
func fail(code codes.Code, reason, format string, args ...any) error {
	if format == "" {
		return status.Error(code, reason)
	}
	return status.Errorf(code, reason+": "+format, args...)
}

// statusOf maps an error of the host API or the mount library.
func statusOf(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	code, reason := "", "internal"
	var h *csihostapi.Error
	var m *nodemount.Error
	switch {
	case errors.As(err, &m): // first: it can wrap an answer of the host
		code, reason = string(m.Code), m.Reason
	case errors.As(err, &h):
		code, reason = string(h.Code), h.Reason
	}
	switch reason {
	case "view-not-allowed":
		return fail(codes.NotFound, reason, "%v", err)
	case "target-conflict", "target-busy":
		return fail(codes.AlreadyExists, reason, "%v", err)
	}
	c, known := grpcCodes[code]
	if !known { // the zero value would be OK
		c = codes.Internal
	}
	return fail(c, reason, "%v", err)
}

// grpcCodes maps the codes that csihostapi and nodemount share.
var grpcCodes = map[string]codes.Code{
	string(csihostapi.CodeDenied):     codes.PermissionDenied,
	string(nodemount.CodeInvalid):     codes.InvalidArgument,
	string(nodemount.CodeRefused):     codes.FailedPrecondition,
	string(nodemount.CodeUnavailable): codes.Unavailable,
	string(nodemount.CodeDeadline):    codes.DeadlineExceeded,
	string(nodemount.CodeInternal):    codes.Internal,
}
