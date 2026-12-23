package csirecord

import (
	"context"
	"errors"
	iofs "io/fs"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/vfs"
)

func TestStageIsIdempotent(t *testing.T) {
	claims := memoryClaims(t, volA, volB)
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	s := mustStage(t, x, stageReq(volA, boot1, a))
	before := mustClaim(t, claims, volA)
	if again := mustStage(t, x, stageReq(volA, boot1, a)); again != s {
		t.Fatalf("repeat: %d, want %d", again, s)
	}
	if after := mustClaim(t, claims, volA); after.Highest != before.Highest || after.Stage != s {
		t.Fatalf("repeat changed the claim: %+v", after)
	}
	other := stageReq(volA, boot1, a)
	other.View = "music-state"
	_, err := x.stage(t.Context(), other)
	want(t, err, ErrStaged, "second view of one volume (D7)")
	if b := mustStage(t, x, stageReq(volB, boot1, a)); b == s {
		t.Fatal("generation reused across volumes")
	}
}

func TestPublishGenerations(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA, volB)
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	_, err := x.Publish(ctx, pubReq(volA, 1, "p1", a))
	want(t, err, ErrUnknownGeneration, "publish without a stage")
	s := mustStage(t, x, stageReq(volA, boot1, a))
	p1 := pubReq(volA, s, "p1", a)
	g1 := mustPublish(t, x, p1)
	if again := mustPublish(t, x, p1); again != g1 {
		t.Fatalf("repeat: %d, want %d", again, g1)
	}
	clash := p1
	clash.Pod = "p2"
	_, err = x.Publish(ctx, clash)
	want(t, err, ErrTargetBusy, "same target, other pod")
	clash = p1
	clash.Mode = SingleNodeMultiWriter
	_, err = x.Publish(ctx, clash)
	want(t, err, ErrTargetBusy, "same target, other mode")
	b := mustStage(t, x, stageReq(volB, boot1, a))
	clash = pubReq(volB, b, "p1", a)
	_, err = x.Publish(ctx, clash)
	want(t, err, ErrTargetBusy, "same target, other volume")

	want(t, x.Unstage(ctx, ref(volA, s), a, revoked), ErrPublished, "unstage with a live publication")
	want(t, x.Unpublish(ctx, clash, g1), ErrMismatch, "current generation of another identity")
	want(t, x.Unpublish(ctx, p1, g1+1), ErrUnknownGeneration, "future generation")
	want(t, x.Unpublish(ctx, p1, g1), nil, "unpublish")
	want(t, x.Unpublish(ctx, p1, g1), nil, "repeated unpublish")
	g2 := mustPublish(t, x, p1)
	if g2 <= g1 {
		t.Fatalf("generation %d does not follow %d", g2, g1)
	}
	want(t, x.Unpublish(ctx, p1, g1), nil, "stale unpublish")
	if cur, _ := x.Current(volA); len(cur.Publications) != 1 || cur.Publications[0].Generation != g2 {
		t.Fatalf("stale unpublish revoked the newer mount: %+v", cur)
	}
}

func TestStaleStageCallsAreNoOps(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	s1 := mustStage(t, x, stageReq(volA, boot1, a))
	want(t, x.Unstage(ctx, ref(volA, s1), a, revoked), nil, "unstage")
	s2 := mustStage(t, x, stageReq(volA, boot1, a))
	touched := func(context.Context) error { t.Error("stale call revoked the front end"); return nil }
	want(t, x.Unstage(ctx, ref(volA, s1), a, touched), nil, "stale unstage")
	want(t, x.EndBoot(ctx, ref(volA, s1), a, touched), nil, "stale end boot")
	want(t, x.Unstage(ctx, ref(volA, s2+1), a, touched), ErrUnknownGeneration, "future stage")
	wrong := ref(volA, s2)
	wrong.View = "music-state"
	want(t, x.Unstage(ctx, wrong, a, touched), ErrMismatch, "current stage, other view")
	_, err := x.Publish(ctx, pubReq(volA, s1, "p1", a))
	want(t, err, ErrNotStaged, "publish under a retired stage")
	if cur, _ := x.Current(volA); cur.State != Staged || cur.Generation != s2 {
		t.Fatalf("current: %+v", cur)
	}
}

