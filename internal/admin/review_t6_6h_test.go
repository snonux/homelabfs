package admin

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Finding 62 of the review of T6 (slice 6h). A replication-lag that hangs keeps its place on the admin socket
// after its asker is gone. Once all places are taken every other request is closed unread.
func TestReviewT66hShowsWhatAHungStatusTakes(t *testing.T) {
	c := testConfig(t)
	let, in := make(chan struct{}), make(chan struct{}, maxConnections)
	c.ReplicationLag = func(context.Context) (ReplicationLag, error) { // as AdminTakeover beside a disk that hangs
		in <- struct{}{}
		<-let
		return ReplicationLag{}, nil
	}
	testServer(t, c)
	if _, err := call(t, c, Request{Operation: "status"}); err != nil {
		t.Fatal(err)
	}
	var asks sync.WaitGroup
	for range maxConnections {
		asks.Go(func() { _, _ = call(t, c, Request{Operation: "replication-lag"}) })
		<-in
	}
	asks.Wait() // every asker gave up
	_, err := call(t, c, Request{Operation: "status"})
	close(let)
	if err == nil {
		t.Fatal("CURED? the plain status is answered beside them")
	}
	for range 100 {
		if _, err = call(t, c, Request{Operation: "status"}); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(err)
}
