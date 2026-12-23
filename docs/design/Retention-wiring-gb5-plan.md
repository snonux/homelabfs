# Retention wiring in replication-serve: slice plan (task gb5)

W3 slice 3: "Not done" 2 of
[Checkpoints-W3-daemon-retention](../spec/Checkpoints-W3-daemon-retention.md).
One key, `all_origin_retention`, off by default. Without it `replication-serve`
builds exactly what it builds today. Written before the code; what was built,
and where it differs: [W3 daemon wiring](../spec/Checkpoints-W3-daemon-wiring.md).

## What stays refused, also with the key

Nothing may be deleted by a daemon until all of these are done. The key turns
on everything else and the admin observation names each reason:

- no lease holder: the survey and a real `RetentionLeaser` do not exist
  ([producer](../spec/Checkpoints-W3-producer.md), "Not done" 1);
- no checkpoint: the producer may not be wired before bb5's snapshot gate
  ("Not done" 2 there);
- task hc5 (limits with many journals, review ib5 round 5);
- A's denials do not reach the origin, and nothing sends a refused message
  again (W3 cleanup, "Not done" 6 and 8, of ib5 slice 2).

The retention loop itself is wired and tested with a lease holder that only
tests can supply (`serveOptions`, like `guard` and `capture`). The reserve
(`OriginSource.ReserveRelease`) starts with the loop, never without it: held
back room that no trim frees would only stop the stream earlier.

## Slices, in order

| # | Slice | What it proves |
|---|---|---|
| 1 | **One writer of the own stream.** One open rolling `OriginSource` per stream and lifetime, shared by every role over re-installs; one lock around every append; a role reads its next position from the source once it holds the lock. O≠A uses the same path. | An append by somebody else (receiver checkpoint, release frame) between two frames of a role gates nothing and leaves no gap, for A and for O≠A; today it gates. A released role still cannot write. A poisoned source is refused until the daemon restarts, also after a re-install. |
| 2 | **Streams of earlier lifetimes.** Found by directory, then opened. | Only an open stream is handed out, and the open syncs both directories (review 105-3, P2): a failed sync at each step hands out nothing, and what was handed out survives a crash. A foreign name, too many streams or one bad stream is refused by name. |
| 3 | **Transport.** One bulk connection per direction for frames; PROGRESS on control with the exact durable checkpoint; sessions between replicas that depend on neither. | Nothing waits on the carrier's worker (producer, "Not done" 7). A frame or PROGRESS of another session, launch or stream is refused. A gap ends the bulk connection, and the next one resumes at the durable checkpoint. |
| 4 | **Receiver and delivery loop per install.** Built for each installed authority, ended before the next. | Two and three daemons converge over loopback, also with frames of an earlier lifetime and after a restart in between; a failed sync in a copy ends only that copy; no checkpoint names a frame a crash can take back. |
| 5 | **Retention loop** for the current own stream, earlier own streams and copies, on one goroutine, only with a lease holder. | A crash and a failed sync at every step of a trim of each kind leaves streams that open and a next pass that finishes. A copy keeps the frame its own durable checkpoint names. Nothing goes before every replica has the release frame. |
| 6 | **Key, observation, documents.** | Key absent: same configuration, files, goroutines, connections and admin answers as before. Key without `all_origin_promises` or `all_origin_admin`: refused. Key alone: no file is ever unlinked, and the reasons are listed. |

## Decisions taken as defaults

- A hole has no message of its own: normal 3.0 has none, and adding a kind is
  not needed (Replication-protocol, D5). The receiver ends the connection, and
  the sender starts again at the checkpoint.
- PROGRESS goes to every READY session, not only to the stream's creator: the
  trim of a copy needs every replica's checkpoint of it.
- Only the creator sends its frames. A copy is held as evidence, not forwarded.
- An incarnation the node does not know yet is not guessed: delivery to that
  replica waits, and retention is blocked, until a session pins it.
- ib5 slice 2 changes `ReserveRelease` and adds `ExpectPeers` and
  `ExpectCopies`. Only the start of the loop calls the reserve, and there is one
  source per own stream, so both fit in at that one place.
