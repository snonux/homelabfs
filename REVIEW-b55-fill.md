# Review 1 of the fill for b55, the NFS guest gate

> **What:** independent review of the filled run sheet and tools of the guest gate G1-G10,
> before any run. **When:** before b55 is corrected or run. **Sections:** verdict, blocking,
> non-blocking, the build and the new head, the seven questions, not checked.

Reviewed: `origin/b55-fill` at `ff060209`, on main `772ac14a`; first at `d2ab7c11`. Report only:
no reviewed file was changed, no lab host was used.

## Verdict: BLOCKED

By F1, F2 and F3, which are the same on the new head. All nine values are right: I built both
binaries and got the operator's hashes. I found no line that can stop, unmount or delete
something that is not the run's own. The blockers are small changes in the tools. A change of
the tools needs a new rehearsal, by the sheet's own rule, and `HOMELABFS_COMMIT` and
`HOMELABFS_SHA256` change if it goes through main.

## BLOCKING

**F1. A daemon that dies by itself outside a workload is INCONCLUSIVE, and the gate then passes.**

- The watchdog looks only while a workload runs. If the daemon dies later (umount, wait for
  the superblock, before the stop), `stop_one` prints `no live lifetime` and returns 0
  (`nfs7-serve.sh:440`). `clean_stop` finds no `exit status` line and gives only a gap
  (`guestgate_eval.py:303-313`). The attempt is repeated, and the repeats pass.
- The real status is in `life-N/server.exit` on f3. Nobody reads it.
- `Guest-gate-run.md:163` promises FAIL ("The daemon dies by itself"). `Guest-gate.md:44-45`
  and the test at `test_guestgate_eval.py:243` say INCONCLUSIVE. They contradict each other.
- Reproduce, with the real driver and evaluator on the runner's fake hosts:
  `python3 -B tools/lab/zz_b55_probe_driver.py Probe.test_daemon_dies_before_the_stop`.
  Result: `mount-01 INCONCLUSIVE`, three PASS, `RESULT G1 PASS (1 inconclusive attempt)`, exit 0.
  On made-up evidence for G1, G3 and G9: cases 1 to 3 of `tools/lab/zz_b55_probe_eval.py`.
- Proposal: `stop` in `guestgate-f3.sh` reports a run lifetime that already ended, with its
  `server.exit`. The evaluator makes that a FAIL. Exceptions: the start was never seen to
  work, a lost answer, or a stop for memory.

**F2. A server that refuses a mount, or does not start again, is INCONCLUSIVE, and the gate then passes.**

- The evaluator never reads `mount.txt`. It reads `server.txt` only for the volume size of G4's
  `fill`, not for a `FAIL`. So these leave only "missing" files behind:

| Case of `zz_b55_probe_eval.py` | What the evidence shows | Attempt | Gate after good repeats |
|---|---|---|---|
| 4, 5 (G1) | the daemon does not start; the server refuses the mount | INCONCLUSIVE | PASS |
| 6 (G3) | after `kill -9` the new mount gets ESTALE | INCONCLUSIVE | PASS |
| 7 (G4) | the full volume starts again but refuses the mount with EIO | INCONCLUSIVE | PASS |
| 8 (G10) | after the loss of authority the volume does not open again | INCONCLUSIVE | PASS |
| 9 (G7) | podman gets EIO from the mount, so no `POD x FAIL` line | INCONCLUSIVE | PASS |
| 10 (G8) | nodemount's mount is refused by the server | INCONCLUSIVE | PASS |

- Cases 6 to 8 are what G3, G4 and G10 are for: the acknowledged data cannot be reached.
  `Guest-gate.md:26` says that a server's error is a FAIL "also if the attempt then ended before its checks".
- Reproduce: `python3 -B tools/lab/zz_b55_probe_eval.py`. Through the driver:
  `zz_b55_probe_driver.py Probe.test_no_start_after_the_loss_of_authority` ends with
  `RESULT G10 PASS (1 inconclusive attempt)`. There the fake host gives no answer (status 255);
  the `FAIL lifetime ... not ready` text itself is only in case 8.
