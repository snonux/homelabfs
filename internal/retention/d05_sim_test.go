package retention

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// D05 (docs/Integration-tests.md): a slow async replica disk, a full sender
// RAM queue and an exhausted retention reserve give backpressure, no update
// is dropped and RAM stays bounded. The model is one outside origin O, one
// async replica r1 and a finite journal dataset; every admission, trim and
// send decision is taken from Calculate.
const (
	d05Updates     = 240
	d05SegFrames   = 8
	d05SlowSteps   = 400
	d05MaxSteps    = 5000
	d05Total       = 6000
	d05Reserve     = 1000
	d05Margin      = 500
	d05QueueLimit  = 1200
	d05QueueHigh   = 800
	d05ReleaseLag  = 2
	d05CheckpointN = 4
)

type d05Sim struct {
	rng *rand.Rand
	now time.Time

	// Bug switches for the negative test: admit and trim without Calculate.
	ignoreBackpressure, trimAllClosed bool
	failure                           string // first oracle violation

	pending   int    // client updates waiting for admission (never dropped)
	generated int    // client updates created so far
	admitted  uint64 // origin tail
	segments  []Segment
	used      int64

	sent, durable, checkpointed uint64 // replica r1 progress
	queue                       int64  // RAM queue bytes awaiting r1's disk
	ownSeq                      uint64 // r1's own-stream position
	frames                      []delivery.Frame
	checkpoint                  *delivery.Checkpoint

	maxQueue                    int64
	sawPause, sawThrottle       bool
	pauseReserve, throttleQueue bool
	reclaimed                   uint64
}

func (s *d05Sim) input() Input {
	in := Input{
		Now:      s.now,
		Delivery: delivery.Input{Volume: volV, Replicas: []record.Launch{lifeR1}, Frames: s.frames},
		Segments: s.segments,
		Surveyed: PinCategories,
		Holds:    holds{},
		Capacity: Capacity{Total: d05Total, Used: s.used, Reserve: d05Reserve, MaxRecord: frameBytes, ThrottleMargin: d05Margin},
		Queues:   []Queue{{Replica: lifeR1, Bytes: s.queue, Limit: d05QueueLimit, HighWater: d05QueueHigh}},
	}
	if s.admitted > d05ReleaseLag {
		in.Releases = []Release{{Stream: sO, Through: s.admitted - d05ReleaseLag}}
	}
	if s.checkpoint != nil {
		in.Delivery.Checkpoints = []delivery.Checkpoint{*s.checkpoint}
	}
	return in
}

func (s *d05Sim) observe(bp Backpressure) {
	joined := strings.Join(bp.Reasons, ";")
	switch bp.Level {
	case LevelPause:
		s.sawPause = true
		s.pauseReserve = s.pauseReserve || strings.Contains(joined, "reserve")
	case LevelThrottle:
		s.sawThrottle = true
		s.throttleQueue = s.throttleQueue || strings.Contains(joined, "queue")
	}
}

// admit lets the client submit while Calculate allows it: at most three
// records per step, one every other step when throttled, none when paused.
func (s *d05Sim) admit(step int) {
	for i := 0; i < 3 && s.pending > 0; i++ {
		bp := Calculate(s.input()).Backpressure
		s.observe(bp)
		if s.ignoreBackpressure {
			bp.Level = LevelAdmit
		}
		if bp.Level == LevelPause || (bp.Level == LevelThrottle && (i > 0 || step%2 == 1)) {
			return
		}
		s.append()
	}
}

func (s *d05Sim) append() {
	s.pending--
	s.admitted++
	s.used += frameBytes
	s.frames = append(s.frames, originFrame(s.admitted))
	if n := len(s.segments); n == 0 || s.segments[n-1].Closed {
		s.segments = append(s.segments, Segment{Stream: sO, First: s.admitted, Last: s.admitted - 1, FirstAt: s.now})
	}
	seg := &s.segments[len(s.segments)-1]
	seg.Last, seg.Bytes = s.admitted, seg.Bytes+frameBytes
	if seg.Last-seg.First+1 == d05SegFrames {
		seg.Closed, seg.ClosedAt = true, s.now
	}
}

// send moves journal frames into the bounded RAM queue; each must still be
// in the journal inventory.
func (s *d05Sim) send() {
	for s.sent < s.admitted && s.queue+frameBytes <= d05QueueLimit {
		s.sent++
		if !s.retained(s.sent) {
			s.fail("frame %d was reclaimed before it was sent", s.sent)
		}
		s.queue += frameBytes
	}
}

func (s *d05Sim) retained(seq uint64) bool {
	for _, g := range s.segments {
		if g.First <= seq && seq <= g.Last {
			return true
		}
	}
	return false
}

