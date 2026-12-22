#!/usr/bin/env python3
"""Split a long live doc into an index plus parts, and verify the split.

Task v55 (2026-12-17), stage 2 of progressive disclosure. A doc listed in
SPLITS keeps its title and the text before its first `## ` heading (the
"kept text"); everything after moves unchanged into parts under a folder
named after it. The only edit to moved text is rebasing link targets: a
relative path is rewritten for the parts folder, and a bare #anchor whose
heading moved to another part points at that part. The doc itself becomes
the index: a summary block, the kept text, a parts table with the old line
ranges, and a section map that keeps every old #anchor of the doc working
(an <a id> per moved heading, linking to its new place).

  python3 tools/docs/split_doc.py split DOC    # write the index and parts
  python3 tools/docs/split_doc.py verify DOC.. # check the split (default: all)

verify needs the source commit (SPLITS[doc]["rev"]) in the local history,
so it is run by hand, not in CI. It checks: the title and kept text are
byte-identical to the source; every moved line lands exactly once, in
order, byte-identical after link targets are masked, and exactly the
forward transform of the source; every part is under 600 lines and at most
48 KiB (MAX_PART_BYTES, the check_doc_size.py limit) and starts with a
summary block, and the index is within both limits too; every old anchor of the doc (headings and explicit
<a id>) still resolves in the index; every link in the index and parts and
in every tracked Markdown file that links to the doc resolves; every
citation DOC.md#anchor in any other tracked text file resolves.
"""

import os
from pathlib import Path
import re
import subprocess
import sys

import check_doc_size
import check_links as cl
import doc_index

ROOT = doc_index.ROOT
MAX_PART_LINES = 600
MAX_PART_BYTES = check_doc_size.MAX_BYTES
BASE = "ef4ac25b7e736f8feae802b6361bb5cfe4447ebf"  # origin/main after stage 1 (t55/y55)
BASE2 = "3f20c935a7d80c147566c72a696726f235740eb9"  # origin/main at round 2
KEPT_BEGIN = "<!-- kept text below, unchanged (task v55) -->\n"
KEPT_END = "<!-- end of kept text -->\n"
MOVED = "<!-- moved text below, unchanged except rebased links (task v55) -->\n"
NOT_NORMATIVE = "This summary is not normative; the text below decides."

