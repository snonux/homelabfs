# Security review of kc5: every NFS unmount uses `umount -i`

What it is: independent review, report only, of `origin/kc5-umount-i` at `59feafab`
against xa5 (`8285f990`). Read it before gate G8 is measured with the driver.
Sections: [verdict](#verdict), [BLOCKING](#blocking), [NON-BLOCKING](#non-blocking),
[answers](#answers), [each check undone](#each-check-undone), [what held](#what-held),
[not checked](#not-checked).

## Verdict

No blocking finding. The change leaves out one helper process and its network calls. The
kernel call, its flags and every check of the library are the same. The one thing to act
on is gate G8: the helper's 10 s wait hid a busy mount, so times measured with plain
`umount` do not count for the driver (N1).

The review machine has root and util-linux 2.39.3, but no NFS client and no SELinux.
"Tried" means the real `umount` on tmpfs, in private namespaces. "Read" means not run.

## BLOCKING

None.

## NON-BLOCKING

**N1. G8 has to be measured with `umount -i`.** The helper waited 10 s for port 111 before
`umount2`. A client that lets go after 3.2 to 3.4 s was free by then, so the wait hid the
`EBUSY`. Now the driver sees it at once. After a killed server that is what the window is
for. After a **clean** stop, one `EBUSY` in the window is a defect
(`internal/nodemount/unmount.go:346`), so defects can appear that were hidden before. That
is right, but new. The lab scripts still use plain `umount` (`nfs1-gonogo.sh:181`,
`nfs5-daemon.sh:109`, `nfs6-profile.sh:117`, `nfs7-client.sh:233`); only
`nfs3-f1-diag.sh` can do both, with `HFS_NFS3_DIAG_UMOUNT=internal`. Say in CSI.md, at the
rule or at G8, which command the gate means, and use the driver's.

**N2. A target that changes between the check and the `umount`** is still possible, as
before. See [below](#a-target-replaced-between-check-and-umount). Closing it would need
`umount2` with `UMOUNT_NOFOLLOW` on a checked directory, which `umount` does not offer. It
takes root on the guest, so I would only write it down.

**N3. Three gaps in the tests, all older than kc5.** Undone, and no test noticed:

- `Unmount` for another volume's or view's identity (`unmount.go:52`, `target-conflict`);
- the owner and mode of the state directory (`manager.go`);
- "busy" only if the exit status is not 0 (`child.go:43`; harmless).

The first is the one worth a test, because it decides whose mount is unmounted.

**N4. The old driver's text has no test.** `child.go` says that the child of a driver from
before `-i` answers "device is busy". Tried: with only "target is busy" accepted, all
tests pass. An upgrade during an unmount would then end as `umount-failed` instead of a
retry. Keep one of the old texts in a test.

**N5. `TestPlacement` is skipped here**, as it is in a container: it needs the root
namespaces. So the placement check was not shown by a test in this review. Make sure that
it runs somewhere, for example on the machine where xa5's script is run.

**N6. Text.** `internal/nodemount/doc.go:10` still says 'Only "umount TARGET" is ever
run'. "Up to 16 attempts fit" is the upper bound; with 0.14 s for each attempt it is
about 14.

## Answers

### What did the helper do that is gone now?

| `umount.nfs` | Now |
|---|---|
| Asks port 111 for the mount service, then sends UMNT | Gone. The daemon keeps no list of mounts and answers UMNT without an effect (`internal/nfsfront/mount.go:77`), so nothing at the host is missing. It was never proof of an unmount: the helper ignores a failure |
| Checks that the mount's type is NFS | Gone, and the library's check is stricter: the record's own mount, and no other on it. For a foreign mount of another type the helper was not called anyway, because `umount` picks it by the type found at the target |
| Its line in `/run/mount/utab` | Stays: `umount` removes it (tried) |
| `umount2(TARGET, 0)` | The same call with the same flags, made by `umount` (tried) |
| Lock service (`statd`) | None: mounts use `nolock` (read) |

I compared the traces of both commands on the same mount. The only differences are the
search for a helper and the names of temporary files.

### Busy, hung and foreign mounts

- **Busy** (tried): exit 32, "target is busy", the mount stays. The library reads the text,
  not the status, so another error is not retried.
- **Hung** (read): what can block is the same as before, `umount`'s own look at the target
  and `umount2` with unwritten pages. The rule against an unmount while the export is
  silent stays, and a test catches it when it is gone. One difference: a hung mount
  without unwritten pages now goes at once and not after 10 s.
- **Foreign** (tried): `umount -i` alone would unmount anything at the path. That was so
  before, too. The library stops it: another mount, one on top, or one without a record
  is refused, and the mount is preserved.

### Links

`umount` follows links, with and without `-i`. Tried: a link as target, or in place of the
parent directory, unmounts what it points to. When it **stages**, the library refuses a parent
that is not canonical and a target that is not a directory of root. When it unmounts, it
relies on `mountinfo`, which has only real paths: a link as target shows no mount there,
so no `umount` starts (read).

### A target replaced between check and `umount`

Tried with the library and the real `umount`. The change came after the check, while the
driver asked the host:

| Change | What `umount -i` hits | Answer of the library |
|---|---|---|
| A foreign mount on top | the foreign mount | `umount-failed`; the stage is still mounted and recorded |
| The parent moved away, a link to a foreign mount in its place | the foreign mount | `mounted-elsewhere`; the stage is still mounted and recorded |

With the old command the results are the same. The foreign mount is lost in both, but the
driver never reports the stage as unmounted, so the claim is not released. The gap lasts
one question to the host, and only root on the guest can use it.

### SELinux on Rocky

Not run: there is no SELinux here. From how it works, `-i` cannot need a right that the
default did not need. The same `umount` runs from the same driver, and only its child is
missing. If `umount.nfs` has the same label as `umount` and starts no other domain, as
CSI-driver.md says from the policy's source, `umount2` is made in the same domain as before.
I did not read the policy. If the label is different, `umount2` moves from the helper's
domain to `umount`'s, and only an audit log would show it. The document leaves exactly that
open, with gate G7.

### Are placement and ownership checks really the same?

Yes. kc5 changes one line of product code, `umountArgv` in `unmount.go`, and comments.
`system.go`, `manager.go`, `mount.go` and `record.go` are the same as at `8285f990`. Each
unmount goes through that one function: stages, pod targets, refused mounts and retries.
No other unmount exists in the driver or the daemon.

### The retry window

15 s, once a second, only for `EBUSY`, only after the authority changed, once for each
mount and restart: unchanged, and the tests catch each part. Before, one attempt took
10.5 s behind the filter rules, and the second ended outside the window, so each harmless
`EBUSY` became an overrun. That is gone. Keeping 15 s is right: the client needed up to
3.4 s, and a shorter window saves nothing. An attempt that starts just before the end can
still finish just after it; it then counts as an overrun, which is the safe side.

## Each check undone

One at a time, with all tests of `internal/nodemount`; the missed ones also with those of
`csidriver` and `csicommand`.

| Undone | Noticed by |
|---|---|
| `-i` removed | `TestUmountArgvIsPinned`, `TestDeadlineDoesNotKillTheChild` |
| `-l` added | the same and `TestRealUmountCommand` |
| Only the record's mount: not asked, or compares nothing | `TestUnknownMountIsPreserved`; not asked also `TestForeignMountAtAPublicationIsPreserved` |
| Stacked mounts; a mount without a record | `TestUnknownMountIsPreserved` |
| The export has to answer; a refusing one is enough | `TestNoUmountAgainstASilentExport` |
| Live publications | `TestStageWithLivePublicationIsNotUnmounted` and 2 more |
| Copy in another namespace; superblock | `TestMountInAnotherNamespaceBlocksSuccess`; `TestSuperblockThatOutlivesTheUmountBlocksSuccess` |
| Busy by exit status 32 instead of the text | `TestExitStatus32IsNotBusy` and 4 more |
| C locale | `TestChildResult` |
| Window without a restart; 40 s; every 5 s | 8, 15 and 12 tests |
| Not beside a running mount; own `stat` waited for | `TestBusyUnmountBehindAMount`; `TestBlockedIdentityCheckIsJoined` |
| Newer or older generation; intent on disk first | `TestStaleUnmountIsANoOp`; `TestClearBehindRetiring` |
| Target: link, owner, empty | `TestPrepareTarget` |
| Identity after the mount: inode, device, mount gone | `TestIdentityMismatchIsRefusedAndUnmounted`, `TestMountGoneIsNotPublished` |
| Placement not asked | `TestPrivateNamespaceForTest` |
| Placement: what it compares | not shown, its test is skipped here (N5) |
| Another volume's record; state directory's owner; exit status 0 | **nobody** (N3) |
| The old helper's busy text | **nobody** (N4) |

## What held

- `TestRealUmountCommand` runs here with the real `umount` and passes. It keeps its mount
  in a private namespace.
- xa5's cases on this head, over round 1's stand-in: 11 pass, 1 skipped, and the same 3 fail
  as without kc5, because a tmpfs is no NFS.
- The tests of `nodemount`, `csidriver`, `csicommand`, `csihost`, `csihostapi` and
  `csirecord`, the script's 8 tests, and `go vet` of the three packages around the change.
- Trial merge with main (`919e4d8`): no conflict. Document size, links and index pass.

## Not checked

- Anything over a real NFS mount: the times in CSI-driver.md, `EBUSY` after a server
  restart, and a hung server are the author's results.
- Rocky: its util-linux 2.37.4 and the text of its "busy" answer, nfs-utils 2.5.4, SELinux.
- The full `go test ./...`. No lab host was used, and no reviewed file was changed.

PASS
