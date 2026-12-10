package viewcontrol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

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
// At the limit a volume degrades cleanly (task mv4). A MKDIR or any other
// mutation is refused: a NoSpace result, nothing changed (the rig's -28). A
// FORGET of a last lookup also appends a receipt (its pin release), about
// 137 bytes of catalog, but it always fits: permit.CheckSource keeps room
// for the release of every pin that is still active, so the operation that
// takes a pin pays for its release in advance and no other mutation can use
// those bytes (storage.ProjectedSourceBytes, reserveReleases).
//
// Before mv4 nothing was kept back, so whichever CALL met the limit first
// decided how the mount failed. When it was a FORGET, the refusal came at
// apply time, after the plan was protected: the claim stayed PENDING for
// good and every later CALL of the session was rejected WouldBlock (the
// rig's never-answered cell, read as EIO, in the runs with zq3's provider
// limits: their catalog was 7 bytes longer, three timestamps being wider, so
// the 51st FORGET crossed the line there and the 26th MKDIR in the others;
// no provider limit is the one that is reached).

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

// lv4Chmod is the smallest mutation the model has: a SETATTR of the root's
// mode, different each time so that it is never a no-op. It reports whether
// it was applied; the other answer is NoSpace.
func lv4Chmod(g *zq3Guest, p *zq3Proc, i int) bool {
	attributes := map[string]any{"mode": 0750 + i%2*5, "uid": nil, "gid": nil, "atime": nil, "mtime": nil, "atime_now": false, "mtime_now": false}
	return g.call(p, "SETATTR", map[string]any{"object": g.root, "attributes": attributes}, "OK", "NoSpace").Code == "OK"
}

// lv4ChmodsUntilFull changes the root's mode until a SETATTR is refused
// NoSpace and returns how many were applied: no mutation fits afterwards.
func lv4ChmodsUntilFull(g *zq3Guest, p *zq3Proc) int {
	for i := 0; i < 2000; i++ {
		if !lv4Chmod(g, p, i) {
			return i
		}
	}
	g.w.r.t.Fatalf("2000 SETATTRs fit the source bytes")
	return 0
}

// lv4Forget sends one FORGET of a grant and returns "" when it ended
// TERMINAL OK, otherwise a description of how it ended: the pre-mv4 defect
// shows as a QUERY error and a claim that stays PENDING.
func lv4Forget(g *zq3Guest, p *zq3Proc, grant guestbridge.Capability) string {
	g.w.r.t.Helper()
	return lv4Outcome(g, p, "FORGET", map[string]any{"object": grant, "count": 1})
}

// lv4Outcome sends one CALL and returns "" when it ended TERMINAL OK (its
// result is then accounted like g.call's), otherwise how it ended.
func lv4Outcome(g *zq3Guest, p *zq3Proc, op string, args map[string]any) string {
	r := g.w.r
	r.t.Helper()
	claim, status, code := lv4Send(g, p, op, args)
	if status != "ADMITTED" {
		return fmt.Sprintf("CALL answered %s %s", status, code)
	}
	raw, err := r.execute(g.d, "QUERY", map[string]any{"claim": claim})
	if err != nil {
		state, stateErr := r.providers[g.d].Resolve(r.t.Context(), r.scopes[g.d], claim)
		must(r.t, stateErr)
		return fmt.Sprintf("QUERY error %v, claim %s", err, state.Status)
	}
	var q zq3Query
	must(r.t, json.Unmarshal(raw, &q))
	if q.Status != "TERMINAL" || q.Result.Code != "OK" {
		return fmt.Sprintf("QUERY %s %s", q.Status, q.Result.Code)
	}
	g.account(p, claim.Number, q.Result)
	return ""
}

// lv4LimitBytes is the SourceBytes the limit tests enroll: the rig's 64 KiB,
// a quarter of it under -race (raceSized), where the mechanism is the same.
func lv4LimitBytes() int {
	if raceSized() {
		return 16 << 10
	}
	return 64 << 10
}

