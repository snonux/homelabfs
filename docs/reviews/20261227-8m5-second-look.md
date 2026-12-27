# Second look: 8m5, K2, kills that land inside a call, and its total over several runs

Reviewed: `git diff origin/main...589e9fa8c` (tools and documents only, no Go). First review:
[20261226-8m5-kill-inside.md](20261226-8m5-kill-inside.md), on ff6c6e8e. Tests of this one:
`tools/lab/test_review_8m5_2.py`, 16: 10 attacks that failed, 6 that show findings as `expectedFailure`.

## Verdict: PASS with conditions

Runs on the pair may go on. **Keep the captures in the FreeBSD VM** until D1 is cured and the runs have been judged again.
The key stays off. No PASS of `restart_pair_total.py` may be used before D1 to D3 are done.

| | What is wrong | Input that shows it | Due |
|---|---|---|---|
| D1 | A call that waited behind another counts as inside and as carried out, also if the one ahead of it was **not** carried out. The server works on a connection in order, so that cannot be: the "no such file" then means that the file was lost. This is a wrong PASS | One connection, no answers: `MKDIR`, then `REMOVE`. After the kill `MKDIR` gets 0 and `REMOVE` gets 2. At 40 kills: `rm` PASS, 40 of 20 inside, 40 carried out | before a verdict of K2 counts |
| D2 | A run whose `end` failed is a PASS in the total. The sheet and the tool say that a run that stopped is a FAIL | `end-freebsd` ends with 1, "something is left in the jail": the driver says `RESULT STOP` and 1, the total says PASS and 0 | before the total is used |
| D3 | The total does not say which runs it added up. So nobody sees in its table that one was left out | `r1` and `r3` are named, `r2` was a FAIL: the table says "2 runs, 80 kills" and PASS | before the total is used |
| D4 | Two sentences of the sheet contradict its new section | "which is why 40 are enough"; "Run it once more, with a new name; the kinds that were shown stay shown" | with the merge |

The sheet says that K2 cannot show a file that was lost before its own `rm`. In D1 the evidence does show it, and nobody looks.
**Cures.** D1: in order of time, a call of `begun` or `behind` with `yes` or `half` after one with `no` is a contradiction, and a FAIL of its kind. The lines in `*.calls`
have what this needs; only the reader also sees calls of other kinds ahead. The played pair of the author's tests makes such evidence itself (`carried=('excl', 'mv')` with `rm` ahead) and needs another order.
D2: want `end-freebsd freebsd 0` as the last line of `turns.txt`. D3: print the names of all runs, and name those of the same commit that lie beside them and were not given.
D4: 40 kills are enough for "under a kind", not for 20 inside; a later FAIL takes back what a run had shown.

## Question 1: the first review's conditions

- **C1 is met** by 53dc0cd5b, except for D1, which is in the exception that its cure made. Only the oldest unanswered call of a connection is `begun`,
  whatever its procedure or program, and `fsync` counts nothing else. `serveConn` on this commit still reads one call after the other. Two connections, and a queue behind a call of either result, are counted right (tests).
- **C2 is met.** After a start of 60 s no more kills, a verdict for those before, `down` for an export that refuses. A short run without a slow start is a FAIL, also in the total (test).
- **C3 is met.** (a) A call of an earlier connection does not count, also not if it comes again only after the kill (test). (b) The FIN's or RST's number shows a missing last answer. (c) Folders do not count.
  One rest: the first file of each `mv` writer has a name like that of a round (`mv-1-000000`), so it counts as a kill under `O_EXCL`, though the sheet says that first files do not. It cannot make a PASS, since that needs a call inside.
- **C4 is met.** The writer goes on, and only `O_EXCL` is a FAIL.
- **The small remarks are met:** "later" is `unknown` and is counted in the table; the lost `CREATE` before an `rm`, Ctrl-C and the copy of the run's folder are in the text. If the driver is gone, `tcpdump` ends with its turn (test).
- **The tests were not weakened.** Against f298ff2d2 only the seven `expectedFailure`, their import and the heading changed; no assertion did. All 14 pass.
  In the author's own tests one expectation was turned round, "a run that stopped has only the line of K2", because C2 asks for that.

## Question 2: the total, and the merge

- **What does not get a PASS** (tests): a run named twice, also as its `--read-again` copy; one that stopped before its first turn or in the middle; a missing, empty or cut file of one kill, or one without its repeated calls;
  the lines of the first reader; a run cut short. Scrubbing the evidence changes nothing.
