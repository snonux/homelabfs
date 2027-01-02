#!/usr/bin/env python3
"""Generate and check docs/Index.md, the entry point for all Markdown.

  python3 tools/docs/doc_index.py write   # regenerate docs/Index.md
  python3 tools/docs/doc_index.py check   # fail if it is stale or incomplete

Every live Markdown file has exactly one line in LIVE below (path, one-sentence
purpose; the size class is computed). A doc split into an index plus parts
(task v55, tools/docs/split_doc.py) has its parts folder in SPLITS; the folder
is named on the line of the doc, with the number of parts and their
size classes (task v55 round 2: no line per part keeps this index small;
the doc's own Parts table says what each part holds). History is listed per folder or file
pattern in HISTORY, not per file. Only files git tracks are considered
(`git ls-files`); outside a git work tree the script walks the tree instead.
Skipped either way: any `evidence/`, `vendor/` or `node_modules/` directory,
any hidden directory (such as `.git/` or the untracked local agent worktrees
under `.claude/worktrees/`), and docs/Index.md itself.

check fails when: a live file is missing from LIVE, listed twice, or gone; a
SPLITS doc is not in LIVE or its parts folder holds no Markdown; a
Markdown file is neither live nor under a HISTORY pattern; a file is both; a
HISTORY pattern matches nothing; docs/Index.md differs from what `write`
produces (for example a size class changed); docs/Index.md exceeds
INDEX_MAX_LINES or INDEX_MAX_BYTES. Exit 0 when all pass, 1 otherwise.
"""

from fnmatch import fnmatchcase
import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
INDEX = "docs/Index.md"
SKIP_DIRS = {".git", "evidence", "vendor", "node_modules"}
INDEX_MAX_LINES = 200
INDEX_MAX_BYTES = 24 * 1024
SMALL, MEDIUM = 150, 600
PARTS_LINE = "Of a doc with parts pick one part from its Parts table; never load the folder whole."

