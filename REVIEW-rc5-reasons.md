# Review: the judge hears how the daemon took its kept store (rc5, `717a83d0`)

> **What:** independent review of branch `rc5-daemon-reasons` against `15e5d582`: `internal/powercut/daemon.go` and section 4 of
> `docs/lab/Power-cut-trim-window.md`. **When:** before the merge, and before the next power-cut window with `--daemon`.
> **Sections:** verdict and conditions; findings; the six questions; what was run; what is not shown.

## Verdict: PASS with conditions

No way was found by which a line from before the cut, or words that only look like the line, make a volume "reused". A rebuild
that the daemon tells is never a PASS. What is wrong is the other side: **a daemon that tells nothing can still end in PASS.**
Nothing gets worse by the merge, as before it nobody asked at all.

| | Condition | Due |
|---|---|---|
| C1 | The sheet's sentence on "0 of 6" is corrected (F3) | merge |
| C2 | A silent start is INCONCLUSIVE, for the case and for `all`, in every round (F1) | the next window or VM run with `--daemon` |
| C3 | The verdict says how many daemon volumes were reused, and twelve empty answers are not twelve good ones (F2) | the next window or VM run with `--daemon` |
| C4 | r6 stays without this answer. Its 12 `daemon.log` are read by hand, or a window with this tool and the canary's build takes its place | the key `trim` on a canary volume |

## Findings

**F1 (medium). Four silent rounds of twelve are a PASS.** `notInside` (`undo.go:134`) takes `Unmeasured` of a daemon as a known
reason for "no sample", like a journal that still has its beginning. Shown: 1 and 4 silent rounds PASS, for `daemon` and for
`all`; 5 are INCONCLUSIVE, and only because 7 samples are too few.

- **It is not right for this run.** The other "no sample" reasons are what a cut may do. Silence is not: every start that comes
  to its store logs the line, and no cut lies between that start and the look at its log. So silence means that the line
  has a new form, that the log was not written, or that the daemon did something unknown. Each is a fault of the measurement.
- **The general rule says so already:** `Power-cut-verdict.md`, "A count or a measurement that is missing is INCONCLUSIVE too".
- **What stands against a real loss:** the volume is still compared with the script, and a trimmed volume cannot be rebuilt; it
  starts from its kept store or not at all. So silence hides no lost data. It hides whether the tool works.
- **"Each named" does not hold.** In a round that does not count, and for a daemon that half a frame kept from running at the cut,
  the silence appears nowhere: `addVolume` returns, or `notInside` answers, before it looks at `Unmeasured`.

**The smallest change** is in `started` (`judge.go`), which sees every kept volume, sample or not:

```go
if strings.Contains(r.Unmeasured, silentStart) {
	text := at + ": " + r.Unmeasured
	t.findings, j.findings = append(t.findings, text), append(j.findings, text)
}
```

Tried here, not pushed: r6's verdict stays the same byte for byte, and in the package only tests that hold today's rule fail
(`TestDaemonSaysThatItReused`, `TestWhatTheStartsSaidIsJudged`, two of this review; a third failure was F4). `finding()` is not
used, as it would count a "rebuild that is not explained". `known = false` in `notInside` alone is too little: `daemon` would still
say PASS, which is the line that the sheet asks for, and the rounds above stay unnamed. Section 4 of the sheet changes with it.

**F2 (medium). The judge cannot tell "both reused" from "nobody asked".** A daemon's job has `Reuse: false`, so the judge never
looks at `Reused` for it. `reused: false`, no reason, nothing unmeasured is what r6 has 12 times. This tool cannot write
that, but the judge takes it without a word: PASS, 12 samples. So a guest binary from before this branch, or a later change
that no longer fills the field, passes as r6 did. Smallest change: for a daemon volume that is a sample, count `Reused` and say "N of M
daemon volumes went on from their kept store", with a finding if `Reused` is false and no reason is given. r6 then needs an
exception by name, as r2 to r4 have (`oldRuns`), or it becomes INCONCLUSIVE. The exception is better: its review shows the reuse another way.

**F3 (low, text). "0 of 6 starts rebuilt" still says nothing, and the sheet now gives a wrong cause.** Section 9 says that it says
nothing because "the tool of that run did not fill `reused`". The number comes from the writer's `Miss` lines without an error, which a daemon job
never writes. With this branch it is the same: twelve volumes that all rebuilt still give "0 of 6 starts rebuilt" beside
twelve findings. Correct the sentence, and leave the line out for the daemon when C3 is done.