func TestUnknownClaimOutcomeResumes(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	claims.LoseNextReply()
	_, err := x.stage(ctx, stageReq(volA, boot1, a))
	want(t, err, coord.ErrUnavailable, "lost reply")
	cur, _ := x.Current(volA)
	if cur.State != Claiming {
		t.Fatalf("current: %+v", cur)
	}
	_, err = x.Publish(ctx, pubReq(volA, cur.Generation, "p1", a))
	want(t, err, ErrNotStaged, "publish on an unknown claim")
	if s := mustStage(t, x, stageReq(volA, boot1, a)); s != cur.Generation {
		t.Fatalf("resumed as %d, want %d", s, cur.Generation)
	}
	claims.LoseNextReply()
	want(t, x.Unstage(ctx, ref(volA, cur.Generation), a, revoked), coord.ErrUnavailable, "lost release reply")
	want(t, x.Unstage(ctx, ref(volA, cur.Generation), a, revoked), nil, "resumed release")
	if c := mustClaim(t, claims, volA); c.Worker != "" || len(x.Stages()) != 0 {
		t.Fatalf("claim %+v, stages %+v", c, x.Stages())
	}
}

// lateClaims holds one swap back and reports an unknown outcome.
type lateClaims struct {
	*MemoryClaims
	hold bool
	late func() error
}

func (l *lateClaims) swap(ctx context.Context, revision int64, c Claim) error {
	if l.hold {
		l.hold = false
		l.late = func() error { return l.MemoryClaims.swap(context.WithoutCancel(ctx), revision, c) }
		return coord.ErrUnavailable
	}
	return l.MemoryClaims.swap(ctx, revision, c)
}

// An abandoned stage must not come back through its own late transaction.
func TestAbandonFencesLateClaim(t *testing.T) {
	ctx := t.Context()
	claims := &lateClaims{MemoryClaims: memoryClaims(t, volA), hold: true}
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	_, err := x.stage(ctx, stageReq(volA, boot1, a))
	want(t, err, coord.ErrUnavailable, "held swap")
	cur, _ := x.Current(volA)
	want(t, x.Unstage(ctx, ref(volA, cur.Generation), a, revoked), nil, "abandon")
	want(t, claims.late(), coord.ErrConflict, "late swap")
	y, _ := newHost(t, claims, "r1", 3)
	if s := mustStage(t, y, stageReq(volA, boot1, auth(103, 1))); s <= cur.Generation {
		t.Fatalf("generation %d reuses %d", s, cur.Generation)
	}
}

func TestRestartNeedsReadoption(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	x, fs := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	s := mustStage(t, x, stageReq(volA, boot1, a))
	p := pubReq(volA, s, "p1", a)
	g := mustPublish(t, x, p)

	x = reopen(t, fs, claims, 150)
	b := auth(150, 1)
	_, err := x.Publish(ctx, pubReq(volA, s, "p2", b))
	want(t, err, ErrStaleAuthority, "publish before readoption")
	_, err = x.stage(ctx, stageReq(volA, boot1, b))
	want(t, err, ErrStaleAuthority, "stage before readoption")
	want(t, x.Readopt(ctx, volA, a), ErrStaleAuthority, "readopt under the old incarnation")
	claims.SetAvailable(false)
	want(t, x.Readopt(ctx, volA, b), coord.ErrUnavailable, "store unreachable")
	_, err = x.Publish(ctx, pubReq(volA, s, "p2", b))
	want(t, err, ErrStaleAuthority, "failed readoption adopts nothing")
	claims.SetAvailable(true)
	want(t, x.Readopt(ctx, volA, b), nil, "readopt")
	want(t, x.Readopt(ctx, volA, b), nil, "repeated readopt")
	if got := mustStage(t, x, stageReq(volA, boot1, b)); got != s {
		t.Fatalf("stage changed to %d", got)
	}
	p.Authority = b
	if got := mustPublish(t, x, p); got != g {
		t.Fatalf("publication changed to %d", got)
	}
	// A takeover advances the epoch; it never goes back.
	want(t, x.Readopt(ctx, volA, auth(150, 3)), nil, "newer epoch")
	want(t, x.Readopt(ctx, volA, auth(150, 2)), ErrStaleAuthority, "older epoch")
	want(t, x.Unpublish(ctx, p, g), ErrStaleAuthority, "record update under an older authority")
	changed := auth(150, 3)
	changed.Closure = "01" + changed.Closure[2:]
	want(t, x.Readopt(ctx, volA, changed), ErrStaleAuthority, "same epoch, other closure authority")
	want(t, x.Readopt(ctx, volB, auth(150, 3)), ErrNotStaged, "nothing to readopt")
}

