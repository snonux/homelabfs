// Package tornwitness looks through a stopped node's disk for anything that names a
// frame of one origin stream at or past a sequence n (docs/spec/Checkpoints-W3-daemon-retention.md, "A torn earlier journal").
// n is where a cut write ended that stream on its origin. The cut bytes may be set aside
// only if nobody was told that frame n exists; whatever this package finds says that
// somebody was.
//
// It only reads. It never says "nothing" about something that it could not read, decode
// or place: that is an error. What was in the memory of a daemon and on no disk is
// outside of what it can see.
package tornwitness
