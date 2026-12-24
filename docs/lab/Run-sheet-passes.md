# zq3 run-sheet passes (lq4)

> **History since 2026-12-17:** the guest path is now [local NFS](../NFS-guest-path.md).
> 9p, the custom kernel and zq3 are frozen. Start no new work from this document.
> Task `d55` removed the code from `main`; find it at the tag `last-9p`.


[Run plan](zq3-run-plan.md) · [zq3-r28 sheet](results/20261129-zq3-r28-filled-plan/run-sheet.md) ·
[T6 and T8 lines](Guest-lock-probe.md#run-sheet-lines-9r4) ·
[`sheet-pass.py`](../../tools/lab/sheet-pass.py) ·
[`fill-helper-pins.py`](../../tools/lab/fill-helper-pins.py)

Every run-sheet line runs in its own shell. A check that only prints its
result cannot stop a separate later line: the operator has to. The zq3-r28
fill's sweep found 34 later lines that still ran after a failed check
(review round 2), and review round 3 named the two worst: a failed `select`
did not stop `stop-rocky`, and a refused ARM did not stop T9's CALL.

**The next fill must apply the edits below to the zq3-r28 sheet** and add
the session functions to its `session.sh`. Then each host change named here
runs only behind a **pass**: a file that a check line writes after the check
holds, and that the later line checks again by itself. The zq3-r28 sheet is
the record of that run and stays as it is.

## How a pass works

- **Granted by a check line.** `pgrant NAME KIND ARG…` removes the old pass
  first, before anything else. It then checks the saved evidence with
  [`sheet-pass.py`](../../tools/lab/sheet-pass.py) and writes the new pass
  only if the check holds. It prints `pass NAME`, or `pgrant: STOP: no pass
  NAME` after the reason.
- **Needed by the later line.** `pneed NAME… && <line>` runs the line only if
  every pass belongs to this Phase 1 attempt, its files still have the
  SHA256 recorded at the grant, and the check still holds when run again.
  Anything else prints `pneed: STOP` and runs nothing.
- **Bound to the attempt.** A pass names the attempt in `p1-attempt.json`
  (`p1begin`). A file in `$E` counts only if this attempt wrote it. After a
  new `p1begin`, no older pass counts.
- **Fail closed.** A missing, empty, cut-off, malformed or changed file, a
  link, a file over 1 MiB, an unknown argument or a failed helper refuses.
- **Some steps run once.** `select` and `stop-rocky` each run at most once
  per run (`once-select`, `once-stop-rocky` in `$E`), as the sheet's stop
  rules already require. The Phase 5 drain runs at most once per attempt.
  The marker is made only after every check holds, just before the step.
- **Fresh where time matters.** The nightly gate (`gateok`) and the guard
  budget (`budgetok`) run again on the line itself. A pass cannot carry an
  old `GO` past the 21:25 UTC limit or the guard's end.
- **Cleanup needs one pass only.** No pass gates U1, U2, U3, the observer
  key removal, or any other cleanup line. The one exception is the window
  restore (`$W restore`), wherever it runs, with no ungated exception:
  Phase 11 step 10, Phase 5 block 8's own restore line, and every failure
  or abort path that sends the operator to a restore, the Phase 4 failure
  path included. Each needs `p11-unmounted`, which Phase 11 step 8's lines
  grant right before it ([below](#phase-11-step-8-gate-pu4-r29-5)). The
  rest of Phase 5 block 8 needs no pass. The restore runs only once
  and refuses for good while the native mount is left, so the pass can
  only keep it from being wasted. Before the launch nothing is mounted:
  step 8's recheck prints `no-native-mount` and the grant holds, so an
  early abort is not blocked.
- **No limit changes.** Every bound, floor, cutoff and budget is the sheet's.
  The passes only check results that the sheet already requires.

## Session functions

Add these to the next fill's `session.sh`, after `ck`, `jf`, `gbudget` and
`sha`. `RPID`, `RLSTART` and `STOCK` are zq3-r28's values; the fill
replaces them like every other run value.

```bash
# ==== BEGIN Pass session functions (lq4; add to session.sh) ====
RPID=54016; RLSTART='Sun Nov 29 15:29:10 2026'; STOCK=/boot/vmlinuz-5.14.0-741.28.1.el9_9.x86_64
sp() { ck "$S/tools/lab/sheet-pass.py" "$@"; }
pgrant() { if sp grant "$E" "$@"; then echo "pass ${1:-}"; else echo "pgrant: STOP: no pass ${1:-}"; return 2; fi; }
pneed() { sp need "$E" "$@" || { echo "pneed: STOP: $*"; return 1; }; }
gateok() { ck "$D/sh/n1-gate.py" gate "$E/p1-rocky.txt" "$E/p1-upgrade.txt" "$E/p1-upgrade.json" > /dev/null || { echo "gateok: STOP: no nightly-gate GO now"; return 1; }; }
budgetok() { gbudget "${1:-}" > /dev/null || { echo "budgetok: STOP: gbudget ${1:-}"; return 1; }; }
rcsave() {
    local name=${1:-} rc
    [[ $name =~ ^[a-z0-9][a-z0-9-]*$ && $# -ge 2 ]] || { echo "rcsave: usage: rcsave NAME COMMAND..."; return 2; }
    shift
    if ! (set -C; : > "$E/$name.rc" && : > "$E/$name.txt") 2> /dev/null; then echo "rcsave: STOP: $name was used before"; return 2; fi
    "$@" >> "$E/$name.txt"
    rc=$?
    echo "$rc" >| "$E/$name.rc"
    head -c 16384 "$E/$name.txt"
    echo "rc=$rc"
    return "$rc"
}
p5pass() {
    local step=${1:-} p=${2:-} names=(p5-b-select p5-b-lstart p5-b-vms p5-b-vmm)
    case $step in
        1) names+=(p5-1-recheck p5-1-vms p5-1-vmm p5-a-recheck p5-a-vms p5-a-vmm) ;;
        A) names+=(p5-a-recheck p5-a-vms p5-a-vmm) ;;
        B) ;;
        *) echo "p5pass: STOP: usage: p5pass 1|A|B PREFIX"; return 2 ;;
    esac
    sp drop "$E" "${names[@]}" || { echo "p5pass: STOP: an old pass could not be removed"; return 2; }
    case $step in 1) [[ $p == p5 ]] ;; A) [[ $p =~ ^p5a[0-9]*$ ]] ;; B) [[ $p =~ ^p5b[0-9]*$ ]] ;; esac ||
        { echo "p5pass: STOP: $p is not a prefix for step $step"; return 2; }
    gateok || return 2
    if [[ $step == B ]]; then
        pgrant p5-b-select select "$E/p5-select.json" "$E/p3-kernel-install.json" "$E/p3-kernel-check.txt" "$STOCK" &&
            pgrant p5-b-lstart lines "$E/$p-rocky-lstart.txt" "$RLSTART" || return 2
    else
        ck "$D/sh/p5-recheck.py" "$E/$p-boottime.txt" "$E/$p-rocky-lstart.txt" "$E/$p-facts.json" "$E/$p-owned.json" > /dev/null ||
            { echo "p5pass: STOP: p5-recheck.py refuses $p"; return 2; }
        pgrant "p5-${step,,}-recheck" fields "$E/$p-recheck.json" boottime_equal=true facts_boot_equal=true rocky_lstart_equal=true \
            descriptor_equals_owned=true owned_supported_fdescfs=true pass=true || return 2
    fi
    pgrant "p5-${step,,}-vms" vms "$E/$p-iom-swap.txt" "$RPID" && pgrant "p5-${step,,}-vmm" lines "$E/$p-vmm.txt" rocky || return 2
    echo "p5-pass $step $p"
}
p5ok() {
    case ${1:-} in
        drain) gateok && pneed p5-1-recheck p5-1-vms p5-1-vmm &&
            sp check "$E" fields "$E/p5-estimate.json" drain_recommended=true && sp once-attempt "$E" drain ;;
        select) gateok && pneed p4-unsupported-run p4-unsupported-test p4-observer p4-setup p4-qualify p4-descriptor \
                p5-drain p5-a-recheck p5-a-vms p5-a-vmm &&
            sp once "$E" select ;;
        stop) gateok && pneed p5-b-select p5-b-lstart p5-b-vms p5-b-vmm && sp once "$E" stop-rocky ;;
        *) false ;;
    esac || { echo "p5ok: STOP: no ${1:-} pass"; return 1; }
}
# ==== END Pass session functions ====
```

- `p5pass STEP PREFIX` is Phase 5's check line. Step `1` is block 2 (`p5`),
  `A` Checklist A's repeat (`p5a`, `p5a2`, …) and `B` Checklist B (`p5b`,
  `p5b2`, …). It removes its own and every later step's passes first, needs a
  fresh nightly-gate `GO`, runs `p5-recheck.py` again on the saved files
  (steps 1 and A), and grants the step's passes. It prints `p5-pass STEP
  PREFIX` or a `STOP` line.
- `p5ok drain|select|stop` is the gate of the three Phase 5 host changes. A
  repeat of a block with new names grants the same passes from the new
  files.
- `rcsave NAME COMMAND…` runs a command whose output shows nothing about
  success (window `setup`) into the new files `$E/NAME.txt` and `NAME.rc`.
  It never reuses a name.

## Edits to the zq3-r28 sheet

There are 58 entries. Each names a sheet block and a text that occurs in
exactly one of its lines. `prefix` puts text in front of that line, `replace` and `with`
change one exact part of it (once), and `after` and `before` add whole lines
next to it, in order. The test applies them to the zq3-r28 sheet and fails
if any entry does not match exactly one line. A `9r4:` block is one of the
[T6 and T8 lines](Guest-lock-probe.md#run-sheet-lines-9r4), which replace
the zq3-r28 T6 and T8 lines.

```text
# ==== BEGIN lq4 sheet edits (text: not a command, never run) ====
match: Phase-1a block 1: > $E/p1a-modules-after-unload.txt
after: pgrant p1a-unloaded no-modules $E/p1a-modules-after-unload.txt fusefs.ko fdescfs.ko

match: Phase-2 block 1: && echo absent"
replace: && echo absent"
with: && echo absent" > $E/p2-absent.txt
after: pgrant p2-absent lines $E/p2-absent.txt absent

match: Phase-2 block 1: doas -n tar -x
prefix: pneed p1a-unloaded p2-absent &&

match: Phase-2 block 1: | diff - $D/stage/f3-expected.sha256r
replace: | diff - $D/stage/f3-expected.sha256r
with: > $E/p2-f3.sha256r
after: pgrant p2-hash same $E/p2-f3.sha256r $D/stage/f3-expected.sha256r

match: Phase-2 block 1: | diff - $D/stage/f3-expected.stat
replace: | diff - $D/stage/f3-expected.stat
with: > $E/p2-f3.stat
after: pgrant p2-stat same $E/p2-f3.stat $D/stage/f3-expected.stat

match: Phase-3 block 1: echo EXISTS $d; done'
replace: done'
with: done; echo checked' > $E/p3-absent.txt
after: pgrant p3-absent lines $E/p3-absent.txt checked

match: Phase-3 block 1: rocky 'tar -x -p
prefix: pneed p2-hash p2-stat p3-absent &&

match: Phase-3 block 1: | diff - $D/stage/rocky-expected.sha256sum
replace: | diff - $D/stage/rocky-expected.sha256sum
with: > $E/p3-rocky.sha256sum
after: pgrant p3-hash same $E/p3-rocky.sha256sum $D/stage/rocky-expected.sha256sum

match: Phase-3 block 1: $K install
prefix: pneed p3-hash &&

match: Phase-3 block 1: - stage --run-id
prefix: pneed p3-hash &&

match: Phase-3 block 1: pod_fixture.py build
prefix: pneed p3-hash &&

match: Phase-4 block 1: | diff - $D/facts/
replace: | diff - $D/facts/f3-usr-bin-ssh-20261129T153117Z.sha256 && echo F1-unchanged
with: > $E/p4-f3-ssh.sha256r
after: pgrant p4-f1 same $E/p4-f3-ssh.sha256r $D/facts/f3-usr-bin-ssh-20261129T153117Z.sha256

match: Phase-4 block 1: > $E/p4-rocky-pin.txt
after: pgrant p4-rocky-pin rocky-pin $E/p4-rocky-pin.txt "$RLSTART"

match: Phase-4 block 2: umask 277
prefix: pneed p4-f1 p4-rocky-pin &&

match: Phase-4 block 2: f3 doas -n sha256 -r $R/records/fdescfs-plan.json
replace: -r $R/records/fdescfs-plan.json
with: -r $R/records/fdescfs-plan.json > $E/p4-plan.sha256r
after: pgrant p4-plan lines $E/p4-plan.sha256r "$WP $R/records/fdescfs-plan.json"

match: Phase-4 block 3: memgate p4 1 &&
prefix: pneed p4-f1 p4-rocky-pin p4-plan &&

match: Phase-4 block 3: test ! -e $E/p4-unsupported-before.stdout
after: pgrant p4-unsupported-run fields $E/p4-unsupported-before.txt error=null exit=0
after: pgrant p4-unsupported-test gotest $E/p4-unsupported-before.stdout TestDescriptorExecNativeUnsupported

match: Phase-4 block 4: --stage process-observer
replace: p4ok &&
with: p4ok && pneed p4-unsupported-run p4-unsupported-test &&

match: Phase-4 block 4: p4-observer.py
after: pgrant p4-observer fields $E/p4-process-observer-check.json pass=true

match: Phase-4 block 5: && echo absent"
replace: && echo absent"
with: && echo absent" > $E/p4-window-absent.txt
after: pgrant p4-window-absent lines $E/p4-window-absent.txt absent

match: Phase-4 block 5: $W setup
replace: p4ok && f3 "doas -n /usr/local/bin/python3.12 -I -B $W setup" | tee $E/p4-window-setup.txt
with: p4ok && pneed p4-observer p4-plan p4-window-absent && rcsave p4-window-setup f3 "doas -n /usr/local/bin/python3.12 -I -B $W setup"
after: pgrant p4-setup rc $E/p4-window-setup.rc

match: Phase-4 block 5: --stage qualify
replace: p4ok &&
with: p4ok && pneed p4-setup &&
after: pgrant p4-qualify fields $E/p4-window-qualify.txt error=null exit=0

match: Phase-4 block 5: | tee $E/p4-check-descriptor-exec.txt
after: pgrant p4-descriptor fields $E/p4-check-descriptor-exec.txt mount_type='"fdescfs"' supported=true

match: Phase-4 block 5: doas -n kldload /boot/kernel/fusefs.ko
replace: p4ok &&
with: p4ok && pneed p4-setup p4-qualify p4-descriptor &&

match: Phase-4 block 6: ssh-keygen
replace: p4ok &&
with: p4ok && pneed p4-setup p4-qualify p4-descriptor &&

match: Phase-4 block 6: cat > /root/hfs-zq3-zq3-r28-incoming/id_ed25519.pub
replace: p4ok &&
with: p4ok && pneed p4-setup p4-qualify p4-descriptor &&

match: Phase-4 block 6: - enrol --run-id
replace: p4ok &&
with: p4ok && pneed p4-setup p4-qualify p4-descriptor &&

match: Phase-5 block 2: | tee $E/p5-vmm.txt
after: p5pass 1 p5

match: Phase-5 block 4: debug.uma_reclaim=2
prefix: p5ok drain &&

match: Phase-5 block 5: | tee $E/p5a-nightly-gate.txt
before: pgrant p5-drain drain $E/p5-estimate.json $E/p5-uma-before.txt $E/p5-uma-reclaim.txt $E/p5-uma-after.txt

match: Phase-5 block 5: | tee $E/p5a-vmm.txt
after: p5pass A p5a

match: Phase-5 block 6: $K select $KP
prefix: p5ok select &&

match: Phase-5 block 7: | tee $E/p5b-vmm.txt
after: p5pass B p5b

match: Phase-5 block 9: --approved-action stop-rocky
prefix: p5ok stop &&

match: Phase-5 block 9: > $E/p5-stopped.txt
after: pgrant p5-stopped stopped $E/p5-stopped.txt

match: Phase-6 block 1: > $E/p6-admission.txt
after: pgrant p6-idle idle $E/p6-admission.txt

match: Phase-6 block 1: | tee $E/p6-bar.json
after: pgrant p6-bar fields $E/p6-bar.json pass=true

match: Phase-6 block 1: descriptor-equals-owned
after: pgrant p6-descriptor same-json $E/p6-descriptor.json $E/p5-owned.json

match: Phase-7 block 1: host.py setup
prefix: pneed p5-stopped p6-idle p6-bar p6-descriptor &&
after: pgrant p7-setup fields $E/p7-host-setup.json vmm_absent_before=true nmdm_absent_before=true

match: Phase-7 block 1: runtime-volume-init.py
prefix: pneed p7-setup &&
after: pgrant p7-volume fields $E/p7-volume-init.json status='"initialised"'

match: Phase-8 block 2: bootstrap.py run
prefix: pneed p7-setup p7-volume && hpin &&

match: Phase-9 block 1: obsfile observe-p9
prefix: budgetok phase9 &&

match: Phase-9 block 1: p9-observe.py
after: pgrant p9-observe fields $E/p9-observe-check.json pass=true

match: Phase-10 block 3: obsfile obs-credentials-baseline
prefix: budgetok T1 && pneed p9-observe &&

match: Phase-10 block 3: caseok credentials &&
prefix: pneed p9-observe &&

match: Phase-10 block 4: obs $RT obs-sync-baseline
prefix: budgetok T2 &&

match: Phase-10 block 5: obs $RT obs-metadata-baseline
prefix: budgetok T3 &&

match: Phase-10 block 6: obs $RT obs-namespace-baseline
prefix: budgetok T4 &&

match: 9r4: T6 lock probe: if n=
prefix: budgetok T6 &&

match: Phase-10 block 8: cat > /root/hfs-zq3-zq3-r28-pod/request.json
prefix: budgetok T7 &&

match: Phase-10 block 8: rocky 'sha256sum /root/hfs-zq3-zq3-r28-pod/request.json'
replace: request.json'
with: request.json' > $E/t7-request.sha256sum

match: Phase-10 block 8: sha $E/pod-request.json
after: pgrant t7-request lines $E/t7-request.sha256sum "$(sha $E/pod-request.json)  /root/hfs-zq3-zq3-r28-pod/request.json"

match: Phase-10 block 8: pod_fixture.py run
prefix: pneed t7-request &&

match: Phase-10 block 9: obs $RT t9-pre-arm
prefix: budgetok T9 &&

match: Phase-10 block 9: jf $E/t9-armed.json status
after: pgrant t9-armed fields $E/t9-armed.json status='"ARMED"'

match: Phase-10 block 9: --step lost-reply-call
prefix: pneed t9-armed &&

match: Phase-10 block 9: --step lost-reply-reread
prefix: pneed t9-armed &&

match: Phase-10 block 10: --step quiesce
prefix: budgetok T10 && pneed t9-armed &&
# ==== END lq4 sheet edits ====
```

A `prefix` is followed by one space. A `replace` that ends in `&&` keeps
the space after it in the line.

In the T7-early order (t25; the r40 fill) the T7 and T6 prefixes take
the order's gate names: `budgetok T7early` on block 8's request upload
(or **`budgetok T7alone`** when `gbudget T7early` said STOP with `then`
`T7alone`, 145 review round 1), `budgetok T7run` on the run line, and
`budgetok T6late` on the T6 lock-probe line. `budgetok` fails closed on
any of them as on `T6`/`T7`.

### What each pass needs

| Pass | Granted from | Gates |
|---|---|---|
| `p1a-unloaded` | `kldstat` after the unloads lists neither module | Phase 2 extraction |
| `p2-absent`, `p2-hash`, `p2-stat` | `absent`; the staged hashes and modes equal the fill's files byte for byte | Phase 2 extraction (`absent` only); Rocky staging |
| `p3-absent`, `p3-hash` | the loop printed only `checked`; Rocky's hashes equal the fill's | Rocky extraction; kernel `install`, observer `stage`, pod `build` |
| `p4-f1`, `p4-rocky-pin`, `p4-plan` | f3's ssh hash equals the fact; Rocky's start time, `/dev/vmm` exactly `rocky`, no fusefs or fdescfs; the plan's `sha256 -r` line | the plan write; the `unsupported-before` guard; `setup` (`p4-plan`) |
| `p4-unsupported-run`, `p4-unsupported-test` | the guard's `"error": null`, `"exit": 0`; exactly one passed run of the test | the `process-observer` guard; `select` |
| `p4-observer` | `p4-process-observer-check.json` `"pass": true` | `setup`; `select` |
| `p4-window-absent`, `p4-setup`, `p4-qualify`, `p4-descriptor` | `absent`; `setup` exit 0 (`rcsave`); qualify's `"error": null`, `"exit": 0`; fdescfs, supported | `setup`; `qualify`; the fusefs load; the three observer key lines; `select` (the last three) |
| `p5-1-*`, `p5-a-*` | fresh nightly-gate `GO`; `p5-recheck.py` again and all six fields `true`; `rocky` `Running (RPID)`, every other VM `Stopped`, at least one swap device, each `Used` 0; `/dev/vmm` exactly `rocky` | the drain (`1`); `select` (`A`) |
| `p5-drain` | `drain_recommended` `true` with all three drain files, or `false` with none | `select` |
| `p5-b-*` | fresh `GO`; `select`'s `step`, `next_entry` = the installed entry, `default_kernel` = `STOCK`, `saved_entry` = the stock entry; Rocky's start time; VMs, swap and `/dev/vmm` as above | `stop-rocky` |
| `p5-stopped`, `p6-idle`, `p6-bar`, `p6-descriptor` | every VM `Stopped`, `no-rocky-process`, `no-vmm`; at least one swap device, each `Used` 0, `no-vmm`, one fdescfs `/dev/fd`; `"pass": true`; descriptor = owned | `host.py setup` |
| `p7-setup`, `p7-volume` | `vmm_absent_before` and `nmdm_absent_before` `true`; `"status": "initialised"` | `volume-init` (`p7-setup`); the bootstrap launch (both, with `hpin`) |
| `p9-observe` | `p9-observe-check.json` `"pass": true` | T1's baseline OBSERVE and dispatch |
| `t7-request` | Rocky's `sha256sum` of the request equals the local file's | T7's `pod_fixture.py run` |
| `t9-armed` | `t9-armed.json` `"status": "ARMED"` | T9's CALL and reread; T10's quiesce |

The Phase 4 passes that `select` needs are Checklist A's "every check from
Phases 0 to 4 passed" where a file shows it: `unsupported-before`, step 1a,
`setup`, `qualify` and the descriptor check.

A repeat or retry that the sheet allows (`p5a2-…`, `p6-bar-2.json`,
`unsupported-before-2`, a `-resume`) saves under its new name, and its own
`pgrant` line names the new file. It grants the same pass, and the old pass
is gone before the new check runs.

`p5ok drain` also needs `drain_recommended` `true` on its own line, and
the drain runs once per attempt. Phase 6's own drain (only if the bar fails
and step 1b did not run, with `p6-uma-*` names) keeps the zq3-r28 text,
without `p5ok drain`: that one would refuse it, because
`drain_recommended` was `false`. `select` and `stop-rocky` run once per
run. A `once` marker is never removed: after a refused or failed step, the
sheet's existing failure path applies, and another `select` needs a new
run. **Checklists A and B stay as they are.** The operator still reads
every result and writes it in the run log; the passes stop a line that
would run anyway.

**The guard budget is checked once per step, when the step starts, as in
zq3-r28.** `budgetok STEP` sits only on the step's first host line after
its `gbudget STEP` line: Phase 9's first OBSERVE (after the three
`ssh-noop` timings, which change nothing), each case's baseline OBSERVE (T1-T4), the T6 probe,
T7's request upload, T9's first OBSERVE and T10's quiesce. `guard-budget.py`
charges the whole step again from the current time, so a later line of a
started step (T1's dispatch, T7's pod run, T9's ARM and CALL, any release,
correlation, OBSERVE or cleanup line) never runs it. A STOP there would
shorten a step that the sheet's own rule had admitted.

**`p5-b-*` has no age limit.** A pause between Checklist B and
`stop-rocky` is still the operator's check: Checklist B's rule repeats its
four lines as `p5b2-…` (then `p5pass B p5b2`). `p5ok stop` re-runs the
nightly gate on its own line.

**Where an `absent` check writes now.** Phase 2's check writes `absent` (or
nothing, if a path exists) to `p2-absent.txt`, and Phase 4's window check
to `p4-window-absent.txt`. Phase 3's Rocky loop writes one `EXISTS <path>`
line per existing path, then `checked`, to `p3-absent.txt` instead of the
terminal: read that file for the paths. Only exactly `checked` passes.

## Lines left as operator checks

From the zq3-r28 sweep (34 later lines, review round 2):

- **Phase 1 facts before the unloads** (an iormesh VM, swap, `/.autorelabel`,
  the kernel split, pod runtime drift). The Phase 1 batches are free text,
  and no checker parses them yet. `p1ok` already needs the memory pass and
  the nightly gate. The VMs, swap and `/dev/vmm` are checked again, with a
  pass, before every Phase 5 host change.
- **Phase 3 pod manifest digest.** The sheet lets the operator explain a
  different digest before `build`. A gate would forbid that, which changes
  the operator's task; it needs Paul's decision. `build` now needs
  `p3-hash`.
- **Phase 8's operator key check.** It reads only the key's metadata; the
  bootstrap line now needs `hpin` and the Phase 7 passes. Without a usable
  key the signer and `sign_watch.py` fail closed: the request stays
  unsigned and the driver times out before READY.
- **T1-T4 failures before T6 and T7, and T9's own verdict before T10.** There
  is no single record of a case's result yet. `caseok`, the budget gates,
  `t9-armed`, and the controller's own refusal of lifecycle steps until
  every planned case is released (shown by the real controller in the
  zq3-r28 sweep) remain.
- **The five lines after a failed `retainwait`** (`correlate.py case`,
  `release`, and T2's baseline OBSERVE, `basewait` and dispatch). The real
  controller and correlator refused each of them in the zq3-r28 sweep
  (`sweep-r2-real.py`), and changed no controller file or state.
- **`f3 "doas -n $ARM"` and `f3 "doas -n $RST"` after `correlate.py
  command` refused.** Then `p10-argv.py` prints nothing, `ARM` or `RST` is
  empty, and the line sends a bare `doas -n`, which runs no command. The
  CALL after a refused ARM needs `t9-armed`.
- **Phases 11 and 12** (`gone=no` before `host.py cleanup`, a set
  `next_entry` before `poweroff`, an unfinished Phase 11 before
  `start-rocky`, a failed `check --expect stock` before U2 `remove`). These
  are cleanup and restore, which must never be blocked. A listed native
  mount before `restore` is no longer an operator check: since pu4 the
  restore needs `p11-unmounted`. Two real tools refuse by themselves:
  `host.py cleanup --child-pid` while that PID exists, and `vms.sh
  start-rocky` while any `hfs-zq3-*` vmm context or process exists
  ([test_vms_sh.py](../../tools/lab/test_vms_sh.py)).

## Phase 11 evidence archives (br4)

zq3-r28's step 1 copy `f3-evidence.tar` printed `tar: (null)` and exited 1
(R28-6), but `tar -tf` listed it cleanly. It lacks the end-of-archive
blocks and stops exactly at a 10240-byte record boundary, right after
`runtime/owner/provider-1/controlled-validation-v1.db`. Compared with the
T6 owner snapshot taken two minutes before, it is missing
`runtime/owner/forwarder/` (`forwarding`, `forwarding.lock`, `issued`),
`runtime/owner/provider-0/controlled-validation-v1.db` and all of
`launch/`, not only `launch/`.

**Why.** The exporter (the bhyve child, still running at step 1, since the
guest powers off at step 5) replaces its forwarder ledger atomically: it
writes `forwarder/forwarding.next`, then renames it over `forwarding`
(`hfs9p_ledger_protect`). bsdtar read the directory, wrote a member's
header and then could not open the file to copy its data, because the
rename had moved it. libarchive reports that failure without a message
(`(null)`), and bsdtar exits at once, without writing its last partial
record or the end-of-archive blocks. Every path after that point is lost,
and `launch` came last. The same race most likely explains R25-2: that owner snapshot
also stopped within one record of `forwarder/`. bsdtar 3.8.9 shows exactly this on
the workstation: a loop that replaces `forwarding` through
`forwarding.next` while bsdtar archives the directory gave `bsdtar:
(null)`, rc 1, and an archive cut at a record boundary in 3 to 6 of 300
tries. (A file that only shrinks or grows is padded or cut without an
error, and a file that cannot be opened at all fails with a message.)

**The next sheet's step 1** copies each archive once with a bound,
checks it, and allows exactly one read-only retry under a new name:

- `evtar NAME ARG…` runs `doas -n tar -c -f - ARG…` on f3 through `f3a`
  (300 s, then 10 s to the kill) into the new files `NAME.tar`,
  `NAME.stderr`, `NAME.rc` and `NAME.args`. It refuses a name used before,
  so nothing is ever overwritten.
- `evcheck NAME TOP…` runs [`archive-check.py`](../../tools/lab/archive-check.py):
  rc 0, empty stderr, every member readable to its end, the end-of-archive
  blocks after the last member, and at least one member under each TOP.
  A complete copy prints `NAME-complete`. An incomplete one is renamed
  `NAME.incomplete.partial` (link, then unlink; never over an existing
  file), so no later `*.tar` line reads it, and prints
  `NAME-incomplete-renamed`. Its report stays in `NAME.check.json`.
  Any other checker result is a STOP that leaves `NAME.tar` as it is,
  unchecked: rc 2 for an input over its size limit or unreadable, or an
  internal error, which the checker also reports as 2; or the `ck`
  timeout's own rc (124, or 137 after the kill), which the STOP line prints.
- `evretry NAME` runs only after that rename: one more `evtar NAME-2` with
  the arguments saved in `NAME.args`, so the same read-only command. It
  prints `no-retry-needed` only when `NAME.check.json` (a regular file)
  records `"complete": true`. If `NAME.tar` exists without that record
  (the check STOPPED, never ran, or found it incomplete but could not
  rename it), it STOPs (rc 2) without a retry instead of calling that copy
  fine: the run log records that STOP, and step 1a's result from that
  copy counts as unchecked. It prints
  `retry-already-taken` (rc 1) if `NAME-2` exists. A `-2` name is never
  retried. An incomplete `NAME-2` is renamed like the first; record it,
  never retry again. The staging directories stay on f3 for a later
  approved read.
- `launch` now comes first in the copy, so the volatile `runtime/owner`
  tree is last. The owner snapshots of Phase 10 also hold that tree.

These lines are evidence only: whatever they print, the cleanup continues
with step 1a, in order. Like every Phase 11 line except step 10's restore
(pu4), none needs a pass.
Step 1a reads whichever `.tar` copy exists (`ls` drops a missing name):
a complete one, or, after an `evcheck` or `evretry` STOP, an unchecked
copy (the first, or `-2` when `evcheck NAME-2` STOPPED), whose fence
result the run log then marks as unchecked.

```bash
# ==== BEGIN Evidence archive session functions (br4; add to session.sh) ====
f3a() { timeout -k 10 300 /usr/bin/ssh $O $F3KH -- paul@10.20.0.133 "$@" </dev/null; }
evtar() {
    local name=${1:-} rc
    [[ $name =~ ^[a-z0-9][a-z0-9-]*$ && $# -ge 2 ]] || { echo "evtar: usage: evtar NAME TAR-ARGUMENT..."; return 2; }
    shift
    if ! (set -C; : > "$E/$name.rc" && : > "$E/$name.stderr" && : > "$E/$name.tar" && echo "$*" > "$E/$name.args") 2> /dev/null; then
        echo "evtar: STOP: $name was used before; nothing copied"; return 2
    fi
    f3a "doas -n tar -c -f - $*" >> "$E/$name.tar" 2>> "$E/$name.stderr"
    rc=$?
    echo "$rc" >| "$E/$name.rc"
    head -c 4096 "$E/$name.stderr"
    echo "$name rc=$rc"
}
evcheck() {
    local name=${1:-} rc
    [[ $name =~ ^[a-z0-9][a-z0-9-]*$ && $# -ge 2 ]] || { echo "evcheck: usage: evcheck NAME TOP..."; return 2; }
    shift
    if [[ ! -e $E/$name.rc ]]; then echo "$name: not-taken"; return 0; fi
    if [[ -e $E/$name.check.json || ! -e $E/$name.tar ]]; then echo "evcheck: STOP: $name was checked before"; return 2; fi
    (set -C; ck "$S/tools/lab/archive-check.py" "$E/$name.tar" "$E/$name.rc" "$E/$name.stderr" "$@" > "$E/$name.check.json")
    rc=$?
    head -c 4096 "$E/$name.check.json"
    if [[ $rc == 0 ]]; then
        echo "$name-complete"
    elif [[ $rc == 1 ]] && ln -- "$E/$name.tar" "$E/$name.incomplete.partial" && rm -- "$E/$name.tar"; then
        echo "$name-incomplete-renamed"
    else
        echo "evcheck: STOP: $name not checked (rc $rc) or not renamed; kept as it is"; return 2
    fi
}
evretry() {
    local name=${1:-} args
    [[ $name =~ ^[a-z0-9][a-z0-9-]*$ && $name != *-2 && $# -eq 1 ]] || { echo "evretry: usage: evretry NAME (never a -2 name)"; return 2; }
    if [[ -e $E/$name.tar ]]; then
        if [[ -f $E/$name.check.json && ! -L $E/$name.check.json ]] &&
            timeout -k 1 10 python3 -I -B -c 'import json, sys; sys.exit(json.load(open(sys.argv[1]))["complete"] is not True)' "$E/$name.check.json" 2> /dev/null; then
            echo no-retry-needed; return 0
        fi
        echo "evretry: STOP: $name.tar is not recorded complete in $name.check.json; not retried"; return 2
    fi
    [[ -e $E/$name.incomplete.partial ]] || { echo "evretry: STOP: $name was not found incomplete"; return 2; }
    if [[ -e $E/$name-2.rc ]]; then echo retry-already-taken; return 1; fi
    read -r -a args < "$E/$name.args" && [[ ${#args[@]} -gt 0 ]] || { echo "evretry: STOP: no saved arguments for $name"; return 2; }
    evtar "$name-2" "${args[@]}"
}
# ==== END Evidence archive session functions ====
```

The edits to the zq3-r28 Phase 11 block 3, in the format above:

```text
# ==== BEGIN br4 sheet edits (text: not a command, never run) ====
match: Phase-11 block 3: > $E/f3-evidence.tar
replace: f3 "doas -n tar -c -f - --exclude control.sock -C $R guard records runtime/owner launch" > $E/f3-evidence.tar
with: evtar f3-evidence --exclude control.sock -C $R launch guard records runtime/owner
after: evcheck f3-evidence launch guard records runtime/owner
after: evretry f3-evidence
after: evcheck f3-evidence-2 launch guard records runtime/owner

match: Phase-11 block 3: > $E/f3-window-evidence.tar
replace: f3 "doas -n tar -c -f - -C /var/tmp/hfs-fdescfs-windows zq3-r28" > $E/f3-window-evidence.tar
with: evtar f3-window-evidence -C /var/tmp/hfs-fdescfs-windows zq3-r28
after: evcheck f3-window-evidence zq3-r28
after: evretry f3-window-evidence
after: evcheck f3-window-evidence-2 zq3-r28
after: ls $E | grep -E '^f3-(window-)?evidence'

match: Phase-11 block 3: p11-fence.py $E/p11-runtime-stderr.txt $E/f3-evidence.tar
replace: $E/f3-evidence.tar $(ls
with: $(ls $E/f3-evidence.tar $E/f3-evidence-2.tar
# ==== END br4 sheet edits ====
```

The run log records each `evtar` rc, each `evcheck` result (and its
`problems` when incomplete), each `evretry` result (`no-retry-needed`,
the retry's rc, `retry-already-taken` or a STOP) and whether the retry ran.

## f3 strings and csh (cu4, R29-2)

f3's login shell is tcsh: `f3 …` (and the session's `tf3`, `f3m`, `f3o`
and `f3a`) hand their joined words to `tcsh -c`. In zq3-r29's attempt 2,
`f3 'doas -n swapoff -a 2>&1 && doas -n swapon -a 2>&1'` lost f3's swap:
tcsh read `2>&1` as the argument `2` plus `>& 1`, swapoff removed the
device and failed on `2`, and swapon never ran.

[`f3-csh-lint.py`](../../tools/lab/f3-csh-lint.py) `FILE…` rebuilds the
string tcsh receives from every f3-family call in a sheet's ```` ```bash ````
blocks (or a whole `session.sh`). Bash's own expansions become a
placeholder; local redirections, pipes and comments end the string;
`tf3`'s LABEL and SEQUENCE are not sent. A single-quoted `sh -c '…'`
body reaches sh as it is and is skipped. A double-quoted `sh -c "…"` body
is not safe: tcsh expands `$` and backquotes in it before sh runs it
(`doas -n sh -c "y=1; echo $y"` aborts with `y: Undefined variable.` and
the rest of the string never runs), so it must hold neither. It flags a
digit before `>`, `&>`, `$(…)`, `${…:-…}`, `<<`,
`then`/`fi`/`do`/`done`/`esac`, `VAR=value` prefixes (use `env`), `export`,
`{ }` grouping, `>|` and unquoted `*`, `?`, `[`. Anywhere in the string,
even inside single quotes and sh bodies, it flags `!` before anything but
white space or `=` (tcsh history substitution: `Event not found.`).
Backquotes and `|&` are valid csh and are not flagged. It also lints the
values of `NG` and `W`. `ARM` and `RST` are not linted: `p10-argv.py`
builds them at run time from csh-safe tokens only. Exit 1 with one
`FILE:LINE: problem: remote string` line per finding, 0 if clean.

**Every fill runs it.** Before review, the fill runs
`python3 -I -B $S/tools/lab/f3-csh-lint.py $D/run-sheet.md $D/session.sh`
and fixes every finding: anything an f3 string cannot say goes to `sh` on
stdin (`f3 sh -s < FILE`, `f3 doas -n sh -s < FILE`). Once published, the
sheet is linted again by
[`test_csh_lint.py`](../../tools/lab/test_csh_lint.py): every
`results/*-filled-plan/run-sheet.md` from zq3-r8 (20261110) on, and the
`session.sh` its `source` line names when that private file exists on
the workstation, must lint clean; the test prints which `session.sh`
files it linted and which it skipped as absent. A `*-filled-plan`
directory whose name does not start with `YYYYMMDD-`, or a selected one
without `run-sheet.md`, fails the test. Older sheets are run records and
are not linted: the first zq3 sheet (20261108) has `2>/dev/null` in f3
strings, and r6 and r7 (also 20261110) keep their session summary in a
bash block, which reads as an f3 call.

## Phase 11 step 8 gate (pu4, R29-5)

In zq3-r29's attempt 4, Phase 11 step 8's check listed the native FUSE
mount at `$R/runtime/mnt`. The operator went on to steps 9 and 10 without
step 8's unmount and recheck (zq3-r2's R2-6 slip again). The window
restore unmounted its own fdescfs, then refused with `normal mount restore
incomplete; retain resources` and wrote no `restoration-summary.json`. Its
`restore.intent.json` now refuses every second dispatch by design, so the
summary is lost for good. The sheet's comment "must print no-native-mount
before step 10" only printed; nothing stopped the restore.

**The next fill uses these lines for Phase 11 steps 8 to 10**, in place of
zq3-r29's. The fill replaces the run values (`zq3-r29` in the observer key
and summary paths) like every other run value. Only steps 8 and 10 change:
both checks match the mount point exactly, the recheck now writes its
file, a new line grants `p11-unmounted` from it, and the restore needs
that pass.

```bash
# ==== BEGIN pu4 Phase-11 steps 8-10 (run each line on its own) ====
# 8. native FUSE mount: check, unmount if listed, then always recheck; the recheck grants p11-unmounted (pu4, R29-5)
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" | tee $E/p11-native-check.txt
f3 "doas -n umount $R/runtime/mnt"; echo rc=$?   # only if step 8's check listed it; busy or error (rc not 0): stop and preserve
f3 "mount -p | grep -E '[[:space:]]$R/runtime/mnt[[:space:]]' || echo no-native-mount" > $E/p11-native-recheck.txt; cat $E/p11-native-recheck.txt   # always, after the unmount, or after a check that printed no-native-mount
pgrant p11-unmounted lines $E/p11-native-recheck.txt no-native-mount   # "pass p11-unmounted" required before step 10; a STOP: the mount is still listed (or f3 gave no answer): run step 8's unmount, then the recheck and this line again
# 9. observer key on f3: this exact plain line, literal paths, never inside a script (zq3-r5); in bash, never zsh (zq3-r13)
f3 "doas -n rm -- /var/tmp/hfs-validation-xz3/zq3-r29/observer/id_ed25519 /var/tmp/hfs-validation-xz3/zq3-r29/observer/id_ed25519.pub"
f3 "doas -n ls -la $R/observer"                  # only rocky-known_hosts left
# 10. window restore, always last; it runs only with this attempt's p11-unmounted pass, and prints nothing on success
pneed p11-unmounted && f3 "doas -n /usr/local/bin/python3.12 -I -B $W restore" | tee $E/p11-window-restore.txt
f3 "doas -n cat /var/tmp/hfs-fdescfs-windows/zq3-r29/restoration-summary.json" | tee $E/p11-restoration-summary.json   # the restore's real outcome
# ==== END pu4 Phase-11 steps 8-10 ====
```

- **Step 8's unmount is the normal path, not a safety net (2y4, R30-2).**
  The runtime's SIGTERM stop exits 0 and never unmounts
  ([shutdown path](../../internal/controlledruntime/runtime.md#what-sigterm-leaves-behind-task-2y4-r30-2)),
  so after every run that reached the native mount the check lists it and
  the unmount line must run. The next fill's comment on that line should
  say so: a listed mount is expected; `no-native-mount` at the first check
  is expected only when the runtime never mounted. Since 3y4 the restore
  tool also refuses by itself, before its intent file, while any mount
  outside its baseline is listed, a baseline row is missing, or the rows
  differ in order or duplicates (since 4y4 each with its own message; only
  an extra row is "unmount it normally, then rerun"); this pass stays the
  first protection.
- **The pass comes only from the recheck.** `p11-unmounted` holds when
  `p11-native-recheck.txt` is exactly the line `no-native-mount`. A listed
  mount (step 8's unmount skipped or refused), an empty file (f3 did not
  answer) or anything else refuses, and `pgrant` removes any older
  `p11-unmounted` first. A recheck run before the unmount lists the mount,
  so its grant refuses too.
- **The check matches the mount point exactly.** FreeBSD's `mount -p`
  prints fstab lines, with tabs around the mount point in the second
  column (`/dev/fuse<TAB>…/runtime/mnt<TAB>fusefs…`). The pattern needs
  white space on both sides, so `…/runtime/mnt2` or `…/runtime/mnt/sub`
  never counts as the native mount. `grep -E` inside single quotes keeps
  the f3 string csh-safe (no `$` for tcsh, no unquoted `[`); an `awk
  '$2 == m'` program would need a `$` that bash and tcsh both handle,
  which is harder to read and to lint. `$R`
  (`/var/tmp/hfs-validation-xz3/<run>`) holds no regex metacharacter.
- **The restore needs it on its own line.** `pneed p11-unmounted` checks
  that the pass belongs to this Phase 1 attempt and that the recheck file
  is unchanged and still `no-native-mount`. Without it the line prints
  `pneed: STOP: p11-unmounted`, contacts nothing, and writes no
  `p11-window-restore.txt`. Then run step 8 in order and the restore line
  again: nothing was dispatched, so the restore is still unused.
- **A pass from another attempt never counts** (`p1begin`'s
  `p1-attempt.json`), like every pass.
- **If the recheck prints `no-native-mount` and the pass is still
  refused** (a broken `p1-attempt.json`, a failed helper), stop and
  preserve, and leave the window set up. Paul decides. Never run the
  restore without `pneed`: a refused pass can be repaired, but a wasted
  restore cannot.
- **Step 9 and the summary line need no pass.** Removing the observer key
  does not depend on the mount, and reading the summary changes nothing.
  The order stays: step 8, step 9, step 10.
- **No limit changes.** The pass checks only what step 8 already required
  ("must print no-native-mount before step 10").

**Every window restore runs step 8 first.** The sheet's failure and abort
paths before Phase 11 restore the window with "Phase 11 step 10's
`$W restore` line", and Phase 5 block 8 has a restore line of its own.
With the gate, a restore line alone prints `pneed: STOP: p11-unmounted`,
because step 8 never ran. So before every restore the next fill writes
step 8's lines, each on its own line: the check, the unmount only if the
check listed a mount, the recheck and the `pgrant p11-unmounted` line.
Then comes the gated restore, `pneed p11-unmounted && f3 "… $W restore"`,
and the summary line. Step 8's lines and the pass keep their `p11-` names
everywhere: the restore runs at most once per run. Before the launch
(Phase 8) nothing is mounted, so the check and recheck print
`no-native-mount`, the grant holds, and the restore runs. **No restore
line is ever ungated**: the fill never writes `f3 "… $W restore"` without
`pneed p11-unmounted &&` in front, Phase 5 block 8 included.

Every restore in the zq3-r29 sheet, by phase name. `grep -n 'W
restore\|restore the window'` on it gives the lines in brackets; item 5
is spelled "Restore the window" and is found case-blind. The next fill
updates each of the first seven; the eighth is step 10 itself:

1. **Phase 4 failure path** (after block 6: "U2 the unselected kernel;
   restore the window (Phase 11 step 10)") [2659].
2. **Phase 5 nightly-gate abort** (step 0: "restore the window (Phase 11
   step 10, the `$W restore` line and the `restoration-summary.json`
   line)") [2691-2692].
3. **Phase 5 mismatch** (same boot, a PID/lstart or mount mismatch: "U2,
   then restore the window (Phase 11 step 10, the `$W restore` line) only
   if `facts` still shows the owned FSID") [2842].
4. **Phase 5 block 8, step 5** (Checklist B failed): its own line `f3
   "doas -n … $W restore" | tee $E/p5x-window-restore.txt`, run only if
   `p5x-facts.json` and `p5-owned.json` give the same FSID. It becomes
   `pneed p11-unmounted && f3 "doas -n … $W restore" | tee
   $E/p5x-window-restore.txt`, after step 8's lines [2994].
5. **Phase 6 swap rule** (swap still in use: "Restore the window (Phase 11
   step 10)") [3078].
6. **Phase 6 bar failure** (the bar fails after the one `p6-uma-*` drain:
   "restore the window (Phase 11 step 10, `$W restore` and the summary
   line)") [3089].
7. **Phase 7 host-setup failure** (no child started: "`host.py cleanup …
   --no-child`, restore the window, then U3") [3111-3112].
8. **Phase 11 step 10**, the gated line in the block above [4516].

The case-blind grep's other hits are not restores. Two are rules the fill
rewrites to match: "New for zq3-r29"'s passes bullet ("Cleanup (U1-U3,
the window restore, … Phase 5 block 8, …) never needs a pass") [1454]
becomes this doc's "Cleanup needs one pass only" rule, and Phase 4's
`p4ok` paragraph ("cleanup (U2, window restore, observer key removal)
never need the pass") [2537] stays true for `p4ok` but adds that the
restore needs `p11-unmounted`. Phase 5 block 8's prose step 5 [2966] is
item 4's line. The rest are how to judge a restore (the
`restoration-summary.json` rules [424], [445]), the step 10 comment
[4515], Phase 11's ordering note [4406], and past-run records [700-1429,
1865].

These lines lint clean with `f3-csh-lint.py`.
[`test_sheet_pass_step8.py`](../../tools/lab/test_sheet_pass_step8.py)
runs each of them in its own bash with the real `sheet-pass.py` and an
`f3` stand-in that keeps the mount state. The restore must be refused
after a skipped or refused unmount, a recheck with no answer or taken
before the unmount, a recheck file changed after the grant, and a pass of
an older attempt, or after a pre-launch abort that skips step 8; it must
run after a clean step 8, with or without a mount to unmount, after a
pre-launch abort that runs step 8 first, and when only `…/mnt2` or
`…/mnt/sub` is mounted. With `PU4_RED=1` the same tests run zq3-r29's
unedited lines, and the restore runs in every refused case.

## Guest tick rate (fv4)

In zq3-r29's attempt 4 every 30 s guest window took 39 to 43 s. The guest
counts those windows in jiffies, so its tick counter seems to run at about
75 % of `CONFIG_HZ` under bhyve
([ev4](../../tools/integration/linux9p/README.md#which-bound-gave-msync-its-etimedout-after-40-s-ev4-zq3-r29-r29-4)).
That was inferred. zq3-r30 measured it with the lines below
([record](results/20261211-zq3-r30/README.md#guest-tick-rate)): ratio
0.8490 before T1, 0.9484 after T4 and 0.6776 across T1 to T4, so the
inference is confirmed (task 1y4). **Every fill keeps the measurement
below** until a run measures 0.98 or more. zq3-r31 did, on the one-shot
tick kernel: 1.0000, 1.0001 and 1.0000
([record](results/20261212-zq3-r31/README.md#guest-tick-rate-and-clocks)),
so from the fill after zq3-r31 on the lines are optional. They are run
with
[`guest-tick-rate.sh`](../../tools/lab/guest-tick-rate.sh). The tool only
reads `/proc` and `/sys` in the guest. It is sent on stdin, so nothing is
staged on Rocky; the fill pins its SHA256 in the tools snapshot `$S` like
every other tool.

**Lines.** Each is its own sheet line; none has a single quote or an f3
string. `rocky` is used, not `rockyt`, because the script arrives on stdin.

```bash
# after Phase 9's READY admission, before T1's baseline OBSERVE; tool timeout >= 90 s
(set -C; rocky "/bin/sh -s -- -s times -i 30" < $S/tools/lab/guest-tick-rate.sh > $E/tick-rate-before-t1.txt); echo rc=$?; head -c 4096 $E/tick-rate-before-t1.txt
# after the release of the last of T1-T5 that ran (T4 while T5 is deferred), before T6; tool timeout >= 90 s
(set -C; rocky "/bin/sh -s -- -s times -i 30" < $S/tools/lab/guest-tick-rate.sh > $E/tick-rate-after-t5.txt); echo rc=$?; head -c 4096 $E/tick-rate-after-t5.txt
# on the workstation, any time after the second line (Phase 11 at the latest)
(set -C; /bin/sh $S/tools/lab/guest-tick-rate.sh -c $E/tick-rate-before-t1.txt $E/tick-rate-after-t5.txt > $E/tick-rate-t1-t5.txt); echo rc=$?; cat $E/tick-rate-t1-t5.txt
```

- **When.** The first line runs on the idle guest right after it booted
  and mounted. The second runs after the cases. The third joins them: the
  rate from the first line's first sample to the second line's last one,
  so it covers T1 to T5 under load, where R29-4's windows lay, at no
  extra window time. If T1 fails and the sheet goes to its failure rule,
  run the second line before Phase 11's unmounts if the guard budget
  allows it, else record it as unrun.
- **Cost.** About 32 s of the 3600 s window per line (`-i 30`: one
  `times(2)` step is 10 ms, so 30 s resolves 0.03 %; the tool's default
  is 60 s). The fill adds 35 s to Phase 9's budget and 35 s to the budget
  of the step before T6, and recomputes `guard-budget.py`.
- **Evidence.** `$E/tick-rate-before-t1.txt`, `$E/tick-rate-after-t5.txt`
  and `$E/tick-rate-t1-t5.txt`. The fill adds the three names to the
  evidence list and to the files that must not exist when the run starts
  (`set -C` refuses to overwrite). Each holds one `guest-tick-rate/1` line
  (`source`, `interval_s`, `jiffies_delta`, `hz`, `ticks_per_s`, `ratio`,
  `verdict`, `clocksource`, raw samples) and, for the two guest lines,
  `#` lines with the kernel's tick config, the clocksources and each tick
  device's mode, device and handler. On the r29 candidate kernel expect
  `source=times` and `hz=250`.
- **No gate.** The lines advise only. No verdict and no `rc` stops or
  changes a later step, and none is a finding by itself: `rc=1` (no
  sample) is recorded and the run goes on. Do not rerun a line under the
  same name.
- **Decision rule (after the run, not in it).** Read `ratio` in
  `tick-rate-t1-t5.txt`; the two single lines are a check and show whether
  the rate depends on load. At 0.98 or more ev4's inference is refuted
  and nothing changes. Below 0.98 it is confirmed, and the follow-up is
  either (a) guest deadlines timed with ktime or (b) a test kernel config
  with `NO_HZ_IDLE` and `HIGH_RES_TIMERS` (or another clock event device
  or clocksource under bhyve). The recommendation is (b); the reasons,
  the guest sites (a) would touch and the host bounds sized against 30 s
  are in the
  [linux9p README](../../tools/integration/linux9p/README.md#measuring-it-in-the-next-lab-run-fv4).
  Either follow-up is a new task and a new candidate, never a change
  during a run.

**Measured in zq3-r30 (2026-12-11), and what to expect from the next
candidate (1y4).** On the r30 candidate (`CONFIG_HZ_PERIODIC`, clocksource
`hpet`, every CPU's tick device `lapic` with `tick_handle_periodic`) the
three files read `ratio=0.8490` before T1, `0.9484` after T4 and `0.6776`
for the 991 s between them, all `verdict=slow`. So (b) was taken:
[`kernel.config`](../../tools/integration/artifacts/kernel.config) now sets
`CONFIG_NO_HZ_IDLE=y` and `CONFIG_HIGH_RES_TIMERS=y`
([reasons, kernel sources and the deadline audit](../../tools/integration/linux9p/README.md#the-test-kernel-computes-jiffies-from-the-clock-1y4-zq3-r30-r30-3)).
The three lines stay in the sheet unchanged, with `-s times`, so that the
numbers compare with r30's. On a candidate built from the new config expect:

- all three lines `verdict=ok`, `ratio` between 0.98 and 1.02 (the join
  within about 0.001 of 1);
- the `# kernel` line with the fields `CONFIG_TICK_ONESHOT=y`,
  `CONFIG_HZ_PERIODIC=n`, `CONFIG_NO_HZ_IDLE=y`, `CONFIG_HIGH_RES_TIMERS=y`
  and `CONFIG_HZ=250` (the tool prints `CONFIG_NO_HZ_FULL=n CONFIG_NO_HZ=n`
  between them, so check the fields one by one, not as one string);
- each `# tick-device cpu=N` line with `mode=1` and
  `handler=hrtimer_interrupt` (device `lapic`). `mode=0` with
  `tick_handle_periodic` means the guest never switched to the one-shot
  tick: then the config did not take effect under bhyve and the ratio is
  as slow as in r30;
- `cpu0_ticks_per_s` and `loc0_per_s` no longer equal `ticks_per_s`: an
  idle CPU stops its tick. They are not a check any more.

**zq3-r31 (2026-12-12) met every point above:** all three `verdict=ok`
(1.0000, 1.0001, 1.0000; the join 1.0000), the `# kernel` fields as
listed, every `# tick-device cpu=N` line `mode=1` with
`handler=hrtimer_interrupt`, and `cpu0_ticks_per_s`/`loc0_per_s` apart
from `ticks_per_s`. The workstation pair below gave 695.661 s against the
guest's 695.791 s. Its second line ran in Phase 11 step 1c, because T2's
failure stopped the matrix before T4.

A `slow` verdict on the new candidate is a finding (R-numbered), still not
a gate. **What `ok` does not show:** both sides of the ratio now come from
the guest's clocksource, so it says that jiffies follow the guest's
`CLOCK_MONOTONIC`, not that this clock follows real time. The next fill
must therefore also record the workstation's clock next to the first and
second line (`date +%s.%N` before each, in the run log): the guest's
`t0_ns` of the second file minus `t0_ns` of the first must match the
difference of the two workstation times within a few seconds (each line's
ssh start delay), or the guest's clock itself drifts and that is a
separate finding.

[`test_guest_tick_rate.py`](../../tools/lab/test_guest_tick_rate.py) checks
the tool's parsing and arithmetic on fixture trees (0.75 of nominal must
give `verdict=slow`) and the stdin form used above. It runs no guest.

```bash
systemd-run --user --scope --quiet -p MemoryMax=2G -p MemorySwapMax=0 \
  timeout -k 30 300 nice -n 10 \
  python3 -B -m unittest discover -s tools/lab -p 'test_guest_tick_rate.py' -v
```

## Helper pins before the window (0y4, R30-1)

In zq3-r30 the pinned helper `sh/p10-requests.py` refused in Phase 8, with
Rocky already stopped: `pinned input changed:
…/run-inputs/lock-probe-m0.TEMPLATE.json`
([record](results/20261211-zq3-r30/README.md#r30-1-a-pinned-helper-carried-zq3-r29s-template-pins-fill-defect--task-0y4)).
Its own `TEMPLATES` table still held the SHA256 of zq3-r29's three request
templates. The fill's private refresh script, rewritten by hand for r30,
had left that helper out, and the templates were derived after the helpers
were written. `hpin` and `pins.json` hash the helper and the templates
separately, so both were consistent, and no fill-time test ran the helper.
T6, T7 and T8 lost their requests, and T6 to T11 did not run.

[`fill-helper-pins.py`](../../tools/lab/fill-helper-pins.py) compares what
the helpers under `$D/sh` say with what the fill holds. It contacts
nothing.

- **`check FILL`** reads only. It exits 1 with one line per finding:
  - a digest that a Python helper writes next to one absolute path (as
    `p10-requests.py` does: `(D + "/run-inputs/….json", "<sha256>")`, or
    as a dict's key and value) is not the SHA256 of that file, the file
    is missing, or the path lies outside `FILL` (a helper that still
    names the earlier fill);
  - any other 64-hex digest in a helper (`p4-observer.py`'s
    `DAEMON_SHA256`, a shell helper's list) does not occur in the fill's
    `pins.json`, which `make-pins.py` computes from the real inputs;
  - a digest is written in upper case (the helpers compare with
    `hexdigest()`, which is lower case, so such a pin would refuse);
  - a file under `sh/` is not in `session.sh`'s `hpin` list (it would run
    unpinned), `hpin` lists a helper that is gone, or its hash differs;
  - a helper is a link or does not parse;
  - the sheet says "the N `sh/*` helpers" (with or without the
    backticks) and N is not the number of helpers (the r30 sheet said
    twenty-four where `hpin` listed 25).

  It exits 2 if `FILL/sh` is a link and not a directory.
- **`refresh FILL`** rewrites each path-bound pin that differs to the
  SHA256 of its file. It is all or nothing: a missing file, a path
  outside the fill, a digest that occurs twice in its helper or a linked
  `sh/` refuses and writes nothing. Every new helper is written to a
  temporary file first; if a replace then fails, the helpers already
  replaced are put back. (If putting one back fails as well, the tool
  exits 1 with a traceback and the tree may be half rewritten: `check`
  then reports it and a second `refresh` finishes the job.) This is the
  one step of the private refresh
  script that broke; it no longer depends on a hand-kept list of helpers.
- **`requests FILL PLAN`** runs `sh/p10-requests.py` itself, as Phase 8
  block 4 does, on a checked batch plan with filled mount IDs, into a
  scratch directory that it removes. The helper must exit 0 and write
  exactly `lock-m0.json`, `lock-m1-t8.json` and `pod-request.json`. The
  tool reads the mount IDs from the plan itself; the helper's report and
  all three files must carry them, and the pod request the manifest
  digest it was given. The helper runs with the scratch directory as its
  working directory and only `PATH` and `LC_ALL` in its environment, so
  a relative path it writes cannot land in the fill or `$E`, and is a
  finding.

**Every fill runs it, in this order.** A fill that copies the earlier
fill's helpers must:

1. derive its templates first (`derive-templates.py`), then copy and edit
   the helpers. zq3-r30 did it the other way round, so no pin could have
   been computed;
2. run `python3 -I -B $S/tools/lab/fill-helper-pins.py refresh $D`, and
   only then compute `hpin`'s list and `pins.json` (`make-pins.py`);
3. run the two lines below, fix every finding, and put both outputs in
   the fill README's checks. The fill review runs them again.

**The sheet's Phase 0 runs both lines** (block 1, after the csh lint
line), so they run twice on the run day, before Paul's GO, and never
inside the window. The fill adds `fill-helper-pins.py` to Phase 0's
`sha256sum -c` list, next to `guest-tick-rate.sh`.

```bash
# ==== BEGIN 0y4 Phase-0 helper pins (run each line on its own) ====
hpin && python3 -I -B $S/tools/lab/fill-helper-pins.py check $D; echo rc=$?   # 0y4 (R30-1): rc=0 and no finding line required; a finding: stop, no GO; the fill is fixed and reviewed again
hpin && python3 -I -B $S/tools/lab/fill-helper-pins.py requests $D $D/controller/batch-plan.SYNTHETIC-shapecheck.json; echo rc=$?   # the helper's own dry run: rc=0 and "pass": true with the three request names required; a refusal here is the one Phase 8 would print
# ==== END 0y4 Phase-0 helper pins ====
```

- **`hpin` comes first**, so a helper that differs from its pin is never
  read or run.
- **These lines stop by being read**, like the csh lint line: Phase 0 has
  no pass yet (a pass belongs to a Phase 1 attempt). The operator stops on
  any `rc` but 0.
- **What they do not cover.** `check` knows a pin only as a 64-hex digest.
  Other facts that a helper carries (Rocky's PID and start time in
  `p5-recheck.py`, the dnf transaction in `n1-gate.py`, f3's boot time)
  are still edited by the fill's private script and tested by its private
  `helper-tests.sh`. `requests` exercises `p10-requests.py` only. `check`
  also does not see:
  - pins that a helper loads at run time from another file of the fill
    (only files under `sh/` are read);
  - a digest that is put together outside the tuple, call or dict it is
    used in (`A = "0dde" + REST`);
  - whether a digest without a path is the pin of the right file. "Occurs
    in `pins.json`" means anywhere in that file, so the digest of any
    other input of the same fill satisfies it. It does show that the
    digest belongs to this fill and not to an earlier one, which alone
    would have caught R30-1.

### Phase 10 dry run past T4 (625, r35 pre-mortem PM-5)

No zq3 run has got past T4, so every Phase 10 line after T4's release is
still a first exposure: the T6 and T8 lock-probe lines in their 9r4 form,
`gbudget T6`/`T7`/`T9`/`T10`/`T8`, ARM and RESTART through `correlate.py
command` and `sh/p10-argv.py`, the three-argument `obs`, `pgrant`/`pneed
t9-armed`, `correlate.py lost-reply` and `k04`, and `host_snapshot.py`
([pre-mortem](r35-premortem.md#pm-5-no-phase-10-line-after-t4-is-dry-run-before-the-window)).
A wrong path, run ID, step name or argument there would first show after
Rocky has stopped (the R30-1 class), and an interrupted T6 line or an unclear
ARM ends the matrix for good.

[`p10-dryrun.py`](../../tools/lab/p10-dryrun.py) `run FILL` runs those lines
on synthetic state, with no host:

- **The fill's own files, on a scratch copy.** `session.sh` is copied with
  the fill path rewritten to the scratch fill and every `/usr/bin/ssh`
  replaced by the tool's stand-in; a `session.sh` that does not name both
  refuses (exit 2), so nothing can reach a host. The `sh/*` helpers are
  copied byte for byte, so the hpin-pinned bytes run. The snapshot's
  `tools/lab` and `docs/lab` are copied. The tool itself writes nothing in
  `FILL`. A helper runs as it is, so one that wrote to a hard-coded `FILL`
  path would write there: the Phase 10 helpers (`p10-argv.py`,
  `guard-budget.py`, `p10-requests.py`) write only where their arguments
  say, which the fill review confirms for each fill's real helpers.
- **Synthetic state built by the real tools.** A bootstrap journal launched
  900 s ago (for `gbudget`), `p1begin`, `seqinit`, the case OBSERVEs through
  the session's own `nextseq`/`obsfile`, T1 to T4 released by the real
  `controller.py` and `correlate.py` (only the guest dispatch is a stand-in),
  the three requests from the fill's `sh/p10-requests.py`, and Phase 7's
  `k04-baseline.json` line from the sheet. `vars.env` gets `B`, `L`, `U`,
  `PM`, `RT` and the sheet's own `C=`, `CTL=`, `CR=` and `OUT=` lines.
- **The sheet's lines, as written.** Every runnable line of Phase 10 from the
  first block with a `gbudget T6` line to the end of Phase 10, in order, each
  in a new bash that sources `session.sh` and `vars.env` (the sheet's
  wrapper); a top-level `NAME=` line is appended to `vars.env`, as the sheet
  tells the operator to. A reordered matrix (PM-4) is followed as the sheet
  has it.
- **The stand-in answers what a host would.** f3: the runtime client
  (observe, ARM, RESTART, with the exact binary, control socket, runtime,
  rising sequence, cut, epoch and session; ARM records `--lost-intent` as
  sent, with no default, so an ARM without it is a finding), the guard
  receipt, and `host_snapshot.py` (its own argument and staging-prefix checks
  with the real prefix, then a scratch directory). Rocky: the real
  `guest-lock-probe.py`, run locally, which with no hfs mount refuses exactly
  as T8 expects; the T7 request upload and its `sha256sum`; `pod_fixture.py
  run` (not run: it needs Rocky's podman); `mountinfo`, `dmesg`, `umount`,
  `ls`. The controller's own guest dispatch (`$CTL lifecycle`) goes through
  the plan's pinned ssh, which is the same stand-in, and gets guest-shaped
  step evidence. Any other remote command exits 97 and is a finding.
- **What must hold.** Every line exits 0 and prints no `STOP`,
  `UNCERTAIN`, `NOT STARTED`, `refuse:`, `refused:`, `Traceback` or "not
  found"; every remote command had an answer; T6 and T8 end with `rc=10`,
  their `.check` files hold `rc=10` and their saved verdicts name `Refused:
  exact mountpoint, 9p source and mount ID required`; `pass t7-request` and
  the request's `sha256sum` line; ARM `ARMED`, `pass t9-armed`, a lost-reply
  record of `dropped-reply-effect-committed-and-visible`, an ARM argv that
  carried `--lost-intent MKDIR` (the stand-in saw it) and a record whose
  `armed_intent` and `dropped_opcode` are both `MKDIR`; RESTART `FENCED`; the receipt `False`; a k04 record that
  holds, which needs the k04 line's `--guest-blocks` capture (w25: without
  it the T11 probe is `unproven`); every required line group present. Then, on a journal launched
  3590 s ago, `gbudget T6`/`T7`/`T9`/`T10`/`T8` must each print `STOP` and
  `budgetok` must run nothing: the dry run checks that the stop still stops.

It prints one JSON report (`pass`, `findings`, `lines`, `transcript`) and
exits 0 clean, 1 with findings, 2 if it cannot be set up. A failed dry run
keeps its scratch directory (named in the report) for inspection.

**Every fill runs it** after `fill-helper-pins.py` and puts the report in
the fill README's checks; the review runs it again. **The sheet's Phase 0
runs it** (block 1, after the 0y4 lines), so it runs again on the run day,
before any host change. The fill adds `p10-dryrun.py` to Phase 0's
`sha256sum -c` list.

```bash
# ==== BEGIN 625 Phase-0 Phase 10 dry run (run each line on its own) ====
hpin && python3 -I -B $S/tools/lab/p10-dryrun.py run $D > $E/p0-p10-dryrun.json; echo rc=$?   # 625 (PM-5): rc=0 required; rc=1 (findings) or rc=2 (cannot set up): stop, no GO; the fill is fixed and reviewed again
jq -c '{pass, run_id, lines, findings, scratch}' $E/p0-p10-dryrun.json   # "pass":true, "findings":[] and the sheet's post-T4 line count (40 in the zq3-r34 sheet) required
# ==== END 625 Phase-0 Phase 10 dry run ====
```

- **It stops by being read**, like the 0y4 lines; no pass is involved.
- **It is a dry run, not a rehearsal.** It cannot show f3's python3.12
  running `host_snapshot.py`, Rocky's python3.9, podman or SELinux under
  `pod_fixture.py` (PM-2, PM-3), the real daemon's replies (PM-1, PM-6,
  PM-7) or any timing (PM-4). The synthetic replies use the shapes that
  `test_correlate.py` pins, so a daemon whose reply shape changed is not
  seen here. The T6 line runs only down its `rc=10` branch (the refusal);
  its `rc=0` branch, the expected real result, is covered by
  `test_guest_lock_probe_sheet.py`, not here. Read-only commands that
  settle the host parts belong to the pre-window rehearsal (025): on f3, `doas -n /usr/local/bin/python3.12 -I
  -B $R/bin/host_snapshot.py --run-id <run> --path $R/<scratch> --label
  baseline` after Phase 2 staging (a refusal or a JSON line with
  `"version": "homelabfs-retained9p-host-path-snapshot/1"` both answer it;
  the path must be a scratch entry under `$R`, never the runtime mount); on
  Rocky, the T8-form lock-probe line with its own file prefix after Phase 3.
- **It runs the fill's private `session.sh` for the first time at the next
  fill.** The repository's tests use a stand-in `session.sh` written from
  the sheet's session summary. If the real `obs`, `obsfile`, `nextseq`,
  `seqinit` or `gbudget` differ from that summary, the dry run reports it
  at fill time (a setup line failed, exit 2, with the output): fix the fill
  or extend the stand-in's answers, never weaken a check.
- **Pins the next fill moves.** The pin commit and the tools snapshot move
  to a commit with 625, so the tools diff from the pin commit holds
  `p10-dryrun.py`, its test and `testdata/p10-dryrun/`. Phase 0's
  `sha256sum -c` list gains `p10-dryrun.py`, Phase 0 block 1 gains the two
  lines above and `run-sheet.md` and `pins.json` move with it. Nothing
  staged on f3 or Rocky changes: `controller.py`, `correlate.py`,
  `guest.py`, `host_snapshot.py`, the lock probe, the pod tools, the stage
  tarballs, `session.sh`, the `sh/*` helpers and `hpin` keep their bytes,
  so `probe_sha256`, the candidate and installed manifests are unchanged
  and a z15 resume is not affected. This follows from the change adding
  only workstation files; the fill review confirms it by comparing the
  stage digests in the fill's `pins.json` before and after the snapshot
  moves.

### A pinned helper refuses inside the window

The zq3-r30 sheet named two kinds of refusal in Phase 8 block 4: a wrong
argument on the line (correct it and run the line again) and a mismatch in
the run's evidence (a finding: Phase 11). R30-1 was a third kind, and the
sheet had no rule for it. **The next fill writes this rule** into "Rules
that apply throughout" and refers to it from Phase 8 block 4:

- **The third kind: the helper's own content is wrong.** The helper
  refuses a file of the fill (`$D/…`, not `$E/…`), or fails in its own
  code, although the line is as the sheet has it. That is a fill defect.
  Record it as a finding with the helper's whole output.
- **Never work around it.** Do not edit the helper (`hpin` would refuse it
  anyway), do not bring in a corrected copy, do not write its output by
  hand, and do not run it again in the hope of another answer. A helper
  fix is a new fill, a review and a new GO.
- **What it writes is missing, so every step that reads it is unrun.**
  Unrun is neither failed nor uncertain. Do not start such a step's lines
  at all: T6's line claims its files before it reads `lock-m0.json`, so a
  start without that file ends as `rc=21`, uncertain, which stops the
  whole matrix and can never be run again.
- **Steps that need neither the helper nor its output may still run**, in
  the sheet's order and exactly as written, each behind its own `gbudget`
  and passes. When the last of them is done, go to Phase 11 on the branch
  that matches the runtime's state.
- **An unrun step stays unrun on every later path.** Where another rule
  of the sheet says "run T8", it means a T8 whose request exists. In the
  zq3-r30 sheet the T9 `REFUSED` path ("run T8, then Phase 11") and the
  T10 unrun or `REFUSED` path ("run T8 first") both skip T8 when
  `lock-m1-t8.json` is missing, and go straight to Phase 11.
- **In doubt, the step depends.** If the table below does not name the
  helper, or the operator is not sure, nothing more runs: Phase 11.
- **A helper that is itself a gate** (`n1-gate.py`, `guard-budget.py`,
  `p9-observe.py`, `p10-baseline.py`, `p10-retained.py`, `mem-floor.py`,
  `p0b-swap.py`, `p5-recheck.py`) stops what it gates, as before. Before
  `stop-rocky` that means: do not stop Rocky. After the launch it means
  Phase 11.

**What each step needs from `p10-requests.py`**, read from the zq3-r30
sheet's lines (Phase 8 block 4, Phase 9, Phase 10 blocks 3 to 12):

| Step | Reads | Needs an output of `p10-requests.py` | After that helper refused |
|---|---|---|---|
| Phase 9 | `U`, `L` and `obs-seq.log` (`p9-ready.py`, `seqinit`), the bootstrap run | no | runs |
| T1 to T4 | the batch plan and `B`, the OBSERVEs, the controller's state | no | run |
| T5 | deferred | no | unrun, as before |
| T6 | **`$E/lock-m0.json`** | yes | **unrun; never start its line** |
| T7 | **`$E/pod-request.json`**; ordered after T6 | yes | **unrun** (as with `PM=skip`, which also leaves T7 unrun and lets T9 follow) |
| T9 | `syscall_batch_success` (every planned case released), `RT` from T4's `retainwait`, `B`, `p10-argv.py` | no | may run |
| T10 | the `t9-armed` pass and T9's OBSERVEs | no | may run after T9 |
| T11 | a FENCED T10, the guard's receipt, Phase 7's `k04-baseline.json` | no | may run after a FENCED T10 |
| T8 | **`$E/lock-m1-t8.json`**; m1 still mounted | yes | **unrun: none of block 12's lines runs, the unmount included**; Phase 11 unmounts m1 |

T6's uncertain rule ("do not start T7, T9, T10, T11 or T8") is about a T6
that started and has no verdict. A T6 that was never started has claimed
nothing and left the guest as T4 left it, so that rule does not apply.

**Judged by this table, zq3-r30's operator could have run T9, T10 and
T11.** None of their lines reads one of the three files, and at 13:50Z the
guard had used 1,182 s of its 3,600 s. The r30 sheet did not say so, and
an operator must not guess, so stopping before T6 was right under that
sheet. Running Phase 9 and T1 to T4 after the refusal matches this rule.
With the Phase 0 lines above, a refusal of this kind should no longer
reach the window at all.

**This rule widens what the zq3-r30 sheet allowed**: that sheet named no
step that may run after such a refusal. The rule binds no run until a
reviewed fill carries it in its sheet, and Paul can reject it at that
fill's GO. Until then a refusal of the third kind means Phase 11.

### The iormesh check (0y4, fill review)

zq3-r30's private `sh/p0-iormesh.sh` matched only command lines (`pgrep
-af iormesh`) and always exited 0, so the sheet's "rc=0 required" could
not fail, and a series started as `cd /opt/iormesh-zw4 && ./run` was
invisible. **The next fill uses
[`rocky-iormesh-check.sh`](../../tools/lab/rocky-iormesh-check.sh) from
the tools snapshot instead**, in Phase 0 block 2 and again right before
Phase 5's `select` (there saved as `p5-iormesh-…`), and pins it in Phase
0's `sha256sum -c` list. It is no longer a `sh/*` helper, so `hpin`'s
list has one entry fewer.

```bash
# ==== BEGIN 0y4 iormesh check (run each line on its own) ====
hpin && rocky 'bash -s' < $S/tools/lab/rocky-iormesh-check.sh | tee $D/p0-iormesh-$(date -u +%Y%m%dT%H%M%SZ).txt; echo rc=${PIPESTATUS[0]}   # read-only; rc=0 and a last line "iormesh-check: clean" required; rc=1: a FINDING line names it, do not go on to GO (Phase 0) or select (Phase 5): report and coordinate; any other rc: Rocky gave no answer, not checked
# ==== END 0y4 iormesh check ====
```

The script reads only. It exits 1 with one `FINDING:` line for each of:

- a process with `iormesh` in its command line;
- a process whose `cwd` or `exe` is `/opt/iormesh-*` or `/run/iormesh`,
  or below one of them;
- a named network namespace (`ip netns list`, or an entry in
  `/run/netns`);
- an eBPF program whose name does not start with `sd_` (systemd's), or
  that has no name;
- a listing that failed, no `bpftool`, no `/proc/PID/cwd` that could be
  read at all, or `bpftool` output without a single program line (empty,
  or another format such as JSON): what could not be listed was not
  checked.

**It has not run on Rocky yet.** So far it has only run against stand-ins
for `pgrep`, `ip` and `bpftool` and a fixture `/proc` tree. Untested until
the next run's Phase 0: the real `bpftool prog list` format, `pgrep -af`
leaving out the ssh'd `bash -s`, `/proc/PID/cwd` of kernel threads, and
`ip netns list`. A false finding there stops before the GO, which is the
safe side. The operator reads the whole first output and does not rely on
the last line alone.

An `/opt/iormesh-*` directory with no process in it is recorded and is no
finding. Processes in another network namespace than PID 1's are recorded
and not judged, because systemd units with `PrivateNetwork=yes` have one
too. The sheet's rules stay: never read, write or remove anything under
`/opt/iormesh-*`, never stop an iormesh process, and the orchestrator
agrees the window with the iormesh session before Paul's GO.

### Other notes from the zq3-r30 fill review

The next fill must also:

- **make the run-log template say what Phase 1 and Phase 1a expect.** The
  r30 template's Phase 1 line read "`fusefs.ko` (id ..) and `fdescfs.ko`
  (id ..) loaded" in a sheet where a loaded module was a stop. The
  template names a module as loaded only if the fill's facts show it
  loaded and Phase 1a unloads it;
- **bring back Phase 1a's unload lines.** Since zq3-r30's window
  `fdescfs.ko` (id 25) and `fusefs.ko` (id 26) are loaded on f3 and stay
  loaded until f3 reboots. Take the fact, do not assume it: with both
  loaded, the sheet needs the `kldunload` lines of zq3-r29 and earlier,
  the `pgrant p1a-unloaded no-modules` line after them
  (`p1a-modules-after-unload.txt`), and a run-log line that names both as
  loaded before and absent after;
- **keep the helper count right.** The r30 session summary said
  "twenty-four `sh/*` helpers" where `hpin` listed 25. `fill-helper-pins.py
  check` now compares that sentence with the number of helpers.

[`test_fill_helper_pins.py`](../../tools/lab/test_fill_helper_pins.py)
uses the r30 fill's real `p10-requests.py` and its three real templates
as its fixture (`tools/lab/testdata/fill-helper-pins-r30/`; they hold no
key, token or address, and the test checks their published hashes). It
first shows the refusal itself, with no new tool: the r30 helper refuses
its own templates. Then `check` must name all three stale pins with their
lines, `requests` must refuse, and `refresh` must repair the helper; a
missing template, a path in another fill, an unpinned digest, a helper
outside `hpin` and a wrong helper count must each be found. Since review
round 1 it also has: a helper that adds 100 to every mount ID (files and
report agree with each other, not with the plan), each of the three wrong
alone, a wrong manifest digest, an extra and a missing output, a helper
that writes a relative path, a dict-form table with two digests swapped,
an upper-case pin, a linked `sh/`, a pin that occurs twice, and a second
replace that fails during `refresh` (the first helper must be put back). The two Phase
0 lines run in their own bash and must print `rc=1` on the r30 fill and
`rc=0` on the repaired one. On the workstation the test also runs `check`
read-only on the private r30 fill: 25 helpers, the three stale pins and
the helper count, and nothing else.
[`test_rocky_iormesh_check.py`](../../tools/lab/test_rocky_iormesh_check.py)
runs the iormesh script on stdin against a fixture tree with stand-ins
for `pgrep`, `ip` and `bpftool`: each kind of finding gives exit 1, a
quiet guest gives 0, and the sheet line reports the script's status.

```bash
systemd-run --user --scope --quiet -p MemoryMax=2G -p MemorySwapMax=0 \
  timeout -k 30 300 nice -n 10 \
  python3 -B -m unittest discover -s tools/lab -p 'test_fill_helper_pins.py' -v
systemd-run --user --scope --quiet -p MemoryMax=2G -p MemorySwapMax=0 \
  timeout -k 30 300 nice -n 10 \
  python3 -B -m unittest discover -s tools/lab -p 'test_rocky_iormesh_check.py' -v
```

## Pre-window dispatch rehearsal (025)

Applies from the first fill after zq3-r34 (r34 ran its pinned sheet
without it). The why and what are in the
[run plan](zq3-run-plan.md#pre-window-dispatch-rehearsal-task-025-fills-after-zq3-r34).
The fill adds `rehearsal.py` to Phase 0's `sha256sum -c` list and its
template pins (`TEMPLATE_SHA256` for the controller batch template,
`POD_TEMPLATE_SHA256` for `pod/pod-request.TEMPLATE.json`) to the lines
below, and replaces `rNN` with the run's number. Each line runs on its own.
Every leg runs while Rocky runs its stock kernel: none stops Rocky, none
touches the received sink, iormesh or key material.

```bash
# ==== BEGIN 025 rehearsal, dispatch leg (last block of Phase 1; Rocky running stock, the hfs-test guests stopped) ====
python3 -I -B $S/tools/lab/retained9p/rehearsal.py dispatch --template $D/controller/batch-plan.TEMPLATE.json --template-sha256 TEMPLATE_SHA256 --output $E/p1-rehearsal > $E/p1-rehearsal.json; echo rc=$?   # about 8.5 min (480 s hold; 045); tool timeout >= 900 s (worst case: guest leg 255 s + hold 480 + 15 s = 750 s); rc=0 and "verdict": "pass" required; rc 1 (fail) or 2 (refuse): stop, no window; read failed_checks and transport.json, never stdout.log
pgrant p1-rehearsal fields $E/p1-rehearsal.json verdict='"pass"' window_blocked=false
# ==== END 025 rehearsal, dispatch leg ====

# ==== BEGIN 025 rehearsal, T8-form lock probe (last block of Phase 3, after the pod build; Rocky still stock) ====
python3 -I -B $S/tools/lab/retained9p/rehearsal.py lock-request --template $D/controller/batch-plan.TEMPLATE.json --template-sha256 TEMPLATE_SHA256 --output $E/rh-lock-m1.json > $E/rh-lock-request.json; echo rc=$?   # rc=0
if n="$E/rh-t8-lock" && mkdir "$n.claim" && (set -C; for x in json status verdict check; do if [ -e "$n.$x" ] || ! : > "$n.$x"; then exit 1; fi; done); then st=0; rocky "/usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-rNN-tools/guest-lock-probe.py" < "$E/rh-lock-m1.json" >| "$n.json" || st=$?; if echo "$st" >| "$n.status" && { rc=0; python3 -I -B "$S/tools/lab/check-lock-report.py" "$n.json" "$n.status" >| "$n.verdict" || rc=$?; echo "rc=$rc" >| "$n.check"; } && [ -f "$n.verdict" ] && [ ! -L "$n.verdict" ] && v=$(head -c 16384 "$n.verdict") && case $rc in 0) [[ $v == "{"*"\"verdict\": \"pass\"}" ]];; 10) [[ $v == "{"*"\"verdict\": \"fail\"}" ]];; *) true;; esac; then printf "%s\nrc=%s\n" "$v" "$rc"; else echo "rehearsal lock probe UNCERTAIN: its results were not saved or do not agree; never run it again"; fi; else echo "rehearsal lock probe NOT STARTED, no verdict: could not claim its files; never run it again"; fi   # T8's own line, own prefix; about 1 s; expected rc=10 (the probe refuses: no 9p mount on stock Rocky)
python3 -I -B $S/tools/lab/retained9p/rehearsal.py lock-check --prefix $E/rh-t8-lock > $E/rh-lock-check.json; echo rc=$?   # rc=0 and "verdict": "pass": rc 10, exactly T8's refusal, all ten checks not run, no crash
pgrant p3-rehearsal-lock fields $E/rh-lock-check.json verdict='"pass"' window_blocked=false
# ==== END 025 rehearsal, T8-form lock probe ====

# ==== BEGIN 025 rehearsal, pod preflight and SELinux queries (Phase 3, after the lock probe) ====
python3 -I -B $S/tools/lab/retained9p/rehearsal.py pod-request --template $D/pod/pod-request.TEMPLATE.json --template-sha256 POD_TEMPLATE_SHA256 --manifest-sha256 $PM --output $E/rh-pod-request.json > $E/rh-pod-request-written.json; echo rc=$?   # rc=0; m0 gets the rehearsal ID 1 (never bound)
rocky 'test ! -e /root/hfs-zq3-zq3-rNN-pod/preflight-request.json && (umask 077; cat > /root/hfs-zq3-zq3-rNN-pod/preflight-request.json)' < $E/rh-pod-request.json
rocky 'sha256sum /root/hfs-zq3-zq3-rNN-pod/preflight-request.json' > $E/rh-pod-request.sha256sum   # must equal the next line
sha $E/rh-pod-request.json
pgrant p3-rehearsal-pod-request lines $E/rh-pod-request.sha256sum "$(sha $E/rh-pod-request.json)  /root/hfs-zq3-zq3-rNN-pod/preflight-request.json"
pneed p3-rehearsal-pod-request && rocky 'TZ=UTC LC_ALL=C /usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-rNN-pod/pod_fixture.py preflight --request /root/hfs-zq3-zq3-rNN-pod/preflight-request.json' > $E/rh-pod-preflight.json; echo rc=$?   # about 1 min, tool timeout >= 300 s; rc=0 and "preflight_pass": true required; rc 1 or 2: no window, read failures/detail
pgrant p3-rehearsal-pod fields $E/rh-pod-preflight.json preflight_pass=true t7_pod_touched=false container_removed=true
rocky 'TZ=UTC LC_ALL=C /usr/bin/python3.9 -I -B /root/hfs-zq3-zq3-rNN-pod/pod_fixture.py selinux' > $E/rh-selinux.json; echo rc=$?   # read-only, evidence for Paul (PM-3), never a pass and never a policy change
# ==== END 025 rehearsal, pod preflight and SELinux queries ====

# ==== BEGIN 025 rehearsal, hold through rocky (Phase 3, after the pod preflight) ====
python3 -I -B $S/tools/lab/retained9p/rehearsal.py hold-source --output $E/rh-hold.py > $E/rh-hold-source.json; echo rc=$?   # rc=0
rocky "/usr/bin/python3.9 -I -B - 480" < $E/rh-hold.py > $E/rh-hold-rocky.json; echo rc=$?   # 480 s silent through session.sh's rocky (ServerAlive 15 s x 8), longer than T7's RUN_SECONDS 465 and T6's probe 400 s (045); tool timeout >= 600 s; rc=0
python3 -I -B $S/tools/lab/retained9p/rehearsal.py hold-check --file $E/rh-hold-rocky.json --seconds 480 > $E/rh-hold-check.json; echo rc=$?   # rc=0 and "verdict": "pass"
pgrant p3-rehearsal-hold fields $E/rh-hold-check.json verdict='"pass"' window_blocked=false
# ==== END 025 rehearsal, hold through rocky ====

# ==== BEGIN 025 rehearsal, f3 host snapshot on scratch (Phase 3, any time after Phase 2 staged $R/bin) ====
f3 "doas -n mkdir -m 700 $R/rehearsal-snapshot"   # fails if it exists: never reused
f3 "doas -n /usr/local/bin/python3.12 -I -B $R/bin/host_snapshot.py --run-id zq3-rNN --path $R/rehearsal-snapshot --label rehearsal" > $E/rh-snapshot.json; echo rc=$?   # rc=0
python3 -I -B $S/tools/lab/retained9p/rehearsal.py snapshot-check --file $E/rh-snapshot.json --path $R/rehearsal-snapshot > $E/rh-snapshot-check.json; echo rc=$?   # rc=0 and "verdict": "pass": label rehearsal, empty directory, no mountpoint
pgrant p3-rehearsal-snapshot fields $E/rh-snapshot-check.json verdict='"pass"' window_blocked=false
# ==== END 025 rehearsal, f3 host snapshot on scratch ====

# ==== BEGIN 025 rehearsal, phase-probe leg (Phase 4, right after the observer enrol line, before Phase 5) ====
p4ok && f3 "doas -n sh -c 'umask 277; test ! -e $R/rehearsal-installed.py && cat > $R/rehearsal-installed.py'" < $S/internal/controlledruntime/probe/installed.py
p4ok && f3 "doas -n /usr/local/bin/python3.12 -I -B - phase-probe --ssh /usr/bin/ssh --ssh-sha256 F1_SSH_SHA256 --known-hosts $R/observer/rocky-known_hosts --known-hosts-sha256 d7b158e84b5778bde292b1764c77cde8ae841b1f442a9557148c02c943c50ba5 --identity $R/observer/id_ed25519 --probe $R/rehearsal-installed.py --probe-sha256 a9854c20c36c68fa80d661afb91d7c3b94496718b396ce04776072bd5a8d84f8 --output $R/rehearsal-probe" < $S/tools/lab/retained9p/rehearsal.py > $E/p4-rehearsal.json; echo rc=$?   # about 10 s; rc=0 and "verdict": "pass" required; otherwise the Phase 5x abort (observer key removed on Rocky and f3), no window
pgrant p4-rehearsal fields $E/p4-rehearsal.json verdict='"pass"' window_blocked=false
# ==== END 025 rehearsal, phase-probe leg ====
```

- **`p5ok select` needs every pass.** The fill adds `p1-rehearsal`,
  `p3-rehearsal-lock`, `p3-rehearsal-pod`, `p3-rehearsal-hold`,
  `p3-rehearsal-snapshot` and `p4-rehearsal` to the `select)` list of
  `pneed` names in `p5ok`. A failed rehearsal therefore stops `select` and
  `stop-rocky` by itself, not only by being read. The SELinux query is
  evidence, not a pass: Paul decides from `rh-selinux.json` (PM-3) whether
  T7 runs, takes a `context=` mount option or is recorded unsupported.
- **The T8-form lock line is T8's own 9r4 line** with its own prefix
  (`$E/rh-t8-lock`) and request (`$E/rh-lock-m1.json`, m1 with the
  rehearsal mount ID 2), so `t6-lock` and `t8-lock-refusal` stay
  unclaimed for the window. Like T8 it never reruns on claimed files.
- **The pod preflight never touches T7's tree:** it reads `$G/pod`
  (`check_rootfs`), copies the rootfs to its own `$G/pod-preflight` (made
  exclusively, so a second preflight refuses), runs T7's two containers
  as no-ops without the m0 bind (v35: `preflight-w0` prints
  `hfs-preflight-ok` and waits on stdin while `preflight-w1` joins its
  namespaces and prints the marker), checks the
  audit log for AVC denials, verifies its copy is unchanged and removes
  both containers. `$G/pod-preflight` stays, like `$G/pod`. Phase 8 still
  writes T7's own `pod-request.json` with the real m0 ID.
- **The Phase 10 dry run is not part of this rehearsal:** task 625 owns
  it.
- **A new Phase 1 attempt repeats the dispatch leg** into a new
  `--output` (`$E/p1-rehearsal-2`, …): the tool refuses an existing output
  directory, and `pgrant` names the new file.
- **The pass's own rule:** `verdict` is `pass` only if every check passed.
  `window_blocked`, `execution_authorized: false` and `acceptance: false`
  are repeated in every report. The report never holds guest stdout. A
  token-bearing guest event fails the leg with "do not read stdout.log".
- **The f3 lines are plain strings**: only `$R`, which the workstation
  expands; the copy uses the sheet's existing `umask 277; test ! -e X &&
  cat > X` form, so it never overwrites. The fill runs `f3-csh-lint.py` over
  it like every other f3 line. `$R/rehearsal-installed.py` and
  `$R/rehearsal-probe` stay with the run's other files on f3. Phase 11
  removes only the observer key, as before.
- **What it changes on the hosts:** on Rocky, the dispatch, hold and lock
  legs change nothing (`python3 -I -c`, `-I -B -` and `-I -B`, so no
  `.pyc`); the pod preflight writes only
  `/root/hfs-zq3-zq3-rNN-pod/preflight-request.json` and
  `$G/pod-preflight`. The phase probe runs only through the observer key
  that Phase 4 enrolled anyway. On f3, the legs write only
  `$R/rehearsal-installed.py`, `$R/rehearsal-probe` and the empty
  `$R/rehearsal-snapshot`. correlate.py's k04 never accepts a `rehearsal`
  snapshot.

## Local verification

```bash
systemd-run --user --scope --quiet -p MemoryMax=2G -p MemorySwapMax=0 \
  timeout -k 30 600 nice -n 10 \
  python3 -B -m unittest discover -s tools/lab -p 'test_csh_lint.py' -v
systemd-run --user --scope --quiet -p MemoryMax=2G -p MemorySwapMax=0 \
  timeout -k 30 600 nice -n 10 \
  python3 -B -m unittest discover -s tools/lab -p 'test_sheet_pass*.py' -v
systemd-run --user --scope --quiet -p MemoryMax=2G -p MemorySwapMax=0 \
  timeout -k 30 600 nice -n 10 \
  python3 -B -m unittest discover -s tools/lab -p 'test_evidence_archive.py' -v
```

[`test_evidence_archive.py`](../../tools/lab/test_evidence_archive.py)
builds archives with the real `bsdtar` (and GNU `tar`) from local
fixtures. It checks `archive-check.py` on a complete copy, a copy cut at a
member header as in zq3-r28 (which `tar -tf` still lists), one cut
inside a member as in R25-2, a failed rc, stderr output, a missing
TOP and an internal error (exit 2, never 1). It then runs the edited step 1 lines, each in its own bash, with an
`ssh` stand-in that runs the real tar locally (and refuses any command
other than `doas -n tar -c -f - …`) and can cut its output the same way.
The retry line must STOP, without a retry, when `NAME.tar` exists but
its check STOPPED, never ran, or found it incomplete without the rename.
With `BR4_RED=1` it runs the unedited zq3-r28 lines instead: the cut copy
then stays `f3-evidence.tar`, and a second run overwrites it.

[`test_csh_lint.py`](../../tools/lab/test_csh_lint.py) flags exactly the
attempt-2 line in the r29 sheet of commit `08313a1` and review round 1's
`sh -c "…$y"` string (red first), checks
each pattern on good and bad lines, and, when `tcsh` is installed, runs
good and bad strings through the real `tcsh -f -c` with stub `doas`,
`swapoff` and `swapon`: the lint must flag exactly the strings that tcsh
does not run as intended.

[`test_sheet_pass.py`](../../tools/lab/test_sheet_pass.py) checks each
KIND on good, failed, missing, linked, oversized, changed and older files.
[`test_sheet_pass_lines.py`](../../tools/lab/test_sheet_pass_lines.py)
applies the edits to the zq3-r28 sheet and runs each check line and each
later line alone in its own bash, through the sheet's wrapper, with no
network: `f3` and `rocky` only record their calls. `select` and
`stop-rocky` are tested after each failed check of Phase 5. `stop-rocky`
is the real `vms.sh`, with an `ssh` that only records its call. When the
private zq3-r28 fill is present, the real `n1-gate.py` and `p5-recheck.py`
refuse in their own way (zq3-r28's facts are too old for a `GO` today).
With `LQ4_RED=1` the same tests run the unedited zq3-r28 lines: each later
line then runs after the failed check.

## Recalls in cases and releases (ar4)

zq3-r28 recorded two recalls as findings: R28-3 in T3 and R28-4 in T3's
release. Both come from existing host rules, and neither is a code defect.
Times below are guest dmesg seconds. In r28, guest time was about UTC minus
08:35:24.7. The host's BLOCKED at 08:47:44.648Z is the m1 line at
739.95 s. T3's `next` line started at 08:46:49Z, and its first probe event
is at 684.9 s.

**R28-3: `EXPECTED_TARGET/VIEW_ACQUIRE`, ALL, requested by m1.**
- It started at about 731.5 s, during T3's `stat-cross-domain` (m1 stats
  `linked`, 731.05 to 745.57 s in `ctrl-run/metadata/stdout.log`), right
  after m0's rename, hardlink and truncate.
- The host scopes an expected-target recall to ALL only when
  `mismatchRecallScope` refuses (`internal/viewcontrol/mismatch_scope.go`).
  That means an open reservation, or a peer lease that is untargeted or on
  an observably different cut. This is xf4's condition 4, so the host
  could not grant an advance whatever the guest sent. It ran the recall,
  then answered BLOCKED for m1's old view (`blocked.expected_mismatch` 1).
- The guest's only line was 1h4's `VIEW_ACQUIRE BLOCKED for the target
  before a reinstall; acquiring again at once`. The `advance not adopted`
  lines come only after a granted advance, so their absence is expected.
- Likely cause: vj4's documented side effect on peers
  (`self_conflict.go`). m0's own observation lease, whose release is still
  queued, stays active on the pre-truncate cut after m0's self-admitted
  mutation. `TestAdvancePeerSelfAdmittedLeaseFallsBack` reproduces it. Once
  m0's release has arrived, the same m1 observation is advanced without
  a recall. The ledger from that moment was not saved, so which peer state
  it was is not proven.

**R28-4: `CALL_CONFLICT/UNLINK`, ALL, requested by m0.**
- It started at about 908.7 s, during the release's second unlink
  (`linked`, 895.30 to 916.60 s in
  `ctrl-run/metadata/release/stdout.log`).
- A CALL_CONFLICT recall is always ALL. Since vj4, m0's own observation
  leases cannot cause one. That leaves an m1 lease, an open reservation,
  or an own PAGE, OBJECT or untargeted lease, and the release makes none
  of the last three.
- m1 logged `attribute re-check failed (recall completed at the same
  target); re-stamped` at 916.16 s, just after the recall ended (about
  916.1 s). So an m1 GETATTR or LOOKUP was in flight across it.
- The release touches m1 only at admission and in `run_directory`'s fstat,
  both before 855 s. The likely source is outside the probe. Rocky 9's
  `systemd-tmpfiles-clean.timer` (`OnBootSec=15min`) runs
  `systemd-tmpfiles --clean`. It stats every entry under `/var/tmp`,
  including the m0 and m1 mount points, before it skips other filesystems.
  900 to 960 s after boot matches 908 s. This is not proven, because the
  guest journal was not saved.
- vj4 did not change how a peer lease conflicts with a mutation
  (`TestPeerObservationStillRecalls`). So once such a peer observation
  exists, the recall is expected.

**Rules for the next sheet** (cases and releases alike). They replace the
zq3-r28 sheet's "any other `EXPECTED_TARGET` recall is still a finding
against xf4" sentence (3q4/5q4 bullet) and its "A CALL_CONFLICT recall is
a finding against vj4; an EXPECTED_TARGET recall, or `advances` 0 or null
(…), one against xf4 (tj4/wj4)" sentence (ce4 paragraph). `advances` 0 or
null stays a finding against xf4.
- **`EXPECTED_TARGET`**, in this order:
  1. after an `advance not adopted (view reinstalled since the capture)`
     or `(view left LIVE since the capture)` line of the same session, it
     is R27-2 again, a finding against 3q4/5q4;
  2. otherwise with scope `ALL`, it is expected (xf4 condition 4: the
     host could not advance). Record the step it fell in, by matching
     the guest time of that session's 1h4 `BLOCKED for the target before
     a reinstall` line with the case's `stdout.log` `monotonic_ns`;
  3. otherwise (scope `DOMAIN`), it is a finding against xf4 (tj4/wj4).
     A DOMAIN fallback can be legitimate (the guest's own PAGE/OBJECT
     lease, an incompatible target, lineage capacity, no Advance field),
     but the sheet cannot tell those apart, so it is reported for a look.
- **`CALL_CONFLICT`** is expected when the other session logs an
  `attribute re-check failed` line, or 4h4's `observation re-check failed
  (view moved past the granted lease)` line, between the recall's start
  and 1 s after its end. Acquisition is closed during an `ALL` recall, so
  either line shows a peer lease granted before the recall and still in
  flight, and vj4 still conflicts with it. 1h4's `observation re-check
  failed (VIEW_ACQUIRE BLOCKED for the target before a reinstall)` does
  NOT qualify: it can come from a ticket that held no lease. Record an
  expected one as a peer conflict with its likely source: a cross-domain
  step, or something outside the probe such as the tmpfiles timer.
  Without a qualifying line it is a finding against vj4. A peer
  observation that ended before the STOP logs nothing, so this rule can
  only over-report.

**Evidence line** for Phase 11, after step 4b (`p11-guest-dmesg.txt`):

```text
rockyt "journalctl -b -o short-monotonic --no-pager -u systemd-tmpfiles-clean.service" > $E/p11-guest-tmpfiles.txt 2>&1; echo rc=$?   # ar4: evidence only; a run near guest 900-960 s is a peer observation from outside the probe
```

Stopping that timer in the test boot would remove the outside observation,
but it changes Rocky's runtime state, so that is Paul's decision.