func TestContradictingClaimFailsClosed(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	x, fs := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	old := readAll(t, fs)
	s := mustStage(t, x, stageReq(volA, boot1, a))
	staged := readAll(t, fs)

	// The host's records are rolled back below its own claim.
	x = reopen(t, fsWith(t, old), claims, 150)
	_, err := x.stage(ctx, stageReq(volA, boot1, auth(150, 1)))
	want(t, err, ErrClaimMismatch, "rolled-back records")
	// A replaced record store of the same worker is not the holder.
	z, _ := newHost(t, claims, "r0", 9)
	_, err = z.stage(ctx, stageReq(volA, boot1, auth(109, 1)))
	want(t, err, ErrClaimMismatch, "new store, same worker")

	x = reopen(t, fs, claims, 151)
	b := auth(151, 1)
	want(t, x.Readopt(ctx, volA, b), nil, "readopt")
	want(t, x.Unstage(ctx, ref(volA, s), b, revoked), nil, "unstage")
	x = reopen(t, fsWith(t, staged), claims, 152)
	want(t, x.Readopt(ctx, volA, auth(152, 1)), ErrClaimMismatch, "rolled back to a released stage")
	y, _ := newHost(t, claims, "r1", 3)
	mustStage(t, y, stageReq(volA, boot1, auth(103, 1)))
	want(t, x.Readopt(ctx, volA, auth(152, 1)), ErrClaimHeld, "claim moved on")
}

func TestStageRequestsRefused(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	for name, c := range map[string]struct {
		change func(*StageRequest)
		err    error
	}{
		"ROX":               {func(r *StageRequest) { r.Mode = MultiNodeReaderOnly }, ErrModeRefused},
		"RWX":               {func(r *StageRequest) { r.Mode = MultiNodeMultiWriter }, ErrModeRefused},
		"unknown mode":      {func(r *StageRequest) { r.Mode = "SINGLE_NODE_SINGLE_WRITER" }, ErrInvalid},
		"zero volume":       {func(r *StageRequest) { r.Volume = ID{} }, ErrInvalid},
		"zero boot":         {func(r *StageRequest) { r.Boot = ID{} }, ErrInvalid},
		"view":              {func(r *StageRequest) { r.View = "../x" }, ErrInvalid},
		"closure hash":      {func(r *StageRequest) { r.Authority.Closure = "AB" }, ErrInvalid},
		"other incarnation": {func(r *StageRequest) { r.Authority.Incarnation = tid(9) }, ErrStaleAuthority},
	} {
		r := stageReq(volA, boot1, a)
		c.change(&r)
		_, err := x.stage(ctx, r)
		want(t, err, c.err, name)
	}
	if len(x.Stages()) != 0 {
		t.Fatal("refused request left a record")
	}
	s := mustStage(t, x, stageReq(volA, boot1, a))
	for _, target := range []string{"", "/", "rel", "/a/../b", "/a/", "/a\x00", "/a\n", "/\xff"} {
		r := pubReq(volA, s, "p1", a)
		r.Target = target
		_, err := x.Publish(ctx, r)
		want(t, err, ErrInvalid, "target "+target)
	}
}

func TestVolumeCallsDoNotWait(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA, volB)
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	s := mustStage(t, x, stageReq(volA, boot1, a))
	err := x.Unstage(ctx, ref(volA, s), a, func(ctx context.Context) error {
		_, err := x.Publish(ctx, pubReq(volA, s, "p1", a))
		want(t, err, ErrBusy, "same volume")
		mustStage(t, x, stageReq(volB, boot1, a))
		return nil
	})
	want(t, err, nil, "unstage")
}

