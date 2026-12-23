// Package csidriver implements the CSI Identity, Controller and Node services of
// docs/spec/CSI.md (task va5) over the colocated host's publication API
// (internal/csihostapi) and the guest's mount library (internal/nodemount). It
// builds on Linux only.
//
// It is a library and opens no listener: a caller registers the services with its
// own gRPC server. Only the command homelabfs-csi links it (internal/csicommand).
// The storage daemon must never import it.
//
// The Controller validates static canary PVs and nothing else: no CreateVolume,
// no ControllerPublishVolume, no contact with a host or a guest.
//
// The Node service owns the order of the steps, because neither side sees the
// other:
//
//   - Nothing is asked of the host for a view before the guest is proven free of
//     older mounts of it, and no stage ends at the host before that either.
//   - Every request to the host carries this guest boot's own ID and the
//     authority that Status just reported. A stage of another boot is never
//     ended, whatever the host reports about it.
//   - Only a stage or publication with a live durable record here is mounted or
//     bound; any other is ended first. So an Unstage or Unpublish that arrives
//     late names a generation that is never mounted again.
//   - Before a Stage is sent, a durable intent says so. After an Unstage the view
//     is looked at again, at once and at the next contact, also after a restart:
//     a Stage request that was given up can still arrive late.
//   - While a stage or mount may be left, a failed stage or publish answers only
//     UNAVAILABLE or DEADLINE_EXCEEDED: kubelet forgets the volume otherwise.
//   - A half-finished unmount is finished before the same path is used again.
//   - One call at a time works on a volume; a second one gets ABORTED,
//     or UNAVAILABLE by the rule above.
//
// Errors are gRPC statuses whose message starts with a stable reason.
package csidriver
