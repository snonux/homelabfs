# Review: upgrade of three nodes, and the version check beside a takeover (m15), 2027-01-01

> **What:** the independent review of `--version-gate` on a volume that can be taken over, of the page for the operator and of the VM test, and what became of each finding.
> **Result of the first look:** not to be merged as it was. No loss of data was found. The check refused healthy disks. The code decides, and [Versioning](../spec/Versioning.md#the-gate-beside-a-takeover) says what it does now.

The reviewer had an own work tree, wrote four tests with three real daemons and a real etcd, and changed 15 lines of the code one by one: 10 changes were seen by no test.

| # | Finding | Now |
|---|---|---|
| 1 | Behind a trim of a volume with transactions no node starts with the flag: the mark of the trim's intent was in no list | The mark, five others and the mixed manifest are in the list. `TestEveryMarkIsKnown` reads the source for the next one. `TestReviewGateBehindATrim` |
| 2 | An empty frame that a start had set aside was refused, and so each later start; a cut or empty seal too | What is set aside may be empty or damaged, and a file that ends before its version is taken. `TestReviewGateBehindAPowerCut`, `TestCutEnds` |
| 3 | The record of a start that lost its power before its first byte was refused for ever | Taken by its name |
| 4 | Names: an unfinished mark of a fill, the note of the snapshot book in the journal root, a configuration with another name than `config.json`, a visible `.zfs` | All known now. `TestReviewGateStates` |
| 5 | An authority outside of the control directory was never looked at | It is, with the files beside it |
| 6 | The page: the key `all_origin_nfs_lab_restart` excludes the flag, `nfs-status` names no build there, and the audit log can bar the way back | Said there |
| 7 | The new reader had no tests of its own | `TestKeptVersions`, `TestKeptSeal`, `TestCutEnds` |
| 8 | Each file is read twice at a start, and a volume with more than 1,048,576 files was refused | The limit is gone here, as nothing is collected. The time was not measured on a large volume |

Found beside it: the check opened the keys that the configuration names, if they lie in the control directory. It skips them now, as the tools for a stopped journal do.

The same check was then forced onto every restart in 150 tests of restarts and takeovers, before the cures: 101 passed, 5 failed, and the others were skipped or did not run in the time given. Three failed for finding 1, one for a disk that the test damages on purpose, and one by a socket path that the run made too long.

## Second look

By reading only: to be merged, with conditions. All are met.

| # | Finding | Now |
|---|---|---|
| 1 | Too wide: a torn end that was set aside is read again for a takeover report, and one of a later major passed | Its major is looked at, as before. `TestCutEnds` |
| 2 | A mark with its version in the eighth byte passed in a later version if the file ended within 12 bytes | Looked at from 8 bytes on |
| 3 | A configuration given by a path with a link, and an unused `config.json`, were refused | Both known |
| 4 | Beside an authority elsewhere a key with a similar name was opened | Skipped |
| 5 | `TestEveryMarkIsKnown` does not see a higher version of a known mark | It does for marks with the version in the eighth byte, and says what it misses |
| 6 | Four sentences said more than the code does | Corrected |

## The way back, and with transactions

By reading only, of the page and the two tests that came later the same day (no product code). All are met.

| # | Finding | Now |
|---|---|---|
| 1 | With transactions B's daemon, which has the only other copy of A's last work, was ended before anybody knew that the file of A's disk is good | The command has to end with 0 and both copies to be the same first; if not, a takeover without `--cold` is the way out. What a disk that was set back leaves open is said |
| 2 | The fallback to an old build from before PR 178 needs the guests started again in step 5 too | Said at each place |
| 3 | `OLDER_BUILD` is refused only if the newer build leads | Said; the operator looks at it |
| 4 | A's daemon could start by itself at the next boot, the owner of the file was missing, and so was the bound while the third node is away | Said |
| 5 | The way back with transactions was told too shortly, and A's node is no full trial: C's has files that A's has not | It refers to the same steps; C's start is the second trial |
| 6 | Three sentences were false with transactions, also that there is a set to go back to | Corrected |
| 7 | The tests read the number of rounds at the new mount and did not compare it, and did not look for the line of the gate at each start | They do |
