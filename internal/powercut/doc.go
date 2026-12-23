// Package powercut is the power-cut test of the storage core (task o55, step
// S7 of docs/design/Storage-core.md). The plan is docs/lab/Power-cut.md; it
// decides what counts.
//
// One round is one cut. On the machine that is cut, Write runs several jobs at
// once: volumes that execute a seeded script, and plain files that take frames
// the way the journal writer does. On another machine, Record logs every
// acknowledgement and asks for the cut. After the restart Verify opens what is
// left and compares it with the script; Judge reads the evidence of all rounds.
//
// Nothing outside cmd/hfs-powercut imports this package. It only ever uses
// directories that it created itself, with synthetic data.
package powercut
