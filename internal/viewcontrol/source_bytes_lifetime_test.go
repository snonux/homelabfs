package viewcontrol

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Source bytes are a lifetime budget of the volume (task lv4).
//
// The controlled_received rig's 26th MKDIR after 1 CREATE, 25 MKDIRs and 25
// RMDIRs was refused (bt4 review 1). Nothing was leaked by the guest, the
// provider or the view controller: the source cut every admission captures
// is the whole applied catalog plus every payload (fsservice captureState),
// and the bounded store's catalog only grows (docs/spec/Storage-
// implementation.md): it keeps one receipt per applied operation from slot
// one, the descriptor and afterimage of every object ever created (nothing
// calls Reclaim), a tombstone for every removed name and every handle pin,
// released ones included. permit.CheckSource refuses a mutation whose
// post-effect catalog would not fit Bounds.SourceBytes, before any journal
// append. That rig, like this package's default rig, enrolls 64 KiB.
//
// So Bounds.SourceBytes bounds the mutations of a volume's lifetime, not its
// live tree: a directory that was made and removed again costs the same
// bytes for ever. The committed zq3 spec enrolls 6 MiB.
//
// Which CALL meets the limit first decides how the mount fails. A MKDIR is
// refused cleanly: a NoSpace result, nothing changed (the rig's -28 with the
// default provider limits). A FORGET of a last lookup also appends a receipt
// (its pin release), about 140 bytes; when that is the CALL that no longer
// fits, its claim stays PENDING for good and every later CALL of the session
// is rejected WouldBlock (the rig's never-answered cell, read as EIO, in the
// runs with zq3's provider limits: their catalog was 7 bytes longer, three
// timestamps being wider, so the 51st FORGET crossed the line there and the
// 26th MKDIR in the others; no provider limit is the one that is reached).

// lv4World is the default rig with the given Bounds.SourceBytes, the zq3
// guest model on it and one root process that uses mount 0.
func lv4World(t *testing.T, sourceBytes int64) (*zq3Guest, *zq3Proc) {
	t.Helper()
	r := newRig(t, func(c *Config) {
		b := &c.Authorization.Enrollment.Bounds
		// 16 cuts keep LedgerBytes' 3 x SourceBytes x Sources term inside the
		// default ledger at the larger size; the workload holds one cut.
		b.Sources, b.SourceBytes = 16, sourceBytes
	})
	w := newZQ3World(r, zq3GuestWindow)
	w.begin("lv4")
	return w.g[0], w.spawn(0, 0, nil)
}

// lv4Pair is one mkdir and rmdir of a new name under the root as the guest
// sends them once its dentries are dropped at once (bt4): MKDIR and the
// FORGET of its grant, then the rmdir's LOOKUP, RMDIR and FORGET. It returns
// false, with nothing changed, when the MKDIR is refused NoSpace.
func lv4Pair(g *zq3Guest, p *zq3Proc, n string) bool {
	forget := func(c guestbridge.Capability) {
		g.call(p, "FORGET", map[string]any{"object": c, "count": 1})
	}
	made := g.call(p, "MKDIR", map[string]any{"parent": g.root, "name": name(n), "mode": 0750, "umask": 0}, "OK", "NoSpace")
	if made.Code != "OK" {
		return false
	}
	forget(made.Capabilities[0])
	found := g.call(p, "LOOKUP", map[string]any{"parent": g.root, "name": name(n)})
	g.call(p, "RMDIR", map[string]any{"parent": g.root, "name": name(n)})
	forget(found.Capabilities[0])
	return true
}

// lv4SourceBytes is the size of the current source cut: a read admission
// captures and remembers it, and it is the largest one retained because the
// catalog never shrinks.
func lv4SourceBytes(g *zq3Guest, p *zq3Proc) int {
	g.getattr(p, g.root)
	c := g.w.r.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	size := 0
	for _, source := range c.state.Sources {
		size = max(size, len(source.State))
	}
	return size
}

// lv4Fill makes and removes up to limit directories and returns the source
// cut's size before the first pair and after each completed one. It stops
// early at the first MKDIR refused NoSpace.
func lv4Fill(t *testing.T, sourceBytes int64, limit int) []int {
	t.Helper()
	g, p := lv4World(t, sourceBytes)
	sizes := []int{lv4SourceBytes(g, p)}
	for i := 0; i < limit && lv4Pair(g, p, fmt.Sprintf("lv4-%03d", i)); i++ {
		sizes = append(sizes, lv4SourceBytes(g, p))
	}
	return sizes
}

// lv4Send allocates and sends one CALL without judging its answer, and
// returns its claim and the CALL reply's status and code.
func lv4Send(g *zq3Guest, p *zq3Proc, op string, args map[string]any) (guestbridge.Claim, string, string) {
	r := g.w.r
	r.t.Helper()
	g.retireWhileFull()
	raw, err := canonical(args)
	must(r.t, err)
	intent := guestbridge.Intent{Opcode: op, Args: raw}
	r.next[g.d]++
	claim := g.claim(r.next[g.d], intent)
	must(r.t, r.providers[g.d].Allocate(r.t.Context(), r.scopes[g.d], claim))
	reply, err := r.execute(g.d, "CALL", guestbridge.Call{Claim: claim, Credentials: p.cred, Intent: intent})
	must(r.t, err)
	var admitted struct{ Status, Code string }
	must(r.t, json.Unmarshal(reply, &admitted))
	return claim, admitted.Status, admitted.Code
}