# doc: rev (source commit), dir (parts folder), what/when (index summary),
# parts: (file, title, first line, last line, when-to-read), 1-based
# inclusive line ranges of the source; together they cover every line from
# the first `## ` heading to the end. Optional: keep (last kept line, for a doc
# whose text mostly precedes its first `## `; the parts then start after it),
# topics ({file: "a; b"}, named instead of headings where a part is prose
# without headings) and split_on (date of the split, default 2026-12-17).
SPLITS = {
    "docs/spec/Durability.md": {
        "rev": "8414ce29255c8a090bd6f64d6e9ac629b4b97234",
        "dir": "docs/spec/Durability",
        "what": "the durability and read-freshness contract (safety spec): acknowledgement "
                "boundary, completion, mmap and reads, journal prefix verification, the known "
                "limits of storage steps S4a and S4b, reuse (S5) and journal trim (S6, S6b).",
        "when": "before any change that affects when a write is acknowledged, what a read may "
                "return, journal verification, reuse or trim; load only the part you need.",
        "parts": [
            ("01-acknowledgement-and-reads.md", "Decisions, acknowledgement, completion and reads",
             37, 216, "for the confirmed decisions, local payload integrity, positions and the "
                      "acknowledgement boundary, completion, mmap and read freshness."),
            ("02-journal-verification-and-limits.md", "Journal verification, rotation, reservations, S4 limits",
             217, 465, "for journal prefix verification, interrupted rotation, unfinished "
                       "reservation files and the known limits of S4a and S4b."),
            ("03-reuse-trim-performance.md", "Reuse, journal trim and performance",
             466, 594, "for reuse of the store across a restart (S5), journal trim (S6) with "
                       "the S6b redo of a torn block, and the performance consequence."),
        ],
    },
    "docs/design/Storage-core-S6b-plan.md": {
        "rev": "c8566246d3e0597d36fcb49a6c6c0dc4f9da480e",
        "dir": "docs/design/Storage-core-S6b-plan",
        "what": "the plan for task m65, storage step S6b (plan only, no code): the torn-block "
                "exception bound by a durable per-epoch L0, the journal sync J0 before the redo, "
                "durable acceptance records, the upgrade check U1 and the guard bucket s6b-open, every kill point with its "
                "outcome, the crash harness cases, the probes on paper, bounded reopen time, "
                "the commit order and the open questions with their defaults.",
        "when": "before coding S6b, when reviewing it, and before Trim is turned on anywhere "
                "outside tests; load only the part you need.",
        "parts": [
            ("01-scope-rule-l0.md", "Scope, the merge rule and where L0 lives",
             58, 358, "for the crash model, the upgrade precondition, the merge rule with "
                      "Lemmas 0-5, the redo bucket, check U1, the guard (s6b-open, s6b-epoch) "
                      "and its states, and the reader table."),
            ("02-kill-points-harness.md", "Kill points and crash harness cases",
             359, 612, "for every kill point (E, U, J, P, F, A, R, T, C, K, D rows) and its "
                       "named harness case, in-process test and mutant."),
            ("03-probes-bounds-commits-questions.md", "Probes, bounded reopen time, commits, open questions",
             613, 810, "for the reviewer's probes on paper, the reopen-time bound and when Trim "
                       "may go on, the commit order and Q1-Q21."),
        ],
    },
    "docs/spec/Emergency-format.md": {
        "rev": BASE,
        "dir": "docs/spec/Emergency-format",
        "what": "the emergency-capable on-disk format 2.0 and its normal3 composition 2.1 "
                "(safety spec): objects, references, journal frames, golden vectors and the "
                "EM decision addenda.",
        "when": "before touching internal/journal/emergency, its fixtures or the emergency "
                "codecs; load only the part that holds the object or decision you need.",
        "parts": [
            ("01-objects-references-journal.md", "Primitives, references, journal 2.0 and bindings",
             12, 325, "for primitives, tagged references, authority, journal 2.0 derivation and "
                      "the exact comparison of retained bindings."),
            ("02-control-loss-checkpoint-objects.md", "Control, loss identity and checkpoint objects",
             326, 808, "for the singleton control, plan, approval and admission objects, loss "
                       "identities and routing, and the checkpoint to migration objects."),
            ("03-gates-and-golden-vectors.md", "Reader gates, golden vectors and EM02",
             809, 1337, "for reader, transport and boot gates, the pinned 2.0 golden vector table "
                        "(read by golden_test.go) and the EM02 primitive decisions."),
            ("04-format-2-1-decisions.md", "Format 2.1: normal3 composition, D1-D11",
             1338, 1867, "for the EM01 addendum: version 2.1 and its decisions D1 to D11."),
            ("05-format-2-1-vectors.md", "Format 2.1: transport, golden vectors, open questions",
             1868, 2114, "for 2.1 transport and objects, the pinned 2.1 vector table (read by "
                         "golden21_test.go) and the open questions."),
            ("06-em-decisions.md", "EM03 to EM17 implementation decisions",
             2115, 2541, "for the EM03, EM04, EM06, EM05, EM11 and EM17 decision records."),
        ],
    },
    "docs/spec/Backup-policy.md": {
        "rev": BASE,
        "dir": "docs/spec/Backup-policy",
        "what": "the disposable canary backup and restore policy: recovery unit, manifests, "
                "keys, retention, restore authority and the SN08 barrier, hold and release "
                "protocol with its SN09/SN10 implementation decisions.",
        "when": "before touching internal/snapshot, a backup or restore step or the snapshot "
                "barrier; load only the part you need.",
        "parts": [
            ("01-policy.md", "Recovery unit, manifests, keys, retention and restore authority",
             9, 322, "for the policy itself: what a recovery unit is, manifest trust, test "
                     "keys, retention and holds, and who may restore where."),
            ("02-restore-plan-and-barrier.md", "Restore plan and the SN08 barrier protocol",
             323, 734, "for the isolated restore plan and oracle, and the SN08 barrier: "
                       "allowlist, admin operations, records kinds 24-26, the inventory "
                       "manifest and the bounded defaults."),
            ("03-stale-clients-restore-sn09-sn10.md", "Stale clients, restore routes, SN09 and SN10",
             735, 1088, "for stale clients after a coordination restore, restore routes, "
                        "rollback through RESTORE_BASELINE and the SN09/SN10 decisions."),
        ],
    },
    "docs/spec/Journal-format.md": {
        "rev": BASE,
        "dir": "docs/spec/Journal-format",
        "what": "the version 1.0 journal record and segment format (v1 fixed-owner history): "
                "bytes, frames, schemas, record kinds, segments, recovery and byte vectors.",
        "when": "before touching internal/journal/record or segment or their golden bytes; "
                "the all-origin successor is Normal-format.md.",
        "parts": [
            ("01-bytes-frames-schemas.md", "Bytes, frames, shared schemas and redo",
             35, 395, "for byte conventions, the frame header and checksum, shared schemas "
                      "and exact redo and mutations."),
            ("02-record-kinds-and-segments.md", "Record kinds, segments and recovery",
             396, 623, "for the record kinds, two-phase decisions, acceptance evidence, "
                       "checkpoints, segment rotation and torn-tail recovery."),
            ("03-byte-vectors.md", "Reproducible byte vectors and verification",
             624, 927, "for the literal byte vectors and how they are verified."),
        ],
    },
    "docs/spec/Emergency.md": {
        "rev": BASE,
        "dir": "docs/spec/Emergency",
        "what": "the emergency activation, admission and exit protocol (unimplemented design "
                "contract): scope, operator interface, durable control, activation, local-only "
                "commit, peer admission, exit and retention.",
        "when": "before touching internal/emergency or the emergency admin interface; the "
                "byte format is Emergency-format.md.",
        "parts": [
            ("01-scope-interface-control.md", "Composition, scope, operator interface and control",
             21, 306, "for the all-origin composition, scope and irreversible outcomes, the "
                      "operator interface and the durable control record."),
            ("02-activation-commit-admission.md", "Activation, local-only commit and peer admission",
             307, 611, "for the activation sequence and fencing evidence, local-only commit "
                       "and visibility, and recovery-only admission of one peer."),
            ("03-exit-retention-gates.md", "Exit, retention, gates and validation",
             612, 919, "for the final barrier and explicit exit, retention and stop-writes, "
                       "format and implementation gates, and planned validation."),
        ],
    },
    "docs/spec/Checkpoints.md": {
        "rev": BASE,
        "dir": "docs/spec/Checkpoints",
        "what": "checkpoints, bootstrap and all-origin reclamation: the ordered closure "
                "checkpoint, publication, retention, the RC05 addendum (release, anchors, "
                "resync, layout) and the scoped v1 local implementation.",
        "when": "before touching internal/checkpoint, internal/retention, resync or source "
                "release; load only the part you need.",
        "parts": [
            ("01-closure-checkpoint-and-release.md", "Closure checkpoint, publication, retention, RC05 E1-E2",
             7, 354, "for the ordered closure checkpoint, publication and bootstrap, retention "
                     "and source release, and RC05 E1-E2 (release union, source release "
                     "record and stream anchor)."),
            ("02-rc05-policy-grants-resync-layout.md", "RC05 E3-E6: replica policy, grants, resync, layout",
             355, 745, "for the replica policy record, retention grant categories, resync "
                       "staging and the closure checkpoint field layout."),
            ("03-step-lists-and-v1-local.md", "D04/D05 step lists and the scoped v1 implementation",
             746, 1001, "for the D04 and D05 simulation step lists and the v1 local "
                        "checkpoint implementation (cut, authority, crash recovery, tests)."),
        ],
    },
    "docs/spec/Transactions.md": {
        "rev": BASE,
        "dir": "docs/spec/Transactions",
        "what": "the cross-volume transaction contract (unimplemented): placement, the "
                "application API, identity, ordering, transitions, recovery, durability, and "
                "the SN20 byte schemas and SN23 phase machine.",
        "when": "before touching internal/transactions, internal/origintxn or "
                "txconformance; load only the part you need.",
        "parts": [
            ("01-placement-api-identity-ordering.md", "Placement, API, identity and ordering",
             27, 370, "for placement, the application interface, object identity and hard "
                      "links, and ordering, records and protection."),
            ("02-transitions-recovery-durability.md", "Transitions, recovery, durability and failures",
             371, 625, "for state transitions and visibility, decision recovery and fencing, "
                       "durability and snapshots, and failure cases."),
            ("03-sn20-schemas-sn23-phases.md", "SN20 byte schemas and the SN23 phase machine",
             626, 961, "for the byte schemas and phase rules (SN20) and the phase machine "
                       "(SN23)."),
        ],
    },
    "docs/spec/Preferred-owner.md": {
        "rev": BASE,
        "dir": "docs/spec/Preferred-owner",
        "what": "periodic preferred ownership and cooperative handoff: measurement, decision "
                "rule, the resumable transition, and the SN14 placement wire addendum.",
        "when": "before touching internal/placement or the handoff path.",
        "parts": [
            ("01-measurement-decision-handoff.md", "Measurement, decision rule and handoff",
             26, 220, "for request measurement, the decision rule and limits, the resumable "
                      "cooperative transition and the verification boundary."),
            ("02-sn14-placement-wire.md", "SN14: placement wire, numbers and D9/D10",
             221, 680, "for the pinned numbers, wire encodings and D9/D10 (SN14 and later "
                       "addenda)."),
        ],
    },
    "spec/tla/README.md": {
        "rev": BASE,
        "dir": "spec/tla/models",
        "what": "the TLA+ models: what each checks, its bounds, fairness and recorded "
                "verification, from the fixed-owner model to the all-origin commitment "
                "model (dz3).",
        "when": "before running, citing or changing a model; load only that model's part.",
        "parts": [
            ("01-fixed-owner.md", "Fixed-owner replication model",
             39, 245, "for the fixed-owner model: recorded verification, checked contracts, "
                      "bounds and negative schedules."),
            ("02-ownership-transfer-and-takeover.md", "Ownership transfer and takeover during transactions",
             246, 634, "for the bounded ownership transfer model and takeover during "
                       "transaction recovery."),
            ("03-cross-volume-transactions.md", "Cross-volume transactions model",
             635, 924, "for the bounded cross-volume transaction model."),
            ("04-emergency.md", "Emergency activation and exit (nx3), EM10 and EM19",
             925, 1305, "for the emergency model, its all-origin entry and exit (EM10) and "
                        "the fourth-node placement transition (EM19)."),
            ("05-coordination-checkpoints-handles.md", "Coordination, checkpoints (qx3) and handles (px3)",
             1306, 1753, "for the coordination allocation, immutable checkpoint and handle "
                         "lifetime models."),
            ("06-transport-and-all-origin.md", "Transport incarnation and all-origin commitment (dz3)",
             1754, 2182, "for the transport endpoint incarnation model and the all-origin "
                         "commitment model with its RC06 extension."),
        ],
    },
    # Round 2 (task v55): parts are also held to 48 KiB, so the 54 KB fr3
    # and 65 KB RC02 sections are cut at ### headings.
    "docs/spec/Takeover.md": {
        "rev": BASE2,
        "dir": "docs/spec/Takeover",
        "what": "the all-origin ownership, fencing, takeover and closure recovery contract "
                "(safety spec, unimplemented): recovery unit and transition state machine, "
                "restart and readiness (R17), promotion and returning owner (fr3), full-cluster "
                "restart and accept-loss (RC04), the crash-transition controller (RC02), promise "
                "persistence and domain close (RC01), and the scoped fixed-owner v1 appendix.",
        "when": "before touching internal/takeover, internal/fence, the transition controller, "
                "promotion or accept-loss; load only the part that holds your section.",
        "parts": [
            ("01-recovery-unit-and-restart.md", "Recovery unit, state machine, R17 restart and exclusion",
             12, 484, "for the all-origin recovery unit and evidence, the transition state "
                      "machine, loss and composition boundaries, and R17 restart phases, owner "
                      "discovery and positive exclusion."),
            ("02-r17-streams-reconciliation.md", "R17: stream continuation, reconciliation and RC17",
             485, 913, "for old journal stream continuation and torn tails, ledger persistence, "
                       "origin-only and replica-only reconciliation and the RC17 decisions."),
            ("03-fr3-promotion-and-admission.md", "fr3: promotion, partner replacement and admission",
             914, 1453, "for the prospective pair, losing B, replacement membership, joint "
                        "node and replica-set admission (nr3, EM21) and returning owners."),
            ("04-rc14-rc15-rc04-accept-loss.md", "RC14/RC15 decisions; RC04 restart, report and accept-loss",
             1454, 1907, "for the RC14 and RC15 decisions, full-cluster restart, exclusion after "
                         "a cold reboot, the recovery evidence report and accept-loss."),
            ("05-rc04-generations-rc02-entry.md", "RC04 generations and loss record; RC02 entry and record",
             1908, 2417, "for recovery generations, request identity, the normal3 loss record, "
                         "R08/R09 steps, RC16, and RC02 entry and controller record layout."),
            ("06-rc02-steps-and-partner-trigger.md", "RC02: R10 step list, partner trigger and codecs",
             2418, 2764, "for the R10 transition step list, partner-trigger scoping (RC02b, SN04), "
                         "the coordination key codec, forwarded report and admin status."),
            ("07-rc09-rc12-rc01-promise-store.md", "RC09/RC12 decisions; RC01 promise persistence (P1)",
             2765, 3198, "for the RC09 controller skeleton, RC12 materialize and install, and "
                         "where a participant persists its promise (RC01 P1)."),
            ("08-rc01-close-and-notes.md", "RC01 P4-P7, decision summary, RC07 and RC08 notes",
             3199, 3571, "for promise monotonicity, session rights, the per-domain close "
                         "handshake, detected versus fence-completed records and RC07/RC08."),
            ("09-v1-authority-and-fence.md", "v1 appendix: authority, serving and native fence policy",
             3572, 4001, "for the fixed-owner v1 appendix: authority scope, explicit serving "
                         "authority and the native-vm-stop-v1 fence policy (SN18, SN19)."),
            ("10-v1-controller-and-validation.md", "v1 appendix: controller state, promises, rejoin, validation",
             4002, 4379, "for durable controller state, promise and history selection (SN24), "
                         "activation and rejoin, all-node reboot and validation obligations."),
        ],
    },
    "docs/spec/Replication-protocol.md": {
        "rev": BASE2,
        "dir": "docs/spec/Replication-protocol",
        "what": "the all-origin normal replication, commitment and visibility contract: roles "
                "and authority, sessions, serial grants, the commit and publication handshake "
                "with its R01 schemas, committed reads and the daemon wiring (R10, R11, R20), "
                "async delivery (R12, R21), readiness gating (R22) and the W1 wiring.",
        "when": "before touching internal/normalnode, the replication-serve path, async "
                "delivery or readiness; load only the part that holds your section.",
        "parts": [
            ("01-roles-grants-commit.md", "Roles, sessions, grants, commit and the R01 schemas",
             25, 447, "for roles and installed authority, sessions and reconnect, identities "
                      "and coverage, serial grants, the commit and publication handshake and "
                      "the R01 message schema addendum."),
            ("02-reads-and-daemon-wiring.md", "Committed reads; R10, R11 and R20 daemon wiring",
             448, 901, "for committed reads, caches and barriers, the all-origin adapter (R10), "
                       "the daemon wiring and serve path (R11) and 4r3 acceptance (R20)."),
            ("03-claims-recovery-async-obligations.md", "Claims, outside origins, retention and R12",
             902, 1338, "for claims and unknown results, outside origins and authority "
                        "transitions, retention and model obligations, and the R12 async "
                        "delivery obligations."),
            ("04-async-wiring-and-readiness.md", "Async delivery wiring (R21) and readiness gating (R22)",
             1339, 1638, "for the R21 async delivery wiring and the R22 readiness gating."),
            ("05-w1-wiring.md", "W1 wiring (first slice)",
             1639, 2125, "for the W1 wiring: replication-serve, its slices and the remaining W1 "
                         "work."),
        ],
    },
    "docs/spec/Simulation.md": {
        "rev": BASE2,
        "dir": "docs/spec/Simulation",
        "what": "the deterministic core simulation and its scenario lists: controlled "
                "execution, network, crash and pause, the concurrent observation oracle (iz3), "
                "and the takeover, promotion, restart, accept-loss, SN01, emergency, placement "
                "and snapshot scenarios.",
        "when": "before touching internal/sim, internal/compat/simtest or a scenario's step "
                "list; load only the part that holds the scenario.",
        "parts": [
            ("01-engine-oracle-takeover-faults.md", "Engine, observation oracle and faults F01, F02, F04",
             14, 476, "for controlled execution and replay, the network, crash and pause, "
                      "resource limits, the iz3 observation oracle and the RC01 takeover "
                      "fault scenarios."),
            ("02-r10-promotion-restart-accept-loss.md", "R10, R01/R04/R06, R07, R09 and R08 scenarios",
             477, 889, "for the transition crash (R10), promotion (R01, R04, R06), returning "
                       "owner (R07), full-cluster restart (R09) and accept-loss (R08) "
                       "scenarios."),
            ("03-sn01-r02-r03-r05.md", "SN01 scenario definitions: matrix, R02, R03, R05",
             890, 1285, "for the SN01 role rotation and three-primary matrix and the R02, R03 "
                        "and R05 scenarios."),
            ("04-f03-runner-sn24-emergency.md", "F03, F05, the random runner, SN24, M03, E01, E02",
             1286, 1744, "for F03, the random fault runner and its row mapping, transaction "
                         "closure takeover (SN24), mixed-version M03 and emergency E01/E02."),
            ("05-placement-and-snapshots.md", "Placement M01/F05 (EM18, EM21) and snapshots S01/S02",
             1745, 2062, "for the placement scenarios M01 and F05 and the snapshot scenarios "
                         "S01 and S02 (SN08)."),
        ],
    },
    "docs/spec/Normal-format.md": {
        "rev": BASE2,
        "dir": "docs/spec/Normal-format",
        "what": "the all-origin normal format 3.0 and its kind registry: canonical field "
                "encoding, envelope and creator identity, order and protection, sources and "
                "recovery, control bodies, async delivery, and the RC05, RC02, EM20, SN14 and "
                "SN20 kind addenda.",
        "when": "before touching internal/journal/record's normal3 codecs, a kind number or "
                "its golden bytes; load only the part that holds the kind.",
        "parts": [
            ("01-encoding-envelope-sources.md", "Encoding, envelope, kind registry, sources and seams",
             18, 408, "for canonical field encoding, the envelope and creator identity, the "
                      "kind registry (X01), order and protection, sources and the loss "
                      "recovery record, and the transport and observation seams."),
            ("02-control-async-release-transition.md", "Control bodies, vector, R12, RC05 and kinds 17-18",
             409, 777, "for the R01 control bodies, the independent literal vector, async "
                       "delivery (R12), release, anchor, policy and staging (RC05) and "
                       "transition kinds 17 and 18 (RC02)."),
            ("03-placement-and-transaction-kinds.md", "Placement kinds 28-29 and 20-23; transaction kinds 40-54",
             778, 1217, "for placement transition kinds 28 and 29 (EM20), placement kinds 20 "
                        "to 23 (SN14) and transaction kinds 40 to 54 (SN20, SN21)."),
        ],
    },
    # A frozen package note (history in the index), removed by d55 with its
    # package: drop this entry then. Its only ## heading is at line 896.
    "internal/viewcontrol/README.md": {
        "rev": "6540ad9d59ece6934c0fdfd0b076f770e0bb0f50",
        "dir": "internal/viewcontrol/README",
        "keep": 26,
        "split_on": "2026-12-22",
        "what": "the durable controller of the frozen 9p bridge's client views: tickets, "
                "leases, recalls, participant fences and their protected ledger, with the "
                "reasons behind each rule from the zq3 runs.",
        "when": "only when a task names internal/viewcontrol (the frozen 9p path, or its removal "
                "by d55); load only the part you need.",
        "topics": {
            "01-tickets-ledger-sources.md":
                "ticket families; the private ledger and per-domain fences; retained cut store "
                "(c45); source capture; acquisition and admission",
            "02-recall-scope-observations-advance.md":
                "recall scope (784); unstopped observer fence (w35); scoped expected-target "
                "recalls (e84, wf4); recall-free observation release (je4); guest-requested view "
                "advance (xf4); own observation leases (vj4); read-only OPEN (z94)",
            "03-reservations-acks-recycling.md":
                "dirty reservations, freeze and drain; STOPPED and unadopted exclusion; VIEW_POLL "
                "and VIEW_ACK answers; signed bounds; identity recycling (q64, f84); legacy and "
                "live family modes (uv4, vv4)",
            "04-stalled-participants-fences.md":
                "stalled recall participants (0a4): when, who, effect, runtime Facts, early "
                "DRAINED, permanence; retiring a fenced session (fh4); downgrade; limits",
            "05-diagnostics-tests-source-capacity.md":
                "recall history (ce4); BLOCKED reasons (2h4); what the tests use and do not prove; Source "
                "capacity and pressure refinement, with shared lease holders (q84)",
        },
        "parts": [
            ("01-tickets-ledger-sources.md", "Ticket families, ledger, cut store and sources",
             27, 94, "for ticket numbering, what the ledger retains, its schemas and fences, how "
                     "a source cut is captured and what a permit rechecks."),
            ("02-recall-scope-observations-advance.md", "Recall scope, observation leases and view advance",
             95, 395, "for which operation recalls which domain, and the releases, grants, CALLs "
                      "and OPENs that need no recall."),
            ("03-reservations-acks-recycling.md", "Reservations, polls and ACKs, bounds and recycling",
             396, 633, "for the dirty reservation and drain path, the answers to VIEW_POLL and "
                       "VIEW_ACK, resource bounds, and how tickets and families are retired."),
            ("04-stalled-participants-fences.md", "Stalled recall participants and fenced sessions",
             634, 840, "for fencing a guest session that stopped answering a recall, and for "
                       "retiring its rows on the operator's signature."),
            ("05-diagnostics-tests-source-capacity.md", "Recall diagnostics, tests and source capacity",
             841, 955, "for the recall and BLOCKED evidence in OBSERVE, the limits of the tests, "
                       "source credit, release closure and shared lease holders."),
        ],
    },
}


