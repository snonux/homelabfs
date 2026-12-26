# NFS2 (task 555): namespace and attribute operations, result

> **What:** The result of NFS2 (task 555): the namespace and attribute
> procedures of the NFSv3 front end, run with a real Linux kernel client off
> the lab (23 of 23 steps). **When:** When extending namespace, SETATTR or
> READDIR in internal/nfsfront, or rerunning `nfs2-namespace.sh`.
> **Sections:** 1. What NFS2 adds; 2. READDIR cookies; 3. Review items from
> NFS1; 4. Evidence; 5. Findings and gaps. This summary is not normative; the
> text below decides.

[NFS guest path](NFS-guest-path.md) · [NFS1 result](NFS1-result.md) · code:
`internal/nfsfront` (`namespace.go`, `setattr.go`, `readdir.go`),
`tools/lab/nfs2-namespace.sh`

Status, 2026-12-17: implemented and tested in Go against a real
`fsservice.Service` (cloud container), and **run with a real Linux kernel
client** by the orchestrator: `tools/lab/nfs2-namespace.sh`, all 23 steps PASS
(section 4). Still off by
default; `daemoncli` and `cmd/homelabfs` are unchanged.

## 1. What NFS2 adds

| Procedure | Service command | Notes |
|---|---|---|
| SETATTR | `Setattr`, or `Truncate` for a size | mode, uid, gid, atime, mtime (client or server time), size; the ctime guard answers `NOT_SYNC` |
| READLINK | `Readlink` | text byte for byte; a non-symlink answers `INVAL` |
| MKDIR | `Mkdir` | mode from the client (it applies its umask); lookup reference dropped |
| SYMLINK | `SymlinkOp` | text up to 4096 bytes, longer answers `NAMETOOLONG`; symlink attributes ignored |
| REMOVE, RMDIR | `Unlink`, `Rmdir` | |
| RENAME | `RenameOp` | one atomic same-volume command; replacing a name works |
| LINK | `LinkOp` | regular files only (the service refuses directories) |
| READDIR, READDIRPLUS | `Readdir` (+ `Getattr` per entry) | see section 2 |
| CREATE EXCLUSIVE | `Create` (with a `Setattr` after it until task 8m5) | verifier kept in atime/mtime seconds, as knfsd does; a retry with the same verifier succeeds |
| FSSTAT, PATHCONF | (NFS1) | unchanged; covered by their own tests now |

MKNOD stays `NOTSUPP` (devices, FIFOs and sockets are not in the service).

- **Credentials and permissions.** AUTH_SYS uid, gid and up to 16 groups
  become `fsapi.Cred` (NFS1). The service decides every permission: owner,
  group through the supplementary groups, other, chmod and chown rules,
  sticky bit. The front end makes no permission decision of its own (ACCESS
  stays advisory). Tests use synthetic non-root users, so they hold when the
  test runs as root.
- **Errors.** Every result goes through the NFS1 table (`statusOf`,
  `objectStatus`); new codes are `FBIG` (size beyond int64), `NOT_SYNC`,
  `BAD_COOKIE` and `TOOSMALL`.
- **Bounded sizes.** Names decode up to 4096 bytes and the service answers
  `NAMETOOLONG` above 255; symlink text decodes up to 8192 bytes, more than
  4096 answers `NAMETOOLONG`; a READDIR reply never exceeds the client's
  count nor one I/O payload (64 KiB); at most 1024 entries per service page;
  the cookie table holds at most 16,384 cookies (about 5 MiB at most).
- **SETATTR with a size and a mode or owner** is refused with `NOTSUPP`
  before any effect, because it would be two mutations (same rule as the
  FUSE adapter). Linux sends a size alone or with times.

## 2. READDIR cookies

The service pages a directory by name at one directory revision; an NFS
cookie is 64 bits. The front end keeps a bounded FIFO table from cookie to
(directory, name, revision, generation). The cookie verifier is the server
instance's write verifier.

- A cookie from an earlier server instance, of another directory, or
  evicted from the table answers `BAD_COOKIE`, never another listing's
  entries. For an evicted cookie the Linux client's listing then most
  likely ends short without an error (section 5, known limit).
- If the directory changed since the cookie (the service answers Stale),
  the listing resumes after the same name at the current revision. Entries
  added or removed meanwhile may or may not appear (POSIX allows this); no
  entry appears twice. This is what `rm -rf` of a large directory needs.
- `.` and `..` are not listed, as with the FUSE adapter (the service
  synthesizes no dot entries).

