// Package survey turns what the admitted nodes have on their disks into sealed reports
// and hands these to selection.Select (task ad5, slice T4; docs/spec/Takeover, steps S1,
// S4, S5, L1 and L2). It is pure: whoever reads the disks passes the bytes in.
//
// Seal makes the report of one node: one OriginCloseReport for each of its old lifetimes,
// and what those records have no room for: the exact frame at each number of its own
// journals, and everything that its disk says of any journal. Decide joins the reports.
//
//   - A report that is not there is never an empty one: the closure waits. So it does for
//     a report under another promise, for one of a new launch whose old lifetime is not
//     positively excluded, and for a disk that was not read whole.
//   - A disk with a mark that an own journal lost or may have lost something gives reports
//     in state UNKNOWN. They prove nothing, but their frames still count as evidence.
//   - A frame that its creator may have sent from memory, such as a grant, is no
//     statement that it was ever on a disk (memoryKind). Every other name of a frame is.
//
// Decisions taken here (2026-12-24, under the owner's delegation; the owner may override):
//
//   - The reader of the disk lists the node's lifetimes, from the starts that its control
//     directory records. A disk without any is an error, not an empty node.
//   - The frontier has a basis only if both the sequencer's and the partner's node
//     reported, or by the rule for a lost sequencer (LostSequencer). Grants come from every disk, as A may have lost with its memory a grant
//     that an origin already chose.
//   - A journal that does not begin at frame 1 gives no source coverage, so a slot that
//     needs it waits. A checkpoint as the base of a survey is not built.
//   - A choice by the next launch of a node that came back counts only by the sequencer's seal
//     of the earlier one (Input.Adoptions). The seal is read from any admitted disk.
//   - Launches of one node may follow each other in one journal, each behind its LifetimeReport about the one before it. A
//     journal in which they are in another order is one that was not read (writers).
//   - What is on a disk but in no journal frame (closure checkpoints, what a receiver once
//     confirmed, released slots) comes in as Disk.Statements and Disk.Selected.
//
// Nothing here is called by a daemon.
package survey
