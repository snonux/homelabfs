// Package exit is the final barrier and explicit exit of an emergency
// (EM16, mr3; docs/spec/Emergency.md "Final barrier, coordination and
// explicit exit", Emergency-format.md D7).
//
// Controller drives one approved exit plan (action 5) through the registry
// phases EXIT_INTENT, PAIR_DURABLE, NORMAL_REQUIRED and EXIT_COMMITTED on
// top of the host-side control registry (internal/emergency/registry). Each
// move is one registry compare-and-swap against the exact current record,
// so the registry is the attempt's durable step record; the step store
// (StepStore) keeps every output a step produced before its CAS, so a
// resumed attempt publishes byte-identical objects. The six exit steps map
// onto the phases like this:
//
//  1. Start checks the plan and approval and CASes EMERGENCY_ACTIVE to
//     EXIT_INTENT (the exit intent). The EXIT_INTENT step then holds the
//     closure reservation and deny-default policy (Reserver) and freezes
//     new admissions on the survivor (Freezer).
//  2. The EXIT_INTENT step captures the final cut F with one kind-10
//     checkpoint per closure at F (Cutter).
//  3. Both prospective incarnations, the designated node's current launch
//     A and the admitted peer B, durably hold F (Participant.Hold). Their
//     two PairReceipts are verified (exact launch, the same checkpoint,
//     durable coverage of F) and the FinalCut (kind 15) object enters the
//     PAIR_DURABLE record.
//  4. The PAIR_DURABLE step rebuilds coordination as a new lineage
//     (Lineage; MemLineage is the coord memory backend) and reserves each
//     closure in it.
//  5. It derives one normal3 successor authority per closure (D7), binds
//     them in ExitPrepare (kind 16) with the exclusion set, and installs
//     them at A and B through recovery/transition.InstallLocal.
//  6. Each node persists NORMAL_REQUIRED as its MODE_INSTALL vector (A
//     writes it, B copies it byte for byte) and answers with a new
//     PairReceipt; the NORMAL_REQUIRED record cites ExitPrepare and the
//     vector. The NORMAL_REQUIRED step activates the closures in the new
//     lineage, CASes EXIT_COMMITTED with ExitCommitted (kind 17), has both
//     nodes durably record it, revalidates the activation and only then
//     releases the workload gates (ServingReady).
//
// A refused or interrupted step writes no registry record. An interruption
// anywhere resumes the same attempt (Run takes the plan and approval from
// the registry, never from the caller) and keeps the gates closed until
// the complete vector is revalidated. There is no local-only completion
// after a node persisted NORMAL_REQUIRED (Participant.Protect), and the
// exclusion set survives restart and every later authority
// (Participant.Admit, Participant.Rejoin).
//
// This is a PRE-zq3 simulation component: nothing wires it into the
// serving path, the daemon or the lab. Line references l.N without a
// document name are to docs/spec/Emergency.md.
package exit
