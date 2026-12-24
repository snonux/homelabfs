# Review of mb5, slice 5b: the permit file

Reviewed: `d83cf5b1` (branch `mb5-5b`) against `main`, merge base `2be2a950`.
Report only; no code was changed. My tests are on `mb5-review-2-tests`
(`8a77b82d`).

## Verdict: PASS with conditions

**It can merge as it is.** The guard is off, `GUARD` is `none`, f3 is unchanged,
and N1 to N3 of REVIEW-mb5-1.md are closed.

| Condition | Before |
|---|---|
| N1: `observe` checks the configuration | the guard goes on (5c) |
| N2 and N3: a forgotten permit is refused early; `observe` reads the permit first | the guard goes on (5c) |
| N4 and N5: two gaps in the runbook | a person follows the steps on f3 |

**Can a guest run on f3 while somebody holds a fence proof for it?** Not by a
reboot from inside, `vm start`, `vm restart` or f3's own start, once the steps on
f3 are done. It can if the guest's configuration is changed back (N1), or if root
starts it by hand, which the author leaves open.

## BLOCKING

None.

## NON-BLOCKING

### N1. The proof does not notice an opened configuration (condition)

The spec says that a later change of the configuration "refuses as well". That is
true for the guard, `arm` and `stop`, but not for `observe`, which gives the proof:

1. Arm and stop hfs-test0.
2. Put the old configuration back, which is the runbook's "way back".
3. `observe` still answers `no_replacement=yes`, and the proof is positive.
4. `vm start hfs-test0` now starts the guest without a permit.

`TestKnownGapAnOpenedConfigurationIsStillProven` shows steps 1 to 3 with the real
helper. Fix: `observe` denies `no_replacement` unless the file has the enrolled
digest and is `closed`. A change after the proof stays possible; the runbook
should say that the way back is forbidden once any proof exists.

### N2. A forgotten permit shows only after the guest was stopped (condition)

With a permit left over from the enrolment, `arm` and `stop` succeed. Only
`observe` refuses. So the guest is down and there is no proof
(`TestKnownGapAForgottenPermitIsNoticedAfterTheStop`). That is safe, but it costs
the guest for nothing. Fix: `arm` refuses while a permit exists. `inspect` must
not, because the guard uses it while its own permit is there.

### N3. `observe` reads the processes first and the permit last (condition)

A start between the two, whose permit is removed before the second, is in neither
answer (`TestKnownGapAStartBetweenProcessesAndPermit`). It needs a left permit, a
typed start and an `rm` within one call of a few seconds, so it is unlikely. The
fix is to move one line: with no permit at the first look, no later start can
succeed, and every earlier one is in the process table.

### N4. A leftover vmm context is a dead end in the runbook (condition)

If `bhyvectl --destroy` fails, or `vm _run` is killed before it, the context
stays. Everything then refuses: the guard, the proof, and `vm start` itself. That
is right, but the runbook names no way out. It should say when a person may run
`bhyvectl --destroy --vm=NAME`: no process names the guest, no guard runs, and two
looks agree. `vms.sh start-rocky` does not see such a context, so Rocky could
start beside it. That is older than this branch.

### N5. The steps for f3, done half way (condition)

No half-way state lets a guest start unguarded without a permit file present, but:

- **Step 5** says to remove the permits once all three guests run. If `start-lab`
  refuses or one guest fails, nothing says so, and three permits stay. Add:
  remove them in every case, then look with `ls`.
- **Step 3 alone, run twice,** copies the closed file over `.conf.before-guard`.
  The way back then restores a file that starts no guest. Step 2 catches it only
  if it is repeated too. Use `cp -n`, or stop if the copy exists.
- After step 3, `vms.sh` reports success although no guest comes up, since
  `vm start` returns before bhyve ends. The runbook says that no guest starts, but
  not that the command looks successful.

### N6. Smaller points

- An open `vm console hfs-test0` names the guest, so it blocks a launch and a proof
  until it is closed. `Fence-exercise.md` says so; the runbook here should too, as
  the usual harmless reason for a refusal.
- "Only the boot loader has read the guest's first disk": `bhyveload` opens it for
  writing. It does not touch the data disk.
- The `disktype` step of `Power-cut.md` changes `hfs-test0.conf`. After the
  allowlist is installed, the guard refuses the guest until that is undone.

## The author's points