LIVE = [
    ("Get started", [
        ("README.md", "Status, architecture and quick start."),
        ("AGENTS.md", "Scope, safety, approvals and documentation rules."),
        ("docs/Direction.md", "Project direction and priorities."),
        ("docs/Cloud-handoff.md", "First steps in a new environment: checks, VMs."),
        ("TODO.md", "All open tasks; M1 first."),
        ("docs/Handoff-state.md", "27 Dec handoff, tests, branches and gaps."),
        ("docs/Progress-report.md", "Milestones and estimate."),
        ("docs/Motivation-and-goals.md", "Why HomelabFS exists and why other filesystems do not fit."),
    ]),
    ("Use: guest access and canaries", [
        ("docs/NFS-guest-path.md", "Plan for the local NFS guest mount, its gate G1-G10 and its tasks."),
        ("docs/Trim-runbook.md", "Operator runbook: a volume full of its own history, and the off-by-default key trim (task rc5)."),
        ("docs/NFS11-result.md", "Result of NFS11, the volume budget for NFS-served volumes (task e55); findings NFS11-F1 to F3."),
        ("docs/Kubernetes-and-migration.md", "Canary volume publication on k3s, pod placement and scope limits."),
        ("docs/Filesystem-semantics.md", "File operations, permissions and f3s workload compatibility."),
        ("docs/Canary-patterns.md", "Five representative synthetic canary workload patterns."),
        ("docs/Canary-volumes.md", "Synthetic canary volumes, their placement and isolation."),
        ("docs/design/Canary-plan.md", "First canary on f3 (yr3): the plan, tasks CN1 to CN12."),
        ("docs/Capacity-plan.md", "Bounded canary capacity and resource budgets."),
        ("docs/Deployment-readiness.md", "Steps before real use; canary prerequisites."),
        ("docs/Deployment-tests.md", "Guest-path and Kubernetes lifecycle compatibility tests."),
        ("docs/Packaging-and-rollout.md", "Building once and distributing kernel, module and daemon artifacts."),
        ("docs/Upgrade.md", "Upgrade three nodes one after the other under clients, with one takeover."),
        ("docs/Live-smoke-tests.md", "Stage 2: live end-to-end smoke tests from real Rocky guests."),
    ]),
    ("Understand: design", [
        ("docs/Architecture.md", "Architecture overview, agreed direction and design document table."),
        ("docs/Cluster-and-ownership.md", "Membership, placement, preferred ownership and coordination."),
        ("docs/Replication.md", "Write path, journals, catch-up and failover continuity."),
        ("docs/Journal-storage.md", "Journal dataset layout, checkpoints and housekeeping."),
        ("docs/Performance.md", "Bounded concurrency, connection pools and measurement."),
        ("docs/Recovery.md", "Failure handling and automatic versus manual recovery."),
        ("docs/Emergency-mode.md", "Single-node emergency mode, fencing, rejoin and exit."),
        ("docs/Security.md", "Transport security, admission, authorization and the SEC test map."),
        ("docs/Snapshots-and-restore.md", "External ZFS snapshots and coordinated restore."),
        ("docs/design/Storage-core.md", "Storage core design (decided; S2-S4 implemented, S5 and S6 partly built and off): index, block checksums, checkpoints, journal trim."),
        ("docs/design/Storage-core-S5-plan.md", "Plan for k55 (storage steps S5 reuse and S6 journal trim): one floor mechanism, crash points, switches, rollback."),
        ("docs/design/Storage-core-S6b-plan.md", "Plan for m65 (storage step S6b): torn-block exception with a durable per-epoch L0, kill points, crash cases, probes on paper."),
        ("docs/design/Storage-crash-harness.md", "Storage crash harness (a65): SIGKILL at named points, reopen oracle, outcome table, files outside the journal (g65), storage reuse (k55 S5)."),
        ("docs/design/Restart-after-kill.md", "Design (mc5, off): the guest waits, gets no IO, after a kill of its daemon."),
        ("docs/design/Core-client-io.md", "Distributed client reads and writes, M1 plan, refusals and remaining work (9d5)."),
        ("docs/design/Lab-mount.md", "A shared volume mounted by a kernel at A and C (9d5, off): key, caches, limits."),
        ("docs/design/Lab-mount-without-C.md", "B serves too; A goes on without C (9d5, off)."),
        ("docs/design/Core-client-ledger.md", "9d5 slice 6c3 (built, off): A's permanent ledger of operation IDs and objects, its cost, what the next authority takes over; links, largest write."),
        ("docs/design/Core-client-release.md", "9d5 slice 6c2 (built, off): when A's memory role forgets a published slot, and what it still answers about it."),
        ("docs/design/Core-client-retirement.md", "Design (9d5, slice 6c): how A frees finished mutations: proof, late frames, ID ledger, checkpoints, limits, sub-slices."),
        ("docs/design/Core-client-receipts.md", "9d5 slice 6c6 (off): how a volume gets past 460 mutations: the receipt floor, formats, bounds, cost; the space of files without a name (tg5)."),
        ("docs/design/Takeover-in-the-daemon.md", "Design (ad5, partly built, off): a new sequencer after A is lost, in the real daemon: steps, crashes, safety, restarts."),
        ("docs/design/Rollback-in-the-daemon.md", "or3 (built, off): a volume goes back to a snapshot set."),
        ("docs/design/Fourth-node.md", "n15/nr3 (slices 1 to 6 built): a fourth node, how it is taken in, and how a copy moves to it."),
        ("docs/design/Fill-an-older-disk.md", "cb5 (built, off): a node back on an older disk, by `disk-fill`."),
        ("docs/design/Torn-tail-repair.md", "9c5 (built): when half a frame at the journal's end may be cut, by an offline operator command; conditions, proof, steps, tests."),
        ("docs/design/Emergency-EW1b-plan.md", "Plan for EW1b (e65): emergency wiring into the daemon, off by default; commits, rules, crash points, lab E02-E04 needs, open questions."),
        ("docs/Platform-interfaces.md", "Shared Go core, the FUSE adapters and guest paths."),
        ("docs/adr/0001-fuse-library.md", "ADR: choice of go-fuse v2.9.0 as the FUSE binding."),
    ]),
    ("Specs: replication, commit and safety", [
        ("docs/spec/Replication-protocol.md", "All-origin normal replication, commitment and visibility."),
        ("docs/spec/Replication-protocol-formation-recovery.md", "Part: operator recovery of a half-formed W1 formation group (055)."),
        ("docs/spec/Replication-protocol-W1-config.md", "Part of the replication protocol: replication-serve's W1 configuration keys (155), the transition participant (255)."),
        ("docs/spec/Takeover.md", "Ownership, fencing, takeover and closure recovery (safety spec)."),
        ("docs/spec/Fence-store.md", "Fence broker store (8b5, lb5): file store, record checks, external tombstone copy, readers, installation check."),
        ("docs/spec/Durability.md", "Durability and read-freshness contract (safety spec)."),
        ("docs/spec/Emergency.md", "Emergency activation, admission and exit protocol."),
        ("docs/spec/Emergency-format.md", "Emergency-capable on-disk format 2.0 (safety spec)."),
        ("docs/spec/Normal-format.md", "All-origin normal format 3.0 and its kind registry."),
        ("docs/spec/Transport.md", "Replication transport 1.0: authenticated bounded sessions."),
        ("docs/spec/Coordination.md", "etcd and memory backends for ownership allocation and admission."),
        ("docs/spec/Static-cluster.md", "Static cluster membership and durable node lifetimes."),
        ("docs/spec/Preferred-owner.md", "Periodic preferred ownership and cooperative handoff."),
        ("docs/spec/Preferred-owner-W6-wiring.md", "W6 placement request counters at frontend admission (off by default) and the remaining handoff slices."),
        ("docs/spec/Transactions.md", "Cross-volume transactions."),
        ("docs/spec/Volumes.md", "Volumes and replication-group boundaries."),
        ("docs/spec/Public-claims.md", "Ordinary public bindings and the durable claim ledger."),
        ("docs/spec/Logical-views.md", "Bounded committed owner RAM views."),
        ("docs/spec/View-barriers.md", "Stopped domains, reserved drains and view installation."),
        ("docs/spec/Checkpoints.md", "Checkpoints, bootstrap and all-origin reclamation."),
        ("docs/spec/Checkpoints-W3-cleanup.md", "W3 bounds and cleanup: room for release frames, retired intents and spool files."),
        ("docs/spec/Checkpoints-W3-daemon-retention.md", "W3 daemon retention GC of the own origin stream (off by default)."),
        ("docs/spec/Checkpoints-W3-noted-disks.md", "Part: what a disk holds after a loss; what scan, start, mark and repair say (cl5)."),
        ("docs/spec/Checkpoints-W3-daemon-wiring.md", "W3 delivery, copies and trims in replication-serve: all_origin_retention (off by default), what it refuses, limits."),
        ("docs/spec/Checkpoints-W3-producer.md", "W3 checkpoint producer: store, publication, archive and baseline formats (off by default)."),
        ("docs/spec/Versioning.md", "Versioning and rolling-upgrade compatibility."),
        ("docs/spec/Power-lifecycle.md", "Isolated cluster shutdown, maintenance and cold start."),
        ("docs/spec/Backup-policy.md", "Disposable canary backup and restore policy."),
    ]),
    ("Specs: local core and operations", [
        ("docs/spec/Filesystem-service.md", "Single-volume filesystem service."),
        ("docs/spec/Journal-format.md", "Journal records and segments."),
        ("docs/spec/Journal-segments.md", "Local journal segment implementation."),
        ("docs/spec/Backing-store.md", "Backing store and stable object identity."),
        ("docs/spec/Storage-implementation.md", "Local backing-store implementation boundary."),
        ("docs/spec/Apply-engine.md", "Local apply and crash replay."),
        ("docs/spec/Local-io.md", "Local I/O and simulated crashes."),
        ("docs/spec/Handles-and-locks.md", "Handles and local advisory locks."),
        ("docs/spec/Admission.md", "Bounded admission and owned resources."),
        ("docs/spec/FUSE-adapter.md", "Restricted local FUSE adapter."),
        ("docs/spec/Configuration.md", "Local daemon configuration and lifecycle CLI."),
        ("docs/spec/Administration.md", "Local administrative socket and status."),
        ("docs/spec/Emergency-daemon-wiring.md", "EW1b (e65) keys, binding file, status fields, boot gate and witness in replication-serve; defaults taken."),
        ("docs/spec/Observability.md", "Metrics, readiness and alerts."),
        ("docs/spec/Observability-daemon-wiring.md", "W5 (p15) metrics key, sampler, textfile bridge and health probe; what is emitted, remaining slices."),
        ("docs/spec/CSI.md", "CSI publication for canary volumes (draft)."),
        ("docs/spec/CSI-views.md", "CSI read-only and subtree views: what the front end enforces, what the daemon serves, the subtree design."),
        ("docs/spec/CSI-records.md", "CSI stage records on the host and the RWO claim: bytes and order of steps."),
        ("docs/spec/CSI-supervisor.md", "CSI export supervisor (off by default): refuse-all when the daemon is gone, locks, stale socket, signals."),
        ("docs/spec/CSI-host-api.md", "CSI host publication API: certificates, authorization, bounds, events and node client rules."),
        ("docs/spec/CSI-driver.md", "CSI driver services: capabilities, PV form, error codes, interrupted calls, csi-sanity and its skips."),
        ("docs/spec/CSI-deployment.md", "CSI deployment manifests: decisions, how the node service runs, what the command homelabfs-csi provides."),
        ("docs/spec/Kernel-policy.md", "Canary kernel and artifact policy."),
        ("docs/spec/Acceptance-profiles.md", "Synthetic canary acceptance profiles."),
        ("docs/spec/Disposable-behavior.md", "Disposable native behavior command."),
        ("docs/spec/Simulation.md", "Deterministic core simulation and its scenario lists."),
        ("docs/spec/Transaction-simulation.md", "Deterministic transaction simulation."),
        ("docs/spec/History-oracle.md", "External history oracle and bounded scenarios."),
    ]),
    ("Formal models", [
        ("spec/tla/README.md", "TLA+ models: what each checks and how to run it."),
        ("spec/tla/AllOrigin-results.md", "All-origin bounded model verification results (dz3)."),
        ("spec/tla/OriginTransactions-results.md", "Two-volume transaction composition results (hz3)."),
        ("spec/tla/Placement-results.md", "Placement transition with a fourth node, results (nr3)."),
        ("spec/tla/PreferredOwner-results.md", "Preferred-owner policy and handoff results (kz3)."),
        ("spec/tla/ViewBarrier-results.md", "Stopped-domain barrier check results (qz3)."),
    ]),
    ("Build and test", [
        ("docs/Code-tour.md", "Package tour, build commands and CI."),
        ("docs/Test-automation.md", "Test stages, approvals, scripted runs and the documentation checks."),
        ("docs/Linux-fuse-ci.md", "Linux FUSE behavioral CI on disposable runners."),
        ("docs/Integration-tests.md", "Native integration scenarios, assertions and gates."),
        ("docs/Lab-operations.md", "Lab operations, scripts, results and current state; read before lab work."),
        ("docs/Lab-replication.md", "Lab replication from f3 to f2; read before recovery."),
        ("docs/lab/NFS7-window-plan.md", "NFS7 (task a55) lab window plan: network, tools, send-queue test, hard mounts, NFS6 profile (r8 passed)."),
        ("docs/lab/Emergency-E01-E04-runbook.md", "EW1a/EW1b (tasks l15, e65) emergency lab profiles E01-E04: preconditions and steps (not run)."),
        ("docs/lab/Fence-store.md", "Fence broker store (lb5): install store, copy and key on f3, check them, and act on an incident (not run)."),
        ("docs/lab/Fence-exercise.md", "Isolated fence exercise (s15): f3 helper, enrolment, dry run, bounded ACPI stop, negative cases."),
        ("docs/lab/Guest-vm-window.md", "Run sheet of the guest_vm window (qc5, passed): the open conditions for guestVMReleased, STOP rules, by-hand checks."),
        ("docs/lab/Old-workspaces-pair.md", "Run sheet: remove_old_workspaces on a local VM pair with ZFS (fl5, D6; r4 passed)."),
        ("docs/lab/Restart-pair.md", "Run sheet: one restart after a kill (mc5), VM pair (r2 and K2 PASS)."),
        ("docs/lab/Native-suite.md", "Native suite on three nodes (205): parts, faults, verdicts, how to run it."),
        ("docs/lab/Runbooks.md", "**Tests on real hosts**: which, in what order, by which runbook, what blocks each."),
        ("docs/lab/Security-suite.md", "SEC01, 03, 09, 10 on three VMs with WireGuard and encrypted ZFS; what the hosts must filter."),
        ("docs/lab/Fence-exercise-sheet.md", "Run sheet of the fence exercise (7b5, passed): steps, STOP rules, rollback, f3-only facts, store test on ZFS."),
        ("docs/lab/Power-cut-starts.md", "Power cuts at a start, stop and removal (6m5), in a VM."),
        ("docs/lab/Power-cut-trim-window.md", "Run sheet of the window before the trim key is set (rc5): cuts of the real daemon with it (r6 passed)."),
        ("docs/lab/Power-cut-room.md", "Power-cut runs: room on f3 and in the guest, and removing the datasets of older runs (`--clean`)."),
        ("docs/lab/Power-cut-verdict.md", "Power-cut test: the rules for PASS, FAIL and INCONCLUSIVE, by which `judge` reads the evidence."),
        ("docs/lab/Power-cut.md", "Power-cut test of the storage core on ZFS (o55): cases, PASS rules, driver, full journal, record size; passed on 2026-12-24, and its limits."),
        ("docs/lab/NFS7-r8-jail.md", "NFS7 fill r8 (B3): the server in a VNET jail on f3, unseen by pf; setup, isolation, self-test."),
        ("docs/lab/Guest-gate.md", "NFS guest gate G1-G10 (b55, tb5): rules of the verdicts, workloads, limits, evidence files (r9 passed)."),
        ("docs/lab/Canary-run.md", "The canary's run sheet."),
        ("docs/lab/Canary-rehearsal.md", "Its rehearsal in two VMs."),
        ("docs/lab/Guest-gate-run.md", "NFS guest gate run sheet (b55, tb5): preconditions, steps and times, undo, state after every fault, rehearsal (r9 passed)."),
        ("docs/Lab-readiness.md", "Plan-bound boot and restoration readiness."),
        ("docs/Lab-runner.md", "Plan-bound lab runner (hfs-lab)."),
        ("docs/Canary-exercises.md", "Deploy, fence, power-cycle, restore and remove a disposable volume (hfs-lab canary-run)."),
        ("docs/Power-cycle-harness.md", "Power a disposable cluster off and on in order (hfs-lab power-off, power-on)."),
        ("docs/One-node-away.md", "Maintain one node while the others serve (hfs-lab node-down, node-up)."),
        ("docs/FreeBSD-test-lab.md", "Disposable three-VM FreeBSD lab, memory admission and cleanup."),
        ("docs/Prepared-lab-preflight.md", "Prepared lab admission driver."),
        ("docs/Live-smoke-runner.md", "Stage 2 live smoke runner (hfs-smoke-driver)."),
        ("docs/Native-fault-runner.md", "Native fault primitives and evidence."),
        ("docs/Native-single-node.md", "Native single-node behavior driver."),
        ("docs/Portable-behavior.md", "Portable single-node behavior runner (hfs-behavior)."),
        ("docs/Private-etcd-and-native-scenarios.md", "Private offline etcd and native R/F scenario definitions."),
        ("tools/lab/native-txn-plan.md", "Native multi-mount transaction lab plan (not executed)."),
        ("tools/experiments/fuse-library/README.md", "Linux FUSE binding experiment behind ADR 0001."),
    ]),
    ("Package and fixture notes", [
        ("internal/journal/record/README.md", "Journal representation codec package."),
        ("internal/transactions/README.md", "Persistent transaction ledger package."),
        ("internal/txconformance/README.md", "Transaction and alias conformance cases (SN25)."),
        ("internal/journal/emergency/testdata/README.md", "Emergency-format 2.0 golden fixtures (EM02)."),
        ("internal/journal/emergency/testdata/v21/README.md", "Emergency-format 2.1 golden fixtures (EM03)."),
        ("internal/journal/emergency/testdata/control/README.md", "Control-object fixtures (EM04)."),
        ("internal/journal/emergency/testdata/checkpoint/README.md", "Checkpoint, exit and migration fixtures (EM06)."),
        ("THIRD_PARTY_NOTICES.md", "Third-party dependency licenses."),
    ]),
]

