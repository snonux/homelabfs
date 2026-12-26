# Canary plan, part 3: the run kind in the tools (CN3, task rk5)

> **What:** how the lab tools and the lab's lock take a run named `canary-YYYYMMDD-rN`: where its directories lie,
> what each tool does with it, what a canary owes, the defaults taken, and what is left for the driver (CN5).
> **When:** before changing a tool under `tools/lab/` that reads a run name or the lock, and before writing CN5.
> **Sections:** places and tools; What a canary owes; An old checkout; Not done here; Decisions.
> This summary is not normative; the text below decides. The plan itself: [Canary-plan](../Canary-plan.md).


Built in task `rk5`, tested on fake hosts only (`tools/lab/test_canary_kind.py`); nothing of it ran on f3 or Rocky.
A canary is a run named `canary-YYYYMMDD-rN` (N of 1 to 3 digits). For a run named `nfs7-*` every output, call and
written file of these tools is as before: recorded from `main` before the change, compared by the test.

| Place | For the run `canary-20270105-r1` |
|---|---|
| Run directory on f3, the jail's root | `/var/tmp/hfs-nfs7-canary-20270105-r1`: the same rule as a window's, `/var/tmp/hfs-nfs7-RUN`. The dataset of CN2 is mounted **there**, before `nfs7-jail.sh apply`, with mode 0700; `apply` keeps a directory that exists, and the jail's rollback leaves it |
| Kept journals on f3 and on Rocky | `/var/tmp/hfs-nfs7-keep/canary-20270105-r1/` |
| Run directory on Rocky | `/var/tmp/hfs-nfs7-canary-20270105-r1` |
| Evidence on the workstation | `docs/lab/results/20270105-canary-r1/`, with `journal`, and the driver's copy under `reviewed/tools/lab/` |

| Tool | With a canary |
|---|---|
| `nfs7-jail.sh`, `nfs7-client.sh` | every action, as for a window |
| `nfs7-serve.sh`, and `guestgate-f3.sh` on it | every action; `volume-init` writes the configuration with one more key, `"metrics":true` |
| `nfs7-rocky.sh`, and `guestgate-rocky.sh` on the client tool | `prep-net`, `rollback`, `status`, `pin-check`, `lan-check`, `boot-check`. Refused: packages, the LAN pin and the NetworkManager drop-in (they are the window's and stay), and `rollback --packages` |
| `nfs7-net.sh` | `status` only: the canary makes and removes no switch and no card |
| `fence-owed.sh` (the lock `~/.hfs-fence.lock`, `fence-window.sh owed`) | a canary's line is read and written. A driver takes the lock as the gate's `one_lock` does, with the canary's name. A canary, a gate, a window, a fence run and a power cut run keep each other out, while one runs and while one owes its end |
| `nfs7-window.sh` | only `close-line`, for a journal line of a canary that a full disk cut, under the folder's own run name. `guestgate.sh` takes no canary: its driver is CN5 |

## What a canary owes

From the first step in its journal (`intent NAME`, any name but `W0`) until its cleanup writes `undone`, it owes that
cleanup, also between two steps and after a passed one. `owed` then says `OWES CLEANUP RUN` with the command
`bash EVIDENCE/reviewed/tools/lab/canary-window.sh cleanup --run RUN --evidence EVIDENCE --apply`, and no other run starts.
So CN5 writes `undone` last, only after it saw everything gone, and journals nothing after it. A stop of Rocky (F3) is
journaled as the window does (`intent rocky-stopped`, `intent rocky-started`), so `owed` says it.

Settled after the review of `rk5` (its report: branch `rk5-review-1`; its tests: `tools/lab/test_rk5_review.py`):

- **Only `undone` settles a canary (R1).** A window's journal is also settled by a passed `W9` or `undo-w3`, and it
  follows `guest0-started` and `rocky-conf-w0` by themselves. In a canary's journal these are steps like any other.
- **An empty journal (R2).** A journal with no bytes beside a `state.json` that names a step other than `W0` is a debt,
  as a missing one is: a crash of the workstation can leave it. This holds for a window and a gate too.
- **`close-line` takes the folder's own run (R3).** The run of `--run` must be the one that the folder's `plan.json`
  names and that every line of the lock for that folder names. Another name, a plan that cannot be read, and a folder
  that neither names are refused before anything is written: the name decides how the journal is read.
- **A name is one line (R4).** The jail, serve and net tools refuse a run name with any character outside its form
  first, a line end too; `grep` alone would take a name of which one line fits.

## An old checkout

A checkout from before `rk5` (and a reviewed copy made from one) does not know a canary's line in the lock:

- Its gate, window, fence and power cut runs read the line as damaged, say `OWES FINISH ?`, start nothing and leave the
  file as it is. So no run from an old copy starts while a canary's line is in the file. It fails closed.
- Its steps that only undo (a rollback, a cleanup) do get in, as they must. They write the file anew and **drop the
  canary's name and folder from it**. What they keep is the mark that something could not be read, so everything stays
  refused, by old and new checkouts alike. The canary's own cleanup still gets in and names the canary again.
- That mark **stays after the canary's cleanup** (`OWES FINISH ?`), until a person has looked and clears it. So: while a
  canary lives, run no rollback or cleanup from an old checkout unless Rocky is down by that run. CN5's `check` does not
  rely on the lock's line alone: it reads the journals of the canaries it finds itself.

## Not done here

Open for CN5 or later:

- **The keep directories (C3 of the review).** `nfs7-window.sh` W0 judges `/var/tmp/hfs-nfs7-keep` and the run
  directories on f3 and on Rocky by window names. A canary's directory there makes W0 of every later NFS window refuse
  ("not a run name"). It fails closed, but for good. Who takes a canary's keep directories away on both hosts, and
  when, is said in [part 4](04-driver.md#the-keep-directories); `check` of the driver has it as part of B13.
- After a passed cleanup the run directory still holds `bin/`, `bin.sha256`, `serve.journal` and `watchdog.log`. CN2
  destroys only an empty dataset, so CN5 copies these to the evidence and removes them first.

## Decisions

Defaults taken for open points (safest first; a review may change them). They were D12 to D15 of the plan while this
text stood there; the plan's D12 to D18 are CN4's now.

| # | Question | Default |
|---|---|---|
| RK1 | Where the run directory lies (CN2, CN3) | `/var/tmp/hfs-nfs7-RUN` with the canary's name, by the rule the tools have; no second rule |
| RK2 | Which steps of a canary are a debt | every journaled step but `W0`, until `undone`: a step the lock does not know must not read as nothing owed |
| RK3 | What a canary may do on Rocky and to the switch | only what step 1 names; W1's packages, pins and the switch are refused |
| RK4 | The usage line of the tools | unchanged; it names the canary's form only for a name that begins with `canary` |
