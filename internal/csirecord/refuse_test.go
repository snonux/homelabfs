package csirecord

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// marked is a host whose stage 2 has the mark, and whose claim names it. So there can be a
// claim of somebody's stage 1.
func marked(t *testing.T) (x *Store, fs *vfs.Simulator, claims *MemoryClaims, stage uint64) {
	t.Helper()
	claims = memoryClaims(t, volA)
	setClaim(t, claims, func(c *Claim) { c.Highest = 1 })
	x, fs = newHost(t, claims, "r0", 2)
	stage = mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
	mustPublish(t, x, pubReq(volA, stage, "p1", auth(102, 1)))
	want(t, x.Refuse(t.Context(), volA, stage), nil, "refuse")
	return x, fs, claims, stage
}

func recordBytes(t *testing.T, fs vfs.FS) []byte {
	t.Helper()
	f, err := fs.Open(t.Context(), recordName, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	data := make([]byte, maxRecordBytes)
	n, _ := f.ReadAt(t.Context(), data, 0)
	return data[:n]
}

// TestRefusedIsNeverServable: the store itself refuses a marked stage, in this lifetime and
// after a power cut, although the claim names it.
func TestRefusedIsNeverServable(t *testing.T) {
	ctx := t.Context()
	x, fs, claims, s := marked(t)
	a := auth(102, 1)
	want(t, x.Refuse(ctx, volA, s), nil, "refuse again")
	_, err := x.stage(ctx, stageReq(volA, boot1, a))
	want(t, err, ErrRefused, "stage")
	_, err = x.Publish(ctx, pubReq(volA, s, "p2", a))
	want(t, err, ErrRefused, "publish")
	for n := byte(110); n < 113; n++ {
		fs.Crash()
		x = reopen(t, fs, claims, n)
		err := x.Readopt(ctx, volA, auth(n, 1))
		want(t, err, ErrRefused, "readopt")
		want(t, err, ErrClaimMismatch, "readopt")
		want(t, x.Unstage(ctx, ref(volA, s), auth(n, 1), revoked), ErrStaleAuthority, "unstage in a later lifetime")
	}
	if c := mustClaim(t, claims, volA); c.Stage != s {
		t.Fatalf("claim %+v", c)
	}
}

// TestRefuseOnlyACompleteStage: nothing else has a mount that got IO.
func TestRefuseOnlyACompleteStage(t *testing.T) {
	ctx := t.Context()
	claims := &lateClaims{MemoryClaims: memoryClaims(t, volA), hold: true}
	x, _ := newHost(t, claims, "r0", 2)
	want(t, x.Refuse(ctx, volA, 1), ErrNotStaged, "no stage")
	if _, err := x.stage(ctx, stageReq(volA, boot1, auth(102, 1))); err == nil {
		t.Fatal("not interrupted")
	}
	want(t, x.Refuse(ctx, volA, 1), ErrNotStaged, "claiming")
	s := mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
	want(t, x.Refuse(ctx, volA, s+1), ErrNotStaged, "another generation")
	want(t, x.EndRefused(ctx, volA, s, true, revoked), ErrNotRefused, "end without the mark")
	want(t, x.EndRefused(ctx, volA, s+1, true, revoked), ErrUnknownGeneration, "end of a later stage")
	want(t, x.EndRefused(ctx, volA, 0, true, revoked), ErrInvalid, "no generation")
	want(t, x.EndRefused(ctx, volA, s, true, nil), ErrInvalid, "no revocation")
}

// TestRefuseAnEndingStage (task wc5): a stage that was complete gets the mark also while it is
// ending, and keeps it over a power cut. One that was abandoned never was complete.
func TestRefuseAnEndingStage(t *testing.T) {
	ctx, cut := t.Context(), errors.New("cut off")
	for _, releasing := range []bool{false, true} {
		claims := memoryClaims(t, volA)
		x, fs := newHost(t, claims, "r0", 2)
		s := mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
		state := Closing
		revoke := func(context.Context) error { return cut }
		if releasing {
			state = Releasing
			revoke = func(context.Context) error { claims.SetAvailable(false); return nil }
		}
		if err := x.Unstage(ctx, StageRef{Volume: volA, View: "music-writer", Boot: boot1, Stage: s}, auth(102, 1), revoke); err == nil {
			t.Fatal("not cut off")
		}
		claims.SetAvailable(true)
		want(t, x.Refuse(ctx, volA, s), nil, string(state))
		fs.Crash()
		x = reopen(t, fs, claims, 103)
		if cur, _ := x.Current(volA); cur.State != state || !cur.Refused {
			t.Fatalf("%+v", cur)
		}
		want(t, x.EndRefused(ctx, volA, s, false, revoked), ErrClaimNamed, "short")
		want(t, x.EndRefused(ctx, volA, s, true, revoked), nil, "long")
	}
	for _, s := range []Stage{{State: Claiming}, {State: Closing, End: Abandoned}, {State: Releasing, End: Abandoned}} {
		if s.WasComplete() {
			t.Errorf("%s %s", s.State, s.End)
		}
	}
}

// TestMarkInTheFile: without a mark the file has no new field. With one, any damage to the
// file, a mark that is spelled out as false, and no file at all are refused.
func TestMarkInTheFile(t *testing.T) {
	x, plain := newHost(t, memoryClaims(t, volA), "r0", 2)
	mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
	if bytes.Contains(recordBytes(t, plain), []byte("Refused")) {
		t.Fatal("a file without a marked stage names the mark")
	}
	_, fs, _, _ := marked(t)
	good := recordBytes(t, fs)
	mark := []byte(`"Refused":true,`)
	if bytes.Count(good, mark) != 1 {
		t.Fatalf("%s", good)
	}
	if _, err := decodeDocument(good); err != nil {
		t.Fatal(err)
	}
	for i := range good {
		bad := bytes.Clone(good)
		bad[i] ^= 1
		if _, err := decodeDocument(bad); err == nil {
			t.Fatal("accepted with a flipped bit at", i)
		}
		if _, err := decodeDocument(good[:i]); err == nil {
			t.Fatal("accepted when cut at", i)
		}
	}
	for _, other := range []string{"", `"Refused":false,`, `"Refused":true,"Refused":true,`} {
		if _, err := decodeDocument(bytes.Replace(good, mark, []byte(other), 1)); err == nil {
			t.Fatalf("accepted with %q", other)
		}
	}
	_, err := Open(t.Context(), simFS(t, vfs.Config{}), memoryClaims(t, volA), tid(110))
	want(t, err, ErrNoRecords, "no file")
}

// TestMarkStates: a stage that was never complete cannot have the mark.
func TestMarkStates(t *testing.T) {
	x, _, _, _ := marked(t)
	for _, c := range []struct {
		state State
		end   End
		ok    bool
	}{{Staged, "", true}, {Closing, Unmounted, true}, {Releasing, Rebooted, true}, {Claiming, "", false}, {Closing, Abandoned, false}} {
		s, _ := x.Current(volA)
		s.State, s.End, s.Publications = c.state, c.end, []Publication{}
		if err := s.validate(); (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.state, c.end, err)
		}
	}
}

