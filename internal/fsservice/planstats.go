package fsservice

import "sync/atomic"

// planVisits counts the catalog items (objects and names) that the planning
// path reads, copies or sums for one command (task 7z4, storage design step
// S2). It is test instrumentation: an atomic add, never read by serving code.
// Counts are only meaningful in a test that does not run other services in
// parallel in the same process.
var planVisits atomic.Int64