1. **Timing of the permit: right.** Details in the next section. A second bhyve can
   start in that time if somebody types `vm start` in the same seconds. It names the
   guest all along, so there is no proof while it lives.
2. **The permit made by hand:** it can be forgotten (N2, N5) and, until it is
   removed, used for any number of typed starts. A reboot from inside does not use
   it, because of `on_restart`. It cannot lead to a proof.
3. **A permit left by a killed guard:** no proof is possible while it exists, in any
   form I tried: file, file with text, directory. The one gap is N3. After a restart
   of f3 the helper refuses every older launch anyway. `on_restart` does not cover
   `vm restart`: with a permit left, vm-bhyve runs the guest again. The proof is
   denied then too.
4. **Root on f3 is written** in the spec's section and in the runbook step, not where
   somebody relies on a proof: the "Restart inhibition" row of
   `Takeover/09-v1-authority-and-fence.md` demands more than "a convention to avoid
   `vm start`". One sentence there should name this exception.
5. **The changed helper:** old enrolments are refused, because each one pins the
   helper's digest, and an old helper on f3 gives no accepted answer. Not written
   down: the helper must not be replaced while an operation is open, for the old
   enrolment can then no longer finish it.
6. **N2 of the first review:** I found no start that is missed. `bhyvectl --vm=NAME`
   is not counted, but starts nothing. `vm startall` does not name its guests before
   it starts them; without a permit those starts end. What can block for good is a
   leftover context (N4) or an open console (N6).
7. **The renamed tests check more, not less.** The clone test now wants a refusal for
   eight pairs of places, the look covers seven process tables and a context, and the
   signal test sends 59 signals instead of 4.
8. **The steps for f3:** N4 and N5.

## What "visible" means for these guests

The guests use `loader=bhyveload`, so `bhyveload` makes the vmm context before
bhyve starts. A context therefore does not show that the permit was read. **The
guard does not rely on it.** It waits for a PID, which comes only from a `Running`
row of `vm list`, and vm-bhyve 1.7.5 prints that only for a process with the title
`bhyve: NAME`.

| Moment | `vm list` | Does the guard remove the permit? |
|---|---|---|
| `vm _run`, before the loader | Stopped | no |
| `bhyveload` runs | Bootloader | no |
| bhyve started, permit not yet read, also while its open waits | Stopped or Locked | no |
| bhyve has read the permit and set up the VM | Running (PID) | yes |

In releng/15.1 bhyve reads `-k` while it parses its options and takes the title
near the end of its preparation. This agrees with the measurement reported to me
(FreeBSD 15.1 in a VM): the file is opened before `/dev/vmmctl` and `/dev/vmm/NAME`,
a missing file ends bhyve with status 4, and an existing context then stays.

**After status 4 vm-bhyve destroys the context.** I ran its own `vm::run` loop with
a fake loader, bhyve and `bhyvectl`: status 4, no second run, context and `run.lock`
gone. If the context does stay:

| Who meets it | What happens |
|---|---|
| guard, before a start | refuses, and names the context |
| guard, waiting for its own guest | goes on waiting with both locks |
| fence proof | denied |
| `vm start`, so also `vms.sh` with the guard off | vm-bhyve refuses: "running locally (vmm exists)" |

**The configuration check demands no loader, and need not.** The permit is read
before the VM is opened with either one. With UEFI there would be no early context.

## Checks

| Check | Result |
|---|---|
| my tests for `sshexec`, `-race` | pass; three record N1 to N3 as `KnownGap` |
| `closed` against vm-bhyve's own parser, 600 random configurations | 69 closed; vm-bhyve read exactly the two values in each |
| vm-bhyve's own loop over fakes | seven cases, as described above |
| sources of `bhyve`, `bhyveload` and `sysrc`, releng/15.1 | read; `sysrc` adds a missing newline before it appends |
| `tools/quickset.py` on `8a77b82d` | PASS, 164 s, lint included |
| merge with `main` at `2e254e70` | no conflict |

quickset notes the three renamed tests and wants the merge to say why: they were
the known gaps of the first review, and now demand the refusal.

**Not run:** the full suite, the author's runs, and anything on f3 or FreeBSD. The
FreeBSD measurement is not mine. Still open is one real start of a guest through
vm-bhyve with a permit, and one without; steps 4 and 5 of the runbook show both.
