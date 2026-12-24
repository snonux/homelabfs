# Review of mb5: the local call (A) and the guard switched on (B)

Reviewed: A = `mb5-local` at `596dfcc0`, merge base with `main` `2d882c4c`;
B = `mb5-5c-on` at `3cf82a9e`, one commit on top. Report only; nothing of the
author's was changed. My tests: `mb5-review-local-tests`, `ddaec16b`, on top of A.
No access to f3; nothing here ran on FreeBSD.

## Verdict

| | Verdict | |
|---|---|---|
| **A** | **PASS with conditions** | It can merge as it is: no command uses `NewLocal`, the guard is off. The conditions are for later (table below) |
| **B** | **BLOCKED** | By one gap in the sheet, B1. The code of B is right. A few lines in the sheet lift it |

The sheet came to the repository with A, so B1 is in A's text too. It does no harm
there, because the window cannot take place yet: f3 has one pool (reported to me).

| Condition | Before |
|---|---|
| B1: the ways back must bring Rocky back | the window, and so the merge of B |
| W1: the sheet says which device the second pool may use, and which never | anybody makes that pool |
| W2: the window keeps other drivers out | the window |
| N1: the broker process passes on no foreign descriptor | a command calls `NewLocal` |

## The questions in short

| Question | Answer |
|---|---|
| 1. Late helper, two helpers, dead broker | No harm found; five attacks |
| 2. From the digest to exec | Another file can run, but only root can put it there, and its answer is refused. Over ssh nothing is compared before the call at all |
| 2. What f3's own host key proves | That this disk holds the enrolled public key. Not that this is f3: see N3 |
| 2. Inherited things | Environment, directory, session: clean. Descriptors: N1 |
| 2. Same command line, same refusals | Yes |
| 3. Order, stops half way, way back | The order is right. The way back forgets Rocky: B1 |
| 3. Production start path | Unchanged: `vm start rocky`, `vm_list`, `rc.conf`. See also "A second pool on a stick" |
| 4. What `GUARD` covers | The guard's five sources and its call. The sheet closes the rest on the day of the window, not afterwards: N4 |
| 5. OFF's scripts look successful | Acceptable for the hours of the window, not for longer: N2 |
| 6. Renamed test | Nothing is checked less |

## BLOCKING (B)

### B1. After a failed window Rocky stays down, and the sheet does not say so

Rocky is stopped in step 1. Only the rows of steps 1 and 12 say how it starts again.

1. Steps 1 to 5 pass. Any check of steps 5 to 11 fails.
2. The person follows "as step 5", or "The whole way back" from 1 to 5. The latter
   ends with OFF's `start-lab` and three **running** lab guests. The sheet is finished.
3. Rocky is still `Stopped`. No line says so.
4. `vms.sh --approved-action start-rocky` now ends with 1, starts nothing and prints
   **no reason**, because the guests are not `Stopped`
   (`test_known_gap_start_rocky_after_the_way_back_says_nothing`).

`fence-window.sh owed` does not help: this window writes no record, so it names nothing.

The same holds for a stop at steps 2 to 4, where the rows say "leave what is there"
or "put the old files back" and nothing about Rocky.

**Fix, in the sheet only:** the way back ends with `stop-lab`, three times `Stopped`,
`/dev/vmm` empty, `start-rocky`, Rocky healthy. And one sentence above the table: "Rocky
is down from step 1 to step 12. Whoever breaks off starts it as the last step: first no
guard waits, no permit is left, all guests are `Stopped`." None of the changes on f3
hinders Rocky's start, so this holds after every step.

## Conditions on the sheet

### W1. One pool: the sheet stops in time, `store-check` does not

I was told that f3 has one pool, no free partition, and one USB stick with the hosts'
encryption keys, which nobody may touch.

- **The sheet stops before any change.** "Before the window, changing nothing on f3"
  says: two pools, "with one there is no window". Install 1 says it again before the
  first `zfs create`. Rocky is not stopped before that.
- **`store-check` cannot be that stop.** It runs after step 2, when Rocky is down and
  the datasets and the key are made. It then refuses one pool.
- **No step takes the stick.** No step makes a pool. The stick is recorded in the
  repository as UFS with a label, mounted read-only at `/keys`; `zpool list` does not
  show it, and `store-check` refuses a copy that is not ZFS.
- **But nothing warns of it either.** The next thing a person will do is to make a
  second pool, and the sheet is silent on how. `store-check` compares the **names** of the pools.
  A pool on the key stick, or one on a file inside `zroot`, passes it
  (`TestKnownGapTheCheckDoesNotSeeWhatThePoolLiesOn`).

