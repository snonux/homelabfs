# K2: kills inside a call, over several runs on local pairs of VMs: PASS

**Emulated VMs, not f3 and not the real pair.** 2026-12-27 and 2026-12-29, task `8m5`, step K2 of the [run sheet](../../Restart-pair.md#k2-over-several-runs), which has the rules.
Three pairs side by side on one cloud machine without KVM (QEMU 8.2, TCG, 4 CPUs): FreeBSD 15.1-RELEASE with ZFS, and Rocky with kernel 5.14.0-741.22.1.el9_9 as
NFS client. `nfs-supervise` with `nfs_restart_after_kill` on ran in a jail. **The key is on in the runs' own files only and stays off by default.**
Program and scripts: commit `16385cf0f`, the same in all counted runs, with the cure of the "File exists" fault.

**38 runs, 257 kills, `restart_pair_total.py` says PASS (exit 0):**

| Kind | Verdict | Kills inside a call, of 20 wanted | Calls that had been carried out | Runs with a FAIL |
|---|---|---|---|---|
| `fsync` | PASS | 50 | nobody can tell | - |
| `O_EXCL` | PASS | 29 | 22 | - |
| `mkdir` | PASS | 46 | 26 | - |
| `rm` | PASS | 62 | 44 | - |
| `mv` | PASS | 20 | 11 | - |

"Inside" means: the server had begun the call, nobody got its answer, and the same call came again with the same XID after the restart. "Carried out" means
that the first try had done its work before the kill. Those are the cases in which a program could be told something wrong.
What programs saw: no `fsync` and no `O_EXCL` failed. A `mkdir` said "File exists" 29 times, a `rm` "No such file" 51 times and a `mv` 13 times, each time only for a call that had come before the kill already.
In 81 of these 93 the wire shows that the first try had done the work. In 12 the server first said "later" to the repeated call, so nobody can tell which try did it; the sheet allows that.
A control: 312 `rm` and 147 `mv` waited unread behind another call, and after the restart every one of them found its file.
At the end of each run the whole volume was read and agreed with the writers' own logs. **Nothing acknowledged was lost, nothing was made twice.**

The runs went on until the last kind had its 20 kills; `mv` was the last, since it is the fastest call. **20 are few:** without a fault they only exclude, with 95 %, one in more than about 14 % of such kills.

An [independent review](../../../reviews/20261229-8m5-k2-evidence.md) counted again from the captures with a reader of its own and found the same.

## The runs

Kills inside a call, by kind. A run has 4 to 9 kills instead of 40: the driver ends it by plan once a start takes 60 s or more, and here starts are slow. "Longest gap" is the time from a kill until the supervisor said that the export serves. **Programs waited longer,** until Rocky connected again: up to 119 s for the first answer (r9), and more than 104.5 s after five other kills. With so few kills the driver says "NOT SHOWN" of each run alone (exit 3), which is no fault.

| Run | Kills | Longest gap, s | `fsync` | `O_EXCL` | `mkdir` | `rm` | `mv` |
|---|---|---|---|---|---|---|---|
| 20261227-r5 | 7 | 65.2 | 1 | 0 | 3 | 1 | 0 |
| 20261227-r6 | 8 | 58.9 | 0 | 1 | 2 | 2 | 1 |
| 20261227-r7 | 5 | 70.8 | 1 | 0 | 0 | 0 | 2 |
| 20261227-r8 | 8 | 65.9 | 0 | 2 | 0 | 3 | 0 |
| 20261227-r9 | 8 | 78.8 | 0 | 2 | 3 | 1 | 0 |
| 20261227-r10 | 7 | 70.1 | 2 | 1 | 1 | 0 | 1 |
| 20261227-r11 | 7 | 73.7 | 3 | 0 | 1 | 1 | 2 |
| 20261227-r12 | 5 | 71.3 | 0 | 1 | 0 | 2 | 2 |
| 20261227-r14 | 6 | 75.6 | 1 | 1 | 2 | 1 | 1 |
| 20261227-r15 | 5 | 62.0 | 1 | 0 | 0 | 0 | 1 |
| 20261227-r16 | 6 | 68.6 | 2 | 1 | 0 | 0 | 1 |
| 20261227-r17 | 8 | 61.6 | 0 | 2 | 0 | 3 | 1 |
| 20261227-r32 | 5 | 68.4 | 3 | 0 | 0 | 1 | 0 |
| 20261227-r33 | 7 | 69.5 | 1 | 1 | 2 | 2 | 0 |
| 20261227-r34 | 4 | 63.0 | 2 | 0 | 0 | 2 | 0 |
| 20261227-r35 | 5 | 74.8 | 1 | 1 | 1 | 1 | 0 |
| 20261227-r36 | 5 | 69.2 | 1 | 0 | 1 | 0 | 1 |
| 20261227-r37 | 5 | 64.6 | 2 | 0 | 1 | 0 | 0 |
| 20261227-r38 | 8 | 65.2 | 2 | 1 | 1 | 4 | 0 |
| 20261229-r61 | 8 | 61.6 | 3 | 3 | 1 | 0 | 0 |
| 20261229-r62 | 8 | 69.6 | 1 | 2 | 2 | 1 | 0 |
| 20261229-r63 | 8 | 71.3 | 1 | 0 | 1 | 3 | 0 |
| 20261229-r64 | 8 | 70.0 | 1 | 0 | 2 | 3 | 1 |
| 20261229-r65 | 6 | 55.5 | 2 | 0 | 0 | 3 | 0 |
| 20261229-r66 | 6 | 52.3 | 3 | 0 | 1 | 2 | 0 |
| 20261229-r67 | 7 | 73.2 | 2 | 0 | 2 | 1 | 0 |
| 20261229-r68 | 8 | 69.3 | 0 | 2 | 3 | 3 | 0 |
| 20261229-r69 | 7 | 63.8 | 2 | 2 | 1 | 0 | 0 |
| 20261229-r70 | 9 | 76.9 | 2 | 0 | 2 | 4 | 1 |
| 20261229-r71 | 9 | 73.5 | 0 | 0 | 4 | 2 | 3 |
| 20261229-r72 | 8 | 59.2 | 1 | 2 | 2 | 2 | 0 |
| 20261229-r73 | 8 | 74.1 | 2 | 1 | 0 | 5 | 0 |
| 20261229-r74 | 6 | 63.5 | 1 | 0 | 1 | 3 | 0 |
| 20261229-r75 | 8 | 60.4 | 1 | 0 | 2 | 1 | 0 |
| 20261229-r76 | 5 | 70.4 | 1 | 1 | 1 | 2 | 0 |
| 20261229-r77 | 6 | 63.9 | 3 | 1 | 0 | 0 | 0 |
| 20261229-r78 | 7 | 104.5 | 0 | 1 | 2 | 0 | 1 |
| 20261229-r81 | 6 | 60.1 | 1 | 0 | 1 | 3 | 1 |
| **All 38** | **257** | 104.5 | **50** | **29** | **46** | **62** | **20** |

## Left out, and why

A run that stopped is not read back, so it cannot count, and the judge's line `K2` is a FAIL for each of these five. What they hold was judged too: **no kind has a FAIL in any of them.**

| Run | Kills | Why |
|---|---|---|
| 20261227-r4 | 0 | `k2-001-up` ended before any kill: "admin frame must be one newline-terminated JSON object" from the claim step. The log shows that a write to the claim store timed out; the claim command hides that behind this message and does not try again. In r8 and r75 the same timeout hit the daemon, which did try again, and served |
| 20261227-r13 | 5 | The cloud machine ran out of memory and killed the FreeBSD VM. Since then each VM's translation buffer is limited |
| 20261227-r18, r19, r39 | 8, 2, 1 | The cloud machine was shut down while they ran |

Earlier trials with other builds, not the proof: r1 (`b4a1a5140`), ended by plan without a FAIL; r2 and r3 (`2c1f9430b`), stopped by hand. None of them hit a `rm` or `mv`, so the writers find their folders and files ready since `16385cf0f`. Their evidence is not here.

## What it does not show

- **Times.** Emulated VMs are many times slower, so the gaps of up to 104.5 s say nothing about f3 or the real pair. But each start took about 7 to 13 s longer than the one before, up to 99 s (r78), and the supervisor gives up at 120 s. Most of that was the test itself (found later on 2026-12-29): `until_true` of `restart-pair.sh` looked ten times a second and took three quarters of the VM's one CPU. That starts grow with the history is the product's, as in [r2](../20261226-restart-pair-r2/README.md);
- a power cut, two kills without a SIGHUP between them, `ln`, `rmdir`, `symlink`, and the other cases that the [sheet](../../Restart-pair.md#k2-kills-that-land-inside-a-call) names;
- a later build: start, recovery and supervisor have changed since `16385cf0f`;
- for `fsync`, whether a call that was hit had been carried out: nobody can tell.

**Before the key may be set** (task `8m5`), K1 (a pod on k3s), K3 (a long history) and K5 (the host) are still due, and some runs of K2 with the build that will have it.

## The evidence

`runs.tar.xz` holds the evidence of the 38 runs and of the five in the table of those left out: `mkdir /tmp/k2 && tar -xJf runs.tar.xz -C /tmp/k2`, then `restart_pair_total.py` with the counted runs gives `total.txt` again.
The files say "laptop" for the cloud machine. Addresses and UUIDs are replaced by names (`evidence_scrub.py`); the judge says the same of the raw and of the cleaned files.
The captures have hardware addresses and stay out of the repository.
