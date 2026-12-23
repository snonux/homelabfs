package csirecord

import (
	"bytes"
	"strings"
	"testing"
)

func roStage(boot ID, a Authority) StageRequest {
	r := stageReq(volA, boot, a)
	r.Mode = MultiNodeReaderOnly
	return r
}

func roPublish(stage uint64, pod string, a Authority) PublishRequest {
	r := pubReq(volA, stage, pod, a)
	r.Mode = MultiNodeReaderOnly
	return r
}

// TestReadOnlyStage: a read-only stage takes the same exclusive claim as a writer's (D7),
// survives a restart as read-only, and ends as any other.
func TestReadOnlyStage(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	x, fs := newHost(t, claims, "r0", 2)
	y, _ := newHost(t, claims, "r1", 3)
	a := auth(102, 1)
	s := mustStage(t, x, roStage(boot1, a))
	if again := mustStage(t, x, roStage(boot1, a)); again != s {
		t.Fatalf("stage %d, then %d", s, again)
	}
	_, err := y.stage(ctx, roStage(boot1, auth(103, 1)))
	want(t, err, ErrClaimHeld, "a reader on another worker")
	_, err = y.stage(ctx, stageReq(volA, boot1, auth(103, 1)))
	want(t, err, ErrClaimHeld, "a writer on another worker")
	g := mustPublish(t, x, roPublish(s, "p1", a))

	x = reopen(t, fs, claims, 110)
	a = auth(110, 1)
	want(t, x.Readopt(ctx, volA, a), nil, "readopt")
	cur, ok := x.Current(volA)
	if !ok || !cur.ReadOnly || len(cur.Publications) != 1 || cur.Publications[0].Mode != MultiNodeReaderOnly {
		t.Fatalf("after a restart %+v", cur)
	}
	want(t, x.Unpublish(ctx, roPublish(s, "p1", a), g), nil, "unpublish")
	want(t, x.Unstage(ctx, ref(volA, s), a, revoked), nil, "unstage")
	if c := mustClaim(t, claims, volA); c.Worker != "" {
		t.Fatalf("claim %+v", c)
	}
	mustStage(t, y, stageReq(volA, boot1, auth(103, 1)))
}

// TestStageKindNeverChanges: neither a repeated Stage nor a Publish turns a reader's stage
// into a writer's, or the other way round, and the refusal changes no byte.
func TestStageKindNeverChanges(t *testing.T) {
	ctx := t.Context()
	a := auth(102, 1)
	for name, c := range map[string]struct {
		first, other StageRequest
		publish      func(stage uint64) PublishRequest
	}{
		"a reader's": {roStage(boot1, a), stageReq(volA, boot1, a), func(s uint64) PublishRequest { return pubReq(volA, s, "p1", a) }},
		"a writer's": {stageReq(volA, boot1, a), roStage(boot1, a), func(s uint64) PublishRequest { return roPublish(s, "p1", a) }},
	} {
		x, fs := newHost(t, memoryClaims(t, volA), "r0", 2)
		s := mustStage(t, x, c.first)
		before := recordBytes(t, fs)
		_, err := x.stage(ctx, c.other)
		want(t, err, ErrStaged, name+" stage, staged as the other kind")
		_, err = x.Publish(ctx, c.publish(s))
		want(t, err, ErrModeRefused, name+" stage, published as the other kind")
		if !bytes.Equal(before, recordBytes(t, fs)) {
			t.Fatalf("%s stage: a refused call changed the records", name)
		}
	}
}

// TestInterruptedReadOnlyStage: a stage whose claim's outcome is unknown keeps its kind too.
func TestInterruptedReadOnlyStage(t *testing.T) {
	claims := &lateClaims{MemoryClaims: memoryClaims(t, volA), hold: true}
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	if _, err := x.stage(t.Context(), roStage(boot1, a)); err == nil {
		t.Fatal("not interrupted")
	}
	_, err := x.stage(t.Context(), stageReq(volA, boot1, a))
	want(t, err, ErrStaged, "a writer resumes a reader's stage")
	mustStage(t, x, roStage(boot1, a))
	if cur, _ := x.Current(volA); !cur.ReadOnly || cur.State != Staged {
		t.Fatalf("stage %+v", cur)
	}
}

// TestReadOnlyRecordBytes: the field is written only for a read-only stage, so every other
// file keeps its bytes (TestGoldenBytes), and a stage and its publications agree.
func TestReadOnlyRecordBytes(t *testing.T) {
	const field = `"ReadOnly":true,`
	d := goldenDocument()
	d.Stages[0].ReadOnly, d.Stages[0].Publications[0].Mode = true, MultiNodeReaderOnly
	data, err := encodeDocument(d)
	body := strings.Replace(goldenBody, `"End":"",`, `"End":"",`+field, 1)
	body = strings.Replace(body, `SINGLE_NODE_WRITER`, `MULTI_NODE_READER_ONLY`, 1)
	if err != nil || string(data) != string(framed(body)) {
		t.Fatalf("%v\n%s", err, data)
	}
	if again, err := decodeDocument(data); err != nil || !again.Stages[0].ReadOnly {
		t.Fatalf("%+v %v", again, err)
	}
	for name, bad := range map[string]string{
		"a writer under a read-only stage":  strings.Replace(body, `MULTI_NODE_READER_ONLY`, `SINGLE_NODE_WRITER`, 1),
		"a reader under a writer's stage":   strings.Replace(body, field, ``, 1),
		"the field spelled out for nothing": strings.Replace(goldenBody, `"End":"",`, `"End":"","ReadOnly":false,`, 1),
	} {
		_, err := decodeDocument(framed(bad))
		want(t, err, ErrCorrupt, name)
	}
}
