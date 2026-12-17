# Review round 1 for task 555 (NFS2: namespace and attributes)

Reviewed: `origin/claude/nfs2-namespace-attributes-kg7rck` at 3f4ad87 against
`origin/main` (merge base 7b4ff47 = current main; 3 commits on top).
Host: `vm` (cloud container). No `ask` CLI and no `crap-check.sh` here, so
neither ran (not a blocker).

```text
Review round 1 for task 555
Checks run:
  go build ./... : ok
  go vet ./internal/nfsfront/ : ok
  go test -count=1 ./internal/nfsfront/ : ok (11.3 s)
  go test -race -count=1 -timeout 60m ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/ : ok (58.8 s; cmd/hfs-nfs1-dev is the only importer, no tests)
  go test -fuzz FuzzNFSArgs -fuzztime 20s : PASS, ~1.0 M execs, no failure
  12 mutants by hand (perl on a copy, restored after each): 11 killed, 1 survived (below)
  test inventory: no Test/Fuzz removed except TestProtocolRoundTrips (split in five, assertions compared one by one: all kept; the REMOVE NOTSUPP check moved to MKNOD, GARBAGE_ARGS added); TestAdmission kept, config part moved to TestConfigValidation
  scope: only internal/nfsfront, docs, README, tools/lab/nfs2-namespace.sh; daemoncli, cmd/homelabfs, goldens and formats untouched; off by default (no new importer)
  bash -n tools/lab/nfs2-namespace.sh : ok
  trial merges with the parallel branches 655, 755, e55 (not committed)
  ask info / crap-check.sh : not available in the cloud
BLOCKING: none
NON-BLOCKING: see the list below
Verdict: PASS
```

## Mutants

| # | Mutant | Result |
|---|---|---|
| M1 | `settle` returns the error again (NFS1 behaviour) | killed: `CREATE with a failed Forget 5` |
| M2 | READDIR accepts another directory's cookie | killed: `cookie of another directory 0` |
| M3 | SETATTR size + mode allowed | killed: `size with mode 0` |
| M4 | ctime guard ignored | killed: `SETATTR with a mismatched guard 0` |
| M5 | READDIR eof ignores a full service page (`&& len(res.Entries) < limit` dropped) | **survived** (see N1) |
| M6 | REMOVE/RMDIR run with a zero (root) credential | killed: `RMDIR by a group member 2` |
| M7 | EXCLUSIVE retry ignores the verifier | killed |
| M8 | MKDIR ignores the client's mode | killed |
| M9 | READDIR ignores maxcount | killed: `first page 0 4 true` |
| M10 | symlink text limit doubled | killed |
| M11 | cookie table never evicts | killed |
| M12 | EXCLUSIVE retry answers EXIST | killed |

## Answers to the review questions

- **Permissions.** Every new procedure passes the caller's `c.cred` to the
  service; the front end makes no decision of its own (M6 killed). The
  AUTH_SYS mapping (16 groups) is NFS1 code, fuzzed by `FuzzAuthSys` with 0, 16
  and 17 groups. Stranger refusals are tested for MKDIR, SYMLINK, LINK, REMOVE,
  RMDIR, RENAME, READDIR, READDIRPLUS and SETATTR; group-member success for
  MKDIR, RENAME, READDIR, RMDIR; owner for MKDIR, chgrp, CREATE, and refusals of
  chmod by a non-owner and chown by a non-root owner. Not per procedure for
  owner and member (N4).
- **READDIR cookies.** The service pages by strict byte order `name > after`
  (`storage.(*Store).ReadDir`), so a resume after a removed name works and the
  cursor only moves forward: no loop, no duplicate, except a file renamed to a
  later name during the listing (allowed). Entries added before the cursor are
  skipped (allowed). The table is one per `Server` (one volume per server),
  FIFO, 16,384 entries, about 5 MiB at most: bounded per volume, not per
  client. Eviction is global (N2).
- **Success after a failed cleanup.** Correct: the object exists, so success is
  true; JUKEBOX stays an error so a not-serving service never answers success.
  The leak is bounded only by the service's `Limits.Lookups` / `Limits.Handles`
  (creates then fail closed), and nothing outside tests reads
  `LeakedReferences()` (N3).
