# Review of the fill for b55, the NFS guest gate

> **What:** independent review of the filled run sheet and tools of the guest gate G1-G10,
> before any run: round 2 (the corrected tools), then round 1 (the fill). **When:** before b55
> is run. **Sections:** round 2: verdict, findings, the seven questions, hashes, not checked;
> round 1: verdict, blocking, non-blocking, build, the seven questions, not checked.

# Round 2: the corrected tools

Reviewed: `git diff ff060209..5d9b9bce` (`origin/5d5-gate-review`, one commit). Report only: no
reviewed file was changed, no lab host was used.

## Verdict: PASS for the window, provided that a fourth rehearsal passes

- The rehearsal has to run with the daemon of `772ac14a` and the tools of `5d9b9bce`, and end as
  the sheet's precondition says. `HOMELABFS_COMMIT` and `HOMELABFS_SHA256` stay valid: no Go
  file and no module file differs between `772ac14a` and `5d9b9bce`.
- F1, F2 and F3 of round 1 are fixed, and points 1 to 12 are dealt with. I found no blocker.
- Please correct A1 and A2 in the sheet before the run. They are text only, so no further rehearsal.
- A3 is the main cost that is left: some faults of the rig are now a final FAIL. That can
  waste a gate, never pass a bad one. A new run name, G1 and that gate repeat it.

## Findings, none blocking

**A1. Two commands of the sheet still use the work tree.** "Unmount by hand" sends
`tools/lab/nfs7-rocky.sh`, `guestgate-pins.sh` and `nfs7-client.sh` from the checkout to Rocky as root
and takes the host key from there; step 8 runs the checkout's evaluator. After a merge in the checkout
this is F3 again, by hand. Write `EVIDENCE/reviewed/tools/lab/...` and
`EVIDENCE/reviewed/docs/lab/rocky-known_hosts` in both.

**A2. The sheet does not say these things:**

- **The tools' commit.** It asks for "the reviewed commit of the tools" but names none, and
  `plan` neither checks the checkout nor records its commit. Name `5d9b9bce`, and compare
  `plan.json` with the hashes below.
- **An interrupted `plan`.** If it ends after `plan.json` and before the binaries, `plan` says "a run has
  one plan" and every other action refuses. Nothing is on a host yet: keep the directory, take a new run name.
- **The two `.bin` files.** Without them `cleanup` refuses too (exit 2). The sheet covers only the tools.
  Both can be copied or built again. Keep the two files in `/var/tmp` until `cleanup` has passed.
- **The evidence directory is untracked in the checkout.** `git clean` or `git stash -u` takes journal, plan
  and copies away, and then nothing can run `cleanup`. Name both as forbidden, or use `--evidence` outside.
- **The power-cut driver** (o55, on main since) stops Rocky as well. `owed` sees its runs, but "no fence
  window before `cleanup`" should name it too.
- The good last line of `owed` is `none of the N runs in DIRECTORY owes a finish`, not `... on record ...`.

**A3. Faults of the rig that are a final FAIL.** From made-up evidence, numbers as in
`zz_b55_probe_eval.py`. All are unlikely in one window.

| Case | Fault | Proposal |
|---|---|---|
| 31, 33 | `netstat` failed once, or the port is still in use, at a start or restart. The same at the last stop (32) is INCONCLUSIVE | gap |
| 34 | the volume lock was held too long, for example by the dead-man | gap |
| 35 | Rocky's namespace holder is gone | gap |
| 36 | nodemount's own refusal: it cannot read the mount table, or an older stage is still open (`older-mount`, `unmounting`). Only ENOSPC is excused | judge by `reason`: a FAIL only if `mount` itself failed |
| 37 | "readdir loop" names no server: another NFS mount on Rocky can write it | a gap if Rocky has another NFS mount |
| 41 | one failed `ps`: "ended by itself, status unknown", although the same stop then prints `exit status 0` | gap: the two contradict each other |
| 30 | FreeBSD kills the daemon for memory before the watchdog sees its limit: status 137 | FAIL is defensible; read f3's kernel log first |
| 39 | `run` after a reboot of f3 turns the cut attempt into a FAIL | the sheet allows only `cleanup` then; keep to it |

