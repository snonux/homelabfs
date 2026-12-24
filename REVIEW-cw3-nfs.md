# Review 1 of cw3: the smoke runner checks the NFS mount

> **What:** the independent review of `claude/cw3-nfs-checks-adapter-y28f1k` at
> `8e113201` against `origin/main` `fe395f39` (drop at the merge). **When:** before
> merging it, and before slices A2, A3 and A5. **Sections:** verdict, blocking,
> conditions, non-blocking, the five answers, tests, not checked.

Report only; no reviewed file was changed. "Tried" means: run in a test of this review
(branch `cw3-review-1-tests`). "Read" means: from the code only.

## Verdict

**PASS with conditions.** C1 to C3 are small and belong in this change. The CSI node
service behaves as before. There is no adapter yet, so nothing here can act on a host today.

## BLOCKING

None.

## CONDITIONS

**C1. Two volumes may share one address and port (medium, a lost protection).** With 9p,
`export` had to be the volume ID, and IDs are unique. Now `export` is always `/`, and the
document says "the port, not the path, tells volumes apart". Nothing enforces that:
`validateSmokeVolumes` accepts two volumes of one owner with the same `nfs_server` and
`nfs_port`. Tried: `Validate` accepts it. Both guests then mount one export. The root inode
does not help, because the adapter asks the daemon at that same address, so both volumes'
receipts can pass for one volume. **Fix:** refuse a repeated owner, server and port in
`validateSmokeVolumes`. The owner belongs in the key only if two hosts may use the same
host-only address; otherwise server and port are enough.

**C2. L10 after a failed run: whose mount is it? (medium, for A3 and A5).** Not judging the
options is right. But the text gives the reason "it must still be possible to unpublish it
normally" and does not say that a wrong mount may belong to somebody else. The driver cannot
protect it: the request does not say that the mount was wrong, and the receipt is judged
after the adapter has acted. This holds for a clean run too: there the volume is already
deleted when the driver refuses the mount. Tried, all after a failed L02:

| Receipt of L10 | Result |
|---|---|
| `nfs` shows another server's export | passes |
| `nfs` is missing | passes: the report does not say what was unmounted |
| `filesystem: "nfs"`, but `nfs.type: "9p"` | passes, and contradicts itself |
| An NFSv4 mount, honestly reported in both fields | **fails**, against the stated purpose |

**Fix:** (a) say in the document that the adapter unmounts only the mount it recorded when
it made it (mount ID, device, source), looks before the unmount, and otherwise leaves it and
fails L10. The node service does this already (`ours` in `internal/nodemount/mount.go`,
`unknown-mount`). (b) For an existing volume require `nfs` in the receipt, unjudged. (c)
Compare `filesystem` with `nfs.type` instead of with the constant `nfs`.

**C3. "Its epoch is always 1" is wrong with `nfs_csi` (low, one sentence, slice A6).** Plain
`nfs-serve` grants 1 (`internal/daemoncli/nfsserve.go:167`). With `nfs_csi` the epoch rises
(`next`, `internal/csihost/backend.go`, granted in `serve`). A2 points to such a daemon for
the root inode, so an adapter author could fix the epoch at 1. It would fail closed.

## NON-BLOCKING

**N1. IPv6 is accepted in a plan but can never pass (low, closed).** Linux lists such a mount
with `proto=tcp6` and `mountproto=tcp6`, and refuses `proto=tcp` for an IPv6 server (read in
the kernel source, 6.12: `fs/nfs/super.c`, `fs/nfs/fs_context.c`). The rule asks for
`proto=tcp`. Tried: both copies refuse the real form. `TestSmokeMountOverIPv6` passes only
because it uses a form that no kernel shows. The node service has the same limit, from before
this change. Refuse IPv6 in the plan, or say it.

**N2. "Any other option than the deployed profile" is refused: not so (low, older).** The
rule lists what it refuses. Tried: `nconnect=16`, `sec=none`, `mountvers=1`, `noacl`,
`nordirplus`, `xprtsec=tls` and `fatal_neterrors=ENETDOWN:ENETUNREACH` pass in the driver and
the probe. The last one, in newer kernels, ends calls on a `hard` mount with an error. Correct the
comment of `checkSmokeMount` now. A stricter rule changes the node service and is a task of
its own.

