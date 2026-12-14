# zq3 pre-window dispatch rehearsal (task 025) and T7 SELinux facts (task 525), standalone on stock Rocky (2026-12-14)

**Result:** 3 legs PASS, 3 legs SKIP, 0 FAIL. No harness defect found in
the legs that ran. The 525 SELinux facts are collected: Rocky's policy
labels 9p `nfs_t`, and `container_t` may use `nfs_t` files and
directories only through the `virt_use_nfs` boolean, which is **on**.
Nothing was changed on Rocky or f3. This was not a zq3 run: the zq3
high-water mark does not move (T1-T4, r28/r30).

Times are UTC. Tool: `tools/lab/retained9p/rehearsal.py` at `main`
`14d94930`. Fill inputs: the r34 fill (read only, nothing in it edited):
controller batch template `1998229c…`, pod template `8ae43108…`. Private
evidence: `/home/paul/tmp/claude/hfs-xz3-rehearsal-20261214/` (workstation
only). No `stdout.log`, `operator/`, key file or release token was read.

## Why standalone, and what that changes

There is no fill after r34 yet, so no sheet with the 025 lines exists. The
run plan allows the dispatch leg standalone "any day before a fill against
the latest reviewed template". The other legs are written as sheet lines
that rely on a fill's Phase 2 to 4 staging. I ran a leg only if its
prescribed line could run unchanged against what r34 left staged, with
`rNN` = `r34` and `$E` = the new evidence directory:

- `$S` was the repo at `14d94930` (the r34 snapshot has no
  `rehearsal.py`). `guest.py` (`1ff0884d…`), `guest-lock-probe.py`
  (`5c594ab9…`), `check-lock-report.py`, the workstation `ssh`
  (`d4c70b09…`) and both known_hosts pins (`d7b158e8…`, `0688d392…`) are
  byte-identical to the r34 fill's pins, so the r34 template still
  validates.
- `rocky`/`f3` were r34 `session.sh` lines 70-76 copied verbatim
  (`O`, `F3KH`, `RKKH`), pointing at the repo's identical pin files.
  `session.sh` itself was not sourced, so the r34 evidence directory was
  not touched.
- Rocky at the start: bhyve PID 79643, boot `fa5ae449…`, kernel
  `5.14.0-741.34.1.el9_9`, Enforcing, `authorized_keys` `48ca9084…`, no
  9p mount. On f3 only Rocky ran (the hfs-test guests and the test VM were
  stopped and stayed stopped).

## Legs

| Leg | Result | Time (UTC) |
| --- | --- | --- |
| Dispatch: refused `guest.py` request through the controller argv | **PASS** | 08:40:4x |
| Dispatch: 320 s silent hold through the controller argv | **PASS** | 08:40 to 08:46 |
| T8-form lock probe on stock Rocky | **PASS** | 08:40 |
| Hold through session.sh's `rocky` (320 s) | **PASS** | 08:41:05 to 08:46:2x |
| Pod preflight (`pod_fixture.py preflight`) | **SKIP** | not run |
| SELinux query via `pod_fixture.py selinux` | **SKIP** (queried by hand instead, below) | 08:41 |
| f3 host snapshot (`--label rehearsal`) | **SKIP** | not run |
| Phase-probe leg (f3, observer key) | **SKIP** | not run |

The dispatch row counts as one leg (one `p1-rehearsal` verdict), so the
table has 3 PASS legs that make a sheet pass (`p1-rehearsal`,
`p3-rehearsal-lock`, `p3-rehearsal-hold`) and 3 SKIPs
(`p3-rehearsal-pod`, `p3-rehearsal-snapshot`, `p4-rehearsal`).

### Dispatch leg: PASS (`rehearsal.py dispatch`, rc 0)

- **Facts:** the r34 template with impossible Phase 8 values passed the
  controller's own `validate`. Plan `3ab5bea3…`. All 14 checks passed.
  - Refused request: `guest.py` exited 1 (not 255) after 0.95 s. The two
    events were exactly `failure` `Refused` / `guest boot changed` and a
    `terminal` `case` with `syscall_success` false. `transport.json`:
    `outcome` `exited`, `ssh_error_exit` false, keepalive 10 s × 6,
    `stdout_events` 2.
  - Hold: 320.115 s of silence through the f3 jump. `transport.json`:
    `exited`, rc 0, 320.74 s from dispatch to end, one terminal event, not
    killed by the controller.
- **What it proves:** the controller's dispatch path works end to end on
  today's workstation, f3 and Rocky: the targets, both host-key pins, the
  pinned `ssh`, the jump, `python3 -I -c` delivery of the pinned
  `guest.py`, `bounded_child`, `transport.json`, and a 320 s quiet session
  (longer than T1 at about 200 s and T7 at 315 s). R33-1's class (a lost
  quiet session) did not appear on the stock kernel.