# Docs split into an index plus parts (task v55): doc -> parts folder.
SPLITS = {
    "docs/design/Canary-plan.md": "docs/design/Canary-plan/",
    "docs/design/Storage-core.md": "docs/design/Storage-core/",
    "docs/design/Storage-core-S6b-plan.md": "docs/design/Storage-core-S6b-plan/",
    "docs/spec/Durability.md": "docs/spec/Durability/",
    "docs/spec/Emergency-format.md": "docs/spec/Emergency-format/",
    "docs/spec/Backup-policy.md": "docs/spec/Backup-policy/",
    "docs/spec/Journal-format.md": "docs/spec/Journal-format/",
    "docs/spec/Emergency.md": "docs/spec/Emergency/",
    "docs/spec/Checkpoints.md": "docs/spec/Checkpoints/",
    "docs/spec/Transactions.md": "docs/spec/Transactions/",
    "docs/spec/Preferred-owner.md": "docs/spec/Preferred-owner/",
    "spec/tla/README.md": "spec/tla/models/",
    "docs/spec/Takeover.md": "docs/spec/Takeover/",
    "docs/spec/Normal-format.md": "docs/spec/Normal-format/",
    "docs/spec/Simulation.md": "docs/spec/Simulation/",
    "docs/spec/Replication-protocol.md": "docs/spec/Replication-protocol/",
    "docs/lab/Runbooks.md": "docs/lab/Runbooks/",
}