- Proposal: a `FAIL` line of the tools in `server.txt` or `mount.txt`, a refused stage in `nm.txt`, and an
  I/O error in `pods.out` are violations. No answer (124, 137, 255) stays a gap.

**F3. Scripts that nobody reviewed can run as root in the middle of the run.**

- `gate_plan_ok` compares the hashes once, when the command starts (`guestgate.sh:811`). For
  about 2 h every call then reads its script again from the work tree (`joined`, `f3_tool`,
  `rocky_tool`), and the evaluator too. A pull, merge or branch change in that checkout is
  sent to f3 and Rocky as root, against the rule "run only reviewed fills".
- The sheet does not warn. The fence sheet does (2.1: "leave this checkout alone until `finish` has passed").
- Reproduce: `zz_b55_probe_driver.py Probe.test_a_tool_changes_during_the_run`. It changes
  `guestgate-rocky.sh` during the first workload. Result: the changed script was sent to Rocky,
  and `RESULT G1 PASS (0 inconclusive attempts)`.
- Proposal: `plan` copies the tools, and the run uses only that copy, so the undo also still works
  after a change. The sheet should say "leave this checkout alone until `cleanup` has passed".

## NON-BLOCKING

1. **Fence run.** Neither the sheet nor `check` asks whether a fence run owes a finish. The fence
   sheet (section 1) says "No new window while a run owes a finish". The two drivers have
   different locks (`/var/tmp/hfs-guest-lab.lock`, `~/.hfs-fence.lock`), so a fence window could ask
   Rocky to stop between two attempts, when nothing is mounted. Add `fence-window.sh owed` and
   "no fence window during the run" to the preconditions. Before the first fence run it ends
   with 1 and `NO RUN` or `NO RECORD`; say that this is allowed.
2. **G7_IMAGE is not enough as evidence, but fails closed.** User, entrypoint, command and
   architecture were not recorded, and no raw output is committed. `podman run` sets neither
   `--user` nor `--entrypoint`; an entrypoint would swallow `sh -c`. `check` does not ask
   whether the image is still there, and a missing one uses up G7's attempts. Before the run:
   save `podman image inspect ID` and compare those four fields. No pull (`--pull never`) and
   the label are right: `container_file_t` comes from the mount option, so `-v` needs no `:z`.
3. **Kernel log.** "server 172.31.254.1 error: fileid changed" and "contains a readdir loop" are
   errors of the server; both attempts PASS (cases 11 and 12). Only "not responding" is searched. Make them a FAIL.
4. **G7 and the server.** `pods.mountstats` is saved but not judged. Both pods share one client
   cache, so nothing in the verdict shows that the server was asked. Want WRITE above 0.
5. **The daemon's own logs stay on f3.** `server.err`, `server.exit`, `serve.journal` and the dead-man's
   `watchdog.log` are never copied. Those of passed volumes are deleted. The sheet has no step to fetch them.
6. **Expected lines.** The steps table gives commands, times and changes, but not the last line of
   each step: `PASS check`, `RESULT PASS prepare`, `RESULT G1 PASS (N inconclusive ...)`. It does not say
   where to start (repository root, bash) or that the workstation must not sleep. It lists no dry
   run for `run`, although `run --gate all` without `--apply` works. It does not say what to do with
   N above 0: read the attempt before anybody calls the gate passed.
7. **`check` after `prepare`.** Once `prepare` passed, a failure of the test for switch, jail and
   8 GiB is ignored (`guestgate.sh:319-320`), and no attempt looks at disk space. The table says that
   `check` reads it. r8 had about 325 GiB free, so the risk is small.
8. **What stays.** `/var/tmp/hfs-nfs7-keep/RUN` on both hosts is not mentioned. Rocky's
   `/var/tmp/hfs-nfs7-RUN` makes W0 of a later NFS7 window refuse until it is removed by hand
   (`nfs7-window.sh`, `KEEP_PY`: "a run directory on Rocky").
9. **Workstation disk full** is not in the fault table. From reading: `cap` cannot open its file,
   so the umount is not even sent, and the attempt ends PINNED. That is safe, but the sheet should say it.
