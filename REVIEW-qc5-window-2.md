# REVIEW qc5, window 2: the run sheet, the driver and the fill

> **Summary (not normative; the text below decides).** What: an independent review of
> `b69c02da` on `qc5-window-2`. When: before the window on f3, and when its conditions are
> met. Sections: verdict; findings; the five questions; checks; not checked.

Report only: nothing of the branch was changed. My tests are
`tools/lab/test_review3_qc5.py` on `qc5-review-window-2-tests`. Those of class `Asked` are
**red at `b69c02da` on purpose**: each holds one thing that this report asks for. Nothing ran
on f3, Rocky or FreeBSD.

## Verdict

**PASS with conditions.** I found no way to a guest beside Rocky, to a forced stop, or to a
change of something production uses. In every failure that I tried, Rocky came back, or
the driver said loudly that it did not and `finish --apply` repaired it.

Before `window --apply`:

| # | Condition | Finding |
|---|---|---|
| C1 | The driver refuses `AFTER-STOP` below 14.25e9 bytes, in `facts` **and** in the look directly before Rocky's stop | 1 |
| C2 | hfs-test1 starts only if its own 2 GiB are really free pages, besides the 6 GiB rule | 2 |
| C3 | The sheet says how f3's swap is emptied while Rocky is down | 3 |
| C4 | The hand way in 6.1 forgets f3's ARP entry of 172.31.253.11 first | 4 |
| C5 | The full suite and all lab driver tests pass on exactly the commit that runs (sheet 3.2) | - |
| C6 | The operator's list (condition 8) is written, and all six points hold | question 5 |

C1 and C2 are a few lines each, C3 and C4 are text. They need a new `plan` and a short look
at the change. The three binaries stay as they are.

## Findings

1. **Medium. The 14.25e9 bytes are only in the sheet, and a drop after `facts` cannot be
   caught by eye.** `facts` passes with 14.0e9. Later the driver reads the number again
   directly before Rocky's stop, compares it with 13 GiB (13.96e9), and goes on by itself.
   In [r5](docs/lab/results/20261224-power-cut-r5/driver.log) that look said 14.18e9; the
   memory was then 0.73e9 lower, and Rocky was not started. Of the runs since fence r2, only
   r5 would have been refused (14.05e9 and 14.18e9).
   *Reproduce:* `Asked.test_the_tools_hold_the_sheets_memory_limit`,
   `Asked.test_a_drop_after_facts_cancels_before_rocky_stops`.
   *Fix:* one more check beside `could_start` in this driver, in both places. The 13 GiB rule
   for Rocky's start stays as it is.
2. **Medium. hfs-test1 is admitted where only ZFS could give it memory.** With the numbers of
   [r4](docs/lab/results/20261223-power-cut-r4/guests.txt) (238823 free pages, 0.98e9 bytes; ARC
   9.95e9) `start-lab` says `admitted`. The guest may take 2.15e9.
   *Reproduce:* `Asked.test_memory_that_only_zfs_could_give_back`.
   *Fix:* besides the 6 GiB, `free * page` of at least 2147483648. The author's own case, r5
   with 625509 free pages (2.56e9), still passes. Details under question 2.
3. **Medium. If the guests push f3 into swap, Rocky stays down and the sheet does not say what
   to do.** Rocky's start wants swap 0, and swap does not empty itself. The sheet says "Clear
   that". On f3 swap was in use at 22:25 on 2026-12-23 and still at 08:58 the next day
   ([r1](docs/lab/results/20261224-power-cut-r1/driver.log)); the evidence does not say why.
   The obvious one-line command has already gone wrong: tcsh split it, and f3 lost
   its swap (`docs/lab/Run-sheet-passes.md:620`).
   *Reproduce:* `Guest.test_swap_after_the_guests_keeps_rocky_down` (green: the STOP is loud
   and `finish` works once swap is 0).
   *Fix:* one line in the table of section 6, only with every VM `Stopped` and more memory
   available than swap used, through `doas -n sh -s` so that tcsh reads nothing of it:
   `swapoff -a; swapon -a; swapinfo -k`. It must end with the device present and 0 used.
