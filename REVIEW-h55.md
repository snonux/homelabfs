```text
Review round 1 for task h55
Reviewer host: vm (uname -n), cloud container, 4 vCPU, go1.26.0
Branch reviewed: origin/claude/worker-card-task-wzf5qh (93d073c, 9d431d2)
  against origin/main, merge base d89e561f (265).

Checks run:
- No `ask` CLI and no crap-check.sh in the cloud: criteria taken from the
  task text in the review card; CRAP not run (not a blocker).
- go build ./...: ok. go vet ./internal/nfsfront/: clean. gofmt -l
  internal/nfsfront: clean.
- Importers of nfsfront (go list -deps -test over ./...): daemoncli,
  retained9plab, controlledruntime, runtimeprep, cmd/hfs-nfs1-dev,
  cmd/homelabfs, cmd/hfs-retained9p-operator, cmd/hfs-controlled-runtime,
  cmd/hfs-runtime-prep.
- go test -count=1 -race -timeout 55m ./internal/nfsfront/...
  ./internal/daemoncli ./cmd/hfs-nfs1-dev ./cmd/homelabfs
  ./cmd/hfs-retained9p-operator ./internal/retained9plab
  ./cmd/hfs-controlled-runtime ./cmd/hfs-runtime-prep: all ok
  (nfsfront 133 s, daemoncli 19 s, includes TestNFSKeysAbsentChangeNothing
  and TestW1KeysAbsentChangeNothing).
- Without -race: controlledruntime 320 s, viewcontrol 259 s, guestbridge,
  runtimeprep, controlledvalidation, replication/simtest 364 s: all ok.
- Mutants killed by hand (go test ./internal/nfsfront/):
    groups dropped from credKey        -> killed (TestOpenCacheNotSharedBetweenUsers)
    epoch drop removed (setEpochLocked)-> killed (TestOpenCacheDroppedOnAuthorityChange)
    remove() keeps cached handles      -> killed (TestOpenCacheFreesUnlinkedBudget,
                                          ...WithoutLookupFreesUnlinkedBudget,
                                          TestRemoveReleasesBudget, 2 more)
    learnName skipped                  -> killed (...WithoutLookupFreesUnlinkedBudget)
    attribute re-check skipped         -> killed (TestOpenCacheRechecksPermissionOnReuse)
    holds() ignores cached handles     -> killed (...WithoutLookupFreesUnlinkedBudget)
    final-refusal drop removed         -> killed (TestOpenCacheDroppedOnFinalRefusal)
    no LRU bound                       -> killed (TestOpenCacheLRU)
    unlinked(): `|| len(r.opens)==0` term removed -> survived (equivalent, see N2)
    putOpen: same-key check removed    -> survived (see N1)
    putOpen: epoch check removed       -> survived (equivalent today, see N3)
- Benchmark rerun: go test -run '^$' -bench BenchmarkOpenHandleCache
  -benchtime=200x -count=2 (machine also running the simtest job, so noisy):
  READ restart 1.59-1.64 -> 0.18-0.28 ms/op; WRITE restart 3.30-3.68 ->
  1.43-1.85; READ lookup 0.12-0.26 -> 0.11-0.16; WRITE lookup 1.88-2.10 ->
  1.66-2.20. Same shape as docs/NFS12-result.md section 3: plausible and
  reproducible.
- Docs: doc_index.py check OK (171 lines, 16381 bytes); check_doc_size OK;
  check_readme_size OK; check_links on the two changed docs OK.
  NFS12-result.md is 118 lines (no summary block needed).
- No test function removed (git diff origin/main...HEAD: no `-func Test`).
  Three older tests changed their assertions from "released after every
  call" to "cached"; each is explained in the commit and in the result doc,
  and TestNoServerReferenceOutlivesItsRule became stricter (opens ==
  releases after Close).
- Functions in the changed files: none over 50 lines.
- No v1/E2 golden or format file touched; no Takeover.md or takeover code
  touched (authority.go gains one call, checkCache, inside an admitted
  call).

Review of the focus points:
- Permissions: the key is (object, uid, gid, sorted+compacted groups,
  access). fsservice.UnixPermissions' open check reads only the caller's
  uid/gid/groups and the object's mode/uid/gid (permissions.go:157-191);
  Read/Write with a handle are allowed without a check
  (permissions.go:86-89), which is why the key matters. Another user, the
  same uid with other groups, and a read handle for a write all miss and
  open for themselves (TestOpenCacheNotSharedBetweenUsers; access is in
  the key). chmod/chown/chgrp on the file change mode/uid/gid, which
  sameCheck compares against the open's attributes, so the call reopens
  and the service checks again (TestOpenCacheRechecksPermissionOnReuse).
  A cred with >1024 groups that compacts to a cached key reuses nothing:
  its re-check GETATTR is refused by the policy and the handle is
  released. Race with a concurrent SETATTR: a chmod landing between the
  re-check GETATTR and the READ/WRITE lets that one call proceed; the
  per-call path had the same window between Open and the I/O (POSIX open
  semantics), so no new exposure.
- Authority: Grant needs a strictly larger epoch and a closed domain
  (authority.go:71-84), so the same epoch cannot be re-granted and no
  call of the old epoch can be in flight under the new one. Every handle
  carries its epoch; the first admitted call of a new epoch releases all
  of them; CachedHandles reports 0 while revoked. Final refusal drops the
  cache at the next admitted call (see N4).
- Deletes: a cached handle counts in holds(), so the service's retire is
  refused and remembered (pending), and the reap follows when the last
  handle goes. REMOVE/RENAME call learnName, which does a LOOKUP only
  while some cached handle has no known name, keeps the reference, and
  the unlink then drops the handles at once
  (TestOpenCacheWithoutLookupFreesUnlinkedBudget). If keepRef cannot keep
  the reference (table full of references in use), the handle stays until
  the next call on it, LRU or IdleRelease, which docs/NFS-guest-path.md's
  budget paragraph already allows.
- Mid-call: a call takes its handle out of the cache, so no drop rule can
  release it (TestOpenCacheNeverDropsAHandleInUse). Two calls on one key
  that both miss open two handles; the second putOpen sees
  r.opens[key] != nil and returns own=true, and withOpen releases it. The
  code is right, but no test covers it (N1).
- OpenHandles<0: defaults() maps it to openLimit 0. Then takeOpen always
  misses with no command, putOpen always returns own, nameless() is
  false (no extra LOOKUP), checkCache drops nothing, and end()/unlinked()/
  holds() reduce to the 265 conditions because r.opens is empty. The
  service command sequence is Open, I/O, Release as before, including the
  error paths (no-Attr and liveAttr failure still release)
  (TestOpenCacheOff).
- Default path: the NFS front end stays off by default; with the keys
  absent daemoncli's two tests pass under -race.

BLOCKING: none

NON-BLOCKING:
- N1 (untested path) internal/nfsfront/opencache.go:217: the duplicate
  same-key put ("Two calls with the same key open two handles; the second
  put releases the extra one", opencache.go:52-53 and NFS12-result.md
  section 1) is untested. Mutant: drop `|| r.opens[key] != nil` and the
  suite still passes, although the overwritten map entry then leaves a
  list entry that Close's drain (which walks r.opens) never releases: a
  leaked service handle. A refTable unit test (put the same key twice
  while in flight; expect own=true on the second put, and opens ==
  releases after drain) would pin it.
- N2 internal/nfsfront/refs.go:290: the new `&& len(r.opens) == 0` term in
  unlinked() looks unreachable. checkUnlinked is only called with ids from
  named(), and names are only kept on held entries, so r.held is always
  true there; removing the term changes no test. Either drop it or add a
  comment saying it guards a future caller.
- N3 internal/nfsfront/opencache.go:217: putOpen's `o.epoch != t.epoch`
  check is defence in depth. Today Authority makes it unreachable (no
  call of an old epoch survives a Grant), so no test can kill it through
  the server. A refTable unit test (setEpoch(2) between takeOpen and
  putOpen) would keep it from being removed silently.
- N4 (recorded decision, worth checking against the task text): the task
  says "drop the cache on ... any authority change (revoked, new epoch)
  and on fencing or final refusal". The worker drops it logically at
  Revoke (no use, CachedHandles 0), but the service handles are released
  only at the next Grant's first call, the idle tick after it, or a held
  Close. While revoked, or failed for good and not serving, they stay open
  in the service. This follows 265's fail-closed precedent and is
  recorded under Gaps in NFS12-result.md section 4. The Cache domain rule
  (no successful reply under the old authority) holds. Worth a line in the
  task record that "drop on revoke" means "unusable at once, released
  under the next authority".
- N5 docs/NFS12-result.md section 3 and the commit say 455's 3x is mostly
  gone already through 265's kept lookup references, and the cache helps
  mainly after a restart (READ about 7x, WRITE about 1.8x). The rerun
  agrees. The task title's "about 3x cost" is therefore only removed for
  objects reached without LOOKUP; the result doc says so honestly. No
  change needed.
- N6 internal/nfsfront/opencache.go:155 nameless() walks the whole cache
  (up to 16384 entries) under the table lock on every REMOVE and RENAME.
  This is cheap at the default 256. A counter of nameless cached entries
  would keep it O(1) if the bound is ever raised.
- Doc size and index: all checks pass; nothing to fix at merge.

Verdict: PASS
```