def source_lines(doc, rev):
    text = subprocess.run(["git", "-C", str(ROOT), "show", f"{rev}:{doc}"],
                          check=True, capture_output=True, text=True).stdout
    return text.splitlines(keepends=True)


def first_h2(lines):
    for n, _, _, _ in [h for h in cl.headings(lines) if h[1] == 2][:1]:
        return n
    raise ValueError("no ## heading")


def title_of(lines):
    return lines[0][2:].strip()


def section_names(lines, limit=10):
    """Plain names of the ## headings in lines (### when there is at most one
    ##), at most limit of them."""
    hs = cl.headings(lines)
    level = 2 if sum(1 for h in hs if h[1] == 2) > 1 else 3
    names = [cl.heading_text(h[2]).strip() for h in hs if h[1] == level]
    if not names:
        names = [cl.heading_text(h[2]).strip() for h in hs if h[1] == 2]
    if len(names) > limit:
        names = names[:limit] + [f"and {len(names) - limit} more"]
    return "; ".join(names)


def part_sections(cfg, name, moved, limit):
    """What a part holds: its configured topics, else its heading names."""
    return cfg.get("topics", {}).get(name) or section_names(moved, limit=limit)


def wrap(text, prefix="> ", width=78):
    """Fill text into lines of at most width; link texts are never broken."""
    text = re.sub(r"\[[^\]]*\]\([^)]*\)", lambda m: m.group(0).replace(" ", "\0"), text)
    out, cur = [], prefix
    for word in (w.replace("\0", " ") for w in text.split()):
        if len(cur) + len(word) + (cur != prefix) > width and cur != prefix:
            out.append(cur.rstrip() + "\n")
            cur = prefix
        cur += ("" if cur == prefix else " ") + word
    out.append(cur.rstrip() + "\n")
    return out