// TestFailedRefuse: every operation of the write fails once, without and with a power cut.
// The store then says that it failed; after a reopen the mark is there or it is not.
func TestFailedRefuse(t *testing.T) {
	for _, op := range []string{"create", "write", "short", "sync", "close", "rename", "syncdir"} {
		for _, after := range []bool{false, true} {
			for _, crash := range []bool{false, true} {
				claims := memoryClaims(t, volA)
				_, sim := newHost(t, claims, "r0", 2)
				fs := &faultFS{FS: sim}
				x := reopen(t, fs, claims, 110)
				s := mustStage(t, x, stageReq(volA, boot1, auth(110, 1)))
				fs.op, fs.after = op, after
				want(t, x.Refuse(t.Context(), volA, s), ErrFailed, op)
				want(t, x.Refuse(t.Context(), volA, s), ErrFailed, op+", again")
				if cur, _ := x.Current(volA); cur.Refused {
					t.Fatal(op, "shows a mark that may not be durable")
				}
				if crash {
					sim.Crash()
				}
				x = reopen(t, fs, claims, 111)
				cur, _ := x.Current(volA)
				sim.Crash()
				if again, _ := reopen(t, fs, claims, 112).Current(volA); again.Refused != cur.Refused {
					t.Fatal(op, "opening trusted a mark that a power cut took back")
				}
				if op == "syncdir" && after && !cur.Refused {
					t.Fatal("a synced mark is lost")
				}
			}
		}
	}
}

// refusedEnds are the claims that an operator can end a refused stage under: which statement
// it needs, and whose the claim is afterwards.
var refusedEnds = []struct {
	what    string
	claim   func(*Claim)
	alone   bool
	refusal error // of the short statement
	worker  string
	highest uint64
}{
	{"names the stage", func(*Claim) {}, true, ErrClaimNamed, "", 2},
	{"another worker's", func(c *Claim) { c.Worker, c.Store = "r1", tid(3) }, false, nil, "r1", 2},
	{"free and released since", free, false, nil, "", 2},
	{"free and older", func(c *Claim) { free(c); c.Highest = 0 }, true, ErrClaimPredates, "", 0},
	{"another worker's and older", func(c *Claim) { c.Worker, c.Store, c.Stage, c.Highest = "r1", tid(3), 1, 1 }, false, nil, "r1", 1},
	{"this store's, older, only unproven", func(c *Claim) {
		c.Unproven = []Unproven{{Stage: 1, View: c.View, Boot: c.Boot}}
		c.Stage, c.View, c.Boot, c.Highest = 0, "", ID{}, 1
	}, true, ErrClaimPredates, "r0", 1},
}

