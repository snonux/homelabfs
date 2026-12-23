package csihost

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

const recordLimit = 1 << 20 // docs/spec/CSI-records.md

func (h *host) recordSize() int {
	h.t.Helper()
	f, err := h.disk.Open(h.t.Context(), "records", os.O_RDONLY, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	n, err := f.ReadAt(h.t.Context(), make([]byte, recordLimit+1), 0)
	if err != nil && !errors.Is(err, io.EOF) {
		h.t.Fatal(err)
	}
	return n
}

// fill publishes until the record file has not a byte left, and returns the last one.
func (h *host) fill(s uint64) (last csirecord.PublishRequest, g uint64) {
	h.t.Helper()
	n := 0
	publish := func(length int) {
		n++
		last = h.publish(boot1, s)
		last.Target = fmt.Sprintf("/%04d%s", n, strings.Repeat("x", length-5))
		var err error
		if g, err = h.Publish(h.t.Context(), last); err != nil {
			h.t.Fatal(n, err)
		}
	}
	publish(4000)
	before := h.recordSize()
	publish(4000)
	entry := h.recordSize() - before + 2 // the generation's digits grow
	for recordLimit-h.recordSize() > 2*entry {
		publish(4000)
	}
	publish((recordLimit-h.recordSize())/2 - (entry - 4000))
	overhead := entry - 4000
	publish(recordLimit - h.recordSize() - overhead)
	return last, g
}

// TestFullRecordFile: a mark that does not fit in the file means JUKEBOX, not IO, and the
// stage is not served although the store works and the claim is back. Once there is room the
// mark is written, and then IO begins.
func TestFullRecordFile(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	last, g := h.fill(s)
	if free := recordLimit - h.recordSize(); free < 0 || free >= len(`"Refused":true,`) {
		t.Fatal(free, "bytes free")
	}
	h.lose()
	h.find(false)
	h.want("no room", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	h.claims.ClaimStore = h.memory
	for range 2 {
		wantErr(t, "settle", h.settleNow(), csirecord.ErrExhausted)
		h.want("claim back", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	}
	cur, _ := h.current()
	last.Authority = cur.Authority
	if err := h.Unpublish(t.Context(), last, g); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "settle with room", h.settleNow(), csirecord.ErrRefused)
	h.want("room", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	if !h.marked() {
		t.Fatal("IO without the mark")
	}
}
