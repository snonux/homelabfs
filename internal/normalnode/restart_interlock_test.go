package normalnode

import "testing"

func TestOrderedRestartCopyReservation(t *testing.T) {
	n := &Node{}
	start := make(chan struct{})
	first := make(chan error, 1)
	go func() {
		<-start
		first <- n.reserveCopies(copyDelivery)
	}()
	close(start)
	inspect, deliver := n.reserveCopies(copyInspection), <-first
	if (inspect == nil) == (deliver == nil) {
		t.Fatalf("inspection %v, delivery %v", inspect, deliver)
	}
	if (n.reserveCopies(copyInspection) == nil) != (inspect == nil) ||
		(n.reserveCopies(copyDelivery) == nil) != (deliver == nil) {
		t.Fatal("reservation changed after a second request")
	}
	n.closed = true
	if n.reserveCopies(copyInspection) == nil || n.reserveCopies(copyDelivery) == nil {
		t.Fatal("closed node gave out copies")
	}
}
