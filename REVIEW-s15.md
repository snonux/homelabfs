```text
Review round 1 for s15
```

Independent fencing review of `726f410a` against merge base `620dc36`.
Report only, no code changed, no lab host contacted.

## Checks run

| Check | Result |
|---|---|
| `go build ./...` for linux and freebsd; `go vet` on `fencebroker/...` and `cmd/...` | ok |
| `go test -count=1 -race` on `internal/fencebroker/...`, `cmd/hfs-fence`, `cmd/homelabfs` | ok (`sshexec` 18.4 s; the two `cmd` packages have no tests) |
| `golangci-lint run` on `internal/fencebroker/...` and `cmd/hfs-fence` | 0 issues |
| README size, doc size, index check, links of the 3 changed docs, `tools/docs` unit tests | ok, 62 tests |
| Default daemon: `cmd/homelabfs` built from base and commit | byte-identical (linux `40b74f59…`, freebsd `722a2c0f…`); does not import `sshexec` |
| FreeBSD differences: helper read against releng/15.1 `grep`/libregex, `ps`, `pwait`, `lockf`, `kern_mib.c`, and vm-bhyve v1.7.5 | findings B1 and B3; the `pwait`, `lockf`, `kqread` and `boot_id` assumptions agree with the source |
| 45 own mutants, 2 unmutated controls | 18 killed, 27 survived the committed tests; see B4 |
| `crap-check.sh` | **not run**: `~/.agents` is not in this container |
| Other packages of the module, `test_vms_sh.py` | not rerun; the worker's claim is unchecked |

## BLOCKING

**B1. s15, `hfs-fence-host.sh:262`: the helper refuses every command on FreeBSD.**
The line check uses the ERE `[A-Za-z0-9_: -]{1,512}`. FreeBSD's regex allows
at most 255 repetitions (`DUPMAX` = `_POSIX2_RE_DUP_MAX`, libregex, which
`grep` links). `grep` fails, `match` is false, and all four verbs end in
`refused: command characters`. It fails closed, but no preflight or exercise
can run on f3. The Linux tests cannot see it, because GNU grep accepts 512, and
the runbook's list of facts to check does not name it.
*See it:* I compiled the releng/15.1 regex: `{1,512}` and `{1,256}` give
`invalid repetition count(s)`, `{1,255}` compiles. With a stub `grep` that has
that limit, `inspect` is refused. Lowering the bound to 255 is not enough: a
`stop` line has about 313 characters. Check the characters and the length
separately, and give the test host a `grep` with the 255 limit.

**B2. s15, `hfs-fence-host.sh:175`: the exercise does not refuse every running Rocky.**
The only evidence is the `rocky` row of `vm list`. A Rocky launched directly
from a descriptor runs as `hfs-zq3-*`, while `vm list` shows `rocky` as
`Stopped`. `tools/lab/vms.sh` (`refuse_zq3_launch`) already refuses that case.
The helper also ignores a live `rocky` process or `/dev/vmm/rocky`.
*See it:* on the simulated host, with `rocky` Stopped, process
`5100 4: hfs-zq3-r2 (4)` and context `hfs-zq3-r2`, `preflight` passes and
`exercise -apply` sends `vm stop hfs-test0`. With process
`bhyve: rocky (bhyve)` and context `rocky`, `preflight` passes too. zq3 is
frozen, so this is unlikely today, and the stop still goes only to a lab guest.
Use `processes` and `has_context` for `rocky`, and refuse any `hfs-zq3-*`.

**B3. s15, `hfs-fence-host.sh:72-84`: a descriptor-launched replacement is not seen.**
The comment and the test case `descriptor process` say a title `N: NAME`
counts. FreeBSD `ps` appends the command name when it differs, so the real line
is `4: hfs-test0 (4)` (`bin/ps/fmt.c`; recorded in
`tools/lab/runtime-guard.py`, `title_tokens`). That is three words, so the
two-word rule misses it. `vm list` misses it too, because vm-bhyve searches for
`bhyve:`. Only the `/dev/vmm` check is left, and `no_replacement` is wrong even
when that check works.
*See it:* after a clean stop, process `5000 4: hfs-test0 (4)` without a vmm
context gives `positive=true`. With the context it gives `no_domain=no` but
`no_replacement=yes`. A running bhyve normally has a context, so this is a lost
second check, not a demonstrated false proof on a real host. Accept the
`(comm)` suffix, or count any process with the exact name token as `vms.sh`
does, and use the real form in the test.