- **What it does not prove:** a guest pause under the test kernel (R33-1's
  suspected cause, PM-8). That needs the window.
- **Observation, not a defect:** both `transport.json` files have
  `stderr_last_line` = OpenSSH's "not using a post-quantum key exchange
  algorithm" warning (Fedora 45's client against Rocky's EL9 sshd). It
  arrives at connect time, so a guest that writes to stderr later still
  shows its own last line. The warning is already handled and tested
  (`test_prepared_lab_preflight.py`); no verdict reads that field.

### T8-form lock probe: PASS (`lock-request`, T8's 9r4 line, `lock-check`)

- **Facts:** the request was m1 `/var/tmp/hfs-zq3-zq3-r34/m1`, tag
  `hfs1`, rehearsal mount ID 2. The line ran unchanged, with prefix
  `$E/rh-t8-lock`, through `rocky` against r34's still-staged
  `/root/hfs-zq3-zq3-r34-tools/guest-lock-probe.py` (`5c594ab9…`, equal
  to main). Probe status 10, `check-lock-report.py` rc 10, verdict
  `fail`, error `Refused: exact mountpoint, 9p source and mount ID
  required`, all ten checks in `checks_not_run`, no crash or close error.
  `lock-check`: 7 of 7 checks passed.
- **What it proves:** the whole 9r4 line runs as T8 needs it: the claim
  files, `rocky` with stdin, python3.9, the staged probe, the checker, and
  the verdict and check files. A wrong path or quoting in that line would
  have shown here.

### Hold through `rocky`: PASS (`hold-source`, `rocky ... - 320`, `hold-check`)

- **Facts:** program `cbd950ca…` on stdin, `python3.9 -I -B - 320`. ssh
  rc 0, one terminal line, `slept_seconds` 320.112. `hold-check`: 3 of 3
  checks passed.
- **What it proves:** session.sh's `rocky` (ServerAlive 15 s × 8), which
  T6 and T7 use, keeps a 320 s quiet session alive on the stock kernel.

### Pod preflight: SKIP

- **Reason (fact):** the `preflight` and `selinux` modes are new in
  025. The `pod_fixture.py` that r34 staged on Rocky
  (`/root/hfs-zq3-zq3-r34-pod/pod_fixture.py`, `7c1e545f…`) does not have
  them; main's is `3de7d3b1…`. Staging main's copy and writing
  `preflight-request.json` is Phase 3 work of a fill, which the docs
  define only inside a run. So this leg waits for the first fill after
  r34. Nothing was written to `/root/hfs-zq3-zq3-r34-pod` or `$G`.

### f3 host snapshot: SKIP

- **Reason (fact):** f3's staged `$R/bin/host_snapshot.py`
  (`/var/tmp/hfs-validation-xz3/zq3-r34/bin/`, `b29ffed2…`, read with
  `doas -n sha256 -q`) is r34's. It accepts only `--label`
  `baseline|before|after`, so the prescribed line would fail argparse.
  Main's is `1fe47ca7…`. Restaging `$R/bin` is Phase 2 of a fill.
  `$R/rehearsal-snapshot` was not created.

### Phase-probe leg: SKIP

- **Reason (fact):** no observer key is enrolled
  (`$R/observer` holds only `rocky-known_hosts`; Rocky's
  `authorized_keys` is the pre-run `48ca9084…`). The run plan says a
  standalone run "would need its own observer_key.py enrol and remove",
  but no doc gives those standalone lines. The run-sheet lines that exist
  (r34 sheet 3365-3368, 3800-3801) are part of Phase 4 and 5x: a fresh
  `ssh-keygen` on f3, a copy of the public key to the workstation and to
  Rocky's incoming directory, `enrol` with `--expect-sha256 48ca9084…`,
  then `remove` and `rm` on f3. That changes Rocky's `authorized_keys` and
  moves key files, which this task's rules do not allow outside a
  documented procedure. **Missing:** a reviewed standalone enrol, probe and
  remove block (with the `F1_SSH_SHA256` pin; f3's `/usr/bin/ssh` is
  `6a9e5573…` today) if the leg is ever to run outside a fill.

## Harness defects found

None in the legs that ran. Each prescribed line ran unchanged and passed.
The skips are not defects: those legs depend on a fill's staging by
design. The pod, snapshot and phase-probe legs first run with the first
fill after r34, and their defects, if any, show up there (still before
`stop-rocky`, because `p5ok select` needs their passes).

One procedure note for operators: a `rocky` call without a stdin
redirection inside a bash heredoc reads the rest of that heredoc as its
stdin. It happened once in my post-check (an `ausearch` read the script
instead of the audit log; nothing else ran remotely), and I redid it with
`< /dev/null`. The sheet's own lines either redirect stdin or run one per
shell, so this affects only ad hoc scripts.

