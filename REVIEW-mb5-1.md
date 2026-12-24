# Review of mb5, slice 5a: the launch guard

Reviewed: `c49601a2` (branch `mb5-launch-guard`) against `main`, merge base
`fe395f39`. Criterion: N2 of REVIEW-lb5.md. Report only; no code was changed.
My tests are on `mb5-review-1-tests` (`c4230b37`).

## Verdict: PASS with conditions

**It can merge as it is, with the guard off.** With `launch_guard=off` the two
scripts do on f3 what they did before, and the new pin covers only that change.

**Before the switch goes to `on`** (slice 5c), N1, N2 and N3 have to be closed.
None blocks the merge: the guard is off, `GUARD` is `none`, and `sshexec.New`
refuses every enrolment, so no attestation can come from it today.

## The questions

| Question | Answer |
|---|---|
| Can it start a VM that is fenced, or about to be? | Not with the installed store. **Yes with another `-store` and `-copy`: N1** |
| Two launches from one grant, then a false attestation? | Two launches yes, a false attestation no. See point 4 |
| A VM outside the allowlist? | No |
| Does an error ever permit? | No case found |
| Is `off` exactly the old `vm start`? | Yes |
| Does the pin cover only the diff of `vms.sh`? | Yes |

## BLOCKING

None.

## NON-BLOCKING

### N1. The guard believes whatever store it is given (condition for `on`)

`hfs-fence launch` takes any `-store` and `-copy`. A copy of both places from
before a fence agrees with itself and has its own locks. Steps, shown with the
real store code by `TestKnownGapAnOldCopyOfTheStoreIsBelieved`:

1. Copy store and tombstone copy.
2. Fence hfs-test0 in the real store. A launch from there is refused.
3. Keep a broker's locks on the real store.
4. Launch with the copies as `-store` and `-copy`: **the fenced guest starts,
   beside the held broker locks.**

On f3 the two copies must also lie on two file systems, belong to root and
contain the helper, as clones of both datasets would. I did not try that on ZFS.
The scripts use the fixed paths, so it takes a path typed by hand.

Fix: the real command accepts only `/var/db/homelabfs-fence` and
`/var/db/homelabfs-fence-copy`, or has no such options. Tests keep the free paths
of `launchguard.Guard`.

### N2. The look before the start does not see a late start (condition for `on`)

`inspect` reads `vm list` but not the process table; only `observe` calls
`processes`. After `vm start`, vm-bhyve's `vm _run NAME` reads its configuration
before it writes `run.lock` and starts bhyve. In that time `vm list` says
`Stopped`. Steps:

1. A guard runs `vm start` and is killed with SIGKILL.
2. A second guard with the same grant, or without a tombstone, looks at once.
3. It sees `Stopped` and starts the guest a second time.

`TestKnownGapTheLookDoesNotSeeALateStart` shows step 3's look with the real
helper. By vm-bhyve's source, the second `_run` destroys an existing vmm context
of that name, so it can cut the first guest off. It is no false attestation: each
`_run` names the guest and denies `no_replacement`.

Fix: the guard refuses while any process but itself names the guest.

### N3. SIGQUIT ends the guard and frees both locks (condition for `on`)

`catching` covers HUP, PIPE, INT and TERM. Ctrl-\ in the terminal sends SIGQUIT,
and Go ends the process. The runbook says "No other signal ends it", and a person
who watches a guard that does not end may well press it. Shown by
`TestKnownGapSIGQUITEndsTheGuard`. Fix: catch SIGQUIT too, and let the runbook
name SIGKILL as the way out, not as the only possible end.

### N4. The way out is not where a person looks first

Only `docs/spec/Fence-store.md` and `docs/lab/Fence-store.md` describe a guard
that waits. `docs/Lab-operations.md` and the window runbooks, which tell a person
to run `start-lab`, do not. The runbook section also lacks two things:

- **Do not start Rocky meanwhile.** `vms.sh start-rocky` takes none of the locks
  and asks only that the guests are `Stopped`. Once Rocky runs, `inspect` refuses,
  so the guard cannot see its guest any more and waits for good.
