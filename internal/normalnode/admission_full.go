package normalnode

import (
	"fmt"
	"sync/atomic"
)

// admissionFull is what A knows of the requests that it denied because its admission budget had
// no room for them. now is true from such a denial until the next request that gets room.
type admissionFull struct {
	denied atomic.Uint64
	now    atomic.Bool
}

// AdmissionDenied is how many requests A has denied for want of room in its admission budget
// since the authority was installed; zero on any other node.
func (r *Replication) AdmissionDenied() uint64 {
	cl := r.clientClosure()
	if cl == nil {
		return 0
	}
	return cl.full.denied.Load()
}

// AdmissionWait reports on A that the last request found no room in the admission budget, or
// nil. A denial that a later request with room followed at once is only in AdmissionDenied.
func (r *Replication) AdmissionWait() error {
	cl := r.clientClosure()
	if cl == nil || !cl.full.now.Load() {
		return nil
	}
	return fmt.Errorf("WAITING(admission-full): the admission budget has no room; requests get BUSY, %d so far", cl.full.denied.Load())
}