**N3. The driver cannot see stacked mounts.** `SmokeNFSMount` holds one line and no count, so
only the probe refuses two mounts at one place. `create`, L07, L08 and L10 do not run the
probe: the adapter must count there. Write it into A2.

**N4. One odd mount name anywhere in the guest stops the probe (low, closed).** The kernel
does not escape a carriage return or a byte that is not UTF-8. Tried with real tmpfs mounts:
`ValueError` and `UnicodeDecodeError` before any write, with a message that does not name the
cause. A line cannot be forged this way, because spaces are escaped. Opening the file with
`newline="\n"` and `errors="surrogateescape"` cures it.

**N5. Gaps in the author's tests.** With these checks removed one at a time, the author's
tests stay green: an option listed twice, and `guest` and `host_dir` in a receipt. The fixture's
"address shown twice" is refused anyway, because the last value is wrong. This review's tests
cover all three.

**N6. The missing replicas are named late.** See answer 5.

## THE FIVE ANSWERS

1. **The node service: unchanged.** The old function, copied from `main`, and the new one
   gave the same verdict and the same text on 100,000 changed mounts: stages and binds,
   read-only and writable, the deployed and other options. The lists have the same entries in
   the same order. `sourceOf` and the arguments of `mount` are the same (read).
2. **A wrong mount: none of those asked about passes.** 38 attacks beyond the shared file
   were refused by both copies: other addresses and ports, either address missing, ports or
   addresses twice, also with equal values, `hard` with a value, options in the wrong list,
   octal escapes, other spellings, `rdma`, UDP, NFSv4, rounded inodes. The two copies agreed on
   20,000 random mounts. What does pass is in C1 and N2; for stacked mounts see N3.
3. **L10 hides no failure.** The run stays failed in every case tried, and its resources stay
   listed. If all tests pass and L10 finds a wrong mount, a second attempt runs in the mode
   that does not judge it and passes, but the first refusal stays in the history and the run
   stays failed (tried). Touching a foreign mount: C2.
4. **The split lost no refusal** in `live.go` or `smoke_driver.go`. I compared every condition
   and error of both files before and after. The one lost protection comes from the new
   meaning of `export` (C1), not from the split. No test was removed or made weaker; the
   changed ones carry the new names and values. The probe's `realpath` check now covers the
   parent only; `O_NOFOLLOW` and the mount ID cover the mount point itself (read).
5. **True.** `nfsSettingsOf` refuses any NFS key with `all_origin`
   (`internal/daemoncli/nfskeys.go:84`), and `serve` refuses `all_origin`. The code takes no
   missing evidence as a pass. Tried: L07 without replicas, with only the owner, with the owner
   three times, with one behind, without checkpoint or digest; plans with one replica, without
   L07, or without the L07 or L08 step. The document is plain in its last section ("the
   baseline cannot pass"). A reader of the summary, of the rows L07 and L08, or of
   `Live-smoke-tests.md` does not learn it, and the example plan shows three replicas. Add one
   sentence at the top and one in `Live-smoke-tests.md`.

## TESTS

`cw3-review-1-tests`, on the reviewed commit: `internal/nodemount/options_move_test.go`,
`internal/labrunner/smoke_nfs_attack_test.go` and one test in `tools/lab/test_smoke_probe.py`.
Tests whose name ends in `Today` hold a finding as it is now; they turn red when it is fixed
and are then to be turned round. The same holds for the marked rows of
`TestSmokeFailedRunStaysFailedWhateverCleanupSaw`.
The quick set with lint passed on `a3966cef` (307 s; it does not run the Python tests, which passed apart: 23).

## NOT CHECKED

- The lab, a real NFS mount, a real daemon or guest. The Rocky kernel's own list of options:
  only the recorded ones and the 6.12 and 6.16 sources.
- The full suite, and the race detector.
- Slices A1 to A6 beyond the points above; the statements on `nfs-status`, `metrics` and used
  bytes were not verified one by one.
- The probe's operations L02 to L06 and L09, which this change does not touch.

Host: `vm`.
