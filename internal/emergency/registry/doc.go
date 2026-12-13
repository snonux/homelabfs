// Package registry is the emergency control registry (EM11): the host-side
// singleton that serializes every emergency transition of one cluster
// (Emergency.md "Independent durable control and restart",
// Emergency-format.md "Singleton control, plans, approvals and admission").
//
// The registry publishes immutable kind-4 Control records by compare-and-swap
// against the exact predecessor ObjectRef. Each publish writes the record,
// then a signed kind-21 RegistryFrontier to the independent audit store and
// its FRONTIER pointer, then the host CURRENT pointer; every object is
// created exclusively and synced, every pointer is replaced through an
// exclusive temporary file, a sync, a rename and a parent-directory sync.
//
// Continuity is checked against the frontier on every Open and Reconcile: a
// restored older CURRENT, a restored older or missing audit, or a frontier
// that the enrolled key did not sign blocks the registry for good. Only the
// identical pending publish (the frontier exactly one record ahead of
// CURRENT, naming CURRENT as its predecessor) is completed, and only by an
// explicit Reconcile. Open never writes, and nothing initializes a missing
// registry except the explicit Enroll.
//
// The registry is a PRE-zq3 simulation component: it has no network
// listener, installs no coordination policy and runs nothing in the lab.
//
// Line references l.N without a document name are to
// docs/spec/Emergency-format.md.
package registry