- **Fuzzing and limits.** `seedArgs` seeds all 22 procedures, `FuzzNFSArgs`
  runs `proc % 24` in three stub modes. `decoder.opaque` checks the limit
  before taking bytes and aliases the call body (no allocation); names decode to
  4096, symlink text to 8192.
- **SETATTR guard not atomic.** Low severity. The Linux NFSv3 client does not
  send a guard (`nfs3_proc_setattr` leaves it unset), and O_TRUNC sends a
  size-only SETATTR, which maps to one `Truncate`. Only a guarded client racing
  another writer between GETATTR and the change could miss a NOT_SYNC; RFC 1813
  allows it. Stated honestly in NFS2-result section 5.
- **Off by default.** Yes; no new importer, `daemoncli` and `cmd/homelabfs`
  untouched.
- **NOSPC at 290 / slow creates.** Stated honestly in README, NFS2-result
  section 5 and the test comment, with f55/e55/n55.

## NON-BLOCKING

- **N1 (untested path).** READDIR eof when the service page is full
  (`len(res.Entries) == limit`) is untested: mutant M5 survives. It matters for
  a plain READDIR with a large count (65536/24 caps `limit` at 1024) on a
  directory of more than 1024 entries: a wrong eof would hide the rest of the
  directory. The code is right; add a test with a forced small `limit` or
  more than 1024 entries once creates are cheaper (f55).
- **N2. Cookie eviction is global FIFO.** One client listing many entries can
  evict a cookie another listing still needs, which then gets BAD_COOKIE mid
  listing. How the Linux client recovers (restart, and maybe duplicates seen
  by getdents) is not tested. It needs more than 16,384 entries listed between
  two pages of one directory, which the default 4096-object volume makes
  unlikely. Record it in NFS2-result section 5.
- **N3. Leaked references.** Leaks count against the service lookup and handle
  limits; enough of them make every later CREATE/MKDIR fail. Nothing logs or
  exposes `LeakedReferences()` yet. Say so in NFS2-result and wire it to
  metrics when the front end gets a daemon entry (e55).
- **N4.** Owner and group-member success is not tested per procedure (missing
  for member: SYMLINK, LINK, REMOVE, SETATTR times, READDIRPLUS). The service
  makes the decision and the stranger table covers the credential passing, so
  low risk.
- **N5. Merge conflict with 655 (`claude/nfs3-durability-retries-0n7j0e`).**
  A trial merge conflicts in `nfs3.go`, `server.go`, `README.md` and
  `docs/NFS-guest-path.md`. Worse, 655 also defines
  `(*Server).createExclusive` (durability.go) and a test helper
  `(*client).createExclusive` (durability_test.go), so even after resolving the
  text the package will not compile until one implementation is dropped. The
  two also disagree: 655's `createFile` commits the parent directory
  (`commitDir`) and still turns a failed `drop` into an error; 555's `settle`
  answers success. 555's MKDIR, SYMLINK, REMOVE, RMDIR, RENAME and LINK do not
  call `commitDir`, so after the merge they must get 655's directory commit
  too, or namespace changes are not durable on reply. Also 655 still has
  `TestProtocolRoundTrips` and the one-piece `TestAdmission`; the merger must
  keep the split versions and carry 655's edits into them (no lost
  assertions). 755 and e55 conflict only in README.
- **N6. Stale doc claim after the local run.** README, NFS-guest-path.md and
  NFS2-result say the kernel-client run is pending. The orchestrator's run
  (Fedora 45, kernel 7.3.4, loopback soft mount, 23 steps, RESULT ALL STEPS
  PASS, mountstats op counts) should be recorded in NFS2-result section 4 and
  the README line in the merge commit.
- **N7. Functions over 50 lines** in new code: `readdir` (57,
  readdir.go), `seedArgs` (60, fuzz_test.go), `TestMkdirAndRmdir` (51).
- **N8.** `rm -rf` of the 100-entry directory in the kernel run probably fit
  one READDIRPLUS reply, so the kernel run did not exercise resume-after-removed
  cursor; the Go test does (`TestReaddirCookies` removes another name; the
  storage code handles a removed cursor name by `name > after`). A Go test that
  removes the cursor's own name would pin it.
