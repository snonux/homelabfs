# Review 1 of cw3, slice A2: preflight and L01

> **What:** the independent review of `cw3-a2` at `cdeea3ae` against `06a94fb9` (drop at the
> merge). **When:** before merging it, and before A3 builds on its reads. **Sections:**
> verdict, blocking, conditions, non-blocking, the author's six points, tests, not checked;
> then the second look at `0a703dd4` and `09b4117f`, whose verdict is the one that counts.

Report only; no reviewed file was changed. "Tried" means: run in a test of this review
(branch `cw3-review-a2-tests`) or by hand where it says so. "Read" means: from the code only.

## Verdict

**PASS with conditions.** C1, C2 and C3 are small and belong in this change. C4 is a decision
that A3 needs before it creates anything. Neither step can succeed today, and every command
only reads, so none of these can turn a run green now.

## BLOCKING

None.

## CONDITIONS

**C1. `fill` proves a check for all volumes if one was seen (medium, now).** A plan may have
three volumes. If the second guest refuses the connection, its versions and the headroom of its
owner are never read, but nothing is noted as missing for them. The first volume's facts are
enough: the receipt lists `versions` and `headroom` in `checks` (tried). Success is still false,
because `pinned-ssh` is missing, but `checks` is documented as what is proven. **Fix:** note for
each operation which subjects a check needs, and call it open for each one not seen.

**C2. L01 contacts both machines without an authorization (medium, now).** Only `preflight` calls
`authorized` and `VerifyStage1`. L01 with a deployment record that says `no` and a failed Stage 1
logs in to both machines and starts the daemon's binary (tried). `hfs-lab` runs `preflight`
first and the driver checks Stage 1 itself, but nothing checks the authorization if the driver
is started by hand for one step, and A3 to A5 would inherit the gap with commands that have
effects. **Fix:** check both in `handle`, before any operation that connects.

**C3. `owner-ready` can never pass with the real daemon (medium, now; fails closed).** `ready`
wants the same `generation` in `status` and `inspect`. The daemon makes the one in `volumes` anew
at each start; the volume's own is in `source_position`. Tried by hand with the binary built from
this commit, serving NFS in a network namespace of its own: the daemon was in order and the
answer was "name different volumes". The author's fake daemon gives both the same letter.
**Fix:** compare `volume` and `generation` of `source_position` with `inspect`, refuse a missing
`source_position`, and take the real output into the fixture.

**C4. `/var/run` is emptied at each boot of the owner (high for A3, decide before it).** FreeBSD's
`cleanvar`, on by default (read for 14.2), deletes every regular file below `/var/run` on that filesystem, in all
subdirectories (read in the source of 14.2 and 15.0; its `find` tried on a copy of the layout).
`HOST_DIR` is there since the first slice, but this one makes it the place of `config.json` and
takes its free space as the space for the data. After a reboot `config.json` is gone, and
any data kept there too, although a failed run must keep its data. It can also be a small memory
disk. **Fix:** a persistent directory for configuration and data, `/var/run` at most for the
socket, or a dataset of its own mounted there, which the adapter then verifies.

## NON-BLOCKING

**N1. The record does not name the whole endpoint (low, cheap now).** Port, user and host key can
change and the record still fits (tried). Another port on one address can be another machine. They
are in the plan's hash, so the approval covers them, but the record does not say what it seems
to. Add them before anybody writes a record.

**N2. A machine's fields can be there twice (low).** `{"guest":"r9","Guest":"r0"}` is accepted as
`r0` (tried): `exactObject` looks only at the outer names. The same holds for the volumes in
`status`.

**N3. A hidden mount passes `nfs-mount-options` (low).** A later mount on the parent directory
hides the good one, which is still in the table once (tried). `live-mount-chain` will notice it
with the probe; steps without the probe will not. Refuse a table with a later mount above it.

**N4. What the daemon does not say counts as good (low).** Missing `domain_closed`,
`test_hooks_enabled` or `enabled_faults` are read as false or empty (tried). The candidate always
prints them, but it fills them in itself if an older running daemon left them out (read).
C1's rule "not seen is not proven" should hold here too.

**N5. Output goes into the receipt without a limit (low).** One long line of the mount table made
a message of more than 512 KiB (tried). Beyond the driver's evidence limit a known failure
becomes an uncertain one. Cut it, as `readLine` does for wrong output.

**N6. `isUncertain` sees only the first error of a joined one (low, trap).** With a refusal before
it, an uncertain end is lost (tried). No code of this slice joins them in that order.