def part_header(cfg, doc_title, i, n, first, last, moved):
    name, title, _, _, when = cfg["parts"][i]
    parent = os.path.relpath(cfg["doc"], cfg["dir"])
    head = [f"# {doc_title}, part {i + 1} of {n}: {title}\n", "\n"]
    head += wrap(f"**What:** part {i + 1} of {n} of [{doc_title}]({parent}), lines {first}-{last} "
                 f"of the old single file, moved unchanged except rebased links (task v55). "
                 f"**When:** {when} **Sections:** {part_sections(cfg, name, moved, 6)}. {NOT_NORMATIVE}")
    return head + ["\n", MOVED]


def plan(doc):
    """Compute everything the split writes: {path: text} plus the anchor map."""
    cfg = dict(SPLITS[doc], doc=doc)
    src = source_lines(doc, cfg["rev"])
    keep = cfg.get("keep", first_h2(src) - 1)
    if not 1 <= keep < first_h2(src):
        raise ValueError(f"{doc}: keep {keep} must be before the first ## heading")
    parts = cfg["parts"]
    if parts[0][2] != keep + 1 or parts[-1][3] != len(src):
        raise ValueError(f"{doc}: parts must cover lines {keep + 1}-{len(src)}")
    for a, b in zip(parts, parts[1:]):
        if b[2] != a[3] + 1:
            raise ValueError(f"{doc}: gap or overlap between {a[0]} and {b[0]}")
    doc_title = title_of(src)
    n = len(parts)
    old = cl.headings(src)
    taken = {a for ln, _, _, a in old if ln > keep} & {"parts", "section-map"}
    if taken:
        raise ValueError(f"{doc}: old anchors {taken} collide with the index headings")
    # old anchor -> (part index, new anchor); headings by source line.
    where, headers = {}, []
    for i, (name, _, first, last, _) in enumerate(parts):
        moved = src[first - 1:last]
        head = part_header(cfg, doc_title, i, n, first, last, moved)
        headers.append(head)
        new = {ln - len(head) + first - 1: a for ln, _, _, a in cl.headings(head + moved)
               if ln > len(head)}
        for ln, _, _, a in old:
            if first <= ln <= last:
                where[a] = (i, new[ln])
        for line in moved:
            for a in cl.EXPLICIT.findall(line):
                where[a] = (i, a)
    files = {}
    from_dir = os.path.dirname(doc)
    for i, (name, _, first, last, _) in enumerate(parts):
        body = [rebase_line(l, from_dir, cfg["dir"], where, i, parts)
                for l in fence_aware(src[first - 1:last])]
        files[f"{cfg['dir']}/{name}"] = "".join(headers[i] + body)
    files[doc] = "".join(index_text(cfg, src, keep, old, where))
    return cfg, src, keep, files, where


