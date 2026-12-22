# Report tb5: preparation of the NFS guest gate run (b55)

Branch `b55-gate-prep`, from origin/main with origin/a55-r8 (`50ac99a8`) merged.
Nothing ran on a lab host. This file is a commit of its own: drop it at merge.
While it is here `doc_index.py check` fails, because it is not in the index.

## Slices

| Commit | Content |
|---|---|
| `f04a7e04` | rules (`docs/lab/Guest-gate.md`), evaluator, placeholders |
| `73dd88ee` | runner, workloads, run sheet (`docs/lab/Guest-gate-run.md`) |
| `095e4d70` | rehearsal |

## Result

- Rocky is stopped 0 times and is down 0 s.
- The runner refuses while one of the 8 placeholders is unset. All are unset now.
- `nfs7-*` and `vms.sh` are byte-identical to origin/a55-r8. The changes for after the
  window are listed at the end of the run sheet.

## Red first

- Evaluator with a verdict that is always PASS: the damage sweep and the rule tests fail.
- W7's finding: 16 read-backs answered from the page cache passed the old
  evaluator (66 failures with the new tests). Now the real
  `W7/read.mountstats` gives `0 READ calls, 0 of 1048576 bytes from the server`.
- Real faults that the tests found: a cut ready line passed; a corrupt database
  or a failed transaction gave no RESULT, so G9 was INCONCLUSIVE and not FAIL; one lost umount
  answer pinned the run although nothing was mounted; a dry run left a directory
  that counted as an attempt; the second G10 attempt refused the marker of the first.

## Decisions

See "Decisions" in Guest-gate.md. New in slices 2 and 3:

1. The lock is one fixed file per workstation. A second workstation is stopped only by the
   jail's ownership.
2. A read-back without READ calls is INCONCLUSIVE, not FAIL: it shows nothing. Lost
   data stays a FAIL.
3. G9 checks the server's bytes (O_DIRECT copy) and the database in place.
4. A failed gate does not stop the other gates.
5. The rehearsal skips G8 clean and killed, because nodemount mounts hard.

## Open

- The rehearsal was NOT run: no NFS client in this container. The orchestrator must run
  `sudo tools/lab/guestgate-rehearse.sh` before the review.
- podman in the private namespace, SELinux labels, `ausearch`, `modinfo` for every
  module, and `kill -9` on FreeBSD are tested only with fakes.
- The times in the run sheet are estimates.
- origin/a55-r8 has moved on (W6, W7, W8 logs). That is evidence only and was not merged.

`uname -n`: `vm`

## Checks

- Whole `tools/lab` suite, 56 groups: 55 pass. `test_nfs_scripts` has 2 failures,
  `FAIL ss missing`: this container has no `ss`. None of its files changed here.
- `go vet ./...`, `GOOS=freebsd go build ./cmd/...`; `go test -race` of
  `tools/lab/guestgate-mount`, `internal/nodemount` and `internal/csidriver` (with
  `TestNoCommandLinksTheDriver`: no shipped command imports nodemount): pass.
- `tools/docs` tests (63), index, link, size and README checks before this file: pass.
- shellcheck on the four new scripts, with SC2015 off (the repository's style): no finding.
