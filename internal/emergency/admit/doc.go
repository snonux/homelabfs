// Package admit is recovery-only admission and revocation of one named peer
// during an emergency (EM15; Emergency.md "Recovery-only admission of one
// named peer", SEC05).
//
// Controller runs on the designated survivor. Admit turns an approved admit
// plan into exactly one recovery-only Grant on the registry: every field of
// the grant is derived from the plan and the current Control, so a repeated
// request publishes the identical bytes. The steps are: hold the transfer
// pins, publish by registry CAS, list the grantee in the coordination
// mirror, install the session policy. Revoke publishes the Revocation
// first, then closes sessions, then updates the mirror, and never touches
// the transfer pins: only ReleasePins with an explicit reconciliation
// releases them, and the clock is read only for the approval window. Every step is
// idempotent, so a crash at any step is resumed by repeating the request.
// Revalidate and Resume recheck the exact grant and launch on reconnect and
// restart.
//
// Peer runs on the admitted member. OpenPeer needs the boot gate to bar the
// node (gate.Decide) and the exact current grant for exactly this launch.
// A Peer never serves, advertises readiness, originates, votes or ACKs
// normal work. Reclassify quarantines divergent old suffixes (the plans of
// recovery/rejoin) before anything is staged; StageBaseline stages the
// paired clean baseline through the RC21 receiver's private gated staging
// and never installs it; SuffixStage receives the pinned ordered suffix
// into a private directory and derives its coverage from verified durable
// files alone.
//
// PRE-zq3: nothing here is wired into transport, the daemon or serving, and
// nothing runs in the lab. Installing staged state, the final barrier and
// the exit are EM16.
package admit
