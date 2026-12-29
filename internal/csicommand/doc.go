// Package csicommand is the command homelabfs-csi of docs/spec/CSI-deployment.md
// (task sb5): the CSI services of internal/csidriver as processes. It builds on
// Linux only. Nothing starts it by itself: the manifests in
// deploy/csi were applied in throwaway VMs only.
//
// Modes: "controller" validates PVs, "node-launch" runs in the DaemonSet's pod and
// starts "node", the node service, as a systemd unit of the guest.
//
// Every mode checks its whole configuration before it does anything. Arguments
// name files; no credential is an argument, and none is logged.
package csicommand
