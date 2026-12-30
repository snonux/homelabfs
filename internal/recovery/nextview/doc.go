// Package nextview makes what the next authority of a volume begins with from what was
// selected of the one before (task ad5, slice T7; docs/spec/Takeover/18-building-the-controller.md,
// "The view of a successor"): the files, the ledger of all IDs and objects, the receipt floor
// and the answers of earlier calls. It reads no disk and asks no node: whoever calls it has the
// survey of the sealed disks, the exact grants and, if there is one, a verified checkpoint.
//
// B and C each make it for themselves. The digest (View.Digest) has the history, the files and
// the ledger. The first two are the same if they began at different places, one at slot 1 and
// the other at a checkpoint; if only the ledger differs, both take what either has (View.Unite).
//
// Nothing here is called by a daemon. What is not in it: the start of a third authority from
// the view of the second (T14), and the client that asks for an earlier answer (T12).
package nextview
