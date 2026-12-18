// Package storagecrash is the storage crash harness of storage step S4
// (docs/design/Storage-core-S4-plan.md 4.4, task a65). It is test-only:
// the package holds no production code, only its tests.
//
// A child test process (a re-exec of the test binary) runs the real local
// service (fsservice, os backend, real bbolt) over a disposable volume and
// a seeded workload. Named crash points (failpoint.StorageNames) are
// reached through storage.Config.Failpoints and apply.Config.Hook; the
// child blocks the chosen hit of one point and kills itself with SIGKILL
// there. Before and after every mutating command it reports to the parent
// on a pipe (fd 3), so the parent knows what was acknowledged and which
// command, if any, was in flight.
//
// The parent then reopens the volume through the real open path (a fresh
// workspace, replay from the journal), with the crashed workspace's
// index.db planted into the new data root at the index reset point, and
// compares every name and byte with a model built from the acknowledged
// commands: nothing acknowledged is lost, nothing never sent is visible,
// the in-flight command is all or nothing (and present when its frame was
// durable before the point), and the crashed workspaces are preserved.
//
// TestCrashCoverage prints the hook x outcome table and fails if a
// registered point has no case. TestStaleIndexMutantDies keeps the planted
// index (the mutant at failpoint.StorageIndexKeep) and must fail at least
// one point. HFS_CRASH_SEEDS=N runs N seeded random cases (the soak).
package storagecrash
