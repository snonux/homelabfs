// Package closurestore keeps one node's published closure checkpoints of one
// closure with the artifacts they name (task fb5;
// docs/spec/Checkpoints-W3-producer.md).
//
// It stores bytes under digests and moves one pointer. The guarantee: the
// pointer CURRENT never names a manifest, and a manifest never an artifact,
// that is not durable. It proves no authority or coverage; that is
// checkpoint/closure's part. Nothing is ever deleted, and an
// existing name is written over only as heal.go says.
package closurestore