// TestForgetAtSourceLimitStillSucceeds is the turned-round record of the
// defect lv4 found (task mv4; it was TestForgetAtSourceLimitWedgesSession).
// Directories are made, their grants held, until a MKDIR is refused NoSpace,
// and then the root's mode is changed until that small mutation is refused
// too: nothing but cleanup fits any more. Every held grant is then forgotten,
// and each FORGET, which appends its pin release's receipt, ends TERMINAL OK.
// Afterwards the volume is still full for mutations (MKDIR: NoSpace) and the
// session still answers a GETATTR. Before mv4 a FORGET here stayed PENDING,
// its QUERY answered Permission and the GETATTR was REJECTED WouldBlock.
func TestForgetAtSourceLimitStillSucceeds(t *testing.T) {
	g, p := lv4World(t, int64(lv4LimitBytes()))
	held := lv4HeldGrants(g, p)
	chmods := lv4ChmodsUntilFull(g, p)
	for i, grant := range held {
		if failure := lv4Forget(g, p, grant); failure != "" {
			t.Fatalf("FORGET %d of %d at the source limit: %s; want TERMINAL OK", i+1, len(held), failure)
		}
	}
	// A real release receipt is a few bytes shorter than the widest one that
	// was kept back for it, so the FORGETs hand a little room to mutations:
	// use it up before asking for the refusal.
	after := lv4ChmodsUntilFull(g, p)
	g.call(p, "MKDIR", map[string]any{"parent": g.root, "name": name("lv4-late"), "mode": 0750, "umask": 0}, "NoSpace")
	g.getattr(p, g.root)
	t.Logf("mv4: %d MKDIRs and %d SETATTRs filled %d source bytes; all %d FORGETs ended OK, %d more SETATTRs fit, then MKDIR NoSpace and GETATTR OK",
		len(held), chmods, lv4LimitBytes(), len(held), after)
}

// TestLastReleaseAtSourceLimitStillSucceeds is the same for the other way a
// pin is let go (task sv4): the DESCRIPTION_RELEASE of an object's last
// handle when no lookup is left. Files are created, each one's object grant
// forgotten at once so that its open description alone holds the pin, until
// a CREATE is refused NoSpace; then SETATTRs use up what a mutation may
// still take. Every description is then closed and released: each
// DESCRIPTION_RELEASE journals its pin's release (the cut grows by a
// receipt) and ends TERMINAL OK. Afterwards the volume is still full for
// mutations and the session still answers a GETATTR.
func TestLastReleaseAtSourceLimitStillSucceeds(t *testing.T) {
	g, p := lv4World(t, int64(lv4LimitBytes()))
	var held []guestbridge.Capability
	for i := 0; i < 200; i++ {
		made := g.call(p, "CREATE", map[string]any{"parent": g.root, "name": name(fmt.Sprintf("lv4-%03d", i)), "mode": 0640, "umask": 0, "flags": flags("READWRITE", true)}, "OK", "NoSpace")
		if made.Code != "OK" {
			break
		}
		g.call(p, "FORGET", map[string]any{"object": made.Capabilities[0], "count": 1})
		held = append(held, made.Capabilities[1])
	}
	if len(held) < 4 || len(held) == 200 {
		t.Fatalf("%d CREATEs fit the source bytes, want a NoSpace refusal after at least 4", len(held))
	}
	chmods := lv4ChmodsUntilFull(g, p)
	for i, description := range held {
		before := lv4SourceBytes(g, p)
		if failure := lv4Outcome(g, p, "DESCRIPTION_CLOSE", map[string]any{"description": description, "process": p.cred.Process, "close_sequence": i + 1}); failure != "" {
			t.Fatalf("DESCRIPTION_CLOSE %d of %d at the source limit: %s; want TERMINAL OK", i+1, len(held), failure)
		}
		if failure := lv4Outcome(g, p, "DESCRIPTION_RELEASE", map[string]any{"description": description, "release_sequence": i + 1}); failure != "" {
			t.Fatalf("DESCRIPTION_RELEASE %d of %d at the source limit: %s; want TERMINAL OK", i+1, len(held), failure)
		}
		if after := lv4SourceBytes(g, p); after <= before {
			t.Fatalf("DESCRIPTION_RELEASE %d left the source cut at %d bytes (%d before): it released no pin", i+1, after, before)
		}
	}
	after := lv4ChmodsUntilFull(g, p)
	g.call(p, "MKDIR", map[string]any{"parent": g.root, "name": name("lv4-late"), "mode": 0750, "umask": 0}, "NoSpace")
	g.getattr(p, g.root)
	t.Logf("sv4: %d CREATEs and %d SETATTRs filled %d source bytes; all %d last DESCRIPTION_RELEASEs ended OK, %d more SETATTRs fit, then MKDIR NoSpace and GETATTR OK",
		len(held), chmods, lv4LimitBytes(), len(held), after)
}

