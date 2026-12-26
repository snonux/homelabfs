package csihost

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// Independent review of zb5 several whole-volume views: one exclusive stage,
// Status isolation, claim, restart, and concurrent Stage of two views.

const (
	reviewReader = "reader"
	reviewAlias  = "alias"
)

type reviewViews struct {
	h      *host
	host   *Host
	writer *Backend
	reader *Backend
	alias  *Backend
	rAuth  *nfsfront.Authority
	aAuth  *nfsfront.Authority
	rGate  *Gate
	aGate  *Gate
}

func startReviewViews(t *testing.T) *reviewViews {
	t.Helper()
	h := newHost(t)
	records := h.c.Records
	wc := h.config(records)
	wc.Launches, wc.Boots = nil, nil
	wc.Peers = []Peer{{Name: reviewReader, ReadOnly: true}, {Name: reviewAlias, ReadOnly: false}}
	writer, err := New(wc)
	if err != nil {
		t.Fatal(err)
	}
	h.Backend = writer
	rv := &reviewViews{h: h, writer: writer, rAuth: nfsfront.NewAuthority(), aAuth: nfsfront.NewAuthority(), rGate: &Gate{}, aGate: &Gate{}}
	rv.reader = newReviewPeer(t, h, records, reviewReader, true, rv.rAuth, rv.rGate, "192.168.250.1:20491",
		[]Peer{{Name: testView, ReadOnly: false}, {Name: reviewAlias, ReadOnly: false}})
	rv.alias = newReviewPeer(t, h, records, reviewAlias, false, rv.aAuth, rv.aGate, "192.168.250.1:20492",
		[]Peer{{Name: testView, ReadOnly: false}, {Name: reviewReader, ReadOnly: true}})
	host, err := NewHost(writer, rv.reader, rv.alias)
	if err != nil {
		t.Fatal(err)
	}
	rv.host = host
	rv.settle(t)
	return rv
}

func newReviewPeer(t *testing.T, h *host, records *csirecord.Store, view string, readOnly bool, auth *nfsfront.Authority, gate *Gate, export string, peers []Peer) *Backend {
	t.Helper()
	c := Config{Volume: volA, View: view, ReadOnly: readOnly, Worker: "r0", Closure: h.c.Closure,
		Records: records, Claims: h.claims, Gate: gate, Authority: auth, Drop: func(context.Context) error { return nil },
		Export: netip.MustParseAddrPort(export), RootFileID: 77, Health: func() Health { return h.health },
		Stop: csihostapi.StopKilled, Retry: h.c.Retry, Log: h.log, Peers: peers}
	b, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (v *reviewViews) settle(t *testing.T) {
	t.Helper()
	for _, b := range []*Backend{v.writer, v.reader, v.alias} {
		if err := b.step(func() error { return b.settle(t.Context()) }); err != nil {
			t.Fatal("settle:", err)
		}
	}
}

func (v *reviewViews) status(t *testing.T, view string) csihostapi.StatusResult {
	t.Helper()
	st, err := v.host.Status(t.Context(), volA, view)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (v *reviewViews) stage(t *testing.T, view string, mode csirecord.Mode) (csihostapi.StageResult, error) {
	t.Helper()
	st := v.status(t, view)
	return v.host.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: view, Boot: boot1, Mode: mode, Authority: st.Authority})
}

func (v *reviewViews) unstage(t *testing.T, view string, stage uint64) error {
	t.Helper()
	st := v.status(t, view)
	return v.host.Unstage(t.Context(), csirecord.StageRef{Volume: volA, View: view, Boot: boot1, Stage: stage}, st.Authority)
}