Fix: an own step before the window. The pool lies on a **new** device, named by its
serial number; the stick with `/keys` is never written, relabelled or unplugged; no
pool on a file; look twice (`glabel status`, `mount`, `zpool status`) before
`zpool create`, and never use `-f`. After step 2 `zpool status` shows two different disks.

### A second pool on a removable stick

If the stick is missing at a boot, or its pool is not imported, the copy is an empty
or missing directory. Then the guard refuses every launch of the three lab guests
before it starts anything, the broker does not start, no stop and no proof is given, and
`store-check` fails (`TestACopyWithoutItsPoolIsRefused`). Nothing is lost. When the pool
is imported again everything goes on; whether FreeBSD does that by itself after a
replug I do not know, so the sheet should name `zpool import`. If the stick is **pulled
out while in use**, it is worse. With the default `failmode=wait` I expect ZFS to hold
every access to that pool: a guard would hang, with the helper's lock in its hand and
deaf to `kill -9`, so also the helper answers nothing until the stick is back or f3 restarts.
Commands that list all pools can hang too, and with them the replication to f2, and
perhaps a clean shutdown of f3. **Rocky's normal start is not affected as far as I can
read:** `vms.sh start-rocky` and f3's own `vm_list` use neither guard, store nor copy,
and vm-bhyve 1.7.5 asks only `mount` for its dataset, no `zfs` or `zpool` command, when it starts a guest.
The keys that f3 loads at boot are on the other stick, which is mounted by its label, so
a second stick does not change its name. This paragraph is from sources and
recorded facts; none of it was tried. A fixed small disk is better than a stick. Try the
missing stick at a boot before Rocky depends on that boot.

### W2. The window takes no lock, and `vc5-zc5-lock` changes what "nothing owed" means

`vc5-zc5-lock` (`14a18967`) merges with B and with `main` without a conflict in the
text. In meaning there are four:

1. The window calls `vms.sh` by hand. `vms.sh` takes no lock on that branch either, so an NFS7
   window, a guest gate or a power cut run is **not refused** while this window is open.
   Between two steps with all guests stopped (4, 9, 11) it could start Rocky, or hfs-test0.
2. `owed` says "nothing" while this window holds Rocky down. The sheet uses `owed`
   once, before the window, and then nothing.
3. On that branch no tool starts a Rocky that it did not stop itself: "a person decides who starts
   it". After a broken window that person has only this sheet: B1.
4. NFS7, fence, guest and power cut plans pin `vms.sh` by its hash. A plan made before the merge of
   B no longer fits after it. Merge B only while no plan is open, as that branch asks
   for its own files too.

Fix: hold the lock in a second terminal during the whole window
(`flock -n ~/.hfs-fence.lock` around a shell), and say in the sheet that no plan is open.
An NFS7 window and a guest gate respect that lock only once `vc5-zc5-lock` is on `main`.

## NON-BLOCKING

### N1. An inherited descriptor lives as long as the guest (condition for the first caller)

sshd closes all descriptors before the forced command. The local call does not: a
descriptor that the broker got from its own parent without close-on-exec goes to the helper,
to `daemon` and to the supervisor, which runs until the guest ends. If it carries a lock
(`flock`, `lockf`), that lock outlives the broker
(`TestKnownGapTheSupervisorKeepsAnInheritedLock`, with a stand-in for `daemon`, so on
FreeBSD it is expected, not seen). `vc5-zc5-lock` closes the same kind of hole in the window
scripts. The broker's own files are not affected: Go opens them close-on-exec.
Fix: the broker process sets close-on-exec on every descriptor above 2 when it starts.

### N2. OFF's scripts look successful (question 5)

With closed configurations `start-lab` and `start-guest0` of OFF end with 0 and
without a word while no guest runs (`test_known_gap_off_looks_successful_with_closed_guests`).
It is safe: nothing runs, and the drivers wait for the guest's ssh and then
fail. For one window it is acceptable, for the sheet says it twice. It is not for
longer, and it can last: a window that stops at step 8 for a week, or any old checkout
or copied plan **after** the merge. Better: `off` refuses with one line when the guest's configuration has the
`bhyve_options` line and no permit file is there. Step 5 has its permits and still works. This
changes the switch's lines, so `GUARD` and the pin of `vms.sh` too: do it before B is rebased.

### N3. What the host key proves

It proves that the enrolled public key is in a file on this disk. It is no secret: whoever
boots a copy of f3's disk, or copies the file, passes. Over ssh the host had to
prove that it has the private key. The harm is small, because the helper still
compares boot id, pid, start time, UUID and the configuration's digest, and a copy of f3
has another boot id. So the check finds a mix-up, not an attacker. The comment
"in place of ssh's host key check" should say that.

