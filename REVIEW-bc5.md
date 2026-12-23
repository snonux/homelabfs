# Review of bc5: a dry run ends with its own line

Report only; nothing of the branch was changed. Drop this file at merge.

- Reviewed: `origin/bc5-dry-run` at `e18eb7e5`, against its parent. Asked the
  remote again at the end: still that head. The author's N4 to N6 of batch
  review 6 were not there, so this report does not cover them.
- Line numbers are those of `e18eb7e5`. No lab host was used. "Seen" means that I
  ran it with the branch's own fakes; "read" means by reading the code only.

## BLOCKING

### B1. A failed `rollback` dry run can end on the very line of a passed one

`tools/lab/nfs7-window.sh:1932`, `:351-353`, `:1737`; `docs/lab/NFS7-window-plan.md:241`

`rollback` is the one changing action of the driver that does not go through
`run_step`, so its failure prints no `RESULT` line of its own. The last line is
then whatever the last tool printed. Since bc5 each tool ends its own passed dry
run with the same form of line, and the action of the jail and net tools is also
called `rollback`:

| `nfs7-window.sh rollback` without `--apply` | Exit | Last line on stdout |
|---|---|---|
| passes | 0 | `RESULT DRY RUN rollback: nothing was done` |
| the f3 snapshot of `:1737` fails, after the jail part | 1 | `RESULT DRY RUN rollback: nothing was done` |
| the pin holds | 3 | `RESULT DRY RUN pin: nothing was done` |

All three were seen. The second is byte for byte the passing line. A driver
killed between the tool's line and its own leaves the same line (read). In the
pinned case `PINNED: ...` stands three lines above, but the end still has the
form that the plan gives to "a passing dry run".

So the plan's sentence is not true for this action. How bad it is: the exit
status is right in every case and nothing is changed on a host. The harm is a
person who reads the last line, as this task tells them to, and goes on to the
apply. Before bc5 the failed run ended on the tool's `PASS rollback`, so it was
not better; but this is the fault the task is there to remove.

How to see it: in `test_nfs7_stepdry.RealHosts`, after W1a's apply, run
`rollback` without `--apply`, (a) with `f3_snapshot` failing once `jail_rollback`
has returned, (b) with `world('running', pinned=True)`. The present test misses
it: `test_rollback_dry_runs` passes `result=None` for its failing cases.

Smallest fix, in `main`:

```sh
local rc=0
rollback_all || rc=$?
if [ "$APPLY" = 0 ] && [ "$rc" = 0 ]; then
	dry_run_end rollback
elif [ "$APPLY" = 0 ]; then
	say "RESULT STOP rollback rc $rc (dry run: nothing was done)"
fi
return "$rc"
```

plus the last line checked in `test_rollback_dry_runs` and for a pinned dry run.
I tried this: both failed runs then end `RESULT STOP rollback rc 1` or `rc 3`
`(dry run: nothing was done)`, and the rollback, step-dry-run and reader tests
pass. It does not cover the kill; for that the driver's line would need a name
of its own, such as `RESULT DRY RUN window rollback: ...`. That part is optional.

## NON-BLOCKING

- **N1. A failed dry run of W5 reads as a failed apply.** `nfs7-window.sh:1861-1863`.
  It ends `RESULT FAIL W5: W6-W8 do not run; next W5b, then W9`, the same as an
  apply (both seen), and sends the reader on to W5b. Every other step ends
  `RESULT STOP <step> (dry run: nothing to roll back)`. It was so before bc5 and
  does not read as done, but it belongs to this task. Fix, tried: add
  `&& [ "$APPLY" = 1 ]` to the condition; exit status 1 stays.
- **N2. W0 is called a dry run only when it fails.** `:1882` (read). W0 runs
  without `--apply`, so a real preflight that fails ends `RESULT STOP W0 (dry run:
  nothing to roll back)`, while one that passes ends `RESULT PASS W0`. Also old.
  Fix: leave the words "dry run" out for W0.
- **N3. A refused `nfs7-net.sh rollback` can end stdout on a `PASS` line.**
  `nfs7-net.sh:279` and `:290`, then `:306-307`. With `--conf-sha` and a switch of
  another run: exit 2, last stdout line `PASS rocky.conf is W0's (--conf-sha)`,
  the refusal on stderr only (seen). The author's own `dry_end` calls that wrong;
  `DryRunSweep.test_net` misses it because its `rollback` has no `--conf-sha`.
  Print `ok:` for these two part checks, or add the case as a known exception.
- **N4. A passing `rollback --apply` prints no `RESULT` line** (read, `:1932`),
  while the plan says that a passing apply ends `RESULT PASS <step>`. Print it, or
  say in the plan that `rollback` is judged by its exit status.
