# HomelabFS agent handoff

Current scope: implement and validate HomelabFS using disposable lab and canary
volumes only. Do not migrate production workloads, copy production data into
canaries, retire NFS, or change production PVs/consumers. Production migration
and NFS retirement belong to a separate future project. Existing workload
patterns are compatibility examples, not a migration checklist.

HomelabFS is past the concept phase: the single-node local core is implemented;
the distributed core is partly wired, off by default, and not proven on the lab.
On 2026-12-17 Paul moved the guest path from 9p to a local NFS mount: follow
`docs/NFS-guest-path.md`. The retained-9p bridge and zq3 are removed
(tag `last-9p`). The Go FUSE code under
`tools/poc/` is a loopback compatibility probe, not a distributed filesystem.

**Since 2026-12-27 the project is worked on from this repository alone, in a cloud
environment** (Paul). Start with `docs/Cloud-handoff.md`; the open tasks are in
`TODO.md`, milestone M1 first. There:
- Claude may start VMs in its own environment, Linux and FreeBSD, to test
  (`tools/cloud/vm.sh`). They are not the lab; the lab rules below do not limit them.
- The lab (f0 to f3, Rocky) cannot be reached and is not needed: here VMs only (Paul,
  2026-12-31). The tests on real hosts run later, elsewhere, by
  `docs/lab/Runbooks.md`. Its rules below stay binding for whoever has access.
- "On the task" in this file and in the docs means the task's entry in `TODO.md`
  and its notes in `docs/todo-notes/`. The `ask` task database is no longer used.
- Tests run by `tools/cloud/`. The EC2 machine and its scripts are gone.
- The repository is public: no secret, email address, home path or raw evidence.

Before working on the lab, read `docs/lab/Runbooks.md` first, then `docs/Lab-operations.md` and
`docs/Test-automation.md`. Use the user's f3s skill for infrastructure details.

- **f3 carries production since 2026-12-25:** the k3s node `r2` (12 GiB of f3's
  16, starts by itself) and a Garage node; f2 is out with a hardware defect. No
  lab step on f3 (no guest, no Rocky, no setting) until Paul has decided how lab
  work goes on. Never stop `r2`. After that too: `vm list` before every step.
  Off f3 (VMs, cloud) work goes on.
- f3 hosts three FreeBSD guests, `hfs-test0` through `hfs-test2`, each 2 GiB.
  FUSE runs **inside each guest**, backed by that guest's own ZFS pool.
- History: the independent Rocky/9p probe used host FUSE on f3. Do not conflate it with
  native three-guest tests or add 9p to the native integration matrix.
- Inspect actual VM state; recorded state is historical. Never run the three
  guests alongside the 12 GiB Rocky VM on this approximately 16 GiB host.
- **No GOs or approvals needed.** Paul's standing approval of 2026-12-13: "you
  never ever need my GOs and approvals to start on the tasks". It replaces the
  earlier per-run "typed GO" process. Agents do not ask before:
  - starting or finishing any task;
  - running a lab run once its fill has passed
    review;
  - opening disruptive lab VM windows;
  - cleanly rebooting Rocky onto a new stock kernel (a dnf kernel split);
  - copying the operator key;
  - design, spec and owner decisions (G-items, spec ambiguities). Paul,
    2026-12-15: "from now on dont ask me anymore and always assume the
    default". Take the safest sensible default (fail closed, smallest
    scope, defer the feature), record it on the task and in the spec or
    report, and proceed. Do not park a task on such a question.

  Record each such decision on the task and report what was done. "Needs
  Paul's approval" or "needs human" wording left in older task text and
  annotations is history, not a gate. The standing approval does not lift the
  hard rules in this file. Those rules are limits, not approvals, and stay
  binding:
  - no production data, PVs, consumers or production NFS (a lab-only NFS export
    of a disposable HomelabFS volume is allowed; Paul, 2026-12-17);
  - never force-kill Rocky;
  - never run the three guests with Rocky;
  - no lab step on f3 while it carries production, until Paul has decided how lab
    work goes on (since 2026-12-25); never stop, start or change `r2`. If a Rocky
    that runs harms `r2`: tell Paul, and only with his word stop Rocky cleanly by
    `vms.sh --approved-action stop-rocky-stay-down`;
  - never touch the received sink or iormesh resources;
  - never read release tokens or key material;
  - preserve failed resources;
  - run only reviewed fills.
