# Review o55: the power-cut test on `hfs-test0`, before any run

Head `7e82a15`. Tried over the author's fakes and with made-up evidence; no lab host
was contacted. My scripts are `tools/lab/repro_o55_1.py` and
`internal/powercut/review_o55_test.go`; drop them and this file at merge.

## BLOCKING

**P1. The verdict can be PASS although a volume that was cut was never looked at.**
`internal/powercut/judge.go`, `round` (`if job.Left { continue }`). The `left` volume
of a round is opened by the next round's `start` job. The last round has no next one.
Its `left` volume has at least 60 acknowledged writes, loses its power like the
others, and is neither opened nor mentioned. If an acknowledged write is gone there,
the answer is still PASS. This is so in every run, not only in a rare case.

See it: `go test -v -run ReviewLastLeft ./internal/powercut` prints `left of round 12
has 500 acknowledgements and no result. all: PASS; 'left' named anywhere: false`.

Fix: after the last round, verify that volume too (no further cut needed). In the
judge, a `left` volume that no later round of the same run resumes is a hole, so
INCONCLUSIVE.

**P2. A start that is refused after a cut can end as PASS.** `write.go`, `start`, and
`record.go`, `line` (case `N`). The `start` job is the first opener of the `left`
volume. If that start fails, the writer sends `N start ERROR`. The recorder only notes
"point not reached"; the error goes into `acks.log`, not into `acks.json`, and the
judge never sees it. If the next start, after another cut, opens the volume, the case
passes. Section 4 says: "a volume does not open" is a FAIL, "one is enough".

See it: `-run ReviewRefusedStart`: `errors []` after `N start index.db: checksum
mismatch`, then `start: PASS`, `all: PASS`.

Fix: keep the error in `acks.json`. The judge says FAIL, except for half a frame,
which is counted as elsewhere.

**P3. A run that left Rocky down is not named if its folder is gone.**
`power-cut-window.sh`, `owing` (`[ -f "$d/state" ] || continue`). The same fault as W1
in 7b5.

1. The driver dies after Rocky's stop.
2. The evidence folder disappears from the checkout, for example by a branch switch
   after a commit, or by `git stash -u`.
3. A refusal lists no `OWES FINISH`, although `~/.hfs-power-cut-owes` still holds the
   path. `facts` of a new run is let through and does not name the old one.

An empty `state` (power cut) has the same effect, and with this branch's
`fence-window.sh` the run's own `finish` is then refused too: `this run had no window`,
Rocky down. With 7b5's `5a0e8696` that `finish` works; the listing stays silent.

Fix: take 7b5's `debt_of`, and let each noted folder that is gone or cannot be read
count as owing. `fence-window.sh owed` should know power-cut runs as well: today it
skips every run that is not called `fence-...` (by reading).

## The points asked

| Point | Answer |
|---|---|
| Only `hfs-test0` is cut | Yes. The name is fixed in the script. The cut goes by name (`vm poweroff -f hfs-test0`), never by PID, so a reused PID can hit nobody. Before it, PID, start, title and executable must all match; Rocky's PID, a wrong start and a mistyped `apply` are refused |
| Never beside Rocky, never force Rocky | Yes. Each start of the guest, also after a cut, first proves Rocky and all guests down. Rocky gets only `vm stop` |
| f2's sink, iormesh | Not contacted, only the existing look at iormesh |
| Failed resources kept | Yes. No dataset, volume or snapshot is destroyed. Only frame files with nothing but whole frames are removed, and only without a loss |
| Rocky comes back, or somebody is told | Yes after SIGTERM, SIGKILL plus `finish`, a guest that stays away, and a lost answer of the cut. Exception: P3 |
| Acknowledgements on the other machine | Yes, logged there before the writer is answered. **Not synced:** see Q1 |
| A run in which no cut hit anything | Cannot be PASS. The control without fsync must have lost frames, bhyve's PID and start must have changed, and the log must have gone silent because of the cut, in at least 8 rounds. A `kill` rehearsal is called blunt, as it should be |
| `--trim` | Opt-in in the driver, the plan and the judge. Evidence with a trim job always asks for the trim counts |

**A lost acknowledged write that was looked at is always FAIL**, also in a round that
counts for nothing else, and also behind half a frame or zeros, because the copy
without the tail must hold everything acknowledged. One that was *not* looked at is
INCONCLUSIVE and named, except for P1.

**The exception for zeros is right and hides nothing in the lab.** It exists only in
the ext4 test. There it applies only if the copy without the zeros holds every
acknowledged write; a loss keeps its own outcome. In the lab the same end is a FAIL
that names the zeros. But it is a fault of ours that is excused, not one of ext4: a
volume with nothing lost does not start after a power cut. The doc should say that,
with 9c5 as its task, for anybody who puts a volume on ext4.

**Space.** f3's pool is not in danger: about 340 GB were free in the recorded runs, and
`hfs-test0` has its own quota of 40 GiB. The quota is the limit that counts. The
streams may write up to 13 x 128 MiB a round, about 20 GiB in 12 rounds, and `j0`
writes about 12 GiB. The snapshots every 10 minutes keep what was written over. So the
check for 20 GiB can pass and the quota still run full. Then the guest's disk gives
errors: a false FAIL, or a guest that does not stop, and Rocky stays down. See Q2.

**Replication to f2** goes on during the run, and the plan does not say so. It sends
up to those 30 GiB, and both sides keep them for up to 14 days. It also disturbs the
times of `j0` and `bench`. Most important: Rocky is not started while a transfer runs.
`finish` waits 10 minutes, then stops with Rocky down (tried: `STOP: replication
busy`, `Rocky on f3 now: stopped`). That is told, but likely after `j0`.

## NON-BLOCKING

- Q1. Section 3.1 says "writes and syncs its log, and only then answers". The code says
  "The log is not synced: this machine keeps its power"; only `acks.json` is synced, at
  the end. No false PASS follows: if the workstation dies, `acks.json` is missing and the
  round is INCONCLUSIVE. Sync each line, or correct the text.
- Q2. Ask for 35 GiB in `facts`, and read the free space again before each case.
- Q3. Say in sections 2 and 6 what replication does, and that `finish` is repeated when
  the transfer is done. Look at f2's free space by hand before the run.
- Q4. If the answer to the cut is lost, the guest was cut but the recorder is killed
  before it writes `acks.json`: a real cut stays unexamined (INCONCLUSIVE). Read the
  guest's state once more before giving up.
- Q5. Rebase on 7b5 when it has passed. I ran `test_power_cut.py` with the
  `fence-window.sh` of `5a0e8696`: 13 tests, OK. This driver's own argument parser does
  not know `--close-by-hand`.

Open by the author's own word, and right to be open: `ktrace` on bhyve, the name of the
sync call, `iostat`'s columns, and `full` before gc5.

## Checks

| Check | Result |
|---|---|
| `test_power_cut.py` | 13 tests, OK |
| `go test ./internal/powercut`, `go vet` | OK |
| ext4 loop and tmpfs rehearsals (root) | read, not run |

## Verdict

P1 to P3 are small and none can hurt another VM. The cut itself is well guarded.

**BLOCKED**
