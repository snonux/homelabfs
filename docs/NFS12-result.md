# NFS12 result: bounded open-handle cache (task h55)

Status: 2026-12-18, cloud container (`uname -n`: `vm`). Code and Go tests
only; no lab, no kernel client, no NFS mount. The NFS front end stays off by
default; with the NFS keys absent nothing changes
(`TestNFSKeysAbsentChangeNothing`, `TestW1KeysAbsentChangeNothing`).

## 1. What was built

`internal/nfsfront/opencache.go`. READ and WRITE no longer open and release
a service handle for every call: the handle is cached in the reference table
of task 265 (`refs.go`) and follows its drop rules.

- **Key:** object, caller identity (uid, gid, sorted groups) and access mode.
  Another user, or the same uid with other groups, opens its own handle, so
  the service checks the permission for it.
- **Re-check on reuse:** a reused handle is first checked against fresh
  attributes. No names left: the call answers STALE and the handle is
  released. Mode, owner or group changed since the open: the handle is
  released and the call opens anew, so the service checks again. These are
  the only inputs of `fsservice.UnixPermissions`' open check.
- **Lifetime:** a cached handle counts as a front-end reference (`Holds`), so
  the service does not retire its object while it is cached and offers it
  for reclaim when the last one goes. It is dropped with its reference entry
  by 265's rules (at once on unlink with no call in flight, by the reference
  LRU, on `Close`), and also when unused for `IdleRelease`, by its own LRU,
  and when any call finds its object without names.
- **Objects reached without LOOKUP** (after a restart the client keeps its
  file handles): no name is known, so REMOVE and RENAME over a name look the
  target up first while such a handle is cached, and keep that reference by
  265's LOOKUP rule. The unlink then drops the handles at once.
- **Authority (Cache domain rule):** every handle carries the epoch it was
  opened under and is never used under another. The first call of a new
  epoch releases all of them. While revoked nothing reaches the service (fail
  closed, as 265's references): `CachedHandles` reports 0 and the release
  happens under the next grant, or at `Close` while held.
- **Final refusal:** the whole cache is dropped at the next call.
- **In use:** a call takes its handle out of the cache and puts it back when
  done; a handle in use is never in the cache, so no rule can release it.
- **Bound:** `Config.OpenHandles` (default 256, at most 16384, negative turns
  the cache off). Keep it below the service's `Limits.Handles` (1024 by
  default); an open refused with NoSpace releases the cache and tries once
  more.

Decision (standing rule, safest default): the cache is on whenever the NFS
front end is on. The plan does not say it should be off, and the front end
itself stays off by default.

## 2. Evidence

`go test ./internal/nfsfront/` (`opencache_test.go`). Mutants that were
applied by hand and die:

| Mutant | Test that kills it |
|---|---|
| cached handle survives an authority change | `TestOpenCacheDroppedOnAuthorityChange` |
| cached handle reused by another user | `TestOpenCacheNotSharedBetweenUsers` |
| cached handle keeps an unlinked file's budget | `TestOpenCacheFreesUnlinkedBudget`, `TestOpenCacheWithoutLookupFreesUnlinkedBudget`, `TestRemoveReleasesBudget` |
| no permission re-check on reuse | `TestOpenCacheRechecksPermissionOnReuse` |
| no drop on final refusal | `TestOpenCacheDroppedOnFinalRefusal` |
| no bound | `TestOpenCacheLRU` |
| REMOVE without the name lookup; handle not a front-end reference | `TestOpenCacheWithoutLookupFreesUnlinkedBudget` |

Three older tests asserted a release after every call and now assert the
cache instead: `TestWriteAnsweredFileSyncOnlyAfterCommit`,
`TestNoServerReferenceOutlivesItsRule` (every open is released by `Close`),
and the crash child of `crash_test.go`, which now dies at the first command
after the WRITE's commit (the reply's GETATTR) instead of at its Release.

## 3. Measurement

`BenchmarkOpenHandleCache` (in process over loopback, the method of
`BenchmarkWrite4KCommit` from 455; 200 iterations, 3 counts, cloud
container, 4 vCPU). One call per iteration on a 64 KiB file; `percall` is
the NFS1 behaviour (cache off), `cached` the default:

| Call | Lookup reference | per call (ms/op) | cached (ms/op) |
|---|---|---|---|
| READ 4 KiB | held (after LOOKUP) | 0.19-0.22 | 0.19-0.22 |
| READ 4 KiB | none (after a restart) | 1.50-1.55 | 0.19-0.21 |
| WRITE 4 KiB FILE_SYNC | held | 1.62-1.63 | 1.52-1.57 |
| WRITE 4 KiB FILE_SYNC | none (after a restart) | 2.98-3.03 | 1.65-1.87 |

455's 3x came from the open's first reference of an object journaling a
handle pin, and the release journaling its end. Task 265's kept lookup
references already removed that for objects reached by LOOKUP: there the
cache's re-check GETATTR costs about what the open and release cost, and
the gain is small. For objects reached without LOOKUP (a client using its
handles across a server restart) the cache removes it: READ about 7.5 times
and WRITE about 1.7 times faster.

## 4. Gaps

- A permission policy whose open check reads more than the object's mode,
  owner and group would need its own re-check; a new policy revision means
  a new service and therefore a new front end.
- After a Revoke the service still holds the handles until the next grant
  or `Close` while held (fail closed, the same as 265's references).
- REMOVE and RENAME of a name unknown to the front end cost one LOOKUP more
  while a handle on an object without a known name is cached.
- No kernel client has run with the cache; NFS8 (`b55`) runs it.

## 5. Final check (commit `93d073c04773163793ac36dd62862cae054a171b`)

- `go test -race -timeout 55m ./internal/nfsfront/... ./internal/daemoncli
  ./cmd/hfs-nfs1-dev ./cmd/homelabfs ./cmd/hfs-retained9p-operator
  ./internal/retained9plab ./cmd/hfs-controlled-runtime ./cmd/hfs-runtime-prep`
  (nfsfront and every transitive importer outside the 9p path, tests
  included; default `GOMAXPROCS`, 4 vCPU): pass, 209 s wall.
- Plain suite without simtest and the 9p packages: pass, 101 s. Then, in
  parallel, `replication/simtest` (407 s) and the 9p packages
  (`controlledruntime`, `viewcontrol`, `guestbridge`, `runtimeprep`,
  `controlledvalidation`) without `-race`: pass.
- Changed packages as uid 65534 (`setpriv`): pass.
- `go vet ./...`: clean. golangci-lint: the installed 2.5.0 refuses go1.26;
  2.16.0 reports 10 findings, all in lines this change does not touch
  (`deadline_test.go`, `budget_exhaustion_test.go`, `crash_test.go:122`,
  `fsservice/reopen_budget_test.go`, `storage/apply_local_test.go`).