- The first message comes after 60 looks. That is a minute if they answer, but up
  to about 11 if each runs into its 10 s limit.

Before `on`, add a line to Lab-operations and to the window runbooks.

### N5. Smaller points

- The scan does not know vm-bhyve's short forms: `vm rest NAME` is `vm restart`,
  `vm inst` is `vm install`. I found no use of one in the repository.
- `Fence-store.md`, Limits, says that no run showed `flock` and `lockf` excluding
  each other. That can now name the FreeBSD run of point 5.

## The author's points

1. **No time limit after the start: right.** Any limit would let a broker in
   before a late guest. The price is that the guests, and in a fence window Rocky,
   stay down until a person acts: `fence-host.sh` refuses Rocky's return while the
   `vms.sh` call still runs on f3. That is the safe side, also for Rocky, because
   the guests and Rocky must not run together. The documentation is N4.
2. **Guard killed after `vm start`: the helper's check is enough against a false
   attestation.** I read vm-bhyve 1.7.5 from the FreeBSD package mirror: from
   `vm start NAME` over `vm _run NAME` to bhyve, a process that names the guest
   exists all the time. The real helper denies the replacement for eight such
   command lines, also with `Stopped` and no vmm context. It is not enough against
   a second start: N2.
3. **The scan reads text only: acceptable for this slice.** My own search over
   tools, commands, packages and runbooks found no launch missing from the list.
   What it cannot see is what the list already calls open: typed commands, reboots
   from inside and the start of f3.
4. **One grant, two launches: no false attestation.** The helper refuses to arm or
   stop the second process under the first one's identity, and no observation is
   positive while it runs (`TestOneIdentityStartedTwiceIsNotAttested`).
5. **`flock` against `lockf`: answered by a run reported to me, not by one of
   mine.** FreeBSD 15.1-RELEASE-p8 in a VM: each excludes the other, both get a
   free lock, SIGKILL frees it at once, and a child detached with `daemon -f` does
   not keep it. Still open: the ZFS paths of f3 and the guard binary itself.

## Checks

| Check | Result |
|---|---|
| `test_nfs7_window`, `_chain`, `_r5`, `_r6undo`, in parallel | all pass: 76, 12, 54, 14 tests |
| `vms.sh` without the new block and the renamed calls | byte for byte the old file, digest `c22bafb3…`, the old pin |
| the same for `guest-vm-host.sh` | byte for byte the old file |
| old against new host part of `vms.sh`: 7 actions, 6 host states, failing `vm start`, swap, dash and bash | 840 cases, no difference in calls, output or status |
| one damage at a time to every file and directory of a fenced store and its copy | nothing started |
| guards racing a broker over the real locks, `-race` | 157 starts, 35 refusals; none beside the broker or after its fence |
| other identities, halves, used and older grants, foreign names, hfs-test2 with good host facts | all refused |
| four mutants of the guard | my tests kill three; the author's kill the fourth (shared helper lock) |
| `tools/quickset.py` on `c4230b37` | PASS, 276 s, lint included |
| merge with `main` at `6354a660` | no conflict; `main` did not touch the reviewed files |

Line numbers in shell error messages were left out of the comparison; the new
lines shift them. The first nfs7 attempt failed for want of git history in an
exported copy; the results above are from a full clone.

**Not run:** the full suite, anything on f3, FreeBSD, ZFS or a real vm-bhyve, and
the author's runs. The checksums inside the vm-bhyve package have a format I
could not check, and f3's package revision may differ.

## What holds

- The order of N2: both locks, look, read, `PermitLaunch`, start, and release only
  once a bhyve is visible. Every error before the start refuses, a busy lock
  included.
- The VM UUID comes from the allowlist, and the host facts must equal it.
- Without `-launch`, a VM with a tombstone is never started.

The tests named `KnownGap` record today's behaviour. They fail once N1 to N3 are
fixed and then have to demand the refusal.