**N7. An expired plan is still read for (low, read).** Only `hfs-lab` looks at `expires`; the
driver and the adapter do not. Belongs with C2.

## THE AUTHOR'S SIX POINTS

1. **False proof.** Yes: C1, and in part N3 and N4. A mismatch that was seen is always noted.
   Thirty-three odd answers in one command each proved nothing (tried).
2. **Contact without authorization.** Yes, through L01: C2. For `preflight` I found no way past
   it: twelve odd records (empty, list, two objects, swapped machines, extra field, too long and
   others) led to no call. For what the record does not name: N1 and N2.
3. **Statuses 1, 2 and 127.** Right for every command used, as none leaves a process behind: 1 is
   the ordinary failure of all of them and of a login shell that finds no program, 2 is what a
   crashed Go program returns, 127 comes from `timeout` or the shell. A read past its limit
   gives 124, also if the daemon's binary catches the signal and returns 1 (read). All others I
   tried, 3 to 254, give no receipt. Status 0 alone can prove a check.
4. **The parsers.** They hold: wrapped, human-readable and spaced `df`, hexadecimal, signed,
   swapped or named numbers, banners, CRLF, NUL, missing and doubled packages, cut tables and
   deleted mount points are all refused (tried). A dataset name with a space is refused too,
   which is safe. The sort is the one of `LC_ALL=C sort` (200 random lists, by hand).
5. **Moved code.** No rule changed. Type, parser and unescaping are the same text. The old and
   new mount check gave the same answer and message for every variant of the accepted mount
   (each field, each option left out, doubled or altered; by hand).
6. **The defaults.** *JSON record*: good, with N1 and N2. *Sum of the package list*: sound, but
   other plans of this repository write `sha256:` before the digest of another list. Such a value
   can never match, and that shows only after contact; check the form in the plan. *Free pages
   only*: safe, but on a ZFS host the ARC takes most of the memory, so a healthy host may fail.
   Say in the document that the answer is to limit the ARC, not to lower the number.
   *Disk on `/var/run`* and *`config.json`*: unsafe, C4. The configuration may also name a
   `volume_dir` on another filesystem, whose space nobody then looks at.

## TESTS

`cw3-review-a2-tests`, on the reviewed commit: `internal/smokeadapter/reads_attack_test.go`. Names
that end in `Today` hold a finding as it is now and are to be turned round with the fix. The fake
ssh is written under `syscall.ForkLock.RLock`; the author's `lab.write` and `newFake` do not do
that yet, and `TestReadWithUnknownEndGivesNoReceipt` writes while others start programs.
The quick set with lint passed on `92305efd` (211 s).

## NOT CHECKED

- The lab, a real guest or host, a real `rpm`, and `df`, `sysctl` and `timeout` of FreeBSD: only
  their source or documentation, or output made up for the test.
- The real daemon was run on Linux only, for `nfs-status`, `status` and `inspect`.
- The author's own tests as such, the full suite, and the race detector.

Host: `vm`.

# Second look: `0a703dd4` against this report, and `09b4117f` as new code

Tests: `cw3-review-a2-tests`, on top of `09b4117f`. "Measured on FreeBSD" means: on 15.1 in a VM,
on ZFS and UFS, by the author's side and reported to this review, not run by it.

## Verdict of the second look

**PASS with conditions.** All conditions of the first look are met. D1 and D2 are new. D2 concerns
every node that serves NFS, so it belongs before the merge. D1 belongs before A3.

## BLOCKING of the second look

None.

## The conditions of the first look

| | Met | How it was seen |
|---|---|---|
| C1 one volume proves all | yes | `needs` names every subject; two volumes and three subjects of L01 (tests read and run) |
| C2 L01 without authorization | yes | `authorize` stands before every operation that is built |
| C3 the real daemon is never ready | yes | the binary of `09b4117f`, serving, gives `owner-ready` (by hand) |
| C4 `/var/run` | yes | `/var/db/homelabfs-smoke`; another path and a memory disk are refused |
| N1 to N7 | yes | read; the tests that held them now hold the cure. N3 is not complete: D1 |

## New conditions

**D1. `hidden` goes by the order of the table, not by who is mounted on whom (low to medium,
before A3).** The kernel lists mounts in the order in which they were made. Compared with where
the kernel really leads, in 200 random stacks each (tried, kernel 6.18):