10. A stop for memory is INCONCLUSIVE by decision, so a daemon above 512 MiB in one attempt can
    still pass the gate. Whoever reads the result must see it: name such attempts in the report.

11. **The toolchain is not in the build commands.** See "The build": the plain go1.27.4 gives other
    bytes. Write `GOTOOLCHAIN=go1.27.4 GOEXPERIMENT=nodwarf5` into both commands of the sheet.
12. **Which commit `TestRealNFSMount` ran on.** The sheet now says "The run before it, with `4ae17540`,
    gave the same. `TestRealNFSMount` ... passed on the same commit". Read as written, that is
    `4ae17540`, which is before kc5. kc5 changed the umount command that this test and G8 use. Name
    the commit; if it was not `772ac14a`, run the test again there before the window.

## The build and the new head

**Build.** Clean clone, detached at `772ac14a1819bf91ffd180a3b3bd5eebd40eac49`, no changed files, output
outside of it, the sheet's two commands, upstream's go1.27.4 for linux/amd64:

| Setting | `homelabfs` | `guestgate-mount` |
|---|---|---|
| `GOEXPERIMENT=nodwarf5` | `5504a9f2da0be5521f323f07943ec3149ca8fcf3921ddd8e0aecf59571634e23` | `21ef8c4b01f9e4c3601c57072e5e90ac50418a617681c5d430526f5eb24c0484` |
| none | `6cf0b404b6d99a1ade08fbd941844e9966abebbfb5babd04c3ce314f64b740e6` | `5ff1f956b872cf430c20764e1110ad6bd6ab714972d9320fef407737d5526722` |

- The first row equals the operator's two hashes. So the distribution's compiler and standard library
  give the same bytes as upstream's, and no `-ldflags` differ. `HOMELABFS_SHA256` is confirmed.
- Between the two rows, `go version -m` of `homelabfs` differs only in the version's suffix `-X:nodwarf5` and the line
  `GOEXPERIMENT=nodwarf5`. The debug sections have another format (DWARF 4 or 5). `.text` has the same
  size and `.gopclntab` the same bytes; `.text` itself differs, which fits data that starts 64 bytes
  later, but I did not compare the instructions.
- The rule of the sheet is met as it is, without weakening: "the same go version (`go version -m FILE`)"
  includes the suffix. Only its text "`-trimpath` and the same go version make it reproducible" is
  easy to misread, see 11 above.
- `guestgate_eval.py placeholders` on `ff060209`: `all 9 placeholders are set`. `772ac14a` is the head of
  main and contains `4ae17540` and kc5, as the precondition wants.

**What changed from `1d213e8a` to `772ac14a`** in the tools and the mount library:

- `nfs7-window.sh`: only `tee -i` in `run_step`. `guestgate.sh` sources this file but disables
  `run_step` (`guestgate.sh:57`), so the gate never runs that line. No other tool changed.
- `internal/nodemount`: the umount is now `umount -i TARGET` (kc5). It skips `umount.nfs`, which waits 10 s for
  port 111 behind the filter. Still never `-f` or `-l`. So G8 measures another command than before, and its
  window of 15 s is no longer used up by one attempt. "is busy" is still recognised: `TestRealUmountCommand` passed here.
- `hook.go` and `Open`: a hook for tests that panics outside a test binary. Without it `Open` does what it did.
- Outside these two directories the daemon changed too: mostly the fault log, the CSI and
  replication parts. The new transaction service is not used: a search for its constructor finds only tests.

**Rehearsal 3.** The text fits otherwise: three runs (`1ec3769c`, `4ae17540`, `772ac14a`), the last on
the commit of the fill, 22 PASS and the three expected SKIPs. No `steps.tsv` or `summary.json` is
committed, so this is the sheet's word. F1 to F3 are not seen by a rehearsal in which nothing fails.

## The seven questions

**(1) Values.** All seven match their source and rule.

