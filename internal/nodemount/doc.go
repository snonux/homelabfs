// Package nodemount mounts, checks and unmounts the local NFS guest mounts of
// a worker node and keeps durable records of them (task ua5). It implements
// docs/spec/CSI.md "Staging: the NFS mount" (steps 2, 4 and 5), "Unmounting:
// bounded retry, never forced" and the K04 identity rule. It contains no CSI
// or Kubernetes code, nothing in the daemon imports it, and it does nothing
// until a caller opens a Manager. Only the option rule (options.go) builds on
// other systems than Linux.
//
// Rules it keeps:
//
//   - Only "umount -i TARGET" is ever run: no -f, no -l, no fallback.
//   - A mount or umount child is never killed and never doubled. A call that
//     gives up waiting leaves the child running; later calls join it, also
//     after a driver restart: the child inherits an flock on a file in the
//     state directory, and that lock, not a PID, says whether it still runs.
//   - EBUSY is retried once a second for at most 15 s from the first attempt,
//     and only if the export authority changed since the mount was made. There
//     is one such window per mount and authority. It is stored on
//     CLOCK_BOOTTIME before the first attempt, so a restart does not renew it.
//   - Every intent is synced before its child starts, and every wait is kept in
//     the record, logged and passed to Config.Observe.
//   - A mount that is not exactly what was asked for is refused and unmounted
//     by the same rule, also a bind of the local directory after the staged
//     mount vanished. A mount the records do not explain is preserved.
//   - The end of the umount and the end of the superblock are recorded apart.
//     The window and gate G8 are about the first (docs/spec/CSI.md rule 7).
//
// The caller (the node service, internal/csidriver) keeps the rest: ServingReady, the claim,
// Stage and Unstage at the host, and the guest filter check.
package nodemount