func TestReviewSeveralViewsStatusAndClaimStayExclusive(t *testing.T) {
	v := startReviewViews(t)
	if st := v.status(t, reviewReader); st.Stage != nil || !st.ReadOnly {
		t.Fatalf("reader before a stage: %+v", st)
	}
	got, err := v.stage(t, reviewAlias, csirecord.SingleNodeWriter)
	if err != nil {
		t.Fatal(err)
	}
	v.settle(t)
	if st := v.status(t, reviewAlias); st.Stage == nil || st.Stage.View != reviewAlias || st.Answer != csihostapi.AnswerServing {
		t.Fatalf("alias staged: %+v", st)
	}
	if st := v.status(t, testView); st.Stage != nil || st.Answer == csihostapi.AnswerServing {
		t.Fatalf("writer Status reported the alias stage: %+v", st)
	}
	if st := v.status(t, reviewReader); st.Stage != nil || st.Answer == csihostapi.AnswerServing {
		t.Fatalf("reader Status reported the alias stage: %+v", st)
	}
	if st, err := v.host.Status(t.Context(), volA, ""); err != nil || st.Stage == nil || st.Stage.View != reviewAlias {
		t.Fatalf("empty Status is not the staged view: %+v %v", st, err)
	}
	if _, serving := v.h.auth.Serving(); serving {
		t.Fatal("the writer served beside the alias")
	}
	if _, serving := v.rAuth.Serving(); serving {
		t.Fatal("the reader served beside the alias")
	}
	if _, err := v.stage(t, testView, csirecord.SingleNodeWriter); !errors.Is(err, csirecord.ErrStaged) {
		t.Fatalf("writer Stage beside the alias: %v", err)
	}
	if _, err := v.stage(t, reviewReader, csirecord.MultiNodeReaderOnly); !errors.Is(err, csirecord.ErrStaged) {
		t.Fatalf("reader Stage beside the alias: %v", err)
	}
	claim, err := v.host.Claim(t.Context(), volA)
	if err != nil || claim.Stage != got.Stage || claim.Worker != "r0" {
		t.Fatalf("claim %+v %v, want stage %d", claim, err, got.Stage)
	}
	if err := v.unstage(t, testView, got.Stage); err == nil {
		t.Fatal("unstaging the writer ended the alias stage")
	}
	if st := v.status(t, reviewAlias); st.Stage == nil || st.Stage.Generation != got.Stage {
		t.Fatalf("alias stage lost after a foreign Unstage: %+v", st)
	}
	if _, err := v.host.Publish(t.Context(), csirecord.PublishRequest{
		StageRef: csirecord.StageRef{Volume: volA, View: testView, Boot: boot1, Stage: got.Stage},
		Pod:      "pod-1", Target: "/pods/1/mount", Mode: csirecord.SingleNodeWriter, Authority: v.status(t, testView).Authority,
	}); err == nil {
		t.Fatal("Publish through the unstaged writer succeeded")
	}
}

func TestReviewSeveralViewsRestartReadoptsOnlyRecordedView(t *testing.T) {
	v := startReviewViews(t)
	got, err := v.stage(t, reviewReader, csirecord.MultiNodeReaderOnly)
	if err != nil {
		t.Fatal(err)
	}
	v.settle(t)

	v.h.lives++
	opened, err := csirecord.Open(t.Context(), v.h.disk, v.h.claims, tid(100+v.h.lives))
	if err != nil {
		t.Fatal(err)
	}
	wc := v.h.config(opened)
	wc.Launches, wc.Boots = nil, nil
	wc.Peers = []Peer{{Name: reviewReader, ReadOnly: true}, {Name: reviewAlias, ReadOnly: false}}
	writer, err := New(wc)
	if err != nil {
		t.Fatal(err)
	}
	v.h.Backend = writer
	v.writer = writer
	v.rAuth, v.rGate = nfsfront.NewAuthority(), &Gate{}
	v.aAuth, v.aGate = nfsfront.NewAuthority(), &Gate{}
	v.reader = newReviewPeer(t, v.h, opened, reviewReader, true, v.rAuth, v.rGate, "192.168.250.1:20491",
		[]Peer{{Name: testView, ReadOnly: false}, {Name: reviewAlias, ReadOnly: false}})
	v.alias = newReviewPeer(t, v.h, opened, reviewAlias, false, v.aAuth, v.aGate, "192.168.250.1:20492",
		[]Peer{{Name: testView, ReadOnly: false}, {Name: reviewReader, ReadOnly: true}})
	host, err := NewHost(writer, v.reader, v.alias)
	if err != nil {
		t.Fatal(err)
	}
	v.host = host
	v.settle(t)
	if st := v.status(t, reviewReader); st.Stage == nil || st.Stage.Generation != got.Stage || st.Answer != csihostapi.AnswerServing {
		t.Fatalf("reader after restart: %+v", st)
	}
	if st := v.status(t, testView); st.Stage != nil || st.Answer == csihostapi.AnswerServing {
		t.Fatalf("writer after restart: %+v", st)
	}
	if st := v.status(t, reviewAlias); st.Stage != nil || st.Answer == csihostapi.AnswerServing {
		t.Fatalf("alias after restart: %+v", st)
	}
	if _, serving := v.rAuth.Serving(); !serving {
		t.Fatal("the recorded reader was not served after restart")
	}
}