Also a FAIL, by the author's decision: f3's dead-man after 120 s without the workstation. The evaluator
recognises it and names it. A network outage says nothing about the server, so a gap would be right as well.

**A4. One daemon death can still be repeated away**, if two faults meet: it ended by itself and the answer
of the one last stop is lost. The probe `test_r2_the_stop_has_no_answer` gives `RESULT G1 PASS (1
inconclusive attempt)`. The proof is in the attempt's `daemon.log` (`found life-N ended by itself`), which
the evaluator does not read. Make that line a FAIL later. Until then the sheet's rule covers it: read
`daemon.log` of each inconclusive attempt.

**A5. Small.** The staged `nfs7-serve.sh`, which f3's dead-man runs, is not compared with the plan on f3; the
copy is checked just before it is read a second time. The copy's `nfs7-window.sh` is sourced before its own
hash is checked; that is local only. Damage of it during a run is harmless, because bash has read it.

## The seven questions

**(1) The old probes.** The author is right. Rows 4 to 12 are now FAIL, attempt and gate. Rows 1 to 3 are
INCONCLUSIVE only with my old `stop.txt`. With the text that `guestgate-f3.sh` prints now (1b, 2b, 3b) they are
FAIL, and so is the driver probe: `ENDED BY ITSELF life=1 status=2 ready=yes`, `RESULT G1 FAIL`. The changed tool
was not sent.

`no live lifetime` alone is safe as a gap. The line before it is left out only if a tool had
written its intent to end that lifetime, if nothing was ever started, or in the
moment between the look and the stop. Every later stop says it again from f3's journal; for the lost
answer see A4. A restart that fails is a FAIL in `restart.txt` and `kill.txt` too (20, 21).

**(2) F3.** Every remote call and the evaluator of the driver use the copy, each compared before it is sent.
Only the two commands of A1 do not. Tried, with one file changed during the first workload:

| Changed or missing | Run | `cleanup` then | After it was put back |
|---|---|---|---|
| `nfs7-client.sh` | PINNED, exit 3: the umount was not sent, mount and daemon stay | refuses, 2 | still pinned until unmounted by hand, right |
| `nfs7-serve.sh` | INCONCLUSIVE, exit 4, the daemon stays | refuses, 2 | PASS |
| `guestgate-pins.sh` | PINNED, exit 3, although nothing is mounted | refuses, 2 | PASS |
| `guestgate_eval.py` | ends without a PASS | refuses, 2 | PASS |
| a binary, `plan.sha256`, the host key | not tried | refuses, 2, and names it | PASS |

So `cleanup` can always run after an abort if the evidence directory is whole, and otherwise says what is
missing. The host key comes from the copy; ssh does not write to it. f3's key is the operator's own ssh setting, as before.

**(3) False FAILs.** Not a finding, as it should be: a stop, `kill -9`, SIGQUIT or refuse-all by the tools;
a stop for memory by the watchdog (24); a start or mount without an answer (22, 23); a pod that podman did not
start; the word FAIL inside another line (38). What is left is A3.

**(4) `guestgate-pins.sh`.** It reads only. The comparison for each thread is the shell's own, so
time grows slowly. Here, on the real `/proc` with 251 processes, 4,006 threads in one of them, and four
loops that made and ended processes and threads: 2.9 to 3.2 s, against 1.8 s without it, and never
UNREADABLE. The limit is 150 s, three tries. A process or thread that vanishes is skipped; a live one that
cannot be read counts as pinned.

**(5) New root lines.** On f3: one line in `serve.journal`, the file `gate-since` in the run's own
volume, up to 5 s of waiting for `server.exit`, and reads (`logs`, at most 1 MiB per file; `ifconfig`,
`jls`, `df`). On Rocky: `podman image exists` and `inspect`, and the reads of (4). No new
kill, umount, delete, VM or pf line. The logs are fetched before a passed volume is removed, else it stays.

