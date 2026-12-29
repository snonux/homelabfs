package admin

import (
	"bytes"
	"strings"
	"testing"
)

const (
	snapClosure = "c2c2c2c2-c2c2-c2c2-c2c2-c2c2c2c2c2c2"
	snapSet     = "5e5e5e5e-5e5e-5e5e-5e5e-5e5e5e5e5e5e"
	snapRun     = "77777777-7777-7777-7777-777777777777"
	snapNode    = "0a0a0a0a-0a0a-0a0a-0a0a-0a0a0a0a0a0a"
	snapVolume  = "f1f1f1f1-f1f1-f1f1-f1f1-f1f1f1f1f1f1"
)

func snapRequest() SnapshotBarrierRequest {
	return SnapshotBarrierRequest{Schema: SnapshotBarrierRequestSchema, Closure: snapClosure, Set: snapSet,
		AllowlistSHA256: strings.Repeat("02", 32), PlanSHA256: strings.Repeat("03", 32),
		ExpectedAuthoritySHA256: strings.Repeat("aa", 32), Kind: "clean",
		Deadlines: SnapshotDeadlines{GateMS: 15000, CutMS: 15000, HoldMS: 60000}}
}

func vol(s string) *string { return &s }

func snapAllowlist() SnapshotAllowlist {
	return SnapshotAllowlist{Schema: SnapshotAllowlistSchema, Run: snapRun, RunK: "7", PlanSHA256: strings.Repeat("03", 32),
		Cluster: "c1c1c1c1-c1c1-c1c1-c1c1-c1c1c1c1c1c1", Closure: snapClosure, HoldPrefix: "hfs_canary_7_",
		Entries: []SnapshotAllowlistEntry{
			{Node: snapNode, Host: "hfs-test0", Dataset: "hfsctl0/control/hfs-run-7/node", DatasetGUID: "1", Role: "control", Children: []string{}, EncryptionRoot: "hfsctl0", KeyID: "k"},
			{Node: snapNode, Host: "hfs-test0", Dataset: "hfsdata0/data/hfs-run-7/v1", DatasetGUID: "2", Role: "data", Volume: vol(snapVolume), Children: []string{}, EncryptionRoot: "hfsdata0", KeyID: "k"},
			{Node: snapNode, Host: "hfs-test0", Dataset: "hfsjrnl0/journal/hfs-run-7/v1", DatasetGUID: "3", Role: "journal", Volume: vol(snapVolume), Children: []string{}, EncryptionRoot: "hfsjrnl0", KeyID: "k"},
		}}
}

func snapAck() SnapshotHoldAckDoc {
	return SnapshotHoldAckDoc{Schema: SnapshotHoldAckSchema, Set: snapSet, Node: snapNode, Dataset: "hfsdata0/data/hfs-run-7/v1",
		DatasetGUID: "2", Snapshot: "hfsdata0/data/hfs-run-7/v1@hfs_canary_7_" + snapSet, SnapshotGUID: "9", CreateTXG: "10",
		HoldTag: "hfs_canary_7_" + snapSet, Holder: "zfs-tool", Children: []SnapshotAckChild{}, EntrySHA256: strings.Repeat("ee", 32)}
}

func TestSnapshotOperationsAreReservedAtTheirLevels(t *testing.T) {
	want := map[string]Level{OpSnapshotBarrierStatus: Read, OpSnapshotBarrierRequest: Control, OpSnapshotHoldAck: Control,
		OpSnapshotBarrierRelease: Control, OpRollbackPreview: Read, OpBackupRelease: Recovery}
	for op, l := range want {
		got, ok := SnapshotOperationLevel(op)
		if !ok || got != l {
			t.Fatalf("%s: level %v %v, want %v", op, got, ok, l)
		}
	}
	if _, ok := SnapshotOperationLevel("snapshot-create"); ok {
		t.Fatal("an unreserved name has a level")
	}
}

