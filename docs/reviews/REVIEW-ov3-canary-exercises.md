# Review: the canary exercises of `hfs-lab` (`ov3`)

> **What:** what an independent reviewer found in `internal/labrunner/canary` on 2027-01-01, and what was done. **When:** before you change that package, or wonder why a script is longer than it has to be.

Read at a first version, before any run on VMs. The reviewer did not write the code and ran none of it but single scripts.

| # | Finding | Now |
|---|---|---|
| 1 | `remove` ran without a deployment of its own run, and could send SIGTERM to the daemons of another run in the same directories | Needs a passed `deploy`. Before it stops or destroys anything it compares the configuration in the node's directory, and a file in the client's, with this run |
| 2 | The sealer's and the store's directory, refused once as somebody else's, was taken at the second call | It gets its name together with a file that names the run and the attempt |
| 3 | A tree of files that was half made when the client ran out of space counted as made, and the restore of the half passed | It gets its name once it is whole, and the client's list has to have each kind: a hard link, a symbolic link, a set-user-ID file, a sticky directory, a hole, set times |
| 4 | A client of A that had ended before the cut passed: nothing was confirmed to it too late | Each of its three kinds of call is confirmed right before the cut, and has a later one without an answer. Any foreign line, and a missing process, is a FAIL |
| 5 | "The owner went on running" was never looked at | It is asked, and the report says if it had ended |
| 6 | "A keeps copies" could be an old fact about A before the cut | The rule of the power-off for a whole copy, a new launch of A's daemon, and A is asked at the end |
| 7 | An end of a transfer that came too early left half a file under its final name; in the formation that costs the volume | The script knows the SHA-256 of what it reads. A record of the formation is never replaced |
| 8 | A pool that is not there passed as "the datasets are gone" | The pool has to answer, and a dataset that is not seen counts only if this step had written down that it would destroy it |
| 9 | A cut that was interrupted half way could not be finished | It goes on if all rules are its own |
| 10 | The same for a seal, a bundle and a restore | What an interrupted one left is removed first |
| 11 | `load` without a power-off could not be removed, as the writer held the mount | `remove` has it end first |
| 12 | A look at a mount whose server is dead may never return | `/proc/mounts` says what is mounted |
| 13 | A later PASS hid an earlier FAIL in the report | A line for each attempt |
| 14 | A second `restore` found the store with the package of the first | The package goes again |
| 15 | A role that the bundle lacks showed after the set was taken | It shows with the site |
| 16, 17, 32 | The runbook: the second site needs other guests; evidence with addresses and with files in clear; numbers and preparations | Written |
| 18 | The launch that is to be stopped was not compared | It has to be the one from before the cut |
| 19, 20 | The page promised a quiet until the approval, and an answer of A behind the filter | The page says what is done; the second is under "does not show" |
| 21, 22 | A process was known by its name alone | By the configuration in its arguments; the program has to have its usual name |
| 23 | More datasets stay than the page said | Named, and never mounted |
| 24, 25 | A writer that met an error was waited for, and one whose start was cut off never started | The first is a FAIL, the second starts |
| 26 to 31 | Leftovers, the sealer, files of a login, the operator's certificate, the plan at B, the manifest of the power-off | Looked at |