### N4. After the window nobody compares the installed programs

`GUARD` covers `launchguard/*.go`, `launch.go` and the call in `vms.sh`. It does not
cover the packages below them (`filestore`, `fencebroker`, `codec`), the Go version, or
which `hfs-fence` lies on f3. The spec says so, and step 3 compares the file once. Later
nothing does: neither `store-check` nor the guard. Two things follow:

- A second attempt "begins at step 4", with the programs of the first one. That is right only for the **same** ON.
  If ON was rebased and its helper changed, the installed one no longer fits, and the installer says
  `is there: stop`. Step 6 finds it, but no text says how to replace the programs.
- After the merge every edit in those five files, also of a comment, needs a new `GUARD`, helper and
  enrolment. The same text is missing for that.

Fix: a short section "Replace the programs" (no open operation, guests stopped, digests
before and after), and `store-check` prints both digests.

### N5. A restart of f3 in the middle

f3 then starts Rocky by itself (`vm_list`) and the guests stay down. That is safe, but
permits of step 5 are files on the disk and survive it. One line: after a restart look for
permits first, then begin again at step 1.

## What holds

**The late helper** (real helper over the stand-in host, broker as an own process):

| Attack | Result |
|---|---|
| Broker killed between the recorded attempt and `vm stop` | one whole stop; the lock is free; the next broker proves the exit |
| Broker killed in the middle of `arm` | the next `arm` finds it done |
| Broker killed while the helper waits for the lock | the helper's first line meets a closed pipe, before the verb: nothing is stopped |
| A late stop gets the lock after the guest was started anew | refused, no stop, no proof |
| A late stop and the next attempt | in order; one stop |

A late stop can still hit the **same** launch after the broker gave up. That is the stop
that was asked for, and ssh does the same.

**From digest to exec.** The path is opened three times: for the digest, by `/bin/sh`, and
again after the wait for the lock. A file exchanged in between runs, and its
answer is refused (`TestAHelperReplacedDuringTheCallIsNoAnswer`). Directories above it are checked
by the helper, so after the start. Only root can write there, and the runbook forbids replacing it
while an operation is open.

**Same as ssh.** One argument, the same client, digest, token and time limits. A child runs the host
tests again over the local call; I compared its list with all tests: those left out do not
use the host helper by that way, or test ssh or the guard itself. Go passes on ignored `HUP` and `INT` only;
the helper sets its own `PATH`, `umask` and locale.

**The order of the window.** The store exists before the programs, the programs before the closed
files, these before the enrolment that pins them. Permits by hand exist only in step 5, before any proof can. Step
11 shows that the guard left nothing open. At every stop between the steps the worst is
a guest that does not start.

**The value of B.** I computed `GUARD` (`450bcf79…`) and the pin of `vms.sh`
(`01cd89e0…`) with an own program: both are right. In the scripts B changes only the switch and its comment.
`start-rocky` runs the same one command with the guard off and on.

**The renamed test.** `TestTheSwitchIsEverywhereTheSame` wants what the old one wanted while
`guardIsOn` is false: `off` in every script and `GUARD=none`. It adds: exactly one `GUARD` line, the right digest, and no open
path once it is on. What B gives up is honest but weaker: `closedOnF3` is a statement about f3
that no test can see; only steps 4, 8 and 11 show it.

**The conditions of the last review** (N1 to N3): `observe` looks at the configuration and at the permit
before the processes, and `arm` and `stop` refuse a left permit.

## Checks

| Check | Result |
|---|---|
| My 7 tests in `sshexec` with `-race`, three times | pass |
| My 2 tests in `filestore`, 3 in `tools/lab` | pass |
| `python3 tools/quickset.py` on `ddaec16b` | PASS, 487 s, lint included; it notes the renamed test |
| B + `main` (`074c8d2e`) + `vc5-zc5-lock` merged in a scratch clone | no conflict |
| Lab script tests on that merge | 9 of 11 files pass: `vms_sh`, `fence_window`, `fence_owed`, `prepared_lab_preflight`, `vc5_zc5_review`, `nfs7_window`, `guest_vm`, `power_cut`, `guestgate_rehearse`; also the Go package `launchguard`. **Not finished:** `nfs7_way_out` and `guestgate_runner` reached my limit of 25 minutes with four files at once; no failure was printed until then |

Four tests hold today's gaps (`TestKnownGap…`, `test_known_gap_…`). They fail when a gap
is closed; then turn them round.

Not run: the full suite, anything on f3 or on FreeBSD, the author's own runs.
