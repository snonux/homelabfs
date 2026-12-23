# Review of ta5 (nfs-supervise): exclusivity and crash

**Review round 2**, of `60f5ec8` (fixes in `b33d3ed`). Scope: the fixes of round 1's B1 to B3
and the seven attacks asked for. Report only; I wrote none of the code.

**Verdict: PASS.** B1, B2 and B3 are fixed. I never saw two servers or lost acknowledged data.
Fix N1 and N2 before a canary uses this.

## Checks run

All in a Linux container with processes of the test binary. No lab host. FreeBSD only vetted.

| Check | Result |
|---|---|
| Author's supervisor, CSI and key tests, `-race`, `HOMELABFS_FUSE_INTEGRATION=1` | ok, 70 s |
| B1: typo in the configuration, SIGHUP to a healthy daemon | Guest got 0 before and after; no change of state |
| B2: missing `volume_dir`, its parent, `control_dir`, `nfs_csi` file | Refuses in all four |
| B3a: volume that hangs at the start (FUSE; bound shortened from 10 s to 2 s) | Refuses, one listener, reason names the disk |
| B3b: daemon that survives SIGKILL | `unanswered` with PID, reminders go on, no listener |
| Kill storm, 36 s, now with 87 configuration changes and SIGHUP | 97 rounds, at most 1 listener, 80 acknowledged creates, 0 lost, 17 `NFS3ERR_IO` |
| 8 planned restarts under load | 8 creates, no error, 0 lost, longest wait 0.08 s |
| Stage against stop, 10 races | 10 exits, none with a stage recorded |
| Supervisor killed during the daemon's start, 20 times | Daemon survived 20 of 20 (round 1: 13 died) |

I did not repeat the author's 15 deliberate faults.

## The seven attacks

1. **Refuse-all while the volume's lock is unknown: held.** Worst case tried: a living daemon
   whose supervisor was killed, no `nfs_csi` directory, a volume that hangs, two new
   supervisors. Both said `unanswered` (port taken) and the guest got 0 from the daemon. After
   the daemon was killed, one refused; one listener throughout. Two supervisors without the
   directory, then its repair and SIGHUP: also one listener, and the daemon served. A blind
   supervisor beside a healthy one took the port in a planned restart (at the 2nd of up to 12),
   so the guest is refused. The spec says so ("start only one"); it is not a second server.
2. **A daemon that wakes after SIGKILL: held.** The supervisor starts nothing until the
   process is reaped. After the release: one listener at most, then `refusing`. See N3.
3. **The abandoned look: held.** Five SIGHUPs against a hung disk: 11 descriptors before,
   during and after; the volume's lock was free after the release; the next SIGHUP served.
   By reading: the slot stays taken until the look ends, so no daemon can start beside it, and
   a late `nfs_csi` handle is closed. See N4.
4. **The configuration read twice: one gap,** N1.
5. **The ready line: held** (20 of 20, above).
6. **A stop refused because the directory is missing: there is a way out.** `nfs-csi-init`,
   SIGHUP, SIGTERM: exit 0. It is right only if no guest has a mount; the reason line says so.
   It does delay a host shutdown until the host's own limit kills it, as the spec says.
7. **`nfs_ready_timeout_ms`: no fault.** 1 s to 24 h, no overflow, read again at each start.

## BLOCKING

None.

## NON-BLOCKING

Fix before a canary:

- **N1. A stop can be accepted although a stage is recorded.** If `dir` in the `nfs_csi` file
  changes after the last check and before the new daemon reads the file, the daemon uses the
  other directory, and `checkReady` does not notice. Seen with the real daemon: a stage recorded
  there, then SIGTERM: exit 0, "no stage is recorded and nothing answers now", no listener. The
  records' lock is then not the daemon's either. Not blocking: the window is only the start of
  a process, the edit is one that SIGHUP forbids, and it is older than these fixes. Suggested:
  accept the ready line only if the supervisor's own `flock` on its `dir` fails because it is
  held, or put `dir` into the ready line.
- **N2. SIGHUP still stops a healthy daemon that cannot start again** if the damage is not in
  the configuration. Seen for a missing `node.json`, `volume.json` with mode 0644, a torn records
  file and a renamed `volume_dir`: guest 0 before, 5 after. All can be read while the daemon
  runs, so the comment on `check` ("everything about the configuration that would refuse a
  start ... as far as it can be known") promises more than it does. Suggested: also read
  the node identity, `inspectVolume` and the stages there.

Others:

- **N3. `serving` can be false.** A daemon killed from outside (out of memory, an operator)
  with a thread that hangs in the kernel answers nothing, but the state stays `serving`
  without a reminder. SIGHUP then gave `unanswered`. The spec's open point covers a hung
  daemon, not this one; an alarm on "every state but `serving`" misses it.
- **N4. A supervisor killed while one of its looks hangs** keeps its lock and its listening
  port until the disk answers. The guest connects and gets no reply, and the next supervisor
  ends with "another supervisor". It worked once the disk was back. Worth a line in the spec.
- **N5. Busy loop when the log reader is dead.** While waiting for another daemon, each
  "signal ignored" line raises SIGPIPE, which is logged again: 6 s of CPU in 4 s. By reading,
  the same happens while starting or ending, and a full signal queue may lose a SIGTERM or
  SIGHUP. Older than these fixes. Suggested: never log SIGPIPE.
- **N6. A dead log reader makes a planned restart fail:** the daemon writes to the same
  standard error, died of "broken pipe", and the guest got 5. By reading, a new start fails
  the same way until the supervisor itself is replaced. The service file must know this.
- **N7. The stop file can say `clean` after refuse-all:** a supervisor that refused without a
  usable `nfs_csi` file and was then killed left `clean`, and the next daemon reported it.
  `nodemount` then may call a slow unmount a defect. After a late `attach` it could write
  `killed`.
- A SIGTERM sent to daemon and supervisor together still gives the guest 5; the spec now
  states it (`KillMode=process`).

## Trial merge

Of `60f5ec8` with `origin/main` (`8b6fb3d`), then `origin/sb5-csi-command` (`3c360bf`). Not pushed.

- Conflicts are text only. With main: the usage line in `cli.go`, two places in `config.go`
  (keep both keys: `nfs_ready_timeout_ms` and `metrics`), `docs/Index.md`. With sb5: the open
  points in `docs/spec/CSI.md` (drop "Who keeps a refuse-all server up", which ta5 answers) and
  `docs/Index.md`.
- Merged tree: `go vet` on Linux (affected packages) and FreeBSD (`daemoncli`, `admin`,
  `cmd/homelabfs`) clean; `golangci-lint` on `daemoncli` and `admin` 0 issues; the whole of
  `daemoncli` with `-race` and FUSE ok (123 s); `csicommand`, `csidriver`, `csihostapi`,
  `csihost`, `csirecord`, `admin`, `nodemount` ok. Links and document sizes ok.
- **The merge will fail one check:** `doc_index.py check`, 201 lines with a limit of 200. Main
  is at 200 and ta5 adds one. Whoever merges must free a line.

## Verdict

**PASS**
