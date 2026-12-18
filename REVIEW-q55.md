```text
Review round 1 for task q55
Reviewer host: vm (uname -n)
Branch: claude/nfs-owner-group-access-lktdfg at 0e946e1, base origin/main d89e561 (merge base)

Checks run:
- There is no `ask` CLI in the cloud, so the criteria come from the task text in the review prompt.
  There is no crap-check script here either. Neither counts as a blocker.
- go build ./... : ok. go vet on nfsfront, daemoncli, admin: ok. gofmt -l internal/: clean.
- go test -count=1 -race on the changed packages and every package that imports them,
  tests included (go list -deps -test), 32 packages minus the frozen and sim ones:
  23 ok, the rest have no test files, exit 0 (nfsfront 132 s, daemoncli 20 s, admin 3.5 s).
- go test -count=1 without -race on controlledruntime, viewcontrol, guestbridge, runtimeprep,
  controlledvalidation and replication/simtest: all ok, exit 0.
- Mutants, run in a separate worktree:
  KILLED  M5: eof = n == len(res.Entries)       -> TestReaddirFullServicePageIsNotEOF ("listed [e0 e1 e2] in pages [3]")
  KILLED  no FIFO eviction (always append)      -> TestReaddirCookieEvictedByAnotherListing ("got 0 [a2 a3]")
  KILLED  cookie numbers reused after the bound -> TestReaddirCookieEvictedByAnotherListing ("cookie number reused")
  KILLED  AUTH_SYS supplementary groups dropped -> TestOwnerAndGroupMemberSucceedPerProcedure. It dies in the rig
          setup (owner chgrp), not at a member step.
  SURVIVED Leaked: 0 hard-coded in nfsObservation          -> TestNFSServeReportsLeakedReferences still passes
  SURVIVED the close log always at INFO (no WARN branch)   -> TestNFSServeReportsLeakedReferences still passes
- Lab parsers: tools/lab/nfs5-daemon.sh reads nfs-status by key (json.load(...)[name]), so the
  added key is safe. No tools/lab/nfs7-* script exists on this branch or on main; only
  docs/lab/NFS7-window-plan.md names one. The nfs5 script does not scan server.err for WARN,
  so the new close log line does not trip it.
- Doc checks: check_doc_size OK; check_links on the 2 changed docs OK; doc_index check OK;
  check_readme_size OK (README unchanged).
- Linux claim: I read fs/nfs/dir.c from mainline (Makefile 7.4.0-rc7, the same version the doc
  cites), fetched 2026-12-18 from git.kernel.org.

BLOCKING:
- docs/NFS2-result.md:172-180 is a false doc claim. It says that after a BAD_COOKIE on a page
  cache fill the client "rewinds to cookie 0 and searches again by the file position, so
  getdents resumes after the same number of entries. That is exact when the directory did not
  change". The source does not do that:
  * find_and_lock_cache_page: on -EBADCOOKIE it calls invalidate_inode_pages2() and then
    nfs_readdir_rewind_search(). That resets only current_index, last_cookie and folio_index.
    desc->dir_cookie keeps the old cookie.
  * nfs_readdir_search_array searches by position only when desc->dir_cookie == 0, which is
    the start of a listing or an llseek on a file without 64-bit cookies. In a sequential
    listing dir_cookie is not 0, so the refilled cache is searched by the old cookie
    (nfs_readdir_search_for_cookie).
  * HomelabFS issues fresh cookie numbers on the refill and never reuses one. So the old cookie
    is not found and the search returns -EBADCOOKIE with eof false. nfs_readdir() then calls
    uncached_readdir(dir_cookie).
  * Our table is FIFO. The client sends dir_cookie, which was issued no later than the last
    cookie of its cached pages, the one that was just refused. So dir_cookie has been evicted
    too, and the uncached retry also gets BAD_COOKIE. The code then sets res = 0 and breaks,
    and getdents returns end of directory.
  So with this server the expected Linux outcome of an eviction is a listing that ends short
  without an error. The doc gives that only as a rare fallback and calls the main path exact.
  To see it, read fs/nfs/dir.c: nfs_readdir_rewind_search, nfs_readdir_search_array,
  find_and_lock_cache_page, and the -EBADCOOKIE branch in nfs_readdir.
  Fix: state that the likely outcome is a short listing with no error, and record it as a
  known limit. The same wrong claim is in the comment at
  internal/nfsfront/readdir_page_test.go:68-70 ("Linux then drops its directory cache and
  restarts the listing"). That comment needs the same fix; the test itself is fine.
  (This is not a code defect in q55. The limit was there before. The record of it is wrong.)

NON-BLOCKING:
- N3 test strength: two mutants survive in TestNFSServeReportsLeakedReferences (see Checks).
  It checks that the key is there, but only at 0, so it does not show that the value is
  LeakedReferences() or that a non-zero count logs at WARN. The commit names this gap. A cheap
  fix: unit-test nfsObservation and logLeaked against an nfsfront rig built with the
  cleanupFault from TestCreateAnswersCreatedWhenCleanupFails, which already makes 2 leaks.
- N4 negatives: strangerIsRefused (nfs2_attr_test.go:122) covers MKDIR, SYMLINK, LINK, REMOVE,
  RMDIR, RENAME, READDIR, READDIRPLUS and SETATTR size. It does not cover READLINK or
  SETATTR set-to-server-time for a stranger, and it runs on a different fixture (f is 0640, not
  0660). The negative for member client times and chmod is in the new test. Consider running
  strangerIsRefused on newAccessRig and adding the two missing procedures.
- N4 check is weak: "SETATTR times now" only tests mtime[0] != 0. Comparing it with the mtime
  before the call would be stronger.
- N1 hook: maxPageEntries and maxCookies are unexported package variables, and grep finds no
  write outside the _test files, so production cannot set them. setVar restores them after the
  rig's cleanup (LIFO), and -race is clean. No test in nfsfront uses t.Parallel. If one ever
  does, these variables will race.
- Function length: TestOwnerAndGroupMemberSucceedPerProcedure is 61 lines and
  TestNFSServeReportsLeakedReferences is 57. readdir() is 57 lines, but it was already that
  long and the diff changes 1 line of it.
- Scope and default path: admin.NFS is filled only by the opt-in nfs hook (nfs-serve). With the
  NFS keys absent the operation is still unknown, so the default path is unchanged. The JSON
  change only adds a key; the test pins the full key set. Takeover is not touched, no
  v1/E2 golden or format changed, and no test at the merge base was removed
  (nfs2_attr_test.go only gets a type conversion).
- Doc placement: the Linux note goes in docs/NFS2-result.md, which the task allows as the
  NFS2 result doc. That is the right place.
- Doc sizes: NFS2-result.md is 191 lines and 11,305 bytes, has a summary block, and is under
  every limit. Administration.md is 484 lines and 31,589 bytes, also under the limits.

Verdict: BLOCKED
```
