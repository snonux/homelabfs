package policy_test

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
	"git.buetow.org/homelabfs/internal/placement/policy"
)

func id(b byte) record.UUID {
	var u record.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func wall(bucket uint64, sec int64) record.Time {
	return record.Time{Seconds: int64(bucket)*count.BucketSeconds + sec}
}

type host struct {
	launch  record.Launch
	domain  record.UUID
	counter *count.Counter
	serial  uint64
}

type pipeline struct {
	t         *testing.T
	closure   record.UUID
	volumes   []record.UUID
	authority record.Hash
	hosts     []*host
	col       *count.Collector
	mono      time.Duration
	state     policy.State
}

func newPipeline(t *testing.T) *pipeline {
	p := &pipeline{t: t, closure: id(0x11), volumes: []record.UUID{id(0x21), id(0x22)}, authority: record.Hash{0xa1}}
	var launches []record.Launch
	for i := byte(0); i < 3; i++ {
		h := &host{launch: record.Launch{Node: id(0x41 + i), Incarnation: id(0x51 + i)}, domain: id(0x31 + i)}
		p.start(h, 100)
		p.hosts = append(p.hosts, h)
		launches = append(launches, h.launch)
	}
	col, err := count.NewCollector(launches[0], p.authority, p.closure, p.volumes, launches)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range launches[1:] {
		if err := col.SetHost(l, id(0x71)); err != nil {
			t.Fatal(err)
		}
	}
	p.col = col
	return p
}

func (p *pipeline) start(h *host, opened uint64) {
	c, err := count.NewCounter(h.launch, []record.UUID{h.domain}, wall(opened, 0), count.Config{})
	if err != nil {
		p.t.Fatal(err)
	}
	if err := c.Register(p.closure, p.volumes); err != nil {
		p.t.Fatal(err)
	}
	h.counter = c
}

// minute charges per-host demand into bucket, then runs the round ending at
// bucket and the policy on it.
func (p *pipeline) minute(bucket uint64, demand [3]int) policy.Decision {
	p.t.Helper()
	p.charge(bucket, demand)
	r := p.collect(bucket)
	d, next, err := policy.Decide(policy.Defaults(), p.state, p.input(bucket, r))
	if err != nil {
		p.t.Fatal(err)
	}
	p.state = next
	return d
}

func (p *pipeline) charge(bucket uint64, demand [3]int) {
	for i, h := range p.hosts {
		for n := 0; n < demand[i]; n++ {
			h.serial++
			a := count.Admission{Identity: count.Identity{Domain: h.domain, Serial: h.serial}, Closure: p.closure, Volumes: p.volumes[:1+n%2], Bucket: bucket}
			if _, err := h.counter.Charge(a); err != nil {
				p.t.Fatal(err)
			}
			// Every third request is retried through another origin: no extra unit.
			if n%3 == 0 {
				if o, err := p.hosts[(i+1)%3].counter.Charge(a); err != nil || o != count.Foreign {
					p.t.Fatalf("forwarded retry = %v %v", o, err)
				}
			}
		}
	}
}

func (p *pipeline) collect(bucket uint64) count.Round {
	p.mono += 2 * time.Minute
	if err := p.col.Open(bucket, wall(bucket+1, 0), p.mono); err != nil {
		p.t.Fatal(err)
	}
	for _, h := range p.hosts {
		hdr := record.ControlHeader{Authority: p.authority, Closure: p.closure, Sender: h.launch, Receiver: p.hosts[0].launch, Session: id(0x71)}
		if h == p.hosts[0] {
			hdr.Session = h.launch.Incarnation
		}
		frame, _, err := h.counter.Summarize(hdr, p.closure, bucket, wall(bucket+1, 1))
		if err != nil {
			p.t.Fatal(err)
		}
		if _, err := p.col.Offer(frame, wall(bucket+1, 2), p.mono+time.Second); err != nil {
			p.t.Fatal(err)
		}
	}
	r, err := p.col.Close(bucket, p.mono+count.CollectionDeadline)
	if err != nil {
		p.t.Fatal(err)
	}
	return r
}

func (p *pipeline) input(bucket uint64, r count.Round) policy.Input {
	in := policy.Input{
		Now:       time.Duration(bucket) * time.Minute,
		Closure:   policy.Closure{Authority: p.authority, Owner: p.hosts[0].launch.Node},
		Round:     policy.Round{Round: r.Round, Last: r.Last, Complete: r.Complete},
		Placement: []record.UUID{p.hosts[0].launch.Node, p.hosts[1].launch.Node, p.hosts[2].launch.Node},
		Targets:   map[record.UUID]policy.Eligibility{},
	}
	for _, c := range r.Counts {
		in.Round.Counts = append(in.Round.Counts, policy.HostCount{Node: c.Node, Requests: c.Requests})
	}
	for _, n := range in.Placement {
		in.Targets[n] = policy.Eligibility{InEveryR: true, AdmittedNormal: true, SourceReady: true, Barriers: true, Compatible: true, Reserve: true, Partner: true}
	}
	return in
}

func TestPipelineDemandShiftAndReporterRestart(t *testing.T) {
	p := newPipeline(t)
	// Owner A is hottest while the window fills.
	for b := uint64(100); b <= 104; b++ {
		if d := p.minute(b, [3]int{40, 2, 2}); d.Action != policy.Hold {
			t.Fatalf("bucket %d: %+v", b, d)
		}
	}
	// The pod moves to C. The window turns over and C confirms three times.
	var reasons []policy.Reason
	for b := uint64(105); b <= 111; b++ {
		d := p.minute(b, [3]int{2, 2, 40})
		reasons = append(reasons, d.Reason)
		if d.Action == policy.Propose {
			if d.Target != p.hosts[2].launch.Node || len(d.Rounds) != 3 {
				t.Fatalf("proposal = %+v", d)
			}
			break
		}
	}
	if last := reasons[len(reasons)-1]; last != policy.Proposed {
		t.Fatalf("no proposal: %v", reasons)
	}
	// B restarts without a checkpoint: no round is complete until B's
	// counters cover a whole window again, so nothing confirms meanwhile.
	b2 := record.Launch{Node: p.hosts[1].launch.Node, Incarnation: id(0x62)}
	if err := p.col.SetHost(b2, id(0x71)); err != nil {
		t.Fatal(err)
	}
	p.hosts[1].launch = b2
	p.start(p.hosts[1], 113)
	for b := uint64(112); b <= 116; b++ {
		if d := p.minute(b, [3]int{2, 0, 40}); d.Reason != policy.Incomplete {
			t.Fatalf("bucket %d during restart: %+v", b, d)
		}
	}
	if d := p.minute(117, [3]int{2, 0, 40}); d.Reason != policy.Confirming || d.Streak != 1 {
		t.Fatalf("first complete round after restart: %+v", d)
	}
}