# 9p and zq3 were frozen on 2026-12-17, and d55 removed their code (tag
# last-9p). Only the files that existed then are
# history: a new lab doc or a later lab run is live and needs a LIVE line.
FROZEN_ON = "20261217"
FROZEN_LAB_DOCS = [
    "C45-retained-cut-store.md", "Controlled-runtime-integration.md", "D45-1-enospc.md",
    "D45-recall-timing-plan.md", "Deployed-9p-boundary.md", "Descriptor-execution-window.md",
    "Exporter-guest-timing.md", "G45-per-op-cost.md", "Guest-lock-probe.md",
    "Publication-boundary-options.md", "R34-1-release-eagain.md", "R38-3-recall-blocked-domain.md",
    "R40-1-call-conflict-in-T4.md", "Real-daemon-9p-base-gate.md", "Real-daemon-9p-preparation.md",
    "Recall-phase-trace.md", "Retained-9p-authorization.md", "Retained-9p-compatibility.md",
    "Retained-9p-fixtures.md", "Retained-9p-sync.md", "Run-sheet-passes.md", "T5-lab-timing.md",
    "T5-replan.md", "T5-scale-test.md", "T5-speed-profile.md", "r35-premortem.md",
    "zq3-plan-summary.md", "zq3-run-plan.md",
]
FROZEN_DESIGNS = [
    "et4-cleanup-reserves.md", "hh4-abandon.md", "s64-fd-attr.md", "vj4-self-conflict.md",
    "vv4-family-retirement.md", "xf4-view-advance.md",
    "Storage-core-S4-plan.md",  # S4 is built
]

