package csihost

import (
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Exercise two publication backends with separate record files and export
// authorities. No VM observer or real mounts are involved.
func sharedHost(t *testing.T, store csirecord.ClaimStore, worker string, id byte) *host {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := csirecord.Create(t.Context(), disk, testCluster, tid(id), worker); err != nil {
		t.Fatal(err)
	}
	records, err := csirecord.Open(t.Context(), disk, store, tid(id+100))
	if err != nil {
		t.Fatal(err)
	}
	h := &host{t: t, disk: disk, health: Serving}
	c := h.config(records)
	c.Launches = nil // h.config otherwise wraps a nil *fakeLaunches in the interface.
	c.Claims, c.Worker, c.ReadOnly = store, worker, true
	h.Backend, err = New(c)
	if err != nil {
		t.Fatal(err)
	}
	h.mustSettle()
	return h
}

func TestSharedReaderBackends(t *testing.T) {
	ctx := t.Context()
	store := csirecord.SharedReaders(csirecord.NewMemoryClaims(testCluster))
	if err := csirecord.ProvisionClaim(ctx, store, volA); err != nil {
		t.Fatal(err)
	}
	a, b := sharedHost(t, store, "r0", 2), sharedHost(t, store, "r1", 3)
	stage := func(h *host, boot csirecord.ID) uint64 {
		t.Helper()
		r := h.request(boot)
		r.Mode = csirecord.MultiNodeReaderOnly
		st, err := h.Stage(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return st.Stage
	}
	first, second := stage(a, boot1), stage(b, boot2)
	for _, h := range []*host{a, b} {
		c, err := h.Claim(ctx, volA)
		if err != nil || len(c.Readers) != 2 {
			t.Fatalf("claim %+v: %v", c, err)
		}
		h.want("both readers", "", csihostapi.AnswerServing)
	}
	if err := a.unstage(boot1, first); err != nil {
		t.Fatal(err)
	}
	b.want("peer left", "", csihostapi.AnswerServing)
	if err := b.unstage(boot2, second); err != nil {
		t.Fatal(err)
	}
	c, err := b.Claim(ctx, volA)
	if err != nil || c.Highest != second || len(c.Readers) != 0 {
		t.Fatalf("final claim %+v: %v", c, err)
	}
}
