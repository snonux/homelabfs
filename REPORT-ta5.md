# REPORT ta5: supervisor that keeps an export answering

Branch `ta5-export-supervisor` from `origin/main` (`67795a0`). Code `92d1262`, docs
`f69e11e`; this report is a separate last commit, to be dropped at merge.
`uname -n`: `vm`. No lab host was contacted.

## What changed

- New command `homelabfs nfs-supervise --config FILE --disposable-validation`
  (`internal/daemoncli/supervise.go`). It runs `nfs-serve` as its child. Once that was
  reaped, or could not start, the supervisor answers `NFS3ERR_IO` itself on the same
  address and port. SIGTERM is refused while a stage is recorded or the records cannot
  be read.
- `csirecord.ReadStages`: a read-only look at the records.
- `cli.go`: the command's name, its flag check and one dispatch branch.
- Docs: new `docs/spec/CSI-supervisor.md`; CSI.md ("Always answering", K01, Open),
  Administration, Configuration, NFS6-result, Index.

Default path: only the new command reaches the new code. `nfs-serve`, `serve` and `mount`
have no changed line; the existing `TestCSIKeyAbsentChangesNothing` and
`TestNFSKeysAbsentChangeNothing` pass unmodified.

## Exclusivity, for the reviewer

1. `supervisor.lock`: one supervisor.
2. The daemon's own lock on the `nfs_csi` directory. The supervisor holds it whenever
   it answers itself, from after the child was reaped until its own listener is closed.
   If another process has it, the supervisor starts nothing and signals nobody.
3. The kernel's one listener per address and port.

A stop is decided twice: before the daemon is ended, and again under the lock. A stage
that was recorded in between brings the daemon back.

## Proof

Red first, with a supervisor that only runs the daemon:

```
--- FAIL: TestSuperviseKilledDaemon   never logged "stop refused"
--- FAIL: TestSupervisePortTaken      state {Supervisor:serving ...}, want unanswered because of "address already in use"
--- FAIL: TestSuperviseStop           the supervisor does not end
```

Mutants of the finished code (build overlay, tree untouched), 13 of 13 killed: stop
ignores stages; unreadable records count as empty; no records lock; no supervisor
lock; no second look; stale socket kept; socket removed without the volume lock;
socket removed without a connection test; restart after a crash ("daemon killed: the export answers 0, want
5"); ready line of another export accepted; changed configuration accepted; no bound on
a start; stop file stays clean. Three of them (no supervisor lock, changed
configuration, no bound) ended in a test timeout, not in a named assertion.

| Check | Result |
|---|---|
| `go test -race -count=1 ./internal/daemoncli` | ok, 63 s |
| `go test -race -count=1` on csirecord, csihost, csihostapi, admin/..., nfsfront | ok |
| new tests again with `-race`, 2 and 3 times | ok |
| `go build ./...`, `go vet ./...`; FreeBSD amd64 `go build ./...`, `go vet` of the changed packages | clean |
| `golangci-lint run` on the changed packages | 0 issues |
| `golangci-lint run ./...` | 10 issues, all in files this branch does not touch |
| `go test ./...` | 92 packages ok, none failed (exit 0) |
| `doc_index.py check`, `check_doc_size.py --base origin/main`, `check_links.py`, `check_readme_size.py`, unittest of `tools/docs` | ok |

The tests use real processes. With a real daemon and a real etcd: the daemon killed
under a stage; planned restart; SIGUSR1; an unopenable volume; the supervisor killed
while serving and while refusing. With a fake daemon that takes the same lock and port:
hung start (also with its supervisor killed), wrong export, hung or failed stop,
unasked clean exit, late stage, taken port, changed configuration.

## Decisions taken (please annotate)

- **After a crash: refuse-all, no automatic restart.** The task and the dead-man's rule
  say so. It changes K01 in CSI.md, which said that the daemon restarts and the pods
  only wait: the guest now drops unwritten pages with an error. Data that `fsync`
  confirmed is safe. SIGHUP brings the daemon back.
- SIGHUP while serving is the planned restart, without `NFS3ERR_IO`.
- Refuse-all also starts without a stage record: a leftover mount then gets an error.
- A daemon that does not end is killed (SIGTERM, 30 s, SIGQUIT, 30 s, SIGKILL). It no
  longer listens then, so waiting would hang the guest.
- The supervisor removes the stale admin socket under the volume's lifecycle lock; the
  daemon still never does.
- A new supervisor that finds another daemon waits, and refuses when that one ends.

## Open

- No host API while refusing, so the driver cannot unmount or unstage until the daemon is
  back. The next slice I would take: `Status` and `Unstage` in a refusing server.
- A daemon that hangs after it was ready is not detected.
- If both processes are killed, nobody answers until something starts the supervisor.
  Its `rc.d` file and an alarm on `refusing` are not written.
- FreeBSD: compiled and vetted, not run.
- The independent exclusivity review.