| Value | Checked against |
|---|---|
| `R8_RUN`, `R8_W9`, `KERNEL` | `README.md`; `state.json` (W0 to W9 passed); first line of `W9-final/rocky.txt` |
| `PROFILE` p2 | every RESULT under `W8/p2` has `ok: true` |
| `MSYNC_LIMIT_MS` 822 | largest `msync_ms` 274.0, times 3 |
| `OP_SLOWEST_MS` 16.8 | `rename.out` 16.8 (11 lines), `put.out` 9.4 (129 lines) |
| `G7_IMAGE` | 64 hex digits; the only source is the sheet's text, see 2 above |

**(2) Order.** plan, check, prepare, G1, all, status, cleanup is right, and cleanup undoes in the
right order: server, pods, holder, network, jail. Gaps: F3 and 1, 6, 8 above.

**(3) Root lines.** Found right on reading:

- `kill9` checks PID, command line and this volume's config under the volume lock. A PID that was used
  again is refused (the author's test ran). There is a short time between check and signal, as with every PID.
- Umount is never forced or lazy. A mount that stays ends as PINNED, and neither server nor network is touched.
- Pods are removed by label and without force. Volumes are removed only if marked passed and never if failed.
- No VM is stopped or started, and `/etc/pf.conf` is not changed.
- Ctrl-C ends the view only. A lost connection or a dead laptop is covered by f3's dead-man after 120 s;
  the mount then waits for a person. After a reboot of f3 only `cleanup` is left.

**(4) Nothing tested, still PASS.** I found no such path for a single attempt of any gate; missing, cut or
cached evidence was a gap wherever I tried it. Two limits: G6 tests only Rocky's own locks
(`nolock`, as the gate is defined), and G7 see 4 above. Errors of the server: F1, F2 and 3 above.

**(5) Times.** The sheet names no overall guard or end time, so none can be kept: a run ends by its
76 attempts and at most 40 repeats. About 2 h is plausible from r8's call times (my estimate, not
measured). The driver runs in its own session and needs no agent; the dead-man on f3 is
independent of the workstation. A workload that reaches its cap is a FAIL and final, also if it
was only slow. For an earlier end there is `stop`, after the running attempt.

**(6) Replication and fence.** The run writes to `zroot/var/tmp` on f3 (r8's W0). The lab's replicated
subtree is `zroot/bhyve/homelabfs-lab`; guests, f2 and zrepl are not touched. Rocky's own disk
changes only by staged files, logs and podman's layers. For fence see 1 above.

**(7) Shells and users.** Yes, as far as tests with fake hosts show it. All `test_guestgate_*.py`, 208 tests each time:

| Tree | User, `/bin/sh` | Result |
|---|---|---|
| `772ac14a` (its tools equal the new head's), in three parts | root, dash | OK, 1 skipped (no tcsh) |
| `d2ab7c11` | root, dash | OK, 1 skipped (no tcsh) |
| `d2ab7c11` | UID 65534, bash 5.2.21 | OK, 4 skipped (no tcsh; three client tests need root) |

`bash -n` finds nothing in `guestgate.sh`. bash 5.3, where bc5 was seen, was not here. The probes for F1 to F3
gave the same results on both trees. The rehearsal itself needs root, as the sheet says.

## Not checked

- `plan.json`: it does not exist yet. Its hash needs its own look before the run.
- The daemon's changes since `1d213e8a` outside `internal/nodemount`: I read those of the fault log and
  the CSI API, and only listed the rest.
- Anything on f3 or Rocky: FreeBSD's `sh`, `ps`, `daemon` and `jexec`; podman in the private mount
  namespace, and `--network none` together with a pod without infra container; auditd; `modinfo`.
- f3's login shell: no tcsh here, so that one test was skipped.
- The rehearsal was not repeated. `TestRealNFSMount` was tried and cannot run here: this kernel has no NFS client.
- shellcheck (not installed). Whether `zroot/var/tmp` is in another replication job on f3.
- `test_guestgate_client.py` and `test_guestgate_rehearse.py` were run, not read.

This report has no line in `docs/Index.md`, so `tools/docs/doc_index.py check` fails on this branch.
The index is at its limit of 200 lines already, and one more line fails the same check.
