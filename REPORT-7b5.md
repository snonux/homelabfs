# Report 7b5: fence exercise on f3, prepared, not run

Branch `claude/fence-exercise-f3-o42box`, work commit `532c1da` (base `6540ad9`).
`uname -n`: `vm`. No lab host was contacted; no evidence folder was made.

## What changed

- `docs/lab/Fence-exercise-sheet.md`: the run-sheet: commands, expected output,
  STOP rules, rollback, facts only f3 can answer, fakes, evidence, store part.
- `tools/lab/fence-window.sh`: driver: plan, facts, install, window, finish,
  uninstall. Dry run unless `--apply`. `window` always ends in `finish`.
- `tools/lab/fence-host.sh`: the f3 side, on stdin.
- `tools/lab/test_fence_window.py`: 21 tests over fakes.
- `internal/fencebroker/filestore/kill_test.go`: a real writer killed with SIGKILL.
- Link in `Fence-exercise.md`; line in `docs/Index.md` and `doc_index.py`.

No product code changed, so the default path is untouched.

## Proof

| Command | Result |
|---|---|
| `python3 -B -m unittest discover -s tools/lab -p 'test_fence_*.py'` | 21 tests, OK, 225 s |
| the same with `test_vms_sh.py`, `test_nfs7_window.py` | 22 and 44 tests, OK |
| `go test -race -count=1 ./internal/fencebroker/... ./cmd/hfs-fence` | ok |
| `golangci-lint run` on the same packages | 0 issues |
| FreeBSD `go vet` and `go test -c` of both store packages | ok |
| section 9's two test commands, as root in `/var/db` here on Linux | PASS, 20 of 30 kills left a temporary file |
| doc size, index, links, README checks; `tools/docs` unit tests (62) | OK |
| `f3-csh-lint.py` on the sheet | clean |
| `dash -n`, `bash -n`, shellcheck without SC2317, SC2015, SC2009 | clean |

**Red output.** The scripts were written before their tests, so this is not
red-first in the strict sense. Instead each of 11 seeded defects must fail, and
does; an unmutated control passes:

```text
guest-left      'nothing is forced' not found (Rocky's start was tried beside a guest)
no-keyoff       'restrict' unexpectedly found in authorized_keys
no-finish       'PASS Rocky is healthy' not found
no-resume       finish: 1 != 0 (guest left suspended)
broker          'broker store' not found
no-start-check  0 != 2 : + kill -STOP
no-trap         'interrupted' not found
no-waiter-drop, cutless, health, timing: wrong exit status
```

Store test, without the `flock`: `open beside the writer: <nil>`. Without
removing the leftover file: `audit/00000000000000000004.bin: file exists`.

## Decisions taken

- `hfs-test0` only, four boots. The runbook's "each guest once" is not done.
- The helper is installed before Rocky stops: a preflight that must be refused
  because Rocky runs proves key, forced command and digest first.
- `vm list` limit 1.5 s; no new case later than 45 min after Rocky's stop.
- Lost connection: the runner's `ssh` children are killed; no firewall change.
- If the guest ignores both graceful stops, Rocky stays down and Paul is told.
- After a window that did not pass, uninstall removes only the key line until
  `--reviewed`.
- The first unexpected result ends the cases.
- vm-bhyve 1.7.5 was read from FreeBSD's package mirror to check `vm list` for
  a suspended guest and `vm stop`. Nothing of it is in the repository.

## Open

- Independent review of this fill, then the run by a local operator.
- Sheet section 6: every fact there is unproven until `facts` runs on f3.
  Two show only in the cases: `vm list` time beside a running guest, and a
  suspended guest that powers off after SIGCONT.
- The fact about a bhyve started from a descriptor needs a zq3 launch: unchecked.
- The fakes are not f3: `hfs-fence` itself is a fake in the driver's tests.
- Store on ZFS (section 9) is prepared, not run; power cuts stay unproven.
- Slices 2 and later of 8b5 are untouched.
- Task 7b5 needs its annotation: fill ready for review.
