# CSI export supervisor

> **What:** the process that keeps a hard mount's address answering when the daemon is
> gone (summary; the text below decides). **When:** before running, stopping or changing
> `nfs-supervise`, or writing its service file. **Sections:** what it does on each event,
> one restart after a kill, the host API while it refuses, how long nobody answers, a daemon that hangs, never two servers, the stale admin socket, what the operator
> sees, the alarms, the service files, open points.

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
`NFS3ERR_IO`. With [`nfs_views`](CSI-views.md#several-views-in-one-daemon) the main file
names every port to answer on. Keep their mapping until unstage and a supervisor stop.
That is the dead-man's rule of the
[NFS7 window plan, §5.3](../lab/NFS7-window-plan.md#5-665s-guard-adapted-to-hard-mounts-on-rocky).

| Event | Result |
|---|---|
| The daemon exits or is killed, also cleanly but unasked | Refuse-all at once. It is **not** restarted by itself, but for [one case](#one-restart-after-a-kill) that is off by default |
| The daemon does not start, the volume cannot be opened, or a parent directory is missing (a pool that is not mounted) | Refuse-all |
| The `nfs_csi` file or its directory is missing or broken | Refuse-all: the main file names the address and client. No daemon can be started and a stop is refused until SIGHUP finds it repaired |
| `view`, `read_only` or `nfs_views` disagrees with a recorded stage | Refuse-all. The node can still [unstage](CSI-views.md#read-only-views). Restore the kind and send SIGHUP. A change to the supervised list of names or ports requires unstage and a supervisor stop |
| The main file is missing, broken, not readable within 10 s or names no export, or another supervisor runs | Exit status 1; nothing answers. Repair it, or run `nfs-serve --refuse-all` with a file that names the export |
| The daemon is not ready in time, or its ready line names another export, records directory, `read_only` or view list | It is ended and reaped, then refuse-all. After another directory a stop is refused, since a stage may be recorded there, until a daemon with the supervised one serves |
| SIGHUP while refusing | The checks below. If one fails, refuse-all goes on without a pause; else the daemon is started. **First [look at the claim](CSI-records.md#lost-claim-answers)**, as below |
| SIGHUP while the daemon serves | The checks come first; if one fails, that is logged and the daemon goes on. Else a planned restart: SIGTERM, the checks again, a new daemon. The guest waits and gets no `NFS3ERR_IO`. If the old one does not end cleanly, or the configuration became bad meanwhile: refuse-all. **First [look at the claim](CSI-records.md#lost-claim-answers)**, as below |
| SIGTERM or SIGINT | Refused while any stage is recorded, in whatever state, or the records cannot be read. Else it ends the daemon, looks again, and exits 0. A stage that was recorded meanwhile brings the daemon back |
| SIGUSR1 | Passed to a serving daemon (it fails the volume until its next start). During [the restart after a kill](#one-restart-after-a-kill) it ends that: IO |
| The supervisor is killed | The daemon goes on, also if it was just starting. The next supervisor waits until it ends, then refuses. A killed supervisor that was refusing leaves nobody answering until the next one starts, which starts the daemon |

**Before every SIGHUP, look at the claim.** A stage that got `NFS3ERR_IO` because of its
claim has [a mark in its record](CSI-records.md#the-mark-fc5) since task `fc5`, so every later
daemon refuses it too, until an operator [ends it](CSI-records.md#ending-a-refused-stage-fc5).
The state is `serving` although the daemon answers IO. One case is left: **the mark could
not be written.** The daemon then answers JUKEBOX (after a crash the refuse-all server
answers IO all the same) and the log says "the refusal of stage N cannot be recorded".
The new daemon serves the stage if the claim names it by then, also while another worker
still has its own stage: then both write. If the stage was ending (task `wc5`), the new daemon
frees that claim instead, and a later stage here does the same harm. So before SIGHUP look at the log, and if it names
this, make sure at every other host that none has or had a stage since. That holds for new
certificates too, for a new supervisor and for a reboot of this host.

**The supervisor warns** (task `7c5`, `supervise_claim.go`). It asks the daemon with the
[questions of every 10 s](#a-daemon-that-hangs) and once more on SIGHUP, and reads the record:

| Log line | When |
|---|---|
| "the export answers IO because of its claim" | While it does, or waits because the mark cannot be written, every minute |
| "SIGHUP ALTHOUGH THE STAGE GOT IO", then "the new daemon does not serve it either" | On SIGHUP, if the record has the mark |
| "SIGHUP ALTHOUGH THE STAGE GOT IO", then "its record does not say so" | On SIGHUP without a mark that could be read, if the daemon says so, or a dead one said so last and its stage is still recorded, or the refusing host API sees it. **This is the dangerous one** |
| "it is not known whether the stage got IO" | On SIGHUP without a mark, if the daemon does not answer, or no host API could check the claim since it ended |

It only warns: the restart goes on as asked. If the second warning comes as a surprise, SIGUSR1
makes the new daemon answer IO again. **No warning is no proof** that the mark could be written:
the supervisor forgets what a daemon said when it ends, and misses the daemon's last 10 s.

**The checks:** the configuration and the `nfs_csi` file are valid and name the supervised
export; the parent directories exist; the keys and certificates can be used; the node's
identity, the volume's record and the stages can be read; there is a file with the program's name
that may be executed (task `tr3`). Before a start also: nobody has
the volume open, and the stale socket is gone. Not known before the daemon runs: whether
the volume's journal can be recovered, whether the records are this cluster's and
worker's, whether the disk takes writes, and what changes after the look. The daemon
finds those itself: then refuse-all.

**SIGKILL.** A daemon that gets SIGTERM and does not end gets SIGQUIT (a goroutine dump
in the log), then SIGKILL. The window plan forbids SIGKILL, to keep a hung daemon for
inspection. This supervisor differs: its listener is closed by then, so the guest would
wait without end; the dump is in the log; and for the volume SIGKILL is a crash like any
other. A daemon that survives even that is blocked in the kernel and still has its locks:
nothing else is started, and the log says so every minute, with its PID.

**Why not restart at once after a crash.** The gap would be shorter and the guest would
keep its unwritten pages; with `NFS3ERR_IO` it drops them and reports the error to
`fsync`. Data that `fsync` confirmed is safe either way. But a daemon that died has shown
that something is wrong, and a loop of crashes would let writes through between
them. Default taken: refuse, tell, and let an operator decide; a
[kill from outside](#one-restart-after-a-kill) can be the exception. **The refusal is not
durable** without that key: a new supervisor process starts the daemon. So a service manager must not
restart the supervisor by itself (`Restart=no`); that would be this loop again.

## One restart after a kill

**Off by default,** key [`nfs_restart_after_kill`](Configuration.md#nfs-csi) (task `mc5`,
`supervise_restart.go`). **Leave it off.** The [steps on Rocky](../lab/Guest-gate-run.md#addition-mc5-one-restart-after-a-kill)
passed on [a local pair of VMs](../lab/results/20261226-restart-pair-r2/README.md), not on the lab. Before it may be set (task `8m5`, [K1 to K5](../reviews/20261226-mc5-pair-evidence.md)):
a pod with a probe on the mount ([passed in VMs with k3s](../lab/results/20261229-csi-probe/about.txt)); kills that hit a call the server is working on ([passed on emulated pairs](../lab/results/20261229-restart-pair-k2/README.md) for the build of 2026-12-27, some runs are due with the final one); for each volume, a start with its whole history (`start_ms` in the log) well below
120 s; the client node's `kernel.hung_task_panic` is 0; on the host, a jail that sees its pool, the alarm, and one kill that a restart followed. With it, the supervisor
starts a daemon again by itself, **once**, if a SIGKILL from outside ended it and nothing speaks
against it. The guest's calls wait meanwhile and get no `NFS3ERR_IO`. The log has one line for each
daemon that ended, except when it stopped cleanly for a SIGHUP or an accepted stop:

| Log line | What follows |
|---|---|
| "restarting the daemon by itself, once" | The state is `starting`, then `serving` once the daemon answers the guest from the volume. If it does not within 120 s of the kill, or answers IO, it is ended and the export refuses |
| "the restarted daemon says that it is ready" | Only for people: it still has to serve before the 120 s are over |
| WARN "this start was slow" | A start, whatever its reason, took more than 30 s, a quarter of the 120 s. [Each start reads the whole history](Durability/06-old-workspaces.md#how-long-a-start-takes), so it gets slower as the volume is used. `start_ms`, counted from the launch and so without the looks before it, is in it and in each "the daemon serves the export under supervision" |
| "not restarting the daemon by itself", with `because` | Refuse-all, as without the key. The first reason against it is also in `reason` |

- **All conditions** and their reasons are in [the design](../design/Restart-after-kill.md#wait-or-io). What
  is not known counts as a no. So the answer is always no unless the whole volume is on ZFS pools
  with `failmode=wait`, on FreeBSD, and also after a change of the configuration, of a certificate or key
  that it names (a renewal too), or of the program since the last start: only SIGHUP takes that over. The
  new daemon refuses by itself if it read anything else than what was checked.
- **In a jail the answer is no as well**, unless the pool can be seen there: `/sbin/zpool` and `/dev/zfs` in the
  jail, and `zfs jail` for the volume's dataset ([how](../lab/Restart-pair.md#a-jail-and-its-pool)).
- **What programs in the guest can notice:** a call that ran before the kill, but whose answer was
  lost, is sent again. So `mkdir`, `ln`, `rm`, `rmdir` and `mv` can report an error ("exists", "no such
  file") **although they worked**, and a repeated `rm` or `mv` can hit a name that was made anew
  meanwhile. Files that are written and `O_EXCL` are safe: a new file and what marks it as the caller's are one frame.
  [Every call](../design/Restart-after-kill.md#a-call-that-is-sent-again), and [how it is tested](../lab/Restart-pair.md#k2-kills-that-land-inside-a-call).
- **To get IO instead,** also while the state is `starting`: SIGUSR1. `killed.json` then names it as the reason.
  If there is IO without it (the decision was a no, or the start failed), that reason stays, and only the log names SIGUSR1.
- **What to do then:** find out who killed it, [look at the claim](CSI-records.md#lost-claim-answers), send
  SIGHUP. Until a daemon that was started by SIGHUP serves, or runs well while no stage is recorded, no other
  kill is followed by a restart, however much time has passed. While a stage is recorded that is not served, or the
  records cannot be read, it stays so. In the end the log says "one automatic restart after a kill is allowed again".
- **`killed.json`** in the `nfs_csi` directory holds the last verdict. With `restarted`, a new supervisor
  starts the daemon as ever, but the restart is spent. With `refused`, or if the file cannot be read, a new
  supervisor refuses until SIGHUP. Do not edit or remove it. Without the key it is neither read nor written,
  **so an old one stays:** if the key is switched on again later with a new supervisor, an old `refused`
  stops its first start until SIGHUP. A refusal that cannot be written is tried again every second.
- **A pod with a liveness probe on the volume:** with a probe every 10 s, 10 s for each and three failures, kubelet left it alone in gaps of up to 17 s; a stricter probe can end the container. In a gap of 150 s it ended the container when the export began to answer IO. While that lasts it
  cannot start another ("failed to stat": the runtime looks at the mount first). After SIGHUP the same pod comes back by itself, after kubelet's own waiting time of up to 5 minutes. A probe that waits for the volume can take much longer than its `timeoutSeconds` to fail ([seen](../lab/results/20261229-csi-probe/about.txt)).
- **An alarm,** also if the restart worked: [`HomelabFSDaemonKilled`](#alarms), if `--textfile` is on. It ends
  with that SIGHUP too. `killed.json` keeps it for a new supervisor (`restarted`, or `spent` in a refusal).
- **If the disk of the daemon's program hangs** during the restart, the supervisor waits 10 s for each look
  at it, then ends the daemon with SIGKILL and refuses. SIGHUP starts nothing until that disk answers.
- The daemon also writes a second line on its standard output, `{"no_restart":"<reason>"}`, before it
  refuses for a reason that only its memory holds, and `nfs-status` shows its `answer`.
- The decision comes before refuse-all, so after a kill the IO comes some milliseconds later than without
  the key, and up to 51 s later if disks or the claim store hang. The state is `ending` meanwhile.

The supervisor reads the key at each start of the daemon. Like the daemon's other output, the second line
needs a reader: `nfs-serve` run by hand into a pipe that nobody reads could wait on it.

## A new version of the program

SIGHUP starts what is installed under the program's name by then; the supervisor stays the old
one until it is stopped and started. It takes that name once, at its own start (task `tr3`): once a
package has replaced the file, FreeBSD knows no name for the running one, and until 2026-12-27 a
SIGHUP then ended in refuse-all. If the program is missing or not executable, SIGHUP changes
nothing. One that is cut or foreign is not noticed before the start, which then fails: refuse-all.
A symbolic link is followed only at the supervisor's start.

## The host API while it refuses

While its refuse-all server listens, the supervisor also runs the
[host API](CSI-host-api.md) on the same port and certificate as the daemon (task `7c5`,
`supervise_api.go`), so a node can unmount and end its stage without the daemon:

| Call | Answer |
|---|---|
| `Status` | The recorded stage and publications; never ready (`not-ready`), the export's answer is `refusing`, the last stop `killed` |
| `Unpublish`, `Unstage` | As by the daemon: record first, claim last. `Unpublish` is there because `Unstage` refuses a stage with live publications |
| `Stage`, `Publish` | Refused, `not-ready`. No stage and no claim can begin here |

- **Nothing serves.** This API has an authority that belongs to no front end and is never
  granted; the only server of the export is refuse-all.
- **Never a second one.** It runs only under the records' lock and beside this process's own
  listener. If that listener is lost, an `Unstage` cannot finish, since something else might
  serve. Before a SIGHUP starts the daemon the API must have ended, all calls
  included; if one still runs after 10 s, the supervisor goes on refusing.
- **Every start is a new incarnation**, so a request from the daemon's life is
  `stale-authority`; the node reads `Status` again, as after a daemon restart.
- **None without the records:** if the `nfs_csi` file or its directory cannot be used, or a
  daemon had another directory, an answer "no stage" could be wrong. Then nothing listens
  there, as before, until SIGHUP finds it repaired.
- If the claim store cannot be reached or names somebody else, `Status` still answers, without
  an authority: the node can unmount, and `Unstage` waits. The same for a stage with
  [the mark](CSI-records.md#the-mark-fc5), which this API also sets if it finds the claim gone:
  only the operator's command ends it, and that needs the daemon.
- If the API cannot start (certificate, records, port) the export is refused all the same;
  the log says so and it is tried again every minute.
- After the `Unstage` a stop is accepted.
- **It keeps the settings it began with:** the claim store's address and the certificates. If
  one was wrong and is repaired, the running API does not see it: `Status` goes on without an
  authority. SIGHUP is the way, and that starts the daemon, which then takes the `Unstage`.

## How long nobody answers

| While | At most | Then |
|---|---|---|
| The checks at a start or after the stop of a restart | 10 s for the records' disk and 10 s for the rest | Refuse-all |
| The look at the volume's lock before refuse-all | 10 s | Refuse-all |
| The daemon starts | 2 min, or [`nfs_ready_timeout_ms`](Configuration.md#nfs-csi) as the file has it at that start | It is ended |
| [One restart after a kill](#one-restart-after-a-kill), only with its key | 120 s from the kill until the new daemon serves; then its end, 70 s | It serves, or refuse-all |
| The daemon ends | 30 s to SIGQUIT, 30 s more to SIGKILL | Reaped: refuse-all, or the new daemon |
| The daemon [hangs](#a-daemon-that-hangs) or survives SIGKILL; another daemon hangs; the port is taken | **No bound** | The operator, told every minute |

A recovery that needs longer than 2 min needs the key: else each SIGHUP ends the same
way. Each look at a disk has the 10 s bound, so a disk that hangs stops neither the
supervisor nor its answers. While one look still hangs, the daemon is not started.
Lines for a log reader that hangs are dropped after 1024.

## A daemon that hangs

From its ready line on, the supervisor asks the daemon every 10 s (task `7c5`,
`supervise_watch.go`), each answer within 5 s:

1. **the export:** it connects and sends NFS NULL. The export admits only the guest, so it
   normally closes the connection, which is an answer: the kernel alone would take the
   connection and keep silent;
2. **the admin socket,** of exactly that process: how long the volume's worker has been in
   one operation. Over 60 s, the limit of `HomelabFSSnapshotStale`, is a bad answer. The
   daemon reads this without its disk.

After more than three intervals (30 to 40 s) without a good answer the state is `hung`, with
the reason and the PID, and the log says "THE DAEMON HANGS" every minute. This covers a daemon that
is stuck, one that was killed from outside (out of memory, an operator) but has a thread that hangs
in the kernel, and one whose close hangs after a SIGTERM from somebody else.
With the 60 s, a disk that hangs is told after about 100 s.

**It only tells.** Nothing is signalled and nothing answers in the daemon's place: it still has
the volume and the locks, and a busy daemon may look like this for a while. When it
answers again, the state is `serving`. SIGHUP is the operator's way to end it, as while it
serves; if the checks then fail, because the disk hangs for example, it stays. Not seen: an
export that answers JUKEBOX without end, since that is an answer (`Status` names the
reason), and a daemon that answers this host but not the guest.

## Never two servers

- `supervisor.lock` in the `nfs_csi` directory admits one supervisor.
- Every daemon under `nfs_csi` holds the lock on that directory for its whole life. The
  supervisor holds the same lock as long as it answers itself. It takes the lock
  only after its child was reaped, and gives it up only to start the child, when its own
  listener is closed. If another process has the lock, it answers nothing and
  waits, also if that daemon hangs: it never signals a process it did not start.
- It does not answer while another process has the volume's lifecycle lock. If the
  volume cannot be opened or its disk hangs, that lock is unknown; then the lock on the
  directory excludes a daemon, and the port any second server.
- Without a usable `nfs_csi` file or directory there is no lock on the records and none
  against a second supervisor; the volume's lock and the port remain. Such a supervisor
  beside a healthy one could take the port during its planned restart: start only one.
- The kernel gives an address and port to one listener. If something else has it, the
  supervisor tries again every second and says so.
- While it holds the lock nobody can record a stage, so its look at the records is
  final. The look before a daemon is stopped is not, hence the second one.
- `nfs-serve --refuse-all` started by hand takes no lock. The port alone keeps it apart.
- On SIGHUP the address, client, node, volume, directories, cluster and worker must
  be the supervised ones. `view` and `read_only` must be the recorded stage's, or the supervised ones if
  there is no stage. Other settings, such as certificate paths, may be corrected.
- The ready line carries device and inode of the daemon's records directory. The
  supervisor accepts only the directory that it has open itself: the file could change
  between the last check and the daemon's own look at it.
- A supervisor that is killed while one of its looks at a disk hangs keeps its lock, and
  its port if it was refusing, until the disk answers. A guest can connect but gets no reply,
  and the next supervisor ends with "another supervisor". Start it again once the disk is back.

## The stale admin socket

A killed daemon leaves its [admin socket](Administration.md#socket-and-authentication),
which once made the next one refuse to start (NFS6-F1). The supervisor removes it before it starts
the daemon, as the daemon does itself, only if all of this holds:

1. it has the records' lock and the volume's lifecycle lock (`volume.json`), which every
   process that makes this socket holds until it has closed it;
2. the path is a socket of the daemon's uid with mode 0600, and a connection to it is refused.

Otherwise the socket stays and the supervisor refuses.

A **copy** of the volume with the same volume ID and the same `control_dir` has a
`volume.json`, and so a lock, of its own. The daemons share the lock of the audit log, but the supervisor does not look at
that one: a daemon on the copy could lose its socket if it is
between `bind` and `listen` just then. On FreeBSD a full backlog may refuse a connection
too. Never run a copy with the original's `control_dir`.

## What the operator sees

- One JSON line on standard output per change: `supervisor`, `listen`, `client`,
  `volume_id`, `pid` of the daemon, `reason`. `supervisor` is one of:
  - `serving`: the daemon answers. `refusing`: this process does.
  - `hung`: the daemon was ready, still exists and [does not answer](#a-daemon-that-hangs).
  - `starting` (again with `pid` once the daemon runs), `ending`: nobody may answer, for a
    bounded time.
  - `waiting`: another process has the records or the volume. It may answer. `pid` is the
    listener of the admin socket, absent if there is none yet.
  - `unanswered`: this process cannot listen, or the daemon survives SIGKILL.
- Errors in the log on standard error, repeated every minute in every state but `serving`.
- The daemon's own error is in the same log; `reason` has its exit status.
- `stop` in the directory says `killed` after refuse-all, also if the daemon before
  it stopped cleanly. A supervisor writes that as soon as it has the directory, and also before
  it starts its first daemon: the supervisor before it may have refused without a usable
  directory. So only a planned restart reports `clean`. A daemon started by hand after such
  a supervisor may still find an old `clean`.
- `serving` is true to within the 40 s, or 100 s, of [the questions](#a-daemon-that-hangs).

To end a supervisor whose records are lost or broken there is only SIGKILL, after the
operator has made sure that no guest has the export mounted.

## Alarms

**Off by default.** With `nfs-supervise --textfile DIR` the supervisor writes its state to
`DIR/homelabfs-supervisor-<volume>.prom` for node_exporter: at every change and every 15 s.
DIR follows the rules of the [metrics bridge](Observability-daemon-wiring.md#turning-it-on).
If it is missing or overlaps a directory of the daemon, the log says so and the export goes on
as without the flag. If its disk hangs, only the news stops; the process then cannot exit
until the disk answers.

| Series, each with `volume` and `node` | Value |
|---|---|
| `homelabfs_supervisor_state{state}` | 1 for the present state, 0 for each other: those above and `stopped`, after an accepted stop |
| `homelabfs_supervisor_last_update_timestamp_seconds` | When it was written |
| `homelabfs_supervisor_restart_spent` | 1 if the daemon was killed and its [one automatic restart](#one-restart-after-a-kill) is used, until a daemon that an operator started by SIGHUP serves, or runs well while no stage is recorded. It outlives this supervisor. Always 0 without `nfs_restart_after_kill` |

They are about a time without a daemon, or about the daemon before this one, so no reply of a daemon may
carry them: the metrics bridge rejects one that does.

The rules in [homelabfs.rules.yml](../ops/alerts/homelabfs.rules.yml), all `page`, **installed in
no Prometheus**:

| Rule | When |
|---|---|
| `HomelabFSExportRefused` | `refusing` |
| `HomelabFSExportUnanswered` | `unanswered` |
| `HomelabFSExportHung` | `hung` |
| `HomelabFSExportWaiting` | `starting`, `ending` or `waiting`, together for 5 min. A recovery that `nfs_ready_timeout_ms` allows to take longer pages too: nobody answers meanwhile |
| `HomelabFSSupervisorSilent` | For 2 min: the last news is over 120 s old, or the series of the last 7 days are gone (supervisor killed, exporter or host down). Not after `stopped` |
| `HomelabFSDaemonKilled` | `restart_spent` is 1, also while the export serves again: a restart that works must not hide the crash. Not while `stopped`, since then nothing runs, but again under the next supervisor if no SIGHUP came. If the export refuses as well, `HomelabFSExportRefused` pages too |

`HomelabFSDaemonKilled` needs the key; without it a kill gives `refusing`, which pages.

What no rule can see: a supervisor that never reported, for example because it was never
started or the flag is missing, and one that has been silent for more than 7 days without a file. A
state shorter than the scrape interval may be missed; the log has it.

## The service files

Two examples in `deploy/nfs-supervise/` (task `7c5`), **installed nowhere** and enabled by
nobody: the FreeBSD `rc.d` script `homelabfs_supervise` and the systemd unit
`homelabfs-supervise.service`. Each runs one export as root.

| | `rc.d` | systemd |
|---|---|---|
| Stop | `service homelabfs_supervise stop` | `systemctl kill --kill-whom=main --signal=TERM homelabfs-supervise`. `systemctl stop` and `restart` are refused: after a refused stop systemd would call the running supervisor failed |
| New daemon (SIGHUP; first [look at the claim](CSI-records.md#lost-claim-answers)) | `service homelabfs_supervise reload` | `systemctl reload homelabfs-supervise` |
| Restart of the supervisor | Refused: nobody would answer meanwhile | Refused |
| Waits for a stop | Until the log says "stop refused", or 120 s; then it says so and fails | At a host shutdown only: 120 s, then a second SIGTERM and 120 s more |

What they do, and any other service file must do:

- **Signal the supervisor only.** The daemon obeys a SIGTERM of its own although the
  supervisor refuses the stop, and the guest gets `NFS3ERR_IO`. systemd: `KillMode=process`,
  not the default; `mixed` still kills the daemon after the timeout. `rc.d`: the PID file
  of the supervisor (`daemon -p`), not its process group or name.
- **Wait long enough, and never kill.** An accepted stop takes at most 94 s: 10 s for each of up
  to three looks at a disk, twice 30 s for the daemon's end, 4 s for the log and the textfile. A refused one
  has no end, so after the timeout nothing is killed (`SendSIGKILL=no`).
- **Never start it again by itself** (`Restart=no`, no `daemon -r`), and not stop it because
  the kernel killed the daemon for memory (`OOMPolicy=continue`).
- **Give it a session of its own** (`daemon(8)`, `setsid`). The kernel sends SIGHUP when a
  terminal is lost, and here that means "start the daemon". `nohup` does not help.
- **Protect the supervisor when memory is short:** if the kernel took it, nobody would answer.
  systemd: `OOMScoreAdjust`; it starts the daemon with the normal value. `rc.d`: `protect(1)`,
  without `-i`, so the daemon is not protected. If that fails, the script only warns. **A daemon never
  has the protection,** also if you gave it to the whole unit on purpose.
- **Log to a file, without a reader.** If the reader of a pipe dies, the supervisor goes on,
  but the daemon writes to the same place: its next line, at the latest in a planned restart,
  ends it with "broken pipe", and the guest gets `NFS3ERR_IO`. A new start then fails the
  same way until the supervisor itself is replaced. So neither `daemon -o` or `-S`, which
  read a pipe, nor the journal. The file is on another disk than the volume.
- **Rotate the file by copying and truncating it** (`logrotate`: `copytruncate`). Both open it
  for appending, so that works. Never by a signal: `newsyslog` sends SIGHUP by default
  to the PID file it is given, and here that starts a daemon.

**A host shutdown** ends every process at last, whatever the supervisor refuses. So unmount in
the guest and unstage first; no setting replaces that. If a stage is still recorded:

- **systemd** waits 240 s for this unit, twice `TimeoutStopSec`. Then the final SIGTERM to all
  processes ends the daemon, which closes cleanly; the supervisor refuses that one too and
  answers `NFS3ERR_IO` until the final SIGKILL. Nothing to set.
- **FreeBSD** goes on with the other services as soon as the refusal is in the log. After
  `rc.shutdown` all processes are ended, as above.

**The operator sets on FreeBSD**, for a stop that is accepted: two limits end `rc.shutdown` as
a whole, and what has not stopped by then is never stopped in order. The script of this
service comes late in it (`BEFORE: SERVERS`), so its 94 s come on top of the others:

| Limit | Default | Set, for example |
|---|---|---|
| `rcshutdown_timeout` in `rc.conf`: `rc.shutdown` kills itself | 90 s | `rcshutdown_timeout="210"` |
| `kern.init_shutdown_timeout`, a sysctl that can be set at any time: [`init(8)`](https://man.freebsd.org/cgi/man.cgi?query=init&sektion=8) ends `rc.shutdown` | 120 s | `kern.init_shutdown_timeout=240` in `/etc/sysctl.conf` |

The first alone has no effect above the second. Both were read in the documentation and source
of FreeBSD. In a VM a shutdown with both set stopped the service in order; that a longer stop needs them was not tried.

## Open

- **No host API without usable records**, in `waiting` or in `unanswered`. The driver then gets
  no answer, so it does not unmount ([rule 2](CSI.md#unmounting-bounded-retry-never-forced)),
  and pods stay in `Terminating` until an operator acts.
- **A daemon that hangs is only reported.** Until an operator acts, the guest waits.
- **An IO because of the claim has no alarm of its own:** the state stays `serving`. If its
  mark cannot be written, a new supervisor does not know of it.
- The alarm is a file: before any canary uses this, install the rules and turn `--textfile` on.
- FreeBSD: the `rc.d` script and the supervisor ran on 15.1 in a VM, with the two limits above set and Rocky as the client
  ([package test](../Packaging-and-rollout.md#the-test-in-vms)), not on a host. The unit was only checked by `systemd-analyze verify`.
