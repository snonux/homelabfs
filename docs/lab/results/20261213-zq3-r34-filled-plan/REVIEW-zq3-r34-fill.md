zq3-r34 fill review round 1: BLOCKED

Reviewer: fresh and independent (Claude), 2026-12-13, about 21:35Z to 21:55Z.

What I reviewed:
- the fill branch `zq3-r34-fill` at `a952c748`;
- the private fill tree `/home/paul/tmp/claude/hfs-xz3-20261213-r34/zq3-r34-fill/`.

I compared both against the zq3-r33 fill (both trees) and checked them
against the 21:08:28Z facts. I contacted no host. I opened no key file
and no `operator/` content: a listing shows the directory is empty. I
read no `stdout.log`. I did not edit the fill. Everything I ran was
local, and each run wrote only to my own scratch directory.

**In short:** every run input checks out. That covers every pin, the
sheet, `session.sh`, the helpers, the templates, the tarballs and the
Go-tools decision; details are under "What I checked". The one blocker
is in the run-day refresh (README step 3 and step 4), which every run
must pass through because the run is on 2026-12-14 or later. On any run
day, the run-day script cannot report "no difference". Step 4, the small
update, also cannot be followed as written. The fault always fails
closed, so nothing unsafe can pass. But the decision procedure the README
gives the operator does not work on the day it is meant for. The fix is
confined to `scratch/runday-diff.py` and the README's run-day section.
No pin, sheet line, helper or tarball moves, so round 2 can be narrow.

## BLOCKING

### B1. The run-day refresh: rc 0 is unreachable on any run day, and step 4 cannot be followed as written

`scratch/runday-diff.py:35-43` (the `EXPECTED` list) and
`README.md:239` and `:267-283`.

