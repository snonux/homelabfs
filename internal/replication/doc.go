// Package replication coordinates ordered replica progress and catch-up.
// The root package holds no code yet. Subpackage delivery derives async
// delivery obligations and lag vectors from durable evidence (R14); the
// sender, receiver and serving wiring are not implemented.
package replication