- **N5. The plan's sentence is hard to read** (`:240-242`). "as does each `--apply`
  tool's but nfs7-rocky.sh" can be taken to mean that a tool's apply ends
  `RESULT PASS`. It ends `PASS <action>`, or without such a line (`serve start`,
  `mark`). Suggested: "Each tool's passing dry run ends the same way, with its
  action; not nfs7-rocky.sh's: read its first line."
- **N6. The guestgate part of the commit message is out of date.** At `47591cd5`
  on `b55-gate-prep`, `prepare` prints `RESULT PASS` only with `--apply`, and a dry
  run ends `RESULT DRY RUN NAME: nothing was changed or tested` with exit 3. The
  window says "nothing was done" with exit 0. That difference is worth one line
  in the guest gate's run sheet.

## The five questions

**Q1, dry run and apply told apart.** An apply never prints the new line: every
print needs `APPLY` not to be 1. A tool prints it only after its action returned
0; `fail`, `refuse`, the pin exits and `set -e` all leave earlier, so a failed or
killed tool prints nothing new. In the driver every step but W5 (N1) ends a
failed dry run with a line that says so. The gap is `rollback` (B1). W0 keeping
`RESULT PASS W0` is right: it only reads.

**Q2, readers.** Two places in the driver parse `RESULT`: `result_of` (`:510`)
and `w8_summary` (`:1671`). Both skip the line. Neither can meet it today, as a
dry run writes no `.out` file; the filter is a guard. The other captures of tool
output (`serve_look`, `nfs_field`, the `.mountstats` and `.nfs-status` files) use
`status` or `mountstats`, which print no new line. W0's `f3-net.txt` now ends with
the line, and I found no code that looks for a result in it. The nfs6 tools read
their own files. The one sheet that describes these lines is the plan (B1, N4,
N5). For `b55-gate-prep`: `joined` in `guestgate.sh` needs `main "$@"` as the last
line of the serve and client tools, and it still is.

**Q3, exit codes.** Unchanged. `dry_run_end $?` returns what the action returned.
Actions that are no longer the last command of `main` keep their status: a plain
failing call ends the script under `set -e` as before, and the `&&` list of
`nfs7-net.sh rollback` hands its status on. The driver's
`rollback_all && { ... }` gives 0, 1 and 3 as before.

**Q4, nothing else changed on a host.** I compared the five scripts line by line.
In `nfs7-client.sh`, `nfs7-jail.sh`, `nfs7-net.sh` and `nfs7-serve.sh` the whole
change is one call after `esac` and one function before `main "$@"`. No command,
path, check, trap or order changed. With `--apply` the call only tests variables
and returns. `nfs7-window.sh` changed in five places, none of them a remote
command. The file modes are as before, and the SHA-256 values are those of the
commit message. The unrecorded list has 537 lines before and after and is the
same once the hashes are taken out (seen).

**Q5, `nfs7-rocky.sh`.** Accepted; its line does not mislead in a real window.
There the driver passes `--apply`, so `PASS` is real; `lan-check`, `boot-check` and
`pin-check` only read; and the driver uses the exit status, never the text. In a
driver's dry run of a step, the step's own last line follows. What is left is a
person who runs the tool by hand without `--apply`: `rollback` and `nm-private`
(seen), `lan-pin` and `lan-unpin` (read) end on their apply's `PASS` line, and only
the first line says `DRY RUN`. `lan-unpin` matters most: the plan leaves it for
later by hand (`:300`, `:579`), and its line says "takes effect at the next clean
reboot". The hint in N5 is enough for now. The reason for the exception holds:
`nfs7_recorded.py:204-208` carries r5's answer only for this exact file.

## Checks run

- `test_nfs7_[a-j]*`: 106 OK, 1 skipped. `test_nfs7_[k-s]*`: 132 OK, 2 skipped.
  `test_nfs7_[t-z]*`: 155 OK, 1 expected failure (rocky). Together 393,
  the author's number. `test_harness_guard`: 8 OK.
- Red first: the new tests on the parent's five scripts fail as claimed: the jail
  test in 4 cases, the step dry runs, `DryRunSweep` and `ResultReaders`.
- Docs: `check_doc_size`, `doc_index check` and `check_links --live` OK.
- Trial merges (`git merge-tree`) with `origin/main` `31f8dc2e` and with
  `b55-gate-prep` `47591cd5`: no conflict. Tests were not run on the merges.
- Not run: `shellcheck` is not installed here, so the author's SC2015 failures did
  not appear and its result is not confirmed. There is no `crap-check.sh` in the
  repository. FreeBSD's `/bin/sh` was not used: the fakes run the f3 tools with
  this machine's `sh`.

## Verdict

BLOCKED, for B1 only: a few lines in one function, and one test.
