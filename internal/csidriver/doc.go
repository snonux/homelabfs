// Package csidriver implements the CSI Identity, Controller and Node services of
// docs/spec/CSI.md (task va5) over the colocated host's publication API
// (internal/csihostapi) and the guest's mount library (internal/nodemount). It
// builds on Linux only.
//
// It is a library. Nothing in this repository starts it, no command links it,
// and it opens no listener: a caller registers the services with its own gRPC
// server. The storage daemon must never import it.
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
//   - After an Unstage it looks at the view again, at once and at the next
//     contact: a Stage request that was given up can still arrive late.
//   - A half-finished unmount is finished before the same path is used again.
//   - One call at a time works on a volume; a second one gets ABORTED.
//
// Errors are gRPC statuses whose message starts with a stable reason.
package csidriver
