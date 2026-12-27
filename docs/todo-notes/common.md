# Notes that stand on many tasks

Exported from the task database on 2026-12-27. A task file names them by number.
The newest rule wins; `AGENTS.md` and `docs/Cloud-handoff.md` win over all of them.

## C1 (2026-12-23, on 42 tasks)

Test rule (Paul, 2026-12-23), overrides older test wording on this task: before a merge only the quick set, at most 5 minutes, also for storage-critical changes; reviewers do not repeat the author runs; the full race suite runs once after every 10 merges, before a lab window and at the end of the project. AGENTS.md (Tests) and docs/Test-automation.md (Which tests run when) decide if this note and they differ.

## C2 (2026-12-13, on 25 tasks)

2026-12-13: Paul's standing approval ("you never ever need my GOs and approvals to start on the tasks"; AGENTS.md updated): no GO or approval is needed for this task. Approval wording in older annotations is history. Hard safety limits in AGENTS.md still apply.

## C3 (2026-12-14, on 24 tasks)

Direction (docs/Direction.md, Paul 2026-12-14) item 1: paused for new pre-zq3 work. Do not split this task further and do not start new spec-only, sim-only or codec-only work under it; finish already started parts and small review follow-ups only. It progresses through the wiring tasks (first wave: wy4, xy4, zz4) and the lab runs. Exceptions need Paul.

## C4 (2026-10-30, on 21 tasks)

Feature implementation frozen pending5z3 full docs/code/task reconciliation for clarified multi-host origins + writer-local durable journal + owner committed in-memory read service. Do not implement legacy single-owner-only assumptions or treat old model/test evidence as proof of revised requirements. Existing approval/lab safety gates retained.

## C5 (2026-12-17, on 12 tasks)

Plan change (Paul 2026-12-17): guest path is now local NFS, docs/NFS-guest-path.md; docs/Direction.md (2026-12-17) applies. zq3 is superseded (not passed) and blocks nothing: ignore older zq3, pre-/post-zq3 and paused-until-zq3 notes here. Where this task names 9p, Rocky/9p or the custom kernel as the guest path, use the NFS guest path with the stock kernel. Shared-host and canary use waits for the NFS gate b55.

## C6 (2026-10-27, on 11 tasks)

Agent workflow: load the agent-task-management skill as instructions only, not as a shell command. Never run ~/go/bin/ask agent-task-management ... or other natural-language ~/go/bin/ask commands. Use only normal ~/go/bin/ask subcommand syntax. Also load and apply: (1) the best-practices skill for the programming language used in the project, (2) solid-principles, and (3) beyond-solid-principles. Manual-only skills such as go-best-practices and solid-principles are not offered by the Skill tool: read ~/.agents/skills/go-best-practices/SKILL.md and ~/.agents/skills/solid-principles/SKILL.md directly. When all tests and sub-agent reviews pass, commit and automatically progress to the next ready task.

## C7 (2026-12-17, on 9 tasks)

Plan change (Paul 2026-12-17): guest path is now local NFS, docs/NFS-guest-path.md; docs/Direction.md (2026-12-17) applies. zq3 is superseded (not passed) and blocks nothing: ignore older zq3, pre-/post-zq3 and paused-until-zq3 notes here.

## C8 (2026-12-17, on 9 tasks)

Plan change (Paul 2026-12-17): guest path is now local NFS, docs/NFS-guest-path.md; docs/Direction.md (2026-12-17) applies. zq3 is superseded (not passed) and blocks nothing: ignore older zq3, pre-/post-zq3 and paused-until-zq3 notes here. Where this task touches guest caches, sessions or fencing of clients, use the cache domain rule in that plan; FUSE mounts keep the full contract.

## C9 (2026-12-25, on 7 tasks)

2026-12-25 evening: f3 carries production now (k3s node r2, 12 GB, and Garage; f2 is out with a hardware defect). NO lab step on f3, no start of Rocky or of a lab guest, r2 is never stopped by us, until Paul decides how lab work goes on. No replication f3 -> f2 any more: the lab datasets have no second copy. Source: IQ, f2-retirement.

## C10 (2026-12-14, on 6 tasks)

Direction (docs/Direction.md, Paul 2026-12-14) item 3: keeps its zq3 dependency for now. The first wiring wave (R10 wy4, R11 xy4, W1 zz4) starts first behind off-by-default configuration; once it has landed, reassess this task's zq3 dependency with Paul.

## C11 (2026-12-17, on 3 tasks)

Decision (Paul 2026-12-17): guest path moves from 9p to local NFS, docs/NFS-guest-path.md. zq3 is superseded, so this task no longer waits for it and any older 'paused for pre-zq3 work' note is lifted as far as docs/Direction.md (2026-12-17) allows. Wiring stays off by default with an unchanged default path; use on shared hosts still waits for b55.