# (link target relative to the repo, patterns, description). Pattern forms:
# "dir/" is a folder (recursive); "dated:dir/" is every entry of dir whose
# name starts with a date YYYYMMDD on or before FROZEN_ON (recursive); any
# other pattern is a glob matched per path segment.
HISTORY = [
    # The status log shares the line of the notes: that keeps the index under INDEX_MAX_LINES.
    ("docs/todo-notes/", ["docs/todo-notes/", "CLAUDE.md", "docs/Status-log.md", "docs/status-log/"],
     "Notes of each task; `docs/Status-log.md`: README status entries. (`CLAUDE.md` points to `AGENTS.md`.)"),
    # NFS7 r1 to r5 and r7 ended before or early in their window, and r6 only undid
    # r5's network; r8 passed.
    # These NFS slices are finished; what still holds is in NFS-guest-path.md
    # and the specs. The PoC used the 9p guest path, removed on 2026-12-17.
    # The lab was set up once and must not be again (AGENTS.md).
    # One line for all of them keeps the index under INDEX_MAX_LINES.
    ("docs/", [f"docs/NFS{n}-result.md" for n in (1, 2, 3, 4, 5, 6, 12)] + ["docs/PoC-*.md", "docs/FreeBSD-lab-preparation.md", "docs/reviews/"],
     "Results of the first NFS slices: NFS1 front end, NFS2 names and attributes, NFS3 commit before reply, NFS4 handles and fencing, NFS5 daemon keys and `nfs-serve`, NFS6 Linux mount profile, NFS12 open-handle cache (tasks 455 to 955, h55). "
     "The PoC of the 9p era: its runbook, the f3 and Rocky findings, and FUSE with the first benchmarks; and how the lab on f3 was set up (done, do not repeat). "
     "In `docs/reviews/`: reports of reviews."),
    ("docs/lab/results/", ["dated:docs/lab/results/", "docs/lab/results/20261223-fence-r2/", "docs/lab/results/20261223-guest-gate-r9/", "docs/lab/results/20261229-snapshot-s01-vm/", "docs/lab/results/20261223-nfs7-r8/", "docs/lab/results/20261226-old-workspaces-pair-r1/", "docs/lab/results/20261226-old-workspaces-pair-r2/", "docs/lab/results/20261226-old-workspaces-pair-r3/", "docs/lab/results/20261226-old-workspaces-pair-r4/", "docs/lab/results/20261226-restart-pair-r2/", "docs/lab/results/20261229-restart-pair-k2/", "docs/lab/results/20261219-nfs7-r6-undo/", "docs/lab/results/20261222-nfs7-r7/"] + [f"docs/lab/results/20261218-nfs7{r}/" for r in ("", "-r2", "-r3", "-r4", "-r5")],
     f"Lab run records and fill reviews dated up to {FROZEN_ON} (9p and zq3 era), NFS7 r1 to r8, old-workspaces r1 to r4, restart r2 and K2, fence r2, guest gate r9 (76 of 76), S01 in VMs; later runs are live."),
    # The NFS7 window plan links the first two and the LAN pin; r8 passed with all four.
    ("docs/lab/", [f"docs/lab/{n}" for n in FROZEN_LAB_DOCS] + ["docs/lab/NFS7-r2-fixes.md", "docs/lab/NFS7-r3-fixes.md", "docs/lab/NFS7-r5-fixes.md", "docs/lab/NFS7-lan-pin.md"],
     "9p and zq3 lab analyses, plans and run sheets (the files there on 2026-12-17), and the NFS7 fixes after r2, r3 and r5 and of Rocky's LAN name (`NFS7-lan-pin.md`)."),
    ("docs/spec/", ["docs/spec/Retained-9p-*.md"] + [f"docs/design/{n}" for n in FROZEN_DESIGNS],
     "Specs of the removed retained-9p bridge (`Retained-9p-*.md`) and, in `docs/design/`, design notes (et4, hh4, s64, vj4, vv4, xf4, the plan of S4)."),
]


