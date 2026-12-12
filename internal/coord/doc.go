// Package coord isolates infrequent ownership allocation and admission policy
// storage from steady-state I/O. Its etcd and simulation backends share exact
// revision/CAS semantics. Closure reservations (closure.go) serialize crash
// transitions over whole dependency closures. Allocations, reservations and
// activations permit beginning or continuing takeover only; storage
// promises, cache fencing, history recovery and serving activation remain external.
package coord
