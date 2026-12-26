// Package metrics derives HomelabFS monitoring samples (task SN13; normative
// text docs/spec/Observability.md, decided by SN12).
//
// Exposition turns one volume's immutable published snapshot (VolumeInput:
// recovery.Status, admin.Status, the node's NormalFrontier records,
// retention.Report with delivery.Lag, and the SN15 placement round and
// summaries) into the Prometheus text exposition format 0.0.4 that the admin
// `metrics` operation will return. Every series carries the volume label;
// unknown values are absent samples, never zeros, with a companion known
// gauge where the spec names one. Cardinality is bounded before encoding: at
// most 16 origin labels (the rest fold into "_overflow"), at most 2048 series
// and 1 MiB per reply, with every dropped series counted in
// homelabfs_metrics_dropped_series_total.
//
// Merge is the textfile bridge's pure merge: it parses each volume reply
// strictly, rejects foreign, label-less, node-labelled, bridge-owned,
// supervisor-owned or conflicting replies, adds the node label and writes each family once.
// WriteTextfile replaces the node's file atomically.
//
// Probe derives the local health probe's answer from an exposition.
//
// Nothing here reads a clock or takes a lock; the caller supplies snapshots
// and times. internal/daemoncli wires it behind the off-by-default metrics
// key (task p15). The encoder
// is hand-written: client_golang stays an indirect etcd dependency.
package metrics
