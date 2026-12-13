// Package activation is the emergency activation controller (EM12, lr3):
// it drives one approved activation plan through PLANNED, EXCLUDING,
// SELECTING, LOCAL_DURABLE, ACTIVATING and EMERGENCY_ACTIVE
// (docs/spec/Emergency.md "Activation sequence and fencing evidence") on
// top of the host-side control registry (internal/emergency/registry).
//
// Each controller phase is one registry phase (Phase). Every move is one
// registry compare-and-swap against the exact current record, so the
// registry is the durable step record of the attempt; the step store
// (StepStore) only keeps the outputs a step produced before its CAS, so a
// resumed attempt publishes byte-identical objects:
//
//   - Start (PLANNED) checks the plan and approval (digest, action, window,
//     CAS predecessor) and CASes ENROLLED or EXIT_COMMITTED to INTENT.
//   - INTENT installs the coordination emergency mirror (G5) and CASes to
//     EXCLUDING; the registry checks the mirror.
//   - EXCLUDING obtains one LaunchEvidence (kind 8) per proposed launch and
//     verifies it through em.CheckLaunchEvidence with the configured
//     verifier. Without one the refusing production default applies, so
//     production never passes EXCLUDING (D11). The verified objects enter
//     the SELECTING record as evidence. Each step reads the broker guard
//     once and confirms it before storing output and before its CAS; every
//     later step requires the cited evidence to match the current guard
//     (continuing coverage), so a guard change makes the attempt wait.
//   - SELECTING runs recovery/selection over the full all-origin survey of
//     every scope closure; a block returns a recovery/evidence report and
//     waits. A selected cut becomes one Selection (kind 3) and its E_IMPORT
//     bodies (kind 131), synced on the designated node before the
//     LOCAL_DURABLE record cites the Selection.
//   - LOCAL_DURABLE CASes to ACTIVATING; ACTIVATING replays behind gates
//     through the Activator and CASes to EMERGENCY_ACTIVE with the
//     designated node's new launch as the current launch.
//
// A refused step writes nothing: the registry, its stores, the step store,
// coordination and the local stores stay as they were. Resume (Run) takes
// the plan and approval from the registry record, never from the caller,
// so it cannot enlarge the attempt's authority, and it waits once the
// approval window has closed.
//
// This is a PRE-zq3 simulation component: nothing wires it into the
// serving path, the daemon or the lab. Line references l.N without a
// document name are to docs/spec/Emergency.md.
package activation
