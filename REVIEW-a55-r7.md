# Review round 1 for a55 fill r7

Reviewed: branch `a55-r7` at `7fd03c55` (final state; `d8300eb0` plus one
commit of tests and README), base `6678aa75`. No lab host was contacted and
no code was changed. Everything below ran in a cloud container.

**Verdict: BLOCKED.** W0 and the plan are sound, but two planned steps cannot
pass on the real hosts: W5c (its nft table does not parse) and W6.1 (Rocky's
own filter drops the connection that f3 is supposed to count). Both faults are
older than this fill. Window r5 stopped after W5b, so W5c and W6 have never
run on the lab, and the fakes and the rehearsal do not load the table.

## BLOCKING

### B1. W5c: `nft -f` refuses the table, always

`nft_file` in `tools/lab/nfs7-rocky.sh` has two syntax errors:

- the chain name `fwd` is a reserved word in nft;
- the last rule of each chain is followed by ` }` on the same line, without
  `;` or a newline.

Checked with Rocky's own package, `nftables-1.0.9-9.el9_8.x86_64` from
dl.rockylinux.org (the version recorded in
`docs/lab/results/20261030-n10-preparation/rocky-packages.txt`), and with
Ubuntu's 1.0.9. Both refuse the table as shipped. Both accept it once the two
points are fixed; either fix alone is not enough.

How to see it (syntax check only, loads nothing; needs root):

```sh
T() { sed -n '/^table inet \$TABLE {/,/^}/p' tools/lab/nfs7-rocky.sh |
  sed 's/\$TABLE/hfsnfs7/;s/\$1/enp0s5f1/g;s/\$F3/172.31.254.1/;s/\$PORT/32049/'; }
T | nft -c -f -                                                         # syntax error, unexpected fwd
T | sed 's/chain fwd/chain forw/;s/drop }/drop; }/' | nft -c -f -       # rc 0
```

What it would cost:

- W5c's dry run only prints the table, so it passes. The apply then fails
  after two Rocky outages (W1b, W2-W5b).
- Rocky runs with the second card by then, so the rollback skips W3. Another
  `undo-w3`, with a third outage, is needed.
- `rocky.journal` keeps `intent prep-net-nft` without a result. No table
  exists, so `rollback` writes nothing for it. I gave that journal to
  `KEEP_PY`: `rocky.journal unfinished: intent prep-net-nft without a
  result`. The next fill's W0 stops on it.

To fix: correct the table in the tool and in plan section 6 W5c. Run
`nft -c -f` on it in W5c's dry run, and preferably in W0, which can do it
read-only before any outage. Give the journal a result line when `nft -f`
fails. Add a test that parses the table with a real `nft`.

### B2. W6.1: the refusal can never be counted on f3

`w6_refusal` (`tools/lab/nfs7-window.sh`) mounts with `noresvport` and
requires `refused_connections` to rise. A `noresvport` mount connects from an
unreserved port. W5c's `out` chain on Rocky drops exactly that: only source
ports 1-1023 may reach port 32049. The SYN never leaves Rocky, the daemon
sees nothing, the counter stays, and W6 stops at its first sub-step. W7 and
W8 are then gated off.

Seen with the corrected table, the real Linux `nfs-serve` built from this
tree, and two network namespaces with the plan's addresses. `socat` stood in
for the kernel client, because the container has no NFS module:

| Client connection to 172.31.254.1:32049 | `refused_connections` |
|---|---|
| unreserved port, no table | 0 -> 1 |
| unreserved port, W5c table loaded | 1 -> 1, timeout; Rocky's drop counter rises |
| port 800, W5c table loaded | accepted |

`strace` on `mount.nfs` with the probe's options shows no socket opened
before `mount(2)`, so user space makes no other connection that f3 could
count.

How to see it: read the `out` chain in `nft_file` beside `w6_refusal`. The
rehearsal passed because its namespace has no nft table. The fake passes
because its `refused_connections` rises by one with every `status` call
(`test_nfs7_window.py`, about line 487).

To fix, one of:

- W6.1 expects the mount to fail and Rocky's `out` drop counter to rise, and
  states that f3's own refusal is proven off the lab only; or
- W6.1 loads a narrow, temporary accept rule for this one probe and removes
  it before any hard mount.

The plan's text for W6.1 must change with it. Load the W5c table in
`nfs7-rehearse.sh`'s client namespace: that would have caught B1 and B2.

Both fixes change tool hashes, so `plan.json` and W0 must be made again.

## NON-BLOCKING

- **N1. `docs/Index.md` misses the new README.** `python3
  tools/docs/doc_index.py check` fails at `7fd03c55` and passes at the base.
  AGENTS.md asks for the line in the same change. Fix before the merge.
- **N2. README: build flags.** It says the flags are in `artifacts.txt`. They
  are not; r5's file had the `go env` lines. I took the flags from the r3
  README.
- **N3. Memory is lower than before.** M0 is 13,772,747,504 bytes (12.83
  GiB). W0's rule (M0 + 12 GiB >= 13 GiB) passes, but that sum exceeds f3's
  RAM (r6-undo, O1). The condition used for r6, M0 itself >= 13 GiB, is not
  met. I expect the real admission to pass: r5 read 12.85 GiB with Rocky just
  started, and every reading with Rocky stopped was 13.96-14.05 GiB. The
  margin is about 1 GiB, and a failure would leave Rocky stopped. Look at
  the number again just before W1b.
