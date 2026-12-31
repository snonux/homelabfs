// Package workstats counts the CPU-bound work of the local core (bytes hashed,
// bytes of records encoded, journal records and bytes read back) so tests can
// check that the work per write does not grow with stored data (task i55,
// docs/Performance.md). The counters are process-wide atomic adds: cheap,
// always on, and never read by serving code. They change no behaviour.
//
// Counts are only meaningful in a test that is not run in parallel with
// other users of the core in the same process.
package workstats

import "sync/atomic"

var hashed, payloadHashed, encoded, recordsRead, recordBytesRead, visited, indexRecords, framesRead, framesDecoded atomic.Int64

// IndexRecords records n index records read or written (task g55): the index
// does its own I/O, outside the counted file systems, so its work is counted
// here.
func IndexRecords(n int) { indexRecords.Add(int64(n)) }

// Hashed records n bytes fed to SHA-256.
func Hashed(n int) { hashed.Add(int64(n)) }

// HashedPayload records n bytes of stored file payload fed to SHA-256; they
// count in Hashed as well.
func HashedPayload(n int) { hashed.Add(int64(n)); payloadHashed.Add(int64(n)) }

// Encoded records n bytes of an encoded record, catalog or image.
func Encoded(n int) { encoded.Add(int64(n)) }

// RecordRead records one journal record of n bytes read back from a segment,
// by segment.Recover's scan or by segment.Reader.
func RecordRead(n int) { recordsRead.Add(1); recordBytesRead.Add(int64(n)) }

// Visited records n catalog items (objects, entries) visited or copied by a
// whole-catalog pass: export, plan building, budget sums.
func Visited(n int) { visited.Add(int64(n)) }

// FrameRead records one frame of an origin journal read from the disk.
func FrameRead() { framesRead.Add(1) }

// FrameDecoded records one normal frame decoded, also one that is enclosed in another.
func FrameDecoded() { framesDecoded.Add(1) }

// Snapshot is a copy of the counters.
type Snapshot struct {
	HashedBytes, PayloadHashedBytes, EncodedBytes, RecordsRead, RecordBytesRead, Visited, IndexRecords, FramesRead, FramesDecoded int64
}

// Read returns the current counters.
func Read() Snapshot {
	return Snapshot{hashed.Load(), payloadHashed.Load(), encoded.Load(), recordsRead.Load(), recordBytesRead.Load(), visited.Load(), indexRecords.Load(), framesRead.Load(), framesDecoded.Load()}
}

// Sub returns s minus earlier, the work done between two reads.
func (s Snapshot) Sub(earlier Snapshot) Snapshot {
	return Snapshot{s.HashedBytes - earlier.HashedBytes, s.PayloadHashedBytes - earlier.PayloadHashedBytes, s.EncodedBytes - earlier.EncodedBytes, s.RecordsRead - earlier.RecordsRead, s.RecordBytesRead - earlier.RecordBytesRead, s.Visited - earlier.Visited, s.IndexRecords - earlier.IndexRecords, s.FramesRead - earlier.FramesRead, s.FramesDecoded - earlier.FramesDecoded}
}