def fence_aware(lines):
    """Yield (line, in_fence) so rebasing skips fenced code."""
    fence = None
    for line in lines:
        m = cl.FENCE.match(line)
        if m:
            if fence is None:
                fence = m.group(1)
            elif m.group(1) == fence:
                fence = None
            yield line, True
            continue
        yield line, fence is not None


def rebase_target(target, from_dir, to_dir, where, i, parts):
    if cl.SCHEME.match(target) or target.startswith("/"):
        return target
    path, sep, anchor = target.partition("#")
    if not path:
        if anchor not in where:
            return target
        j, new = where[anchor]
        return "#" + new if j == i else f"{parts[j][0]}#{new}"
    new = os.path.relpath(os.path.normpath(os.path.join(from_dir, path)), to_dir)
    if path.endswith("/") and not new.endswith("/"):
        new += "/"
    return new + sep + anchor


def rebase_line(item, from_dir, to_dir, where, i, parts):
    line, in_fence = item
    if in_fence:
        return line
    out, pos = [], 0
    for m in cl.CODE_SPAN.finditer(line):
        out.append(rebase_text(line[pos:m.start()], from_dir, to_dir, where, i, parts))
        out.append(m.group(0))
        pos = m.end()
    out.append(rebase_text(line[pos:], from_dir, to_dir, where, i, parts))
    return "".join(out)


