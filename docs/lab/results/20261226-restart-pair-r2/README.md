# One restart after a kill, on a local pair of VMs: runs r1 (FAIL) and r2 (PASS)

**Local pair, not f3.** 2026-12-26, task mc5, by the [run sheet](../../Restart-pair.md). FreeBSD 15.1-RELEASE-p8 with ZFS and Rocky with
kernel 5.14.0-741.22.1.el9_9 ran as two KVM guests on one laptop: `nfs-supervise` in a jail with `nfs_restart_after_kill` on, and Rocky's
kernel as NFS client, `hard,timeo=600,retrans=2`. The key is on in the runs' own files only and stays off by default.

| Run | Program and scripts | Verdict |
|---|---|---|
| r1 | commit `3c080296`, judged again by `4e04c803` | **FAIL**, by M1 alone |
| r2, complete | commit `051b3bb2` | **PASS**; M7 INCONCLUSIVE, as the sheet says it always is here |

## Why r1 is a FAIL

The script counted the gap of M1 in whole seconds and started the daemon up to a second early: nine of the twelve gaps lasted 4.1 to 299.7 s
where 5 to 300 were asked for. **The judge was not changed for it.** The script counts milliseconds since `051b3bb2`, with a test that is red on the old
one, and a reviewer looked at that commit while r2 ran. No fault of the product showed in r1: Rocky's first call came 0.8 to 2.6 s after each gap, and M2 to M6, M4a and M8 passed. Its
evidence is in `../20261226-restart-pair-r1`.

## r2

| Step | Verdict | Measured |
|---|---|---|
| M1 | PASS | after 5 s: 1.6, 1.6, 1.6 s; after 30 s: 0.7, 0.7, 0.7 s; after 120 s: 0.9, 0.8, 0.8 s; after 300 s: 0.6, 0.7, 1.4 s; pulse 82 records, slowest 300.9 s, close 0.0 s |
| M2 | PASS | gap 0.3 s; sync 243 records, slowest 3.0 s, close 0.0 s; plain 408 records, slowest 0.0 s, close 0.3 s |
| M3 | PASS | gap 2.6 s; names 427 records, slowest 3.1 s |
| M4 | PASS | 21 umounts, slowest 0.0 s; longest gap 5.3 s |
| M4a | PASS | EIO after 0.1 s |
| M5 | PASS | gap 6.1 s; IO 0.1 s after the second kill; EIO after 0.1 s |
| M6 | PASS | gap 69 s; gap 68 s; sync 1468 records, slowest 0.0 s, close 0.0 s; pulse 16 records, slowest 69.2 s, close 0.0 s; sync2 1450 records, slowest 0.1 s, close 0.0 s; flood 620 records, slowest 17.1 s, close 0.1 s |
| M7 | INCONCLUSIVE | nobody answered for 150 s; pulse 8 records, slowest 150.4 s, close 0.0 s |
| M8 | PASS | nobody answered for 150 s; Rocky booted again 150 s after it was asked to, after the gap |

"After 5 s: 1.6" means: nobody listened for 5 s, and Rocky's first call came 1.6 s after somebody did again. All that the writers had
synced was there afterwards, and nobody got an error before the time was over.

**The laptop was quiet (by hand):** its load, read every 10 s, was at most 1.9 on 8 cores in r2. Another pair of VMs ran beside it. In r1 it was at most 6.2, for a minute at the end of M1.

**By hand, in r2:** in M6 the last call and the `close` of every writer came at most 8 s after its gap (limit 60 s).

## What else the evidence says

By the [independent review](../../../reviews/20261226-mc5-pair-evidence.md), PASS with conditions:

- **No kill is shown to have hit a call that the server was working on.** At best one call of a run was under way. So M3 does not show
  what a repeated `OPEN` or `mkdir` gets on a real mount; a client of our own shows it (`TestRestartRepeatedCalls`).
- **A start got slower with the history:** 0.3 s in M2, 1.5 s in M3, 3 to 4.2 s from M4 on, 4.9 s in M5, r1 the same. Beyond 120 s every restart
  would end as IO.
- **Rocky's kernel says "blocked in I/O wait for more than 122 seconds"** with a trace of the waiting process (`rocky-kernel.txt`): once in each gap of 300 s, and in r1's M8 for
  both writers and for the `sync` of the shutdown. That is a notice. `kernel.hung_task_panic` was 0; with 1 the node would have stopped.
  There is no other fault in the kernel's log.

## What it does not show

- **M7**: what kubelet does with a pod whose mount waits. It needs a Rocky VM with k3s;
- f3: its disk, a pool that others use too, `vm-bhyve`, `pf`, a VNET jail; how long a gap is there. No limit of the steps depends on it;
- a power cut, a kill of the supervisor, a volume with a long history.

What is due before the key may be set is task `8m5`.

Addresses and UUIDs are replaced by names (`evidence_scrub.py`); the judge says the same of the cleaned files.
