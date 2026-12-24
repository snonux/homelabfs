// Package promise is the node-local transition promise store (RC07,
// docs/spec/Takeover.md "Promise persistence and positive domain close
// addendum (RC01)", P1 to P3).
//
// The store lives in the control root under
// promise-v1/<cluster>/<recovery-generation>/<volume>/ and holds two kinds of
// exclusive, never-rewritten entries: promise files (HFSNPRM, the exact
// canonical TransitionPromise body) and etcd-derived counter files (HFSNPRC).
// A volume's floor is its highest promise file and highest counter file; its
// effective counters are the larger (Epoch, Term) of the two. A volume
// directory may also hold one retirement entry (HFSNPRR, retired.hfsr, P1d):
// Retire writes it when the node installs a kind 19 that supersedes an
// authority over the volume, and from then on Closed and Promise refuse
// every authority of the generation over that volume, whatever its epoch.
// Other closures' volumes in the same generation are not affected.
//
// Open makes durable and loads every floor before anything else may use the
// store. Startup then
// completes each volume's startup floor from the stream evidence copies and a
// linearizable etcd grant (P3); until it has, the volume refuses every promise
// and every authority (fail closed). Promise applies the P2 order and writes
// and syncs a file for every volume of the predecessor authority before it
// returns Accepted: callers acknowledge only after that. Closed reports
// whether an authority is closed by a stored floor; authz uses it to refuse
// frames and sessions bound to an authority below the floor (P5) or over a
// retired volume.
//
// Damage (a partial, undecodable, misnamed or crossed entry) quarantines that
// volume only; the store never repairs it. Any I/O failure while writing
// poisons the Store: a new Store must be opened (normally after a restart).
// The store promises nothing about other nodes, exclusion or activation.
package promise
