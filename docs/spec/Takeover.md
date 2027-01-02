# Ownership, fencing and takeover

> **What:** the all-origin ownership, fencing, takeover and closure recovery
> contract (safety spec; its parts exist as libraries, no daemon runs a takeover): recovery unit and transition state
> machine, restart and readiness (R17), promotion and returning owner (fr3),
> full-cluster restart and accept-loss (RC04), the crash-transition controller
> (RC02), promise persistence and domain close (RC01), and the scoped
> fixed-owner v1 appendix. **When:** before touching internal/recovery,
> internal/fencebroker, internal/coord reservations, promotion or accept-loss; load
> only the part that holds your section. **Parts:** 20, in the table below;
> every old section link lands in the section map at the end. This summary is
> not normative; the text below decides.

<!-- kept text below, unchanged (task v55) -->

Status: all-origin recovery contract, `gz3`, 2026-10-31. **No takeover runs in a
daemon.** Parts exist as libraries and in the simulator: `internal/recovery`
(`transition`, `fence`, `promise`, `selection`, `promotion`, `fullrestart`, `rejoin`
and others) and `internal/fencebroker`. The daemon uses some of them, such as the
promise floor, only under keys that are off by default. Each part below says what is implemented. (Until 2026-12-24 this line said
"Unimplemented", and the summary named packages that do not exist.)
This section and the linked [normal protocol](Replication-protocol.md) govern
normal recovery. The v1 appendix below preserves its original assumptions,
representation and bounded evidence; its storage-majority/single-owner-stream
rules are not an activation path for all-origin normal operation. The approved
[native fence policy](#approved-isolated-fence-policy-native-vm-stop-v1) remains
exactly as scoped there. This contract grants no installation, test, VM window,
production migration or loss-selection permission.

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `3f20c935`. The parts
hold the rest of the old text, moved unchanged except for links and corrected in places
since, so `split_doc.py verify` now lists differences. Line numbers cited elsewhere refer to the old single file: find them in
the last column. The corrections of 2026-12-24 (T2), where two texts contradicted each
other, are marked in place; most are in
[part 8](Takeover/08-rc01-close-and-notes.md#proofs-and-requests-in-the-steps-t2).

| Part | Sections | Old lines |
|---|---|---|
| [1. Recovery unit, state machine, R17 restart and exclusion](Takeover/01-recovery-unit-and-restart.md) | All-origin recovery unit and evidence; All-origin transition state machine; Worked source-coverage checks; Loss, restart and composition boundaries; All-origin restart and readiness addendum (R17) | 12-484 |
| [2. R17: stream continuation, reconciliation and RC17](Takeover/02-r17-streams-reconciliation.md) | Old journal stream continuation and torn tails (G-04, stream route); Ledger persistence for reconciliation (G-10); Codec dependency for R02; Origin-only and replica-only reconciliation; 7r3 clause-to-mechanism check; RC17 implementation decisions; Consistency with the dz3 model | 485-913 |
| [3. fr3: promotion, partner replacement and admission](Takeover/03-fr3-promotion-and-admission.md) | Vocabulary; Choosing the prospective pair (A', B'); Losing B while A stays continuous; Replacement B membership; Joint node and replica-set admission (nr3); Returning former A or B; No automatic failback; Restated scenarios | 914-1453 |
| [4. RC14/RC15 decisions; RC04 restart, report and accept-loss](Takeover/04-rc14-rc15-rc04-accept-loss.md) | RC14 promotion decisions; RC15 returning-owner implementation decisions; Full-cluster restart (gr3); Exclusion after a cold reboot; Manual recovery evidence report; Accept-loss command; Normal recovery generation and the emergency generation | 1454-1907 |
| [5. RC04 generations and loss record; RC02 entry and record](Takeover/05-rc04-generations-rc02-entry.md) | Generation-scoped request identity; Loss namespace in normal3; Normal3 loss record; R08 and R09 simulation step lists; RC16 implementation decisions; Consistency with the dz3 model; Which v1 controller rules stay normative; Entry into the transition; Controller record layout | 1908-2417 |
| [6. RC02: R10 step list, partner trigger and codecs](Takeover/06-rc02-steps-and-partner-trigger.md) | Transition step list (R10); Partner-trigger step scoping (RC02b); Closure-wide coordination key codec; Forwarded report and transition manifest; Admin status fields; Open after RC02 | 2418-2764 |
| [7. RC09/RC12 decisions; RC01 promise persistence (P1)](Takeover/07-rc09-rc12-rc01-promise-store.md) | RC09 controller skeleton decisions; RC12 materialize and install decisions; Where a participant persists its promise (P1) | 2765-3198 |
| [8. RC01 P4-P7, decision summary, RC07 and RC08 notes](Takeover/08-rc01-close-and-notes.md) | Graph rule for promise monotonicity (P4); A new incarnation cannot revive old session rights (P5); Per-domain close handshake (P6); Detected versus fence-completed records (P7); Proofs and requests in the steps (T2); RC01 decision summary; RC07 implementation notes; RC08 implementation notes | 3199-3571 |
| [9. v1 appendix: authority, serving and native fence policy](Takeover/09-v1-authority-and-fence.md) | Appendix: scoped fixed-owner v1 design and evidence; Authority and transition scope; Explicit serving authority; no clock lease assumption; Approved isolated fence policy: native-vm-stop-v1 | 3572-4001 |
| [10. v1 appendix: controller state, promises, rejoin, validation](Takeover/10-v1-controller-and-validation.md) | Durable controller state and resumable steps; Promise and history-selection rules; Activation, partner changes and rejoin; All-node reboot and exceptional recovery; Model and validation obligations | 4002-4379 |
| [11. The broker process](Takeover/11-broker-process.md) | The broker process, before it is built; `C3` at the node; The join record at the nodes | new |
| [12. The messages to a participant](Takeover/12-participant-messages.md) | Scope; The three messages; Refusals; Who may ask; A request at the node; The registry revision; Sizes; One request at a time; The takeover session; A restarted node; Gates that stay stopped; What the asker does | new |
| [13. Building the messages](Takeover/13-building-the-messages.md) | The steps of T6; The slices of step 6; Open | new |
| [14. The rights of a serving node](Takeover/14-the-rights-of-a-serving-node.md) | The rights are made at the install; The origin's choice; A stop in the middle; Every path of the origin; The transaction service | new |
| [15. The status of a takeover at a node](Takeover/15-the-status-of-a-takeover.md) | Why a node holds; An answer that cannot be read; Attempts; What a refusal needs; What ends an uncertain write; The plan of a takeover | new |
| [16. The steps at a serving node](Takeover/16-the-steps-at-a-serving-node.md) | What an asker can do here; An ask and its time; The place, and who goes first; The session at the node; The door of a serving node; Conditions; The cut | new |
| [17. Moving a replica beside a takeover](Takeover/17-moving-a-replica.md) | What replaces what; What `I6` stops; The point of no return; Who runs the attempt; A restart of A; Between `I3` and `I4`; After `I4`; Transactions; What the model shows; Conditions for `n15` | new |
| [18. Building the controller](Takeover/18-building-the-controller.md) | The slices of T9; the log of the asks; the controller up to `D5`; what a node says for `D1` and `D5`; 9d to 9f; T19, the close | 13 |
| [19. What a successor begins with](Takeover/19-the-successor.md) | T7, the view of a successor; The setting in the authority | new |
| [20. A return above a floor](Takeover/20-return-above-a-floor.md) | The floor; When it moves; The report; What C proves; What A checks; The graph; Limits | new |
| [21. A node that comes back](Takeover/21-a-node-that-comes-back.md) | The return of the lost node behind a takeover; The base of a second takeover; The cold start of all three; A daemon that was started again in its guest; A lost floor, a new key of the broker | new |
| [22. Nodes that start again under a mount](Takeover/22-nodes-that-start-again-under-a-mount.md) | C, B or all three reboot before a takeover: the steps of the operator, a call under way, what is refused | new |
| [23. A new partner beside an owner that stays](Takeover/23-a-new-partner.md) | B alone is lost, and A runs on: the attempt, the survey, what the owner looks at first, who joins, what else can fail, for the operator | new |
| [24. A node on a new disk](Takeover/24-a-new-disk.md) | The disk of a node is gone for good: why it keeps its ID, what the new disk lacks, for the operator, what is refused | new |
| [25. The third node is given up](Takeover/25-a-third-node-given-up.md) | C is gone and writes stand still: A and B go on by one command at A, and C comes back later, also on a new disk | new |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="all-origin-recovery-unit-and-evidence"></a>[All-origin recovery unit and evidence](Takeover/01-recovery-unit-and-restart.md#all-origin-recovery-unit-and-evidence)
- <a id="all-origin-transition-state-machine"></a>[All-origin transition state machine](Takeover/01-recovery-unit-and-restart.md#all-origin-transition-state-machine)
- <a id="worked-source-coverage-checks"></a>[Worked source-coverage checks](Takeover/01-recovery-unit-and-restart.md#worked-source-coverage-checks)
- <a id="loss-restart-and-composition-boundaries"></a>[Loss, restart and composition boundaries](Takeover/01-recovery-unit-and-restart.md#loss-restart-and-composition-boundaries)
- <a id="all-origin-restart-and-readiness-addendum-r17"></a>[All-origin restart and readiness addendum (R17)](Takeover/01-recovery-unit-and-restart.md#all-origin-restart-and-readiness-addendum-r17)
  - <a id="restart-scope-for-7r3-g-12"></a>[Restart scope for 7r3 (G-12)](Takeover/01-recovery-unit-and-restart.md#restart-scope-for-7r3-g-12)
  - <a id="restart-phases-and-readiness-mapping-g-05"></a>[Restart phases and readiness mapping (G-05)](Takeover/01-recovery-unit-and-restart.md#restart-phases-and-readiness-mapping-g-05)
  - <a id="owner-and-authority-discovery-g-06"></a>[Owner and authority discovery (G-06)](Takeover/01-recovery-unit-and-restart.md#owner-and-authority-discovery-g-06)
  - <a id="positive-exclusion-excluding"></a>[Positive exclusion (EXCLUDING)](Takeover/01-recovery-unit-and-restart.md#positive-exclusion-excluding)
    - <a id="exclusion-attestation-encoding"></a>[Exclusion attestation encoding](Takeover/01-recovery-unit-and-restart.md#exclusion-attestation-encoding)
  - <a id="old-journal-stream-continuation-and-torn-tails-g-04-stream-route"></a>[Old journal stream continuation and torn tails (G-04, stream route)](Takeover/02-r17-streams-reconciliation.md#old-journal-stream-continuation-and-torn-tails-g-04-stream-route)
    - <a id="torn-evidence-release"></a>[Torn-evidence release](Takeover/02-r17-streams-reconciliation.md#torn-evidence-release)
  - <a id="ledger-persistence-for-reconciliation-g-10"></a>[Ledger persistence for reconciliation (G-10)](Takeover/02-r17-streams-reconciliation.md#ledger-persistence-for-reconciliation-g-10)
  - <a id="codec-dependency-for-r02"></a>[Codec dependency for R02](Takeover/02-r17-streams-reconciliation.md#codec-dependency-for-r02)
  - <a id="origin-only-and-replica-only-reconciliation"></a>[Origin-only and replica-only reconciliation](Takeover/02-r17-streams-reconciliation.md#origin-only-and-replica-only-reconciliation)
  - <a id="7r3-clause-to-mechanism-check"></a>[7r3 clause-to-mechanism check](Takeover/02-r17-streams-reconciliation.md#7r3-clause-to-mechanism-check)
  - <a id="rc17-implementation-decisions"></a>[RC17 implementation decisions](Takeover/02-r17-streams-reconciliation.md#rc17-implementation-decisions)
  - <a id="consistency-with-the-dz3-model"></a>[Consistency with the dz3 model](Takeover/02-r17-streams-reconciliation.md#consistency-with-the-dz3-model)
- <a id="promotion-partner-replacement-and-returning-owner-fr3"></a>[Promotion, partner replacement and returning owner (fr3)](Takeover/03-fr3-promotion-and-admission.md#promotion-partner-replacement-and-returning-owner-fr3)
  - <a id="vocabulary"></a>[Vocabulary](Takeover/03-fr3-promotion-and-admission.md#vocabulary)
  - <a id="choosing-the-prospective-pair-a-b"></a>[Choosing the prospective pair (A', B')](Takeover/03-fr3-promotion-and-admission.md#choosing-the-prospective-pair-a-b)
  - <a id="losing-b-while-a-stays-continuous"></a>[Losing B while A stays continuous](Takeover/03-fr3-promotion-and-admission.md#losing-b-while-a-stays-continuous)
  - <a id="replacement-b-membership"></a>[Replacement B membership](Takeover/03-fr3-promotion-and-admission.md#replacement-b-membership)
  - <a id="joint-node-and-replica-set-admission-nr3"></a>[Joint node and replica-set admission (nr3)](Takeover/03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3)
    - <a id="em21-implementation-decisions"></a>[EM21 implementation decisions](Takeover/03-fr3-promotion-and-admission.md#em21-implementation-decisions)
  - <a id="returning-former-a-or-b"></a>[Returning former A or B](Takeover/03-fr3-promotion-and-admission.md#returning-former-a-or-b)
  - <a id="no-automatic-failback"></a>[No automatic failback](Takeover/03-fr3-promotion-and-admission.md#no-automatic-failback)
  - <a id="restated-scenarios"></a>[Restated scenarios](Takeover/03-fr3-promotion-and-admission.md#restated-scenarios)
  - <a id="rc14-promotion-decisions"></a>[RC14 promotion decisions](Takeover/04-rc14-rc15-rc04-accept-loss.md#rc14-promotion-decisions)
  - <a id="rc15-returning-owner-implementation-decisions"></a>[RC15 returning-owner implementation decisions](Takeover/04-rc14-rc15-rc04-accept-loss.md#rc15-returning-owner-implementation-decisions)
- <a id="full-cluster-restart-evidence-report-and-accept-loss-rc04-gr3"></a>[Full-cluster restart, evidence report and accept-loss (RC04, gr3)](Takeover/04-rc14-rc15-rc04-accept-loss.md#full-cluster-restart-evidence-report-and-accept-loss-rc04-gr3)
  - <a id="full-cluster-restart-gr3"></a>[Full-cluster restart (gr3)](Takeover/04-rc14-rc15-rc04-accept-loss.md#full-cluster-restart-gr3)
  - <a id="exclusion-after-a-cold-reboot"></a>[Exclusion after a cold reboot](Takeover/04-rc14-rc15-rc04-accept-loss.md#exclusion-after-a-cold-reboot)
  - <a id="manual-recovery-evidence-report"></a>[Manual recovery evidence report](Takeover/04-rc14-rc15-rc04-accept-loss.md#manual-recovery-evidence-report)
  - <a id="accept-loss-command"></a>[Accept-loss command](Takeover/04-rc14-rc15-rc04-accept-loss.md#accept-loss-command)
  - <a id="normal-recovery-generation-and-the-emergency-generation"></a>[Normal recovery generation and the emergency generation](Takeover/04-rc14-rc15-rc04-accept-loss.md#normal-recovery-generation-and-the-emergency-generation)
  - <a id="generation-scoped-request-identity"></a>[Generation-scoped request identity](Takeover/05-rc04-generations-rc02-entry.md#generation-scoped-request-identity)
  - <a id="loss-namespace-in-normal3"></a>[Loss namespace in normal3](Takeover/05-rc04-generations-rc02-entry.md#loss-namespace-in-normal3)
  - <a id="normal3-loss-record"></a>[Normal3 loss record](Takeover/05-rc04-generations-rc02-entry.md#normal3-loss-record)
  - <a id="r08-and-r09-simulation-step-lists"></a>[R08 and R09 simulation step lists](Takeover/05-rc04-generations-rc02-entry.md#r08-and-r09-simulation-step-lists)
  - <a id="rc16-implementation-decisions"></a>[RC16 implementation decisions](Takeover/05-rc04-generations-rc02-entry.md#rc16-implementation-decisions)
  - <a id="consistency-with-the-dz3-model-1"></a>[Consistency with the dz3 model](Takeover/05-rc04-generations-rc02-entry.md#consistency-with-the-dz3-model)
- <a id="crash-transition-controller-addendum-rc02"></a>[Crash-transition controller addendum (RC02)](Takeover/05-rc04-generations-rc02-entry.md#crash-transition-controller-addendum-rc02)
  - <a id="which-v1-controller-rules-stay-normative"></a>[Which v1 controller rules stay normative](Takeover/05-rc04-generations-rc02-entry.md#which-v1-controller-rules-stay-normative)
  - <a id="entry-into-the-transition"></a>[Entry into the transition](Takeover/05-rc04-generations-rc02-entry.md#entry-into-the-transition)
  - <a id="controller-record-layout"></a>[Controller record layout](Takeover/05-rc04-generations-rc02-entry.md#controller-record-layout)
    - <a id="controller-record-field-map"></a>[Controller record field map](Takeover/05-rc04-generations-rc02-entry.md#controller-record-field-map)
  - <a id="transition-step-list-r10"></a>[Transition step list (R10)](Takeover/06-rc02-steps-and-partner-trigger.md#transition-step-list-r10)
  - <a id="partner-trigger-step-scoping-rc02b"></a>[Partner-trigger step scoping (RC02b)](Takeover/06-rc02-steps-and-partner-trigger.md#partner-trigger-step-scoping-rc02b)
    - <a id="amendment-of-rc01-p6-for-partner"></a>[Amendment of RC01 P6 for PARTNER](Takeover/06-rc02-steps-and-partner-trigger.md#amendment-of-rc01-p6-for-partner)
    - <a id="sn04-implementation-decisions"></a>[SN04 implementation decisions](Takeover/06-rc02-steps-and-partner-trigger.md#sn04-implementation-decisions)
  - <a id="closure-wide-coordination-key-codec"></a>[Closure-wide coordination key codec](Takeover/06-rc02-steps-and-partner-trigger.md#closure-wide-coordination-key-codec)
  - <a id="forwarded-report-and-transition-manifest"></a>[Forwarded report and transition manifest](Takeover/06-rc02-steps-and-partner-trigger.md#forwarded-report-and-transition-manifest)
  - <a id="admin-status-fields"></a>[Admin status fields](Takeover/06-rc02-steps-and-partner-trigger.md#admin-status-fields)
  - <a id="open-after-rc02"></a>[Open after RC02](Takeover/06-rc02-steps-and-partner-trigger.md#open-after-rc02)
  - <a id="rc09-controller-skeleton-decisions"></a>[RC09 controller skeleton decisions](Takeover/07-rc09-rc12-rc01-promise-store.md#rc09-controller-skeleton-decisions)
  - <a id="rc12-materialize-and-install-decisions"></a>[RC12 materialize and install decisions](Takeover/07-rc09-rc12-rc01-promise-store.md#rc12-materialize-and-install-decisions)
- <a id="promise-persistence-and-positive-domain-close-addendum-rc01"></a>[Promise persistence and positive domain close addendum (RC01)](Takeover/07-rc09-rc12-rc01-promise-store.md#promise-persistence-and-positive-domain-close-addendum-rc01)
  - <a id="where-a-participant-persists-its-promise-p1"></a>[Where a participant persists its promise (P1)](Takeover/07-rc09-rc12-rc01-promise-store.md#where-a-participant-persists-its-promise-p1)
  - <a id="graph-rule-for-promise-monotonicity-p4"></a>[Graph rule for promise monotonicity (P4)](Takeover/08-rc01-close-and-notes.md#graph-rule-for-promise-monotonicity-p4)
  - <a id="a-new-incarnation-cannot-revive-old-session-rights-p5"></a>[A new incarnation cannot revive old session rights (P5)](Takeover/08-rc01-close-and-notes.md#a-new-incarnation-cannot-revive-old-session-rights-p5)
  - <a id="per-domain-close-handshake-p6"></a>[Per-domain close handshake (P6)](Takeover/08-rc01-close-and-notes.md#per-domain-close-handshake-p6)
  - <a id="detected-versus-fence-completed-records-p7"></a>[Detected versus fence-completed records (P7)](Takeover/08-rc01-close-and-notes.md#detected-versus-fence-completed-records-p7)
  - <a id="proofs-and-requests-in-the-steps-t2"></a>[Proofs and requests in the steps (T2)](Takeover/08-rc01-close-and-notes.md#proofs-and-requests-in-the-steps-t2)
  - <a id="rc01-decision-summary"></a>[RC01 decision summary](Takeover/08-rc01-close-and-notes.md#rc01-decision-summary)
  - <a id="rc07-implementation-notes"></a>[RC07 implementation notes](Takeover/08-rc01-close-and-notes.md#rc07-implementation-notes)
  - <a id="rc08-implementation-notes"></a>[RC08 implementation notes](Takeover/08-rc01-close-and-notes.md#rc08-implementation-notes)
- <a id="appendix-scoped-fixed-owner-v1-design-and-evidence"></a>[Appendix: scoped fixed-owner v1 design and evidence](Takeover/09-v1-authority-and-fence.md#appendix-scoped-fixed-owner-v1-design-and-evidence)
- <a id="authority-and-transition-scope"></a>[Authority and transition scope](Takeover/09-v1-authority-and-fence.md#authority-and-transition-scope)
  - <a id="allocation-is-separate-from-activation"></a>[Allocation is separate from activation](Takeover/09-v1-authority-and-fence.md#allocation-is-separate-from-activation)
- <a id="explicit-serving-authority-no-clock-lease-assumption"></a>[Explicit serving authority; no clock lease assumption](Takeover/09-v1-authority-and-fence.md#explicit-serving-authority-no-clock-lease-assumption)
- <a id="approved-isolated-fence-policy-native-vm-stop-v1"></a>[Approved isolated fence policy: native-vm-stop-v1](Takeover/09-v1-authority-and-fence.md#approved-isolated-fence-policy-native-vm-stop-v1)
  - <a id="pinned-fence-artefact-formats-sn18"></a>[Pinned fence artefact formats (SN18)](Takeover/09-v1-authority-and-fence.md#pinned-fence-artefact-formats-sn18)
  - <a id="broker-state-machine-sn19"></a>[Broker state machine (SN19)](Takeover/09-v1-authority-and-fence.md#broker-state-machine-sn19)
  - <a id="profiles-and-reserved-decisions"></a>[Profiles and reserved decisions](Takeover/09-v1-authority-and-fence.md#profiles-and-reserved-decisions)
- <a id="durable-controller-state-and-resumable-steps"></a>[Durable controller state and resumable steps](Takeover/10-v1-controller-and-validation.md#durable-controller-state-and-resumable-steps)
- <a id="promise-and-history-selection-rules"></a>[Promise and history-selection rules](Takeover/10-v1-controller-and-validation.md#promise-and-history-selection-rules)
  - <a id="sn24-implementation-decisions"></a>[SN24 implementation decisions](Takeover/10-v1-controller-and-validation.md#sn24-implementation-decisions)
- <a id="activation-partner-changes-and-rejoin"></a>[Activation, partner changes and rejoin](Takeover/10-v1-controller-and-validation.md#activation-partner-changes-and-rejoin)
- <a id="all-node-reboot-and-exceptional-recovery"></a>[All-node reboot and exceptional recovery](Takeover/10-v1-controller-and-validation.md#all-node-reboot-and-exceptional-recovery)
- <a id="model-and-validation-obligations"></a>[Model and validation obligations](Takeover/10-v1-controller-and-validation.md#model-and-validation-obligations)
- <a id="the-broker-process-before-it-is-built"></a>[The broker process, before it is built](Takeover/11-broker-process.md#the-broker-process-before-it-is-built)
- <a id="the-messages-to-a-participant"></a>[The messages to a participant (T6)](Takeover/12-participant-messages.md#scope)
