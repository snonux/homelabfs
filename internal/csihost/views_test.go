package csihost

import (
	"context"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

const readerView = "reader"

func TestSeveralViewsSharedBoots(t *testing.T) {
	b := newHost(t).c.Boots
	var pending sync.WaitGroup
	for _, boot := range []csirecord.ID{boot1, boot2} {
		pending.Go(func() {
			if err := b.put(t.Context(), boot, "guest", csirecord.ID{}); err != nil {
				t.Error(err)
			}
		})
	}
	pending.Wait()
	reopened, err := OpenBoots(t.Context(), b.fs)
	if err != nil {
		t.Fatal(err)
	}
	for _, boot := range []csirecord.ID{boot1, boot2} {
		if b.known[boot] != "guest" || reopened.known[boot] != "guest" {
			t.Fatalf("shared boot lost %s", boot)
		}
	}
}

// peer is a second view of the same volume, sharing the writer's records.
type peer struct {
	*Backend
	auth *nfsfront.Authority
	gate *Gate
}

func (h *host) startPeer(records *csirecord.Store) *peer {
	h.t.Helper()
	p := &peer{auth: nfsfront.NewAuthority(), gate: &Gate{}}
	c := Config{Volume: volA, View: readerView, ReadOnly: true, Worker: "r0", Closure: strings.Repeat("ab", 32),
		Records: records, Claims: h.claims, Gate: p.gate, Authority: p.auth, Drop: func(context.Context) error { return nil },
		Export: netip.MustParseAddrPort("127.0.0.2:20491"), RootFileID: 77, Health: func() Health { return h.health },
		Stop: csihostapi.StopKilled, Retry: h.c.Retry, Log: h.log,
		Peers: []Peer{{Name: testView, ReadOnly: false}}}
	b, err := New(c)
	if err != nil {
		h.t.Fatal(err)
	}
	p.Backend = b
	return p
}

func (p *peer) settle(t *testing.T) {
	t.Helper()
	if err := p.step(func() error { return p.Backend.settle(t.Context()) }); err != nil {
		t.Fatal("peer settle:", err)
	}
}

func (p *peer) status(t *testing.T) csihostapi.StatusResult {
	t.Helper()
	st, err := p.Status(t.Context(), volA, readerView)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestSeveralViewsExclusiveStage: two whole-volume views share one daemon's records.
// Only one stage of the volume exists at a time. The other view answers as unstaged
// and refuses Stage. After the first ends, the second may stage. A restart readopts
// only the recorded view.
func TestSeveralViewsExclusiveStage(t *testing.T) {
	h := newHost(t)
	h.c.Peers = []Peer{{Name: readerView, ReadOnly: true}}
	records := h.c.Records
	reader := h.startPeer(records)
	h.mustSettle()
	reader.settle(t)

	if st := reader.status(t); st.ReadOnly != true || st.Stage != nil || st.Answer != csihostapi.AnswerRefusing {
		t.Fatalf("reader before a stage: %+v", st)
	}
	s := h.mustStage(boot1)
	h.want("writer staged", "", csihostapi.AnswerServing)
	if st := reader.status(t); st.Stage != nil || st.Answer != csihostapi.AnswerRefusing {
		t.Fatalf("reader while the writer is staged: %+v", st)
	}
	_, err := reader.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: readerView, Boot: boot1, Mode: csirecord.MultiNodeReaderOnly, Authority: reader.status(t).Authority})
	wantErr(t, "reader Stage beside the writer", err, csirecord.ErrStaged)
	if _, serving := reader.auth.Serving(); serving {
		t.Fatal("the reader served beside the writer")
	}

	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}
	h.mustSettle()
	reader.settle(t)
	rst, err := reader.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: readerView, Boot: boot1, Mode: csirecord.MultiNodeReaderOnly, Authority: reader.status(t).Authority})
	if err != nil {
		t.Fatal(err)
	}
	reader.settle(t)
	if st := reader.status(t); st.Stage == nil || st.Stage.View != readerView || !st.Stage.ReadOnly || st.Answer != csihostapi.AnswerServing {
		t.Fatalf("reader staged: %+v", st)
	}
	if st := h.status(); st.Stage != nil || st.Answer != csihostapi.AnswerRefusing {
		t.Fatalf("writer while the reader is staged: %+v", st)
	}
	if _, serving := h.auth.Serving(); serving {
		t.Fatal("the writer served beside the reader")
	}

	h.checkReaderRestart(rst.Stage)
}

// A new lifetime of both views: only the recorded reader is served.
func (h *host) checkReaderRestart(generation uint64) {
	t := h.t
	t.Helper()
	h.lives++
	opened, err := csirecord.Open(t.Context(), h.disk, h.claims, tid(100+h.lives))
	if err != nil {
		t.Fatal(err)
	}
	h.gate, h.auth = &Gate{}, nfsfront.NewAuthority()
	wc := h.config(opened)
	wc.Peers = []Peer{{Name: readerView, ReadOnly: true}}
	wb, err := New(wc)
	if err != nil {
		t.Fatal(err)
	}
	h.Backend = wb
	reader := h.startPeer(opened)
	h.mustSettle()
	reader.settle(t)
	if st := reader.status(t); st.Stage == nil || st.Stage.Generation != generation || st.Answer != csihostapi.AnswerServing {
		t.Fatalf("reader after restart: %+v", st)
	}
	if st := h.status(); st.Stage != nil || st.Answer != csihostapi.AnswerRefusing {
		t.Fatalf("writer after restart: %+v", st)
	}
}

// TestSeveralViewsUnknownStage: a recorded stage of a view this daemon does not
// serve still refuses the start. Serving on would leave that stage without an export.
func TestSeveralViewsUnknownStage(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	c := h.config(h.open())
	c.View = readerView
	c.ReadOnly = true
	c.Peers = []Peer{{Name: "other", ReadOnly: false}}
	if _, err := New(c); err == nil || !strings.Contains(err.Error(), "does not serve") {
		t.Fatalf("unknown recorded view: %v", err)
	}
}

// TestSeveralViewsKindChanged: a peer whose recorded kind changed refuses the start,
// as the primary view does.
func TestSeveralViewsKindChanged(t *testing.T) {
	h := newHost(t)
	h.c.Peers = []Peer{{Name: readerView, ReadOnly: true}}
	records := h.c.Records
	reader := h.startPeer(records)
	h.mustSettle()
	reader.settle(t)
	if _, err := reader.Stage(t.Context(), csirecord.StageRequest{Volume: volA, View: readerView, Boot: boot1, Mode: csirecord.MultiNodeReaderOnly, Authority: reader.status(t).Authority}); err != nil {
		t.Fatal(err)
	}
	c := h.config(h.open())
	c.View = readerView
	c.ReadOnly = false
	c.Peers = []Peer{{Name: testView}}
	if _, err := New(c); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("reader kind changed under a stage: %v", err)
	}
}
