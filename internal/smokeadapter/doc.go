// Package smokeadapter is the deployment adapter of the Stage 2 smoke runner
// (docs/Live-smoke-runner.md). So far it is slice A1, the transport: bounded
// SSH to the two machines of a volume, with nothing taken from the operator's own
// SSH configuration, slice A2, the reads of preflight and L01, slice A3, create and
// L10 after a clean run, slice A4, the steps in which the probe writes, which are off
// unless the plan sets live.guest_writes, slice A5, L10 after a failed run, which is off
// unless it sets live.failed_run and deletes nothing, and of slice A6 the steps L07 and L08, which
// ask every replica, write nothing, and are off unless it sets live.replica_inspect. Preflight, L01 and L09 cannot pass yet, because nothing
// answers all they must prove; the receipt names what is missing. L10 can pass only if the
// plan sets live.daemon_facts; else it unmounts and then keeps daemon and volume. Serve refuses every other operation before anything is
// sent.
//
// Rules it keeps:
//
//   - Where to connect, as whom and with which host key is in the approved plan.
//     The login key comes from the agent alone. No jump host, no forwarding.
//   - Only the commands written in this package are sent. A caller chooses one and
//     gives it a time limit and stdin, never words of a command line.
//   - The end of a remote command is known only if ssh reports an exit status that
//     this command uses to certify its end. Everything else (a lost connection, a
//     deadline, too much output, any other status) is uncertain.
//   - Every command with effects says in its output that it did its work, or that it
//     failed and where; its status alone proves nothing. A script's last words begin with a
//     tag that only this one sending has.
//   - Nothing is removed that create did not make, and nothing after a failed run: one doubt, and all of it stays.
//   - A command with effects goes only to a machine whose system was looked at.
//   - Nothing here sends a command again whose end is unknown or that did its work. A
//     command that ended without changing anything, because something was in use, may
//     be tried again as a new attempt with its own number.
//   - A command with effects is recorded in the controller's state directory before it
//     is sent, under a lock for its volume, and one whose end is not
//     recorded stops every later one with effects on that volume, also in a later
//     process, until an operator has looked and recorded the end (reads go on).
package smokeadapter