func TestUnprovenBound(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	for i := range MaxUnproven {
		boot := boot1
		boot[8] = byte(i)
		s := mustStage(t, x, stageReq(volA, boot, a))
		want(t, x.EndBoot(ctx, refBoot(volA, boot, s), a, revoked), nil, "end boot")
	}
	_, err := x.stage(ctx, stageReq(volA, boot2, a))
	want(t, err, ErrExhausted, "one more boot")
}

func TestOpenRefusesMissingAndDamagedRecords(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	_, err := Open(ctx, simFS(t, vfs.Config{}), claims, tid(9))
	want(t, err, ErrNoRecords, "missing file")
	x, fs := newHost(t, claims, "r0", 2)
	mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
	want(t, Create(ctx, fs, testCluster, tid(3), "r0"), iofs.ErrExist, "create over records")
	good := readAll(t, fs)
	for i := range good {
		bad := append([]byte(nil), good...)
		bad[i] ^= 1
		_, err := Open(ctx, fsWith(t, bad), claims, tid(9))
		want(t, err, ErrCorrupt, "flipped bit")
	}
	for n := range good {
		_, err := Open(ctx, fsWith(t, good[:n]), claims, tid(9))
		want(t, err, ErrCorrupt, "truncated file")
	}
	_, err = Open(ctx, fsWith(t, append(good, '\n')), claims, tid(9))
	want(t, err, ErrCorrupt, "trailing byte")
	_, err = Open(ctx, fs, NewMemoryClaims(tid(99)), tid(9))
	want(t, err, ErrInvalid, "claim store of another cluster")
}

func TestOSBackend(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	fs, err := vfs.NewOS(ctx, t.TempDir())
	want(t, err, nil, "root")
	defer func() { _ = fs.Close() }()
	want(t, Create(ctx, fs, testCluster, tid(2), "r0"), nil, "create")
	x := reopen(t, fs, claims, 102)
	s := mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
	x = reopen(t, fs, claims, 103)
	want(t, x.Readopt(ctx, volA, auth(103, 1)), nil, "readopt")
	want(t, x.Unstage(ctx, ref(volA, s), auth(103, 1), revoked), nil, "unstage")
}

// TestReadStages: a look writes nothing, sees every state, and reports whatever it
// cannot read as an error, never as no stage.
func TestReadStages(t *testing.T) {
	claims := memoryClaims(t, volA)
	s, fs := newHost(t, claims, "r0", 1)
	if got, err := ReadStages(t.Context(), fs); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	claims.LoseNextReply()
	if _, err := s.stage(t.Context(), stageReq(volA, boot1, auth(101, 1))); err == nil {
		t.Fatal("staged without a reply of the claim store")
	}
	before := readAll(t, fs)
	if got, err := ReadStages(t.Context(), fs); err != nil || len(got) != 1 || got[0].State != Claiming {
		t.Fatal(got, err)
	}
	if string(readAll(t, fs)) != string(before) {
		t.Fatal("the look changed the records")
	}
	_, err := ReadStages(t.Context(), simFS(t, vfs.Config{}))
	want(t, err, ErrNoRecords, "no file")
	if _, err := ReadStages(t.Context(), fsWith(t, before[:len(before)-1])); err == nil {
		t.Fatal("torn records read as stages")
	}
}

func readAll(t *testing.T, fs vfs.FS) []byte {
	t.Helper()
	f, err := fs.Open(t.Context(), recordName, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, maxRecordBytes)
	n, _ := f.ReadAt(t.Context(), buf, 0)
	return buf[:n]
}

func fsWith(t *testing.T, data []byte) *vfs.Simulator {
	t.Helper()
	fs := simFS(t, vfs.Config{})
	f, err := fs.Open(t.Context(), recordName, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), data, 0); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(t.Context()), fs.SyncDir(t.Context(), "."), f.Close()); err != nil {
		t.Fatal(err)
	}
	return fs
}