- Without a moved mount no hidden one passes, but a visible one is refused in 72 of 2588
  judgements: if a mount that is hidden itself lies at a directory between.
- After one `mount --move` 90 hidden ones pass, and 187 visible ones are refused.

L01 is still safe, as the probe compares the mount ID of what it opened (read). Steps without
the probe have only this rule. **Fix:** walk down from the root: at each directory go on to the
mount whose parent ID is the present one, as long as there is one. That walk is `walk` in the
test; it was right in every case, moved or not.

**D2. The digest is taken before `nfs-serve` catches its signals (medium, now).** The start of the
real daemon took 0.135 s instead of 0.016 s here, all of it before `nfsServeSignals` (tried, a
binary of 40 MB in the cache). A `SIGUSR1`, "fail for good", that arrives in that time is lost:
sent after 10 to 120 ms, the old daemon was `BLOCKED` each time and the new one went on
`SERVING` (by hand, three times each). The comment there promises the whole lifetime. With
`nfs_csi` it is the same order (read); there the supervisor passes no `SIGUSR1` on before the
daemon is ready. The read has no limit and does not end with `SIGTERM` (read), so a disk that
hangs now holds up a start for a value that only `nfs-status` shows. **Fix:** take the digest in
the background, once the export answers, and report it empty until it is there; the adapter
refuses an empty one already. At the least, catch the signals first.

## NON-BLOCKING of the second look

**D3. On FreeBSD the same path twice does not prove the same file (low).** The comment says that
the kernel names the path "only while that path still leads to the running file". Its source for
15.1 does that check for the name that the program was started by. If the check fails it falls
back to the name cache, whose answer it does not check. So the path can lead to another file if
something was mounted over its directory, or if the process has another root directory than the
file. A replacement that is undone between the two questions passes too. `binarySHA256` then
gives the other file's digest (tried with a stand-in for the kernel's answer; the cases
themselves are read, not measured). To be mistaken for the candidate, the candidate must be that
other file. A real proof is to compare device and inode of the open file with those of the
process's text, which `kern.proc.filedesc` or `kern.proc.vmmap` should give. Or correct the
comment.

**D4. The probe's report is judged without its own claims (low).** A report with an empty `checks`,
or with another `root_file_id` than the one it was sent, passes (tried). The pinned probe prints
neither. Require both; it costs two comparisons.

**D5. The Stage 1 files are read a second time without their digest (low, read).** The request's
check hashes them, `VerifyStage1` then opens them again by path. `ReadArtifact` closes that gap.

## The five attacks

1. **`binarySHA256`.** *Linux:* a real process whose file was replaced, deleted, renamed with
   another in its place, or whose directory was swapped, always gave the right digest (tried).
   *FreeBSD:* renamed, started through a hard link, and its hard link deleted: the right digest;
   replaced, deleted, and a replaced target of a symlink: none (measured on FreeBSD). An
   interpreter would give the interpreter's digest, which is not the candidate's (read). A daemon
   started inside its jail is safe, as the kernel looks from the jail's root (read). Left: D3.
2. **`hidden`.** Both exist: D1.
3. **`authorize`.** No way past it. Only the exact phase `cleanup` outlives the plan, and it still
   needs candidate, record and a plan that has begun (ten cases tried). The phase cannot be
   chosen: a request's step must be the plan's own (read). There is no last time for cleanup, as
   in the runner. The exported `Open` does not ask for authorization; only tests use it.
4. **`mountedRoot`.** Fifteen altered reports did not pass, among them other devices, inode numbers
   as text, as a float or rounded, names given twice and errors in other forms (tried). Left: D4.
5. **`runNFSServe` and the two fields.** The split changes nothing else: only `FrontendInfo` is read
   later, after the admin socket is there, and it does not change (read). A digest that fails
   gives a warning and the volume is served (read). Slow: D2. Readers: the admin client, the
   supervisor and the lab scripts take unknown fields (read; I found no strict one). An older
   daemon shows an empty digest through the new command and is refused.

## NOT CHECKED in the second look

- FreeBSD by this review. Not measured by anybody: a jail or chroot, nullfs, and a replacement
  exactly between the two questions.
- The order of the mount table on the kernel of Rocky; the walk of D1 does not depend on it.
- A digest from a slow or hanging disk was not tried, only read.
- The full suite, the race detector, and the lab.

The quick set with lint passed on `96d80446` (183 s). The tests against the kernel need root and are
skipped without it; here they ran as root.

Host: `vm`.