- Existing preparation is complete: do not rerun the creation script or
  overwrite VM disks. Use scripts under `tools/lab/` for lab operations.
- Pin guest SSH host keys using `docs/lab/f3-known_hosts`; access via f3.
- Keep tests bounded to disposable run-owned directories. Collect evidence,
  unmount normally, and preserve failed resources for inspection. Never
  force-kill Rocky or delete production data to make a test pass.
- Initial results and setup limitations: `docs/Lab-operations.md`.
  The distributed core (replication, commit, fencing, failover) is only partly
  wired, off by default, and has never run on the lab.

Follow `docs/Direction.md` (2026-12-17): the NFS guest path and the distributed
core are worked on side by side; 9p, the custom kernel and zq3 are removed; new
wiring stays off by default; measure progress by the furthest NFS gate passed
and by the parts that run in the real daemon.

Tests: a quick set per change, the full suite per ten merges (Paul, 2026-12-23;
details in `docs/Test-automation.md`, "Which tests run when"). It overrides
older test instructions in tasks and prompts:
- Every change brings small isolated tests that cover it. After a change and
  before its merge run those and the quick set, at most 5 minutes together;
  not the whole suite.
  This includes storage-critical changes; those keep their independent review.
- Review: the reviewer's own attacks; do not repeat the author's runs.
- Batch the runs (Paul, 2026-12-27): about one test run for ten changes. Until then
  only the new tests of a change; the quick set runs once over the whole batch.
- After every 10 merges: the full race suite once. Collect all failures, fix them
  together, find the cause with `git bisect --first-parent`.
  While it runs, go on with the next changes in separate branches; merges to
  `main` wait for its result.
- Before a lab window and at the end of the project: the full suite on exactly
  that commit; it must pass.
- Heavy runs do not belong on Paul's laptop. No test is deleted or weakened.

Documentation is read by progressive disclosure (Paul, 2026-12-17, tasks
r55/s55):
- Start from `README.md` and `docs/Index.md` and load only the parts a task
  needs. Never read a large document whole when a section will do.
- `README.md` stays a lean index: at most 150 lines and 12 KiB. Change its
  status paragraph only when a milestone or a user-visible fact changes, and
  then by replacing text, never by appending. Task detail goes into the task,
  the commit and the topic's own doc; lab runs go into `docs/lab/results`;
  progress lives in `docs/Progress-report.md`; update it when a milestone is reached.
  `docs/status-log/` is frozen history.
- A new Markdown file gets one line in `docs/Index.md` (generated by
  `tools/docs/doc_index.py`), in the same change.
- Every new or changed doc over 150 lines starts with a short summary block:
  what it is, when to read it, its sections. The summary is not normative;
  the text below it decides. For the safety specs (Takeover, Durability,
  Emergency-format) a reviewer compares the summary with the text.
- Live docs over 600 lines or 48 KiB become an index plus parts. Docs over
  a limit today are listed with lines and bytes in
  `tools/docs/oversized-docs.txt`; that list and each count in it may only
  shrink, except for a small stated margin for a necessary correction.
- The checks are in `docs/Test-automation.md` (Documentation checks).

The lab was replicated from f3 to f2 every 10 minutes. f2 was removed from the
cluster on 2026-12-25 due to a hardware defect, so this fails while f2 is off:
there is no second copy now. Read
`docs/Lab-replication.md` before recovery or changing snapshot ownership.
Never boot or modify the received sink directly.
