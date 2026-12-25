# Canary plan, part 4: the driver (CN5, task tk5)

> **What:** `tools/lab/canary-window.sh`, the canary's driver on the workstation: what `plan`, `check` and `status` do,
> how each point B1 to B13 is read, who removes a canary's keep directories, the defaults taken, what is not checked.
> **When:** before running or changing the driver, before writing `prepare` and `cleanup`, before the first canary.
> **Sections:** State; Actions; The points of check; Calls to a host; The keep directories; Decisions; Not checked.
> This summary is not normative; the text below decides. The plan itself: [Canary-plan](../Canary-plan.md).

## State

2026-12-25: written and tested off the lab are `plan`, `check` and `status`, the part that changes nothing on a host.
**`prepare` and `cleanup` are not written**: their place is kept, they refuse and send nothing; they come after the
reviews of `rk5` and `qk5`. Nothing of the driver ran on f3 or Rocky. Every answer of a host in its tests is played,
except the dataset tool, which runs on its model.

The driver sources `guestgate.sh` and uses its functions (bounded calls, the reviewed copy, the reads of f3 and
Rocky), and through it `nfs7-window.sh` and `fence-owed.sh`. It has no step that stops or starts a VM.

## Actions

| Action | Does |
|---|---|
| `plan --run RUN --bin HOMELABFS --suite RECORD [--apply]` | Without `--apply`: prints what it would record, writes nothing, ends with `RESULT DRY RUN plan: nothing was written` and status 3. With it: copies every tool, the pinned host key file, the program and the record into the evidence directory (`docs/lab/results/YYYYMMDD-canary-rN`), writes `plan.json` with one SHA-256 each and the values of [`canary-values.json`](../../lab/canary-values.json), and `plan.sha256`. A run has one plan. It contacts no host |
| `check --run RUN` | Reads B1 to B13, says each as `Bn true` or `Bn NOT TRUE` with its reasons, and ends with `PASS check` (0) only if all 13 are true, else `STOP check` (1). It writes its reads into a new folder `check-TIME-PID` of the evidence directory and nothing else, anywhere |
| `status --run RUN` | The lock, the last lines of the journal, what the journal owes, whether Rocky has a mount from the server, what `canary-dataset.sh verify` says. It judges nothing and ends with 0 |
| `prepare`, `cleanup` | Refused: `not written yet` (2) |

Every action but `plan` runs from the copy that `plan` made, and first compares `plan.json`, each tool, the program
and the record with the plan's hashes. A tool is compared again when it is sent. `check` and `status` take no `--apply`.

## The points of check

A point that cannot be read is not true. Each point is read whatever the one before gave.

