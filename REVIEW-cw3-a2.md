# Review 1 of cw3, slice A2: preflight and L01

> **What:** the independent review of `cw3-a2` at `cdeea3ae` against `06a94fb9` (drop at the
> merge). **When:** before merging it, and before A3 builds on its reads. **Sections:**
> verdict, blocking, conditions, non-blocking, the author's six points, tests, not checked.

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