def skipped(rel):
    """True for a path under a skipped or hidden directory (for example the
    untracked local agent worktrees under .claude/worktrees/)."""
    parts = rel.split("/")[:-1]
    return any(p in SKIP_DIRS or p.startswith(".") for p in parts)


def git_markdown_files(root=ROOT):
    """Markdown files git tracks under root, or None when root is not the top
    of a usable git work tree (no git, not a repository, unsafe owner)."""
    try:
        top = subprocess.run(["git", "-C", str(root), "rev-parse", "--show-toplevel"],
                             capture_output=True, text=True, check=True).stdout.strip()
        if Path(top).resolve() != Path(root).resolve():
            return None
        out = subprocess.run(["git", "-C", str(root), "ls-files", "-z", "--cached", "--", "*.md"],
                             capture_output=True, check=True).stdout
    except (OSError, subprocess.CalledProcessError):
        return None
    rels = (p.decode() for p in out.split(b"\0") if p)
    return sorted(r for r in rels
                  if r.endswith(".md") and r != INDEX and not skipped(r) and (Path(root) / r).is_file())


def markdown_files(root=ROOT):
    """Markdown files to index: those git tracks, or, outside a git work tree,
    a walk that skips SKIP_DIRS and hidden directories."""
    tracked = git_markdown_files(root)
    if tracked is not None:
        return tracked
    found = []
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = sorted(d for d in dirnames if d not in SKIP_DIRS and not d.startswith("."))
        for name in filenames:
            if name.endswith(".md"):
                rel = Path(dirpath, name).relative_to(root).as_posix()
                if rel != INDEX:
                    found.append(rel)
    return sorted(found)


