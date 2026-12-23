# Review round 4 for bb5

> **What:** a short look at merge `beebb07` and commit `d9c8b82` on
> `bb5-merge`. **When:** before merging bb5. **Sections:** Result; Checks run;
> Blocking; Non-blocking; Answers; Verdict. Drop this file at merge.

No code was changed and no lab host was contacted.

## Result

Both commits are sound. N1 to N6 of round 3 are done. One new point (N1 below)
must be fixed before a daemon turns stream trimming on; today none does.

## Checks run

| Check | Result |
|---|---|
| B reads nothing for 45 s, transport timeout 30 s (my probe, real sockets, `-race`) | asks with a 300 ms limit return after 0.3 s; at 30 s the session ends, the ask without a limit returns, and later asks fail at once; A's carrier closes at once |
| A stops during the stall, one ask being sent and one waiting (my probe) | both return and the carrier is closed in under 1 ms |
| A record refused for lack of room, with and without a trim after it (my probe) | see N1 |
| My fault model on `d9c8b82`, 2,400 new seeds | no failure |
| `-race` tests of `snapshot/...`, `journal/...`, `normalnode`, `daemoncli`, `transport`, `placement/...`, `authz`, `sequencer`, `origin` | pass |
| The five conflicts of `beebb07`, compared with a fresh merge | both sides kept in each; kinds 12, 13, 20 and 23 encode, decode and pass the Authorizer separately |
| Trial merge of `d9c8b82` with today's `origin/main` | no conflict; not built |

**Not run:** the rest of the test suite, lint, freebsd, the doc checks, the lab.

## BLOCKING

None.

## NON-BLOCKING

- **N1. A record refused for lack of room can block the book until a restart.**
  `internal/normalnode/snapshot_partner.go:146` returns the frame together with
  `segment.ErrNoRoom`, so `internal/snapshot/book/book.go:265` puts it in doubt,
  although nothing was written. A failed write ends the stream, but this refusal
  does not. If `REQUESTED` is refused, admission is still open and the stream
  goes on. Once a trim has passed that position, the lookup answers
  `origin frame 2 is below the retained ones from 7` every time. From the next
  install on, no pair with this node opens a service until the node restarts. My probe shows
  this, and that a restart cures it; no record is lost. It needs a trim, and
  `daemoncli` does not configure retention yet.
  *Fix:* return no frame when the error is `ErrNoRoom`. The book then has no
  doubt, and `Records` can stay as strict as it is. The sentence about refused
  frames above `settleLocked` can then go.
- **N2. The message is wrong for that refusal.** It says that the record may be
  durable and that admission stays closed until a new epoch
  (`internal/snapshot/barrier/records.go:52`). After a refused `REQUESTED`
  nothing was written and admission is open; only further barriers fail. By
  reading.
- **N3. B stays silent when the same fault comes back.**
  `internal/daemoncli/snapshotserve.go:145` never clears the last reported
  cause. A fault that ends and returns days later is not logged again. Clear it
  after an answer without an error, as `reconcile` does. By reading.

## Answers

1. **The limit covers only the wait.** Nothing hangs when B stalls for minutes.
   - *Next ask:* it waits for its turn, but only as long as its caller allows.
     In the service that is 2 s for the driver and 300 ms for an admin call.
     The record exchange after an install has no limit of its own. It ends with
     the session, normally after 30 s, or with a shutdown or a new install, and
     is then tried again.
   - *Shutdown:* the node closes its sockets first, which ends the send. The
     carrier alone also ends it.
   - *Memory:* one ask per install is being sent; the others are callers that
     wait.
   - *Late asks:* an ask whose caller has left can still reach B. That is the
     late message of the earlier rounds: B checks a decision against the
     installed authority, and a stored record only adds what is true.
2. **N1 to N6 of round 3.** All done. N1 has the small gap in N3 above. N6 is
   the completeness check, now in `TestLifetimes`.
3. **The single-frame lookup.** For the frame in doubt it answers as before:
   - damaged: an error, and the doubt stays;
   - torn or empty last file, or another frame there: not written;
   - its file missing below the end of the stream: now an error. Before, it
     could count as not written.

   It no longer notices damage in *other* files of the stream. That is right
   here, because they do not change the answer. The next start still reads the
   whole stream and refuses a damaged one.
4. **No room taken as a failed write.** I agree for the barrier: stop and wait
   for a new epoch, which brings a new stream. It is safe, because no end is
   written or reported. The cost is that admission stays closed if the refused
   record is a `CUT` or an end. I do not agree for the book: a frame that was
   surely not written should not be in doubt (N1).

## Verdict

PASS.