## Task 525: SELinux facts on stock Rocky (read only, nothing changed)

`setools-console` (`seinfo`, `sesearch`) is not installed on Rocky, and
installing it would be a change, so I did not. `python3-setools` 4.4.4 (the
library behind both tools) is installed. I queried the **running** policy
(`/sys/fs/selinux/policy`, version 33, MLS on) with it, through
`python3 -I -B -` on stdin, plus `getsebool`, `sestatus`, `ls -Z` and
`matchpathcon`. Packages: `selinux-policy-targeted-38.1.86-1.el9`,
`container-selinux-2.250.0-1.el9`, `podman-5.8.5-5.el9_9`. Enforcing.

**Facts:**

- **9p label:** `genfscon 9p / system_u:object_r:nfs_t:s0`. There is no
  `fs_use` rule for 9p. So the guess in PM-3 is right: 9p mounts get
  `nfs_t`, the same type as NFS.
- **`container_t` and `nfs_t`:** `container_t` has the attributes
  `container_domain`, `svirt_sandbox_domain` and `mcs_constrained_type`.
  Every allow rule from those domains to `nfs_t` for `file` (read, write,
  create, unlink, rename, setattr, lock, map, execute, …) and `dir`
  (add_name, remove_name, create, rmdir, rename, reparent, write, …) sits
  in a `virt_use_nfs` conditional block. The only unconditional rules
  are generic ones: dir `getattr open search` on every `file_type`, and
  file `entrypoint` on `mountpoint`/`exec_type`. `file map` also comes
  through `domain_can_mmap_files`.
- **Booleans now:** `virt_use_nfs` **on** (`getsebool` and the loaded
  policy agree). `virt_use_fusefs`, `virt_sandbox_use_fusefs`,
  `container_use_cephfs`, `virt_use_samba` and `container_manage_cgroup`
  are off; `virt_sandbox_use_all_caps` is on. The full `virt_*`/`container_*`
  list is in the private evidence.
- **MCS:** the file and dir `mlsconstrain` rules for `mcs_constrained_type`
  need `h1 dom h2` (create also needs `l2 == h2`). T7's container runs at
  `s0:c731,c914`, and genfscon objects are `s0`.
- **Paths today:** `/var/tmp/hfs-zq3-zq3-r34/{m0,m1,pod}` are
  `unconfined_u:object_r:user_tmp_t:s0` while unmounted. `matchpathcon`
  gives `<<none>>` for m0. A mounted 9p m0 would show `nfs_t`; that was not
  observed, since stock Rocky has no 9p mount.

**Guesses (reasoning, not tested):**

- With `virt_use_nfs` on, T7's container should get the file and dir
  access its workload needs on m0: the TE rules allow it, and
  `s0:c731,c914` dominates `s0`, so the MCS constraints hold, including
  `l2 == h2` for new files that inherit `s0` from genfscon. So PM-3 is
  probably **not** a blocker on Rocky as configured today, without a
  `context=` mount option.
- That depends on `virt_use_nfs` staying on. It is a persistent setting
  someone turned on (EL9's default is off, by my knowledge, unverified).
  T7 would fail with AVC denials if it were turned off.
- Not covered by these queries: `neverallow` or `dontaudit` rules,
  operations outside `file`/`dir` (for example `lnk_file`, `sock_file`,
  `fifo_file` on m0) and whether the test kernel's 9p client reports
  xattr support differently. Only a real T7 (or a Phase 9 `ls -Zd $G/m0`,
  which PM-3 asks for) settles it.

No boolean, policy, module or file context was changed. Paul decides
whether T7 runs as is (the facts point that way), takes a `context=`
option, or is recorded as unsupported.

## Left behind

- **Rocky:** nothing new. At 08:46:35 the boot ID, kernel, Enforcing
  mode and `authorized_keys` `48ca9084…` were unchanged, and no rehearsal
  process was left (only `firewalld` matched `python3`). There was no 9p
  mount, no `pod-preflight` and no `preflight-request.json`. No AVC came
  after 08:39 (the one AVC of the day is agetty's at 08:37:18, before
  this work). The lock probe and both holds ran from stdin or from the
  staged file with `-I -B` and wrote nothing.
- **f3:** nothing. At 08:46:47 only Rocky's bhyve ran. No
  `$R/rehearsal-*` path exists, and `$R/observer` still holds only
  `rocky-known_hosts`. f3 served as the SSH jump and answered read-only
  queries (`ps`, `sysctl`, `ls`, `doas -n sha256 -q`).
- **Workstation:** private evidence only, no process left.

## Next

- The first fill after r34 carries all six 025 legs in its sheet (Phases
  1, 3 and 4). The three legs skipped here run there for the first time.
- 525: record Paul's T7 decision in the run plan, and add `ls -Zd $G/m0`
  to Phase 9.