// lv4HeldGrants makes directories under the root until a MKDIR is refused
// NoSpace and returns their grants, none forgotten: less than one MKDIR's
// cost is then left of the source bytes.
func lv4HeldGrants(g *zq3Guest, p *zq3Proc) []guestbridge.Capability {
	var held []guestbridge.Capability
	for i := 0; i < 200; i++ {
		made := g.call(p, "MKDIR", map[string]any{"parent": g.root, "name": name(fmt.Sprintf("lv4-%03d", i)), "mode": 0750, "umask": 0}, "OK", "NoSpace")
		if made.Code != "OK" {
			return held
		}
		held = append(held, made.Capabilities[0])
	}
	g.w.r.t.Fatalf("200 MKDIRs fit the source bytes")
	return nil
}

// TestForgetAtSourceLimitWedgesSession records a defect found by lv4; it
// asserts today's behaviour so that the follow-up's fix has a test to turn
// round. With less than one MKDIR's cost left of the source bytes, the
// grants of the directories made so far are forgotten one by one. Each
// FORGET appends its pin release's receipt, so one of them no longer fits.
// It should then either succeed (a cleanup the guest prepaid) or get a
// terminal result. Instead its claim stays PENDING in stage PREPARING, its
// QUERY is answered with Permission, and the session's next CALL, a plain
// GETATTR of the root, is rejected WouldBlock: the mount is dead, as the
// controlled_received rig saw it with zq3's provider limits.
func TestForgetAtSourceLimitWedgesSession(t *testing.T) {
	g, p := lv4World(t, 64<<10)
	r := g.w.r
	held := lv4HeldGrants(g, p)
	for i, grant := range held {
		claim, status, code := lv4Send(g, p, "FORGET", map[string]any{"object": grant, "count": 1})
		if status != "ADMITTED" {
			t.Fatalf("FORGET %d: CALL answered %s %s", i, status, code)
		}
		raw, err := r.execute(g.d, "QUERY", map[string]any{"claim": claim})
		if err == nil {
			var q zq3Query
			must(t, json.Unmarshal(raw, &q))
			if q.Status != "TERMINAL" || q.Result.Code != "OK" {
				t.Fatalf("FORGET %d: QUERY %s %s", i, q.Status, q.Result.Code)
			}
			g.account(p, claim.Number, q.Result)
			continue
		}
		state, stateErr := r.providers[g.d].Resolve(t.Context(), r.scopes[g.d], claim)
		must(t, stateErr)
		if !errors.Is(err, fsapi.Permission) || state.Status != "PENDING" {
			t.Fatalf("FORGET %d at the source limit: QUERY error %v, claim %s; recorded: Permission, PENDING", i, err, state.Status)
		}
		if _, status, code = lv4Send(g, p, "GETATTR", map[string]any{"object": g.root}); status != "REJECTED" || code != "WouldBlock" {
			t.Fatalf("GETATTR after the stuck FORGET: %s %s; recorded: REJECTED WouldBlock", status, code)
		}
		t.Logf("lv4: %d MKDIRs fit; FORGET %d of their grants stays PENDING (QUERY: %v) and the next GETATTR is REJECTED WouldBlock", len(held), i+1, err)
		return
	}
	t.Fatalf("all %d FORGETs succeeded with less than one MKDIR's cost of source bytes left", len(held))
}

// TestRemovedDirectoriesStillFillSourceBytes pins the cause of the
// controlled_received rig's refused 26th MKDIR. At that rig's 64 KiB of
// SourceBytes directories are made and removed until a MKDIR is refused
// NoSpace: every completed pair grew the source cut by the same amount
// although the tree is empty again, and the refusal comes exactly when one
// more pair no longer fits. The negative half runs more pairs than that at
// 256 KiB with every other bound unchanged, and none is refused: no other
// counter of the provider, the bridge or the view controller is involved.
//
// Under -race both sizes are a quarter (16 KiB: 6 pairs, then 64 KiB): the
// mechanism is the same and the package's race run stays short (raceSized).
func TestRemovedDirectoriesStillFillSourceBytes(t *testing.T) {
	small, large := 64<<10, 256<<10
	if raceSized() {
		small, large = small/4, large/4
	}
	sizes := lv4Fill(t, int64(small), 200)
	pairs := len(sizes) - 1
	if pairs < 4 || pairs == 200 {
		t.Fatalf("%d pairs completed at %d source bytes, want a NoSpace refusal after at least 4", pairs, small)
	}
	// The second pair is the measure: the first one also pays for the
	// process's first use of the mount.
	growth := sizes[2] - sizes[1]
	if growth <= 0 {
		t.Fatalf("pair 2 grew the source cut by %d bytes (%v)", growth, sizes)
	}
	for i := 2; i <= pairs; i++ {
		// Names and revisions keep their width here, so a pair's cost is
		// constant; a few bytes of slack allow for a number gaining a digit.
		if got := sizes[i] - sizes[i-1]; got < growth-16 || got > growth+16 {
			t.Fatalf("pair %d grew the source cut by %d bytes, pair 2 by %d (%v)", i, got, growth, sizes)
		}
	}
	if room := small - sizes[pairs]; room < 0 || room >= 2*growth {
		t.Fatalf("refused with %d bytes of room after %d pairs of %d bytes each: not the SourceBytes limit", room, pairs, growth)
	}
	t.Logf("lv4: %d mkdir+rmdir pairs fit %d source bytes (%d bytes before the first, %d after the last, %d per pair); at 6 MiB about %d pairs",
		pairs, small, sizes[0], sizes[pairs], growth, (6<<20-sizes[0])/growth)
	if more := len(lv4Fill(t, int64(large), pairs+8)) - 1; more != pairs+8 {
		t.Fatalf("at %d source bytes pair %d was refused; at %d the refusal came after %d", large, more+1, small, pairs)
	}
}