// endRefusedCrashed runs EndRefused, dies at step at, loses power, and repeats it.
func endRefusedCrashed(t *testing.T, at int, after bool, kind int) (steps int) {
	t.Helper()
	e := refusedEnds[kind]
	what := fmt.Sprintf("step %d after=%v claim %s", at, after, e.what)
	_, fs, claims, s := marked(t)
	setClaim(t, claims, e.claim)
	k := &killer{at: at, after: after}
	w := &crashWorld{t: t, name: what, k: k, claims: claims, revoked: map[uint64]bool{}}
	gone := false
	revoke := func(context.Context) error {
		return k.do("revoke", func() error { gone, w.revoked[s] = true, true; return nil })
	}
	before := k.at
	k.at = 0
	x, err := Open(t.Context(), killFS{fs, k}, killClaims{claims, w}, tid(110))
	want(t, err, nil, what)
	k.n, k.at, k.names = 0, 0, nil
	if e.alone {
		want(t, x.EndRefused(t.Context(), volA, s, false, revoke), e.refusal, what+", short")
		if cur, _ := x.Current(volA); cur.State != Staged || gone {
			t.Fatalf("%s: the refused call began: %+v", what, cur)
		}
	}
	k.n, k.at, k.names = 0, before, nil
	err = x.EndRefused(t.Context(), volA, s, e.alone, revoke)
	if !k.dead {
		want(t, err, nil, what)
		return k.n
	}
	want(t, err, errKilled, what)
	k.dead, k.at = false, 0
	fs.Crash()
	x = reopen(t, killFS{fs, k}, killClaims{claims, w}, 111)
	if cur, ok := x.Current(volA); ok && !cur.Refused || !ok && !gone {
		t.Fatalf("%s: record %+v %v, revoked %v", what, cur, ok, gone)
	} else if ok {
		want(t, x.Readopt(t.Context(), volA, auth(111, 1)), ErrRefused, what)
	}
	want(t, x.EndRefused(t.Context(), volA, s, e.alone, revoke), nil, what+", repeated")
	c := mustClaim(t, claims, volA)
	if _, ok := x.Current(volA); ok || !gone || c.Worker != e.worker || c.Highest != e.highest {
		t.Fatalf("%s: claim %+v, revoked %v", what, c, gone)
	}
	return at
}

// TestCrashInEndRefused: a death at any step leaves the mark or a complete end, never a
// stage that could be served, and the repeated call completes.
func TestCrashInEndRefused(t *testing.T) {
	for kind := range refusedEnds {
		steps := endRefusedCrashed(t, 0, false, kind)
		if steps < 12 {
			t.Fatal("only", steps, "steps")
		}
		for at := 1; at <= steps; at++ {
			for _, after := range []bool{false, true} {
				endRefusedCrashed(t, at, after, kind)
			}
		}
	}
}

// unstageRefusedCrashed runs the guest's Unstage of a refused stage that the claim names
// again, dies at step at, and loses power. died is false once the call came to its end.
func unstageRefusedCrashed(t *testing.T, at int, after bool) (died bool) {
	t.Helper()
	what := fmt.Sprintf("step %d after=%v", at, after)
	claims := memoryClaims(t, volA)
	_, fs := newHost(t, claims, "r0", 2)
	k := &killer{}
	w := &crashWorld{t: t, name: what, k: k, claims: claims, revoked: map[uint64]bool{}}
	x, err := Open(t.Context(), killFS{fs, k}, killClaims{claims, w}, tid(110))
	want(t, err, nil, what)
	s := mustStage(t, x, stageReq(volA, boot1, auth(110, 1)))
	want(t, x.Refuse(t.Context(), volA, s), nil, what)
	k.n, k.at, k.after, k.names = 0, at, after, nil
	revoke := func(context.Context) error {
		return k.do("revoke", func() error { w.revoked[s] = true; return nil })
	}
	err = x.Unstage(t.Context(), ref(volA, s), auth(110, 1), revoke)
	if died = k.dead; died {
		want(t, err, errKilled, what)
	} else {
		want(t, err, ErrClaimNamed, what)
	}
	k.dead, k.at = false, 0
	fs.Crash()
	x = reopen(t, fs, claims, 111)
	if cur, ok := x.Current(volA); !ok || !cur.Refused || mustClaim(t, claims, volA).Stage != s {
		t.Fatalf("%s: record %+v %v, claim %+v", what, cur, ok, mustClaim(t, claims, volA))
	}
	want(t, x.EndRefused(t.Context(), volA, s, false, revoke), ErrClaimNamed, what+", short")
	want(t, x.EndRefused(t.Context(), volA, s, true, revoke), nil, what+", with both")
	return died
}

// TestCrashInUnstageOfRefused: whatever interrupts it, the guest's Unstage never frees a
// claim that names a refused stage again, and keeps the mark for the operator.
func TestCrashInUnstageOfRefused(t *testing.T) {
	for _, after := range []bool{false, true} {
		at := 1
		for unstageRefusedCrashed(t, at, after) {
			at++
		}
		if at < 10 {
			t.Fatal("only", at, "steps")
		}
	}
}
