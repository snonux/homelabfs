# Review of mc5: restart after a kill of the storage daemon (design)

> **What:** independent exclusivity and durability review, report only, of
> `docs/design/Restart-after-kill.md` at `5e1263c2` (`origin/mc5-design`).
> **Sections:** verdict, blocking, non-blocking, the questions, the Linux client, what Rocky
> must prove, what I would leave out, how it was checked.

**Verdict: PASS for the design.** I found no way in which the restart, built with `fc5`, serves
a stage that another worker may write. N1-N4 must be settled in the text before the code they
concern: N2 and N3 before slice 1, N1 and N4 before slice 2.

Not reviewable: `fc5` and `wc5` are on no branch I can read. What rests on them is judged by
the description alone, and slice 2 needs a second look when `fc5` is there.

## BLOCKING

None.

## NON-BLOCKING

### N1 (before slice 2): the "left over" gap is not an instant, and it can cost an answered fsync

The design (l.169-171) speaks of the instant between a failed sync and the line in the pipe.
The gap is the **whole running sync**. A process that gets SIGKILL in `fdatasync` stays in the kernel until
the sync is over. If it fails, the error goes to a process that no longer runs, so no line can be
written. And a disk that takes long to fail is just when a person sends `kill -9`. The
supervisor does not see it as `hung` before 60 s in one operation plus up to four intervals,
so for up to about 100 s (`superviseOperation`, `superviseMissed`).

On a Linux page-cache file system the kernel has by then marked the error as seen and the lost
pages as clean (`file_check_and_advance_wb_err`, `errseq_sample`). I reproduced that here (kernel
6.18, ext4 without journal, loop device on a full tmpfs; the sync failed with ENOSPC):

```
old daemon: fdatasync failed: [Errno 28] No space left on device; killed before it tells
new daemon reads all of it: True
new daemon: fdatasync ok
after losing the page cache: 0 of 4194304 bytes are there
```

The probe is a stand-in, not HomelabFS: it writes and syncs one file and kills itself after the
failed call returned. `segment.NewWriter` does the same as its second half: it reads the tail,
then syncs the file (`writer.go`, `syncFile`). The new daemon would therefore accept frames that are
not on the disk, append to them and answer later `fsync` calls. A power cut then takes
the frames below those answers: **an answered fsync is lost**.

`docs/spec/Local-io.md` l.93-97 already names this: the contract assumes ZFS with
`failmode=wait`. There a failed write suspends the pool, the sync does not return, and SIGKILL
does not end the daemon: nothing answers, as today. So with that pool the gap is closed by the
contract, not by the design. But the design does not cite it, no other file under `docs`,
`deploy`, `tools/lab` or `internal` mentions `failmode`, and nothing checks it.

SIGHUP has the same gap today, but there a person decides. **Ask:** correct the paragraph; cite
the contract; and let the restart happen only if the volume is on ZFS (`statfs`), else IO. Whether
the pool has `failmode=wait` belongs in the operator's list for the key.

### N2 (before slice 1): the triggers for the line are incomplete, and named in two ways

Condition 3 (l.74) names five reasons, slice 1 (l.188-190) only three. Against the code:

| State only in memory | Where it is set | In the design |
|---|---|---|
| Blocked: failed append, sync, read-back, apply | `fsservice/service.go:645` | Yes |
| Blocked: authority check, completion | `service.go:350`, `:365` | "Blocked volume", but no test names them |
| Blocked: background checksum pass, journal prefix check | `background_pass.go:60`, `commit_tail.go:421`. These set `stopReason` and never call `setState` | The same. **A hook in `setState` or `block` misses them** |
| Blocked: SIGUSR1, front end not closed | `status.go:59` | Yes |
| **Claim refused at the first look** | `csihost` `withheld`, from `readopt` | **No.** Slice 1 says "withdraws the export"; here it was never granted |
| Record store failed | `csihost/backend.go:169` | Yes |
| Panic contained in the CSI part | `backend.go:148` | In condition 3, not in slice 1 |
| **The daemon got a SIGTERM of its own** | – | **No** (N3) |

