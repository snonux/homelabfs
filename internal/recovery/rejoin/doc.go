// Package rejoin is the returning former A or B of an all-origin closure
// (task RC15 of the recovery split; docs/spec/Takeover.md "Returning former A
// or B" and "No automatic failback").
//
// A former A or B boots RECOVERING in a new launch with workloads and
// publication inhibited; Begin refuses a node the successor authority still
// names (that is a 7r3 restart). Classify assigns every frame of each old
// local stream (segment.ReadOriginLocal, decoded by Decode) one of the four
// classes against the installed successor manifest:
//
//   - REQUIRED_SOURCE: referenced, pinned, inside a manifest source prefix
//     held by this node, a selected grant, the adopted choice, or evidence of
//     a slot the cut resolved by an adopted durable COMMIT or DECLINE; kept;
//   - COVERED: byte-identical to a copy verified durable elsewhere; kept;
//   - DIVERGENT_SUFFIX: evidence of a slot resolved NO_EFFECT by sealed
//     closed absence or never selected, a grant past the cut, an unbound
//     frame after the first divergent frame, or a torn final frame that
//     passes the G-04 test;
//   - CONFLICT: a durable COMMIT the cut did not adopt, a DECLINE of a
//     committed slot, another grant at a selected serial, a contradicting
//     selection, a torn tail some retained assertion reaches, or a divergent
//     frame followed by a kept one (it cannot leave without a hole).
//
// Any CONFLICT quarantines (both copies preserved, nothing moved). Otherwise
// Preserve hands each divergent suffix to segment.QuarantineOriginSuffix,
// which renames it unchanged into origin-v3/divergent-evidence/ and lets the
// stream continue at Plan.From under the new launch. CatchUp then runs
// bounded passes (R15 receiver, R16 sender) over the predecessor history,
// under the binding HistoryBinding derives from the successor manifest's
// predecessor hashes, until the node is a passive eligible replica.
//
// Limitations (W1): catch-up of successor-configuration streams and of
// writes after activation, installing the successor configuration, a
// launch-exact source holder check, and the node's derived state past the
// selected cut (applied tree, published view) are not handled here. Eligible and AdmitPair never grant A:
// failback is kz3 demand handoff only.
//
// Pre-zq3: nothing here is wired into the daemon or serving. The state is
// RAM only; every step it drives is idempotent on disk, so a crash restarts
// the rejoin in a new launch. Simulator evidence: simtest
// trace_rejoin_test.go (R07).
package rejoin