**F4 (low, a test that depends on the machine; older than this branch).** `tornDaemon` assumes that the kill comes behind the
frame that releases the file. If it comes before, the bytes it cuts are those of the acknowledged command, and it reports "lost".
Seen in 2 of 5 runs with another number of commands, both on a machine under load. Its own use in
`TestDaemonJobSaysWhatItSaw` did not fail in 60 runs of `main` under load. The cure is to give `verifyDaemon` the number without that
command (`torn1` in the review's tests).

**F5 (low). A merged block can go unsaid.** If the cut falls into a start that has committed its redo, the next start says
`redo_unverified=0 last_redo_unverified=N`. The pattern reads the second number and drops it. It lowers no verdict, and the volume jobs do
the same. For 2 cuts in a start and more it is worth a note.

## The six questions

| | Question | Answer |
|---|---|---|
| 1 | The boundary between the starts | **Holds.** The start line cut at each of its bytes, then the rest, another line, a new start: only what the new start itself wrote counts. The whole way too: a log that ends inside a good line, then a silent daemon: unmeasured. Two processes cannot mix: the writer and its daemon died with the machine, each start is waited for until its output has ended, and `volume-repair-tail` does not write there. A log that became shorter says nothing. **Limit:** a log that is replaced, between the two looks, by a longer one with an older line speaks for the start. Nothing in the window does that |
| 2 | `startLine` | **Holds.** The daemon's own format, taken from its source, with 14 refusals (quotes, line ends, bytes that are no text, the line itself) and long lists of records: each read back whole. 16 forms of words that contain the line, as a volume's name or an error: none taken. `reuse.go` is the same in `8853cefe` and today, and the real daemons of both were run: every line read. An error text with the whole line on a line of its own makes two, which is silence |
| 3 | The retry after `volume-repair-tail` | **Nothing is lost.** Half a frame is found before the start looks at its store, so the first attempt has no line. If half a frame appears only at the second start, after a clean stop, the retry does overwrite what the first attempt noted (`reused: true`). It does not matter: the store names the frame that went, so the next start is refused and the volume is a FAIL. If it did open, it would stand about 20 commands too far, which is a FAIL as well |
| 4 | Silence | **Not right**, F1 |
| 5 | The starts before the cut | **They hide nothing that decides.** Behind `daemon.starts` the volume is trimmed: each start goes on from its store or fails, and a failure is a FAIL already. In a rehearsed round the first start, of an empty volume, says `reused=false`, and all later ones `true`. Not told are the blocks merged under the recorder (F5). To judge them would be wrong: the cut may take their lines |
| 6 | r6 before and after | **The same, byte for byte**, as `judge-r6.txt`, from the judges of `8853cefe`, `main` and this branch. `judge.go` is not changed, so it has to be. It says nothing about the new fields, which r6 does not have |

Also looked at: a rebuild that the daemon names cannot be excused (`Block.Error` is set, so neither `harmless` nor `fault`), also not in a round
that does not count; an endless log is not read past 16 MiB; if the log cannot be written, the daemon's error output breaks and the start fails.

## What was run

Tests: branch `rc5-review-reasons-tests`, `internal/powercut/review_reasons_test.go`. Those named `Open` hold today's behaviour in F1 and F2; who cures
it changes them.

| What | Result |
|---|---|
| The review's tests, and with `HFS_REASONS_DAEMON` the real daemons of `8853cefe` and of `717a83d0`, each trimmed, killed, verified, cut inside a frame and verified again (4 runs each, 3 with `-race` in the tool) | PASS |
| The tests that start processes, with `-race`, beside 4 busy loops: 209 to 216 runs each | no race; 1 failure, of the harness: `useStandIn` looks for a free port and gives it back, and another of 8 processes took it ("address already in use"). The tool said `refused`, as it must |
| The tests as a user that is not root | PASS, 3 runs; a first one met F4, and `torn1` replaces that helper since |
| `tools/quickset.py origin/main` | PASS, 388 s with an empty build cache; one skip, the real daemon above |
| `internal/powercut` and `cmd/hfs-powercut`, the only packages that use the changed one, without `-race` | PASS, 219 s and under 1 s |
| All `TestWho...` (7 packages) | PASS |
| golangci-lint 2.15.0 with all findings | 0 issues |

## What is not shown

- Nothing ran on FreeBSD, on ZFS or on a lab host, and there was no power cut: the cuts here are kills and bytes taken off.
- That a real daemon logs a refusal of a trimmed volume in this form was not run; the format is one, and the author's stand-in shows it.
- The 12 logs of r6 were not seen. They lie in the guest.
- btrfs: no tools for it here. These are tests of the package, not of a script.