The fifth row is the one for exclusivity. The daemon writes its ready line before its first look at the
claim. If that look gives IO, this daemon never served `s`. So the central argument (l.153: "no right
that its living daemon did not have") does not hold there. A wrong restart needs more: the mark could
not be written, the kill came before the next question of the supervisor (10 s), and the claim names `s`
again. That is unlikely, but it is the very case the pipe is for.

**Ask:** one list, by place in the code. For the claim the hook is `withheld`, where `lost` is set,
not `doubt`. For the volume it is one function that every one of the setters goes through. The
red test is a table over all setters, not "blocked volume".

Not reasons, and rightly absent: a lost listener (a restart is the cure), the duplicate cache
(the design covers it), SIGUSR2 (ignored under `nfs_csi`).

### N3 (before slice 1): SIGTERM and then SIGKILL looks like a kill from outside

The design says "Exit 0 or SIGTERM: somebody wanted it to end". But `kill PID`, then `kill -9 PID` when
it takes too long, ends with wait status 9. The supervisor did not send it, the daemon was ready and
not `hung`: all conditions hold, and it is restarted. The daemon obeys its own SIGTERM (the
service files' section says so), and its orderly end can take long. `timeout -k` does the same.

**Ask:** the daemon writes `{"no_restart":"told to end"}` as the first thing after a SIGTERM.

### N4 (before slice 2): out of memory

SIGKILL "says nothing bad about the daemon's own state" (l.26) is not true for the OOM killer: it takes
the process that uses most, so a leak in the daemon is a likely cause. The loop is excluded: one
restart, on disk, no clock. What is missing:

- **Memory is perhaps still short.** The dead daemon's memory is free again, but the recovery
  reads the whole journal. Nobody has measured its peak against that of serving. If it is higher,
  the restart fails, or the kernel takes a neighbour: another export's daemon, on a VM host the
  guest itself, or **this supervisor**, and then nobody answers without end (`Restart=no`).
- **Ask:** measure both peaks in slice 2; protect the supervisor in both service files
  (`OOMScoreAdjust`, `protect(1)`), which they do not do today. That is worth doing without mc5.
  On Linux a child inherits the value, so the daemon must be started with the normal one, or
  the kernel spares both and takes the neighbour.
- "Find out who killed it" in the log is right. Name the place to look on both systems.

### N5: 291 s is a sum, not a limit

The sum is right for its rows. But only its parts have limits. **Ask:** one deadline from the kill on,
kept by the supervisor, whatever step it is in. I would take 120 s until ready and serving, plus
the 70 s for the end. A restart that works takes seconds; one that needs minutes is
most likely one that will not work. The guest sees IO up to one connection attempt later.

`nfs_ready_timeout_ms` may be up to 24 h. Who has set it above 2 min has a volume that recovers
slowly, and "the smaller of" then ends a healthy recovery and gives IO after the full
wait. **Ask:** if the key is above the limit, IO at once with that reason.

### N6: the verdict "no" is forgotten by the next supervisor

`killed.json` keeps the verdict with its reason, but only "spent" is read again (l.139). If the
supervisor ends while it refuses, the next one starts the daemon and serves a volume that was
blocked for good. That is so today (Supervisor, "The supervisor is killed"), but now the
reason is on the disk. **Ask:** a new supervisor that finds a "no" refuses until SIGHUP. One more
`if`; it closes more than the restart opens.

### N7: smaller points

- **Not hung** should mean "the last question got a good answer and none is overdue". `hung` is
  set only after more than three missed intervals.
- Slice 1 writes `killed.json` with "would restart". Say that slice 2 must not read that as spent, or
  that it does.
- l.146 "A host shutdown sends SIGTERM first, so the daemon exits by itself": not if its end
  takes longer than the system waits. The supervisor dies in the same last round, so it is harmless.
- The evidence names the stage, so the records are read before it is written. That is a fifth
  look with a limit of 10 s, unless it is part of the checks.

## The questions

**Can it serve a volume that must not be served?** Not by any path I found, given `fc5`.

| Case | Judgement |
|---|---|
| The list of reasons in memory | Incomplete (N2, N3); the holes are narrow |
| The claim between look and restart | Safe. The daemon reads it again in `Readopt`, and that look decides. If it changes after that, the case is that of every serving daemon |
| A claim restored by the operator before the kill | Correct: not made worse. The living daemon served too |
| `wc5`, stages that are ending | Safe by the condition: only `staged`. `withheld` gives IO for every other state as well |
| Two supervisors | Safe. The second one never has the first one's pipe or child. When a daemon that is not its own ends, it refuses (`takeRecords`), and must go on doing so |
| A PID used again | No case. The supervisor waits for its own child, so the PID is not free before. The PID in `killed.json` must stay information only |
| Out of memory, loop | Loop excluded. Memory: N4 |

**Can an answered fsync be lost?** Not by the kill itself: the page cache survives, the recovery syncs
the open segment before it goes on, sealed segments were synced before their rename, and the write
verifier is random for each server (`nfsfront/server.go:175`), so the client sends again
what was not committed. After a failed sync: not on ZFS with `failmode=wait`, yes elsewhere (N1).

**Do 291 s of silence harm more than IO at once?** For a guest that writes: no. With IO the
pages are gone at once, and the export goes on answering IO until SIGHUP, so no pod recovers
sooner. For everything around it, yes, for that time:

| Who | Silence | IO at once |
|---|---|---|
| Probes, kubelet | Probes that touch the mount fail; the container is killed but stays while it waits for a page. The pod is `Terminating` until the export answers. Conclusion, not seen | Fails and ends quickly, then fails again on the same export |
| CSI calls | No host API in the gap, so the driver answers `UNAVAILABLE` and does not begin a umount (CSI.md, rule 2). Good | Umount works, pages lost |
| G8 | Counts from the first attempt, and only against an answering export, so the wait does not use up the 15 s. The new daemon has a new authority and `killed`, so the window opens | The same |
| Other volumes on the node | Own connections (`nfs_match_client` compares the port) and own daemons. They share the limit for dirty pages: a stalled writer can slow the others down. `sync` waits for all | Nothing |
| The guest shuts down | Its umount blocks until the export answers or gives IO, so at most this gap. Without end only if the daemon survives SIGKILL or the supervisor is gone, as today | Quick |

So the wait is right, but it should be short and have one limit (N5).

**Is "only SIGKILL" the right border?** Yes. It is the one end where the daemon had no part in the
decision, apart from N3 and N4. A panic must stay out: the loop is then likely, since the client
repeats the call that caused it.

**Is the first slice worth it?** As a gate that waits for real kills: no. Nothing is deployed, so
none will come. As a commit: yes, for the pipe and the table of verdicts, which hold the whole
argument. Do not hold slice 2 back for "real kills"; hold it back for `fc5`.

## The Linux client, against the source of v5.14

Read at git.kernel.org. Rocky's kernel has many changes to `sunrpc` and `nfs` on top.

| Claim | Result |
|---|---|
| JUKEBOX every 5 s without a limit, also `soft` | **Confirmed.** Neither function looks at the option. The synchronous wait can be killed |
| Nobody listens: `hard` without end, `soft` an error | **Confirmed** (`rpc_check_timeout`) |
| Reconnection: 3 s, doubling, limit unknown, about 60 s "with `timeo=600`" | **The limit is 60 s, but not because of `timeo`:** `max_reconnect_timeout` comes from the fixed `xs_tcp_default_timeout`. **For a refused connection I read no doubling:** the closed socket is dropped (`xs_tcp_shutdown`, `xs_reset_transport`), `xs_connect` then uses neither the delay nor the backoff, and what is left is the fixed 3 s in `call_connect_status`. The doubling is for a socket that still exists. So expect about 3 s after the daemon listens, 60 s at worst |
| IO for a WRITE drops the page; `fsync` or `close` reports it | **Confirmed** (`nfs_write_completion`, `nfs_mapping_set_error`). The next one to ask gets it: `close` does not see an error that an `fsync` has already reported |
| `fsync` cannot be killed while it waits | **Confirmed for the pages:** the wait for writeback in `__filemap_fdatawait_range` is uninterruptible. **Not for the COMMIT after it:** `wait_on_commit` is killable |
| Pages not committed are sent again after a restart | **Confirmed**, and the design should say so: `nfs_commit_release_pages` compares the verifier |
| Lost replies | EXCLUSIVE CREATE: confirmed in our code, its verifier is durable (`durability.go`). The rest is the usual NFSv3 limit |
| `umount` blocks, `generic_shutdown_super` | Not checked in the source |

## What a test on Rocky must prove

With the profile as deployed (`hard,timeo=600,retrans=2`):

1. The time from "listens again" to the first call, with the daemon away for 5, 30, 120 and 300 s: about
   3 s or up to 60 s. The table above is a reading, not a measurement.
2. A writer without `fsync` keeps every byte through a kill; one with `fsync` gets success, no error.
3. `umount` after a kill within 15 s (G8's open condition for `hard` on 5.14).
4. A pod whose liveness probe reads the mount, through a gap of the full limit: what kubelet
   does, and that the pod ends by itself afterwards.
5. A second volume on the node, written meanwhile: how much it slows down.
6. A guest that shuts down in the gap: that it ends, and when.

1-3 can run on any Linux first; 4-6 need the node. All on lab volumes only.

## What I would leave out

- Slice 1 as a waiting period of its own. Keep it as the first commit.
- The minute-by-minute error in the log after a restart that worked. The alarm pages already; one
  line at the kill is enough.
- PID and wait status as part of any decision. For a person to read, yes.
- Slice 3's own series, if the state of the supervisor can carry "spent". One rule is needed.
- Any widening: panics, a second restart, re-arming by time, several stages.

I would not leave out: the pipe, the evidence before the start, the look at the claim by the supervisor
(without it a hopeless restart costs the guest the whole wait), and re-arming only by SIGHUP.

## How it was checked

Read: the design; the supervisor, `csihost`, `fsservice`, `journal/segment` and `nfsfront` code named above;
CSI, CSI records, CSI supervisor, Local-io. Linux v5.14: `xprt.c`, `xprtsock.c`, `clnt.c`,
`nfs3proc.c`, `write.c`, `file.c`, `mm/filemap.c`, `lib/errseq.c`. One experiment (N1). No real NFS
mount, no lab host, no ZFS, no FreeBSD, and no code of the design, since there is none. The
kubelet and dirty-page rows are general knowledge, not checked.

**PASS**