def rebase_text(text, from_dir, to_dir, where, i, parts):
    def fix(m):
        target = m.group(1)
        new = rebase_target(target, from_dir, to_dir, where, i, parts)
        return m.group(0).replace("](" + target, "](" + new, 1)
    return cl.LINK.sub(fix, text)


def index_text(cfg, src, keep, old, where):
    doc, rel = cfg["doc"], os.path.basename(cfg["dir"])
    parts = cfg["parts"]
    out = [src[0], "\n"]
    out += wrap(f"**What:** {cfg['what']} **When:** {cfg['when']} **Parts:** {len(parts)}, in the "
                f"table below; every old section link lands in the section map at the end. "
                f"{NOT_NORMATIVE}")
    out += ["\n", KEPT_BEGIN] + src[1:keep] + [KEPT_END, "\n", "## Parts\n", "\n"]
    out += wrap(f"Split on {cfg.get('split_on', '2026-12-17')} (task v55) from this file at commit `{cfg['rev'][:8]}`. The "
                f"parts hold the rest of the old text unchanged except rebased links; "
                f"`python3 tools/docs/split_doc.py verify {doc}` proves it. Line numbers cited "
                f"elsewhere refer to the old single file: find them in the last column.", prefix="")
    out += ["\n", "| Part | Sections | Old lines |\n", "|---|---|---|\n"]
    for i, (name, title, first, last, _) in enumerate(parts):
        names = part_sections(cfg, name, src[first - 1:last], 99)
        out.append(f"| [{i + 1}. {title}]({rel}/{name}) | {names} | {first}-{last} |\n")
    out += ["\n", "## Section map\n", "\n"]
    out += wrap("Every heading of the old single file under its old anchor, so links to "
                "`#anchor` of this file keep working; follow the link to the part.", prefix="")
    out.append("\n")
    kept_anchors = {a for ln, _, _, a in old if ln <= keep}
    explicit = [a for line in src[keep:] for a in cl.EXPLICIT.findall(line)]
    for ln, level, raw, a in old:
        if ln <= keep:
            continue
        i, new = where[a]
        indent = "  " * max(0, level - 2)
        name = cl.heading_text(raw).strip().replace("[", "(").replace("]", ")")
        out.append(f"{indent}- <a id=\"{a}\"></a>[{name}]({rel}/{parts[i][0]}#{new})\n")
    for a in explicit:
        if a in kept_anchors:
            continue
        i, new = where[a]
        out.append(f"- <a id=\"{a}\"></a>[explicit anchor `{a}`]({rel}/{parts[i][0]}#{new})\n")
    return out