// TestMutationsCannotUseForgetReserve is the negative half of mv4: the room
// kept for pin releases is not available to anything else. With grants held
// and the volume full for mutations, the bytes still free are measured. They
// are enough for several SETATTRs, and for the release receipt of every held
// grant, yet SETATTR and MKDIR are both refused NoSpace. Without the reserve
// less than one SETATTR's cost would be free here.
func TestMutationsCannotUseForgetReserve(t *testing.T) {
	limit := lv4LimitBytes()
	g, p := lv4World(t, int64(limit))
	before := lv4SourceBytes(g, p)
	if !lv4Chmod(g, p, 1) {
		t.Fatal("the first SETATTR was refused")
	}
	chmod := lv4SourceBytes(g, p) - before
	held := lv4HeldGrants(g, p)
	lv4ChmodsUntilFull(g, p)
	full := lv4SourceBytes(g, p)
	room := limit - full
	if chmod <= 0 || len(held) < 4 || room < 3*chmod {
		t.Fatalf("%d bytes free with %d grants held, a SETATTR costs %d: no reserve was kept", room, len(held), chmod)
	}
	if lv4Chmod(g, p, 0) || lv4Chmod(g, p, 1) {
		t.Fatalf("a SETATTR (%d bytes) used the %d bytes kept for %d pin releases", chmod, room, len(held))
	}
	g.call(p, "MKDIR", map[string]any{"parent": g.root, "name": name("lv4-late"), "mode": 0750, "umask": 0}, "NoSpace")
	if failure := lv4Forget(g, p, held[0]); failure != "" {
		t.Fatalf("FORGET at the source limit: %s", failure)
	}
	release := lv4SourceBytes(g, p) - full
	if release <= 0 || room < len(held)*release {
		t.Fatalf("%d bytes free for %d releases of %d bytes each", room, len(held), release)
	}
	t.Logf("mv4: full for mutations at %d of %d bytes with %d grants held: %d bytes kept back, a release receipt costs %d, a SETATTR %d",
		full, limit, len(held), room, release, chmod)
}

// lv4LowerSourceBytes sets the enrolled SourceBytes of a running rig. The
// rig's installed facts are compared with the controller's enrollment on
// every request, so both get the new bound.
func lv4LowerSourceBytes(r *rig, bound int) {
	r.controller.mu.Lock()
	r.controller.config.Authorization.Enrollment.Bounds.SourceBytes = int64(bound)
	r.controller.mu.Unlock()
	r.facts.mu.Lock()
	r.facts.enrollment.Bounds.SourceBytes = int64(bound)
	r.facts.mu.Unlock()
}

