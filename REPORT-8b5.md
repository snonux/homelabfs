# Report for 8b5, slice 1: file-backed store and s15's open items

Branch `claude/homelab-takeover-authority-fencing-98ij00`, code commit
`359674c` on `9b0caf2`. `uname -n`: `vm`.
**8b5 is not complete.** The launch guard, Collateral, Authorizer and broker
process are still open (list below). No lab host was contacted, and the code
has not run on FreeBSD. An independent fencing review is needed before merge.

## What changed

- `internal/fencebroker/filestore`: the broker's durable `Store` over the pinned
  layout. No command opens it. Rules: spec part 9, "File store (8b5)".
- `hfs-fence-host.sh`: `/zroot`, `/zroot/bhyve`, the datastore and the guest
  directory must be real directories owned by root, at enrolment, `arm` and
  `stop`. This changes the helper's digest; no installed copy is known.
- Tests: the dry run meets a changed process (other start, other pid, stopped);
  the broker over real files is killed before and after every durable write.
- Spec part 9, the exercise runbook and two package comments.

## Red first

- **Owner checks**, before the fix, for `zroot`, `zroot/bhyve`, `lab` and
  `lab/hfs-test0`:

  ```text
  --- FAIL: TestHelperRefusesForeignDirectoryOwners/zroot
      inspect: <nil>
      stop: <nil>
      host was changed: "vm stop hfs-test0\n"
  ```

  The configuration file case passed already; that check existed.
- **Dry run**: the code was already right, so this test was green at once. It
  fails on both mutants that survived s15's review. Without the recheck all
  three cases fail; without the comparison `other start` and `other pid` fail
  (`err <nil>, output "dry run ... matches its enrolment"`).
- **Store**: against a naive version (`os.ReadFile`, `os.WriteFile`) 11 of its
  12 tests failed; `TestPutGetListSurviveReopen` passed. For the unsafe-record
  test I ran five of its eight cases in that red run.
- The test of the broker over files was written after the store and was green
  at once.

## Checks

| Command | Result |
|---|---|
| `go test -count=1 -race -p 4 ./internal/fencebroker/... ./cmd/hfs-fence ./cmd/homelabfs ./internal/emergency/launchverify ./internal/emergency/hostreg ./internal/recovery/fence` | ok (`sshexec` 30.6 s; the two `cmd` packages have no tests) |
| `fencebroker` and `filestore` tests as user `nobody`, without `-race` | PASS |
| `go build ./...`, linux and `GOOS=freebsd` | ok |
| `go vet` on `fencebroker/...` and `cmd/hfs-fence`, linux and freebsd | ok |
| `golangci-lint run ./internal/fencebroker/... ./cmd/hfs-fence` | 0 issues |
| 28 mutants of the store, 1 unmutated control | 28 killed, control passes |
| README size, doc size against `origin/main`, index, links of the 2 changed docs, 62 `tools/docs` tests | ok, before this report was added |
| `crap-check.sh`, `shellcheck`, tests of the other packages | **not run**: the first two are not installed; the other packages do not use the changed code |

In the first mutant run `allowlist writable` survived and one mutant did not
compile. I extended the test, fixed the mutant, and both were then killed.

**Default path unchanged.** `cmd/homelabfs` built with `-trimpath
-buildvcs=false` before and after is byte-identical, and it imports neither
`filestore` nor `sshexec`:

```text
linux   cf944d9865563761f42704f63353b76c1d8fd54d583c4d5017af4edb39c168ea
freebsd def77d1a5a2d006eb4fe0127dd46454994fb390ec50cde786dcc150c71f2f071
```

With this report in the tree `doc_index.py check` fails (`not in the index:
REPORT-8b5.md`). Dropping the report commit at merge clears it.

## Decisions taken

- The store is its own package, because the daemon already links `fencebroker`.
- The broker never creates `ops`, `guard`, `attest` or `audit`. A missing one
  refuses, because it may have held guards.
- After a failed rename or directory sync the store answers nothing until it is
  reopened, and opening syncs every directory first.
- Requests, attestations and audit records are written once. A gap in the audit
  numbers therefore stops the broker instead of overwriting a record.
- One broker per store, by `flock` on the store's root directory. The helper's
  `lock` file cannot serve: each helper call takes it while the broker waits.
- The helper checks owners, as the review asked, but not directory modes.
- `OpenUnprivileged` is exported for tests only: it takes the caller's uid and
  skips the parent directories. A real broker must use `Open`.

## Remaining slices, in order

1. **Local helper transport.** The broker runs beside its store on f3. With the
   present SSH transport, the `ssh` child's command line there names the guest,
   so the helper counts it as the guest and no stop is ever positive (fails
   closed). The broker needs to call the helper directly.
2. **Launch guard.** A guard on every vm-bhyve launch path of `hfs-test0..2`
   that reads the tombstone under the inhibition lock, also after a reboot and
   without a running broker, and its digest as the helper's `GUARD`. Until then
   `sshexec.New` refuses and the policy stays unavailable.
3. **Collateral.** An inventory of every volume, replica, etcd, mount and
   workload role on a guest; any gap refuses.
4. **Authorizer.** A check of the controller authorization artefact. The
   controller does not exist yet, so its issuer and format must be fixed first.
5. **Broker process.** A separate command, off by default, with `Open`, the
   attestation key, approved plans, a fixed request protocol and restart
   recovery, plus the external copy of each tombstone.
6. **Lab evidence.** The s15 exercise, the demonstration of management access
   under a guest partition, and a run of the store on FreeBSD (`flock` and
   `fsync` on ZFS directories).
