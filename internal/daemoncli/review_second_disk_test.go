package daemoncli

import (
	"context"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/transport"
)

// choicesAt counts the choices of D that daemon m has on its disk.
func (s *catchUpCluster) choicesAt(m int) (n int) {
	s.t.Helper()
	for _, raw := range s.framesOf(m, s.own(3)) {
		if ref, err := record.NormalReference(raw); err != nil {
			s.t.Fatal(err)
		} else if ref.Kind == record.NormalChoiceKind {
			n++
		}
	}
	return n
}

// The sessions of D with A, B and C end again and again while it writes. Each write ends, and each
// one that is acknowledged has its choice at B or C.
func TestReviewSecondDiskWithSessionsThatEnd(t *testing.T) {
	s := newClientClusterOf(t, 4)
	s.run(retentionServeOptions)
	root := s.root(3)
	stop, done := make(chan struct{}), make(chan struct{})
	each := 400 * time.Millisecond
	if proofRace { // on a loaded machine a write and the new session before it took longer than that, and 34 went through in 2 minutes
		each = 2 * time.Second
	}
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(each):
			}
			peer := []int{1, 2, 1, 0}[i%4]
			if id := s.session(3, peer); id.Valid() {
				s.serves[3].node.Replication().CloseSession(id)
			}
		}
	}()
	var longest time.Duration
	acked, refused := 0, map[string]int{}
	for i := 0; acked < 40; i++ {
		if i == 4000 {
			t.Fatalf("only %d writes went through", acked)
		}
		began := time.Now()
		if _, err := s.call(3, clientRoot, createCommand(root, "r"+itoa(i))); err != nil {
			refused[err.Error()[:min(11, len(err.Error()))]]++
			time.Sleep(10 * time.Millisecond)
			continue
		}
		acked++
		longest = max(longest, time.Since(began))
		if has := max(s.choicesAt(1), s.choicesAt(2)); has < acked {
			t.Errorf("write %d acknowledged, B and C have %d choices", acked, has)
		}
	}
	close(stop)
	<-done
	t.Logf("longest write %v, refused %v", longest, refused)
}

// The bulk connection to C hangs in its dial, as to a host that answers nothing. B is healthy.
func TestReviewSecondDiskWithADialThatHangs(t *testing.T) {
	s := newClientClusterOf(t, 4)
	var mu sync.Mutex
	hang := false
	c := s.configs[2].NodeID
	var conns []*transport.Conn
	opts := retentionServeOptions
	opts.bulk = func(ctx context.Context, peer fsapi.UUID, dial normalnode.BulkDialer) (*transport.Conn, error) {
		mu.Lock()
		h := hang
		mu.Unlock()
		if h && peer.String() == c {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		conn, err := dial(ctx, peer)
		if err == nil && peer.String() == c {
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
		return conn, err
	}
	t.Cleanup(s.stop)
	for m := range 3 {
		s.startOne(m, retentionServeOptions)
	}
	s.startOne(3, opts)
	s.auth = s.install(0, 1)
	s.await("four daemons READY", s.allReady)
	s.await("the first write", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
	s.secondDisk()
	root := s.root(3)
	s.must(3, createCommand(root, "first"))
	mu.Lock()
	hang = true
	for _, conn := range conns {
		_ = conn.Close()
	}
	mu.Unlock()
	for i := range 4 {
		began := time.Now()
		s.must(3, createCommand(root, "h"+itoa(i)))
		if took := time.Since(began); took > 2*time.Second {
			t.Errorf("write %d of D took %v", i, took)
		}
	}
}

// The deliveries of D to B and C fail, and its sessions with them live: its open slot stops the others. That ends with the cut.
func TestReviewSecondDiskOfADThatReachesAOnly(t *testing.T) {
	s := newClientClusterOf(t, 4)
	var mu sync.Mutex
	cut := false
	var conns []*transport.Conn
	opts := retentionServeOptions
	a := s.configs[0].NodeID
	plain := opts
	opts.bulk = func(ctx context.Context, peer fsapi.UUID, dial normalnode.BulkDialer) (*transport.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		if cut && peer.String() != a {
			return nil, context.DeadlineExceeded
		}
		conn, err := dial(ctx, peer)
		if err == nil && peer.String() != a {
			conns = append(conns, conn)
		}
		return conn, err
	}
	t.Cleanup(s.stop)
	for m := range 3 {
		s.startOne(m, plain)
	}
	s.startOne(3, opts)
	s.auth = s.install(0, 1)
	s.await("four daemons READY", s.allReady)
	s.await("the first write", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
	s.secondDisk()
	root := s.root(3)
	s.must(3, createCommand(root, "first"))
	mu.Lock()
	cut = true
	for _, conn := range conns {
		_ = conn.Close()
	}
	mu.Unlock()
	ofD := s.answer(3, root, "of D")
	time.Sleep(time.Second)
	select {
	case err := <-ofD:
		t.Fatalf("D has the answer %v without a second disk", err)
	default:
	}
	mu.Lock()
	cut = false
	mu.Unlock()
	if err := <-ofD; err != nil {
		t.Errorf("the write of D behind the cut: %v", err)
	}
	s.must(1, createCommand(root, "of B"))
}
