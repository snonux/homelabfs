# CSI export supervisor

Part of [CSI](CSI.md#servingready-and-what-the-export-answers), whose rule "Always
answering" it implements (task `ta5`, `internal/daemoncli/supervise.go`). **Off by
default:** nothing runs it but the command

```sh
homelabfs nfs-supervise --config FILE --disposable-validation
```

It needs the NFS keys with [`nfs_csi`](Configuration.md#nfs-csi) and the directory that
`nfs-csi-init` made. `nfs-serve` alone behaves as before. Not used on any host yet.

## What it does

It runs `nfs-serve` with the same configuration as its child. When that process is
gone, for whatever reason, or was never able to start, the supervisor itself answers on
the same address and port like `nfs-serve --refuse-all`: every volume call gets
`NFS3ERR_IO`. That is the dead-man's rule of the
[NFS7 window plan, §5.3](../lab/NFS7-window-plan.md#5-665s-guard-adapted-to-hard-mounts-on-rocky).

| Event | Result |
|---|---|
| The daemon exits or is killed, also cleanly but unasked | Refuse-all at once. It is **not** restarted by itself |
| The daemon does not start, or the volume cannot be opened | Refuse-all |
| The daemon is not ready within 2 min, or its ready line names another export | It is ended and reaped, then refuse-all |
| SIGHUP while refusing | The configuration and the volume's stale socket are checked. If that fails, refuse-all goes on without a pause; else the daemon is started |
| SIGHUP while the daemon serves | Planned restart: SIGTERM, then a new daemon. The guest waits and gets no `NFS3ERR_IO`. If the old one does not end cleanly: refuse-all |
| SIGTERM or SIGINT | Refused while any stage is recorded, in whatever state, or the records cannot be read. Else it ends the daemon, looks again, and exits 0. A stage that was recorded meanwhile brings the daemon back |
| SIGUSR1 | Passed to a serving daemon (fail for good) |
| The supervisor is killed | The daemon goes on. The next supervisor waits until it ends, then refuses. A killed supervisor that was refusing leaves nobody answering until the next one starts, which starts the daemon |

A daemon that gets SIGTERM and does not end gets SIGQUIT (a goroutine dump in the log)
after 30 s and SIGKILL after 30 s more: its listener is closed by then, so the guest
would wait without end.

**Why not restart at once after a crash.** The gap would be shorter and the guest would
keep its unwritten pages; with `NFS3ERR_IO` it drops them and reports the error to
`fsync`. Data that `fsync` confirmed is safe either way. But a daemon that died has shown
that something is wrong, and a loop of crashes would let writes through between
them. Default taken: refuse, tell, and let an operator decide.

## Never two servers

- `supervisor.lock` in the `nfs_csi` directory admits one supervisor.
- Every daemon under `nfs_csi` holds the lock on that directory for its whole life. The
  supervisor holds the same lock as long as it answers itself. It takes the lock
  only after its child was reaped, and gives it up only to start the child, when its own
  listener is closed. If another process has the lock, it answers nothing and
  waits, also if that daemon hangs: it never signals a process it did not start.
- The kernel gives an address and port to one listener. If something else has it, the
  supervisor tries again every second and says so.
- While it holds the lock nobody can record a stage, so its look at the records is
  final. The look before a daemon is stopped is not, hence the second one.
- `nfs-serve --refuse-all` started by hand takes no lock. The port alone keeps it apart.
- On SIGHUP the address, client, node, volume, directories, cluster, worker and view must
  be the supervised ones. Other settings, such as certificate paths, may be corrected.

## The stale admin socket

A killed daemon leaves its [admin socket](Administration.md#socket-and-authentication),
and the next one refuses to start (NFS6-F1). The supervisor removes it before it starts
the daemon, only if all of this holds:

1. it has the records' lock and the volume's lifecycle lock (`volume.json`), which every
   process that makes this socket holds until it has closed it;
2. the path is a socket of the daemon's uid, and a connection to it is refused.

Otherwise the socket stays and the supervisor refuses. `nfs-serve` still never removes it.

## What the operator sees

- One JSON line on standard output per change: `supervisor` (`serving`, `refusing`,
  `waiting` for another daemon, `unanswered` if it cannot listen), `listen`, `client`,
  `volume_id`, `pid` of the daemon, `reason`.
- Errors in the log on standard error, repeated every minute while the export is not
  served. Only `waiting` and `unanswered` can mean that nobody answers.
- The daemon's own error is in the same log; `reason` has its exit status.
- `stop` in the directory says `killed` after refuse-all, also if the daemon before
  it stopped cleanly.

To end a supervisor whose records are lost or broken there is only SIGKILL, after the
operator has made sure that no guest has the export mounted.

Whatever starts the supervisor must not kill it after a refused stop. A host shutdown
does that, and is therefore covered by the operator's procedure only.

## Open

- **No host API while refusing.** The driver then gets no answer about the export, so it
  does not unmount ([rule 2](CSI.md#unmounting-bounded-retry-never-forced)), and pods stay in
  `Terminating` until the daemon is back. A guest administrator can unmount by hand, but
  only the daemon can end the stage. A refusing server with `Status` and `Unstage` would
  solve this.
- **A daemon that runs but hangs** after it was ready is not detected, and neither is
  one whose close hangs after a SIGTERM that did not come from the supervisor. A
  probe that can take a busy daemon for a dead one would itself cut the data path.
- The service files for FreeBSD (`rc.d`) and an alarm on `refusing`.
- FreeBSD: compiled and vetted, not run.