// TestForgetOnShortReserve covers mv4's second line of defence, for a
// catalog whose reserve is short. None filled under the reserve is, so the
// test builds what a volume filled before mv4 looks like: three grants are
// held and then SourceBytes is lowered to just above the current cut.
//
// With 200 bytes left, one release receipt fits but the reserve for all
// three does not: the FORGET still ends OK, because a release is checked
// against the plain limit (it may use whatever is left), while a SETATTR is
// refused. With 100 bytes left not even one release fits: the FORGET gets a
// terminal NoSpace, nothing changes and the session goes on answering. That
// refusal comes when the FORGET is planned (ControlledCut.checkSourcePlan);
// before mv4 it came at apply time and left the claim PENDING for good.
func TestForgetOnShortReserve(t *testing.T) {
	g, p := lv4World(t, int64(lv4LimitBytes()))
	var held []guestbridge.Capability
	for i := range 3 {
		made := g.call(p, "MKDIR", map[string]any{"parent": g.root, "name": name(fmt.Sprintf("lv4-%03d", i)), "mode": 0750, "umask": 0})
		held = append(held, made.Capabilities[0])
	}
	size := lv4SourceBytes(g, p)
	lv4LowerSourceBytes(g.w.r, size+200)
	if lv4Chmod(g, p, 1) {
		t.Fatal("a SETATTR fit 200 bytes that are short of three releases")
	}
	if failure := lv4Forget(g, p, held[0]); failure != "" {
		t.Fatalf("FORGET with 200 bytes left: %s; want TERMINAL OK", failure)
	}
	size = lv4SourceBytes(g, p)
	lv4LowerSourceBytes(g.w.r, size+100)
	// This step is the plan-time preflight's alone (sv4): the plan of a last
	// FORGET carries no effect of its own, so without plannedRelease in
	// checkSourcePlan it is admitted here like any no-effect plan, and the
	// release is refused only when it is applied.
	failure := lv4Forget(g, p, held[1])
	if strings.Contains(failure, "PENDING") {
		t.Fatalf("FORGET with 100 bytes left: %q: refused at apply time, not by checkSourcePlan's preflight of the planned release", failure)
	}
	if failure != "QUERY TERMINAL NoSpace" {
		t.Fatalf("FORGET with 100 bytes left: %q, want a terminal NoSpace", failure)
	}
	if after := lv4SourceBytes(g, p); after != size {
		t.Fatalf("the refused FORGET changed the source cut from %d to %d bytes", size, after)
	}
	// The refusal released nothing on the host: the grant is still live and
	// its pin active, which is what the Linux guest relies on when it keeps
	// the token's record after such an answer (hfs_forget_work, sv4). With
	// the bound raised again the same grant is forgotten.
	lv4LowerSourceBytes(g.w.r, lv4LimitBytes())
	if failure := lv4Forget(g, p, held[1]); failure != "" {
		t.Fatalf("FORGET of the refused grant with room again: %s; want TERMINAL OK", failure)
	}
	if after := lv4SourceBytes(g, p); after <= size {
		t.Fatalf("the repeated FORGET left the source cut at %d bytes: no pin was released", after)
	}
}

// TestNoEffectCallsOnShortReserve: a CALL that journals nothing is not
// refused for a reserve that is short (task sv4). Three directory grants and
// one open file are held, one directory is looked up a second time, and
// SourceBytes is lowered to 200 bytes above the cut: less than the release
// receipts of the four active pins need. A SETATTR is refused, as it must
// be, but every CALL that leaves the catalog alone ends OK: the LOOKUP of an
// already pinned object, a FORGET and a DESCRIPTION_RELEASE that are not the
// last reference, SYNC, DESCRIPTION_CLOSE and PROCESS_EXIT. Before sv4 each
// of them was preflighted with the reserve on and ended TERMINAL NoSpace,
// so such a volume could not even be cleaned up or read by name.
func TestNoEffectCallsOnShortReserve(t *testing.T) {
	g, p := lv4World(t, int64(lv4LimitBytes()))
	for i := range 3 {
		g.call(p, "MKDIR", map[string]any{"parent": g.root, "name": name(fmt.Sprintf("lv4-%03d", i)), "mode": 0750, "umask": 0})
	}
	file := g.call(p, "CREATE", map[string]any{"parent": g.root, "name": name("lv4-file"), "mode": 0640, "umask": 0, "flags": flags("READWRITE", true)})
	lookup := map[string]any{"parent": g.root, "name": name("lv4-000")}
	again := g.call(p, "LOOKUP", lookup)
	size := lv4SourceBytes(g, p)
	lv4LowerSourceBytes(g.w.r, size+200)
	if lv4Chmod(g, p, 1) {
		t.Fatal("a SETATTR fit 200 bytes that are short of four releases")
	}
	object, description := file.Capabilities[0], file.Capabilities[1]
	for _, c := range []struct {
		op   string
		args map[string]any
	}{
		{"LOOKUP", lookup},
		{"FORGET", map[string]any{"object": again.Capabilities[0], "count": 1}},
		{"SYNC", map[string]any{"object": object, "description": description, "scope": "FILE"}},
		{"DESCRIPTION_CLOSE", map[string]any{"description": description, "process": p.cred.Process, "close_sequence": 1}},
		{"DESCRIPTION_RELEASE", map[string]any{"description": description, "release_sequence": 1}},
		{"PROCESS_EXIT", map[string]any{"process": p.cred.Process, "exit_sequence": 1}},
	} {
		if failure := lv4Outcome(g, p, c.op, c.args); failure != "" {
			t.Errorf("%s with a short reserve: %s; want TERMINAL OK", c.op, failure)
		}
	}
	if after := lv4SourceBytes(g, g.w.spawn(0, 0, nil)); after != size {
		t.Fatalf("CALLs without effects changed the source cut from %d to %d bytes", size, after)
	}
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