- **N4. Why f3 was off is not said.** `vm-bhyve.log` shows Rocky stopped at
  05:06:13 and started at 19:46:03 local time, and pf's uptime agrees with
  the start. If the cause could recur (power, UPS), it matters: f3 going down
  during W6-W8 takes the server away from a hard mount. Record the cause.
- **N5. f3's pf rules are not read.** pf is enabled and has no anchors, so
  W3 changes nothing. Whether the loaded rules let 172.31.254.2 reach port
  32049 is unknown. A block fails closed at W5c's ping or W6's mount, but
  only after the outages. Read `pfctl -s rules` in W0.
- **N6. The probe's drop counter is not specific.** It counts every packet
  dropped on the card. A broken `socat` could pass only if some other packet
  is dropped in the same moment. This is unlikely, because IPv6 is off and
  the card is private. Requiring socat's "timed out" message would close it.
- **N7. `nfs7_recorded.py`, `without`.** One contrived gap, see item 3b.
- **N8. Stale or missing names.** `docs/lab/NFS7-r5-fixes.md` still lists
  `nc` in `ROCKY_TOOLS`. `nfs7-net.sh undo-check` uses `uniq`, which `F3_TOOLS`
  does not list; no window step runs it, and it worked in the r6 undo.
- **N9. Rehearsal.** The recorded pass is of 2026-12-18. `internal/nfsfront`
  and `nfs7-serve.sh` changed since. Run it again on the next fill's commit.

## What was checked

1. **Plan: correct.** `plan.json` hashes to `bfe1ab76...8f18`, equal to
   `plan.sha256` and the README. All seven tool hashes equal the files at
   `7fd03c55`. Against r5's plan only `run` and hashes differ. Both binaries
   reproduce exactly from `6678aa75`: `homelabfs` `654d7968...66a5` and
   `nfsfront.test` `1c9dace8...d6f0`. Toolchain: upstream Go 1.27.4 with
   `GOEXPERIMENT=nodwarf5`, which reports itself as `go1.27.4-X:nodwarf5`;
   flags `GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 -trimpath
   -buildvcs=false`.
2. **W0: passes, every expectation of section 6 met.** Raw files compared
   with section 1, with r5's and with round 1's. Differences from r5 are
   explained by the reboot, r6's undo and the new W0 sections. The README's
   table agrees with the raw files. Nothing unexplained on the hosts except
   N4. The other network namespace on Rocky (pid 781) was there in r5 too
   (pid 778).
3. **socat probe: sound, once B1 is fixed.** The real `prep_net_verify` with
   the corrected table, in namespaces, with socat 1.8.0.0 (Rocky's package is
   1.7.4.1; I only checked that it starts):

   | Case | socat | Step |
   |---|---|---|
   | dropped on output | 1, timeout after 3 s (no EPERM for TCP) | PASS, drops 3 -> 6 |
   | the same again at once | 1, timeout | PASS (no port reuse problem) |
   | source port taken | 1, bind error | FAIL |
   | rule accepts all, port closed | 1, refused | FAIL |
   | rule accepts all, port open | 0 | FAIL |

   `TCP4` fixes the address family. No other command the steps need is
   absent from `ROCKY_TOOLS`; for `F3_TOOLS` see N8.
   - **3b. The recording rule is still fail closed for ordinary changes.**
     A changed line elsewhere loses the recordings. A second definition, a
     rename or a new caller raises an error. The recorded script must match
     its recorded hash. Gap: `without` ends the function at the first `}` in
     column 0. Text inside that span which closes the function with an
     indented `}` and then defines or runs something else is ignored, and
     the recordings stay. No normal edit does this, and it affects only a
     test. Pinning the hash of the reviewed new version would close it. The
     two hashes in `nfs7-unrecorded.txt` are right: the chain test passes.
4. **W1.log: matches section 6 W1.** nfs-utils 2.5.4-45 present, LAN pin in
   place, one planned change (the NetworkManager drop-in). rpcbind and port
   111 are covered by W0.
5. **n65's `nfs7-serve.sh` in W6-W8 order: no new fault found by reading.**
   Heartbeats take no lock; `start` and `--restart` write a fresh one first;
   the G8 window, `release` and the next `start` are ordered by the lock. I
   found no path that leaves a hard mount without a server beyond those the
   plan allows. The NFS6-F1 claim holds. With the real Linux daemon, SIGTERM
   alone, after SIGUSR1, and after SIGUSR2 plus SIGUSR1 exits 0 and removes
   the socket. After SIGQUIT the socket stays, a normal start is refused, and
   a refuse-all start works.
6. **Hard rules: kept.** The steps contain no forced stop of Rocky, no forced
   or lazy unmount and no SIGKILL. No guest runs beside Rocky. iom1-3 are
   only observed and the sink only read. No production data or key material
   is in the evidence.

Tests at `7fd03c55`: `test_nfs7_chain` 9 OK (3 of 8 failed at `d8300eb0`, all
8 passed at the base), `test_nfs7_r5` 49 OK, `test_nfs7_stepdry` 11 OK,
`test_nfs7_blockers` 43 OK (1 skipped). `test_nfs7_tools`: 71 of 72 pass.
`test_parse_and_lint` fails here on five tools under shellcheck 0.9.0, with
the same notes at the base, so not from this fill; at `d8300eb0`, before
shellcheck was installed here, all 72 were OK.

Not done: a real NFS mount, the rehearsal (no NFS module here), and anything
on a lab host.

## Verdict

**BLOCKED** on B1 and B2. Do not start W1.