func TestSnapshotRequestRoundTrip(t *testing.T) {
	b, err := EncodeSnapshotBarrierRequest(snapRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"allowlist_sha256":"` + strings.Repeat("02", 32) + `","closure":"` + snapClosure +
		`","deadlines":{"cut_ms":15000,"gate_ms":15000,"hold_ms":60000},"expected_authority_sha256":"` + strings.Repeat("aa", 32) +
		`","kind":"clean","plan_sha256":"` + strings.Repeat("03", 32) + `","schema":"homelabfs.snapshot-barrier-request/1","set":"` + snapSet + `"}`
	if string(b) != want {
		t.Fatalf("canonical bytes\nwant %s\ngot  %s", want, b)
	}
	back, err := DecodeSnapshotBarrierRequest(b)
	if err != nil || back != snapRequest() {
		t.Fatalf("round trip: %v %+v", err, back)
	}
	if _, err := DecodeSnapshotBarrierRequest(append([]byte(" "), b...)); err == nil {
		t.Fatal("noncanonical request accepted")
	}
	if _, err := DecodeSnapshotBarrierRequest(bytes.Replace(b, []byte(`"kind"`), []byte(`"extra":1,"kind"`), 1)); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestSnapshotRequestRefusesInvalid(t *testing.T) {
	cases := map[string]func(*SnapshotBarrierRequest){
		"live kind":    func(r *SnapshotBarrierRequest) { r.Kind = "crash" },
		"schema":       func(r *SnapshotBarrierRequest) { r.Schema = "x" },
		"set":          func(r *SnapshotBarrierRequest) { r.Set = "nope" },
		"zero gate":    func(r *SnapshotBarrierRequest) { r.Deadlines.GateMS = 0 },
		"bad hash":     func(r *SnapshotBarrierRequest) { r.PlanSHA256 = strings.Repeat("AA", 32) },
		"zero closure": func(r *SnapshotBarrierRequest) { r.Closure = "00000000-0000-0000-0000-000000000000" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := snapRequest()
			mutate(&r)
			if _, err := EncodeSnapshotBarrierRequest(r); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	// Caps are the machine's refusal (deadline-cap), not a codec error.
	r := snapRequest()
	r.Deadlines.HoldMS = 500000
	if _, err := EncodeSnapshotBarrierRequest(r); err != nil {
		t.Fatalf("a deadline above its cap must reach the machine: %v", err)
	}
}

func TestSnapshotAllowlistRoundTripAndRefusals(t *testing.T) {
	b, err := EncodeSnapshotAllowlist(snapAllowlist())
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeSnapshotAllowlist(b)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := EncodeSnapshotAllowlist(back); !bytes.Equal(again, b) {
		t.Fatal("re-encode differs")
	}
	cases := map[string]func(*SnapshotAllowlist){
		"hold prefix":      func(a *SnapshotAllowlist) { a.HoldPrefix = "hfs_canary_8_" },
		"run_k":            func(a *SnapshotAllowlist) { a.RunK = "07" },
		"empty":            func(a *SnapshotAllowlist) { a.Entries = nil },
		"duplicate guid":   func(a *SnapshotAllowlist) { a.Entries[1].DatasetGUID = "1" },
		"outside run tree": func(a *SnapshotAllowlist) { a.Entries[1].Dataset = "hfsdata0/data/hfs-run-8/v1" },
		"role tree":        func(a *SnapshotAllowlist) { a.Entries[1].Dataset = "hfsdata0/journal/hfs-run-7/v1" },
		"pool root":        func(a *SnapshotAllowlist) { a.Entries[1].Dataset = "hfsdata0" },
		"run root":         func(a *SnapshotAllowlist) { a.Entries[1].Dataset = "hfsdata0/data/hfs-run-7" },
		"zrepl":            func(a *SnapshotAllowlist) { a.Entries[1].Dataset = "hfsdata0/data/hfs-run-7/zrepl_x" },
		"f2 sink":          func(a *SnapshotAllowlist) { a.Entries[1].Dataset = "zdata/sink/hfs-run-7/v1" },
		"control volume":   func(a *SnapshotAllowlist) { a.Entries[0].Volume = vol(snapVolume) },
		"data without vol": func(a *SnapshotAllowlist) { a.Entries[1].Volume = nil },
		"recursive data":   func(a *SnapshotAllowlist) { a.Entries[1].Recursive = true },
		"children on data": func(a *SnapshotAllowlist) { a.Entries[1].Children = []string{"hfsdata0/data/hfs-run-7/v1/x"} },
		"unsorted":         func(a *SnapshotAllowlist) { a.Entries[1], a.Entries[2] = a.Entries[2], a.Entries[1] },
		"at in name":       func(a *SnapshotAllowlist) { a.Entries[1].Dataset = "hfsdata0/data/hfs-run-7/v1@x" },
		"unknown role":     func(a *SnapshotAllowlist) { a.Entries[1].Role = "scratch" },
		"parent no children": func(a *SnapshotAllowlist) {
			a.Entries[1].Role, a.Entries[1].Recursive = "volume-parent", true
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			a := snapAllowlist()
			mutate(&a)
			if _, err := EncodeSnapshotAllowlist(a); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestSnapshotAllowlistVolumeParent(t *testing.T) {
	a := snapAllowlist()
	p := "hfsdata0/data/hfs-run-7/volumes/v1"
	a.Entries = []SnapshotAllowlistEntry{a.Entries[0], {Node: snapNode, Host: "hfs-test0", Dataset: p, DatasetGUID: "4",
		Role: "volume-parent", Volume: vol(snapVolume), Recursive: true, Children: []string{p + "/data", p + "/journal"},
		EncryptionRoot: "hfsdata0", KeyID: "k"}}
	if _, err := EncodeSnapshotAllowlist(a); err != nil {
		t.Fatal(err)
	}
	a.Entries[1].Children = []string{p + "/data", "hfsdata0/data/hfs-run-7/other/journal"}
	if _, err := EncodeSnapshotAllowlist(a); err == nil {
		t.Fatal("a child outside its parent was accepted")
	}
}

func TestSnapshotHoldAckRoundTrip(t *testing.T) {
	b, err := EncodeSnapshotHoldAck(snapAck())
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeSnapshotHoldAck(b)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := EncodeSnapshotHoldAck(back); !bytes.Equal(again, b) {
		t.Fatal("re-encode differs")
	}
	bad := snapAck()
	bad.Snapshot = bad.Dataset + "@other"
	if _, err := EncodeSnapshotHoldAck(bad); err == nil {
		t.Fatal("snapshot not dataset@hold_tag accepted")
	}
	bad = snapAck()
	bad.SnapshotGUID = "-1"
	if _, err := EncodeSnapshotHoldAck(bad); err == nil {
		t.Fatal("bad u64 accepted")
	}
}

func TestSnapshotStatusEncodes(t *testing.T) {
	out := "CAPTURED"
	s := SnapshotBarrierStatus{Set: snapSet, AllowlistSHA256: hex64, Phase: "RELEASED", Step: "B5", Outcome: &out, Waiting: nil, Pinned: true}
	b, err := EncodeSnapshotBarrierStatus(s)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"waiting":[]`)) || !bytes.Contains(b, []byte(`"abort_reason":null`)) {
		t.Fatalf("status shape: %s", b)
	}
	if got, err := DecodeSnapshotBarrierStatus(append(b, '\n')); err != nil || got.AllowlistSHA256 != hex64 || *got.Outcome != out {
		t.Fatalf("read back: %+v %v", got, err)
	}
	for _, bad := range []string{"", "{}", string(b) + "{}", strings.Replace(string(b), hex64, "x", 1), strings.Replace(string(b), "{", `{"more":1,`, 1)} {
		if _, err := DecodeSnapshotBarrierStatus([]byte(bad)); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
	s.Step = "B9"
	if _, err := EncodeSnapshotBarrierStatus(s); err == nil {
		t.Fatal("unknown step accepted")
	}
}