## 3. Review items from NFS1 (455)

- **CREATE after a failed Release or Forget: fixed.** The file exists by
  then, so the reply is now success; the reference counts in
  `Server.LeakedReferences()`. Exception: if the service answers that it is
  not serving (`JUKEBOX`), no success is sent; the client retries, and only
  a GUARDED retry then sees `EXIST` (EXCLUSIVE retries match their verifier,
  UNCHECKED retries succeed). MKDIR and SYMLINK follow the same rule. Red
  first: `TestCreateAnswersCreatedWhenCleanupFails` failed with `CREATE with
  a failed Forget 5` (NFS3ERR_IO) against the NFS1 behaviour.
- **Long test functions split:** `TestProtocolRoundTrips` into five tests,
  `TestWriteAnsweredFileSyncOnlyAfterCommit` into two plus a helper,
  `TestAdmission` into `TestConfigValidation` and `TestAdmission`. No test
  was deleted; REMOVE's old NOTSUPP check moved to MKNOD.

## 4. Evidence

Go tests (`go test ./internal/nfsfront/...`), real disposable volume:
`TestMkdirAndRmdir`, `TestLinkRenameAndRemove`, `TestSymlinkAndReadlink`,
`TestExclusiveCreate`, `TestSetattrModeTimesAndSize`, `TestSetattrGuard`,
`TestPermissionsAreEnforcedByTheService` (owner, group member, stranger for
every new procedure), `TestReaddirListsLargeDirectoryInPages` (60 entries,
both procedures, every page within its count, READDIRPLUS handles equal
LOOKUP's), `TestReaddirCookies` (resume after a change, wrong verifier,
unknown cookie, another directory's cookie, TOOSMALL, NOTDIR),
`TestCookieTableIsBounded`, `TestMknodStaysUnsupported`,
`TestCreateAnswersCreatedWhenCleanupFails`. Review 555 follow-ups (task
`q55`): `TestReaddirFullServicePageIsNotEOF` (a full service page is not
eof; the page limit is forced to 3, so 7 and 6 entries stand in for more
than 1024; kills mutant M5), `TestReaddirCookieEvictedByAnotherListing`
(N2, below), `TestOwnerAndGroupMemberSucceedPerProcedure` (owner and group
member succeed for MKDIR, SYMLINK, READLINK, LINK, RENAME, READDIR,
READDIRPLUS, SETATTR server times and size, REMOVE, RMDIR; client times and
chmod only for the owner), and in `daemoncli`
`TestNFSServeReportsLeakedReferences` (N3).

Mutants killed: without the Stale resume, `TestReaddirCookies` fails with
STALE (70); without the verifier check it accepts a wrong verifier; without
the count check a 512-byte page came back with 1064 bytes.

Fuzzing (`fuzz_test.go`, seed corpus of every procedure; seeds run with
the normal tests). Each target ran in the container, no failures:
`FuzzNFSArgs` 30 s (about 2.0 million executions), `FuzzHandle` 20 s (1.7
million), `FuzzAuthSys` 20 s (1.4 million), `FuzzReadRecord` 20 s (1.2
million). The NFS targets use a storage-free stub filesystem in three modes
(success, error, not admitted), so every decoding and reply path runs; a
reply must exist, answer the call's xid and fit in one payload plus headers.

(NFS3 `655`, after the merge: every namespace and SETATTR reply now waits
for its Sync, and the script proves that its calls reached the server; see
[NFS3 result](NFS3-result.md).)

Kernel client: `tools/lab/nfs2-namespace.sh` (loopback, `soft,timeo=30,
retrans=2`, sudo only for mount and umount, refuses a taken port or an
existing mount, cleanup on every path). In the container its step commands
were checked against a tmpfs stand-in for the mount (test doubles for
`mount` and `mount.nfs`): all steps PASS, nothing left mounted. **The real
kernel run is for the orchestrator** (not done here).

### Real kernel client (orchestrator, 2026-12-17)

Fedora 45, kernel 7.3.4-300.fc45, nfs-utils 2.9.2, loopback, soft bounded
mount, as a normal user with passwordless sudo for mount and umount only.
`tools/lab/nfs2-namespace.sh` printed `RESULT ALL STEPS PASS`: mkdir,
create-write, exclusive-create, hard-link, symlink-readlink, rename-across,
rename-replace, rmdir-nonempty-refused, remove, rmdir, large-dir-create (100
entries), large-dir-list, large-dir-rm-rf, chmod, utimes, truncate, statfs,
name-max, permission-error and unmount. A sampler of the mount's
`/proc/self/mountstats` confirmed that the calls reached the server (CREATE 104,
REMOVE 103, MKDIR 4, RMDIR 3, RENAME 2, LINK 1, SYMLINK 1, SETATTR 6, WRITE 3,
READDIRPLUS 2), so the steps did not pass on a local directory by mistake.

## 5. Findings and gaps

- **Core: creating many files is slow and hits the dev budget.** In one
  directory, 290 CREATEs took 142 s on the 4 MiB dev volume (the cost grows
  with journal history, the NFS1 finding, task `f55`), and the 290th
  answered `NOSPC` (budget, task `e55`). Each service Readdir page also
  sorts all entries of the volume's catalog (`storage.(*Store).ReadDir`),
  so listing a directory of N entries costs about N²/page (input for the
  storage design, `n55`). Gate G4 (large directories) needs `f55` and
  `e55` first. The Go test uses 60 entries.
- **No duplicate request cache.** A retried non-idempotent call after a lost
  reply (REMOVE, RENAME, MKDIR, GUARDED CREATE) can answer NOENT or EXIST.
  For NFS3 (`655`, retries).
- **SETATTR guard is checked by a separate GETATTR**, not atomically with
  the change (allowed by RFC 1813 for such servers).
- **Removed objects stay reachable by handle** until reclamation (the
  service keeps them, as for open unlinked files); handles and STALE rules
  are NFS4 (`755`).
- **A handle grants access without path search**, as with every NFSv3
  server: a user who holds a file's handle can LINK it elsewhere without
  search permission on its directory. Admission limits who can connect.
- **Cookie eviction is global FIFO** (review 555 N2). One listing can evict
  a cookie another listing still holds: that listing then gets
  `BAD_COOKIE`, never another listing's entries, because cookie numbers are
  not reused within a server instance
  (`TestReaddirCookieEvictedByAnotherListing`, table forced to 4 cookies).
  It needs more than 16,384 cookies issued, by any listings of the
  volume, between two READDIR calls of one listing.
  **Known limit: on Linux the listing most likely ends short without an
  error** (from the source only: `fs/nfs/dir.c`, mainline 7.4-rc7, read
  2026-12-18 and checked by review q55 round 1; not run on a kernel).
  When a page cache fill gets `BAD_COOKIE`, `find_and_lock_cache_page`
  drops the directory's pages and `nfs_readdir_rewind_search` resets the
  search, but `dir_cookie` keeps the old cookie. The refill from cookie 0
  gets fresh cookie numbers (this server never reuses one), and
  `nfs_readdir_search_array` searches by position only when `dir_cookie`
  is 0, so the old cookie is not found: `BAD_COOKIE` with eof false.
  `nfs_readdir` then tries `uncached_readdir` with that cookie, which was
  issued no later than the refused one, so the FIFO table has evicted it
  too: `BAD_COOKIE` again, and getdents returns end of directory. `ls` and
  `find` see a partial directory and exit 0; `rm -rf` removes what it saw
  and then fails at the directory's `rmdir` with `ENOTEMPTY`. A
  kernel test needs a forced small table in a lab build; not done.
  **Recommendation (not implemented, filed with q55):** a larger default
  table only raises the threshold: each listing issues new cookies, so
  repeated listings of small directories still evict a paused large one,
  and memory grows (up to about 320 bytes per cookie). Per-directory
  eviction stops other directories' listings from cutting one, but not
  concurrent or repeated listings of the same directory. What makes the
  Linux recovery path work is a cookie that is the same for the same entry
  on every listing (for example a keyed hash of directory and name, with
  collisions resolved in the table): the refill from cookie 0 then
  reissues the old cookie, the client finds it in its cache, and the
  listing resumes. Combined with per-directory accounting this removes the
  short listing for an unchanged directory. It changes the cookie format
  and needs its own task, test against the kernel path, and review.
- **Leaked references are reported** (review 555 N3). A reference the front
  end failed to drop counts against the service's `Limits.Lookups` and
  `Limits.Handles`; enough of them make every later CREATE or MKDIR fail
  until the volume closes. `nfs-serve` reports the count as
  `leaked_references` in `nfs-status` (an added key; every earlier key is
  unchanged) and logs it when the front end closes (`NFS front end
  closed`, a warning when not zero).
- **READDIRPLUS ignores dircount** (a hint); maxcount bounds the reply.
- MKDIR and CREATE ignore uid, gid and times in their attributes (owner from
  the caller, group from the service's rules); the client sends a SETATTR
  when it needs them.