- **One build:** the commit covers the tools and the reader as well, since the driver wants a clean checkout of it.
- **The merge loses nothing of main's rules.** Main is an ancestor. Its text on `O_EXCL` in `Restart-after-kill.md`, `CSI-supervisor.md` and `NFS3-result.md` stands, and the sheet agrees. Main's stricter check of Rocky's host name is kept, with its test.

## Small, no condition

1. The same evidence under an edited run name counts twice (test). Nobody gets there by accident; to refuse two runs with the same time of a kill is one line.
2. "Exists" for `O_EXCL` is still explained as "its verifier not" stored, in the judge's words and in the sheet. On today's server that cannot be the reason: the FAIL is right, but its text would send the reader to a gap that is closed.
3. A call that came 1 microsecond before the reading of the time counts as begun. The signal follows the reading a little later, so it is mostly true. For `fsync`, where nothing else tells, look at the times in the `AGAIN` lines, or ask for some milliseconds.
4. The total wants 20 kills inside and one call that had been carried out. 20 and 1 is a PASS by the sheet, but says little about what a repeated call gets: the report should give both numbers.
5. The branch had a link from `CSI-supervisor.md` to the K2 section; the merge dropped it with the old sentence. `TODO.md` still says that K2 waits for the merge of `mc5-kill-inside`.

## What ran

Only `test_review_8m5_2.py`, `test_review_8m5.py`, `test_restart_pair_total.py` and the documentation checks. No VM, no Go, no whole suite. No host was contacted.
What the real pair shows was not looked at: this judges the judge.

## The cures

Looked at: b4a1a5140 against 8bde1ce03. **PASS with one condition, E1.** Tests: class `Cures` in `tools/lab/test_review_8m5_2.py`, 10: 5 attacks that failed, 5 `expectedFailure`.

- **D1: the case that I named is met, its neighbour is open (E1).** "Carried out" behind one that was not is now a FAIL of its kind, and only of that (test). Calls of the same time, as in one segment, keep the order of the wire.
  A `LOST` call ahead makes all of K2 a FAIL. With several connections the order is mixed: that can only give a FAIL too many, and Rocky has one.
- **D2 is met.** The last turn must be `end-freebsd freebsd 0`.
- **D3 is met.** The table has the names, and those of the same build beside them that were not given. The exit status stays 0, so the report must say why one was left out, as the sheet asks.
- **D4 is met.** Both sentences are right now.
- **The end of the connection for `O_EXCL`, instead of the time read before SIGKILL: right.** Only the killed server can have made such a file: the new one starts after the old one's connection is gone. If no end is seen, the
  old rule holds and K2 is a FAIL anyway. A file of the new server stays "not carried out" (test).
- **The change of my test `d3` is fair:** it asks for the same names. The other assertions are as they were.

**E1. "No such file" for a `rm` or `mv` that waited behind another call proves nothing, unless a call behind it is proved.** `out_of_order()` acts only if the one ahead is a "no". It is silent if that is a `WRITE` ("unknown", and the slowest call, so the likeliest), a `GETATTR` or
`LOOKUP` (no line at all), or a call that was carried out, whose answer the kill cut off. In each case the server may never have had the `rm`, and its file was lost.
Input: `WRITE`, then `REMOVE`, no answers; after the kill 0 and 2. At 40 kills: `rm` PASS, 40 inside, 40 carried out (test). My first report was wrong here: it said that the lines of `*.calls` have all that is needed, and one of my tests wanted such a `rm` to count. That test is changed.
Cure: count `rm` and `mv` only if `begun`; do not make the others a FAIL, but say in the table how many there were. `mkdir` and `O_EXCL` may go on counting from behind: no name is used twice, so only the server can have made it (test).
It should cost next to nothing, since an answer that was written and not sent is rare. The played pair of the tests needs `rm` and `mv` as the oldest call. **Due before a verdict of K2 counts.** The runs may go on, as `*.calls` has `begun` and `behind`: no capture has to be read again for it.
**Keep the captures all the same:** evidence of the reader before b4a1a5140 can give a false contradiction for a file made just after the reading; `--read-again` cures that.

Small, no condition: evidence beside the named runs that cannot be read, such as a stopped run with a `load.txt` that ends inside a word, is passed over without a word (test); name it. Two copies of which one is cut short are not
seen as the same run, since only equal lists of kills are refused; that takes an edit by hand. Remark 5 is open: the link in `CSI-supervisor.md` and the entry in `TODO.md`. `tools/cloud/vm.sh` was read only.
What ran: the four small modules of K2 (`test_restart_pair_inside.py`, `test_restart_pair_total.py` and both reviews'), and the documentation checks.
