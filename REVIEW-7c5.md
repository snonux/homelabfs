# Review of 7c5: what the supervisor still lacked

Independent review, report only. Reviewed head: `387a80b` of `7c5-supervisor-next` (main
merged, `runNFSCSIServe` split); the first half was read at `fd2404f4` and compared again.

**Verdict: PASS.** Nothing blocking. Thirteen non-blocking findings, N1 to N13.

## Checks run

- `go test -race` of `daemoncli`, `csihost`, `csirecord`, `nfsfront`, `metrics`, `admin` with
  FUSE and a real promtool (0.307.3): pass. `go vet ./...`, also for FreeBSD on the four
  changed packages: clean. The three documentation checks: OK.
- Attack tests of my own (not committed), a private systemd as PID 1 with the real unit, and
  the `rc.d` script under FreeBSD's own `rc.subr` (stable/14, on Linux with stubs for `ps`,
  `daemon(8)` and the binary). `daemon(8)`, `init(8)` and `rc.shutdown` were only read.
  **Nothing ran on FreeBSD.**
- 66 mutants, below.

| Attacked | Result |
|---|---|
| 12 kills and SIGHUPs while three clients call `Status` and `Unstage` without a pause and an idle TLS connection stays open | At most one listener on each port, the stage in all 26 `Status` answers, the records' lock held at each of 12 looks while refusing, no hand-over over 3 s |
| Claim store that accepts connections and never answers | `Status` names the stage without an authority, a stop is refused, SIGHUP starts the daemon in 34 ms with the "not known" warning |
| An end recorded as `rebooted`, not finished (new with main: it is ended without an observer) | Not ended while this process does not listen; ended once it does; nothing granted |
| `hung`: 24 busy loops on 4 CPUs, 300 guest connections, a question every 1 s for 40 s | No false alarm. Nothing is signalled |
| `--textfile`: linked directory, linked file, full disk | The link is refused, the link's target is not touched, the old file stays and is replaced once there is space; the export goes on. A hung disk: the author's test |
| Rules: flapping, waiting and starting in turn, gone after a restart, a stopped volume beside a dead one | Each pages as it should |
| `rc.d`: a path with a blank, stale PID file with the PID of another process, `fast`, `force` and `one` forms | Quoted, not signalled, restart refused in every form |
| systemd: `stop`, `restart`, `try-restart`, supervisor killed, started again | The first three refused; `reload-or-restart` only reloads; the old daemon lives on beside the new supervisor |

## BLOCKING

None.

## NON-BLOCKING

### Service files

**N1. systemd: a refused stop holds a host shutdown for twice the stated time.** After
`TimeoutStopSec` systemd sends SIGTERM again and waits once more. Seen with 5 s: SIGTERM at 0 s
and 5 s, unit `failed (timeout)` at 11 s. So it is 240 s, not the 120 s of the table in "The
service files". Then the last SIGTERM to all processes ends the daemon, the supervisor
refuses it again and answers IO until systemd's final SIGKILL. Is that sensible? Yes for the
data: nothing is killed before the end, and the daemon closes cleanly. But the text should
give the real time and that end.

**N2. FreeBSD: raising `rcshutdown_timeout` to 150 is not enough.** `init(8)` ends
`rc.shutdown` after `kern.init_shutdown_timeout`, 120 s by default, whatever `rc.conf` says. The
text must name both. An accepted stop (94 s) fits in 120 s only if the other scripts are quick.

**N3. FreeBSD: a refused stop takes the shutdown away from the other services.** The script
waits its full 120 s although the refusal is known at once. `BEFORE: SERVERS` makes it one of the
last to stop, and what follows it is never stopped in order. Default to take: in
`rc.shutdown` (the variable `rc_shutdown` is set there) wait no longer than an accepted stop
needs, or let the supervisor's refusal be visible to the script and return at once.

### Supervisor

**N4. A full disk fills the log.** `reporter.write` means to log an error once, but the text
has the random name of the temporary file, so each try is a new error: a line every 15 s for
as long as the disk is full. Compare without the name.

**N5. The refusing host API keeps the settings it began with.** Claim store endpoints that
were wrong and are repaired while it runs are not read: no authority after 10 s, so no
`Unstage`. By reading, the same holds for certificates. Only SIGHUP helps, and that starts the
daemon. Say so in the text, or open the API again when it has not settled for a minute.

**N6. `TestAskExport` is flaky,** 1 of 60 runs here: `reset: dial tcp ... connection reset by
peer`. The reset can arrive during `connect`, and `askExport` takes only one after it as an
answer. In production that is one missed interval of four, so no false alarm.

**N7. The probe counts as refused connections.** Each question adds one to
`refused_connections` of `nfs-status`, 6 a minute, which hides a foreign client there. One
sentence in Administration.md is enough.

### Rules that no test notices

Undone one at a time, with the suite still green. The code is right today; a later change could
break it silently. The first two matter most, since they guard "one server, one owner".

| | Undone | Where |
|---|---|---|
| **N8** | `handOver` ignores that the API has **not** ended in time and starts the daemon. Only `endAPI` itself is tested | `supervise_refuse.go` |
| **N9** | The API's link to the listener: `Drop` always succeeds, `Health` always serves, `tendAPI` runs without a listener, `silent` leaves the API running. `csihost` tests its side, nobody the supervisor's | `supervise_api.go`, `supervise_refuse.go` |
| **N10** | `ended` without closing the records; `openAPI` without `unmoved`, or in another slot than `markKilled`; `handOver` without `markKilled`; `quit` without waiting for the server | same |
| **N11** | Hang detection: never ask the export; ignore a hung worker; always report the operation's age as 0; keep the watch during an end; leave `hung` out of the reason. Each half covers for the other in the tests | `supervise_watch.go`, `supervise_serve.go`, `nfscsi.go` |
| **N12** | SIGHUP's warning: no last question to the daemon; a warning although no stage, or another one, is recorded; no doubt after a dead daemon; the host API's own IO not used; an API that has not settled counted as good | `supervise_claim.go` |
| **N13** | `--textfile`: a linked directory, a directory above the daemon's, no bound of 2 s at a stop. Unit: `Requires=`, `RequiresMountsFor=`, no `After=`, a second `TimeoutSec=5`. `rc.d`: unquoted paths, `>` for `>>`, no check after the start, no `KEYWORD: shutdown`, `restart` as stop and start. Rule `HomelabFSExportWaiting` without `ending` | reports, service files, rules |

Noticed by a test: `elsewhere`, the cancel and the wait in `endAPI`, no `endAPI` at all,
`RefuseAll` in the supervisor and at its three places in `csihost`, both `markKilled` at a
start and when refusing begins, the threshold in both directions, a closed connection as an
answer, the exact PID, the reset after a good answer, a kill on `hung`, the doubt before a
restart, the overlap with the daemon's directories, `ExecReload`, a short `TimeoutStopSec`,
`exec`, `daemon -r`, the wait in `stop`, off by default, and seven of eight changes to the
rules.

## Not covered

FreeBSD itself, a supervisor and guest through a real host shutdown, and a call of the host API
that hangs longer than 10 s in a real hand-over (read only, see N8).

## Verdict

**PASS**
