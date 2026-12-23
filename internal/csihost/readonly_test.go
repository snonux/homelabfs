package csihost

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// lifeAs begins a daemon lifetime whose view is read-only or not.
func (h *host) lifeAs(readOnly bool) error {
	h.t.Helper()
	c := h.config(h.open())
	c.ReadOnly = readOnly
	b, err := New(c)
	if err == nil {
		h.Backend = b
	}
	return err
}

func (h *host) mustLiveAs(readOnly bool) {
	h.t.Helper()
	if err := h.lifeAs(readOnly); err != nil {
		h.t.Fatal(err)
	}
	h.mustSettle()
}

// TestReadOnlyView: a read-only view is staged and published only as such, and Status says
// which kind it is.
func TestReadOnlyView(t *testing.T) {
	for _, readOnly := range []bool{true, false} {
		h := newHost(t)
		h.mustLiveAs(readOnly)
		good, bad := csirecord.SingleNodeWriter, csirecord.MultiNodeReaderOnly
		if readOnly {
			good, bad = bad, good
		}
		if st := h.status(); st.ReadOnly != readOnly {
			t.Fatalf("status %+v", st)
		}
		r := h.request(boot1)
		r.Mode = bad
		_, err := h.Stage(t.Context(), r)
		wantErr(t, "Stage as "+string(bad), err, csirecord.ErrModeRefused)
		if _, ok := h.current(); ok || h.claim().Worker != "" {
			t.Fatal("a refused Stage left something")
		}
		r.Mode = good
		st, err := h.Stage(t.Context(), r)
		if err != nil {
			t.Fatal(err)
		}
		p := h.publish(boot1, st.Stage)
		p.Mode = bad
		_, err = h.Publish(t.Context(), p)
		wantErr(t, "Publish as "+string(bad), err, csirecord.ErrModeRefused)
		p.Mode = good
		if _, err := h.Publish(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if st := h.want("staged", "", csihostapi.AnswerServing); st.Stage == nil || st.Stage.ReadOnly != readOnly {
			t.Fatalf("status %+v", st)
		}
	}
}

// TestViewKindChangedUnderAStage: a daemon whose configuration has the other kind than the
// recorded stage does not start. Otherwise a mount that promised read-only could write, or a
// pod that writes would get ROFS. After the stage's end the kind may change.
func TestViewKindChangedUnderAStage(t *testing.T) {
	for _, was := range []bool{true, false} {
		h := newHost(t)
		h.mustLiveAs(was)
		r := h.request(boot1)
		if was {
			r.Mode = csirecord.MultiNodeReaderOnly
		}
		st, err := h.Stage(t.Context(), r)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.lifeAs(!was); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("read-only %v changed under a stage: %v", was, err)
		}
		h.mustLiveAs(was)
		if err := h.unstage(boot1, st.Stage); err != nil {
			t.Fatal(err)
		}
		h.mustLiveAs(!was)
	}
}

// TestPublishKindBeforeReady: the backend itself refuses a mode of the other kind, and does
// so whatever state it is in. The record store alone would refuse it only once it is asked.
func TestPublishKindBeforeReady(t *testing.T) {
	h := newHost(t)
	h.mustLiveAs(false)
	st, err := h.Stage(t.Context(), h.request(boot1))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.lifeAs(false); err != nil { // not settled, so not ready
		t.Fatal(err)
	}
	p := h.publish(boot1, st.Stage)
	if _, err := h.Publish(t.Context(), p); err == nil || errors.Is(err, csirecord.ErrModeRefused) {
		t.Fatal("before it is ready:", err)
	}
	p.Mode = csirecord.MultiNodeReaderOnly
	_, err = h.Publish(t.Context(), p)
	wantErr(t, "Publish as a reader", err, csirecord.ErrModeRefused)
}
