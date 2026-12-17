package storage

import "sync/atomic"

// readDirVisits counts the catalog names ReadDir passes over (task 7z4). Test
// instrumentation only: an atomic add, never read by serving code.
var readDirVisits atomic.Int64