def matches(path, pattern):
    if pattern.startswith("dated:"):
        folder = pattern[len("dated:"):]
        if not path.startswith(folder):
            return False
        name = path[len(folder):].split("/", 1)[0]
        return len(name) >= 8 and name[:8].isdigit() and name[:8] <= FROZEN_ON
    if pattern.endswith("/"):
        return path.startswith(pattern)
    a, b = path.split("/"), pattern.split("/")
    return len(a) == len(b) and all(fnmatchcase(x, y) for x, y in zip(a, b))


def size_class(path, root=ROOT):
    if not (root / path).is_file():
        return "?"
    with open(root / path, "rb") as f:
        n = sum(1 for _ in f)
    return "S" if n < SMALL else "M" if n < MEDIUM else "L"


def link(path):
    return os.path.relpath(path, "docs") + ("/" if path.endswith("/") else "")


def parts_of(doc, files):
    folder = SPLITS.get(doc)
    return [f for f in files if folder and f.startswith(folder)]


def parts_line(doc, parts, root=ROOT):
    """What the index line of doc says of its parts folder; the line limit has no room for a line of its own."""
    classes = sorted({size_class(p, root) for p in parts}, key="SML".index)
    span = classes[0] if len(classes) == 1 else f"{classes[0]} to {classes[-1]}"
    return f" [{len(parts)} parts]({link(SPLITS[doc])}), {span}."