def split(doc):
    _, _, _, files, _ = plan(doc)
    for path, text in files.items():
        p = ROOT / path
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)
        print(f"wrote {path}: {text.count(chr(10))} lines")


def mask(line):
    return cl.LINK.sub("]()", line)


def body_after(text, marker):
    head, sep, body = text.partition(marker)
    return body if sep else None


def cite_token(doc):
    """The text that names doc in a citation: its file name, or parent/name
    for a generic name such as README.md."""
    name = os.path.basename(doc)
    if name.upper().startswith(("README", "INDEX")):
        return f"{os.path.basename(os.path.dirname(doc))}/{name}"
    return name


def citing_files(doc):
    """(Markdown files with a link that resolves to doc, every tracked file
    whose text names doc by cite_token); vendor/ and evidence/ excluded."""
    out = subprocess.run(["git", "-C", str(ROOT), "grep", "-l", "-I", "-F", os.path.basename(doc),
                          "--", ".", ":!vendor", ":!evidence"], capture_output=True, text=True).stdout
    target = (ROOT / doc).resolve()
    linking, naming = [], []
    for f in (x for x in out.split() if x):
        text = (ROOT / f).read_text(errors="replace")
        if cite_token(doc) in text:
            naming.append(f)
        if f.endswith(".md"):
            base = (ROOT / f).parent
            if any((base / t.partition("#")[0]).resolve() == target
                   for _, t in cl.links(text.splitlines())
                   if t.partition("#")[0] and not cl.SCHEME.match(t) and not t.startswith("/")):
                linking.append(f)
    return linking, naming