**(6) The sheet.** The fill is complete: nine values set and unchanged since round 1. The new commit rule is
sound, because the program does not contain the tools; `772ac14a` is still an ancestor of main. Somebody can
run the normal way from the sheet alone, with its last lines and exit codes. For the bad ways, A1 and A2.

**(7) Suites.** All classes of `test_guestgate_*.py`, in four parts, and `test_nfs7_tools.py`, on `5d9b9bce`:

| Suite | User, `/bin/sh` | Result |
|---|---|---|
| `test_guestgate_*.py`, 247 tests | root, dash | OK, 1 skipped (no tcsh) |
| the same | UID 65534, bash 5.2.21 | OK, 6 skipped (no tcsh; five need root, two of them for `guestgate-pins.sh`) |
| `test_nfs7_tools.py`, 106 tests | root, dash | OK |
| its class `Rocky`, 25 tests | UID 65534, bash 5.2.21 | OK |

The test in which only one thread holds a mount ran as root on this machine's real `/proc`.

## Hashes of the tools at `5d9b9bce`

`plan.json` must show these, with the two binaries of round 1.

| File | SHA-256 |
|---|---|
| `nfs7-net.sh` | `af9e29b2172c15be07f0b85320a040405e8da1680aec05bbbbad16374fec39ce` |
| `nfs7-jail.sh` | `6cdf0436fd600ee055b723c7798e705162ac533f696546658ffe1e1cd58acba2` |
| `nfs7-rocky.sh` | `a3ca7b99e0142d099be2a6b1df4f8aa30ce80569d3751bf4ffb5e4c27e8f8970` |
| `nfs7-serve.sh` | `148ec5bce1f1b20a21962a37392a8db4ab361534872f99ab9d60b4a8e084352a` |
| `nfs7-client.sh` | `9398025753874ff402802ef2d69999fda95be53769de226ca9ab99f43744c9f7` |
| `nfs7-client.py` | `408ab2590bd1c06d260c9fa14db78cdb5322195b95093e3affc766f223f14bdb` |
| `nfs7-window.sh` | `f61a77e3fe3ba60e09200e0330f605e8a33ef8f8b6b522ef0e9995a712ff1010` |
| `guestgate.sh` | `ce264a84f76b0058d191c46741b8de2cdda3c73084204ad7331adf81b8c602af` |
| `guestgate_eval.py` | `15bd47b9d930164407f5824203fdebecd952a00fd8a8e25cc9587a8af7c92783` |
| `guestgate-client.py` | `2eb5c30adcd6c2787b4c0162620b6776abbf3180f221cae38252ff13d6907d1b` |
| `guestgate-f3.sh` | `76e0e4eea8edfc3391d5e64040df3ef26d6a52a5e2bcf094b4ef8755060222d6` |
| `guestgate-rocky.sh` | `861ff5469e398fb0eb2410bbc076fcb1a52fff1cb2629fdc3bdbb598facf85f0` |
| `guestgate-pins.sh` | `374018aae432b3114177af8fceb9f0777d6ad9927a58bff588418dcd14f53a77` |
| `rocky-known_hosts` | `d7b158e84b5778bde292b1764c77cde8ae841b1f442a9557148c02c943c50ba5` |

## Not checked in round 2

- Anything on f3 or Rocky: the new lines under FreeBSD's `sh`, `ps`, `grep` and `df`; podman's real
  `inspect` output against `IMAGE_FACTS` (a difference stops `check`, before any change); f3's login shell (no tcsh here).
- The rehearsal and `TestRealNFSMount`, neither of which can run here (no NFS client in this kernel).
- A4 for the volumes that G8 uses again: from reading, the next `start` begins a new account.
- "SIGBUS gives 135" on Rocky through ssh and `nsenter`; read, not run.
- The Go code of the daemon that is on main after `772ac14a`: it is not in this gate.
- bash 5.3. shellcheck (not installed).

`tools/docs/doc_index.py check` fails on this branch for this report, as in round 1 and for the same reason.

# Round 1: the fill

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