4. **Low, but on the way back. The hand way in 6.1 can fail to reach hfs-test0.** When the
   workstation dies in `duplicate`, the second address goes after 90 s, but f3 may keep hfs-test1's
   MAC for it, by FreeBSD's default for up to 20 minutes. `ssh ... root@172.31.253.11
   'shutdown -p now'` then gets no answer, and the sheet has no other way. `FINISH` is not
   affected: it stops hfs-test0 with `vm stop`.
   *Reproduce:* `Asked.test_the_way_back_by_hand_forgets_the_arp_entry` (looks at the text;
   the stale entry itself is by reading, not seen).
   *Fix:* `ssh f3 'doas -n arp -d 172.31.253.11'` before the two `shutdown` lines, and
   `ssh f3 'doas -n vm stop hfs-test0'` as the second graceful way, also for hfs-test1.
5. **Low. A failed `forget` is silent.** Rounds 2 and 3 of `duplicate` then look at the kept
   entry, which the change wanted to avoid. A wrong proof that was seen stays right; only a
   `NOTE hfs-test1 was never proved` would be worth less. *Reproduce:*
   `Asked.test_a_forget_that_fails_is_said`. *Fix:* a `NOTE` line.
6. **Low. The fill's three SHA-256 are compared only by eye.** `plan` takes any files with the
   right names; the later comparison is only with `plan`'s own copy. *Reproduce:*
   `Gaps.test_gap_plan_takes_any_binaries` (green while the gap exists). *Fix, not needed for
   this window:* `sha256sum -c` with the three lines in 3.2.
7. **Low. The sheet contradicts itself about the UUIDs.** Section 7 says "on any day" and also
   "Two equal UUIDs: no window". The window does not depend on them; see question 5.

## The five questions

### 1. Does Rocky always come back?

Yes, or a tool names the command. The exceptions are findings 3 and 4 (the text is missing).

| Step | f3's ssh away until the driver gives up | Workstation dead | Second driver |
|---|---|---|---|
| Before Rocky's stop | Rocky runs; `finish` ends the debt. Tested | Rocky runs; `FINISH` | Refused |
| `guest-end` | Rocky down, loud STOP, `FINISH` works. Tested | Author's test | Refused |
| hfs-test1's start | The same. Tested | By reading: `fence-host.sh` sees a late start; `FINISH` again | Refused |
| `duplicate` | The same. Tested | Author's test; by hand: finding 4 | Refused. Tested |
| `end-reboot` | The same. Tested | Author's test | Refused |
| Rocky's start | The same. Tested | `FINISH` reads the state first | Refused |

- **A second driver**, with the same run or another: `window`, `finish`, `install`, `uninstall
  --reviewed` and `--close-by-hand` are all refused with `another driver holds`, and `owed` says
  `A DRIVER LIVES`. The first one passed undisturbed. The lock covers one user on one workstation;
  anything else is for the eye (sheet 3.5, point 1).
- **The guest:** if hfs-test1 never gives ssh, the window ends, `vm stop` gets it, and Rocky
  comes back. One that ignores `vm stop` too keeps Rocky down with a message, unforced (author's
  test).
- **By hand (6.1):** after both guests are down and `vms.sh start-rocky`, the old
  workstation's `FINISH` does not start Rocky a second time and ends the debt. Tested. The number
  in 6.1 counts inactive pages, as the driver's own rule for Rocky does.
- **SIGKILL or power cut of the workstation** still tells nobody. The sheet says so and
  wants a person there. Accepted earlier, unchanged.

### 2. The new rule for free memory

**The rule itself is reasonable; it lacks a floor (finding 2).** It is the rule that `vms.sh`
uses for hfs-test0, without inactive pages, so a little stricter. An unread value refuses.

- **Can hfs-test1 start where ZFS does not give memory back in time? Yes.** The rule looks once,
  at the size of the ARC. It does not know how much is dirty or pinned, nor whether zrepl is
  sending. A send every 10 minutes and a window of about 8 make an overlap likely.
- **What then happens:** not a guest beside Rocky, but swap or a slow guest, and with swap
  Rocky stays down (finding 3). With C2 the guest's whole memory is there at the start, and
  ZFS need not hurry. A separate look at dirty ARC or at zrepl is then not needed.
- **How likely in this window:** it writes little. Fence r2 had 3458434 free pages (14.2e9) after
  Rocky's stop. After r5 there were only 1304933 (5.3e9), of which hfs-test0 took half. So
  it depends on what ran before. If C2 refuses, `two-guests` fails and Rocky comes back.
- **Within the rules? Yes.** The rule forbids the three guests with Rocky, and any guest beside
  Rocky is refused here. hfs-test1 needs Rocky, `freebsd` and hfs-test2 `Stopped`, no other VM and
  exactly one vmm context. hfs-test2 is never started. Nothing powers a guest off hard.

### 3. The ARP step

**It changes nothing that production uses.** The only command is `arp -d 172.31.253.11`, with a
fixed address. A whole window runs no other. That address lies on `hfslab`, a bridge without
uplink or NAT (`docs/Lab-operations.md:82`). f3 asks again at the next packet. Rocky's entry
(10.20.0.123), routes, pf, sysctls, services and `vm-public` are only read. The second
address is set inside hfs-test1, not on f3.

### 4. Who compares what

| Compared by a machine | Only by eye |
|---|---|
| VM states, contexts, swap 0, 13 GiB for Rocky | **`AFTER-STOP` of 14.25e9** |
| Launch guard's store absent | Lines of the launch guard in the two `.conf` files (`end-reboot` reads `on_restart` of hfs-test0 only) |
| Ports, uid 8750, pf, `vm-public`, no jail around the canary | Jail `hfsnfs7`; other users and workstations |
| 4 GiB in `/var/tmp`; memory of both guests is 2G | 1 GiB for each guest's disk |
| Exit status of hfs-test0's last stop | hfs-test1's last stop |
| Rocky runs its default kernel, nobody logged in, iormesh clean | Which kernel that should be; known failed units; forwarding |
| Replication done and without error | Its place in the 10-minute cycle |
| Tools and binaries unchanged since `plan`; uploads equal to `plan` | **Binaries equal to the fill; commit equal to the reviewed one** |
| `TestRealTable`, as root and as 8750 | Four UUIDs, the operator's list, f3's release |

**Should the driver refuse below 14.25e9? Yes (C1).** A wrong value costs Rocky's return,
the second look happens inside the running driver, and a refusal costs nothing while Rocky
runs. The other values by eye are read well before and do not change by themselves; they can stay so.

**The fill's hashes are right.** I built the three binaries at `b69c02da` with go1.27.5 and the
commands of 3.2: all three SHA-256 are those of section 9.

### 5. The open conditions

**The smallest set before the window is condition 8, the operator's list.** It is by hand, with
Rocky running. A point that does not hold means the proof could name a wrong VM.

| # | Before the window? | Why |
|---|---|---|
| 3 | No | Measured by `duplicate`. If it ends with the `NOTE` it stays open |
| 8 | **Yes** | See above. The disposable volume is met |
| 9, `TestRealTable` | Comes by itself | `install` fails without it, Rocky untouched |
| 9, UUIDs | No | One host is measured here. Needed before `guestVMReleased` changes; four reads, so do it the same day |
| 11 | No | Paul's confirmation, before the constant changes |
| 12 | No | The review of that change, after all evidence is on `main` |

So a green window alone does not release `guest_vm`: 8, the UUIDs, 11 and 12 remain, and 3
after a `NOTE`. The sheet says this correctly.

## Checks

| Check | Result |
|---|---|
| `test_review3_qc5.py`: `Away` (6), `Second` (2), `Guest` (2), `Arp` (2), `Gaps` (1) | Green |
| The same file: `Asked` (5) | Red, as intended: findings 1 (two tests), 2, 4 and 5 |
| Three binaries rebuilt | Same SHA-256 as the fill |
| `tools/quickset.py` on the tests branch | PASS, 306 s, with the lint. A last change of the test's timeouts came while it ran |

## Not checked

- Anything on f3, Rocky or FreeBSD. That f3 really swaps in the state of finding 2, and that the
  ARP entry really stays in finding 4, is reasoned from evidence and FreeBSD's defaults, not seen.
- The fakes do not model memory pressure, dirty ARC or a transfer.
- A real sleep or power cut of the workstation; a kill of all its processes stood for it.
- The author's own tests were read, not run again, and I did not run the full suite.
