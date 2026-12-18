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

```text
Review round 2 for task q55
Reviewer host: vm (uname -n)
Fix: 54cb4ae on claude/nfs-owner-group-access-lktdfg (on top of 0e946e1), merged into q55-review-1.
Scope: only the round-1 blocker.

Checks run:
- git diff 0e946e1 54cb4ae: docs/NFS-guest-path.md, docs/NFS2-result.md, and comments only in
  internal/nfsfront/readdir.go and readdir_page_test.go. Filtering the Go diff to non-comment
  lines leaves nothing, so no code or test logic changed.
- go vet ./internal/nfsfront ok; go test -count=1 -run TestReaddir ./internal/nfsfront ok.
  Round 1's full -race run on 0e946e1 still applies, because only comments changed.
- check_doc_size OK; check_links on NFS2-result.md and NFS-guest-path.md OK.
  doc_index check fails only on REVIEW-q55.md itself (a review file, not part of the task).
- Claims checked against fs/nfs/dir.c (7.4-rc7, as in round 1): the call path in NFS2-result
  section 5 (find_and_lock_cache_page -> nfs_readdir_rewind_search keeps dir_cookie ->
  nfs_readdir_search_array searches by position only at dir_cookie 0 -> uncached_readdir ->
  BAD_COOKIE -> end of directory) matches the source. Also checked: 320 bytes per cookie
  matches the existing "about 5 MiB for 16,384" comment; the default of 4,096 objects matches
  serveStoreLimits in replserve.go and docs/design/Storage-core.md; G4 is "large directories"
  (NFS-guest-path.md:112).

Round-1 blocker:
- FIXED. NFS2-result.md section 5 now says "Known limit: on Linux the listing most likely ends
  short without an error", with the correct call path, and marks it as from the source only.
  Section 2 no longer says "the client restarts the listing". The comments in readdir.go
  (package doc) and in TestReaddirCookieEvictedByAnotherListing say the same thing.
  The test's last step is now described as a new listing from cookie 0, which is accurate.
- Known limit and G-test consequence: recorded in docs/NFS-guest-path.md (after the gate
  table), for G4 and every gate that lists a large directory. It says to compare the listed
  names with the created names (count and set), to run no listing of the volume alongside, and
  to keep each directory well below 16,384 entries. A short listing is a gate failure, not a
  retry.
- Recommendation filed, not implemented: NFS2-result section 5 records three options. A larger
  table only raises the threshold. Per-directory eviction helps only partly. Cookies that are
  the same for the same entry (a keyed hash of directory and name) make the kernel's refill
  find the old cookie. The doc says this needs its own task and review, and there is no code
  change. Cookies are still per-instance counters.

BLOCKING: none
NON-BLOCKING:
- NFS-guest-path.md:137-138 says "(the default volume's 4,096 objects cannot reach that)".
  The catalog also allows 16,384 entries, so hard links can give one directory more names than
  objects. It still cannot exceed 16,384, so the gate rule holds, but "objects" should read
  "entries (16,384, of 4,096 objects)", or the parenthesis should be dropped.
- Round-1 non-blocking items are unchanged and left to a follow-up: N3 mutants that survive at
  0, the missing stranger READLINK and server-time negatives, and the weak mtime check.
Verdict: PASS
```
