# Start here: HomelabFS in the cloud

> **Summary (not normative; the text below decides).** What: how a new
> environment, first of all Claude in the cloud, takes over HomelabFS from this
> repository alone. When: at the start of the first session, and when a machine
> is set up. Sections: Start prompt, First session, What changed on 2026-12-27,
> Checks, Test VMs, What only Paul's lab can do, What stayed on Paul's laptop,
> Working rules.

Since 2026-12-27 this repository is the only source: code, specs, open tasks
([TODO.md](../TODO.md)) and state ([Handoff state](Handoff-state.md)). Nobody
else pushes to `main` any more. Nothing on Paul's laptop or in his lab is needed
to go on.

## Start prompt

Paul can paste this into a new session:

> Take over the project HomelabFS in this repository and complete it. Read
> `AGENTS.md`, then `docs/Cloud-handoff.md`, `docs/Handoff-state.md` and the top
> of `TODO.md`. Run `tools/cloud/setup.sh`, then the full suite once on `main`
> and repair what is red. Then work on milestone M1 of `TODO.md` first. Do not
> ask me for approvals or design decisions: take the safest default and record
> it. Report in plain words when a milestone is reached or something only I can
> do blocks you.

## First session

1. `tools/cloud/setup.sh` installs the tools the tests look for and says what the
   machine cannot do (KVM, user namespaces, FUSE). A missing tool makes tests
   skip, and a skip looks green.
2. `tools/cloud/suite.sh` on `main`. The last commit with a green full suite and
   the merges after it are in [Handoff state](Handoff-state.md): the last merges
   went in with small tests only, as Paul asked for a quick handover. Repair red
   tests before new work.
3. Work on `TODO.md` from the top.

## What changed on 2026-12-27

- The task database `ask` is no longer used. Where a document says `ask info ID`
  or "on the task", it now means the task's entry in `TODO.md` and its notes in
  `docs/todo-notes/ID.md`. Close a task by moving its entry to "Done" at the end
  of `TODO.md`, with the date and the commit.
- The EC2 test machine is deleted. Scripts called `hfsb`, `hfsb-push`,
  `fullsuite.sh` or "on EC2" in older notes are replaced by `tools/cloud/`.
- The branches are cleaned up. The ones worth keeping are listed in
  [Handoff state](Handoff-state.md); every other one is in the history of
  `archive/branches-20261227`. `docs/todo-notes/branches.md` says how to read a
  report that an old note names, such as "REVIEW-cc5.md on cc5-review-1".
- Claude may start VMs in its own environment, Linux and FreeBSD, to test (Paul,
  2026-12-27). That is not the lab, so the lab's rules on windows do not apply
  to them.

## Checks

| When | Command | Time on 32 cores |
|---|---|---|
| Before each merge to `main` | `tools/cloud/premerge.sh` and `tools/cloud/revdeps.sh`, on exactly the commit that is pushed | 4 min |
| After every ten merges, and at the end | `tools/cloud/suite.sh` | 45 min |
| One large package | `tools/cloud/parts.sh internal/normalnode 8 -race` | - |
| Only the lab tools' tests | `tools/cloud/labtests.sh [MODULE]` | 20 min |

Point `TMPDIR` at a folder in memory (tmpfs, 10 GB or more). On a slow or busy
disk tests with a time limit fail: `TestReviewSmallDiskKeepsTheFloor` did on
2026-12-27 on a laptop's disk, with "not full after 109 writes", and passed in
memory; that limit of 60 s is ten minutes since then. A machine with fewer cores takes accordingly longer; `WIDTH` and `JOBS` set how
much runs at once, `LIMIT` how many seconds a part of the mount tests may take, `PART_LIMIT` how long a part of a large package may (a Go duration such as `6h`; without it 60m, below 16 CPUs 6h); 61 GB of memory was enough for 32 cores. Tests
that depend on time can fail under load: repeat such a test alone, on `main` and
on the branch, before you blame either. No test is deleted or weakened.
Rules and reasons: [Test automation](Test-automation.md), "Which tests run when".

## Test VMs

`tools/cloud/vm.sh` makes throwaway VMs from the vendors' images, without root:

```sh
tools/cloud/vm.sh make freebsd n0 2401 && tools/cloud/vm.sh start n0
tools/cloud/vm.sh make rocky r0 2404 && tools/cloud/vm.sh start r0
tools/cloud/vm.sh ssh n0 'zpool list'
```

