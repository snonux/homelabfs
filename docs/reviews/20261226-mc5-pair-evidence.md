# Review: mc5, the evidence of M1 to M8 on a local pair of VMs

Reviewed: `mc5-pair-evidence` at 519524ef, `docs/lab/results/20261226-restart-pair-r1` and `-r2`, and the two changed documents.

## PASS with conditions. mc5 may be closed with the key off

r2 carries its PASS, by the sheet, for M1 to M6, M4a and M8. M7 is INCONCLUSIVE, as announced.
**`nfs_restart_after_kill` stays off until K1 to K5 below are done.** M7 is one of them, not the only one.

| | Condition | Due |
|---|---|---|
| C1 | Correct four sentences that are out of date (below) | with the closing |
| C2 | The README of r2 says what the kills did not hit, that starts got slower, and that r1's M8 has kernel traces (below) | with the closing |
| K1 | M7: a pod with a liveness probe on the mount, on a disposable Rocky VM with k3s, or the lab | before the key |
| K2 | Kills that land **inside** a call on the real mount (finding 1). The local pair can do it, also in K1's window | before the key |
| K3 | The time from kill to "serves" with a history as long as the volume will have, well below the 120 s (finding 2) | before the key, per volume |
| K4 | Rocky's kernel log of a long gap, read whole, and `kernel.hung_task_panic` is 0 on the node (finding 3) | before the key; K1's run can bring it |
| K5 | On the target host: the pool can be seen in the jail (`/sbin/zpool`, `/dev/zfs`, `zfs jail`), `failmode=wait`, the alarm for `restart_spent` is loaded, and one kill there is followed by a restart | before the key, per host |

K1 to K5 are one new task (or M7 and K2 to K4 one, K5 the host's). No finding is a fault of the product.

## Findings

**1. No kill is shown to have hit a call that the server was working on.** M2 and M3 are there for the call that is sent again
because its answer was lost. The begin of the call that waited, against the reading just before the kill:

| | r1 | r2 |
|---|---|---|
| M2, `fsync` | 49 ms after; the call before it was over 2 ms before | 8 ms after |
| M3 | 11 ms after, a `mkdir` | 5 ms before, an `O_CREAT` without `O_EXCL` |

So at best one call of one run was under way, and nothing shows whether the server had carried it out. **No `O_EXCL` waited in either run**,
and no `mkdir` got "exists" (`exists 0`). `plain` (M2) and `flood` (M6) write into Rocky's cache and began 5 to 6 s before the kill. By the volume's size at the next start hardly
anything of them had reached the server by then, except in r2's M6: about 2 MB, so a WRITE may have been under way there; nothing says so. The sheet asks for no more, and the judge asks
only that a call waits, so the PASS stands. The rule itself is tested with a client of our own (`TestRestartRepeatedCalls`), and the
server answers a WRITE only when it is durable. But the sheet's "Yes" for "what a repeated `OPEN` or `MKDIR` gets" (M3) is not measured.
**K2:** at least 20 kills each under `fsync`, `O_EXCL`, `mkdir`, `rm` and `mv`, with several writers and no pause, and a count, from the
wire, of calls that got no answer and were sent again; none of a kind means not shown.

**2. A start got ten times slower within the run.** From the line that announces the restart to "ready": 0.3 s in M2, 1.5 s in M3, 3 to 4.2 s from M4 on, 4.9 s in M5;
r1 the same (0.4, 1.6, 3.4 to 3.8). It is the history: the step comes with M3's 427 names, and 20 more starts add nothing. The volume was
written for some minutes only. Beyond 120 s every restart ends as IO: safe, but then the key only delays the error. The README says "a volume
with a long history" is not shown; it should give these numbers.

**3. Kernel stack traces in r1's M8, which nobody mentions.** `m8-010-back.txt`, 1798258600.458: two traces through `nfs_file_fsync` and
`nfs_wb_all`, 134 s after the kill. Most likely the kernel's "blocked for more than 120 seconds" for the two writers, which is harmless with
stock settings. It is not certain: the script keeps only lines with certain words, and the heading is not among them. r2's M8 has none.
Rocky's kernel log of M1, M6 and M7, with gaps up to 300 s, was never collected. If r1's VM still exists, read that boot's journal.
A node with `hung_task_panic=1` would panic in such a gap.

**4. The mount's options are shown only indirectly.** No file has the line of `/proc/mounts`. The script's hash in `plan.txt` is that of
051b3bb2, whose options are fixed, and the calls waited 300 s without an error, so it was a hard mount. Enough here; K1's run should print the line.

**Smaller:** the first writer of M7 got `EIO` 1.1 s after the refusal, and all 8 errors came after it. In M8 `umount` failed as "busy", systemd
killed the writers after 90 s, and the reboot went on only when the refuse-all answered: a node inside a gap needs up to 190 s to go down, plus its own time.
`flood` of M8 is not read back; nothing had confirmed it. The log lists every old workspace at each start (2742 lines in r2): known, `fl5`.

## The questions

1. **r2 carries its PASS.** Read for each step: each writer's slow calls, errors and `close`, `killed.json`, the states, the supervisor's log around all 30 kills.
   29 were followed by exactly one restart and one, M5's second, by none. No unasked ERROR or WARN, `leaked_references` 0 at every stop, clocks 0.00 apart. The judge says the same of the cleaned files.
   The README's by-hand claims hold: M6's last calls were 5.3 to 7.7 s after the gap, the run took 42 minutes.
2. **Same behaviour in r1 and r2.** Both logs have the same kinds of lines, each equally often, and the same states. The two programs differ only
   in `internal/origintxn` (the distributed core, off). r1 is a FAIL by its nine short gaps alone.
3. **Closing:** yes, as above. Not shown, and no condition of mine: a kill of the supervisor on a real mount, a power cut in a gap, f3's disk.
4. **Private data:** none found, by `evidence_scrub.py --check` and by own searches for addresses, MACs, mail, home paths, host names, serial numbers and keys. What is left
   are hashes, a device number of a disposable dataset, and the names of the disposable pool.

## C1: sentences that are out of date

- `docs/spec/Configuration.md`, `nfs_restart_after_kill`: "Not run on any host yet".
- `docs/spec/CSI-supervisor.md`, "One restart after a kill": "Not run on any host yet: leave it off until the steps on Rocky have passed".
  **The important one:** after this run it reads as if the key may be set. It must name K1 to K5.
- `docs/lab/Guest-gate-run.md`, addition mc5: "Not run". It ran on the pair, not on the lab.
- `docs/design/Restart-after-kill.md`: "Not known: the reconnection delay on a real Rocky" and "To measure" in the client's table. It is 0.6 to 2.6 s, 24 times, for gaps up to 300 s.

## What ran for this review

The judge on both cleaned runs; the hashes of the four scripts against 051b3bb2; own scripts over all finish, verify, state and log files.
No host was contacted, and no product code changed.

Quick set against 4d5fc38d: PASS. The 7 packages with `TestWho...`: green. Packages that use a changed one, once without `-race`: 50 pass, **one test failed once**, in
`internal/normalnode`: `TestLookShowsTwoLowNodesWaitForEachOther/the_room_of_a_copied_release`, "B false, C true, want true" (B: "release frame not discharged
by every INCREMENTAL replica"). It is the distributed core (off), not mc5's. It then passed 15 times on the idle machine and 72 times under load, and 72 times on `main`:
the cause is not found, and it is not shown that the stack is innocent (it changes that package). Look at it before next-stack-10 is merged.
Lint: two issues, neither from the evidence commit (`supervise_refuse.go:134` errcheck, `reopen_budget_test.go:488` S1040).