**B4. s15, `host_test.go`, `exercise_test.go`: safety checks can be removed with all tests green.**
The code is right in these cases: six probes I wrote pass on it, and each fails
on its mutant (rows 1-4). The committed tests do not protect them, although the
spec text promises the first three.

| Removed or weakened check | Risk if it regresses |
|---|---|
| identity check after `pwait` waits (`:151`) | arming a reused PID |
| waiter command line in `supervised` (`:129`) | an unrelated process counts as supervision |
| `no exit status` refusal (`:157`) | a killed bhyve counts as a power-off |
| failed `ps`, `vm list` or `ls /dev/vmm` refuses (`:59`, `:76`, `:93`) | a failed tool reads as "nothing runs" |
| exercise verdict uses `o.positive()` (`exercise.go`) | `STOPPED` while a domain remains |
| exercise negative control before the first stop (`exercise.go`) | a broken observer is not noticed |
| exercise deadline on a positive reply (`exercise.go`) | a late reply counts |

*See it:* apply any one change and run `go test ./internal/fencebroker/sshexec`.
Add one test per row.

## NON-BLOCKING

- `executor.go`, `newExecutor`: "proven launch guard" is only a string in the
  enrolment file. Changing `none` to 64 hex digits gives a working `Executor`,
  and `Arm` succeeds against a host that reports `launch_guard=none`. Nothing
  uses it yet. Compare it with the host's live value before the broker slice.
- Spec, "Each counted attempt signals at most once": vm-bhyve 1.7.5 `vm stop`
  sends SIGTERM, sleeps 1 s and sends it again. Say "one `vm stop`".
- `vm stop` finds the process again by name, after the identity check. A guest
  that reboots in between could get the signal in its new launch. `lockf`
  serialises only helper calls. State this limit in the spec until the launch
  guard exists.
- `vm stop` returns 0 when it finds no process, so `signalled=yes` can be
  wrong. The result is then UNKNOWN without a further attempt, which is safe.
- Other surviving mutants, mostly second layers: symlink, `$ROOT` mode and
  config owner checks, `lockf`, the exit status of `pwait`, newline and character checks, VM UUID, pid in
  process list, a Rocky state other than Running or Stopped, RPC cap, attempt
  cap, ssh `-F none`, `IdentityAgent`, `HostKeyAlgorithms`, the dry-run
  recheck, the recheck comparison, and the host-key check in `New`. The
  symlink, `lockf`, ssh option and `New` checks deserve a test.
- `/zroot`, `/zroot/bhyve` and the guest directory are not checked for owner;
  only the config file is.
- Spec part 9 still says the broker is unimplemented (lines 19 and 27) and the
  executor and preflight are W9 (line 351). Its summary block does not name
  s15. The policy also asks the preflight to demonstrate management access
  under the guest partition; the new text should list that as open.
- Runbook, "Lost supervisor": the exercise goes from `arm` to `stop` without a
  pause, so killing `pwait` by hand in between is hardly possible.

## Answers to the review questions

- **Proof of a stop:** I found no path from a timeout, lost connection, cut
  output, reused PID, restarted VM, host reboot or lost supervision to a
  positive result. A positive result needs the exit record of the armed waiter,
  the same boot, status 1 and a complete reply. B3 weakens the check for a
  replaced VM.
- **Targets:** I found no path to Rocky, `freebsd`, `iom1-3` or the host. The
  helper, client, enrolment and codec each use the fixed list of three names.
- **Injection:** 13 raw command lines (`--locked`, `--watch`, newline, tab, CR,
  path traversal, extra blanks) gave no unintended action. A single argument
  `--locked` or `--watch` ends with an error. Symlinked state directories are
  refused.
- **Dry run:** the default changes nothing. The Rocky refusal is incomplete (B2).
- **Spec:** the new section agrees with the policy, and says openly that the
  policy stays unavailable. The exercise stops a guest without a tombstone, so
  it is outside the policy; `fence_proof: false` says so correctly.
- **Worker's report:** build, race, lint, doc and binary claims are confirmed.
  Tests written after the code are declared. I did not replay its 17 mutants;
  my overlapping ones agree. "A wrong assumption should make the tools refuse"
  holds for B1, not for B2 and B3.

## Verdict

```text
BLOCKING: s15 B1, B2, B3, B4
NON-BLOCKING: listed above
Verdict: BLOCKED
```