func TestReviewSeveralViewsConcurrentStage(t *testing.T) {
	v := startReviewViews(t)
	for i := 0; i < 200; i++ {
		var writerOK, readerOK atomic.Bool
		var writerErr, readerErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			st, err := v.host.Status(t.Context(), volA, testView)
			if err != nil {
				writerErr = err
				return
			}
			_, writerErr = v.host.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: testView, Boot: boot1, Mode: csirecord.SingleNodeWriter, Authority: st.Authority})
			writerOK.Store(writerErr == nil)
		}()
		go func() {
			defer wg.Done()
			st, err := v.host.Status(t.Context(), volA, reviewReader)
			if err != nil {
				readerErr = err
				return
			}
			_, readerErr = v.host.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: reviewReader, Boot: boot1, Mode: csirecord.MultiNodeReaderOnly, Authority: st.Authority})
			readerOK.Store(readerErr == nil)
		}()
		wg.Wait()
		if writerOK.Load() == readerOK.Load() {
			t.Fatalf("round %d: writer %v reader %v; want exactly one stage", i, writerErr, readerErr)
		}
		v.settle(t)
		n := 0
		if _, serving := v.h.auth.Serving(); serving {
			n++
		}
		if _, serving := v.rAuth.Serving(); serving {
			n++
		}
		if _, serving := v.aAuth.Serving(); serving {
			n++
		}
		if n != 1 {
			t.Fatalf("round %d: %d views serving", i, n)
		}
		if writerOK.Load() {
			st := v.status(t, testView)
			if st.Stage == nil {
				t.Fatal("writer won without a stage")
			}
			if err := v.unstage(t, testView, st.Stage.Generation); err != nil {
				t.Fatal(err)
			}
		} else {
			st := v.status(t, reviewReader)
			if st.Stage == nil {
				t.Fatal("reader won without a stage")
			}
			if err := v.unstage(t, reviewReader, st.Stage.Generation); err != nil {
				t.Fatal(err)
			}
		}
		v.settle(t)
	}
}

func TestReviewSeveralViewsUnknownAndKindRefuseStart(t *testing.T) {
	v := startReviewViews(t)
	if _, err := v.stage(t, reviewAlias, csirecord.SingleNodeWriter); err != nil {
		t.Fatal(err)
	}
	c := v.h.config(v.h.open())
	c.View = "other"
	c.Peers = []Peer{{Name: testView}, {Name: reviewReader, ReadOnly: true}}
	if _, err := New(c); err == nil {
		t.Fatal("a recorded alias stage started a daemon that does not serve alias")
	}
	c = v.h.config(v.h.open())
	c.Peers = []Peer{{Name: reviewReader, ReadOnly: true}, {Name: reviewAlias, ReadOnly: true}}
	if _, err := New(c); err == nil {
		t.Fatal("alias read_only changed under its stage and the writer still started")
	}
}

// reviewLaunches is a Launches that concurrent Stage calls may use.
type reviewLaunches struct{}

func (reviewLaunches) Mine(string) bool                            { return true }
func (reviewLaunches) Current(context.Context) (string, error)     { return "vm1", nil }
func (reviewLaunches) Ended(context.Context, string) (bool, error) { return false, nil }
func (reviewLaunches) Client(context.Context, string) error        { return nil }

func TestReviewSeveralViewsConcurrentStageBoots(t *testing.T) {
	h := newHost(t)
	records := h.c.Records
	launches := reviewLaunches{}
	wc := h.config(records)
	wc.Launches, wc.Boots = launches, h.c.Boots
	wc.Peers = []Peer{{Name: reviewReader, ReadOnly: true}}
	writer, err := New(wc)
	if err != nil {
		t.Fatal(err)
	}
	readerAuth, readerGate := nfsfront.NewAuthority(), &Gate{}
	rc := Config{Volume: volA, View: reviewReader, ReadOnly: true, Worker: "r0", Closure: h.c.Closure,
		Records: records, Claims: h.claims, Gate: readerGate, Authority: readerAuth, Drop: func(context.Context) error { return nil },
		Export: netip.MustParseAddrPort("192.168.250.1:20491"), RootFileID: 77, Health: func() Health { return h.health },
		Stop: csihostapi.StopKilled, Retry: h.c.Retry, Log: h.log, Peers: []Peer{{Name: testView}},
		Launches: launches, Boots: h.c.Boots}
	reader, err := New(rc)
	if err != nil {
		t.Fatal(err)
	}
	host, err := NewHost(writer, reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.step(func() error { return writer.settle(t.Context()) }); err != nil {
		t.Fatal(err)
	}
	if err := reader.step(func() error { return reader.settle(t.Context()) }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		st, err := host.Status(t.Context(), volA, testView)
		if err != nil {
			return
		}
		_, _ = host.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: testView, Boot: boot1, Mode: csirecord.SingleNodeWriter, Authority: st.Authority})
	}()
	go func() {
		defer wg.Done()
		st, err := host.Status(t.Context(), volA, reviewReader)
		if err != nil {
			return
		}
		_, _ = host.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: reviewReader, Boot: boot1, Mode: csirecord.MultiNodeReaderOnly, Authority: st.Authority})
	}()
	wg.Wait()
}