def render(root=ROOT):
    out = [
        "# Documentation index\n",
        "\n",
        "> **What:** the one entry point for all Markdown in the repository except `evidence/` and `vendor/`. **When:** before loading any document; pick only what the task needs. **Sections:** live documents by audience and topic, then history. Size class: S under 150 lines, M under 600, L 600 or more (read an L document by section, never whole). " + PARTS_LINE + " Generated by `python3 tools/docs/doc_index.py write`; do not edit by hand.\n",
    ]
    files = markdown_files(root)
    for group, docs in LIVE:
        out += ["\n", f"## {group}\n"]  # no empty line after a heading: the index has a line limit
        for path, purpose in docs:
            parts = parts_of(path, files)
            more = parts_line(path, parts, root) if parts else ""
            out.append(f"- [{path}]({link(path)}) ({size_class(path, root)}): {purpose}{more}\n")
    out += ["\n", "## History: do not load unless needed\n",
            "Frozen or superseded, one line per folder. Open a file only when a task names it.\n"]  # the list follows at once: the line limit
    for target, patterns, desc in HISTORY:
        n = sum(1 for f in files if any(matches(f, p) for p in patterns))
        out.append(f"- [{target}]({link(target)}) ({n} files): {desc}\n")
    return "".join(out)


def problems(root=ROOT):
    found = []
    listed = [p for _, docs in LIVE for p, _ in docs]
    seen = set()
    for p in listed:
        if p in seen:
            found.append(f"listed twice: {p}")
        seen.add(p)
        if not (root / p).is_file():
            found.append(f"listed but missing: {p}")
    files = markdown_files(root)
    for doc in SPLITS:
        if doc not in seen:
            found.append(f"split doc not in LIVE: {doc}")
        parts = parts_of(doc, files)
        if not parts:
            found.append(f"split doc has no parts: {doc} ({SPLITS[doc]})")
        for part in parts:
            if part in seen:
                found.append(f"listed twice: {part}")
            seen.add(part)
    patterns = [p for _, ps, _ in HISTORY for p in ps]
    for f in files:
        hist = any(matches(f, p) for p in patterns)
        if f in seen and hist:
            found.append(f"both live and history: {f}")
        elif f not in seen and not hist:
            found.append(f"not in the index: {f} (add it to LIVE in tools/docs/doc_index.py)")
    for p in patterns:
        if not any(matches(f, p) for f in files):
            found.append(f"history pattern matches nothing: {p}")
    want = render(root)
    index = root / INDEX
    have = index.read_text() if index.is_file() else ""
    if have != want:
        found.append(f"{INDEX} is stale: run python3 tools/docs/doc_index.py write")
    lines, size = want.count("\n"), len(want.encode())
    if lines > INDEX_MAX_LINES or size > INDEX_MAX_BYTES:
        found.append(f"{INDEX} too large: {lines} lines, {size} bytes "
                     f"(limits {INDEX_MAX_LINES} lines, {INDEX_MAX_BYTES} bytes)")
    return found


def main(argv):
    if argv[1:] == ["write"]:
        (ROOT / INDEX).write_text(render())
        print(f"wrote {INDEX}")
        return 0
    if argv[1:] == ["check"]:
        found = problems()
        for p in found:
            print("FAIL", p)
        if found:
            return 1
        text = (ROOT / INDEX).read_text()
        live = sum(len(d) for _, d in LIVE)
        parts = sum(len(parts_of(d, markdown_files())) for d in SPLITS)
        print(f"OK {INDEX}: {live} live docs and {parts} parts of {len(SPLITS)} split docs listed "
              f"once, every other Markdown file under one of "
              f"{len(HISTORY)} history entries; {text.count(chr(10))} lines, {len(text.encode())} bytes "
              f"(limits {INDEX_MAX_LINES}, {INDEX_MAX_BYTES})")
        return 0
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