| Point | Read from | True when |
|---|---|---|
| B1 | `20261223-nfs7-r8` below `docs/lab/results` of the checkout that made the plan | `state.json` has W6 to W9 `passed`, and its journal owes nothing |
| B2 | `20261223-guest-gate-r9` | `guestgate_eval.py evaluate` (the plan's copy) says PASS |
| B3 | `20261224-power-cut-r5/judge-r4-r5.txt`, the judge's verdict over r4 and r5 together, and each run's `verdict.txt` | each of the three files has the SHA-256 that the driver holds; the joint verdict ends with `PASS all` and names both runs. The judge is not run again |
| B4 | the record given to `plan --suite` | its lines `commit:`, `command:` and `result:` name `HOMELABFS_COMMIT`, `FULL_SUITE_COMMAND` and `PASS`, each once |
| B5 | the plan's copy of the program | its SHA-256 is `HOMELABFS_SHA256`, and its build information names `HOMELABFS_COMMIT`, unmodified |
| B6 | the folder `SMOKE_GATE` below `docs/lab/results` | its plan is whole and names this program; `guestgate_eval.py next` says `DONE PASS` for G1, G3 and G8 |
| B7 | `20261224-truncate-wait-vm/about.txt` | it has the line `Result: under 1 s in all ...` |
| B8 | the lock, before and after the reads of the hosts; `owing` of `fence-owed.sh`; **the journal of every canary, NFS window and guest gate** in the results folder, beside this run's folder and in the folders that the lock names | the lock file is there, is free, and holds after the reads what it held before; the reads began at most 600 s ago; no run is named as owing; no other canary's journal has a step without `undone`; no folder is a canary's without a known run; no window's or gate's journal is open |
| B9 | f3's first read; `rocky-iormesh-check.sh` | Rocky runs, the three guests, `freebsd` and every other VM are stopped, vmm holds only Rocky; the check ends with `iormesh-check: clean` |
| B10 | f3's first read | swap used is 0; available memory plus Rocky's 12 GiB is at least 13 GiB |
| B11 | `canary-dataset.sh create --run RUN` as a dry run | status 0, last line `RESULT DRY RUN create: nothing was done`, no `FAIL` or `REFUSED` line |
| B12 | `nfs7-net.sh status`; `nfs7-rocky.sh lan-check --with-nic` and `status` | `switch hfsnfs: present`; `PASS lan-check` with a `network1:` line; an `nfs-utils-N` line |
| B13 | both reads of f3; Rocky's `pin-check`, `left` and a list of `/var/tmp` | each read came to its last line and no command in it failed; no `nfs-serve` process, nothing on port 32049, no jail `hfsnfs7`, no epair, no changing `zfs` command still running; no mount, connection, table or holder on Rocky; nothing of a canary in `/var/tmp` of either host; this run's own journal has no step |

**The zrepl line.** If the dry run of B11 says that a zrepl job selects the dataset, or that the file cannot be read
with certainty, `check` prints the line that a person adds on f3, `"zroot/hfs-canary<": false`, and where
([part 1](01-dataset-tool.md#the-exclusion-on-f3-before-the-first-apply-l1)). The driver never changes that file.

**B3 (C4 of the review of `tk5`).** The joint verdict was made on 2026-12-25 in `docs/lab/results` by
`../../../tools/lab/power-cut-window.sh judge 20261224-power-cut-r4 20261224-power-cut-r5` (status 0, the same bytes
with `--trim`), and is kept beside r5's evidence. A sum of the lines of two verdicts would also pass for two builds,
for a verdict that was cut, and for one run twice. A new power cut run means a new joint verdict and new hashes in the
driver. What B3 does not say: the cut build was `7e4e20a7`, not the canary's; `main` changed the storage since (`el5`).

**The journals (the review of `rk5`).** An old checkout's undo can drop a canary's line from the lock
([part 3](03-run-kind.md#an-old-checkout)). So B8 does not rely on the lock: every folder that is a canary's by its
name (`YYYYMMDD-canary-rN`) or by the run in its `plan.json` is read with the canary's rule, where only `undone`
settles. A folder that cannot be listed is not true.

**More of B8 (C2 of the review of `tk5`).**

- No lock file is not true: nothing says which runs there were. A person looks for runs in other checkouts and on the
  hosts and then writes the line `no run yet` into `~/.hfs-fence.lock`.
- A folder whose name goes on after `-canary-rN` (`...-r1-failed`), or that holds the driver's copy
  (`reviewed/tools/lab/canary-window.sh`), is a canary's. If neither its name nor its `plan.json` says its run, it is
  not true until it has its name back.
- The journals of NFS windows and guest gates are read too, by the lock's rule. Three are open by today's rule and
  ended before it: `20261218-nfs7-r3`, `20261218-nfs7-r5`, `20261223-guest-gate-r9`. Each is taken as settled by its
  folder's name and the SHA-256 of its journal, held in the driver, and by nothing else. A canary in another checkout
  whose line the lock lost is not found this way; its keep directory on a host shows it (B13), once its first step ran.
- `check` holds no lock: a read must not keep another driver out. So it reads the lock before the first read of a
  host and compares it after the last; each read notes its begin and end in `reads.log`. A changed lock, or more than
  600 s (`CANARY_READS_S`, which can only be lowered) from the first read to the verdict, is not true: run `check` again.

## Calls to a host

Each call has the driver's own time limit, `CANARY_CALL_S` (180 s; each call inside `canary-dataset.sh` ends after
60 s). A call that the limit ended is **not known**: what it found, and whether it still runs on the host, is not
known. It is never said as failed or done, it is not tried again, and its points are not true. A call that ssh itself
could not make or lost (status 255) is tried three times. What a tool answered stands and is not asked again. B13 also
looks for a changing `zfs` command that an earlier call left running on f3.

**A read counts only with its own last line (C1 of the review of `tk5`).** A text that loses its end on the way to
the host's shell runs its first lines, or none, and ends with 0. So: `pin-check` must end with `RESULT NOT PINNED`,
`left` with `LEFT END`, `lan-check` has its `PASS` line, the iormesh check ends with `iormesh-check: clean`, the dry
run of the dataset with its `RESULT` line, and the driver's own three texts with `== end`. The first read of f3 is
the driver's own text with the sections of the window's snapshot: `vm list`, `swapinfo`, `sysctl`, `ps` and `sockstat`
leave a line `FAILED` when they fail, and that is **not known**, never "nothing runs". `nfs7-net.sh status` and
`nfs7-rocky.sh status` have no last line of their own; their points need a line that only a whole answer has
(`switch hfsnfs: present`, `nfs-utils-N`). `status` says `not known` for a `pin-check` without its last line.

## The keep directories

A canary has, on f3 and on Rocky, a keep directory `/var/tmp/hfs-nfs7-keep/RUN` (the tools' journals) and a run
directory `/var/tmp/hfs-nfs7-RUN`. W0 of every later NFS window refuses while one is there
([part 3](03-run-kind.md#not-done-here), C3 of the review of `rk5`). Who takes them away:

- **After a canary that passed its cleanup: the canary's own `cleanup`**, on both hosts, as its last change and before
  it writes `undone`: it copies the journals into the evidence directory, compares the copies, removes the two keep
  directories and Rocky's run directory, and f3's run directory goes with the dataset (`canary-dataset.sh destroy`).
  `cleanup` is not written yet; this is what it must do.
- **After a failed canary: a person**, after looking. The tools remove nothing of a failed run: the volume, its
  dataset and the journals stay. The person removes the directories on both hosts when the finding is written, and
  before the next NFS window or canary.
- **Until then nothing else starts:** B13 of `check` is not true while a run directory or a keep directory of any
  canary, this run's included, or the marker of a pin is in `/var/tmp` of f3 or Rocky, and it names the directory and
  who removes it. A finished window's directories stay, as its W0 accepts them.

## Decisions

Defaults taken for open points (safest first; a review may change them).

| # | Question | Default |
|---|---|---|
| T1 | `plan` and a dry run | `plan` writes only with `--apply`; without it, status 3. It refuses no program: B4 to B6 are `check`'s |
| T2 | Where B4 to B6 get their values | `docs/lab/canary-values.json`, four values, all unset in the repository: so no canary passes `check` before a review set them |
| T3 | The record of the full suite (B4) | a text file with `commit:`, `command:`, `result:`; no such record had a fixed form |
| T4 | B6, "if the daemon changed since r9" | not asked: G1, G3 and G8 must have passed with exactly this program, always |
| T5 | Which journals `check` reads itself | the canaries', the windows' and the gates'. The committed journals of r3, r5 and r9 end without the later rule: accepted by folder name and SHA-256 |
| T6 | A read that ssh lost | tried three times, as the gate's reads; a tool's answer and a cut call are not tried again |
| T7 | The evidence of B1 to B3 and B7 | fixed names in the driver, read below the checkout that made the plan; a later run of one of them is a change of the driver |
| T8 | `check` after `prepare` | not true (B13, this run's own journal): `check` is for before `prepare`, `status` for after |

## Not checked

- Nothing ran on f3 or Rocky. The answers of `nfs7-net.sh status`, `nfs7-rocky.sh status` and `lan-check`, `pin-check`,
  `left`, `rocky-iormesh-check.sh` and both lists of `/var/tmp` are played in the tests, written from the tools' code.
- `check` does not run the judge; the joint verdict of B3 was made once, off the lab, from the committed evidence.
- What `ps -o rss=` shows for Rocky's bhyve on f3, and the real answers of `left` and of both lists of `/var/tmp`:
  first seen in the one real `check` (C8).
- B11 ran on the model of ZFS only (`canary_zfsmodel.py`), as the dataset tool's own tests.
- The test of a results folder that cannot be listed is skipped when the tests run as root, as they did here.
- A call that hangs past its `SIGKILL` (a suspended pool) was not played; B13's look for a running `zfs` is one line of `ps`.
- `prepare` and `cleanup`, and so the removal of the keep directories, are text only.
