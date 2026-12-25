package collateral

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding E3, closed: after the stop the inventory was corrected, and the view is in the
// other guest. There is no answer about it any more, by the name of the view. With the
// inventory of the stop, or one of a later launch that says nothing else about it, there is.
func TestARecordedStopRepeatsNoWrongView(t *testing.T) {
	t.Parallel()
	r, h := newRig(t), &calls{}
	r.second(func(g string) string { return g })
	other := fencebroker.NewMemStore()
	if err := other.Put(fencebroker.AllowlistPath, r.raw); err != nil {
		t.Fatal(err)
	}
	both, err := fencebroker.WithCopy(r.store(), other)
	if err != nil {
		t.Fatal(err)
	}
	b := r.broker(both, h)
	if res, err := b.Submit(t.Context(), r.request()); err != nil || res.Outcome != fencebroker.Completed {
		t.Fatalf("%v %v", res.Outcome, err)
	}
	doc := string(must(r.source.read(r.inventory)))
	swap := func(pairs ...string) string { return strings.NewReplacer(pairs...).Replace(doc) }
	q := codec.StopQuestion{Run: uid(run), Attempt: uid(1), Promise: record.Hash{2}, Nonce: record.Hash{1}, Target: r.req.Target, Views: []record.UUID{uid(view)}}
	later := swap(text(uid(launch)), text(uid(0xe8)), text(uid(incarnation)), text(uid(0xe0)), text(uid(view)), text(uid(0xe1)))
	r.put(r.inventory, later)
	if _, err := b.RecordedStop(t.Context(), q); !errors.Is(err, fencebroker.ErrCollateral) || !strings.Contains(err.Error(), "not granted") {
		t.Errorf("a later launch that nobody granted: %v", err)
	}
	fresh := codec.NodeLaunch{Node: uid(node), Incarnation: uid(0xe0), Launch: uid(0xe8)}
	if err := b.AuthorizeRecoveryLaunch(t.Context(), uid(vm), fresh, record.Artifact{Kind: 6, ID: uid(0xe3), Length: 1, SHA256: record.Hash{1}}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		doc  string
		want error
	}{
		"as at the stop":         {doc, nil},
		"corrected":              {swap(text(uid(view)), text(uid(view+1)), text(uid(view+1)), text(uid(view))), codec.ErrViews},
		"a later launch with it": {swap(text(uid(launch)), text(uid(0xe8)), text(uid(incarnation)), text(uid(0xe0))), codec.ErrViews},
		"a later launch without": {later, nil},
		"of another run":         {swap(text(uid(run)), text(uid(0xe2))), fencebroker.ErrCollateral},
		"incomplete":             {swap(`"complete":true`, `"complete":false`), fencebroker.ErrCollateral},
	} {
		r.put(r.inventory, c.doc)
		answer, err := b.RecordedStop(t.Context(), q)
		if !errors.Is(err, c.want) || (err == nil) != (c.want == nil) {
			t.Errorf("%s: %v", name, err)
		}
		if errors.Is(err, codec.ErrViews) && !strings.Contains(err.Error(), text(uid(view))) && !strings.Contains(err.Error(), fmt.Sprint(uid(view))) {
			t.Errorf("%s: the error names no view: %v", name, err)
		}
		if c.want == nil {
			s, err := codec.VerifyRecordedStop(codec.StopPins{Question: q, AllowlistSHA256: sha256.Sum256(r.raw), Allowlist: r.raw}, answer)
			if err != nil || len(s.Present) != 2 || !strings.HasSuffix(s.Evidence, " by=tester") {
				t.Errorf("%s: %+v %v", name, s, err)
			}
		}
	}
}
