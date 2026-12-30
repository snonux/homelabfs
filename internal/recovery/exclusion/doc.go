// Package exclusion is C3 of a takeover: it asks the fence broker to stop the guest of a lost node, or for the record of a
// stop, keeps what the broker signed, and gives C4 the attestations (task ad5, T10;
// docs/spec/Takeover/18-building-the-controller.md, "T10, C3"). The broker is an interface: how a node reaches the one on
// its host is open, and no daemon makes an Excluder.
//
// Only a signature of the pinned broker under a request or a question of this very attempt closes anything. Silence, a
// timeout, a refusal, UNKNOWN and an answer to anything else are a wait.
package exclusion