1. **The stamp line is always a CHECK line on the run day.** On
   2026-12-14 or later, `rocky-upgrade-*.txt` holds a new stamp line
   (`2026-12-13` becomes the run day's date). No `EXPECTED` pattern
   matches a bare `YYYY-MM-DD` line. So the diff always prints
   `CHECK -2026-12-13` / `CHECK +2026-12-14` and exits 1. That happens
   even when nothing changed and the stamp verdict itself is `OK`.
   README:239 says "rc 0 … means no difference: go to step 5", but rc 0
   can only happen on the fill day. The fill's trial (21:38:47Z) ran on
   the fill day. The `--today` negative at README:378 tested the
   opposite case: an old stamp on a new day.
   - To see it: copy `scratch/r34/runday-trial` and change only the
     stamp lines in its `rocky-upgrade-*.txt`. Set the content line to
     `2026-12-14` and the `last-daily` mtime to 2026-12-14. Then run
     `runday-diff.py COPY --today 2026-12-14`. Every verdict is `OK`,
     but it prints `2 CHECK line(s)` and exits 1.
2. **Rocky's clock line is a CHECK line before noon UTC.** The pattern
   `(AM|PM )?(UTC|EET)` accepts `09:08:31 PM UTC` but not
   `09:08:31 AM UTC`, because the optional group has no trailing space
   after `AM`. So `rocky-phase1`'s `date` line is a CHECK line whenever
   step 3 runs between 00:00 and 11:59 UTC.
   - To see it: in a trial copy, change the date line to
     `Sun Dec 13 09:38:47 AM UTC 2026`. The diff prints
     `CHECK +Sun Dec 13 09:38:47 AM UTC 2026`.
3. **Step 4's entry condition can never hold.** README:268 says to use
   step 4 when "the only `CHECK` line is the new dnf row, and every other
   file is `SAME` or `expected`". A real #80 always also produces:
   - the stamp CHECK lines (point 1);
   - the dropped bottom row of the three-row dnf list;
   - every changed line of `rocky-dnflast-*.txt` (`Transaction ID : 80`,
     `Begin time`, the package list).

   Read literally, the operator falls through to "anything else follows
   the table". The table sends a #80 back to step 4.
4. **Step 4.3 crashes.** It says
   `python3 -I -B $D/scratch/make-session34.py` with no argument.
   `make-session34.py` requires `OUT` (`sys.argv[1]`) and dies with
   `IndexError`. I ran it with no argument from my scratch directory.
   With an `OUT` argument it reproduces `session.sh` byte for byte
   (`c0cbb4d7…`).

**Why this blocks.** No pinned value can slip through: see "Item 3"
below, where every doctored pin change is flagged. But the run order
makes step 3 mandatory, and on every planned run day it will give rc 1
and send the operator into manual reading. In the most likely case, a
nightly #80, the operator reaches a step 4 that fails its own entry
condition and then crashes. zq3 operators follow the text literally
(see R22-2), so expect a stall or a needless new fill on the run day.

**Fix.**
- In `runday-diff.py`, mark as `expected` the stamp content line
  `^20\d\d-\d\d-\d\d$`. The stamp verdict already checks it against
  today's local date, so it stays guarded.
- Make the clock pattern `(AM |PM )?`.
- Rerun the trial plus three doctored copies: next day with no dnf
  change (expect rc 0), next day with #80, and an AM clock line.
- In README step 4, define the entry condition by what #80 really
  produces: the dnf verdict is `DIFF`; the only `CHECK` lines are in
  `rocky-upgrade` (dnf rows) and `rocky-dnflast` (the new transaction's
  ID, time and package list); and none of those packages is a pinned
  one (kernel, python3, podman, crun, conmon, containers-common), with
  `needs-restarting` unchanged.
- Give step 4.3 its argument: `make-session34.py $D/session.sh`.
- Add `runday-diff.py`'s `79` verdict, and the `#79` texts in
  `make-pins.py` and `gate-tests.py`, to step 4's list of edits (see N2).
- Get the change reviewed (a narrow round 2).

## NON-BLOCKING

- **N1.** The `session.sh` header comment, which `make-session34.py`
  writes, says "n1-gate.py, p0b-swap.py and p1-f3.sh comments only".
  After a step-4 update that changes `FACTS_TOP`, the script would write
  that comment again unchanged, so it would go stale. This is cosmetic.
- **N2.** Step 4 does not say how to update the `#79` texts in
  `make-pins.py` (for example `dnf_newest`, `if_dnf_newest_is_not_79`,
  `unchanged_facts`), so a rerun would publish a `pins.json` that still
  says #79. `gate-tests.py`'s `up()` default row and labels also need
  the new top row (README step 4.5 only hints at this). If step 1 is
  re-entered after an update, `runday-diff.py` still checks `79`.
- **N3.** `sheet:4015` still says "after this fill's review passes and
  Paul gives GO for zq3-r34". Under the advance GO and the standing
  approval, "the GO in effect" would read better. No behaviour changes.
- **N4.** `runday-diff.py` treats every Rocky journal line as `expected`
  (`^\w{3} \d+ \d\d:\d\d:\d\d rocky `). That is acceptable because
  the dnf rows, grub, the running kernel and `needs-restarting` are all
  compared separately. The README could say so, so that the next
  reviewer need not work it out.
- **N5.** Phase 10 block 2 still runs `p10-admission.py` on
  `$OUT/$CASE/stdout.log`, unchanged since zq3-r28. The helper prints
  only timing fields, so no token reaches the terminal. The new
  transport line's comment "never read stdout.log" refers to people, not
  to that parser. This is fine as it stands, and noted only so it is
  not misread.

## What I checked (all run by me)

**Scope: the r33 fill against the r34 fill, file by file.** I compared
rename-normalized copies (`zq3-r33`→`zq3-r34`, `zq3r33`→`zq3r34`, the
fill path), leaving out facts, scratch, operator, keys and the
snapshot.
- Run-dependent values only:
  - `argv/bhyve-argv.json`: sessions, `args_sha256`, `facts_sha256`,
    `vars_source_sha256` `7d3441fc…` and `launch_logged` 22:05:19+02:00;
  - `bundle/generation.json`: new keys and sessions, `Source` still
    `968128c`;
  - the bootstrap template: kernel plan, config and template hashes.
- The kernel plan, guard argv, pod and lock-probe templates and window
  pins: equal after the rename.
- `session.sh`: the header comment, `S` comment, `R` comment, the signer
  comment, `sign_watch.py` and the 24 `hpin` lines, `KP`, `NG`
  (PID 18064, birth `Sun Dec 13 20:05:19 2026`) and
  `RPID`/`RLSTART`/`STOCK`. Nothing else.
- Helpers:
  - `p5-recheck.py`: `LSTART`;
  - `p5-estimate.py`: the PID in its docstring;
  - `p10-requests.py`: three template pins;
  - `n1-gate.py`, `p0b-swap.py`, `p1-f3.sh`: comments only, with
    `FACTS_TOP = (79, "2026-12-13 00:55")` kept;
  - the other 18: identical after the rename.
- `sign_watch.py`: comment only.
- Sheet diff (1143 lines), read in full:
  - header, GO record, facts, N1, Phase 0 list (+ `controller.py`),
    Phase 10 block 2 (+ the transport line), failure-list text, run log;
  - every `4180` became `18064`, and every `7bf64947`, `809859f0`,
    `66de2346`, `b23f1918`, `dedc68c7`, `930a1297` and `3d15db59` moved
    to its r34 value;
  - the "New for zq3-r33" history block was correctly put back to name
    zq3-r33.
- The committed README, run-sheet, pins and facts are byte-equal to the
  private tree.

**The 21:08Z facts against the pins (checklist 1).**
- `f3-phase1`:
  - `Running (18064)` and `18064 Sun Dec 13 20:05:19 2026 bhyve: rocky`;
  - `fdescfs.ko` id 27 and `fusefs.ko` id 28, `no-fuse-fdesc-mounts`;
  - `kern.boottime` 1796721150;
  - swap 0 of 2097152;
  - f3 `ssh` `6a9e5573…`.
- Launch facts: UEFI vars `7d3441fc…`, `rocky.conf` `c101adf1…`.
- `rocky-phase1`:
  - boot ID `209010c8-8af8-4a02-a03e-1247091e4bda`;
  - kernel = default = `saved_entry` = 741.34.1, `next_entry` empty;
  - python3.9 `f52d9acc…`, `authorized_keys` `48ca9084…`.
- `rocky-dnflast`: #79 of 00:55 EET.
- `rocky-uptime`: 1:03 at 23:08 EET, which matches a 20:05Z start.
- These values agree with `pins.json`, `session.sh`, `p5-recheck.py`,
  `p5-estimate.py`, `make-pins.py` and the sheet (Phase 0b
  `p0b-swap.py pre … 18064`, Phase 1, Phase 4 pin, Phase 5 and
  5a/5b lstart lines, the `ps -p 18064 -o rss=` lines, the Phase 7 UEFI
  stop). The sheet's `NG` and `KP` summary lines equal `session.sh`'s.

**Pins.** I hashed every file-backed 64-hex value in `pins.json`:
`fill_helpers.*`, every `refill_r34` r33 and r34 value, and
`phase1_facts.files_sha256.*`. Result: 97 checked, 0 mismatches. Also
equal:
- spec `2c12c638…`, request template `c17aa241…`, volume-init
  `2830f274…`;
- `observer_key.py` `b941600d…`, `guest.py` `1ff0884d…`, `bootstrap.py`
  `b8714120…`, staged guard `ab646cf9…`.

The volume `42e7228e-…` and sessions `555ac350-…`/`caafea66-…` differ
from those of zq3-r33 (`cb8d6709-…`) and the r32 fill (`4f9674c9-…`).

**Phase 0 block 1, rerun by me** from the committed sheet. The block
extracted between its markers is byte-equal to the fill's
`p0-block.sh`. I ran it after sourcing `session.sh`, in a 3G scope.
Results:
- `argv.py verify` and `check-argv` give `verified: true` (`227f6da1…`,
  args `579531b3…`);
- `bootstrap.py check` gives `51ef86f8…`;
- `check-retained9p.sh check` plans four cases, with mapped-pressure
  deferred;
- workstation `ssh` is `d4c70b09…`;
- `hpin`, `okpin` and all twelve `sha256sum -c` lines are OK
  (`controller.py` `9057ad67…` included);
- `f3-csh-lint` rc 0;
- `fill-helper-pins.py check`: `24 helpers, 4 pins, 0 findings`;
  `requests`: `"pass": true`, three requests;
- `LiveFamilies == 92` is `true`. Last rc 0.

**Item 1: the Go tools at `968128c`.**
- Both binaries are byte-equal to r33's (`2fbe653d…`, `8d7b70bc…`).
  `go version -m` shows `vcs.revision=968128c6…`, `vcs.modified=false`,
  go1.27.4, `-trimpath`.
- Over the 21 packages in their dependency closure (`scratch/r34/go-deps.txt`):
  - `git diff 968128c e3440e6` changes 0 non-test Go files, so the
    tools match the daemon's source;
  - `git diff 968128c 207720b0` changes 45: `internal/admin` ×5,
    `controlledvalidation/process_credentials.go`,
    `guestbridge/dispatch.go`, `journal/record` ×29, `journal/segment` ×9.
- A rebuild at `207720b0` would therefore no longer match the candidate
  daemon. Keeping the `968128c` builds is the consistent choice, and
  `generation.json` `Source` says `968128c`.
- Python and Go meet only in files whose bytes did not move: the
  tools-path diff `968128c..207720b0` is limited to `controller.py`, its
  test, `test_preparation.py`, the retained9p README and the SN25
  `native-txn-plan.*`.
- The `controller.py` diff is transport-only: the keepalive, the
  `Transport` refactor and `transport.json`. It touches no request,
  signing or plan format. Safe.

**Item 2: the Phase 10 `t-fail-transport.json` line.**
- The controller writes `transport.json` at
  `self.output / request["case"]`, the same folder as the `stdout.log`
  that `p10-admission.py` already reads, so `$OUT/$CASE/transport.json`
  is the right path.
- The file is token-free by construction:
  - `last_progress` keeps only the allowlisted `PROGRESS_FIELDS`;
  - strings must match `PROGRESS_WORD` and must not be hex runs of 32
    or more (guest.py's token is `secrets.token_hex(32)`, 64 hex);
  - `release_token` is never projected;
  - `stderr_last_line` and `error` are redacted and bounded.
- The line is local (`jq` into `$E`), reads no other file, records a
  non-zero rc and is never a stop.
- The field names in the comment and the failure list (`outcome`,
  `returncode`, `signal`, `killed_by_controller`, `ssh_error_exit`,
  `seconds_dispatch_to_end`, `seconds_silent_before_end`,
  `stderr_last_line`, `last_progress`) match
  `Transport.evidence()` at `207720b0`.

**Item 3: can `runday-diff.py` hide a pinned value? No.** I listed every
fill-facts line that an `EXPECTED` pattern matches. The matches are
clocks, epoch seconds, page counts, ARC figures, `hw.physmem`, `free`
and `df` lines, the audit log, the timer and journal lines, the
facts-collection processes and boot row 0. None of them is pinned. I
then changed one thing per copy of the 21:38Z trial. Each of these was
flagged as `CHECK`, and with a verdict `DIFF` where one applies:
- a Rocky reboot (new boot ID, old row moved to -1): `DIFF` boot;
- the grub `saved_entry` (kernel split);
- the python3.9 hash;
- the `authorized_keys` hash;
- the UEFI vars hash;
- a podman NEVRA;
- f3 `kern.boottime` together with both modules gone: `DIFF` modules;
- swap used 10240: `DIFF` swap;
- a new bhyve PID and lstart: `DIFF` PID;
- a #80 row: `DIFF` dnf.

The only hidden change was `hw.physmem`, which is not a pin. The defects
found are false CHECK lines (B1), never a missed one. `runday-compare.sh`
and its stdin scripts run only read-only commands:
- no `rm`, `mv`, `kld*`, `swap*`, `mount` or `reboot`;
- `mkdir` refuses an existing directory or one under `evidence/` or
  `facts/`;
- pinned keys with `StrictHostKeyChecking=yes`.

**Item 4: run-day stops.**
- The header list (`sheet:265-300`) and the README table stop correctly
  for:
  - #80: the small reviewed update, also when nothing pinned changed;
  - a kernel split: STOP, a clean Rocky reboot under the standing
    approval, then a new fill and its review;
  - a Rocky restart, an f3 reboot or changed UEFI vars: a new fill;
  - pod runtime or `python3.9` changes: a reviewed update;
  - `authorized_keys`: ask Paul;
  - iormesh: wait.
- `hpin` refuses a stale `n1-gate.py`, so a missed step fails closed.
- The step-4 recipe itself has the defects in B1 and N2.

**Item 5: the `--mtime` fix.** Confirmed. r33's `verify-stage.sh` used
`2026-12-12T00:00:00Z`, while its `build-stage.sh` used `MTIME=2026-12-13`.
Retarring r33's tree:
- with 12-12 gives `7e359d88…`;
- with 12-13 gives `bd2ccd67…`, r33's pinned tarball.

So r33's tarballs were right and only its second-run check and its
recipes were wrong. In r34, `verify-stage.sh`, `build-stage.sh` and both
`pins.json` tar recipes all use `2026-12-13T00:00:00Z`. My own retar
reproduces `33dda339…` and `a5a971cb…`.

**Item 6: the GO wording.** The sheet header, Phase 0, the rules,
Phase 5 step 1c, Checklist A and the run log all state Paul's advance GO
of 20:14Z with answers (a) to (e), in effect once this review passes,
with nothing more asked. That matches AGENTS.md at `462ad215`: no GOs,
but "run only reviewed fills" remains a hard limit. The advance GO
(20:14Z) predates y15's merge (21:01Z). That does not matter: its answer
(d) is about the candidate, which did not change, and the standing
approval covers the rest.

**Item 7: the stage tarballs.**
- Extracted, hashed and rename-normalized, both trees hold 35 files.
- Exactly four differ from r33's: `records/bhyve-argv.json`,
  `records/volume-init.json`, `runtime/runtime-config.json` and the
  Rocky `rocky-kernel-plan.json`.
- No staged path contains `controller`. The kernel plan differs from
  r33's only in `run_id`, with stock default
  `/boot/vmlinuz-5.14.0-741.34.1.el9_9.x86_64`.
- I deleted the extracted copies after hashing. Nothing was printed.

**Tests rerun by me.**
- `gate-tests.py`, with its scratch directory moved to mine: ALL-OK (27).
- `p5-recheck.py` on zq3-r33's real Phase 5 inputs:
  - r33's own lstart: `pass` false, on the lstart only;
  - `Sun Dec 13 20:05:19 2026`: `pass` true;
  - one second off: false;
  - zq3-r31's inputs with the r34 lstart: true;
  - zq3-r29's inputs: false (boot and lstart).
- `p5-estimate.py` reproduces both of zq3-r33's estimates byte for byte.
- Snapshot `207720b0`:
  - the retained9p suite, 479 OK (`test_controller_transport` included);
  - `test_sheet_pass`, `_lines` and `_step8`, 80 OK;
  - the snapshot equals `git archive 207720b0` (tar `de11b6ce…`).

**Phase 12 and the key copy.** Phase 12 restores `STOCK=/boot/vmlinuz-5.14.0-741.34.1.el9_9.x86_64`,
unchanged from r33. "Operator key copy on every stop path" (Recovery)
and each stop instruction name Phase 12 block 3:
- Phase 0b;
- Phase 1 and 1a;
- Phases 2 to 7 (after U1, U2 and U3);
- a hung kernel;
- Phases 8 to 11.

Block 3 is a plain `rm --` of the one copy, followed by `ls`.

**r33's non-blocking items.** Fixed. The checklist 8 `grep` prints
nothing, and "built for zq3-r32" is gone from `sign_watch.py`.

**Secrets.** `gitleaks git main..origin/zq3-r34-fill` reports 3 findings,
all the known false positive: `pins.json:422`, `:591` and `:1006`, the
`observer_key.py` SHA-256 `b941600d…`. The committed facts hold only
public key fingerprints and file hashes. No runtime config, key, tarball
or `operator/` file is committed.

## Round 2 (2026-12-14): GO-READY

Reviewer: the same as round 1, about 22:00Z to 22:10Z on 2026-12-13
(00:00 to 00:10 EET on 2026-12-14). Scope:
- commit `adc15c62` on `zq3-r34-fill`;
- the private changes: `scratch/runday-diff.py`,
  `scratch/sheet/build-hand34.py` with the regenerated sheet, and
  `scratch/r34/make-runday-cases.py`.

I used the same rules as round 1: read-only, no host contact, no key
file or `operator/` content, no `stdout.log`. Every case below I built
myself from `scratch/r34/runday-trial`, in my own scratch directory, and
ran with `--today 2026-12-14`.

**B1: closed.**
- The bare stamp date line (`^20\d\d-\d\d-\d\d$`) is now `expected`.
  The stamp verdict still guards it, and the stamp is the only bare-date
  line in any facts file.
- The clock pattern is `(AM |PM )?`.

| My case | Result |
|---|---|
| Next day, no dnf change (stamp content and mtime on the 14th) | 0 CHECK lines, every verdict OK, **rc 0** |
| Next day with a morning clock line `Mon Dec 14 09:38:50 AM UTC 2026` | 0 CHECK lines, **rc 0** |
| Next day with a #80 (new top row; #77 pushed out; `rocky-dnflast` showing #80, a `tzdata` upgrade) | rc 1, dnf verdict `DIFF`, every other verdict OK. The only CHECK lines are the two dnf rows and the `rocky-dnflast` transaction lines (`Transaction ID`, `Begin time`, #79's package lines out, #80's in), exactly what step 4's new entry condition describes |
| The fill-day trial judged on the 14th (stamp still the 13th) | stamp verdict `DIFF`, rc 1 |

**No pinned value is hidden.** Each of these, on a next-day copy, gave
rc 1 with CHECK lines, plus the named verdict `DIFF` where one exists:
- a Rocky reboot (boot verdict);
- the grub `saved_entry` (kernel split);
- the running kernel line;
- the python3.9 hash;
- the `authorized_keys` hash;
- the UEFI vars hash;
- an f3 reboot with both modules gone (modules verdict);
- swap in use (swap verdict);
- a new bhyve PID and lstart (PID verdict);
- the podman NEVRA;
- f3 `ssh`;
- `needs-restarting` reporting updated core libraries;
- a stale stamp (stamp verdict);
- SELinux `Permissive`.

The fill author's own outputs (`scratch/r34/rd-*.out`) agree: trial 1
verdict; nextday 0/0; dnf80 29 CHECK lines and 1 verdict; amclock 0/0;
neg 3 CHECK lines and 2 verdicts. `make-runday-cases.py` writes only
local copies.

**Step 4 can be followed as written.**
- The entry condition (dnf verdict `DIFF`, CHECK lines only in
  `rocky-upgrade`/`rocky-dnflast`, no pinned package among the new
  transaction's lines, `needs-restarting` unchanged) matches my #80 case.
  One reading note: #79's outgoing `-` kernel lines are not "the new
  transaction's package lines"; only the `+` lines count. The text says
  "replacing #79's", which is enough.
- Step 4.3 now passes `$D/session.sh`. I ran
  `make-session34.py <scratch path>`: it prints
  `session.sh c0cbb4d7…` and is `cmp`-equal to the fill's `session.sh`.
- I also applied 4.3's `HEAD_NEW` edit to a copy of the script and ran
  it. It passes its own stale-value check, and the output differs from
  `session.sh` only in that comment.
- Steps 4.4 and 4.5 now list the `#79` texts in `make-pins.py`, the
  verdict in `runday-diff.py` and `gate-tests.py`'s `up()` row and
  labels (round-1 N2).

**Nothing else moved.**
- `pins.json` is still `0bddfc54…`; its 97 hashes were re-checked
  (file-backed values 73/73; the 24 r33 values are inside the same
  unchanged file).
- `session.sh` is still `c0cbb4d7…`.
- The committed `run-sheet.md`, `pins.json` and README equal the private
  tree.
- The sheet diff `a952c748..adc15c62` is one line, N3 (`sheet:4015`,
  "with Paul's advance GO for zq3-r34 then in effect").
- The fill README changes only in the run-day section (N4's journal note,
  the step-4 text) and in Checks. The repository README changes only its
  zq3-r34 status line.
- `gitleaks` on `adc15c62`: no leaks.

**Non-blocking (round 2).**
- Step 4.3 quotes the `HEAD_NEW` phrase on one line, but in the script
  it wraps after `n1-gate.py,` and the next line starts with `# `. A
  literal search for the one-line phrase does not match. Edit the two
  lines by hand. This affects only the comment text (round-1 N1).
- Round-1 N5 stands as a note: it needs no change.

**Verdict: GO-READY.** Under the advance GO and the standing approval,
the run may proceed in the README's order. If the run-day comparison
shows a #80, step 4 and its fresh review come first.