def size_problems(path, text):
    """A part or index must stay under MAX_PART_LINES lines and within
    MAX_PART_BYTES bytes (UTF-8), so it never lands in oversized-docs.txt."""
    found = []
    n, b = text.count("\n"), len(text.encode())
    if n >= MAX_PART_LINES:
        found.append(f"{path}: {n} lines, not under {MAX_PART_LINES}")
    if b > MAX_PART_BYTES:
        found.append(f"{path}: {b} bytes, over {MAX_PART_BYTES}")
    return found


def verify(doc):
    found = []
    cfg, src, keep, files, where = plan(doc)
    rel_dir = cfg["dir"]
    index = (ROOT / doc).read_text()
    lines = index.splitlines(keepends=True)
    if lines[0] != src[0]:
        found.append(f"{doc}: title differs from the source")
    kept = body_after(index, KEPT_BEGIN)
    if kept is None or KEPT_END not in kept:
        found.append(f"{doc}: kept-text markers missing")
    elif kept.partition(KEPT_END)[0] != "".join(src[1:keep]):
        found.append(f"{doc}: kept text differs from source lines 2-{keep}")
    moved_total = 0
    for i, (name, _, first, last, _) in enumerate(cfg["parts"]):
        path = ROOT / rel_dir / name
        if not path.is_file():
            found.append(f"{rel_dir}/{name}: missing")
            continue
        text = path.read_text()
        body = body_after(text, MOVED)
        want = src[first - 1:last]
        if body is None:
            found.append(f"{rel_dir}/{name}: moved-text marker missing")
            continue
        got = body.splitlines(keepends=True)
        if len(got) != len(want) or [mask(l) for l in got] != [mask(l) for l in want]:
            found.append(f"{rel_dir}/{name}: moved text differs from source lines {first}-{last} "
                         f"beyond link targets")
        if body != files[f"{rel_dir}/{name}"].partition(MOVED)[2]:
            found.append(f"{rel_dir}/{name}: link targets differ from the rebase of the source")
        moved_total += len(got)
        found += size_problems(f"{rel_dir}/{name}", text)
        if "> **What:**" not in "".join(text.splitlines(keepends=True)[:4]):
            found.append(f"{rel_dir}/{name}: no summary block")
    found += size_problems(doc, index)
    if moved_total + keep != len(src):
        found.append(f"{doc}: {keep} kept + {moved_total} moved lines != {len(src)} source lines")
    extra = sorted(p.name for p in (ROOT / rel_dir).glob("*.md")
                   if p.name not in {x[0] for x in cfg["parts"]})
    if extra:
        found.append(f"{rel_dir}: files not in the split: {extra}")
    have = cl.anchors(lines)
    old = {a for _, _, _, a in cl.headings(src)}
    old |= {a for line in src for a in cl.EXPLICIT.findall(line)}
    for a in sorted(old - have):
        found.append(f"{doc}: old anchor #{a} no longer resolves")
    cl._cache.clear()
    linking, naming = citing_files(doc)
    checked = [ROOT / doc] + [ROOT / rel_dir / p[0] for p in cfg["parts"]]
    checked += [ROOT / f for f in linking]
    for f in sorted(set(checked)):
        if f.is_file():
            found += cl.check_file(f, ROOT)
    cite = re.compile(re.escape(cite_token(doc)) + r"#([A-Za-z0-9_\-]+)")
    for f in naming:
        if f == doc or f.startswith(rel_dir + "/"):
            continue
        for n, line in enumerate((ROOT / f).read_text(errors="replace").splitlines(), 1):
            for a in cite.findall(line):
                if a not in have:
                    found.append(f"{f}:{n}: cites #{a}, which no longer resolves in {doc}")
    return found, len(src), keep, moved_total, len(checked)


def main(argv):
    if len(argv) == 3 and argv[1] == "split":
        split(argv[2])
        return 0
    if len(argv) >= 2 and argv[1] == "verify":
        docs = argv[2:] or list(SPLITS)
        bad = 0
        for doc in docs:
            found, total, keep, moved, checked = verify(doc)
            for p in found:
                print("FAIL", p)
            bad += len(found)
            if not found:
                print(f"OK {doc}: {keep} kept + {moved} moved lines = {total} source lines at "
                      f"{SPLITS[doc]['rev'][:8]}, {len(SPLITS[doc]['parts'])} parts; every old "
                      f"anchor resolves; links in {checked} files resolve")
        return 1 if bad else 0
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
