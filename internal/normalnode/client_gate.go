package normalnode

import (
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Clients beside the snapshot barrier (task 9b5; docs/spec/Checkpoints-W3-producer.md, "A
// writer beside it"). While A's gate is closed A answers a request at once and finally: it
// has no effect and never will. The call waits here, at the frontend's side, and asks again
// as a new operation. Nothing waits at A or on the carrier's worker, whose messages the
// drain of the gate needs.

const (
	// clientGateWait bounds how long a call waits, counted from its arrival. It is longer
	// than the producer's loop keeps the gate closed (defaultCheckpointDrain). A barrier
	// keeps it closed for longer; its calls end with Unavailable, try again later.
	clientGateWait = defaultCheckpointDrain + time.Second
	// The pauses between two tries double from gatePause to gatePauseMax.
	gatePause    = 5 * time.Millisecond
	gatePauseMax = 200 * time.Millisecond
)

// throughGate runs try until its result is not refused, the code of a request that A
// answered at a closed gate, and at most until the time of the call that run executes is
// up. Then the result is Unavailable, as if the node stopped or another install came
// meanwhile. Without the gate it runs try once.
func (c *Client) throughGate(refused fsapi.Errno, try func() fsapi.Result) fsapi.Result {
	if c.gateWait == 0 {
		return try()
	}
	_, _, install, _ := c.repl.installedAt()
	for pause := gatePause; ; pause = min(2*pause, gatePauseMax) {
		result := try()
		if result.Code != refused {
			return result
		}
		left := time.Until(c.until)
		if left <= 0 {
			break
		}
		select {
		case <-c.halted.Done():
			return fsapi.Result{Code: fsapi.Unavailable}
		case <-time.After(min(pause, left)):
		}
		if _, _, now, ok := c.repl.installedAt(); !ok || now != install {
			break
		}
	}
	return fsapi.Result{Code: fsapi.Unavailable}
}
