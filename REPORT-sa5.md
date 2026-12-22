# Report sa5: host publication API and claim-gated export in nfs-serve

**Result: the first slice is complete and off by default. It is not usable for
real guests yet: a guest reboot blocks the volume until an operator acts,
because nothing in the daemon observes the guest's VM process (slice 1 below).**

- Branch: `claude/homelabfs-cloud-worker-ttzxug`. Code commit `87b0216`, merge of
  `origin/main` (`760f1d8`) `9a20ef9`. This report is a separate last commit; drop it at merge.
- `uname -n`: `vm`
- Nothing ran on the lab. No pull request was opened.

## What changed

With the new key `nfs_csi` (path of a second private JSON file), `nfs-serve`
serves one whole-volume read-write view and the mTLS host API for it.

- After a restart the export answers JUKEBOX. The daemon readopts the stage
  records, checks the claim, and only then serves. It retries every second.
- If the claim store is unreachable at start, the export stays on JUKEBOX.
- A claim is released only after the front end was revoked, was closed, and had
  dropped its references.
- `nfs-csi-init` makes the record directory. It never recreates one.

| Where | What |
|---|---|
| `internal/csihost` (new) | the `csihostapi.Backend`, its claim gate and retry loop |
| `internal/daemoncli/nfscsi.go`, `nfscsi_support.go` (new) | configuration, start, stop file, event log |
| `internal/nfsfront/publication.go` (new) | `RootFileID`, `DropReferences` |
| `internal/daemoncli/{cli,config,nfskeys,nfsserve}.go` | small hunks: command, key, checks, one branch |
| `internal/coord/etcd.go` | `DialEtcd` split out of `NewEtcd` |
| `internal/csirecord/store.go` | two accessors |
| `internal/csihostapi/config.go` | `AdmitLoopbackForTest`, which panics outside a test binary |
| `docs/spec` | `CSI.md`, `CSI-records.md`, `CSI-host-api.md`, `Configuration.md` |

`normalnode` and `cmd/homelabfs` are not touched.

## Proof

All on the merged tree (`9a20ef9`):

| Command | Output |
|---|---|
| `go test -race ./internal/csihost ./internal/csihostapi ./internal/csirecord ./internal/coord ./internal/secevent ./internal/nodemount ./cmd/homelabfs` | all `ok`; `cmd/homelabfs` has no test files |
| `go test -race ./internal/daemoncli` | `ok`, 36.4 s |
| `go test -race ./internal/nfsfront` | `ok`, 195.6 s |
| `go test -race -count=10 ./internal/csihost` | `ok`, 4.9 s |
| `go vet ./...` | clean |
| `GOOS=freebsd go vet` of the affected packages | clean; compile check only |
| `check_doc_size`, `check_readme_size`, `check_links --live`, `doc_index check` | OK |
| `golangci-lint run` of the six changed packages | exit 1: 7 `errcheck` findings, all in `nfsfront` test files this branch does not change |

**Default path** (`TestCSIKeyAbsentChangesNothing`): without `nfs_csi` the files,
open descriptors, listeners and goroutines equal those of a reference run.
Adding one goroutine or one file to that path turns the test red.

### Red output

The code was written before its tests, so this is **not** red-first. Instead each
guard was removed in a copy and the tests run again:

| Guard removed | Test that failed, with its output |
|---|---|
| failed readoption must not serve | `TestRestart`: `settled without the claim store` |
| `Stage` waits for the claim check | `TestRestart`: `export authority is not the adopted one, want reason "stage-unverified"` |
| revoke before release | `TestLifecycle`: `references dropped before the close or after the release` |
| references dropped | `TestLifecycle`: `unstage: <nil> dropped: false` |
| new epoch after an end | `TestLifecycle`: `after the end: ... Epoch:1` |
| VM end during `Stage` | `TestRebootDuringStage`: `staged for a guest that is gone` |
| recorded `Unstage` is finished as such | `TestRebootAfterRecordedUnstage`: `stage is ending: unmounted` |
| denied claim withdraws the export | `TestDeniedClaim`: `ready true ... "serving"; want "stage-unverified", "refusing"` |
| missing claim waits | `TestDeniedClaim`: `answer "refusing"; want ... "waiting"` |
| panic contained | `TestPanicStopsPublicationOnly`: `panic: synthetic` |
| kill recorded | `TestCSIKilledDaemon`: `Stop:unknown` |
| lock on the records | `TestCSISecondDaemonRefused`: second daemon started |
| SIGUSR2 does not revoke | `TestCSIServeSignals`: `SIGUSR2 revoked the authority` |
| default path: goroutine, file | `TestCSIKeyAbsentChangesNothing`: `goroutines 13, want 11`; extra `control/csi` |

**A call still running in the service** has two guards: `Revoke` and
`DropReferences` both report that the export is not closed. Removing only the
first leaves every test green. Removing both turns `TestClaimHeldWhileACallRuns`
red: `context canceled, want reason "export-not-closed"`. That shows the refusal
is tested. It does not show a claim being released, because the test's cancelled
context stops the release as well.

## For the durability and exclusivity reviewer

Tested:

- A crash before and after each record write step (open, write, sync, rename,
  directory sync) over `Stage`, `Publish`, `Unpublish` and `Unstage`; at least 40 points.
- Restart from the states claiming, closing and releasing.
- A lost reply to a claim.
- Claim store down at start, while serving, and during release.
- Claim free, held by another worker, or missing.
- SIGKILL of the real process while staged, with a real TLS etcd: the same stage is served again.
- VM end before, during and after `Stage`, through a test observer.
- A panic, a blocked or recovering volume, a call held in the service.

Not tested:

- SIGKILL of the real process in the middle of `Stage` or `Unstage`; power cut.
- A crash while writing the stop file or inside `nfs-csi-init`.
- An API port that is taken at start.
- A corrupt claim (`ErrCorrupt`).
- A revocation that fails while the daemon stops.
- A kernel NFS client; FreeBSD at run time.

## Decisions taken

1. One daemon serves one volume as one read-write view.
2. A missing or corrupt claim answers JUKEBOX. A claim of another worker, or one
   that contradicts the records, answers IO.
3. A serving host withdraws the export when its claim is denied. It keeps serving
   when the claim store is only unreachable.
4. A panic or a failed record store stops publication until a restart, not the
   daemon, so running pods keep their data path.
5. A failed API port is logged and retried; the export does not depend on it.
6. SIGUSR2 (the drill hold) is ignored with `nfs_csi`; SIGUSR1 still works.
7. The closure digest covers volume ID, generation and configuration, because
   `normalnode` offers no closure vector.
8. Security events go to their own sink, with a rate-limited log.

## Left open

- After a kill the daemon refuses to start until an operator removes the stale
  admin socket. That is existing policy (`Administration.md`) and is unchanged;
  the SIGKILL test removes the socket the same way.
- The other open points are in `docs/spec/CSI.md`, Open.

Remaining slices, in order:

1. An observer of the guest's VM process for `Launches`, with a durable record of
   which boot ran in which process, kept over daemon restarts.
2. An admin command that provisions a volume's claim.
3. A rule for the stale admin socket after a kill, with a supervisor, and who
   keeps a refuse-all server up while the daemon is gone.
4. Read-only and subtree views (D8): several views per `ViewSet`, the subtree
   resolved at `Stage`, a new record and claim format.
5. One API for a host with several volumes; issue and renewal of certificates.
