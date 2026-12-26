package normalnode

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/transport"
)

func TestClientSyncForeignPublication(t *testing.T) {
	c := newClientWorldWith(t, 3710, ClientOptions{Barriers: true})
	if code := c.creates(roleB, "foreign"); code != fsapi.OK {
		t.Fatal(code)
	}
	cmd := fsapi.Command{Operation: fsapi.Sync, Object: c.rootOf(roleC), Durability: fsapi.DirectoryDurability}
	r, err := c.dispatch(roleC, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if code := c.code(r); code != fsapi.OK {
		t.Fatalf("sync: %v, A: %v, C: %v", code, c.net.carriers[roleA].LastError(), c.net.carriers[roleC].LastError())
	}
	c.net.settle()
	stream := originStream(c.authority, c.nodes[roleC].launch.Node, c.clients[roleC].repl.roles.cfg.Journal)
	local, err := segment.ReadOriginLocal(t.Context(), c.disks[roleC], stream, segment.OriginLimits{})
	if err != nil || local.Torn != nil || len(local.Frames) != 1 {
		t.Fatalf("C has %d frames, torn %v: %v", len(local.Frames), local.Torn, err)
	}
	raw := local.Frames[0]
	f, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	b, ok := f.Payload.(record.NormalBarrier)
	if !ok || len(b.Cuts) != 1 || b.Cuts[0].Selected.Slot.Serial != 1 || c.published() != 1 {
		t.Fatal("wrong sync cut")
	}
	ref, err := record.NormalReference(raw)
	if kept, ok := c.closureOfA().recipient.Barrier(ref); err != nil || !ok || !bytes.Equal(kept, raw) {
		t.Fatal("A did not retain the exact barrier")
	}
	for _, s := range b.Sources {
		if s.Holder == c.nodes[roleB].launch && s.Through == uint64(c.frames(roleB)) {
			return
		}
	}
	t.Fatal("sync omitted B's publication")
}

func TestClientSyncOffByDefault(t *testing.T) {
	c := newClientWorldWith(t, 3711, ClientOptions{})
	cmd := fsapi.Command{Operation: fsapi.Sync, Object: c.rootOf(roleC), Durability: fsapi.DirectoryDurability}
	if _, err := c.dispatch(roleC, cmd); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("Sync without option: %v", err)
	}
}

func TestClientSyncLostCut(t *testing.T) {
	c := newClientWorldWith(t, 3712, ClientOptions{Barriers: true, HolderWait: time.Hour})
	c.writes(roleB, "foreign")
	var held atomic.Bool
	c.net.lose.set(func(f transport.Frame) bool {
		msg, _ := record.DecodeControl(f.Body)
		if _, ok := msg.Payload.(record.BarrierCut); ok {
			held.Store(true)
			return true
		}
		return false
	})
	q, err := c.dispatch(roleC, fsapi.Command{Operation: fsapi.Sync, Object: c.rootOf(roleC), Durability: fsapi.DirectoryDurability})
	if err != nil {
		t.Fatal(err)
	}
	c.until("BARRIER cut", held.Load)
	c.away(roleC, c.ac)
	if c.code(q) == fsapi.OK {
		t.Fatal("Sync succeeded without a cut")
	}
	next := c.queue(roleB, "after")
	now := time.Now()
	for range 2 {
		if err := c.closureOfA().checkHolder(func() time.Time { return now }, time.Second); err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Hour)
	}
	c.net.settle()
	c.until("refusal behind the lost cut", func() bool { return completed(next) })
	if code := c.code(next); code != fsapi.Unavailable || c.published() != 1 || c.quiescent() {
		t.Fatalf("after lost cut: code %v, slot %d, quiescent %t", code, c.published(), c.quiescent())
	}
}

func TestClientSyncScope(t *testing.T) {
	c := newClientWorldWith(t, 3713, ClientOptions{Barriers: true})
	c.writes(roleB, "foreign")
	obj, code := c.looksUp(roleC, "foreign")
	if code != fsapi.OK {
		t.Fatal(code)
	}
	for _, mode := range []fsapi.DurabilityRequest{fsapi.DirectoryDurability, fsapi.FileDurability, fsapi.DataDurability} {
		want := fsapi.OK
		if mode == fsapi.DirectoryDurability {
			want = fsapi.Invalid
		}
		got := c.callsAs(roleC, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Sync, Object: obj, Durability: mode})
		if got.Code != want {
			t.Fatalf("mode %d: %v", mode, got.Code)
		}
	}
	if n := c.frames(roleC); n != 2 {
		t.Fatalf("frames: %d", n)
	}
	c.writes(roleB, "after")
}
