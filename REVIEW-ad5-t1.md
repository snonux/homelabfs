# Review: ad5 T1, the watch on etcd

Reviewed: `ad5-etcd-watch`, 4a8daa19, against 8853cefe. Report only; no code changed.
Tests: `review_ad5t1_test.go` and `review_ad5t1_linux_test.go` on `ad5-review-t1-tests`; the size of the reply on
`ad5-review-t1-tests-9d5`, a trial merge with `9d5-6c5b-45` (31445d08). A test named `...Limit` states how it is and turns red with the cure.

**Verdict: PASS with conditions.** The watch decides nothing, writes nothing and ends with the daemon. Three small conditions:
**C1** (reply size, for whichever of the two branches merges second), **C2** (a refused certificate is not told) and **C3** (`SAME` of an authority that is no longer installed).

## Conditions

**C1: with `refused_copies` the largest reply does not fit (tried).** The bound is 16384 bytes. A reply over it is refused whole, so the status is silent.

| Lag entries | Without either | With the watch | With the watch and `refused_copies` |
|---|---|---|---|
| 20 (now) | 15651 | 15955 | **17333** |
| 18 (cure of 9d5's G1) | 14683 | 14987 | 16365 |

This branch alone fits. With both, 18 entries leave 19 bytes. That is too little: a quote or a backslash in an error text takes two bytes in JSON, and my texts have none.
*Cure:* 17 entries or fewer (one entry is 484 bytes), and one test with **both** at their largest. `TestReviewAd5T1LargestReply` is that test; it is red now.
The merge of the two branches has one text conflict, in `internal/admin/lag.go`: keep both sides.

**C2: the log does not say that a certificate is refused (tried).** The spec says: "A refused certificate looks like `NO_ANSWER`; the log has the error."
The line has only `coordination unavailable: context deadline exceeded`, with a client certificate of another CA, with a server of another CA, with a name that does not resolve and with
nobody listening alike; also with the daemon's own 5 s (`RefusedCertificateIsTold`, red). The library's lines, which `Quiet` drops, are the likely place of the cause.
So an expired certificate reads as an etcd that is down. *Cure:* correct the sentence, or keep the last connection error and put it into the one line.
If it is kept, it can name an address (see "Log" below).

**C3: `SAME` can stand for an authority that is no longer installed (tried).** Etcd names the installed authority: `SAME`. Etcd goes away. Then another authority is installed here, or none is any more.
The status keeps `authority: SAME` for as long as etcd is away (`SameOfAnEarlierAuthorityLimit`). `state` says `NO_ANSWER` and `authority_read` is old, but nothing says that the *installed* side changed. That is
just the time of a takeover. *Cure:* a round that does not read etcd sets `authority` to `UNKNOWN` if the installed hash is not the one that was compared. `OTHER` and `NOT_INSTALLED` have the same fault and the same cure.

## Findings that do not block

**N1: another etcd behind the same endpoints is not noticed (tried).** An empty etcd with another cluster ID and a certificate of the same CA: `ANSWERS`, `NONE`. The change from `SAME` to `NONE` gives no log line at all, though the spec promises
one for each change and nothing in the product takes an activation away (`AnotherEtcdLimit`, `ActivationGoneLimit`). After `OTHER` the log even calms: "names no other authority any more". An etcd restored from an old backup looks as good as a current one (read).
*Advice:* a warning for `SAME` or `OTHER` to `NONE`; and the cluster ID of the answer, which every reply carries, compared with that of the answer before. At least a sentence under "Nobody may conclude".

**N2: the log can get two lines in a round, not one (tried).** "Answers again" and "names another authority" come together. With an etcd that changes with every round: 38880 lines in 25920 rounds (three days of 10 s rounds).
A real one is slower, since a failed round takes its timeouts. The case that lasts is two etcds behind two endpoints: they alternate `OTHER` and `NONE`, 40 lines in 40 rounds, so up to 8640 a day (`TwoEtcdsLimit`). Each line is short. The daemon's `faultLog` has a limit per hour; these lines go past it.

**N3: `ANSWERS` with etcd's alarms (tried).** With NOSPACE etcd refuses every write, with CORRUPT it distrusts its own data. The watch says `ANSWERS` in both. True for a read; one sentence: `ANSWERS` does not mean that etcd takes writes.

**N4: `UNREADABLE` keeps its client (read).** Only `NO_ANSWER` and `NO_QUORUM` open a new one. If the certificate's name has no rights and the file is replaced, the watch goes on with the old one until the connection breaks. After a reopen it is the other way round: the watch has the new
certificate and the promise floor's client still the old one. So `ANSWERS` says nothing of that client. A sentence is enough.

**N5: `replication-lag` answers earlier (tried).** With the key it no longer fails before an authority is installed. It says so in `stopped`, and `converged` is false. The commit says it; `Administration.md` ("a failing hook answers ...") does not. I found no script in the repository that waits for the error.

## Your questions

| Question | Answer |
|---|---|
| Does it change a decision? | No (read): only the log and `replication-lag` read it. The installed authority is read under the node's lock for a moment, without any I/O |
| Its own client, goroutine and bounds? | Yes: one goroutine, one call at a time, each ends by its timeout. It shares nothing with the promise floor's client. The author's test with three daemons that write passes under the race detector |
| A new way to fail a start? | Only if the certificate files break between two reads of the same start (read): the promise floor's client reads the same files just before |
| The end of the daemon during a call | Clean and quick, also during a handshake that nobody answers and after many reopened clients; nothing of the watch or the etcd client is left (`EndDuringAHandshake`) |
| Memory over days | Flat: 25920 rounds with a scripted etcd leave the heap as it was. The author's test covers real clients |
| Does it write, or need the right to? | No. With etcd's access control on and only a daemon's read rights it works, and after 50 rounds etcd's revision and its raft index are unmoved (`OnlyReads`). Without the right to the activations it says `UNREADABLE` |
| A member without quorum | Never `ANSWERS`, in 25 rounds against the last of three (`LoneMember`). The local read is used for `NO_QUORUM` only, and its content is dropped |
| One of three members hangs again and again | 90 of 90 rounds answer (`HangingMinority`) |
| A record of another volume or cluster, a later format, a foreign field | `UNREADABLE`, for the grant and the activation (`ForeignRecords`) |
| An old answer | `ANSWERS` can be as old as `checked`: at most the pause and one round of timeouts (35 s with 3 endpoints), unless the disk with the certificates hangs, which has no timeout (read). The spec says that a status can be old. See C3 for `SAME` |
| TLS material or endpoints in the log | None in the four cases of C2: no key, no path of a file, no address (`WhatTheLogShows`). A failed reopen can name the path of a certificate file, never its content (read) |

## What I ran

My 15 tests on the branch: 14 pass, `RefusedCertificateIsTold` is red until C2 is cured. On the trial merge `LargestReply` is red until C1 is cured. Six of mine and the author's
`TestEtcdWatchChangesNoWrite` also ran under the race detector.
`tools/quickset.py` on the tests branch (c7733c3f): everything passes except that one red test, so its RESULT is FAIL.
Not run: the full suite, the lab, FreeBSD, an etcd on other machines, real days. The cures of C2 and C3 were not tried; of C1 only 18 entries.
