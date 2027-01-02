# Review: one node away, and several volumes (mv3), 2027-01-01

> **What:** the independent review of `hfs-lab node-down` and `node-up` and of manifests with several volumes (commit `ad0363960`), and what became of each finding.
> **Result of the first look:** no path that loses a confirmed write; nine findings, two of them serious. The code decides, and [the page](../One-node-away.md) says what it does now.

The reviewer had an own work tree, wrote nine tests against the fake cluster, and changed single lines of the code: seven changes were seen by no test. A search of the author over 126 such changes found five more.

| # | Finding | Now |
|---|---|---|
| 1 | What stands against the third node, as a mark on its disk or a base that is not there, was not looked for. It would have shown in the takeover, with the daemon stopped and the volume closed, and no way back | Its status is judged like that of the others, and both nodes that stay are asked for a plan, before the first effect and right before the first stop. `TestNoNodeGoesIfTheThirdCannotTakeItsPart` |
| 2 | The guest of the third node was stopped although another node had gone away behind the stop of its daemon | The two others have to run and serve right before that stop, and *unknown* is not enough. `TestNoGuestStopsWhileAnotherNodeIsAway` |
| 3 | A daemon that ended late, by a stop of an earlier call, with a client back in between: the run never went on | It goes on to the takeover, as not clean. `TestAStopThatComesLate` |
| 4 | `NODE_WHOLE` although the new partner was ill, as it was still judged as the third node; and nobody asked whether the node that came back could have a part in the next takeover | Judged by the role of now, and a plan at that node. `TestTheClusterIsNotWholeWithAnIllNode` |
| 5 | A second volume that could not go held the first one, stopped already | All volumes are looked at once more before the first stop. `TestNoVolumeStopsIfAnotherCannotFollow` |
| 6 | The daemon was stopped with no time left for its takeover | The time is asked for before the first effect and before the first stop, and a manifest with too few `seconds` is refused. `TestNoStopWithoutTheTimeForTheTakeover` |
| 7 | `drained` promised more than it holds while other clients write | Said as it is, on the page and in the code |
| 8 | The page did not say that the guest that came back needs the inventory and the enrolment before the next takeover | Under "The next node" |
| 9 | A power-off that the build before began could not be read, with a strange error | Refused by the version of its state, and the error says what to do |

For the changes that no test saw there is `TestWhereItEnds`, `TestTheReportIsOfAllVolumes`, and more lines in the tables.

**Found by the first run in VMs, and by no test or reader:** behind a takeover the third node was refused as if there had been none. The harness went by the manifest version, and a takeover of this kind raises only the epoch. `takeover-plan` now says it itself (`found.taken_over`).

## Second look

At `3f7047adf`: no new path that loses a confirmed write. What was missing:

| # | Finding | Now |
|---|---|---|
| 1 | Once a stop was asked for, the looks of rows 1 and 6 were not taken again, also if that stop never reached the node | Only a daemon that is known to be down is not looked at. `TestAStopThatNeverCame` |
| 2 | A third node that came back about ten times under one authority has more journals than its status shows, and was then refused for good | What is left out holds only if something that is shown is not `CURRENT`, as that comes first. `TestAThirdNodeWithManyJournals` |
| 3 | Three sentences of the page | Corrected |

Six more changes of single lines that no test saw have one now.

**Found by the second run in VMs:** one plan had not read every frame in its time, and the harness ended with `WAITING`, before anything was stopped. It asks again now (`TestAPlanThatNeedsASecondLook`). And the file that a person writes for the first question of an attempt, with `stop false`, serves for the stop too
if it names the same launch. So the harness ends the call at any file for the launch of a guest that has to run on, and the runbook has a person compare each one (`TestNoApprovalForAGuestThatStays`).

**Found by the first run with two volumes:** the harness was ended behind its second takeover and started again while the broker, for the first one, stopped the guest. Nobody answered there for some seconds, and the call ended with `WAITING` at once. It was safe, as the same call again goes on. Now it
asks again for as long as a guest may take to end (`TestTheGuestIsOnItsWayDown`).