- FreeBSD 15.1 with root on ZFS stands for a storage host. Its second disk has
  the pool `hfsdata0`, as in the lab guests. Rocky 9 stands for a Kubernetes
  worker and mounts a volume over NFS.
- All VMs share a private wire. A VM's address on it is `10.77.0.X`, X = port
  modulo 200, plus 10. Three FreeBSD VMs and one Rocky VM are the whole planned
  deployment in small (2 GB each).
- `vm.sh cut NAME` is a power cut. The second disk uses the host's cache, so a
  cut of QEMU proves what the guest flushed, not what a real disk keeps.
- Without `/dev/kvm` everything still works, but slowly. Timing results do not
  count then, and the lab scripts' own limits can run out (measured in
  [Canary rehearsal](lab/Canary-rehearsal.md), "The two VMs").
- `tools/cloud/csi_vms.py` makes two FreeBSD hosts and two Rocky workers with k3s and runs the
  [CSI cases](design/Canary-plan/10-csi-cases.md) on them. Without KVM: 20 minutes to install, 80 to run (4 CPUs, 2026-12-29).
- `tools/cloud/three-nodes.sh` is milestone M1 in VMs: it makes and starts what is
  missing of `n0`, `n1`, `n2` (FreeBSD) and `r0` (Rocky, the client) and runs
  `TestLabNFSThreeVMs`, `TestLabMountThreeVMs` ([a kernel mount](design/Lab-mount.md)) and
  `TestSnapshotThreeVMs` ([S01](lab/results/20261229-snapshot-s01-vm/README.md))
  on them. The etcd runs in the test, on this machine. Without KVM
  the first start of the four took 10 minutes on 4 CPUs and each test 2 to 3 minutes
  (2026-12-27).
- `tools/cloud/canary.sh` runs the canary exercises of `hfs-lab` there ([page](Canary-exercises.md)).
- `tools/cloud/takeover.sh` starts the same `n0` to `n2` under a fence host and proves a
  takeover: A dies under load, C goes on with B (`TestLabTakeoverThreeVMs`), and six more, also cold starts.
- `tools/cloud/transactions.sh` starts them the same way and runs the transaction cases beside two mounts of `r0` (task u15).
- `tools/cloud/rows.sh` runs [failure rows](lab/Native-suite.md#8-rows-in-vms) on them with clients that write (task 205).
- FreeBSD programs: `GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go build ./cmd/homelabfs`.

## What only Paul's lab can do

Not reachable from the cloud, and production runs there: hosts f0 to f3 (FreeBSD,
bhyve) and the Rocky VMs. Tasks marked **lab** in `TODO.md` need it for their
last step. Do everything before that step in VMs, say in the result that it was
VMs, and leave the lab step open. It runs later, outside of the cloud, by the
[runbooks](lab/Runbooks.md) (Paul, 2026-12-31): keep yours exact when you change what it runs. The canary's
24-hour run comes at the very end, when all code is complete, and only Paul
starts it.

## What stayed on Paul's laptop

Raw evidence of lab runs (with names and addresses), the two VM pairs of the old
canary rehearsal, and the lab's ssh keys. The scrubbed evidence is in
`docs/lab/results/`. The task notes were exported without session numbers and
local paths; a path that a note still names (`~/tmp/…`) is on the laptop and not
needed.

## Working rules

Beyond `AGENTS.md`:

- **Order:** what makes a milestone visible goes before rare failure cases of a
  feature that no client can use yet. Write such a case down on its task, with
  "before the key may be on", and go on (Paul, 2026-12-27: progress was too slow).
- **Review:** a change that acknowledges, orders or stores writes, fences a node,
  concerns security or judges evidence gets a second agent that did not write it.
  It attacks the change by itself, does not repeat the author's runs, puts its
  tests on its own branch, and answers PASS, PASS with conditions, or BLOCK.
- **Code:** update comments with the code, with the reason. Split a function that
  reaches 50 lines into several of about 30. Keep `main.go` small.
- **Merges:** `git merge --no-ff` onto `origin/main`, one at a time. New features
  stay off by default.
- **NFS mounts in tests** only inside `unshare -m` or a VM, with a watchdog: a
  hung mount once froze a session for 47 minutes.
- **The repository is public.** No key, password, token, email address, home
  path or evidence that was not scrubbed (`tools/lab/evidence_scrub.py`).