// persist writes queued frames to r1's slow disk and checkpoints them.
func (s *d05Sim) persist(step int) {
	n := 0
	if step < d05SlowSteps {
		if s.rng.IntN(100) < 12 {
			n = 1
		}
	} else {
		n = 1 + s.rng.IntN(3)
	}
	for ; n > 0 && s.durable < s.sent; n-- {
		s.durable++
		s.queue -= frameBytes
	}
	if s.durable > s.checkpointed && (s.durable-s.checkpointed >= d05CheckpointN || s.durable == s.admitted) {
		s.ownSeq++
		c, f := checkpointFrames(lifeR1, s.ownSeq, s.durable)
		s.frames, s.checkpoint, s.checkpointed = append(s.frames, f), &c, s.durable
	}
}

// trim reclaims exactly what Calculate reports, checking every reclaimed
// frame is durable at r1 and released by O.
func (s *d05Sim) trim() {
	r := Calculate(s.input())
	s.observe(r.Backpressure)
	var reclaim []Segment
	for _, sr := range r.Streams {
		reclaim = append(reclaim, sr.Reclaimable...)
	}
	if s.trimAllClosed {
		reclaim = nil
		for _, g := range s.segments {
			if g.Closed {
				reclaim = append(reclaim, g)
			}
		}
	}
	for _, g := range reclaim {
		if g.Last > s.checkpointed || g.Last+d05ReleaseLag > s.admitted {
			s.fail("segment %d-%d reclaimed above r1 checkpoint %d or release", g.First, g.Last, s.checkpointed)
		}
		if s.segments[0].First != g.First {
			s.fail("reclaim of %d-%d is not a prefix", g.First, g.Last)
		}
		s.segments = s.segments[1:]
		s.used -= g.Bytes
		s.reclaimed = g.Last
	}
}

func (s *d05Sim) fail(format string, args ...any) {
	if s.failure == "" {
		s.failure = fmt.Sprintf(format, args...)
	}
}

func (s *d05Sim) step(step int) {
	s.now = s.now.Add(time.Second)
	for g := s.rng.IntN(3); g > 0 && s.generated < d05Updates; g-- {
		s.generated++
		s.pending++
	}
	s.admit(step)
	s.send()
	s.persist(step)
	s.trim()
	s.maxQueue = max(s.maxQueue, s.queue)
	if s.queue > d05QueueLimit || s.queue < 0 {
		s.fail("step %d: queue %d outside 0..%d", step, s.queue, d05QueueLimit)
	}
	if d05Total-s.used < d05Reserve {
		s.fail("step %d: reserve consumed, used %d", step, s.used)
	}
}

// run steps until every update is durable at r1, the step bound is hit or
// the oracle fails; it returns the number of steps taken.
func (s *d05Sim) run() int {
	step := 0
	for ; step < d05MaxSteps && s.failure == "" && (s.generated < d05Updates || s.durable < d05Updates); step++ {
		s.step(step)
	}
	return step
}

func TestD05SlowReplicaFullQueueReserveExhaustion(t *testing.T) {
	for seed := uint64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			s := &d05Sim{rng: rand.New(rand.NewPCG(seed, 0xd05)), now: t0}
			step := s.run()
			if s.failure != "" {
				t.Fatal(s.failure)
			}
			if s.admitted != d05Updates || s.durable != d05Updates || s.pending != 0 {
				t.Fatalf("after %d steps admitted %d, durable at r1 %d, pending %d: updates lost or stuck",
					step, s.admitted, s.durable, s.pending)
			}
			if !s.sawPause || !s.pauseReserve || !s.sawThrottle || !s.throttleQueue {
				t.Fatalf("backpressure not observed: pause %v (reserve %v), throttle %v (queue %v)",
					s.sawPause, s.pauseReserve, s.sawThrottle, s.throttleQueue)
			}
			if s.maxQueue > d05QueueLimit || s.reclaimed == 0 {
				t.Fatalf("max queue %d, reclaimed through %d", s.maxQueue, s.reclaimed)
			}
		})
	}
}

// The oracle refutes the bug switches: trimming every closed segment drops
// unsent frames, and admitting through PAUSE consumes the reserve.
func TestD05OracleRefutesIgnoredRetentionAndBackpressure(t *testing.T) {
	cases := map[string]func(*d05Sim){
		"trim all closed":     func(s *d05Sim) { s.trimAllClosed = true },
		"ignore backpressure": func(s *d05Sim) { s.ignoreBackpressure = true },
	}
	for name, bug := range cases {
		t.Run(name, func(t *testing.T) {
			s := &d05Sim{rng: rand.New(rand.NewPCG(1, 0xd05)), now: t0}
			bug(s)
			s.run()
			if s.failure == "" {
				t.Fatal("oracle accepted a run that ignores the calculator")
			}
			t.Log(s.failure)
		})
	}
}
