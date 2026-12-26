package normalnode

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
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
